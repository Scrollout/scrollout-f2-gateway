package database_test

import (
	_ "embed"
	"errors"
	"io/fs"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/Scrollout/scrollout-f2-gateway/config-api/db"
	"github.com/Scrollout/scrollout-f2-gateway/config-api/internal/changes"
	"github.com/Scrollout/scrollout-f2-gateway/config-api/internal/database"
	"github.com/Scrollout/scrollout-f2-gateway/config-api/internal/database/databasetest"
	"github.com/Scrollout/scrollout-f2-shared/expect"
	"github.com/Scrollout/scrollout-f2-shared/postgres"
	"github.com/Scrollout/scrollout-f2-shared/postgrestest"
)

//go:embed testdata/state.sql
var state string

//go:embed testdata/rights.sql
var attempts string

//go:embed testdata/servers.sql
var servers string

//go:embed testdata/updated.sql
var updated string

//go:embed testdata/newer_report.sql
var newerReport string

//go:embed testdata/late_report.sql
var lateReport string

const allowed = "allowed"

func errorCode(err error) string {
	if err == nil {
		return allowed
	}
	if fault, found := errors.AsType[*pgconn.PgError](err); found {
		return fault.Code
	}
	return err.Error()
}

// tryEach runs each attempt of a test file as its own test, and gives their number.
func tryEach(t *testing.T, settings *databasetest.Database, attempts string) int {
	t.Helper()
	parts := strings.Split(attempts, "\n-- attempt: ")[1:]
	for _, part := range parts {
		title, statements, _ := strings.Cut(part, "\n")
		fields := strings.Split(title, " | ")
		role, want, name := fields[0], fields[1], fields[2]
		_ = t.Run(role+" "+name, func(t *testing.T) {
			t.Parallel()
			err := settings.Try(t.Context(), role, statements)
			if got := errorCode(err); got != want {
				t.Errorf("got %s, want %s", got, want)
			}
		})
	}
	return len(parts)
}

func TestRightsOfTheRoles(t *testing.T) {
	t.Parallel()
	settings := databasetest.New(t)
	if err := settings.Run(t.Context(), databasetest.Migration, state+servers); err != nil {
		t.Fatal(err)
	}
	if count := tryEach(t, settings, attempts); count < 160 {
		t.Errorf("only %d attempts", count)
	}
}

// A refusal from before the migration of the mail servers names no server.
func TestTheUpdateKeepsARefusalWithoutAServer(t *testing.T) {
	t.Parallel()
	old := fstest.MapFS{}
	for _, name := range []string{"00001_tables.sql", "00002_rights.sql", "00003_connect.sql"} {
		old[name] = &fstest.MapFile{Data: expect.Must(fs.ReadFile(db.Files(), name))}
	}
	settings := &databasetest.Database{Database: postgrestest.New(t, databasetest.Migration, old)}
	if err := settings.Run(t.Context(), databasetest.Migration, state); err != nil {
		t.Fatal(err)
	}
	address := settings.Address(databasetest.Migration, settings.Name())
	if err := postgres.Migrate(t.Context(), slog.New(slog.DiscardHandler), address, db.Files()); err != nil {
		t.Fatal(err)
	}
	if count := tryEach(t, settings, updated); count < 5 {
		t.Errorf("only %d attempts", count)
	}
}

// A late report can wait for the row while a newer one changes it. The rule must then compare it with the newer number.
func TestALateReportNeverReplacesANewerOneAtTheSameTime(t *testing.T) {
	t.Parallel()
	settings := databasetest.New(t)
	if err := settings.Run(t.Context(), databasetest.Migration, state+servers); err != nil {
		t.Fatal(err)
	}
	newer := make(chan error, 1)
	go func() { newer <- settings.Run(t.Context(), databasetest.Writer, newerReport) }()
	late := settings.Run(t.Context(), databasetest.Writer, lateReport)
	expect.Equal(t, "newer report", errorCode(<-newer), allowed)
	expect.Equal(t, "late report", errorCode(late), "42501")
}

// openings tries each role on one database. All other roles than the named ones get a refusal.
func openings(t *testing.T, name string, open func(role string) error, permitted ...string) {
	t.Helper()
	for _, role := range []string{"config-read", "config-write", "config-worker", "config-migrate", "admin-ui", "admin-ui-migrate", "keycloak"} {
		want := "42501"
		if slices.Contains(permitted, role) {
			want = allowed
		}
		_ = t.Run(role+" opens "+name, func(t *testing.T) {
			t.Parallel()
			if got := errorCode(open(role)); got != want {
				t.Errorf("got %s, want %s", got, want)
			}
		})
	}
}

func TestBeforeTheMigrationsOnlyTheOwnerOpensADatabase(t *testing.T) {
	t.Parallel()
	server := databasetest.New(t)
	for name, owner := range map[string]string{"settings": "config-migrate", "admin_ui": "admin-ui-migrate", "keycloak": "keycloak", "postgres": "", "template1": ""} {
		openings(t, name, func(role string) error { return server.Connect(t.Context(), role, name) }, owner)
	}
}

func TestTheMigrationsOpenTheDatabaseForTheServices(t *testing.T) {
	t.Parallel()
	settings := databasetest.New(t)
	openings(t, "its database", func(role string) error { return settings.Run(t.Context(), role, "") },
		databasetest.Reader, databasetest.Writer, databasetest.Worker, databasetest.Migration)
}

// The services can start before the first migration. Their callers must get "try again later" then.
func TestBeforeTheMigrationsTheDatabaseIsAway(t *testing.T) {
	t.Parallel()
	opened, err := database.Open(t.Context(), databasetest.New(t).Address(databasetest.Reader, "settings"))
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Close()
	reader := expect.Must(changes.NewStore(opened))
	if _, err := reader.Domains(t.Context()); !database.IsUnavailable(err) {
		t.Errorf("got %v, want an unavailable database", err)
	}
}
