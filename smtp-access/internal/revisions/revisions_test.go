package revisions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Scrollout/scrollout-f2-shared/expect"
)

// source is the control plane of one test.
type source struct {
	list    List
	content map[Number]string
	away    error
	// Only the content is away, not the list.
	revisionAway error
	fetched      []Number
}

func (s *source) List(context.Context) (List, error) { return s.list, s.away }

func (s *source) Revision(_ context.Context, number Number) ([]byte, error) {
	s.fetched = append(s.fetched, number)
	return []byte(s.content[number]), errors.Join(s.away, s.revisionAway)
}

// noReports is a control plane that takes each report.
type noReports struct{}

func (noReports) Report(context.Context, State) error { return nil }

func revision(number, base Number) string {
	baseText := ""
	if base != 0 {
		baseText = fmt.Sprintf(`"baseRevision":%d,`, base)
	}
	return fmt.Sprintf(`{"formatVersion":1,"revision":%d,%s"domains":[{"domain":"d%d.example","nextHop":{"host":"h","port":25},"spamLevel":5}]}`, number, baseText, number)
}

// newSource has the applied revision 1, and each newer one is built from the one before it.
func newSource(last Number) *source {
	s := &source{list: List{NewestApplied: 1}, content: map[Number]string{}}
	for number := Number(1); number <= last; number++ {
		s.list.Revisions = append(s.list.Revisions, number)
		s.content[number] = revision(number, number-1)
	}
	return s
}

type server struct {
	*Revisions
	folder *Folder
	path   string
	source *source
}

func start(t *testing.T, path string, from *source) *server {
	t.Helper()
	folder, err := OpenFolder(path)
	expect.NoError(t, err)
	t.Cleanup(func() { _ = folder.Close() })
	revisions, err := Open(t.Context(), slog.New(slog.DiscardHandler), folder, from, noReports{})
	expect.NoError(t, err)
	return &server{revisions, folder, path, from}
}

func (s *server) restart(t *testing.T) *server {
	t.Helper()
	return start(t, s.path, s.source)
}

func (s *server) round(t *testing.T) {
	t.Helper()
	expect.NoError(t, s.Round(t.Context()))
}

func (s *server) expect(t *testing.T, name string, current Number, refused, removed []Number) {
	t.Helper()
	state := s.State()
	got := []Number{}
	for _, one := range state.Refused {
		got = append(got, one.Revision)
	}
	if state.Current != current || !slices.Equal(got, refused) || !slices.Equal(state.Removed, removed) {
		t.Errorf("%s: %+v, want current %d, refused %v, removed %v", name, state, current, refused, removed)
	}
}

func (s *server) filesOnDisk(t *testing.T) string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(s.path, revisionFolder))
	expect.NoError(t, err)
	names := []string{}
	for _, entry := range entries {
		names = append(names, strings.TrimSuffix(entry.Name(), ".json"))
	}
	return strings.Join(names, " ")
}

func TestTheNewestRevisionIsInUseAlsoAfterAStartWithoutTheControlPlane(t *testing.T) {
	t.Parallel()
	s := start(t, t.TempDir(), newSource(3))
	s.expect(t, "before the first round", 0, nil, nil)
	if s.Current() != nil {
		t.Error("there are settings before the first round")
	}
	s.round(t)
	s.expect(t, "after it", 3, nil, nil)
	s.source.away = errors.New("away")
	again := s.restart(t)
	again.expect(t, "after the start", 3, nil, nil)
	if err := again.Round(t.Context()); !errors.Is(err, s.source.away) {
		t.Errorf("Round = %v", err)
	}
	again.expect(t, "after a round without an answer", 3, nil, nil)
	if _, found := again.Current().Domain(DomainName{"d3.example"}); !found {
		t.Error("the revision has lost its domain")
	}
	if !slices.Equal(s.source.fetched, []Number{1, 2, 3}) {
		t.Errorf("fetched %v", s.source.fetched)
	}
}

