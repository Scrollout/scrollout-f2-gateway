// Package contract_test checks smtp-access against the files in contracts/.
package contract_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	"github.com/getkin/kin-openapi/routers/gorillamux"

	"github.com/Scrollout/scrollout-f2-gateway/smtp-access/internal/revisions"
	"github.com/Scrollout/scrollout-f2-shared/expect"
)

func loadContract(t *testing.T, name string) routers.Router {
	t.Helper()
	document, err := openapi3.NewLoader().LoadFromFile("../../../contracts/" + name + ".openapi.yaml")
	expect.NoError(t, err)
	document.Servers = nil
	router, err := gorillamux.NewRouter(document)
	expect.NoError(t, err)
	return router
}

// The mesh checks the caller, so the contract has no login.
func options() *openapi3filter.Options {
	return &openapi3filter.Options{IncludeResponseStatus: true, MultiError: true, AuthenticationFunc: openapi3filter.NoopAuthenticationFunc}
}

// checkCall checks a request with its method, its path and its headers. It gives nil if the request breaks the contract.
func checkCall(ctx context.Context, t *testing.T, router routers.Router, request *http.Request) *openapi3filter.RequestValidationInput {
	t.Helper()
	route, parameters, err := router.FindRoute(request)
	if err != nil {
		t.Errorf("%s %s is not in the contract: %v", request.Method, request.URL.Path, err)
		return nil
	}
	call := &openapi3filter.RequestValidationInput{Request: request, PathParams: parameters, Route: route, Options: options()}
	if err := openapi3filter.ValidateRequest(context.WithoutCancel(ctx), call); err != nil {
		t.Errorf("%s breaks the contract: %v", route.Operation.OperationID, err)
		return nil
	}
	return call
}

func checkAnswer(ctx context.Context, t *testing.T, call *openapi3filter.RequestValidationInput, answer *httptest.ResponseRecorder) {
	t.Helper()
	err := openapi3filter.ValidateResponse(context.WithoutCancel(ctx), &openapi3filter.ResponseValidationInput{
		RequestValidationInput: call,
		Status:                 answer.Code, Header: answer.Header(), Body: io.NopCloser(bytes.NewReader(answer.Body.Bytes())),
		Options: options(),
	})
	if err != nil {
		t.Errorf("the answer to %s does not match the contract: %v", call.Request.URL.Path, err)
	}
}

// configRead knows only the contract. It rejects each other call.
// Its own answers must match the contract too, or the test would prove nothing.
type configRead struct {
	t       *testing.T
	router  routers.Router
	answers map[string]string
	// One entry for each call: the path, the header If-None-Match and the status.
	calls []string
}

func (c *configRead) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	call := checkCall(r.Context(), c.t, c.router, r)
	if call == nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	answer := httptest.NewRecorder()
	tag := r.Header.Get("If-None-Match")
	const listTag = `"1"`
	if tag == listTag {
		answer.WriteHeader(http.StatusNotModified)
	} else {
		answer.Header().Set("Content-Type", "application/json")
		answer.Header().Set("ETag", listTag)
		_, _ = answer.WriteString(c.answers[r.URL.Path])
	}
	// The content of this revision is wrong on purpose.
	if r.URL.Path != "/publishedRevisions/4" {
		checkAnswer(r.Context(), c.t, call, answer)
	}
	c.calls = append(c.calls, fmt.Sprintf("%s %s %d", r.URL.Path, tag, answer.Code))
	maps.Copy(w.Header(), answer.Header())
	w.WriteHeader(answer.Code)
	_, _ = w.Write(answer.Body.Bytes())
}

// noReports is a config-write that takes each report.
type noReports struct{}

func (noReports) Report(context.Context, revisions.State) error { return nil }

func TestTheClientKeepsTheContractOfThePublishedRevisions(t *testing.T) {
	t.Parallel()
	router := loadContract(t, "published-revisions")
	revision := func(number int) string {
		return fmt.Sprintf(`{"formatVersion":1,"revision":%d,"domains":[{"domain":"a.example","nextHop":{"host":"h","port":25},"spamLevel":10}]}`, number)
	}
	control := &configRead{t: t, router: router, answers: map[string]string{
		"/publishedRevisions":   `{"current":4,"newestApplied":1,"revisions":[1,2,3,4],"refused":[3]}`,
		"/publishedRevisions/1": revision(1), "/publishedRevisions/2": revision(2), "/publishedRevisions/3": revision(3),
		"/publishedRevisions/4": `{"formatVersion":9}`,
	}}
	server := httptest.NewServer(control)
	defer server.Close()
	folder, err := revisions.OpenFolder(t.TempDir())
	expect.NoError(t, err)
	defer func() { expect.NoError(t, folder.Close()) }()
	settings, err := revisions.Open(t.Context(), slog.New(slog.DiscardHandler), folder, expect.Must(revisions.NewClient(server.URL)), noReports{})
	expect.NoError(t, err)

	want := []revisions.State{
		{Refused: []revisions.RefusedRevision{}, Removed: []revisions.Number{}},
		{Current: 2, Refused: []revisions.RefusedRevision{{Revision: 4, Reason: revisions.UnknownFormat}}, Removed: []revisions.Number{3}},
	}
	for i, state := range want {
		if i > 0 {
			expect.NoError(t, settings.Round(t.Context()))
		}
		expect.Equal(t, fmt.Sprintf("state after %d rounds", i), settings.State(), state)
	}

	// The second question for the list has the tag of the first answer.
	expect.NoError(t, settings.Round(t.Context()))
	calls := []string{
		"/publishedRevisions  200",
		"/publishedRevisions/1  200", "/publishedRevisions/2  200",
		// Three tries, because the content is wrong.
		"/publishedRevisions/4  200", "/publishedRevisions/4  200", "/publishedRevisions/4  200",
		`/publishedRevisions "1" 304`,
	}
	if !slices.Equal(control.calls, calls) {
		t.Errorf("calls %q, want %q", control.calls, calls)
	}
}
