package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"track-tagger/internal/catalog"
	"track-tagger/internal/filenameformat"
	"track-tagger/internal/preferences"
	"track-tagger/internal/webui"
)

func useTemporaryPreferences(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	for _, key := range []string{"HOME", "XDG_CONFIG_HOME", "AppData"} {
		t.Setenv(key, dir)
	}
}

func TestShowFilenameFormatRoundTripsThroughWrite(t *testing.T) {
	e, original := engineFixture(t, Write)
	if err := os.Remove(original); err != nil {
		t.Fatal(err)
	}
	e.KeepFilenames = false
	e.filenameFormat.Store(filenameformat.Default)
	files := []struct{ source, target, title string }{
		{"Earlyt01.flac", "Early Show 01 Opening.flac", "Opening"},
		{"db1970-01-20earlyt03.flac", "Early Show 03 Song d9t09.flac", "Song d9t09"},
		{"LaTeS101.flac", "Late Show Set 1 01 Interlude.flac", "Interlude"},
		{"db1970-01-20lates201.flac", "Late Show Set 2 01 Finale.flac", "Finale"},
		{"lates202.flac", "Late Show Set 2 02 Encore.flac", "Encore"},
	}
	for i, file := range files {
		renameFixtureAudio(t, filepath.Join(e.Source, file.source), byte(i+1))
	}
	const notes = "Artist: Band\nDate: 1970-01-20\nVenue: Hall\nCity: London\n" +
		"Early Show\nSet 1\n01. Opening\n[MISSING] title not known\n03. Song d9t09\nLate Show (partial)\nSet 1\n01. Interlude\nSet 2\n01. Finale\n02. Encore\n"
	if err := os.WriteFile(filepath.Join(e.Source, "notes.txt"), []byte(notes), 0644); err != nil {
		t.Fatal(err)
	}
	defaultPlan := fixturePlan(t, e).Recordings[0]
	for _, track := range defaultPlan.Tracks {
		if name := defaultPlan.ProposedFilename(track); name != "" {
			t.Fatalf("default format would discard show identity in %q", name)
		}
	}
	e.filenameFormat.Store("%S %t.%e")
	plan := fixturePlan(t, e)
	item := &plan.Recordings[0]
	if len(item.Tracks) != len(files) {
		t.Fatalf("unexpected tracks: %+v", item.Tracks)
	}
	for i, track := range item.Tracks {
		if filepath.Base(track.Path) != files[i].source || item.ProposedFilename(track) != files[i].target {
			t.Fatalf("track %+v would rename to %q, want %q", track, item.ProposedFilename(track), files[i].target)
		}
	}
	item.Tracks[0].Show = "late" // A plan's show identity is rederived from the input.
	if _, err := e.Apply(plan); err != nil {
		t.Fatal(err)
	}
	r, err := catalog.ScanRecording(e.Source, e.Source)
	if err != nil || r.Status != "ready" || len(r.Tracks) != len(files) {
		t.Fatalf("renamed recording = %+v, %v", r, err)
	}
	for i, track := range r.Tracks {
		if filepath.Base(track.Path) != files[i].target || track.Title != files[i].title {
			t.Fatalf("rescanned track %+v, want %q with title %q", track, files[i].target, files[i].title)
		}
	}
}

