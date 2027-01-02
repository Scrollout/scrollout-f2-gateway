// Package reports_test checks the reports of a mail server over HTTP, against a config-write that knows only the contract.
package reports_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Scrollout/scrollout-f2-gateway/smtp-access/internal/reports"
	"github.com/Scrollout/scrollout-f2-gateway/smtp-access/internal/revisions"
	"github.com/Scrollout/scrollout-f2-shared/expect"
	"github.com/Scrollout/scrollout-f2-shared/platform"
)

func newReporter(t *testing.T, control *configWrite) *reports.Reporter {
	t.Helper()
	reporter, err := reports.New(slog.New(slog.DiscardHandler), "mail-1", expect.Must(reports.NewClient(control.address)))
	expect.NoError(t, err)
	return reporter
}

func using(current revisions.Number) revisions.State {
	return revisions.State{Current: current, Refused: []revisions.RefusedRevision{}, Removed: []revisions.Number{}}
}

func usingText(current int) string {
	return fmt.Sprintf(`{"current":%d,"refused":[],"removed":[]}`, current)
}

// settled is a server whose state is stored, so no report is due.
func settled(t *testing.T, control *configWrite, state revisions.State) *reports.Reporter {
	t.Helper()
	reporter := newReporter(t, control)
	// A registration can need more than one report.
	for range 3 {
		expect.NoError(t, reporter.Report(t.Context(), state))
	}
	if control.count() == 0 {
		t.Fatal("the first report is not stored")
	}
	_ = control.takeCalls()
	return reporter
}

func mustFail(t *testing.T, what string, err error) {
	t.Helper()
	if err == nil {
		t.Errorf("%s: no error, so the round counts as a good one", what)
	}
}

func TestAfterItsStartAServerAsksForTheNumberOfItsReport(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		number     int
		registered bool
		want       []string
	}{
		"never known": {0, false, []string{"GET 404", "PUT If-None-Match * 201"}},
		"removed":     {41, false, []string{"GET 200", `PUT If-Match "41" 201`}},
		"registered":  {41, true, []string{"GET 200", `PUT If-Match "41" 200`}},
	} {
		control := newConfigWrite(t)
		control.store(test.number, test.registered)
		expect.NoError(t, newReporter(t, control).Report(t.Context(), using(7)))
		calls := control.takeCalls()
		expect.Equal(t, name, calls[:min(len(calls), 2)], test.want)
		expect.Equal(t, name+": first report", control.report(t, 0), sentReport{false, usingText(7)})
	}
}

func TestEachReportNamesTheOneBeforeIt(t *testing.T) {
	t.Parallel()
	control := newConfigWrite(t)
	reporter := settled(t, control, using(7))
	before := control.count()
	for step := range 3 {
		expect.NoError(t, reporter.Report(t.Context(), using(revisions.Number(8+step))))
		expect.Equal(t, "calls", control.takeCalls(), []string{"PUT If-Match " + tag(before+step) + " 200"})
		expect.Equal(t, "report", control.last(t), usingText(8+step))
	}
}

// Another report or a removal is stored, so the number of this server is too old.
func TestAfterA412TheServerAsksForTheNumber(t *testing.T) {
	t.Parallel()
	control := newConfigWrite(t)
	reporter := settled(t, control, using(7))
	before := control.count()
	control.store(70, true)
	// The contract does not say if the question comes in the same round.
	if err := reporter.Report(t.Context(), using(8)); err != nil {
		expect.NoError(t, reporter.Report(t.Context(), using(8)))
	}
	want := []string{"PUT If-Match " + tag(before) + " 412", "GET 200", `PUT If-Match "70" 200`}
	expect.Equal(t, "calls", control.takeCalls(), want)
	expect.Equal(t, "report", control.last(t), usingText(8))
}

