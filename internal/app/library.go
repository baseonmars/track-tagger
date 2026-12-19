package app

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"time"

	"track-tagger/internal/catalog"
	"track-tagger/internal/media"
	"track-tagger/internal/webui"
)

// Published pages are immutable and use a separate mutex, so hashing and
// writers never hold up browser reads. previewMu serializes the evidence cache
// shared with synchronous observations used by tests and benchmarks.
type libraryState struct {
	started, stopped bool
	generation       uint64
	revision         uint64
	status           webui.Status
	items            []Item
	processing       atomic.Pointer[processingSnapshot]
	wake             chan struct{}
	done             chan struct{}
	cancel           context.CancelFunc
	stop             context.CancelFunc
	priority         string
	refreshAll       bool
	// Test hooks run only on the worker, outside libraryMu.
	validate func(context.Context, catalog.Discovery) (catalog.Recording, error)
}

func (e *Engine) startBrowsing() {
	e.libraryMu.Lock()
	defer e.libraryMu.Unlock()
	if e.library.started || e.library.stopped {
		return
	}
	l := &e.library
	l.started = true
	l.refreshAll = true
	l.generation++
	l.revision++
	l.status = webui.Status{Phase: "validating", Generation: l.generation}
	l.processing.Store(&processingSnapshot{status: l.status})
	l.wake, l.done = make(chan struct{}, 1), make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	l.stop = cancel
	l.wake <- struct{}{}
	go e.libraryWorker(ctx, l.wake, l.done)
}

func (e *Engine) invalidateLibrary() { e.invalidateRecordings() }

// The watcher keeps a refresh pending until it can observe the completed
// pass. Check and schedule under one lock so a concurrent review refresh
// cannot be cancelled between the two operations.
func (e *Engine) refreshIdleLibrary(ids ...string) bool {
	e.libraryMu.Lock()
	defer e.libraryMu.Unlock()
	if !e.library.started || e.library.stopped || e.library.status.Phase == "validating" {
		return false
	}
	e.invalidateRecordingsLocked(ids...)
	return true
}

// RefreshBrowsing is called for a page navigation; status polling remains a
// cached read. A new page retries a failed discovery in the background.
func (w WebBackend) RefreshBrowsing() {
	w.E.startBrowsing()
	w.E.libraryMu.Lock()
	failed := w.E.library.status.Phase == "error"
	w.E.libraryMu.Unlock()
	if failed {
		w.E.invalidateLibrary()
	}
}
func (e *Engine) invalidateRecordings(ids ...string) {
	e.libraryMu.Lock()
	defer e.libraryMu.Unlock()
	e.invalidateRecordingsLocked(ids...)
}

func (e *Engine) invalidateRecordingsLocked(ids ...string) {
	l := &e.library
	if !l.started || l.stopped {
		return
	}
	dirty := make(map[string]bool, len(ids))
	if len(ids) == 0 {
		l.refreshAll = true
	} else {
		for _, id := range ids {
			dirty[id] = true
			l.priority = id
		}
	}
	l.generation++
	if l.cancel != nil {
		l.cancel()
	}
	l.revision++
	l.status.Generation, l.status.Phase, l.status.Validated = l.revision, "validating", false
	l.status.Scanned, l.status.Error = 0, ""
	rows := append([]webui.Recording(nil), l.status.Recordings...)
	items := append([]Item(nil), l.items...)
	for i := range rows {
		if l.refreshAll || dirty[rows[i].ID] {
			rows[i].Status, rows[i].Fingerprint = "loading", ""
		} else if rows[i].Status != "loading" {
			l.status.Scanned++
		}
	}
	for i := range items {
		if l.refreshAll || dirty[items[i].ID] {
			items[i].Status, items[i].Fingerprint = "loading", ""
		}
	}
	l.status.Recordings, l.items = rows, items
	l.processing.Store(&processingSnapshot{status: l.status, items: items})
	select {
	case l.wake <- struct{}{}:
	default:
	}
}

