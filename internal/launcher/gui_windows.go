//go:build windows

package launcher

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"track-tagger/internal/app"
	"track-tagger/internal/filenameformat"
	"track-tagger/internal/preferences"
	"track-tagger/internal/service"
)

var user = windows.NewLazySystemDLL("user32.dll")
var shell = windows.NewLazySystemDLL("shell32.dll")
var kernel = windows.NewLazySystemDLL("kernel32.dll")
var gdi = windows.NewLazySystemDLL("gdi32.dll")

func call(d *windows.LazyDLL, n string, args ...any) uintptr {
	a := make([]uintptr, len(args))
	var keep []*uint16
	for i, arg := range args {
		switch x := arg.(type) {
		case string:
			p := wide(x)
			keep = append(keep, p)
			a[i] = uintptr(unsafe.Pointer(p))
		case uintptr:
			a[i] = x
		case unsafe.Pointer:
			a[i] = uintptr(x)
		case int:
			a[i] = uintptr(x)
		case uint32:
			a[i] = uintptr(x)
		default:
			panic(fmt.Sprintf("unsupported Win32 argument %T", arg))
		}
	}
	v, _, _ := d.NewProc(n).Call(a...)
	runtime.KeepAlive(keep)
	runtime.KeepAlive(args)
	return v
}
func wide(s string) *uint16 { p, _ := windows.UTF16PtrFromString(s); return p }
func ptr(s string) string   { return s }

type point struct{ x, y int32 }
type msg struct {
	hwnd           uintptr
	message        uint32
	wparam, lparam uintptr
	time           uint32
	pt             point
	private        uint32
}
type rect struct{ left, top, right, bottom int32 }
type monitorInfo struct {
	size          uint32
	monitor, work rect
	flags         uint32
}
type wc struct {
	size, style                        uint32
	proc                               uintptr
	clsExtra, wndExtra                 int32
	instance, icon, cursor, background uintptr
	menu, class                        *uint16
	smallIcon                          uintptr
}
type notifyIcon struct {
	size                uint32
	hwnd                uintptr
	id, flags, callback uint32
	icon                uintptr
	tip                 [128]uint16
	state, stateMask    uint32
	info                [256]uint16
	timeout             uint32
	title               [64]uint16
	infoFlags           uint32
	guid                windows.GUID
	balloon             uintptr
}
type browseInfo struct {
	owner, root     uintptr
	display         *uint16
	title           *uint16
	flags           uint32
	callback, param uintptr
	image           int32
}

const wake = 0x8001
const trayMessage = 0x8002

var win uintptr
var controls = map[int]uintptr{}
var config Settings
var directory string
var session *service.Session
var busy bool
var startCancel context.CancelFunc
var quitting bool
var status = "Stopped"
var queueMu sync.Mutex
var queue []func()
var taskbar uint32
var tray notifyIcon
var scale = 1.0
var scrollPosition, scrollMaximum int
var trayOK bool
var launcherPane uintptr
var resizeLauncherToContent bool
var openBrowserAfterStart = openBrowser
var details bool
var appVersion = "dev"
var updates *updateController

func diagnosticDetails() string {
	mode := app.DryRun
	if checked(5) {
		mode = app.Copy
	}
	if checked(6) {
		mode = app.Write
	}
	updateStatus := "Not checked"
	installation := "Pending verification"
	if updates != nil {
		if updates.message != "" {
			updateStatus = updates.message
		}
		installation = updates.installationStatus()
		if updates.installationErr != nil {
			installation += " " + updates.installationErr.Error()
		}
	}
	return fmt.Sprintf("Track Tagger %s (windows/%s)\r\nStatus: %s\r\nMode: %s\r\nMusic folder: %s\r\nCopy destination: %s\r\nPolling: %v\r\nURL / details: %s\r\nWindows installation: %s\r\nUpdate status: %s\r\n\r\nRecent activity:\r\n%s", appVersion, runtime.GOARCH, status, mode, get(1), get(2), checked(7), get(21), installation, updateStatus, get(22))
}

func toggleDetails() {
	details = !details
	if details {
		set(15, "Hide details")
	} else {
		set(15, "Details")
	}
	refreshLauncherLayout()
}

func resizeLauncherWindow() {
	var bounds rect
	call(user, "GetWindowRect", win, unsafe.Pointer(&bounds))
	var client rect
	call(user, "GetClientRect", win, unsafe.Pointer(&client))
	monitor := call(user, "MonitorFromWindow", win, 2)
	info := monitorInfo{size: uint32(unsafe.Sizeof(monitorInfo{}))}
	if call(user, "GetMonitorInfoW", monitor, unsafe.Pointer(&info)) != 0 {
		frameHeight := int(bounds.bottom - bounds.top - client.bottom)
		width := int(bounds.right - bounds.left)
		height := min(launcherPixels(launcherBodyHeight()+91)+frameHeight, int(info.work.bottom-info.work.top))
		x := max(int(info.work.left), min(int(bounds.left), int(info.work.right)-width))
		y := max(int(info.work.top), min(int(bounds.top), int(info.work.bottom)-height))
		if int(bounds.left) != x || int(bounds.top) != y || int(bounds.bottom-bounds.top) != height {
			call(user, "SetWindowPos", win, 0, x, y, width, height, 0x14)
		}
	}
	updateLauncherScrollRange()
}

func currentLauncherTab() uintptr {
	return call(user, "SendMessageW", controls[50], 0x130b, 0, 0)
}

func fixedLauncherControl(id int) bool {
	switch id {
	case 10, 11, 12, 14, 15, 16, 20, 50:
		return true
	}
	return false
}

func updateLauncherScrollRange() {
	if launcherPane == 0 {
		return
	}
	var client rect
	call(user, "GetClientRect", win, unsafe.Pointer(&client))
	px := launcherPixels
	height := max(0, int(client.bottom)-px(91))
	call(user, "MoveWindow", launcherPane, 0, px(49), int(client.right), height, 1)
	for _, id := range []int{10, 11, 12, 15, 20} {
		var bounds rect
		call(user, "GetWindowRect", controls[id], unsafe.Pointer(&bounds))
		call(user, "MapWindowPoints", 0, win, unsafe.Pointer(&bounds), 2)
		call(user, "SetWindowPos", controls[id], 0, int(bounds.left), int(client.bottom)-px(36), 0, 0, 0x15)
	}
	scrollMaximum = max(0, px(launcherBodyHeight())-height)
	call(user, "SetScrollRange", win, 1, 0, scrollMaximum, 1)
	scrollTo(scrollPosition)
}

