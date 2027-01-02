package queries

import (
	"context"
	"embed"

	"github.com/jackc/pgx/v5"

	"github.com/Scrollout/scrollout-f2-shared/postgres"
)

//go:embed publish_revisions.sql
var publishRevisions embed.FS

// PublishRevisions gives the number of new publications.
func (q *Queries) PublishRevisions(ctx context.Context) (int64, error) {
	return q.sender.Execute(ctx, publishRevisions, nil)
}

//go:embed raise_current_number.sql
var raiseCurrentNumber embed.FS

// RaiseCurrentNumber sets the current number to the newest published one.
func (q *Queries) RaiseCurrentNumber(ctx context.Context) (int64, error) {
	return q.sender.Execute(ctx, raiseCurrentNumber, nil)
}

//go:embed waiting_revisions.sql
var waitingRevisions embed.FS

// WaitingRevisions gives each published revision without a result, the oldest first.
func (q *Queries) WaitingRevisions(ctx context.Context) ([]int64, error) {
	return postgres.Many(ctx, q.sender, waitingRevisions, nil, pgx.RowTo[int64])
}

//go:embed lock_results.sql
var lockResults embed.FS

// LockResults waits until no registration of a server runs. The lock ends with the transaction.
func (q *Queries) LockResults(ctx context.Context) error {
	_, err := q.sender.Execute(ctx, lockResults, nil)
	return err
}

//go:embed store_refusals.sql
var storeRefusals embed.FS

// StoreRefusals keeps the first reason of each server for a revision without a result.
func (q *Queries) StoreRefusals(ctx context.Context) (int64, error) {
	return q.sender.Execute(ctx, storeRefusals, nil)
}

//go:embed store_refused_bases.sql
var storeRefusedBases embed.FS

// StoreRefusedBases also refuses each waiting revision that was built from a refused one.
func (q *Queries) StoreRefusedBases(ctx context.Context) (int64, error) {
	return q.sender.Execute(ctx, storeRefusedBases, nil)
}

//go:embed store_failed.sql
var storeFailed embed.FS

// StoreFailed gives the refused revisions that failed now.
func (q *Queries) StoreFailed(ctx context.Context) ([]int64, error) {
	return postgres.Many(ctx, q.sender, storeFailed, nil, pgx.RowTo[int64])
}

//go:embed store_applied.sql
var storeApplied embed.FS

// StoreApplied gives the revisions that each registered server uses now.
func (q *Queries) StoreApplied(ctx context.Context) ([]int64, error) {
	return postgres.Many(ctx, q.sender, storeApplied, nil, pgx.RowTo[int64])
}
