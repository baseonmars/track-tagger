package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"

	"track-tagger/internal/catalog"
	"track-tagger/internal/media"
	"track-tagger/internal/webui"
)

type WebBackend struct {
	E         *Engine
	NoteModel catalog.NotePredictor
}

func (w WebBackend) ShowNotesSignature(ctx context.Context) (bool, error) {
	w.E.mu.Lock()
	defer w.E.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if err := w.E.OpenStorage(); err != nil {
		return false, err
	}
	return w.E.showNotesSignature()
}

func (w WebBackend) SaveShowNotesSignature(ctx context.Context, enabled bool) error {
	w.E.mu.Lock()
	defer w.E.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := w.E.OpenStorage(); err != nil {
		return err
	}
	unlock, err := w.E.store.acquire()
	if err != nil {
		return err
	}
	defer unlock()
	if err = w.E.store.saveSetting(notesSignatureSetting, enabled); err != nil {
		return err
	}
	w.E.invalidateLibrary()
	return nil
}

func (w WebBackend) List(ctx context.Context) ([]webui.Recording, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	status, _ := w.E.librarySnapshot()
	rows := make([]webui.Recording, len(status.Recordings))
	for i, r := range status.Recordings {
		rows[i] = librarySummary(r)
	}
	return rows, nil
}
func webRecord(r Item) webui.Recording {
	out := webui.Recording{ID: r.ID, Fingerprint: r.Fingerprint, Path: r.Path, RelativePath: r.RelativePath, Reviewed: r.Reviewed, PlaybackOnly: r.PlaybackOnly, NoShowNotes: r.NoShowNotes, DateUnknown: r.DateUnknown, RenameFiles: r.RenameFiles, FilenameFormat: effectiveFilenameFormat(r.FilenameFormat), Status: r.Status, Metadata: map[string]string{"ARTIST": r.Artist, "ALBUM": r.Album, "DATE": r.Date}, Artwork: r.ArtworkCandidates, SelectedArtwork: r.Artwork, ManifestIssues: r.ManifestIssues}
	out.PendingRecovery = r.pendingRecovery
	if out.PendingRecovery != "" {
		out.Status = "recovery-pending"
	}
	out.UnresolvedFFP = slices.ContainsFunc(r.ManifestIssues, func(issue catalog.ManifestIssue) bool {
		return strings.EqualFold(filepath.Ext(issue.Path), ".ffp")
	})
	// The recording page presents each manifest summary alongside its details.
	for _, reason := range r.ReviewReasons {
		if !slices.ContainsFunc(r.ManifestIssues, func(issue catalog.ManifestIssue) bool { return issue.Summary() == reason }) {
			out.Reasons = append(out.Reasons, reason)
		}
	}
	// Find checksum evidence without validating manifests while rendering the form.
	candidate := r
	candidate.Reviewed = false
	candidate.AutomaticChecksums = false
	out.HasChecksums = !r.PlaybackOnly && checkRenameManifests(candidate) != nil
	md5Paths := md5ManifestPaths(r)
	for _, ev := range r.Evidence {
		if ev.ModTime > out.LastModified {
			out.LastModified = ev.ModTime
		}
	}
	out.HasMD5 = len(md5Paths) > 0
	out.AutomaticChecksums = r.AutomaticChecksums
	out.AutoFFP = r.AutoFFP && !r.PlaybackOnly && !r.NoShowNotes
	out.AutoFFPOnApproval = ffpNeedsNewApproval(r)
	// Default the form only. Cleanup requires a saved, approved review.
	out.CleanupMD5 = r.CleanupMD5 || (!r.AutomaticChecksums && out.HasMD5 && !r.PlaybackOnly && !r.NoShowNotes && !r.Reviewed && !r.hasSavedReview)
	out.NotesSignatureEnabled = r.NotesSignatureEnabled
	out.AddNotesSignature = r.AddNotesSignature
	out.NotesTarget = r.NotesTarget
	out.NotesTargetNeedsReview = r.notesReportTargetNeedsReview()
	toPreview := func(note NotesPreview) webui.NotesPreview {
		label, _ := filepath.Rel(r.Path, note.Source)
		return webui.NotesPreview{Source: note.Source, Label: label, Target: note.Target, Addition: note.Addition, Reason: note.Reason}
	}
	if r.NotesPreview != nil {
		out.NotesPreview = toPreview(*r.NotesPreview)
	}
	for _, note := range r.notesChoices {
		out.NotesChoices = append(out.NotesChoices, toPreview(note))
	}
	if out.HasMD5 && !r.NotesSignatureEnabled {
		for _, path := range showNotes(r) {
			out.NotesChoices = append(out.NotesChoices, toPreview(NotesPreview{Source: path}))
		}
	}
	for _, t := range r.Tracks {
		out.Tracks = append(out.Tracks, webui.Track{File: t.Path, Title: t.Title, Artist: t.Artist, Track: t.Number, Disc: t.Disc, Skip: t.Skip, PreserveFilenameDate: r.PreserveFilenameDate(t)})
	}
	out.OmitDiscTags = r.OmitDiscTags
	out.OfferOmitDiscTags = r.omitDiscTagsEligible
	setWebShowDiscNumbers(&out, r)
	for _, ev := range r.Evidence {
		out.Evidence = append(out.Evidence, fmt.Sprintf("%s · SHA256 %s", ev.Path, ev.SHA256))
	}
	for _, path := range r.Notes {
		if media.CheckLocal(path) != nil {
			continue
		}
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		b, err := io.ReadAll(io.LimitReader(f, 4<<20))
		f.Close()
		if err != nil {
			continue
		}
		text := string(b)
		if !utf8.Valid(b) {
			text, _ = charmap.Windows1252.NewDecoder().String(text)
		}
		out.Notes = append(out.Notes, webui.Note{Path: path, Text: text})
	}
	return out
}

