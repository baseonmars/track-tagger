package app

import (
	"bytes"
	"crypto/md5"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAssessMD5ChecksExactTagChangeAndOriginalChecksum(t *testing.T) {
	e, audio := engineFixture(t, Write)
	e.DisableAutomaticChecksums = true
	original, err := os.ReadFile(audio)
	if err != nil {
		t.Fatal(err)
	}
	sum := fmt.Sprintf("%x", md5.Sum(original))
	for name, contents := range map[string]string{
		"all.md5":           "; recording\r\n" + sum + " *t01.flac\r\n",
		"bsd.md5":           "MD5 (t01.flac) = " + sum,
		"mixed.md5":         sum + "  t01.flac\n" + sum + "  notes.txt",
		"already-stale.md5": "12345678901234567890123456789012 *t01.flac",
		"unknown.md5":       sum + "  t01.flac\nnot a checksum",
		"audio.ffp":         "t01.flac:" + sum,
	} {
		if err = os.WriteFile(filepath.Join(e.Source, name), []byte(contents), 0644); err != nil {
			t.Fatal(err)
		}
	}
	p := fixturePlan(t, e)
	verify := func(item Item, wantAffected bool) {
		t.Helper()
		decisions, err := assessMD5(item)
		if err != nil {
			t.Fatal(err)
		}
		if len(decisions) != 5 {
			t.Fatalf("expected five whole-file manifests, got %+v", decisions)
		}
		for _, d := range decisions {
			name := filepath.Base(d.Path)
			want := wantAffected && (name == "all.md5" || name == "bsd.md5" || name == "already-stale.md5")
			if d.Remove != want || d.Stale != (want && name == "already-stale.md5") || d.Reason == "" {
				t.Fatalf("%s: %+v", name, d)
			}
		}
	}
	verify(p.Recordings[0], true)
	alreadyTagged(t, audio, p.Recordings[0].Tracks[0].Tags, "")
	current, err := os.ReadFile(audio)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(e.Source, "all.md5"), []byte(fmt.Sprintf("%x *t01.flac", md5.Sum(current))), 0644); err != nil {
		t.Fatal(err)
	}
	verify(fixturePlan(t, e).Recordings[0], false)
}

func TestMD5CleanupApplyAndUndo(t *testing.T) {
	for _, mode := range []Mode{Write, Copy} {
		t.Run(string(mode), func(t *testing.T) {
			e, audio := engineFixture(t, mode)
			e.DisableAutomaticChecksums = true
			source, err := os.ReadFile(audio)
			if err != nil {
				t.Fatal(err)
			}
			stale := filepath.Join(e.Source, "stale.md5")
			staleChecksum := []byte("0123456789abcdef0123456789abcdef *t01.flac\r\n")
			if err := os.WriteFile(stale, staleChecksum, 0644); err != nil {
				t.Fatal(err)
			}
			manifest := filepath.Join(e.Source, "show.md5")
			checksum := []byte(fmt.Sprintf("%x *t01.flac\r\n", md5.Sum(source)))
			if err = os.WriteFile(manifest, checksum, 0640); err != nil {
				t.Fatal(err)
			}
			notes := filepath.Join(e.Source, "notes.txt")
			prior, err := os.ReadFile(notes)
			if err != nil {
				t.Fatal(err)
			}
			ffp := filepath.Join(e.Source, "show.ffp")
			fingerprint := []byte("t01.flac:00000000000000000000000000000000")
			if err = os.WriteFile(ffp, fingerprint, 0644); err != nil {
				t.Fatal(err)
			}
			p := fixturePlan(t, e)
			item := &p.Recordings[0]
			item.CleanupMD5 = true
			if err = e.SaveReview(item.ID, *item); err != nil {
				t.Fatal(err)
			}
			// Saving a review must leave every source checksum valid.
			assertBytes := func(path string, want []byte) {
				t.Helper()
				got, x := os.ReadFile(path)
				if x != nil || !bytes.Equal(got, want) {
					t.Fatalf("%s: unexpected contents or error %v", path, x)
				}
			}
			assertBytes(manifest, checksum)
			assertBytes(notes, prior)
			assertBytes(audio, source)
			jobs, err := e.Apply(fixturePlan(t, e))
			if err != nil || len(jobs) != 1 {
				t.Fatalf("apply: %v, %v", jobs, err)
			}
			output := func(src string) string {
				t.Helper()
				d, x := e.destination(src)
				if x != nil {
					t.Fatal(x)
				}
				return d
			}
			if _, err = os.Lstat(output(manifest)); !os.IsNotExist(err) {
				t.Fatalf("removed output: %v", err)
			}
			requireAbsent(t, output(stale))
			assertBytes(output(ffp), fingerprint)
			want := append(bytes.Clone(prior), []byte("Removed show.md5 after tagging changed the file checksums.\nRemoved stale.md5 because it already contained a mismatched file checksum.\n")...)
			assertBytes(output(notes), want)
			history, err := e.store.History()
			if err != nil || !strings.Contains(history[0].Summary, "Removed stale.md5 because it already contained a mismatched file checksum.") {
				t.Fatalf("history: %+v, %v", history, err)
			}
			if mode == Copy {
				assertBytes(manifest, checksum)
				assertBytes(audio, source)
				assertBytes(notes, prior)
			}
			scan, err := e.Scan()
			if err != nil || scan.Recordings[0].Status != "completed" {
				t.Fatalf("post-apply status %s: %v", scan.Recordings[0].Status, err)
			}
			if err = os.WriteFile(output(manifest), []byte("external replacement"), 0644); err != nil {
				t.Fatal(err)
			}
			if _, err = e.Undo(jobs[0], true); err == nil {
				t.Fatal("recreated manifest must block Undo")
			}
			assertBytes(output(notes), want)
			if err = os.Remove(output(manifest)); err != nil {
				t.Fatal(err)
			}
			if _, err = e.Undo(jobs[0], true); err != nil {
				t.Fatal(err)
			}
			assertBytes(output(notes), prior)
			assertBytes(output(manifest), checksum)
			assertBytes(output(stale), staleChecksum)
			assertBytes(output(audio), source)
		})
	}
}

