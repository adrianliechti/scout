package browser

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"sync"
	"sync/atomic"
	"time"

	"github.com/adrianliechti/scout/internal/codec/mp4"
)

// CaptureDevice identifies an input to the embedder. The native ID stays
// private. Pages see opaque identifiers scoped to one origin and Browser.
type CaptureDevice struct {
	ID, Label string
}

// CaptureSink receives encoded frames and, optionally, microphone samples
// for Web Audio. PCM is borrowed mono signed 16-bit little-endian at 48 kHz.
type CaptureSink struct {
	Frame func(MediaTrack, MediaSample)
	PCM   func([]byte)
}

// DeviceCapture optionally extends MediaCapture with selectable inputs.
// Devices returns the preferred device first. Both methods run off the
// document thread, after Allow, with kind "audio" or "video".
type DeviceCapture interface {
	MediaCapture
	Devices(ctx context.Context, kind string) ([]CaptureDevice, error)
	CaptureDevice(ctx context.Context, kind, id string, sink CaptureSink) error
}

type rtcDevice struct {
	CaptureDevice
	kind, publicID string
}

type rtcConstraint struct {
	kind         string
	exact, ideal []string
}

// One per document. Serializing opens avoids duplicate permission prompts
// and lets simultaneous requests share the device while keeping their
// tracks (including mute and stop) independent.
type rtcInputs struct {
	ctx          context.Context
	backend      MediaCapture
	key          []byte
	origin       string
	audio, video atomic.Bool
	open         sync.Mutex
	active       map[string]*rtcMediaSource
}

func (d *rtcInputs) allowed(kind string) bool {
	if kind == "video" {
		return d.video.Load()
	}
	return d.audio.Load()
}

func (d *rtcInputs) list(kind string) ([]rtcDevice, error) {
	label := "Default microphone"
	if kind == "video" {
		label = "Default camera"
	}
	backend, ok := d.backend.(DeviceCapture)
	if !ok {
		return []rtcDevice{{CaptureDevice: CaptureDevice{Label: label}, kind: kind, publicID: "default"}}, nil
	}
	devices, err := backend.Devices(d.ctx, kind)
	if err != nil {
		return nil, err
	}
	var out []rtcDevice
	seen := make(map[string]bool)
	for _, dev := range devices {
		if dev.ID == "" || seen[dev.ID] {
			continue
		}
		seen[dev.ID] = true
		if dev.Label == "" {
			dev.Label = label
		}
		// Web apps can pick the default microphone even in a sorted list.
		// Give it its real name without publishing a second, alias entry.
		if kind == "audio" && len(out) == 0 {
			out = append(out, rtcDevice{dev, kind, "default"})
			continue
		}
		mac := hmac.New(sha256.New, d.key)
		mac.Write([]byte(d.origin + "\x00" + kind + "\x00" + dev.ID))
		out = append(out, rtcDevice{dev, kind, hex.EncodeToString(mac.Sum(nil))})
	}
	return out, nil
}

func (d *rtcInputs) choose(req rtcConstraint) (rtcDevice, string) {
	devices, err := d.list(req.kind)
	if err != nil {
		return rtcDevice{}, "NotReadableError"
	}
	var candidates []rtcDevice
	if len(req.exact) == 0 {
		candidates = devices
	}
	for _, id := range req.exact {
		for i, device := range devices {
			if device.publicID == id || id == "default" && i == 0 {
				candidates = append(candidates, device)
				break
			}
		}
	}
	if len(candidates) == 0 {
		if len(req.exact) > 0 {
			return rtcDevice{}, "OverconstrainedError"
		}
		return rtcDevice{}, "NotFoundError"
	}
	for _, id := range req.ideal {
		for _, device := range candidates {
			if device.publicID == id || id == "default" && device == devices[0] {
				return device, ""
			}
		}
	}
	return candidates[0], ""
}

type rtcCapture struct {
	device rtcDevice
	ref    *rtcMediaRef
	ready  <-chan bool // nil when reusing a running device
}

func (d *rtcInputs) capture(requests []rtcConstraint) ([]rtcCapture, string) {
	d.open.Lock()
	defer d.open.Unlock()
	var audio, video bool
	for _, req := range requests {
		audio = audio || req.kind == "audio" && !d.audio.Load()
		video = video || req.kind == "video" && !d.video.Load()
	}
	if d.ctx.Err() != nil || (audio || video) && !d.backend.Allow(d.ctx, d.origin, audio, video) {
		return nil, "NotAllowedError"
	}
	// Access may have been revoked while a permission prompt was open.
	if d.ctx.Err() != nil {
		return nil, "NotFoundError"
	}
	var selected []rtcDevice
	for _, req := range requests {
		dev, err := d.choose(req)
		if err != "" {
			return nil, err
		}
		selected = append(selected, dev)
	}
	if d.ctx.Err() != nil {
		return nil, "NotFoundError"
	}
	var captures []rtcCapture
	for _, dev := range selected {
		captures = append(captures, d.start(dev))
	}
	timer := time.NewTimer(30 * time.Second)
	defer timer.Stop()
	for _, capture := range captures {
		if capture.ready == nil {
			continue
		}
		select {
		case ok := <-capture.ready:
			if ok {
				continue
			}
		case <-timer.C:
		case <-d.ctx.Done():
		}
		for _, pending := range captures {
			pending.ref.stop()
		}
		return nil, "NotReadableError"
	}
	if audio {
		d.audio.Store(true)
	}
	if video {
		d.video.Store(true)
	}
	return captures, ""
}

func (d *rtcInputs) start(device rtcDevice) rtcCapture {
	key := device.kind + ":" + device.ID
	if s := d.active[key]; s != nil {
		if ref := newRTCMediaRef(s); ref != nil {
			return rtcCapture{device: device, ref: ref}
		}
	}
	ctx, cancel := context.WithCancel(d.ctx)
	source := &rtcMediaSource{kind: mp4.Audio, timescale: 48000, capture: ctx, cancel: cancel}
	if device.kind == "video" {
		source.kind, source.timescale = mp4.Video, 90000
	}
	d.active[key] = source
	ref := newRTCMediaRef(source)
	ready := make(chan bool, 1)
	go func() {
		defer cancel()
		emit := func(format MediaTrack, sample MediaSample) {
			if ctx.Err() != nil {
				return // a device may deliver queued frames during shutdown
			}
			source.deliver(format, sample)
			if format.Timescale == source.timescale {
				source.started.Do(func() { ready <- true })
			}
		}
		if ctx.Err() == nil {
			if backend, ok := d.backend.(DeviceCapture); ok {
				_ = backend.CaptureDevice(ctx, device.kind, device.ID, CaptureSink{Frame: emit, PCM: source.appendPCM})
			} else {
				_ = d.backend.Capture(ctx, device.kind, emit)
			}
		}
		source.mu.Lock()
		source.ended = true
		source.wave = nil
		source.mu.Unlock()
		source.started.Do(func() { ready <- false })
	}()
	return rtcCapture{device, ref, ready}
}
