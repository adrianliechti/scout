package main

/*
#cgo LDFLAGS: -framework AppKit -framework WebKit
#include <stdlib.h>
void ScoutWindowFullscreen(const char *windowID, int enter);
*/
import "C"
import "unsafe"

func enterWindowFullscreen(window string) func() {
	set := func(enter C.int) {
		name := C.CString(window)
		defer C.free(unsafe.Pointer(name))
		C.ScoutWindowFullscreen(name, enter)
	}
	set(1)
	return func() { set(0) }
}
