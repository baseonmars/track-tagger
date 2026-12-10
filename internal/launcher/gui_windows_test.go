//go:build windows

package launcher

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"unsafe"

	flac "github.com/go-flac/go-flac/v2"

	"track-tagger/internal/app"
	"track-tagger/internal/service"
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

func TestNativeResumeSuppressesBrowserButManualStartOpensIt(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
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
	for _, id := range []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 20, 21, 22} {
		kind := "BUTTON"
		if id == 1 || id == 2 || id >= 20 {
			kind = "EDIT"
		}
		controls[id] = call(user, "CreateWindowExW", 0, ptr(kind), ptr(""), 0x40000000, 0, 0, 300, 25, win, id, 0, 0)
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
		name       string
		openReview bool
		wantOpens  int
	}{{"update resume", false, 0}, {"manual start", true, 1}} {
		start(tc.openReview)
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
	logs := make(chan string, 32)
	started, err := service.Start(context.Background(), service.Options{
		Options: app.Options{Source: source, State: directory, Mode: app.DryRun},
		Addr:    "127.0.0.1:0",
	}, func(s string) { logs <- s })
	if err != nil {
		t.Fatal(err)
	}
	defer started.Stop()
	session, busy, quitting = started, false, false
	config.CloseExplained, trayOK = true, true
	show()
	proc(win, 0x10, 0, 0)
	if call(user, "IsWindowVisible", win) != 0 {
		t.Fatal("default close left launcher visible")
	}

	recording := filepath.Join(source, "Band 1970-01-20")
	if err := os.Mkdir(recording, 0700); err != nil {
		t.Fatal(err)
	}
	var audio bytes.Buffer
	fixture := flac.File{Meta: []*flac.MetaDataBlock{{Type: flac.StreamInfo, Data: make([]byte, 34)}}, Frames: bytes.NewReader([]byte{0xff, 0xf8, 0, 1, 2, 3})}
	if _, err := fixture.WriteTo(&audio); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(recording, "t01.flac"), audio.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(recording, "notes.txt"), []byte("Artist: Band\nDate: 1970-01-20\nVenue: Hall\nCity: London\n01. First Song\n"), 0600); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(45 * time.Second)
	for ready := false; !ready; {
		select {
		case line := <-logs:
			t.Log(line)
			ready = strings.HasPrefix(line, "ready (preview only):") && strings.Contains(line, filepath.Base(recording))
		case <-deadline:
			t.Fatal("watcher did not preview the recording while the launcher was hidden")
		}
	}

	proc(win, trayMessage, 0, 0x203)
	if call(user, "IsWindowVisible", win) == 0 {
		t.Fatal("tray double-click did not reopen launcher")
	}
	call(user, "SendMessageW", controls[closeActionCombo], 0x14e, 1, 0)
	proc(win, 0x111, 1<<16|closeActionCombo, controls[closeActionCombo])
	saved, err := Load(directory)
	if err != nil || !saved.QuitOnClose {
		t.Fatalf("quit selection was not persisted: %+v, %v", saved, err)
	}
	proc(win, 0x10, 0, 0)
	select {
	case <-started.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("closing the launcher did not stop its preview service")
	}
	if !quitting || started.Err() != nil {
		t.Fatalf("unexpected shutdown: quitting=%v err=%v", quitting, started.Err())
	}
}
