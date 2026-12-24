package app

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"time"

	"track-tagger/internal/catalog"
	"track-tagger/internal/media"
	"track-tagger/internal/webui"
)

// Bump this version when a change to parsing, decoration, or stamp semantics
// requires existing completed previews to be rebuilt.
const completedPreviewVersion = 11

type completedPreviewState struct {
	CompletionEvidence string `json:"Evidence"`
	ReviewEvidence     string
	Review             [32]byte
	NotesEnabled       bool
	DiscLabelModeCode  int
}

type completedPreview struct {
	Version                   int
	Source                    string
	Policy                    catalog.DatePolicy
	KeepFilenames             bool
	FilenameFormat            string
	DisableAutomaticChecksums bool
	AutoFFP                   bool
	Settle                    time.Duration
	State                     completedPreviewState
	Inputs                    map[string]media.FileStamp
	Outputs                   map[string]media.FileStamp // A zero stamp represents a removed copy-side MD5.
	Item                      Item
	Row                       webui.Recording
	HasReview                 bool
	NotesChoices              []NotesPreview
}

// Callers hold mu for reads and writes of preview state.
func (e *Engine) completedState(id string) (completedPreviewState, bool) {
	var state completedPreviewState
	if e.store == nil {
		return state, false
	}
	var review []byte
	err := e.store.db.QueryRow(`
		SELECT COALESCE((SELECT evidence FROM completions WHERE id = ?), ''),
		       COALESCE(r.evidence, ''), r.plan,
		       COALESCE((SELECT value FROM settings WHERE name = ?), 0),
		       `+discLabelModeSQL+`
		FROM (SELECT ? AS id) AS recording
		LEFT JOIN reviews r ON r.id = recording.id
		WHERE NOT EXISTS (SELECT 1 FROM holds WHERE id = recording.id)
		AND NOT EXISTS (SELECT 1 FROM rename_batches JOIN jobs ON rename_batches.job=jobs.id
			WHERE jobs.recording=recording.id)
	`, e.completionKey(id), notesSignatureSetting, discLabelModeSetting, legacyDiscLabelsSetting, id).Scan(&state.CompletionEvidence, &state.ReviewEvidence, &review, &state.NotesEnabled, &state.DiscLabelModeCode)
	state.Review = sha256.Sum256(review)
	return state, err == nil
}

func (e *Engine) completedInputs(dir string) map[string]media.FileStamp {
	if safePath(e.Source, dir) != nil {
		return nil
	}
	paths, symlinks, err := catalog.RecordingFiles(dir)
	if err != nil {
		return nil
	}
	return completedInputStamps(paths, symlinks)
}

func completedInputStamps(paths []string, symlinks bool) map[string]media.FileStamp {
	if symlinks || len(paths) == 0 {
		return nil
	}
	stamps := make(map[string]media.FileStamp, len(paths))
	for _, path := range paths {
		stamp, err := media.PreviewFileStamp(path)
		if err != nil {
			return nil
		}
		stamps[path] = stamp
	}
	return stamps
}

// Callers hold mu when retrieving a snapshot from storage.
func (e *Engine) loadCompletedPreview(id string) []byte {
	var raw []byte
	_ = e.store.db.QueryRow("SELECT snapshot FROM completed_previews WHERE id = ?", e.completionKey(id)).Scan(&raw)
	return raw
}

func (e *Engine) cachedCompleted(d catalog.Discovery, state completedPreviewState, raw []byte) (Item, webui.Recording, bool) {
	var snapshot completedPreview
	if len(raw) == 0 || json.Unmarshal(raw, &snapshot) != nil ||
		snapshot.AutoFFP != !e.DisableAutoFFP || !snapshot.currentVersion() || snapshot.Source != e.Source || snapshot.Policy != e.DatePolicy() ||
		snapshot.KeepFilenames != e.KeepFilenames || snapshot.DisableAutomaticChecksums != e.DisableAutomaticChecksums ||
		effectiveFilenameFormat(snapshot.FilenameFormat) != e.FilenameFormat() || snapshot.Settle != e.Settle ||
		snapshot.State != state || snapshot.Item.ID != d.ID || snapshot.Item.Path != d.Path ||
		snapshot.Item.RelativePath != d.RelativePath || snapshot.Item.Status != "completed" {
		return Item{}, webui.Recording{}, false
	}
	if inputs := e.completedInputs(d.Path); inputs == nil || !maps.Equal(snapshot.Inputs, inputs) {
		return Item{}, webui.Recording{}, false
	}
	if e.Mode == Copy {
		for path, old := range snapshot.Outputs {
			if safePath(e.Destination, path) != nil {
				return Item{}, webui.Recording{}, false
			}
			stamp, err := media.PreviewFileStamp(path)
			if os.IsNotExist(err) && old == (media.FileStamp{}) {
				continue
			}
			if err != nil || stamp != old {
				return Item{}, webui.Recording{}, false
			}
		}
	}
	snapshot.Item.FilenameFormat = effectiveFilenameFormat(snapshot.Item.FilenameFormat)
	snapshot.Row.FilenameFormat = snapshot.Item.FilenameFormat
	snapshot.Item.hasSavedReview = snapshot.HasReview
	if snapshot.Version < completedPreviewVersion {
		snapshot.Row.OfferOmitDiscTags = canOmitDiscTags(snapshot.Item.Recording)
	}
	snapshot.Item.omitDiscTagsEligible = snapshot.Row.OfferOmitDiscTags
	if !snapshot.HasReview {
		// Drafts from old snapshots use the same numbering policy as a new review.
		snapshot.Item.AutomaticDiscNumbers = true
		if verifiedDiscLabelMode(snapshot.Item.Recording) != "" {
			mode, err := discLabelModeFromCode(state.DiscLabelModeCode)
			if err != nil {
				return Item{}, webui.Recording{}, false
			}
			snapshot.Item.discLabelDefault = &mode
		}
	}
	snapshot.Item.NotesSignatureEnabled = state.NotesEnabled
	snapshot.Item.notesChoices = snapshot.NotesChoices
	setWebShowDiscNumbers(&snapshot.Row, snapshot.Item)
	return snapshot.Item, snapshot.Row, true
}