const previewWorkflowLabel = 61
const previewWorkflowHeight = 48

func launcherSessionRows() (consequenceY, progressY, workflowY, messageY, detailsY int) {
	consequenceY = 176
	if checked(5) {
		consequenceY += 64
	}
	messageY = consequenceY + 42
	if checked(5) || checked(6) {
		messageY += 22
	}
	if session != nil || busy {
		messageY = 82
		if checked(5) {
			messageY += 30
		}
	}
	progressY = messageY
	if session != nil && !busy {
		messageY += sessionSummaryHeight + sessionAttentionHeight + 8
	}
	workflowY = messageY
	if !checked(5) && !checked(6) {
		messageY += previewWorkflowHeight + 6
	}
	detailsY = messageY + 8
	if get(21) != "" {
		detailsY += 44
	}
	return
}

func launcherBodyHeight() int {
	if currentLauncherTab() == 1 {
		if checked(18) {
			return 640 + discLabelsHeight + keepBrowserClosedHeight
		}
		return 492 + discLabelsHeight + keepBrowserClosedHeight
	}
	_, _, _, _, detailsY := launcherSessionRows()
	if details {
		return detailsY + 140
	}
	return detailsY
}

func launcherPixels(n int) int { return int(float64(n) * scale) }

func scrollTo(position int) {
	position = max(0, min(position, scrollMaximum))
	delta := scrollPosition - position
	scrollPosition = position
	if delta != 0 && launcherPane != 0 {
		for id, control := range controls {
			if fixedLauncherControl(id) {
				continue
			}
			var bounds rect
			if call(user, "GetWindowRect", control, unsafe.Pointer(&bounds)) != 0 {
				call(user, "MapWindowPoints", 0, launcherPane, unsafe.Pointer(&bounds), 2)
				call(user, "SetWindowPos", control, 0, int(bounds.left), int(bounds.top)+delta, 0, 0, 0x15)
			}
		}
	}
	call(user, "SetScrollPos", win, 1, position, 1)
}

func scrollFocusedControlIntoView() {
	focus := call(user, "GetFocus")
	if focus == 0 || launcherPane == 0 || call(user, "IsChild", launcherPane, focus) == 0 {
		return
	}
	var bounds, client rect
	call(user, "GetWindowRect", focus, unsafe.Pointer(&bounds))
	call(user, "MapWindowPoints", 0, launcherPane, unsafe.Pointer(&bounds), 2)
	call(user, "GetClientRect", launcherPane, unsafe.Pointer(&client))
	if bounds.top < client.top {
		scrollTo(scrollPosition + int(bounds.top-client.top))
	} else if bounds.bottom > client.bottom {
		scrollTo(scrollPosition + int(bounds.bottom-client.bottom))
	}
}

func post(f func()) {
	queueMu.Lock()
	queue = append(queue, f)
	queueMu.Unlock()
	call(user, "PostMessageW", win, wake, 0, 0)
}
func set(id int, s string) {
	call(user, "SetWindowTextW", controls[id], ptr(s))
	if id == 21 && launcherPane != 0 && controls[50] != 0 {
		refreshLauncherLayout()
	}
}
func get(id int) string {
	n := call(user, "GetWindowTextLengthW", controls[id])
	b := make([]uint16, n+1)
	call(user, "GetWindowTextW", controls[id], unsafe.Pointer(&b[0]), n+1)
	return windows.UTF16ToString(b)
}
func checked(id int) bool { return call(user, "SendMessageW", controls[id], 0xf0, 0, 0) == 1 }
func check(id int, b bool) {
	v := uintptr(0)
	if b {
		v = 1
	}
	call(user, "SendMessageW", controls[id], 0xf1, v, 0)
}
func box(s string) { call(user, "MessageBoxW", win, ptr(s), ptr("Track Tagger"), 0x40) }

const (
	filenameFormatEdit = 24 + iota
	filenameFormatSave
	filenameFormatReset
	filenameFormatExampleLabel
	closeActionCombo
	autoFFPCheckbox
)

const filenameFormatStatusLabel = 60

var loadedFilenameFormat string

func updateFilenameFormatExample() {
	format := get(filenameFormatEdit)
	set(filenameFormatExampleLabel, filenameFormatExample(format))
	set(filenameFormatStatusLabel, "")
}

func loadFilenameFormat() string {
	loadedFilenameFormat = preferences.FilenameFormat()
	set(filenameFormatEdit, loadedFilenameFormat)
	updateFilenameFormatExample()
	return loadedFilenameFormat
}