func setWebShowDiscNumbers(out *webui.Recording, item Item) {
	if item.PlaybackOnly || len(out.Tracks) != len(item.Tracks) {
		return
	}
	out.ShowDiscNumbers = item.ShowDiscNumbers
	out.DiscLabelDefault = item.discLabelDefault
	out.DiscLabelMismatch = false
	if item.discLabelDefault != nil {
		verified := verifiedDiscLabelMode(item.Recording)
		out.ShowDiscNumbers = suggestsDiscLabels(*item.discLabelDefault, verified)
		out.DiscLabelMismatch = !out.ShowDiscNumbers && *item.discLabelDefault != "disc"
	}
	for i, track := range item.Tracks {
		label := track.ShowDiscLabel()
		out.Tracks[i].ShowDiscLabel = label
		out.OfferShowDiscNumbers = out.OfferShowDiscNumbers || label != ""
	}
}

func md5ManifestPaths(r Item) []string {
	var paths []string
	for _, ev := range r.Evidence {
		if strings.EqualFold(filepath.Ext(ev.Path), ".md5") {
			paths = append(paths, ev.Path)
		}
	}
	return paths
}

func (w WebBackend) Get(ctx context.Context, id string) (webui.Recording, error) {
	if err := ctx.Err(); err != nil {
		return webui.Recording{}, err
	}
	w.E.prioritize(id)
	status, _ := w.E.librarySnapshot()
	for _, r := range status.Recordings {
		if r.ID == id {
			r = cloneWebRecording(r)
			r.AutoFFPOnApproval = !w.E.DisableAutoFFP && !r.PlaybackOnly &&
				(r.AutoFFPOnApproval || r.NoShowNotes || (r.Reviewed && !r.AutoFFP))
			r.AutoFFP = !w.E.DisableAutoFFP && !r.PlaybackOnly
			r.HasReports = !r.PlaybackOnly && slices.ContainsFunc(r.Notes, func(note webui.Note) bool {
				data := []byte(note.Text)
				return strings.EqualFold(filepath.Base(note.Path), "shntool_len.txt") || hasShntoolReport(data) || hasEmbeddedFingerprint(data)
			})
			w.E.registerPlayback(&r)
			return r, nil
		}
	}
	if status.Phase == "validating" {
		return webui.Recording{ID: id, Status: "loading", Metadata: map[string]string{}}, nil
	}
	return webui.Recording{}, errors.New("recording not found")
}
func (w WebBackend) SaveReview(ctx context.Context, id string, v webui.Review) error {
	if !v.Approve {
		return errors.New("explicit review acknowledgment required")
	}
	w.E.invalidateRecordings(id)
	defer w.E.invalidateRecordings(id)
	w.E.validationMu.Lock()
	defer w.E.validationMu.Unlock()
	w.E.mu.Lock()
	defer w.E.mu.Unlock()
	if err := w.E.OpenStorage(); err != nil {
		return err
	}
	unlock, err := w.E.lockReviewSave(id)
	if err != nil {
		return err
	}
	defer unlock()
	base, err := w.E.recording(id)
	if err != nil {
		return err
	}
	if v.NotesSignatureEnabled != nil {
		enabled, err := w.E.showNotesSignature()
		if err != nil {
			return err
		}
		if *v.NotesSignatureEnabled != enabled {
			return errors.New("the show-notes setting changed; refresh before reviewing")
		}
	}
	r, err := submittedItem(base, v)
	if err != nil {
		return err
	}
	return w.E.saveReview(base, r)
}

