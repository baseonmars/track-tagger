package app

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"track-tagger/internal/catalog"
	"track-tagger/internal/filenameformat"
	"track-tagger/internal/media"
)

type Mode string

const (
	DryRun Mode = "dry-run"
	Write  Mode = "write"
	Copy   Mode = "copy"
)

type Options struct {
	Source, Destination, State string
	Mode                       Mode
	Settle                     time.Duration
	ReviewAmbiguousDates       bool
	KeepFilenames              bool
	FilenameFormat             string
	DisableAutomaticChecksums  bool
	DisableAutoFFP             bool
}
type Item struct {
	AutoFFP    bool     `json:"auto_ffp,omitempty"`
	FFP        *FFPPlan `json:"ffp,omitempty"`
	FFPOnly    bool     `json:"ffp_only,omitempty"`
	CleanupMD5 bool     `json:"cleanup_md5,omitempty"`
	catalog.Recording
	AutomaticChecksums    bool          `json:"-"` // Use the current setting when applying a saved plan.
	Reviewed              bool          `json:"Reviewed"`
	AutomaticDiscNumbers  bool          `json:"automatic_disc_numbers,omitempty"` // Freeze automatic numbering in saved plans and reviews.
	IdentifierSafeNames   bool          `json:"identifier_safe_names,omitempty"`
	FilenameFormat        string        `json:"filename_format,omitempty"`
	AddNotesSignature     bool          `json:"add_notes_signature,omitempty"`
	NotesTarget           string        `json:"notes_target,omitempty"`
	NotesPreview          *NotesPreview `json:"notes_preview,omitempty"`
	NotesSignatureEnabled bool          `json:"-"`
	NoShowNotes           bool          `json:"no_show_notes,omitempty"`
	notesChoices          []NotesPreview
	hasSavedReview        bool
	pendingRecovery       string
	renameBlocked         error
	pcmProofs             *pcmVerificationCache
}
type Plan struct {
	Version    int
	Source     string
	Recordings []Item
}
type Engine struct {
	reviewAmbiguousDates atomic.Bool
	filenameFormat       atomic.Value
	noteSuggestionsBusy  atomic.Bool
	strictFingerprint    func(string) (catalog.Evidence, error)
	Options
	store        *Store
	pcmProofs    pcmVerificationCache
	streams      map[string]playbackFile
	browseCache  catalog.BrowseCache
	outputCache  catalog.BrowseCache
	mu           sync.Mutex
	streamMu     sync.Mutex
	previewMu    sync.Mutex
	validationMu sync.RWMutex
	libraryMu    sync.Mutex
	library      libraryState
}

func New(o Options) (*Engine, error) {
	var err error
	if o.Mode == "" {
		o.Mode = DryRun
	}
	if o.Mode != DryRun && o.Mode != Write && o.Mode != Copy {
		return nil, errors.New("invalid mode")
	}
	o.Source, err = canonical(o.Source)
	if err != nil {
		return nil, err
	}
	st, err := os.Stat(o.Source)
	if err != nil {
		return nil, err
	}
	if !st.IsDir() {
		return nil, errors.New("source must be a directory")
	}
	if o.Mode == Copy {
		if o.Destination == "" {
			return nil, errors.New("copy requires destination")
		}
		o.Destination, err = canonical(o.Destination)
		if err != nil {
			return nil, err
		}
		if err = rejectOverlap(o.Source, o.Destination); err != nil {
			return nil, err
		}
	}
	if o.State == "" {
		base, err := os.UserConfigDir()
		if err != nil {
			return nil, err
		}
		o.State = filepath.Join(base, "track-tagger")
	}
	o.State, err = canonical(o.State)
	if err != nil {
		return nil, err
	}
	if err = rejectOverlap(o.Source, o.State); err != nil {
		return nil, fmt.Errorf("application storage: %w", err)
	}
	if o.Destination != "" {
		if err = rejectOverlap(o.Destination, o.State); err != nil {
			return nil, err
		}
	}
	o.FilenameFormat = effectiveFilenameFormat(o.FilenameFormat)
	if err := filenameformat.Validate(o.FilenameFormat); err != nil {
		return nil, err
	}
	e := &Engine{Options: o}
	e.filenameFormat.Store(o.FilenameFormat)
	e.reviewAmbiguousDates.Store(o.ReviewAmbiguousDates)
	return e, nil
}
func (e *Engine) OpenStorage() error {
	if e.store != nil {
		return nil
	}
	s, err := OpenStore(e.State)
	if err == nil {
		e.store = s
	}
	return err
}
func (e *Engine) Close() error {
	e.stopBrowsing()
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.store != nil {
		return e.store.Close()
	}
	return nil
}
func evidence(r catalog.Recording) string {
	b, _ := json.Marshal(r.Evidence)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}
func (e *Engine) Scan() (Plan, error) { e.mu.Lock(); defer e.mu.Unlock(); return e.scan(false) }
func (e *Engine) browse() (Plan, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.scan(true)
}
func (e *Engine) scan(browse bool) (Plan, error) {
	var rs []catalog.Recording
	var err error
	if browse {
		e.previewMu.Lock()
		rs, err = e.DatePolicy().ScanCached(e.Source, &e.browseCache)
		e.previewMu.Unlock()
	} else {
		rs, err = e.DatePolicy().Scan(e.Source)
	}
	p := Plan{Version: 1, Source: e.Source}
	if err != nil {
		return p, err
	}
	for _, r := range rs {
		item, err := e.decorate(r, browse)
		if err != nil {
			return p, err
		}
		p.Recordings = append(p.Recordings, item)
	}
	return p, nil
}

