package revisions

import (
	"bytes"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/Scrollout/scrollout-f2-shared/expect"
)

// noted gives a folder that notes each step, and stops at the one with this name.
func noted(t *testing.T, stopAt string) (folder *Folder, path string, done *[]string) {
	t.Helper()
	path, done = t.TempDir(), &[]string{}
	folder = expect.Must(OpenFolder(path))
	t.Cleanup(func() { _ = folder.Close() })
	folder.do = steps(func(step string) error {
		*done = append(*done, step)
		if step == stopAt {
			return errStopped
		}
		return nil
	})
	return folder, path, done
}

// onAPipe gives a folder with a pipe under this name. The system refuses to sync a pipe, so a step that only seems to sync gives no error.
func onAPipe(t *testing.T, name string) *Folder {
	t.Helper()
	path := t.TempDir()
	expect.NoError(t, syscall.Mkfifo(filepath.Join(path, name), 0o600))
	// While the test has the pipe open, nobody waits for its other end.
	pipe, err := os.OpenFile(filepath.Join(path, name), os.O_RDWR, 0) //nolint:gosec // A file of this test.
	expect.NoError(t, err)
	t.Cleanup(func() { _ = pipe.Close() })
	folder := expect.Must(OpenFolder(path))
	t.Cleanup(func() { _ = folder.Close() })
	return folder
}

// A step that fails without an error would report a file that a power failure takes away.
func TestEachStepOnTheDiskReportsItsFault(t *testing.T) {
	t.Parallel()
	for stopAt, want := range map[string][]string{
		"write": {"write"}, "sync file": {"write", "sync file"}, "rename": {"write", "sync file", "rename"},
		"sync": {"write", "sync file", "rename", "sync"}, "": {"write", "sync file", "rename", "sync"},
	} {
		folder, _, done := noted(t, stopAt)
		if err := folder.writeRevision(7, []byte("{}")); errors.Is(err, errStopped) == (stopAt == "") {
			t.Errorf("stop at %q: %v", stopAt, err)
		}
		expect.Equal(t, "steps until "+stopAt, *done, want)
	}
	if err := onAPipe(t, "a"+partSuffix).write("a", []byte("{}")); !errors.Is(err, syscall.EINVAL) {
		t.Errorf("a file that cannot be synced: %v", err)
	}
}

// A change of one value keeps the JSON correct, so only the checksum shows it.
func TestAChangedValueOnTheDiskIsDamage(t *testing.T) {
	t.Parallel()
	folder, _, _ := noted(t, "")
	expect.NoError(t, folder.writeRevision(7, []byte(`{"spamLevel":5}`)))
	content := expect.Must(folder.root.ReadFile(revisionFile(7)))
	expect.NoError(t, folder.root.WriteFile(revisionFile(7), bytes.Replace(content, []byte(`:5}`), []byte(`:9}`), 1), 0o600))
	if got, err := folder.readRevision(7); err == nil || !strings.Contains(err.Error(), "wrong checksum") {
		t.Errorf("got %s and the error %v, want a wrong checksum", got, err)
	}
}

// Somebody can change the volume while the service runs. No step may report success then.
func TestAFolderThatIsGoneIsAFault(t *testing.T) {
	t.Parallel()
	folder, path, _ := noted(t, "")
	expect.NoError(t, os.RemoveAll(filepath.Join(path, revisionFolder)))
	for what, err := range map[string]error{
		"write": folder.writeRevision(7, []byte("{}")), "remove": folder.removeRevision(7), "list": expectFault(folder.numbers()),
	} {
		if !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s: %v", what, err)
		}
	}
}

func expectFault(_ []Number, err error) error { return err }

// The server must not start as if it had no copy: it would then wait for config-read in spite of a good one on the right volume.
func TestAStartNeedsAUsableFolder(t *testing.T) {
	t.Parallel()
	readOnly := filepath.Join(t.TempDir(), "a")
	expect.NoError(t, os.Mkdir(readOnly, 0o500))
	if _, err := OpenFolder(readOnly); !errors.Is(err, fs.ErrPermission) {
		t.Errorf("a folder without the right to write: %v", err)
	}
	path := t.TempDir()
	expect.NoError(t, os.WriteFile(filepath.Join(path, revisionFolder), nil, 0o600))
	folder := expect.Must(OpenFolder(path))
	t.Cleanup(func() { _ = folder.Close() })
	if _, err := Open(t.Context(), slog.New(slog.DiscardHandler), folder, newSource(1), noReports{}); err == nil || !strings.Contains(err.Error(), "list the settings folder") {
		t.Errorf("a file in the place of the folder: %v", err)
	}
}

func TestARemovalReportsItsFault(t *testing.T) {
	t.Parallel()
	folder, path, done := noted(t, "")
	expect.NoError(t, folder.removeRevision(7)) // An absent file is as good as a removed one.
	expect.NoError(t, folder.writeRevision(7, []byte("{}")))
	*done = nil
	expect.NoError(t, folder.removeRevision(7))
	expect.Equal(t, "steps", *done, []string{"remove", "sync"})
	// The disk cannot remove a folder with content like a file.
	expect.NoError(t, os.MkdirAll(filepath.Join(path, revisionFile(8), "a"), 0o700))
	if err := folder.removeRevision(8); err == nil {
		t.Error("no error for a file that is still there")
	}
}

// If the disk takes a file only in part, the server must know if it can still be there.
func TestAFailedWriteLeavesNoUnknownFile(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		// Each of these steps fails once.
		failing []string
		isThere bool
		files   string
	}{
		"no final name":                       {[]string{"rename"}, false, "1.json.part"},
		"no final name and no removal":        {[]string{"rename", "remove"}, true, "1.json.part"},
		"a final name, and the removal works": {[]string{"sync"}, false, ""},
		"a final name, but no removal":        {[]string{"sync", "remove"}, true, "1"},
	} {
		s := start(t, t.TempDir(), newSource(1))
		s.folder.do = steps(func(step string) error {
			if i := slices.Index(test.failing, step); i >= 0 {
				test.failing = slices.Delete(test.failing, i, i+1)
				return errStopped
			}
			return nil
		})
		if err := s.store(expect.Must(Decode(1, []byte(revision(1, 0)))), []byte(revision(1, 0))); !errors.Is(err, errStopped) {
			t.Errorf("%s: %v", name, err)
		}
		expect.Equal(t, name+": the server knows a file", s.files[1], test.isThere)
		expect.Equal(t, name+": files", s.filesOnDisk(t), test.files)
	}
}

func TestOnlyAFolderWithoutASyncIsInTheLog(t *testing.T) {
	t.Parallel()
	for stopAt, want := range map[string]int{"": 0, "sync": 1} {
		folder, _, _ := noted(t, stopAt)
		log := new(strings.Builder)
		_, err := Open(t.Context(), slog.New(slog.NewTextHandler(log, nil)), folder, newSource(1), noReports{})
		expect.NoError(t, err)
		expect.Equal(t, "lines after a stop at "+stopAt, strings.Count(log.String(), "the settings folder is not synced"), want)
	}
}
