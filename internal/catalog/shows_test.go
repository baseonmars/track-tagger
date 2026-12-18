package catalog

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCombinedShowTracklistRequiresExplicitIdentifiers(t *testing.T) {
	const tracklist = "Early Show\n01. First\n  [MISSING] title not known\n03. Third\n[MISSING] title not known\n\nLate Show (partial)\n01. Late first\n"
	for _, tc := range []struct {
		name   string
		last   string
		reason string
	}{
		{"explicit", "Late Show 01 d99t99.flac", ""},
		{"dated tape identifier", "db1970-01-20latet01.flac", ""},
		{"date disagrees with notes", "db1970-01-21latet01.flac", "filename date needs to match"},
		{"identifier belongs within a title", "Description db1970-01-20latet01.flac", "unmatched audio file in combined shows"},
		{"bare numbers are ambiguous", "01 Late first.flac", "unmatched audio file in combined shows"},
		{"duplicate identity", "Early Show 01 Duplicate.flac", "duplicate show track numbering"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := fixture(t, "show", 0, notes("Band", 0)+tracklist)
			for _, name := range []string{"db1970-01-20earlyt03.flac", "Early Show 01 Tape.flac", tc.last} {
				if err := os.WriteFile(filepath.Join(dir, name), []byte("fixture audio"), 0644); err != nil {
					t.Fatal(err)
				}
			}
			r := only(t, dir)
			if !r.CombinedShows || len(r.Tracks) != 3 {
				t.Fatalf("recording = %+v", r)
			}
			if tc.reason == "" {
				if r.Status != "ready" || r.Tracks[0].Title != "First" || r.Tracks[1].Number != 3 ||
					r.Tracks[1].Title != "Third" || r.Tracks[2].Title != "Late first" || r.Tracks[2].Show != "late" {
					t.Fatalf("combined track mappings = %+v, reasons: %v", r.Tracks, r.ReviewReasons)
				}
			} else {
				if r.Status != "needs-review" || !hasReason(r, tc.reason) {
					t.Fatalf("missing review reason %q: %+v", tc.reason, r)
				}
				for _, track := range r.Tracks {
					if filepath.Base(track.Path) == tc.last && track.Title != "" {
						t.Fatalf("matched an ambiguous file: %+v", track)
					}
					if tc.name == "duplicate identity" && filepath.Base(track.Path) == "Early Show 01 Tape.flac" && track.Title != "" {
						t.Fatalf("retained a duplicate match: %+v", track)
					}
				}
			}
		})
	}
}

func TestShowHeadingsAfterDiscHeadingsKeepDiscGrammar(t *testing.T) {
	const tracklist = "Disc 1\n\tEarly Show:\n01. First\nDisc 2\n\tLate Show:\n01. Second\n"
	dir := fixture(t, "show", 0, notes("Band", 0)+tracklist)
	for _, name := range []string{"d1t01.flac", "d2t01.flac"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("fixture audio"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	r := only(t, dir)
	if r.CombinedShows || r.Status != "ready" || len(r.Tracks) != 2 || r.Tracks[0].Title != "First" || r.Tracks[1].Title != "Second" {
		t.Fatalf("ordinary disc mapping = %+v", r)
	}
}

func TestCombinedShowCompactSetIdentifiersRequireExactMatches(t *testing.T) {
	const tracklist = "Early Show\n01. Opening\nLate Show\nSet 1\n01. Interlude\nSet 2\n01. Finale\n"
	for _, tc := range []struct {
		name   string
		last   string
		reason string
	}{
		{"different date", "db1970-01-21lates201.flac", "filename date needs to match"},
		{"missing set", "latet01.flac", "unmatched audio file in combined shows"},
		{"undeclared set", "lates301.flac", "unmatched audio file in combined shows"},
		{"extra digit", "lates1201.flac", "unmatched audio file in combined shows"},
		{"zero set", "lates001.flac", "unmatched audio file in combined shows"},
		{"track needs two digits", "lates21.flac", "unmatched audio file in combined shows"},
		{"token inside title", "Description lates201.flac", "unmatched audio file in combined shows"},
		{"duplicate dated alias", "db1970-01-20lates101.flac", "duplicate show track numbering"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := fixture(t, "show", 0, notes("Band", 0)+tracklist)
			for _, name := range []string{"Earlyt01.flac", "lates101.flac", tc.last} {
				if err := os.WriteFile(filepath.Join(dir, name), []byte("fixture audio"), 0644); err != nil {
					t.Fatal(err)
				}
			}
			r := only(t, dir)
			if r.Status != "needs-review" || !hasReason(r, tc.reason) || len(r.Tracks) != 3 {
				t.Fatalf("missing review reason %q: %+v", tc.reason, r)
			}
			for _, track := range r.Tracks {
				name := filepath.Base(track.Path)
				if (name == tc.last || tc.name == "duplicate dated alias" && name == "lates101.flac") && track.Title != "" {
					t.Fatalf("matched an invalid or duplicate compact identifier: %+v", track)
				}
			}
		})
	}
}

func TestCombinedShowTracklistRefusesDuplicateNotesAndUnnumberedTitles(t *testing.T) {
	const tracklist = "Early Show\n01. First\n01. Duplicate\nLate Show (partial)\n06. Sixth\nUnnumbered seventh song\n"
	dir := fixture(t, "show", 0, notes("Band", 0)+tracklist)
	for _, name := range []string{"db1970-01-20earlyt01.flac", "db1970-01-20latet06.flac", "db1970-01-20latet07.flac"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("fixture audio"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	r := only(t, dir)
	if r.Status != "needs-review" || !hasReason(r, "duplicate numbering in notes") ||
		!hasReason(r, "unmatched audio file in combined shows: db1970-01-20latet07.flac") {
		t.Fatalf("unsafe combined tracklist: %+v", r)
	}
	for _, track := range r.Tracks {
		name := filepath.Base(track.Path)
		want := ""
		if name == "db1970-01-20latet06.flac" {
			want = "Sixth"
		}
		if track.Title != want {
			t.Fatalf("%s has title %q, want %q", name, track.Title, want)
		}
	}
}