func TestARevisionWithWrongContentIsRefusedAndAlsoTheNextOnes(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		for name, test := range map[string]struct {
			content string
			reason  Reason
		}{
			"no JSON":          {`<html>`, InvalidContent},
			"newer format":     {`{"formatVersion":2,"revision":2}`, UnknownFormat},
			"text after it":    {revision(2, 1) + " x", InvalidContent},
			"other number":     {revision(3, 1), InvalidContent},
			"built from later": {revision(2, 5), InvalidContent},
			"unknown level":    {strings.Replace(revision(2, 1), `"spamLevel":5`, `"spamLevel":6`, 1), InvalidContent},
			"no port":          {strings.Replace(revision(2, 1), `25`, `0`, 1), InvalidContent},
			"dangerous host":   {strings.Replace(revision(2, 1), `"h"`, `"h]:25 x"`, 1), InvalidContent},
			"dangerous domain": {strings.Replace(revision(2, 1), `d2.example`, `d2.example\n`, 1), InvalidContent},
			"a domain twice":   {strings.Replace(revision(2, 1), `[{`, `[{"domain":"d2.example","nextHop":{"host":"h","port":25},"spamLevel":5},{`, 1), InvalidContent},
		} {
			from := newSource(4)
			from.content[2] = test.content
			s := start(t, t.TempDir(), from)
			s.round(t)
			want := State{1, []RefusedRevision{{2, test.reason}, {3, BaseRefused}, {4, BaseRefused}}, []Number{}}
			expect.Equal(t, name, s.State(), want)
			s = s.restart(t)
			expect.Equal(t, name+", after a restart", s.State(), want)
			s.round(t)
			expect.Equal(t, name+", after the next round", s.State(), want)
			// Three tries for the wrong content, and none after the restart.
			expect.Equal(t, name+": fetched", from.fetched, []Number{1, 2, 2, 2, 3, 4})
		}
	})
}

func TestTheServerLeavesAndRemovesRefusedRevisions(t *testing.T) {
	t.Parallel()
	s := start(t, t.TempDir(), newSource(3))
	s.round(t)
	message := s.Get(2)
	s.source.list.Refused = []Number{2, 3}
	s.folder.do = steps(func(step string) error {
		if step == "remove" {
			return errors.New("the disk takes no change")
		}
		return nil
	})
	if err := s.Round(t.Context()); err == nil {
		t.Error("no error without a removal")
	}
	s.expect(t, "the files are still there", 1, nil, nil)
	s.folder.do = work
	s.round(t)
	s.expect(t, "after the removal", 1, nil, []Number{2, 3})
	if files := s.filesOnDisk(t); files != "1" {
		t.Errorf("files %q", files)
	}
	if message == nil || s.Get(2) != nil || s.Get(1) == nil {
		t.Error("Get gives a removed revision, or not the one in use")
	}
	s = s.restart(t)
	s.expect(t, "after a restart", 1, nil, []Number{2, 3})

	// A new change is built from the newest one that has not failed.
	s.source.list.Revisions = append(s.source.list.Revisions, 4)
	s.source.content[4] = revision(4, 1)
	s.round(t)
	s.expect(t, "after the next change", 4, nil, []Number{2, 3})
}

// The first change of a new system can fail too. Then there is nothing to go back to.
func TestTheOnlyRevisionIsRefused(t *testing.T) {
	t.Parallel()
	from := newSource(1)
	from.list.NewestApplied = 0
	s := start(t, t.TempDir(), from)
	s.round(t)
	s.expect(t, "in use", 1, nil, nil)
	from.list.Refused = []Number{1}
	s.round(t)
	s.expect(t, "refused", 0, nil, []Number{1})
	if s.Current() != nil {
		t.Error("the refused revision is still in use")
	}
}

func TestTheNewestAppliedRevisionIsNeverRefused(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		from := newSource(2)
		s := start(t, t.TempDir(), from)
		s.folder.do = steps(func(string) error { return errors.New("the disk is full") })
		if err := s.Round(t.Context()); err == nil {
			t.Error("no error without the newest applied revision")
		}
		s.expect(t, "the disk is full", 0, nil, nil)
		s.folder.do = work
		s.round(t)
		s.expect(t, "the disk has space again", 2, nil, nil)

		// This server refused 3, but it became applied, e.g. through an answer from before a restart.
		from.list.Revisions = append(from.list.Revisions, 3)
		from.content[3] = "{}"
		s.round(t)
		s.expect(t, "3 is refused", 2, []Number{3}, nil)
		from.content[3] = revision(3, 2)
		from.list = List{NewestApplied: 3, Revisions: []Number{3}}
		s.round(t)
		s.expect(t, "3 is applied", 3, nil, nil)
	})
}

