// Package queries sends the queries of its .sql files to PostgreSQL. It has no SQL text of its own.
package queries

import (
	"context"
	"embed"

	"github.com/jackc/pgx/v5"

	"github.com/Scrollout/scrollout-f2-shared/assert"
	"github.com/Scrollout/scrollout-f2-shared/postgres"
)

// Queries has one function for each .sql file.
type Queries struct {
	sender *postgres.Sender
}

// New sends each query through the sender: to a connection of the pool, or in a transaction.
func New(sender *postgres.Sender) *Queries {
	assert.Require(assert.Present("sender", sender))
	return &Queries{sender: sender}
}

//go:embed lock_servers.sql
var lockServers embed.FS

// LockServers waits until no other registration runs and no result is stored. The lock ends with the transaction.
func (q *Queries) LockServers(ctx context.Context) error {
	_, err := q.sender.Execute(ctx, lockServers, nil)
	return err
}

//go:embed get_server.sql
var getServer embed.FS

// GetServerRow says which report of a server is stored.
type GetServerRow struct {
	ReportNumber int64
	IsRegistered bool
}

// GetServer gives the state of a known server.
func (q *Queries) GetServer(ctx context.Context, name string) (GetServerRow, error) {
	return postgres.One(ctx, q.sender, getServer, postgres.Values{"name": name}, pgx.RowToStructByName[GetServerRow])
}

//go:embed are_published.sql
var arePublished embed.FS

// ArePublished is true if each number is the one of a published revision.
func (q *Queries) ArePublished(ctx context.Context, numbers []int64) (bool, error) {
	return postgres.One(ctx, q.sender, arePublished, postgres.Values{"numbers": numbers}, pgx.RowTo[bool])
}

//go:embed insert_server.sql
var insertServer embed.FS

// ServerParams is the content of a report.
type ServerParams struct {
	Name string
	// Nil while the server uses no revision.
	CurrentRevision  *int64
	Refused          []byte
	RemovedRevisions []byte
}

func (s ServerParams) values() postgres.Values {
	return postgres.Values{"name": s.Name, "current_revision": s.CurrentRevision, "refused": s.Refused, "removed_revisions": s.RemovedRevisions}
}

// InsertServer adds a server, and gives the number of its first report.
func (q *Queries) InsertServer(ctx context.Context, server ServerParams) (int64, error) {
	return postgres.One(ctx, q.sender, insertServer, server.values(), pgx.RowTo[int64])
}

//go:embed update_server.sql
var updateServer embed.FS

// UpdateServerParams is a report that replaces the one with this number.
type UpdateServerParams struct {
	ServerParams

	HasMark  bool
	Replaced int64
}

// UpdateServer gives the number of the new report. It finds no row if another report or a removal came first.
func (q *Queries) UpdateServer(ctx context.Context, server UpdateServerParams) (int64, error) {
	values := server.values()
	values["has_mark"], values["replaced"] = server.HasMark, server.Replaced
	return postgres.One(ctx, q.sender, updateServer, values, pgx.RowTo[int64])
}

//go:embed report_answer.sql
var reportAnswer embed.FS

// ReportAnswerRow tells a server if it can register with its revision.
type ReportAnswerRow struct {
	// Nil before the first applied revision.
	NewestApplied  *int64
	CurrentRefused bool
}

// ReportAnswer reads the results of the changes and the refusals of this revision, if there is one.
func (q *Queries) ReportAnswer(ctx context.Context, currentRevision *int64) (ReportAnswerRow, error) {
	return postgres.One(ctx, q.sender, reportAnswer, postgres.Values{"current_revision": currentRevision}, pgx.RowToStructByName[ReportAnswerRow])
}
