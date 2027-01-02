// Package apply gives each stored change to the mail servers, and stores its result.
//
// The mail servers report which revision they use and which ones they refused. The package decides only with these stored reports,
// so it needs no connection to a mail server.
package apply

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/Scrollout/scrollout-f2-shared/assert"
	"github.com/Scrollout/scrollout-f2-shared/platform"
	"github.com/Scrollout/scrollout-f2-shared/wait"
)

// Worker does the same steps again and again. Each step has the same effect if it runs twice,
// so the worker can stop at any time, and continues after its start.
type Worker struct {
	logger *slog.Logger
	store  *Store
}

// NewWorker prepares a worker.
func NewWorker(logger *slog.Logger, store *Store) (*Worker, error) {
	if err := errors.Join(assert.Present("logger", logger), assert.Present("store", store)); err != nil {
		return nil, err
	}
	return &Worker{logger: logger, store: store}, nil
}

// Run works until the context ends.
func (w *Worker) Run(ctx context.Context) error {
	// interval is the time between two good rounds.
	const interval = 500 * time.Millisecond
	// Not longer than the normal time: after a fault, a change still gets its result within 5 s.
	backoff := wait.Backoff{First: 250 * time.Millisecond, Max: interval}
	for {
		pause := interval
		// Each round is one trace.
		round := platform.WithTrace(ctx, platform.NewTrace())
		if err := w.Round(round); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			pause = backoff.Next()
			w.logger.WarnContext(round, "the round failed and starts again", slog.Any("error", err), slog.Int64("waitMs", pause.Milliseconds()))
		} else {
			backoff.Reset()
		}
		if err := wait.For(ctx, pause); err != nil {
			return err
		}
	}
}

// Round publishes new revisions, and stores the results that come from the reports of the mail servers.
func (w *Worker) Round(ctx context.Context) error {
	published, err := w.store.Publish(ctx)
	if err != nil {
		return err
	}
	if published > 0 {
		w.logger.InfoContext(ctx, "revisionsPublished", slog.Int64("number", published))
	}
	waiting, err := w.store.Waiting(ctx)
	if err != nil || len(waiting) == 0 {
		return err
	}
	results, err := w.store.StoreResults(ctx)
	if err != nil {
		return err
	}
	for _, revision := range results.Applied {
		w.logger.InfoContext(ctx, "changeApplied", slog.String("revision", revision.String()))
	}
	for _, revision := range results.Failed {
		w.logger.WarnContext(ctx, "changeFailed", slog.String("revision", revision.String()))
	}
	return nil
}
