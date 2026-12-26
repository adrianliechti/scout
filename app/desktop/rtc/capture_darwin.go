//go:build cgo

package rtc

/*
#cgo CFLAGS: -fobjc-arc
#cgo LDFLAGS: -framework AVFoundation -framework AudioToolbox -framework CoreMedia -framework CoreVideo -framework Foundation -framework VideoToolbox
#include <stdlib.h>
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

func captureDevices(video bool) ([]browser.CaptureDevice, error) {
	var devices []browser.CaptureDevice
	handle := cgo.NewHandle(&devices)
	defer handle.Delete()
	C.ScoutCaptureDevices(C.uintptr_t(handle), C.bool(video))
	return devices, nil
}

//export scoutCaptureDevice
func scoutCaptureDevice(callback C.uintptr_t, id, label *C.char) {
	devices := cgo.Handle(callback).Value().(*[]browser.CaptureDevice)
	*devices = append(*devices, browser.CaptureDevice{ID: C.GoString(id), Label: C.GoString(label)})
}

type darwinInput struct {
	frames chan darwinFrame
	pcm    func([]byte)
}

//export scoutCapturePCM
func scoutCapturePCM(callback C.uintptr_t, data unsafe.Pointer, size C.int) {
	if pcm := cgo.Handle(callback).Value().(darwinInput).pcm; pcm != nil {
		pcm(unsafe.Slice((*byte)(data), int(size)))
	}
}

func captureNative(ctx context.Context, kind, id string, sink browser.CaptureSink) error {
	video := kind == "video"
	if !C.ScoutCaptureAuthorize(C.bool(video)) {
		return errors.New("macOS denied media-device access")
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	frames := make(chan darwinFrame, 8)
	handle := cgo.NewHandle(darwinInput{frames, sink.PCM})
	defer handle.Delete()
	deviceID := C.CString(id)
	defer C.free(unsafe.Pointer(deviceID))
	capture := C.ScoutCaptureStart(C.uintptr_t(handle), C.bool(video), deviceID)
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
				sink.Frame(format, frame.sample)
			} else {
				sink.Frame(audio, frame.sample)
			}
		}
	}
}

//export scoutCaptureFrame
func scoutCaptureFrame(callback C.uintptr_t, data unsafe.Pointer, size C.int, config unsafe.Pointer,
	configSize, width, height C.int, pts C.int64_t, duration C.uint32_t, sync C.bool) {
	frames := cgo.Handle(callback).Value().(darwinInput).frames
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
