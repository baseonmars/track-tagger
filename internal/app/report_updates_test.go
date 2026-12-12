package app

import (
	"crypto/md5"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSynchronizeReportBatch(t *testing.T) {
	for _, mode := range []Mode{Write, Copy} {
		t.Run(string(mode), func(t *testing.T) {
			e, audio, tone := fingerprintRecording(t, mode)
			e.KeepFilenames = false
			if err := (WebBackend{E: e}).SaveShowNotesSignature(t.Context(), true); err != nil {
				t.Fatal(err)
			}
			notes, err := os.ReadFile(filepath.Join(e.Source, "notes.txt"))
			if err != nil {
				t.Fatal(err)
			}
			ffp := "t01.flac:" + toneFingerprint + "\n"
			fullNotes := string(notes) + "\nshntool tool output:\n\n" + shntoolReport + "\nflac fingerprints:\n\n" + ffp + "\nKeep this prose.\n"
			originals := map[string][]byte{"shntool_len.txt": []byte(shntoolReport), "notes.txt": []byte(strings.ReplaceAll(fullNotes, "7306284", "7306000")), "show.ffp": []byte(ffp), "t01.flac": tone}
			var manifest string
			names := []string{"t01.flac", "shntool_len.txt", "notes.txt", "show.ffp"}
			for _, name := range names {
				manifest += fmt.Sprintf("%x *%s\n", md5.Sum(originals[name]), name)
			}
			originals["show.md5"] = []byte(manifest)
			for name, data := range originals {
				if err := os.WriteFile(filepath.Join(e.Source, name), data, 0644); err != nil {
					t.Fatal(err)
				}
			}
			p := fixturePlan(t, e)
			for name, data := range originals {
				checkNotesBytes(t, filepath.Join(e.Source, name), data)
			}
			jobs, err := e.Apply(p)
			if err != nil || len(jobs) != 1 {
				t.Fatalf("apply: %v %v", jobs, err)
			}
			dest, err := e.destination(audio)
			if err != nil {
				t.Fatal(err)
			}
			out := func(name string) string { return filepath.Join(filepath.Dir(dest), name) }
			const renamed = "01 First Song.flac"
			update := func(s string) []byte { return []byte(strings.ReplaceAll(s, "t01.flac", renamed)) }
			checkNotesBytes(t, out("notes.txt"), update(fullNotes+notesSignature+"\n"))
			checkNotesBytes(t, out("show.ffp"), update(ffp))
			checkNotesBytes(t, out("shntool_len.txt"), update(shntoolReport))
			names[0] = renamed
			manifest = ""
			for _, name := range names {
				data, err := os.ReadFile(out(name))
				if err != nil {
					t.Fatal(err)
				}
				manifest += fmt.Sprintf("%x *%s\n", md5.Sum(data), name)
			}
			checkNotesBytes(t, out("show.md5"), []byte(manifest))
			if mode == Copy {
				for name, data := range originals {
					checkNotesBytes(t, filepath.Join(e.Source, name), data)
				}
			}
			if err := os.WriteFile(out("shntool_len.txt"), []byte("external edit"), 0644); err != nil {
				t.Fatal(err)
			}
			if _, err := e.Undo(jobs[0], true); err == nil {
				t.Fatal("undo overwrote edited report")
			}
			if err := os.WriteFile(out("shntool_len.txt"), update(shntoolReport), 0644); err != nil {
				t.Fatal(err)
			}
			if _, err := e.Undo(jobs[0], true); err != nil {
				t.Fatal(err)
			}
			for name, data := range originals {
				checkNotesBytes(t, filepath.Join(e.Source, name), data)
			}
			requireAbsent(t, out(renamed))
		})
	}
}

func TestRepairStaleReportsWithoutRename(t *testing.T) {
	e, audio, _ := fingerprintRecording(t, Write)
	e.KeepFilenames = false
	const current = "01 First Song.flac"
	if err := os.Rename(audio, filepath.Join(e.Source, current)); err != nil {
		t.Fatal(err)
	}
	notesPath := filepath.Join(e.Source, "notes.txt")
	notes, err := os.ReadFile(notesPath)
	if err != nil {
		t.Fatal(err)
	}
	original := string(notes) + "\nshntool tool output:\n\n" + shntoolReport + "\nflac fingerprints:\n\nt01.flac:" + toneFingerprint + "\n"
	for name, data := range map[string]string{"notes.txt": original, "show.ffp": current + ":" + toneFingerprint + "\n", "shntool_len.txt": shntoolReport} {
		if err := os.WriteFile(filepath.Join(e.Source, name), []byte(data), 0644); err != nil {
			t.Fatal(err)
		}
	}
	jobs, err := e.Apply(fixturePlan(t, e))
	if err != nil || len(jobs) != 1 {
		t.Fatalf("apply: %v %v", jobs, err)
	}
	checkNotesBytes(t, notesPath, []byte(strings.ReplaceAll(original, "t01.flac", current)))
	checkNotesBytes(t, filepath.Join(e.Source, "shntool_len.txt"), []byte(strings.ReplaceAll(shntoolReport, "t01.flac", current)))
	if _, err := e.Undo(jobs[0], true); err != nil {
		t.Fatal(err)
	}
	checkNotesBytes(t, notesPath, []byte(original))
}

func TestReportSyncRejectsUnsafeReferences(t *testing.T) {
	for _, tc := range []struct{ name, report string }{
		{"unmatched track", strings.ReplaceAll(shntoolReport, "t01.flac", "t99.flac")},
		{"wrong digest", shntoolReport + "\nflac fingerprints:\n\nt01 Old.flac:" + strings.Repeat("a", 32) + "\n"},
		{"duplicate aliases", shntoolReport + "\nflac fingerprints:\n\nt01.flac:" + toneFingerprint + "\nt01 Old.flac:" + toneFingerprint + "\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, audio, tone := fingerprintRecording(t, Write)
			e.KeepFilenames = false
			path := filepath.Join(e.Source, "notes.txt")
			notes, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			notes = append(notes, "\nshntool tool output:\n\n"+tc.report...)
			if err := os.WriteFile(path, notes, 0644); err != nil {
				t.Fatal(err)
			}
			it := notesItem(t, e)
			if it.Status != "needs-review" || it.renameBlocked == nil {
				t.Fatalf("unsafe report allowed: %s %v", it.Status, it.ReviewReasons)
			}
			checkNotesBytes(t, path, notes)
			checkNotesBytes(t, audio, tone)
		})
	}
}