// decorate uses current saved decisions; callers hold the writer mutex.
func (e *Engine) decorate(r catalog.Recording, browse bool) (Item, error) {
	r.RenameFiles = !e.KeepFilenames && !r.PlaybackOnly
	item := Item{Recording: r, AutomaticDiscNumbers: true, IdentifierSafeNames: true, FilenameFormat: e.FilenameFormat()}
	staleReview := false
	if e.store != nil {
		var saved Item
		ev, ok, err := e.store.review(r.ID, &saved)
		if err != nil {
			return Item{}, err
		}
		if ok {
			if ev == evidence(r) && sameTrackFiles(saved.Tracks, r.Tracks) {
				item = saved
				item.FilenameFormat = effectiveFilenameFormat(item.FilenameFormat)
				item.NoShowNotes = false
				item.hasSavedReview = true
				item.Evidence = r.Evidence
				item.Notes = r.Notes
				item.TechnicalReports = r.TechnicalReports
				item.ManifestIssues = r.ManifestIssues
				// Saved reviews may still contain itemized diagnostics from older versions.
				item.ReviewReasons = slices.DeleteFunc(item.ReviewReasons, func(reason string) bool {
					return strings.HasPrefix(reason, "manifest references missing file: ")
				})
				item.Fingerprint = r.Fingerprint
				item.ContinuousSetNumbering = r.ContinuousSetNumbering
				item.FilenameDateEvidence = r.FilenameDateEvidence
				if r.Status == "waiting" {
					item.ReviewReasons = r.ReviewReasons
				}
			} else {
				staleReview = true
				item.ReviewReasons = append(item.ReviewReasons, "saved review is stale: inputs changed")
				item.Status = "needs-review"
			}
		}
	}
	approvedFFP := item.FFP
	item.AutoFFP = !e.DisableAutoFFP && (!item.hasSavedReview || item.AutoFFP)
	item.FFP, item.FFPOnly = nil, false
	item.AutomaticChecksums = !e.DisableAutomaticChecksums
	item.pcmProofs = &e.pcmProofs
	waiting := r.Status == "waiting"
	settling := false
	for _, ev := range r.Evidence {
		if time.Since(time.Unix(0, ev.ModTime)) < e.Settle {
			settling = true
			break
		}
	}
	for _, t := range item.Tracks {
		if !catalog.CanTag(t.Path) {
			continue
		}
		info, err := media.InspectMetadata(t.Path)
		if err != nil {
			waiting = true
			item.ReviewReasons = append(item.ReviewReasons, filepath.Base(t.Path)+": "+err.Error())
			continue
		}
		if !item.Reviewed {
			for k, v := range t.Tags {
				if old := info.Tags[k]; old != "" && old != v {
					item.ReviewReasons = append(item.ReviewReasons, filepath.Base(t.Path)+": existing "+k+" conflicts")
				}
			}
		}
	}
	if waiting {
		item.Status = "waiting"
	} else if len(item.ReviewReasons) > 0 && !item.Reviewed {
		item.Status = "needs-review"
	} else {
		item.Status = "ready"
	}
	// Our own replacements update source mtimes. A matching write completion
	// and matching output hashes still establish that the current job is done.
	if item.Status == "ready" && (!settling || e.Mode == Write) && e.store != nil && (e.Mode == Copy || !renameWouldChange(item)) {
		var done string
		err := e.store.db.QueryRow("SELECT evidence FROM completions WHERE id=?", e.completionKey(item.ID)).Scan(&done)
		if err == nil && done == evidence(r) {
			unchanged := true
			paths := []string{}
			if e.Mode == Copy {
				for _, ev := range item.Evidence {
					if item.CleanupMD5 && strings.EqualFold(filepath.Ext(ev.Path), ".md5") || item.AutoFFP && strings.EqualFold(filepath.Ext(ev.Path), ".ffp") {
						target, x := e.destination(ev.Path)
						if x != nil {
							return Item{}, x
						}
						if _, x = os.Lstat(target); os.IsNotExist(x) {
							owned, x := e.store.companionOutput(target, ev.SHA256, "")
							if x != nil {
								return Item{}, x
							}
							if owned {
								continue
							}
						}
					}
					paths = append(paths, ev.Path)
				}
			} else {
				for _, t := range item.Tracks {
					if !t.Skip {
						paths = append(paths, t.Path)
					}
				}
			}
			for _, path := range paths {
				target, x := e.destination(path)
				if e.Mode == Copy && item.RenameFiles {
					for _, t := range item.Tracks {
						if t.Path == path {
							target = item.renameDestination(target, t)
							break
						}
					}
				}
				if x != nil {
					unchanged = false
					break
				}
				var h string
				if browse {
					ev, err := e.outputCache.FingerprintStamped(target)
					h, x = ev.SHA256, err
				} else {
					h, x = media.Hash(target)
				}
				known, y := e.store.known(target)
				if x != nil || y != nil || h != known || known == "" {
					unchanged = false
					break
				}
			}
			if unchanged {
				item.Status = "completed"
			}
		}
	}
	if settling && item.Status != "completed" {
		waiting = true
		item.Status = "waiting"
	}
	var err error
	item.NotesSignatureEnabled, err = e.showNotesSignature()
	if err != nil {
		return Item{}, err
	}
	item.NotesPreview = nil
	item.clearUnusedReportTarget()
	if item.notesReportTargetNeedsReview() && item.Status != "waiting" {
		item.Status = "needs-review"
		item.ReviewReasons = append(item.ReviewReasons, notesReportTargetReview)
	}
	notes := showNotes(item)
	automaticSignature := item.NotesSignatureEnabled && !item.hasSavedReview && !item.PlaybackOnly
	if automaticSignature {
		item.AddNotesSignature = len(notes) > 0
		item.NotesTarget = notesTarget(item)
	}
	signable, alreadySigned := e.previewSignature(&item)
	if automaticSignature {
		if len(notes) == 1 {
			// An unavailable note does not prevent otherwise safe tagging.
			item.AddNotesSignature = signable
		} else if item.AddNotesSignature {
			item.AddNotesSignature = !alreadySigned && slices.ContainsFunc(item.notesChoices, func(note NotesPreview) bool {
				return note.Addition != ""
			})
			if item.AddNotesSignature && (item.Status == "ready" || item.Status == "completed") {
				item.ReviewReasons = append(item.ReviewReasons, "choose which show-notes file to sign")
				item.Status = "needs-review"
			}
		}
	}
	if item.Status == "completed" && item.NotesPreview != nil && item.NotesPreview.Addition != "" {
		if settling {
			item.Status = "waiting"
		} else {
			item.Status = "ready"
		}
	}
	if !waiting && !settling && !r.PlaybackOnly && !item.Reviewed && !staleReview && len(notes) == 0 && !slices.Contains(r.ReviewReasons, catalog.SymlinkReviewReason) {
		item.NoShowNotes = true
		item.Status = "completed"
		item.ReviewReasons = nil
		item.RenameFiles = false
		item.Artwork = ""
	}
	if item.Status == "ready" {
		if err := item.validateFilenameFormat(); err != nil {
			item.Status = "needs-review"
			item.renameBlocked = err
			item.ReviewReasons = append(item.ReviewReasons, err.Error())
		}
	}
	if !r.PlaybackOnly && !item.NoShowNotes && !waiting && (item.Status != "completed" || e.Mode != DryRun) {
		err := e.decorateFFP(&item, browse)
		if err == nil && item.hasSavedReview && item.AutoFFP && !item.FFPOnly && item.Status != "completed" {
			if browse && approvedFFP != nil {
				// The saved review already verified its PCM and source evidence.
				// A header-only browse cannot reconstruct that proof.
				item.FFP, err = e.approvedFFPForDestination(approvedFFP)
			} else {
				err = e.checkApprovedFFP(approvedFFP, item.FFP)
			}
		}
		if err != nil {
			item.Status = "needs-review"
			item.renameBlocked = err
			item.ReviewReasons = append(item.ReviewReasons, err.Error())
		}
	}
	renaming := renameWouldChange(item)
	if item.Status == "ready" && (renaming || (item.AutomaticChecksums && len(md5ManifestPaths(item)) > 0)) {
		var removals []string
		var err error
		if browse && renaming && item.Reviewed && item.CleanupMD5 {
			// The browse cache is a preview. Apply evaluates exact eligibility.
			for _, ev := range item.Evidence {
				if strings.EqualFold(filepath.Ext(ev.Path), ".md5") {
					removals = append(removals, ev.Path)
				}
			}
		} else {
			var decisions []manifestDecision
			decisions, err = e.planMD5(item)
			removals = md5RemovalPaths(decisions)
		}
		if err == nil {
			if renaming {
				err = checkRenameManifests(item, removals...)
			} else {
				_, err = e.automaticTagMD5(item, removals)
			}
		}
		if err != nil {
			item.Status = "needs-review"
			item.renameBlocked = err
			item.ReviewReasons = append(item.ReviewReasons, err.Error())
		}
	}
	if e.store != nil && item.Status != "waiting" {
		var hold string
		if e.store.db.QueryRow("SELECT id FROM holds WHERE id=?", item.ID).Scan(&hold) == nil {
			item.NoShowNotes = false
			item.Status = "needs-review"
			item.Reviewed = false
			item.ReviewReasons = append(item.ReviewReasons, "metadata was undone; review to resume tagging")
		}
	}
	if r.PlaybackOnly {
		item.PlaybackOnly = true
		item.RenameFiles = false
		item.Reviewed = false
		if !waiting {
			item.Status = "playback-only"
		}
	}
	if e.store != nil {
		pending, err := e.store.pendingRenameJobs(e.Source, item.ID)
		if err != nil {
			return Item{}, err
		}
		item.pendingRecovery = e.pendingReviewRecoveryMessage(pending)
		for _, job := range pending {
			if e.matchesPendingRename(job) {
				item.Status = "waiting"
				item.NoShowNotes = false
				break
			}
		}
	}
	return item, nil
}

