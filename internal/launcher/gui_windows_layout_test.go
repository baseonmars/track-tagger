//go:build windows

package launcher

import (
	"fmt"
	"runtime"
	"testing"
	"unsafe"

	"track-tagger/internal/filenameformat"
)

func TestNativeLauncherFilenameControlsFit(t *testing.T) {
	for _, dpi := range []int{96, 120} {
		t.Run(fmt.Sprintf("%d_DPI", dpi), func(t *testing.T) {
			createNativeLayoutFixture(t, dpi, 820)
			set(filenameFormatExampleLabel, filenameFormatExample(filenameformat.Default))

			ids := []int{7, 9, 17, 18, 19, autoFFPCheckbox, 33, 34, 35, filenameFormatEdit, filenameFormatSave, filenameFormatReset, filenameFormatExampleLabel}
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
			requireNativeControlTextFits(t, 33, 0, true)
			for _, id := range []int{34, 35, filenameFormatExampleLabel} {
				requireNativeControlTextFits(t, id, 0, false)
			}
			for _, format := range []string{"%d - %n %t.%e", "%s %t.%e"} {
				set(filenameFormatExampleLabel, filenameFormatExample(format))
				requireNativeControlTextFits(t, filenameFormatExampleLabel, 0, false)
			}
		})
	}
}

func TestNativeLauncherScrollReachesControlsAt125Percent(t *testing.T) {
	createNativeLayoutFixture(t, 120, 420)
	updateLauncherScrollRange()
	if scrollMaximum <= 0 {
		t.Fatal("short launcher viewport did not make its contents scrollable")
	}
	var client rect
	var origin point
	if call(user, "GetClientRect", win, unsafe.Pointer(&client)) == 0 ||
		call(user, "ClientToScreen", win, unsafe.Pointer(&origin)) == 0 {
		t.Fatal("failed to locate the launcher viewport")
	}
	before := nativeControlRect(t, controls[16])
	if before.top < origin.y+client.bottom {
		t.Fatal("test viewport needs to start with Help below the visible area")
	}

	scrollTo(scrollMaximum)
	for _, id := range []int{10, 11, 12, 14, 15, 16} {
		bounds := nativeControlRect(t, controls[id])
		if bounds.top < origin.y || bounds.bottom > origin.y+client.bottom {
			t.Errorf("control %d (%q) is outside the viewport after scrolling to the bottom", id, get(id))
		}
	}
	scrollTo(0)
	if after := nativeControlRect(t, controls[16]); before != after {
		t.Fatalf("scrolling back did not restore the original Help position: before=%+v after=%+v", before, after)
	}
}

func createNativeLayoutFixture(t *testing.T, dpi, height int) {
	t.Helper()
	runtime.LockOSThread()
	t.Cleanup(runtime.UnlockOSThread)
	oldWindow, oldControls, oldScale := win, controls, scale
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
		scrollPosition, scrollMaximum = oldPosition, oldMaximum
		details, config = oldDetails, oldConfig
	})
	scale = float64(dpi) / 96
	controls = map[int]uintptr{}
	scrollPosition, scrollMaximum = 0, 0
	details, config = false, defaultSettings()
	instance := call(kernel, "GetModuleHandleW", 0)
	win = call(user, "CreateWindowExW", 0, ptr("STATIC"), ptr("Launcher layout test"), 0x00200000,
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