func submittedItem(base catalog.Recording, v webui.Review) (Item, error) {
	r := Item{Recording: base, MarkIncompleteTitles: true, MarkSegueTitles: true, CleanFilenameTitles: true, CleanupMD5: v.CleanupMD5, FilenameFormat: effectiveFilenameFormat(v.FilenameFormat)}
	// The discovery result remains the authority for allowed track paths.
	r.Tracks = append([]catalog.Track(nil), base.Tracks...)

	if v.Fingerprint != r.Fingerprint {
		return Item{}, errors.New("inputs changed since this page was loaded; refresh and review again")
	}
	for k := range v.Metadata {
		if k != "ARTIST" && k != "ALBUM" && k != "DATE" {
			return Item{}, fmt.Errorf("unsupported album field %s", k)
		}
	}
	r.Artist = v.Metadata["ARTIST"]
	r.Album = v.Metadata["ALBUM"]
	r.Date = v.Metadata["DATE"]
	r.DateUnknown = v.DateUnknown
	r.RenameFiles = v.RenameFiles
	r.ShowDiscNumbers = v.ShowDiscNumbers
	r.OmitDiscTags = v.OmitDiscTags
	r.discLabelDefault = v.DiscLabelDefault
	r.Artwork = v.Artwork
	r.AddNotesSignature, r.NotesTarget = v.AddNotesSignature, v.NotesTarget
	if len(v.Tracks) != len(r.Tracks) {
		return Item{}, errors.New("map every file")
	}
	for i, t := range v.Tracks {
		r.Tracks[i].Path = t.File
		r.Tracks[i].Title = t.Title
		r.Tracks[i].Artist = t.Artist
		r.Tracks[i].Disc = t.Disc
		r.Tracks[i].Number = t.Track
		r.Tracks[i].Skip = t.Skip
	}
	return r, nil
}
func (w WebBackend) Apply(ctx context.Context, id string) error {
	return w.applySelection(ctx, id, func(r Item) error {
		if r.renameBlocked != nil {
			return r.renameBlocked
		}
		if r.Status != "ready" {
			return fmt.Errorf("recording is %s", r.Status)
		}
		return nil
	})
}
func (w WebBackend) applySelection(ctx context.Context, id string, check func(Item) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	e := w.E
	e.invalidateRecordings(id)
	defer e.invalidateRecordings(id)
	e.validationMu.Lock()
	defer e.validationMu.Unlock()
	e.mu.Lock()
	defer e.mu.Unlock()
	placeholder := Item{}
	placeholder.ID, placeholder.Status = id, "ready"
	_, err := e.applyLocked(Plan{Version: 1, Source: e.Source, Recordings: []Item{placeholder}}, check)
	return err
}
func (w WebBackend) Undo(ctx context.Context, id string) error {
	_, err := w.E.Undo(id, true)
	return err
}
func (w WebBackend) History(ctx context.Context) ([]webui.Job, error) {
	w.E.mu.Lock()
	defer w.E.mu.Unlock()
	if err := w.E.OpenStorage(); err != nil {
		return nil, err
	}
	jobs, err := w.E.store.History()
	if err != nil {
		return nil, err
	}
	pending, err := w.E.store.pendingRenameJobs("")
	if err != nil {
		return nil, err
	}
	byJob := make(map[string][]pendingRename, len(pending))
	for _, batch := range pending {
		byJob[batch.job] = append(byJob[batch.job], batch)
	}
	var out []webui.Job
	for _, j := range jobs {
		out = append(out, webui.Job{ID: j.ID, RecordingID: j.RecordingID, Status: j.Status, Summary: j.Summary, PendingRecovery: w.E.pendingRecoveryMessage(byJob[j.ID])})
	}
	return out, nil
}

