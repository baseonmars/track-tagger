package app

import (
	"bytes"
	"context"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func notesItem(t *testing.T, e *Engine) Item {
	t.Helper()
	p, err := e.Scan()
	if err != nil || len(p.Recordings) != 1 {
		t.Fatalf("scan: %+v, %v", p, err)
	}
	return p.Recordings[0]
}

func checkNotesBytes(t *testing.T, path string, want []byte) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("%s: got %q, %v, want %q", path, got, err, want)
	}
}

func TestRecordingWithoutShowNotesPassesUntilNotesArrive(t *testing.T) {
	for _, mode := range []Mode{DryRun, Write, Copy} {
		t.Run(string(mode), func(t *testing.T) {
			e, audio := engineFixture(t, mode)
			notes := filepath.Join(e.Source, "notes.txt")
			original, err := os.ReadFile(notes)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(notes); err != nil {
				t.Fatal(err)
			}
			if mode == Copy {
				if err := os.WriteFile(filepath.Join(e.Source, "durations.nfo"), []byte(shntoolReport), 0644); err != nil {
					t.Fatal(err)
				}
			}
			before := checkedHash(t, audio)
			item := notesItem(t, e)
			if item.Status != "completed" || !item.NoShowNotes || len(item.ReviewReasons) != 0 {
				t.Fatalf("expected pass-through completion: %+v", item)
			}
			if mode != DryRun {
				p := Plan{Version: 1, Source: e.Source, Recordings: []Item{item}}
				if jobs, err := e.Apply(p); err != nil || len(jobs) != 0 {
					t.Fatalf("pass-through apply: %v, %v", jobs, err)
				}
				if jobs, err := e.store.History(); err != nil || len(jobs) != 0 {
					t.Fatalf("pass-through history: %v, %v", jobs, err)
				}
			}
			if _, err := os.Stat(e.Destination); !os.IsNotExist(err) {
				t.Fatalf("expected no destination, stat returned %v", err)
			}
			if got := checkedHash(t, audio); got != before {
				t.Fatalf("pass-through changed the source: %s != %s", got, before)
			}
			if err := os.WriteFile(notes, original, 0644); err != nil {
				t.Fatal(err)
			}
			after := notesItem(t, e)
			if after.Status != "ready" || after.NoShowNotes || after.Fingerprint == item.Fingerprint || after.Tracks[0].Title != "First Song" {
				t.Fatalf("expected ordinary tagging after notes arrive: %+v", after)
			}
		})
	}
}

func TestRecordingWithoutShowNotesCanBeTaggedManually(t *testing.T) {
	e, audio := engineFixture(t, Write)
	if err := os.Remove(filepath.Join(e.Source, "notes.txt")); err != nil {
		t.Fatal(err)
	}
	w := realWeb(t, e, true)
	_, page := w.recordingPage()
	if !strings.Contains(page, "No show notes found. The recording was left untouched.") || strings.Contains(page, "What needs checking") {
		t.Fatalf("recording page did not explain pass-through completion: %s", page)
	}
	form := renderedForm(t, page, "/review")
	form.Set("approve", "yes")
	form.Set("artist", "Album Artist")
	form.Set("album", "Studio Album")
	form.Set("date_unknown", "yes")
	form.Set("track_title", "First Song")
	before := checkedHash(t, audio)
	w.request(http.MethodPost, "/apply", form, http.StatusSeeOther)
	if checkedHash(t, audio) == before {
		t.Fatal("approved manual tagging did not change metadata")
	}
	item := notesItem(t, e)
	if item.Status != "completed" || item.NoShowNotes || !item.Reviewed {
		t.Fatalf("manual tagging should use tracked completion: %+v", item)
	}
}

func TestNoShowNotesPreservesWaitingAndReviewSafeguards(t *testing.T) {
	t.Run("incomplete transfer", func(t *testing.T) {
		e, _ := engineFixture(t, Write)
		if err := os.Rename(filepath.Join(e.Source, "notes.txt"), filepath.Join(e.Source, "notes.txt.part")); err != nil {
			t.Fatal(err)
		}
		if item := notesItem(t, e); item.Status != "waiting" || item.NoShowNotes {
			t.Fatalf("expected an incomplete transfer to wait: %+v", item)
		}
	})
	t.Run("stale review", func(t *testing.T) {
		e, _ := engineFixture(t, Write)
		item := notesItem(t, e)
		if err := e.SaveReview(item.ID, item); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(filepath.Join(e.Source, "notes.txt")); err != nil {
			t.Fatal(err)
		}
		current := notesItem(t, e)
		if current.Status != "needs-review" || current.NoShowNotes || current.Reviewed || !strings.Contains(strings.Join(current.ReviewReasons, "\n"), "saved review is stale") {
			t.Fatalf("expected stale-review warning: %+v", current)
		}
	})
}

