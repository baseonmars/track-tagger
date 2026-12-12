package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReviewedEmbeddedFFPRenameAndUndo(t *testing.T) {
	for _, mode := range []Mode{Write, Copy} {
		t.Run(string(mode), func(t *testing.T) {
			e, audio := engineFixture(t, mode)
			notes := filepath.Join(e.Source, "notes.txt")
			original, err := os.ReadFile(notes)
			if err != nil {
				t.Fatal(err)
			}
			manifest := writeFFPFixture(t, audio, "")
			if err := os.Remove(manifest); err != nil {
				t.Fatal(err)
			}
			before := string(original) + "\r\nshntool output:\r\n  1:02.34   1234   t01.flac\r\n\r\nFLAC fingerprints:\r\n\t./t01.flac : " + fixtureFFPChecksum + "\t\r\n\r\nKeep this prose."
			if err := os.WriteFile(notes, []byte(before), 0644); err != nil {
				t.Fatal(err)
			}
			if err := (WebBackend{E: e}).SaveShowNotesSignature(context.Background(), true); err != nil {
				t.Fatal(err)
			}
			item := notesItem(t, e)
			item.RenameFiles, item.AddNotesSignature = true, true
			if err := e.SaveReview(item.ID, item); err != nil {
				t.Fatal(err)
			}
			plan := fixturePlan(t, e)
			preview, err := e.previewChecksumChanges(plan.Recordings[0])
			if err != nil || preview.Blocker != "" || !strings.Contains(preview.Changes, "Update filenames in notes.txt.") {
				t.Fatalf("preview: %+v, %v", preview, err)
			}
			jobs, err := e.Apply(plan)
			if err != nil || len(jobs) != 1 {
				t.Fatalf("apply: %v %v", jobs, err)
			}
			targetNotes, err := e.destination(notes)
			if err != nil {
				t.Fatal(err)
			}
			want := strings.Replace(before, "./t01.flac", "./01 First Song.flac", 1) + "\r\n" + notesSignature
			checkNotesBytes(t, targetNotes, []byte(want))
			if mode == Copy {
				checkNotesBytes(t, notes, []byte(before))
				reverse := notesItem(t, e)
				reverse.RenameFiles, reverse.AddNotesSignature = false, false
				if err := e.SaveReview(reverse.ID, reverse); err != nil {
					t.Fatal(err)
				}
				reverseJobs, err := e.Apply(fixturePlan(t, e))
				if err != nil || len(reverseJobs) != 1 {
					t.Fatalf("reverse apply: %v %v", reverseJobs, err)
				}
				checkNotesBytes(t, targetNotes, []byte(before+"\r\n"+notesSignature))
				if _, err := e.Undo(reverseJobs[0], true); err != nil {
					t.Fatal(err)
				}
				checkNotesBytes(t, targetNotes, []byte(want))
			}
			if _, err := e.Undo(jobs[0], true); err != nil {
				t.Fatal(err)
			}
			checkNotesBytes(t, notes, []byte(before))
			if mode == Copy {
				requireAbsent(t, targetNotes)
			}
		})
	}
}

func TestReviewedRenameBlocksUnverifiableEmbeddedFFP(t *testing.T) {
	for _, line := range []string{
		"t01.flac:" + strings.Repeat("0", 32),
		"t01.flac:garbled",
		fixtureFFPChecksum + " *t01.flac",
		"t01.flac:" + fixtureFFPChecksum + "\n./t01.flac:" + fixtureFFPChecksum,
	} {
		t.Run(line, func(t *testing.T) {
			e, audio := engineFixture(t, Write)
			notes := filepath.Join(e.Source, "notes.txt")
			manifest := writeFFPFixture(t, audio, "")
			if err := os.Remove(manifest); err != nil {
				t.Fatal(err)
			}
			original, err := os.ReadFile(notes)
			if err != nil {
				t.Fatal(err)
			}
			data := append(original, ("\nflac fingerprints:\n\n" + line + "\n")...)
			if err := os.WriteFile(notes, data, 0644); err != nil {
				t.Fatal(err)
			}
			item := fixturePlan(t, e).Recordings[0]
			item.RenameFiles = true
			if err := e.SaveReview(item.ID, item); err == nil || !strings.Contains(err.Error(), "notes.txt") {
				t.Fatalf("expected invalid embedded fingerprints to block saving: %v", err)
			}
			// An approval saved by an older version must still fail on scan.
			item.Reviewed = true
			if err := e.store.saveReview(item.ID, evidence(item.Recording), item); err != nil {
				t.Fatal(err)
			}
			plan, err := e.Scan()
			if err != nil || len(plan.Recordings) != 1 || plan.Recordings[0].Status != "needs-review" {
				t.Fatalf("expected blocked rename, got %+v, %v", plan, err)
			}
			checkNotesBytes(t, notes, data)
			requireAbsent(t, filepath.Join(e.Source, "01 First Song.flac"))
		})
	}
}

