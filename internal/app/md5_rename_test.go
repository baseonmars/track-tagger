package app

import (
	"bytes"
	"crypto/md5"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRenameUpdatesMixedMD5FromStagedRecording(t *testing.T) {
	for _, mode := range []Mode{Write, Copy} {
		t.Run(string(mode), func(t *testing.T) {
			e, audio := engineFixture(t, mode)
			read := func(path string) []byte {
				t.Helper()
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				return data
			}
			write := func(path string, data []byte) {
				t.Helper()
				if err := os.WriteFile(path, data, 0640); err != nil {
					t.Fatal(err)
				}
			}
			audioOriginal := read(audio)
			pcm := [16]byte{0x01, 0xef, 0x45}
			copy(audioOriginal[26:42], pcm[:])
			write(audio, audioOriginal)
			ffp := filepath.Join(e.Source, "show.ffp")
			ffpOriginal := []byte(fmt.Sprintf("t01.flac:%x\r\n", pcm))
			write(ffp, ffpOriginal)
			notes := filepath.Join(e.Source, "notes.txt")
			notesOriginal := read(notes)
			art := filepath.Join(e.Source, "image.png")
			var imageBytes bytes.Buffer
			if err := png.Encode(&imageBytes, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
				t.Fatal(err)
			}
			artOriginal := imageBytes.Bytes()
			write(art, artOriginal)
			all, allOriginal := writeRenameManifest(t, audio, "obsolete.md5", "%x *%s\r\n")
			mixed := filepath.Join(e.Source, "mixed.md5")
			format := "# recording\r\n%X *%s\r\nMD5 (show.ffp) = %x\n%x  notes.txt\r\n%x  image.png"
			checksums := func(name string, audioBytes, ffpBytes, notesBytes, artBytes []byte) []byte {
				return []byte(fmt.Sprintf(format, md5.Sum(audioBytes), name, md5.Sum(ffpBytes), md5.Sum(notesBytes), md5.Sum(artBytes)))
			}
			mixedOriginal := checksums(filepath.Base(audio), audioOriginal, ffpOriginal, notesOriginal, artOriginal)
			write(mixed, mixedOriginal)
			item := fixturePlan(t, e).Recordings[0]
			item.RenameFiles, item.CleanupMD5 = true, true
			if err := e.SaveReview(item.ID, item); err != nil {
				t.Fatal(err)
			}
			jobs, err := e.Apply(fixturePlan(t, e))
			if err != nil || len(jobs) != 1 {
				t.Fatalf("apply: %v, %v", jobs, err)
			}
			output := func(path string) string {
				t.Helper()
				out, err := e.destination(path)
				if err != nil {
					t.Fatal(err)
				}
				return out
			}
			newName := "01 First Song.flac"
			outAudio := filepath.Join(filepath.Dir(output(audio)), newName)
			newFFP := []byte(fmt.Sprintf("%s:%x\r\n", newName, pcm))
			checkNotesBytes(t, output(ffp), newFFP)
			requireAbsent(t, output(all))
			want := checksums(newName, read(outAudio), newFFP, read(output(notes)), artOriginal)
			checkNotesBytes(t, output(mixed), want)
			if mode == Copy {
				checkNotesBytes(t, audio, audioOriginal)
				checkNotesBytes(t, ffp, ffpOriginal)
				checkNotesBytes(t, mixed, mixedOriginal)
				checkNotesBytes(t, notes, notesOriginal)
			}
			if _, err := e.Undo(jobs[0], true); err != nil {
				t.Fatal(err)
			}
			requireAbsent(t, outAudio)
			for path, original := range map[string][]byte{audio: audioOriginal, ffp: ffpOriginal, mixed: mixedOriginal, all: allOriginal, notes: notesOriginal, art: artOriginal} {
				checkNotesBytes(t, path, original)
			}
		})
	}
}

func TestRenameMD5RejectsDuplicateEntries(t *testing.T) {
	e, audio := engineFixture(t, Write)
	e.DisableAutomaticChecksums = true
	manifest, original := writeRenameManifest(t, audio, "checksums.md5", "%x *%s\r\n")
	if err := os.WriteFile(manifest, append(original, original...), 0640); err != nil {
		t.Fatal(err)
	}
	item := fixturePlan(t, e).Recordings[0]
	item.Reviewed, item.RenameFiles, item.CleanupMD5 = true, true, true
	removals, err := e.planMD5(item)
	if err != nil || len(removals) != 0 {
		t.Fatalf("duplicate entries must preclude manifest removal, got %v, %v", removals, err)
	}
	if _, err := planRenameMD5(item, manifest); err == nil {
		t.Fatal("duplicate entries must preclude manifest updates")
	}
}

func TestWriteRetagRefreshesPreviouslyManagedMD5(t *testing.T) {
	e, audio := engineFixture(t, Write)
	e.DisableAutomaticChecksums = true
	read := func(path string) []byte {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	manifest := filepath.Join(e.Source, "mixed.md5")
	notes := read(filepath.Join(e.Source, "notes.txt"))
	format := func(audioPath string, content []byte) []byte {
		return []byte(fmt.Sprintf("%x *%s\n%x *notes.txt\n", md5.Sum(content), filepath.Base(audioPath), md5.Sum(notes)))
	}
	if err := os.WriteFile(manifest, format(audio, read(audio)), 0640); err != nil {
		t.Fatal(err)
	}
	item := fixturePlan(t, e).Recordings[0]
	item.RenameFiles, item.CleanupMD5 = true, true
	if err := e.SaveReview(item.ID, item); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Apply(fixturePlan(t, e)); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(e.Source, "01 First Song.flac")
	before := read(target)
	checkNotesBytes(t, manifest, format(target, before))

	plan, err := e.Scan()
	if err != nil || len(plan.Recordings) != 1 || plan.Recordings[0].Status != "completed" {
		t.Fatalf("expected completed recording: %v, %v", plan, err)
	}
	item = plan.Recordings[0]
	item.RenameFiles, item.CleanupMD5 = false, false
	item.Artist = "Edited Artist"
	if err = e.SaveReview(item.ID, item); err != nil {
		t.Fatal(err)
	}
	if _, err = e.Apply(fixturePlan(t, e)); err == nil || !strings.Contains(err.Error(), "requires approval") {
		t.Fatalf("expected approval to be required for updating the manifest: %v", err)
	}
	checkNotesBytes(t, target, before)
	checkNotesBytes(t, manifest, format(target, before))

	item = fixturePlan(t, e).Recordings[0]
	item.CleanupMD5 = true
	if err = e.SaveReview(item.ID, item); err != nil {
		t.Fatal(err)
	}
	jobs, err := e.Apply(fixturePlan(t, e))
	if err != nil || len(jobs) != 1 {
		t.Fatalf("apply: %v, %v", jobs, err)
	}
	if after := read(target); bytes.Equal(after, before) {
		t.Fatal("retag did not change the audio file's metadata")
	} else {
		checkNotesBytes(t, manifest, format(target, after))
	}
	requireAbsent(t, audio)
	if _, err = e.Undo(jobs[0], true); err != nil {
		t.Fatal(err)
	}
	checkNotesBytes(t, target, before)
	checkNotesBytes(t, manifest, format(target, before))
}
