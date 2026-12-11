package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCopyFingerprintTransitionRequiresReviewAndRestoresPriorOutput(t *testing.T) {
	for _, generated := range []bool{true, false} {
		name := "source-named"
		if generated {
			name = "generated"
		}
		t.Run(name, func(t *testing.T) {
			e, source, _ := fingerprintRecording(t, Copy)
			originalName := "old.ffp"
			priorBytes := []byte("# original source note\r\nt01.flac:" + toneFingerprint + "\r\n")
			if generated {
				originalName = filepath.Base(e.Source) + ".ffp"
				priorBytes = []byte("t01.flac:" + toneFingerprint + "\n")
			} else if err := os.WriteFile(filepath.Join(e.Source, originalName), priorBytes, 0644); err != nil {
				t.Fatal(err)
			}
			prior := filepath.Join(e.Destination, originalName)
			jobs, err := e.Apply(fixturePlan(t, e))
			if err != nil || len(jobs) != 1 {
				t.Fatalf("first copy: %v %v", jobs, err)
			}
			checkNotesBytes(t, prior, priorBytes)
			audio := filepath.Join(e.Destination, filepath.Base(source))
			priorAudio := checkedHash(t, audio)
			if !generated {
				if err = os.Remove(filepath.Join(e.Source, originalName)); err != nil {
					t.Fatal(err)
				}
			}
			sourceManifest := filepath.Join(e.Source, "taper.ffp")
			target := filepath.Join(e.Destination, "taper.ffp")
			revised := []byte("# taper's original fingerprints\r\nt01.flac:" + toneFingerprint + "\r\n")
			if err = os.WriteFile(sourceManifest, revised, 0644); err != nil {
				t.Fatal(err)
			}
			unapproved, err := e.Scan()
			if err != nil || len(unapproved.Recordings) != 1 {
				t.Fatalf("scan revised copy: %+v %v", unapproved, err)
			}
			item := unapproved.Recordings[0]
			if item.Status != "needs-review" || item.FFP == nil || item.FFP.Action != "" || item.FFP.RemoveOwned[prior] != hashBytes(priorBytes) {
				t.Fatalf("competing destination fingerprint was not surfaced: %+v", item.FFP)
			}
			if jobs, err = e.Apply(unapproved); err != nil || len(jobs) != 0 {
				t.Fatalf("unapproved transition: %v %v", jobs, err)
			}
			checkNotesBytes(t, prior, priorBytes)
			requireAbsent(t, target)
			if err = e.SaveReview(item.ID, item); err != nil {
				t.Fatal(err)
			}
			approved := fixturePlan(t, e)
			external := []byte("# external edit\n")
			if err = os.WriteFile(prior, external, 0644); err != nil {
				t.Fatal(err)
			}
			if jobs, err = e.Apply(approved); err == nil || !strings.Contains(err.Error(), "external edit") || len(jobs) != 0 {
				t.Fatalf("transition accepted an external edit: %v %v", jobs, err)
			}
			checkNotesBytes(t, prior, external)
			requireAbsent(t, target)
			if err = os.WriteFile(prior, priorBytes, 0644); err != nil {
				t.Fatal(err)
			}
			jobs, err = e.Apply(approved)
			if err != nil || len(jobs) != 1 {
				t.Fatalf("apply reviewed copy transition: %v %v", jobs, err)
			}
			checkNotesBytes(t, target, revised)
			checkNotesBytes(t, sourceManifest, revised)
			requireAbsent(t, prior)
			repeated, err := e.Scan()
			if err != nil || len(repeated.Recordings) != 1 || repeated.Recordings[0].Status != "completed" {
				t.Fatalf("completed transition was scheduled again: %+v %v", repeated, err)
			}
			if again, err := e.Apply(repeated); err != nil || len(again) != 0 {
				t.Fatalf("repeat apply: %v %v", again, err)
			}
			if _, err = e.Undo(jobs[0], true); err != nil {
				t.Fatal(err)
			}
			checkNotesBytes(t, prior, priorBytes)
			checkNotesBytes(t, sourceManifest, revised)
			requireAbsent(t, target)
			if checkedHash(t, audio) != priorAudio {
				t.Fatal("transition and Undo did not preserve prior copy audio")
			}
		})
	}
}
