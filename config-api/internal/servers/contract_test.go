package servers_test

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	"github.com/getkin/kin-openapi/routers/gorillamux"

	"github.com/Scrollout/scrollout-f2-gateway/config-api/internal/answers"
	"github.com/Scrollout/scrollout-f2-gateway/config-api/internal/database"
	"github.com/Scrollout/scrollout-f2-gateway/config-api/internal/database/databasetest"
	"github.com/Scrollout/scrollout-f2-gateway/config-api/internal/servers"
	"github.com/Scrollout/scrollout-f2-shared/expect"
	"github.com/Scrollout/scrollout-f2-shared/platform"
	"github.com/Scrollout/scrollout-f2-shared/postgres"
)

var (
	//go:embed testdata/state.sql
	state string
	//go:embed testdata/steps.sql
	steps string
	//go:embed testdata/wanted.sql
	wanted string
)

func loadContract(t *testing.T) (*openapi3.T, routers.Router) {
	t.Helper()
	document, err := openapi3.NewLoader().LoadFromFile("../../../contracts/server-reports.openapi.yaml")
	expect.NoError(t, err)
	expect.NoError(t, document.Validate(t.Context()))
	document.Servers = nil
	router, err := gorillamux.NewRouter(document)
	expect.NoError(t, err)
	return document, router
}

// system runs the operations for the reports, and checks each answer against the contract.
type system struct {
	database *databasetest.Database
	router   routers.Router
	handler  http.Handler
	log      *bytes.Buffer
}

func newSystem(t *testing.T) *system {
	t.Helper()
	s := &system{database: databasetest.New(t), log: &bytes.Buffer{}}
	t.Cleanup(func() { expect.KnownSenders(t, s.log.String()) })
	expect.NoError(t, s.database.Run(t.Context(), databasetest.Migration, state))
	_, s.router = loadContract(t)
	s.handler = newHandler(t, s.log, s.database.Open(t, databasetest.Writer))
	return s
}

// newHandler is the port for the reports. No proxy stands before it, so the sender is the other end of the connection.
func newHandler(t testing.TB, log io.Writer, opened *database.Database) http.Handler {
	t.Helper()
	logger := platform.NewLogger(log, "test", slog.LevelInfo)
	written := expect.Must(answers.New(logger))
	api := expect.Must(servers.NewAPI(logger, written, expect.Must(servers.NewStore(opened))))
	mux := http.NewServeMux()
	for pattern, handler := range api.Reports() {
		mux.HandleFunc(pattern, handler)
	}
	return expect.Must(platform.Observe(logger, platform.ConnectionAddress, mux, written.Fault))
}

// step runs one part of testdata/steps.sql.
func (s *system) step(t *testing.T, name string) {
	t.Helper()
	for _, part := range strings.Split(steps, "\n-- step: ")[1:] {
		title, statements, _ := strings.Cut(part, "\n")
		if title != name {
			continue
		}
		if err := s.database.Run(t.Context(), databasetest.Migration, statements); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		return
	}
	t.Fatalf("testdata/steps.sql has no step %q", name)
}

// wantStored compares the last report of each server in the table. The fields of a report have the same names there.
func (s *system) wantStored(t *testing.T, reports map[string]string) {
	t.Helper()
	content := map[string]json.RawMessage{}
	for server, report := range reports {
		content[server] = json.RawMessage(report)
	}
	values := postgres.Values{"reports": string(expect.Must(json.Marshal(content)))}
	expect.NoError(t, s.database.Run(t.Context(), databasetest.Migration, wanted, values))
	s.step(t, "compare the reports")
}

type call struct {
	method, server, body string
	header               http.Header
}

func get(server string) call { return call{method: http.MethodGet, server: server} }

// put sends a report with one precondition.
func put(server, body, name, value string) call {
	return call{http.MethodPut, server, body, http.Header{name: {value}}}
}

func (c call) request(ctx context.Context) *http.Request {
	request := httptest.NewRequestWithContext(ctx, c.method, "/serverReports/"+url.PathEscape(c.server), strings.NewReader(c.body))
	if c.method == http.MethodPut {
		request.Header.Set("Content-Type", "application/json")
	}
	maps.Copy(request.Header, c.header)
	return request
}

type answer struct {
	status int
	tag    string
	body   map[string]any
}

// number gives the number of the report in the ETag.
func (a answer) number(t *testing.T) int64 {
	t.Helper()
	number, err := strconv.ParseInt(strings.Trim(a.tag, `"`), 10, 64)
	if err != nil || number < 1 || a.tag != `"`+strconv.FormatInt(number, 10)+`"` {
		t.Errorf("ETag = %s, want a number above 0 in quotation marks", a.tag)
	}
	return number
}