func TestAfterALostAnswerTheServerAsksForTheNumber(t *testing.T) {
	t.Parallel()
	control := newConfigWrite(t)
	reporter := settled(t, control, using(7))
	before := control.count()
	control.fail(http.MethodPut, answerLost)
	mustFail(t, "lost answer to a report", reporter.Report(t.Context(), using(8)))
	expect.Equal(t, "calls", control.takeCalls(), []string{"PUT If-Match " + tag(before) + " lost"})
	control.fail(http.MethodGet, answerLost)
	mustFail(t, "lost answer to a question", reporter.Report(t.Context(), using(8)))
	expect.Equal(t, "calls after it", control.takeCalls(), []string{"GET lost"})

	// The control plane has this state already, but the server cannot know it.
	control.fail(http.MethodPut, 0)
	control.fail(http.MethodGet, 0)
	expect.NoError(t, reporter.Report(t.Context(), using(8)))
	expect.Equal(t, "calls with good answers", control.takeCalls(), []string{"GET 200", "PUT If-Match " + tag(before+1) + " 200"})
}

func TestAfterAnyOtherAnswerTheServerTriesAgainInTheNextRound(t *testing.T) {
	t.Parallel()
	for _, status := range []int{
		http.StatusBadRequest, http.StatusRequestEntityTooLarge, http.StatusUnsupportedMediaType, http.StatusUnprocessableEntity,
		http.StatusPreconditionRequired, http.StatusInternalServerError, http.StatusServiceUnavailable,
	} {
		control := newConfigWrite(t)
		reporter := settled(t, control, using(7))
		put := "PUT If-Match " + tag(control.count())
		control.fail(http.MethodPut, status)
		for range 2 {
			mustFail(t, fmt.Sprintf("PUT gives %d", status), reporter.Report(t.Context(), using(8)))
			expect.Equal(t, "calls", control.takeCalls(), []string{fmt.Sprintf("%s %d", put, status)})
		}
		control.fail(http.MethodPut, 0)
		expect.NoError(t, reporter.Report(t.Context(), using(8)))
		expect.Equal(t, "calls after a good answer", control.takeCalls(), []string{put + " 200"})
	}

	// Without the number, no report can be correct.
	for _, status := range []int{http.StatusBadRequest, http.StatusInternalServerError, http.StatusServiceUnavailable} {
		control := newConfigWrite(t)
		reporter := newReporter(t, control)
		control.fail(http.MethodGet, status)
		for range 2 {
			mustFail(t, fmt.Sprintf("GET gives %d", status), reporter.Report(t.Context(), using(7)))
			expect.Equal(t, "calls", control.takeCalls(), []string{fmt.Sprintf("GET %d", status)})
		}
	}
}

func TestEachChangeOfTheStateIsReportedOnce(t *testing.T) {
	t.Parallel()
	control := newConfigWrite(t)
	synctest.Test(t, func(t *testing.T) {
		reporter := settled(t, control, using(7))
		refused := revisions.State{Current: 7, Refused: []revisions.RefusedRevision{{Revision: 9, Reason: revisions.InvalidContent}}, Removed: []revisions.Number{}}
		otherReason := revisions.State{Current: 7, Refused: []revisions.RefusedRevision{{Revision: 9, Reason: revisions.BaseRefused}}, Removed: []revisions.Number{}}
		removed := revisions.State{Current: 7, Refused: []revisions.RefusedRevision{}, Removed: []revisions.Number{9}}
		for _, step := range []struct {
			name  string
			state revisions.State
			want  string
		}{
			{"other revision in use", using(8), usingText(8)},
			{"older revision in use", using(7), usingText(7)},
			{"refused", refused, `{"current":7,"refused":[{"reason":"invalidContent","revision":9}],"removed":[]}`},
			{"other reason", otherReason, `{"current":7,"refused":[{"reason":"baseRefused","revision":9}],"removed":[]}`},
			{"removed", removed, `{"current":7,"refused":[],"removed":[9]}`},
			{"no settings", using(0), `{"refused":[],"removed":[]}`},
		} {
			before := control.count()
			for range 3 {
				expect.NoError(t, reporter.Report(t.Context(), step.state))
			}
			expect.Equal(t, step.name+": reports", control.count()-before, 1)
			expect.Equal(t, step.name, control.last(t), step.want)
		}
	})
}