func TestInterruptedMD5RemovalRestoresJournaledManifest(t *testing.T) {
	e, _ := engineFixture(t, Write)
	path := filepath.Join(e.Source, "checksums.md5")
	data := []byte("; original manifest bytes\r\n")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := e.OpenStorage(); err != nil {
		t.Fatal(err)
	}
	job, err := e.store.newJob("recording", "Approved MD5 cleanup for checksums.md5.")
	if err != nil {
		t.Fatal(err)
	}
	hash := hashBytes(data)
	_, err = e.store.journal(FileJournal{JobID: job, Source: path, Target: path, BeforeHash: hash, SourceHash: hash, Metadata: data, Mode: 0600, Companion: true})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	restored, err := NewHistory(e.State, Write)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	if _, err = restored.Undo(job, true); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("interrupted manifest restoration: %q %v", got, err)
	}
}

func TestCleanupRequiresSafeNotesBeforeTagging(t *testing.T) {
	e, audio := engineFixture(t, Write)
	prior, err := os.ReadFile(audio)
	if err != nil {
		t.Fatal(err)
	}
	manifest := filepath.Join(e.Source, "show.md5")
	sum := []byte(fmt.Sprintf("%x *t01.flac", md5.Sum(prior)))
	if err = os.WriteFile(manifest, sum, 0644); err != nil {
		t.Fatal(err)
	}
	extra := filepath.Join(e.Source, "credits.txt")
	if err = os.WriteFile(extra, []byte("Credits: synthetic tape\r\n"), 0644); err != nil {
		t.Fatal(err)
	}
	plan, err := e.Scan()
	if err != nil {
		t.Fatal(err)
	}
	item := &plan.Recordings[0]
	item.Reviewed, item.CleanupMD5, item.Status = true, true, "ready"
	if _, err = e.Apply(plan); err == nil || !strings.Contains(err.Error(), "Choose which show-notes file") {
		t.Fatalf("expected notes target error, got %v", err)
	}
	for path, original := range map[string][]byte{audio: prior, manifest: sum} {
		got, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(got, original) {
			t.Fatal(path, err)
		}
	}
	item.NotesTarget = extra
	if _, err = e.Apply(plan); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(extra)
	if err != nil || !strings.Contains(string(got), "Removed show.md5") {
		t.Fatal(string(got), err)
	}
}

