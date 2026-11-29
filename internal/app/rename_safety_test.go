package app

import (
	"crypto/md5"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"track-tagger/internal/media"
)

func TestDefaultRenameBlocksUncheckedFingerprintCompanion(t *testing.T) {
	e, original := engineFixture(t, Write)
	e.KeepFilenames = false
	name := filepath.Join(e.Source, "lineage.nfo")
	f, err := os.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("t01.flac:0123456789abcdef0123456789abcdef\n"); err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(maxCompanionBytes + 1); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	before := checkedHash(t, original)
	p, err := e.Scan()
	if err != nil || len(p.Recordings) != 1 {
		t.Fatalf("scan: %+v %v", p, err)
	}
	item := p.Recordings[0]
	if err := checkRenameManifests(item); err == nil || !strings.Contains(err.Error(), "cannot check lineage.nfo") {
		t.Fatalf("rename manifest guard should reject the unchecked companion: %v", err)
	}
	p.Recordings[0].Status = "ready"
	if _, err := e.Apply(p); err == nil {
		t.Fatal("apply should reject the unchecked companion")
	}
	if checkedHash(t, original) != before {
		t.Fatal("blocked rename changed the source")
	}
}

func TestUnreviewedRenameCopyPreservesOwnedMetadata(t *testing.T) {
	e, original := engineFixture(t, Copy)
	e.KeepFilenames = false
	originalBytes, err := os.ReadFile(original)
	if err != nil {
		t.Fatal(err)
	}
	coverPath := filepath.Join(t.TempDir(), "cover.png")
	cover, err := os.Create(coverPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(cover, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	if err := cover.Close(); err != nil {
		t.Fatal(err)
	}
	alreadyTagged(t, original, map[string]string{"COMMENT": "Original annotation"}, coverPath)
	if _, err := e.Apply(fixturePlan(t, e)); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(e.Destination, "01 First Song.flac")
	before := checkedHash(t, target)

	// Change the source evidence while retaining the audio, with no conflict
	// in the proposed tags. The owned copy has its own artwork and comment.
	if err := os.WriteFile(original, originalBytes, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Apply(fixturePlan(t, e)); err != nil {
		t.Fatal(err)
	}
	info, err := media.Inspect(target)
	if err != nil || info.FileHash != before || !info.HasArtwork || info.Tags["COMMENT"] != "Original annotation" {
		t.Fatalf("owned copy metadata changed: %+v %v", info, err)
	}

	notes := "Artist: Band\nDate: 1970-01-20\nVenue: Hall\nCity: London\n01. New Title\n"
	if err := os.WriteFile(filepath.Join(e.Source, "notes.txt"), []byte(notes), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Apply(fixturePlan(t, e)); err == nil || !strings.Contains(err.Error(), "existing TITLE conflicts") {
		t.Fatalf("conflicting prior tag should require review: %v", err)
	}
	if checkedHash(t, target) != before {
		t.Fatal("rejected rename changed the owned copy")
	}
	requireAbsent(t, filepath.Join(e.Destination, "01 New Title.flac"))
}

func TestRestoreOwnedCopyNamesWithManifest(t *testing.T) {
	e, original := engineFixture(t, Copy)
	e.DisableAutomaticChecksums = true
	e.KeepFilenames = false
	if _, err := e.Apply(fixturePlan(t, e)); err != nil {
		t.Fatal(err)
	}
	manifestPath, manifest := writeRenameManifest(t, original, "checksums.md5", "%x  %s\n")
	e.KeepFilenames = true
	requireAbsent(t, filepath.Join(e.Destination, filepath.Base(original)))
	if _, err := e.Apply(fixturePlan(t, e)); err != nil {
		t.Fatal(err)
	}
	requireAbsent(t, filepath.Join(e.Destination, "01 First Song.flac"))
	preserved, err := os.ReadFile(filepath.Join(e.Destination, filepath.Base(manifestPath)))
	if err != nil || string(preserved) != string(manifest) {
		t.Fatalf("manifest was not preserved: %q %v", preserved, err)
	}
	info, err := media.Inspect(filepath.Join(e.Destination, filepath.Base(original)))
	if err != nil || info.Tags["TITLE"] != "First Song" {
		t.Fatalf("restored filename lost metadata: %+v %v", info, err)
	}
}

func TestRenameAndApprovedMD5CleanupShareUndo(t *testing.T) {
	for _, mode := range []Mode{Write, Copy} {
		for _, tagsChange := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/tags-change=%t", mode, tagsChange), func(t *testing.T) {
				e, audio := engineFixture(t, mode)
				e.DisableAutomaticChecksums = true
				if !tagsChange {
					alreadyTagged(t, audio, fixturePlan(t, e).Recordings[0].Tracks[0].Tags, "")
				}
				before, err := media.Inspect(audio)
				if err != nil {
					t.Fatal(err)
				}
				manifest, checksum := writeRenameManifest(t, audio, "checksums.md5", "%x *%s\r\n")
				notes := filepath.Join(e.Source, "notes.txt")
				originalNotes, err := os.ReadFile(notes)
				if err != nil {
					t.Fatal(err)
				}
				e.KeepFilenames = false
				plan, err := e.Scan()
				if err != nil || len(plan.Recordings) != 1 {
					t.Fatalf("scan: %+v, %v", plan, err)
				}
				item := plan.Recordings[0]
				if item.Reviewed || item.Status != "needs-review" {
					t.Fatalf("rename with an unapproved manifest should require review: %+v", item)
				}
				item.RenameFiles, item.CleanupMD5 = true, true
				if err := e.SaveReview(item.ID, item); err != nil {
					t.Fatal(err)
				}
				checkNotesBytes(t, manifest, checksum)
				checkNotesBytes(t, notes, originalNotes)
				if got := checkedHash(t, audio); got != before.FileHash {
					t.Fatalf("saving the review changed the source audio file: %s", got)
				}
				output := func(path string) string {
					t.Helper()
					target, err := e.destination(path)
					if err != nil {
						t.Fatal(err)
					}
					return target
				}
				targetAudio := filepath.Join(filepath.Dir(output(audio)), "01 First Song.flac")
				requireAbsent(t, targetAudio)
				jobs, err := e.Apply(fixturePlan(t, e))
				if err != nil || len(jobs) != 1 {
					t.Fatalf("apply: %v, %v", jobs, err)
				}
				requireAbsent(t, output(audio))
				requireAbsent(t, output(manifest))
				after, err := media.Inspect(targetAudio)
				if err != nil || after.AudioHash != before.AudioHash || after.Tags["TITLE"] != "First Song" {
					t.Fatalf("renamed audio: %+v, %v", after, err)
				}
				if changed := after.FileHash != before.FileHash; changed != tagsChange {
					t.Fatalf("renamed file bytes changed = %t, want %t", changed, tagsChange)
				}
				appliedNotes, err := os.ReadFile(output(notes))
				if err != nil || !strings.Contains(string(appliedNotes), "Removed checksums.md5") {
					t.Fatalf("cleanup notes: %q, %v", appliedNotes, err)
				}
				history, err := e.store.History()
				if err != nil || len(history) != 1 || !strings.Contains(history[0].Summary, "Removed checksums.md5") {
					t.Fatalf("combined history: %+v, %v", history, err)
				}
				completed, err := e.Scan()
				if err != nil || len(completed.Recordings) != 1 || completed.Recordings[0].Status != "completed" {
					t.Fatalf("applied recording did not scan as completed: %+v, %v", completed, err)
				}
				if mode == Copy {
					checkNotesBytes(t, manifest, checksum)
					checkNotesBytes(t, notes, originalNotes)
					if got := checkedHash(t, audio); got != before.FileHash {
						t.Fatalf("source file changed in Copy: %s", got)
					}
				}
				if _, err := e.Undo(jobs[0], true); err != nil {
					t.Fatal(err)
				}
				restoredAudio := output(audio)
				if mode == Copy {
					restoredAudio = targetAudio
					requireAbsent(t, output(manifest))
					requireAbsent(t, output(audio))
				} else {
					requireAbsent(t, targetAudio)
					checkNotesBytes(t, output(manifest), checksum)
				}
				checkNotesBytes(t, output(notes), originalNotes)
				if got := checkedHash(t, restoredAudio); got != before.FileHash {
					t.Fatalf("Undo audio file hash = %s, want %s", got, before.FileHash)
				}
			})
		}
	}
}

func writeRenameManifest(t *testing.T, audio, name, format string) (string, []byte) {
	t.Helper()
	source, err := os.ReadFile(audio)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(filepath.Dir(audio), name)
	contents := []byte(fmt.Sprintf(format, md5.Sum(source), filepath.Base(audio)))
	if err := os.WriteFile(path, contents, 0644); err != nil {
		t.Fatal(err)
	}
	return path, contents
}

func TestRenameAndMD5CleanupPreserveBlockingManifests(t *testing.T) {
	for _, fixture := range []struct {
		name, file, contents string
		cleanup              bool
	}{
		{"cleanup declined", "", "", false},
		{"audio fingerprint", "extra.ffp", "t01.flac:0123456789abcdef0123456789abcdef\n", true},
		{"unrelated entry", "mixed.md5", "0123456789abcdef0123456789abcdef *notes.txt\n", true},
		{"missing FLAC", "missing.md5", "0123456789abcdef0123456789abcdef *missing.flac\n", true},
		{"unrecognized format", "unknown.md5", "unrecognized checksum format\n", true},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			e, audio := engineFixture(t, Write)
			e.DisableAutomaticChecksums = true
			before := checkedHash(t, audio)
			eligible, checksum := writeRenameManifest(t, audio, "checksums.md5", "%x *%s\n")
			blocking := eligible
			if fixture.file != "" {
				blocking = filepath.Join(e.Source, fixture.file)
				contents := []byte(fixture.contents)
				if fixture.file == "mixed.md5" {
					contents = append(append([]byte(nil), checksum...), contents...)
				}
				if err := os.WriteFile(blocking, contents, 0644); err != nil {
					t.Fatal(err)
				}
			}
			blockingHash := checkedHash(t, blocking)
			plan, err := e.Scan()
			if err != nil || len(plan.Recordings) != 1 {
				t.Fatalf("scan: %+v, %v", plan, err)
			}
			item := plan.Recordings[0]
			item.RenameFiles, item.CleanupMD5 = true, fixture.cleanup
			if err := e.SaveReview(item.ID, item); err != nil {
				t.Fatal(err)
			}
			plan, err = e.Scan()
			if err != nil || len(plan.Recordings) != 1 {
				t.Fatalf("reviewed scan: %+v, %v", plan, err)
			}
			item = plan.Recordings[0]
			if item.Status != "needs-review" || !strings.Contains(strings.Join(item.ReviewReasons, "\n"), filepath.Base(blocking)) {
				t.Fatalf("expected %s to block rename: %+v", blocking, item)
			}
			plan.Recordings[0].Status = "ready"
			if jobs, err := e.Apply(plan); err == nil || len(jobs) != 0 {
				t.Fatalf("apply should reject the blocking manifest: %v, %v", jobs, err)
			}
			requireAbsent(t, filepath.Join(e.Source, "01 First Song.flac"))
			checkNotesBytes(t, eligible, checksum)
			if checkedHash(t, audio) != before || checkedHash(t, blocking) != blockingHash {
				t.Fatal("rejected apply changed the source")
			}
		})
	}
}

