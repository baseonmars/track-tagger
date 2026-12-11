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
	if updates != nil {
		updateStatus = updates.message
	}
	return fmt.Sprintf("Track Tagger %s (windows/%s)\r\nStatus: %s\r\nMode: %s\r\nMusic folder: %s\r\nCopy destination: %s\r\nPolling: %v\r\nURL / details: %s\r\nUpdate status: %s\r\n\r\nRecent activity:\r\n%s", appVersion, runtime.GOARCH, status, mode, get(1), get(2), checked(7), get(21), updateStatus, get(22))
}

func toggleDetails() {
	details = !details
	for _, id := range []int{22, 13} {
		v := 0
		if details {
			v = 5
		}
		call(user, "ShowWindow", controls[id], v)
	}
	title := "Show details"
	if details {
		title = "Hide details"
	}
	set(15, title)
	resizeLauncherWindow()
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
		height := min(int(float64(launcherContentHeight(details))*scale)+frameHeight, int(info.work.bottom-info.work.top))
		x := max(int(info.work.left), min(int(bounds.left), int(info.work.right)-width))
		y := max(int(info.work.top), min(int(bounds.top), int(info.work.bottom)-height))
		call(user, "SetWindowPos", win, 0, x, y, width, height, 0x14)
	}
	updateLauncherScrollRange()
}

func updateLauncherScrollRange() {
	var client rect
	call(user, "GetClientRect", win, unsafe.Pointer(&client))
	content := int(float64(launcherContentHeight(details)) * scale)
	scrollMaximum = max(0, content-int(client.bottom))
	call(user, "SetScrollRange", win, 1, 0, scrollMaximum, 1)
	scrollTo(scrollPosition)
}

func scrollTo(position int) {
	if position < 0 {
		position = 0
	}
	if position > scrollMaximum {
		position = scrollMaximum
	}
	delta := scrollPosition - position
	scrollPosition = position
	if delta != 0 {
		for _, control := range controls {
			var bounds rect
			if call(user, "GetWindowRect", control, unsafe.Pointer(&bounds)) != 0 {
				call(user, "MapWindowPoints", 0, win, unsafe.Pointer(&bounds), 2)
				call(user, "SetWindowPos", control, 0, int(bounds.left), int(bounds.top)+delta, 0, 0, 0x15)
			}
		}
	}
	call(user, "SetScrollPos", win, 1, position, 1)
}

