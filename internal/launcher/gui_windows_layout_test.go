//go:build windows

package launcher

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"unsafe"

	"track-tagger/internal/app"
	"track-tagger/internal/filenameformat"
	"track-tagger/internal/preferences"
	"track-tagger/internal/service"
	"track-tagger/internal/updater"
)

func TestNativeLauncherUpdateInstallationStatus(t *testing.T) {
	for _, dpi := range []int{96, 120} {
		t.Run(fmt.Sprintf("%d_DPI", dpi), func(t *testing.T) {
			createNativeLayoutFixture(t, dpi, 740)
			oldUpdates := updates
			t.Cleanup(func() { updates = oldUpdates })
			installed := false
			installationErr := fmt.Errorf("%w: Track Tagger registration key is missing for the current Windows user", updater.ErrUnrecognizedInstallation)
			updates = &updateController{
				backend: fakeUpdateBackend{installed: func() (bool, error) { return installed, installationErr }},
				message: "You have the latest stable version.",
			}
			selectNativeSettings()
			readStatus := func(want string) string {
				t.Helper()
				label := get(updateInstallationLabel)
				if !strings.HasPrefix(label, want) {
					t.Fatalf("installation status %q, want prefix %q", label, want)
				}
				requireNativeControlTextFits(t, updateInstallationLabel, 0, true)
				if bottom := nativeControlRect(t, controls[updateInstallationLabel]).bottom; bottom > nativeControlRect(t, controls[42]).top {
					t.Fatal("installation status overlaps the startup check")
				}
				return label
			}
			refreshInstallation := func() {
				updates.verifyInstallation()
				refreshUpdates()
			}
			installEnabled := func() bool { return call(user, "IsWindowEnabled", controls[45]) != 0 }
			refreshInstallation()
			status := readStatus("Portable or unregistered copy.")
			if !strings.Contains(status, "Start menu") || !strings.Contains(status, "Release notes") || get(43) != updates.message {
				t.Fatalf("latest version and portable paths should be visible, got %q and %q", get(43), status)
			}
			if !strings.Contains(diagnosticDetails(), installationErr.Error()) {
				t.Fatal("copyable diagnostics omitted the missing registration reason")
			}
			updates.release = &updateRelease{Version: "1.1.0"}
			updates.message = "Version 1.1.0 is available."
			refreshUpdates()
			if installEnabled() || call(user, "IsWindowEnabled", controls[44]) == 0 {
				t.Fatal("portable copy should offer Release notes for the update")
			}
			installed = true
			installationErr = nil
			refreshInstallation()
			readStatus("Installed copy.")
			if !installEnabled() {
				t.Fatal("verified copy should offer in-app installation")
			}
			// Simulate registration changing after the button was enabled.
			installed = false
			confirmInstallUpdate()
			readStatus("Portable or unregistered copy.")
			if installEnabled() || get(43) != updates.message {
				t.Fatal("install should be blocked inline if registration changes")
			}
			installationErr = errors.New("test registry error")
			refreshInstallation()
			readStatus("Installation verification failed.")
			if !strings.Contains(diagnosticDetails(), installationErr.Error()) {
				t.Fatal("copyable diagnostics omitted the installation verification error")
			}
		})
	}
}

func TestNativeLauncherPreviewWorkflowFits(t *testing.T) {
	for _, dpi := range []int{96, 120} {
		t.Run(fmt.Sprintf("%d_DPI", dpi), func(t *testing.T) {
			createNativeLayoutFixture(t, dpi, 500)
			oldSession := session
			t.Cleanup(func() { session = oldSession })
			visible := func(id int) bool {
				return call(user, "GetWindowLongW", controls[id], -16)&0x10000000 != 0
			}
			verify := func(precedingControl int) {
				t.Helper()
				if !visible(previewWorkflowLabel) {
					t.Fatal("preview workflow should be visible")
				}
				label := get(previewWorkflowLabel)
				for _, step := range []string{"Save review keeps Preview running", "click Stop", "Copy to another folder or Update originals"} {
					if !strings.Contains(label, step) {
						t.Errorf("preview workflow is missing %q", step)
					}
				}
				requireNativeControlTextFits(t, previewWorkflowLabel, 0, true)
				workflow := nativeControlRect(t, controls[previewWorkflowLabel])
				if workflow.top < nativeControlRect(t, controls[precedingControl]).bottom ||
					workflow.bottom > nativeControlRect(t, controls[21]).top ||
					workflow.bottom > nativeControlRect(t, launcherPane).bottom {
					t.Fatal("preview workflow overlaps adjacent content or extends below the viewport")
				}
			}
			set(21, "Review page")
			refreshLauncherLayout()
			verify(33)

			session = &service.Session{} // Exercise the native running layout without starting a service.
			refreshLauncherLayout()
			verify(55)
			if !visible(11) || !visible(12) {
				t.Fatal("running Preview should show Stop and Open browser")
			}

			session = nil
			check(5, true)
			refreshLauncherLayout()
			if visible(previewWorkflowLabel) {
				t.Fatal("Copy should show its own mode guidance")
			}
		})
	}
}