func (p completedPreview) currentVersion() bool {
	if p.Version == completedPreviewVersion {
		return !p.Item.titleFilenamesChanged()
	}
	// Older saved reviews can hide the original disc and set IDs after remapping.
	if p.HasReview {
		return false
	}
	// Older multi-set previews can lack the verified set IDs used in review.
	if p.Item.ContinuousSetNumbering {
		return false
	}
	for _, track := range p.Item.Tracks {
		if track.Disc > 1 {
			return false
		}
	}
	if p.Version == 10 || p.Version == 9 {
		return !p.Item.titleFilenamesChanged()
	}
	// Earlier completed rows skipped the report check for existing FLAC names.
	if p.Item.RenameFiles {
		return false
	}
	if p.Version == 8 {
		return true
	}
	// Older snapshots with checksum manifests lack grouped reference diagnostics.
	for path := range p.Inputs {
		switch strings.ToLower(filepath.Ext(path)) {
		case ".ffp", ".md5", ".sfv":
			return false
		}
	}
	if p.Version == 7 {
		return true
	}
	// Versions 3 and 4 predate filename formats. Version 3 also predates
	// pass-through completions, so keep only reviewed or notes-backed rows.
	return p.Version == 6 || p.Version == 5 || p.Version == 4 ||
		(p.Version == 3 && (p.Item.Reviewed || len(showNotes(p.Item)) > 0))
}

// rememberCompleted runs only after parsing against stamp-validated input
// evidence. Stamps bracket the parse so a concurrent edit cannot seed the cache.
func (e *Engine) rememberCompleted(ctx context.Context, state completedPreviewState, inputs map[string]media.FileStamp, item Item, row webui.Recording) {
	if ctx.Err() != nil || item.Status != "completed" || len(inputs) != len(item.Evidence) {
		return
	}
	if !item.NoShowNotes && evidence(item.Recording) != state.CompletionEvidence {
		return
	}
	for _, ev := range item.Evidence {
		stamp, ok := inputs[ev.Path]
		if !ok || stamp.Size != ev.Size || stamp.ModTime != ev.ModTime {
			return
		}
	}
	outputs := e.completedOutputs(ctx, item)
	if outputs == nil || ctx.Err() != nil || !maps.Equal(inputs, e.completedInputs(item.Path)) {
		return
	}
	if latest, ok := e.completedState(item.ID); !ok || latest != state {
		return
	}
	raw, err := json.Marshal(completedPreview{
		Version: completedPreviewVersion, Source: e.Source, Policy: e.DatePolicy(), KeepFilenames: e.KeepFilenames, FilenameFormat: e.FilenameFormat(),
		AutoFFP: !e.DisableAutoFFP, DisableAutomaticChecksums: e.DisableAutomaticChecksums, Settle: e.Settle, State: state, Inputs: inputs, Outputs: outputs,
		Item: item, Row: row, HasReview: item.hasSavedReview, NotesChoices: item.notesChoices,
	})
	if err == nil {
		_, _ = e.store.db.Exec("INSERT INTO completed_previews VALUES (?, ?) ON CONFLICT(id) DO UPDATE SET snapshot=excluded.snapshot", e.completionKey(item.ID), raw)
	}
}

func (e *Engine) completedOutputs(ctx context.Context, item Item) map[string]media.FileStamp {
	stamps := make(map[string]media.FileStamp)
	if e.Mode != Copy || item.NoShowNotes {
		return stamps
	}
	renamed := make(map[string]catalog.Track)
	if item.RenameFiles {
		for _, track := range item.Tracks {
			renamed[track.Path] = track
		}
	}
	for _, ev := range item.Evidence {
		target, err := e.destination(ev.Path)
		if err != nil {
			return nil
		}
		if track, ok := renamed[ev.Path]; ok {
			target = item.renameDestination(target, track)
		}
		if safePath(e.Destination, target) != nil {
			return nil
		}
		stamp, err := media.PreviewFileStamp(target)
		if os.IsNotExist(err) && (item.CleanupMD5 && strings.EqualFold(filepath.Ext(ev.Path), ".md5") || item.AutoFFP && strings.EqualFold(filepath.Ext(ev.Path), ".ffp")) {
			owned, err := e.store.companionOutput(target, ev.SHA256, "")
			if err != nil || !owned {
				return nil
			}
			stamps[target] = media.FileStamp{}
			continue
		}
		if err != nil {
			return nil
		}
		fresh, err := e.outputCache.FingerprintStampedContext(ctx, target, stamp)
		if err != nil {
			return nil
		}
		known, err := e.store.known(target)
		after, statErr := media.PreviewFileStamp(target)
		if err != nil || known != fresh.SHA256 || statErr != nil || after != stamp {
			return nil
		}
		stamps[target] = stamp
	}
	if item.AutoFFP {
		target, known, err := e.completedCopyFingerprint(item)
		if err != nil {
			return nil
		}
		if target == "" {
			return stamps
		}
		stamp, err := media.PreviewFileStamp(target)
		if err != nil {
			return nil
		}
		ev, err := e.outputCache.FingerprintStampedContext(ctx, target, stamp)
		after, statErr := media.PreviewFileStamp(target)
		if err != nil || statErr != nil || after != stamp || known != ev.SHA256 {
			return nil
		}
		stamps[target] = stamp
	}

	return stamps
}
