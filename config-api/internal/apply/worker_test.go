package apply_test

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/Scrollout/scrollout-f2-gateway/config-api/internal/apply"
	"github.com/Scrollout/scrollout-f2-gateway/config-api/internal/changes"
	"github.com/Scrollout/scrollout-f2-gateway/config-api/internal/changes/changestest"
	"github.com/Scrollout/scrollout-f2-gateway/config-api/internal/database/databasetest"
	"github.com/Scrollout/scrollout-f2-gateway/config-api/internal/settings"
	"github.com/Scrollout/scrollout-f2-shared/expect"
	"github.com/Scrollout/scrollout-f2-shared/postgres"
)

//go:embed testdata/report.sql
var reportSQL string

//go:embed testdata/removal.sql
var removalSQL string

// mailReport is what one mail server says about the published revisions. Each revision in it must be published.
type mailReport struct {
	// 0 if the server uses no revision yet.
	current settings.RevisionNumber
	refused map[settings.RevisionNumber]string
	removed []settings.RevisionNumber
}

// mailServerName gives mail-1 for the first server.
func mailServerName(index int) string { return fmt.Sprintf("mail-%d", index+1) }

// storeReport replaces the last report of a server. An unknown or removed server is then registered.
func storeReport(t *testing.T, opened *databasetest.Database, server string, report mailReport) {
	t.Helper()
	type refusal struct {
		Revision settings.RevisionNumber `json:"revision"`
		Reason   string                  `json:"reason"`
	}
	refusals := []refusal{}
	for revision, reason := range report.refused {
		refusals = append(refusals, refusal{revision, reason})
	}
	expect.NoError(t, opened.Run(t.Context(), databasetest.Migration, reportSQL, postgres.Values{
		"name": server, "current": int64(report.current),
		"refused": string(expect.Must(json.Marshal(refusals))),
		"removed": string(expect.Must(json.Marshal(append([]settings.RevisionNumber{}, report.removed...)))),
	}))
}

// removeServer does what the removal by an administrator does.
func removeServer(t *testing.T, opened *databasetest.Database, server string) {
	t.Helper()
	expect.NoError(t, opened.Run(t.Context(), databasetest.Migration, removalSQL, postgres.Values{"name": server}))
}

type system struct {
	database       *databasetest.Database
	reader, writer *changes.Store
	// publications reads what the mail servers can read.
	publications *apply.Store
	worker       *apply.Worker
}

func newSystem(t *testing.T) *system {
	t.Helper()
	opened := databasetest.New(t)
	reader := opened.Open(t, databasetest.Reader)
	s := &system{
		database: opened,
		reader:   expect.Must(changes.NewStore(reader)), publications: expect.Must(apply.NewStore(reader)),
		writer: expect.Must(changes.NewStore(opened.Open(t, databasetest.Writer))),
	}
	s.worker = s.newWorker(t)
	return s
}

// publisher gives the store of a worker.
func (s *system) publisher(t *testing.T) *apply.Store {
	t.Helper()
	return expect.Must(apply.NewStore(s.database.Open(t, databasetest.Worker)))
}

// add stores a new domain. Each one is built from the revision before it.
func (s *system) add(t *testing.T, name string) settings.RevisionNumber {
	t.Helper()
	change, err := s.writer.Save(t.Context(), changestest.Request(t, name, "h", 0))
	expect.NoError(t, err)
	return change.Revision
}

// work does one round of the worker with the stored reports.
func (s *system) work(t *testing.T) {
	t.Helper()
	expect.NoError(t, s.worker.Round(t.Context()))
}

// report stores the reports of mail-1, mail-2, and so on. A server can name only a published revision, so the worker publishes first.
func (s *system) report(t *testing.T, reports ...mailReport) {
	t.Helper()
	s.work(t)
	for i, report := range reports {
		storeReport(t, s.database, mailServerName(i), report)
	}
}

// round lets the worker decide with these reports.
func (s *system) round(t *testing.T, reports ...mailReport) {
	t.Helper()
	s.report(t, reports...)
	s.work(t)
}

func (s *system) list(t *testing.T) apply.PublishedList {
	t.Helper()
	list, err := s.publications.PublishedList(t.Context())
	expect.NoError(t, err)
	return list
}

func (s *system) results(t *testing.T, revisions ...settings.RevisionNumber) string {
	t.Helper()
	texts := []string{}
	for _, revision := range revisions {
		change, err := s.reader.Change(t.Context(), revision)
		expect.NoError(t, err)
		texts = append(texts, strings.TrimSpace(string(change.Result)+" "+change.Reason))
	}
	return strings.Join(texts, ", ")
}

