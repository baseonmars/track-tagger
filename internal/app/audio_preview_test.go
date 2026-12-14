package app

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"track-tagger/internal/media"
)

func TestAudioPreviewRestart(t *testing.T) {
	for _, scenario := range []string{"unchanged", "changed notes", "replaced audio", "damaged cache", "strict review"} {
		t.Run(scenario, func(t *testing.T) {
			e, audio := engineFixture(t, DryRun)
			if err := e.OpenStorage(); err != nil {
				t.Fatal(err)
			}
			awaitWebLibrary(t, e)
			_, items := e.librarySnapshot()
			original := items[0]
			ctx := context.Background()
			hashes := e.store.loadAudioPreview(ctx, original.ID)
			if len(hashes) != 1 || hashes[audio].SHA256 != checkedHash(t, audio) {
				t.Fatalf("unexpected cold cache: %+v", hashes)
			}
			// Model an exact stamp match but with a different content hash.
			// Only the non-authoritative background preview may reuse it.
			if scenario == "strict review" {
				entry := hashes[audio]
				entry.SHA256 = strings.Repeat("a", 64)
				hashes[audio] = entry
				data, err := json.Marshal(hashes)
				if err != nil {
					t.Fatal(err)
				}
				digest := sha256.Sum256(data)
				if _, err = e.store.db.Exec("UPDATE audio_previews SET hashes=?, checksum=?", data, digest[:]); err != nil {
					t.Fatal(err)
				}
			}
			if scenario == "damaged cache" {
				if _, err := e.store.db.Exec("UPDATE audio_previews SET checksum=zeroblob(32)"); err != nil {
					t.Fatal(err)
				}
				if e.store.loadAudioPreview(ctx, original.ID) != nil {
					t.Fatal("damaged cache accepted")
				}
			}
			var before int64
			if err := e.store.db.QueryRow("SELECT rowid FROM audio_previews").Scan(&before); err != nil {
				t.Fatal(err)
			}
			if err := e.Close(); err != nil {
				t.Fatal(err)
			}
			switch scenario {
			case "changed notes":
				if err := os.WriteFile(filepath.Join(e.Source, "notes.txt"), []byte("Artist: Band\nVenue: Hall\n01. Updated Song\n"), 0600); err != nil {
					t.Fatal(err)
				}
			case "replaced audio":
				data, err := os.ReadFile(audio)
				if err != nil {
					t.Fatal(err)
				}
				st, err := os.Stat(audio)
				if err != nil {
					t.Fatal(err)
				}
				data[len(data)-1] ^= 1
				tmp := audio + ".tmp"
				if err = os.WriteFile(tmp, data, 0600); err != nil {
					t.Fatal(err)
				}
				if err = os.Chtimes(tmp, st.ModTime(), st.ModTime()); err != nil {
					t.Fatal(err)
				}
				if err = media.Replace(tmp, audio); err != nil {
					t.Fatal(err)
				}
			}
			next, err := New(e.Options)
			if err != nil {
				t.Fatal(err)
			}
			defer next.Close()
			if err = next.OpenStorage(); err != nil {
				t.Fatal(err)
			}
			awaitWebLibrary(t, next)
			_, items = next.librarySnapshot()
			item := items[0]
			if scenario == "strict review" {
				if item.Fingerprint == original.Fingerprint {
					t.Fatal("did not reuse persisted audio hash")
				}
				if fixturePlan(t, next).Recordings[0].Fingerprint != original.Fingerprint {
					t.Fatal("strict scan reused preview")
				}
				if err := next.SaveReview(item.ID, item); err == nil || !strings.Contains(err.Error(), "inputs changed") {
					t.Fatalf("strict review: %v", err)
				}
				return
			}
			if scenario == "changed notes" && (item.Status != "needs-review" || item.Tracks[0].Title != "Updated Song") {
				t.Fatal("notes were not reparsed")
			}
			fresh, err := next.Scan()
			if err != nil || fresh.Recordings[0].Fingerprint != item.Fingerprint {
				t.Fatalf("restart differs from fresh scan: %v", err)
			}
			if scenario == "replaced audio" && item.Fingerprint == original.Fingerprint {
				t.Fatal("replacement undetected")
			}
			var after int64
			if err := next.store.db.QueryRow("SELECT rowid FROM audio_previews").Scan(&after); err != nil {
				t.Fatal(err)
			}
			if (after != before) != (scenario == "replaced audio" || scenario == "damaged cache") {
				t.Fatalf("unexpected cache write: row %d -> %d", before, after)
			}
		})
	}
}
