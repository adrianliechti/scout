package main

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

// Enter on the foreground Scout window, and restore that same window
// even if focus moves to another application while the player is open.
func enterWindowFullscreen(_ string) func() {
	w := windows.GetForegroundWindow()
	ours := func() bool {
		var pid uint32
		_, err := windows.GetWindowThreadProcessId(w, &pid)
		return err == nil && pid == windows.GetCurrentProcessId()
	}
	noChange := func() {}
	if w == 0 || !ours() {
		return noChange
	}
	user := windows.NewLazySystemDLL("user32.dll")
	var placement struct {
		size, flags, show uint32
		min, max          [2]int32
		normal            windows.Rect
	}
	var screen struct {
		size         uint32
		bounds, work windows.Rect
		flags        uint32
	}
	placement.size = uint32(unsafe.Sizeof(placement))
	screen.size = uint32(unsafe.Sizeof(screen))
	h := uintptr(w)
	if ok, _, _ := user.NewProc("GetWindowPlacement").Call(h, uintptr(unsafe.Pointer(&placement))); ok == 0 {
		return noChange
	}
	monitor, _, _ := user.NewProc("MonitorFromWindow").Call(h, 2) // MONITOR_DEFAULTTONEAREST
	if ok, _, _ := user.NewProc("GetMonitorInfoW").Call(monitor, uintptr(unsafe.Pointer(&screen))); ok == 0 {
		return noChange
	}

	const (
		styleIndex   = ^uintptr(15) // GWL_STYLE
		overlapped   = 0x00cf0000   // WS_OVERLAPPEDWINDOW
		frameChanged = 0x0020
		keepOrder    = 0x0014 // SWP_NOZORDER | SWP_NOACTIVATE
	)
	style, _, _ := user.NewProc("GetWindowLongW").Call(h, styleIndex)
	if style&overlapped == 0 {
		return noChange
	}
	setStyle := user.NewProc("SetWindowLongW")
	setPos := user.NewProc("SetWindowPos")
	restore := func() {
		if !ours() {
			return
		}
		setStyle.Call(h, styleIndex, style)
		user.NewProc("SetWindowPlacement").Call(h, uintptr(unsafe.Pointer(&placement)))
		setPos.Call(h, 0, 0, 0, 0, 0, frameChanged|keepOrder|3) // keep position and size
	}
	if placement.show == 3 {
		user.NewProc("ShowWindow").Call(h, 9)
	} // restore from maximized
	r := screen.bounds
	setStyle.Call(h, styleIndex, style&^(overlapped|0x01000000)) // also remove WS_MAXIMIZE
	if ok, _, _ := setPos.Call(h, 0, uintptr(r.Left), uintptr(r.Top), uintptr(r.Right-r.Left), uintptr(r.Bottom-r.Top), frameChanged|keepOrder); ok == 0 {
		restore()
		return noChange
	}
	return restore
}
