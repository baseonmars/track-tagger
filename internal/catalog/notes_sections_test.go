package catalog

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestContinuousSetNumberingMatchesFlatFiles(t *testing.T) {
	const continuous = "Set 1\n01. First\n02. Second\nSet 2\n03. Third  4:33\n04. Last\n"
	for _, tc := range []struct {
		name  string
		notes string
		files []string
		ready bool
	}{
		{"continuous sets", continuous, []string{"04 Last.flac", "02 Second.flac", "01 First.flac", "03 set 2 intro.flac"}, true},
		{"identifier-safe rename", continuous, []string{"01 First.flac", "02 Second.flac", "d1t03 Third on CD 2 03.flac", "04 Last.flac"}, true},
		{"custom name with a non-leading track token", continuous, []string{"Album - t01 First.flac", "Album - t02 Second.flac", "1977-05-08t03 Third.flac", "Album - d1t04 Last.flac"}, true},
		{"empty set", strings.Replace(continuous, "Set 2", "Set 2\nSet 3", 1), []string{"01.flac", "02.flac", "03.flac", "04.flac"}, false},
		{"explicit disc heading", strings.Replace(continuous, "Set 2", "Disc 2", 1), []string{"01.flac", "02.flac", "03.flac", "04.flac"}, false},
		{"explicit note disc", strings.Replace(continuous, "03.", "d2t03", 1), []string{"01.flac", "02.flac", "03.flac", "04.flac"}, false},
		{"nonconsecutive sets", strings.Replace(continuous, "Set 2", "Set 3", 1), []string{"01.flac", "02.flac", "03.flac", "04.flac"}, false},
		{"reset track numbering", strings.Replace(continuous, "03.", "01.", 1), []string{"01.flac", "02.flac", "03.flac", "04.flac"}, false},
		{"matching gaps", strings.Replace(continuous, "04.", "05.", 1), []string{"01.flac", "02.flac", "03.flac", "05.flac"}, false},
		{"duplicate audio identifiers", continuous, []string{"01.flac", "02.flac", "03 A.flac", "03 B.flac"}, false},
		{"unnumbered audio", continuous, []string{"01.flac", "02.flac", "Third.flac", "04.flac"}, false},
		{"conflicting filename identifier", continuous, []string{"01.flac", "02.flac", "03 t04.flac", "04.flac"}, false},
		{"explicit second disc filename", continuous, []string{"01.flac", "02.flac", "d2t03 Third.flac", "04.flac"}, false},
		{"explicit disc folder", continuous, []string{"01.flac", "02.flac", "Disc 1/03.flac", "04.flac"}, false},
		{"missing file", continuous, []string{"01.flac", "02.flac", "03.flac"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := fixture(t, "show", 0, notes("Band", 0)+tc.notes)
			for _, file := range tc.files {
				path := filepath.Join(dir, filepath.FromSlash(file))
				if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte("fixture audio"), 0644); err != nil {
					t.Fatal(err)
				}
			}
			r := only(t, dir)
			if !tc.ready {
				if r.Status != "needs-review" {
					t.Fatalf("expected review, got %+v", r)
				}
				for _, track := range r.Tracks {
					if track.Disc == 1 && (track.Title == "Third" || track.Title == "Last") {
						t.Fatalf("matched a track without sufficient evidence: %+v", track)
					}
				}
				return
			}
			if r.Status != "ready" || len(r.Tracks) != len(tc.files) {
				t.Fatalf("recording did not reconcile: %+v", r)
			}
			for index, title := range []string{"First", "Second", "Third", "Last"} {
				track := r.Tracks[index]
				if track.Disc != 1 || track.Number != index+1 || track.Title != title {
					t.Errorf("track = %+v, want disc 1 track %d %q", track, index+1, title)
				}
			}
		})
	}
}

func TestCP1252NotesLimitCountsRawBytes(t *testing.T) {
	// Each Windows-1252 byte expands to two UTF-8 bytes. The input remains
	// below the raw-file limit while its decoded representation exceeds it.
	s := "Artist: Band\nDate: 1989-09-05\nVenue: Hall\nSource: " + strings.Repeat("\xe9", (4<<20)-128) + "\n01. Song\n"
	r := only(t, fixture(t, "show", 1, s))
	if r.Status != "ready" || r.Tracks[0].Title != "Song" {
		t.Fatalf("raw-under-limit Windows-1252 notes rejected: %v, %v", r.Status, r.ReviewReasons)
	}
}

func TestOversizedRawNotesRequireReview(t *testing.T) {
	r := only(t, fixture(t, "show", 1, "Artist: Band\nDate: 1989-09-05\nVenue: Hall\n01. Song\n"+strings.Repeat("x", 4<<20)))
	if !hasReason(r, "notes exceed 4 MiB") || r.Tracks[0].Title != "" {
		t.Fatalf("oversized raw notes were parsed: %v", r.ReviewReasons)
	}
}