func TestFilenameFormatKeepsFrozenPlansAndReviews(t *testing.T) {
	useTemporaryPreferences(t)
	for _, kind := range []string{"legacy plan", "frozen plan", "legacy review", "saved review"} {
		t.Run(kind, func(t *testing.T) {
			e, audio := engineFixture(t, Copy)
			e.KeepFilenames = false
			format := "%n - %t.%e"
			name := "01 - First Song.flac"
			if strings.HasPrefix(kind, "legacy") {
				format = filenameformat.Default
				name = "01 First Song.flac"
			}
			if err := e.SetFilenameFormat(format); err != nil {
				t.Fatal(err)
			}
			p := fixturePlan(t, e)
			item := p.Recordings[0]
			if item.FilenameFormat != format {
				t.Fatalf("plan format = %q; want %q", item.FilenameFormat, format)
			}
			if strings.HasPrefix(kind, "legacy") {
				item.FilenameFormat = ""
				p.Recordings[0] = item
			}
			if kind == "legacy review" {
				if err := e.OpenStorage(); err != nil {
					t.Fatal(err)
				}
				item.Reviewed = true
				if err := e.store.saveReview(item.ID, evidence(item.Recording), item); err != nil {
					t.Fatal(err)
				}
			} else if kind == "saved review" {
				if err := e.SaveReview(item.ID, item); err != nil {
					t.Fatal(err)
				}
			}
			const next = "%n _ %t.%e"
			if err := e.SetFilenameFormat(next); err != nil {
				t.Fatal(err)
			}
			if got := preferences.FilenameFormat(); got != next {
				t.Fatalf("persisted format = %q; want %q", got, next)
			}
			if strings.HasSuffix(kind, "review") {
				p = fixturePlan(t, e)
				if got := p.Recordings[0].FilenameFormat; got != format {
					t.Fatalf("saved review format = %q; want %q", got, format)
				}
			}
			frozen, err := json.Marshal(p)
			if err != nil {
				t.Fatal(err)
			}
			p = Plan{}
			if err := json.Unmarshal(frozen, &p); err != nil {
				t.Fatal(err)
			}
			before := checkedHash(t, audio)
			if _, err := e.Apply(p); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(e.Destination, name)); err != nil {
				t.Fatal(err)
			}
			if got := checkedHash(t, audio); got != before {
				t.Fatal("copy changed source")
			}
		})
	}
}