func TestNativeLauncherDiscLabelControlsFit(t *testing.T) {
	for _, dpi := range []int{96, 120} {
		t.Run(fmt.Sprintf("%d_DPI", dpi), func(t *testing.T) {
			createNativeLayoutFixture(t, dpi, 500)
			useDisposableDiscLabelState(t)
			selectNativeSettings()
			refresh()
			for _, rename := range []bool{true, false} {
				check(18, rename)
				refreshLauncherLayout()
				scrollTo(0)
				heading := nativeControlRect(t, controls[discLabelsHeading])
				pane := nativeControlRect(t, launcherPane)
				scrollTo(int(heading.top - pane.top))
				heading = nativeControlRect(t, controls[discLabelsHeading])
				help := nativeControlRect(t, controls[discLabelsHelp])
				updatesHeading := nativeControlRect(t, controls[59])
				if heading.top < pane.top || help.bottom > pane.bottom || help.bottom > updatesHeading.top {
					t.Fatal("disc labels did not scroll into view above Updates")
				}
				for _, option := range discLabelOptions {
					requireNativeControlTextFits(t, option.id, int32(24*dpi/96), false)
					bounds := nativeControlRect(t, controls[option.id])
					if bounds.top < heading.bottom || bounds.bottom > help.top || bounds.right > pane.right {
						t.Errorf("disc label option %q overlaps another section or extends beyond the pane", option.label)
					}
				}
				requireNativeControlTextFits(t, discLabelsHelp, 0, true)
			}
		})
	}
}

func TestNativeLauncherDiscLabelPreference(t *testing.T) {
	createNativeLayoutFixture(t, 96, 780)
	useDisposableDiscLabelState(t)
	selectNativeSettings()
	refresh()
	assertSelected := func(mode string) {
		t.Helper()
		for _, option := range discLabelOptions {
			if checked(option.id) != (option.mode == mode) {
				t.Fatalf("expected %s to be the only selected disc label style", mode)
			}
		}
	}
	assertSelected("disc")
	if entries, err := os.ReadDir(directory); err != nil || len(entries) != 0 {
		t.Fatalf("loading the preference in a new state directory should leave it empty, got %v (%v)", entries, err)
	}
	for _, option := range discLabelOptions {
		call(user, "SendMessageW", controls[option.id], 0xf5, 0, 0) // BM_CLICK
		mode, err := app.LoadDiscLabelMode(directory)
		if err != nil {
			t.Fatal(err)
		}
		if mode != option.mode {
			t.Fatalf("saved disc label style = %q, want %q", mode, option.mode)
		}
		assertSelected(option.mode)
	}
	if !checked(4) {
		t.Fatal("selecting disc labels changed the processing mode")
	}
	oldSession := session
	t.Cleanup(func() { session = oldSession })
	session = &service.Session{}
	refresh()
	for _, option := range discLabelOptions {
		if call(user, "IsWindowEnabled", controls[option.id]) != 0 {
			t.Fatalf("%q can be edited while a session is running", option.label)
		}
	}
	if err := app.SaveDiscLabelMode(directory, "set"); err != nil {
		t.Fatal(err)
	}
	session = nil
	loadDiscLabelMode()
	refresh()
	assertSelected("set")
}

func useDisposableDiscLabelState(t *testing.T) {
	t.Helper()
	oldDirectory, oldMode := directory, selectedDiscLabelMode
	t.Cleanup(func() { directory, selectedDiscLabelMode = oldDirectory, oldMode })
	directory = t.TempDir()
	loadDiscLabelMode()
}

