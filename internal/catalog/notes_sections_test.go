package catalog

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestContinuousSetNumberingMatchesSetLocalFiles(t *testing.T) {
	for _, tc := range []struct {
		name           string
		setTwoFiles    int
		skipSetTwoFile int
		extraFile      string
		ambiguousDate  bool
		wantReason     string
	}{
		{name: "complete", setTwoFiles: 10},
		{name: "extra file with ambiguous date", setTwoFiles: 11, ambiguousDate: true, wantReason: "set 2 track count mismatch: 10 listed titles, 11 audio files"},
		{name: "missing last file", setTwoFiles: 9, wantReason: "set 2 track count mismatch: 10 listed titles, 9 audio files"},
		{name: "gap with equal counts", setTwoFiles: 11, skipSetTwoFile: 4, wantReason: "unmatched audio file: set 201.flac"},
		{name: "duplicate with equal counts", setTwoFiles: 10, skipSetTwoFile: 4, extraFile: "set_202.flac", wantReason: "duplicate file numbering: 2:2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			review := tc.wantReason != ""
			var showNotes, report, fingerprints strings.Builder
			header := notes("Example Band", 0)
			if tc.ambiguousDate {
				header = strings.Replace(header, "1970-01-20", "05/04/1985", 1)
			}
			showNotes.WriteString(header)

			expected := make(map[string]Track)
			globalNumber := 0
			for set, listedCount := range []int{8, 10, 14} {
				disc := set + 1
				fmt.Fprintf(&showNotes, "\nSet %s\n", []string{"I", "II", "III"}[set])
				fileCount := listedCount
				if disc == 2 {
					fileCount = tc.setTwoFiles
				}
				for fileNumber := 1; fileNumber <= fileCount; fileNumber++ {
					if disc == 2 && fileNumber == tc.skipSetTwoFile {
						continue
					}
					base := fmt.Sprintf("set %d%02d.flac", disc, fileNumber)
					duration := "3:25.00"
					if disc == 2 && fileNumber == 1 {
						duration = "0:04.40"
					}
					fmt.Fprintf(&report, " %s 2604 B cxx -- ---xx flac 0.5111 %s\n", duration, base)
					fmt.Fprintf(&fingerprints, "%s:0123456789abcdef0123456789abcdef\n", base)
					want := Track{Disc: disc, Number: fileNumber}
					if disc != 2 || !review {
						want.Title = fmt.Sprintf("Concert song %d", globalNumber+fileNumber)
					}
					expected[base] = want
				}
				for range listedCount {
					globalNumber++
					fmt.Fprintf(&showNotes, "%02d. Concert song %d\n", globalNumber, globalNumber)
				}
			}
			if tc.extraFile != "" {
				expected[tc.extraFile] = Track{Disc: 2, Number: 2}
			}
			fmt.Fprintf(&showNotes, "\nCredits: Example Crew\nLineage: DAT > FLAC\n\nflac fingerprints:\n%s\nshntool output:\n%s", fingerprints.String(), report.String())
			dir := fixture(t, "show", 0, showNotes.String())
			for base := range expected {
				if err := os.WriteFile(filepath.Join(dir, base), []byte("fixture audio"), 0644); err != nil {
					t.Fatal(err)
				}
			}

			recordings, err := ReviewAmbiguous.Scan(dir)
			if err != nil || len(recordings) != 1 {
				t.Fatalf("expected one recording, got %d and error %v", len(recordings), err)
			}
			r := recordings[0]
			wantStatus := "ready"
			if review {
				wantStatus = "needs-review"
			}
			if r.Status != wantStatus || len(r.Tracks) != len(expected) {
				t.Errorf("got status %q and %d tracks, want %q and %d: %v", r.Status, len(r.Tracks), wantStatus, len(expected), r.ReviewReasons)
			}
			if tc.wantReason != "" && !hasReason(r, tc.wantReason) {
				t.Errorf("missing review reason %q: %v", tc.wantReason, r.ReviewReasons)
			}
			if tc.ambiguousDate && (!hasReason(r, "ambiguous numeric concert date: 05/04/1985") || !hasReason(r, "unmatched audio file: set 201.flac")) {
				t.Errorf("review must retain the printed date and identify the unmatched short file: %v", r.ReviewReasons)
			}
			for _, track := range r.Tracks {
				base := filepath.Base(track.Path)
				want, ok := expected[base]
				if !ok || track.Disc != want.Disc || track.Number != want.Number || track.Title != want.Title {
					t.Errorf("%s mapped to %d:%d %q, want %d:%d %q", base, track.Disc, track.Number, track.Title, want.Disc, want.Number, want.Title)
				}
				delete(expected, base)
			}
			if len(expected) != 0 {
				t.Errorf("files missing from scan: %v", expected)
			}
		})
	}
}