// ApplyReview binds both actions to the submitted page and fresh source evidence.
func (w WebBackend) ApplyReview(ctx context.Context, id string, v webui.Review) error {
	if w.E.Mode == DryRun {
		return errors.New("preview mode cannot change media; restart with --write or --copy")
	}
	saved := false
	if v.Approve {
		if err := w.SaveReview(ctx, id, v); err != nil {
			return err
		}
		saved = true
	}
	err := w.applySubmitted(ctx, id, v)
	if err != nil && saved {
		return fmt.Errorf("review saved but not applied: %w; reopen the recording and use Apply saved review to retry", err)
	}
	return err
}
func (w WebBackend) applySubmitted(ctx context.Context, id string, v webui.Review) error {
	return w.applySelection(ctx, id, func(r Item) error {
		if v.Fingerprint != r.Fingerprint {
			return errors.New("inputs changed since this page was loaded; refresh and review again")
		}
		if effectiveFilenameFormat(v.FilenameFormat) != effectiveFilenameFormat(r.FilenameFormat) {
			return errors.New("the filename format changed; refresh before applying")
		}
		if !r.Reviewed {
			return errors.New("save an approved review before applying")
		}
		if v.NotesSignatureEnabled != nil && *v.NotesSignatureEnabled != r.NotesSignatureEnabled {
			return errors.New("the show-notes setting changed; refresh before applying")
		}
		hasMD5 := len(md5ManifestPaths(r)) > 0
		usesNotes := r.NotesSignatureEnabled || (hasMD5 && r.CleanupMD5)
		submittedNotes := Item{Recording: r.Recording, NotesTarget: v.NotesTarget}
		if (r.NotesSignatureEnabled && v.AddNotesSignature != r.AddNotesSignature) || (usesNotes && notesTarget(submittedNotes) != notesTarget(r)) {
			return errors.New("submitted show-notes choices differ from the saved review; approve and save your edits before applying")
		}
		expected := webui.Review{DateUnknown: r.DateUnknown, RenameFiles: r.RenameFiles, Metadata: map[string]string{"ARTIST": r.Artist, "ALBUM": r.Album, "DATE": r.Date}, Artwork: r.Artwork}
		for _, t := range r.Tracks {
			expected.Tracks = append(expected.Tracks, webui.Track{File: t.Path, Title: t.Title, Artist: t.Artist, Disc: t.Disc, Track: t.Number, Skip: t.Skip})
		}
		tracks := append([]webui.Track(nil), v.Tracks...)
		for i := range tracks {
			tracks[i].Artist = strings.TrimSpace(tracks[i].Artist)
		}
		if (hasMD5 && v.CleanupMD5 != r.CleanupMD5) || v.DateUnknown != expected.DateUnknown || v.RenameFiles != expected.RenameFiles || v.ShowDiscNumbers != r.ShowDiscNumbers || v.OmitDiscTags != r.OmitDiscTags || !reflect.DeepEqual(v.Metadata, expected.Metadata) || v.Artwork != expected.Artwork || !reflect.DeepEqual(tracks, expected.Tracks) {
			return errors.New("submitted values differ from the saved review; approve and save your edits before applying")
		}
		if r.Status != "ready" && r.Status != "failed" {
			if r.renameBlocked != nil {
				return r.renameBlocked
			}
			return fmt.Errorf("recording is %s; refresh before applying", r.Status)
		}
		return nil
	})
}

