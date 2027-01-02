package apply_test

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Scrollout/scrollout-f2-gateway/config-api/internal/apply"
	"github.com/Scrollout/scrollout-f2-gateway/config-api/internal/database/databasetest"
	"github.com/Scrollout/scrollout-f2-gateway/config-api/internal/settings"
	"github.com/Scrollout/scrollout-f2-shared/expect"
	"github.com/Scrollout/scrollout-f2-shared/postgres"
	"github.com/Scrollout/scrollout-f2-shared/postgrestest"
)

// PostgreSQL applies its own time limit only while it still answers (FR-051).
func TestRunContinuesAfterASilentConnection(t *testing.T) {
	t.Parallel()
	s := newSystem(t)
	proxy := postgrestest.NewProxy(t, s.database.Database)
	log := &logged{}
	worker := expect.Must(apply.NewWorker(slog.New(slog.NewTextHandler(log, nil)), s.through(t, proxy.Address)))
	ctx, stop := context.WithCancel(t.Context())
	var group sync.WaitGroup
	group.Go(func() { _ = worker.Run(ctx) })
	defer group.Wait()
	defer stop()
	becomesApplied := func(name string) {
		number := s.add(t, name)
		becomesTrue(t, "the change of "+name+" is applied", func() bool {
			s.reportAll(t, mailServer{name: "mail-1"})
			return s.results(t, number) == "applied"
		})
	}
	becomesApplied("a.example")
	proxy.Silence()
	becomesApplied("b.example")
	// smtp-access logs its rounds with the same field.
	if !regexp.MustCompile(`the round failed and starts again.* waitMs=\d+`).MatchString(log.String()) {
		t.Errorf("the log does not name the failed round with its wait: %s", log)
	}
}

// The waits add up to 2 s at most: 1 s of the circuit breaker, 0.5 s until the worker tries again and publishes, and 0.5 s until the round
// that reads the report. The other 0.5 s are for the work. FR-051 permits 5 s for all steps of a change together. The steps that are not in
// this test need at most 2.5 s of them: a mail server fetches the list in 0.5 s and loads the revision in 1 s, and the page updates in 1 s.
func TestAChangeIsFastAfterPostgreSQLReturns(t *testing.T) {
	t.Parallel()
	const outage, longest = 8 * time.Second, 2500 * time.Millisecond
	// The waits are random, so several workers show the long ones.
	for range 6 {
		_ = t.Run("worker", func(t *testing.T) {
			t.Parallel()
			s := newSystem(t)
			proxy := postgrestest.NewProxy(t, s.database.Database)
			worker := expect.Must(apply.NewWorker(slog.New(slog.DiscardHandler), s.through(t, proxy.Address)))
			ctx, stop := context.WithCancel(t.Context())
			var group sync.WaitGroup
			group.Go(func() { _ = worker.Run(ctx) })
			defer group.Wait()
			defer stop()
			proxy.Stop()
			time.Sleep(outage)
			proxy.Start()
			start := time.Now()
			number := s.add(t, "a.example")
			becomesTrue(t, "the change is applied", func() bool {
				s.reportAll(t, mailServer{name: "mail-1"})
				return s.results(t, number) == "applied"
			})
			if took := time.Since(start); took > longest {
				t.Errorf("the change took %s", took)
			}
		})
	}
}

// logged is a log that two goroutines can use.
type logged struct {
	mutex sync.Mutex
	text  strings.Builder
}

func (l *logged) Write(line []byte) (int, error) {
	l.mutex.Lock()
	defer l.mutex.Unlock()
	return l.text.Write(line)
}

func (l *logged) String() string {
	l.mutex.Lock()
	defer l.mutex.Unlock()
	return l.text.String()
}

// line is the connection of a worker to PostgreSQL. It breaks at one message, as after a crash of the worker.
type line struct {
	listener net.Listener
	server   string
	// With deliver, PostgreSQL still gets the last message, but the worker gets no answer to it.
	deliver bool

	mutex  sync.Mutex
	left   int
	broken bool
	open   []net.Conn
}

