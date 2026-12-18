package app

import (
	"html"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"track-tagger/internal/catalog"
	"track-tagger/internal/media"
)

func TestHTTPReviewReportsPendingCopyAndSavesAfterRecovery(t *testing.T) {
	copyEngine, audio := engineFixture(t, Copy)
	sourceHash := checkedHash(t, audio)
	original, err := media.Inspect(audio)
	if err != nil {
		t.Fatal(err)
	}

	open := func(mode Mode, destination, state string) *Engine {
		t.Helper()
		opts := copyEngine.Options
		opts.Mode, opts.Destination, opts.State = mode, destination, state
		e, err := New(opts)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = e.Close() })
		return e
	}

	preview := open(DryRun, "", copyEngine.State)
	session := realWeb(t, preview, false)
	path, page := session.recordingPage()
	form := renderedForm(t, page, "/review")
	form.Set("rename_files", "yes")
	session.request(http.MethodPost, "/review", form, http.StatusSeeOther)
	form.Set("track_title", "Edited title")

	if err := copyEngine.OpenStorage(); err != nil {
		t.Fatal(err)
	}
	plan := fixturePlan(t, copyEngine)
	id := plan.Recordings[0].ID
	jobID := interruptReviewRename(t, copyEngine, plan)
	batches, err := copyEngine.store.pendingRenames(copyEngine.Source, copyEngine.Destination, Copy, "")
	if err != nil || len(batches) != 1 {
		t.Fatalf("pending batches: %v, %v", batches, err)
	}
	var target, stage string
	for _, output := range batches[0].Outputs {
		if filepath.Ext(output.Target) == ".flac" {
			target, stage = output.Target, output.Stage
		}
	}
	if target == "" || stage == "" {
		t.Fatal("pending FLAC output missing")
	}
	stageHash := checkedHash(t, stage)

	preview.invalidateLibrary()
	blockedPage := session.request(http.MethodGet, path, nil, http.StatusOK)
	if !strings.Contains(blockedPage, `id="pending-recovery"`) || strings.Contains(blockedPage, `id="review-form"`) {
		t.Fatal("pending recovery should replace the review form")
	}
	blockedPost := session.request(http.MethodPost, "/review", form, http.StatusConflict)
	for _, response := range []string{blockedPage, blockedPost} {
		for _, want := range []string{jobID, "filename and metadata update", "Copy mode", copyEngine.Destination, copyEngine.Source, copyEngine.State, "Leave temporary files in place"} {
			if !strings.Contains(html.UnescapeString(response), want) {
				t.Errorf("pending recovery response missing %q", want)
			}
		}
	}
	var prior Item
	if _, ok, err := copyEngine.store.review(id, &prior); err != nil || !ok || prior.Tracks[0].Title != "First Song" {
		t.Fatalf("blocked save changed prior review: %+v, %v", prior.Tracks, err)
	}

	otherFolder := filepath.Join(copyEngine.Source, "other recording")
	if err := os.Mkdir(otherFolder, 0755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{filepath.Base(audio), "notes.txt"} {
		data, err := os.ReadFile(filepath.Join(copyEngine.Source, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(otherFolder, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	var otherID string
	recordings, err := catalog.Discover(copyEngine.Source)
	if err != nil {
		t.Fatal(err)
	}
	for _, recording := range recordings {
		if recording.Path == otherFolder {
			otherID = recording.ID
		}
	}
	if otherID == "" {
		t.Fatal("second recording not discovered")
	}
	preview.invalidateLibrary()
	otherPage := session.request(http.MethodGet, "/recording?id="+url.QueryEscape(otherID), nil, http.StatusOK)
	otherForm := renderedForm(t, otherPage, "/review")
	session.request(http.MethodPost, "/review", otherForm, http.StatusSeeOther)

	wrongCopy := open(Copy, t.TempDir(), copyEngine.State)
	wrongState := open(Copy, copyEngine.Destination, t.TempDir())
	wrongMode := open(Write, "", copyEngine.State)
	for _, e := range []*Engine{preview, wrongCopy, wrongState, wrongMode} {
		if err := e.RecoverRenames(); err != nil {
			t.Fatal(err)
		}
		requireAbsent(t, target)
		if checkedHash(t, stage) != stageHash || checkedHash(t, audio) != sourceHash {
			t.Fatal("mismatched recovery altered the stage or source")
		}
	}
	if err := wrongCopy.SaveReview(id, plan.Recordings[0]); err == nil || !strings.Contains(err.Error(), copyEngine.Destination) {
		t.Fatalf("mismatched Copy did not report its required destination: %v", err)
	}
	recovery := open(Copy, copyEngine.Destination, copyEngine.State)
	if err := recovery.OpenStorage(); err != nil {
		t.Fatal(err)
	}
	recoverySession := realWeb(t, recovery, true)
	if page := recoverySession.request(http.MethodGet, path, nil, http.StatusOK); !strings.Contains(page, "retries recovery in this Copy mode") {
		t.Fatal("matching session did not explain its automatic recovery")
	}

	// An external program occupies the destination before the staged file is published.
	if err := os.WriteFile(target, []byte("external edit"), 0600); err != nil {
		t.Fatal(err)
	}
	external := checkedHash(t, target)
	if err := recovery.RecoverRenames(); err == nil || !strings.Contains(err.Error(), jobID) {
		t.Fatalf("recovery should report the job when the destination is occupied: %v", err)
	}
	if checkedHash(t, target) != external || checkedHash(t, stage) != stageHash {
		t.Fatal("failed recovery changed the external file or stage")
	}
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	if err := recovery.RecoverRenames(); err != nil {
		t.Fatal(err)
	}
	requireAbsent(t, stage)
	published, err := media.Inspect(target)
	if err != nil || published.AudioHash != original.AudioHash {
		t.Fatalf("recovered Copy changed the audio: %v", err)
	}
	history, err := copyEngine.store.History()
	if err != nil || len(history) != 1 || history[0].ID != jobID || history[0].Status != "completed" {
		t.Fatalf("recovery did not complete the original job: %+v, %v", history, err)
	}

	preview.invalidateLibrary()
	freshPage := session.request(http.MethodGet, path, nil, http.StatusOK)
	if strings.Contains(freshPage, `id="pending-recovery"`) {
		t.Fatal("completed job still blocks review")
	}
	fresh := renderedForm(t, freshPage, "/review")
	fresh.Set("track_title", "Edited title")
	session.request(http.MethodPost, "/review", fresh, http.StatusSeeOther)
	updated := session.request(http.MethodGet, path, nil, http.StatusOK)
	if !strings.Contains(updated, `value="Edited title"`) || checkedHash(t, audio) != sourceHash {
		t.Fatal("review retry should save the edit and preserve the source")
	}
}

func TestHTTPPendingWriteAppearsInHistoryWhenOriginalsWereMoved(t *testing.T) {
	e, audio := engineFixture(t, Write)
	original, err := media.Inspect(audio)
	if err != nil {
		t.Fatal(err)
	}
	session := realWeb(t, e, true)
	path, page := session.recordingPage()
	form := renderedForm(t, page, "/review")
	form.Set("rename_files", "yes")
	session.request(http.MethodPost, "/review", form, http.StatusSeeOther)
	job := interruptReviewRename(t, e, fixturePlan(t, e))
	requireAbsent(t, audio)

	// The source can disappear from discovery until the backed-up tracks are published.
	blocked := session.request(http.MethodPost, "/review", form, http.StatusConflict)
	history := session.request(http.MethodGet, "/history", nil, http.StatusOK)
	for _, response := range []string{blocked, history} {
		if !strings.Contains(response, job) || !strings.Contains(response, "retries recovery in this Write mode") {
			t.Fatal("pending Write should remain identifiable while tracks are moved aside")
		}
	}

	if err := e.RecoverRenames(); err != nil {
		t.Fatal(err)
	}
	recovered, err := media.Inspect(filepath.Join(e.Source, "01 First Song.flac"))
	if err != nil || recovered.AudioHash != original.AudioHash {
		t.Fatalf("recovered Write changed the audio: %v", err)
	}
	freshPage := session.request(http.MethodGet, path, nil, http.StatusOK)
	fresh := renderedForm(t, freshPage, "/review")
	fresh.Set("track_title", "Edited after Write recovery")
	session.request(http.MethodPost, "/review", fresh, http.StatusSeeOther)
}

func TestHTTPMissingRenameBackupReportsBlockedRecovery(t *testing.T) {
	e, audio := engineFixture(t, Write)
	originalHash := checkedHash(t, audio)
	session := realWeb(t, e, true)
	path, page := session.recordingPage()
	form := renderedForm(t, page, "/review")
	form.Set("rename_files", "yes")
	session.request(http.MethodPost, "/review", form, http.StatusSeeOther)
	jobID := interruptReviewRename(t, e, fixturePlan(t, e))
	batches, err := e.store.pendingRenames(e.Source, e.Destination, Write, jobID)
	if err != nil || len(batches) != 1 {
		t.Fatalf("pending batches: %v, %v", batches, err)
	}
	batch := batches[0]
	var track renameOutput
	for _, output := range batch.Outputs {
		if output.Prior == audio {
			track = output
		}
	}
	if track.Backup == "" || track.Stage == "" {
		t.Fatal("pending FLAC backup or stage missing")
	}
	stageHash := checkedHash(t, track.Stage)
	// Advance the durable phase to the point where all originals have been moved
	// aside and publication can begin. Restore the original track outside the
	// app to simulate a user replacing the folder contents after interruption.
	batch.Phase = "publishing"
	if err := e.store.updateRename(&batch); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(track.Backup, audio); err != nil {
		t.Fatal(err)
	}
	if err := e.RecoverRenames(); err == nil || !strings.Contains(err.Error(), jobID) || !strings.Contains(err.Error(), track.Backup) {
		t.Fatalf("recovery must refuse the missing backup: %v", err)
	}
	if checkedHash(t, audio) != originalHash || checkedHash(t, track.Stage) != stageHash {
		t.Fatal("blocked recovery changed the original or staged file")
	}
	requireAbsent(t, track.Backup)
	requireAbsent(t, track.Target)
	library := session.request(http.MethodGet, "/", nil, http.StatusOK)
	for _, want := range []string{`"status":"Recovery pending"`, `"statusCode":"recovery-pending"`, "View recovery details"} {
		if !strings.Contains(library, want) {
			t.Errorf("library is missing %q", want)
		}
	}
	if strings.Contains(library, "Waiting for files") {
		t.Error("library displays pending recovery as Waiting for files")
	}
	blocked := session.request(http.MethodGet, path, nil, http.StatusOK)
	if !strings.Contains(blocked, `id="pending-recovery"`) || strings.Contains(blocked, `id="review-form"`) {
		t.Fatal("pending recovery should replace the review form")
	}
	history := session.request(http.MethodGet, "/history", nil, http.StatusOK)
	for _, response := range []string{blocked, history} {
		for _, want := range []string{jobID, "The last recovery attempt failed", track.Backup, "Recovery needs the original temporary backup"} {
			if !strings.Contains(html.UnescapeString(response), want) {
				t.Errorf("blocked recovery is missing %q", want)
			}
		}
	}
	if err := os.Rename(audio, track.Backup); err != nil {
		t.Fatal(err)
	}
	if err := e.RecoverRenames(); err != nil {
		t.Fatal(err)
	}
	if checkedHash(t, track.Target) != stageHash {
		t.Fatal("recovery did not publish the verified stage")
	}
	if page := session.request(http.MethodGet, path, nil, http.StatusOK); strings.Contains(page, `id="pending-recovery"`) {
		t.Fatal("completed job still blocks review")
	}
}

func TestHTTPHistoryShowsPendingRecoveryForAnotherSource(t *testing.T) {
	original, _ := engineFixture(t, Copy)
	originalSession := realWeb(t, original, true)
	_, page := originalSession.recordingPage()
	form := renderedForm(t, page, "/review")
	form.Set("rename_files", "yes")
	originalSession.request(http.MethodPost, "/review", form, http.StatusSeeOther)
	job := interruptReviewRename(t, original, fixturePlan(t, original))

	otherFixture, _ := engineFixture(t, Copy)
	opts := otherFixture.Options
	opts.State = original.State
	opts.Destination = original.Destination
	other, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = other.Close() })
	session := realWeb(t, other, true)
	history := html.UnescapeString(session.request(http.MethodGet, "/history", nil, http.StatusOK))
	instructions := "Restart Track Tagger in Copy mode with destination " + original.Destination +
		" using source " + original.Source + " and state directory " + original.State + "."
	for _, want := range []string{job, "Recovery pending", instructions} {
		if !strings.Contains(history, want) {
			t.Errorf("history missing %q", want)
		}
	}
	for _, unwanted := range []string{`action="/undo"`, "retries recovery in this", "save your review"} {
		if strings.Contains(history, unwanted) {
			t.Errorf("history includes inapplicable action or guidance %q", unwanted)
		}
	}
	_, page = session.recordingPage()
	form = renderedForm(t, page, "/review")
	form.Set("track_title", "Edited in the other source")
	session.request(http.MethodPost, "/review", form, http.StatusSeeOther)
}

func interruptReviewRename(t *testing.T, e *Engine, plan Plan) string {
	t.Helper()
	if _, err := e.store.db.Exec("CREATE TRIGGER interrupt_review_rename BEFORE UPDATE OF plan ON rename_batches BEGIN SELECT RAISE(FAIL, 'interrupted'); END"); err != nil {
		t.Fatal(err)
	}
	jobs, err := e.Apply(plan)
	if err == nil || len(jobs) != 1 || !strings.Contains(err.Error(), "interrupted") {
		t.Fatalf("expected interrupted job, got %v, %v", jobs, err)
	}
	if _, err := e.store.db.Exec("DROP TRIGGER interrupt_review_rename"); err != nil {
		t.Fatal(err)
	}
	return jobs[0]
}