func TestAppendNotesLinesPreservesBytesAndLineEndings(t *testing.T) {
	for _, tc := range []struct{ original, suffix string }{
		{"\uFEFFArtist: Björk\r\nCredits: Tape holder\r\n", notesSignature + "\r\n"},
		{"Credits: Ren\xe9\r\n01. First Song", "\r\n" + notesSignature},
		{"01. First Song\rCredits: Tape holder\r", notesSignature + "\r"},
		{"01. First Song", "\n" + notesSignature},
		{"Credits\n " + notesSignature + "\t\n", ""},
	} {
		got, err := appendNotesLines([]byte(tc.original), notesSignature)
		if err != nil || string(got) != tc.original+tc.suffix {
			t.Fatalf("%q: got %q, %v; want %q", tc.original, got, err, tc.original+tc.suffix)
		}
	}
	if _, err := appendNotesLines([]byte{0xff, 0xfe, 'c', 0}, notesSignature); err == nil {
		t.Fatal("edited unsupported encoding")
	}
}

func TestShowNotesSettingSchedulesCompletedWrite(t *testing.T) {
	ctx := context.Background()
	e, _ := engineFixture(t, Write)
	w := WebBackend{E: e}
	source := filepath.Join(e.Source, "notes.txt")
	original := []byte("Artist: Band\r\nDate: 1970-01-20\r\nVenue: Hall\r\nCity: London\r\n01. First Song\r\nCredits: Ren\xe9")
	if err := os.WriteFile(source, original, 0644); err != nil {
		t.Fatal(err)
	}
	on, err := w.ShowNotesSignature(ctx)
	if err != nil || on {
		t.Fatalf("new setting: %t, %v", on, err)
	}
	if _, err := e.Apply(fixturePlan(t, e)); err != nil {
		t.Fatal(err)
	}
	checkNotesBytes(t, source, original)
	if item := notesItem(t, e); item.Status != "completed" {
		t.Fatalf("unsigned recording should be complete before enabling signature: %+v", item)
	}
	if err := w.SaveShowNotesSignature(ctx, true); err != nil {
		t.Fatal(err)
	}
	reopened, err := New(e.Options)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if on, err = (WebBackend{E: reopened}).ShowNotesSignature(ctx); err != nil || !on {
		t.Fatalf("reopened setting: %t, %v", on, err)
	}
	item := notesItem(t, e)
	if item.Status != "ready" || item.NotesPreview == nil || item.NotesPreview.Target != source || item.NotesPreview.Addition != "\r\n"+notesSignature || item.Reviewed {
		t.Fatalf("unexpected proposal: %+v", item)
	}
	checkNotesBytes(t, source, original)
	jobs, err := e.Apply(fixturePlan(t, e))
	if err != nil || len(jobs) != 1 {
		t.Fatalf("apply: %v, %v", jobs, err)
	}
	want := append(bytes.Clone(original), "\r\n"+notesSignature...)
	checkNotesBytes(t, source, want)
	next := notesItem(t, e)
	if next.Status != "completed" || next.NotesPreview == nil || !strings.Contains(next.NotesPreview.Reason, "already") {
		t.Fatalf("unexpected repeat preview: %+v", next)
	}
	next.Status = "ready"
	if _, err = e.Apply(Plan{Version: 1, Source: e.Source, Recordings: []Item{next}}); err != nil {
		t.Fatal(err)
	}
	checkNotesBytes(t, source, want)
	if _, err = e.Undo(jobs[0], true); err != nil {
		t.Fatal(err)
	}
	checkNotesBytes(t, source, original)
}

