package revisions

import (
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Scrollout/scrollout-f2-shared/expect"
)

func TestWrongParametersAreRefused(t *testing.T) {
	t.Parallel()
	logger := slog.New(slog.DiscardHandler)
	folder := expect.Must(OpenFolder(t.TempDir()))
	defer func() { expect.NoError(t, folder.Close()) }()
	opened := func(logger *slog.Logger, folder *Folder, source Source, reporter Reporter) func() error {
		return func() error { _, err := Open(t.Context(), logger, folder, source, reporter); return err }
	}
	created := func(address string) func() error { return func() error { _, err := NewClient(address); return err } }
	expect.RefuseAll(t, []expect.WrongCall{
		{Function: "OpenFolder", Parameter: "name", Call: func() error { _, err := OpenFolder(""); return err }},
		{Function: "Open", Parameter: "logger", Call: opened(nil, folder, newSource(1), noReports{})},
		{Function: "Open", Parameter: "folder", Call: opened(logger, nil, newSource(1), noReports{})},
		{Function: "Open", Parameter: "source", Call: opened(logger, folder, nil, noReports{})},
		{Function: "Open", Parameter: "source", Call: opened(logger, folder, (*Client)(nil), noReports{})},
		{Function: "Open", Parameter: "reporter", Call: opened(logger, folder, newSource(1), nil)},
		{Function: "NewClient", Parameter: "address", Call: created("")},
		{Function: "NewClient", Parameter: "address", Call: created("config-read:8081")},
		{Function: "Revision", Parameter: "number", Call: func() error {
			_, err := expect.Must(NewClient("http://127.0.0.1:1")).Revision(t.Context(), 0)
			return err
		}},
	})
	for _, number := range []Number{0, -1} {
		if got, err := Decode(number, []byte(revision(number, 0))); err == nil {
			t.Errorf("Decode takes the number %d: %v", number, got)
		}
	}
}

// The list comes from outside, so its numbers get a check before the first use.
func TestAWrongListIsRefused(t *testing.T) {
	t.Parallel()
	for name, body := range map[string]string{
		"negative newest one": `{"newestApplied":-1,"revisions":[],"refused":[]}`,
		"revision 0":          `{"newestApplied":7,"revisions":[0,7],"refused":[]}`,
		"negative refused":    `{"newestApplied":7,"revisions":[7],"refused":[-8]}`,
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, body) }))
		list, err := expect.Must(NewClient(server.URL)).List(t.Context())
		server.Close()
		if err == nil {
			t.Errorf("%s: %v", name, list)
		}
	}
}
