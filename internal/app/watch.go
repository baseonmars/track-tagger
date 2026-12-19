package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/fsnotify/fsnotify"

	"track-tagger/internal/webui"
)

type watchEntry struct {
	key, path, fingerprint string
	since                  time.Time
	retryAfter             time.Time
	done, failed           bool
}
type watchSchedule map[string]*watchEntry

// observe measures stability from when this process observed the inputs, rather
// than trusting copied or backdated source mtimes.
func (s watchSchedule) observe(item Item, now time.Time) *watchEntry {
	b, _ := json.Marshal(struct {
		Fingerprint                                                string
		Reviewed                                                   bool
		DateUnknown, RenameFiles, IdentifierSafeNames              bool
		AutomaticDiscNumbers                                       bool
		MarkIncompleteTitles, MarkSegueTitles, CleanFilenameTitles bool
		Tracks                                                     any
		Artwork, Artist, Album, Date, FilenameFormat               string
		NotesEnabled, NotesSignature, CleanupMD5                   bool
		AutomaticChecksums, AutoFFP, FFPOnly                       bool
		NotesTarget                                                string
	}{item.Fingerprint, item.Reviewed, item.DateUnknown, item.RenameFiles, item.IdentifierSafeNames, item.AutomaticDiscNumbers, item.MarkIncompleteTitles, item.MarkSegueTitles, item.CleanFilenameTitles, item.Tracks, item.Artwork, item.Artist, item.Album, item.Date, effectiveFilenameFormat(item.FilenameFormat), item.NotesSignatureEnabled, item.AddNotesSignature, item.CleanupMD5, item.AutomaticChecksums, item.AutoFFP, item.FFPOnly, item.NotesTarget})
	h := sha256.Sum256(b)
	key := hex.EncodeToString(h[:])
	entry := s[item.ID]
	if entry == nil || entry.key != key {
		entry = &watchEntry{key: key, path: item.Path, fingerprint: item.Fingerprint, since: now}
		s[item.ID] = entry
	}
	return entry
}
func (s watchSchedule) changed(path string, now time.Time) (clearedFailure bool) {
	for _, entry := range s {
		rel, err := filepath.Rel(entry.path, path)
		if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			entry.since = now
			entry.done = false
			entry.retryAfter = time.Time{}
			clearedFailure = clearedFailure || entry.failed
			entry.failed = false
		}
	}
	return clearedFailure
}

func (s watchSchedule) forgetMissing(present map[string]bool) (clearedFailure bool) {
	for id, entry := range s {
		if !present[id] {
			clearedFailure = clearedFailure || entry.failed
			delete(s, id)
		}
	}
	return clearedFailure
}

// Publish a copy of failure identities for status readers. The watcher owns
// the mutable schedule and never shares its entries with the launcher.
func (e *Engine) publishWatchFailures(schedule watchSchedule) {
	var failures map[string]string
	for id, entry := range schedule {
		if entry.failed {
			if failures == nil {
				failures = make(map[string]string)
			}
			failures[id] = entry.fingerprint
		}
	}
	if len(failures) == 0 {
		e.watchFailures.Store(nil)
	} else {
		e.watchFailures.Store(&failures)
	}
}
func (e *watchEntry) ready(now time.Time, settle time.Duration) bool {
	return !e.done && !now.Before(e.since.Add(settle)) && !now.Before(e.retryAfter)
}

// A modification time can trigger validation, but only the watch schedule
// determines when the observed inputs have been stable long enough to write.
func (item *Item) dueForSettleCheck(now time.Time, settle time.Duration) bool {
	if item.Status != "waiting" || !item.settlingOnly || len(item.Evidence) == 0 {
		return false
	}
	for _, ev := range item.Evidence {
		if now.Before(time.Unix(0, ev.ModTime).Add(settle)) {
			return false
		}
	}
	return true
}

