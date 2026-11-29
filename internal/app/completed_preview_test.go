package app

import (
	"context"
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
		{name: "unchanged", mode: Write},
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
				if row.Status != "completed" || len(row.Tracks) != 1 || len(row.Notes) != 1 || row.Notes[0].Text == "" {
					t.Fatalf("cached detail: %+v", row)
				}
			} else if row.Status == "completed" {
				t.Fatal("changed recording still listed as completed")
			}
		})
	}
}