func validateReview(base catalog.Recording, item *Item) error {
	if base.PlaybackOnly {
		return errors.New("this recording is playback-only; metadata writing currently supports FLAC-only recordings")
	}
	if strings.TrimSpace(item.Artist) == "" || strings.TrimSpace(item.Album) == "" {
		return errors.New("artist and album are required")
	}
	item.Date = strings.TrimSpace(item.Date)
	if item.DateUnknown {
		if item.Date != "" {
			return errors.New("date must be empty when Date unknown is selected")
		}
	} else {
		if item.Date == "" {
			return errors.New("enter a date or explicitly select Date unknown")
		}
		if err := catalog.ValidateDate(item.Date); err != nil {
			return err
		}
	}
	if err := validateTrackMappings(base.Tracks, item.Tracks); err != nil {
		return err
	}
	if item.Artwork != "" {
		found := false
		for _, a := range base.ArtworkCandidates {
			if a == item.Artwork {
				found = true
			}
		}
		if !found {
			return errors.New("artwork must be a discovered image")
		}
	}
	for i := range item.Tracks {
		item.Tracks[i].Artist = strings.TrimSpace(item.Tracks[i].Artist)
	}
	catalog.RefreshPlan(&item.Recording)
	return nil
}
func validateTrackMappings(base, proposed []catalog.Track) error {
	if len(base) != len(proposed) {
		return errors.New("review must map every discovered audio file")
	}
	files := map[string]bool{}
	for _, t := range base {
		files[t.Path] = true
	}
	keys := map[string]string{}
	for _, t := range proposed {
		if !files[t.Path] {
			return fmt.Errorf("duplicate or unknown file %s", t.Path)
		}
		delete(files, t.Path)
		if t.Skip {
			continue
		}
		if t.Number < 1 || t.Disc < 1 || strings.TrimSpace(t.Title) == "" {
			return fmt.Errorf("%s needs a title and positive disc/track numbers, or select Leave this file untouched", filepath.Base(t.Path))
		}
		key := fmt.Sprintf("%d/%d", t.Disc, t.Number)
		if other := keys[key]; other != "" {
			return fmt.Errorf("duplicate disc/track mapping for %s and %s", filepath.Base(other), filepath.Base(t.Path))
		}
		keys[key] = t.Path
	}
	if len(keys) == 0 {
		return errors.New("map at least one audio file")
	}
	return nil
}

