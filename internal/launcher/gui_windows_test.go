//go:build windows

package launcher

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"unsafe"

	flac "github.com/go-flac/go-flac/v2"

	"track-tagger/internal/app"
)

// Exercise the actual native controls and asynchronous error path without
// launching a browser or opening a music library.
func TestNativeStartFailureReturnsToStoppedControls(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	directory = t.TempDir()
	config = Settings{Mode: app.DryRun}
	busy = false
	quitting = false
	session = nil
	status = "Stopped"
	win = call(user, "CreateWindowExW", 0, ptr("STATIC"), ptr("Launcher test"), 0, 0, 0, 600, 600, 0, 0, 0, 0)
	if win == 0 {
		t.Fatal("create native test window")
	}
	defer call(user, "DestroyWindow", win)
	controls = map[int]uintptr{}
	for _, id := range []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 15, 20, 21, 22} {
		kind := "BUTTON"
		if id == 1 || id == 2 || id >= 20 {
			kind = "EDIT"
		}
		controls[id] = call(user, "CreateWindowExW", 0, ptr(kind), ptr(""), 0x40000000, 0, 0, 300, 25, win, id, 0, 0)
	}
	set(1, filepath.Join(directory, "missing-music"))
	check(4, true)
	start(false)
	if !busy || status != "Starting" {
		t.Fatalf("start transition: %s %v", status, busy)
	}
	deadline := time.Now().Add(5 * time.Second)
	for busy && time.Now().Before(deadline) {
		queueMu.Lock()
		q := queue
		queue = nil
		queueMu.Unlock()
		for _, f := range q {
			f()
		}
		time.Sleep(time.Millisecond)
	}
	if busy || status != "Error" || session != nil {
		t.Fatalf("failed start did not finish: %s busy=%v", status, busy)
	}
	if call(user, "IsWindowEnabled", controls[1]) == 0 {
		t.Fatal("source remains disabled after error")
	}
	if get(21) == "" {
		t.Fatal("missing actionable error")
	}
	diagnostics := diagnosticDetails()
	for _, want := range []string{"Track Tagger dev", "Status: Error", "Mode: dry-run", get(1), get(21)} {
		if !strings.Contains(diagnostics, want) {
			t.Fatalf("diagnostics missing %q: %s", want, diagnostics)
		}
	}
	start(false)
	stop(false)
	deadline = time.Now().Add(5 * time.Second)
	for busy && time.Now().Before(deadline) {
		queueMu.Lock()
		q := queue
		queue = nil
		queueMu.Unlock()
		for _, f := range q {
			f()
		}
		time.Sleep(time.Millisecond)
	}
	if busy || status != "Stopped" {
		t.Fatalf("canceling startup: status=%s busy=%v", status, busy)
	}
	details = false
	toggleDetails()
	var expanded rect
	call(user, "GetWindowRect", win, unsafe.Pointer(&expanded))
	if get(15) != "Hide details" {
		t.Fatal("details toggle label")
	}
	toggleDetails()
	var collapsed rect
	call(user, "GetWindowRect", win, unsafe.Pointer(&collapsed))
	if expanded.bottom-expanded.top < collapsed.bottom-collapsed.top {
		t.Fatal("details window shrank on expansion")
	}
}

