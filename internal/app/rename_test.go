package app

import (
	"bytes"
	"context"
	"crypto/md5"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	flac "github.com/go-flac/go-flac/v2"
	"track-tagger/internal/catalog"
	"track-tagger/internal/filenameformat"
	"track-tagger/internal/media"
)

func renameFixtureAudio(t *testing.T, path string, marker byte) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	recording := flac.File{
		Meta: []*flac.MetaDataBlock{
			{Type: flac.StreamInfo, Data: make([]byte, 34)},
			{Type: flac.Application, Data: []byte("TESTkeep unknown blocks")},
		},
		Frames: bytes.NewReader([]byte{0xff, 0xf8, 0, 1, 2, marker}),
	}
	_, err = recording.WriteTo(f)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		t.Fatal(err)
	}
}

func TestReviewRenameMismatchLeavesFirstFileUntouched(t *testing.T) {
	e, first := engineFixture(t, Write)
	var notes strings.Builder
	notes.WriteString("Artist: Grateful Dead\nDate: 1979-11-08\nVenue: Hall\nCity: London\n")
	before := make(map[string]string)
	for i := 1; i <= 11; i++ {
		p := filepath.Join(e.Source, fmt.Sprintf("t%02d.flac", i))
		renameFixtureAudio(t, p, byte(i))
		before[p] = checkedHash(t, p)
		if i < 11 {
			fmt.Fprintf(&notes, "%02d. Song %d\n", i, i)
		}
	}
	notesPath := filepath.Join(e.Source, "notes.txt")
	if err := os.WriteFile(notesPath, []byte(notes.String()), 0644); err != nil {
		t.Fatal(err)
	}
	notesHash := checkedHash(t, notesPath)

	s := realWeb(t, e, true)
	pagePath, page := s.recordingPage()
	for _, snippet := range []string{"Rename FLAC files", "Leave this file untouched", "track count mismatch", `data-original="t01.flac"`} {
		if !strings.Contains(page, snippet) {
			t.Fatalf("missing review control or context %q", snippet)
		}
	}
	form := renderedForm(t, page, "/review")
	form.Set("rename_files", "yes")
	form.Set("track_skip", first)
	for i := 0; i < 11; i++ {
		form["track_number"][i] = fmt.Sprint(i)
		form["track_title"][i] = fmt.Sprintf("Song %d", i)
	}
	form["track_title"][0] = ""
	form["track_disc"][0] = ""
	form["track_title"][1] = "Uncle John's Band"
	form["track_title"][2] = "Déjà Vu"
	s.request(http.MethodPost, "/review", form, http.StatusSeeOther)
	for p, hash := range before {
		if checkedHash(t, p) != hash {
			t.Fatalf("save changed %s", p)
		}
	}
	page = s.request(http.MethodGet, pagePath, nil, http.StatusOK)
	if !strings.Contains(page, `name="rename_files" value="yes" checked`) {
		t.Fatal("saved rename decision missing")
	}
	originalSongOne := filepath.Join(e.Source, "t02.flac")
	info, err := media.Inspect(originalSongOne)
	if err != nil {
		t.Fatal(err)
	}
	form.Del("approve")
	s.request(http.MethodPost, "/apply", form, http.StatusSeeOther)
	requireAbsent(t, originalSongOne)
	songOne, err := media.Inspect(filepath.Join(e.Source, "01 Uncle John's Band.flac"))
	if err != nil || songOne.AudioHash != info.AudioHash || songOne.Tags["TRACKNUMBER"] != "1" || songOne.Tags["TRACKTOTAL"] != "10" || songOne.Tags["TITLE"] != "Uncle John's Band" {
		t.Fatalf("wrong mapping or tags: %+v %v", songOne, err)
	}
	if _, err := os.Stat(filepath.Join(e.Source, "02 Déjà Vu.flac")); err != nil {
		t.Fatal(err)
	}
	if checkedHash(t, first) != before[first] || checkedHash(t, notesPath) != notesHash {
		t.Fatal("apply changed the excluded file or notes")
	}
	p, err := e.Scan()
	if err != nil || len(p.Recordings) != 1 || p.Recordings[0].Status != "completed" || !p.Recordings[0].Reviewed {
		t.Fatalf("completion expired after rename: %+v %v", p, err)
	}
	jobs, err := e.store.History()
	if err != nil || len(jobs) != 1 {
		t.Fatalf("history: %+v %v", jobs, err)
	}
	if _, err = e.Undo(jobs[0].ID, true); err != nil {
		t.Fatal(err)
	}
	for p, hash := range before {
		if checkedHash(t, p) != hash {
			t.Fatalf("undo failed to restore original %s", p)
		}
	}
	requireAbsent(t, filepath.Join(e.Source, "01 Uncle John's Band.flac"))
}

func TestRenameCopyMovesOwnedCopiesOnly(t *testing.T) {
	e, first := engineFixture(t, Copy)
	original := checkedHash(t, first)
	p := fixturePlan(t, e)
	if _, err := e.Apply(p); err != nil {
		t.Fatal(err)
	}
	prior := filepath.Join(e.Destination, filepath.Base(first))
	if _, err := os.Stat(prior); err != nil {
		t.Fatal(err)
	}
	r := p.Recordings[0]
	r.RenameFiles = true
	r.Tracks[0].Title = "Déjà Vu / Reprise?"
	if err := e.SaveReview(r.ID, r); err != nil {
		t.Fatal(err)
	}
	jobs, err := e.Apply(fixturePlan(t, e))
	if err != nil || len(jobs) != 1 {
		t.Fatalf("apply: %v %v", jobs, err)
	}
	requireAbsent(t, prior)
	target := filepath.Join(e.Destination, "01 Déjà Vu and Reprise_.flac")
	tagged, err := media.Inspect(target)
	if err != nil || tagged.Tags["TITLE"] != "Déjà Vu / Reprise?" {
		t.Fatalf("copy metadata: %+v %v", tagged, err)
	}
	if original != checkedHash(t, first) || checkedHash(t, filepath.Join(e.Source, "notes.txt")) != checkedHash(t, filepath.Join(e.Destination, "notes.txt")) {
		t.Fatal("source or companion changed")
	}
	if _, err = e.Undo(jobs[0], true); err != nil {
		t.Fatal(err)
	}
	restored, err := media.Inspect(target)
	if err != nil || restored.Tags["TITLE"] != "First Song" {
		t.Fatalf("undo of copied metadata: %+v %v", restored, err)
	}
	requireAbsent(t, prior)
}

func TestRenameChecksAllDestinationsBeforeMoving(t *testing.T) {
	for _, scenario := range []string{"duplicate", "case", "manifest"} {
		t.Run(scenario, func(t *testing.T) {
			e, first := engineFixture(t, Write)
			second := filepath.Join(e.Source, "t02.flac")
			renameFixtureAudio(t, second, 2)
			before := []string{checkedHash(t, first), checkedHash(t, second)}
			switch scenario {
			case "case":
				if err := os.Mkdir(filepath.Join(e.Source, "02 SECOND SONG.FLAC"), 0755); err != nil {
					t.Fatal(err)
				}
			case "manifest":
				if err := os.WriteFile(filepath.Join(e.Source, "release.ffp"), []byte("t01.flac:0123456789abcdef0123456789abcdef\n"), 0644); err != nil {
					t.Fatal(err)
				}
			}
			p, err := e.Scan()
			if err != nil {
				t.Fatal(err)
			}
			r := p.Recordings[0]
			r.RenameFiles = true
			r.Tracks[1].Title = "Second Song"
			want := "t02.flac"
			switch scenario {
			case "duplicate":
				r.Tracks[1].Disc, r.Tracks[1].Number, r.Tracks[1].Title = 2, 1, r.Tracks[0].Title
				want = "t01.flac"
			case "manifest":
				want = "checksum manifest release.ffp"
			}
			if err = e.SaveReview(r.ID, r); err != nil {
				t.Fatal(err)
			}
			current, err := e.Scan()
			if err != nil {
				t.Fatal(err)
			}
			if scenario == "manifest" && current.Recordings[0].Status != "needs-review" {
				t.Fatalf("manifest should block readiness: %+v", current.Recordings[0])
			}
			if scenario == "duplicate" {
				// Frozen plans created before identifier-safe names still use
				// the old basename. They must continue to refuse collisions.
				current.Recordings[0].IdentifierSafeNames = false
			}
			current.Recordings[0].Status = "ready"
			jobs, err := e.Apply(current)
			if err == nil || !strings.Contains(err.Error(), want) || len(jobs) != 0 || (scenario == "duplicate" && !strings.Contains(err.Error(), "t02.flac")) {
				t.Fatalf("conflict: jobs=%v err=%v", jobs, err)
			}
			for i, path := range []string{first, second} {
				if checkedHash(t, path) != before[i] {
					t.Fatalf("preflight changed %s", path)
				}
			}
			requireAbsent(t, filepath.Join(e.Source, "01 First Song.flac"))
		})
	}
}

