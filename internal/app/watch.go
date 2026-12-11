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
)

type watchEntry struct {
	key, path  string
	since      time.Time
	retryAfter time.Time
	done       bool
}
type watchSchedule map[string]*watchEntry

// observe measures stability from when this process observed the inputs, rather
// than trusting copied or backdated source mtimes.
func (s watchSchedule) observe(item Item, now time.Time) *watchEntry {
	b, _ := json.Marshal(struct {
		Fingerprint                                   string
		Reviewed                                      bool
		DateUnknown, RenameFiles, IdentifierSafeNames bool
		AutomaticDiscNumbers                          bool
		Tracks                                        any
		Artwork, Artist, Album, Date, FilenameFormat  string
		NotesEnabled, NotesSignature, CleanupMD5      bool
		AutomaticChecksums, AutoFFP, FFPOnly          bool
		NotesTarget                                   string
	}{item.Fingerprint, item.Reviewed, item.DateUnknown, item.RenameFiles, item.IdentifierSafeNames, item.AutomaticDiscNumbers, item.Tracks, item.Artwork, item.Artist, item.Album, item.Date, effectiveFilenameFormat(item.FilenameFormat), item.NotesSignatureEnabled, item.AddNotesSignature, item.CleanupMD5, item.AutomaticChecksums, item.AutoFFP, item.FFPOnly, item.NotesTarget})
	h := sha256.Sum256(b)
	key := hex.EncodeToString(h[:])
	entry := s[item.ID]
	if entry == nil || entry.key != key {
		entry = &watchEntry{key: key, path: item.Path, since: now}
		s[item.ID] = entry
	}
	return entry
}
func (s watchSchedule) changed(path string, now time.Time) {
	for _, entry := range s {
		rel, err := filepath.Rel(entry.path, path)
		if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			entry.since = now
			entry.done = false
			entry.retryAfter = time.Time{}
		}
	}
}
func (e *watchEntry) ready(now time.Time, settle time.Duration) bool {
	return !e.done && !now.Before(e.since.Add(settle)) && !now.Before(e.retryAfter)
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
	lastScan := time.Time{}
	lastRecovery := time.Now()
	lastEvent := time.Time{}
	dirty := true
	lastLibraryError := ""
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	process := func(now time.Time) {
		if ctx.Err() != nil {
			return
		}
		plan, complete := e.libraryPlan()
		e.libraryMu.Lock()
		libraryError := e.library.status.Error
		e.libraryMu.Unlock()
		if libraryError != "" && libraryError != lastLibraryError {
			log("scan failed: " + libraryError)
		}
		lastLibraryError = libraryError

		present := map[string]bool{}
		for _, item := range plan.Recordings {
			if ctx.Err() != nil {
				return
			}
			present[item.ID] = true
			if item.Status == "loading" || item.Status == "validating" {
				continue
			}
			entry := schedule.observe(item, now)
			if item.Status != "ready" {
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
				return
			default:
			}
			err := (WebBackend{E: e}).applySelection(ctx, item.ID, func(current Item) error {
				if current.Status != "ready" || current.Fingerprint != item.Fingerprint || current.Reviewed != item.Reviewed || current.NotesSignatureEnabled != item.NotesSignatureEnabled || !sameItemProposal(current, item) {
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
				log("failed: " + item.Path + ": " + err.Error())
				retryInterval := reconcile
				if poll {
					retryInterval = 15 * time.Second
				}
				entry.retryAfter = now.Add(retryInterval)
				continue
			}
			entry.done = true
			log("completed: " + item.Path)
		}
		if complete {
			for id := range schedule {
				if !present[id] {
					delete(schedule, id)
				}
			}
		}
	}
	e.startBrowsing()
	lastScan = time.Now()
	dirty = false
	process(lastScan)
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
			schedule.changed(event.Name, now)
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
			recoveryInterval := reconcile
			if poll {
				recoveryInterval = 15 * time.Second
			}
			if ctx.Err() == nil && now.Sub(lastRecovery) >= recoveryInterval {
				lastRecovery = now
				if err := e.RecoverRenames(); err != nil {
					log("rename recovery: " + err.Error())
				}
			}
			due := now.Sub(lastScan) >= reconcile
			if poll && now.Sub(lastScan) >= 15*time.Second {
				due = true
			}
			if dirty && now.Sub(lastEvent) >= time.Second {
				due = true
			}
			if due && dirty {
				e.invalidateLibrary()
			}
			process(now)
			if due {
				// Let the watcher use published results before a periodic refresh
				// marks them loading. Known filesystem changes invalidate first.
				if !dirty && ctx.Err() == nil {
					e.reconcileLibrary()
				}
				lastScan = now
				dirty = false
			}
		}
	}
}
