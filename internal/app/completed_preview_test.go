package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"track-tagger/internal/catalog"
)

func TestCompletedPreviewSurvivesRestart(t *testing.T) {
	for _, tc := range []struct {
		name string
		mode Mode
		edit func(*Engine) error
	}{
		{name: "unchanged version 3 preview", mode: Write},
		{name: "notes changed", mode: Write, edit: func(e *Engine) error {
			return os.WriteFile(filepath.Join(e.Source, "notes.txt"), []byte("Artist: Other Band\n"), 0600)
		}},
		{name: "companion added", mode: Write, edit: func(e *Engine) error {
			return os.WriteFile(filepath.Join(e.Source, "extra.txt"), []byte("Artist: Other Band\n"), 0600)
		}},
		{name: "copy output changed", mode: Copy, edit: func(e *Engine) error {
			return os.WriteFile(filepath.Join(e.Destination, "notes.txt"), []byte("changed output"), 0600)
		}},
		{name: "copy outputs unchanged", mode: Copy},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, _ := engineFixture(t, tc.mode)
			p := fixturePlan(t, e)
			if _, err := e.Apply(p); err != nil {
				t.Fatal(err)
			}
			id := p.Recordings[0].ID
			awaitWebLibrary(t, e)
			var count int
			if err := e.store.db.QueryRow("SELECT count(*) FROM completed_previews").Scan(&count); err != nil || count != 1 {
				t.Fatalf("completed previews: %d, %v", count, err)
			}
			if tc.name == "unchanged version 3 preview" {
				var raw []byte
				key := e.completionKey(id)
				if err := e.store.db.QueryRow("SELECT snapshot FROM completed_previews WHERE id = ?", key).Scan(&raw); err != nil {
					t.Fatal(err)
				}
				var snapshot completedPreview
				if err := json.Unmarshal(raw, &snapshot); err != nil {
					t.Fatal(err)
				}
				snapshot.Version = 3
				snapshot.Item.AutomaticDiscNumbers = false
				raw, err := json.Marshal(snapshot)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := e.store.db.Exec("UPDATE completed_previews SET snapshot = ? WHERE id = ?", raw, key); err != nil {
					t.Fatal(err)
				}
			}
			if err := e.Close(); err != nil {
				t.Fatal(err)
			}
			if tc.edit != nil {
				if err := tc.edit(e); err != nil {
					t.Fatal(err)
				}
			}
			other := filepath.Join(e.Source, "other")
			if err := os.Mkdir(other, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(other, "t01.mp3"), []byte("playback only"), 0600); err != nil {
				t.Fatal(err)
			}

			reopened, err := New(e.Options)
			if err != nil {
				t.Fatal(err)
			}
			defer reopened.Close()
			if err = reopened.OpenStorage(); err != nil {
				t.Fatal(err)
			}
			var completedParsed, otherParsed bool
			reopened.library.validate = func(ctx context.Context, d catalog.Discovery) (catalog.Recording, error) {
				if d.ID == id {
					completedParsed = true
				} else {
					otherParsed = true
				}
				return reopened.DatePolicy().Validate(reopened.Source, d, func(path string) (catalog.Evidence, error) {
					return catalog.FingerprintContext(ctx, path)
				})
			}
			awaitWebLibrary(t, reopened)
			if completedParsed != (tc.edit != nil) || !otherParsed {
				t.Fatalf("parser calls for original and other recording: %v, %v", completedParsed, otherParsed)
			}
			w := WebBackend{E: reopened}
			row, err := w.Get(context.Background(), id)
			if err != nil {
				t.Fatal(err)
			}
			if tc.edit == nil {
				_, items := reopened.librarySnapshot()
				for _, item := range items {
					if item.ID == id && !item.AutomaticDiscNumbers {
						t.Fatal("cached draft did not use the current automatic disc numbering policy")
					}
				}
				if row.Status != "completed" || len(row.Tracks) != 1 || len(row.Notes) != 1 || row.Notes[0].Text == "" {
					t.Fatalf("cached detail: %+v", row)
				}
			} else if row.Status == "completed" {
				t.Fatal("changed recording still listed as completed")
			}
		})
	}
}

