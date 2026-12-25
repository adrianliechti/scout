//go:build cgo

package rtc

/*
#cgo CFLAGS: -fobjc-arc
#cgo LDFLAGS: -framework AVFoundation -framework AudioToolbox -framework CoreMedia -framework CoreVideo -framework Foundation -framework VideoToolbox
#include "capture_darwin.h"
*/
import "C"

import (
	"context"
	"errors"
	"runtime/cgo"
	"unsafe"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/internal/codec"
)

func captureAvailable() bool { return true }

type darwinFrame struct {
	sample        browser.MediaSample
	width, height int
	config        []byte
}

func captureNative(ctx context.Context, kind string, emit func(browser.MediaTrack, browser.MediaSample)) error {
	video := kind == "video"
	if !C.ScoutCaptureAuthorize(C.bool(video)) {
		return errors.New("macOS denied media-device access")
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	frames := make(chan darwinFrame, 8)
	handle := cgo.NewHandle(frames)
	defer handle.Delete()
	capture := C.ScoutCaptureStart(C.uintptr_t(handle), C.bool(video))
	if capture == nil {
		return errors.New("macOS could not open the requested media device")
	}
	defer C.ScoutCaptureStop(capture)

	audio := browser.MediaTrack{Kind: "audio", Format: "Opus", Codec: "opus", ConfigBox: "OpusHead",
		Config: codec.OpusHead(1, 48000), Timescale: 48000, Channels: 1, SampleRate: 48000}
	var base int64
	var started bool
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case frame := <-frames:
			if !started {
				if video && !frame.sample.Sync {
					continue
				}
				base, started = frame.sample.PTS, true
			}
			frame.sample.PTS -= base
			frame.sample.DTS -= base
			if video {
				format := browser.MediaTrack{Kind: "video", Format: "avc1", Codec: "avc1", ConfigBox: "avcC",
					Config: frame.config, Timescale: 90000, Width: frame.width, Height: frame.height}
				emit(format, frame.sample)
			} else {
				emit(audio, frame.sample)
			}
		}
	}
}

//export scoutCaptureFrame
func scoutCaptureFrame(callback C.uintptr_t, data unsafe.Pointer, size C.int, config unsafe.Pointer,
	configSize, width, height C.int, pts C.int64_t, duration C.uint32_t, sync C.bool) {
	frames := cgo.Handle(callback).Value().(chan darwinFrame)
	if len(frames) == cap(frames) {
		return
	}
	frame := darwinFrame{
		sample: browser.MediaSample{Data: C.GoBytes(data, size), PTS: int64(pts), DTS: int64(pts), Duration: uint32(duration), Sync: bool(sync)},
		width:  int(width), height: int(height),
	}
	if configSize > 0 {
		frame.config = C.GoBytes(config, configSize)
	}
	select {
	case frames <- frame:
	default:
	}
}
