package main

/*
#include <stdlib.h>
#include <stdint.h>
#include <os/proc.h>
#include "ui/frame.h"
void location(uintptr_t id, const char *url, const char *title, int back, int forward, int loading, int unverifiedTLS);
void keyboard(uintptr_t id, const char *kind);
void clipboard(uintptr_t id, const unsigned char *text, size_t length);
*/
import "C"

import (
	"image"
	"runtime/cgo"
	"runtime/debug"
	"unsafe"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/internal/engine"
)

func main() {}

func init() {
	// Leave room for UIKit, image buffers and the rest of the system: Go
	// gets half of what the device lets the app use. ManageMemory exceeds
	// this soft limit for pages with a larger live heap.
	limit := min(max(int64(C.os_proc_available_memory()/2), 512<<20), 2<<30)
	debug.SetMemoryLimit(min(debug.SetMemoryLimit(-1), limit))
	engine.ManageMemory()
}

//export ScoutTrim
func ScoutTrim() {
	go debug.FreeOSMemory()
}

type window C.uintptr_t

func (w window) draw(f browser.CompositorFrame, scroll engine.ScrollState) {
	bg := f.Background
	frame := C.beginFrame(C.ScoutMetrics{
		width: C.double(f.Width), height: C.double(f.Height), scale: C.double(f.Scale),
		x: C.double(scroll.X), y: C.double(scroll.Y), shift: C.double(scroll.Shift), seq: C.uint64_t(scroll.UserSeq),
		reset: flag(f.Reset), layersChanged: flag(f.LayersChanged), scrollersChanged: flag(f.ScrollersChanged),
		userX: flag(f.UserScrollX), userY: flag(f.UserScrollY),
		fullscreen: flag(f.Fullscreen), pageScrolled: flag(scroll.PageScrolled), canceled: flag(scroll.WheelCanceled),
		red: C.uchar(bg.R), green: C.uchar(bg.G), blue: C.uchar(bg.B), alpha: C.uchar(bg.A),
	})
	for _, l := range f.Layers {
		group := C.ScoutGroup{id: C.int(l.ID), fixed: flag(l.Kind == browser.FixedLayer || l.Fixed || l.Video.Fixed),
			tileY: C.double(float64(l.TileY) / f.Scale)}
		if l.Kind == browser.VideoLayer {
			v := l.Video
			group.video = C.ScoutVideo{
				player: C.int64_t(v.Player), show: flag(v.Show),
				x: C.double(v.Rect.X), y: C.double(v.Rect.Y), width: C.double(v.Rect.W), height: C.double(v.Rect.H),
				clipX: C.double(v.Clip.X), clipY: C.double(v.Clip.Y), clipWidth: C.double(v.Clip.W), clipHeight: C.double(v.Clip.H),
			}
			switch v.Fit {
			case "cover":
				group.video.fit = 1
			case "fill":
				group.video.fit = 2
			}
		}
		if l.Kind == browser.StickyLayer || l.Video.Stuck {
			k := l.Sticky
			group.sticky = 1
			group.horizontal = axis(k.Rect.X, k.Rect.W, k.Container.X, k.Container.W, k.Width, k.Inset[3], k.Inset[1])
			group.vertical = axis(k.Rect.Y, k.Rect.H, k.Container.Y, k.Container.H, k.Height, k.Inset[0], k.Inset[2])
		}
		C.addGroup(frame, group)
	}
	for _, r := range f.Scrollers {
		C.addRegion(frame, C.ScoutRegion{fixed: flag(r.Fixed), x: flag(r.X), y: flag(r.Y),
			left: C.double(r.Rect.X), top: C.double(r.Rect.Y), width: C.double(r.Rect.W), height: C.double(r.Rect.H),
			offsetX: C.double(r.ScrollX), offsetY: C.double(r.ScrollY), maxX: C.double(r.MaxX), maxY: C.double(r.MaxY)})
	}
	for _, ref := range f.Drops {
		C.updateTile(frame, tile(ref), nil, 0, 0, 0)
	}
	for _, t := range f.Tiles {
		info := tile(t.TileRef)
		info.x = C.double(float64(t.X*f.TileSize) / f.Scale)
		info.y = C.double(float64(t.Y*f.TileSize) / f.Scale)
		sendImage(frame, info, t.Image)
	}
	for _, c := range f.Contents {
		if c.Image != nil && (c.W != 0 || c.H != 0) { // a canvas, scaled to its box
			info := C.ScoutTile{layer: C.int(c.Layer), x: C.double(c.X), y: C.double(c.Y), width: C.double(c.W), height: C.double(c.H)}
			sendImage(frame, info, c.Image)
			continue
		}
		if c.Image == nil || c.Damage == nil {
			C.updateTile(frame, C.ScoutTile{layer: C.int(c.Layer), column: -1, row: -1}, nil, 0, 0, 0)
		}
		if c.Image == nil {
			continue
		}
		cells(c, func(column, row int, r image.Rectangle) {
			info := C.ScoutTile{layer: C.int(c.Layer), column: C.int(column), row: C.int(row),
				x: C.double(c.X + float64(r.Min.X)/f.Scale), y: C.double(c.Y + float64(r.Min.Y)/f.Scale)}
			sendImage(frame, info, c.Image.SubImage(r).(*image.RGBA))
		})
	}
	C.endFrame(frame, C.uintptr_t(w))
}

