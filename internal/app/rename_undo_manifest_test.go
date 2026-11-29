package app

import (
	"crypto/md5"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRenameUndoChecksUnmodifiedManifestReferences(t *testing.T) {
	for _, mode := range []Mode{Write, Copy} {
		t.Run(string(mode), func(t *testing.T) {
			e, audio := engineFixture(t, mode)
			// Begin with a valid ordinary copy so Undo would restore its MD5
			// instead of removing a newly created copy of the manifest.
			if mode == Copy {
				alreadyTagged(t, audio, fixturePlan(t, e).Recordings[0].Tracks[0].Tags, "")
			}
			originalAudio, err := os.ReadFile(audio)
			if err != nil {
				t.Fatal(err)
			}
			write := func(path, content string) {
				t.Helper()
				if err := os.WriteFile(path, []byte(content), 0644); err != nil {
					t.Fatal(err)
				}
			}
			const companionText = "reference file"
			companion := filepath.Join(e.Source, "art-description.log")
			write(companion, companionText)
			manifest := filepath.Join(e.Source, "mixed.md5")
			original := fmt.Sprintf("%x *t01.flac\n%x *art-description.log\n", md5.Sum(originalAudio), md5.Sum([]byte(companionText)))
			write(manifest, original)
			if mode == Copy {
				if _, err = e.Apply(fixturePlan(t, e)); err != nil {
					t.Fatal(err)
				}
			}
			plan, err := e.Scan()
			if err != nil {
				t.Fatal(err)
			}
			item := plan.Recordings[0]
			item.RenameFiles, item.CleanupMD5 = true, true
			if err = e.SaveReview(item.ID, item); err != nil {
				t.Fatal(err)
			}
			jobs, err := e.Apply(fixturePlan(t, e))
			if err != nil || len(jobs) != 1 {
				t.Fatalf("apply: %v, %v", jobs, err)
			}
			dst := func(src string) string {
				t.Helper()
				path, err := e.destination(src)
				if err != nil {
					t.Fatal(err)
				}
				return path
			}
			renamed := filepath.Join(filepath.Dir(dst(audio)), "01 First Song.flac")
			after := checkedHash(t, renamed)
			manifestAfter := checkedHash(t, dst(manifest))
			write(dst(companion), "external edit")
			if _, err = e.Undo(jobs[0], true); err == nil || !strings.Contains(err.Error(), "file referenced by a checksum manifest changed") {
				t.Fatalf("expected refusal to restore an invalid manifest: %v", err)
			}
			if checkedHash(t, renamed) != after || checkedHash(t, dst(manifest)) != manifestAfter {
				t.Fatal("refused Undo changed the recording")
			}
			write(dst(companion), companionText)
			if mode == Copy {
				// The original source is not required when restoring a valid
				// prior copy in the destination.
				requireAbsent(t, filepath.Join(e.Source, "01 First Song.flac"))
				if err := os.Remove(companion); err != nil {
					t.Fatal(err)
				}
			}
			if _, err = e.Undo(jobs[0], true); err != nil {
				t.Fatal(err)
			}
			requireAbsent(t, renamed)
			checkNotesBytes(t, dst(audio), originalAudio)
			checkNotesBytes(t, dst(manifest), []byte(original))
		})
	}
}

func TestRenameUndoChecksUnchangedFingerprintTrack(t *testing.T) {
	e, audio := engineFixture(t, Write)
	data, err := os.ReadFile(audio)
	if err != nil {
		t.Fatal(err)
	}
	pcm := [16]byte{1, 2, 3}
	copy(data[26:42], pcm[:])
	write := func(path string, data []byte) {
		t.Helper()
		if err := os.WriteFile(path, data, 0644); err != nil {
			t.Fatal(err)
		}
	}
	write(audio, data)
	second := filepath.Join(e.Source, "t02.flac")
	write(second, data)
	notes := filepath.Join(e.Source, "notes.txt")
	write(notes, []byte("Artist: Band\nDate: 1970-01-20\nVenue: Hall\nCity: London\n01. First Song\n02. Second Song\n"))
	fingerprint := filepath.Join(e.Source, "show.ffp")
	original := []byte(fmt.Sprintf("t01.flac:%x\nt02.flac:%x\n", pcm, pcm))
	write(fingerprint, original)

	item := fixturePlan(t, e).Recordings[0]
	item.RenameFiles = true
	item.Tracks[1].Skip = true
	if err = e.SaveReview(item.ID, item); err != nil {
		t.Fatal(err)
	}
	jobs, err := e.Apply(fixturePlan(t, e))
	if err != nil || len(jobs) != 1 {
		t.Fatalf("apply: %v, %v", jobs, err)
	}
	write(second, append(append([]byte(nil), data...), 0))
	if _, err = e.Undo(jobs[0], true); err == nil || !strings.Contains(err.Error(), "file referenced by a checksum manifest changed") {
		t.Fatalf("expected refusal to restore a fingerprint for an edited track: %v", err)
	}
	write(second, data)
	if _, err = e.Undo(jobs[0], true); err != nil {
		t.Fatal(err)
	}
	checkNotesBytes(t, fingerprint, original)
}