func TestAReportIsDueAfterTenSeconds(t *testing.T) {
	t.Parallel()
	control := newConfigWrite(t)
	synctest.Test(t, func(t *testing.T) {
		reporter := settled(t, control, using(7))
		for range 3 {
			before := control.count()
			time.Sleep(10*time.Second - time.Millisecond)
			expect.NoError(t, reporter.Report(t.Context(), using(7)))
			expect.Equal(t, "reports before 10 s", control.count()-before, 0)
			time.Sleep(time.Millisecond)
			expect.NoError(t, reporter.Report(t.Context(), using(7)))
			expect.Equal(t, "reports after 10 s", control.count()-before, 1)
		}
	})
}

func TestTheServerRepeatsItsCurrentReportUntilItIsStored(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		later revisions.Number
		want  string
	}{
		"same state":        {8, usingText(8)},
		"newer state":       {9, usingText(9)},
		"last stored state": {7, usingText(7)},
	} {
		control := newConfigWrite(t)
		reporter := settled(t, control, using(7))
		before := control.count()
		control.fail(http.MethodPut, http.StatusServiceUnavailable)
		for range 3 {
			mustFail(t, name, reporter.Report(t.Context(), using(8)))
		}
		control.fail(http.MethodPut, 0)
		for range 2 {
			expect.NoError(t, reporter.Report(t.Context(), using(test.later)))
		}
		expect.Equal(t, name+": stored reports", control.count()-before, 1)
		expect.Equal(t, name, control.last(t), test.want)
	}
}

func TestFiveFaultsStopTheCallsForOneSecond(t *testing.T) {
	t.Parallel()
	control := newConfigWrite(t)
	synctest.Test(t, func(t *testing.T) {
		reporter := newReporter(t, control)
		control.fail(http.MethodGet, http.StatusServiceUnavailable)
		calls := 0
		for try := range 7 {
			mustFail(t, "no answer", reporter.Report(t.Context(), using(7)))
			calls += len(control.takeCalls())
			expect.Equal(t, "calls", calls, min(try+1, 5))
		}
		control.fail(http.MethodGet, 0)
		time.Sleep(time.Second - time.Millisecond)
		mustFail(t, "before the end of the second", reporter.Report(t.Context(), using(7)))
		expect.Equal(t, "calls before the end of the second", len(control.takeCalls()), 0)
		time.Sleep(2 * time.Millisecond)
		expect.NoError(t, reporter.Report(t.Context(), using(7)))
		expect.Equal(t, "report", control.last(t), usingText(7))
	})
}

// The next call after four faults shows if the circuit breaker counts this answer as the fifth one.
func TestTheAnswersOfANormalStepAreNoFaults(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		prepare func(t *testing.T, control *configWrite) *reports.Reporter
		method  string
		status  int
		next    string
	}{
		"404": {newReporter, http.MethodGet, http.StatusNotFound, "PUT If-None-Match * 201"},
		"412": {func(t *testing.T, control *configWrite) *reports.Reporter {
			t.Helper()
			return settled(t, control, using(7))
		}, http.MethodPut, http.StatusPreconditionFailed, "GET 200"},
	} {
		control := newConfigWrite(t)
		synctest.Test(t, func(t *testing.T) {
			reporter := test.prepare(t, control)
			control.fail(test.method, http.StatusServiceUnavailable)
			for range 4 {
				mustFail(t, name, reporter.Report(t.Context(), using(8)))
			}
			_ = control.takeCalls()
			control.fail(test.method, test.status)
			// After a 412, the question can come in the next round.
			if err := reporter.Report(t.Context(), using(8)); err != nil {
				control.fail(test.method, 0)
				expect.NoError(t, reporter.Report(t.Context(), using(8)))
			}
			calls := control.takeCalls()
			if len(calls) < 2 {
				t.Fatalf("%s: calls %q, want one more", name, calls)
			}
			expect.Equal(t, name+": next call", calls[1], test.next)
		})
	}
}

