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
	MarkIncompleteTitles  bool          `json:"mark_incomplete_titles,omitempty"`
	MarkSegueTitles       bool          `json:"mark_segue_titles,omitempty"`
	CleanFilenameTitles   bool          `json:"clean_filename_titles,omitempty"`
	FilenameFormat        string        `json:"filename_format,omitempty"`
	AddNotesSignature     bool          `json:"add_notes_signature,omitempty"`
	NotesTarget           string        `json:"notes_target,omitempty"`
	NotesPreview          *NotesPreview `json:"notes_preview,omitempty"`
	NotesSignatureEnabled bool          `json:"-"`
	NoShowNotes           bool          `json:"no_show_notes,omitempty"`
	notesChoices          []NotesPreview
	hasSavedReview        bool
	discLabelDefault      *string
	omitDiscTagsEligible  bool
	pendingRecovery       string
	settlingOnly          bool
	manualApply           bool
	renameBlocked         error
	pcmProofs             *pcmVerificationCache
	checksumPreviewStamps map[string]media.FileStamp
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
	store         *Store
	pcmProofs     pcmVerificationCache
	streams       map[string]playbackFile
	browseCache   catalog.BrowseCache
	outputCache   catalog.BrowseCache
	mu            sync.Mutex
	streamMu      sync.Mutex
	previewMu     sync.Mutex
	validationMu  sync.RWMutex
	libraryMu     sync.Mutex
	library       libraryState
	watchFailures atomic.Pointer[map[string]string]

	recoveryErrors map[string]error // guarded by mu, keyed by pending rename batch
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

const titleFilenameReview = "filename rules for track titles have changed. Check the proposed names and save a review before applying"
const completedReportReview = "this completed recording has outdated report entries. Preview the report changes and save a review to update them"

