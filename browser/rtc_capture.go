package browser

import (
	"context"
	"slices"
	"sync/atomic"
	"time"

	"github.com/adrianliechti/scout/internal/codec/mp4"
	"github.com/adrianliechti/scout/js"
)

// MediaCapture asks for device access and streams encoded input for as
// long as the capture context is active. Capture provides encoded audio at
// 48 kHz and AVC video with a 90 kHz timescale. Encoded samples and their
// configuration are immutable after delivery.
type MediaCapture interface {
	Allow(ctx context.Context, origin string, audio, video bool) bool
	Capture(ctx context.Context, kind string, frame func(MediaTrack, MediaSample)) error
}

type RTCLocalTrack struct {
	ID, StreamID, Kind string
	Subscribe          func(func(MediaTrack, MediaSample)) (unsubscribe func())
}

type rtcMediaRef struct {
	source  *rtcMediaSource
	enabled atomic.Bool
	stopped atomic.Bool
}

func newRTCMediaRef(source *rtcMediaSource) *rtcMediaRef {
	ref := &rtcMediaRef{source: source}
	ref.enabled.Store(true)
	source.refs.Add(1)
	return ref
}

func (r *rtcMediaRef) stop() {
	if !r.stopped.Swap(true) && r.source.refs.Add(-1) == 0 && r.source.cancel != nil {
		r.source.cancel()
	}
}

func (c *Context) installRTCCapture(n *js.Object, sources *js.ObjectMap[*rtcMediaRef]) {
	backend := c.page.b.opts.MediaCapture
	realm := c.realm()
	doc, shutdown := context.WithCancel(context.Background())
	c.onDispose = append(c.onDispose, shutdown)
	var audioAllowed, videoAllowed bool

	register := func(source *rtcMediaSource) js.Value {
		handle := realm.NewObject()
		sources.Set(handle, newRTCMediaRef(source))
		return handle.Value()
	}
	get := func(v js.Value) *rtcMediaRef {
		if handle, ok := asObj(v); ok {
			return sources.Get(handle)
		}
		return nil
	}
	_ = n.Set("rtcClone", newFn(realm, "rtcClone", func(call *js.Call) (js.Value, error) {
		if ref := get(call.Arg(0)); ref != nil && !ref.stopped.Load() {
			return register(ref.source), nil
		}
		return js.Undefined, nil
	}))
	_ = n.Set("rtcStop", newFn(realm, "rtcStop", func(call *js.Call) (js.Value, error) {
		if ref := get(call.Arg(0)); ref != nil {
			ref.stop()
		}
		return js.Undefined, nil
	}))
	_ = n.Set("rtcEnable", newFn(realm, "rtcEnable", func(call *js.Call) (js.Value, error) {
		if ref := get(call.Arg(0)); ref != nil {
			ref.enabled.Store(call.Bool(1))
		}
		return js.Undefined, nil
	}))
	_ = n.Set("rtcDevices", newFn(realm, "rtcDevices", func(*js.Call) (js.Value, error) {
		var devices []js.Value
		if c.isSecureContext() && c.origin() != "null" {
			if c.capturePolicy("microphone") {
				devices = append(devices, realm.NewArray(js.Str("audioinput"), js.Bool(audioAllowed)).Value())
			}
			if c.capturePolicy("camera") {
				devices = append(devices, realm.NewArray(js.Str("videoinput"), js.Bool(videoAllowed)).Value())
			}
		}
		return realm.NewArray(devices...).Value(), nil
	}))
	_ = n.Set("rtcCapture", newFn(realm, "rtcCapture", func(call *js.Call) (js.Value, error) {
		audio, video := call.Bool(0), call.Bool(1)
		if !c.isSecureContext() || c.origin() == "null" || audio && !c.capturePolicy("microphone") || video && !c.capturePolicy("camera") {
			return c.rejectedPromise(c.domExceptionValue("NotAllowedError", "Media access is unavailable in this document.")), nil
		}
		promise, resolve, reject := realm.NewPromise()
		origin := c.origin()
		askAudio, askVideo := audio && !audioAllowed, video && !videoAllowed
		go func() {
			if (askAudio || askVideo) && !backend.Allow(doc, origin, askAudio, askVideo) {
				c.post(func() {
					if !c.disposed {
						reject(c.domExceptionValue("NotAllowedError", "Permission denied"))
					}
				})
				return
			}
			var captures []rtcCapture
			if audio {
				captures = append(captures, startRTCCapture(doc, backend, "audio", mp4.Audio, 48000))
			}
			if video {
				captures = append(captures, startRTCCapture(doc, backend, "video", mp4.Video, 90000))
			}
			started := time.NewTimer(30 * time.Second)
			defer started.Stop()
			ok := true
			for _, capture := range captures {
				select {
				case ready := <-capture.ready:
					ok = ok && ready
				case <-started.C:
					ok = false
				case <-doc.Done():
					ok = false
				}
				if !ok {
					break
				}
			}
			if !ok {
				for _, capture := range captures {
					capture.source.cancel()
				}
			}
			c.post(func() {
				if c.disposed {
					return
				}
				if !ok {
					reject(c.domExceptionValue("NotReadableError", "Could not start the requested camera or microphone."))
					return
				}
				audioAllowed, videoAllowed = audioAllowed || audio, videoAllowed || video
				var result []js.Value
				for _, capture := range captures {
					source := capture.source
					source.mu.Lock()
					format := source.format
					source.mu.Unlock()
					result = append(result, realm.NewArray(js.Str(capture.kind), register(source),
						js.Int(int64(format.Width)), js.Int(int64(format.Height)), js.Int(int64(format.Channels))).Value())
				}
				resolve(realm.NewArray(result...).Value())
			})
		}()
		return promise.Value(), nil
	}))
}

type rtcCapture struct {
	source *rtcMediaSource
	kind   string
	ready  <-chan bool
}

func startRTCCapture(doc context.Context, backend MediaCapture, kind string, typ mp4.Kind, clock uint32) rtcCapture {
	ctx, cancel := context.WithCancel(doc)
	source := &rtcMediaSource{kind: typ, timescale: clock, cancel: cancel}
	ready := make(chan bool, 1)
	go func() {
		defer cancel()
		_ = backend.Capture(ctx, kind, func(format MediaTrack, sample MediaSample) {
			source.deliver(format, sample)
			if format.Timescale == source.timescale {
				source.started.Do(func() { ready <- true })
			}
		})
		source.started.Do(func() { ready <- false })
	}()
	return rtcCapture{source: source, kind: kind, ready: ready}
}

func (c *Context) capturePolicy(feature string) bool {
	if !c.policyAllows(feature) {
		return false
	}
	for f := c.bctx(); f != nil && f.ctx != nil; f = f.parent {
		if allowed, declared := f.ctx.captureAllow[feature]; declared && !slices.Contains(allowed, "*") && !slices.Contains(allowed, c.origin()) {
			return false
		}
	}
	return true
}