func (e *Engine) SaveReview(id string, item Item) error {
	e.invalidateRecordings(id)
	e.validationMu.Lock()
	defer e.validationMu.Unlock()
	defer e.invalidateRecordings(id)
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.OpenStorage(); err != nil {
		return err
	}
	unlock, err := e.lockReviewSave(id)
	if err != nil {
		return err
	}
	defer unlock()
	r, err := e.strictRecording(id, item.Path)
	if err != nil {
		return err
	}
	return e.saveReview(r, item)
}

// recording locates an ID without reading unrelated file contents.
func (e *Engine) recording(id string) (catalog.Recording, error) {
	path, err := e.recordingPath(id)
	if err != nil {
		return catalog.Recording{}, err
	}
	return e.strictRecording(id, path)
}
func (e *Engine) recordingPath(id string) (string, error) {
	e.libraryMu.Lock()
	path := ""
	for _, item := range e.library.items {
		if item.ID == id {
			path = item.Path
			break
		}
	}
	e.libraryMu.Unlock()
	if path != "" {
		return path, nil
	}
	ds, err := catalog.Discover(e.Source)
	if err != nil {
		return "", err
	}
	for _, d := range ds {
		if d.ID == id {
			return d.Path, nil
		}
	}
	return "", errors.New("recording not found")
}
func (e *Engine) strictRecording(id, path string) (catalog.Recording, error) {
	if err := safePath(e.Source, path); err != nil {
		return catalog.Recording{}, err
	}
	fingerprint := e.strictFingerprint
	if fingerprint == nil {
		fingerprint = catalog.Fingerprint
	}
	r, err := e.DatePolicy().Validate(e.Source, catalog.Discovery{ID: id, Path: path}, fingerprint)
	if err != nil {
		return r, err
	}
	if r.ID != id {
		return r, errors.New("recording path changed")
	}
	return r, nil
}

// lockReviewSave checks the journal while holding the same cross-process lock
// as recovery. Check before discovery, since recovery may have moved all tracks aside.
func (e *Engine) lockReviewSave(id string) (func(), error) {
	if id == "" {
		return nil, errors.New("recording not found")
	}
	unlock, err := e.store.acquire()
	if err != nil {
		return nil, err
	}
	pending, err := e.store.pendingRenameJobs(e.Source, id)
	if err == nil {
		if message := e.pendingReviewRecoveryMessage(pending); message != "" {
			err = errors.New(message)
		}
	}
	if err != nil {
		unlock()
		return nil, err
	}
	return unlock, nil
}

func (e *Engine) saveReview(r catalog.Recording, item Item) error {
	if r.Fingerprint != item.Fingerprint || evidence(r) != evidence(item.Recording) {
		return errors.New("inputs changed; refresh before reviewing")
	}
	if err := validateReview(r, &item); err != nil {
		return err
	}
	previous, err := e.previousReviewOrDefault(r)
	if err != nil {
		return err
	}
	previous.TechnicalReports = r.TechnicalReports
	if item.NotesTarget == "" && (item.AddNotesSignature || item.CleanupMD5) && previous.notesReportTargetNeedsReview() {
		return errors.New(notesReportTargetReview)
	}
	if err := validateNotesTarget(&item, r); err != nil {
		return err
	}
	enabled, err := e.showNotesSignature()
	if err != nil {
		return err
	}
	if !enabled && item.AddNotesSignature {
		return errors.New("enable the show-notes signature in Settings before approving it")
	}
	item.NotesPreview = nil
	item.ID, item.Path, item.RelativePath = r.ID, r.Path, r.RelativePath
	item.Evidence, item.Fingerprint = r.Evidence, r.Fingerprint
	item.Reviewed, item.Status = true, "ready"
	item.NoShowNotes = false
	item.IdentifierSafeNames = previous.IdentifierSafeNames
	item.AutomaticDiscNumbers = previous.AutomaticDiscNumbers
	if item.FilenameFormat != "" && item.FilenameFormat != previous.FilenameFormat {
		return errors.New("the filename format changed; refresh before reviewing")
	}
	item.FilenameFormat = previous.FilenameFormat
	item.ContinuousSetNumbering = r.ContinuousSetNumbering
	item.FilenameDateEvidence = r.FilenameDateEvidence
	if err := item.validateFilenameFormat(); err != nil {
		return err
	}
	item.AutoFFP = !e.DisableAutoFFP
	item.FFPOnly = false
	item.FFP, err = e.planFFP(item, nil, true, ffpStrict)
	if err != nil {
		return err
	}
	return e.store.saveReviewDecision(r.ID, evidence(r), item, e.completionKey(r.ID), !sameItemProposal(previous, item) || e.checkApprovedFFP(previous.FFP, item.FFP) != nil)
}

func (e *Engine) previousReviewOrDefault(r catalog.Recording) (Item, error) {
	if e.store != nil {
		var previous Item
		previousEvidence, existed, err := e.store.review(r.ID, &previous)
		if err != nil {
			return Item{}, err
		}
		if existed && previousEvidence == evidence(r) && sameTrackFiles(previous.Tracks, r.Tracks) {
			previous.FilenameFormat = effectiveFilenameFormat(previous.FilenameFormat)
			return previous, nil
		}
	}
	r.RenameFiles = !e.KeepFilenames
	return Item{Recording: r, AutomaticDiscNumbers: true, IdentifierSafeNames: true, FilenameFormat: e.FilenameFormat(), AutoFFP: !e.DisableAutoFFP}, nil
}

