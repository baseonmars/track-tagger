package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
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
	out := webui.Recording{ID: r.ID, Fingerprint: r.Fingerprint, Path: r.Path, RelativePath: r.RelativePath, Reviewed: r.Reviewed, PlaybackOnly: r.PlaybackOnly, DateUnknown: r.DateUnknown, RenameFiles: r.RenameFiles, IdentifierSafeNames: r.IdentifierSafeNames, Status: r.Status, Metadata: map[string]string{"ARTIST": r.Artist, "ALBUM": r.Album, "DATE": r.Date}, Artwork: r.ArtworkCandidates, SelectedArtwork: r.Artwork, Reasons: r.ReviewReasons}
	if err := checkRenameManifests(r); err != nil {
		out.RenameNotice = err.Error()
	}
	md5Paths := md5ManifestPaths(r)
	for _, ev := range r.Evidence {
		if ev.ModTime > out.LastModified {
			out.LastModified = ev.ModTime
		}
	}
	out.HasMD5 = len(md5Paths) > 0
	if out.RenameNotice != "" && out.HasMD5 {
		// Preview and apply check whether the selected changes invalidate each MD5.
		// Other manifest formats can still block the rename before submission.
		if err := checkRenameManifests(r, md5Paths...); err != nil {
			out.RenameNoticeWithCleanup = err.Error()
		}
	}
	// Default the form only. Cleanup requires a saved, approved review.
	out.CleanupMD5 = r.CleanupMD5 || (out.HasMD5 && !r.PlaybackOnly && !r.Reviewed && !r.hasSavedReview)
	out.NotesSignatureEnabled = r.NotesSignatureEnabled
	out.AddNotesSignature = r.AddNotesSignature
	out.NotesTarget = r.NotesTarget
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
		for _, path := range r.Notes {
			out.NotesChoices = append(out.NotesChoices, toPreview(NotesPreview{Source: path}))
		}
	}
	for _, t := range r.Tracks {
		out.Tracks = append(out.Tracks, webui.Track{File: t.Path, Title: t.Title, Artist: t.Artist, Track: t.Number, Disc: t.Disc, Skip: t.Skip, FilenameDirectoryDisc: catalog.FilenameDirectoryDisc(t.Path), PreserveFilenameDate: r.PreserveFilenameDate(t)})
	}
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
	r := Item{Recording: base, CleanupMD5: v.CleanupMD5}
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
	var out []webui.Job
	for _, j := range jobs {
		out = append(out, webui.Job{ID: j.ID, RecordingID: j.RecordingID, Status: j.Status, Summary: j.Summary})
	}
	return out, err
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
		if (hasMD5 && v.CleanupMD5 != r.CleanupMD5) || v.DateUnknown != expected.DateUnknown || v.RenameFiles != expected.RenameFiles || !reflect.DeepEqual(v.Metadata, expected.Metadata) || v.Artwork != expected.Artwork || !reflect.DeepEqual(tracks, expected.Tracks) {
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

// PreviewMD5 assesses the submitted metadata, artwork, and filenames without
// creating application storage.
func (w WebBackend) PreviewMD5(ctx context.Context, id string, v webui.Review) (string, error) {
	e := w.E
	e.validationMu.RLock()
	defer e.validationMu.RUnlock()
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	base, err := e.recording(id)
	if err != nil {
		return "", err
	}
	item, err := submittedItem(base, v)
	if err != nil {
		return "", err
	}
	if err = validateReview(base, &item); err != nil {
		return "", err
	}
	previous, err := e.previousReviewOrDefault(base)
	if err != nil {
		return "", err
	}
	item.IdentifierSafeNames = previous.IdentifierSafeNames
	item.FilenameDateEvidence = base.FilenameDateEvidence
	item.Reviewed = true
	decisions, err := assessMD5(item)
	if err != nil {
		return "", err
	}
	var lines []string
	for _, d := range decisions {
		path, err := filepath.Rel(item.Path, d.Path)
		if err != nil {
			return "", err
		}
		action := "Keep "
		if d.Remove {
			action = "Remove "
		}
		lines = append(lines, action+filepath.ToSlash(path)+". "+d.Reason)
	}
	return strings.Join(lines, "\n"), nil
}
