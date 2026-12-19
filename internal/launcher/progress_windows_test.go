package launcher

import (
	"fmt"
	"strings"
	"testing"

	"track-tagger/internal/app"
	"track-tagger/internal/service"
)

func TestBackgroundAttentionDeduplicatesByRecordingAndAction(t *testing.T) {
	reviewA := service.Attention{ID: "a", Kind: "review"}
	reviewB := service.Attention{ID: "b", Kind: "review"}
	failureB := service.Attention{ID: "b", Kind: "failed"}
	var reported reportedAttention
	for _, step := range []struct {
		name   string
		status service.Status
		want   bool
	}{
		{"new review", service.Status{Attention: []service.Attention{reviewA}}, true},
		{"same review", service.Status{Attention: []service.Attention{reviewA}}, false},
		{"partial scan", service.Status{Checking: true}, false},
		{"same review after scan", service.Status{Attention: []service.Attention{reviewA}}, false},
		{"different recording with the same count", service.Status{Attention: []service.Attention{reviewB}}, true},
		{"different action on the same recording", service.Status{Attention: []service.Attention{failureB}}, true},
		{"scan failure", service.Status{Error: "read failed"}, true},
		{"repeat scan failure", service.Status{Error: "read failed again"}, false},
		{"same recording failure after the scan recovers", service.Status{Attention: []service.Attention{failureB}}, false},
		{"recording resolved", service.Status{}, false},
		{"recording needs attention again", service.Status{Attention: []service.Attention{reviewB}}, true},
	} {
		if got := reported.observe(step.status); got != step.want {
			t.Errorf("%s: new attention = %v, want %v", step.name, got, step.want)
		}
	}
}

func TestSessionAttentionPromptDirectsErrorsToDetails(t *testing.T) {
	for _, tc := range []struct {
		name     string
		status   service.Status
		wantText string
	}{
		{"processing failure", service.Status{Total: 1, Failed: 1}, "See Details for processing errors."},
		{"scan error", service.Status{Error: "read failed"}, "See Details for processing errors."},
		{"review", service.Status{Total: 1, NeedsReview: 1}, "Open browser to review recordings that need attention."},
		{"manual apply and a failure", service.Status{Total: 2, ManualApply: 1, Failed: 1}, "Open browser for recording actions. See Details for errors."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, prompt := summarizeSession(tc.status)
			if prompt != tc.wantText {
				t.Fatalf("prompt = %q, want %q", prompt, tc.wantText)
			}
		})
	}
}

func TestNativeSessionProgressFits(t *testing.T) {
	for _, dpi := range []int{96, 120} {
		t.Run(fmt.Sprintf("%d_DPI", dpi), func(t *testing.T) {
			createNativeLayoutFixture(t, dpi, 600)
			oldSession, oldProgress := session, sessionProgress
			t.Cleanup(func() { session, sessionProgress = oldSession, oldProgress })
			session = &service.Session{}
			check(4, false)
			check(5, true)
			set(21, "http://127.0.0.1:8787")
			sessionProgress.text, sessionProgress.prompt = summarizeSession(service.Status{
				Checking: true, Total: 1000, Checked: 700, Waiting: 10, Ready: 1, Completed: 500, PlaybackOnly: 16,
				NeedsReview: 170, ManualApply: 1, Recovery: 1, Failed: 1,
			})
			refresh()
			for _, label := range []string{"Checking recordings", "700 of 1000", "Waiting: 10", "Completed: 500", "Need review: 170", "Manual apply: 1", "Recovery: 1", "Failed: 1"} {
				if !strings.Contains(get(sessionSummaryLabel), label) {
					t.Errorf("progress is missing %q", label)
				}
			}
			if prompt := get(sessionAttentionLabel); !strings.Contains(prompt, "Open browser") || !strings.Contains(prompt, "Details") || get(20) != "Needs attention" {
				t.Fatal("the launcher should offer the browser for actions and Details for failures")
			}
			for _, id := range []int{sessionSummaryLabel, sessionAttentionLabel, keepBrowserClosedCheckbox} {
				inset := int32(0)
				if id == keepBrowserClosedCheckbox {
					inset = int32(24 * dpi / 96)
				}
				requireNativeControlTextFits(t, id, inset, id == sessionSummaryLabel)
			}
			destination := nativeControlRect(t, controls[56])
			summary := nativeControlRect(t, controls[sessionSummaryLabel])
			attention := nativeControlRect(t, controls[sessionAttentionLabel])
			url := nativeControlRect(t, controls[21])
			if summary.top < destination.bottom || attention.top < summary.bottom || url.top < attention.bottom {
				t.Fatal("the progress panel overlaps other Session controls")
			}
			selectNativeSettings()
			chkBottom := nativeControlRect(t, controls[keepBrowserClosedCheckbox]).bottom
			scrollTo(scrollMaximum)
			pane := nativeControlRect(t, launcherPane)
			if bounds := nativeControlRect(t, controls[keepBrowserClosedCheckbox]); bounds.top < pane.top || bounds.bottom > pane.bottom || bounds.bottom >= chkBottom {
				t.Fatal("the browser startup preference should scroll fully into view")
			}
		})
	}
}

func TestNativeBackgroundPreferenceSavesWithoutCommittingSessionEdits(t *testing.T) {
	createNativeLayoutFixture(t, 96, 820)
	oldDirectory := directory
	t.Cleanup(func() { directory = oldDirectory })
	directory = t.TempDir()
	saved := Settings{Source: "previous source", Mode: app.Write, Destination: "previous destination"}
	if err := Save(directory, saved); err != nil {
		t.Fatal(err)
	}
	set(1, "unsaved source")
	set(2, "unsaved destination")
	selectNativeSettings()
	for _, selected := range []bool{true, false} {
		call(user, "SendMessageW", controls[keepBrowserClosedCheckbox], 0xf5, 0, 0) // BM_CLICK
		saved.KeepBrowserClosedOnStart = selected
		if got, err := Load(directory); err != nil || got != saved {
			t.Fatalf("saved settings = %+v, want %+v (err %v)", got, saved, err)
		}
		if get(1) != "unsaved source" || get(2) != "unsaved destination" || !checked(4) {
			t.Fatal("saving the browser preference changed the session or its Preview mode")
		}
	}
}