func (e *Engine) stopBrowsing() {
	e.libraryMu.Lock()
	l := &e.library
	if !l.started {
		l.stopped = true
		e.libraryMu.Unlock()
		return
	}
	l.stopped = true
	l.stop()
	if l.cancel != nil {
		l.cancel()
	}
	done := l.done
	e.libraryMu.Unlock()
	<-done
}
func (w WebBackend) StopBrowsing() { w.E.stopBrowsing() }

func (e *Engine) librarySnapshot() (webui.Status, []Item) {
	e.startBrowsing()
	e.libraryMu.Lock()
	defer e.libraryMu.Unlock()
	s := e.library.status
	s.Recordings = append([]webui.Recording(nil), s.Recordings...)
	return s, append([]Item(nil), e.library.items...)
}

func (w WebBackend) Status(ctx context.Context) (webui.Status, error) {
	if err := ctx.Err(); err != nil {
		return webui.Status{}, err
	}
	s, _ := w.E.librarySnapshot()
	// Status is a summary: source notes and audio registrations are never read.
	for i := range s.Recordings {
		s.Recordings[i] = librarySummary(s.Recordings[i])
	}
	return s, nil
}
func librarySummary(r webui.Recording) webui.Recording {
	issues := r.ManifestIssues
	r.Notes, r.Evidence, r.ManifestIssues = nil, nil, nil
	r.UnresolvedFFP = false
	r.Artwork, r.SelectedArtwork = nil, ""
	r = cloneWebRecording(r)
	for _, issue := range issues {
		r.Reasons = append(r.Reasons, issue.Summary())
	}
	return r
}

func (e *Engine) libraryWorker(ctx context.Context, wake <-chan struct{}, done chan<- struct{}) {
	defer close(done)
	for {
		select {
		case <-ctx.Done():
			return
		case <-wake:
		}
		e.libraryMu.Lock()
		// Drain coalesced requests before taking the current generation.
		for {
			select {
			case <-wake:
				continue
			default:
			}
			break
		}
		generation := e.library.generation
		work, cancel := context.WithCancel(ctx)
		e.library.cancel = cancel
		hook := e.library.validate
		full := e.library.refreshAll
		previous, oldItems := e.library.status, e.library.items
		e.libraryMu.Unlock()
		e.validateLibrary(work, generation, hook, full, previous, oldItems)
		cancel()
	}
}

func (e *Engine) publishLibrary(generation uint64, s webui.Status, items []Item) bool {
	e.libraryMu.Lock()
	defer e.libraryMu.Unlock()
	if e.library.stopped || generation != e.library.generation {
		return false
	}
	e.library.revision++
	s.Generation = e.library.revision
	e.library.status = s
	e.library.items = items
	e.library.processing.Store(&processingSnapshot{status: s, items: items})
	// Once discovery has published the inventory, a scoped change can
	// resume the remaining loading rows and keep unrelated results.
	e.library.refreshAll = s.Phase == "error"
	return true
}

func (e *Engine) readPreview(ctx context.Context, d catalog.Discovery, stampInputs func([]string, bool) map[string]media.FileStamp) (catalog.Recording, map[string]media.FileStamp, error) {
	if err := safePath(e.Source, d.Path); err != nil {
		return catalog.Recording{}, nil, err
	}
	var inputs map[string]media.FileStamp
	var observe func([]string, bool)
	if stampInputs != nil {
		observe = func(paths []string, symlinks bool) {
			inputs = stampInputs(paths, symlinks)
		}
	}
	fingerprint := func(path string) (catalog.Evidence, error) {
		e.previewMu.Lock()
		defer e.previewMu.Unlock()
		if stamp, ok := inputs[path]; ok {
			return e.browseCache.FingerprintStampedContext(ctx, path, stamp)
		}
		return e.browseCache.FingerprintContext(ctx, path)
	}
	r, err := e.DatePolicy().ValidateWithInventory(e.Source, d, fingerprint, observe)
	return r, inputs, err
}