func TestReviewMD5CleanupDefault(t *testing.T) {
	for _, tc := range []struct{ hasManifest, automatic bool }{
		{hasManifest: true, automatic: true},
		{hasManifest: true, automatic: false},
		{hasManifest: false, automatic: true},
	} {
		hasManifest := tc.hasManifest
		t.Run(fmt.Sprintf("manifest=%t automatic=%t", hasManifest, tc.automatic), func(t *testing.T) {
			e, audio := engineFixture(t, DryRun)
			e.DisableAutomaticChecksums = !tc.automatic
			if hasManifest {
				original, err := os.ReadFile(audio)
				if err != nil {
					t.Fatal(err)
				}
				path := filepath.Join(e.Source, "show.MD5")
				if err := os.WriteFile(path, []byte(fmt.Sprintf("%x *t01.flac\n", md5.Sum(original))), 0644); err != nil {
					t.Fatal(err)
				}
			}
			s := realWeb(t, e, false)
			path, page := s.recordingPage()
			const checkbox = `name="cleanup_md5" value="yes"`
			if strings.Contains(page, checkbox) != hasManifest {
				t.Fatal("cleanup control must appear only when a manifest is present")
			}
			if wantChecked := hasManifest && !tc.automatic; strings.Contains(page, checkbox+" checked") != wantChecked {
				t.Fatal("new review must preselect manual cleanup only with automatic checksum updates disabled")
			}
			if item := fixturePlan(t, e).Recordings[0]; item.CleanupMD5 {
				t.Fatal("browser default must not enable cleanup in an unreviewed plan")
			}
			if !hasManifest {
				return
			}

			form := renderedForm(t, page, "/review")
			form.Set("cleanup_md5", "yes")
			s.request(http.MethodPost, "/review", form, http.StatusSeeOther)
			page = s.request(http.MethodGet, path, nil, http.StatusOK)
			if !strings.Contains(page, checkbox+" checked") {
				t.Fatal("saved cleanup choice must remain selected")
			}

			form = renderedForm(t, page, "/review")
			s.request(http.MethodPost, "/review", form, http.StatusSeeOther)
			page = s.request(http.MethodGet, path, nil, http.StatusOK)
			if !strings.Contains(page, checkbox) || strings.Contains(page, checkbox+" checked") {
				t.Fatal("saved opt-out must remain unchecked")
			}
		})
	}
}

func TestMD5PreviewUsesReviewFilenamePolicy(t *testing.T) {
	for _, legacyReview := range []bool{false, true} {
		t.Run(fmt.Sprintf("legacy review=%t", legacyReview), func(t *testing.T) {
			e, audio := engineFixture(t, DryRun)
			e.ReviewAmbiguousDates = true
			dated := "Band1969-09-10t01.flac"
			path := filepath.Join(e.Source, dated)
			if err := os.Rename(audio, path); err != nil {
				t.Fatal(err)
			}
			notes := "Artist: Band\nDate: 10/09/1969\nVenue: Hall\nCity: London\n01. First Song\n"
			if err := os.WriteFile(filepath.Join(e.Source, "notes.txt"), []byte(notes), 0644); err != nil {
				t.Fatal(err)
			}
			item := fixturePlan(t, e).Recordings[0]
			if !item.PreserveFilenameDate(item.Tracks[0]) {
				t.Fatal("fixture must resolve the date from the filename")
			}
			alreadyTagged(t, path, item.Tracks[0].Tags, "")
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			manifest := []byte(fmt.Sprintf("%x *%s\n", md5.Sum(data), dated))
			if err := os.WriteFile(filepath.Join(e.Source, "show.md5"), manifest, 0644); err != nil {
				t.Fatal(err)
			}
			want := "Keep show.md5."
			if legacyReview {
				item = fixturePlan(t, e).Recordings[0]
				item.Reviewed = true
				item.IdentifierSafeNames = false
				if err := e.OpenStorage(); err != nil {
					t.Fatal(err)
				}
				if err := e.store.saveReviewDecision(item.ID, evidence(item.Recording), item, e.completionKey(item.ID), false, false); err != nil {
					t.Fatal(err)
				}
				want = "Remove show.md5."
			}
			s := realWeb(t, e, false)
			_, page := s.recordingPage()
			form := renderedForm(t, page, "/review")
			form.Set("rename_files", "yes")
			form.Set("cleanup_md5", "yes")
			preview := s.request(http.MethodPost, "/preview-md5", form, http.StatusOK)
			if !strings.Contains(preview, want) {
				t.Fatalf("preview = %q, want %q", preview, want)
			}
		})
	}
}

