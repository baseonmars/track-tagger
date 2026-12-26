package app

import (
	"crypto/md5"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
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

func TestShntoolAfterEmbeddedFingerprints(t *testing.T) {
	const row = "0:55.173 31779884 B cxx -- ---xx flac 0.6636 t01.flac"
	for _, tc := range []struct {
		name, report string
		renames      int
	}{
		{"complete table", testShntoolHeader + "\n" + row + "\n0:55.173 31779884 B 0.6636 (1 file)\n", 2},
		{"headerless row", row + "\n", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, _, _ := fingerprintRecording(t, Write)
			e.KeepFilenames = false
			path := filepath.Join(e.Source, "notes.txt")
			notes, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			ffp := "t01.flac:" + toneFingerprint + "\n"
			before := string(notes) + "\nFLAC fingerprints:\n" + ffp + tc.report
			if err := os.WriteFile(path, []byte(before), 0644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(e.Source, "show.ffp"), []byte(ffp), 0644); err != nil {
				t.Fatal(err)
			}
			if _, err := e.Apply(fixturePlan(t, e)); err != nil {
				t.Fatal(err)
			}
			checkNotesBytes(t, path, []byte(strings.Replace(before, "t01.flac", "01 First Song.flac", tc.renames)))
		})
	}
}

func TestShntoolPastedAsFingerprintsBlocksRename(t *testing.T) {
	const row = "0:55.173 31779884 B cxx -- ---xx flac 0.6636 t01.flac\n"
	const table = testShntoolHeader + "\n" + row + "0:55.173 31779884 B 0.6636 (1 file)\n"
	for _, tc := range []struct{ name, report, want string }{
		{"duplicate table", "shntool output:\n" + table + "\nFLAC fingerprints:\n\n" + table, "multiple shntool tables in notes.txt. Check for a duplicate paste"},
		{"single table", "FLAC fingerprints:\n\n" + table, "appears under FLAC fingerprints"},
		{"headerless row", "FLAC fingerprints:\n" + row, "appears under FLAC fingerprints"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, audio, tone := fingerprintRecording(t, Write)
			e.KeepFilenames = false
			path := filepath.Join(e.Source, "notes.txt")
			notes, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			notes = append(notes, "\n"+tc.report...)
			if err := os.WriteFile(path, notes, 0644); err != nil {
				t.Fatal(err)
			}
			item := notesItem(t, e)
			reasons := strings.Join(item.ReviewReasons, "\n")
			if item.Status != "needs-review" || item.renameBlocked == nil || !strings.Contains(reasons, tc.want) || !strings.Contains(reasons, "restore the original FLAC fingerprint list") {
				t.Fatalf("expected blocked rename with guidance, got %s: %s", item.Status, reasons)
			}
			checkNotesBytes(t, path, notes)
			checkNotesBytes(t, audio, tone)
			requireAbsent(t, filepath.Join(e.Source, "01 First Song.flac"))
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
		{"missing digest before table", "flac fingerprints:\nt01.flac\n" + shntoolReport},
		{"wrong digest before table", "flac fingerprints:\nt01.flac:" + strings.Repeat("a", 32) + "\n" + shntoolReport},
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

func TestCompletedReportRepairRequiresReview(t *testing.T) {
	for _, mode := range []Mode{Write, Copy} {
		t.Run(string(mode), func(t *testing.T) {
			e, audio, _ := fingerprintRecording(t, mode)
			const name = "01 First Song.flac"
			current := filepath.Join(e.Source, name)
			if err := os.Rename(audio, current); err != nil {
				t.Fatal(err)
			}
			report := filepath.Join(e.Source, "shntool_len.txt")
			if err := os.WriteFile(report, []byte(shntoolReport), 0644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(e.Source, "show.ffp"), []byte(name+":"+toneFingerprint+"\n"), 0644); err != nil {
				t.Fatal(err)
			}
			if _, err := e.Apply(fixturePlan(t, e)); err != nil {
				t.Fatal(err)
			}
			if it := notesItem(t, e); it.Status != "completed" {
				t.Fatalf("kept names: %s %v", it.Status, it.ReviewReasons)
			}
			target, err := e.destination(current)
			if err != nil {
				t.Fatal(err)
			}
			hash := checkedHash(t, target)
			e.KeepFilenames = false
			e.Settle = time.Hour
			if it := notesItem(t, e); it.Status != "waiting" {
				t.Fatalf("settling: %s %v", it.Status, it.ReviewReasons)
			}
			e.Settle = 0
			it := notesItem(t, e)
			if it.Status != "needs-review" || it.Reviewed || !strings.Contains(strings.Join(it.ReviewReasons, " "), "outdated report") {
				t.Fatalf("repair status %s %v", it.Status, it.ReviewReasons)
			}
			if jobs, err := e.Apply(Plan{Version: 1, Source: e.Source, Recordings: []Item{it}}); err != nil || len(jobs) != 0 {
				t.Fatalf("unexpected auto repair: %v %v", jobs, err)
			}
			destReport, err := e.destination(report)
			if err != nil {
				t.Fatal(err)
			}
			checkNotesBytes(t, destReport, []byte(shntoolReport))
			if err := e.SaveReview(it.ID, it); err != nil {
				t.Fatal(err)
			}
			p := fixturePlan(t, e)
			if !p.Recordings[0].Reviewed || strings.Contains(strings.Join(p.Recordings[0].ReviewReasons, " "), "outdated report") {
				t.Fatal("missing reviewed repair")
			}
			if jobs, err := e.Apply(p); err != nil || len(jobs) != 1 {
				t.Fatalf("repair: %v %v", jobs, err)
			}
			checkNotesBytes(t, destReport, []byte(strings.ReplaceAll(shntoolReport, "t01.flac", name)))
			if mode == Copy {
				checkNotesBytes(t, report, []byte(shntoolReport))
			}
			if hash != checkedHash(t, target) {
				t.Fatal("report repair changed audio")
			}
			if it := notesItem(t, e); it.Status != "completed" {
				t.Fatalf("repeated scan: %s %v", it.Status, it.ReviewReasons)
			}
		})
	}
}

func TestCompletedReportCacheVersion(t *testing.T) {
	snapshot := completedPreview{Version: 8}
	if !snapshot.currentVersion() {
		t.Fatal("unaffected kept names should reuse cache")
	}
	snapshot.Item.RenameFiles = true
	if snapshot.currentVersion() {
		t.Fatal("stale report cache bypassed recheck")
	}
}

func TestCompletedReportRepairAfterFingerprintBackfill(t *testing.T) {
	e, audio, _ := fingerprintRecording(t, Write)
	e.DisableAutoFFP = true
	const name = "01 First Song.flac"
	current := filepath.Join(e.Source, name)
	if err := os.Rename(audio, current); err != nil {
		t.Fatal(err)
	}
	report := filepath.Join(e.Source, "shntool_len.txt")
	if err := os.WriteFile(report, []byte(shntoolReport), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Apply(fixturePlan(t, e)); err != nil {
		t.Fatal(err)
	}
	hash := checkedHash(t, current)
	e.KeepFilenames = false
	e.DisableAutoFFP = false
	p := fixturePlan(t, e)
	if !p.Recordings[0].FFPOnly {
		t.Fatal("report check displaced fingerprint backfill")
	}
	if _, err := e.Apply(p); err != nil {
		t.Fatal(err)
	}
	checkNotesBytes(t, report, []byte(shntoolReport))
	if checkedHash(t, current) != hash {
		t.Fatal("backfill changed completed audio")
	}
	it := notesItem(t, e)
	if it.Status != "needs-review" || it.FFPOnly || !strings.Contains(strings.Join(it.ReviewReasons, " "), "outdated report") {
		t.Fatalf("missing report repair after backfill: %s %v", it.Status, it.ReviewReasons)
	}
	// A review persisted before report synchronization cannot approve the repair.
	it.Reviewed = true
	it.ReviewReasons = nil
	if err := e.store.saveReview(it.ID, evidence(it.Recording), it); err != nil {
		t.Fatal(err)
	}
	if it = notesItem(t, e); it.Status != "needs-review" || it.Reviewed {
		t.Fatalf("old approval authorized a new repair: %s %v", it.Status, it.ReviewReasons)
	}
	if err := e.SaveReview(it.ID, it); err != nil {
		t.Fatal(err)
	}
	if it = notesItem(t, e); it.Status != "ready" || !it.Reviewed {
		t.Fatalf("fresh approval ignored: %s %v", it.Status, it.ReviewReasons)
	}
}

func TestSaveReviewVerifiesStaleEmbeddedFingerprint(t *testing.T) {
	e, audio, tone := fingerprintRecording(t, Write)
	e.DisableAutoFFP = true
	tone[len(tone)-5] ^= 1
	if err := os.WriteFile(audio, tone, 0644); err != nil {
		t.Fatal(err)
	}
	notesPath := filepath.Join(e.Source, "notes.txt")
	notes, err := os.ReadFile(notesPath)
	if err != nil {
		t.Fatal(err)
	}
	notes = append(notes, "\nflac fingerprints:\n\nt01 Old.flac:"+toneFingerprint+"\n"...)
	if err := os.WriteFile(notesPath, notes, 0644); err != nil {
		t.Fatal(err)
	}
	it := fixturePlan(t, e).Recordings[0]
	it.RenameFiles = true
	if err := e.SaveReview(it.ID, it); err == nil || !strings.Contains(err.Error(), "verify PCM checksum") {
		t.Fatalf("corrupt audio accepted for old reference: %v", err)
	}
	if after := notesItem(t, e); after.Reviewed {
		t.Fatal("failed review persisted")
	}
	checkNotesBytes(t, notesPath, notes)
}