// Watch recursively watches local directories, with periodic reconciliation for
// missed events. Polling is an explicit backend and the fallback after watcher
// failures. Every recording must be observed unchanged for the settle interval.
func (e *Engine) Watch(ctx context.Context, poll bool, reconcile time.Duration, log func(string)) error {
	if ctx.Err() != nil {
		return nil
	}
	if log == nil {
		log = func(string) {}
	}
	if err := e.RecoverRenames(); err != nil {
		log("rename recovery: " + err.Error())
	}
	if reconcile <= 0 {
		reconcile = 5 * time.Minute
	}
	settle := e.Settle
	if settle < 0 {
		settle = 0
	}
	var watcher *fsnotify.Watcher
	var events <-chan fsnotify.Event
	var failures <-chan error
	closeWatcher := func() {
		if watcher != nil {
			_ = watcher.Close()
			watcher = nil
		}
		events = nil
		failures = nil
	}
	defer closeWatcher()
	addTree := func(root string) error {
		return filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.Type()&fs.ModeSymlink != 0 {
				return nil
			}
			if d.IsDir() {
				return watcher.Add(path)
			}
			return nil
		})
	}
	fallback := func(err error) {
		log(fmt.Sprintf("filesystem watcher failed: %v; switching to 15-second polling", err))
		closeWatcher()
		poll = true
	}
	if !poll {
		var err error
		watcher, err = fsnotify.NewWatcher()
		if err != nil {
			fallback(err)
		} else if err = addTree(e.Source); err != nil {
			fallback(err)
		} else {
			events = watcher.Events
			failures = watcher.Errors
		}
	}
	if poll {
		log("watching with polling every 15 seconds")
	}
	schedule := watchSchedule{}
	defer e.watchFailures.Store(nil)
	lastScan := time.Time{}
	lastRecovery := time.Now()
	lastEvent := time.Time{}
	dirty := false
	lastLibraryError := ""
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	snapshot := func() (webui.Status, []Item) {
		status, items := e.librarySnapshot()
		if status.Error != "" && status.Error != lastLibraryError {
			log("scan failed: " + status.Error)
		}
		lastLibraryError = status.Error
		return status, items
	}
	process := func(now time.Time, items []Item, complete bool) []string {
		var settled []string
		present := map[string]bool{}
		for _, item := range items {
			if ctx.Err() != nil {
				return nil
			}
			present[item.ID] = true
			if item.Status == "loading" || item.Status == "validating" {
				continue
			}
			previous := schedule[item.ID]
			entry := schedule.observe(item, now)
			if previous != nil && previous.failed && previous != entry {
				e.publishWatchFailures(schedule)
			}
			if item.Status != "ready" {
				if item.Status == "completed" && entry.failed {
					entry.failed = false
					e.publishWatchFailures(schedule)
				}
				if complete && item.dueForSettleCheck(now, settle) {
					settled = append(settled, item.ID)
				}
				continue
			}
			// Applying invalidates the snapshot. Let the current scan publish
			// all its results before starting a write.
			if !complete && e.Mode != DryRun {
				continue
			}
			if item.Reviewed && !item.FFPOnly && renameWouldChange(item) && e.Mode != DryRun {
				continue
			}
			if !entry.ready(now, settle) {
				continue
			}
			if e.Mode == DryRun {
				log("ready (preview only): " + item.Path)
				entry.done = true
				continue
			}
			select {
			case <-ctx.Done():
				return nil
			default:
			}
			superseded := false
			err := (WebBackend{E: e}).applySelection(ctx, item.ID, func(current Item) error {
				if current.Status != "ready" || current.Fingerprint != item.Fingerprint || current.Reviewed != item.Reviewed || current.NotesSignatureEnabled != item.NotesSignatureEnabled || !sameItemProposal(current, item) {
					superseded = true
					return fmt.Errorf("recording changed since watcher observation")
				}
				moves, err := e.renameMoves(current)
				if err != nil {
					return err
				}
				if len(moves) > 0 && current.Reviewed && !current.FFPOnly {
					return fmt.Errorf("filename changes require Apply saved review")
				}
				return nil
			})
			if err != nil {
				if !entry.failed && !superseded && ctx.Err() == nil {
					entry.failed = true
					e.publishWatchFailures(schedule)
				}
				log("failed: " + item.Path + ": " + err.Error())
				retryInterval := reconcile
				if poll {
					retryInterval = 15 * time.Second
				}
				entry.retryAfter = now.Add(retryInterval)
				continue
			}
			entry.done = true
			if entry.failed {
				entry.failed = false
				e.publishWatchFailures(schedule)
			}
			log("completed: " + item.Path)
		}
		if complete && schedule.forgetMissing(present) {
			e.publishWatchFailures(schedule)
		}
		return settled
	}
	e.startBrowsing()
	lastScan = time.Now()
	status, items := snapshot()
	process(lastScan, items, status.Phase == "ready")
	for {
		select {
		case <-ctx.Done():
			return nil
		case event, ok := <-events:
			if !ok {
				fallback(fmt.Errorf("event channel closed"))
				dirty = true
				continue
			}
			now := time.Now()
			if schedule.changed(event.Name, now) {
				e.publishWatchFailures(schedule)
			}
			dirty = true
			lastEvent = now
			if event.Has(fsnotify.Create) && watcher != nil {
				if err := addTree(event.Name); err != nil { // A create can disappear before it is inspected; reconciliation handles it.
					if !os.IsNotExist(err) {
						fallback(err)
					}
				}
			}
		case err, ok := <-failures:
			if !ok {
				err = fmt.Errorf("error channel closed")
			}
			fallback(err)
			dirty = true
		case now := <-tick.C:
			status, items := snapshot()
			recoveryInterval := reconcile
			if poll {
				recoveryInterval = 15 * time.Second
			}
			if status.Phase != "validating" && ctx.Err() == nil && now.Sub(lastRecovery) >= recoveryInterval {
				lastRecovery = now
				if err := e.RecoverRenames(); err != nil {
					log("rename recovery: " + err.Error())
				}
				// Recovery can invalidate the library after resuming a rename.
				status, items = snapshot()
			}
			due := now.Sub(lastScan) >= reconcile
			if poll && now.Sub(lastScan) >= 15*time.Second {
				due = true
			}
			if dirty && now.Sub(lastEvent) >= time.Second {
				due = true
			}
			if dirty {
				if due && ctx.Err() == nil && e.refreshIdleLibrary() {
					lastScan = now
					dirty = false
				}
				continue
			}
			settled := process(now, items, status.Phase == "ready")
			if status.Phase == "validating" || ctx.Err() != nil {
				continue
			}
			if due {
				if e.refreshIdleLibrary() {
					lastScan = now
				}
			} else if len(settled) > 0 {
				// Recheck all due rows together without postponing reconciliation.
				e.refreshIdleLibrary(settled...)
			}
		}
	}
}