func planIDs(p Plan) []string {
	ids := make([]string, 0, len(p.Recordings))
	for _, r := range p.Recordings {
		ids = append(ids, r.ID)
	}
	return ids
}
func (e *Engine) Apply(p Plan) ([]string, error) {
	e.invalidateRecordings(planIDs(p)...)
	e.validationMu.Lock()
	defer e.validationMu.Unlock()
	defer e.invalidateRecordings(planIDs(p)...)
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.applyLocked(p, nil)
}
func (e *Engine) applyLocked(p Plan, check func(Item) error) ([]string, error) {
	if p.Version != 1 || p.Source != e.Source {
		return nil, errors.New("plan source/version mismatch")
	}
	if e.Mode == DryRun {
		return nil, errors.New("media changes disabled: select --write or --copy")
	}
	if err := e.OpenStorage(); err != nil {
		return nil, err
	}
	unlock, err := e.store.acquire()
	if err != nil {
		return nil, err
	}
	defer unlock()
	if err = e.recover(); err != nil {
		return nil, err
	}
	var resumed map[string]renameBatch
	if ids := planIDs(p); len(ids) > 0 {
		resumed, err = e.resumeRenames("", ids...)
		if err != nil {
			return nil, err
		}
	}
	var ids []string
	for _, item := range p.Recordings {
		if item.Status != "ready" {
			continue
		}
		if b, ok := resumed[item.ID]; ok {
			if check != nil {
				if err = check(b.Item); err != nil {
					return ids, err
				}
				ids = append(ids, b.Job)
				continue
			}
			if b.Item.Reviewed == item.Reviewed && SameInputs(b.Item.Recording, item.Recording) && sameItemProposal(b.Item, item) && e.checkApprovedFFP(item.FFP, b.Item.FFP) == nil {
				ids = append(ids, b.Job)
				continue
			}
		}
		if check != nil && item.Path == "" {
			item.Path, err = e.recordingPath(item.ID)
			if err != nil {
				return ids, err
			}
		}
		base, err := e.strictRecording(item.ID, item.Path)
		if err != nil || (check == nil && evidence(base) != evidence(item.Recording)) {
			return ids, errors.New("plan is stale: recording inputs changed")
		}
		if check != nil {
			current, x := e.decorate(base, false)
			if x != nil {
				return ids, x
			}
			if x = check(current); x != nil {
				return ids, x
			}
			// Use the freshly validated, current saved proposal.
			item = current
		}
		if item.Path != base.Path {
			return ids, errors.New("plan path changed")
		}
		if !item.Reviewed && len(showNotes(Item{Recording: base})) == 0 {
			return ids, errors.New("recording has no show notes; approve a manual review to apply")
		}
		if err = validateReview(base, &item); err != nil {
			return ids, err
		}
		if err = validateNotesTarget(&item, base); err != nil {
			return ids, err
		}
		item.NotesSignatureEnabled, err = e.showNotesSignature()
		if err != nil {
			return ids, err
		}
		if item.NotesSignatureEnabled && item.AddNotesSignature && !item.Reviewed && len(showNotes(item)) != 1 {
			return ids, errors.New("choose which show-notes file to sign in a review")
		}
		if base.Status == "waiting" {
			return ids, errors.New("recording is waiting for local complete files")
		}
		// A frozen plan keeps its own filename policy.
		item.FilenameFormat = effectiveFilenameFormat(item.FilenameFormat)
		if err := filenameformat.Validate(item.FilenameFormat); err != nil {
			return ids, fmt.Errorf("invalid saved filename format: %w", err)
		}
		item.ContinuousSetNumbering = base.ContinuousSetNumbering
		item.FilenameDateEvidence = base.FilenameDateEvidence
		item.AutomaticChecksums = !e.DisableAutomaticChecksums
		item.pcmProofs = &e.pcmProofs
		if e.DisableAutoFFP {
			if item.FFPOnly {
				continue
			}
			item.AutoFFP, item.FFP = false, nil
		}
		if item.FFPOnly {
			current, err := e.decorate(base, false)
			if err != nil || !current.FFPOnly || current.Status != "ready" || !sameItemProposal(current, item) {
				return ids, errors.New("fingerprint backfill changed; scan again")
			}
		}
		if !item.Reviewed && !sameTagProposal(base, item.Recording) {
			return ids, errors.New("edited plans require Reviewed: true")
		}
		if !item.Reviewed && len(base.ReviewReasons) > 0 {
			return ids, errors.New("recording requires review")
		}
		for _, ev := range base.Evidence {
			if time.Since(time.Unix(0, ev.ModTime)) < e.Settle {
				return ids, errors.New("recording is still settling")
			}
		}
		id, err := e.applyItem(item)
		if id != "" {
			ids = append(ids, id)
		}
		if err != nil {
			return ids, err
		}
	}
	return ids, nil
}
func (e *Engine) destination(src string) (string, error) {
	if err := safePath(e.Source, src); err != nil {
		return "", err
	}
	if e.Mode != Copy {
		return src, nil
	}
	rel, err := filepath.Rel(e.Source, src)
	if err != nil {
		return "", err
	}
	p := filepath.Join(e.Destination, rel)
	return p, safePath(e.Destination, p)
}
func (e *Engine) targetAllowed(target string) (string, error) {
	root := e.Source
	if e.Mode == Copy {
		root = e.Destination
	}
	if err := safePath(root, target); err != nil {
		return "", err
	}
	h, err := media.Hash(target)
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if e.Mode == Write {
		return h, nil
	}
	known, err := e.store.known(target)
	if err != nil {
		return "", err
	}
	if known == "" || known != h {
		return "", fmt.Errorf("destination collision or external edit: %s", target)
	}
	return h, nil
}
func (e *Engine) applyItem(item Item) (id string, err error) {
	var rename []renameOutput
	if !item.FFPOnly {
		rename, err = e.renameMoves(item)
		if err != nil {
			return "", err
		}
	}
	if item.AutoFFP {
		var outputs []renameOutput
		if item.FFPOnly {
			outputs, err = e.ffpOnlyOutputs(item)
		} else {
			outputs, _, err = e.renameOutputs(item, true)
		}
		if err != nil {
			return "", err
		}
		actual, err := e.planFFP(item, outputs, item.Reviewed, ffpStrict)
		if err != nil {
			return "", err
		}
		if err = e.checkApprovedFFP(item.FFP, actual); err != nil {
			return "", err
		}
		item.FFP = actual
		if actual != nil {
			rename = outputs
		}
	} else {
		item.FFP = nil
	}
	if item.FFPOnly {
		return e.applyFFPOnly(item, rename)
	}
	removals, err := e.planMD5(item)
	if err != nil {
		return "", err
	}
	var verifiedMD5 map[string]*renameMD5
	removePaths := md5RemovalPaths(removals)
	if len(rename) > 0 && item.RenameFiles && renameMovesAudio(item, rename) {
		verifiedMD5 = make(map[string]*renameMD5)
		if err = validateRenameManifests(item, verifiedMD5, removePaths...); err != nil {
			return "", err
		}
	} else if verifiedMD5, err = e.automaticTagMD5(item, removePaths); err != nil {
		return "", err
	}
	if len(rename) > 0 {
		return e.applyRename(item, rename, removals, verifiedMD5)
	}
	if len(verifiedMD5) > 0 {
		outputs, _, err := e.renameOutputs(item, true)
		if err != nil {
			return "", err
		}
		return e.applyRename(item, outputs, removals, verifiedMD5)
	}
	if e.Mode == Write {
		for _, ev := range item.Evidence {
			if !strings.EqualFold(filepath.Ext(ev.Path), ".md5") {
				continue
			}
			managed, err := e.store.rewrittenManifest(ev.Path)
			if err != nil {
				return "", err
			}
			if managed {
				// Stage the related files together even when the filenames will stay the same.
				outputs, _, err := e.renameOutputs(item, false)
				if err != nil {
					return "", err
				}
				return e.applyRename(item, outputs, removals, nil)
			}
		}
	}
	type output struct {
		src, target string
		tags        map[string]string
		art         string
		audio       bool
		skipTags    bool
	}
	var outputs []output
	omitted := map[string]bool{}
	if e.Mode == Copy && item.CleanupMD5 {
		for _, ev := range item.Evidence {
			if !strings.EqualFold(filepath.Ext(ev.Path), ".md5") {
				continue
			}
			target, err := e.destination(ev.Path)
			if err != nil {
				return "", err
			}
			hash, err := e.targetAllowed(target)
			if err != nil {
				return "", err
			}
			if hash != "" {
				continue
			}
			omitted[ev.Path], err = e.store.companionOutput(target, ev.SHA256, "")
			if err != nil {
				return "", err
			}
		}
	}
	removals = slices.DeleteFunc(removals, func(removal manifestDecision) bool { return omitted[removal.Path] })
	var lines []string
	for _, removal := range removals {
		lines = append(lines, removal.cleanupLine(item.Path, false))
	}
	var note notesEdit
	if item.NotesSignatureEnabled && item.AddNotesSignature {
		lines = append(lines, notesSignature)
	}
	if len(lines) > 0 {
		note = e.planNotesEdit(item, notesTarget(item), lines...)
		if note.replacement == nil && !note.alreadyPresent {
			return "", errors.New(note.Reason)
		}
	}
	for _, t := range item.Tracks {
		if t.Skip && e.Mode == Write {
			continue
		}
		dest, x := e.destination(t.Path)
		if x != nil {
			return "", x
		}
		outputs = append(outputs, output{t.Path, dest, t.Tags, item.Artwork, true, t.Skip})
	}
	if e.Mode == Copy {
		for _, ev := range item.Evidence {
			if omitted[ev.Path] || strings.EqualFold(filepath.Ext(ev.Path), ".flac") {
				continue
			}
			dest, x := e.destination(ev.Path)
			if x != nil {
				return "", x
			}
			// A newly copied notes file supplies the bytes Undo will restore.
			// An existing copy is replaced once, preserving its actual prior bytes.
			if note.replacement != nil && note.Source == ev.Path {
				hash, x := e.targetAllowed(dest)
				if x != nil {
					return "", x
				}
				if hash != "" {
					continue
				}
			}
			outputs = append(outputs, output{src: ev.Path, target: dest})
		}
	}

	sort.Slice(outputs, func(i, j int) bool { return outputs[i].src < outputs[j].src })
	if e.Mode == Copy {
		for _, o := range outputs {
			if _, err = e.targetAllowed(o.target); err != nil {
				return "", err
			}
		}
	}
	summary := "Metadata update."
	if len(removals) > 0 {
		names := make([]string, 0, len(removals))
		for _, removal := range removals {
			name, err := filepath.Rel(item.Path, removal.Path)
			if err != nil {
				return "", err
			}
			names = append(names, filepath.ToSlash(name))
		}
		summary += " Approved MD5 cleanup for " + strings.Join(names, ", ") + "."
	}
	id, err = e.store.newJob(item.ID, summary)
	if err != nil {
		return "", err
	}
	defer func() {
		status := "completed"
		if err != nil {
			status = "failed"
		}
		if x := e.store.jobStatus(id, status); err == nil {
			err = x
		}
	}()
	sourceHashes := make(map[string]string, len(item.Evidence))
	for _, ev := range item.Evidence {
		sourceHashes[ev.Path] = ev.SHA256
	}
	skipped := make(map[string]string)
	for _, o := range outputs {
		var in media.Info
		var before, sourceHash string
		var original []byte
		var x error
		if o.audio {
			in, x = media.Inspect(o.src)
			if x != nil {
				return id, x
			}
			sourceHash = in.FileHash
			if sourceHash != sourceHashes[o.src] {
				return id, fmt.Errorf("source changed while staging: %s", o.src)
			}
		} else {
			sourceHash, x = media.Hash(o.src)
			if x != nil {
				return id, x
			}
		}
		if e.Mode == Write {
			before = sourceHash
		} else {
			before, x = e.targetAllowed(o.target)
			if x != nil {
				return id, x
			}
			if !o.audio && before != "" && before != sourceHash {
				preserved, x := e.store.companionOutput(o.target, sourceHash, before)
				if x != nil {
					return id, x
				}
				if preserved {
					skipped[o.target] = before
					continue
				}
			}
		}
		if o.audio {
			original = in.Metadata
			if !item.Reviewed {
				for k, v := range o.tags {
					if old := in.Tags[k]; old != "" && old != v {
						return id, fmt.Errorf("existing %s conflicts in %s", k, o.src)
					}
				}
			}
			if before != "" && e.Mode == Copy {
				prior, x := media.Inspect(o.target)
				if x != nil {
					return id, x
				}
				if prior.FileHash != before {
					return id, errors.New("destination changed before staging")
				}
				if prior.AudioHash != in.AudioHash {
					return id, errors.New("source audio differs from the existing copy; use a new destination")
				}
				original = prior.Metadata
			}
			if o.skipTags && before != "" {
				skipped[o.target] = before
				continue
			}
		}
		if err = os.MkdirAll(filepath.Dir(o.target), 0755); err != nil {
			return id, err
		}
		temp, x := os.CreateTemp(filepath.Dir(o.target), ".track-tagger-*")
		if x != nil {
			return id, x
		}
		tempName := temp.Name()
		temp.Close()
		os.Remove(tempName)
		var after string
		x = func() error {
			defer os.Remove(tempName)
			if o.audio && !o.skipTags {
				staged, x := media.StageInspected(o.src, tempName, in, o.tags, o.art, item.Reviewed)
				if x != nil {
					return x
				}
				after = staged.FileHash
			} else {
				original = nil
				if x := copyFile(o.src, tempName); x != nil {
					return x
				}
				after, x = media.Hash(tempName)
				if x != nil {
					return x
				}
			}
			if before == after {
				skipped[o.target] = after
				return nil
			}
			if x = e.revalidate(item); x != nil {
				return x
			}
			check, x := media.Hash(o.src)
			if x != nil || check != sourceHash {
				return errors.New("source changed while staging")
			}
			check, x = e.targetAllowed(o.target)
			if x != nil || check != before {
				return errors.New("destination changed while staging")
			}
			fid, x := e.store.journal(FileJournal{JobID: id, Source: o.src, Target: o.target, BeforeHash: before, AfterHash: after, Metadata: original})
			if x != nil {
				return x
			}
			if x = media.Replace(tempName, o.target); x != nil {
				return x
			}
			return e.store.finishFile(fid, o.target, after, "committed")
		}()
		if x != nil {
			return id, x
		}
		// Own writes change evidence. Rebase only the file just committed, never other inputs.
		if e.Mode == Write {
			for i := range item.Evidence {
				if item.Evidence[i].Path == o.src {
					st, x := os.Stat(o.src)
					if x != nil {
						return id, x
					}
					item.Evidence[i].SHA256 = after
					item.Evidence[i].Size = st.Size()
					item.Evidence[i].ModTime = st.ModTime().UnixNano()
				}
			}
		}
	}
	if err = e.removeMD5(id, &item, removals, skipped); err != nil {
		return id, err
	}
	if note.replacement != nil {
		if err = e.commitCompanion(id, &item, note.Source, note.Target, note.beforeHash, note.replacement, false); err != nil {
			return id, err
		}
	}
	fresh, x := e.revalidateRecording(item)
	if x != nil {
		return id, x
	}
	for target, want := range skipped {
		got, x := e.targetAllowed(target)
		if x != nil {
			return id, fmt.Errorf("revalidate unchanged output %s: %w", target, x)
		}
		if got != want {
			return id, fmt.Errorf("unchanged output changed before completion: %s", target)
		}
	}
	item.Fingerprint = fresh.Fingerprint
	if err = e.store.finishCompletion(e.completionKey(item.ID), evidence(item.Recording), skipped); err != nil {
		return id, err
	}
	if item.Reviewed {
		item.Evidence = fresh.Evidence
		item.NotesPreview = nil
		if err = e.store.saveReview(item.ID, evidence(item.Recording), item); err != nil {
			return id, err
		}
	}
	return id, nil
}
func (e *Engine) completionKey(id string) string {
	return string(e.Mode) + "|" + e.Destination + "|" + id
}
func copyFile(src, dst string) error {
	if err := media.CheckLocal(src); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	st, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, st.Mode().Perm())
	if err != nil {
		return err
	}
	defer out.Close()
	if _, err = out.ReadFrom(in); err != nil {
		return err
	}
	if err = out.Sync(); err != nil {
		return err
	}
	return out.Close()
}
func (e *Engine) recover() error {
	files, err := e.store.pendingFiles()
	if err != nil {
		return err
	}
	if len(files) > 0 {
		// Interrupted work can belong to a different recording than this request.
		e.invalidateLibrary()
		defer e.invalidateLibrary()
	}
	for _, j := range files {
		if j.Status != "staged" && j.Status != "undo-staged" {
			continue
		}
		real, err := canonical(j.Target)
		if err != nil || real != j.Target {
			return errors.New("interrupted job target path changed")
		}
		h, err := hashOrMissing(j.Target)
		if err != nil {
			return err
		}
		if h == j.AfterHash {
			if j.UndoOf > 0 {
				err = e.store.finishUndo(j.ID, j.UndoOf, j.Target, h)
			} else {
				err = e.store.finishFile(j.ID, j.Target, h, "committed")
			}
			if err != nil {
				return err
			}
		} else if h == j.BeforeHash {
			_, err = e.store.db.Exec("UPDATE files SET status='aborted' WHERE id=?", j.ID)
			if err != nil {
				return err
			}
		} else {
			return fmt.Errorf("interrupted job %s has externally changed file %s", j.JobID, j.Target)
		}
	}
	return nil
}
func (e *Engine) Undo(job string, write bool) ([]FileJournal, error) {
	if write {
		e.mu.Lock()
		var recording string
		if e.OpenStorage() == nil {
			_ = e.store.db.QueryRow("SELECT recording FROM jobs WHERE id=?", job).Scan(&recording)
		}
		e.mu.Unlock()
		if recording != "" {
			e.invalidateRecordings(recording)
			defer e.invalidateRecordings(recording)
		}
		e.validationMu.Lock()
		defer e.validationMu.Unlock()
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.OpenStorage(); err != nil {
		return nil, err
	}
	files, err := e.store.Files(job)
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, errors.New("job not found")
	}
	if !write {
		return files, nil
	}
	if e.Mode == DryRun {
		return nil, errors.New("undo requires --write")
	}
	unlock, err := e.store.acquire()
	if err != nil {
		return nil, err
	}
	defer unlock()
	if err = e.recover(); err != nil {
		return nil, err
	}
	if _, err = e.resumeRenames(job); err != nil {
		return nil, err
	}
	files, err = e.store.Files(job)
	if err != nil {
		return nil, err
	}
	source, path, err := e.store.renameLocation(job)
	if err != nil {
		return nil, err
	}
	if source != "" {
		return files, e.undoRename(job, source, path, files)
	}
	copySource, copyDestination, priors, err := e.store.copyRenameHistory(job)
	if err != nil {
		return files, err
	}
	if copySource != "" {
		return files, e.undoCopyRename(job, copySource, copyDestination, priors, files)
	}
	if slices.ContainsFunc(files, func(j FileJournal) bool {
		return j.Status == "committed" && j.Companion && j.AfterHash == "" && strings.EqualFold(filepath.Ext(j.Target), ".md5")
	}) {
		inputs, err := e.store.manifestUndoInputs(job)
		if err != nil {
			return files, err
		}
		for path, hash := range inputs {
			real, err := canonical(path)
			if err != nil || real != path {
				return files, fmt.Errorf("undo refused: path referenced by a checksum manifest changed: %s", path)
			}
			if err := expectRenameHash(path, hash); err != nil {
				return files, fmt.Errorf("undo refused: file referenced by a checksum manifest changed: %w", err)
			}
		}
	}
	for _, j := range files {
		if j.Status != "committed" || (!j.Companion && len(j.Metadata) == 0) {
			continue
		}
		real, x := canonical(j.Target)
		if x != nil || real != j.Target {
			return files, errors.New("undo target path changed")
		}
		h, x := hashOrMissing(j.Target)
		later, laterErr := e.store.laterOutput(j.Target, j.ID)
		if laterErr != nil {
			return files, laterErr
		}
		if x != nil || h != j.AfterHash || later {
			return files, fmt.Errorf("undo refused: external edit or later job: %s", j.Target)
		}
	}
	for _, j := range files {
		if j.Status != "committed" || (!j.Companion && len(j.Metadata) == 0) {
			continue
		}
		if j.Companion {
			if err = e.undoCompanion(j); err != nil {
				return files, err
			}
			continue
		}
		t, x := os.CreateTemp(filepath.Dir(j.Target), ".track-tagger-undo-*")
		if x != nil {
			return files, x
		}
		name := t.Name()
		t.Close()
		os.Remove(name)
		x = func() error {
			defer os.Remove(name)
			info, x := media.StageRestore(j.Target, name, j.Metadata)
			if x != nil {
				return x
			}
			h, x := media.Hash(j.Target)
			if x != nil || h != j.AfterHash {
				return errors.New("file changed during undo")
			}
			current, x := media.Inspect(j.Target)
			if x != nil {
				return x
			}
			fid, x := e.store.journal(FileJournal{JobID: job, Source: j.Target, Target: j.Target, BeforeHash: h, AfterHash: info.FileHash, Metadata: current.Metadata, UndoOf: j.ID})
			if x != nil {
				return x
			}
			if x = media.Replace(name, j.Target); x != nil {
				return x
			}
			return e.store.finishUndo(fid, j.ID, j.Target, info.FileHash)
		}()
		if x != nil {
			return files, x
		}
	}
	_, err = e.store.db.Exec("INSERT OR IGNORE INTO holds SELECT recording FROM jobs WHERE id=?", job)
	if err != nil {
		return files, err
	}
	err = e.store.jobStatus(job, "undone")
	return files, err
}

