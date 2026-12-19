package app

import "track-tagger/internal/webui"

// ProcessingAttention identifies a recording and the published action it needs.
type ProcessingAttention struct {
	ID   string
	Kind string
}

// ProcessingStatus summarizes the latest published library snapshot.
type ProcessingStatus struct {
	Checking, Stopped                          bool
	Total, Checked                             int
	Ready, Waiting, Completed, PlaybackOnly    int
	NeedsReview, ManualApply, Recovery, Failed int
	Error                                      string
	Attention                                  []ProcessingAttention
}

// The library publishes these slices as immutable values.
type processingSnapshot struct {
	status webui.Status
	items  []Item
}

// ProcessingStatus reads published counts without starting validation or
// accessing storage or media. Counts can be partial while Checking is true.
func (e *Engine) ProcessingStatus() ProcessingStatus {
	snapshot := e.library.processing.Load()
	if snapshot == nil {
		return ProcessingStatus{Checking: true}
	}
	s := snapshot.status
	failures := e.watchFailures.Load()
	status := ProcessingStatus{
		Checking: s.Phase == "validating",
		Total:    s.Total,
		Checked:  s.Scanned,
		Error:    s.Error,
	}
	for i, row := range s.Recordings {
		var action string
		switch row.Status {
		case "ready":
			if failures != nil && row.Fingerprint != "" && (*failures)[row.ID] == row.Fingerprint {
				status.Failed++
				action = "failed"
			} else if i < len(snapshot.items) && snapshot.items[i].manualApply {
				status.ManualApply++
				action = "manual-apply"
			} else {
				status.Ready++
			}
		case "waiting":
			status.Waiting++
		case "completed":
			status.Completed++
		case "playback-only":
			status.PlaybackOnly++
		case "needs-review":
			status.NeedsReview++
			action = "review"
		case "recovery-pending":
			status.Recovery++
			action = "recovery"
		case "failed":
			status.Failed++
			action = "failed"
		}
		if action != "" {
			status.Attention = append(status.Attention, ProcessingAttention{ID: row.ID, Kind: action})
		}
	}
	return status
}