func TestShowNotesAutomaticCopyUndoGuardsExternalEdit(t *testing.T) {
	ctx := context.Background()
	e, _ := engineFixture(t, Copy)
	source := filepath.Join(e.Source, "notes.txt")
	destination := filepath.Join(e.Destination, "notes.txt")
	original, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	w := WebBackend{E: e}
	if err = w.SaveShowNotesSignature(ctx, true); err != nil {
		t.Fatal(err)
	}
	item := notesItem(t, e)
	if item.NotesPreview == nil || item.NotesPreview.Target != destination || item.NotesPreview.Addition != notesSignature+"\n" || item.Status != "ready" || item.Reviewed {
		t.Fatalf("unexpected copy preview: %+v", item)
	}
	jobs, err := e.Apply(fixturePlan(t, e))
	if err != nil || len(jobs) != 1 {
		t.Fatalf("apply: %v, %v", jobs, err)
	}
	signed := append(bytes.Clone(original), notesSignature+"\n"...)
	checkNotesBytes(t, source, original)
	checkNotesBytes(t, destination, signed)
	next := notesItem(t, e)
	if next.Status != "completed" || next.NotesPreview == nil || next.NotesPreview.Addition != "" {
		t.Fatalf("unexpected copy completion: %+v", next)
	}
	next.Status = "ready"
	if _, err = e.Apply(Plan{Version: 1, Source: e.Source, Recordings: []Item{next}}); err != nil {
		t.Fatal(err)
	}
	checkNotesBytes(t, destination, signed)
	if err = os.WriteFile(destination, []byte("external edit"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err = e.Undo(jobs[0], true); err == nil || !strings.Contains(err.Error(), "external edit") {
		t.Fatalf("undo accepted external edit: %v", err)
	}
	checkNotesBytes(t, destination, []byte("external edit"))
	if err = os.WriteFile(destination, signed, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err = e.Undo(jobs[0], true); err != nil {
		t.Fatal(err)
	}
	checkNotesBytes(t, source, original)
	checkNotesBytes(t, destination, original)
}

func TestShowNotesReviewSelectsOnlyOneFile(t *testing.T) {
	e, audio := engineFixture(t, Write)
	audioBefore := checkedHash(t, audio)
	source := filepath.Join(e.Source, "notes.txt")
	original, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	selected := filepath.Join(e.Source, "credits.nfo")
	credits := []byte("Source and transfer credits\n")
	if err = os.WriteFile(selected, credits, 0644); err != nil {
		t.Fatal(err)
	}
	unsafe := filepath.Join(e.Source, "unsupported.nfo")
	binary := []byte{'A', 0, 'B', 0}
	if err = os.WriteFile(unsafe, binary, 0644); err != nil {
		t.Fatal(err)
	}
	web := realWeb(t, e, true)
	settings := web.request(http.MethodGet, "/settings", nil, http.StatusOK)
	checkbox := regexp.MustCompile(`<input[^>]+name="notes_signature"[^>]*>`)
	if input := checkbox.FindString(settings); input == "" || strings.Contains(input, "checked") {
		t.Fatalf("missing or preselected preference: %q", input)
	}
	form := renderedForm(t, settings, "/settings")
	form.Set("notes_signature", "yes")
	web.request(http.MethodPost, "/settings", form, http.StatusSeeOther)
	ambiguous, err := e.Scan()
	if err != nil || len(ambiguous.Recordings) != 1 || ambiguous.Recordings[0].Status != "needs-review" {
		t.Fatalf("ambiguous notes must require review: %+v, %v", ambiguous, err)
	}
	if jobs, err := e.Apply(ambiguous); err != nil || len(jobs) != 0 {
		t.Fatalf("unattended apply touched a recording with ambiguous notes: %v, %v", jobs, err)
	}
	ambiguous.Recordings[0].Status = "ready"
	ambiguous.Recordings[0].NotesTarget = selected
	if jobs, err := e.Apply(ambiguous); err == nil || len(jobs) != 0 {
		t.Fatalf("unreviewed manual target bypassed the ambiguity check: %v, %v", jobs, err)
	}
	_, page := web.recordingPage()
	if !strings.Contains(page, "Choose which show-notes file to edit.") || !strings.Contains(page, "credits.nfo") {
		t.Fatal("missing preview for ambiguous notes file")
	}
	apply := renderedForm(t, page, "/apply")
	apply.Set("approve", "yes")
	apply.Set("notes_signature", "yes")
	if result := web.request(http.MethodPost, "/apply", apply, http.StatusConflict); !strings.Contains(result, "Choose which show-notes file to edit.") {
		t.Fatalf("apply did not explain ambiguous target: %s", result)
	}
	if checkedHash(t, audio) != audioBefore {
		t.Fatal("ambiguous notes target allowed an audio write")
	}
	checkNotesBytes(t, source, original)
	checkNotesBytes(t, selected, credits)
	_, page = web.recordingPage()
	apply = renderedForm(t, page, "/apply")
	apply.Set("approve", "yes")
	apply.Set("notes_signature", "yes")
	apply.Set("notes_target", filepath.Join(e.State, "history.sqlite"))
	web.request(http.MethodPost, "/apply", apply, http.StatusConflict)
	apply.Set("notes_target", unsafe)
	if result := web.request(http.MethodPost, "/apply", apply, http.StatusConflict); !strings.Contains(result, "unsupported notes encoding") {
		t.Fatalf("apply did not explain unsafe notes: %s", result)
	}
	if checkedHash(t, audio) != audioBefore {
		t.Fatal("unsafe notes target allowed an audio write")
	}
	apply.Set("notes_target", selected)
	web.request(http.MethodPost, "/apply", apply, http.StatusSeeOther)
	checkNotesBytes(t, source, original)
	checkNotesBytes(t, selected, append(bytes.Clone(credits), notesSignature+"\n"...))
	checkNotesBytes(t, unsafe, binary)
}

const shntoolReport = "length expanded size cdr WAVE problems fmt ratio filename\n" +
	"  0:38.053 7306284 B cxx -- ---xx flac 0.4895 t01.flac\n" +
	"  0:38.053 7306284 B 0.4895 (1 file)\n"

func TestShowNotesDoesNotSelectStandaloneShntoolReport(t *testing.T) {
	e, _ := engineFixture(t, Write)
	if err := os.Remove(filepath.Join(e.Source, "notes.txt")); err != nil {
		t.Fatal(err)
	}
	report := filepath.Join(e.Source, ".shntool_len.txt")
	if err := os.WriteFile(report, []byte(shntoolReport), 0644); err != nil {
		t.Fatal(err)
	}
	if err := (WebBackend{E: e}).SaveShowNotesSignature(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	item := notesItem(t, e)
	if item.AddNotesSignature || item.NotesTarget != "" || item.Status != "completed" || !item.NoShowNotes {
		t.Fatalf("standalone report should pass like a recording without show notes: %+v", item)
	}
	checkNotesBytes(t, report, []byte(shntoolReport))
}

func TestShowNotesExistingSignatureDoesNotRequireTargetChoice(t *testing.T) {
	e, _ := engineFixture(t, Write)
	unsigned := filepath.Join(e.Source, "notes.txt")
	original, err := os.ReadFile(unsigned)
	if err != nil {
		t.Fatal(err)
	}
	signed := filepath.Join(e.Source, "credits.txt")
	credits := []byte("Transferred by Example\n" + notesSignature + "\n")
	if err := os.WriteFile(signed, credits, 0644); err != nil {
		t.Fatal(err)
	}
	if err := (WebBackend{E: e}).SaveShowNotesSignature(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	plan := fixturePlan(t, e)
	item := plan.Recordings[0]
	if item.Status != "ready" || item.Reviewed || item.AddNotesSignature {
		t.Fatalf("an existing signature should require no review or additional signature: %+v", item)
	}
	if jobs, err := e.Apply(plan); err != nil || len(jobs) != 1 {
		t.Fatalf("apply: %v, %v", jobs, err)
	}
	checkNotesBytes(t, unsigned, original)
	checkNotesBytes(t, signed, credits)
}

func TestWatcherAppliesShowNotesSignatureWithoutReview(t *testing.T) {
	e, audio := engineFixture(t, Write)
	notes := filepath.Join(e.Source, "notes.txt")
	original, err := os.ReadFile(notes)
	if err != nil {
		t.Fatal(err)
	}
	report := filepath.Join(e.Source, ".shntool_len.txt")
	if err := os.WriteFile(report, []byte(shntoolReport), 0644); err != nil {
		t.Fatal(err)
	}
	// The files have settled by mtime, but the watcher must observe them
	// unchanged across two observations before applying.
	e.Settle = 50 * time.Millisecond
	past := time.Now().Add(-time.Minute)
	for _, file := range []string{audio, notes, report} {
		if err := os.Chtimes(file, past, past); err != nil {
			t.Fatal(err)
		}
	}
	if err := (WebBackend{E: e}).SaveShowNotesSignature(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	item := notesItem(t, e)
	if item.Status != "ready" || item.Reviewed || item.NotesPreview == nil || item.NotesPreview.Addition == "" {
		t.Fatalf("a sole show-notes file alongside a report should be ready: %+v", item)
	}
	awaitWebLibrary(t, e)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	completed := false
	// Reconciliation is due at every processing tick. It must not discard
	// the published validation before the watcher can use it.
	if err := e.Watch(ctx, true, 100*time.Millisecond, func(line string) {
		t.Log(line)
		if strings.HasPrefix(line, "completed: ") {
			completed = true
			cancel()
		}
	}); err != nil {
		t.Fatal(err)
	}
	if !completed {
		t.Fatalf("watcher did not complete automatic tagging: %v", ctx.Err())
	}
	checkNotesBytes(t, notes, append(bytes.Clone(original), notesSignature+"\n"...))
	checkNotesBytes(t, report, []byte(shntoolReport))
}

func TestShowNotesSavedOptOut(t *testing.T) {
	e, _ := engineFixture(t, Write)
	source := filepath.Join(e.Source, "notes.txt")
	original, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	w := WebBackend{E: e}
	if err = w.SaveShowNotesSignature(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	item := notesItem(t, e)
	if !item.AddNotesSignature {
		t.Fatalf("expected signature by default: %+v", item)
	}
	item.AddNotesSignature = false
	if err = e.SaveReview(item.ID, item); err != nil {
		t.Fatal(err)
	}
	plan := fixturePlan(t, e)
	if !plan.Recordings[0].Reviewed || plan.Recordings[0].AddNotesSignature {
		t.Fatalf("saved opt-out was lost: %+v", plan.Recordings[0])
	}
	if jobs, err := e.Apply(plan); err != nil || len(jobs) != 1 {
		t.Fatalf("apply: %v, %v", jobs, err)
	}
	checkNotesBytes(t, source, original)
}

func TestLegacyReviewTargetingTechnicalReport(t *testing.T) {
	for _, test := range []struct {
		name      string
		signature bool
		cleanup   bool
	}{
		{name: "unused target"},
		{name: "signature", signature: true},
		{name: "cleanup", cleanup: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			e, audio := engineFixture(t, Write)
			report := filepath.Join(e.Source, ".shntool_len.txt")
			if err := os.WriteFile(report, []byte(shntoolReport), 0644); err != nil {
				t.Fatal(err)
			}
			if test.cleanup {
				e.DisableAutomaticChecksums = true
				writeRenameManifest(t, audio, "show.md5", "%x *%s\n")
			}
			if err := (WebBackend{E: e}).SaveShowNotesSignature(t.Context(), !test.cleanup); err != nil {
				t.Fatal(err)
			}
			notes := filepath.Join(e.Source, "notes.txt")
			original, err := os.ReadFile(notes)
			if err != nil {
				t.Fatal(err)
			}
			legacy := notesItem(t, e)
			legacy.TechnicalReports = nil
			legacy.NotesTarget = report
			legacy.AddNotesSignature = test.signature
			legacy.CleanupMD5 = test.cleanup
			legacy.Reviewed = true
			if err := e.store.saveReview(legacy.ID, evidence(legacy.Recording), legacy); err != nil {
				t.Fatal(err)
			}

			current := notesItem(t, e)
			if test.signature || test.cleanup {
				form := webRecord(current)
				if current.Status != "needs-review" || !form.NotesTargetNeedsReview || len(form.NotesChoices) != 1 || form.NotesChoices[0].Source != notes {
					t.Fatalf("expected a review with the eligible replacement: %+v", form)
				}
				frozen := Plan{Version: 1, Source: e.Source, Recordings: []Item{legacy}}
				if jobs, err := e.Apply(frozen); err == nil || len(jobs) != 0 {
					t.Fatalf("legacy plan applied to a technical report: %v, %v", jobs, err)
				}
				current.NotesTarget = ""
				if err := e.SaveReview(current.ID, current); err == nil {
					t.Fatal("missing replacement silently selected the only eligible notes file")
				}
				current.NotesTarget = notes
				if err := e.SaveReview(current.ID, current); err != nil {
					t.Fatal(err)
				}
			} else if current.Status != "ready" || !current.Reviewed || current.AddNotesSignature || current.NotesTarget != "" {
				t.Fatalf("unused target blocked or changed the prior review: %+v", current)
			}
			if jobs, err := e.Apply(fixturePlan(t, e)); err != nil || len(jobs) != 1 {
				t.Fatalf("apply: %v, %v", jobs, err)
			}
			checkNotesBytes(t, report, []byte(shntoolReport))
			switch {
			case test.signature:
				checkNotesBytes(t, notes, append(original, notesSignature+"\n"...))
			case test.cleanup:
				data, err := os.ReadFile(notes)
				if err != nil || !bytes.Contains(data, []byte("show.md5")) {
					t.Fatalf("missing cleanup entry: %q, %v", data, err)
				}
			default:
				checkNotesBytes(t, notes, original)
			}
		})
	}
}
