package apply

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/Scrollout/scrollout-f2-gateway/config-api/internal/apply/queries"
	"github.com/Scrollout/scrollout-f2-gateway/config-api/internal/database"
	"github.com/Scrollout/scrollout-f2-gateway/config-api/internal/settings"
	"github.com/Scrollout/scrollout-f2-shared/assert"
	"github.com/Scrollout/scrollout-f2-shared/postgres"
)

// Store keeps which revisions are published, and the result of each one.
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

// PublishedList says which revisions the mail servers may use.
type PublishedList struct {
	// 0 before the first revision.
	Current       settings.RevisionNumber
	NewestApplied settings.RevisionNumber
	// The newest applied revision and each newer published one, sorted.
	Revisions []settings.RevisionNumber
	// The revisions of this list that a mail server refused.
	Refused []settings.RevisionNumber
}

// PublishedRevision is one complete set of settings.
type PublishedRevision struct {
	Number settings.RevisionNumber
	// 0 for the first one.
	Base settings.RevisionNumber
	// A JSON array of PublishedDomain in contracts/published-revisions.tsp.
	Domains json.RawMessage
}

// PublishedList reads number and list from one moment.
func (s *Store) PublishedList(ctx context.Context) (PublishedList, error) {
	row, err := database.Ask(ctx, s.database, func(ctx context.Context, sender *postgres.Sender) (queries.PublishedListRow, error) {
		return queries.New(sender).PublishedList(ctx)
	})
	if err != nil {
		return PublishedList{}, fmt.Errorf("read the published list: %w", err)
	}
	list := PublishedList{
		Current:       optional(row.Current),
		NewestApplied: settings.RevisionNumber(row.NewestApplied),
		Revisions:     toNumbers(row.Revisions),
		Refused:       toNumbers(row.Refused),
	}
	if err := list.check(); err != nil {
		return PublishedList{}, err
	}
	return list, nil
}

// check tests what the query promises. A mail server goes back to an earlier revision if the list is wrong.
func (l PublishedList) check() error {
	isAbsent := func(number settings.RevisionNumber) bool { return !slices.Contains(l.Revisions, number) }
	return errors.Join(
		assert.Parameter("NewestApplied", l.NewestApplied >= 0, "set 0 or the number of a revision"),
		isRising("Revisions", l.Revisions),
		isRising("Refused", l.Refused),
		assert.Parameter("Refused", !slices.ContainsFunc(l.Refused, isAbsent), "use only revisions of the list"))
}

// isRising tests a list that must be sorted and have each revision once.
//
//assertions:check
func isRising(parameter string, numbers []settings.RevisionNumber) error {
	rising := slices.Compact(slices.Sorted(slices.Values(numbers)))
	return assert.Parameter(parameter, slices.Equal(numbers, rising), "sort the numbers, and use each one once")
}

// PublishedRevision never gives a revision that is not published.
func (s *Store) PublishedRevision(ctx context.Context, number settings.RevisionNumber) (PublishedRevision, error) {
	if err := settings.IsRevision("number", number); err != nil {
		return PublishedRevision{}, err
	}
	row, err := database.Ask(ctx, s.database, func(ctx context.Context, sender *postgres.Sender) (queries.Revision, error) {
		return queries.New(sender).PublishedRevision(ctx, int64(number))
	})
	if database.HasNoRow(err) {
		return PublishedRevision{}, database.ErrNotFound
	}
	if err != nil {
		return PublishedRevision{}, fmt.Errorf("read the published revision: %w", err)
	}
	revision := PublishedRevision{number, optional(row.BaseNumber), row.Content}
	if err := errors.Join(revision.check(), assert.Parameter("Number", revision.Number == number, "use the revision of the question")); err != nil {
		return PublishedRevision{}, err
	}
	return revision, nil
}

func (r PublishedRevision) check() error {
	return assert.Parameter("Base", r.Base < r.Number, "use an earlier revision")
}

// Publish makes each new revision available to the mail servers, then raises the current number.
func (s *Store) Publish(ctx context.Context) (int64, error) {
	var published int64
	err := s.database.Write(ctx, func(ctx context.Context, sender *postgres.Sender) error {
		q := queries.New(sender)
		var err error
		if published, err = q.PublishRevisions(ctx); err != nil {
			return fmt.Errorf("publish: %w", err)
		}
		raised, err := q.RaiseCurrentNumber(ctx)
		if err != nil {
			return fmt.Errorf("raise the current number: %w", err)
		}
		return assert.Parameter("raised", raised <= 1, "keep only one current number")
	})
	return published, err
}

// Waiting gives the published revisions without a result.
func (s *Store) Waiting(ctx context.Context) ([]settings.RevisionNumber, error) {
	numbers, err := database.Ask(ctx, s.database, func(ctx context.Context, sender *postgres.Sender) ([]int64, error) {
		return queries.New(sender).WaitingRevisions(ctx)
	})
	if err != nil {
		return nil, fmt.Errorf("read the waiting revisions: %w", err)
	}
	waiting := toNumbers(numbers)
	return waiting, isRising("waiting", waiting)
}

// Results are the changes that got their final result now.
type Results struct {
	Applied []settings.RevisionNumber
	Failed  []settings.RevisionNumber
}

// StoreResults decides with the last report of each registered server, in one transaction. With the same reports, a second call changes nothing.
func (s *Store) StoreResults(ctx context.Context) (Results, error) {
	var results Results
	err := s.database.Write(ctx, func(ctx context.Context, sender *postgres.Sender) error {
		q := queries.New(sender)
		// Before any read: otherwise a change could count as applied while a server with an older revision registers.
		if err := q.LockResults(ctx); err != nil {
			return fmt.Errorf("lock: %w", err)
		}
		if _, err := q.StoreRefusals(ctx); err != nil {
			return fmt.Errorf("store the refusals: %w", err)
		}
		if _, err := q.StoreRefusedBases(ctx); err != nil {
			return fmt.Errorf("store the refusals of later revisions: %w", err)
		}
		failed, err := q.StoreFailed(ctx)
		if err != nil {
			return fmt.Errorf("store the failed changes: %w", err)
		}
		// A refused revision without a result holds back each later one. So "failed" comes first.
		applied, err := q.StoreApplied(ctx)
		if err != nil {
			return fmt.Errorf("store the applied changes: %w", err)
		}
		// The answer of an INSERT has no promised order.
		slices.Sort(applied)
		slices.Sort(failed)
		results = Results{Applied: toNumbers(applied), Failed: toNumbers(failed)}
		return results.check()
	})
	return results, err
}

// check tests the results before the end of their transaction. A change has only one final result.
func (r Results) check() error {
	isApplied := func(number settings.RevisionNumber) bool { return slices.Contains(r.Applied, number) }
	return errors.Join(
		isRising("Applied", r.Applied),
		isRising("Failed", r.Failed),
		assert.Parameter("Failed", !slices.ContainsFunc(r.Failed, isApplied), "use only changes without the result applied"))
}

func optional(number *int64) settings.RevisionNumber {
	if number == nil {
		return 0
	}
	return settings.RevisionNumber(*number)
}

func toNumbers(stored []int64) []settings.RevisionNumber {
	numbers := make([]settings.RevisionNumber, 0, len(stored))
	for _, number := range stored {
		numbers = append(numbers, settings.RevisionNumber(number))
	}
	return numbers
}
