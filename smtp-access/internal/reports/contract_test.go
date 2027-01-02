package reports_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	"github.com/getkin/kin-openapi/routers/gorillamux"

	"github.com/Scrollout/scrollout-f2-gateway/smtp-access/internal/reports"
	"github.com/Scrollout/scrollout-f2-gateway/smtp-access/internal/revisions"
	"github.com/Scrollout/scrollout-f2-shared/expect"
)

// Faults of configWrite that are no status code.
const (
	// The report is stored, but its answer never arrives.
	answerLost = -1
	// No answer, until the caller ends the call.
	noAnswer = -2
	// The report is stored, but its answer has no number.
	noNumber = -3
)

// sentReport is the body of one PUT.
type sentReport struct {
	registered any
	// The other fields, also unknown ones, as JSON with sorted names.
	state string
}

// configWrite stores the report of one server, and knows only the contract. It rejects each other call.
// Its own answers must match the contract too, or the tests would prove nothing.
//
// It runs outside the false clock of a test, and it closes each connection after its answer.
// A connection that stays open would stop the false clock.
type configWrite struct {
	t       *testing.T
	router  routers.Router
	address string

	mutex sync.Mutex
	// Number of the stored report, or 0 for a name that was never known.
	number     int
	registered bool
	// For each method, a status code or a fault in place of the correct answer.
	faults map[string]int
	// One entry for each call: the method, the precondition, and the status.
	calls   []string
	paths   []string
	traces  []http.Header
	reports []sentReport
	stored  int
}

func newConfigWrite(t *testing.T) *configWrite {
	t.Helper()
	document, err := openapi3.NewLoader().LoadFromFile("../../../contracts/server-reports.openapi.yaml")
	expect.NoError(t, err)
	document.Servers = nil
	router, err := gorillamux.NewRouter(document)
	expect.NoError(t, err)
	c := &configWrite{t: t, router: router, faults: map[string]int{}}
	// Not httptest.Server: its end also closes the calls of the other tests, and a false clock does not permit this.
	listener, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	expect.NoError(t, err)
	server := &http.Server{Handler: c, ReadHeaderTimeout: time.Minute}
	server.SetKeepAlivesEnabled(false)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
	c.address = "http://" + listener.Addr().String()
	return c
}

func options() *openapi3filter.Options {
	return &openapi3filter.Options{IncludeResponseStatus: true, MultiError: true, AuthenticationFunc: openapi3filter.NoopAuthenticationFunc}
}

// check gives nil if the request breaks the contract.
func (c *configWrite) check(r *http.Request) *openapi3filter.RequestValidationInput {
	route, parameters, err := c.router.FindRoute(r)
	if err != nil {
		c.t.Errorf("%s %s is not in the contract: %v", r.Method, r.URL.Path, err)
		return nil
	}
	call := &openapi3filter.RequestValidationInput{Request: r, PathParams: parameters, Route: route, Options: options()}
	if err := openapi3filter.ValidateRequest(context.WithoutCancel(r.Context()), call); err != nil {
		c.t.Errorf("%s breaks the contract: %v", route.Operation.OperationID, err)
		return nil
	}
	return call
}

func (c *configWrite) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !c.mutex.TryLock() {
		c.t.Error("the server sends two calls at the same time")
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	defer c.mutex.Unlock()
	call := c.check(r)
	if call == nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	c.paths, c.traces = append(c.paths, r.URL.Path), append(c.traces, r.Header)
	answer := httptest.NewRecorder()
	fault := c.faults[r.Method]
	switch {
	case fault == noAnswer:
		c.note(r, "no answer")
		<-r.Context().Done()
		return
	case fault > 0:
		writeProblem(answer, fault)
	case r.Method == http.MethodGet:
		c.get(answer)
	default:
		c.put(answer, r)
	}
	c.checkAnswer(r.Context(), call, answer)
	if fault == noNumber {
		answer.Header().Del("ETag")
	}
	if fault == answerLost {
		c.note(r, "lost")
		panic(http.ErrAbortHandler)
	}
	c.note(r, strconv.Itoa(answer.Code))
	maps.Copy(w.Header(), answer.Header())
	w.WriteHeader(answer.Code)
	_, _ = w.Write(answer.Body.Bytes())
}

func (c *configWrite) checkAnswer(ctx context.Context, call *openapi3filter.RequestValidationInput, answer *httptest.ResponseRecorder) {
	err := openapi3filter.ValidateResponse(context.WithoutCancel(ctx), &openapi3filter.ResponseValidationInput{
		RequestValidationInput: call,
		Status:                 answer.Code, Header: answer.Header(), Body: io.NopCloser(bytes.NewReader(answer.Body.Bytes())),
		Options: options(),
	})
	if err != nil {
		c.t.Errorf("the answer of this test does not match the contract: %v", err)
	}
}

func (c *configWrite) note(r *http.Request, result string) {
	parts := []string{r.Method}
	for _, name := range []string{"If-Match", "If-None-Match"} {
		if value := r.Header.Get(name); value != "" {
			parts = append(parts, name, value)
		}
	}
	c.calls = append(c.calls, strings.Join(append(parts, result), " "))
}

func tag(number int) string { return fmt.Sprintf(`"%d"`, number) }

func (c *configWrite) get(answer *httptest.ResponseRecorder) {
	if c.number == 0 {
		writeProblem(answer, http.StatusNotFound)
		return
	}
	writeJSON(answer, http.StatusOK, c.number, fmt.Sprintf(`{"registered":%t}`, c.registered))
}