// send fails the test if the answer does not match the contract.
func (s *system) send(t *testing.T, sent call) answer {
	t.Helper()
	recorder := httptest.NewRecorder()
	s.handler.ServeHTTP(recorder, sent.request(t.Context()))
	input := s.operation(t, call{method: sent.method, server: "mail-1", header: sent.header}.request(t.Context()))
	err := openapi3filter.ValidateResponse(context.WithoutCancel(t.Context()), &openapi3filter.ResponseValidationInput{
		RequestValidationInput: input, Status: recorder.Code, Header: recorder.Header(),
		Body: io.NopCloser(bytes.NewReader(recorder.Body.Bytes())), Options: input.Options,
	})
	if err != nil {
		t.Errorf("the answer to %s %q does not match the contract: %v", sent.method, sent.server, err)
	}
	result := answer{status: recorder.Code, tag: recorder.Header().Get("ETag")}
	if err := json.Unmarshal(recorder.Body.Bytes(), &result.body); err != nil {
		t.Errorf("the body %q is not a JSON object: %v", recorder.Body, err)
	}
	return result
}

// operation finds the part of the contract for a request.
func (s *system) operation(t *testing.T, request *http.Request) *openapi3filter.RequestValidationInput {
	t.Helper()
	route, parameters, err := s.router.FindRoute(request)
	expect.NoError(t, err)
	// The mesh checks the caller, so the contract has no login.
	options := &openapi3filter.Options{IncludeResponseStatus: true, MultiError: true, AuthenticationFunc: openapi3filter.NoopAuthenticationFunc}
	return &openapi3filter.RequestValidationInput{Request: request, PathParams: parameters, Route: route, Options: options}
}

func wantAnswer(t *testing.T, what string, got answer, status int, problem string) {
	t.Helper()
	kind, _ := got.body["type"].(string)
	const page = "https://github.com/Scrollout/scrollout-f2-gateway/blob/main/docs/problems.md#"
	if got.status != status || strings.TrimPrefix(kind, page) != problem {
		t.Errorf("%s: %d %q %v, want %d %q", what, got.status, kind, got.body, status, problem)
	}
	description := expect.Must(os.ReadFile("../../../docs/problems.md"))
	if problem != "" && !strings.Contains(string(description), "\n## "+problem+"\n") {
		t.Errorf("%s: docs/problems.md does not describe %q", what, problem)
	}
}

// Each status code of the contract comes from a real request. A new code in the contract needs its own line here.
func TestEachStatusCodeOfTheContract(t *testing.T) {
	t.Parallel()
	s := newSystem(t)
	document, _ := loadContract(t)
	seen := map[string][]string{}
	ask := func(what string, sent call, status int, problem string) {
		t.Helper()
		got := s.send(t, sent)
		wantAnswer(t, what, got, status, problem)
		seen[sent.method] = append(seen[sent.method], strconv.Itoa(got.status))
	}
	ask("unknown server", get("mail-1"), http.StatusNotFound, "not-found")
	first := put("mail-1", firstReport, "If-None-Match", "*")
	expect.NoError(t, openapi3filter.ValidateRequest(t.Context(), s.operation(t, first.request(t.Context()))))
	ask("first report", first, http.StatusCreated, "")
	ask("known server", get("mail-1"), http.StatusOK, "")
	next := put("mail-1", nextReport, "If-Match", s.send(t, get("mail-1")).tag)
	expect.NoError(t, openapi3filter.ValidateRequest(t.Context(), s.operation(t, next.request(t.Context()))))
	ask("next report", next, http.StatusOK, "")
	ask("the same report again", next, http.StatusPreconditionFailed, "report-outdated")
	ask("no JSON", put("mail-2", "{", "If-None-Match", "*"), http.StatusBadRequest, "malformed")
	ask("too large", put("mail-2", strings.Repeat(" ", 1<<20)+firstReport, "If-None-Match", "*"), http.StatusRequestEntityTooLarge, "too-large")
	text := put("mail-2", firstReport, "If-None-Match", "*")
	text.header.Set("Content-Type", "text/plain")
	ask("other type of the body", text, http.StatusUnsupportedMediaType, "unsupported-media-type")
	ask("no name of a server", put("Mail-2", firstReport, "If-None-Match", "*"), http.StatusUnprocessableEntity, "invalid-report")
	ask("no precondition", put("mail-2", firstReport, "X", ""), http.StatusPreconditionRequired, "precondition-required")

	path := document.Paths.Find("/serverReports/{server}")
	for method, operation := range map[string]*openapi3.Operation{http.MethodGet: path.Get, http.MethodPut: path.Put} {
		for status := range operation.Responses.Map() {
			// TestStoreIsAway and TestAFaultStoresNothing have the other errors.
			if status != "default" && !slices.Contains(seen[method], status) {
				t.Errorf("no request here gives %s %s", method, status)
			}
		}
	}
}
