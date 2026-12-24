package app

import (
	"context"
	"crypto/md5"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"track-tagger/internal/media"
	"track-tagger/internal/webui"
)

// webSession follows rendered HTML and posts the same form fields as a browser.
// Its backend is the real catalog, SQLite store, and FLAC writer.
type webSession struct {
	t      *testing.T
	e      *Engine
	server *httptest.Server
	client *http.Client
}

func awaitWebLibrary(t *testing.T, e *Engine) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		status, err := (WebBackend{E: e}).Status(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if status.Phase == "ready" {
			return
		}
		if status.Phase == "error" {
			t.Fatalf("library validation failed: %s", status.Error)
		}
		if time.Now().After(deadline) {
			t.Fatalf("library did not become ready: %+v", status)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func realWeb(t *testing.T, e *Engine, writable bool) *webSession {
	t.Helper()
	awaitWebLibrary(t, e)
	h, err := webui.New(webui.Config{Writable: writable}, WebBackend{E: e})
	if err != nil {
		t.Fatal(err)
	}
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	c := s.Client()
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &webSession{t: t, e: e, server: s, client: c}
}

func (s *webSession) request(method, path string, v url.Values, want int) string {
	s.t.Helper()
	if method == http.MethodGet && (path == "/" || strings.HasPrefix(path, "/recording")) {
		awaitWebLibrary(s.t, s.e)
	}
	var body io.Reader
	if v != nil {
		body = strings.NewReader(v.Encode())
	}
	r, err := http.NewRequest(method, s.server.URL+path, body)
	if err != nil {
		s.t.Fatal(err)
	}
	if v != nil {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Origin", s.server.URL)
	}
	resp, err := s.client.Do(r)
	if err != nil {
		s.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		s.t.Fatal(err)
	}
	if resp.StatusCode != want {
		s.t.Fatalf("%s %s: got %d, want %d\n%s", method, path, resp.StatusCode, want, b)
	}
	return string(b)
}

func (s *webSession) recordingPage() (string, string) {
	s.t.Helper()
	list := s.request(http.MethodGet, "/", nil, http.StatusOK)
	m := regexp.MustCompile(`href="(/recording\?id=[^"]+)"`).FindStringSubmatch(list)
	if len(m) != 2 {
		s.t.Fatalf("recording link absent: %s", list)
	}
	path := html.UnescapeString(m[1])
	return path, s.request(http.MethodGet, path, nil, http.StatusOK)
}

func renderedForm(t *testing.T, page, action string) url.Values {
	t.Helper()
	formAction := action
	if action == "/apply" {
		formAction = "/review"
	}
	m := regexp.MustCompile(`(?s)<form action="` + regexp.QuoteMeta(formAction) + `"[^>]*>(.*?)</form>`).FindStringSubmatch(page)
	if len(m) != 2 {
		t.Fatalf("form %s absent: %s", action, page)
	}
	v := url.Values{}
	for _, tag := range regexp.MustCompile(`<input\b[^>]*>`).FindAllString(m[1], -1) {
		attrs := map[string]string{}
		for _, a := range regexp.MustCompile(`([a-z_-]+)="([^"]*)"`).FindAllStringSubmatch(tag, -1) {
			attrs[a[1]] = html.UnescapeString(a[2])
		}
		if attrs["type"] == "checkbox" {
			switch attrs["name"] {
			case "date_unknown", "show_disc_numbers", "omit_disc_tags":
				if strings.Contains(tag, "checked") {
					v.Set(attrs["name"], "yes")
				}
			}
			continue
		}
		if name := attrs["name"]; name != "" {
			v.Add(name, attrs["value"])
		}
	}
	v.Set("artwork", "")
	if action == "/review" {
		v.Set("approve", "yes")
	}
	return v
}

func TestHTTPPreviewSavesReviewWithoutMediaChanges(t *testing.T) {
	e, audio := engineFixture(t, DryRun)
	before := checkedHash(t, audio)
	notes := filepath.Join(e.Source, "notes.txt")
	notesBefore := checkedHash(t, notes)
	s := realWeb(t, e, false)
	path, page := s.recordingPage()
	if !strings.Contains(page, "Artist: Band") || !strings.Contains(page, "01. First Song") {
		t.Fatal("original source notes not visible")
	}
	v := renderedForm(t, page, "/review")
	if v.Get("fingerprint") == "" || v.Get("csrf") == "" {
		t.Fatal("missing review binding")
	}
	v.Set("track_title", "Corrected title [annotation]")
	s.request(http.MethodPost, "/review", v, http.StatusSeeOther)
	saved := s.request(http.MethodGet, path, nil, http.StatusOK)
	if !strings.Contains(saved, `value="Corrected title [annotation]"`) {
		t.Fatal("saved review not reflected in UI")
	}
	s.request(http.MethodPost, "/apply", url.Values{"csrf": {v.Get("csrf")}, "id": {v.Get("id")}}, http.StatusForbidden)
	if checkedHash(t, audio) != before || checkedHash(t, notes) != notesBefore {
		t.Fatal("preview changed source files")
	}
	if _, err := os.Stat(e.Destination); !os.IsNotExist(err) {
		t.Fatalf("preview created output: %v", err)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := New(e.Options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	if err = reopened.OpenStorage(); err != nil {
		t.Fatal(err)
	}
	p, err := reopened.Scan()
	if err != nil || len(p.Recordings) != 1 || !p.Recordings[0].Reviewed || p.Recordings[0].Tracks[0].Title != "Corrected title [annotation]" {
		t.Fatalf("review did not persist across restart: %+v %v", p, err)
	}
}

func TestHTTPStaleReviewRejected(t *testing.T) {
	e, audio := engineFixture(t, DryRun)
	before := checkedHash(t, audio)
	s := realWeb(t, e, false)
	_, page := s.recordingPage()
	v := renderedForm(t, page, "/review")
	notes := filepath.Join(e.Source, "notes.txt")
	f, err := os.OpenFile(notes, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString("\nTransfer annotation arrived after page load.\n")
	_ = f.Close()
	if err != nil {
		t.Fatal(err)
	}
	body := s.request(http.MethodPost, "/review", v, http.StatusConflict)
	if !strings.Contains(body, "inputs changed") {
		t.Fatalf("unexpected stale review error: %s", body)
	}
	if checkedHash(t, audio) != before {
		t.Fatal("stale review modified audio")
	}
	p, err := e.Scan()
	if err != nil || len(p.Recordings) != 1 || p.Recordings[0].Reviewed {
		t.Fatalf("stale review was stored: %+v %v", p, err)
	}
}

func TestHTTPReviewApplyHistoryAndUndo(t *testing.T) {
	e, audio := engineFixture(t, Write)
	before, err := media.Inspect(audio)
	if err != nil {
		t.Fatal(err)
	}
	s := realWeb(t, e, true)
	path, page := s.recordingPage()
	v := renderedForm(t, page, "/review")
	v.Set("artist", "Reviewed Band")
	v.Set("album", "1970-01-20 - Reviewed Hall, London")
	v.Set("track_title", "Reviewed song [encore]")
	v.Set("track_artist", "Guest Artist")
	s.request(http.MethodPost, "/review", v, http.StatusSeeOther)
	saved := s.request(http.MethodGet, path, nil, http.StatusOK)
	s.request(http.MethodPost, "/apply", renderedForm(t, saved, "/apply"), http.StatusSeeOther)
	after, err := media.Inspect(audio)
	if err != nil {
		t.Fatal(err)
	}
	if after.Tags["ARTIST"] != "Guest Artist" || after.Tags["ALBUMARTIST"] != "Reviewed Band" || after.Tags["TITLE"] != "Reviewed song [encore]" || after.AudioHash != before.AudioHash {
		t.Fatalf("applied wrong metadata or altered audio: %+v", after)
	}
	history := s.request(http.MethodGet, "/history", nil, http.StatusOK)
	if !strings.Contains(strings.ToLower(history), "completed") {
		t.Fatal("completed job absent from history")
	}
	undo := renderedForm(t, history, "/undo")
	if undo.Get("id") == "" {
		t.Fatal("undo job ID missing")
	}
	s.request(http.MethodPost, "/undo", undo, http.StatusSeeOther)
	if checkedHash(t, audio) != before.FileHash {
		t.Fatal("HTTP undo did not restore original bytes")
	}
	history = s.request(http.MethodGet, "/history", nil, http.StatusOK)
	if !strings.Contains(history, "undone") {
		t.Fatal("undo not recorded in history")
	}
}

func TestHTTPPreviewOmitDiscTagsAfterRemapping(t *testing.T) {
	e, _ := engineFixture(t, DryRun)
	s := realWeb(t, e, false)
	path, page := s.recordingPage()
	v := renderedForm(t, page, "/review")
	v.Set("track_disc", "2")
	s.request(http.MethodPost, "/review", v, http.StatusSeeOther)
	saved := s.request(http.MethodGet, path, nil, http.StatusOK)
	if !strings.Contains(saved, "omit_disc_tags") {
		t.Fatal("the original single-disc recording should still offer omission")
	}
	v = renderedForm(t, saved, "/review")
	v.Set("track_disc", "1")
	v.Set("omit_disc_tags", "yes")
	v.Set("rename_files", "yes")
	s.request(http.MethodPost, "/preview-filenames", v, http.StatusOK)
	s.request(http.MethodPost, "/review", v, http.StatusSeeOther)
}

func TestHTTPReviewOmitDiscTags(t *testing.T) {
	e, audio := engineFixture(t, DryRun)
	alreadyTagged(t, audio, map[string]string{"DISCNUMBER": "2", "DISCTOTAL": "3"}, "")
	before := checkedHash(t, audio)
	s := realWeb(t, e, false)
	path, page := s.recordingPage()
	v := renderedForm(t, page, "/review")
	if !strings.Contains(page, "Omit disc tags for this recording") || v.Has("omit_disc_tags") {
		t.Fatal("expected an unchecked single-disc option")
	}
	v.Set("omit_disc_tags", "yes")
	v.Del("approve")
	s.request(http.MethodPost, "/review", v, http.StatusConflict)
	v.Set("approve", "yes")
	v.Set("show_disc_numbers", "yes")
	s.request(http.MethodPost, "/review", v, http.StatusConflict)
	v.Del("show_disc_numbers")
	v.Set("track_disc", "2")
	s.request(http.MethodPost, "/review", v, http.StatusConflict)
	s.request(http.MethodPost, "/preview-filenames", v, http.StatusConflict)
	v.Set("track_disc", "1")
	s.request(http.MethodPost, "/review", v, http.StatusSeeOther)
	saved := s.request(http.MethodGet, path, nil, http.StatusOK)
	if renderedForm(t, saved, "/review").Get("omit_disc_tags") != "yes" || checkedHash(t, audio) != before {
		t.Fatal("preview lost the approved choice or changed the source")
	}
	item := fixturePlan(t, e).Recordings[0]
	opts := e.Options
	opts.Mode = Write
	writer, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = writer.Close() })
	review := webui.Review{
		Fingerprint: item.Fingerprint, FilenameFormat: item.FilenameFormat,
		Metadata: map[string]string{"ARTIST": item.Artist, "ALBUM": item.Album, "DATE": item.Date},
		Tracks:   []webui.Track{{File: audio, Disc: 1, Track: 1, Title: item.Tracks[0].Title}},
	}
	backend := WebBackend{E: writer}
	if err := backend.ApplyReview(context.Background(), item.ID, review); err == nil || !strings.Contains(err.Error(), "differ from the saved review") {
		t.Fatalf("stale numeric form should not apply: %v", err)
	}
	review.OmitDiscTags = true
	if err := backend.ApplyReview(context.Background(), item.ID, review); err != nil {
		t.Fatal(err)
	}
	after, err := media.Inspect(audio)
	if err != nil {
		t.Fatal(err)
	}
	for _, tag := range []string{"DISCNUMBER", "DISCTOTAL"} {
		if _, present := after.Tags[tag]; present {
			t.Fatalf("retained %s after applying the saved review", tag)
		}
	}
}

func TestHTTPShowDiscNumberReviewAndUndo(t *testing.T) {
	e, original := engineFixture(t, Write)
	if err := os.Remove(original); err != nil {
		t.Fatal(err)
	}
	files := []struct{ name, numeric, label string }{
		{"Earlyt01.flac", "1", "early show"},
		{"lates101.flac", "2", "late show set 1"},
		{"lates201.flac", "3", "late show set 2"},
	}
	for i, file := range files {
		path := filepath.Join(e.Source, file.name)
		renameFixtureAudio(t, path, byte(i+1))
		alreadyTagged(t, path, map[string]string{"CUSTOM": "keep this", "TOTALDISCS": "7"}, "")
	}
	const notes = "Artist: Band\nDate: 1970-01-20\nVenue: Hall\nCity: London\n" +
		"Early Show\n01. Opening\nLate Show\nSet 1\n01. Interlude\nSet 2\n01. Finale\n"
	if err := os.WriteFile(filepath.Join(e.Source, "notes.txt"), []byte(notes), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Apply(fixturePlan(t, e)); err != nil {
		t.Fatal(err)
	}
	readTracks := func() []media.Info {
		t.Helper()
		var tracks []media.Info
		for _, file := range files {
			track, err := media.Inspect(filepath.Join(e.Source, file.name))
			if err != nil {
				t.Fatal(err)
			}
			tracks = append(tracks, track)
		}
		return tracks
	}
	checkTags := func(tracks, original []media.Info, labeled bool) {
		t.Helper()
		for i, track := range tracks {
			disc := files[i].numeric
			if labeled {
				disc = files[i].label
			}
			total, hasTotal := track.Tags["DISCTOTAL"]
			if track.Tags["DISCNUMBER"] != disc || track.Tags["TRACKNUMBER"] != "1" ||
				(labeled && hasTotal) || (!labeled && total != "3") || track.AudioHash != original[i].AudioHash ||
				track.Tags["CUSTOM"] != "keep this" || track.Tags["TOTALDISCS"] != "7" {
				t.Fatalf("unexpected tags or audio in %s: %+v", files[i].name, track.Tags)
			}
		}
	}
	numeric := readTracks()
	checkTags(numeric, numeric, false)
	s := realWeb(t, e, true)
	path, page := s.recordingPage()
	v := renderedForm(t, page, "/review")
	if strings.Contains(page, "omit_disc_tags") {
		t.Fatal("combined shows must not offer omission")
	}
	v.Set("omit_disc_tags", "yes")
	s.request(http.MethodPost, "/review", v, http.StatusConflict)
	v.Del("omit_disc_tags")
	if !strings.Contains(page, "Use show or set labels for disc numbers and clear disc totals") || v.Has("show_disc_numbers") {
		t.Fatal("show labels should be an unchecked choice on the completed numeric recording")
	}
	// Save the old form without the option, as reviews written before show labels do.
	s.request(http.MethodPost, "/review", v, http.StatusSeeOther)
	savedNumeric := s.request(http.MethodGet, path, nil, http.StatusOK)
	v = renderedForm(t, savedNumeric, "/review")
	v.Set("show_disc_numbers", "yes")
	v["track_number"][0] = "2"
	message := s.request(http.MethodPost, "/review", v, http.StatusConflict)
	if !strings.Contains(message, "needs a verified show or set mapping") {
		t.Fatalf("manual remap rejection = %s", message)
	}
	v["track_number"][0] = "1"
	s.request(http.MethodPost, "/review", v, http.StatusSeeOther)
	savedLabels := s.request(http.MethodGet, path, nil, http.StatusOK)
	if !strings.Contains(savedLabels, `class="count show-disc-label" ><code>late show set 2</code>`) {
		t.Fatal("saved disc label preview not visible")
	}
	checkTags(readTracks(), numeric, false)
	s.request(http.MethodPost, "/apply", renderedForm(t, savedNumeric, "/apply"), http.StatusConflict)
	current := renderedForm(t, savedLabels, "/apply")
	if current.Get("show_disc_numbers") != "yes" {
		t.Fatal("saved review lost its disc label selection")
	}
	s.request(http.MethodPost, "/apply", current, http.StatusSeeOther)
	labeled := readTracks()
	checkTags(labeled, numeric, true)

	applied := s.request(http.MethodGet, path, nil, http.StatusOK)
	numericAgain := renderedForm(t, applied, "/review")
	if numericAgain.Get("show_disc_numbers") != "yes" {
		t.Fatal("completed recording lost its approved disc label selection")
	}
	numericAgain.Del("show_disc_numbers")
	s.request(http.MethodPost, "/apply", numericAgain, http.StatusSeeOther)
	checkTags(readTracks(), numeric, false)
	history := s.request(http.MethodGet, "/history", nil, http.StatusOK)
	s.request(http.MethodPost, "/undo", renderedForm(t, history, "/undo"), http.StatusSeeOther)
	for i, track := range readTracks() {
		if track.FileHash != labeled[i].FileHash {
			t.Fatalf("undo did not restore %s with its previously approved disc label", files[i].name)
		}
	}
}

func TestShowDiscNumberReviewSavedInPreviewReopensCompletedOutput(t *testing.T) {
	for _, mode := range []Mode{Write, Copy} {
		t.Run(string(mode), func(t *testing.T) {
			e, original := engineFixture(t, mode)
			names := []string{"Earlyt01.flac", "Latet01.flac"}
			if err := os.Rename(original, filepath.Join(e.Source, names[0])); err != nil {
				t.Fatal(err)
			}
			renameFixtureAudio(t, filepath.Join(e.Source, names[1]), 2)
			const notes = "Artist: Band\nDate: 1970-01-20\nVenue: Hall\nCity: London\n" +
				"Early Show\n01. Opening\nLate Show\n01. Finale\n"
			if err := os.WriteFile(filepath.Join(e.Source, "notes.txt"), []byte(notes), 0644); err != nil {
				t.Fatal(err)
			}
			if _, err := e.Apply(fixturePlan(t, e)); err != nil {
				t.Fatal(err)
			}
			completed, err := e.Scan()
			if err != nil || len(completed.Recordings) != 1 || completed.Recordings[0].Status != "completed" {
				t.Fatalf("initial numeric output was not completed: %+v, %v", completed, err)
			}
			output := e.Source
			if mode == Copy {
				output = e.Destination
			}
			sourceBefore := []string{checkedHash(t, filepath.Join(e.Source, names[0])), checkedHash(t, filepath.Join(e.Source, names[1]))}
			outputBefore := []string{checkedHash(t, filepath.Join(output, names[0])), checkedHash(t, filepath.Join(output, names[1]))}

			previewOptions := e.Options
			previewOptions.Mode, previewOptions.Destination = DryRun, ""
			preview, err := New(previewOptions)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = preview.Close() })
			draft := fixturePlan(t, preview).Recordings[0]
			draft.ShowDiscNumbers = true
			if err := preview.SaveReview(draft.ID, draft); err != nil {
				t.Fatal(err)
			}
			for i, name := range names {
				if checkedHash(t, filepath.Join(e.Source, name)) != sourceBefore[i] ||
					checkedHash(t, filepath.Join(output, name)) != outputBefore[i] {
					t.Fatalf("saving the preview review changed %s", name)
				}
			}
			updated := fixturePlan(t, e)
			if !updated.Recordings[0].Reviewed || !updated.Recordings[0].ShowDiscNumbers {
				t.Fatal("write mode did not load the new approved review from preview")
			}
			jobs, err := e.Apply(updated)
			if err != nil || len(jobs) != 1 {
				t.Fatalf("apply after saving in Preview: %v, %v", jobs, err)
			}
			for i, label := range []string{"early show", "late show"} {
				name := names[i]
				track, err := media.Inspect(filepath.Join(output, name))
				if err != nil || track.Tags["DISCNUMBER"] != label {
					t.Fatalf("approved output %s has tags %+v, error %v", name, track.Tags, err)
				}
				if _, hasTotal := track.Tags["DISCTOTAL"]; hasTotal {
					t.Fatalf("approved output %s retained DISCTOTAL", name)
				}
				if mode == Copy && checkedHash(t, filepath.Join(e.Source, name)) != sourceBefore[i] {
					t.Fatalf("copy changed source %s", name)
				}
			}
			if _, err := e.Undo(jobs[0], true); err != nil {
				t.Fatal(err)
			}
			for i, name := range names {
				if checkedHash(t, filepath.Join(output, name)) != outputBefore[i] {
					t.Fatalf("undo did not restore the previous output for %s", name)
				}
			}
		})
	}
}

func TestHTTPSingleShowSetDiscLabelsSurviveRename(t *testing.T) {
	e, original := engineFixture(t, Write)
	e.KeepFilenames = false
	if err := os.Remove(original); err != nil {
		t.Fatal(err)
	}
	for i, name := range []string{"set 101.flac", "s2t01.flac"} {
		path := filepath.Join(e.Source, name)
		renameFixtureAudio(t, path, byte(i+1))
		alreadyTagged(t, path, map[string]string{"CUSTOM": "keep", "DISCTOTAL": "2"}, "")
	}
	const notes = "Artist: Band\nDate: 1970-01-20\nVenue: Hall\nCity: London\n" +
		"Set 1\n01. Opening\nSet 2\n01. Finale\n"
	if err := os.WriteFile(filepath.Join(e.Source, "notes.txt"), []byte(notes), 0644); err != nil {
		t.Fatal(err)
	}
	s := realWeb(t, e, true)
	path, page := s.recordingPage()
	v := renderedForm(t, page, "/review")
	if v.Has("show_disc_numbers") || !strings.Contains(page, "Use show or set labels for disc numbers and clear disc totals") {
		t.Fatal("one show with verified sets should offer an unchecked label option")
	}
	v.Set("show_disc_numbers", "yes")
	v.Set("rename_files", "yes")
	s.request(http.MethodPost, "/apply", v, http.StatusSeeOther)

	for i, name := range []string{"d1t01 Opening.flac", "d2t01 Finale.flac"} {
		track, err := media.Inspect(filepath.Join(e.Source, name))
		if err != nil {
			t.Fatal(err)
		}
		if _, present := track.Tags["DISCTOTAL"]; present || track.Tags["DISCNUMBER"] != fmt.Sprintf("set %d", i+1) ||
			track.Tags["TRACKNUMBER"] != "1" || track.Tags["CUSTOM"] != "keep" {
			t.Fatalf("set %d audio has unexpected tags: %v", i+1, track.Tags)
		}
	}
	completed := s.request(http.MethodGet, path, nil, http.StatusOK)
	if renderedForm(t, completed, "/review").Get("show_disc_numbers") != "yes" ||
		!strings.Contains(completed, `class="count show-disc-label" ><code>set 2</code>`) {
		t.Fatal("completed recording did not rediscover its approved set labels")
	}
}

func TestHTTPDiscLabelDefaultAcrossEditions(t *testing.T) {
	e, original := engineFixture(t, Write)
	for _, path := range []string{original, filepath.Join(e.Source, "notes.txt")} {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	const notes = "Artist: Band\nDate: 1970-01-20\nVenue: Hall\nCity: London\n" +
		"Early Show\n01. Opening\nLate Show\n01. Finale\n"
	for _, edition := range []string{"16-bit", "24-bit"} {
		dir := filepath.Join(e.Source, edition)
		if err := os.Mkdir(dir, 0755); err != nil {
			t.Fatal(err)
		}
		for i, name := range []string{"Earlyt01.flac", "Latet01.flac"} {
			renameFixtureAudio(t, filepath.Join(dir, name), byte(i+1))
		}
		if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte(notes), 0644); err != nil {
			t.Fatal(err)
		}
	}
	p, err := e.Scan()
	if err != nil || len(p.Recordings) != 2 || p.Recordings[0].Status != "ready" || p.Recordings[1].Status != "ready" {
		t.Fatalf("initial plan = %+v, error %v", p, err)
	}
	s := realWeb(t, e, true)
	path16 := "/recording?id=" + p.Recordings[0].ID
	path24 := "/recording?id=" + p.Recordings[1].ID
	editable16 := s.request(http.MethodGet, path16, nil, http.StatusOK)
	editable24 := s.request(http.MethodGet, path24, nil, http.StatusOK)
	old24 := renderedForm(t, editable24, "/review")
	if old24.Has("show_disc_numbers") || old24.Get("show_disc_numbers_default") != "disc" {
		t.Fatalf("new review should initially use numeric tags: %v", old24)
	}
	s.request(http.MethodPost, "/review", renderedForm(t, editable16, "/review"), http.StatusSeeOther)
	before16 := checkedHash(t, filepath.Join(p.Recordings[0].Path, "Earlyt01.flac"))
	before24 := checkedHash(t, filepath.Join(p.Recordings[1].Path, "Earlyt01.flac"))
	settings := s.request(http.MethodGet, "/settings", nil, http.StatusOK)
	v := renderedForm(t, settings, "/settings/disc-labels")
	v.Set("disc_label_mode", "auto")
	s.request(http.MethodPost, "/settings/disc-labels", v, http.StatusSeeOther)
	persisted := s.request(http.MethodGet, "/settings", nil, http.StatusOK)
	if !strings.Contains(persisted, `name="disc_label_mode" value="auto" checked`) {
		t.Fatal("saved default missing from Settings")
	}
	reopened, err := New(e.Options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	if mode, err := (WebBackend{E: reopened}).DiscLabelMode(context.Background()); err != nil || mode != "auto" {
		t.Fatalf("persisted default = %q, error %v", mode, err)
	}
	if jobs, err := e.Apply(Plan{Version: p.Version, Source: p.Source, Recordings: p.Recordings[1:]}); err == nil ||
		!strings.Contains(err.Error(), defaultDiscLabelsReview) || len(jobs) != 0 {
		t.Fatalf("a pre-setting automatic plan wrote numeric tags: %v, %v", jobs, err)
	}
	stale := s.request(http.MethodPost, "/review", old24, http.StatusConflict)
	if !strings.Contains(stale, "disc label default changed") {
		t.Fatalf("stale-tab error = %q", stale)
	}
	fresh16 := renderedForm(t, s.request(http.MethodGet, path16, nil, http.StatusOK), "/review")
	if fresh16.Has("show_disc_numbers") || fresh16.Has("show_disc_numbers_default") {
		t.Fatal("the default changed the saved numeric review")
	}
	fresh24Page := s.request(http.MethodGet, path24, nil, http.StatusOK)
	fresh24 := renderedForm(t, fresh24Page, "/review")
	if fresh24.Get("show_disc_numbers") != "yes" || fresh24.Get("show_disc_numbers_default") != "auto" ||
		!strings.Contains(fresh24Page, `data-status="needs-review"`) || !strings.Contains(fresh24Page, defaultDiscLabelsReview) {
		t.Fatal("the eligible 24-bit draft should suggest labels and require approval")
	}
	if checkedHash(t, filepath.Join(p.Recordings[0].Path, "Earlyt01.flac")) != before16 ||
		checkedHash(t, filepath.Join(p.Recordings[1].Path, "Earlyt01.flac")) != before24 {
		t.Fatal("changing the preference changed media without an approved apply")
	}
	v.Set("disc_label_mode", "show")
	s.request(http.MethodPost, "/settings/disc-labels", v, http.StatusSeeOther)
	s.request(http.MethodPost, "/review", fresh24, http.StatusConflict)
	fresh24 = renderedForm(t, s.request(http.MethodGet, path24, nil, http.StatusOK), "/review")
	if fresh24.Get("show_disc_numbers") != "yes" || fresh24.Get("show_disc_numbers_default") != "show" {
		t.Fatal("refreshing the tab did not bind the draft to Early/Late Show")
	}
	fresh24.Del("approve")
	s.request(http.MethodPost, "/apply", fresh24, http.StatusConflict)
	fresh24.Set("approve", "yes")
	s.request(http.MethodPost, "/apply", fresh24, http.StatusSeeOther)
	for i, name := range []string{"Earlyt01.flac", "Latet01.flac"} {
		track, err := media.Inspect(filepath.Join(p.Recordings[1].Path, name))
		if err != nil {
			t.Fatal(err)
		}
		if _, present := track.Tags["DISCTOTAL"]; present || track.Tags["DISCNUMBER"] != []string{"early show", "late show"}[i] {
			t.Fatalf("approved labels missing from %s: %v", name, track.Tags)
		}
	}
	v.Set("disc_label_mode", "disc")
	s.request(http.MethodPost, "/settings/disc-labels", v, http.StatusSeeOther)
	saved24 := renderedForm(t, s.request(http.MethodGet, path24, nil, http.StatusOK), "/review")
	if saved24.Get("show_disc_numbers") != "yes" || saved24.Has("show_disc_numbers_default") {
		t.Fatal("clearing the default changed the approved labels")
	}
}

func TestHTTPDiscLabelDefaultCanBeDeclinedOnCompletedRecording(t *testing.T) {
	e, original := engineFixture(t, Write)
	early := filepath.Join(e.Source, "Earlyt01.flac")
	if err := os.Rename(original, early); err != nil {
		t.Fatal(err)
	}
	renameFixtureAudio(t, filepath.Join(e.Source, "Latet01.flac"), 2)
	const notes = "Artist: Band\nDate: 1970-01-20\nVenue: Hall\nCity: London\n" +
		"Early Show\n01. Opening\nLate Show\n01. Finale\n"
	if err := os.WriteFile(filepath.Join(e.Source, "notes.txt"), []byte(notes), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Apply(fixturePlan(t, e)); err != nil {
		t.Fatal(err)
	}
	before := checkedHash(t, early)
	s := realWeb(t, e, true)
	path, _ := s.recordingPage()
	if err := (WebBackend{E: e}).SaveDiscLabelMode(context.Background(), "auto"); err != nil {
		t.Fatal(err)
	}
	page := s.request(http.MethodGet, path, nil, http.StatusOK)
	v := renderedForm(t, page, "/review")
	if !strings.Contains(page, `data-status="completed"`) || v.Get("show_disc_numbers") != "yes" ||
		v.Get("show_disc_numbers_default") != "auto" {
		t.Fatal("the completed recording should offer the default as an unapproved draft")
	}
	v.Del("show_disc_numbers")
	s.request(http.MethodPost, "/review", v, http.StatusSeeOther)
	savedPage := s.request(http.MethodGet, path, nil, http.StatusOK)
	saved := renderedForm(t, savedPage, "/review")
	if !strings.Contains(savedPage, `data-status="completed"`) || saved.Has("show_disc_numbers") ||
		saved.Has("show_disc_numbers_default") || checkedHash(t, early) != before {
		t.Fatal("saving the numeric override should keep the completed tags")
	}
}

func TestHTTPUnknownDatePreservesExistingMetadata(t *testing.T) {
	e, audio := engineFixture(t, Write)
	stage := filepath.Join(t.TempDir(), "existing.flac")
	if _, err := media.Stage(audio, stage, map[string]string{"DATE": "1969-12-31"}, "", true); err != nil {
		t.Fatal(err)
	}
	if err := media.Replace(stage, audio); err != nil {
		t.Fatal(err)
	}
	before, err := media.Inspect(audio)
	if err != nil {
		t.Fatal(err)
	}
	s := realWeb(t, e, true)
	path, page := s.recordingPage()
	v := renderedForm(t, page, "/review")
	v.Set("date", "")
	s.request(http.MethodPost, "/review", v, http.StatusBadRequest)
	v.Set("date_unknown", "yes")
	s.request(http.MethodPost, "/review", v, http.StatusSeeOther)
	saved := s.request(http.MethodGet, path, nil, http.StatusOK)
	if !regexp.MustCompile(`<input[^>]*name="date_unknown"[^>]*checked`).MatchString(saved) {
		t.Fatal("unknown acknowledgment not rendered as checked")
	}
	p, err := e.Scan()
	if err != nil {
		t.Fatal(err)
	}
	if !p.Recordings[0].Reviewed || !p.Recordings[0].DateUnknown || p.Recordings[0].Date != "" {
		t.Fatal("HTTP review lost unknown state")
	}
	s.request(http.MethodPost, "/apply", renderedForm(t, saved, "/apply"), http.StatusSeeOther)
	after, err := media.Inspect(audio)
	if err != nil {
		t.Fatal(err)
	}
	if after.Tags["DATE"] != "1969-12-31" || after.AudioHash != before.AudioHash {
		t.Fatalf("unknown review altered date/audio: %+v", after)
	}
}

func TestHTTPCombinedReviewActions(t *testing.T) {
	for _, mode := range []Mode{Write, Copy} {
		t.Run(string(mode), func(t *testing.T) {
			e, audio := engineFixture(t, mode)
			before, err := media.Inspect(audio)
			if err != nil {
				t.Fatal(err)
			}
			s := realWeb(t, e, true)
			path, page := s.recordingPage()
			v := renderedForm(t, page, "/apply")
			// An unreviewed proposal cannot be applied, even if the form is otherwise valid.
			s.request(http.MethodPost, "/apply", v, http.StatusConflict)
			v.Set("approve", "yes")
			v.Set("track_title", "Combined correction")
			s.request(http.MethodPost, "/apply", v, http.StatusSeeOther)
			target, err := e.destination(audio)
			if err != nil {
				t.Fatal(err)
			}
			after, err := media.Inspect(target)
			if err != nil {
				t.Fatal(err)
			}
			if after.Tags["TITLE"] != "Combined correction" || after.AudioHash != before.AudioHash {
				t.Fatal("combined apply lost metadata or changed audio")
			}
			page = s.request(http.MethodGet, path, nil, http.StatusOK)
			v = renderedForm(t, page, "/apply")
			if !strings.Contains(page, `data-reviewed="true"`) {
				t.Fatal("saved review not exposed")
			}
			// Re-saving identical values must keep the completed status.
			v.Set("approve", "yes")
			s.request(http.MethodPost, "/review", v, http.StatusSeeOther)
			p, err := e.Scan()
			if err != nil {
				t.Fatal(err)
			}
			if p.Recordings[0].Status != "completed" {
				t.Fatalf("unchanged review cleared completion: %s", p.Recordings[0].Status)
			}
			v.Set("track_title", "Second correction")
			s.request(http.MethodPost, "/apply", v, http.StatusSeeOther)
			after, err = media.Inspect(target)
			if err != nil {
				t.Fatal(err)
			}
			if after.Tags["TITLE"] != "Second correction" || after.AudioHash != before.AudioHash {
				t.Fatal("completed update failed")
			}
		})
	}
}
func TestHTTPSavedApplyRejectsEditsAndStaleSources(t *testing.T) {
	e, audio := engineFixture(t, Write)
	s := realWeb(t, e, true)
	path, page := s.recordingPage()
	v := renderedForm(t, page, "/review")
	s.request(http.MethodPost, "/review", v, http.StatusSeeOther)
	page = s.request(http.MethodGet, path, nil, http.StatusOK)
	saved := renderedForm(t, page, "/apply")
	before := checkedHash(t, audio)
	for _, field := range []string{"artist", "album", "date", "artwork", "track_title", "track_artist", "track_number", "track_disc", "track_file", "fingerprint"} {
		edited := url.Values{}
		for key, values := range saved {
			edited[key] = append([]string(nil), values...)
		}
		value := "forged"
		if field == "date" {
			value = "1971"
		}
		if field == "track_number" || field == "track_disc" {
			value = "2"
		}
		edited.Set(field, value)
		s.request(http.MethodPost, "/apply", edited, http.StatusConflict)
	}
	if checkedHash(t, audio) != before {
		t.Fatal("unapproved changes mutated media")
	}
	// Even an unchanged submitted review must pass a fresh content scan.
	notes := filepath.Join(e.Source, "notes.txt")
	f, err := os.OpenFile(notes, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString("\nExternal edit\n")
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	s.request(http.MethodPost, "/apply", saved, http.StatusConflict)
	if checkedHash(t, audio) != before {
		t.Fatal("stale review mutated media")
	}
}
func TestHTTPCombinedPreviewRejectsBeforeSaving(t *testing.T) {
	e, audio := engineFixture(t, DryRun)
	s := realWeb(t, e, false)
	_, page := s.recordingPage()
	v := renderedForm(t, page, "/review")
	v.Set("track_title", "Not saved")
	before := checkedHash(t, audio)
	s.request(http.MethodPost, "/apply", v, http.StatusForbidden)
	p, err := e.Scan()
	if err != nil {
		t.Fatal(err)
	}
	if p.Recordings[0].Reviewed || checkedHash(t, audio) != before {
		t.Fatal("preview combined request saved or wrote")
	}
}
func TestHTTPCombinedFailureRetainsSavedReview(t *testing.T) {
	e, audio := engineFixture(t, Write)
	e.Settle = 24 * time.Hour
	s := realWeb(t, e, true)
	path, page := s.recordingPage()
	v := renderedForm(t, page, "/review")
	v.Set("track_title", "Saved for retry")
	before := checkedHash(t, audio)
	body := s.request(http.MethodPost, "/apply", v, http.StatusConflict)
	if !strings.Contains(body, "review saved but not applied") || !strings.Contains(body, "Return to recording") {
		t.Fatal("failure lacks saved state and retry link")
	}
	if checkedHash(t, audio) != before {
		t.Fatal("waiting request wrote media")
	}
	awaitWebLibrary(t, e)
	e.mu.Lock()
	e.Settle = 0
	e.mu.Unlock()
	e.invalidateLibrary()
	page = s.request(http.MethodGet, path, nil, http.StatusOK)
	v = renderedForm(t, page, "/apply")
	if v.Get("track_title") != "Saved for retry" {
		t.Fatal("review not saved before failure")
	}
	s.request(http.MethodPost, "/apply", v, http.StatusSeeOther)
}

func TestReviewUpdatesAutomaticallyCompletedRecording(t *testing.T) {
	e, audio := engineFixture(t, Copy)
	p, err := e.Scan()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.Apply(p); err != nil {
		t.Fatal(err)
	}
	p, err = e.Scan()
	if err != nil {
		t.Fatal(err)
	}
	if p.Recordings[0].Status != "completed" || p.Recordings[0].Reviewed {
		t.Fatal("expected unreviewed automatic completion")
	}
	item := p.Recordings[0]
	item.Tracks[0].Title = "Approved update"
	if _, err = e.store.db.Exec(`CREATE TRIGGER reject_review BEFORE INSERT ON reviews BEGIN SELECT RAISE(ABORT, 'injected review failure'); END`); err != nil {
		t.Fatal(err)
	}
	if err = e.SaveReview(item.ID, item); err == nil {
		t.Fatal("expected failed review save")
	}
	p, err = e.Scan()
	if err != nil {
		t.Fatal(err)
	}
	if p.Recordings[0].Status != "completed" {
		t.Fatal("failed save cleared completion")
	}
	if _, err = e.store.db.Exec("DROP TRIGGER reject_review"); err != nil {
		t.Fatal(err)
	}
	if err = e.SaveReview(item.ID, item); err != nil {
		t.Fatal(err)
	}
	p, err = e.Scan()
	if err != nil {
		t.Fatal(err)
	}
	if p.Recordings[0].Status != "ready" {
		t.Fatal("approved update did not clear automatic completion")
	}
	if _, err = e.Apply(p); err != nil {
		t.Fatal(err)
	}
	target, err := e.destination(audio)
	if err != nil {
		t.Fatal(err)
	}
	got, err := media.Inspect(target)
	if err != nil {
		t.Fatal(err)
	}
	if got.Tags["TITLE"] != "Approved update" {
		t.Fatal("approved update not written")
	}
}

func TestWebPreviewVerifiesStaleEmbeddedFingerprintAgainstAudio(t *testing.T) {
	e, audio, tone := fingerprintRecording(t, DryRun)
	e.DisableAutoFFP = true
	e.KeepFilenames = false
	// Damage the final frame without changing the STREAMINFO checksum.
	tone[len(tone)-5] ^= 1
	if err := os.WriteFile(audio, tone, 0644); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(e.Source, "notes.txt")
	notes, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	notes = append(notes, "\nFLAC fingerprints:\n\nt01 Old.flac:"+toneFingerprint+"\n"...)
	if err := os.WriteFile(path, notes, 0644); err != nil {
		t.Fatal(err)
	}
	s := realWeb(t, e, false)
	_, page := s.recordingPage()
	form := renderedForm(t, page, "/review")
	form.Set("rename_files", "yes")
	form.Del("approve")
	body := s.request(http.MethodPost, "/preview-checksums", form, http.StatusOK)
	var preview webui.ChecksumPreview
	if err := json.Unmarshal([]byte(body), &preview); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(preview.Blocker, "verify PCM checksum for t01 Old.flac") || preview.ReportRows != "" {
		t.Fatalf("unverified stale fingerprint: %+v", preview)
	}
	checkNotesBytes(t, path, notes)
}

func TestWebEmbeddedFingerprintDiagnostics(t *testing.T) {
	for _, tc := range []struct {
		name, digest, want string
		missingHeader      bool
	}{
		{name: "header checksum absent", digest: toneFingerprint, missingHeader: true, want: `"t01.flac" has no PCM checksum in its FLAC STREAMINFO header (fingerprint line 7)`},
		{name: "listed checksum blank", want: `missing FLAC fingerprint on line 7 for "t01.flac"`},
		{name: "listed checksum all zero", digest: strings.Repeat("0", 32), want: `all-zero FLAC fingerprint on line 7 for "t01.flac"`},
		{name: "checksums differ", digest: fixtureFFPChecksum, want: `the fingerprint on line 7 does not match the PCM checksum in "t01.flac"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, audio, tone := fingerprintRecording(t, DryRun)
			e.DisableAutoFFP = true
			e.KeepFilenames = false
			if tc.missingHeader {
				clear(tone[26:42])
				if err := os.WriteFile(audio, tone, 0644); err != nil {
					t.Fatal(err)
				}
			}
			original := checkedHash(t, audio)
			path := filepath.Join(e.Source, "notes.txt")
			notes, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			notes = append(notes, "FLAC fingerprints:\nt01.flac:"+tc.digest+"\n"...)
			if err := os.WriteFile(path, notes, 0644); err != nil {
				t.Fatal(err)
			}
			s := realWeb(t, e, false)
			_, page := s.recordingPage()
			if !strings.Contains(page, "Verify that the fingerprints and FLACs are from the same edition") {
				t.Error("recording page did not guide the user to check fingerprint evidence")
			}
			form := renderedForm(t, page, "/review")
			form.Set("rename_files", "yes")
			body := s.request(http.MethodPost, "/preview-checksums", form, http.StatusOK)
			var preview webui.ChecksumPreview
			if err := json.Unmarshal([]byte(body), &preview); err != nil {
				t.Fatal(err)
			}
			want := "cannot update fingerprints in notes.txt: " + tc.want
			if !strings.Contains(preview.Blocker, want) || preview.ReportRows != "" {
				t.Fatalf("companion preview got %+v, want %q", preview, want)
			}
			result := s.request(http.MethodPost, "/review", form, http.StatusConflict)
			if !strings.Contains(html.UnescapeString(result), want) {
				t.Errorf("review rejection missing %q", want)
			}
			checkNotesBytes(t, path, notes)
			if checkedHash(t, audio) != original {
				t.Fatal("fingerprint verification changed the source")
			}
		})
	}
}

func TestWebPreviewStaleReportRequiresCoveredMD5Update(t *testing.T) {
	for _, mode := range []Mode{Write, Copy} {
		t.Run(string(mode), func(t *testing.T) {
			e, audio, _ := fingerprintRecording(t, mode)
			e.KeepFilenames = false
			e.DisableAutomaticChecksums = true
			const current = "01 First Song.flac"
			if err := os.Rename(audio, filepath.Join(e.Source, current)); err != nil {
				t.Fatal(err)
			}
			manifest := fmt.Sprintf("%x *shntool_len.txt\n", md5.Sum([]byte(shntoolReport)))
			for name, data := range map[string]string{"shntool_len.txt": shntoolReport, "show.md5": manifest, "show.ffp": current + ":" + toneFingerprint + "\n"} {
				if err := os.WriteFile(filepath.Join(e.Source, name), []byte(data), 0644); err != nil {
					t.Fatal(err)
				}
			}
			s := realWeb(t, e, true)
			_, page := s.recordingPage()
			form := renderedForm(t, page, "/review")
			form.Set("rename_files", "yes")
			form.Del("cleanup_md5")
			check := func() webui.ChecksumPreview {
				t.Helper()
				var preview webui.ChecksumPreview
				body := s.request(http.MethodPost, "/preview-checksums", form, http.StatusOK)
				if err := json.Unmarshal([]byte(body), &preview); err != nil {
					t.Fatal(err)
				}
				return preview
			}
			if preview := check(); !strings.Contains(preview.Blocker, "show.md5") {
				t.Errorf("unapproved MD5 update was not blocked: %+v", preview)
			}
			form.Set("cleanup_md5", "yes")
			if preview := check(); preview.Blocker != "" || !strings.Contains(preview.Changes, "shntool_len.txt → update its whole-file MD5") {
				t.Errorf("missing report checksum update: %+v", preview)
			}
		})
	}
}

func TestWebPreviewShowsReportRowsWithAutomaticFingerprintsOff(t *testing.T) {
	e, _ := engineFixture(t, DryRun)
	report := filepath.Join(e.Source, "shntool_len.txt")
	data := []byte("    length     expanded size    cdr  WAVE problems  fmt   ratio  filename\r\n     1:02.34       11016812 B   ---   --   ---xx   flac  0.5123  t01.flac\r\n")
	if err := os.WriteFile(report, data, 0644); err != nil {
		t.Fatal(err)
	}
	s := realWeb(t, e, false)
	_, page := s.recordingPage()
	if !strings.Contains(page, `data-has-reports="true"`) || !strings.Contains(page, `id="report-preview"`) {
		t.Fatal("report preview unavailable")
	}
	form := renderedForm(t, page, "/review")
	form.Set("rename_files", "yes")
	form.Del("approve")
	body := s.request(http.MethodPost, "/preview-checksums", form, http.StatusOK)
	var preview webui.ChecksumPreview
	if err := json.Unmarshal([]byte(body), &preview); err != nil {
		t.Fatal(err)
	}
	if preview.Blocker != "" || !strings.Contains(preview.Changes, "shntool_len.txt") || !strings.Contains(preview.ReportRows, "01 First Song.flac") {
		t.Fatalf("unexpected report preview: %+v", preview)
	}
	checkNotesBytes(t, report, data)
}

func TestWebPreviewShowsEmbeddedReportEntriesAndRejectsConflicts(t *testing.T) {
	for _, reference := range []string{"t01.flac", "unmatched.flac"} {
		t.Run(reference, func(t *testing.T) {
			e, audio := engineFixture(t, DryRun)
			writeFFPFixture(t, audio, "t01.flac:"+fixtureFFPChecksum+"\n")
			notes := filepath.Join(e.Source, "notes.txt")
			before, err := os.ReadFile(notes)
			if err != nil {
				t.Fatal(err)
			}
			data := append(before, []byte("\nshntool output:\nlength expanded size cdr WAVE problems fmt ratio filename\n 1:02.34 11016812 B --- -- ---xx flac 0.5123 "+reference+"\n\nFLAC fingerprints:\nt01.flac:"+fixtureFFPChecksum+"\n\nOther show notes.\n")...)
			if err := os.WriteFile(notes, data, 0644); err != nil {
				t.Fatal(err)
			}
			s := realWeb(t, e, false)
			_, page := s.recordingPage()
			form := renderedForm(t, page, "/review")
			form.Set("rename_files", "yes")
			form.Del("approve")
			body := s.request(http.MethodPost, "/preview-checksums", form, http.StatusOK)
			var preview webui.ChecksumPreview
			if err := json.Unmarshal([]byte(body), &preview); err != nil {
				t.Fatal(err)
			}
			if reference == "unmatched.flac" {
				if !strings.Contains(preview.Blocker, "notes.txt") || preview.ReportRows != "" {
					t.Fatalf("unsafe report preview: %+v", preview)
				}
			} else if preview.Blocker != "" || !strings.Contains(preview.Changes, "notes.txt") || strings.Count(preview.ReportRows, "01 First Song.flac") != 2 || strings.Contains(preview.ReportRows, "Other show notes") {
				t.Fatalf("embedded report preview: %+v", preview)
			}
			checkNotesBytes(t, notes, data)
		})
	}
}

func TestWebChecksumPreviewShowsFFPAndMixedMD5Changes(t *testing.T) {
	e, audio := engineFixture(t, DryRun)
	e.DisableAutomaticChecksums = true
	data, err := os.ReadFile(audio)
	if err != nil {
		t.Fatal(err)
	}
	pcm := [16]byte{1, 2, 3}
	copy(data[26:42], pcm[:])
	ffp := []byte(fmt.Sprintf("t01.flac:%x\n", pcm))
	art := []byte("synthetic artwork")
	mixed := []byte(fmt.Sprintf("%x *t01.flac\n%x *show.ffp\n%x *cover.png\n", md5.Sum(data), md5.Sum(ffp), md5.Sum(art)))
	originals := map[string][]byte{"t01.flac": data, "show.ffp": ffp, "mixed.md5": mixed, "cover.png": art}
	for name, content := range originals {
		if err := os.WriteFile(filepath.Join(e.Source, name), content, 0644); err != nil {
			t.Fatal(err)
		}
	}
	s := realWeb(t, e, false)
	_, page := s.recordingPage()
	if !strings.Contains(page, "Companion file changes") {
		t.Fatal("checksum preview control is missing")
	}
	form := renderedForm(t, page, "/review")
	form.Set("artwork", "")
	form.Set("rename_files", "yes")
	form.Set("cleanup_md5", "yes")
	form.Del("approve")
	check := func() webui.ChecksumPreview {
		t.Helper()
		body := s.request(http.MethodPost, "/preview-checksums", form, http.StatusOK)
		var preview webui.ChecksumPreview
		if err := json.Unmarshal([]byte(body), &preview); err != nil {
			t.Fatal(err)
		}
		return preview
	}
	preview := check()
	if preview.Blocker != "" {
		t.Fatalf("valid draft blocked: %q", preview.Blocker)
	}
	for _, want := range []string{"Update filename references in show.ffp", "Keep mixed.md5", "rename its entry to 01 First Song.flac and update its whole-file MD5", "show.ffp → update its whole-file MD5", "Keep cover.png."} {
		if !strings.Contains(preview.Changes, want) {
			t.Fatalf("preview = %q, want %q", preview.Changes, want)
		}
	}
	form.Del("cleanup_md5")
	if blocked := check(); !strings.Contains(blocked.Blocker, "mixed.md5") {
		t.Fatalf("unchecked cleanup should block renaming: %+v", blocked)
	}
	form.Del("rename_files")
	if tagsOnly := check(); tagsOnly.Blocker != "" || !strings.Contains(tagsOnly.Changes, "Keep show.ffp.") {
		t.Fatalf("tag-only preview: %+v", tagsOnly)
	}
	for name, content := range originals {
		checkNotesBytes(t, filepath.Join(e.Source, name), content)
	}
}

func TestWebChecksumPreviewOptOutAllowsChangesOutsideManagedMD5(t *testing.T) {
	e, audio := engineFixture(t, Write)
	e.DisableAutomaticChecksums = true
	data, err := os.ReadFile(audio)
	if err != nil {
		t.Fatal(err)
	}
	notesPath := filepath.Join(e.Source, "notes.txt")
	notes, err := os.ReadFile(notesPath)
	if err != nil {
		t.Fatal(err)
	}
	notes = append(notes, []byte("02. Second Song\n")...)
	manifest := fmt.Sprintf("%x *t01.flac\n%x *notes.txt\n", md5.Sum(data), md5.Sum(notes))
	for name, content := range map[string][]byte{"t02.flac": data, "notes.txt": notes, "mixed.md5": []byte(manifest)} {
		if err := os.WriteFile(filepath.Join(e.Source, name), content, 0644); err != nil {
			t.Fatal(err)
		}
	}
	item := fixturePlan(t, e).Recordings[0]
	item.RenameFiles, item.CleanupMD5 = true, true
	if err := e.SaveReview(item.ID, item); err != nil {
		t.Fatal(err)
	}
	if jobs, err := e.Apply(fixturePlan(t, e)); err != nil || len(jobs) != 1 {
		t.Fatalf("establish managed manifest: %v, %v", jobs, err)
	}
	s := realWeb(t, e, true)
	_, page := s.recordingPage()
	form := renderedForm(t, page, "/review")
	form.Del("cleanup_md5")
	form.Del("rename_files")
	check := func(titles ...string) webui.ChecksumPreview {
		t.Helper()
		form["track_title"] = titles
		body := s.request(http.MethodPost, "/preview-checksums", form, http.StatusOK)
		var preview webui.ChecksumPreview
		if err := json.Unmarshal([]byte(body), &preview); err != nil {
			t.Fatal(err)
		}
		return preview
	}
	if preview := check("First Song", "Edited Second Song"); preview.Blocker != "" {
		t.Fatalf("edit outside manifest should be allowed: %+v", preview)
	}
	if preview := check("Edited First Song", "Second Song"); !strings.Contains(preview.Blocker, "requires MD5 cleanup") {
		t.Fatalf("edit covered by manifest should require approval: %+v", preview)
	}
}

func TestHTTPPlaceholderDatePreservesLiteralTagAndFilename(t *testing.T) {
	e, audio := engineFixture(t, Write)
	e.KeepFilenames = false
	e.filenameFormat.Store("%d - %n %t.%e")
	if err := e.OpenStorage(); err != nil {
		t.Fatal(err)
	}
	notes := []byte("Artist: Band\n198x-xx-xx\nVenue: Hall\nCity: London\n01. First Song\n")
	if err := os.WriteFile(filepath.Join(e.Source, "notes.txt"), notes, 0644); err != nil {
		t.Fatal(err)
	}
	before := checkedHash(t, audio)
	s := realWeb(t, e, true)
	path, page := s.recordingPage()
	form := renderedForm(t, page, "/review")
	if got := form.Get("date"); got != "" {
		t.Fatalf("automatically inferred %q", got)
	}
	if !strings.Contains(page, `list="partial-date"`) || !strings.Contains(page, `<option value="198x-xx-xx">`) {
		t.Fatal("missing optional placeholder from notes")
	}
	const date = "198x-xx-xx"
	form.Set("date", date)
	form.Set("album", "Live at Hall")
	form.Set("rename_files", "yes")
	form.Set("date_unknown", "yes")
	s.request(http.MethodPost, "/review", form, http.StatusBadRequest)
	form.Del("date_unknown")
	const name = "198x-xx-xx - t01 First Song.flac"
	if got := s.request(http.MethodPost, "/preview-filenames", form, http.StatusOK); !strings.Contains(got, name) {
		t.Fatalf("preview %q, want %q", got, name)
	}
	s.request(http.MethodPost, "/review", form, http.StatusSeeOther)
	saved := renderedForm(t, s.request(http.MethodGet, path, nil, http.StatusOK), "/apply")
	if saved.Get("date") != date || checkedHash(t, audio) != before {
		t.Fatal("review changed the date or source")
	}
	saved.Set("rename_files", "yes")
	s.request(http.MethodPost, "/apply", saved, http.StatusSeeOther)
	info, err := media.Inspect(filepath.Join(e.Source, name))
	if err != nil || info.Tags["DATE"] != date {
		t.Fatalf("applied date: %+v, %v", info, err)
	}
	checkNotesBytes(t, filepath.Join(e.Source, "notes.txt"), notes)
}

func TestSettlingReviewAvailableBeforeApply(t *testing.T) {
	for _, mode := range []Mode{DryRun, Write, Copy} {
		t.Run(string(mode), func(t *testing.T) {
			e, audio := engineFixture(t, mode)
			e.Settle = 37 * time.Minute
			before := checkedHash(t, audio)
			s := realWeb(t, e, mode != DryRun)
			path, page := s.recordingPage()
			status := s.request(http.MethodGet, "/status", nil, http.StatusOK)
			label := "Waiting to apply"
			if mode == DryRun {
				label = "Review available"
			}
			for _, body := range []string{page, status, s.request(http.MethodGet, "/", nil, http.StatusOK)} {
				if !strings.Contains(body, label) || !strings.Contains(body, "save corrections now") || strings.Contains(body, "Waiting for files") {
					t.Fatalf("missing settling guidance: %s", body)
				}
			}
			if !strings.Contains(status, `"statusCode":"waiting"`) || !strings.Contains(status, `"action":"Review recording"`) || !strings.Contains(page, `data-status="waiting" data-validated="true"`) {
				t.Fatal("settling must still block applying and allow review")
			}
			if mode != DryRun {
				state, _ := e.librarySnapshot()
				latest := time.Unix(0, state.Recordings[0].LastModified)
				want := latest.Add(e.Settle + time.Second - time.Nanosecond).Format("15:04:05 MST on 2 Jan")
				if !strings.Contains(page, want) {
					t.Fatal("missing quiet period deadline", want)
				}
			}
			v := renderedForm(t, page, "/review")
			v.Set("track_title", "Updated title")
			s.request(http.MethodPost, "/review", v, http.StatusSeeOther)
			saved := s.request(http.MethodGet, path, nil, http.StatusOK)
			if !strings.Contains(saved, `value="Updated title"`) || checkedHash(t, audio) != before {
				t.Fatal("saving a settling review must preserve media and keep edits")
			}
			if mode != DryRun {
				s.request(http.MethodPost, "/apply", renderedForm(t, saved, "/apply"), http.StatusConflict)
				if checkedHash(t, audio) != before {
					t.Fatal("applied before the quiet period ended")
				}
			}
		})
	}
}

func TestIncompleteFilesDoNotAdvertiseSettlingReview(t *testing.T) {
	for _, name := range []string{"sync.part", "cloud.icloud", "empty.txt", "t02.flac"} {
		t.Run(name, func(t *testing.T) {
			e, _ := engineFixture(t, DryRun)
			e.Settle = time.Hour
			data := []byte("unfinished")
			if name == "empty.txt" {
				data = nil
			}
			if err := os.WriteFile(filepath.Join(e.Source, name), data, 0600); err != nil {
				t.Fatal(err)
			}
			s := realWeb(t, e, false)
			_, page := s.recordingPage()
			for _, body := range []string{page, s.request(http.MethodGet, "/status", nil, http.StatusOK)} {
				if !strings.Contains(body, "Waiting for files") || strings.Contains(body, "Review available") || strings.Contains(body, "save corrections now") {
					t.Fatalf("unexpected guidance for %s: %s", name, body)
				}
			}
		})
	}
}