// SameInputs also detects newly added files, which validating old evidence alone cannot.
func SameInputs(a, b catalog.Recording) bool { return reflect.DeepEqual(a.Evidence, b.Evidence) }

func sameTagProposal(a, b catalog.Recording) bool {
	return a.Artist == b.Artist && a.Album == b.Album && a.Date == b.Date && a.DateUnknown == b.DateUnknown && a.Artwork == b.Artwork && reflect.DeepEqual(a.Tracks, b.Tracks)
}
func sameItemProposal(a, b Item) bool {
	return a.AutoFFP == b.AutoFFP && a.FFPOnly == b.FFPOnly && a.CleanupMD5 == b.CleanupMD5 && a.RenameFiles == b.RenameFiles && effectiveFilenameFormat(a.FilenameFormat) == effectiveFilenameFormat(b.FilenameFormat) && a.IdentifierSafeNames == b.IdentifierSafeNames && a.AutomaticDiscNumbers == b.AutomaticDiscNumbers && a.FilenameDateEvidence == b.FilenameDateEvidence && sameTagProposal(a.Recording, b.Recording) && a.AddNotesSignature == b.AddNotesSignature && a.NotesTarget == b.NotesTarget
}

func (e *Engine) revalidate(item Item) error {
	_, err := e.revalidateRecording(item)
	return err
}
func (e *Engine) revalidateRecording(item Item) (catalog.Recording, error) {
	r, err := e.strictRecording(item.ID, item.Path)
	if err != nil {
		return r, err
	}
	if r.ID != item.ID || !SameInputs(item.Recording, r) {
		return r, errors.New("recording inputs changed while staging")
	}
	return r, nil
}

// A parser upgrade may discover additional formats without changing file
// evidence. Such a review must not hide newly discovered tracks.
func sameTrackFiles(a, b []catalog.Track) bool {
	if len(a) != len(b) {
		return false
	}
	paths := map[string]bool{}
	for _, t := range a {
		paths[t.Path] = true
	}
	for _, t := range b {
		if !paths[t.Path] {
			return false
		}
		delete(paths, t.Path)
	}
	return len(paths) == 0
}