// The next round repeats the load of the newest applied revision, so one round tries only once.
func TestOnlyOneLayerRepeatsALoad(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		from := newSource(2)
		s := start(t, t.TempDir(), from)
		s.folder.do = steps(func(string) error { return errors.New("the disk is full") })
		began := time.Now()
		for range 2 {
			if err := s.Round(t.Context()); err == nil {
				t.Error("no error without the newest applied revision")
			}
		}
		expect.Equal(t, "waits in two rounds", time.Since(began), time.Duration(0))
	})
}

// damage changes one character, so the checksum is wrong.
func (s *server) damage(t *testing.T, name string) {
	t.Helper()
	file := filepath.Join(s.path, name)
	content, err := os.ReadFile(file) //nolint:gosec // A file of this test.
	expect.NoError(t, err)
	content[len(content)-4] ^= 1
	expect.NoError(t, os.WriteFile(file, content, 0o600)) //nolint:gosec // A file of this test.
}

func TestADamagedFileCountsAsAbsent(t *testing.T) {
	t.Parallel()
	s := start(t, t.TempDir(), newSource(3))
	s.round(t)
	s.damage(t, revisionFile(3))
	expect.NoError(t, os.WriteFile(filepath.Join(s.path, revisionFolder, "9.json.part"), []byte("{"), 0o600))
	s = s.restart(t)
	s.expect(t, "with a damaged file", 0, nil, nil)
	s.round(t)
	s.expect(t, "after a round", 3, nil, nil)
	if files := s.filesOnDisk(t); files != "1 2 3" {
		t.Errorf("files %q", files)
	}
}

// Without the control plane, a start uses only settings that are not older than the ones before it.
func TestAStartUsesNoOlderSettings(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		damaged []string
		want    Number
	}{
		"no damage":                           {nil, 3},
		"an older revision":                   {[]string{revisionFile(1)}, 3},
		"the revision in use":                 {[]string{revisionFile(3)}, 0},
		"current.json":                        {[]string{stateFile}, 0},
		"current.json and the one in use":     {[]string{stateFile, revisionFile(3)}, 0},
		"each revision, but current.json not": {[]string{revisionFile(1), revisionFile(2), revisionFile(3)}, 0},
	} {
		s := start(t, t.TempDir(), newSource(3))
		s.round(t)
		for _, file := range test.damaged {
			s.damage(t, file)
		}
		away := errors.New("away")
		absent := slices.Contains(test.damaged, revisionFile(3))
		// First the control plane is away. Then it gives the list, but no revision.
		for step, fail := range []func(){
			func() { s.source.away = away },
			func() { s.source.away, s.source.revisionAway = nil, away },
		} {
			fail()
			s = s.restart(t)
			s.expect(t, fmt.Sprintf("%s, start %d", name, step), test.want, nil, nil)
			if err := s.Round(t.Context()); absent && !errors.Is(err, away) {
				t.Errorf("%s: Round = %v", name, err)
			}
			if absent {
				// The round is not complete, so the next start still does not use older settings.
				s = s.restart(t)
				s.expect(t, fmt.Sprintf("%s, after an incomplete round %d", name, step), 0, nil, nil)
			}
		}
		s.source.away, s.source.revisionAway = nil, nil
		s.round(t)
		s.expect(t, name+", with the control plane", 3, nil, nil)
		s = s.restart(t)
		s.expect(t, name+", next start", 3, nil, nil)
	}
}