func scrollFocusedControlIntoView() {
	focus := call(user, "GetFocus")
	if focus == 0 || call(user, "IsChild", win, focus) == 0 {
		return
	}
	var bounds, client rect
	call(user, "GetWindowRect", focus, unsafe.Pointer(&bounds))
	call(user, "MapWindowPoints", 0, win, unsafe.Pointer(&bounds), 2)
	call(user, "GetClientRect", win, unsafe.Pointer(&client))
	if focus == controls[filenameFormatEdit] {
		var sample rect
		if call(user, "GetWindowRect", controls[filenameFormatExampleLabel], unsafe.Pointer(&sample)) != 0 {
			call(user, "MapWindowPoints", 0, win, unsafe.Pointer(&sample), 2)
			if sample.bottom-bounds.top <= client.bottom-client.top {
				bounds.bottom = sample.bottom
			}
		}
	}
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
func set(id int, s string) { call(user, "SetWindowTextW", controls[id], ptr(s)) }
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

var loadedFilenameFormat string

func updateFilenameFormatExample() {
	set(filenameFormatExampleLabel, filenameFormatExample(get(filenameFormatEdit)))
}

func loadFilenameFormat() string {
	loadedFilenameFormat = preferences.FilenameFormat()
	set(filenameFormatEdit, loadedFilenameFormat)
	updateFilenameFormatExample()
	return loadedFilenameFormat
}

func refresh() {
	set(20, status)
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
	refreshUpdates()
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
}
func start(openReview bool) {
	if busy || session != nil || updates != nil && updates.installing {
		return
	}
	if format := get(filenameFormatEdit); format != loadedFilenameFormat {
		if err := preferences.SetFilenameFormat(format); err != nil {
			set(21, "Could not save the filename format: "+err.Error())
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
			if pack != "" && !started.NoteSuggestionsAvailable() {
				set(21, started.URL()+"\r\nShow-notes suggestions unavailable. See details.")
			} else {
				set(21, started.URL())
			}
			refresh()
			if quitting || ctx.Err() != nil {
				stop(quitting)
			} else if openReview {
				openBrowserAfterStart()
			}
			go func() {
				<-started.Done()
				post(func() {
					if session != started {
						return
					}
					session = nil
					busy = false
					status = "Stopped"
					if e := started.Err(); e != nil {
						status = "Error"
						set(21, e.Error())
					}
					refresh()
					if quitting {
						call(user, "DestroyWindow", win)
					}
				})
			}()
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
	refresh()
	s := session
	go s.Stop()
}
func show() { call(user, "ShowWindow", win, 9); call(user, "SetForegroundWindow", win) }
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
		if id == 1 && uint32(w>>16) == 0x200 && !config.PollOverride {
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
			label := "Start preview"
			if id == 5 {
				label = "Start copying eligible recordings"
			}
			if id == 6 {
				label = "Start updating originals"
			}
			set(10, label)
			refresh()
		case 7:
			config.PollOverride = true
		case 10:
			start(true)
		case 11:
			stop(false)
		case 12:
			openBrowser()
		case 14:
			stop(true)
		case 15:
			toggleDetails()
		case 16:
			showHelp()
		case 9, 17:
			config.USDates = checked(9)
			config.NoteSuggestions = checked(17)
			if e := Save(directory, config); e != nil {
				set(21, "Could not save review preferences: "+e.Error())
			}
		case 18:
			renameFLACFiles := checked(18)
			if err := preferences.SetRenameFiles(renameFLACFiles); err != nil {
				check(18, !renameFLACFiles)
				box("Could not save the FLAC renaming preference: " + err.Error())
			}
		case 19:
			updateChecksums := checked(19)
			if err := preferences.SetAutomaticChecksums(updateChecksums); err != nil {
				check(19, !updateChecksums)
				box("Could not save the automatic checksum preference: " + err.Error())
			}
		case autoFFPCheckbox:
			enabled := checked(autoFFPCheckbox)
			if err := preferences.SetAutoFFP(enabled); err != nil {
				check(autoFFPCheckbox, !enabled)
				box("Could not save the automatic .ffp preference: " + err.Error())
			}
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
			set(21, "Filename format saved.")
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

func launcherContentHeight(showDetails bool) int {
	if showDetails {
		return 820
	}
	return 703
}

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

func createLauncherControls(window, instance, font uintptr, dpiScale float64) {
	px := func(n int) uintptr { return uintptr(float64(n) * dpiScale) }
	add := func(id int, kind, text string, style uintptr, x, y, width, height int) {
		h := call(user, "CreateWindowExW", 0, ptr(kind), ptr(text), 0x50000000|style, px(x), px(y), px(width), px(height), window, uintptr(id), instance, 0)
		controls[id] = h
		call(user, "SendMessageW", h, 0x30, font, 1)
	}
	add(40, "STATIC", "Version "+appVersion, 0, 20, 12, 165, 26)
	add(41, "BUTTON", "Check for updates", 0x10000, 190, 7, 165, 30)
	add(42, "BUTTON", "Check automatically at startup", 0x10003, 370, 9, 350, 27)
	add(43, "STATIC", "Updates are installed only when you choose Install update.", 0, 20, 43, 430, 34)
	add(44, "BUTTON", "Release notes", 0x10000, 460, 42, 125, 30)
	add(45, "BUTTON", "Install update", 0x10000, 595, 42, 125, 30)
	add(30, "STATIC", "Music folder", 0, 20, 77, 700, 22)
	add(1, "EDIT", config.Source, 0x810080, 20, 99, 590, 28)
	add(3, "BUTTON", "Browse…", 0x10000, 620, 99, 100, 28)
	add(31, "STATIC", "Processing mode — choose carefully before starting", 0, 20, 133, 700, 22)
	add(4, "BUTTON", "Preview — review without changing music", 0x10009, 20, 155, 700, 24)
	add(5, "BUTTON", "Copy to another folder — sources stay unchanged", 0x10009, 20, 179, 700, 24)
	add(6, "BUTTON", "Update originals — change files in the music folder", 0x10009, 20, 203, 700, 24)
	add(32, "STATIC", "Copy destination", 0, 20, 234, 700, 22)
	add(2, "EDIT", config.Destination, 0x810080, 20, 256, 590, 28)
	add(8, "BUTTON", "Browse…", 0x10000, 620, 256, 100, 28)
	add(7, "BUTTON", "Use polling (network shares and mapped drives)", 0x10003, 20, 291, 375, 26)
	add(9, "BUTTON", "Use US format for ambiguous dates", 0x10003, 402, 291, 318, 26)
	add(17, "BUTTON", "Offer suggestions from show notes", 0x10003, 20, 317, 375, 26)
	add(18, "BUTTON", "Rename FLAC files", 0x10003, 402, 317, 318, 26)
	add(19, "BUTTON", "Automatically update verified checksums", 0x10003, 20, 343, 375, 26)
	add(autoFFPCheckbox, "BUTTON", "Automatically create or rebuild .ffp files", 0x10003, 402, 343, 318, 26)
	add(34, "STATIC", "Filename format", 0, 20, 378, 145, 27)
	add(filenameFormatEdit, "EDIT", "", 0x810080, 165, 375, 285, 28)
	add(filenameFormatSave, "BUTTON", "Save format", 0x10000, 460, 375, 115, 28)
	add(filenameFormatReset, "BUTTON", "Restore default", 0x10000, 585, 375, 135, 28)
	// A read-only multiline edit wraps long filenames and lets users select and
	// scroll the full sample with the keyboard or mouse.
	add(filenameFormatExampleLabel, "EDIT", "", 0xa10804, 20, 408, 700, 49)
	add(35, "STATIC", filenameNumberingHelp+"\r\n%D disc/track   %s set/track   %t title   %a album   %d date   %e extension   %% percent", 0x80, 20, 462, 700, 45)
	add(33, "STATIC", "Copy and Update process eligible recordings after they settle. Conflicting evidence requires review.", 0, 20, 510, 700, 42)
	label := "Start preview"
	if config.Mode == app.Copy {
		label = "Start copying eligible recordings"
	}
	if config.Mode == app.Write {
		label = "Start updating originals"
	}
	add(10, "BUTTON", label, 0x10001, 20, 558, 350, 32)
	add(11, "BUTTON", "Stop", 0x10000, 380, 558, 90, 32)
	add(12, "BUTTON", "Open browser", 0x10000, 480, 558, 140, 32)
	add(14, "BUTTON", "Quit", 0x10000, 630, 558, 90, 32)
	add(20, "STATIC", "Stopped", 0, 20, 600, 700, 24)
	add(21, "EDIT", "Choose folders and click Start.", 0x808080, 20, 626, 700, 27)
	add(15, "BUTTON", "Show details", 0x10000, 20, 663, 140, 28)
	add(16, "BUTTON", "Help", 0x10000, 170, 663, 100, 28)
	add(36, "STATIC", "When window closes", 0, 285, 666, 160, 25)
	add(closeActionCombo, "COMBOBOX", "", 0x10003, 452, 663, 268, 105)
	for _, choice := range []string{"Keep running in the system tray", "Quit Track Tagger"} {
		call(user, "SendMessageW", controls[closeActionCombo], 0x143, 0, choice) // CB_ADDSTRING
	}
	selectCloseAction()
	add(22, "EDIT", "", 0xa10844, 20, 703, 700, 65)
	add(13, "BUTTON", "Copy details", 0x10000, 580, 778, 140, 28)
	call(user, "ShowWindow", controls[22], 0)
	call(user, "ShowWindow", controls[13], 0)
}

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
	check(42, config.AutoCheckUpdates)
	renameFLACFiles, renameErr := preferences.RenameFiles()
	check(18, renameErr == nil && renameFLACFiles)
	loadFilenameFormat()
	updateChecksums, checksumErr := preferences.AutomaticChecksums()
	check(19, checksumErr == nil && updateChecksums)
	autoFFP, autoFFPErr := preferences.AutoFFP()
	check(autoFFPCheckbox, autoFFPErr == nil && autoFFP)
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