func (c *configWrite) put(answer *httptest.ResponseRecorder, r *http.Request) {
	match, noneMatch := r.Header.Values("If-Match"), r.Header.Values("If-None-Match")
	if len(match)+len(noneMatch) != 1 {
		c.t.Errorf("If-Match %q and If-None-Match %q are not one precondition", match, noneMatch)
		writeProblem(answer, http.StatusBadRequest)
		return
	}
	if c.number == 0 && len(noneMatch) != 1 || c.number != 0 && (len(match) != 1 || match[0] != tag(c.number)) {
		writeProblem(answer, http.StatusPreconditionFailed)
		return
	}
	fields := map[string]any{}
	if err := json.NewDecoder(r.Body).Decode(&fields); err != nil {
		c.t.Errorf("read the report: %v", err)
	}
	sent := sentReport{registered: fields["registered"]}
	result := `{"currentRefused":false}`
	if current, found := fields["current"].(float64); found {
		result = fmt.Sprintf(`{"newestApplied":%.0f,"currentRefused":false}`, current)
	}
	delete(fields, "registered")
	sent.state = string(expect.Must(json.Marshal(fields)))
	c.reports = append(c.reports, sent)
	status := http.StatusOK
	if !c.registered {
		status = http.StatusCreated
	}
	c.number, c.registered = c.number+1, true
	c.stored++
	writeJSON(answer, status, c.number, result)
}

func writeJSON(answer *httptest.ResponseRecorder, status, number int, body string) {
	answer.Header().Set("Content-Type", "application/json")
	answer.Header().Set("ETag", tag(number))
	answer.WriteHeader(status)
	_, _ = answer.WriteString(body)
}

func writeProblem(answer *httptest.ResponseRecorder, status int) {
	answer.Header().Set("Content-Type", "application/problem+json")
	answer.WriteHeader(status)
	_, _ = fmt.Fprintf(answer, `{"type":"https://github.com/Scrollout/scrollout-f2-gateway/blob/main/docs/problems.md#unavailable",`+
		`"title":"A fault of this test","status":%d,"instance":"urn:trace:4bf92f3577b34da6a3ce929d0e0e4736"}`, status)
}

// fail sets the answer to each later call with this method. 0 gives the correct one.
func (c *configWrite) fail(method string, fault int) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	c.faults[method] = fault
}

// store sets the state of the control plane, e.g. after a removal. The number 0 means that it never knew the server.
func (c *configWrite) store(number int, registered bool) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	c.number, c.registered = number, registered
}

// takeCalls gives the calls since the last time.
func (c *configWrite) takeCalls() []string {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	calls := c.calls
	c.calls = nil
	return calls
}

// count gives the number of stored reports.
func (c *configWrite) count() int {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	return c.stored
}

// report gives one stored report. Without it, the test ends.
func (c *configWrite) report(t *testing.T, index int) sentReport {
	t.Helper()
	c.mutex.Lock()
	defer c.mutex.Unlock()
	if index >= len(c.reports) {
		t.Fatalf("%d reports are stored, want more than %d", len(c.reports), index)
	}
	return c.reports[index]
}

// last gives the state in the last stored report.
func (c *configWrite) last(t *testing.T) string {
	t.Helper()
	return c.report(t, max(c.count()-1, 0)).state
}

// configWrite compares each call with the contract. This test adds the exact content: no other field, so also no mail and no key.
func TestAReportHasOnlyTheFieldsOfTheContract(t *testing.T) {
	t.Parallel()
	const newest = 1766757600000000
	for name, test := range map[string]struct {
		state revisions.State
		want  string
	}{
		"no settings": {
			revisions.State{Refused: []revisions.RefusedRevision{}, Removed: []revisions.Number{}},
			`{"refused":[],"removed":[]}`,
		},
		// An empty list is never absent, and never null.
		"empty state": {revisions.State{}, `{"refused":[],"removed":[]}`},
		"each field": {
			revisions.State{Current: newest, Refused: []revisions.RefusedRevision{
				{Revision: newest + 1, Reason: revisions.UnknownFormat}, {Revision: newest + 2, Reason: revisions.InvalidContent},
				{Revision: newest + 3, Reason: revisions.CannotStoreRevision}, {Revision: newest + 4, Reason: revisions.BaseRefused},
			}, Removed: []revisions.Number{newest - 2, newest - 1}},
			`{"current":1766757600000000,"refused":[{"reason":"unknownFormat","revision":1766757600000001},` +
				`{"reason":"invalidContent","revision":1766757600000002},{"reason":"cannotStoreRevision","revision":1766757600000003},` +
				`{"reason":"baseRefused","revision":1766757600000004}],"removed":[1766757599999998,1766757599999999]}`,
		},
	} {
		control := newConfigWrite(t)
		reporter, err := reports.New(slog.New(slog.DiscardHandler), "mail-1.example", expect.Must(reports.NewClient(control.address+"/")))
		expect.NoError(t, err)
		expect.NoError(t, reporter.Report(t.Context(), test.state))
		// A server without the mark of its registration asks for the registration.
		expect.Equal(t, name, control.report(t, 0), sentReport{false, test.want})
		for _, path := range control.paths {
			expect.Equal(t, name+": path", path, "/serverReports/mail-1.example")
		}
	}
}