func TestRenameAndMD5CleanupRecoverAfterEvacuatingOriginals(t *testing.T) {
	e, audio := engineFixture(t, Write)
	original := checkedHash(t, audio)
	manifest, checksum := writeRenameManifest(t, audio, "checksums.md5", "%x *%s\r\n")
	notes := filepath.Join(e.Source, "notes.txt")
	originalNotes, err := os.ReadFile(notes)
	if err != nil {
		t.Fatal(err)
	}
	item := fixturePlan(t, e).Recordings[0]
	item.RenameFiles, item.CleanupMD5 = true, true
	if err := e.SaveReview(item.ID, item); err != nil {
		t.Fatal(err)
	}
	plan := fixturePlan(t, e)
	if _, err := e.store.db.Exec("CREATE TRIGGER interrupt_cleanup_rename BEFORE UPDATE OF plan ON rename_batches BEGIN SELECT RAISE(FAIL, 'interrupted'); END"); err != nil {
		t.Fatal(err)
	}
	jobs, err := e.Apply(plan)
	if err == nil || !strings.Contains(err.Error(), "interrupted") || len(jobs) != 1 {
		t.Fatalf("expected an interrupted rename: %v, %v", jobs, err)
	}
	target := filepath.Join(e.Source, "01 First Song.flac")
	requireAbsent(t, audio)
	requireAbsent(t, manifest)
	requireAbsent(t, target)
	if _, err := e.store.db.Exec("DROP TRIGGER interrupt_cleanup_rename"); err != nil {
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
	requireAbsent(t, audio)
	requireAbsent(t, manifest)
	applied := checkedHash(t, target)
	appliedNotes, err := os.ReadFile(notes)
	if err != nil || strings.Count(string(appliedNotes), "Removed checksums.md5") != 1 {
		t.Fatalf("recovered notes: %q, %v", appliedNotes, err)
	}
	if err := os.WriteFile(manifest, []byte("external replacement"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := restarted.Undo(jobs[0], true); err == nil {
		t.Fatal("Undo must reject a recreated manifest after recovery")
	}
	requireAbsent(t, audio)
	checkNotesBytes(t, notes, appliedNotes)
	if checkedHash(t, target) != applied {
		t.Fatal("rejected Undo changed the renamed file")
	}
	if err := os.Remove(manifest); err != nil {
		t.Fatal(err)
	}
	if _, err := restarted.Undo(jobs[0], true); err != nil {
		t.Fatal(err)
	}
	requireAbsent(t, target)
	checkNotesBytes(t, manifest, checksum)
	checkNotesBytes(t, notes, originalNotes)
	if checkedHash(t, audio) != original {
		t.Fatal("Undo failed to restore the original source bytes")
	}
}

func TestApprovedRenameAndMD5CleanupRejectStaleManifest(t *testing.T) {
	e, audio := engineFixture(t, Write)
	before := checkedHash(t, audio)
	manifest, checksum := writeRenameManifest(t, audio, "checksums.md5", "%x *%s\n")
	item := fixturePlan(t, e).Recordings[0]
	item.RenameFiles, item.CleanupMD5 = true, true
	if err := e.SaveReview(item.ID, item); err != nil {
		t.Fatal(err)
	}
	plan := fixturePlan(t, e)
	info, err := os.Stat(manifest)
	if err != nil {
		t.Fatal(err)
	}
	checksum[0] ^= 1
	if err := os.WriteFile(manifest, checksum, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(manifest, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if jobs, err := e.Apply(plan); err == nil || len(jobs) != 0 {
		t.Fatalf("apply accepted a changed manifest: %v, %v", jobs, err)
	}
	requireAbsent(t, filepath.Join(e.Source, "01 First Song.flac"))
	checkNotesBytes(t, manifest, checksum)
	if checkedHash(t, audio) != before {
		t.Fatal("stale apply changed the original audio file")
	}
}

func TestApprovedCopyRenameUndoRestoresOwnedManifestAndNames(t *testing.T) {
	e, audio := engineFixture(t, Copy)
	alreadyTagged(t, audio, fixturePlan(t, e).Recordings[0].Tracks[0].Tags, "")
	original := checkedHash(t, audio)
	manifest, checksum := writeRenameManifest(t, audio, "checksums.md5", "%x *%s\n")
	if _, err := e.Apply(fixturePlan(t, e)); err != nil {
		t.Fatal(err)
	}
	copiedManifest := filepath.Join(e.Destination, filepath.Base(manifest))
	copiedAudio := filepath.Join(e.Destination, filepath.Base(audio))
	renamedAudio := filepath.Join(e.Destination, "01 First Song.flac")
	copiedNotes := filepath.Join(e.Destination, "notes.txt")
	beforeNotes := checkedHash(t, copiedNotes)
	checkNotesBytes(t, copiedManifest, checksum)
	if checkedHash(t, copiedAudio) != original {
		t.Fatal("fixture copy invalidated its checksum")
	}
	copiedExtra := filepath.Join(e.Destination, "lineage.nfo")
	extra := []byte("Synthetic taper credits\n")
	if err := os.WriteFile(filepath.Join(e.Source, filepath.Base(copiedExtra)), extra, 0644); err != nil {
		t.Fatal(err)
	}
	plan, err := e.Scan()
	if err != nil || len(plan.Recordings) != 1 {
		t.Fatalf("scan: %+v, %v", plan, err)
	}
	item := plan.Recordings[0]
	item.RenameFiles, item.CleanupMD5 = true, true
	item.NotesTarget = filepath.Join(e.Source, filepath.Base(copiedNotes))
	if err := e.SaveReview(item.ID, item); err != nil {
		t.Fatal(err)
	}
	jobs, err := e.Apply(fixturePlan(t, e))
	if err != nil || len(jobs) != 1 {
		t.Fatalf("apply: %v, %v", jobs, err)
	}
	requireAbsent(t, copiedAudio)
	requireAbsent(t, copiedManifest)
	checkNotesBytes(t, copiedExtra, extra)
	if checkedHash(t, renamedAudio) != original {
		t.Fatal("rename changed the file bytes")
	}
	if _, err := e.Undo(jobs[0], true); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Undo(jobs[0], true); err != nil {
		t.Fatalf("repeat Undo must succeed: %v", err)
	}
	requireAbsent(t, renamedAudio)
	requireAbsent(t, copiedExtra)
	checkNotesBytes(t, copiedManifest, checksum)
	checkNotesBytes(t, manifest, checksum)
	if checkedHash(t, copiedNotes) != beforeNotes {
		t.Fatal("Undo failed to restore the original destination notes")
	}
	if checkedHash(t, copiedAudio) != original || checkedHash(t, audio) != original {
		t.Fatal("Undo failed to restore both valid manifest entries")
	}
}