func TestApplySavedReviewWithNoMD5Fields(t *testing.T) {
	e, audio := engineFixture(t, Write)
	notes := filepath.Join(e.Source, "credits.txt")
	if err := os.WriteFile(notes, []byte("Credits: synthetic tape\n"), 0644); err != nil {
		t.Fatal(err)
	}
	item := fixturePlan(t, e).Recordings[0]
	item.CleanupMD5 = true
	item.NotesTarget = notes
	if err := e.SaveReview(item.ID, item); err != nil {
		t.Fatal(err)
	}
	before := checkedHash(t, audio)
	s := realWeb(t, e, true)
	_, page := s.recordingPage()
	if strings.Contains(page, `name="cleanup_md5"`) || strings.Contains(page, `name="notes_target"`) {
		t.Fatal("form must omit inapplicable MD5 choices")
	}
	form := renderedForm(t, page, "/apply")
	s.request(http.MethodPost, "/apply", form, http.StatusSeeOther)
	if checkedHash(t, audio) == before {
		t.Fatal("apply did not update the file")
	}
}

func TestMD5CleanupWithUnchangedPretaggedFLAC(t *testing.T) {
	for _, test := range []struct {
		mode                   Mode
		rename, validUnchanged bool
	}{
		{Write, true, false},
		{Write, true, true},
		{Write, false, false},
		{Copy, false, false},
		{Copy, true, false},
	} {
		t.Run(fmt.Sprintf("%s rename=%t valid unchanged=%t", test.mode, test.rename, test.validUnchanged), func(t *testing.T) {
			e, audio := engineFixture(t, test.mode)
			e.DisableAutomaticChecksums = true
			first := filepath.Join(e.Source, "01 First Song.flac")
			if err := os.Rename(audio, first); err != nil {
				t.Fatal(err)
			}
			second := filepath.Join(e.Source, "t02.flac")
			renameFixtureAudio(t, second, 2)
			notes := filepath.Join(e.Source, "notes.txt")
			prior := []byte("Artist: Band\nDate: 1970-01-20\nVenue: Hall\nCity: London\n01. First Song\n02. Second Song\n")
			if err := os.WriteFile(notes, prior, 0644); err != nil {
				t.Fatal(err)
			}
			for _, track := range fixturePlan(t, e).Recordings[0].Tracks {
				if test.rename || track.Path == first {
					alreadyTagged(t, track.Path, track.Tags, "")
				}
			}
			firstChecksum := "0123456789abcdef0123456789abcdef"
			if test.validUnchanged {
				data, err := os.ReadFile(first)
				if err != nil {
					t.Fatal(err)
				}
				firstChecksum = fmt.Sprintf("%x", md5.Sum(data))
			}
			const stale = "0123456789abcdef0123456789abcdef"
			checksums := []byte(firstChecksum + " *01 First Song.flac\r\n" + stale + " *t02.flac\r\n")
			manifest := filepath.Join(e.Source, "show.md5")
			if err := os.WriteFile(manifest, checksums, 0644); err != nil {
				t.Fatal(err)
			}
			if test.mode == Copy {
				if _, err := e.Apply(fixturePlan(t, e)); err != nil {
					t.Fatal(err)
				}
				if !test.rename {
					// Revise only track two so the first destination FLAC stays intact.
					prior = bytes.Replace(prior, []byte("Second Song"), []byte("Updated Song"), 1)
					if err := os.WriteFile(notes, prior, 0644); err != nil {
						t.Fatal(err)
					}
				}
			}
			plan, err := e.Scan()
			if err != nil || len(plan.Recordings) != 1 {
				t.Fatalf("scan: %+v, %v", plan, err)
			}
			item := plan.Recordings[0]
			item.Reviewed, item.RenameFiles, item.CleanupMD5 = true, test.rename, true
			if test.rename && (item.ProposedFilename(item.Tracks[0]) != "" || item.ProposedFilename(item.Tracks[1]) != "02 Second Song.flac") {
				t.Fatalf("unexpected filenames: %+v", item.Tracks)
			}
			decisions, err := assessMD5(item)
			if err != nil || len(decisions) != 1 || decisions[0].Remove == test.validUnchanged {
				t.Fatalf("decisions: %+v, %v", decisions, err)
			}
			preview, err := e.previewChecksumChanges(item)
			if err != nil {
				t.Fatal(err)
			}
			if test.validUnchanged {
				if !strings.Contains(preview.Changes, "Keep show.md5.") || preview.Blocker == "" {
					t.Fatalf("preview: %+v", preview)
				}
				return
			}
			if !strings.Contains(preview.Changes, "Remove show.md5. The manifest already contains a mismatched checksum.") || preview.Blocker != "" {
				t.Fatalf("preview: %+v", preview)
			}
			const noteLine = "Removed show.md5 because it already contained a mismatched file checksum."
			if err := e.SaveReview(item.ID, item); err != nil {
				t.Fatal(err)
			}
			jobs, err := e.Apply(fixturePlan(t, e))
			if err != nil || len(jobs) != 1 {
				t.Fatalf("apply: %v, %v", jobs, err)
			}
			output := func(src string) string {
				t.Helper()
				dst, err := e.destination(src)
				if err != nil {
					t.Fatal(err)
				}
				return dst
			}
			if test.rename {
				requireAbsent(t, output(second))
			}
			requireAbsent(t, output(manifest))
			checkNotesBytes(t, output(notes), append(bytes.Clone(prior), []byte(noteLine+"\n")...))
			history, err := e.store.History()
			if err != nil || len(history) == 0 || history[0].ID != jobs[0] || !strings.Contains(history[0].Summary, noteLine) {
				t.Fatalf("history: %+v, %v", history, err)
			}
			firstBytes, err := os.ReadFile(output(first))
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(output(first), append(bytes.Clone(firstBytes), 0), 0644); err != nil {
				t.Fatal(err)
			}
			if _, err := e.Undo(jobs[0], true); err == nil || !strings.Contains(err.Error(), "file referenced by a checksum manifest changed") {
				t.Fatalf("undo with externally modified unchanged FLAC: %v", err)
			}
			requireAbsent(t, output(manifest))
			if err := os.WriteFile(output(first), firstBytes, 0644); err != nil {
				t.Fatal(err)
			}
			if _, err := e.Undo(jobs[0], true); err != nil {
				t.Fatal(err)
			}
			checkNotesBytes(t, output(manifest), checksums)
			if test.mode == Write {
				checkNotesBytes(t, notes, prior)
			}
		})
	}
}

