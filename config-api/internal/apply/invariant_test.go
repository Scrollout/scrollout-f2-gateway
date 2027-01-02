package apply

import (
	"strings"
	"testing"

	"github.com/Scrollout/scrollout-f2-gateway/config-api/internal/settings"
	"github.com/Scrollout/scrollout-f2-shared/expect"
)

// PostgreSQL never gives these rows. If it does, no mail server may see them.
func TestARowThatCannotBeIsAFault(t *testing.T) {
	t.Parallel()
	list := func(change func(*PublishedList)) func() error {
		wrong := PublishedList{NewestApplied: 1, Revisions: []settings.RevisionNumber{1, 2, 3}, Refused: []settings.RevisionNumber{2}}
		change(&wrong)
		return wrong.check
	}
	expect.NoError(t, list(func(*PublishedList) {})())
	expect.NoError(t, list(func(l *PublishedList) { *l = PublishedList{} })())
	expect.NoError(t, Results{Applied: []settings.RevisionNumber{1}, Failed: []settings.RevisionNumber{2}}.check())
	expect.RefuseAll(t, []expect.WrongCall{
		{Function: "PublishedList", Parameter: "NewestApplied", Call: list(func(l *PublishedList) { l.NewestApplied = -1 })},
		{Function: "PublishedList", Parameter: "Revisions", Call: list(func(l *PublishedList) { l.Revisions = []settings.RevisionNumber{2, 1} })},
		// Two servers can refuse one revision. The list names it once.
		{Function: "PublishedList", Parameter: "Revisions", Call: list(func(l *PublishedList) { l.Revisions = []settings.RevisionNumber{1, 2, 2, 3} })},
		{Function: "PublishedList", Parameter: "Refused", Call: list(func(l *PublishedList) { l.Refused = []settings.RevisionNumber{2, 2} })},
		{Function: "PublishedList", Parameter: "Refused", Call: list(func(l *PublishedList) { l.Refused = []settings.RevisionNumber{4} })},
		{Function: "Results", Parameter: "Applied", Call: Results{Applied: []settings.RevisionNumber{1, 1}}.check},
		{Function: "Results", Parameter: "Failed", Call: Results{Failed: []settings.RevisionNumber{2, 1}}.check},
		{Function: "Results", Parameter: "Failed", Call: Results{Applied: []settings.RevisionNumber{1, 2}, Failed: []settings.RevisionNumber{2}}.check},
		{Function: "PublishedRevision", Parameter: "Base", Call: PublishedRevision{Number: 7, Base: 7}.check},
	})
	if err := (PublishedRevision{Number: 7, Base: 7}).check(); err != nil && strings.Contains(err.Error(), "7") {
		t.Errorf("the error has the value: %v", err)
	}
}