func axis(pos, size, start, length, viewport, before, after float64) C.ScoutAxis {
	return C.ScoutAxis{pos: C.double(pos), size: C.double(size), start: C.double(start), length: C.double(length),
		viewport: C.double(viewport), before: C.double(before), after: C.double(after)}
}

func tile(k browser.TileRef) C.ScoutTile {
	return C.ScoutTile{layer: C.int(k.Layer), column: C.int(k.X), row: C.int(k.Y)}
}

func sendImage(frame unsafe.Pointer, info C.ScoutTile, pixels *image.RGBA) {
	if pixels == nil || pixels.Rect.Empty() {
		C.updateTile(frame, info, nil, 0, 0, 0)
		return
	}
	C.updateTile(frame, info, (*C.uchar)(&pixels.Pix[0]), C.int(pixels.Rect.Dx()), C.int(pixels.Rect.Dy()), C.int(pixels.Stride))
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
	C.location(C.uintptr_t(w), url, title, flag(l.CanGoBack), flag(l.CanGoForward), flag(l.Loading), flag(l.UnverifiedTLS))
}

func (w window) keyboard(kind string) {
	text := C.CString(kind)
	defer C.free(unsafe.Pointer(text))
	C.keyboard(C.uintptr_t(w), text)
}

func (w window) clipboard(text []byte) {
	C.clipboard(C.uintptr_t(w), (*C.uchar)(unsafe.Pointer(unsafe.SliceData(text))), C.size_t(len(text)))
}

//export ScoutOpen
func ScoutOpen(width, height, scale C.double, dark, tablet, major C.int) C.uintptr_t {
	v := new(view)
	h := cgo.NewHandle(v)
	v.open(window(h), float64(width), float64(height), float64(scale), dark != 0, device{tablet != 0, int(major)})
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

//export ScoutViewport
func ScoutViewport(handle C.uintptr_t, x, y, shift C.double, seq C.uint64_t) {
	v := cgo.Handle(handle).Value().(*view)
	v.videos.scroll(float64(x), float64(y), float64(shift), uint64(seq))
	v.tab.ScrollTo(float64(x), float64(y), float64(shift), uint64(seq))
}

//export ScoutScroll
func ScoutScroll(handle C.uintptr_t, x, y, dx, dy C.double, scroll C.int) {
	v := cgo.Handle(handle).Value().(*view)
	v.tab.Wheel(float64(x), float64(y), float64(dx), float64(dy), scroll != 0)
}