func TestRenameRetriesAfterAllOriginalPathsAreEvacuated(t *testing.T) {
	for _, retry := range []string{"explicit apply", "startup scan"} {
		t.Run(retry, func(t *testing.T) {
			e, first := engineFixture(t, Write)
			original := checkedHash(t, first)
			r := fixturePlan(t, e).Recordings[0]
			r.RenameFiles = true
			if err := e.SaveReview(r.ID, r); err != nil {
				t.Fatal(err)
			}
			p := fixturePlan(t, e)
			if _, err := e.store.db.Exec("CREATE TRIGGER interrupt_transition BEFORE UPDATE OF plan ON rename_batches BEGIN SELECT RAISE(FAIL, 'interrupted'); END"); err != nil {
				t.Fatal(err)
			}
			jobs, err := e.Apply(p)
			if err == nil || len(jobs) != 1 {
				t.Fatalf("expected interrupted rename: %v %v", jobs, err)
			}
			target := filepath.Join(e.Source, "01 First Song.flac")
			requireAbsent(t, first)
			requireAbsent(t, target)
			if _, err = e.store.db.Exec("DROP TRIGGER interrupt_transition"); err != nil {
				t.Fatal(err)
			}
			if err = e.Close(); err != nil {
				t.Fatal(err)
			}
			restarted, err := New(e.Options)
			if err != nil {
				t.Fatal(err)
			}
			defer restarted.Close()
			if retry == "startup scan" {
				if err = restarted.RecoverRenames(); err != nil {
					t.Fatal(err)
				}
			} else {
				got, err := restarted.Apply(p)
				if err != nil || !reflect.DeepEqual(got, jobs) {
					t.Fatalf("retry did not finish the original job: %v %v", got, err)
				}
			}
			fresh, err := restarted.Scan()
			if err != nil || len(fresh.Recordings) != 1 || fresh.Recordings[0].Status != "completed" || !fresh.Recordings[0].RenameFiles {
				t.Fatalf("resumed review: %+v %v", fresh, err)
			}
			if _, err := restarted.Undo(jobs[0], true); err != nil {
				t.Fatal(err)
			}
			if checkedHash(t, first) != original {
				t.Fatal("undo did not recover the original file")
			}
			matches, err := filepath.Glob(filepath.Join(e.Source, catalog.ReservedFilePrefix+"*"))
			if err != nil || len(matches) != 0 {
				t.Fatalf("leftover stages or backups: %v %v", matches, err)
			}
		})
	}
}

func requireAbsent(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("expected %s to be absent: %v", path, err)
	}
}

func TestRenameCanSwapReviewedPaths(t *testing.T) {
	e, first := engineFixture(t, Write)
	left := filepath.Join(e.Source, "01 First Song.flac")
	right := filepath.Join(e.Source, "02 Second Song.flac")
	if err := os.Rename(first, left); err != nil {
		t.Fatal(err)
	}
	renameFixtureAudio(t, right, 2)
	oldLeft, err := media.Inspect(left)
	if err != nil {
		t.Fatal(err)
	}
	oldRight, err := media.Inspect(right)
	if err != nil {
		t.Fatal(err)
	}
	r := notesItem(t, e)
	r.RenameFiles = true
	r.Tracks[0].Number, r.Tracks[0].Title = 2, "Second Song"
	r.Tracks[1].Number, r.Tracks[1].Title = 1, "First Song"
	if err = e.SaveReview(r.ID, r); err != nil {
		t.Fatal(err)
	}
	jobs, err := e.Apply(fixturePlan(t, e))
	if err != nil || len(jobs) != 1 {
		t.Fatalf("apply: %v %v", jobs, err)
	}
	leftInfo, err := media.Inspect(left)
	if err != nil {
		t.Fatal(err)
	}
	rightInfo, err := media.Inspect(right)
	if err != nil {
		t.Fatal(err)
	}
	if leftInfo.AudioHash != oldRight.AudioHash || rightInfo.AudioHash != oldLeft.AudioHash {
		t.Fatal("tracks remained in their original files")
	}
	if _, err = e.Undo(jobs[0], true); err != nil {
		t.Fatal(err)
	}
	if checkedHash(t, left) != oldLeft.FileHash || checkedHash(t, right) != oldRight.FileHash {
		t.Fatal("undo did not restore the original files")
	}
}