func TestEmbeddedFFPWithLegacyNotesEncoding(t *testing.T) {
	e, audio := engineFixture(t, Write)
	notes := filepath.Join(e.Source, "notes.txt")
	manifest := writeFFPFixture(t, audio, "")
	if err := os.Remove(manifest); err != nil {
		t.Fatal(err)
	}
	original, err := os.ReadFile(notes)
	if err != nil {
		t.Fatal(err)
	}
	before := string(original) + "\rLineage: Andr\xe9\r\rFLAC fingerprints:\r\r./t01.flac:" + fixtureFFPChecksum + "\r"
	if err := os.WriteFile(notes, []byte(before), 0644); err != nil {
		t.Fatal(err)
	}
	item := fixturePlan(t, e).Recordings[0]
	item.RenameFiles = true
	item.Tracks[0].Title = "Après"
	if err := e.SaveReview(item.ID, item); err != nil {
		t.Fatal(err)
	}
	jobs, err := e.Apply(fixturePlan(t, e))
	if err != nil || len(jobs) != 1 {
		t.Fatalf("apply: %v %v", jobs, err)
	}
	want := strings.Replace(before, "./t01.flac", "./01 Apr\xe8s.flac", 1)
	checkNotesBytes(t, notes, []byte(want))
	if _, err := e.Undo(jobs[0], true); err != nil {
		t.Fatal(err)
	}
	checkNotesBytes(t, notes, []byte(before))
}

func TestEmbeddedFFPPreviewBlocksDisguisedManifest(t *testing.T) {
	e, audio := engineFixture(t, Write)
	manifest := writeFFPFixture(t, audio, "t01.flac:"+fixtureFFPChecksum+"\n")
	disguised := manifest + ".txt"
	if err := os.Rename(manifest, disguised); err != nil {
		t.Fatal(err)
	}
	item := fixturePlan(t, e).Recordings[0]
	item.RenameFiles, item.Reviewed = true, true
	preview, err := e.previewChecksumChanges(item)
	if err != nil || !strings.Contains(preview.Blocker, filepath.Base(disguised)+" is present") {
		t.Fatalf("expected manifest blocker, got %+v, %v", preview, err)
	}
}

func TestEmbeddedFingerprintWithCommentPrefix(t *testing.T) {
	for _, prefix := range []string{"#", ";"} {
		t.Run(prefix, func(t *testing.T) {
			e, audio := engineFixture(t, Write)
			base := prefix + "band-t01.flac"
			path := filepath.Join(e.Source, base)
			if err := os.Rename(audio, path); err != nil {
				t.Fatal(err)
			}
			skippedBase := prefix + "band-t02.flac"
			skipped := filepath.Join(e.Source, skippedBase)
			renameFixtureAudio(t, skipped, 2)
			writeFFPFixture(t, skipped, "")
			manifest := writeFFPFixture(t, path, "")
			if err := os.Remove(manifest); err != nil {
				t.Fatal(err)
			}
			notes := filepath.Join(e.Source, "notes.txt")
			data, err := os.ReadFile(notes)
			if err != nil {
				t.Fatal(err)
			}
			comment := prefix + " historical.flac:" + fixtureFFPChecksum + "\n"
			before := string(data) + "\n02. Second Song\n\nFLAC fingerprints:\n" + comment + base + ":" + fixtureFFPChecksum + "\n" + skippedBase + ":" + fixtureFFPChecksum + "\n"
			if err := os.WriteFile(notes, []byte(before), 0644); err != nil {
				t.Fatal(err)
			}
			item := fixturePlan(t, e).Recordings[0]
			item.RenameFiles = true
			for i := range item.Tracks {
				if item.Tracks[i].Path == skipped {
					item.Tracks[i].Skip = true
				}
			}
			if err := e.SaveReview(item.ID, item); err != nil {
				t.Fatal(err)
			}
			jobs, err := e.Apply(fixturePlan(t, e))
			if err != nil || len(jobs) != 1 {
				t.Fatalf("apply: %v %v", jobs, err)
			}
			checkNotesBytes(t, notes, []byte(strings.Replace(before, base, "01 First Song.flac", 1)))
			original, err := os.ReadFile(skipped)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(skipped, append(original, 1), 0644); err != nil {
				t.Fatal(err)
			}
			if _, err := e.Undo(jobs[0], true); err == nil {
				t.Fatal("undo accepted an externally changed fingerprint dependency")
			}
			if err := os.WriteFile(skipped, original, 0644); err != nil {
				t.Fatal(err)
			}
			if _, err := e.Undo(jobs[0], true); err != nil {
				t.Fatal(err)
			}
			checkNotesBytes(t, notes, []byte(before))
		})
	}
}
