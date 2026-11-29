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
const completedPreviewVersion = 2

type completedPreviewState struct {
	Evidence       string
	ReviewEvidence string
	Review         [32]byte
	NotesEnabled   bool
}

type completedPreview struct {
	Version                   int
	Source                    string
	Policy                    catalog.DatePolicy
	KeepFilenames             bool
	DisableAutomaticChecksums bool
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
		SELECT c.evidence, COALESCE(r.evidence, ''), r.plan, COALESCE((SELECT value FROM settings WHERE name = ?), 0)
		FROM completions c
		LEFT JOIN reviews r ON r.id = ?
		WHERE c.id = ? AND NOT EXISTS (SELECT 1 FROM holds WHERE id = ?)
	`, notesSignatureSetting, id, e.completionKey(id), id).Scan(&state.Evidence, &state.ReviewEvidence, &review, &state.NotesEnabled)
	state.Review = sha256.Sum256(review)
	return state, err == nil
}

func (e *Engine) completedInputs(dir string) map[string]media.FileStamp {
	if safePath(e.Source, dir) != nil {
		return nil
	}
	paths, symlinks, err := catalog.RecordingFiles(dir)
	if err != nil || symlinks || len(paths) == 0 {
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

func (e *Engine) cachedCompleted(d catalog.Discovery, state completedPreviewState, inputs map[string]media.FileStamp) (Item, webui.Recording, bool) {
	var snapshot completedPreview
	var raw []byte
	err := e.store.db.QueryRow("SELECT snapshot FROM completed_previews WHERE id = ?", e.completionKey(d.ID)).Scan(&raw)
	if err != nil || json.Unmarshal(raw, &snapshot) != nil ||
		snapshot.Version != completedPreviewVersion || snapshot.Source != e.Source || snapshot.Policy != e.DatePolicy() ||
		snapshot.KeepFilenames != e.KeepFilenames || snapshot.DisableAutomaticChecksums != e.DisableAutomaticChecksums ||
		snapshot.Settle != e.Settle ||
		snapshot.State != state || snapshot.Item.ID != d.ID || snapshot.Item.Path != d.Path ||
		snapshot.Item.RelativePath != d.RelativePath || snapshot.Item.Status != "completed" || !maps.Equal(snapshot.Inputs, inputs) {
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
	snapshot.Item.hasSavedReview = snapshot.HasReview
	snapshot.Item.NotesSignatureEnabled = state.NotesEnabled
	snapshot.Item.notesChoices = snapshot.NotesChoices
	return snapshot.Item, snapshot.Row, true
}

// rememberCompleted runs only after parsing against stamp-validated input
// evidence. Stamps bracket the parse so a concurrent edit cannot seed the cache.
func (e *Engine) rememberCompleted(ctx context.Context, state completedPreviewState, inputs map[string]media.FileStamp, item Item, row webui.Recording) {
	if ctx.Err() != nil || item.Status != "completed" || len(inputs) != len(item.Evidence) || evidence(item.Recording) != state.Evidence {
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
		Version: completedPreviewVersion, Source: e.Source, Policy: e.DatePolicy(), KeepFilenames: e.KeepFilenames,
		DisableAutomaticChecksums: e.DisableAutomaticChecksums, Settle: e.Settle, State: state, Inputs: inputs, Outputs: outputs,
		Item: item, Row: row, HasReview: item.hasSavedReview, NotesChoices: item.notesChoices,
	})
	if err == nil {
		_, _ = e.store.db.Exec("INSERT INTO completed_previews VALUES (?, ?) ON CONFLICT(id) DO UPDATE SET snapshot=excluded.snapshot", e.completionKey(item.ID), raw)
	}
}

func (e *Engine) completedOutputs(ctx context.Context, item Item) map[string]media.FileStamp {
	stamps := make(map[string]media.FileStamp)
	if e.Mode != Copy {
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
		if os.IsNotExist(err) && item.CleanupMD5 && strings.EqualFold(filepath.Ext(ev.Path), ".md5") {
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
	return stamps
}