func TestContinuousSetNumberingWithCompanionNotes(t *testing.T) {
	const show = "Set I\n01. First\n02. Second\nSet II\n03. Third\n04. Fourth\n05. Fifth\n06. Sixth\nSet III\n07. Seventh\n"
	completeTitles := map[string]string{
		"demo1970-01-20s1t01.flac": "First", "demo1970-01-20s1t02.flac": "Second",
		"demo1970-01-20s2t01.flac": "Third", "demo1970-01-20s2t02.flac": "Fourth",
		"demo1970-01-20s2t03.flac": "Fifth", "demo1970-01-20s2t04.flac": "Sixth",
		"demo1970-01-20s3t01.flac": "Seventh",
	}
	for _, tc := range []struct {
		name, companionName, companion, showNotes, wantReason string
		extraAudio                                            bool
		wantTitles                                            map[string]string
	}{
		{
			name:          "standalone technical report",
			companionName: "shntool_len.txt",
			companion: "length expanded size cdr WAVE problems fmt ratio filename\r\n" +
				"0:04.40 2604 B cxx -- ---xx flac 0.5111 demo1970-01-20s2t01.flac\r\n" +
				"5:05.45 2673 B 0.5111 (8 files)\r\n",
			showNotes:  show,
			extraAudio: true,
			wantReason: "set 2 track count mismatch: 4 listed titles, 5 audio files",
			wantTitles: map[string]string{"demo1970-01-20s1t01.flac": "First", "demo1970-01-20s1t02.flac": "Second", "demo1970-01-20s3t01.flac": "Seventh"},
		},
		{
			name:          "transfer liner notes before track source",
			companionName: "aaa-transfer.txt",
			companion:     "Transfer: DAT > FLAC\nLiner notes from the original taper.\n",
			showNotes:     show,
			wantTitles:    completeTitles,
		},
		{
			name:          "track-free prose after track source",
			companionName: "z-liner.txt",
			companion:     "Liner notes from the original taper.\n",
			showNotes:     show,
			wantTitles:    completeTitles,
		},
		{
			name:          "identical track lists with different formatting",
			companionName: "aaa-transcript.txt",
			companion:     strings.ReplaceAll(show, ". ", "   "),
			showNotes:     show,
			wantTitles:    completeTitles,
		},
		{
			name:          "overlap with conflicting title",
			companionName: "aaa-alternate.txt",
			companion:     strings.Replace(show, "05. Fifth", "05. Alternate fifth", 1),
			showNotes:     show,
			wantReason:    "competing track listings in show notes",
		},
		{
			name:       "broken note sequence with explicit local filenames",
			showNotes:  strings.Replace(show, "04. Fourth\n", "", 1),
			wantReason: "set-local filenames require a complete continuous show-note sequence",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := fixture(t, "show", 0, notes("Example Band", 0)+tc.showNotes)
			if tc.companion != "" {
				if err := os.WriteFile(filepath.Join(dir, tc.companionName), []byte(tc.companion), 0644); err != nil {
					t.Fatal(err)
				}
			}
			files := []string{"demo1970-01-20s1t01.flac", "demo1970-01-20s1t02.flac", "demo1970-01-20s2t01.flac", "demo1970-01-20s2t02.flac", "demo1970-01-20s2t03.flac", "demo1970-01-20s2t04.flac", "demo1970-01-20s3t01.flac"}
			if tc.extraAudio {
				files = append(files, "demo1970-01-20s2t05.flac")
			}
			for _, name := range files {
				if err := os.WriteFile(filepath.Join(dir, name), []byte("fixture audio"), 0644); err != nil {
					t.Fatal(err)
				}
			}
			r := only(t, dir)
			if tc.companion != "" && (len(r.Notes) != 2 || !slices.Contains(r.Notes, filepath.Join(dir, tc.companionName))) {
				t.Errorf("companion notes missing from recording evidence: %v", r.Notes)
			}
			wantStatus := "ready"
			if tc.wantReason != "" {
				wantStatus = "needs-review"
				if !hasReason(r, tc.wantReason) {
					t.Errorf("missing review reason %q: %v", tc.wantReason, r.ReviewReasons)
				}
			}
			if r.Status != wantStatus || len(r.Tracks) != len(files) {
				t.Errorf("got status %q and %d tracks, want %q and %d: %v", r.Status, len(r.Tracks), wantStatus, len(files), r.ReviewReasons)
			}
			for _, track := range r.Tracks {
				base := filepath.Base(track.Path)
				if want := tc.wantTitles[base]; track.Title != want {
					t.Errorf("%s mapped to %q, want %q", base, track.Title, want)
				}
			}
		})
	}
}