func TestNativeLauncherFilenameControlsFit(t *testing.T) {
	for _, dpi := range []int{96, 120} {
		t.Run(fmt.Sprintf("%d_DPI", dpi), func(t *testing.T) {
			createNativeLayoutFixture(t, dpi, 820)
			check(18, true)
			selectNativeSettings()
			set(filenameFormatExampleLabel, filenameFormatExample(filenameformat.Default))
			set(filenameFormatStatusLabel, "Filename format saved.")

			ids := []int{7, 9, 17, 18, 19, autoFFPCheckbox, 34, 35, filenameFormatEdit, filenameFormatSave, filenameFormatReset, filenameFormatExampleLabel, filenameFormatStatusLabel}
			bounds := make(map[int]rect, len(ids))
			for _, id := range ids {
				control := controls[id]
				if control == 0 {
					t.Fatalf("launcher control %d is missing", id)
				}
				bounds[id] = nativeControlRect(t, control)
			}
			for index, id := range ids {
				for _, other := range ids[index+1:] {
					a, b := bounds[id], bounds[other]
					if a.left < b.right && b.left < a.right && a.top < b.bottom && b.top < a.bottom {
						t.Errorf("controls %d (%q) and %d (%q) overlap", id, get(id), other, get(other))
					}
				}
			}

			for _, id := range []int{7, 9, 17, 18, 19, autoFFPCheckbox} {
				// Leave room for the checkbox square and gap before its label.
				requireNativeControlTextFits(t, id, int32(24*dpi/96), false)
			}
			for _, id := range []int{filenameFormatSave, filenameFormatReset} {
				// Leave room for the native button border and text padding.
				requireNativeControlTextFits(t, id, int32(12*dpi/96), false)
			}
			requireNativeControlTextFits(t, 35, int32(12*dpi/96), false)
			for _, id := range []int{34, filenameFormatExampleLabel, filenameFormatStatusLabel} {
				requireNativeControlTextFits(t, id, 0, false)
			}
			for _, format := range []string{"%d - %n %t.%e", "%s %t.%e"} {
				set(filenameFormatExampleLabel, filenameFormatExample(format))
				requireNativeControlTextFits(t, filenameFormatExampleLabel, 0, false)
			}
		})
	}
}

func TestNativeLauncherFilenameDraft(t *testing.T) {
	createNativeLayoutFixture(t, 96, 820)
	t.Setenv("AppData", t.TempDir())
	oldFormat := loadedFilenameFormat
	t.Cleanup(func() { loadedFilenameFormat = oldFormat })
	const saved = "%s %t.%e"
	if err := preferences.SetFilenameFormat(saved); err != nil {
		t.Fatal(err)
	}
	loadFilenameFormat()
	requireSample := func(want string) {
		t.Helper()
		if got := get(filenameFormatExampleLabel); !strings.Contains(got, want) {
			t.Fatalf("filename preview = %q, want %q", got, want)
		}
	}
	requireSample("Sample filename: s1t01 Morning Dew.flac")
	edit := controls[filenameFormatEdit]
	// Replace the extension token, then type the correction as a native edit.
	call(user, "SendMessageW", edit, 0xb1, len(saved)-1, len(saved)) // EM_SETSEL
	call(user, "SendMessageW", edit, 0xc2, 1, ptr("q"))              // EM_REPLACESEL
	requireSample("unknown filename format token %q")
	call(user, "SendMessageW", edit, 0xb1, len(saved)-1, len(saved))
	call(user, "SendMessageW", edit, 0x102, int('e'), 1) // WM_CHAR
	requireSample("Sample filename: s1t01 Morning Dew.flac")

	drafts := []struct{ format, sample string }{
		{"%n %t.%e", "Sample filename: 01 Morning Dew.flac"},
		{"%D %t.%e", "Sample filename: d1t01 Morning Dew.flac"},
		{"%s %t.%e", "Sample filename: s1t01 Morning Dew.flac"},
		{"%d - %n %t.%e", "Sample filename: 1977-05-08 - t01 Morning Dew.flac"},
		{"%n %a %% %t.%e", "Sample filename: 01 Cornell % Morning Dew.flac"},
		{"%n %t", "filename format must end with .%e"},
	}
	for _, draft := range drafts {
		set(filenameFormatEdit, draft.format)
		requireSample(draft.sample)
	}
	if got := preferences.FilenameFormat(); got != saved {
		t.Fatalf("draft changed saved filename format to %q", got)
	}
	longDraft := "%n " + strings.Repeat("W", 250) + ".%e"
	set(filenameFormatEdit, longDraft)
	requireSample("Sample filename: 01 " + strings.Repeat("W", 247) + ".flac")
	if lines := call(user, "SendMessageW", controls[filenameFormatExampleLabel], 0xba, 0, 0); lines <= 1 { // EM_GETLINECOUNT
		t.Fatal("long sample filename did not wrap")
	}
	call(user, "SendMessageW", win, 0x111, filenameFormatReset, controls[filenameFormatReset]) // WM_COMMAND / BN_CLICKED
	requireSample("Sample filename: 01 Morning Dew.flac")
	if got := get(filenameFormatStatusLabel); got != "Filename format saved." {
		t.Fatalf("restore feedback = %q", got)
	}
	if got := get(filenameFormatEdit); got != filenameformat.Default {
		t.Fatalf("restored field = %q, want %q", got, filenameformat.Default)
	}
	if got := preferences.FilenameFormat(); got != filenameformat.Default {
		t.Fatalf("restored saved filename format = %q, want %q", got, filenameformat.Default)
	}
}

