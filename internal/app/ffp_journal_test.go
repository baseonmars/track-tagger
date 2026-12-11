package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"track-tagger/internal/catalog"
	"track-tagger/internal/media"
)

func TestGeneratedFFPJournalAndUndo(t *testing.T) {
	for _, mode := range []Mode{Write, Copy} {
		t.Run(string(mode), func(t *testing.T) {
			e, source, _ := fingerprintRecording(t, mode)
			before, err := media.Inspect(source)
			if err != nil {
				t.Fatal(err)
			}
			plan := fixturePlan(t, e)
			ffp := plan.Recordings[0].FFP
			if ffp == nil || ffp.Action != "Create" {
				t.Fatalf("unexpected fingerprint plan: %+v", ffp)
			}
			requireAbsent(t, ffp.Target)
			jobs, err := e.Apply(plan)
			if err != nil || len(jobs) != 1 {
				t.Fatalf("apply: %v %v", jobs, err)
			}
			want := []byte("t01.flac:" + toneFingerprint + "\n")
			checkNotesBytes(t, ffp.Target, want)
			target, err := e.destination(source)
			if err != nil {
				t.Fatal(err)
			}
			after, err := media.Inspect(target)
			if err != nil || after.AudioHash != before.AudioHash {
				t.Fatalf("audio changed: %+v %v", after, err)
			}
			if mode == Copy {
				requireAbsent(t, ffp.Path)
				if checkedHash(t, source) != before.FileHash {
					t.Fatal("Copy changed source bytes")
				}
			}
			repeated, err := e.Scan()
			if err != nil || len(repeated.Recordings) != 1 || repeated.Recordings[0].Status != "completed" {
				t.Fatalf("repeated scan: %+v %v", repeated, err)
			}
			if other, err := e.Apply(repeated); err != nil || len(other) != 0 {
				t.Fatalf("repeat apply: %v %v", other, err)
			}
			if err = os.WriteFile(ffp.Target, []byte("# external edit\n"), 0644); err != nil {
				t.Fatal(err)
			}
			if _, err = e.Undo(jobs[0], true); err == nil || !strings.Contains(err.Error(), "external edit") {
				t.Fatalf("Undo accepted external edit: %v", err)
			}
			if checkedHash(t, target) != after.FileHash {
				t.Fatal("refused Undo changed audio")
			}
			if err = os.WriteFile(ffp.Target, want, 0644); err != nil {
				t.Fatal(err)
			}
			if _, err = e.Undo(jobs[0], true); err != nil {
				t.Fatal(err)
			}
			requireAbsent(t, ffp.Target)
			if mode == Copy {
				requireAbsent(t, target)
			}
			if checkedHash(t, source) != before.FileHash {
				t.Fatal("Undo did not restore original source bytes")
			}
		})
	}
}