// PreviewFilenames plans the displayed draft against the cached source inventory.
func (w WebBackend) PreviewFilenames(ctx context.Context, id string, v webui.Review) ([]string, error) {
	e := w.E
	e.validationMu.RLock()
	defer e.validationMu.RUnlock()
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	_, items := e.librarySnapshot()
	for _, base := range items {
		if base.ID != id || base.Status == "loading" || base.Status == "validating" {
			continue
		}
		item, err := submittedItem(base.Recording, v)
		if err != nil {
			return nil, err
		}
		if err := e.checkDiscLabelDefault(base.Recording, base.hasSavedReview, item.discLabelDefault); err != nil {
			return nil, err
		}
		if item.FilenameFormat != base.FilenameFormat || (!base.hasSavedReview && item.FilenameFormat != e.FilenameFormat()) {
			return nil, errors.New("the filename format changed; refresh the recording")
		}
		item.IdentifierSafeNames = base.IdentifierSafeNames
		item.AutomaticDiscNumbers = base.AutomaticDiscNumbers
		names := make([]string, len(item.Tracks))
		if !item.RenameFiles {
			if item.OmitDiscTags {
				if err := item.validateDiscOptions(base.omitDiscTagsEligible); err != nil {
					return nil, err
				}
			}
			for i, track := range base.Tracks {
				names[i] = filepath.Base(track.Path)
			}
			return names, nil
		}
		if err := validateTrackMappings(base.Tracks, item.Tracks); err != nil {
			return nil, err
		}
		item.setShowIdentity(base.Recording)
		if err := item.validateDiscOptions(base.omitDiscTagsEligible); err != nil {
			return nil, err
		}
		catalog.RefreshPlan(&item.Recording)
		if err := item.validateFilenameFormat(); err != nil {
			return nil, err
		}
		outputs, changed, err := e.renameOutputs(item, false)
		if err != nil {
			return nil, err
		}
		if changed || e.Mode == Copy {
			batch := renameBatch{Source: e.Source, Destination: e.Destination, Mode: e.Mode, Item: item, Outputs: outputs}
			if err := batch.previewPreflight(e.store); err != nil {
				return nil, err
			}
		}
		for i := range item.Tracks {
			names[i] = filepath.Base(outputs[i].Target)
		}
		return names, nil
	}
	return nil, errors.New("recording is still validating or has changed; refresh before previewing")
}

// PreviewChecksums assesses the submitted changes without saving a review or writing media.
func (w WebBackend) PreviewChecksums(ctx context.Context, id string, v webui.Review) (webui.ChecksumPreview, error) {
	var preview webui.ChecksumPreview
	e := w.E
	e.validationMu.RLock()
	defer e.validationMu.RUnlock()
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return preview, err
	}
	path, err := e.recordingPath(id)
	if err != nil {
		return preview, err
	}
	// Collect file identities before this request hashes the recording. Only
	// the draft below gets these stamps, never a saved review or apply plan.
	stamps := make(map[string]media.FileStamp)
	base, err := e.strictRecordingWithInventory(id, path, func(paths []string, symlinks bool) {
		if symlinks {
			return
		}
		for _, p := range paths {
			if !catalog.CanTag(p) {
				continue
			}
			if stamp, err := media.PreviewFileStamp(p); err == nil {
				stamps[p] = stamp
			}
		}
	})
	if err != nil {
		return preview, err
	}
	item, err := submittedItem(base, v)
	if err != nil {
		return preview, err
	}
	if err = validateReview(base, &item); err != nil {
		return preview, err
	}
	if err = validateNotesTarget(&item, base); err != nil {
		return preview, err
	}
	enabled, err := e.showNotesSignature()
	if err != nil {
		return preview, err
	}
	if (v.NotesSignatureEnabled != nil && *v.NotesSignatureEnabled != enabled) || (item.AddNotesSignature && !enabled) {
		return preview, errors.New("the show-notes setting changed; refresh the recording")
	}
	previous, err := e.previousReviewOrDefault(base)
	if err != nil {
		return preview, err
	}
	if err := e.checkDiscLabelDefault(base, previous.hasSavedReview, item.discLabelDefault); err != nil {
		return preview, err
	}
	if item.FilenameFormat != previous.FilenameFormat {
		return preview, errors.New("the filename format changed; refresh the recording")
	}
	item.IdentifierSafeNames = previous.IdentifierSafeNames
	item.AutomaticDiscNumbers = previous.AutomaticDiscNumbers
	item.FilenameDateEvidence = base.FilenameDateEvidence
	item.AutomaticChecksums = !e.DisableAutomaticChecksums
	item.pcmProofs = &e.pcmProofs
	item.checksumPreviewStamps = stamps
	item.Reviewed = true // Evaluate the draft as it would be applied after approval.
	item.AutoFFP = !e.DisableAutoFFP && (v.Approve || !ffpNeedsNewApproval(previous))
	item.FFP, err = e.planFFP(item, nil, true, ffpStrict)
	if err != nil {
		preview.Blocker = err.Error()
		return preview, nil
	}
	return e.previewChecksumChanges(item)
}

