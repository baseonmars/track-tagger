package app

import (
	"slices"
	"testing"
	"time"

	"track-tagger/internal/catalog"
	"track-tagger/internal/webui"
)

func TestPublishedWatchFailuresClearWhenInputsChangeOrDisappear(t *testing.T) {
	e := &Engine{}
	schedule := watchSchedule{}
	now := time.Unix(100, 0)
	item := Item{Recording: catalog.Recording{ID: "one", Path: t.TempDir(), Fingerprint: "before"}}
	entry := schedule.observe(item, now)
	entry.failed = true
	e.publishWatchFailures(schedule)
	oldFailures := e.watchFailures.Load()
	review := webui.Recording{ID: item.ID, Status: "ready", Fingerprint: item.Fingerprint}
	e.publishLibrary(0, webui.Status{Phase: "ready", Recordings: []webui.Recording{review}}, []Item{item})
	if status := e.ProcessingStatus(); status.Failed != 1 || status.Ready != 0 {
		t.Fatalf("failure should override ready: %+v", status)
	}
	review.Fingerprint = "after"
	e.publishLibrary(0, webui.Status{Phase: "ready", Recordings: []webui.Recording{review}}, []Item{item})
	if status := e.ProcessingStatus(); status.Failed != 0 || status.Ready != 1 {
		t.Fatalf("an old failure should not apply to changed evidence: %+v", status)
	}
	if !schedule.changed(item.Path, now.Add(time.Second)) {
		t.Fatal("a change should clear the containing recording's failure")
	}
	e.publishWatchFailures(schedule)
	if e.watchFailures.Load() != nil || (*oldFailures)[item.ID] != "before" {
		t.Fatal("previously published failures must stay immutable")
	}
	entry.failed = true
	if !schedule.forgetMissing(map[string]bool{}) || len(schedule) != 0 {
		t.Fatal("disappeared recording should clear its watcher failure")
	}
}

func TestProcessingStatusUsesPublishedRows(t *testing.T) {
	e := &Engine{}
	if status := e.ProcessingStatus(); !status.Checking || e.library.started {
		t.Fatalf("status should leave an unstarted library alone: %+v", status)
	}
	rows := []webui.Recording{
		{ID: "ready", Status: "ready"},
		{ID: "waiting", Status: "waiting"},
		{ID: "review", Status: "needs-review"},
		{ID: "apply", Status: "ready"},
		{ID: "recovery", Status: "recovery-pending"},
		{ID: "failed", Status: "failed"},
		{ID: "completed", Status: "completed"},
		{ID: "playback", Status: "playback-only"},
		{ID: "loading", Status: "loading"},
	}
	items := make([]Item, len(rows))
	items[3].manualApply = true
	e.publishLibrary(0, webui.Status{Phase: "validating", Scanned: 8, Total: len(rows), Recordings: rows}, items)
	status := e.ProcessingStatus()
	want := []ProcessingAttention{
		{ID: "review", Kind: "review"},
		{ID: "apply", Kind: "manual-apply"},
		{ID: "recovery", Kind: "recovery"},
		{ID: "failed", Kind: "failed"},
	}
	if !status.Checking || status.Total != len(rows) || status.Checked != 8 ||
		status.Ready != 1 || status.Waiting != 1 || status.Completed != 1 || status.PlaybackOnly != 1 ||
		status.NeedsReview != 1 || status.ManualApply != 1 || status.Recovery != 1 || status.Failed != 1 ||
		!slices.Equal(status.Attention, want) {
		t.Fatalf("unexpected status: %+v", status)
	}
	e.publishLibrary(0, webui.Status{Phase: "error", Error: "fixture scan failed"}, nil)
	if status := e.ProcessingStatus(); status.Checking || status.Error != "fixture scan failed" || len(status.Attention) != 0 {
		t.Fatalf("scan failure should be separate from recording actions: %+v", status)
	}
}

func TestProcessingStatusReportsManualApplyForApprovedRenames(t *testing.T) {
	for _, mode := range []Mode{Write, DryRun} {
		t.Run(string(mode), func(t *testing.T) {
			e, audio := engineFixture(t, mode)
			e.KeepFilenames = false
			before := checkedHash(t, audio)
			item := fixturePlan(t, e).Recordings[0]
			awaitWebLibrary(t, e)
			if status := e.ProcessingStatus(); status.ManualApply != 0 || status.Ready != 1 {
				t.Fatalf("unreviewed rename should not require a manual apply: %+v", status)
			}
			if err := e.SaveReview(item.ID, item); err != nil {
				t.Fatal(err)
			}
			awaitWebLibrary(t, e)
			status := e.ProcessingStatus()
			if mode == Write {
				want := []ProcessingAttention{{ID: item.ID, Kind: "manual-apply"}}
				if status.ManualApply != 1 || status.Ready != 0 || !slices.Equal(status.Attention, want) {
					t.Fatalf("approved rename should require manual apply: %+v", status)
				}
			} else if status.ManualApply != 0 || status.Ready != 1 || len(status.Attention) != 0 {
				t.Fatalf("Preview cannot apply a saved rename: %+v", status)
			}
			if before != checkedHash(t, audio) {
				t.Fatal("saving a review or reading status changed the source")
			}
		})
	}
}