func TestNoShowNotesPreviewSurvivesRestart(t *testing.T) {
	for _, tc := range []struct {
		name   string
		edit   func(*Engine, string) error
		status string
	}{
		{name: "unchanged", status: "completed"},
		{name: "notes added", status: "ready", edit: func(e *Engine, _ string) error {
			return os.WriteFile(filepath.Join(e.Source, "notes.txt"), []byte("Artist: Band\nDate: 1970-01-20\nVenue: Hall\nCity: London\n01. First Song\n"), 0600)
		}},
		{name: "hold added", status: "needs-review", edit: func(e *Engine, id string) error {
			_, err := e.store.db.Exec("INSERT INTO holds VALUES (?)", id)
			return err
		}},
		{name: "review saved", status: "ready", edit: func(e *Engine, id string) error {
			p, err := e.Scan()
			if err != nil {
				return err
			}
			item := p.Recordings[0]
			item.Reviewed = true
			return e.store.saveReview(id, evidence(item.Recording), item)
		}},
		{name: "notes signature enabled", status: "completed", edit: func(e *Engine, _ string) error {
			return e.store.saveSetting(notesSignatureSetting, true)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, _ := engineFixture(t, Copy)
			if err := os.Remove(filepath.Join(e.Source, "notes.txt")); err != nil {
				t.Fatal(err)
			}
			if err := e.OpenStorage(); err != nil {
				t.Fatal(err)
			}
			awaitWebLibrary(t, e)
			_, items := e.librarySnapshot()
			if len(items) != 1 || !items[0].NoShowNotes || items[0].Status != "completed" {
				t.Fatalf("initial preview: %+v", items)
			}
			id := items[0].ID
			var count int
			err := e.store.db.QueryRow("SELECT count(*) FROM completions").Scan(&count)
			if err != nil || count != 0 {
				t.Fatalf("write/copy completions: %d, %v", count, err)
			}
			if err := e.Close(); err != nil {
				t.Fatal(err)
			}
			reopened, err := New(e.Options)
			if err != nil {
				t.Fatal(err)
			}
			defer reopened.Close()
			if err := reopened.OpenStorage(); err != nil {
				t.Fatal(err)
			}
			if tc.edit != nil {
				if err := tc.edit(reopened, id); err != nil {
					t.Fatal(err)
				}
			}
			parsed := false
			reopened.library.validate = func(ctx context.Context, d catalog.Discovery) (catalog.Recording, error) {
				parsed = true
				return reopened.DatePolicy().Validate(reopened.Source, d, func(path string) (catalog.Evidence, error) {
					return catalog.FingerprintContext(ctx, path)
				})
			}
			awaitWebLibrary(t, reopened)
			if parsed != (tc.edit != nil) {
				t.Fatalf("parser called: %v", parsed)
			}
			_, items = reopened.librarySnapshot()
			if len(items) != 1 || items[0].Status != tc.status || items[0].NoShowNotes != (tc.status == "completed") {
				t.Fatalf("reopened preview: %+v", items)
			}
		})
	}
}

func TestLegacyCompletedPreviewRechecksManifestReferences(t *testing.T) {
	e, _, _ := fingerprintRecording(t, DryRun)
	if err := os.Remove(filepath.Join(e.Source, "notes.txt")); err != nil {
		t.Fatal(err)
	}
	manifest := filepath.Join(e.Source, "old.ffp")
	if err := os.WriteFile(manifest, []byte("01 Old Song.flac:"+toneFingerprint+"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	awaitWebLibrary(t, e)
	status, _ := e.librarySnapshot()
	id := status.Recordings[0].ID
	var snapshot completedPreview
	if err := json.Unmarshal(e.loadCompletedPreview(id), &snapshot); err != nil {
		t.Fatal(err)
	}
	snapshot.Version = 7
	snapshot.Item.ManifestIssues, snapshot.Row.ManifestIssues = nil, nil
	raw, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.db.Exec("UPDATE completed_previews SET snapshot = ? WHERE id = ?", raw, e.completionKey(id)); err != nil {
		t.Fatal(err)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := New(e.Options)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	awaitWebLibrary(t, reopened)
	row, err := (WebBackend{E: reopened}).Get(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if row.Status != "completed" || len(row.ManifestIssues) != 1 || row.ManifestIssues[0].Path != "old.ffp" {
		t.Fatalf("legacy pass-through hid the manifest warning: %+v", row)
	}
}