func ffpNeedsNewApproval(previous Item) bool {
	if previous.Reviewed {
		return !previous.AutoFFP
	}
	return len(showNotes(previous)) == 0
}

func (e *Engine) previewChecksumChanges(item Item) (webui.ChecksumPreview, error) {
	var preview webui.ChecksumPreview
	var decisions []manifestDecision
	var err error
	if item.CleanupMD5 {
		decisions, err = e.assessMD5(item)
		if err != nil {
			return preview, err
		}
	} else {
		for _, path := range md5ManifestPaths(item) {
			decisions = append(decisions, manifestDecision{Path: path})
		}
	}
	var outputs []renameOutput
	if e.Mode == Copy && e.store != nil {
		outputs, err = e.renameMoves(item)
		if err != nil {
			return preview, err
		}
	}
	managed := make(map[string]bool)
	if e.store != nil && (e.Mode == Write || len(outputs) > 0) {
		for _, ev := range item.Evidence {
			ext := strings.ToLower(filepath.Ext(ev.Path))
			if ext != ".md5" && (ext != ".ffp" || e.Mode != Copy) {
				continue
			}
			managed[ev.Path], err = e.rewrittenManifest(ev.Path)
			if err != nil {
				return preview, err
			}
		}
	}
	var lines, blockers, checked, notesLines []string
	var retained []*renameMD5
	namesMoving := renameMovesAudio(item, outputs)
	var reports map[string][]byte
	if item.RenameFiles || namesMoving {
		reports, err = e.planReportUpdates(item, outputs, true)
		if err != nil {
			blockers = append(blockers, err.Error())
		}
	}
	var tagMD5 map[string]*renameMD5
	if !namesMoving && item.AutomaticChecksums {
		var removals []string
		for _, d := range decisions {
			if d.Remove && !managed[d.Path] {
				removals = append(removals, d.Path)
			}
		}
		tagMD5, err = e.automaticTagMD5(item, removals)
		if err != nil {
			blockers = append(blockers, err.Error())
		}
	}
	for _, d := range decisions {
		name := checksumPreviewName(item.Path, d.Path)
		manifest := tagMD5[d.Path]
		if manifest == nil && !namesMoving && len(reports) > 0 && (!d.Remove || managed[d.Path]) {
			manifest, err = planReportMD5(item, d.Path, reports)
			if err != nil {
				blockers = append(blockers, err.Error())
				continue
			}
		}
		switch {
		case manifest != nil:
			retained = append(retained, manifest)
		case !item.CleanupMD5 && !managed[d.Path] && !(item.AutomaticChecksums && namesMoving):
			lines = append(lines, "Keep "+name+". MD5 cleanup is off.")
		case d.Remove && !managed[d.Path]:
			lines = append(lines, "Remove "+name+". "+d.Reason)
			checked = append(checked, d.Path)
			notesLines = append(notesLines, d.cleanupLine(item.Path, namesMoving))
		case namesMoving || managed[d.Path]:
			checked = append(checked, d.Path)
			manifest, err := planRenameMD5(item, d.Path)
			if err == nil && item.AutomaticChecksums {
				err = manifest.checkRenamedPaths(item)
			}
			if err != nil {
				lines = append(lines, "Keep "+name+".")
				blockers = append(blockers, "Cannot apply changes with "+name+". "+err.Error())
				continue
			}
			retained = append(retained, manifest)
		default:
			lines = append(lines, "Keep "+name+". "+d.Reason)
		}
	}
	if item.AddNotesSignature {
		notesLines = append(notesLines, notesSignature)
	}
	var note notesEdit
	if len(notesLines) > 0 {
		note = e.planNotesEdit(item, notesTarget(item), notesLines...)
		if note.replacement == nil && !note.alreadyPresent {
			blockers = append(blockers, note.Reason)
		}
	}
	changedCompanions := map[string]bool{}
	if note.replacement != nil {
		changedCompanions[note.Source] = true
	}
	if item.AutoFFP && !item.NoShowNotes && !item.PlaybackOnly {
		if plan := item.FFP; plan != nil {
			if plan.Action != "" {
				lines = append(lines, plan.Action+" "+plan.Target)
				changedCompanions[plan.Path] = true
				for _, path := range slices.Sorted(maps.Keys(plan.Remove)) {
					target, err := e.destination(path)
					if err != nil {
						return preview, err
					}
					lines = append(lines, "Remove competing fingerprint file "+target)
					changedCompanions[path] = true
				}
				for _, target := range slices.Sorted(maps.Keys(plan.RemoveOwned)) {
					lines = append(lines, "Remove prior Copy fingerprint file "+target)
				}
			}
			if plan.Conflict != "" {
				if plan.Action == "" {
					blockers = append(blockers, plan.Conflict)
				} else {
					lines = append(lines, plan.Conflict)
				}
			}
		}
		for _, ev := range item.Evidence {
			if strings.EqualFold(filepath.Ext(ev.Path), ".ffp") {
				checked = append(checked, ev.Path)
			}
		}
	} else {
		for _, ev := range item.Evidence {
			if !strings.EqualFold(filepath.Ext(ev.Path), ".ffp") {
				continue
			}
			name := checksumPreviewName(item.Path, ev.Path)
			if !namesMoving && !managed[ev.Path] {
				lines = append(lines, "Keep "+name+". No referenced FLAC filenames would change.")
				continue
			}
			checked = append(checked, ev.Path)
			data, err := planRenameFFP(item, ev, outputs)
			if err != nil {
				lines = append(lines, "Keep "+name+".")
				blockers = append(blockers, "Cannot apply changes with "+name+". "+err.Error())
			} else if data != nil && hashBytes(data) != ev.SHA256 {
				changedCompanions[ev.Path] = true
				lines = append(lines, "Update filename references in "+name+". Keep the original FLAC audio fingerprints.")
			} else if managed[ev.Path] && !item.RenameFiles {
				changedCompanions[ev.Path] = true
				lines = append(lines, "Restore original filename references in "+name+". Keep the original FLAC audio fingerprints.")
			} else {
				lines = append(lines, "Keep "+name+". No referenced FLAC filenames would change.")
			}
		}
	}
	if item.RenameFiles || namesMoving {
		var reportRows []string
		for _, ev := range item.Evidence {
			if !embeddedFFPCompanion(ev.Path) {
				continue
			}
			checked = append(checked, ev.Path)
			replacement, changed := reports[ev.Path]
			if !changed {
				continue
			}
			name := checksumPreviewName(item.Path, ev.Path)
			if ev.Path == notesTarget(item) && len(notesLines) > 0 {
				if _, err := appendNotesLines(replacement, notesLines...); err != nil {
					blockers = append(blockers, "Cannot apply changes with "+name+". "+err.Error())
					continue
				}
			}
			changedCompanions[ev.Path] = true
			summary, rows := previewReport(name, replacement)
			lines = append(lines, summary)
			if len(rows) > 0 {
				reportRows = append(reportRows, name+"\n"+strings.Join(rows, "\n"))
			}
		}
		preview.ReportRows = strings.Join(reportRows, "\n\n")
	}
	for _, manifest := range retained {
		name := checksumPreviewName(item.Path, manifest.path)
		if !item.CleanupMD5 && !item.AutomaticChecksums && e.Mode == Copy {
			lines = append(lines, "MD5 cleanup is off for "+name+". Apply checks whether the destination manifest needs an update.")
			continue
		}
		manifestLines, changes, err := previewRetainedMD5(item, manifest, changedCompanions)
		if errors.Is(err, errManifestTooLarge) {
			lines = append(lines, "Keep "+name+".")
			blockers = append(blockers, "Cannot apply changes with "+name+". "+err.Error()+".")
			continue
		}
		if err != nil {
			return preview, err
		}
		if !item.CleanupMD5 && !item.AutomaticChecksums {
			if changes {
				blockers = append(blockers, "Applying changes requires MD5 cleanup to keep "+name+" valid.")
			}
			lines = append(lines, "Keep "+name+". MD5 cleanup is off.")
			continue
		}
		lines = append(lines, manifestLines...)
	}
	if item.RenameFiles && (renameWouldChange(item) || len(outputs) > 0) {
		if err := checkRenameManifests(item, checked...); err != nil {
			blockers = append(blockers, err.Error())
		}
	}
	if len(lines) == 0 {
		lines = append(lines, "No checksum manifest changes are planned.")
	}
	preview.Changes = strings.Join(lines, "\n")
	preview.Blocker = strings.Join(blockers, "\n")
	return preview, nil
}