func refresh() {
	refreshSessionProgress()
	active := session != nil || busy || updates != nil && updates.installing
	for _, id := range []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 17, 18, 19, autoFFPCheckbox, filenameFormatEdit, filenameFormatSave, filenameFormatReset} {
		v := uintptr(1)
		if active {
			v = 0
		}
		call(user, "EnableWindow", controls[id], v)
	}
	for _, id := range []int{2, 8} {
		v := 0
		if !active && checked(5) {
			v = 1
		}
		call(user, "EnableWindow", controls[id], v)
	}
	v := uintptr(0)
	if (session != nil || busy) && (!busy || session == nil) {
		v = 1
	}
	call(user, "EnableWindow", controls[11], v)
	v = 0
	if session != nil {
		v = 1
	}
	call(user, "EnableWindow", controls[12], v)
	refreshDiscLabels()
	refreshUpdates()
	refreshLauncherLayout()
}
func logline(s string) {
	post(func() {
		old := get(22)
		if len(old) > 24000 {
			old = old[len(old)-18000:]
			if i := strings.Index(old, "\n"); i >= 0 {
				old = old[i+1:]
			}
		}
		set(22, old+strings.ReplaceAll(s, "\n", "\r\n")+"\r\n")
		call(user, "SendMessageW", controls[22], 0xb1, ^uintptr(0), ^uintptr(0))
		call(user, "SendMessageW", controls[22], 0xb7, 0, 0)
	})
}
func openBrowser() {
	if session != nil {
		if call(shell, "ShellExecuteW", win, ptr("open"), ptr(session.URL()), 0, 0, 1) <= 32 {
			box("Could not open your browser. Copy the displayed local URL into your browser.")
		}
	}
}
func showHelp() {
	if err := openHelp(os.UserCacheDir, func(path string) error {
		if call(shell, "ShellExecuteW", win, ptr("open"), ptr(path), 0, 0, 1) <= 32 {
			return fmt.Errorf("Windows could not open the browser")
		}
		return nil
	}); err != nil {
		box("Could not open Help: " + err.Error())
	}
}
func readSettings() {
	config.Source = strings.TrimSpace(get(1))
	config.Destination = strings.TrimSpace(get(2))
	config.Mode = app.DryRun
	if checked(5) {
		config.Mode = app.Copy
	}
	if checked(6) {
		config.Mode = app.Write
	}
	config.USDates = checked(9)
	config.NoteSuggestions = checked(17)
	config.Poll = checked(7)
	config.AutoCheckUpdates = checked(42)
	config.KeepBrowserClosedOnStart = checked(keepBrowserClosedCheckbox)
}
func start(openReview bool) {
	if busy || session != nil || updates != nil && updates.installing {
		return
	}
	if format := get(filenameFormatEdit); checked(18) && format != loadedFilenameFormat {
		if err := preferences.SetFilenameFormat(format); err != nil {
			call(user, "SendMessageW", controls[50], 0x130c, 1, 0) // TCM_SETCURSEL
			scrollTo(0)
			refreshLauncherLayout()
			if checked(18) {
				call(user, "SetFocus", controls[filenameFormatEdit])
				scrollFocusedControlIntoView()
			}
			box("Could not save the filename format: " + err.Error())
			return
		}
	}
	renameFLACFiles, err := preferences.RenameFiles()
	if err != nil {
		set(21, "Could not load the FLAC renaming preference: "+err.Error())
		return
	}
	check(18, renameFLACFiles)
	updateChecksums, err := preferences.AutomaticChecksums()
	if err != nil {
		set(21, "Could not load the automatic checksum preference: "+err.Error())
		return
	}
	check(19, updateChecksums)
	autoFFP, err := preferences.AutoFFP()
	if err != nil {
		set(21, "Could not load the automatic .ffp preference: "+err.Error())
		return
	}
	check(autoFFPCheckbox, autoFFP)
	format := loadFilenameFormat()
	readSettings()
	if e := config.Validate(); e != nil {
		box(e.Error())
		return
	}
	if e := Save(directory, config); e != nil {
		box("Cannot save settings: " + e.Error())
		return
	}
	busy = true
	status = "Starting"
	stopSessionProgress()
	set(21, "")
	refresh()
	s := config
	pack := resolveNoteSuggestionsPath(noteSuggestionsPath, s.NoteSuggestions)
	if s.Mode != app.Copy {
		s.Destination = ""
	}
	ctx, cancel := context.WithCancel(context.Background())
	startCancel = cancel
	go func() {
		started, e := service.Start(ctx, service.Options{Options: app.Options{KeepFilenames: !renameFLACFiles, FilenameFormat: format, DisableAutomaticChecksums: !updateChecksums, DisableAutoFFP: !autoFFP, ReviewAmbiguousDates: !s.USDates, Source: s.Source, Destination: s.Destination, State: directory, Mode: s.Mode, Settle: 2 * time.Minute}, Poll: s.UsePolling(), FallbackPort: true, NoteSuggestionsPath: pack}, logline)
		post(func() {
			busy = false
			if e != nil {
				if ctx.Err() != nil {
					status = "Stopped"
					set(21, "Startup canceled. Choose settings and click Start when ready.")
				} else {
					status = "Error"
					set(21, "Could not start: "+e.Error()+". Check folders and permissions, then try Start again.")
				}
				refresh()
				if quitting {
					call(user, "DestroyWindow", win)
				}
				return
			}
			session = started
			status = "Running"
			sessionProgress.background = s.KeepBrowserClosedOnStart && !quitting && ctx.Err() == nil
			sessionProgress.text = "Checking recordings…"
			if pack != "" && !started.NoteSuggestionsAvailable() {
				set(21, started.URL()+"\r\nShow-notes suggestions unavailable. See details.")
			} else {
				set(21, started.URL())
			}
			refresh()
			if quitting || ctx.Err() != nil {
				stop(quitting)
			} else if openReview && !s.KeepBrowserClosedOnStart {
				openBrowserAfterStart()
			}
			go monitorSessionProgress(started, sessionProgress.background, func() {
				if session != started {
					return
				}
				session = nil
				busy = false
				status = "Stopped"
				notifyFailure := sessionProgress.background && !quitting
				stopSessionProgress()
				if e := started.Err(); e != nil {
					status = "Error"
					set(21, e.Error())
					if notifyFailure {
						showSessionNotification("Track Tagger stopped with an error", "Open Track Tagger to see the error and restart processing.")
					}
				} else {
					set(21, "")
				}
				if !quitting {
					loadDiscLabelMode()
				}
				refresh()
				if quitting {
					call(user, "DestroyWindow", win)
				}
			})
		})
	}()
}
func stop(quit bool) {
	if quit && updates != nil && updates.busy {
		updates.CancelThen(func() { stop(true) })
		return
	}
	if quit {
		quitting = true
		if session == nil && !busy {
			readSettings()
			if e := Save(directory, config); e != nil {
				box("Cannot save settings: " + e.Error())
			}
		}
	}
	if session == nil {
		if busy && startCancel != nil {
			startCancel()
		}
		if !busy && quit {
			call(user, "DestroyWindow", win)
		}
		return
	}
	if busy {
		return
	}
	busy = true
	status = "Stopping"
	dismissSessionNotification()
	refresh()
	s := session
	go s.Stop()
}
func show() {
	call(user, "ShowWindow", win, 9)
	call(user, "SetForegroundWindow", win)
}
func choose(id int) {
	var display [260]uint16
	bi := browseInfo{owner: win, display: &display[0], title: wide("Choose a folder"), flags: 0x41}
	p := call(shell, "SHBrowseForFolderW", unsafe.Pointer(&bi))
	if p == 0 {
		return
	}
	defer call(windows.NewLazySystemDLL("ole32.dll"), "CoTaskMemFree", p)
	var path [32768]uint16
	if call(shell, "SHGetPathFromIDListEx", p, unsafe.Pointer(&path[0]), 32768, 0) != 0 {
		set(id, windows.UTF16ToString(path[:]))
		if id == 1 && !config.PollOverride {
			config.Source = get(1)
			check(7, config.UsePolling())
		}
	}
}
func addTray() {
	tray = notifyIcon{hwnd: win, id: 1, flags: 7, callback: trayMessage, icon: call(user, "LoadIconW", call(kernel, "GetModuleHandleW", 0), 1)}
	tray.size = uint32(unsafe.Sizeof(tray))
	copy(tray.tip[:], windows.StringToUTF16("Track Tagger"))
	trayOK = call(shell, "Shell_NotifyIconW", 0, unsafe.Pointer(&tray)) != 0
}
func proc(h uintptr, m uint32, w, l uintptr) uintptr {
	switch m {
	case 0x10:
		if config.QuitOnClose {
			stop(true)
			return 0
		}
		if !trayOK {
			box("The notification-area icon is unavailable. Use Quit in this window to stop safely and exit.")
			return 0
		}
		if !config.CloseExplained {
			box("Track Tagger will remain in the notification area. Use its tray menu to Show, Stop, or Quit. Closing this window does not stop processing.")
			config.CloseExplained = true
			_ = saveWindowPreference(func(s *Settings) { s.CloseExplained = true })
		}
		call(user, "ShowWindow", h, 0)
		return 0
	case 2:
		call(shell, "Shell_NotifyIconW", 2, unsafe.Pointer(&tray))
		call(user, "PostQuitMessage", 0)
		return 0
	case 0x5: // WM_SIZE
		updateLauncherScrollRange()
	case 0x4e: // WM_NOTIFY
		if l != 0 {
			header := *(**struct {
				window, id uintptr
				code       int32
			})(unsafe.Pointer(&l))
			if header.id == 50 && header.code == -551 { // TCN_SELCHANGE
				scrollTo(0)
				if currentLauncherTab() == 1 {
					loadDiscLabelMode()
					refreshDiscLabels()
				}
				refreshLauncherLayout()
			}
		}
	case 0x115:
		position := scrollPosition
		switch w & 0xffff {
		case 0:
			position -= 30
		case 1:
			position += 30
		case 2:
			position -= 180
		case 3:
			position += 180
		case 4, 5:
			position = int((w >> 16) & 0xffff)
		}
		scrollTo(position)
		return 0
	case 0x20a:
		scrollTo(scrollPosition - int(int16(w>>16))/4)
		return 0
	case wake:
		queueMu.Lock()
		q := queue
		queue = nil
		queueMu.Unlock()
		for _, f := range q {
			f()
		}
		return 0
	case trayMessage:
		if uint32(l) == trayBalloonClick {
			call(user, "SendMessageW", controls[50], 0x130c, 0, 0) // TCM_SETCURSEL
			scrollTo(0)
			refreshLauncherLayout()
			show()
			return 0
		}
		if uint32(l) == 0x203 {
			show()
		}
		if uint32(l) == 0x205 {
			menu := call(user, "CreatePopupMenu")
			for _, x := range []struct {
				id   uintptr
				text string
			}{{101, "Show Track Tagger"}, {102, "Open browser"}, {103, "Stop"}, {104, "Quit"}} {
				call(user, "AppendMenuW", menu, 0, x.id, ptr(x.text))
			}
			var p point
			call(user, "GetCursorPos", unsafe.Pointer(&p))
			call(user, "SetForegroundWindow", h)
			id := call(user, "TrackPopupMenu", menu, 0x100, uintptr(p.x), uintptr(p.y), 0, h, 0)
			call(user, "DestroyMenu", menu)
			switch id {
			case 101:
				show()
			case 102:
				openBrowser()
			case 103:
				stop(false)
			case 104:
				stop(true)
			}
		}
		return 0
	case 0x111:
		id := int(w & 0xffff)
		if (id == 1 || id == 2) && w>>16 == 0x300 { // EN_CHANGE
			refreshLauncherLayout()
		}
		if id == 1 && (w>>16 == 0x200 || w>>16 == 0x300) && !config.PollOverride {
			config.Source = get(1)
			check(7, config.UsePolling())
		}
		switch id {
		case 3:
			choose(1)
		case 8:
			choose(2)
		case 4, 5, 6:
			for _, i := range []int{4, 5, 6} {
				check(i, i == id)
			}
			refresh()
		case 7:
			config.PollOverride = true
		case 10:
			start(true)
			if busy {
				call(user, "SetFocus", controls[11])
			}
		case 11:
			stop(false)
			if currentLauncherTab() == 1 {
				call(user, "SetFocus", controls[50])
			}
		case 12:
			openBrowser()
		case 14:
			stop(true)
		case 15:
			toggleDetails()
			if details {
				scrollTo(scrollMaximum)
			}
		case 16:
			showHelp()
		case 35:
			box(filenameNumberingHelp + "\r\n%D disc/track, %s set/track, %t title, %a album, %d date, %e extension, %% percent.\r\nUse %S %t.%e for combined Early Show and Late Show recordings.")
		case 9, 17:
			config.USDates = checked(9)
			config.NoteSuggestions = checked(17)
			if e := Save(directory, config); e != nil {
				box("Could not save review preferences: " + e.Error())
			}
		case 18:
			renameFLACFiles := checked(18)
			if err := preferences.SetRenameFiles(renameFLACFiles); err != nil {
				check(18, !renameFLACFiles)
				box("Could not save the FLAC renaming preference: " + err.Error())
			}
			refreshLauncherLayout()
		case 19:
			updateChecksums := checked(19)
			if err := preferences.SetAutomaticChecksums(updateChecksums); err != nil {
				check(19, !updateChecksums)
				box("Could not save the automatic checksum preference: " + err.Error())
			}
			refreshLauncherLayout()
		case autoFFPCheckbox:
			enabled := checked(autoFFPCheckbox)
			if err := preferences.SetAutoFFP(enabled); err != nil {
				check(autoFFPCheckbox, !enabled)
				box("Could not save the automatic .ffp preference: " + err.Error())
			}
			refreshLauncherLayout()
		case closeActionCombo:
			if uint32(w>>16) == 1 { // CBN_SELCHANGE
				quit := call(user, "SendMessageW", controls[id], 0x147, 0, 0) == 1 // CB_GETCURSEL
				if err := saveWindowPreference(func(s *Settings) { s.QuitOnClose = quit }); err != nil {
					selectCloseAction()
					box("Could not save the window close preference: " + err.Error())
				} else {
					config.QuitOnClose = quit
				}
			}
		case keepBrowserClosedCheckbox:
			if w>>16 == 0 { // BN_CLICKED
				saveBackgroundStartPreference()
			}
		case filenameFormatEdit:
			if uint32(w>>16) == 0x300 {
				updateFilenameFormatExample()
			}
		case filenameFormatSave, filenameFormatReset:
			format := filenameformat.Default
			if id == filenameFormatSave {
				format = get(filenameFormatEdit)
			}
			if err := preferences.SetFilenameFormat(format); err != nil {
				box("Could not save the filename format: " + err.Error())
				return 0
			}
			loadFilenameFormat()
			set(filenameFormatStatusLabel, "Filename format saved.")
		case discLabelNumeric, discLabelShow, discLabelSet, discLabelAutomatic:
			if w>>16 == 0 { // BN_CLICKED
				changeDiscLabelMode(id)
			}
		case 41:
			if updates != nil {
				updates.Check()
			}
		case 42:
			config.AutoCheckUpdates = checked(42)
			if e := Save(directory, config); e != nil {
				set(43, "Could not save update preference: "+e.Error())
			}
		case 44:
			openReleaseNotes()
		case 45:
			confirmInstallUpdate()
		case 13:
			if call(user, "OpenClipboard", h) != 0 {
				call(user, "EmptyClipboard")
				text := diagnosticDetails()
				b := windows.StringToUTF16(text)
				mem := call(kernel, "GlobalAlloc", 0x42, uintptr(len(b)*2))
				p := call(kernel, "GlobalLock", mem)
				if p == 0 {
					call(kernel, "GlobalFree", mem)
					call(user, "CloseClipboard")
					break
				}
				call(windows.NewLazySystemDLL("ntdll.dll"), "RtlMoveMemory", p, unsafe.Pointer(&b[0]), uintptr(len(b)*2))
				call(kernel, "GlobalUnlock", mem)
				call(user, "SetClipboardData", 13, mem)
				call(user, "CloseClipboard")
			}
		}
		return 0
	}
	if m == taskbar {
		addTray()
		return 0
	}
	return call(user, "DefWindowProcW", h, uintptr(m), w, l)
}

