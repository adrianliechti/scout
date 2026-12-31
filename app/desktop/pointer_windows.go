package main

import "golang.org/x/sys/windows"

var getAsyncKeyState = windows.NewLazySystemDLL("user32.dll").NewProc("GetAsyncKeyState")

// buttonDown reports whether a mouse button is down: the left one, or the
// right one for users who swapped them.
func buttonDown() bool {
	for _, button := range [...]uintptr{1, 2} { // VK_LBUTTON, VK_RBUTTON
		if state, _, _ := getAsyncKeyState.Call(button); state&0x8000 != 0 {
			return true
		}
	}
	return false
}
