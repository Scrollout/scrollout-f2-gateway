package queries_test

import (
	"context"
	"testing"

	"github.com/Scrollout/scrollout-f2-gateway/config-api/internal/database"
	"github.com/Scrollout/scrollout-f2-gateway/config-api/internal/servers/queries"
	"github.com/Scrollout/scrollout-f2-shared/expect"
	"github.com/Scrollout/scrollout-f2-shared/postgres"
)

// Each query refuses a wrong value before PostgreSQL gets it.
func TestWrongParametersAreRefused(t *testing.T) {
	t.Parallel()
	expect.RefuseAll(t, []expect.WrongCall{
		{Function: "New", Parameter: "sender", Call: func() error { _ = queries.New(nil); return nil }},
	})
	// The database opens no connection before its first query. So an answer of the network shows a value that nobody refused.
	opened := expect.Must(database.Open(t.Context(), "postgres://127.0.0.1:1/none"))
	defer opened.Close()
	q := expect.Must(database.Ask(t.Context(), opened, func(_ context.Context, sender *postgres.Sender) (*queries.Queries, error) {
		return queries.New(sender), nil
	}))
	zero := int64(0)
	good := queries.ServerParams{Name: "mail-1", Refused: []byte("[]"), RemovedRevisions: []byte("[]")}
	insert := func(change func(*queries.ServerParams)) func() error {
		return func() error {
			wrong := good
			change(&wrong)
			_, err := q.InsertServer(t.Context(), wrong)
			return err
		}
	}
	expect.RefuseAll(t, []expect.WrongCall{
		{Function: "GetServer", Parameter: "name", Call: func() error { _, err := q.GetServer(t.Context(), ""); return err }},
		{Function: "ArePublished", Parameter: "numbers", Call: func() error { _, err := q.ArePublished(t.Context(), []int64{1, 0}); return err }},
		{Function: "ReportAnswer", Parameter: "current_revision", Call: func() error { _, err := q.ReportAnswer(t.Context(), &zero); return err }},
		{Function: "InsertServer", Parameter: "name", Call: insert(func(s *queries.ServerParams) { s.Name = "" })},
		{Function: "InsertServer", Parameter: "current_revision", Call: insert(func(s *queries.ServerParams) { s.CurrentRevision = &zero })},
		{Function: "InsertServer", Parameter: "refused", Call: insert(func(s *queries.ServerParams) { s.Refused = nil })},
		{Function: "InsertServer", Parameter: "removed_revisions", Call: insert(func(s *queries.ServerParams) { s.RemovedRevisions = nil })},
		{Function: "UpdateServer", Parameter: "replaced", Call: func() error {
			_, err := q.UpdateServer(t.Context(), queries.UpdateServerParams{ServerParams: good})
			return err
		}},
	})
}