// The circuit breaker stopped the report, so the stored one is still the one that the server knows.
func TestAReportThatWasNotSentIsNotLost(t *testing.T) {
	t.Parallel()
	control := newConfigWrite(t)
	synctest.Test(t, func(t *testing.T) {
		reporter := settled(t, control, using(7))
		put := "PUT If-Match " + tag(control.count()) + " 200"
		control.fail(http.MethodPut, http.StatusServiceUnavailable)
		for range 6 {
			mustFail(t, "no answer", reporter.Report(t.Context(), using(8)))
		}
		expect.Equal(t, "calls", len(control.takeCalls()), 5)
		control.fail(http.MethodPut, 0)
		time.Sleep(time.Second + time.Millisecond)
		expect.NoError(t, reporter.Report(t.Context(), using(8)))
		expect.Equal(t, "calls after the wait", control.takeCalls(), []string{put})
	})
}

func TestAfterAnAnswerWithoutANumberTheServerAsksForIt(t *testing.T) {
	t.Parallel()
	control := newConfigWrite(t)
	reporter := settled(t, control, using(7))
	before := control.count()
	control.fail(http.MethodPut, noNumber)
	mustFail(t, "report without a number", reporter.Report(t.Context(), using(8)))
	control.fail(http.MethodGet, noNumber)
	mustFail(t, "question without a number", reporter.Report(t.Context(), using(8)))
	_ = control.takeCalls()
	control.fail(http.MethodPut, 0)
	control.fail(http.MethodGet, 0)
	expect.NoError(t, reporter.Report(t.Context(), using(8)))
	expect.Equal(t, "calls", control.takeCalls(), []string{"GET 200", "PUT If-Match " + tag(before+1) + " 200"})
}

// A fault of config-read must not stop the reports.
func TestTheReportsHaveTheirOwnCircuitBreaker(t *testing.T) {
	t.Parallel()
	control := newConfigWrite(t)
	// Nothing listens at this port, so each call is a fault.
	settings := expect.Must(revisions.NewClient("http://127.0.0.1:1"))
	reporter := newReporter(t, control)
	for range 7 {
		if _, err := settings.List(t.Context()); err == nil {
			t.Error("there is a list")
		}
	}
	expect.NoError(t, reporter.Report(t.Context(), using(7)))
	expect.Equal(t, "report", control.last(t), usingText(7))
}

// This test needs the real clock, because the false one stands still during a call.
func TestACallEndsAfterTwoSeconds(t *testing.T) {
	t.Parallel()
	control := newConfigWrite(t)
	reporter := settled(t, control, using(7))
	control.fail(http.MethodPut, noAnswer)
	began := time.Now()
	mustFail(t, "no answer", reporter.Report(t.Context(), using(8)))
	if took := time.Since(began); took < 1900*time.Millisecond || took > 4*time.Second {
		t.Errorf("the call ended after %s, want 2 s", took)
	}
	control.fail(http.MethodPut, 0)
	_ = control.takeCalls()
	expect.NoError(t, reporter.Report(t.Context(), using(8)))
	calls := control.takeCalls()
	// No answer is a lost answer.
	expect.Equal(t, "first call after it", calls[:min(len(calls), 1)], []string{"GET 200"})
	expect.Equal(t, "report", control.last(t), usingText(8))
}

