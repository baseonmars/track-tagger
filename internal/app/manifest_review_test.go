package app

import (
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"track-tagger/internal/webui"
)

func TestWebManifestReferenceReview(t *testing.T) {
	finalNames := []string{"d1t01 Opening.flac", "d1t02 Second Song.flac", "d2t01 Encore.flac"}
	oldNames := []string{"01 tuning.flac", "02 Brown Paper Bag.flac", "d2t01 You Can't Hurt Me No More.flac"}
	for _, tc := range []struct {
		name      string
		listed    []string
		available int
		missing   []string
		corrupt   bool
	}{
		{name: "older names", listed: oldNames, available: 3, missing: oldNames},
		{name: "missing audio", listed: finalNames, available: 2, missing: finalNames[2:]},
		{name: "current", listed: finalNames, available: 3},
		{name: "corrupt audio", listed: oldNames, available: 3, missing: oldNames, corrupt: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, audio, tone := fingerprintRecording(t, DryRun)
			e.KeepFilenames = true
			if err := os.Remove(audio); err != nil {
				t.Fatal(err)
			}
			write := func(path string, data []byte) {
				t.Helper()
				if err := os.WriteFile(path, data, 0644); err != nil {
					t.Fatal(err)
				}
			}
			before := map[string][]byte{}
			for i, name := range finalNames[:tc.available] {
				path := filepath.Join(e.Source, name)
				data := tone
				if tc.corrupt && i == 0 {
					data = append([]byte(nil), tone...)
					data[len(data)-1] ^= 1
				}
				write(path, data)
				before[path] = data
			}
			notes := filepath.Join(e.Source, "notes.txt")
			before[notes] = []byte("Artist: Band\nDate: 1970-01-20\nVenue: Hall\nCity: London\nSet I\n01. Opening\n02. Second Song\nSet II\n01. Encore\n")
			write(notes, before[notes])
			manifest := filepath.Join(e.Source, "old.ffp")
			var contents strings.Builder
			for _, name := range tc.listed {
				fmt.Fprintf(&contents, "%s:%s\n", name, toneFingerprint)
			}
			before[manifest] = []byte(contents.String())
			write(manifest, before[manifest])

			s := realWeb(t, e, false)
			_, page := s.recordingPage()
			if len(tc.missing) == 0 {
				if strings.Contains(page, `id="manifest-issues-heading"`) {
					t.Fatal("current fingerprint has unresolved references")
				}
			} else {
				summary := fmt.Sprintf("<summary>old.ffp lists %d unresolved filename reference", len(tc.missing))
				if strings.Count(page, summary) != 1 || !strings.Contains(page, "Keep the original manifest in place") {
					t.Fatalf("missing or repeated manifest summary: %s", summary)
				}
				for _, name := range tc.missing {
					if !strings.Contains(page, "<code>"+html.EscapeString(name)+"</code>") {
						t.Fatalf("missing detail for %q", name)
					}
				}
			}

			form := renderedForm(t, page, "/review")
			preview := func() webui.ChecksumPreview {
				t.Helper()
				var result webui.ChecksumPreview
				body := s.request(http.MethodPost, "/preview-checksums", form, http.StatusOK)
				if err := json.Unmarshal([]byte(body), &result); err != nil {
					t.Fatal(err)
				}
				return result
			}
			switch tc.name {
			case "older names":
				if p := preview(); p.Blocker != "" || !strings.Contains(p.Changes, "Rebuild "+manifest) {
					t.Fatalf("could not preview rebuild with the old manifest in place: %+v", p)
				}
				form["track_number"][1] = form["track_number"][0]
				for _, endpoint := range []string{"/preview-checksums", "/review"} {
					if body := s.request(http.MethodPost, endpoint, form, http.StatusConflict); !strings.Contains(body, "duplicate disc/track mapping") {
						t.Fatalf("%s allowed an ambiguous mapping: %s", endpoint, body)
					}
				}
				form["track_number"][1] = "2"
				s.request(http.MethodPost, "/review", form, http.StatusSeeOther)
			case "missing audio":
				if !strings.Contains(page, "locate the listed track or a verified copy of it before proceeding") ||
					!strings.Contains(page, "Check the track list against the available audio files.") {
					t.Fatal("recording page omitted the missing audio guidance or show-notes mismatch")
				}
			case "current":
				if p := preview(); p.Blocker != "" || p.Changes != "No checksum manifest changes are planned." {
					t.Fatalf("current fingerprint should remain as is: %+v", p)
				}
			case "corrupt audio":
				if p := preview(); p.Changes != "" || !strings.Contains(p.Blocker, "CRC-16") {
					t.Fatalf("preview allowed corrupt audio: %+v", p)
				}
				if body := s.request(http.MethodPost, "/review", form, http.StatusConflict); !strings.Contains(body, "CRC-16") {
					t.Fatalf("save allowed corrupt audio: %s", body)
				}
			}
			for path, data := range before {
				checkNotesBytes(t, path, data)
			}
			files, err := os.ReadDir(e.Source)
			if err != nil || len(files) != len(before) {
				t.Fatalf("preview changed the recording inventory: %v %v", files, err)
			}
		})
	}
}