// A lost current.json is the same as a damaged one.
func TestAStartWithoutCurrentJSONWaitsForACompleteRound(t *testing.T) {
	t.Parallel()
	s := start(t, t.TempDir(), newSource(3))
	s.round(t)
	expect.NoError(t, os.Remove(filepath.Join(s.path, stateFile)))
	s = s.restart(t)
	s.expect(t, "after the start", 0, nil, nil)
	s.round(t)
	s.expect(t, "after a round", 3, nil, nil)
}

// The process stopped before it wrote the number of a newer revision.
func TestAStartUsesANewerCompleteRevision(t *testing.T) {
	t.Parallel()
	from := newSource(2)
	s := start(t, t.TempDir(), from)
	s.round(t)
	*from = *newSource(3)
	writes := 0
	s.folder.do = steps(func(step string) error {
		if step == "write" {
			writes++
		}
		if writes > 1 {
			return errStopped
		}
		return nil
	})
	if err := s.Round(t.Context()); !errors.Is(err, errStopped) {
		t.Errorf("Round = %v", err)
	}
	s.expect(t, "mail uses 3 without the number on the disk", 3, nil, nil)
	from.away = errors.New("away")
	s.damage(t, revisionFile(2))
	s.restart(t).expect(t, "3 is complete, and current.json has 2", 3, nil, nil)
}

// Without this order, a stop between both steps leaves no settings.
func TestARefusedRevisionStaysUntilCurrentJSONHasTheOlderNumber(t *testing.T) {
	t.Parallel()
	s := start(t, t.TempDir(), newSource(3))
	s.round(t)
	s.source.list.Refused = []Number{3}
	full := errors.New("the disk takes no change")
	s.folder.do = steps(func(step string) error {
		if step == "write" {
			return full
		}
		return nil
	})
	if err := s.Round(t.Context()); !errors.Is(err, full) {
		t.Errorf("Round = %v", err)
	}
	s.expect(t, "current.json is not written", 2, nil, nil)
	if files := s.filesOnDisk(t); files != "1 2 3" {
		t.Errorf("files %q", files)
	}
	s.folder.do = steps(func(step string) error {
		if step == "remove" {
			return errStopped
		}
		return nil
	})
	if err := s.Round(t.Context()); !errors.Is(err, errStopped) {
		t.Errorf("Round = %v", err)
	}
	s.source.away = errors.New("away")
	s = s.restart(t)
	s.expect(t, "after a stop between both steps", 2, nil, nil)
	s.source.away = nil
	s.round(t)
	s.expect(t, "after the removal", 2, nil, []Number{3})
}

// The rename worked and its sync did not, so the file can have the new content. Then the content from before is needed again.
func TestAfterAFailedWriteCurrentJSONIsWrittenAlsoWithItsEarlierContent(t *testing.T) {
	t.Parallel()
	s := start(t, t.TempDir(), newSource(1))
	s.round(t)
	s.source.list.Refused = []Number{9}
	s.folder.do = steps(func(step string) error {
		if step == "sync" {
			return errStopped
		}
		return nil
	})
	if err := s.Round(t.Context()); !errors.Is(err, errStopped) {
		t.Errorf("Round = %v", err)
	}
	s.folder.do = work
	s.source.list.Refused = nil
	s.round(t)
	s.restart(t).expect(t, "after a restart", 1, nil, nil)
}