var noteSuggestionsPath string

// The live form can contain folder and mode edits that have not been saved together.
func saveWindowPreference(update func(*Settings)) error {
	saved, err := Load(directory)
	if err != nil {
		return err
	}
	update(&saved)
	return Save(directory, saved)
}

func selectCloseAction() {
	index := 0
	if config.QuitOnClose {
		index = 1
	}
	call(user, "SendMessageW", controls[closeActionCombo], 0x14e, index, 0) // CB_SETCURSEL
}

func refreshLauncherLayout() {
	if launcherPane == 0 || controls[50] == 0 {
		return
	}
	settings := currentLauncherTab() == 1
	running := session != nil || busy
	copyMode, writeMode := checked(5), checked(6)
	show := func(visible bool, ids ...int) {
		for _, id := range ids {
			call(user, "ShowWindow", controls[id], mapShow(visible))
		}
	}

	label := "Start preview"
	consequence := "Review proposed changes without modifying your music."
	title := "Preview session"
	if copyMode {
		label = "Start copying"
		consequence = "Copy and tag eligible recordings after files settle. Source files stay unchanged."
		title = "Copy session"
	}
	if writeMode {
		label = "Start updating originals"
		consequence = "Tag eligible originals after files settle. This changes files in the music folder."
		title = "Update originals session"
	}
	set(previewWorkflowLabel, "Save review keeps Preview running. To apply changes, click Stop.\r\n"+
		"Choose Copy to another folder or Update originals, then start again.")
	set(10, label)
	set(33, consequence)
	formatEffect := func(id int, label string) string {
		if checked(id) {
			return label + " on"
		}
		return label + " off"
	}
	set(53, strings.Join([]string{
		formatEffect(18, "FLAC renaming"),
		formatEffect(19, "verified checksums"),
		formatEffect(autoFFPCheckbox, ".ffp maintenance"),
	}, "  ·  "))
	if running {
		set(54, title)
		set(55, "Music folder   "+get(1))
		if copyMode {
			set(56, "Copy destination   "+get(2))
		}
	}
	canStart := !running && (updates == nil || !updates.installing) &&
		strings.TrimSpace(get(1)) != "" && (!copyMode || strings.TrimSpace(get(2)) != "")
	call(user, "EnableWindow", controls[10], mapShow(canStart))
	show(!settings && !running, 30, 1, 3, 31, 4, 5, 6, 33)
	show(!settings && !running && copyMode, 32, 2, 8)
	show(!settings && !running && (copyMode || writeMode), 53)
	show(!settings && !copyMode && !writeMode, previewWorkflowLabel)
	show(!settings && running, 54, 55)
	show(!settings && running && copyMode, 56)
	show(!settings && session != nil && !busy, sessionSummaryLabel, sessionAttentionLabel)
	show(!settings, 15)
	show(!settings && get(21) != "", 21)
	show(!settings && details, 22, 13)
	show(!settings && !running, 10)
	show(!settings && session != nil, 12)
	show(running, 11)
	show(settings, 57, 7, 9, 17, 58, 18, 19, autoFFPCheckbox, discLabelsHeading, discLabelsHelp, 59, 40, updateInstallationLabel, 41, 42, 43, 44, 45, 36, closeActionCombo)
	show(settings, keepBrowserClosedCheckbox, keepBrowserClosedStatus)
	show(settings && checked(18), 34, filenameFormatEdit, filenameFormatSave, filenameFormatReset, filenameFormatExampleLabel, 35, filenameFormatStatusLabel)

	// Keep the explanation next to its mode and the local URL next to the running paths.
	consequenceY, progressY, workflowY, messageY, detailsY := launcherSessionRows()
	for _, line := range []struct{ id, x, y int }{
		{33, 22, consequenceY}, {53, 22, consequenceY + 35},
		{sessionSummaryLabel, 22, progressY}, {sessionAttentionLabel, 22, progressY + sessionSummaryHeight + 2},
		{previewWorkflowLabel, 22, workflowY}, {21, 22, messageY},
		{22, 22, detailsY}, {13, 580, detailsY + 99},
	} {
		call(user, "SetWindowPos", controls[line.id], 0, launcherPixels(line.x), launcherPixels(line.y)-scrollPosition, 0, 0, 0x15)
	}
	formatOffset := 0
	if !checked(18) {
		formatOffset = 148
	}
	for _, option := range discLabelOptions {
		show(settings, option.id)
		call(user, "SetWindowPos", controls[option.id], 0, launcherPixels(option.x), launcherPixels(option.y-formatOffset)-scrollPosition, 0, 0, 0x15)
	}
	for _, row := range []struct{ id, x, y int }{
		{discLabelsHeading, 22, discLabelsTop}, {discLabelsHelp, 22, discLabelsTop + 76},
		{59, 22, 386 + discLabelsHeight}, {40, 470, 386 + discLabelsHeight},
		{updateInstallationLabel, 22, 413 + discLabelsHeight}, {42, 22, 466 + discLabelsHeight},
		{41, 22, 497 + discLabelsHeight}, {44, 197, 497 + discLabelsHeight}, {45, 332, 497 + discLabelsHeight},
		{43, 22, 533 + discLabelsHeight}, {36, 22, 583 + discLabelsHeight}, {closeActionCombo, 22, 605 + discLabelsHeight},
		{keepBrowserClosedCheckbox, 22, 644 + discLabelsHeight}, {keepBrowserClosedStatus, 375, 644 + discLabelsHeight},
	} {
		call(user, "SetWindowPos", controls[row.id], 0, launcherPixels(row.x), launcherPixels(row.y-formatOffset)-scrollPosition, 0, 0, 0x15)
	}
	updateLauncherTabCaption()
	if resizeLauncherToContent {
		resizeLauncherWindow()
	} else {
		updateLauncherScrollRange()
	}
}

