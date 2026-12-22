package main

import (
	"os"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

func prepareSettingsMenu() {} // Windows uses Ctrl+comma.

func downloadsDirectory() (string, error) {
	return windows.KnownFolderPath(windows.FOLDERID_Downloads, 0)
}

var (
	settingsDLL = windows.NewLazySystemDLL("user32.dll")
	panel       struct {
		sync.Mutex
		before         map[uintptr]bool
		hwnd           uintptr
		expandedHeight uintptr
	}
)

// The web view has no handle in shell.WindowOptions. Identify the new
// top-level web view by its process and class when it opens.
var eachWebView = windows.NewCallback(func(hwnd uintptr, data uintptr) uintptr {
	var pid uint32
	windows.GetWindowThreadProcessId(windows.HWND(hwnd), &pid)
	if pid == uint32(os.Getpid()) {
		var class [64]uint16
		settingsDLL.NewProc("GetClassNameW").Call(hwnd, uintptr(unsafe.Pointer(&class[0])), uintptr(len(class)))
		if windows.UTF16ToString(class[:]) == "webview" {
			if data == 0 {
				panel.before[hwnd] = true
			} else if !panel.before[hwnd] {
				panel.hwnd = hwnd
				return 0
			}
		}
	}
	return 1
})

func settingsWindow(action string) {
	panel.Lock()
	defer panel.Unlock()
	switch action {
	case "opening":
		panel.before = map[uintptr]bool{}
		panel.hwnd = 0
		panel.expandedHeight = 0
		settingsDLL.NewProc("EnumWindows").Call(eachWebView, 0)
		return
	case "ready":
		if panel.before == nil {
			return
		}
		settingsDLL.NewProc("EnumWindows").Call(eachWebView, 1)
		panel.before = nil
	case "closed":
		panel.hwnd = 0
		return
	}
	h := panel.hwnd
	if h == 0 {
		return
	}
	switch action {
	case "ready", "compact", "expand":
		dpi, _, _ := settingsDLL.NewProc("GetDpiForWindow").Call(h)
		if dpi == 0 {
			dpi = 96
		}
		width, height := 660*dpi/96, 486*dpi/96
		if action != "ready" {
			var rect windows.Rect
			if ok, _, _ := settingsDLL.NewProc("GetWindowRect").Call(h, uintptr(unsafe.Pointer(&rect))); ok == 0 {
				return
			}
			width = uintptr(rect.Right - rect.Left)
			if action == "compact" {
				panel.expandedHeight = uintptr(rect.Bottom - rect.Top)
				height = 236 * dpi / 96
			} else if panel.expandedHeight != 0 {
				height = panel.expandedHeight
			}
		}
		settingsDLL.NewProc("SetWindowPos").Call(h, 0, 0, 0, width, height, 0x0006) // SWP_NOMOVE | SWP_NOZORDER
	case "focus":
		if iconic, _, _ := settingsDLL.NewProc("IsIconic").Call(h); iconic != 0 {
			settingsDLL.NewProc("ShowWindowAsync").Call(h, 9) // SW_RESTORE
		}
		settingsDLL.NewProc("SetForegroundWindow").Call(h)
	case "close":
		settingsDLL.NewProc("PostMessageW").Call(h, 0x0010, 0, 0) // WM_CLOSE
	}
}