// Each series has three failed writes and a good one. Then the list changes, so the next round starts a new series.
func TestTheWaitsAfterAFailedWriteOfCurrentJSONGrow(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		const series, writes = 50, 4
		log := new(strings.Builder)
		s := start(t, t.TempDir(), newSource(1))
		s.round(t)
		s.logger = slog.New(slog.NewTextHandler(log, nil))
		s.source.list.Refused = []Number{100}
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		var times []time.Time
		s.folder.do = steps(func(step string) error {
			if step != "write" {
				return nil
			}
			times = append(times, time.Now())
			if len(times)%writes != 0 {
				return errors.New("the disk is full")
			}
			s.source.list.Refused = []Number{Number(100 + len(times))}
			if len(times) == series*writes {
				stop()
			}
			return nil
		})
		if err := s.Run(ctx); !errors.Is(err, context.Canceled) {
			t.Errorf("Run = %v", err)
		}

		// The waits are random. In 50 series, the longest one at each place is in practice always above the limit before it.
		waits := make([][]time.Duration, writes)
		for i := range len(times) - 1 {
			waits[i%writes] = append(waits[i%writes], times[i+1].Sub(times[i]))
		}
		for place, limit := range []struct{ above, atMost time.Duration }{
			{0, 250 * time.Millisecond},
			{250 * time.Millisecond, 500 * time.Millisecond},
			{250 * time.Millisecond, 500 * time.Millisecond},
		} {
			if longest := slices.Max(waits[place]); longest <= limit.above || longest > limit.atMost {
				t.Errorf("the longest wait after failed write %d is %v, want more than %v and at most %v", place+1, longest, limit.above, limit.atMost)
			}
		}
		good := waits[writes-1]
		expect.Equal(t, "shortest and longest wait after a good write", []time.Duration{slices.Min(good), slices.Max(good)},
			[]time.Duration{500 * time.Millisecond, 500 * time.Millisecond})
		expect.Equal(t, "errors in the log", strings.Count(log.String(), "level=ERROR"), series)
		expect.Equal(t, "failed rounds in the log", strings.Count(log.String(), "the round failed"), series*(writes-1))
	})
}

// A full disk must not keep a refused revision for ever, so nothing waits for a number that does not exist.
func TestWithoutSettingsARefusedRevisionIsRemovedAtOnce(t *testing.T) {
	t.Parallel()
	s := start(t, t.TempDir(), newSource(3))
	s.round(t)
	s.damage(t, stateFile)
	s.source.list.Refused = []Number{3}
	expect.NoError(t, os.Remove(filepath.Join(s.path, revisionFile(1))))
	s.source.revisionAway = errors.New("away")
	s = s.restart(t)
	if err := s.Round(t.Context()); !errors.Is(err, s.source.revisionAway) {
		t.Errorf("Round = %v", err)
	}
	s.expect(t, "the round is not complete", 0, nil, []Number{3})
	s.source.revisionAway = nil
	s.round(t)
	s.expect(t, "after a complete round", 2, nil, []Number{3})
}

func TestOldRevisionsStayWhileAMessageCanUseThem(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s := start(t, t.TempDir(), newSource(3))
		s.round(t)
		s.source.list = List{NewestApplied: 3, Revisions: []Number{3}}
		s.round(t)
		time.Sleep(10 * time.Minute)
		s.round(t)
		if s.Get(1) == nil || s.Get(2) == nil {
			t.Error("a message has lost its revision")
		}
		time.Sleep(time.Second)
		s.round(t)
		if files := s.filesOnDisk(t); files != "3" || s.Get(2) != nil {
			t.Errorf("files %q", files)
		}
	})
}

// steps calls check before each step on the disk. An error stops the step.
func steps(check func(step string) error) func(string, func() error) error {
	return func(step string, action func() error) error {
		if err := check(step); err != nil {
			return err
		}
		return action()
	}
}

var errStopped = errors.New("the process stopped")

// stopAt lets the disk do n steps, and then none.
func (s *server) stopAt(n int) (stopped *bool) {
	stopped = new(bool)
	s.folder.do = steps(func(string) error {
		if n == 0 {
			*stopped = true
			return errStopped
		}
		n--
		return nil
	})
	return stopped
}

// The process stops before each step on the disk, once. After its start, it reaches the same state as without a stop.
func TestAStopBeforeAnyStepDoesNoHarm(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		scenes := map[string]struct {
			change func(from *source)
			want   State
		}{
			"two new revisions": {
				func(from *source) { *from = *newSource(4) },
				State{4, []RefusedRevision{}, []Number{}},
			},
			"a refused base": {
				func(from *source) { *from = *newSource(4); from.content[3] = `{"formatVersion":1}` },
				State{2, []RefusedRevision{{3, InvalidContent}, {4, BaseRefused}}, []Number{}},
			},
			"the list refuses the one in use": {
				func(from *source) { from.list.Refused = []Number{2} },
				State{1, []RefusedRevision{}, []Number{2}},
			},
			"a new applied one": {
				func(from *source) { *from = *newSource(3); from.list = List{NewestApplied: 3, Revisions: []Number{3}} },
				State{3, []RefusedRevision{}, []Number{}},
			},
		}
		for name, scene := range scenes {
			steps := 0
			for stopBefore(t, fmt.Sprintf("%s, step %d", name, steps), steps, scene.change, scene.want) {
				steps++
			}
			if steps < 3 {
				t.Errorf("%s: only %d steps", name, steps)
			}
		}
	})
}