func refuse(revisions ...settings.RevisionNumber) map[settings.RevisionNumber]string {
	refused := map[settings.RevisionNumber]string{}
	for _, revision := range revisions {
		refused[revision] = "cannotStoreRevision"
	}
	return refused
}

func TestAppliedNeedsEachServer(t *testing.T) {
	t.Parallel()
	s := newSystem(t)
	first := s.add(t, "a.example")
	s.round(t, mailReport{}, mailReport{})
	expect.Equal(t, "no server uses a revision", s.results(t, first), "waiting")
	s.round(t, mailReport{current: first}, mailReport{})
	expect.Equal(t, "only the first server uses it", s.results(t, first), "waiting")
	s.round(t, mailReport{}, mailReport{current: first})
	expect.Equal(t, "only the last server uses it", s.results(t, first), "waiting")
	s.round(t, mailReport{current: first}, mailReport{current: first})
	expect.Equal(t, "both servers use it", s.results(t, first), "applied")
}

// Without a server, "each server uses it" would be true.
func TestNoServerKeepsTheChangeWaiting(t *testing.T) {
	t.Parallel()
	s := newSystem(t)
	first := s.add(t, "a.example")
	s.work(t)
	s.work(t)
	expect.Equal(t, "the revision is published", s.list(t).Current, first)
	expect.Equal(t, "result", s.results(t, first), "waiting")
	s.round(t, mailReport{current: first})
	expect.Equal(t, "result after the first report", s.results(t, first), "applied")
}

func TestARevisionContainsEachOlderOne(t *testing.T) {
	t.Parallel()
	s := newSystem(t)
	one, two, three := s.add(t, "one.example"), s.add(t, "two.example"), s.add(t, "three.example")
	s.round(t, mailReport{current: two})
	expect.Equal(t, "the server never used the first one", s.results(t, one, three, two), "applied, waiting, applied")
}

// The next changes go to the connected servers while one server is away (FR-016).
func TestAMissingServerStopsNoPublication(t *testing.T) {
	t.Parallel()
	s := newSystem(t)
	good := s.add(t, "good.example")
	s.round(t, mailReport{current: good}, mailReport{current: good})
	one := s.add(t, "one.example")
	s.round(t, mailReport{current: one})
	two := s.add(t, "two.example")
	s.round(t, mailReport{current: two})
	expect.Equal(t, "results without the second server", s.results(t, one, two), "waiting, waiting")
	expect.Equal(t, "list", s.list(t), apply.PublishedList{
		Current: two, NewestApplied: good, Revisions: []settings.RevisionNumber{good, one, two}, Refused: []settings.RevisionNumber{},
	})
	s.round(t, mailReport{current: two}, mailReport{current: two})
	expect.Equal(t, "results after its return", s.results(t, one, two), "applied, applied")
}

// The list starts with the newest applied revision. So an older one is never "applied" while a server uses a newer one without this result (FR-017).
func TestAnOlderChangeWaitsForTheNewerOne(t *testing.T) {
	t.Parallel()
	s := newSystem(t)
	one, two, three := s.add(t, "one.example"), s.add(t, "two.example"), s.add(t, "three.example")
	ahead, behind := mailReport{current: three}, mailReport{current: two}
	for order, reports := range map[string][]mailReport{"first": {ahead, behind}, "last": {behind, ahead}} {
		s.round(t, reports...)
		expect.Equal(t, "the "+order+" server uses the newest one", s.results(t, one, two, three), "waiting, waiting, waiting")
	}
	s.round(t, ahead, ahead)
	expect.Equal(t, "both use the newest one", s.results(t, three), "applied")
	expect.Equal(t, "the older ones", s.results(t, one, two), "applied, applied")
}

func TestAnOlderChangeWaitsWhileAServerUsesAFailedOne(t *testing.T) {
	t.Parallel()
	s := newSystem(t)
	one, two, bad := s.add(t, "one.example"), s.add(t, "two.example"), s.add(t, "bad.example")
	refusing := mailReport{current: two, refused: refuse(bad)}
	s.round(t, mailReport{current: bad}, refusing)
	// One more round, because the failed change has its result now.
	s.work(t)
	expect.Equal(t, "a server still uses the failed one", s.results(t, one, two, bad), "waiting, waiting, failed cannotStoreRevision")
	s.round(t, mailReport{current: two, removed: []settings.RevisionNumber{bad}}, refusing)
	expect.Equal(t, "the server went back", s.results(t, one, bad, two), "applied, failed cannotStoreRevision, applied")
}

