package main

/*
#cgo LDFLAGS: -framework CoreGraphics
#include <CoreGraphics/CoreGraphics.h>

static bool button_down(void) {
	return CGEventSourceButtonState(kCGEventSourceStateCombinedSessionState, kCGMouseButtonLeft);
}
*/
import "C"

// buttonDown reports whether the mouse button is down.
func buttonDown() bool { return bool(C.button_down()) }