func newLine(t *testing.T, server string, messages int, deliver bool) *line {
	t.Helper()
	var config net.ListenConfig
	listener, err := config.Listen(t.Context(), "tcp", "127.0.0.1:0")
	expect.NoError(t, err)
	l := &line{listener: listener, server: server, deliver: deliver, left: messages}
	t.Cleanup(l.cut)
	go l.accept(t.Context())
	return l
}

func (l *line) accept(ctx context.Context) {
	for {
		worker, err := l.listener.Accept()
		if err != nil {
			return
		}
		var dialer net.Dialer
		database, err := dialer.DialContext(ctx, "tcp", l.server)
		if err != nil {
			_ = worker.Close()
			return
		}
		l.mutex.Lock()
		l.open = append(l.open, worker, database)
		l.mutex.Unlock()
		go func() { _, _ = io.Copy(worker, database) }()
		go l.pass(worker, database)
	}
}

// pass counts the messages of the worker. The driver writes the messages of one step at once.
func (l *line) pass(worker io.Reader, database io.Writer) {
	buffer := make([]byte, 64<<10)
	for {
		size, err := worker.Read(buffer)
		if err != nil {
			return
		}
		l.mutex.Lock()
		last := l.left == 0
		l.left--
		l.mutex.Unlock()
		if !last || l.deliver {
			_, _ = database.Write(buffer[:size])
		}
		if last {
			l.mutex.Lock()
			l.broken = true
			l.mutex.Unlock()
			l.cut()
			return
		}
	}
}

func (l *line) cut() {
	_ = l.listener.Close()
	l.mutex.Lock()
	defer l.mutex.Unlock()
	for _, connection := range l.open {
		_ = connection.Close()
	}
}

func (l *line) isBroken() bool {
	l.mutex.Lock()
	defer l.mutex.Unlock()
	return l.broken
}

// mailServer does what smtp-access does with the published list: it uses the newest revision that nobody refused,
// and names each refused one as removed. It refuses the revision bad.
type mailServer struct {
	name string
	bad  settings.RevisionNumber
}

func (m mailServer) state(list apply.PublishedList) mailReport {
	report := mailReport{removed: list.Refused}
	for _, revision := range list.Revisions {
		switch {
		case revision == m.bad:
			report.refused = refuse(revision)
		case !slices.Contains(list.Refused, revision) && len(report.refused) == 0:
			report.current = revision
		default:
			// It contains the values of the refused one.
		}
	}
	return report
}

// reportAll lets each mail server read the list and store its report.
func (s *system) reportAll(t *testing.T, servers ...mailServer) {
	t.Helper()
	list := s.list(t)
	for _, server := range servers {
		storeReport(t, s.database, server.name, server.state(list))
	}
}

// through gives the store of a worker whose connection goes through another host and port.
func (s *system) through(t *testing.T, address string) *apply.Store {
	t.Helper()
	return expect.Must(apply.NewStore(s.database.OpenThrough(t, databasetest.Worker, address)))
}

func (s *system) newWorker(t *testing.T) *apply.Worker {
	t.Helper()
	return expect.Must(apply.NewWorker(slog.New(slog.DiscardHandler), s.publisher(t)))
}

// crash lets a worker work until its connection breaks, or until it has done all rounds. It reports if the connection broke.
func (s *system) crash(t *testing.T, servers []mailServer, messages int, deliver bool) bool {
	t.Helper()
	l := newLine(t, s.database.Server(), messages, deliver)
	ctx, stop := context.WithTimeout(t.Context(), 20*time.Second)
	defer stop()
	worker := expect.Must(apply.NewWorker(slog.New(slog.DiscardHandler), s.through(t, l.listener.Addr().String())))
	for range rounds {
		s.reportAll(t, servers...)
		if err := worker.Round(ctx); err != nil {
			if !l.isBroken() {
				t.Fatalf("message %d: %v", messages, err)
			}
			return true
		}
	}
	return l.isBroken()
}

// rounds are enough for a failure with one server: publication, then refusal, then confirmation.
const rounds = 3

func (s *system) changes(t *testing.T, revisions ...settings.RevisionNumber) string {
	t.Helper()
	var all strings.Builder
	for _, revision := range revisions {
		change, err := s.reader.Change(t.Context(), revision)
		expect.NoError(t, err)
		_, _ = fmt.Fprintf(&all, "%+v\n", change)
	}
	return all.String()
}