// These cases are synthetic and independent of the research evaluation corpus.
func TestNotesSectionBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name   string
		notes  string
		want   map[string]string
		review bool
	}{
		{"written sets", "Set One:\n01. First\nSet Two\n01. Second\nDisc Ten\n01. Last\n", map[string]string{"1:1": "First", "2:1": "Second", "10:1": "Last"}, false},
		{"technical numbered rows", "01. Song\nTransfer notes:\n01. Deck calibration\n02. Cable change\n", map[string]string{"1:1": "Song"}, false},
		{"checksum numbered rows", "Checksums:\n01. abcdef0123456789\n02. abcdef0123456789\nTracklist:\n01. Song\n", map[string]string{"1:1": "Song"}, false},
		{"technical explicit resume", "Source:\n01. Recorder setting\nSet Two\n01. Song\n", map[string]string{"2:1": "Song"}, false},
		{"technical identifier resume", "Transfer notes:\n01. Calibration\nd2t01 Song\n02. Next\n", map[string]string{"2:1": "Song", "2:2": "Next"}, false},
		{"medley punctuation", "01. First >\n    Second ->\n\tThird [reprise]\n02. Last\n", map[string]string{"1:1": "First > Second -> Third [reprise]", "1:2": "Last"}, false},
		{"medley duration", "01. First >\t05:22\n    Second\n", map[string]string{"1:1": "First > Second"}, false},
		{"medley duration on each line", "01. First > [05:22]\n    Second -> (3:08)\n    Third  02:50\n", map[string]string{"1:1": "First > Second -> Third"}, false},
		{"consecutive clock titles", "01. Meet Me at 5:00\n02. Stop at 11:44\n03. Home by 2:50\n", map[string]string{"1:1": "Meet Me at 5:00", "1:2": "Stop at 11:44", "1:3": "Home by 2:50"}, false},
		{"single-space clock within medley", "01. First > 5:22\n    Second\n", map[string]string{"1:1": "First > 5:22 Second"}, false},
		{"decorated headings", "-Set 2-\n01. First\nDisc 3 (46:53)\n01. Second\nDisc 4 - 42:07\n01. Last\n", map[string]string{"2:1": "First", "3:1": "Second", "4:1": "Last"}, false},
		{"metadata stops medley", "01. First >\n    Venue: Hall\n02. Last\n", map[string]string{"1:1": "First >", "1:2": "Last"}, false},
		{"heading stops medley", "01. First >\n    Notes:\n    Second\n02. Last\n", map[string]string{"1:1": "First >", "1:2": "Last"}, false},
		{"numbered title colon", "01 Song:\nd2t01 Other Song:\n", map[string]string{"1:1": "Song:", "2:1": "Other Song:"}, false},
		{"same indent is ambiguous", "    01. First >\n    Possible prose\n    02. Last\n", map[string]string{"1:1": "First >", "1:2": "Last"}, true},
		{"deeper indent joins", "    01. First >\n        Second\n    02. Last\n", map[string]string{"1:1": "First > Second", "1:2": "Last"}, false},
		{"fingerprint stops medley", "01. First >\n    file.flac:0123456789abcdef0123456789abcdef\n", map[string]string{"1:1": "First >"}, false},
		{"md5 stops medley", "01. First >\n    0123456789abcdef0123456789abcdef *file.flac\n", map[string]string{"1:1": "First >"}, false},
		{"sfv stops medley", "01. First >\n    file.flac ABCD1234\n", map[string]string{"1:1": "First >"}, false},
		{"sha section", "SHA-256:\n01. Technical row\nTracklist:\n01. Song\n", map[string]string{"1:1": "Song"}, false},
		{"duration table before tracks", "length expanded size cdr WAVE problems fmt ratio filename\n01. Technical row\nSet One\n01. Song\n", map[string]string{"1:1": "Song"}, false},
		{"blank stops medley", "01. First >\n\n    Second\n02. Last\n", map[string]string{"1:1": "First >", "1:2": "Last"}, false},
		{"technical stops medley", "01. First >\n    Source:\n    01. Calibration\n", map[string]string{"1:1": "First >"}, false},
		{"inline source metadata", "Source: microphone > DAT\nTransfer: January 1st, 2019\n01. Song\n", map[string]string{"1:1": "Song"}, false},
		{"unproven continuation", "01. First\n    Possible second title\n02. Last\n", map[string]string{"1:1": "First", "1:2": "Last"}, true},
		{"encore keeps numbering", "Set Two\n01. First\nEncore:\n02. Last\n", map[string]string{"2:1": "First", "2:2": "Last"}, false},
		{"duplicate after encore", "01. First\nEncore:\n01. Last\n", map[string]string{"1:1": ""}, true},
		{"ambiguous section", "01. First\nSet Two - acoustic\n01. Second\n", map[string]string{"1:1": ""}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := Recording{}
			titles := map[string]string{}
			parseNotes(&r, tc.notes, titles, map[string]bool{}, map[string]bool{})
			if !reflect.DeepEqual(titles, tc.want) {
				t.Errorf("titles = %#v, want %#v", titles, tc.want)
			}
			if (len(r.ReviewReasons) > 0) != tc.review {
				t.Errorf("review reasons = %v, want review %v", r.ReviewReasons, tc.review)
			}
		})
	}
}
