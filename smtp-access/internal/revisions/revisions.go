package revisions

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/Scrollout/scrollout-f2-shared/assert"
	"github.com/Scrollout/scrollout-f2-shared/platform"
	"github.com/Scrollout/scrollout-f2-shared/wait"
)

const (
	// MessageTime is how long a message can use the revision with which it started.
	MessageTime = 10 * time.Minute
)

// Revisions has the revision in use and the copy. Run changes them, and any goroutine can read them.
type Revisions struct {
	logger   *slog.Logger
	folder   *Folder
	source   Source
	reporter Reporter
	// The last content of current.json, and if its last write failed.
	saved     []byte
	saveFails bool
	// After a start without usable settings, only a complete round tells which ones to use.
	incomplete bool
	// A round of this process was complete.
	completed bool

	// Only Run writes these fields, so it reads them without the lock.
	mutex  sync.RWMutex
	active Number
	loaded map[Number]*Revision
	// Revisions that can have a file, also an incomplete or damaged one.
	files   map[Number]bool
	list    List
	refused map[Number]Reason
	marked  map[Number]bool // the refused ones of the last list
	old     map[Number]time.Time
}

// Reporter tells the control plane the state of this server.
type Reporter interface {
	// Report sends the state only if a report is due.
	Report(ctx context.Context, state State) error
}

// Open loads the copy, so this server can work while the control plane is away.
func Open(ctx context.Context, logger *slog.Logger, folder *Folder, source Source, reporter Reporter) (*Revisions, error) {
	if err := errors.Join(
		assert.Present("logger", logger), assert.Present("folder", folder), assert.Present("source", source),
		assert.Present("reporter", reporter),
	); err != nil {
		return nil, err
	}
	r := &Revisions{
		logger: logger, folder: folder, source: source, reporter: reporter,
		loaded: map[Number]*Revision{}, files: map[Number]bool{}, refused: map[Number]Reason{},
		marked: map[Number]bool{}, old: map[Number]time.Time{},
	}
	state, stateErr := folder.readState()
	if stateErr != nil {
		state = savedState{}
		if !errors.Is(stateErr, fs.ErrNotExist) {
			logger.ErrorContext(ctx, "current.json counts as absent", slog.Any("error", stateErr))
		}
	}
	maps.Copy(r.refused, state.Refused)
	for _, number := range state.Marked {
		r.marked[number] = true
	}
	// The last process can have stopped between a rename and its sync. A power failure must not take away a revision that is in use.
	if err := folder.syncFolder(revisionFolder); err != nil {
		// Mail continues with the copy.
		logger.ErrorContext(ctx, "the settings folder is not synced", slog.Any("error", err))
	}
	numbers, err := folder.numbers()
	if err != nil {
		return nil, fmt.Errorf("list the settings folder: %w", err)
	}
	for _, number := range numbers {
		r.files[number] = true
		revision, err := r.readRevision(number)
		if err != nil {
			logger.ErrorContext(ctx, "a revision on the disk counts as absent", slog.String("revision", number.String()), slog.Any("error", err))
			continue
		}
		r.loaded[number] = revision
	}
	r.useCopy(ctx, state.Current, stateErr == nil)
	return r, nil
}

// useCopy never uses settings that are older than the ones before the start.
func (r *Revisions) useCopy(ctx context.Context, before Number, known bool) {
	if known && r.newestUsable() >= before {
		r.useNewest(ctx)
		return
	}
	r.incomplete = true
	r.logger.WarnContext(ctx, "the copy has no usable settings, so each recipient gets a 4xx reply until config-read supplies them",
		slog.Bool("numberKnown", known), slog.String("before", before.String()))
}

func (r *Revisions) readRevision(number Number) (*Revision, error) {
	content, err := r.folder.readRevision(number)
	if err != nil {
		return nil, err
	}
	return Decode(number, content)
}

// Current gives the revision in use, or nil.
func (r *Revisions) Current() *Revision {
	r.mutex.RLock()
	defer r.mutex.RUnlock()
	return r.loaded[r.active]
}

// Get gives a revision for a message that started with it. It is nil if the revision is gone or failed.
func (r *Revisions) Get(number Number) *Revision {
	r.mutex.RLock()
	defer r.mutex.RUnlock()
	if r.marked[number] && number != r.active {
		return nil
	}
	return r.loaded[number]
}

// Run fetches and applies revisions until the context ends.
func (r *Revisions) Run(ctx context.Context) error {
	const interval = 500 * time.Millisecond
	// Not longer than the normal time: a disk that takes no change must not delay the result of a change.
	backoff := wait.Backoff{First: 250 * time.Millisecond, Max: interval}
	for {
		pause := interval
		// Each round is one trace, also in the log of config-read.
		round := platform.WithTrace(ctx, platform.NewTrace())
		if err := r.Round(round); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			pause = backoff.Next()
			r.logger.WarnContext(round, "the round failed and starts again", slog.Any("error", err), slog.Int64("waitMs", pause.Milliseconds()))
		} else {
			backoff.Reset()
		}
		if err := wait.For(ctx, pause); err != nil {
			return err
		}
	}
}