func TestNativeBrowserStartupPreferenceAndResume(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	t.Setenv("AppData", t.TempDir())
	root := t.TempDir()
	directory = t.TempDir()
	config = Settings{Mode: app.DryRun}
	busy, quitting = false, false
	session = nil
	updates = nil
	status = "Stopped"
	win = call(user, "CreateWindowExW", 0, ptr("STATIC"), ptr("Launcher test"), 0, 0, 0, 600, 600, 0, 0, 0, 0)
	if win == 0 {
		t.Fatal("create native test window")
	}
	defer call(user, "DestroyWindow", win)
	controls = map[int]uintptr{}
	for _, id := range []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 20, 21, 22, keepBrowserClosedCheckbox} {
		kind := "BUTTON"
		style := uintptr(0x40000000)
		if id == 1 || id == 2 || id >= 20 && id <= 22 {
			kind = "EDIT"
		}
		if id == keepBrowserClosedCheckbox {
			style |= 0x3 // BS_AUTOCHECKBOX
		}
		controls[id] = call(user, "CreateWindowExW", 0, ptr(kind), ptr(""), style, 0, 0, 300, 25, win, id, 0, 0)
	}
	set(1, root)
	check(4, true)
	opens := 0
	previous := openBrowserAfterStart
	openBrowserAfterStart = func() { opens++ }
	defer func() { openBrowserAfterStart = previous }()
	defer func() {
		if session != nil {
			session.Stop()
			session = nil
		}
	}()
	for _, tc := range []struct {
		name              string
		openReview        bool
		keepBrowserClosed bool
		wantOpens         int
	}{
		{"update resume", false, false, 0},
		{"manual start", true, false, 1},
		{"background start", true, true, 0},
		{"background update resume", false, true, 0},
	} {
		opens = 0
		check(keepBrowserClosedCheckbox, tc.keepBrowserClosed)
		set(21, "Previous session message")
		start(tc.openReview)
		if got := get(21); got != "" {
			t.Fatalf("%s startup retained stale message %q", tc.name, got)
		}
		deadline := time.Now().Add(5 * time.Second)
		for busy && time.Now().Before(deadline) {
			queueMu.Lock()
			q := queue
			queue = nil
			queueMu.Unlock()
			for _, f := range q {
				f()
			}
			time.Sleep(time.Millisecond)
		}
		if status != "Running" || session == nil {
			t.Fatalf("%s preview service did not start: %s %s", tc.name, status, get(21))
		}
		if got := get(21); got != session.URL() {
			t.Fatalf("%s running URL = %q, want %q", tc.name, got, session.URL())
		}
		if opens != tc.wantOpens {
			t.Fatalf("%s browser opens = %d, want %d", tc.name, opens, tc.wantOpens)
		}
		session.Stop()
		for session != nil && time.Now().Before(deadline) {
			queueMu.Lock()
			q := queue
			queue = nil
			queueMu.Unlock()
			for _, f := range q {
				f()
			}
			time.Sleep(time.Millisecond)
		}
		if session != nil {
			t.Fatalf("%s preview service did not stop", tc.name)
		}
		if got := get(21); got != "" {
			t.Fatalf("%s normal stop retained message %q", tc.name, got)
		}
		if sessionProgress.text != "" || sessionProgress.prompt != "" {
			t.Fatalf("%s normal stop retained the session progress panel", tc.name)
		}
	}
}

func TestCloseActionPreservesUnrelatedSettings(t *testing.T) {
	createNativeLayoutFixture(t, 96, 820)
	oldDir := directory
	t.Cleanup(func() { directory = oldDir })
	directory = t.TempDir()
	saved := Settings{Source: t.TempDir(), Mode: app.Write, Destination: "saved copies"}
	if err := Save(directory, saved); err != nil {
		t.Fatal(err)
	}
	config = saved
	source := t.TempDir()
	set(1, source)
	proc(win, 0x111, 1|0x200<<16, controls[1]) // EN_CHANGE
	proc(win, 0x111, 4, controls[4])           // Select Preview without starting.
	set(2, "unsaved copies")
	live := config
	for _, selection := range []int{1, 0} {
		call(user, "SendMessageW", controls[closeActionCombo], 0x14e, selection, 0)
		proc(win, 0x111, 1<<16|closeActionCombo, controls[closeActionCombo])
		saved.QuitOnClose, live.QuitOnClose = selection == 1, selection == 1
		got, err := Load(directory)
		if err != nil || got != saved {
			t.Fatalf("saved settings = %+v, want %+v (err %v)", got, saved, err)
		}
		if config != live || config.Source != source || !checked(4) || get(2) != "unsaved copies" {
			t.Fatalf("lost unsaved form edits: %+v", config)
		}
	}
}