// stopBefore says if there was such a step.
func stopBefore(t *testing.T, what string, step int, change func(from *source), want State) bool {
	t.Helper()
	from := newSource(2)
	s := start(t, t.TempDir(), from)
	s.round(t)
	change(from)
	stopped := s.stopAt(step)
	_ = s.Round(t.Context())
	// A confirmed revision has no file, so no later start can use it.
	for _, removed := range s.State().Removed {
		if slices.Contains(strings.Fields(s.filesOnDisk(t)), removed.String()) {
			t.Errorf("%s: %d is confirmed and on the disk", what, removed)
		}
	}
	s = s.restart(t)
	if s.Current() == nil {
		t.Errorf("%s: no settings after the start", what)
	}
	s.round(t)
	if got := s.State(); !reflect.DeepEqual(got, want) {
		t.Errorf("%s: %+v, want %+v", what, got, want)
	}
	return *stopped
}

// The process stops after the rename and before the sync. After its start, it uses this revision, so a power failure must not take it away.
func TestARevisionInUseAfterAStartStaysAfterAPowerFailure(t *testing.T) {
	t.Parallel()
	from := newSource(1)
	s := start(t, t.TempDir(), from)
	s.round(t)
	*from = *newSource(2)
	stopped := false
	s.folder.do = steps(func(step string) error {
		stopped = stopped || step == "sync"
		if stopped {
			return errStopped
		}
		return nil
	})
	_ = s.Round(t.Context())
	if err := onAPipe(t, "a").syncFolder("a"); !errors.Is(err, syscall.EINVAL) {
		t.Fatalf("the step \"sync\" does not sync: %v", err)
	}
	if files := s.filesOnDisk(t); !stopped || files != "1 2" {
		t.Fatalf("stopped %t, files %q", stopped, files)
	}

	folder, err := OpenFolder(s.path)
	expect.NoError(t, err)
	t.Cleanup(func() { _ = folder.Close() })
	durable := "1"
	folder.do = steps(func(step string) error {
		if step == "sync" {
			durable = s.filesOnDisk(t)
		}
		return nil
	})
	again, err := Open(t.Context(), slog.New(slog.DiscardHandler), folder, from, noReports{})
	expect.NoError(t, err)
	used := again.State().Current

	for name := range strings.FieldsSeq(s.filesOnDisk(t)) {
		if !slices.Contains(strings.Fields(durable), name) {
			expect.NoError(t, os.Remove(filepath.Join(s.path, revisionFolder, name+".json")))
		}
	}
	s.restart(t).expect(t, "after the power failure", used, nil, nil)
}

// returning answers the calls of the client as config-read does, but only from this time on.
type returning struct {
	*source
	at time.Time
}

func (r returning) RoundTrip(request *http.Request) (*http.Response, error) {
	if time.Now().Before(r.at) {
		return nil, errors.New("away")
	}
	answer := httptest.NewRecorder()
	if number, found := strings.CutPrefix(request.URL.Path, "/publishedRevisions/"); found {
		_, _ = answer.WriteString(r.content[Number(number[0]-'0')])
	} else if err := json.NewEncoder(answer).Encode(r.list); err != nil {
		return nil, err
	}
	return answer.Result(), nil
}