// Limit the companion preview to report rows. Show notes can also contain private prose.
func previewReport(name string, replacement []byte) (string, []string) {
	text := string(replacement)
	if !utf8.Valid(replacement) {
		text, _ = charmap.Windows1252.NewDecoder().String(text)
	}
	var rows []string
	var shntool, fingerprints bool
	for _, line := range ffpLines(text, true) {
		switch {
		case matchShntoolLine(line):
			shntool = true
		case embeddedFingerprint.MatchString(line):
			fingerprints = true
		default:
			continue
		}
		rows = append(rows, line)
	}
	switch {
	case shntool && fingerprints:
		return "Update filenames in " + name + ". Check the shntool and FLAC fingerprint entries.", rows
	case shntool:
		return "Update shntool filenames in " + name + ".", rows
	case fingerprints:
		return "Update filenames in " + name + ". Check the FLAC fingerprint entries.", rows
	default:
		return "Restore report contents in " + name + " from the source.", nil
	}
}

func previewRetainedMD5(item Item, manifest *renameMD5, changedCompanions map[string]bool) ([]string, bool, error) {
	name := checksumPreviewName(item.Path, manifest.path)
	lines := []string{"Keep " + name + " and update the affected entries."}
	tracks := make(map[string]catalog.Track, len(item.Tracks))
	for _, t := range item.Tracks {
		if !t.Skip {
			tracks[t.Path] = t
		}
	}
	changed := false
	size := len(manifest.data)
	for _, entry := range manifest.entries {
		ref := manifest.data[entry.nameStart:entry.nameEnd]
		stale := !strings.EqualFold(entry.sourceDigest, manifest.data[entry.sumStart:entry.sumEnd])
		var actions []string
		if track, ok := tracks[entry.source]; ok {
			if next := item.ProposedFilename(track); next != "" {
				size += len(next) - len(filepath.Base(entry.source))
				path := filepath.Join(filepath.Dir(entry.source), next)
				actions = append(actions, "rename its entry to "+checksumPreviewName(filepath.Dir(manifest.path), path))
			}
			info, err := media.InspectMetadata(entry.source)
			if err != nil {
				return nil, false, err
			}
			changes, err := media.MetadataWillChange(info, track.Tags, item.Artwork, item.Reviewed, item.tagRemovals(track)...)
			if err != nil {
				return nil, false, err
			}
			if changes || stale {
				actions = append(actions, "update its whole-file MD5")
			}
		} else if stale || changedCompanions[entry.source] {
			actions = append(actions, "update its whole-file MD5")
		}
		if len(actions) == 0 {
			lines = append(lines, "  Keep "+ref+".")
		} else {
			changed = true
			lines = append(lines, "  "+ref+" → "+strings.Join(actions, " and ")+".")
		}
	}
	if size > maxCompanionBytes {
		return nil, false, errManifestTooLarge
	}
	return lines, changed, nil
}

func checksumPreviewName(root, path string) string {
	name, err := filepath.Rel(root, path)
	if err != nil {
		name = filepath.Base(path)
	}
	return filepath.ToSlash(name)
}