func TestFilenameFormatWebPreviewDetectsStaleFormsAndCollisions(t *testing.T) {
	useTemporaryPreferences(t)
	for _, mode := range []Mode{DryRun, Copy} {
		t.Run(string(mode), func(t *testing.T) {
			e, _ := engineFixture(t, mode)
			e.KeepFilenames = false
			w := WebBackend{E: e}
			ctx := context.Background()
			awaitWebLibrary(t, e)
			item := fixturePlan(t, e).Recordings[0]
			track := item.Tracks[0]
			v := webui.Review{
				Approve: true, Fingerprint: item.Fingerprint, FilenameFormat: item.FilenameFormat, RenameFiles: true,
				Metadata: map[string]string{"ARTIST": item.Artist, "ALBUM": item.Album, "DATE": item.Date},
				Tracks:   []webui.Track{{File: track.Path, Track: track.Number, Disc: track.Disc, Title: track.Title}},
			}
			const custom = "%n - %t.%e"
			if err := w.SetFilenameFormat(custom); err != nil {
				t.Fatal(err)
			}
			awaitWebLibrary(t, e)
			if err := w.SaveReview(ctx, item.ID, v); err == nil || !strings.Contains(err.Error(), "filename format changed") {
				t.Fatalf("stale review error = %v", err)
			}
			awaitWebLibrary(t, e)
			v.FilenameFormat = custom
			names, err := w.PreviewFilenames(ctx, item.ID, v)
			if err != nil || len(names) != 1 || names[0] != "01 - First Song.flac" {
				t.Fatalf("preview = %q, %v", names, err)
			}
			dir := e.Source
			if mode == Copy {
				dir = e.Destination
				if err := os.MkdirAll(dir, 0755); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Mkdir(filepath.Join(dir, strings.ToUpper(names[0])), 0755); err != nil {
				t.Fatal(err)
			}
			if _, err := w.PreviewFilenames(ctx, item.ID, v); err == nil || !strings.Contains(err.Error(), "destination collision") {
				t.Fatalf("preview collision error = %v", err)
			}
		})
	}
}

func TestHTTPFilenamePreviewAndSavedReviewUseSameCopyNames(t *testing.T) {
	useTemporaryPreferences(t)
	e, original := engineFixture(t, Copy)
	e.KeepFilenames = false
	dated := filepath.Join(e.Source, "band1969-09-10t01.flac")
	if err := os.Rename(original, dated); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(dated)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"t02.flac", "t03.flac"} {
		if err := os.WriteFile(filepath.Join(e.Source, name), raw, 0644); err != nil {
			t.Fatal(err)
		}
	}
	notes := "Artist: Band\nDate: 10/09/1969\nVenue: Hall\nCity: London\n01. First Song\n02. Second Song\n"
	if err := os.WriteFile(filepath.Join(e.Source, "notes.txt"), []byte(notes), 0644); err != nil {
		t.Fatal(err)
	}

	s := realWeb(t, e, true)
	path, page := s.recordingPage()
	v := renderedForm(t, page, "/review")
	v.Set("rename_files", "yes")
	v.Set("track_skip", filepath.Join(e.Source, "t03.flac"))
	const custom = "%n - %t - %d.%e"
	settings := url.Values{"csrf": {v.Get("csrf")}, "filename_format": {custom}}
	s.request(http.MethodPost, "/settings/filename-format", settings, http.StatusSeeOther)
	awaitWebLibrary(t, e)
	// The old form must detect a format change even though source evidence is identical.
	for _, route := range []string{"/preview-filenames", "/review", "/apply"} {
		if body := s.request(http.MethodPost, route, v, http.StatusConflict); !strings.Contains(body, "filename format changed") {
			t.Fatalf("%s did not identify stale filename format: %s", route, body)
		}
	}

	page = s.request(http.MethodGet, path, nil, http.StatusOK)
	v = renderedForm(t, page, "/review")
	v.Set("rename_files", "yes")
	v.Set("track_skip", filepath.Join(e.Source, "t03.flac"))
	if v.Get("filename_format") != custom {
		t.Fatalf("rendered filename format = %q", v.Get("filename_format"))
	}
	want := []string{filepath.Base(dated), "02 - Second Song - 1969-09-10.flac", "t03.flac"}
	sortNames := func(t *testing.T, body string) []string {
		t.Helper()
		var names []string
		if err := json.Unmarshal([]byte(body), &names); err != nil {
			t.Fatal(err)
		}
		slices.Sort(names)
		return names
	}
	slices.Sort(want)
	body := s.request(http.MethodPost, "/preview-filenames", v, http.StatusOK)
	if got := sortNames(t, body); !slices.Equal(got, want) {
		t.Fatalf("proposed names = %q; want %q", got, want)
	}
	date := v.Get("date")
	v.Set("date", "")
	v.Set("date_unknown", "yes")
	if body := s.request(http.MethodPost, "/review", v, http.StatusConflict); !strings.Contains(body, "filename format uses %d") {
		t.Fatalf("missing format date allowed in saved review: %s", body)
	}
	v.Set("date", date)
	v.Del("date_unknown")
	s.request(http.MethodPost, "/review", v, http.StatusSeeOther)
	settings.Set("filename_format", "%n _ %t.%e")
	s.request(http.MethodPost, "/settings/filename-format", settings, http.StatusSeeOther)
	page = s.request(http.MethodGet, path, nil, http.StatusOK)
	v = renderedForm(t, page, "/apply")
	v.Set("rename_files", "yes")
	v.Set("track_skip", filepath.Join(e.Source, "t03.flac"))
	if v.Get("filename_format") != custom {
		t.Fatalf("saved review format = %q; want %q", v.Get("filename_format"), custom)
	}
	body = s.request(http.MethodPost, "/preview-filenames", v, http.StatusOK)
	if got := sortNames(t, body); !slices.Equal(got, want) {
		t.Fatalf("saved proposed names = %q; want %q", got, want)
	}
	s.request(http.MethodPost, "/apply", v, http.StatusSeeOther)
	for _, name := range want {
		if _, err := os.Stat(filepath.Join(e.Destination, name)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestFilenamePreviewUsesAvailableRecordingWhileLibraryStillValidates(t *testing.T) {
	e, audio := engineFixture(t, DryRun)
	e.KeepFilenames = false
	other := filepath.Join(e.Source, "other")
	if err := os.Mkdir(other, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, "t01.mp3"), []byte("fixture"), 0644); err != nil {
		t.Fatal(err)
	}
	e.library.validate = func(ctx context.Context, d catalog.Discovery) (catalog.Recording, error) {
		if d.Path == other {
			<-ctx.Done()
			return catalog.Recording{}, ctx.Err()
		}
		return e.DatePolicy().Validate(e.Source, d, catalog.Fingerprint)
	}
	w := WebBackend{E: e}
	status := awaitLibraryStatus(t, w, func(s webui.Status) bool {
		return s.Phase == "validating" && s.Scanned == 1
	})
	row, err := w.Get(context.Background(), status.Recordings[0].ID)
	if err != nil || len(row.Tracks) != 1 || row.Tracks[0].File != audio {
		t.Fatalf("on-demand recording = %+v, %v", row, err)
	}
	v := webui.Review{
		Fingerprint: row.Fingerprint, FilenameFormat: row.FilenameFormat, RenameFiles: true,
		Metadata: row.Metadata, Tracks: row.Tracks,
	}
	names, err := w.PreviewFilenames(context.Background(), row.ID, v)
	if err != nil || !slices.Equal(names, []string{"01 First Song.flac"}) {
		t.Fatalf("on-demand preview = %q, %v", names, err)
	}
}

func TestDiscAndSetFilenameFormatsCopyAndRediscover(t *testing.T) {
	for _, tc := range []struct {
		name, format string
		legacy       bool
		want         [2]string
	}{
		{name: "automatic", format: filenameformat.Default, want: [2]string{"d1t01 First.flac", "d2t01 Second.flac"}},
		{name: "custom automatic", format: "%a - %n %t.%e", want: [2]string{"1970-01-20 - Hall, London - d1t01 First.flac", "1970-01-20 - Hall, London - d2t01 Second.flac"}},
		{name: "explicit disc", format: "%D %t.%e", want: [2]string{"d1t01 First.flac", "d2t01 Second.flac"}},
		{name: "explicit set", format: "%s %t.%e", want: [2]string{"s1t01 First.flac", "s2t01 Second.flac"}},
		{name: "legacy", format: filenameformat.Default, legacy: true, want: [2]string{"01 First.flac", "d2t01 Second.flac"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, first := engineFixture(t, Copy)
			second := filepath.Join(e.Source, "s2t01.flac")
			renameFixtureAudio(t, second, 2)
			const notes = "Artist: Band\nDate: 1970-01-20\nVenue: Hall\nCity: London\nSet 1\n01. First\nSet 2\n01. Second\n"
			if err := os.WriteFile(filepath.Join(e.Source, "notes.txt"), []byte(notes), 0644); err != nil {
				t.Fatal(err)
			}
			e.KeepFilenames = false
			e.filenameFormat.Store(tc.format)
			plan := fixturePlan(t, e)
			if tc.legacy {
				plan.Recordings[0].AutomaticDiscNumbers = false
			}
			raw, err := json.Marshal(plan)
			if err != nil {
				t.Fatal(err)
			}
			plan = Plan{}
			if err := json.Unmarshal(raw, &plan); err != nil {
				t.Fatal(err)
			}
			item := plan.Recordings[0]
			for i, track := range item.Tracks {
				if got := item.ProposedFilename(track); got != tc.want[i] {
					t.Fatalf("proposed filename = %q, want %q", got, tc.want[i])
				}
			}
			before := [2]string{checkedHash(t, first), checkedHash(t, second)}
			if _, err := e.Apply(plan); err != nil {
				t.Fatal(err)
			}
			if got := [2]string{checkedHash(t, first), checkedHash(t, second)}; got != before {
				t.Fatal("copy changed source")
			}
			rescan, err := catalog.ScanRecording(e.Destination, e.Destination)
			if err != nil || rescan.Status != "ready" || len(rescan.Tracks) != len(tc.want) {
				t.Fatalf("rescan of renamed copy: %+v, %v", rescan, err)
			}
			for i, track := range rescan.Tracks {
				if track.Disc != i+1 || track.Number != 1 || filepath.Base(track.Path) != tc.want[i] {
					t.Fatalf("rescanned track %d = %+v, expected %q", i+1, track, tc.want[i])
				}
			}
		})
	}
}

func TestAutomaticDiscFilenameUsesDirectoryAndSkips(t *testing.T) {
	tracks := []catalog.Track{
		{Path: filepath.Join("show", "Set 1", "t01.flac"), Disc: 1, Number: 1, Title: "First"},
		{Path: filepath.Join("show", "Set 2", "t01.flac"), Disc: 2, Number: 1, Title: "Second"},
	}
	item := Item{
		Recording:            catalog.Recording{Path: "show", RenameFiles: true, Tracks: tracks},
		IdentifierSafeNames:  true,
		AutomaticDiscNumbers: true,
	}
	catalog.RefreshPlan(&item.Recording)
	for i, want := range []string{"01 First.flac", "01 Second.flac"} {
		if got := item.ProposedFilename(tracks[i]); got != want {
			t.Fatalf("proposed filename = %q, want %q", got, want)
		}
	}
	tracks[0].Path = filepath.Join("show", "t01.flac")
	tracks[1].Skip = true
	catalog.RefreshPlan(&item.Recording)
	if got := item.ProposedFilename(tracks[0]); got != "01 First.flac" {
		t.Fatalf("proposed filename with disc 2 skipped = %q", got)
	}
	if got := item.ProposedFilename(tracks[1]); got != "" {
		t.Fatalf("skipped track would be renamed to %q", got)
	}
}