// decorate uses current saved decisions; callers hold the writer mutex.
func (e *Engine) decorate(r catalog.Recording, browse bool) (Item, error) {
	r.RenameFiles = !e.KeepFilenames && !r.PlaybackOnly
	item := Item{Recording: r, AutomaticDiscNumbers: true, IdentifierSafeNames: true, MarkIncompleteTitles: true, MarkSegueTitles: true, CleanFilenameTitles: true, FilenameFormat: e.FilenameFormat()}
	staleReview := false
	if e.store != nil {
		var saved Item
		ev, ok, err := e.store.review(r.ID, &saved)
		if err != nil {
			return Item{}, err
		}
		if ok {
			if ev == evidence(r) && saved.CombinedShows == r.CombinedShows && sameTrackFiles(saved.Tracks, r.Tracks) {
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
				item.setShowIdentity(r)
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
	// Keep the saved track edits, but never apply a different rename under
	// an earlier approval. Frozen plans retain their original policy.
	if item.titleFilenamesChanged() {
		staleReview = true
		item.useCurrentFilenameTitles()
		item.Reviewed = false
		item.ReviewReasons = append(item.ReviewReasons, titleFilenameReview)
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
	if verified := verifiedDiscLabelMode(r); !item.hasSavedReview && !item.Reviewed && verified != "" {
		mode, err := e.defaultDiscLabelMode()
		if err != nil {
			return Item{}, err
		}
		item.discLabelDefault = &mode
		review := discLabelReviewReason(mode, verified)
		if review != "" && (item.Status == "ready" || item.Status == "needs-review") {
			item.Status = "needs-review"
			item.ReviewReasons = append(item.ReviewReasons, review)
		}
	}
	if settling && item.Status != "completed" {
		// Only recent modification times delay this otherwise readable recording.
		item.settlingOnly = !waiting && !r.PlaybackOnly && !slices.Contains(r.ReviewReasons, catalog.SymlinkReviewReason)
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
	if (item.Status == "ready" || item.Status == "completed") && item.RenameFiles && !item.FFPOnly {
		updates, err := e.planReportUpdates(item, nil, false)
		// Matching audio and completion hashes do not prove older reports
		// used the current filenames. Never reopen a completed job for an
		// automatic write, even if it had a saved review before this check.
		if item.Status == "completed" && (err != nil || len(updates) != 0) {
			item.Reviewed = false
			if settling {
				item.Status = "waiting"
				err = nil
			} else if err == nil {
				err = errors.New(completedReportReview)
			}
		} else if err == nil && len(updates) > 0 && !item.AutomaticChecksums && !item.Reviewed {
			err = errors.New("updating technical reports requires approval. Save a review to update their filename references")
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
		pending, err := e.store.pendingRenameJobs(item.ID)
		if err != nil {
			return Item{}, err
		}
		item.pendingRecovery = e.pendingReviewRecoveryMessage(pending)
		for _, job := range pending {
			if e.matchesPendingRename(job) {
				item.Status = "waiting"
				item.NoShowNotes = false
				item.settlingOnly = false
				break
			}
		}
	}
	item.omitDiscTagsEligible = canOmitDiscTags(r)
	// Match the watcher's hold for reviewed filename changes.
	item.manualApply = e.Mode != DryRun && item.Status == "ready" && item.Reviewed && !item.FFPOnly && renaming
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
		if err := catalog.ValidateReviewDate(item.Date); err != nil {
			return err
		}
	}
	if err := validateTrackMappings(base.Tracks, item.Tracks); err != nil {
		return err
	}
	item.setShowIdentity(base)
	if err := item.validateDiscOptions(canOmitDiscTags(base)); err != nil {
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

func canOmitDiscTags(base catalog.Recording) bool {
	return !base.PlaybackOnly && !base.CombinedShows && len(base.Tracks) > 0 &&
		!slices.ContainsFunc(base.Tracks, func(track catalog.Track) bool {
			return track.Disc != 1 || track.ShowDiscLabel() != ""
		})
}

func (item Item) validateDiscOptions(singleDisc bool) error {
	if item.OmitDiscTags {
		if item.ShowDiscNumbers || !singleDisc {
			return errors.New("omit disc tags only for a single-disc recording without show or set labels")
		}
		for _, track := range item.Tracks {
			if !track.Skip && track.Disc != 1 {
				return errors.New("use disc 1 for every included track or clear Omit disc tags")
			}
		}
	}
	if !item.ShowDiscNumbers {
		return nil
	}
	for _, track := range item.Tracks {
		if !track.Skip && track.ShowDiscLabel() == "" {
			return fmt.Errorf("%s needs a verified show or set mapping to use a label for its disc number. Keep its verified numbers, leave it untouched, or clear the option", filepath.Base(track.Path))
		}
	}
	return nil
}

func (item Item) tagRemovals(track catalog.Track) []string {
	if !item.Reviewed || track.Skip {
		return nil
	}
	if item.OmitDiscTags {
		return []string{"DISCNUMBER", "DISCTOTAL"}
	}
	if item.ShowDiscNumbers && track.ShowDiscLabel() != "" {
		return []string{"DISCTOTAL"}
	}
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
	return e.strictRecordingWithInventory(id, path, nil)
}

func (e *Engine) strictRecordingWithInventory(id, path string, observe func([]string, bool)) (catalog.Recording, error) {
	if err := safePath(e.Source, path); err != nil {
		return catalog.Recording{}, err
	}
	fingerprint := e.strictFingerprint
	if fingerprint == nil {
		fingerprint = catalog.Fingerprint
	}
	r, err := e.DatePolicy().ValidateWithInventory(e.Source, catalog.Discovery{ID: id, Path: path}, fingerprint, observe)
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
	pending, err := e.store.pendingRenameJobs(id)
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
	if err := e.checkDiscLabelDefault(r, previous.hasSavedReview, item.discLabelDefault); err != nil {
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
	item.ReviewReasons = slices.DeleteFunc(item.ReviewReasons, func(reason string) bool {
		return reason == completedReportReview || reason == titleFilenameReview
	})
	item.NoShowNotes = false
	item.IdentifierSafeNames = previous.IdentifierSafeNames
	item.AutomaticDiscNumbers = previous.AutomaticDiscNumbers
	item.useCurrentFilenameTitles()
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
	// An unchanged filename policy upgrade alone must not reopen a completed job.
	if !previous.titleFilenamesChanged() {
		previous.useCurrentFilenameTitles()
	}
	changed := !sameItemProposal(previous, item) || e.checkApprovedFFP(previous.FFP, item.FFP) != nil
	if item.RenameFiles {
		// A stale embedded filename requires independent audio verification
		// even when automatic standalone fingerprint generation is off.
		item.pcmProofs = &e.pcmProofs
		updates, err := e.planReportUpdates(item, nil, true)
		if err != nil {
			return err
		}
		// A report-only repair can leave the track proposal unchanged.
		changed = changed || len(updates) > 0
	}
	discTagsChanged := previous.ShowDiscNumbers != item.ShowDiscNumbers || previous.OmitDiscTags != item.OmitDiscTags
	return e.store.saveReviewDecision(r.ID, evidence(r), item, e.completionKey(r.ID), changed, discTagsChanged)
}

func (e *Engine) previousReviewOrDefault(r catalog.Recording) (Item, error) {
	if e.store != nil {
		var previous Item
		previousEvidence, existed, err := e.store.review(r.ID, &previous)
		if err != nil {
			return Item{}, err
		}
		if existed && previousEvidence == evidence(r) && previous.CombinedShows == r.CombinedShows && sameTrackFiles(previous.Tracks, r.Tracks) {
			previous.FilenameFormat = effectiveFilenameFormat(previous.FilenameFormat)
			previous.setShowIdentity(r)
			previous.hasSavedReview = true
			return previous, nil
		}
	}
	r.RenameFiles = !e.KeepFilenames
	return Item{Recording: r, AutomaticDiscNumbers: true, IdentifierSafeNames: true, MarkIncompleteTitles: true, MarkSegueTitles: true, CleanFilenameTitles: true, FilenameFormat: e.FilenameFormat(), AutoFFP: !e.DisableAutoFFP}, nil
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
		pending, err := e.store.pendingRenameJobs(item.ID)
		if err != nil {
			return ids, err
		}
		if message := e.pendingRecoveryMessage(pending); message != "" {
			return ids, errors.New(message)
		}
		if check != nil && item.Path == "" {
			item.Path, err = e.recordingPath(item.ID)
			if err != nil {
				return ids, err
			}
		}
		base, err := e.strictRecording(item.ID, item.Path)
		if err != nil || (check == nil && (evidence(base) != evidence(item.Recording) || base.CombinedShows != item.CombinedShows)) {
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
		if verified := verifiedDiscLabelMode(base); !item.Reviewed && !item.FFPOnly && verified != "" {
			mode, err := e.defaultDiscLabelMode()
			if err != nil {
				return ids, err
			}
			if review := discLabelReviewReason(mode, verified); review != "" {
				return ids, errors.New(review)
			}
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
func (e *Engine) applyItem(item Item) (string, error) {
	var outputs []renameOutput
	var err error
	if item.FFPOnly {
		outputs, err = e.ffpOnlyOutputs(item)
	} else {
		outputs, _, err = e.renameOutputs(item, true)
	}
	if err != nil {
		return "", err
	}
	if item.AutoFFP {
		actual, err := e.planFFP(item, outputs, item.Reviewed, ffpStrict)
		if err != nil {
			return "", err
		}
		if err = e.checkApprovedFFP(item.FFP, actual); err != nil {
			return "", err
		}
		item.FFP = actual
	} else {
		item.FFP = nil
	}
	if item.FFPOnly {
		return e.applyFFPOnly(item, outputs)
	}
	removals, err := e.planMD5(item)
	if err != nil {
		return "", err
	}
	var verifiedMD5 map[string]*renameMD5
	removePaths := md5RemovalPaths(removals)
	if item.RenameFiles && renameMovesAudio(item, outputs) {
		verifiedMD5 = make(map[string]*renameMD5)
		if err = validateRenameManifests(item, verifiedMD5, removePaths...); err != nil {
			return "", err
		}
	} else if verifiedMD5, err = e.automaticTagMD5(item, removePaths); err != nil {
		return "", err
	}
	return e.applyRename(item, outputs, removals, verifiedMD5)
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
	// Undo can run from History without an open source. An older job must
	// not change files that a pending operation still needs for recovery.
	var recording string
	if err := e.store.db.QueryRow("SELECT recording FROM jobs WHERE id=?", job).Scan(&recording); err != nil {
		return nil, err
	}
	pending, err := e.store.pendingRenameJobs(recording)
	if err != nil {
		return nil, err
	}
	for _, other := range pending {
		if other.job != job {
			return nil, errors.New(e.pendingRecoveryMessage(pending))
		}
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
	return a.Artist == b.Artist && a.Album == b.Album && a.Date == b.Date && a.DateUnknown == b.DateUnknown && a.ShowDiscNumbers == b.ShowDiscNumbers && a.OmitDiscTags == b.OmitDiscTags && a.Artwork == b.Artwork && reflect.DeepEqual(a.Tracks, b.Tracks)
}
func sameItemProposal(a, b Item) bool {
	return a.AutoFFP == b.AutoFFP && a.FFPOnly == b.FFPOnly && a.CleanupMD5 == b.CleanupMD5 && a.RenameFiles == b.RenameFiles && effectiveFilenameFormat(a.FilenameFormat) == effectiveFilenameFormat(b.FilenameFormat) && a.IdentifierSafeNames == b.IdentifierSafeNames && a.AutomaticDiscNumbers == b.AutomaticDiscNumbers && a.MarkIncompleteTitles == b.MarkIncompleteTitles && a.MarkSegueTitles == b.MarkSegueTitles && a.CleanFilenameTitles == b.CleanFilenameTitles && a.FilenameDateEvidence == b.FilenameDateEvidence && sameTagProposal(a.Recording, b.Recording) && a.AddNotesSignature == b.AddNotesSignature && a.NotesTarget == b.NotesTarget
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
