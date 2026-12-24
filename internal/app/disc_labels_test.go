package app

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestDiscLabelModeStateWithoutRecording(t *testing.T) {
	state := filepath.Join(t.TempDir(), "state with # and spaces")
	if mode, err := LoadDiscLabelMode(state); err != nil || mode != "disc" {
		t.Fatalf("default mode = %q, error %v", mode, err)
	}
	if err := SaveDiscLabelMode(state, "invalid"); err == nil {
		t.Fatal("saved an invalid disc label mode")
	}
	if _, err := os.Stat(state); !os.IsNotExist(err) {
		t.Fatalf("reading or rejecting a mode created a state directory: %v", err)
	}
	if _, err := LoadDiscLabelMode(""); err == nil {
		t.Fatal("empty state should fail without using the working directory")
	}
	if err := SaveDiscLabelMode("", "auto"); err == nil {
		t.Fatal("empty state should fail without using the working directory")
	}
	legacy, err := OpenStore(state)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = legacy.Close() })
	if err := legacy.saveSetting(legacyDiscLabelsSetting, true); err != nil {
		t.Fatal(err)
	}
	if mode, err := LoadDiscLabelMode(state); err != nil || mode != "auto" {
		t.Fatalf("legacy enabled mode = %q, error %v", mode, err)
	}
	for _, want := range []string{"disc", "show", "set", "auto"} {
		if err := SaveDiscLabelMode(state, want); err != nil {
			t.Fatal(err)
		}
		if mode, err := LoadDiscLabelMode(state); err != nil || mode != want {
			t.Fatalf("stored mode = %q, want %q, error %v", mode, want, err)
		}
	}
	unlock, err := legacy.acquire()
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if err := SaveDiscLabelMode(state, "set"); err == nil || !strings.Contains(err.Error(), "writer is active") {
		t.Fatalf("saving with a different writer active: %v", err)
	}
}

func TestDiscLabelModesByRecordingType(t *testing.T) {
	e, audio := engineFixture(t, Write)
	for _, path := range []string{audio, filepath.Join(e.Source, "notes.txt")} {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	for _, r := range []struct {
		folder, tracklist string
		names             []string
	}{
		{"combined", "Early Show\n01. First\nLate Show\nSet 1\n01. Second\nSet 2\n01. Last\n", []string{"Earlyt01.flac", "lates101.flac", "lates201.flac"}},
		{"sets", "Set 1\n01. First\nSet 2\n01. Last\n", []string{"s1t01.flac", "set 201.flac"}},
		{"discs", "Disc 1\n01. First\nDisc 2\n01. Last\n", []string{"d1t01.flac", "d2t01.flac"}},
	} {
		dir := filepath.Join(e.Source, r.folder)
		if err := os.Mkdir(dir, 0755); err != nil {
			t.Fatal(err)
		}
		for i, name := range r.names {
			renameFixtureAudio(t, filepath.Join(dir, name), byte(i+1))
		}
		notes := "Artist: Band\nDate: 1970-01-20\nVenue: Hall\nCity: London\n" + r.tracklist
		if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte(notes), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.OpenStorage(); err != nil {
		t.Fatal(err)
	}
	initial, err := e.Scan()
	if err != nil || len(initial.Recordings) != 3 {
		t.Fatalf("initial scan = %+v, error %v", initial, err)
	}
	for _, item := range initial.Recordings {
		if webRecord(item).OfferOmitDiscTags {
			t.Fatalf("%s offered omission on a multi-disc recording", item.RelativePath)
		}
		item.OmitDiscTags = true
		item.Tracks = slices.Clone(item.Tracks)
		for i := range item.Tracks {
			item.Tracks[i].Disc = 1
			item.Tracks[i].Number = i + 1
		}
		if err := e.SaveReview(item.ID, item); err == nil || !strings.Contains(err.Error(), "single-disc") {
			t.Fatalf("%s allowed omission after remapping: %v", item.RelativePath, err)
		}
	}
	for _, c := range []struct {
		mode          string
		combined, set bool
	}{
		{mode: "disc"},
		{mode: "show", combined: true},
		{mode: "set", set: true},
		{mode: "auto", combined: true, set: true},
	} {
		t.Run(c.mode, func(t *testing.T) {
			if err := SaveDiscLabelMode(e.State, c.mode); err != nil {
				t.Fatal(err)
			}
			plan, err := e.Scan()
			if err != nil || len(plan.Recordings) != 3 {
				t.Fatalf("scan = %+v, error %v", plan, err)
			}
			for _, item := range plan.Recordings {
				ordinary := item.RelativePath == "discs"
				suggest := item.RelativePath == "combined" && c.combined || item.RelativePath == "sets" && c.set
				hold := !ordinary && c.mode != "disc"
				row := webRecord(item)
				if row.ShowDiscNumbers != suggest || row.DiscLabelMismatch != (hold && !suggest) ||
					(item.Status == "needs-review") != hold || item.ShowDiscNumbers || row.OfferShowDiscNumbers == ordinary {
					t.Fatalf("mode %s, recording %s: status %s, suggestion %v, mismatch %v", c.mode, item.RelativePath, item.Status, row.ShowDiscNumbers, row.DiscLabelMismatch)
				}
				if hold && !suggest {
					for _, older := range initial.Recordings {
						if older.ID == item.ID {
							oldPlan := Plan{Version: initial.Version, Source: initial.Source, Recordings: []Item{older}}
							if jobs, err := e.Apply(oldPlan); err == nil || !strings.Contains(err.Error(), incompatibleDiscLabelsReview) || len(jobs) != 0 {
								t.Fatalf("an older numeric plan bypassed the mismatched preference: %v, %v", jobs, err)
							}
						}
					}
				}
			}
		})
	}
}
