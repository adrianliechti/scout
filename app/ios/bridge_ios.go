package main

/*
#include <stdlib.h>
#include <stdint.h>
void render(uintptr_t id, const unsigned char *pixels, int width, int height);
void location(uintptr_t id, const char *url, const char *title, int back, int forward, int loading);
void keyboard(uintptr_t id, const char *kind);
*/
import "C"

import (
	"image"
	"runtime/cgo"
	"runtime/debug"
	"unsafe"

	"github.com/adrianliechti/scout/internal/engine"
)

func main() {}

func init() {
	// Leave room for UIKit, image buffers and the rest of the system.
	// Go's soft limit may be exceeded by pages with a larger live heap.
	debug.SetMemoryLimit(min(debug.SetMemoryLimit(-1), 512<<20))
	engine.ManageMemory()
}

//export ScoutTrim
func ScoutTrim() {
	go debug.FreeOSMemory()
}

type window C.uintptr_t

func (w window) draw(frame *image.RGBA) {
	C.render(C.uintptr_t(w), (*C.uchar)(&frame.Pix[0]), C.int(frame.Rect.Dx()), C.int(frame.Rect.Dy()))
}

func flag(b bool) C.int {
	if b {
		return 1
	}
	return 0
}

func (w window) locate(l engine.Location) {
	url, title := C.CString(l.URL), C.CString(l.Title)
	defer C.free(unsafe.Pointer(url))
	defer C.free(unsafe.Pointer(title))
	C.location(C.uintptr_t(w), url, title, flag(l.CanGoBack), flag(l.CanGoForward), flag(l.Loading))
}

func (w window) keyboard(kind string) {
	text := C.CString(kind)
	defer C.free(unsafe.Pointer(text))
	C.keyboard(C.uintptr_t(w), text)
}

//export ScoutOpen
func ScoutOpen(width, height, scale C.double, dark, tablet C.int) C.uintptr_t {
	v := new(view)
	h := cgo.NewHandle(v)
	v.open(window(h), float64(width), float64(height), float64(scale), dark != 0, tablet != 0)
	return C.uintptr_t(h)
}

//export ScoutClose
func ScoutClose(handle C.uintptr_t) {
	h := cgo.Handle(handle)
	v := h.Value().(*view)
	h.Delete()
	go v.close()
}

//export ScoutResize
func ScoutResize(handle C.uintptr_t, width, height, scale C.double, dark C.int) {
	cgo.Handle(handle).Value().(*view).resize(float64(width), float64(height), float64(scale), dark != 0)
}

//export ScoutInput
func ScoutInput(handle C.uintptr_t, command, text *C.char) {
	cgo.Handle(handle).Value().(*view).input(C.GoString(command), C.GoString(text))
}

//export ScoutTap
func ScoutTap(handle C.uintptr_t, x, y C.double) {
	v := cgo.Handle(handle).Value().(*view)
	v.tab.Tap(float64(x), float64(y), v.keyboard)
}

//export ScoutScroll
func ScoutScroll(handle C.uintptr_t, x, y, dx, dy C.double) {
	v := cgo.Handle(handle).Value().(*view)
	v.tab.Wheel(float64(x), float64(y), float64(dx), float64(dy), true)
}
