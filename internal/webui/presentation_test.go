package webui

import (
	"context"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestIssueSummaryGroupsOverlappingTrackDiagnostics(t *testing.T) {
	r := Recording{Reasons: []string{"artist is missing", "unmatched file without explicit track number: t01.flac", "unmatched audio file: t01.flac", "unmatched audio file: t02.flac"}}
	got := issueSummary(r)
	if len(got) != 2 || got[1] != "2 audio files need a track title or number confirmed." {
		t.Fatalf("summary: %v", got)
	}
	got = issueSummary(Recording{Reasons: []string{"possible other performer in track 1:13: two songs from Nate Wood's opening set"}})
	if len(got) != 1 || !strings.Contains(got[0], "Track 13 (disc 1)") {
		t.Fatalf("missing affected track: %v", got)
	}
}

func TestIssueSummaryExplainsSuggestedAndMissingNumericDates(t *testing.T) {
	reasons := []string{"ambiguous numeric concert date: 10/09/1969", "conflicting filename evidence for concert date"}
	for _, tc := range []struct {
		name, date, ambiguity, conflict string
	}{
		{"suggested", "1969-10-09", "proposed concert date uses month/day order", "Check the proposed concert date"},
		{"missing", "", "could use month/day or day/month order", "then enter the concert date"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := issueSummary(Recording{Metadata: map[string]string{"DATE": tc.date}, Reasons: reasons})
			joined := strings.Join(got, " ")
			if len(got) != 2 || !strings.Contains(joined, tc.ambiguity) || !strings.Contains(joined, tc.conflict) {
				t.Fatalf("date guidance = %v", got)
			}
		})
	}
}

func TestReviewFormShowsSuggestedDateAndWarning(t *testing.T) {
	b := &fakeBackend{recording: &Recording{
		ID: "one", Path: "show", Fingerprint: "fp", Status: "needs-review",
		Metadata: map[string]string{"ARTIST": "Grateful Dead", "DATE": "1969-10-09", "ALBUM": "1969-10-09 - Reed College, Portland, OR"},
		Reasons:  []string{"ambiguous numeric concert date: 10/09/1969"},
		Tracks:   []Track{{File: "t01.flac", Disc: 1, Track: 1, Title: "Song"}},
	}}
	h, err := New(Config{}, b)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "http://localhost/recording?id=one", nil))
	body := w.Body.String()
	for _, want := range []string{`id="date" name="date" type="text" maxlength="10" aria-describedby="date-hint" value="1969-10-09"`, `id="album" name="album" value="1969-10-09 - Reed College, Portland, OR"`, "The proposed concert date uses month/day order. Check the notes and correct the date if needed."} {
		if !strings.Contains(body, want) {
			t.Fatalf("rendered suggestion missing %q", want)
		}
	}
}

type displayBackend struct{ fakeBackend }

func (*displayBackend) List(context.Context) ([]Recording, error) {
	return []Recording{{ID: "one", Path: "/private/music/recording", Status: "needs-review", Tracks: []Track{{File: "/private/music/recording/t01.flac"}}, Reasons: []string{"unmatched audio file: t01.flac"}}}, nil
}
func (*displayBackend) Get(context.Context, string) (Recording, error) {
	return Recording{ID: "one", Path: "/private/music/recording", Fingerprint: "fp", Tracks: []Track{{File: "/private/music/recording/t01.flac", Disc: 1, Track: 1}}}, nil
}
func TestLibraryShowsActionsAndShortNames(t *testing.T) {
	h, err := New(Config{}, &displayBackend{})
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "http://localhost/", nil))
	s := w.Body.String()
	for _, want := range []string{"Review recording", ">recording</a>", "Your music is unchanged.", "1 audio file needs"} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %s", want)
		}
	}
	if strings.Contains(s, "/private/") {
		t.Fatal("library exposes full paths")
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "http://localhost/recording?id=one", nil))
	s = w.Body.String()
	if !strings.Contains(s, `name="track_file" value="/private/music/recording/t01.flac"`) || !strings.Contains(s, `class="filename">t01.flac`) {
		t.Fatal("short file display must preserve exact form path")
	}
	if !strings.Contains(s, "<details><summary>Source details") || strings.Contains(s, "<details open") {
		t.Fatal("technical details should start collapsed")
	}
}
func TestHistoryIsItsOwnView(t *testing.T) {
	h, _ := New(Config{}, &fakeBackend{})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "http://localhost/history", nil))
	s := w.Body.String()
	if !strings.Contains(s, "<h1>History &amp; undo</h1>") || strings.Contains(s, "No recordings") || strings.Contains(s, "recording-card") {
		t.Fatal("history mixed with recordings")
	}
}
func TestTrackArtistReviewField(t *testing.T) {
	b := &fakeBackend{}
	h, _ := New(Config{}, b)
	v := url.Values{"csrf": {csrfFrom(t, h)}, "id": {"one"}, "fingerprint": {"fp"}, "approve": {"yes"}, "date": {"1970"}, "track_file": {"a.flac"}, "track_title": {"Opening"}, "track_disc": {"1"}, "track_number": {"1"}, "track_artist": {"Guest"}}
	w := post(h, "/review", v, "http://localhost")
	if w.Code != 303 || b.review.Tracks[0].Artist != "Guest" {
		t.Fatalf("artist not saved: %d %+v", w.Code, b.review)
	}
	v["track_artist"] = []string{"One", "Two"}
	if post(h, "/review", v, "http://localhost").Code != 400 {
		t.Fatal("mismatched artist array accepted")
	}
}

