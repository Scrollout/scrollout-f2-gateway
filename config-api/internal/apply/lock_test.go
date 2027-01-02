package apply_test

import (
	_ "embed"
	"testing"

	"github.com/Scrollout/scrollout-f2-gateway/config-api/internal/apply"
	"github.com/Scrollout/scrollout-f2-gateway/config-api/internal/database/databasetest"
	"github.com/Scrollout/scrollout-f2-gateway/config-api/internal/settings"
	"github.com/Scrollout/scrollout-f2-shared/expect"
)

var (
	//go:embed testdata/lock_state.sql
	lockState string
	//go:embed testdata/lock_ready.sql
	lockReady string
	//go:embed testdata/lock_register_first.sql
	lockRegisterFirst string
	//go:embed testdata/lock_hold_result.sql
	lockHoldResult string
	//go:embed testdata/lock_register_second.sql
	lockRegisterSecond string
	//go:embed testdata/lock_applied_is_true.sql
	lockAppliedIsTrue string
	//go:embed testdata/lock_next_report.sql
	lockNextReport string
)

// lockSystem has one registered server with the newest revision, which waits for its result.
type lockSystem struct {
	database *databasetest.Database
	worker   *apply.Store
}

// lockOpen makes the database of one test, and the store with the login of config-worker.
func lockOpen(t *testing.T) lockSystem {
	t.Helper()
	opened := databasetest.New(t)
	s := lockSystem{opened, expect.Must(apply.NewStore(opened.Open(t, databasetest.Worker)))}
	s.run(t, lockState)
	return s
}

// run sends the statements in one transaction, with the login of the owner of the tables.
func (s lockSystem) run(t *testing.T, statements string) {
	t.Helper()
	expect.NoError(t, s.database.Run(t.Context(), databasetest.Migration, statements))
}

// start does the same at the same time as the next steps of the test. The function that it gives waits for the end.
func (s lockSystem) start(t *testing.T, statements string) (end func()) {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- s.database.Run(t.Context(), databasetest.Migration, statements) }()
	return func() {
		t.Helper()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
}

func (s lockSystem) storeResults(t *testing.T) []settings.RevisionNumber {
	t.Helper()
	results, err := s.worker.StoreResults(t.Context())
	if err != nil {
		t.Errorf("StoreResults = %v", err)
	}
	// No result is an empty list, also if the store gives none.
	return append([]settings.RevisionNumber{}, results.Applied...)
}

// config-worker must wait for a registration that has begun, and only then read the servers.
func TestLockAServerThatRegistersFirstCountsForTheResult(t *testing.T) {
	t.Parallel()
	s := lockOpen(t)
	registered := s.start(t, lockRegisterFirst)
	s.run(t, lockReady)
	applied := s.storeResults(t)
	registered()
	expect.Equal(t, "applied while the new server uses an older revision", applied, []settings.RevisionNumber{})
	s.run(t, lockAppliedIsTrue)

	// Only the older revision of the new server held the result back.
	s.run(t, lockNextReport)
	expect.Equal(t, "applied after the next report", s.storeResults(t), []settings.RevisionNumber{200})
}

// A registration must wait for the end of a result that has begun. It then sees the new result, and the server gets no mark.
func TestLockAServerThatRegistersSecondSeesTheResult(t *testing.T) {
	t.Parallel()
	s := lockOpen(t)
	held := s.start(t, lockHoldResult)
	s.run(t, lockReady)
	registered := s.start(t, lockRegisterSecond)
	applied := s.storeResults(t)
	held()
	registered()
	expect.Equal(t, "applied before the registration", applied, []settings.RevisionNumber{200})
	s.run(t, lockAppliedIsTrue)
}