func TestRenameAndApprovedNotesShareUndo(t *testing.T) {
	for _, mode := range []Mode{Write, Copy} {
		t.Run(string(mode), func(t *testing.T) {
			e, audio := engineFixture(t, mode)
			notes := filepath.Join(e.Source, "notes.txt")
			before, err := os.ReadFile(notes)
			if err != nil {
				t.Fatal(err)
			}
			if err = (WebBackend{E: e}).SaveShowNotesSignature(context.Background(), true); err != nil {
				t.Fatal(err)
			}
			r := notesItem(t, e)
			r.RenameFiles, r.AddNotesSignature = true, true
			if err = e.SaveReview(r.ID, r); err != nil {
				t.Fatal(err)
			}
			jobs, err := e.Apply(fixturePlan(t, e))
			if err != nil || len(jobs) != 1 {
				t.Fatalf("apply: %v %v", jobs, err)
			}
			targetNotes, err := e.destination(notes)
			if err != nil {
				t.Fatal(err)
			}
			want := append(bytes.Clone(before), notesSignature+"\n"...)
			checkNotesBytes(t, targetNotes, want)
			if mode == Copy {
				checkNotesBytes(t, notes, before)
				r = notesItem(t, e)
				r.AddNotesSignature = false
				r.Tracks[0].Title = "Another title"
				if err = e.SaveReview(r.ID, r); err != nil {
					t.Fatal(err)
				}
				if _, err = e.Apply(fixturePlan(t, e)); err != nil {
					t.Fatal(err)
				}
				checkNotesBytes(t, targetNotes, want)
				return
			}
			if _, err = e.Undo(jobs[0], true); err != nil {
				t.Fatal(err)
			}
			checkNotesBytes(t, notes, before)
			if _, err = os.Stat(audio); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestFilenameSanitizationMatchesPreview(t *testing.T) {
	for _, fixture := range []struct {
		number      int
		title, want string
	}{
		{1, "Uncle John's Band", "01 Uncle John's Band.flac"},
		{2, "Déjà Vu.", "02 Déjà Vu..flac"},
		{123, "  reprise / part 2: a?  ", "123 reprise _ part 2_ a_.flac"},
		{99, strings.Repeat("🎶", 70), "99 " + strings.Repeat("🎶", 61) + ".flac"},
	} {
		if got := renameFilename(fixture.number, fixture.title); got != fixture.want {
			t.Fatalf("unexpected name %q, want %q", got, fixture.want)
		}
	}
}

func TestRenameRetriesAfterPublishingOneTrack(t *testing.T) {
	e, first := engineFixture(t, Write)
	second := filepath.Join(e.Source, "t02.flac")
	renameFixtureAudio(t, second, 2)
	r := notesItem(t, e)
	r.Tracks[1].Title = "Second Song"
	r.RenameFiles = true
	if err := e.SaveReview(r.ID, r); err != nil {
		t.Fatal(err)
	}
	p := fixturePlan(t, e)
	target := filepath.Join(e.Source, "01 First Song.flac")
	e.strictFingerprint = func(path string) (catalog.Evidence, error) {
		if path == target {
			return catalog.Evidence{}, fmt.Errorf("simulated interruption after publishing track one")
		}
		return catalog.Fingerprint(path)
	}
	jobs, err := e.Apply(p)
	if err == nil || len(jobs) != 1 {
		t.Fatalf("interrupted rename: %v %v", jobs, err)
	}
	requireAbsent(t, first)
	requireAbsent(t, second)
	requireAbsent(t, filepath.Join(e.Source, "02 Second Song.flac"))
	st, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	e.strictFingerprint = nil
	if got, err := e.Apply(p); err != nil || !reflect.DeepEqual(got, jobs) {
		t.Fatalf("resume: %v %v", got, err)
	}
	final, err := os.Stat(target)
	if err != nil || !os.SameFile(st, final) {
		t.Fatalf("retry duplicated or rewrote a published track: %v", err)
	}
}

func TestCaseOnlyRenameUsesExactSpelling(t *testing.T) {
	e, first := engineFixture(t, Write)
	old := filepath.Join(e.Source, "01 FIRST SONG.flac")
	if err := os.Rename(first, old); err != nil {
		t.Fatal(err)
	}
	r := fixturePlan(t, e).Recordings[0]
	r.RenameFiles = true
	if err := e.SaveReview(r.ID, r); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Apply(fixturePlan(t, e)); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(e.Source)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.Name() == "01 First Song.flac" {
			return
		}
	}
	t.Fatal("requested capitalization was not applied")
}

func TestSavedRenameIsManual(t *testing.T) {
	e, first := engineFixture(t, Copy)
	r := fixturePlan(t, e).Recordings[0]
	r.RenameFiles = true
	if err := e.SaveReview(r.ID, r); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	finished := make(chan error, 1)
	go func() { finished <- e.Watch(ctx, true, time.Second, nil) }()
	defer func() {
		cancel()
		if err := <-finished; err != nil {
			t.Error(err)
		}
	}()
	// Wait past the first watcher tick after validation completed.
	deadline := time.After(5 * time.Second)
	for {
		status, _ := e.librarySnapshot()
		if status.Validated {
			break
		}
		select {
		case <-deadline:
			t.Fatal("watcher did not validate the recording")
		case <-time.After(10 * time.Millisecond):
		}
	}
	time.Sleep(1100 * time.Millisecond)
	requireAbsent(t, filepath.Join(e.Destination, "01 First Song.flac"))
	if _, err := os.Stat(first); err != nil {
		t.Fatal(err)
	}
}

func TestScopedApplyLeavesUnrelatedPendingRenameAlone(t *testing.T) {
	e, first := engineFixture(t, Write)
	r := fixturePlan(t, e).Recordings[0]
	r.RenameFiles = true
	if err := e.SaveReview(r.ID, r); err != nil {
		t.Fatal(err)
	}
	paused := fixturePlan(t, e)
	_, err := e.store.db.Exec("CREATE TRIGGER stop_rename BEFORE UPDATE OF plan ON rename_batches BEGIN SELECT RAISE(FAIL, 'interrupted'); END")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.Apply(paused); err == nil {
		t.Fatal("expected rename to pause")
	}
	requireAbsent(t, first)

	if _, err := e.store.db.Exec("DROP TRIGGER stop_rename"); err != nil {
		t.Fatal(err)
	}

	secondDir := filepath.Join(e.Source, "another-show")
	if err = os.Mkdir(secondDir, 0755); err != nil {
		t.Fatal(err)
	}
	second := filepath.Join(secondDir, "t01.flac")
	renameFixtureAudio(t, second, 2)
	notes, err := os.ReadFile(filepath.Join(e.Source, "notes.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(secondDir, "notes.txt"), notes, 0644); err != nil {
		t.Fatal(err)
	}
	e.strictFingerprint = func(path string) (catalog.Evidence, error) {
		if filepath.Dir(path) != secondDir {
			t.Errorf("scoped apply read an unrelated payload: %s", path)
		}
		return catalog.Fingerprint(path)
	}
	if jobs, err := e.Apply(fixturePlan(t, e)); err != nil || len(jobs) != 1 {
		t.Fatalf("unrelated interrupted rename blocked a scoped apply: %v, %v", jobs, err)
	}
	requireAbsent(t, filepath.Join(e.Source, "01 First Song.flac"))
}

func TestDefaultRenameWriteAndCopy(t *testing.T) {
	for _, mode := range []Mode{Write, Copy} {
		t.Run(string(mode), func(t *testing.T) {
			e, original := engineFixture(t, mode)
			e.KeepFilenames = false
			before, err := media.Inspect(original)
			if err != nil {
				t.Fatal(err)
			}
			p := fixturePlan(t, e)
			if !p.Recordings[0].RenameFiles || p.Recordings[0].Reviewed {
				t.Fatalf("unexpected default proposal: %+v", p.Recordings[0])
			}
			jobs, err := e.Apply(p)
			if err != nil || len(jobs) != 1 {
				t.Fatalf("default rename: %v %v", jobs, err)
			}
			root := e.Source
			if mode == Copy {
				root = e.Destination
				if checkedHash(t, original) != before.FileHash {
					t.Fatal("copy changed the source")
				}
			} else {
				requireAbsent(t, original)
			}
			target := filepath.Join(root, "01 First Song.flac")
			after, err := media.Inspect(target)
			if err != nil || after.AudioHash != before.AudioHash || after.Tags["TITLE"] != "First Song" {
				t.Fatalf("renamed audio: %+v %v", after, err)
			}
			fresh, err := e.Scan()
			if err != nil || len(fresh.Recordings) != 1 || fresh.Recordings[0].Status != "completed" || fresh.Recordings[0].Reviewed {
				t.Fatalf("completed automatic rename: %+v %v", fresh, err)
			}
			if _, err := e.Undo(jobs[0], true); err != nil {
				t.Fatal(err)
			}
			if mode == Write {
				requireAbsent(t, target)
				target = original
			}
			if checkedHash(t, target) != before.FileHash {
				t.Fatal("undo did not restore original metadata")
			}
		})
	}
}

func TestAutomaticRenameRetainsIdentityWhenTitleContainsTrackTokens(t *testing.T) {
	for _, mode := range []Mode{Write, Copy} {
		t.Run(string(mode), func(t *testing.T) {
			e, original := engineFixture(t, mode)
			e.KeepFilenames = false
			notes := "Artist: Band\nDate: 1970-01-20\nVenue: Hall\nCity: London\n01. t07 d9t09\n"
			if err := os.WriteFile(filepath.Join(e.Source, "notes.txt"), []byte(notes), 0644); err != nil {
				t.Fatal(err)
			}
			plan := fixturePlan(t, e)
			item := plan.Recordings[0]
			want := "d1t01 t07 d9t09.flac"
			if got := item.ProposedFilename(item.Tracks[0]); got != want {
				t.Fatalf("preview filename = %q, want %q", got, want)
			}
			if _, err := e.Apply(plan); err != nil {
				t.Fatal(err)
			}
			root := e.Source
			if mode == Copy {
				root = e.Destination
				checkedHash(t, original)
			} else {
				requireAbsent(t, original)
			}
			info, err := media.Inspect(filepath.Join(root, want))
			if err != nil || info.Tags["TRACKNUMBER"] != "1" || info.Tags["TITLE"] != "t07 d9t09" {
				t.Fatalf("renamed audio: %+v %v", info, err)
			}
			fresh, err := e.Scan()
			if err != nil || len(fresh.Recordings) != 1 || fresh.Recordings[0].Status != "completed" {
				t.Fatalf("rescan: %+v %v", fresh, err)
			}
		})
	}
}

func TestNewReviewRetainsIdentifierSafeFilenamePolicy(t *testing.T) {
	e, _ := engineFixture(t, Write)
	item := fixturePlan(t, e).Recordings[0]
	item.RenameFiles = true
	item.Tracks[0].Disc = 2
	item.Tracks[0].Title = "Manual Title"
	if err := e.SaveReview(item.ID, item); err != nil {
		t.Fatal(err)
	}
	plan := fixturePlan(t, e)
	saved := plan.Recordings[0]
	if got := saved.ProposedFilename(saved.Tracks[0]); got != "d2t01 Manual Title.flac" {
		t.Fatalf("saved review preview filename = %q", got)
	}
	if _, err := e.Apply(plan); err != nil {
		t.Fatal(err)
	}
	checkedHash(t, filepath.Join(e.Source, "d2t01 Manual Title.flac"))
}

func TestFrozenFilenamePolicyAndSavedOverride(t *testing.T) {
	t.Run("default-on plan applied with keep filenames", func(t *testing.T) {
		e, _ := engineFixture(t, Write)
		e.KeepFilenames = false
		p := fixturePlan(t, e)
		e.KeepFilenames = true
		if _, err := e.Apply(p); err != nil {
			t.Fatal(err)
		}
		checkedHash(t, filepath.Join(e.Source, "01 First Song.flac"))
	})
	t.Run("legacy plan applied with default-on", func(t *testing.T) {
		e, original := engineFixture(t, Write)
		p := fixturePlan(t, e)
		e.KeepFilenames = false
		if _, err := e.Apply(p); err != nil {
			t.Fatal(err)
		}
		checkedHash(t, original)
		requireAbsent(t, filepath.Join(e.Source, "01 First Song.flac"))
		if !fixturePlan(t, e).Recordings[0].RenameFiles {
			t.Fatal("the legacy plan should not change the default for later scans")
		}
	})
	t.Run("saved false overrides default-on", func(t *testing.T) {
		e, original := engineFixture(t, Write)
		item := fixturePlan(t, e).Recordings[0]
		if err := e.SaveReview(item.ID, item); err != nil {
			t.Fatal(err)
		}
		e.KeepFilenames = false
		p := fixturePlan(t, e)
		if p.Recordings[0].RenameFiles || !p.Recordings[0].Reviewed {
			t.Fatalf("lost saved filename choice: %+v", p.Recordings[0])
		}
		if _, err := e.Apply(p); err != nil {
			t.Fatal(err)
		}
		checkedHash(t, original)
		requireAbsent(t, filepath.Join(e.Source, "01 First Song.flac"))
	})
}

func TestDefaultRenameManifestRequiresReview(t *testing.T) {
	e, original := engineFixture(t, Write)
	e.KeepFilenames = false
	manifest := filepath.Join(e.Source, "release.ffp")
	if err := os.WriteFile(manifest, []byte("t01.flac:0123456789abcdef0123456789abcdef\n"), 0644); err != nil {
		t.Fatal(err)
	}
	before := checkedHash(t, manifest)
	p, err := e.Scan()
	if err != nil || len(p.Recordings) != 1 {
		t.Fatalf("scan: %+v %v", p, err)
	}
	item := p.Recordings[0]
	if item.Status != "needs-review" || !strings.Contains(strings.Join(item.ReviewReasons, "\n"), "checksum manifest release.ffp") {
		t.Fatalf("expected filename hazard in review: %+v", item)
	}
	item.RenameFiles = false
	if err := e.SaveReview(item.ID, item); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Apply(fixturePlan(t, e)); err != nil {
		t.Fatal(err)
	}
	checkedHash(t, original)
	if checkedHash(t, manifest) != before {
		t.Fatal("manifest changed")
	}
}

func TestDefaultRenameKeepsDiscIdentifiersAcrossStateDirectories(t *testing.T) {
	e, original := engineFixture(t, Write)
	e.KeepFilenames = false
	first := filepath.Join(e.Source, "d1t01.flac")
	if err := os.Rename(original, first); err != nil {
		t.Fatal(err)
	}
	second := filepath.Join(e.Source, "d2t01.flac")
	renameFixtureAudio(t, second, 2)
	notes := "Artist: Band\nDate: 1970-01-20\nVenue: Hall\nCity: London\nDisc 1\n01. First Song\nDisc 2\n01. Second Song\n"
	if err := os.WriteFile(filepath.Join(e.Source, "notes.txt"), []byte(notes), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Apply(fixturePlan(t, e)); err != nil {
		t.Fatal(err)
	}
	p, err := e.Scan()
	if err != nil || len(p.Recordings) != 1 || p.Recordings[0].Status != "completed" || p.Recordings[0].Reviewed || p.Recordings[0].Tracks[1].Disc != 2 {
		t.Fatalf("completion lost the validated disc mapping: %+v %v", p, err)
	}
	for _, mode := range []Mode{DryRun, Copy} {
		options := e.Options
		options.Mode = mode
		options.State = t.TempDir()
		other, err := New(options)
		if err != nil {
			t.Fatal(err)
		}
		defer other.Close()
		if err := other.OpenStorage(); err != nil {
			t.Fatal(err)
		}
		p := fixturePlan(t, other)
		if p.Recordings[0].Tracks[1].Disc != 2 || p.Recordings[0].Reviewed {
			t.Fatalf("%s lost the validated disc mapping: %+v", mode, p.Recordings[0])
		}
		if mode == Copy {
			if _, err := other.Apply(p); err != nil {
				t.Fatal(err)
			}
			info, err := media.Inspect(filepath.Join(other.Destination, "d2t01 Second Song.flac"))
			if err != nil || info.Tags["DISCNUMBER"] != "2" {
				t.Fatalf("copy lost the disc tag: %+v %v", info, err)
			}
		}
	}
}

func TestWatchAutomaticallyRenamesOtherRecordingsAfterCollision(t *testing.T) {
	e, original := engineFixture(t, Copy)
	e.KeepFilenames = false
	// Use a separate collection root with two recording folders.
	root := filepath.Dir(e.Source)
	music := filepath.Join(root, "music")
	if err := os.Mkdir(music, 0755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a-blocked", "b-ready"} {
		show := filepath.Join(music, name)
		if err := os.Mkdir(show, 0755); err != nil {
			t.Fatal(err)
		}
		for _, path := range []string{original, filepath.Join(e.Source, "notes.txt")} {
			if err := copyFile(path, filepath.Join(show, filepath.Base(path))); err != nil {
				t.Fatal(err)
			}
		}
	}
	e.Source = music
	blocked := filepath.Join(e.Destination, "a-blocked", "01 First Song.flac")
	if err := os.MkdirAll(filepath.Dir(blocked), 0755); err != nil {
		t.Fatal(err)
	}
	renameFixtureAudio(t, blocked, 47)
	before := checkedHash(t, blocked)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	collision, completed := false, false
	err := e.Watch(ctx, true, time.Millisecond, func(line string) {
		collision = collision || (strings.Contains(line, "a-blocked") && strings.Contains(line, "collision"))
		completed = completed || (strings.Contains(line, "b-ready") && strings.HasPrefix(line, "completed:"))
		if collision && completed {
			cancel()
		}
	})
	if err != nil || !collision || !completed {
		t.Fatalf("watcher did not isolate the collision: collision=%t completed=%t err=%v", collision, completed, err)
	}
	if checkedHash(t, blocked) != before {
		t.Fatal("watcher changed a colliding destination")
	}
	checkedHash(t, filepath.Join(e.Destination, "b-ready", "01 First Song.flac"))
	requireAbsent(t, filepath.Join(e.Destination, "a-blocked", "notes.txt"))

	p, err := e.Scan()
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range p.Recordings {
		if filepath.Base(item.Path) == "a-blocked" {
			item.RenameFiles = false
			if err := e.SaveReview(item.ID, item); err != nil {
				t.Fatal(err)
			}
		}
	}
	p, err = e.Scan()
	if err != nil {
		t.Fatal(err)
	}
	if jobs, err := e.Apply(p); err != nil || len(jobs) != 1 {
		t.Fatalf("copy with saved filename opt-out: %v %v", jobs, err)
	}
	checkedHash(t, filepath.Join(e.Destination, "a-blocked", "t01.flac"))
	if checkedHash(t, blocked) != before {
		t.Fatal("filename opt-out changed the unrelated destination")
	}
}

func TestAutomaticRenamePreservesAudioFilenameDateEvidence(t *testing.T) {
	for _, mode := range []Mode{Write, Copy} {
		t.Run(string(mode), func(t *testing.T) {
			e, first := engineFixture(t, mode)
			e.KeepFilenames = false
			e.ReviewAmbiguousDates = true
			dated := "Band1969-09-10t01.flac"
			if err := os.Rename(first, filepath.Join(e.Source, dated)); err != nil {
				t.Fatal(err)
			}
			renameFixtureAudio(t, filepath.Join(e.Source, "t02.flac"), 2)
			notes := "Artist: Band\nDate: 10/09/1969\nVenue: Hall\nCity: London\n01. First Song\n02. Second Song\n"
			if err := os.WriteFile(filepath.Join(e.Source, "notes.txt"), []byte(notes), 0644); err != nil {
				t.Fatal(err)
			}

			p := fixturePlan(t, e)
			item := p.Recordings[0]
			if item.Date != "1969-09-10" || !item.PreserveFilenameDate(item.Tracks[0]) ||
				item.ProposedFilename(item.Tracks[0]) != "" || item.ProposedFilename(item.Tracks[1]) != "02 Second Song.flac" {
				t.Fatalf("unexpected filename and date proposal: %+v", item)
			}
			if _, err := e.Apply(p); err != nil {
				t.Fatal(err)
			}

			root := e.Source
			if mode == Copy {
				root = e.Destination
			}
			requireAbsent(t, filepath.Join(root, "01 First Song.flac"))
			for _, path := range []string{dated, "02 Second Song.flac"} {
				info, err := media.Inspect(filepath.Join(root, path))
				if err != nil || info.Tags["DATE"] != "1969-09-10" {
					t.Fatalf("date tag for %s: %v %v", path, info.Tags, err)
				}
			}
			fresh, err := e.Scan()
			if err != nil || len(fresh.Recordings) != 1 || fresh.Recordings[0].Status != "completed" || fresh.Recordings[0].Date != item.Date {
				t.Fatalf("rescan lost date evidence or completion: %+v %v", fresh, err)
			}
		})
	}
}

func TestAutomaticRenameRespectsStricterDatePolicyOnRescan(t *testing.T) {
	e, _ := engineFixture(t, Write)
	e.KeepFilenames = false
	notes := "Artist: Band\nDate: 10/09/1969\nVenue: Hall\nCity: London\n01. First Song\n"
	if err := os.WriteFile(filepath.Join(e.Source, "notes.txt"), []byte(notes), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Apply(fixturePlan(t, e)); err != nil {
		t.Fatal(err)
	}
	WebBackend{E: e}.SetUSDates(false)
	p, err := e.Scan()
	if err != nil || len(p.Recordings) != 1 || p.Recordings[0].Status != "needs-review" ||
		!strings.Contains(strings.Join(p.Recordings[0].ReviewReasons, "\n"), "ambiguous numeric concert date") {
		t.Fatalf("automatic rename masked the stricter date policy: %+v %v", p, err)
	}
}

func TestWebSaveAndApplyKeepsIdentifierSafeFilenamePolicy(t *testing.T) {
	e, original := engineFixture(t, Write)
	e.KeepFilenames = false
	s := realWeb(t, e, true)
	_, page := s.recordingPage()
	for _, snippet := range []string{`name="filename_format" value="%n %t.%e"`, `name="rename_files" value="yes" checked`} {
		if !strings.Contains(page, snippet) {
			t.Fatalf("missing filename preview policy %q", snippet)
		}
	}
	form := renderedForm(t, page, "/apply")
	form.Set("track_title", "Song T03 reprise")
	form.Set("rename_files", "yes")
	preview := s.request(http.MethodPost, "/preview-filenames", form, http.StatusOK)
	if !strings.Contains(preview, "d1t01 Song T03 reprise.flac") {
		t.Fatalf("wrong filename preview: %s", preview)
	}
	form.Set("approve", "yes")
	s.request(http.MethodPost, "/apply", form, http.StatusSeeOther)
	requireAbsent(t, original)
	info, err := media.Inspect(filepath.Join(e.Source, "d1t01 Song T03 reprise.flac"))
	if err != nil || info.Tags["TITLE"] != "Song T03 reprise" || info.Tags["TRACKNUMBER"] != "1" {
		t.Fatalf("save and apply renamed a different track: %+v %v", info, err)
	}
}

func TestDefaultRenameKeepsCanonicallyEquivalentFilename(t *testing.T) {
	e, original := engineFixture(t, Write)
	e.KeepFilenames = false
	if err := os.Rename(original, filepath.Join(e.Source, "01 De\u0301ja\u0300 Vu.flac")); err != nil {
		t.Fatal(err)
	}
	notes := "Artist: Band\nDate: 1970-01-20\nVenue: Hall\nCity: London\n01. Déjà Vu\n"
	if err := os.WriteFile(filepath.Join(e.Source, "notes.txt"), []byte(notes), 0644); err != nil {
		t.Fatal(err)
	}
	p := fixturePlan(t, e)
	item := p.Recordings[0]
	track := item.Tracks[0]
	if name := item.ProposedFilename(track); name != "" {
		t.Fatalf("canonically equivalent filename proposed for %s: %s", track.Path, name)
	}
	if _, err := e.Apply(p); err != nil {
		t.Fatal(err)
	}
	fresh, err := e.Scan()
	if err != nil || len(fresh.Recordings) != 1 || fresh.Recordings[0].Status != "completed" ||
		fresh.Recordings[0].Tracks[0].Path != track.Path {
		t.Fatalf("renamed or failed to complete canonically equivalent file: %+v %v", fresh, err)
	}
}

func TestWebPreviewKeepsFilenameUsedForConcertDate(t *testing.T) {
	e, original := engineFixture(t, Write)
	e.KeepFilenames = false
	dated := filepath.Join(e.Source, "band1969-09-10t01.flac")
	if err := os.Rename(original, dated); err != nil {
		t.Fatal(err)
	}
	notes := "Artist: Band\nDate: 10/09/1969\nVenue: Hall\nCity: London\n01. First Song\n"
	if err := os.WriteFile(filepath.Join(e.Source, "notes.txt"), []byte(notes), 0644); err != nil {
		t.Fatal(err)
	}
	s := realWeb(t, e, true)
	_, page := s.recordingPage()
	if !strings.Contains(page, `data-preserve-filename-date="true"`) {
		t.Fatal("preview omitted the filename date evidence")
	}
	form := renderedForm(t, page, "/apply")
	form.Set("approve", "yes")
	form.Set("rename_files", "yes")
	s.request(http.MethodPost, "/apply", form, http.StatusSeeOther)
	info, err := media.Inspect(dated)
	if err != nil || info.Tags["DATE"] != "1969-09-10" {
		t.Fatalf("apply did not preserve the corroborating filename: %+v %v", info, err)
	}
	requireAbsent(t, filepath.Join(e.Source, "01 First Song.flac"))
}

func TestCustomFilenamesRoundTripAndKeepPlanFormat(t *testing.T) {
	for _, mode := range []Mode{Write, Copy} {
		t.Run(string(mode), func(t *testing.T) {
			e, original := engineFixture(t, mode)
			originalHash := checkedHash(t, original)
			sourceManifest, originalManifest := writeRenameManifest(t, original, "checksums.md5", "%x *%s\n")
			e.KeepFilenames = false
			e.filenameFormat.Store("%d - %n - %t.%e")
			plan := fixturePlan(t, e)
			item := plan.Recordings[0]
			const expected = "1970-01-20 - t01 - First Song.flac"
			if got := item.ProposedFilename(item.Tracks[0]); got != expected {
				t.Fatalf("proposed filename = %q, want %q", got, expected)
			}
			e.filenameFormat.Store("%n %t.%e")
			jobs, err := e.Apply(plan)
			if err != nil || len(jobs) != 1 {
				t.Fatalf("apply frozen format: %v %v", jobs, err)
			}
			dir := e.Source
			if mode == Copy {
				dir = e.Destination
			}
			target := filepath.Join(dir, expected)
			if !catalog.MatchesFileNumber(target, 1, 1) {
				t.Fatal("renamed track cannot be rediscovered")
			}
			tagged, err := media.Inspect(target)
			if err != nil || tagged.Tags["TITLE"] != "First Song" {
				t.Fatalf("renamed track metadata: %+v %v", tagged, err)
			}
			published, err := os.ReadFile(target)
			if err != nil {
				t.Fatal(err)
			}
			manifest, err := os.ReadFile(filepath.Join(dir, filepath.Base(sourceManifest)))
			wantManifest := fmt.Sprintf("%x *%s\n", md5.Sum(published), expected)
			if err != nil || string(manifest) != wantManifest {
				t.Fatalf("updated checksum reference = %q, want %q: %v", manifest, wantManifest, err)
			}
			if _, err := e.Undo(jobs[0], true); err != nil {
				t.Fatal(err)
			}
			if got := checkedHash(t, original); got != originalHash {
				t.Fatalf("original hash after undo = %s, want %s", got, originalHash)
			}
			restored, err := os.ReadFile(sourceManifest)
			if err != nil || !bytes.Equal(restored, originalManifest) {
				t.Fatalf("source checksum reference after undo = %q, want %q: %v", restored, originalManifest, err)
			}
			if mode == Write {
				requireAbsent(t, target)
			}
		})
	}
}

func TestCustomFilenameUsesDiscIdentifierAndRefusesMissingDate(t *testing.T) {
	item := Item{
		Recording:           catalog.Recording{RenameFiles: true, Album: "Hall", Date: "1970"},
		FilenameFormat:      "%a - %n - %t.%e",
		IdentifierSafeNames: true,
	}
	track := catalog.Track{Path: filepath.Join("flat", "d2t03.flac"), Title: "Song", Disc: 2, Number: 3}
	item.Tracks = []catalog.Track{track}
	if err := item.validateFilenameFormat(); err != nil {
		t.Fatal(err)
	}
	if got := item.ProposedFilename(track); got != "Hall - d2t03 - Song.flac" {
		t.Fatalf("proposed filename = %q", got)
	}
	item.FilenameFormat = "%d - %n - %t.%e"
	item.Date = ""
	if err := item.validateFilenameFormat(); err == nil || !strings.Contains(err.Error(), "enter a concert date") {
		t.Fatalf("missing date: %v", err)
	}
	item.Tracks[0].Skip = true
	if err := item.validateFilenameFormat(); err != nil {
		t.Fatalf("format should leave skipped tracks untouched: %v", err)
	}
}

func TestCustomFilenameRetainsFlatContinuousSetMapping(t *testing.T) {
	e, original := engineFixture(t, Write)
	if err := os.Rename(original, filepath.Join(e.Source, "01.flac")); err != nil {
		t.Fatal(err)
	}
	for i := 2; i <= 4; i++ {
		renameFixtureAudio(t, filepath.Join(e.Source, fmt.Sprintf("%02d.flac", i)), byte(i))
	}
	notes := "Artist: Band\nDate: 1970-01-20\nVenue: Hall\nCity: London\nSet One\n01. First\n02. Second\nSet Two\n03. Third\n04. Last\n"
	if err := os.WriteFile(filepath.Join(e.Source, "notes.txt"), []byte(notes), 0644); err != nil {
		t.Fatal(err)
	}
	e.KeepFilenames = false
	const conflictingFormat = "02 - %n %t.%e"
	plan := fixturePlan(t, e)
	item := &plan.Recordings[0]
	if !item.ContinuousSetNumbering {
		t.Fatal("expected the original filenames to reconcile continuous sets")
	}
	e.filenameFormat.Store(conflictingFormat)
	blocked, err := e.Scan()
	if err != nil || len(blocked.Recordings) != 1 || blocked.Recordings[0].Status != "needs-review" ||
		!strings.Contains(strings.Join(blocked.Recordings[0].ReviewReasons, "\n"), "would break continuous set numbering") {
		t.Fatalf("scan accepted a conflicting numeric prefix: %+v %v", blocked, err)
	}
	item.FilenameFormat = conflictingFormat
	item.ContinuousSetNumbering = false // Apply must derive this from the source.
	if jobs, err := e.Apply(plan); err == nil || !strings.Contains(err.Error(), "would break continuous set numbering") || len(jobs) != 0 {
		t.Fatalf("apply accepted a conflicting numeric prefix: %v %v", jobs, err)
	}
	for _, format := range []string{"%D %t.%e", "%s %t.%e", "%d%s %t.%e"} {
		e.filenameFormat.Store(format)
		blocked, err := e.Scan()
		if err != nil || len(blocked.Recordings) != 1 || blocked.Recordings[0].Status != "needs-review" ||
			!strings.Contains(strings.Join(blocked.Recordings[0].ReviewReasons, "\n"), "use %n for recordings with continuous set numbering") {
			t.Fatalf("scan accepted explicit identifiers for format %q: %+v %v", format, blocked, err)
		}
		if got := blocked.Recordings[0].ProposedFilename(blocked.Recordings[0].Tracks[0]); got != "" {
			t.Fatalf("proposed explicit identifier for continuously numbered track: %q", got)
		}
	}
	e.filenameFormat.Store("%a - %n %t.%e")
	if _, err := e.Apply(fixturePlan(t, e)); err != nil {
		t.Fatal(err)
	}

	// Discover directly from the new basenames without using saved completion.
	recording, err := catalog.ScanRecording(e.Source, e.Source)
	if err != nil || recording.Status != "ready" || len(recording.Tracks) != 4 {
		t.Fatalf("rescan of renamed continuous sets: %+v %v", recording, err)
	}
	for i, track := range recording.Tracks {
		want := fmt.Sprintf("1970-01-20 - Hall, London - t%02d %s.flac", i+1, track.Title)
		if track.Disc != 1 || track.Number != i+1 || filepath.Base(track.Path) != want {
			t.Fatalf("rescanned track %d: %+v, expected %s", i+1, track, want)
		}
	}
}

func TestDefaultRenamePreservesContinuousNotesWithCompactSetFilenames(t *testing.T) {
	e, original := engineFixture(t, Write)
	if err := os.Remove(original); err != nil {
		t.Fatal(err)
	}
	e.KeepFilenames = false
	e.filenameFormat.Store(filenameformat.Default)
	audio, err := os.ReadFile(filepath.Join("..", "..", "tests", "testdata", "tone.flac"))
	if err != nil {
		t.Fatal(err)
	}
	tracks := []struct {
		original string
		renamed  string
		disc     int
		number   int
		title    string
	}{
		{"set 101.flac", "d1t01 Opening.flac", 1, 1, "Opening"},
		{"set 102.flac", "d1t02 Second.flac", 1, 2, "Second"},
		{"set 201.flac", "d2t01 Interlude.flac", 2, 1, "Interlude"},
		{"set 202.flac", "d2t02 Fourth.flac", 2, 2, "Fourth"},
		{"set 301.flac", "d3t01 Finale.flac", 3, 1, "Finale"},
	}
	for _, track := range tracks {
		if err := os.WriteFile(filepath.Join(e.Source, track.original), audio, 0644); err != nil {
			t.Fatal(err)
		}
	}
	const notes = "Artist: Band\nDate: 1985-05-04\nVenue: Hall\nCity: London\n" +
		"Set I\n01. Opening\n02. Second\nSet II\n03. Interlude\n04. Fourth\nSet III\n05. Finale\n"
	if err := os.WriteFile(filepath.Join(e.Source, "notes.txt"), []byte(notes), 0644); err != nil {
		t.Fatal(err)
	}
	plan := fixturePlan(t, e)
	item := plan.Recordings[0]
	if len(item.Tracks) != len(tracks) {
		t.Fatalf("planned tracks = %+v", item.Tracks)
	}
	for i, track := range item.Tracks {
		want := tracks[i]
		if filepath.Base(track.Path) != want.original || track.Disc != want.disc || track.Number != want.number || track.Title != want.title {
			t.Fatalf("planned track %d = %+v, want %s for %s", i+1, track, want.title, want.original)
		}
	}
	if _, err := e.Apply(plan); err != nil {
		t.Fatal(err)
	}

	// Read current files and notes directly so completion state cannot hide a failed rediscovery.
	recording, err := catalog.ScanRecording(e.Source, e.Source)
	if err != nil || recording.Status != "ready" || len(recording.Tracks) != len(tracks) {
		t.Fatalf("rescan of renamed continuous sets: %+v, %v", recording, err)
	}
	for i, track := range recording.Tracks {
		want := tracks[i]
		if filepath.Base(track.Path) != want.renamed || track.Disc != want.disc || track.Number != want.number || track.Title != want.title {
			t.Fatalf("rescanned track %d = %+v, want %s", i+1, track, want.renamed)
		}
		requireAbsent(t, filepath.Join(e.Source, want.original))
	}
}

func TestRenameCompletionWaitsForCleanupAndWatcherRetries(t *testing.T) {
	t.Run("current journal", func(t *testing.T) {
		testRenameCompletionWaitsForCleanupAndWatcherRetries(t, false)
	})
	t.Run("legacy journal", func(t *testing.T) {
		testRenameCompletionWaitsForCleanupAndWatcherRetries(t, true)
	})
}

func testRenameCompletionWaitsForCleanupAndWatcherRetries(t *testing.T, legacy bool) {
	e, first := engineFixture(t, Write)
	original, err := os.ReadFile(first)
	if err != nil {
		t.Fatal(err)
	}
	item := fixturePlan(t, e).Recordings[0]
	item.RenameFiles = true
	if err := e.SaveReview(item.ID, item); err != nil {
		t.Fatal(err)
	}
	plan := fixturePlan(t, e)
	if _, err := e.store.db.Exec("CREATE TRIGGER pause_cleanup BEFORE DELETE ON rename_batches BEGIN SELECT RAISE(FAIL, 'cleanup interrupted'); END"); err != nil {
		t.Fatal(err)
	}
	jobs, err := e.Apply(plan)
	if err == nil || len(jobs) != 1 || !strings.Contains(err.Error(), "cleanup interrupted") {
		t.Fatalf("expected interrupted cleanup: %v, %v", jobs, err)
	}
	requireAbsent(t, first)
	target := filepath.Join(e.Source, "01 First Song.flac")
	published := checkedHash(t, target)
	var legacyBackup string
	if legacy {
		batches, err := e.store.pendingRenames(e.Source, e.Destination, e.Mode, jobs[0])
		if err != nil || len(batches) != 1 {
			t.Fatalf("expected one journaled batch: %v, %v", batches, err)
		}
		batch := batches[0]
		for _, output := range batch.Outputs {
			if output.Prior == first {
				legacyBackup = output.Backup
				break
			}
		}
		if legacyBackup == "" {
			t.Fatal("batch has no journaled audio backup")
		}
		if err := os.WriteFile(legacyBackup, original, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := e.store.db.Exec("INSERT INTO completions VALUES(?,?)", e.completionKey(item.ID), batch.CompletionEvidence); err != nil {
			t.Fatal(err)
		}
		batch.CompletionEvidence = ""
		if err := e.store.updateRename(&batch); err != nil {
			t.Fatal(err)
		}
		if err := e.store.jobStatus(jobs[0], "completed"); err != nil {
			t.Fatal(err)
		}
	}
	history, err := e.store.History()
	if err != nil || len(history) != 1 || history[0].Status != "running" {
		t.Fatalf("history before cleanup completes: %v, %v", history, err)
	}
	if !legacy {
		var count int
		if err := e.store.db.QueryRow("SELECT count(*) FROM completions WHERE id=?", e.completionKey(item.ID)).Scan(&count); err != nil || count != 0 {
			t.Fatalf("completion was published before cleanup completed: %d, %v", count, err)
		}
	}
	pending, err := e.Scan()
	if err != nil || len(pending.Recordings) != 1 || pending.Recordings[0].Status != "waiting" {
		t.Fatalf("recording while cleanup is pending: %+v, %v", pending, err)
	}

	restart := e.Options
	restart.Destination = filepath.Join(t.TempDir(), "different saved copy folder")
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	e, err = New(restart)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	watchDone := make(chan error, 1)
	go func() {
		watchDone <- e.Watch(ctx, false, 100*time.Millisecond, func(line string) {
			if strings.Contains(line, "cleanup interrupted") {
				if _, err := e.store.db.Exec("DROP TRIGGER IF EXISTS pause_cleanup"); err != nil {
					t.Error(err)
					cancel()
				}
			}
		})
	}()
	defer func() {
		cancel()
		if err := <-watchDone; err != nil {
			t.Error(err)
		}
	}()
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	for {
		history, err := (WebBackend{E: e}).History(ctx)
		if err != nil || len(history) != 1 {
			t.Fatalf("history during recovery: %v, %v", history, err)
		}
		if history[0].Status == "completed" {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("watcher did not retry pending cleanup")
		case <-tick.C:
		}
	}

	finished, err := e.Scan()
	if err != nil || len(finished.Recordings) != 1 || finished.Recordings[0].Status != "completed" {
		t.Fatalf("recording after cleanup completes: %+v, %v", finished, err)
	}
	if checkedHash(t, target) != published {
		t.Fatal("cleanup retry changed the published file")
	}
	if legacyBackup != "" {
		requireAbsent(t, legacyBackup)
	}
}

func TestIncompleteFilenameMarkers(t *testing.T) {
	for title, want := range map[string]string{
		"Opening///":             "Opening (incomplete)",
		"//Opening":              "Opening (incomplete)",
		"Re//prise":              "Reprise (incomplete)",
		"Finale //":              "Finale (incomplete)",
		"//One // Two//":         "One Two (incomplete)",
		"//Reprise (Incomplete)": "Reprise (Incomplete)",
		"//":                     "(incomplete)",
		"One / Two":              "One / Two",
	} {
		if got := filenameTitle(title); got != want {
			t.Errorf("filenameTitle(%q) = %q, want %q", title, got, want)
		}
	}
}

func TestIncompleteFilenamePreviewAndApply(t *testing.T) {
	for _, mode := range []Mode{Write, Copy} {
		t.Run(string(mode), func(t *testing.T) {
			e, audio, _ := fingerprintRecording(t, mode)
			e.KeepFilenames = false
			title := "Re//prise"
			want := "01 Reprise (incomplete).flac"
			if mode == Copy {
				e.filenameFormat.Store("%s %t.%e")
				title = "Re//prise -> Finale >"
				want = "s1t01 Reprise } Finale } (incomplete).flac"
			}
			notes := []byte("Artist: Band\nDate: 1970-01-20\nVenue: Hall\nCity: London\n01. " + title + "\n")
			if err := os.WriteFile(filepath.Join(e.Source, "notes.txt"), notes, 0644); err != nil {
				t.Fatal(err)
			}
			original := checkedHash(t, audio)
			s := realWeb(t, e, true)
			_, page := s.recordingPage()
			form := renderedForm(t, page, "/review")
			form.Set("rename_files", "yes")
			if got := s.request(http.MethodPost, "/preview-filenames", form, http.StatusOK); strings.TrimSpace(got) != `["`+want+`"]` {
				t.Fatalf("preview %q, want %q", got, want)
			}
			s.request(http.MethodPost, "/review", form, http.StatusSeeOther)
			p := fixturePlan(t, e)
			item := p.Recordings[0]
			if got := item.ProposedFilename(item.Tracks[0]); got != want {
				t.Fatalf("proposal %q, want %q", got, want)
			}
			jobs, err := e.Apply(p)
			if err != nil || len(jobs) != 1 {
				t.Fatalf("apply: %v %v", jobs, err)
			}
			dest := e.Source
			if mode == Copy {
				dest = e.Destination
			}
			target := filepath.Join(dest, want)
			info, err := media.Inspect(target)
			if err != nil || info.Tags["TITLE"] != title {
				t.Fatalf("metadata: %+v %v", info, err)
			}
			checkNotesBytes(t, filepath.Join(dest, "notes.txt"), notes)
			checkNotesBytes(t, item.FFP.Target, []byte(want+":"+toneFingerprint+"\n"))
			if _, err = e.Undo(jobs[0], true); err != nil {
				t.Fatal(err)
			}
			if checkedHash(t, audio) != original {
				t.Fatal("original track changed after undo")
			}
		})
	}
}

func TestIncompleteFilenameLegacyApproval(t *testing.T) {
	e, _ := engineFixture(t, Write)
	e.KeepFilenames = false
	if err := e.OpenStorage(); err != nil {
		t.Fatal(err)
	}
	item := fixturePlan(t, e).Recordings[0]
	item.MarkIncompleteTitles = false
	item.Tracks[0].Title = "//Opening"
	item.Reviewed = true
	if item.ProposedFilename(item.Tracks[0]) != "01 __Opening.flac" {
		t.Fatal("legacy plan changed")
	}
	if err := e.store.saveReview(item.ID, evidence(item.Recording), item); err != nil {
		t.Fatal(err)
	}
	p, err := e.Scan()
	if err != nil {
		t.Fatal(err)
	}
	draft := p.Recordings[0]
	if draft.Status != "needs-review" || draft.Reviewed || draft.ProposedFilename(draft.Tracks[0]) != "01 Opening (incomplete).flac" {
		t.Fatalf("prior approval was not reopened: %+v", draft)
	}
	if err := e.SaveReview(item.ID, draft); err != nil {
		t.Fatal(err)
	}
	if !fixturePlan(t, e).Recordings[0].Reviewed {
		t.Fatal("new review missing")
	}
}

func TestSegueFilenameMarkers(t *testing.T) {
	e, _ := engineFixture(t, DryRun)
	e.KeepFilenames = false
	item := fixturePlan(t, e).Recordings[0]
	track := item.Tracks[0]
	for title, want := range map[string]string{
		"Opening >":            "Opening }",
		"Opening->":            "Opening}",
		"Opening>Reprise":      "Opening}Reprise",
		"Opening -> Reprise >": "Opening } Reprise }",
		"//Opening->Reprise >": "Opening}Reprise } (incomplete)",
		"A-B / C < D?":         "A-B and C _ D_",
		"Song*#@":              "Song",
		"Song * # @":           "Song",
		"Song@# > Reprise*//":  "Song } Reprise (incomplete)",
		"Song#-> Reprise// @":  "Song} Reprise (incomplete)",
		"Song//**":             "Song (incomplete)",
		"Song #2":              "Song #2",
		"A@B / C#D * E":        "A@B and C#D _ E",
		"->":                   "}",
		">":                    "}",
	} {
		track.Title = title
		if got := item.ProposedFilename(track); got != "01 "+want+".flac" {
			t.Errorf("title %q: got %q, want %q", title, got, want)
		}
	}
	item.Album = "Album / Other -> Live#"
	item.FilenameFormat = "%s %a - %t.%e"
	track.Title = "One/Two -> Three@"
	if got := item.ProposedFilename(track); got != "s1t01 Album _ Other -_ Live# - One and Two } Three.flac" {
		t.Errorf("custom filename %q", got)
	}
}

func TestSegueFilenameLegacyApproval(t *testing.T) {
	e, _, _ := fingerprintRecording(t, Write)
	e.KeepFilenames = false
	item := fixturePlan(t, e).Recordings[0]
	item.MarkSegueTitles = false
	if item.titleFilenamesChanged() {
		t.Fatal("unrelated old approval would reopen")
	}
	item.Tracks[0].Title = "//Opening -> Reprise >"
	item.Reviewed = true
	if got := item.ProposedFilename(item.Tracks[0]); got != "01 Opening -_ Reprise _ (incomplete).flac" {
		t.Fatalf("old plan output changed: %q", got)
	}
	if err := e.store.saveReview(item.ID, evidence(item.Recording), item); err != nil {
		t.Fatal(err)
	}
	p, err := e.Scan()
	if err != nil {
		t.Fatal(err)
	}
	draft := p.Recordings[0]
	const want = "01 Opening } Reprise } (incomplete).flac"
	if draft.Status != "needs-review" || draft.Reviewed || draft.ProposedFilename(draft.Tracks[0]) != want {
		t.Fatalf("prior approval was not reopened: %+v", draft)
	}
	if err := e.SaveReview(item.ID, draft); err != nil {
		t.Fatal(err)
	}
	approved := fixturePlan(t, e)
	if _, err := e.Apply(approved); err != nil {
		t.Fatal(err)
	}
	info, err := media.Inspect(filepath.Join(e.Source, want))
	if err != nil || info.Tags["TITLE"] != item.Tracks[0].Title {
		t.Fatalf("wrong title: %+v %v", info, err)
	}
	checkNotesBytes(t, approved.Recordings[0].FFP.Target, []byte(want+":"+toneFingerprint+"\n"))
}

func TestFilenameCleanupReopensChangedApproval(t *testing.T) {
	e, _, _ := fingerprintRecording(t, Write)
	e.KeepFilenames = false
	item := fixturePlan(t, e).Recordings[0]
	item.CleanFilenameTitles = false
	item.Reviewed = true
	item.Tracks[0].Title = "Opening #2"
	if item.titleFilenamesChanged() {
		t.Fatal("unchanged filename would reopen")
	}
	item.Tracks[0].Title = "Opening / Reprise#@"
	if got := item.ProposedFilename(item.Tracks[0]); got != "01 Opening _ Reprise#@.flac" {
		t.Fatalf("old plan output changed: %q", got)
	}
	if err := e.store.saveReview(item.ID, evidence(item.Recording), item); err != nil {
		t.Fatal(err)
	}
	plan, err := e.Scan()
	if err != nil || len(plan.Recordings) != 1 {
		t.Fatalf("scan: %+v %v", plan, err)
	}
	draft := plan.Recordings[0]
	const want = "01 Opening and Reprise.flac"
	if draft.Status != "needs-review" || draft.Reviewed || draft.ProposedFilename(draft.Tracks[0]) != want {
		t.Fatalf("prior approval was not reopened: %+v", draft)
	}
}
