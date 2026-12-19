package launcher

import (
	"fmt"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"track-tagger/internal/service"
)

const (
	keepBrowserClosedCheckbox = 69 + iota
	keepBrowserClosedStatus
	sessionSummaryLabel
	sessionAttentionLabel
)

const (
	keepBrowserClosedHeight = 40
	sessionSummaryHeight    = 72
	sessionAttentionHeight  = 24
	trayBalloonClick        = 0x405 // NIN_BALLOONUSERCLICK
)

type launcherProgress struct {
	text, prompt   string
	background     bool
	balloonVisible bool
}

var sessionProgress launcherProgress

type reportedAttention struct {
	items     map[service.Attention]struct{}
	scanError bool
}

func (r *reportedAttention) observe(s service.Status) bool {
	if s.Stopped {
		return false
	}
	next := make(map[service.Attention]struct{}, len(s.Attention))
	// A running or failed scan may publish an incomplete list of recordings.
	if s.Checking || s.Error != "" {
		for item := range r.items {
			next[item] = struct{}{}
		}
	}
	newItems := s.Error != "" && !r.scanError
	for _, item := range s.Attention {
		if _, known := r.items[item]; !known {
			newItems = true
		}
		next[item] = struct{}{}
	}
	r.items = next
	r.scanError = s.Error != "" || s.Checking && r.scanError
	return newItems
}

func summarizeSession(s service.Status) (text, prompt string) {
	var lines []string
	switch {
	case s.Error != "":
		lines = append(lines, "Could not check recordings. See Details for the error.")
	case s.Checking && s.Total > 0:
		lines = append(lines, fmt.Sprintf("Checking recordings… %d of %d checked", s.Checked, s.Total))
	case s.Checking:
		lines = append(lines, "Checking recordings…")
	case s.Total == 0:
		lines = append(lines, "Watching for recordings.")
	}
	if s.Total > 0 {
		lines = append(lines, fmt.Sprintf("Waiting: %d  ·  Ready: %d  ·  Completed: %d  ·  Playback only: %d", s.Waiting, s.Ready, s.Completed, s.PlaybackOnly))
	}
	needsReview := s.NeedsReview+s.ManualApply+s.Recovery > 0
	if needsReview || s.Failed > 0 {
		lines = append(lines, fmt.Sprintf("Need review: %d  ·  Manual apply: %d  ·  Recovery: %d  ·  Failed: %d", s.NeedsReview, s.ManualApply, s.Recovery, s.Failed))
	}
	hasError := s.Failed > 0 || s.Error != ""
	switch {
	case needsReview && hasError:
		prompt = "Open browser for recording actions. See Details for errors."
	case hasError:
		prompt = "See Details for processing errors."
	case needsReview:
		prompt = "Open browser to review recordings that need attention."
	}
	return strings.Join(lines, "\r\n"), prompt
}

func refreshSessionProgress() {
	caption := status
	if session != nil && !busy && sessionProgress.prompt != "" {
		caption = "Needs attention"
	}
	set(20, caption)
	set(sessionSummaryLabel, sessionProgress.text)
	set(sessionAttentionLabel, sessionProgress.prompt)
}

func monitorSessionProgress(started *service.Session, background bool, finished func()) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	defer post(finished)
	var attention reportedAttention
	var lastText, lastPrompt string
	for {
		snapshot := started.Status()
		if snapshot.Stopped {
			return
		}
		text, prompt := summarizeSession(snapshot)
		if snapshot.Checking && prompt == "" {
			prompt = lastPrompt
		}
		notify := background && attention.observe(snapshot)
		if text != lastText || prompt != lastPrompt || notify {
			post(func() {
				if session != started || busy {
					return
				}
				sessionProgress.text, sessionProgress.prompt = text, prompt
				refreshSessionProgress()
				if notify {
					showSessionNotification("Track Tagger needs attention", "Open Track Tagger. "+prompt)
				} else if prompt == "" {
					dismissSessionNotification()
				}
			})
		}
		lastText, lastPrompt = text, prompt
		select {
		case <-started.Done():
			return
		case <-ticker.C:
		}
	}
}

func showSessionNotification(title, message string) {
	if !trayOK {
		return
	}
	data := notifyIcon{size: tray.size, hwnd: tray.hwnd, id: tray.id, flags: 0x10} // NIF_INFO
	if message != "" {
		copy(data.title[:], windows.StringToUTF16(title))
		copy(data.info[:], windows.StringToUTF16(message))
		data.infoFlags = 0x91 // NIIF_INFO | NIIF_NOSOUND | NIIF_RESPECT_QUIET_TIME
	}
	if call(shell, "Shell_NotifyIconW", 1, unsafe.Pointer(&data)) != 0 { // NIM_MODIFY
		sessionProgress.balloonVisible = message != ""
	}
}

func dismissSessionNotification() {
	if sessionProgress.balloonVisible {
		showSessionNotification("", "")
	}
}

func stopSessionProgress() {
	dismissSessionNotification()
	sessionProgress = launcherProgress{}
}

func saveBackgroundStartPreference() {
	value := checked(keepBrowserClosedCheckbox)
	if err := saveWindowPreference(func(s *Settings) { s.KeepBrowserClosedOnStart = value }); err != nil {
		check(keepBrowserClosedCheckbox, config.KeepBrowserClosedOnStart)
		set(keepBrowserClosedStatus, "Could not save. See Details.")
		logline("Could not save the browser startup preference. " + err.Error())
		return
	}
	config.KeepBrowserClosedOnStart = value
	set(keepBrowserClosedStatus, "")
}
