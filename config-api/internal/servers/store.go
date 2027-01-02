package servers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/Scrollout/scrollout-f2-gateway/config-api/internal/database"
	"github.com/Scrollout/scrollout-f2-gateway/config-api/internal/servers/queries"
	"github.com/Scrollout/scrollout-f2-gateway/config-api/internal/settings"
	"github.com/Scrollout/scrollout-f2-shared/assert"
	"github.com/Scrollout/scrollout-f2-shared/postgres"
)

// Faults of a report that the server can correct. Each other error is internal.
var (
	ErrReportOutdated = errors.New("a newer report or a removal is stored")
	ErrNotRegistered  = errors.New("the server has a mark, but it is not registered")
	ErrNotPublished   = errors.New("a revision of the report is not published")
)

// Store keeps the last report of each mail server.
type Store struct {
	database *database.Database
}

// NewStore uses the login of the database. It decides which functions work.
func NewStore(opened *database.Database) (*Store, error) {
	if err := assert.Present("opened", opened); err != nil {
		return nil, err
	}
	return &Store{opened}, nil
}

// Refusal is a revision that a server refused.
type Refusal struct {
	Revision settings.RevisionNumber
	Reason   settings.RefusalReason
}

// Report is the complete state of one server at one time.
type Report struct {
	// The server has the mark of its registration. Without it, it asks for the registration.
	HasMark bool
	// 0 while the server has no settings that it can use.
	Current settings.RevisionNumber
	Refused []Refusal
	// The refused revisions that are no longer on the disk of the server.
	Removed []settings.RevisionNumber
}

// PutRequest states the first report of a server, or its next one.
type PutRequest struct {
	Server settings.ServerName
	// The report that this one replaces. 0 means: the name was never known.
	Replaced settings.ReportNumber
	Report   Report
}

func (r PutRequest) check() error {
	return errors.Join(
		settings.IsServer("Server", r.Server),
		assert.Parameter("Replaced", r.Replaced >= 0, "set 0 or the number of a report"))
}

// PutResult tells the server what is stored now, and if it can register with its revision.
type PutResult struct {
	Number settings.ReportNumber
	// The server was not on the server list before this report.
	IsNew bool
	// 0 before the first applied revision.
	NewestApplied  settings.RevisionNumber
	CurrentRefused bool
}

// State says which report of a server is stored.
type State struct {
	Number       settings.ReportNumber
	IsRegistered bool
}

// State gives database.ErrNotFound for a name that was never known.
func (s *Store) State(ctx context.Context, server settings.ServerName) (State, error) {
	if err := settings.IsServer("server", server); err != nil {
		return State{}, err
	}
	row, err := database.Ask(ctx, s.database, func(ctx context.Context, sender *postgres.Sender) (queries.GetServerRow, error) {
		return queries.New(sender).GetServer(ctx, server.String())
	})
	if database.HasNoRow(err) {
		return State{}, database.ErrNotFound
	}
	return State{settings.ReportNumber(row.ReportNumber), row.IsRegistered}, err
}

// Put stores the report in place of the one that it replaces, or nothing.
func (s *Store) Put(ctx context.Context, request PutRequest) (PutResult, error) {
	if err := request.check(); err != nil {
		return PutResult{}, err
	}
	var result PutResult
	err := s.database.Write(ctx, func(ctx context.Context, sender *postgres.Sender) error {
		q := queries.New(sender)
		if !request.Report.HasMark {
			// Before any read: otherwise a change could count as applied while a server with an older revision registers.
			if err := q.LockServers(ctx); err != nil {
				return fmt.Errorf("lock: %w", err)
			}
		}
		known, err := checkPrecondition(ctx, q, request)
		if err != nil {
			return err
		}
		number, err := write(ctx, q, request)
		if err != nil {
			return err
		}
		answer, err := q.ReportAnswer(ctx, optional(request.Report.Current))
		if err != nil {
			return fmt.Errorf("read the results: %w", err)
		}
		result = PutResult{Number: number, IsNew: !known.IsRegistered, CurrentRefused: answer.CurrentRefused}
		if answer.NewestApplied != nil {
			result.NewestApplied = settings.RevisionNumber(*answer.NewestApplied)
		}
		return assert.Parameter("Number", number > request.Replaced, "use a later number than the replaced report")
	})
	if err != nil {
		return PutResult{}, err
	}
	return result, nil
}

// checkPrecondition gives the state before the report, or the zero value for a new name.
// ErrReportOutdated comes first: after it, the server asks for the stored number and learns of its removal.
func checkPrecondition(ctx context.Context, q *queries.Queries, request PutRequest) (State, error) {
	row, err := q.GetServer(ctx, request.Server.String())
	if err != nil && !database.HasNoRow(err) {
		return State{}, fmt.Errorf("read the server: %w", err)
	}
	// Without a row, both values are zero.
	known := State{settings.ReportNumber(row.ReportNumber), row.IsRegistered}
	if known.Number != request.Replaced {
		return State{}, ErrReportOutdated
	}
	if request.Report.HasMark && !known.IsRegistered {
		return State{}, ErrNotRegistered
	}
	published, err := q.ArePublished(ctx, request.Report.revisions())
	if err != nil {
		return State{}, fmt.Errorf("read the published revisions: %w", err)
	}
	if !published {
		return State{}, ErrNotPublished
	}
	return known, nil
}

// revisions gives each number in the report.
func (r Report) revisions() []int64 {
	numbers := []int64{}
	if r.Current != 0 {
		numbers = append(numbers, int64(r.Current))
	}
	for _, refusal := range r.Refused {
		numbers = append(numbers, int64(refusal.Revision))
	}
	for _, revision := range r.Removed {
		numbers = append(numbers, int64(revision))
	}
	return numbers
}

func write(ctx context.Context, q *queries.Queries, request PutRequest) (settings.ReportNumber, error) {
	refusals := make([]refusedRevisionBody, len(request.Report.Refused))
	for i, refusal := range request.Report.Refused {
		refusals[i] = refusedRevisionBody{refusal.Revision, refusal.Reason.String()}
	}
	refused, refusedErr := json.Marshal(refusals)
	// The JSON of a nil list would be "null".
	removed, removedErr := json.Marshal(append([]settings.RevisionNumber{}, request.Report.Removed...))
	if err := errors.Join(refusedErr, removedErr); err != nil {
		return 0, fmt.Errorf("encode the report: %w", err)
	}
	server := queries.ServerParams{
		Name: request.Server.String(), CurrentRevision: optional(request.Report.Current), Refused: refused, RemovedRevisions: removed,
	}
	if request.Replaced == 0 {
		number, err := q.InsertServer(ctx, server)
		if err != nil {
			return 0, fmt.Errorf("insert the server: %w", err)
		}
		return settings.ReportNumber(number), nil
	}
	number, err := q.UpdateServer(ctx, queries.UpdateServerParams{
		ServerParams: server, HasMark: request.Report.HasMark, Replaced: int64(request.Replaced),
	})
	if database.HasNoRow(err) {
		return 0, ErrReportOutdated
	}
	if err != nil {
		return 0, fmt.Errorf("update the server: %w", err)
	}
	return settings.ReportNumber(number), nil
}

// optional makes nil from 0, the number of no revision.
func optional(revision settings.RevisionNumber) *int64 {
	if revision == 0 {
		return nil
	}
	number := int64(revision)
	return &number
}
