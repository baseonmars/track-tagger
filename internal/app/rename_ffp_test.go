package app

import (
	"context"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"track-tagger/internal/catalog"
	"track-tagger/internal/media"
)

const fixtureFFPChecksum = "0123456789aBcDeF0123456789abcdef"

func writeFFPFixture(t *testing.T, audio string, data string) string {
	t.Helper()
	original, err := os.ReadFile(audio)
	if err != nil {
		t.Fatal(err)
	}
	pcm, err := hex.DecodeString(fixtureFFPChecksum)
	if err != nil {
		t.Fatal(err)
	}
	copy(original[26:42], pcm)
	if err := os.WriteFile(audio, original, 0644); err != nil {
		t.Fatal(err)
	}
	manifest := filepath.Join(filepath.Dir(audio), "checksums.ffp")
	if err := os.WriteFile(manifest, []byte(data), 0644); err != nil {
		t.Fatal(err)
	}
	return manifest
}

func TestReviewedFFPRenameAndUndo(t *testing.T) {
	for _, mode := range []Mode{Write, Copy} {
		t.Run(string(mode), func(t *testing.T) {
			e, source := engineFixture(t, mode)
			e.DisableAutomaticChecksums = true
			manifestText := "\ufeff; Keep this comment\r\n\t./t01.flac \t:  " + fixtureFFPChecksum + "\t\r\n# End"
			manifest := writeFFPFixture(t, source, manifestText)
			before, err := media.Inspect(source)
			if err != nil {
				t.Fatal(err)
			}
			plan := fixturePlan(t, e)
			item := plan.Recordings[0]
			item.RenameFiles = true
			if err := e.SaveReview(item.ID, item); err != nil {
				t.Fatal(err)
			}
			targetManifest, err := e.destination(manifest)
			if err != nil {
				t.Fatal(err)
			}
			targetTrack := filepath.Join(filepath.Dir(targetManifest), "01 First Song.flac")
			jobs, err := e.Apply(fixturePlan(t, e))
			if err != nil || len(jobs) != 1 {
				t.Fatalf("apply: %v %v", jobs, err)
			}
			want := strings.Replace(manifestText, "t01.flac", filepath.Base(targetTrack), 1)
			checkNotesBytes(t, targetManifest, []byte(want))
			after, err := media.Inspect(targetTrack)
			if err != nil || after.AudioHash != before.AudioHash {
				t.Fatalf("audio changed: %+v, %v", after, err)
			}
			if mode == Copy {
				checkNotesBytes(t, manifest, []byte(manifestText))
				if checkedHash(t, source) != before.FileHash {
					t.Fatal("source audio changed")
				}
				notesPath := filepath.Join(e.Source, "notes.txt")
				notes, err := os.ReadFile(notesPath)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(notesPath, append(notes, '\n'), 0644); err != nil {
					t.Fatal(err)
				}
				unreviewed, err := e.Scan()
				if err != nil || len(unreviewed.Recordings) != 1 {
					t.Fatalf("scan: %+v %v", unreviewed, err)
				}
				item = unreviewed.Recordings[0]
				if item.Reviewed {
					t.Fatal("changed source must invalidate filename approval")
				}
				if job, err := e.applyItem(item); job != "" || err == nil || !strings.Contains(err.Error(), "requires approval") {
					t.Fatalf("unreviewed reverse apply: %v %v", job, err)
				}
				checkNotesBytes(t, targetManifest, []byte(want))
				if checkedHash(t, targetTrack) != after.FileHash {
					t.Fatal("unreviewed reverse changed the copy")
				}
				item.RenameFiles = false
				if err := e.SaveReview(item.ID, item); err != nil {
					t.Fatal(err)
				}
				reverseJobs, err := e.Apply(fixturePlan(t, e))
				if err != nil || len(reverseJobs) != 1 {
					t.Fatalf("reverse apply: %v %v", reverseJobs, err)
				}
				requireAbsent(t, targetTrack)
				checkNotesBytes(t, targetManifest, []byte(manifestText))
				if _, err := e.Undo(reverseJobs[0], true); err != nil {
					t.Fatal(err)
				}
				checkNotesBytes(t, targetManifest, []byte(want))
				if checkedHash(t, targetTrack) != after.FileHash {
					t.Fatal("reverse Undo did not restore renamed output")
				}
			}
			if _, err := e.Undo(jobs[0], true); err != nil {
				t.Fatal(err)
			}
			requireAbsent(t, targetTrack)
			if mode == Copy {
				requireAbsent(t, targetManifest)
			}
			checkNotesBytes(t, manifest, []byte(manifestText))
			if checkedHash(t, source) != before.FileHash {
				t.Fatal("Undo did not restore original audio file")
			}
		})
	}
}

func TestFFPParserRejectsAmbiguousOrUnsupportedEntries(t *testing.T) {
	for _, fixture := range []struct {
		name, text, message string
	}{
		{"duplicate", "t01.flac " + fixtureFFPChecksum + "\n./t01.flac:" + fixtureFFPChecksum, "duplicate"},
		{"path escape", "../t01.flac:" + fixtureFFPChecksum, "unsafe filename"},
		{"malformed", "t01.flac:" + fixtureFFPChecksum + " extra", "unrecognized fingerprint"},
		{"missing", "other.flac " + fixtureFFPChecksum, "unmatched"},
		{"blank checksum", "t01.flac: \t", `missing FLAC fingerprint on line 1 for "t01.flac"`},
		{"zero checksum", "t01.flac:" + strings.Repeat("0", 32), `all-zero FLAC fingerprint on line 1 for "t01.flac"`},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			e, source := engineFixture(t, Write)
			manifest := writeFFPFixture(t, source, fixture.text)
			plan, err := e.Scan()
			if err != nil || len(plan.Recordings) != 1 {
				t.Fatalf("scan: %+v %v", plan, err)
			}
			item := plan.Recordings[0]
			for _, ev := range item.Evidence {
				if ev.Path == manifest {
					_, err := planRenameFFP(item, ev, nil)
					if err == nil || !strings.Contains(err.Error(), fixture.message) {
						t.Fatalf("expected %q, got %v", fixture.message, err)
					}
					return
				}
			}
			t.Fatal("missing manifest evidence")
		})
	}
}