// PostgreSQL was away, so config-read gave no list for a long time. FR-051 permits 5 s for all steps of a change together.
// The wait of the circuit breaker and the wait of the round add up: 1 s each at most.
func TestTheServerAsksSoonAfterTheControlPlaneReturns(t *testing.T) {
	t.Parallel()
	for range 50 {
		synctest.Test(t, func(t *testing.T) {
			folder, err := OpenFolder(t.TempDir())
			expect.NoError(t, err)
			defer func() { _ = folder.Close() }()
			client := expect.Must(NewClient("http://config-read.example"))
			client.http.Transport = returning{newSource(1), time.Now().Add(time.Minute)}
			s, err := Open(t.Context(), slog.New(slog.DiscardHandler), folder, client, noReports{})
			expect.NoError(t, err)
			ctx, stop := context.WithTimeout(t.Context(), time.Minute+2*time.Second+time.Millisecond)
			defer stop()
			_ = s.Run(ctx)
			if s.Current() == nil {
				t.Error("the server waits for more than 2 s")
			}
		})
	}
}

func TestAMessageKeepsTheRevisionInUse(t *testing.T) {
	t.Parallel()
	s := start(t, t.TempDir(), newSource(3))
	s.round(t)
	// The next applied revision does not arrive, so the refused one stays in use.
	s.source.list = List{NewestApplied: 4, Revisions: []Number{4}, Refused: []Number{1, 2, 3}}
	s.source.revisionAway = errors.New("away")
	if err := s.Round(t.Context()); err == nil {
		t.Error("no error without the newest applied revision")
	}
	if s.State().Current != 3 || s.Get(3) == nil || s.Get(2) != nil {
		t.Errorf("state %+v, revision 3 %v, revision 2 %v", s.State(), s.Get(3), s.Get(2))
	}
}

// The revision in use stays, but one that nobody uses yet has the values of the refused one.
func TestARevisionFromARefusedOneIsRefusedToo(t *testing.T) {
	t.Parallel()
	s := start(t, t.TempDir(), newSource(4))
	s.round(t)
	s.source.list.Refused = []Number{2}
	s.round(t)
	s.expect(t, "after the refusal of 2", 4, []Number{3}, []Number{2})
}

func TestTheNewestAppliedRevisionIsNeverTooOld(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s := start(t, t.TempDir(), newSource(3))
		for range 3 {
			s.round(t)
			expect.Equal(t, "files", s.filesOnDisk(t), "1 2 3")
			time.Sleep(MessageTime + time.Second)
		}
	})
}

// Each second counts for a change, so only a second try waits.
// stopping ends the program while it fetches a revision.
type stopping struct {
	*source
	stop func()
}

func (s stopping) Revision(ctx context.Context, number Number) ([]byte, error) {
	s.stop()
	return s.source.Revision(ctx, number)
}

// The end of this server says nothing about the revision, so the revision is not refused.
func TestAStopBetweenTwoTriesRefusesNothing(t *testing.T) {
	t.Parallel()
	s := start(t, t.TempDir(), newSource(1))
	s.round(t)
	s.source.list.Revisions = []Number{1, 2}
	s.source.content[2] = "<html>"
	ctx, stop := context.WithCancel(t.Context())
	s.Revisions.source = stopping{s.source, stop}
	if err := s.Round(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("Round = %v", err)
	}
	s.expect(t, "after the stop", 1, nil, nil)
	expect.Equal(t, "fetched revisions", fmt.Sprint(s.source.fetched), "[1 2]")
}

func TestTheFirstTryDoesNotWait(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		from := newSource(2)
		s, began := start(t, t.TempDir(), from), time.Now()
		s.round(t)
		expect.Equal(t, "time for good revisions", time.Since(began), time.Duration(0))
		from.content[3] = "x"
		from.list.Revisions = append(from.list.Revisions, 3)
		s.round(t)
		if waited := time.Since(began); waited == 0 || waited > 400*time.Millisecond {
			t.Errorf("waited %v between three tries", waited)
		}
	})
}

func TestOnlyARoundThatFailsIsInTheLog(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		for isAway, name := range map[bool]string{false: "good source", true: "source away"} {
			from, log := newSource(1), new(strings.Builder)
			if isAway {
				from.away = errors.New("away")
			}
			s := start(t, t.TempDir(), from)
			s.logger = slog.New(slog.NewTextHandler(log, nil))
			ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
			if err := s.Run(ctx); !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("%s: Run = %v", name, err)
			}
			stop()
			expect.Equal(t, name, strings.Contains(log.String(), "the round failed"), isAway)
		}
	})
}
