package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"track-tagger/internal/app"
	"track-tagger/internal/preferences"
)

func TestScanAutoFFPOverrideIsIndependentOfChecksumPreference(t *testing.T) {
	root := t.TempDir()
	for _, key := range []string{"HOME", "XDG_CONFIG_HOME", "AppData"} {
		t.Setenv(key, filepath.Join(root, "config"))
	}
	if err := preferences.SetAutoFFP(false); err != nil {
		t.Fatal(err)
	}

	source := filepath.Join(root, "show")
	if err := os.Mkdir(source, 0700); err != nil {
		t.Fatal(err)
	}
	encoded, err := os.ReadFile(filepath.Join("..", "..", "tests", "testdata", "tone.flac"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "t01.flac"), encoded, 0600); err != nil {
		t.Fatal(err)
	}
	notes := "Artist: Band\nDate: 1970-01-20\nVenue: Hall\nCity: London\n01. First Song\n"
	if err := os.WriteFile(filepath.Join(source, "notes.txt"), []byte(notes), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name            string
		flags           []string
		enableSavedPref bool
		want            bool
	}{
		{"enable FFP with checksums disabled", []string{"--auto-ffp=true", "--update-checksums=false"}, false, true},
		{"saved preference applies to the next scan", []string{"--update-checksums=true"}, false, false},
		{"explicit disable wins over the saved preference", []string{"--auto-ffp=false", "--update-checksums=true"}, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.enableSavedPref {
				if err := preferences.SetAutoFFP(true); err != nil {
					t.Fatal(err)
				}
			}
			planFile := filepath.Join(t.TempDir(), "plan.json")
			args := []string{"scan", source, "--settle=0", "--rename-files=false", "--state", filepath.Join(root, "state"), "--plan", planFile}
			if err := run(append(args, tc.flags...)); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(planFile)
			if err != nil {
				t.Fatal(err)
			}
			var p app.Plan
			if err := json.Unmarshal(data, &p); err != nil {
				t.Fatal(err)
			}
			if len(p.Recordings) != 1 {
				t.Fatalf("recording count = %d", len(p.Recordings))
			}
			item := p.Recordings[0]
			if item.AutoFFP != tc.want || (item.FFP != nil) != tc.want {
				t.Fatalf("auto FFP = %v, plan = %+v, want enabled = %v", item.AutoFFP, item.FFP, tc.want)
			}
			if item.FFP != nil && (item.FFP.Action != "Create" || item.FFP.Target != filepath.Join(item.Path, "show.ffp")) {
				t.Fatalf("unexpected companion plan: %+v", item.FFP)
			}
		})
	}
}