func TestMD5CleanupPreservesValidChecksumForUnchangedCopy(t *testing.T) {
	e, first := engineFixture(t, Copy)
	e.DisableAutomaticChecksums = true
	second := filepath.Join(e.Source, "t02.flac")
	renameFixtureAudio(t, second, 2)
	read := func(path string) []byte {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	write := func(path string, contents []byte) {
		t.Helper()
		if err := os.WriteFile(path, contents, 0644); err != nil {
			t.Fatal(err)
		}
	}
	output := func(path string) string {
		t.Helper()
		target, err := e.destination(path)
		if err != nil {
			t.Fatal(err)
		}
		return target
	}
	apply := func() {
		t.Helper()
		if jobs, err := e.Apply(fixturePlan(t, e)); err != nil || len(jobs) != 1 {
			t.Fatalf("apply: %v, %v", jobs, err)
		}
	}
	notes := filepath.Join(e.Source, "notes.txt")
	prior := []byte("Artist: Band\nDate: 1970-01-20\nVenue: Hall\nCity: London\n01. First Song\n02. Second Song\n")
	write(notes, prior)
	apply()
	beforeFirst, beforeSecond := read(output(first)), read(output(second))
	if bytes.Equal(beforeFirst, read(first)) {
		t.Fatal("the destination first track must differ from its source")
	}
	manifest := filepath.Join(e.Source, "show.md5")
	checksums := []byte(fmt.Sprintf("%x *t01.flac\n%x *t02.flac\n", md5.Sum(beforeFirst), md5.Sum(beforeSecond)))
	write(manifest, checksums)
	apply()
	checkNotesBytes(t, output(manifest), checksums)

	write(notes, bytes.Replace(prior, []byte("Second Song"), []byte("Updated Song"), 1))
	item := fixturePlan(t, e).Recordings[0]
	item.Reviewed, item.CleanupMD5, item.RenameFiles = true, true, false
	preview, err := e.previewChecksumChanges(item)
	if err != nil || preview.Blocker != "" || !strings.Contains(preview.Changes, "Keep show.md5.") {
		t.Fatalf("preview: %+v, %v", preview, err)
	}
	if err := e.SaveReview(item.ID, item); err != nil {
		t.Fatal(err)
	}
	apply()
	checkNotesBytes(t, output(first), beforeFirst)
	if bytes.Equal(read(output(second)), beforeSecond) {
		t.Fatal("expected the destination second track to change")
	}
	checkNotesBytes(t, output(manifest), checksums)
}