// A worker crashes at each message to PostgreSQL, once before and once after the server got it.
// The next worker then ends each job, with the same result as without a crash (FR-031).
func TestACrashAtAnyStepLosesNoJobAndRepeatsNoEffect(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		servers int
		refuse  bool
		want    string
	}{
		"applied":                 {1, false, "applied, applied"},
		"failed with one server":  {1, true, "failed cannotStoreRevision, failed baseRefused"},
		"failed with two servers": {2, true, "failed cannotStoreRevision, failed baseRefused"},
	} {
		for _, deliver := range []bool{false, true} {
			_ = t.Run(fmt.Sprintf("%s, delivered %t", name, deliver), func(t *testing.T) {
				t.Parallel()
				s := newSystem(t)
				good := s.add(t, "good.example")
				s.round(t, slices.Repeat([]mailReport{{current: good}}, test.servers)...)
				expect.Equal(t, "result before the crashes", s.results(t, good), "applied")
				broken := true
				for messages := 0; broken; messages++ {
					// Each one is a test of its own, so its connections end with it.
					passed := t.Run(fmt.Sprintf("message %d", messages), func(t *testing.T) {
						one, two := s.add(t, fmt.Sprintf("one-%d.example", messages)), s.add(t, fmt.Sprintf("two-%d.example", messages))
						servers := []mailServer{{name: "mail-1"}, {name: "mail-2"}}[:test.servers]
						if test.refuse {
							servers[0].bad = one
						}
						broken = s.crash(t, servers, messages, deliver)
						s.resume(t, servers, test.want, good, one, two)
					})
					// After a fault, the same step would fail again without end.
					if !passed || messages == 1000 {
						t.Fatalf("stopped after %d messages", messages)
					}
					if !broken && messages < 10 {
						t.Errorf("only %d messages", messages)
					}
				}
			})
		}
	}
}

// resume lets the next worker end each job. The first revision already has its result.
func (s *system) resume(t *testing.T, servers []mailServer, want string, revisions ...settings.RevisionNumber) {
	t.Helper()
	next := s.newWorker(t)
	for range rounds {
		s.reportAll(t, servers...)
		expect.NoError(t, next.Round(t.Context()))
	}
	expect.Equal(t, "results", s.results(t, revisions[1:]...), want)
	// Also the times: no later round writes a result again.
	before := s.changes(t, revisions...)
	s.reportAll(t, servers...)
	expect.NoError(t, next.Round(t.Context()))
	expect.Equal(t, "records after one more round", s.changes(t, revisions...), before)
}

//go:embed testdata/registration.sql
var registrationSQL string

//go:embed testdata/registration_lock.sql
var registrationLockSQL string

// A stop while config-write registers a server is the longest step of a round.
func TestAStopDuringARegistrationLosesNoJob(t *testing.T) {
	t.Parallel()
	s := newSystem(t)
	first := s.add(t, "a.example")
	s.report(t, mailReport{current: first})
	isInLock := func(granted bool) func() bool {
		return func() bool {
			return s.database.Run(t.Context(), databasetest.Migration, registrationLockSQL, postgres.Values{"granted": granted}) == nil
		}
	}
	registered := make(chan error, 1)
	go func() { registered <- s.database.Run(t.Context(), databasetest.Migration, registrationSQL) }()
	becomesTrue(t, "config-write has the lock", isInLock(true))

	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	ended, worker := make(chan error, 1), s.newWorker(t)
	go func() { ended <- worker.Run(ctx) }()
	becomesTrue(t, "config-worker waits for the lock", isInLock(false))
	stop()
	if err := <-ended; !errors.Is(err, context.Canceled) {
		t.Errorf("Run = %v", err)
	}
	expect.NoError(t, <-registered)
	expect.Equal(t, "after the stop", s.results(t, first), "waiting")
	expect.NoError(t, s.newWorker(t).Round(t.Context()))
	expect.Equal(t, "after the next start", s.results(t, first), "applied")
}