func TestReviewedFFPRenameRecoversBeforePublishing(t *testing.T) {
	e, source := engineFixture(t, Write)
	text := "t01.flac:" + fixtureFFPChecksum + "\n"
	manifest := writeFFPFixture(t, source, text)
	before := checkedHash(t, source)
	item := fixturePlan(t, e).Recordings[0]
	item.RenameFiles = true
	if err := e.SaveReview(item.ID, item); err != nil {
		t.Fatal(err)
	}
	plan := fixturePlan(t, e)
	if _, err := e.store.db.Exec("CREATE TRIGGER interrupt_ffp_rename BEFORE UPDATE OF plan ON rename_batches BEGIN SELECT RAISE(FAIL, 'interrupted'); END"); err != nil {
		t.Fatal(err)
	}
	jobs, err := e.Apply(plan)
	if err == nil || !strings.Contains(err.Error(), "interrupted") || len(jobs) != 1 {
		t.Fatalf("expected interrupted rename: %v %v", jobs, err)
	}
	target := filepath.Join(e.Source, "01 First Song.flac")
	requireAbsent(t, source)
	requireAbsent(t, target)
	requireAbsent(t, manifest)
	if _, err := e.store.db.Exec("DROP TRIGGER interrupt_ffp_rename"); err != nil {
		t.Fatal(err)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	restarted, err := New(e.Options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = restarted.Close() })
	if err := restarted.RecoverRenames(); err != nil {
		t.Fatal(err)
	}
	requireAbsent(t, source)
	checkNotesBytes(t, manifest, []byte(strings.Replace(text, "t01.flac", filepath.Base(target), 1)))
	if _, err := restarted.Undo(jobs[0], true); err != nil {
		t.Fatal(err)
	}
	requireAbsent(t, target)
	checkNotesBytes(t, manifest, []byte(text))
	if checkedHash(t, source) != before {
		t.Fatal("Undo did not restore original audio")
	}
}

func TestFFPInspectReusesOnlyStampedPreviewEvidence(t *testing.T) {
	_, path := engineFixture(t, DryRun)
	before, err := media.PreviewFileStamp(path)
	if err != nil {
		t.Skipf("file stamps unavailable: %v", err)
	}
	ev, err := catalog.Fingerprint(path)
	if err != nil {
		t.Fatal(err)
	}
	item := Item{checksumPreviewStamps: map[string]media.FileStamp{path: before}}
	check := func(reused bool) {
		t.Helper()
		info, err := item.inspectFFP(path, ev, true)
		// InspectMetadata does not compute a separate SHA256 over the audio payload.
		if err != nil || info.FileHash != ev.SHA256 || (info.AudioHash == "") != reused {
			t.Fatalf("want reuse %v, file hash %q, audio hash %q, error %v", reused, info.FileHash, info.AudioHash, err)
		}
	}
	check(true)
	before.ChangeTime++
	item.checksumPreviewStamps[path] = before
	check(false)
	item.checksumPreviewStamps = nil
	check(false)
}

func TestChecksumPreviewRejectsReplacementAfterFreshHash(t *testing.T) {
	e, path := engineFixture(t, DryRun)
	manifest := "t01.flac:" + fixtureFFPChecksum + "\n"
	writeFFPFixture(t, path, manifest)
	notes := filepath.Join(e.Source, "notes.txt")
	original, err := os.ReadFile(notes)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(notes, append(original, []byte("\nFLAC fingerprints:\n"+manifest)...), 0644); err != nil {
		t.Fatal(err)
	}
	item := fixturePlan(t, e).Recordings[0]
	v := scopedReview(item)
	v.RenameFiles = true
	w := WebBackend{E: e}
	preview, err := w.PreviewChecksums(context.Background(), item.ID, v)
	if err != nil || preview.Blocker != "" || !strings.Contains(preview.Changes, "checksums.ffp") || !strings.Contains(preview.Changes, "notes.txt") {
		t.Fatalf("initial preview: %+v, %v", preview, err)
	}
	// Keep the same STREAMINFO, size and modification time but swap the
	// payload between this request's full hash and its report checks.
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	data[len(data)-1] ^= 1
	replacement := filepath.Join(filepath.Dir(e.Source), "replacement.flac")
	if err = os.WriteFile(replacement, data, 0644); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Chtimes(replacement, st.ModTime(), st.ModTime()); err != nil {
		t.Fatal(err)
	}
	e.strictFingerprint = func(p string) (catalog.Evidence, error) {
		ev, err := catalog.Fingerprint(p)
		if err == nil && p == path {
			err = media.Replace(replacement, path)
		}
		return ev, err
	}
	preview, err = w.PreviewChecksums(context.Background(), item.ID, v)
	if err != nil || !strings.Contains(preview.Blocker, "FLAC changed while checking fingerprint") {
		t.Fatalf("changed audio accepted after hashing: %+v, %v", preview, err)
	}
	e.strictFingerprint = nil
	if _, err = w.PreviewChecksums(context.Background(), item.ID, v); err == nil || !strings.Contains(err.Error(), "inputs changed") {
		t.Fatalf("subsequent preview did not freshly validate: %v", err)
	}
}