func TestChecksumRenameAndConcertDateDiagnostics(t *testing.T) {
	reasons := []string{
		"cannot rename files while checksum manifest seldomscene1990-02-11.ffp is present; approve a review to update verified FLAC fingerprints",
		"invalid concert date: 2/31/1990", "conflicting concert dates or multi-date compilation", "concert date is missing or ambiguous",
	}
	for i, reason := range reasons {
		want := "Confirm the concert date against the notes."
		if i == 0 {
			want = "Preview the checksum changes before approving file renames."
		}
		got := issueSummary(Recording{Reasons: []string{reason}})
		if len(got) != 1 || got[0] != want {
			t.Errorf("summary for %q = %v, want %q", reason, got, want)
		}
	}
}

func TestRecordingNotesControlsAndDateSearchLocation(t *testing.T) {
	for _, playbackOnly := range []bool{false, true} {
		b := &fakeBackend{recording: &Recording{ID: "one", Path: "show", PlaybackOnly: playbackOnly,
			Notes: []Note{{Path: "a.txt", Text: "first"}, {Path: "b.txt", Text: "\nsecond <note>"}}}}
		h, err := New(Config{}, b)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "http://localhost/recording?id=one", nil))
		body := w.Body.String()
		for _, want := range []string{`aria-label="Copy notes from a.txt" aria-controls="original-note-0"`, `aria-label="Copy notes from b.txt" aria-controls="original-note-1"`, "<span>\nsecond &lt;note&gt;</span>"} {
			if !strings.Contains(body, want) {
				t.Errorf("playback=%v: missing %q", playbackOnly, want)
			}
		}
		if strings.Count(body, "https://www.google.com/search") != 1 {
			t.Errorf("playback=%v: expected one date search", playbackOnly)
		}
		if !playbackOnly && !strings.Contains(body, `Album information</h2><a class="date-search"`) {
			t.Error("date search missing beside Album information")
		}
	}
}

func TestRecordingOffersCompanionPreviewForMissingFFP(t *testing.T) {
	for _, enabled := range []bool{true, false} {
		b := &fakeBackend{recording: &Recording{ID: "one", Path: "show", AutoFFP: enabled}}
		h, err := New(Config{}, b)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "http://localhost/recording?id=one", nil))
		if got := strings.Contains(w.Body.String(), `id="checksum-preview"`); got != enabled {
			t.Errorf("companion preview present = %v, automatic .ffp = %v", got, enabled)
		}
		if got := strings.Contains(w.Body.String(), `data-auto-ffp="true"`); got != enabled {
			t.Errorf("companion preview approval gate = %v, automatic .ffp = %v", got, enabled)
		}
	}
}

func TestPairedRecordingReviewNavigation(t *testing.T) {
	for _, tc := range []struct{ folder, title string }{
		{"Artist/Show-16bit", "Artist/Show-16bit · Shared album · Track Tagger"},
		{`Artist\Show-24bit`, "Artist/Show-24bit · Shared album · Track Tagger"},
		{`C:\private\Show-24bit`, "Shared album · Track Tagger"},
	} {
		t.Run(tc.folder, func(t *testing.T) {
			b := &fakeBackend{recording: &Recording{
				ID: "show", RelativePath: tc.folder, Fingerprint: "source",
				Metadata: map[string]string{"ALBUM": "Shared album"},
			}}
			h, err := New(Config{}, b)
			if err != nil {
				t.Fatal(err)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest("GET", "http://localhost/recording?id=show", nil))
			body := w.Body.String()
			for _, want := range []string{
				"<title>" + tc.title + "</title>",
				`href="/" target="_blank" rel="noopener">Open another recording (new tab)</a>`,
			} {
				if !strings.Contains(body, want) {
					t.Errorf("review missing %q", want)
				}
			}
			folder, hasFolder := strings.CutSuffix(tc.title, " · Shared album · Track Tagger")
			if hasFolder {
				if !strings.Contains(body, `class="recording-folder">`+folder+"</p>") {
					t.Errorf("review missing visible folder %q", folder)
				}
			} else if strings.Contains(body, tc.folder) || strings.Contains(body, `class="recording-folder"`) {
				t.Error("review exposed an absolute display path")
			}
		})
	}
}
