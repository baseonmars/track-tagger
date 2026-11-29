package app

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A previously tagged five-track show has two proposed filename changes. Its
// original whole-file MD5s are stale, but both copies of its audio fingerprints
// are still valid. The cleanup log goes into the note with the fingerprints.
func TestRenamePreviouslyTaggedRecordingWithDuplicatedFingerprintList(t *testing.T) {
	e, first := engineFixture(t, Write)
	e.DisableAutomaticChecksums = true
	audio, err := os.ReadFile(first)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(first); err != nil {
		t.Fatal(err)
	}
	titles := []string{"Intro", "First Song", "Second Song", "Third Song", "Outro"}
	basenames := []string{"01 Intro.flac", "02 First.flac", "03 Second.flac", "04 Third Song.flac", "05 Outro.flac"}
	var setlist, fingerprints, renamedFingerprints, sums strings.Builder
	write := func(name string, b []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(e.Source, name), b, 0644); err != nil {
			t.Fatal(err)
		}
	}
	for i, title := range titles {
		audio[26] = byte(i + 1)
		write(basenames[i], audio)
		fmt.Fprintf(&setlist, "%02d. %s\r\n", i+1, title)
		fmt.Fprintf(&fingerprints, "%s:%x\r\n", basenames[i], audio[26:42])
		fmt.Fprintf(&renamedFingerprints, "%02d %s.flac:%x\r\n", i+1, title, audio[26:42])
		fmt.Fprintf(&sums, "%032x *%s\r\n", i+1, basenames[i])
	}
	header := "Artist: Band\r\nDate: 1970-08-18\r\nVenue: Hall\r\nCity: London\r\n" + setlist.String() + "\r\nflac fingerprints:\r\n\r\n"
	write("notes.txt", []byte(header+fingerprints.String()))
	write("show.ffp", []byte(fingerprints.String()))
	write("show.md5", []byte(sums.String()))
	initial := fixturePlan(t, e).Recordings[0]
	for _, track := range initial.Tracks {
		alreadyTagged(t, track.Path, track.Tags, initial.Artwork)
	}
	e.Settle = time.Hour
	old := time.Now().Add(-2 * e.Settle)
	for _, ev := range initial.Evidence {
		if err := os.Chtimes(ev.Path, old, old); err != nil {
			t.Fatal(err)
		}
	}
	plan, err := e.Scan()
	if err != nil || len(plan.Recordings) != 1 {
		t.Fatalf("scan tagged recording: %v", err)
	}
	item := plan.Recordings[0]
	before := map[string]string{}
	for _, ev := range item.Evidence {
		before[ev.Path] = ev.SHA256
	}
	item.RenameFiles, item.CleanupMD5 = true, true
	if err := e.SaveReview(item.ID, item); err != nil {
		t.Fatal(err)
	}
	plan = fixturePlan(t, e)
	preview, err := e.previewChecksumChanges(plan.Recordings[0])
	if err != nil || preview.Blocker != "" {
		t.Fatalf("checksum preview: %+v, %v", preview, err)
	}
	for _, name := range []string{"notes.txt", "show.md5", "show.ffp"} {
		if !strings.Contains(preview.Changes, name) {
			t.Errorf("preview omitted %s: %s", name, preview.Changes)
		}
	}
	jobs, err := e.Apply(plan)
	if err != nil || len(jobs) != 1 {
		t.Fatalf("apply: %v, %v", jobs, err)
	}
	completed, err := e.Scan()
	if err != nil || len(completed.Recordings) != 1 || completed.Recordings[0].Status != "completed" {
		t.Fatalf("immediate scan after rename and checksum updates: %+v, %v", completed.Recordings, err)
	}
	requireAbsent(t, filepath.Join(e.Source, "show.md5"))
	checkNotesBytes(t, filepath.Join(e.Source, "show.ffp"), []byte(renamedFingerprints.String()))
	notes, err := os.ReadFile(filepath.Join(e.Source, "notes.txt"))
	if err != nil || !strings.HasPrefix(string(notes), header+renamedFingerprints.String()) || !strings.Contains(string(notes), "show.md5") {
		t.Fatalf("rewritten show notes: %q, %v", notes, err)
	}
	if _, err := e.Undo(jobs[0], true); err != nil {
		t.Fatal(err)
	}
	for path, hash := range before {
		if got := checkedHash(t, path); got != hash {
			t.Errorf("undo changed %s", filepath.Base(path))
		}
	}
}