func TestDisjointCompanionTrackLists(t *testing.T) {
	dir := fixture(t, "show", 0, notes("Example Band", 0)+"Disc 1\n01. First disc opener\n")
	for name, content := range map[string]string{
		"disc2.txt":  "Disc 2\n01. Second disc opener\n",
		"d1t01.flac": "fixture audio",
		"d2t01.flac": "fixture audio",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	r := only(t, dir)
	if r.Status != "ready" || len(r.Tracks) != 2 {
		t.Fatalf("disjoint track lists should reconcile: %q with %d tracks: %v", r.Status, len(r.Tracks), r.ReviewReasons)
	}
	for i, want := range []string{"First disc opener", "Second disc opener"} {
		if track := r.Tracks[i]; track.Disc != i+1 || track.Number != 1 || track.Title != want {
			t.Errorf("disc %d track 1 mapped incorrectly: %+v", i+1, track)
		}
	}
}

func TestTrackBearingCompanionSuppliesFallbackArtist(t *testing.T) {
	dir := fixture(t, "show", 1, "Example Band\nDate: 1970-01-20\nVenue: Test Hall\n01. First song\n")
	if err := os.WriteFile(filepath.Join(dir, "aaa-transfer.txt"), []byte("Tape transfer notes\nSource: DAT > FLAC\n"), 0644); err != nil {
		t.Fatal(err)
	}
	r := only(t, dir)
	if r.Artist != "Example Band" || r.Status != "needs-review" || !hasReason(r, "artist inferred from first line") {
		t.Errorf("expected track-bearing fallback artist with review, got artist %q and status %q: %v", r.Artist, r.Status, r.ReviewReasons)
	}
	if len(r.Tracks) != 1 || r.Tracks[0].Title != "First song" {
		t.Errorf("expected the listed title, got %+v", r.Tracks)
	}
}

func TestContinuousSetNumberingRejectsConflictingEvidence(t *testing.T) {
	const show = "Set I\n01. First\n02. Second\nSet II\n03. Third\n04. Fourth\n05. Fifth\n06. Sixth\nSet III\n07. Seventh\n"
	for _, tc := range []struct {
		name, showNotes, wantReason string
		files                       []string
		wantTitles                  map[string]string
	}{
		{"stray set", show, "audio files fall outside the flat set numbering",
			[]string{"set 101.flac", "set 102.flac", "set 201.flac", "set 202.flac", "set 203.flac", "set 204.flac", "set 301.flac", "set 401.flac"}, nil},
		{"gapped notes", strings.Replace(show, "04. Fourth\n", "", 1), "set-local filenames require a complete continuous show-note sequence",
			[]string{"set 101.flac", "set 102.flac", "set 201.flac", "set 202.flac", "set 203.flac", "set 204.flac", "set 301.flac"}, nil},
		{"duplicate notes", strings.Replace(show, "04. Fourth", "03. Fourth", 1), "set-local filenames require a complete continuous show-note sequence",
			[]string{"set 101.flac", "set 102.flac", "set 201.flac", "set 202.flac", "set 203.flac", "set 204.flac", "set 301.flac"}, nil},
		{"mixed file numbering", show, "conflicting continuous and set-local filename numbering",
			[]string{"set 101.flac", "set 102.flac", "s2t03.flac", "s2t04.flac", "s2t05.flac", "s2t06.flac", "set 301.flac"},
			map[string]string{"set 101.flac": "First", "set 102.flac": "Second"}},
		{"explicit global file numbering", show, "",
			[]string{"s1t01.flac", "s1t02.flac", "s2t03.flac", "s2t04.flac", "s2t05.flac", "s2t06.flac", "s3t07.flac"},
			map[string]string{"s1t01.flac": "First", "s1t02.flac": "Second", "s2t03.flac": "Third", "s2t04.flac": "Fourth", "s2t05.flac": "Fifth", "s2t06.flac": "Sixth", "s3t07.flac": "Seventh"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := fixture(t, "show", 0, notes("Example Band", 0)+tc.showNotes)
			for _, base := range tc.files {
				if err := os.WriteFile(filepath.Join(dir, base), []byte("fixture audio"), 0644); err != nil {
					t.Fatal(err)
				}
			}
			r := only(t, dir)
			wantStatus := "ready"
			if tc.wantReason != "" {
				wantStatus = "needs-review"
				if !hasReason(r, tc.wantReason) {
					t.Errorf("missing review reason %q: %v", tc.wantReason, r.ReviewReasons)
				}
			}
			if r.Status != wantStatus || len(r.Tracks) != len(tc.files) {
				t.Errorf("got status %q and %d tracks, want %q and %d: %v", r.Status, len(r.Tracks), wantStatus, len(tc.files), r.ReviewReasons)
			}
			for _, track := range r.Tracks {
				base := filepath.Base(track.Path)
				if want := tc.wantTitles[base]; track.Title != want {
					t.Errorf("%s mapped to %q, want %q", base, track.Title, want)
				}
			}
		})
	}
}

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

func TestClassifySetFilenameFingerprintRow(t *testing.T) {
	line := classifyNoteLine("set 101.flac:0123456789abcdef0123456789abcdef", 123)
	if line.kind != noteTechnicalRow || line.line != 123 {
		t.Fatalf("classifyNoteLine = %+v, want technical row on line 123", line)
	}
	if got := classifyNoteLine("Set I", 1); got.kind != noteSection || !got.isSet || got.disc != 1 {
		t.Errorf("real set heading = %+v, want Set I section", got)
	}
	if got := classifyNoteLine("set 101 recording notes", 1); got.kind != noteAmbiguousSection {
		t.Errorf("malformed set heading = %+v, want ambiguous section", got)
	}
}