func TestGeneratedFFPResumeAfterTrackPublication(t *testing.T) {
	e, source, _ := fingerprintRecording(t, Write)
	before := checkedHash(t, source)
	item := fixturePlan(t, e).Recordings[0]
	item.RenameFiles = true
	if err := e.SaveReview(item.ID, item); err != nil {
		t.Fatal(err)
	}
	plan := fixturePlan(t, e)
	ffp := plan.Recordings[0].FFP
	if ffp == nil {
		t.Fatal("missing fingerprint plan")
	}
	renamed := filepath.Join(e.Source, "01 First Song.flac")
	e.strictFingerprint = func(path string) (catalog.Evidence, error) {
		if path == renamed {
			return catalog.Evidence{}, errors.New("interrupted after publishing the track")
		}
		return catalog.Fingerprint(path)
	}
	jobs, err := e.Apply(plan)
	if err == nil || !strings.Contains(err.Error(), "interrupted after publishing") || len(jobs) != 1 {
		t.Fatalf("expected interrupted apply: %v %v", jobs, err)
	}
	requireAbsent(t, source)
	requireAbsent(t, ffp.Target)
	published, err := os.Stat(renamed)
	if err != nil {
		t.Fatal(err)
	}
	e.strictFingerprint = nil
	external := []byte("# another program wrote this file\n")
	if err = os.WriteFile(ffp.Target, external, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err = e.Apply(plan); err == nil || !strings.Contains(err.Error(), "destination appeared") {
		t.Fatalf("retry over an external file: %v", err)
	}
	checkNotesBytes(t, ffp.Target, external)
	if err = os.Remove(ffp.Target); err != nil {
		t.Fatal(err)
	}
	if recovered, err := e.Apply(plan); err != nil || !reflect.DeepEqual(recovered, jobs) {
		t.Fatalf("retry apply: %v %v", recovered, err)
	}
	final, err := os.Stat(renamed)
	if err != nil || !os.SameFile(published, final) {
		t.Fatalf("retry rewrote the published FLAC: %v", err)
	}
	checkNotesBytes(t, ffp.Target, []byte("01 First Song.flac:"+toneFingerprint+"\n"))
	if _, err = e.Undo(jobs[0], true); err != nil {
		t.Fatal(err)
	}
	requireAbsent(t, ffp.Target)
	requireAbsent(t, renamed)
	if checkedHash(t, source) != before {
		t.Fatal("Undo did not restore original track")
	}
}

func TestFingerprintConflictResolutionRestoresCompetingFilesOnUndo(t *testing.T) {
	for _, mode := range []Mode{Write, Copy} {
		t.Run(string(mode), func(t *testing.T) {
			e, _, _ := fingerprintRecording(t, mode)
			canonical := filepath.Join(e.Source, filepath.Base(e.Source)+".ffp")
			alternate := filepath.Join(e.Source, "other.ffp")
			canonicalBytes := []byte("# stale checksum\nt01.flac:" + strings.Repeat("0", 32) + "\n")
			alternateBytes := []byte("# alternate list\nmissing.flac:" + toneFingerprint + "\n")
			for path, data := range map[string][]byte{canonical: canonicalBytes, alternate: alternateBytes} {
				if err := os.WriteFile(path, data, 0644); err != nil {
					t.Fatal(err)
				}
			}
			canonicalOutput, err := e.destination(canonical)
			if err != nil {
				t.Fatal(err)
			}
			alternateOutput, err := e.destination(alternate)
			if err != nil {
				t.Fatal(err)
			}
			if mode == Copy {
				// Populate owned copies with the legacy policy so this job
				// must replace and remove prior outputs, rather than omit them.
				e.DisableAutoFFP = true
				seed, err := e.Scan()
				if err != nil || len(seed.Recordings) != 1 {
					t.Fatalf("scan source for owned destination: %+v %v", seed, err)
				}
				approved := seed.Recordings[0]
				if err = e.SaveReview(approved.ID, approved); err != nil {
					t.Fatal(err)
				}
				jobs, err := e.Apply(fixturePlan(t, e))
				if err != nil || len(jobs) != 1 {
					t.Fatalf("seed owned destination: %v %v", jobs, err)
				}
				e.DisableAutoFFP = false
				notes := filepath.Join(e.Source, "notes.txt")
				data, err := os.ReadFile(notes)
				if err != nil {
					t.Fatal(err)
				}
				if err = os.WriteFile(notes, append(data, '\n'), 0644); err != nil {
					t.Fatal(err)
				}
			}
			plan, err := e.Scan()
			if err != nil || len(plan.Recordings) != 1 {
				t.Fatalf("scan: %+v %v", plan, err)
			}
			item := plan.Recordings[0]
			if item.Status != "needs-review" || item.FFP == nil || !strings.Contains(item.FFP.Conflict, "compete") {
				t.Fatalf("unexpected conflict review: %+v", item)
			}
			if err = e.SaveReview(item.ID, item); err != nil {
				t.Fatal(err)
			}
			jobs, err := e.Apply(fixturePlan(t, e))
			if err != nil || len(jobs) != 1 {
				t.Fatalf("apply reviewed conflict: %v %v", jobs, err)
			}
			checkNotesBytes(t, canonicalOutput, []byte("t01.flac:"+toneFingerprint+"\n"))
			requireAbsent(t, alternateOutput)
			if mode == Copy {
				checkNotesBytes(t, canonical, canonicalBytes)
				checkNotesBytes(t, alternate, alternateBytes)
			}
			if _, err = e.Undo(jobs[0], true); err != nil {
				t.Fatal(err)
			}
			checkNotesBytes(t, canonicalOutput, canonicalBytes)
			checkNotesBytes(t, alternateOutput, alternateBytes)
		})
	}
}

func addSecondFFPJournalTrack(t *testing.T, e *Engine, first string) string {
	t.Helper()
	second := filepath.Join(e.Source, "t02.flac")
	data, err := os.ReadFile(first)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(second, data, 0644); err != nil {
		t.Fatal(err)
	}
	notes := filepath.Join(e.Source, "notes.txt")
	data, err = os.ReadFile(notes)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(notes, append(data, []byte("02. Second Song\n")...), 0644); err != nil {
		t.Fatal(err)
	}
	return notes
}

func TestGeneratedCopyUndoRestoresPriorNotesAndSkippedTrack(t *testing.T) {
	e, source, _ := fingerprintRecording(t, Copy)
	notes := addSecondFFPJournalTrack(t, e, source)
	e.DisableAutoFFP = true
	e.KeepFilenames = false
	seed, err := e.Apply(fixturePlan(t, e))
	if err != nil || len(seed) != 1 {
		t.Fatalf("seed prior copy: %v %v", seed, err)
	}
	priorTrack := filepath.Join(e.Destination, "01 First Song.flac")
	priorHash := checkedHash(t, priorTrack)
	priorNotes := filepath.Join(e.Destination, filepath.Base(notes))
	priorNotesBytes, err := os.ReadFile(priorNotes)
	if err != nil {
		t.Fatal(err)
	}
	e.DisableAutoFFP = false
	if err = os.WriteFile(notes, append(append([]byte(nil), priorNotesBytes...), '\n'), 0644); err != nil {
		t.Fatal(err)
	}
	item := fixturePlan(t, e).Recordings[0]
	item.Tracks[0].Skip = true
	if err = e.SaveReview(item.ID, item); err != nil {
		t.Fatal(err)
	}
	plan := fixturePlan(t, e)
	ffp := plan.Recordings[0].FFP
	if ffp == nil || ffp.Action != "Create" {
		t.Fatalf("unexpected fingerprint plan: %+v", ffp)
	}
	jobs, err := e.Apply(plan)
	if err != nil || len(jobs) != 1 {
		t.Fatalf("apply changed copy: %v %v", jobs, err)
	}
	checkNotesBytes(t, ffp.Target, []byte("02 Second Song.flac:"+toneFingerprint+"\n"))
	requireAbsent(t, priorTrack)
	moved := filepath.Join(e.Destination, filepath.Base(source))
	if checkedHash(t, moved) != priorHash {
		t.Fatal("skipped track bytes changed")
	}
	if _, err = e.Undo(jobs[0], true); err != nil {
		t.Fatal(err)
	}
	requireAbsent(t, ffp.Target)
	requireAbsent(t, moved)
	if checkedHash(t, priorTrack) != priorHash {
		t.Fatal("Undo did not restore the skipped prior track")
	}
	checkNotesBytes(t, priorNotes, priorNotesBytes)
}

func TestRepeatedCopyPreservesVerifiedRebuildWhenSourceManifestChanges(t *testing.T) {
	e, source, _ := fingerprintRecording(t, Copy)
	addSecondFFPJournalTrack(t, e, source)
	manifest := filepath.Join(e.Source, "partial.ffp")
	partial := "t01.flac:" + toneFingerprint + "\n"
	if err := os.WriteFile(manifest, []byte(partial), 0644); err != nil {
		t.Fatal(err)
	}
	jobs, err := e.Apply(fixturePlan(t, e))
	if err != nil || len(jobs) != 1 {
		t.Fatalf("first copy: %v %v", jobs, err)
	}
	target, err := e.destination(manifest)
	if err != nil {
		t.Fatal(err)
	}
	want := []byte(partial + "t02.flac:" + toneFingerprint + "\n")
	checkNotesBytes(t, target, want)
	updated := []byte("# revised comment\n" + partial)
	if err = os.WriteFile(manifest, updated, 0644); err != nil {
		t.Fatal(err)
	}
	jobs, err = e.Apply(fixturePlan(t, e))
	if err != nil || len(jobs) != 1 {
		t.Fatalf("second copy: %v %v", jobs, err)
	}
	checkNotesBytes(t, manifest, updated)
	checkNotesBytes(t, target, want)
}

func TestCompletedCopyTracksGeneratedCanonicalFingerprint(t *testing.T) {
	e, source, _ := fingerprintRecording(t, Copy)
	manifestText := []byte("t01.flac:" + toneFingerprint + "\n")
	for _, name := range []string{"first.ffp", "second.ffp"} {
		if err := os.WriteFile(filepath.Join(e.Source, name), manifestText, 0644); err != nil {
			t.Fatal(err)
		}
	}
	plan, err := e.Scan()
	if err != nil || len(plan.Recordings) != 1 {
		t.Fatalf("scan conflicting source: %+v %v", plan, err)
	}
	item := plan.Recordings[0]
	if item.Status != "needs-review" {
		t.Fatalf("expected review, got %s", item.Status)
	}
	if err = e.SaveReview(item.ID, item); err != nil {
		t.Fatal(err)
	}
	jobs, err := e.Apply(fixturePlan(t, e))
	if err != nil || len(jobs) != 1 {
		t.Fatalf("apply reviewed fingerprint: %v %v", jobs, err)
	}
	target := filepath.Join(e.Destination, filepath.Base(e.Source)+".ffp")
	checkNotesBytes(t, target, manifestText)
	complete, err := e.Scan()
	if err != nil || len(complete.Recordings) != 1 || complete.Recordings[0].Status != "completed" {
		t.Fatalf("expected completed recording: %+v %v", complete, err)
	}
	stamps := e.completedOutputs(context.Background(), complete.Recordings[0])
	if _, ok := stamps[target]; !ok {
		t.Fatalf("completed preview omitted generated target: %v", stamps)
	}
	if err = os.WriteFile(target, []byte("# external fingerprint edit\n"), 0644); err != nil {
		t.Fatal(err)
	}
	edited, err := e.Scan()
	if err != nil || len(edited.Recordings) != 1 || edited.Recordings[0].Status != "needs-review" ||
		!strings.Contains(strings.Join(edited.Recordings[0].ReviewReasons, "\n"), "external edit") {
		t.Fatalf("external fingerprint edit was not surfaced: %+v %v", edited, err)
	}
	if err = os.Remove(target); err != nil {
		t.Fatal(err)
	}
	backfill := fixturePlan(t, e)
	if !backfill.Recordings[0].FFPOnly || backfill.Recordings[0].FFP == nil {
		t.Fatalf("missing generated fingerprint did not schedule sidecar repair: %+v", backfill)
	}
	audio := filepath.Join(e.Destination, filepath.Base(source))
	before, err := os.Stat(audio)
	if err != nil {
		t.Fatal(err)
	}
	jobs, err = e.Apply(backfill)
	if err != nil || len(jobs) != 1 {
		t.Fatalf("apply fingerprint repair: %v %v", jobs, err)
	}
	after, err := os.Stat(audio)
	if err != nil || !os.SameFile(before, after) {
		t.Fatalf("fingerprint repair rewrote a copied FLAC: %v", err)
	}
	checkNotesBytes(t, target, manifestText)
	for _, name := range []string{"first.ffp", "second.ffp"} {
		checkNotesBytes(t, filepath.Join(e.Source, name), manifestText)
		requireAbsent(t, filepath.Join(e.Destination, name))
	}
}

func TestNestedFFPUndoChecksUnchangedSiblingTrack(t *testing.T) {
	e, source, tone := fingerprintRecording(t, Write)
	firstSet := filepath.Join(e.Source, "disc 1")
	secondSet := filepath.Join(e.Source, "disc 2")
	for _, dir := range []string{firstSet, secondSet} {
		if err := os.Mkdir(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Rename(source, filepath.Join(firstSet, "t01.flac")); err != nil {
		t.Fatal(err)
	}
	sibling := filepath.Join(secondSet, "t01.flac")
	if err := os.WriteFile(sibling, tone, 0644); err != nil {
		t.Fatal(err)
	}
	notes := filepath.Join(e.Source, "notes.txt")
	if err := os.WriteFile(notes, []byte("Artist: Band\nDate: 1970-01-20\nVenue: Hall\nCity: London\nSet 1\n01. First Song\nSet 2\n01. Second Song\n"), 0644); err != nil {
		t.Fatal(err)
	}
	e.DisableAutoFFP = true
	if jobs, err := e.Apply(fixturePlan(t, e)); err != nil || len(jobs) != 1 {
		t.Fatalf("tag audio: %v %v", jobs, err)
	}
	tagged, err := os.ReadFile(sibling)
	if err != nil {
		t.Fatal(err)
	}
	manifest := filepath.Join(firstSet, "show.ffp")
	prior := []byte("../disc 2/t01.flac:" + toneFingerprint + "\n")
	if err := os.WriteFile(manifest, prior, 0644); err != nil {
		t.Fatal(err)
	}
	e.DisableAutoFFP = false
	jobs, err := e.Apply(fixturePlan(t, e))
	if err != nil || len(jobs) != 1 {
		t.Fatalf("rebuild fingerprint: %v %v", jobs, err)
	}
	rebuilt := append([]byte("t01.flac:"+toneFingerprint+"\n"), prior...)
	checkNotesBytes(t, manifest, rebuilt)
	if err := os.WriteFile(sibling, append(append([]byte(nil), tagged...), 1), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Undo(jobs[0], true); err == nil || !strings.Contains(err.Error(), "file referenced by a checksum manifest changed") {
		t.Fatalf("expected undo to refuse the changed sibling track: %v", err)
	}
	checkNotesBytes(t, manifest, rebuilt)
	if err := os.WriteFile(sibling, tagged, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Undo(jobs[0], true); err != nil {
		t.Fatal(err)
	}
	checkNotesBytes(t, manifest, prior)
}
