package main

/*
#include <stdlib.h>
#include "ui/media.h"
*/
import "C"

import (
	"runtime/cgo"
	"unsafe"

	"github.com/adrianliechti/scout/browser"
)

var _ browser.CodecHost = window(0)

// WebCodecs hands decoded pixels and PCM back to the page. This runs
// independently of the HTML video player's display and playback clock.
func (window) Decodes(t browser.MediaTrack) bool {
	return canDecode(t, C.hasVP9() != 0, C.hasAV1() != 0)
}

func configureDecoder(id int, h cgo.Handle, t browser.MediaTrack) {
	codec := C.CString(t.Codec)
	defer C.free(unsafe.Pointer(codec))
	C.configureDecoder(C.int64_t(id), C.uintptr_t(h), trackInfo(t), flag(t.Kind == "video"),
		codec, (*C.uint8_t)(unsafe.SliceData(t.Config)), C.size_t(len(t.Config)))
}

func (window) OpenDecoder(id int, t browser.MediaTrack, out browser.DecoderOutput) {
	configureDecoder(id, cgo.NewHandle(out), t)
}

func (window) ReformatDecoder(id int, t browser.MediaTrack) {
	configureDecoder(id, 0, t)
}

func (window) Decode(id int, s browser.MediaSample) {
	C.decodeSample(C.int64_t(id), sampleInfo(s), (*C.uint8_t)(unsafe.SliceData(s.Data)), C.size_t(len(s.Data)))
}

func (window) FlushDecoder(id int) { C.flushDecoder(C.int64_t(id)) }
func (window) CloseDecoder(id int) { C.closeDecoder(C.int64_t(id)) }

func output(h C.uintptr_t) browser.DecoderOutput {
	return cgo.Handle(h).Value().(browser.DecoderOutput)
}

// The decoder owns the backing memory only for the duration of a callback.
// Copy just the visible bytes of each row, without alignment padding.
//
//export ScoutPicture
func ScoutPicture(h C.uintptr_t, pts C.int64_t, width, height, stride C.int, data *C.uint8_t) {
	w, rows, pitch := int(width), int(height), int(stride)
	if data == nil || w <= 0 || rows <= 0 || w > maxFramePixels/rows || pitch < 4*w {
		output(h).Failed("Invalid video frame")
		return
	}
	pixels := make([]byte, 4*w*rows)
	base := unsafe.Pointer(data)
	if pitch == 4*w {
		copy(pixels, unsafe.Slice((*byte)(base), len(pixels)))
	} else {
		for y := range rows {
			copy(pixels[y*4*w:], unsafe.Slice((*byte)(unsafe.Add(base, y*pitch)), 4*w))
		}
	}
	output(h).Picture(browser.DecodedPicture{Timestamp: int64(pts), Width: w, Height: rows,
		Format: "BGRX", Strides: []int{4 * w}, Planes: [][]byte{pixels}, Matrix: "rgb", FullRange: true})
}

//export ScoutAudio
func ScoutAudio(h C.uintptr_t, pts C.int64_t, rate C.double, channels, frames C.int, planes **C.float) {
	n, count := int(frames), int(channels)
	if n < 1 || n > 8192 || count < 1 || count > 8 || planes == nil {
		output(h).Failed("Invalid audio frame")
		return
	}
	samples := make([]float32, n*count)
	for i, p := range unsafe.Slice(planes, count) {
		copy(samples[i*n:], unsafe.Slice((*float32)(unsafe.Pointer(p)), n))
	}
	output(h).Audio(browser.DecodedAudio{Timestamp: int64(pts), SampleRate: float64(rate), Channels: count, Data: samples})
}

//export ScoutDecoderSkipped
func ScoutDecoderSkipped(h C.uintptr_t) { output(h).Skipped() }

//export ScoutDecoderFlushed
func ScoutDecoderFlushed(h C.uintptr_t) { output(h).Flushed() }

//export ScoutDecoderFailed
func ScoutDecoderFailed(h C.uintptr_t, reason *C.char) { output(h).Failed(C.GoString(reason)) }

//export ScoutDecoderClosed
func ScoutDecoderClosed(h C.uintptr_t) { cgo.Handle(h).Delete() }