func TestNativeCloseWhileWatching(t *testing.T) {
	createNativeLayoutFixture(t, 96, 820)
	oldDirectory, oldTrayOK := directory, trayOK
	oldSession, oldBusy, oldQuitting, oldStatus := session, busy, quitting, status
	t.Cleanup(func() {
		directory, trayOK = oldDirectory, oldTrayOK
		session, busy, quitting, status = oldSession, oldBusy, oldQuitting, oldStatus
	})
	directory = t.TempDir()
	source := t.TempDir()
	t.Setenv("AppData", t.TempDir())
	session, busy, quitting = nil, false, false
	loadFilenameFormat()
	set(1, source)
	check(4, true)
	start(false)
	waitForLauncher := func(ready func() bool) {
		t.Helper()
		deadline := time.Now().Add(30 * time.Second)
		for !ready() {
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for launcher: %s %s", status, get(21))
			}
			proc(win, wake, 0, 0)
			time.Sleep(10 * time.Millisecond)
		}
	}
	waitForLauncher(func() bool { return !busy })
	started := session
	if started == nil || config.Mode != app.DryRun {
		t.Fatalf("preview service failed to start: %s", get(21))
	}
	defer func() {
		started.Stop()
		waitForLauncher(func() bool { return session == nil })
	}()
	// WS_VISIBLE checks the launcher's show/hide state even on a hidden desktop.
	launcherVisible := func() bool {
		return call(user, "GetWindowLongW", win, -16)&0x10000000 != 0
	}
	config.CloseExplained, trayOK = true, true
	show()
	proc(win, 0x10, 0, 0)
	if launcherVisible() {
		t.Fatal("default close left launcher visible")
	}

	client := &http.Client{Timeout: 3 * time.Second}
	type librarySnapshot struct {
		Phase      string
		Validated  bool
		Recordings []struct{ RelativePath, StatusCode string }
	}
	readLibrary := func() librarySnapshot {
		resp, err := client.Get(started.URL() + "/status")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var snapshot librarySnapshot
		if err := json.NewDecoder(resp.Body).Decode(&snapshot); err != nil {
			t.Fatalf("invalid status response (%s): %v", resp.Status, err)
		}
		return snapshot
	}
	waitForLauncher(func() bool {
		s := readLibrary()
		return s.Validated && s.Phase == "ready" && len(s.Recordings) == 0
	})

	recording := filepath.Join(source, "Band 1970-01-20")
	staging := t.TempDir()
	var audio bytes.Buffer
	fixture := flac.File{Meta: []*flac.MetaDataBlock{{Type: flac.StreamInfo, Data: make([]byte, 34)}}, Frames: bytes.NewReader([]byte{0xff, 0xf8, 0, 1, 2, 3})}
	if _, err := fixture.WriteTo(&audio); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(staging, "t01.flac"), audio.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(staging, "notes.txt"), []byte("Artist: Band\nDate: 1970-01-20\nVenue: Hall\nCity: London\n01. First Song\n"), 0600); err != nil {
		t.Fatal(err)
	}
	// Model a settled recording arriving after the initial empty scan.
	old := time.Now().Add(-time.Hour)
	for _, name := range []string{"t01.flac", "notes.txt"} {
		if err := os.Chtimes(filepath.Join(staging, name), old, old); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Rename(staging, recording); err != nil {
		t.Fatal(err)
	}
	waitForLauncher(func() bool {
		s := readLibrary()
		return s.Validated && len(s.Recordings) == 1 && s.Recordings[0].RelativePath == filepath.Base(recording) && s.Recordings[0].StatusCode == "ready"
	})
	if launcherVisible() {
		t.Fatal("launcher became visible while processing the recording")
	}

	proc(win, trayMessage, 0, 0x203)
	if !launcherVisible() {
		t.Fatal("tray double-click did not reopen launcher")
	}
	call(user, "SendMessageW", controls[closeActionCombo], 0x14e, 1, 0)
	proc(win, 0x111, 1<<16|closeActionCombo, controls[closeActionCombo])
	saved, err := Load(directory)
	if err != nil || !saved.QuitOnClose {
		t.Fatalf("quit selection was not persisted: %+v, %v", saved, err)
	}
	proc(win, 0x10, 0, 0)
	waitForLauncher(func() bool { return call(user, "IsWindow", win) == 0 })
	select {
	case <-started.Done():
	default:
		t.Fatal("launcher window was destroyed before service shutdown completed")
	}
	if session != nil || busy || !quitting || status != "Stopped" || started.Err() != nil {
		t.Fatalf("unexpected shutdown: session=%v busy=%v quitting=%v status=%s err=%v", session, busy, quitting, status, started.Err())
	}
}