func (e *Engine) validateLibrary(ctx context.Context, generation uint64, hook func(context.Context, catalog.Discovery) (catalog.Recording, error), full bool, previous webui.Status, oldItems []Item) {
	var ds []catalog.Discovery
	var err error
	if full {
		ds, err = catalog.Discover(e.Source)
	} else {
		for _, item := range oldItems {
			ds = append(ds, catalog.Discovery{ID: item.ID, Path: item.Path, RelativePath: item.RelativePath})
		}
	}
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		e.publishLibrary(generation, webui.Status{Phase: "error", Error: err.Error()}, nil)
		return
	}
	items := make([]Item, len(ds))
	rows := make([]webui.Recording, len(ds))
	finished := make([]bool, len(ds))
	completed := 0
	for i, d := range ds {
		items[i] = Item{Recording: catalog.Recording{ID: d.ID, Path: d.Path, RelativePath: d.RelativePath, Status: "loading"}}
		count := len(d.Files)
		if !full {
			count = previous.Recordings[i].TrackCount()
		}
		rows[i] = webui.Recording{ID: d.ID, Path: d.Path, RelativePath: d.RelativePath, Status: "loading", DiscoveredTrackCount: count}
		if !full && previous.Recordings[i].Status != "loading" {
			items[i], rows[i] = oldItems[i], previous.Recordings[i]
			finished[i] = true
			completed++
		}
	}
	s := webui.Status{Phase: "validating", Total: len(ds), Scanned: completed, Recordings: rows}
	if !e.publishLibrary(generation, s, items) {
		return
	}
	for completed < len(ds) {
		if ctx.Err() != nil {
			return
		}
		e.libraryMu.Lock()
		priority := e.library.priority
		e.libraryMu.Unlock()
		next := -1
		for i, d := range ds {
			if !finished[i] && (next < 0 || d.ID == priority) {
				next = i
				if d.ID == priority {
					break
				}
			}
		}
		i, d := next, ds[next]
		e.validationMu.RLock()
		err = nil
		item := items[i]
		var row webui.Recording
		var inputs map[string]media.FileStamp
		var state completedPreviewState
		var canCache, cached bool
		if ctx.Err() == nil {
			e.mu.Lock()
			state, canCache = e.completedState(d.ID)
			var raw []byte
			if canCache {
				raw = e.loadCompletedPreview(d.ID)
			}
			e.mu.Unlock()
			if hit, cachedRow, ok := e.cachedCompleted(d, state, raw); ok {
				item, row, cached = hit, cachedRow, true
			}
		}
		var r catalog.Recording
		var stampInputs func([]string, bool) map[string]media.FileStamp
		var savedAudio map[string]audioPreviewHash
		if canCache && !cached && hook == nil {
			savedAudio = e.store.loadAudioPreview(ctx, d.ID)
			stampInputs = func(paths []string, symlinks bool) map[string]media.FileStamp {
				stamps := completedInputStamps(paths, symlinks)
				e.restoreAudioPreview(stamps, savedAudio)
				return stamps
			}
		}
		// Notes may already have been parsed before a later track changed.
		// Retry the entire recording once with a fresh inventory.
		for attempt := 0; !cached && attempt < 2 && ctx.Err() == nil; attempt++ {
			if hook != nil {
				r, err = hook(ctx, d)
			} else {
				r, inputs, err = e.readPreview(ctx, d, stampInputs)
			}
			if !errors.Is(err, catalog.ErrFileChanged) {
				break
			}
		}
		failedJob := false
		if !cached && err == nil && ctx.Err() == nil {
			e.mu.Lock()
			if ctx.Err() == nil {
				item, err = e.decorate(r, true)
			}
			// Preview reports current validation. Earlier write and copy failures remain in History.
			if err == nil && e.Mode != DryRun && item.Status == "ready" && e.store != nil {
				jobs, x := e.store.History()
				if x == nil {
					for _, j := range jobs {
						if j.RecordingID == item.ID {
							failedJob = j.Status == "failed"
							break
						}
					}
				}
			}
			e.mu.Unlock()
		}
		// Notes are part of the immutable detail snapshot, read by this worker.
		if ctx.Err() != nil {
			e.validationMu.RUnlock()
			return
		}
		if err != nil {
			// Decoration can return an empty item. Keep the discovered identity for the error page.
			item = items[i]
			item.Status = "failed"
			if errors.Is(err, catalog.ErrFileChanged) {
				item.Status = "waiting"
			}
			item.ReviewReasons = []string{err.Error()}
			item.Fingerprint = ""
		}
		if !cached {
			row = webRecord(item)
			if item.settlingOnly && row.Status == "waiting" && row.PendingRecovery == "" && row.Fingerprint != "" {
				row.SettlingUntil = time.Unix(0, row.LastModified).Add(e.Settle)
				row.PreviewOnly = e.Mode == DryRun
			}
			if hook == nil && inputs != nil && item.Status == "completed" {
				e.mu.Lock()
				e.rememberCompleted(ctx, state, inputs, item, row)
				e.mu.Unlock()
			} else if hook == nil && inputs != nil && err == nil && (item.Status == "ready" || item.Status == "needs-review") {
				e.store.rememberAudioPreview(ctx, inputs, r, savedAudio)
			}
		}
		row.DiscoveredTrackCount = rows[i].DiscoveredTrackCount
		if failedJob {
			row.Status = "failed"
		}
		e.validationMu.RUnlock()
		if ctx.Err() != nil {
			return
		}
		items = append([]Item(nil), items...)
		items[i] = item
		rows = append([]webui.Recording(nil), rows...)
		rows[i] = row
		finished[i] = true
		completed++
		s.Recordings, s.Scanned = rows, completed
		if completed == len(ds) {
			s.Phase, s.Validated = "ready", true
		}
		if !e.publishLibrary(generation, s, items) {
			return
		}
	}
	if len(ds) == 0 || completed == len(ds) {
		if full && ctx.Err() == nil {
			recordings := make([]catalog.Recording, len(items))
			for i, item := range items {
				recordings[i] = item.Recording
			}
			e.previewMu.Lock()
			e.browseCache.Retain(recordings)
			e.previewMu.Unlock()
		}
		s.Phase, s.Validated = "ready", true
		e.publishLibrary(generation, s, items)
	}
}

func (e *Engine) prioritize(id string) {
	e.libraryMu.Lock()
	e.library.priority = id
	e.libraryMu.Unlock()
}

// Clone before registering playback IDs: snapshots must never be mutated by a request.
func cloneWebRecording(r webui.Recording) webui.Recording {
	r.Tracks = append([]webui.Track(nil), r.Tracks...)
	r.Artwork = append([]string(nil), r.Artwork...)
	r.Reasons = append([]string(nil), r.Reasons...)
	r.Evidence = append([]string(nil), r.Evidence...)
	r.ManifestIssues = slices.Clone(r.ManifestIssues)
	for i := range r.ManifestIssues {
		r.ManifestIssues[i].Missing = slices.Clone(r.ManifestIssues[i].Missing)
		r.ManifestIssues[i].Inaccessible = slices.Clone(r.ManifestIssues[i].Inaccessible)
	}
	r.Notes = append([]webui.Note(nil), r.Notes...)
	r.NotesChoices = append([]webui.NotesPreview(nil), r.NotesChoices...)
	metadata := make(map[string]string, len(r.Metadata))
	for k, v := range r.Metadata {
		metadata[k] = v
	}
	r.Metadata = metadata
	return r
}
