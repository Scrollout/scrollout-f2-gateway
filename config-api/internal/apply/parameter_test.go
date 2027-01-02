package apply_test

import (
	"log/slog"
	"testing"

	"github.com/Scrollout/scrollout-f2-gateway/config-api/internal/answers"
	"github.com/Scrollout/scrollout-f2-gateway/config-api/internal/apply"
	"github.com/Scrollout/scrollout-f2-gateway/config-api/internal/database"
	"github.com/Scrollout/scrollout-f2-shared/expect"
)

func TestWrongParametersAreRefused(t *testing.T) {
	t.Parallel()
	logger := slog.New(slog.DiscardHandler)
	// The database opens no connection before its first question. So an answer of the network shows a value that nobody refused.
	opened := expect.Must(database.Open(t.Context(), "postgres://127.0.0.1:1/settings"))
	defer opened.Close()
	store := expect.Must(apply.NewStore(opened))
	worker := func(logger *slog.Logger, store *apply.Store) func() error {
		return func() error { _, err := apply.NewWorker(logger, store); return err }
	}
	expect.RefuseAll(t, []expect.WrongCall{
		{Function: "NewWorker", Parameter: "logger", Call: worker(nil, store)},
		{Function: "NewWorker", Parameter: "store", Call: worker(logger, nil)},
		{Function: "NewStore", Parameter: "opened", Call: func() error { _, err := apply.NewStore(nil); return err }},
		{Function: "NewAPI", Parameter: "written", Call: func() error { _, err := apply.NewAPI(nil, store); return err }},
		{Function: "NewAPI", Parameter: "store", Call: func() error { _, err := apply.NewAPI(expect.Must(answers.New(logger)), nil); return err }},
		{Function: "PublishedRevision", Parameter: "number", Call: func() error { _, err := store.PublishedRevision(t.Context(), 0); return err }},
	})
}