// Round follows the list, and then sends the report that is due, also after a fault. A second round with the same list changes no setting.
func (r *Revisions) Round(ctx context.Context) error {
	err := r.follow(ctx)
	if r.active == 0 && !r.completed {
		// Nobody knows yet if the list names a revision that this server can use.
		return err
	}
	return errors.Join(err, r.reporter.Report(ctx, r.State()))
}

// follow fetches the list and does each step that it asks for.
func (r *Revisions) follow(ctx context.Context) error {
	list, err := r.source.List(ctx)
	if err != nil {
		return err
	}
	r.takeList(list)
	r.goBack(ctx)
	err = r.loadAll(ctx)
	if err == nil {
		// Not earlier: a revision comes into use only after a try of each one in the list.
		r.useNewest(ctx)
		r.incomplete, r.completed = false, true
	}
	if fault := r.checkState(); fault != nil {
		// Mail continues with the settings in memory. The next round tries again.
		return errors.Join(err, fault)
	}
	// First the number, then the removal: a stop between both must not leave a number without its file.
	fault := r.saveState(ctx)
	return errors.Join(err, fault, r.clean(fault == nil))
}

// checkState tests what each complete round leaves. A fault means a mistake of the program, so nothing goes to the disk.
func (r *Revisions) checkState() error {
	_, isRefused := r.refused[r.active]
	numbers := slices.Collect(maps.Keys(r.loaded))
	return errors.Join(
		always("the revision in use is loaded", r.active == 0 || r.loaded[r.active] != nil),
		always("the revision in use is not refused", !isRefused),
		always("each loaded revision has a file", !slices.ContainsFunc(numbers, func(number Number) bool { return !r.files[number] })),
		always("each loaded revision has its own number", !slices.ContainsFunc(numbers, func(number Number) bool { return r.loaded[number].Number != number })),
	)
}

// always gives an error if a rule of this package does not hold.
//
//assertions:check
func always(rule string, holds bool) error {
	if holds {
		return nil
	}
	return fmt.Errorf("mistake of the program, broken rule: %s", rule)
}

func (r *Revisions) takeList(list List) {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	r.list = list
	r.marked = map[Number]bool{}
	for _, number := range list.Refused {
		r.marked[number] = true
	}
	// The newest applied revision is never refused, also if this server refused it before.
	// The older ones are not in the list, and nobody asks for them.
	maps.DeleteFunc(r.refused, func(number Number, _ Reason) bool {
		return number == list.NewestApplied || !slices.Contains(list.Revisions, number)
	})
}

// blocked reports that a revision has the values of a refused one.
func (r *Revisions) blocked(number, base Number) bool {
	if number == r.list.NewestApplied {
		return false
	}
	for base != 0 {
		if _, refused := r.refused[base]; refused || r.marked[base] {
			return true
		}
		revision := r.loaded[base]
		if revision == nil {
			return false
		}
		base = revision.Base
	}
	return false
}

// newestUsable gives 0 if there is none.
func (r *Revisions) newestUsable() Number {
	var newest Number
	for number, revision := range r.loaded {
		_, refused := r.refused[number]
		if !refused && !r.marked[number] && !r.blocked(number, revision.Base) {
			newest = max(newest, number)
		}
	}
	return newest
}

func (r *Revisions) useNewest(ctx context.Context) {
	if number := r.newestUsable(); number > r.active {
		r.use(ctx, number)
	}
}

// goBack leaves a revision that the list names as refused.
func (r *Revisions) goBack(ctx context.Context) {
	if !r.marked[r.active] {
		return
	}
	number := r.newestUsable()
	if number == 0 && r.list.NewestApplied != 0 {
		// The newest applied revision comes first. Until then, mail continues.
		return
	}
	r.use(ctx, number)
}

func (r *Revisions) use(ctx context.Context, number Number) {
	before := r.active
	r.mutex.Lock()
	r.active = number
	r.mutex.Unlock()
	r.logger.InfoContext(ctx, "revisionInUse", slog.String("revision", number.String()), slog.String("before", before.String()))
	if revision := r.loaded[number]; revision != nil && revision.ignored != nil {
		r.logger.WarnContext(ctx, "config-api is newer, and this version ignores a field of the revision",
			slog.String("revision", number.String()), slog.Any("error", revision.ignored))
	}
}