func TestARemovedServerNeverCounts(t *testing.T) {
	t.Parallel()
	s := newSystem(t)
	first := s.add(t, "a.example")
	s.round(t, mailReport{current: first}, mailReport{})
	expect.Equal(t, "before the removal", s.results(t, first), "waiting")
	removeServer(t, s.database, "mail-2")
	s.work(t)
	expect.Equal(t, "after the removal", s.results(t, first), "applied")

	second := s.add(t, "b.example")
	s.report(t, mailReport{current: second}, mailReport{current: first, refused: refuse(second)})
	removeServer(t, s.database, "mail-2")
	s.work(t)
	expect.Equal(t, "the removed server refused the change", s.results(t, second), "applied")

	third := s.add(t, "c.example")
	s.report(t, mailReport{current: third})
	removeServer(t, s.database, "mail-1")
	s.work(t)
	expect.Equal(t, "no server is left", s.results(t, third), "waiting")
}

// Each step of a failure with one server, as in the model RefusedBase.
func TestThreeWaitingChangesFailTogether(t *testing.T) {
	t.Parallel()
	s := newSystem(t)
	good := s.add(t, "good.example")
	s.round(t, mailReport{current: good})
	one, two, three := s.add(t, "one.example"), s.add(t, "two.example"), s.add(t, "three.example")

	s.round(t, mailReport{current: good, refused: refuse(one)})
	expect.Equal(t, "after the refusal", s.results(t, one, two, three), "waiting, waiting, waiting")
	expect.Equal(t, "the list names all three", s.list(t).Refused, []settings.RevisionNumber{one, two, three})

	// The server forgot its refusal, e.g. through a restart, and still has the files.
	s.round(t, mailReport{current: three})
	expect.Equal(t, "the server uses a refused revision", s.results(t, one, two, three),
		"waiting, waiting, waiting")

	removed := []settings.RevisionNumber{one, two, three}
	s.round(t, mailReport{current: good, removed: removed[:1]})
	expect.Equal(t, "the server still has two of them", s.results(t, one, two, three),
		"failed cannotStoreRevision, waiting, waiting")
	s.round(t, mailReport{current: good, removed: removed})
	expect.Equal(t, "all are removed", s.results(t, one, two, three), "failed cannotStoreRevision, failed baseRefused, failed baseRefused")

	next := s.add(t, "one.example")
	s.round(t, mailReport{current: next})
	expect.Equal(t, "the next change works", s.results(t, next), "applied")
}

// With two servers, nobody waits for a confirmation: the refusing server can be away for a long time after its report (FR-011).
func TestWithTwoServersARefusedChangeFailsAtOnce(t *testing.T) {
	t.Parallel()
	refusing := func(good, bad settings.RevisionNumber) mailReport {
		return mailReport{current: good, refused: refuse(bad)}
	}
	using := func(newest settings.RevisionNumber) mailReport { return mailReport{current: newest} }
	for _, order := range []string{"first", "last"} {
		_ = t.Run("the "+order+" server refuses", func(t *testing.T) {
			t.Parallel()
			s := newSystem(t)
			good := s.add(t, "good.example")
			s.round(t, mailReport{current: good}, mailReport{current: good})
			one, two, three := s.add(t, "one.example"), s.add(t, "two.example"), s.add(t, "three.example")
			reports := []mailReport{refusing(good, two), using(three)}
			if order == "last" {
				reports[0], reports[1] = reports[1], reports[0]
			}
			s.round(t, reports...)
			expect.Equal(t, "results", s.results(t, one, two, three), "waiting, failed cannotStoreRevision, failed baseRefused")
			expect.Equal(t, "refused on the list", s.list(t).Refused, []settings.RevisionNumber{two, three})
		})
	}
}

// The number of servers at the time of the decision counts, not the one at the time of the refusal.
func TestTheNumberOfServersChangesBeforeTheResult(t *testing.T) {
	t.Parallel()
	s := newSystem(t)
	good := s.add(t, "good.example")
	s.round(t, mailReport{current: good})
	one := s.add(t, "one.example")
	refusing := mailReport{current: good, refused: refuse(one)}
	s.round(t, refusing)
	expect.Equal(t, "one server", s.results(t, one), "waiting")
	s.round(t, refusing, mailReport{current: good})
	expect.Equal(t, "a second one registered", s.results(t, one), "failed cannotStoreRevision")

	two := s.add(t, "two.example")
	refusing = mailReport{current: good, refused: refuse(two)}
	s.report(t, refusing, mailReport{current: good})
	removeServer(t, s.database, "mail-2")
	s.work(t)
	expect.Equal(t, "the second one is removed before the decision", s.results(t, two), "waiting")
	s.round(t, mailReport{current: good, removed: []settings.RevisionNumber{one, two}})
	expect.Equal(t, "the only server confirmed", s.results(t, two), "failed cannotStoreRevision")
}