func mapShow(visible bool) int {
	if visible {
		return 1
	}
	return 0
}

type launcherTabItem struct {
	mask, state, stateMask uint32
	text                   *uint16
	textSize, image        int32
	param                  uintptr
}

func updateLauncherTabCaption() {
	caption := "Settings"
	if updates != nil && updates.release != nil {
		caption = "Settings (update available)"
	}
	if caption == settingsTabCaption {
		return
	}
	item := launcherTabItem{mask: 1, text: wide(caption)}
	call(user, "SendMessageW", controls[50], 0x133d, 1, unsafe.Pointer(&item)) // TCM_SETITEMW
	runtime.KeepAlive(item)
	settingsTabCaption = caption
}

var settingsTabCaption string

func createLauncherControls(window, instance, font uintptr, dpiScale float64) {
	px := func(n int) int { return int(float64(n) * dpiScale) }
	add := func(id int, kind, text string, style uintptr, x, y, width, height int) {
		parent := launcherPane
		if fixedLauncherControl(id) {
			parent = window
		}
		h := call(user, "CreateWindowExW", 0, ptr(kind), ptr(text), 0x40000000|style, px(x), px(y), px(width), px(height), parent, id, instance, 0)
		controls[id] = h
		call(user, "SendMessageW", h, 0x30, font, 1)
	}

	common := struct{ size, classes uint32 }{8, 8} // ICC_TAB_CLASSES
	call(windows.NewLazySystemDLL("comctl32.dll"), "InitCommonControlsEx", unsafe.Pointer(&common))
	add(50, "SysTabControl32", "", 0x10000, 20, 11, 440, 35)
	for i, title := range []string{"Session", "Settings"} {
		item := launcherTabItem{mask: 1, text: wide(title)}
		call(user, "SendMessageW", controls[50], 0x133e, i, unsafe.Pointer(&item)) // TCM_INSERTITEMW
		runtime.KeepAlive(item)
	}
	call(user, "ShowWindow", controls[50], 1)
	class := wc{
		proc:     launcherPaneCallback,
		instance: instance, background: 6, class: wide("TrackTaggerLauncherPane"),
		cursor: call(user, "LoadCursorW", 0, 32512),
	}
	class.size = uint32(unsafe.Sizeof(class))
	call(user, "RegisterClassExW", unsafe.Pointer(&class))
	launcherPane = call(user, "CreateWindowExW", 0x10000, ptr("TrackTaggerLauncherPane"), 0, 0x50000000|0x02000000, 0, px(49), 0, 0, window, 0, instance, 0)

	add(30, "STATIC", "&Music folder", 0, 22, 12, 698, 22)
	add(1, "EDIT", config.Source, 0x810080, 22, 36, 588, 30)
	add(3, "BUTTON", "Browse…", 0x10000, 620, 36, 100, 30)
	add(31, "STATIC", "Processing mode", 0, 22, 78, 698, 22)
	add(4, "BUTTON", "&Preview", 0x30009, 22, 102, 698, 23)
	add(5, "BUTTON", "&Copy to another folder", 0x9, 22, 125, 698, 23)
	add(6, "BUTTON", "&Update originals", 0x9, 22, 148, 698, 23)
	add(32, "STATIC", "Copy &destination", 0x20000, 22, 173, 698, 22)
	add(2, "EDIT", config.Destination, 0x810080, 22, 197, 588, 30)
	add(8, "BUTTON", "Browse…", 0x10000, 620, 197, 100, 30)
	add(33, "STATIC", "", 0x80, 22, 235, 698, 35)
	add(53, "STATIC", "", 0x80, 22, 270, 698, 23)
	add(54, "STATIC", "", 0x80, 22, 18, 698, 24)
	add(55, "STATIC", "", 0x4080, 22, 52, 698, 24)
	add(56, "STATIC", "", 0x4080, 22, 82, 698, 24)
	add(sessionSummaryLabel, "STATIC", "", 0x80, 22, 0, 698, sessionSummaryHeight)
	add(sessionAttentionLabel, "STATIC", "", 0x80, 22, 0, 698, sessionAttentionHeight)
	add(previewWorkflowLabel, "STATIC", "", 0x80, 22, 0, 698, previewWorkflowHeight)
	add(21, "EDIT", "", 0xa10804, 22, 296, 698, 44)
	add(22, "EDIT", "", 0xa10844, 22, 346, 698, 90)
	add(13, "BUTTON", "Copy details", 0x10000, 580, 443, 140, 30)

	add(57, "STATIC", "Discovery and review", 0, 22, 12, 698, 23)
	add(7, "BUTTON", "Use polling for network shares and mapped drives", 0x10003, 22, 40, 698, 24)
	add(9, "BUTTON", "Use US format for ambiguous dates", 0x10003, 22, 64, 698, 24)
	add(17, "BUTTON", "Offer suggestions from show notes", 0x10003, 22, 88, 698, 24)
	add(58, "STATIC", "File changes", 0, 22, 125, 698, 23)
	add(18, "BUTTON", "Rename FLAC files", 0x10003, 22, 152, 698, 24)
	add(19, "BUTTON", "Automatically update verified checksums", 0x10003, 22, 176, 698, 24)
	add(autoFFPCheckbox, "BUTTON", "Automatically create or rebuild .ffp files", 0x10003, 22, 200, 698, 24)
	add(34, "STATIC", "&Filename format", 0, 22, 232, 698, 23)
	add(filenameFormatEdit, "EDIT", "", 0x810080, 22, 255, 439, 28)
	add(filenameFormatSave, "BUTTON", "Save format", 0x10000, 471, 255, 115, 28)
	add(filenameFormatReset, "BUTTON", "Restore default", 0x10000, 596, 255, 124, 28)
	add(filenameFormatExampleLabel, "EDIT", "", 0xa10804, 22, 291, 698, 45)
	add(35, "BUTTON", "Filename tokens…", 0x10000, 22, 340, 153, 28)
	add(filenameFormatStatusLabel, "STATIC", "", 0, 187, 343, 533, 24)
	add(discLabelsHeading, "STATIC", "Disc labels", 0, 22, discLabelsTop, 698, 23)
	for i, option := range discLabelOptions {
		style := uintptr(0x9) // BS_AUTORADIOBUTTON
		if i == 0 {
			style |= 0x30000 // WS_GROUP | WS_TABSTOP
		}
		add(option.id, "BUTTON", option.label, style, option.x, option.y, 345, 24)
	}
	add(discLabelsHelp, "STATIC", "", 0x20000, 22, discLabelsTop+76, 698, 48) // WS_GROUP ends the radio group.
	add(59, "STATIC", "Updates", 0, 22, 386, 250, 23)
	add(40, "STATIC", "Version "+appVersion, 0x2, 470, 386, 250, 23)
	add(updateInstallationLabel, "STATIC", "", 0, 22, 413, 698, 48)
	add(42, "BUTTON", "Check automatically at startup", 0x10003, 22, 466, 698, 24)
	add(41, "BUTTON", "Check for updates", 0x10000, 22, 497, 165, 29)
	add(44, "BUTTON", "Release notes", 0x10000, 197, 497, 125, 29)
	add(45, "BUTTON", "Install update", 0x10000, 332, 497, 125, 29)
	add(43, "STATIC", "", 0, 22, 533, 698, 48)
	add(36, "STATIC", "When window &closes", 0, 22, 583, 698, 22)
	add(closeActionCombo, "COMBOBOX", "", 0x10003, 22, 605, 285, 105)
	for _, choice := range []string{"Keep running in the system tray", "Quit Track Tagger"} {
		call(user, "SendMessageW", controls[closeActionCombo], 0x143, 0, choice)
	}
	selectCloseAction()
	add(keepBrowserClosedCheckbox, "BUTTON", "Keep browser closed on start", 0x10003, 22, 644, 345, 24)
	add(keepBrowserClosedStatus, "STATIC", "", 0x80, 375, 644, 345, 24)

	add(16, "BUTTON", "Help", 0x10000, 570, 9, 68, 30)
	add(14, "BUTTON", "Quit", 0x10000, 648, 9, 72, 30)
	call(user, "ShowWindow", controls[14], 1)
	call(user, "ShowWindow", controls[16], 1)
	add(20, "STATIC", "Stopped", 0x200, 22, 0, 205, 30)
	call(user, "ShowWindow", controls[20], 1)
	add(15, "BUTTON", "Details", 0x10000, 265, 0, 108, 30)
	add(12, "BUTTON", "Open browser", 0x10000, 383, 0, 132, 30)
	add(10, "BUTTON", "Start preview", 0x10000, 520, 0, 200, 30)
	add(11, "BUTTON", "Stop", 0x10000, 630, 0, 90, 30)
	settingsTabCaption = "Settings"
	check(4, config.Mode != app.Copy && config.Mode != app.Write)
	check(5, config.Mode == app.Copy)
	check(6, config.Mode == app.Write)
	headingFont := call(gdi, "CreateFontW", -px(16), 0, 0, 0, 600, 0, 0, 0, 1, 0, 0, 0, 0, ptr("Segoe UI"))
	if headingFont != 0 {
		if call(user, "SetPropW", launcherPane, ptr("TrackTaggerHeadingFont"), headingFont) != 0 {
			for _, id := range []int{30, 31, 32, 54, sessionAttentionLabel, 57, 58, discLabelsHeading, 59, 36} {
				call(user, "SendMessageW", controls[id], 0x30, headingFont, 1)
			}
		} else {
			call(gdi, "DeleteObject", headingFont)
		}
	}
	refreshLauncherLayout()
}