func selectNativeSettings() {
	call(user, "SendMessageW", controls[50], 0x130c, 1, 0) // TCM_SETCURSEL
	refreshLauncherLayout()
}

func TestNativeLauncherScrollKeepsFooterAt125Percent(t *testing.T) {
	createNativeLayoutFixture(t, 120, 420)
	set(1, t.TempDir())
	check(18, true)
	refreshLauncherLayout()
	visible := func(id int) bool {
		return call(user, "GetWindowLongW", controls[id], -16)&0x10000000 != 0
	}
	if !visible(10) || visible(2) {
		t.Fatal("Preview should show Start and hide the copy destination")
	}
	call(user, "SendMessageW", win, 0x111, 5, controls[5])
	if !visible(2) || call(user, "IsWindowEnabled", controls[10]) != 0 {
		t.Fatal("Copy should show the destination and require it before enabling Start")
	}
	set(2, t.TempDir())
	if call(user, "IsWindowEnabled", controls[10]) == 0 {
		t.Fatal("Copy should enable Start once both paths are entered")
	}
	selectNativeSettings()
	if visible(1) || visible(10) || !visible(closeActionCombo) || scrollMaximum <= 0 {
		t.Fatal("short Settings viewport should be scrollable and hide session inputs")
	}
	oldBusy := busy
	busy = true // Starting, with no service or file mutations.
	t.Cleanup(func() { busy = oldBusy })
	refresh()
	if !visible(11) || call(user, "IsWindowEnabled", controls[11]) == 0 {
		t.Fatal("Stop should stay visible and enabled in Settings while starting")
	}
	stopBefore := nativeControlRect(t, controls[11])
	statusBefore := nativeControlRect(t, controls[20])
	pane := nativeControlRect(t, launcherPane)
	closeBefore := nativeControlRect(t, controls[closeActionCombo])
	if closeBefore.top < pane.bottom {
		t.Fatal("test viewport needs to start with the close setting below the visible area")
	}
	scrollTo(scrollMaximum)
	closeAfter := nativeControlRect(t, controls[closeActionCombo])
	if closeAfter.top < pane.top || closeAfter.bottom > pane.bottom {
		t.Fatal("settings were not reachable by scrolling")
	}
	if status := nativeControlRect(t, controls[20]); status != statusBefore || status.top < pane.bottom {
		t.Fatal("status moved while scrolling Settings or overlapped the viewport")
	}
	if stop := nativeControlRect(t, controls[11]); stop != stopBefore || stop.top < pane.bottom {
		t.Fatal("Stop moved while scrolling Settings or overlapped the viewport")
	}
	scrollTo(0)
	if got := nativeControlRect(t, controls[closeActionCombo]); got != closeBefore {
		t.Fatalf("scrolling did not restore Settings position: got %+v, want %+v", got, closeBefore)
	}
}