// loadAll takes the lowest number first, so a base comes before the revisions that were built from it.
func (r *Revisions) loadAll(ctx context.Context) error {
	for _, number := range r.list.Revisions {
		if _, refused := r.refused[number]; refused || r.marked[number] {
			continue
		}
		if revision := r.loaded[number]; revision != nil {
			if number != r.active && r.blocked(number, revision.Base) {
				r.refuse(ctx, number, BaseRefused, nil)
			}
			continue
		}
		if err := r.load(ctx, number); err != nil {
			return err
		}
	}
	return nil
}

// load brings one revision to the disk, or refuses it. It returns an error if the next round must try again.
func (r *Revisions) load(ctx context.Context, number Number) error {
	waits := wait.Backoff{First: 100 * time.Millisecond, Max: 200 * time.Millisecond}
	var reason Reason
	var fault error
	tries := 3
	if number == r.list.NewestApplied {
		// This server never refuses it. So the next round repeats the load, and not this function too.
		tries = 1
	}
	for try := range tries {
		if try > 0 {
			if err := wait.For(ctx, waits.Next()); err != nil {
				return err
			}
		}
		content, err := r.source.Revision(ctx, number)
		if err != nil {
			// A source that does not answer says nothing about the revision.
			return err
		}
		var revision *Revision
		if revision, reason, fault = decode(number, content); fault == nil {
			if r.blocked(number, revision.Base) {
				r.refuse(ctx, number, BaseRefused, nil)
				return nil
			}
			reason, fault = CannotStoreRevision, r.store(revision, content)
		}
		if fault == nil {
			return nil
		}
		r.logger.ErrorContext(ctx, "the revision is not loaded", slog.String("revision", number.String()), slog.Any("error", fault))
	}
	if number == r.list.NewestApplied {
		return fmt.Errorf("the newest applied revision %d is not loaded: %w", number, fault)
	}
	r.refuse(ctx, number, reason, fault)
	return nil
}

func (r *Revisions) store(revision *Revision, content []byte) error {
	r.setFile(revision.Number, true)
	if err := r.folder.writeRevision(revision.Number, content); err != nil {
		// The file can have its final name already.
		if r.folder.removeRevision(revision.Number) == nil {
			r.setFile(revision.Number, false)
		}
		return err
	}
	r.mutex.Lock()
	defer r.mutex.Unlock()
	r.loaded[revision.Number] = revision
	return nil
}

func (r *Revisions) setFile(number Number, present bool) {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	if present {
		r.files[number] = true
	} else {
		delete(r.files, number)
	}
}

func (r *Revisions) refuse(ctx context.Context, number Number, reason Reason, cause error) {
	r.mutex.Lock()
	r.refused[number] = reason
	r.mutex.Unlock()
	r.logger.ErrorContext(ctx, "revisionRefused", slog.String("revision", number.String()), slog.String("reason", string(reason)), slog.Any("error", cause))
}

// clean removes refused revisions as soon as current.json does not need them, and old ones when no message can use them.
// Without settings in use, there is no number to save, so saved is true.
func (r *Revisions) clean(saved bool) error {
	var faults error
	for _, number := range slices.Sorted(maps.Keys(r.files)) {
		if number == r.active || !r.marked[number] && !r.isTooOld(number) {
			continue
		}
		if r.marked[number] && !saved {
			continue
		}
		if err := r.folder.removeRevision(number); err != nil {
			faults = errors.Join(faults, fmt.Errorf("remove the revision %d: %w", number, err))
			continue
		}
		r.mutex.Lock()
		delete(r.files, number)
		delete(r.loaded, number)
		delete(r.old, number)
		r.mutex.Unlock()
	}
	return faults
}

// isTooOld keeps the newest applied revision and each newer one.
func (r *Revisions) isTooOld(number Number) bool {
	if number >= r.list.NewestApplied {
		return false
	}
	since, known := r.old[number]
	if !known {
		r.old[number] = time.Now()
		return false
	}
	return time.Since(since) > MessageTime
}

// saveState keeps the number in use and the refusals for the next start. After an error, current.json can have older ones.
// Without settings in use, it keeps the last number: the next start must not use older ones. This is no error.
func (r *Revisions) saveState(ctx context.Context) error {
	if r.incomplete {
		return nil
	}
	content, err := json.Marshal(savedState{Current: r.active, Refused: r.refused, Marked: slices.Sorted(maps.Keys(r.marked))})
	if err == nil {
		// A failed write can leave the new content in the file, so only a good one ends the series.
		if !r.saveFails && bytes.Equal(content, r.saved) {
			return nil
		}
		err = r.folder.write(stateFile, content)
	}
	if err == nil {
		r.saved, r.saveFails = content, false
		return nil
	}
	if !r.saveFails {
		r.logger.ErrorContext(ctx, "current.json is not written. Each round tries it again.", slog.Any("error", err))
	}
	r.saveFails = true
	return fmt.Errorf("write current.json: %w", err)
}