var launcherPaneCallback = syscall.NewCallback(func(window uintptr, message uint32, w, l uintptr) uintptr {
	switch message {
	case 0x135, 0x138: // WM_CTLCOLORBTN, WM_CTLCOLORSTATIC
		call(gdi, "SetBkColor", w, call(user, "GetSysColor", 5)) // COLOR_WINDOW
		return call(user, "GetSysColorBrush", 5)
	case 0x82: // WM_NCDESTROY
		if font := call(user, "RemovePropW", window, ptr("TrackTaggerHeadingFont")); font != 0 {
			call(gdi, "DeleteObject", font)
		}
	case 0x111, 0x20a: // WM_COMMAND, WM_MOUSEWHEEL
		return call(user, "SendMessageW", call(user, "GetParent", window), uintptr(message), w, l)
	}
	return call(user, "DefWindowProcW", window, uintptr(message), w, l)
})

func Run(version string, resumeServer bool, packagePath string) {
	noteSuggestionsPath = packagePath
	appVersion = version
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	call(user, "SetProcessDPIAware")
	call(windows.NewLazySystemDLL("ole32.dll"), "CoInitializeEx", 0, 2)
	defer call(windows.NewLazySystemDLL("ole32.dll"), "CoUninitialize")
	var configErr error
	directory, configErr = ConfigDir()
	if configErr != nil {
		box("Cannot find your user configuration folder: " + configErr.Error())
		return
	}
	var e error
	config, e = Load(directory)
	if e != nil {
		config = defaultSettings()
	}
	sid := "user"
	if token, err := windows.OpenCurrentProcessToken(); err == nil {
		if u, err := token.GetTokenUser(); err == nil {
			sid = u.User.Sid.String()
		}
		token.Close()
	}
	mutex, err := windows.CreateMutex(nil, false, wide(`Local\TrackTaggerLauncher-`+sid))
	if err == windows.ERROR_ALREADY_EXISTS {
		if mutex != 0 {
			defer windows.CloseHandle(mutex)
		}
		var h uintptr
		for i := 0; i < 30; i++ {
			h = call(user, "FindWindowW", ptr("TrackTaggerLauncher"), 0)
			if h != 0 {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		if h == 0 {
			box("Track Tagger is already starting. Try opening it again shortly.")
			return
		}
		call(user, "ShowWindow", h, 9)
		call(user, "SetForegroundWindow", h)
		return
	}
	if err != nil {
		box("Cannot establish the single-instance lock: " + err.Error())
		return
	}
	if mutex != 0 {
		defer windows.CloseHandle(mutex)
	}
	instance := call(kernel, "GetModuleHandleW", 0)
	class := wc{proc: syscall.NewCallback(proc), instance: instance, cursor: call(user, "LoadCursorW", 0, 32512), background: 16, class: wide("TrackTaggerLauncher")}
	class.icon = call(user, "LoadIconW", instance, 1)
	class.smallIcon = class.icon
	class.size = uint32(unsafe.Sizeof(class))
	call(user, "RegisterClassExW", unsafe.Pointer(&class))
	dc := call(user, "GetDC", 0)
	scale = float64(call(gdi, "GetDeviceCaps", dc, 88)) / 96
	call(user, "ReleaseDC", 0, dc)
	win = call(user, "CreateWindowExW", 0, ptr("TrackTaggerLauncher"), ptr("Track Tagger"), 0xea0000, 0x80000000, 0x80000000, int(760*scale), int(450*scale), 0, 0, instance, 0)
	if win == 0 {
		box("Cannot create the Track Tagger window. Restart Windows and try again.")
		return
	}
	font := call(gdi, "CreateFontW", uintptr(int32(-int32(16*scale))), 0, 0, 0, 400, 0, 0, 0, 1, 0, 0, 0, 0, ptr("Segoe UI"))
	defer call(gdi, "DeleteObject", font)
	createLauncherControls(win, instance, font, scale)
	resizeLauncherToContent = true
	check(42, config.AutoCheckUpdates)
	check(keepBrowserClosedCheckbox, config.KeepBrowserClosedOnStart)
	renameFLACFiles, renameErr := preferences.RenameFiles()
	check(18, renameErr == nil && renameFLACFiles)
	loadFilenameFormat()
	updateChecksums, checksumErr := preferences.AutomaticChecksums()
	check(19, checksumErr == nil && updateChecksums)
	autoFFP, autoFFPErr := preferences.AutoFFP()
	check(autoFFPCheckbox, autoFFPErr == nil && autoFFP)
	loadDiscLabelMode()
	check(17, config.NoteSuggestions)
	check(9, config.USDates)
	check(7, config.UsePolling())
	id := 4
	if config.Mode == app.Copy {
		id = 5
	}
	if config.Mode == app.Write {
		id = 6
	}
	check(id, true)
	resizeLauncherWindow()
	taskbar = uint32(call(user, "RegisterWindowMessageW", ptr("TaskbarCreated")))
	addTray()
	initializeUpdates()
	refresh()
	call(user, "ShowWindow", win, 1)
	call(user, "UpdateWindow", win)
	call(user, "SetFocus", controls[1])
	if config.AutoCheckUpdates {
		updates.Check()
	}
	if e != nil {
		box(fmt.Sprint("Settings could not be loaded; Preview selected. ", e))
	} else if resumeServer {
		start(false)
	}
	if renameErr != nil {
		set(21, "Could not load the FLAC renaming preference: "+renameErr.Error())
	} else if checksumErr != nil {
		set(21, "Could not load the automatic checksum preference: "+checksumErr.Error())
	} else if autoFFPErr != nil {
		set(21, "Could not load the automatic .ffp preference: "+autoFFPErr.Error())
	}
	var message msg
	for {
		r := call(user, "GetMessageW", unsafe.Pointer(&message), 0, 0, 0)
		if r == 0 || r == ^uintptr(0) {
			break
		}
		if call(user, "IsDialogMessageW", win, unsafe.Pointer(&message)) == 0 {
			call(user, "TranslateMessage", unsafe.Pointer(&message))
			call(user, "DispatchMessageW", unsafe.Pointer(&message))
		} else if message.message == 0x100 {
			scrollFocusedControlIntoView()
		}
	}
}