func createNativeLayoutFixture(t *testing.T, dpi, height int) {
	t.Helper()
	runtime.LockOSThread()
	t.Cleanup(runtime.UnlockOSThread)
	oldWindow, oldControls, oldScale := win, controls, scale
	oldPane := launcherPane
	oldPosition, oldMaximum := scrollPosition, scrollMaximum
	oldDetails, oldConfig := details, config
	// Keep the forced test scale independent of the runner's desktop scale.
	oldDPIContext := call(user, "SetThreadDpiAwarenessContext", -4) // PER_MONITOR_AWARE_V2
	if oldDPIContext == 0 {
		t.Fatal("failed to make the layout test thread DPI-aware")
	}
	t.Cleanup(func() { call(user, "SetThreadDpiAwarenessContext", oldDPIContext) })
	t.Cleanup(func() {
		win, controls, scale = oldWindow, oldControls, oldScale
		launcherPane = oldPane
		scrollPosition, scrollMaximum = oldPosition, oldMaximum
		details, config = oldDetails, oldConfig
	})
	scale = float64(dpi) / 96
	controls = map[int]uintptr{}
	scrollPosition, scrollMaximum = 0, 0
	launcherPane = 0
	details, config = false, defaultSettings()
	instance := call(kernel, "GetModuleHandleW", 0)
	className := wide("TrackTaggerLauncherLayoutTest")
	class := wc{
		proc: syscall.NewCallback(func(window uintptr, message uint32, w, l uintptr) uintptr {
			if message == 0x111 && l != 0 {
				return proc(window, message, w, l)
			}
			return call(user, "DefWindowProcW", window, uintptr(message), w, l)
		}),
		instance:   instance,
		background: 16,
		class:      className,
	}
	class.size = uint32(unsafe.Sizeof(class))
	if call(user, "RegisterClassExW", unsafe.Pointer(&class)) == 0 {
		t.Fatal("register native launcher layout test window")
	}
	t.Cleanup(func() { call(user, "UnregisterClassW", unsafe.Pointer(className), instance) })
	win = call(user, "CreateWindowExW", 0, unsafe.Pointer(className), ptr("Track Tagger"), 0x00ea0000,
		0, 0, 760*dpi/96, height*dpi/96, 0, 0, instance, 0)
	if win == 0 {
		t.Fatal("create native launcher layout test window")
	}
	var font uintptr
	t.Cleanup(func() {
		call(user, "DestroyWindow", win)
		if font != 0 {
			call(gdi, "DeleteObject", font)
		}
	})
	font = call(gdi, "CreateFontW", uintptr(int32(-16*dpi/96)), 0, 0, 0, 400, 0, 0, 0, 1, 0, 0, 0, 0, ptr("Segoe UI"))
	if font == 0 {
		t.Fatal("create launcher font")
	}
	createLauncherControls(win, instance, font, scale)
}

func nativeControlRect(t *testing.T, control uintptr) rect {
	t.Helper()
	var bounds rect
	if call(user, "GetWindowRect", control, unsafe.Pointer(&bounds)) == 0 {
		t.Fatal("GetWindowRect failed")
	}
	return bounds
}

func requireNativeControlTextFits(t *testing.T, id int, horizontalInset int32, wrap bool) {
	t.Helper()
	control := controls[id]
	label := get(id)
	if label == "" {
		t.Fatalf("control %d has no text", id)
	}
	var client rect
	if call(user, "GetClientRect", control, unsafe.Pointer(&client)) == 0 {
		t.Fatalf("GetClientRect failed for control %d", id)
	}
	dc := call(user, "GetDC", control)
	if dc == 0 {
		t.Fatalf("GetDC failed for control %d", id)
	}
	defer call(user, "ReleaseDC", control, dc)
	font := call(user, "SendMessageW", control, 0x31, 0, 0) // WM_GETFONT
	if font == 0 {
		t.Fatalf("control %d has no launcher font", id)
	}
	oldFont := call(gdi, "SelectObject", dc, font)
	defer call(gdi, "SelectObject", dc, oldFont)

	const calculateRectNoPrefix = 0x400 | 0x800 // DT_CALCRECT | DT_NOPREFIX
	flags := calculateRectNoPrefix | 0x20       // DT_SINGLELINE
	if wrap {
		flags = calculateRectNoPrefix | 0x10 // DT_WORDBREAK
	}
	width := client.right - horizontalInset
	textBounds := rect{right: width}
	if call(user, "DrawTextW", dc, ptr(label), -1, unsafe.Pointer(&textBounds), flags) == 0 {
		t.Fatalf("DrawTextW failed for control %d (%q)", id, label)
	}
	if textBounds.right > width || textBounds.bottom > client.bottom {
		t.Errorf("%q needs %dx%d pixels, control %d allows %dx%d", label, textBounds.right, textBounds.bottom, id, width, client.bottom)
	}
}