func TestEachCallPassesTheTraceOn(t *testing.T) {
	t.Parallel()
	control := newConfigWrite(t)
	header := http.Header{}
	header.Set("Traceparent", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")
	header.Set("Tracestate", "vendor=value")
	trace := platform.TraceFromHeader(header)
	expect.NoError(t, newReporter(t, control).Report(platform.WithTrace(t.Context(), trace), using(7)))
	if len(control.traces) < 2 {
		t.Fatalf("%d calls, want a GET and a PUT", len(control.traces))
	}
	for i, got := range control.traces {
		expect.Equal(t, fmt.Sprintf("trace of call %d", i), platform.TraceFromHeader(got).TraceID(), trace.TraceID())
		expect.Equal(t, fmt.Sprintf("tracestate of call %d", i), got.Get("Tracestate"), "vendor=value")
	}
}

func TestWrongParametersAreRefused(t *testing.T) {
	t.Parallel()
	logger := slog.New(slog.DiscardHandler)
	client := expect.Must(reports.NewClient("http://127.0.0.1:1"))
	created := func(logger *slog.Logger, server string, client *reports.Client) func() error {
		return func() error { _, err := reports.New(logger, server, client); return err }
	}
	address := func(address string) func() error {
		return func() error { _, err := reports.NewClient(address); return err }
	}
	expect.RefuseAll(t, []expect.WrongCall{
		{Function: "NewClient", Parameter: "address", Call: address("")},
		{Function: "NewClient", Parameter: "address", Call: address("config-write:8081")},
		{Function: "New", Parameter: "logger", Call: created(nil, "mail-1", client)},
		{Function: "New", Parameter: "client", Call: created(logger, "mail-1", nil)},
	})
	long := strings.Repeat("a", 253)
	for _, name := range []string{"a", "1", "mail-1", "mail-1.example.com", long} {
		expect.NoError(t, created(logger, name, client)())
	}
	// The name goes into a path and into the database.
	for _, name := range []string{"", "Mail-1", "mail_1", "-mail", "mail-", "mail..example", ".", "..", "mail-1/x", "mail-1\n", "mail 1", "m\u00e4il", long + "a"} {
		if err := created(logger, name, client)(); err == nil {
			t.Errorf("the name %q is accepted", name)
		}
	}
}

// source is the config-read of one test.
type source struct {
	list    revisions.List
	content map[revisions.Number]string
	// away stops both answers, and contentAway only the revisions.
	away, contentAway error
}

func (s *source) List(context.Context) (revisions.List, error) { return s.list, s.away }

func (s *source) Revision(_ context.Context, number revisions.Number) ([]byte, error) {
	return []byte(s.content[number]), errors.Join(s.away, s.contentAway)
}

// publish adds a revision with correct content.
func (s *source) publish(number revisions.Number) {
	s.list.Revisions = append(s.list.Revisions, number)
	s.content[number] = fmt.Sprintf(`{"formatVersion":1,"revision":%d,"domains":[]}`, number)
}

func newSource() *source { return &source{content: map[revisions.Number]string{}} }

// withOneRevision has the applied revision 1.
func withOneRevision() *source {
	from := newSource()
	from.publish(1)
	from.list.NewestApplied = 1
	return from
}

// watched notes the time of each stored and of each failed report.
type watched struct {
	*reports.Reporter

	control        *configWrite
	stored, failed []time.Time
}

func (w *watched) Report(ctx context.Context, state revisions.State) error {
	before := w.control.count()
	err := w.Reporter.Report(ctx, state)
	if w.control.count() > before {
		w.stored = append(w.stored, time.Now())
	}
	if err != nil {
		w.failed = append(w.failed, time.Now())
	}
	return err
}

// mailServer fetches the settings and sends its reports, both in the same loop as the program.
type mailServer struct {
	settings *revisions.Revisions
	reports  *watched
}

// startServer starts with the copy in this folder.
func startServer(t *testing.T, path string, from *source, control *configWrite) *mailServer {
	t.Helper()
	folder, err := revisions.OpenFolder(path)
	expect.NoError(t, err)
	t.Cleanup(func() { _ = folder.Close() })
	sent := &watched{Reporter: newReporter(t, control), control: control}
	settings, err := revisions.Open(t.Context(), slog.New(slog.DiscardHandler), folder, from, sent)
	expect.NoError(t, err)
	return &mailServer{settings, sent}
}

func (s *mailServer) runFor(t *testing.T, duration time.Duration) {
	t.Helper()
	ctx, stop := context.WithTimeout(t.Context(), duration)
	defer stop()
	if err := s.settings.Run(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Run = %v", err)
	}
}

// expectInterval runs the server for one minute without a change. The report before this minute counts too.
func (s *mailServer) expectInterval(t *testing.T) {
	t.Helper()
	first := len(s.reports.stored) - 1
	if first < 0 {
		t.Fatal("no report is stored")
	}
	s.runFor(t, time.Minute)
	times := append(slices.Clone(s.reports.stored[first:]), time.Now())
	for i := range len(times) - 1 {
		gap := times[i+1].Sub(times[i])
		isLast := i == len(times)-2
		if gap > 11*time.Second || gap < 10*time.Second && !isLast {
			t.Errorf("%s between two reports, want 10 s to 11 s", gap)
		}
	}
}

// settleTime is enough for the first report, and for the registration.
const settleTime = 3 * time.Second

func TestWithoutAChangeAReportComesEachTenSeconds(t *testing.T) {
	t.Parallel()
	control := newConfigWrite(t)
	synctest.Test(t, func(t *testing.T) {
		s := startServer(t, t.TempDir(), withOneRevision(), control)
		s.runFor(t, settleTime)
		s.expectInterval(t)
		expect.Equal(t, "report", control.last(t), usingText(1))
	})
}

func TestTheReportComesAtTheEndOfTheRoundThatChangesTheState(t *testing.T) {
	t.Parallel()
	control := newConfigWrite(t)
	synctest.Test(t, func(t *testing.T) {
		from := withOneRevision()
		s := startServer(t, t.TempDir(), from, control)
		s.runFor(t, settleTime)
		from.publish(2)
		before := control.count()
		// Shorter than the wait for the next round.
		s.runFor(t, time.Millisecond)
		expect.Equal(t, "reports", control.count()-before, 1)
		expect.Equal(t, "report", control.last(t), usingText(2))
	})
}

func TestARoundWithoutAnAnswerOfConfigReadSendsTheReport(t *testing.T) {
	t.Parallel()
	control := newConfigWrite(t)
	synctest.Test(t, func(t *testing.T) {
		from, path := withOneRevision(), t.TempDir()
		s := startServer(t, path, from, control)
		s.runFor(t, settleTime)
		from.away = errors.New("config-read does not answer")
		s.expectInterval(t)

		// After a restart, the copy has the settings. So the first report does not wait for config-read.
		before := control.count()
		_ = control.takeCalls()
		s = startServer(t, path, from, control)
		s.runFor(t, settleTime)
		if control.count() == before {
			t.Fatal("no report after the restart")
		}
		expect.Equal(t, "calls after the restart", control.takeCalls()[:2], []string{"GET 200", "PUT If-Match " + tag(before) + " 200"})
		expect.Equal(t, "report after the restart", control.last(t), usingText(1))
		s.expectInterval(t)
	})
}

func TestARoundThatCannotWriteToTheDiskSendsTheReport(t *testing.T) {
	t.Parallel()
	control := newConfigWrite(t)
	synctest.Test(t, func(t *testing.T) {
		from, path := withOneRevision(), t.TempDir()
		s := startServer(t, path, from, control)
		s.runFor(t, settleTime)
		// A folder with the name of a file refuses each write to this file.
		for _, name := range []string{"revisions/2.json.part", "current.json.part"} {
			expect.NoError(t, os.Mkdir(filepath.Join(path, name), 0o700))
		}
		from.publish(2)
		// Three tries of the write, with their waits.
		s.runFor(t, time.Second)
		const want = `{"current":1,"refused":[{"reason":"cannotStoreRevision","revision":2}],"removed":[]}`
		expect.Equal(t, "report", control.last(t), want)
		s.expectInterval(t)
		expect.Equal(t, "last report", control.last(t), want)
	})
}

func TestAReportThatIsNotStoredMakesTheRoundAFailedOne(t *testing.T) {
	t.Parallel()
	control := newConfigWrite(t)
	synctest.Test(t, func(t *testing.T) {
		from := withOneRevision()
		s := startServer(t, t.TempDir(), from, control)
		s.runFor(t, settleTime)
		control.fail(http.MethodPut, http.StatusServiceUnavailable)
		from.publish(2)
		s.runFor(t, time.Minute)
		failed := s.reports.failed
		if len(failed) < 100 {
			t.Fatalf("%d tries in one minute, want at least 100", len(failed))
		}
		// The waits are random. In so many, the longest one is in practice always above the limit of the first one.
		longest := time.Duration(0)
		for i := range len(failed) - 1 {
			longest = max(longest, failed[i+1].Sub(failed[i]))
		}
		if first := failed[1].Sub(failed[0]); first > 250*time.Millisecond {
			t.Errorf("the first wait is %s, want 250 ms at most", first)
		}
		if longest <= 250*time.Millisecond || longest > 500*time.Millisecond {
			t.Errorf("the longest wait is %s, want 250 ms to 500 ms", longest)
		}

		// The next call of the circuit breaker comes after 1 s, and the next round after 500 ms.
		control.fail(http.MethodPut, 0)
		s.runFor(t, 2*time.Second)
		expect.Equal(t, "report after the return of config-write", control.last(t), usingText(2))
	})
}

func TestTheFirstReportComesAfterTheFirstRevision(t *testing.T) {
	t.Parallel()
	for name, prepare := range map[string]func(from *source, fault error){
		"config-read does not answer": func(from *source, fault error) { from.away = fault },
		"no revision arrives":         func(from *source, fault error) { from.contentAway = fault },
	} {
		control := newConfigWrite(t)
		synctest.Test(t, func(t *testing.T) {
			from := withOneRevision()
			prepare(from, errors.New(name))
			s := startServer(t, t.TempDir(), from, control)
			s.runFor(t, 30*time.Second)
			expect.Equal(t, name+": reports", control.count(), 0)
			prepare(from, nil)
			s.runFor(t, settleTime)
			expect.Equal(t, name+": first report", control.report(t, 0), sentReport{false, usingText(1)})
		})
	}
}

// The list names no revision that the server can use, so the server has nothing to wait for.
func TestWithoutUsableSettingsTheFirstReportHasNoRevision(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		prepare func(from *source)
		want    string
	}{
		"empty list": {func(*source) {}, `{"refused":[],"removed":[]}`},
		"refused by this server": {func(from *source) {
			from.publish(1)
			from.content[1] = "{}"
		}, `{"refused":[{"reason":"unknownFormat","revision":1}],"removed":[]}`},
		"refused by another server": {func(from *source) {
			from.publish(1)
			from.list.Refused = []revisions.Number{1}
		}, `{"refused":[],"removed":[1]}`},
	} {
		control := newConfigWrite(t)
		synctest.Test(t, func(t *testing.T) {
			from := newSource()
			test.prepare(from)
			s := startServer(t, t.TempDir(), from, control)
			s.runFor(t, settleTime)
			expect.Equal(t, name, control.report(t, 0), sentReport{false, test.want})
			s.expectInterval(t)
		})
	}
}

// The list can have a first revision since the stop, so the saved state "no revision" is no answer.
func TestAfterARestartWithoutSettingsTheFirstReportWaitsForTheList(t *testing.T) {
	t.Parallel()
	control := newConfigWrite(t)
	synctest.Test(t, func(t *testing.T) {
		from, path := newSource(), t.TempDir()
		startServer(t, path, from, control).runFor(t, settleTime)
		before := control.count()
		from.away = errors.New("config-read does not answer")
		s := startServer(t, path, from, control)
		s.runFor(t, 30*time.Second)
		expect.Equal(t, "reports without a list", control.count()-before, 0)
		from.away = nil
		from.publish(1)
		from.list.NewestApplied = 1
		s.runFor(t, settleTime)
		expect.Equal(t, "first report", control.report(t, before), sentReport{false, usingText(1)})
	})
}