func TestARefusalStaysAfterTheRemovalOfItsServer(t *testing.T) {
	t.Parallel()
	s := newSystem(t)
	good := s.add(t, "good.example")
	s.round(t, mailReport{current: good})
	bad := s.add(t, "bad.example")
	s.round(t, mailReport{current: good, refused: refuse(bad), removed: []settings.RevisionNumber{}})
	storeReport(t, s.database, "mail-1", mailReport{current: good, removed: []settings.RevisionNumber{bad}})
	removeServer(t, s.database, "mail-1")
	s.work(t)
	expect.Equal(t, "no server", s.results(t, bad), "waiting")
	storeReport(t, s.database, "mail-2", mailReport{current: bad})
	s.work(t)
	expect.Equal(t, "the new server uses it", s.results(t, bad), "waiting")
	storeReport(t, s.database, "mail-2", mailReport{current: good, removed: []settings.RevisionNumber{bad}})
	s.work(t)
	expect.Equal(t, "the new server confirmed", s.results(t, bad), "failed cannotStoreRevision")
}

// A later report never changes "applied" or "failed" (FR-015).
func TestAFinalResultStays(t *testing.T) {
	t.Parallel()
	s := newSystem(t)
	good := s.add(t, "good.example")
	s.round(t, mailReport{current: good}, mailReport{current: good})
	bad := s.add(t, "bad.example")
	s.round(t, mailReport{current: good, refused: refuse(bad)}, mailReport{current: good})
	const want = "applied, failed cannotStoreRevision"
	expect.Equal(t, "results", s.results(t, good, bad), want)
	before := s.changes(t, good, bad)
	// A waiting change, so that the worker has work.
	_ = s.add(t, "next.example")
	s.round(t, mailReport{refused: refuse(good)}, mailReport{current: bad})
	expect.Equal(t, "records after other reports", s.changes(t, good, bad), before)
	expect.Equal(t, "refused on the list", s.list(t).Refused, []settings.RevisionNumber{bad})
}

//go:embed testdata/no_servers.sql
var noServers string

//go:embed testdata/servers_again.sql
var serversAgain string

// The worker publishes, and then cannot read the reports.
func TestRunContinuesAfterAFault(t *testing.T) {
	t.Parallel()
	s := newSystem(t)
	first := s.add(t, "a.example")
	s.report(t, mailReport{current: first})
	expect.NoError(t, s.database.Run(t.Context(), databasetest.Migration, noServers))
	ctx, stop := context.WithCancel(t.Context())
	log, ended := &logged{}, make(chan error, 1)
	worker := expect.Must(apply.NewWorker(slog.New(slog.NewTextHandler(log, nil)), s.publisher(t)))
	go func() { ended <- worker.Run(ctx) }()
	defer stop()
	becomesTrue(t, "a failed round is in the log", func() bool { return strings.Contains(log.String(), "the round failed") })
	expect.Equal(t, "result after the fault", s.results(t, first), "waiting")
	expect.NoError(t, s.database.Run(t.Context(), databasetest.Migration, serversAgain))
	becomesTrue(t, "the change is applied", func() bool { return s.results(t, first) == "applied" })
	stop()
	if err := <-ended; !errors.Is(err, context.Canceled) {
		t.Errorf("Run = %v", err)
	}
}

// becomesTrue ends the test if the condition is still false after 12 s.
func becomesTrue(t *testing.T, what string, isTrue func() bool) {
	t.Helper()
	for end := time.Now().Add(12 * time.Second); !isTrue(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("after 12 s, this is still false: %s", what)
		}
	}
}

func TestTheLogHasEachResultOnce(t *testing.T) {
	t.Parallel()
	for _, servers := range []int{1, 2} {
		_ = t.Run(fmt.Sprintf("servers: %d", servers), func(t *testing.T) {
			t.Parallel()
			s := newSystem(t)
			log := new(strings.Builder)
			s.worker = expect.Must(apply.NewWorker(slog.New(slog.NewTextHandler(log, nil)), s.publisher(t)))
			same := func(report mailReport) []mailReport { return []mailReport{report, report}[:servers] }
			first := s.add(t, "a.example")
			s.round(t, same(mailReport{current: first})...)
			next := s.add(t, "b.example")
			refused := mailReport{current: first, refused: refuse(next), removed: []settings.RevisionNumber{next}}
			// More rounds without a new revision than with one.
			for range 4 {
				s.round(t, same(refused)...)
			}
			expect.Equal(t, "results", s.results(t, first, next), "applied, failed cannotStoreRevision")
			for text, want := range map[string]int{"revisionsPublished": 2, "changeApplied": 1, "changeFailed": 1} {
				expect.Equal(t, text+" in the log", strings.Count(log.String(), text), want)
			}
		})
	}
}
