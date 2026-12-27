package browser

import (
	"context"
	"slices"
	"strings"
	"sync/atomic"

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
	since   uint64      // first sample accessible to the enabled track, under source.mu
	unwatch func() bool // unregister this track's notification of device loss
}

func newRTCMediaRef(source *rtcMediaSource) *rtcMediaRef {
	source.mu.Lock()
	defer source.mu.Unlock()
	if source.ended {
		return nil
	}
	ref := &rtcMediaRef{source: source}
	ref.enabled.Store(true)
	if source.wave != nil {
		ref.since = source.wave.count
	}
	source.refs++
	return ref
}

func (r *rtcMediaRef) stop() {
	if r.stopped.Swap(true) {
		return
	}
	s := r.source
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.unwatch != nil {
		r.unwatch()
		r.unwatch = nil
	}
	s.refs--
	if s.refs == 0 && s.cancel != nil {
		s.ended = true
		s.wave = nil
		s.cancel()
	}
}

func (c *Context) installRTCCapture(n *js.Object, sources *js.ObjectMap[*rtcMediaRef], access context.Context) {
	backend := c.page.b.opts.MediaCapture
	realm := c.realm()
	doc, shutdown := context.WithCancel(access)
	c.onDispose = append(c.onDispose, shutdown)
	inputs := &rtcInputs{ctx: doc, backend: backend, key: c.page.b.mediaKey, origin: c.origin(), active: make(map[string]*rtcMediaSource)}

	register := func(ref *rtcMediaRef) js.Value {
		if ref == nil {
			return js.Undefined
		}
		handle := realm.NewObject()
		sources.Set(handle, ref)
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
			clone := newRTCMediaRef(ref.source)
			if clone != nil {
				clone.enabled.Store(ref.enabled.Load())
			}
			return register(clone), nil
		}
		return js.Undefined, nil
	}))
	_ = n.Set("rtcStop", newFn(realm, "rtcStop", func(call *js.Call) (js.Value, error) {
		if ref := get(call.Arg(0)); ref != nil {
			ref.stop()
		}
		return js.Undefined, nil
	}))
	_ = n.Set("rtcOnEnded", newFn(realm, "rtcOnEnded", func(call *js.Call) (js.Value, error) {
		ref := get(call.Arg(0))
		ended, ok := assertFunction(call.Arg(1))
		if ref != nil && ref.source.capture != nil && ok {
			ref.unwatch = context.AfterFunc(ref.source.capture, func() {
				c.post(func() {
					if c.disposed || ref.stopped.Load() {
						return
					}
					if _, err := ended(js.Undefined); err != nil {
						c.reportException(err)
					}
				})
			})
		}
		return js.Undefined, nil
	}))
	_ = n.Set("rtcEnable", newFn(realm, "rtcEnable", func(call *js.Call) (js.Value, error) {
		if ref := get(call.Arg(0)); ref != nil {
			if enabled := call.Bool(1); ref.enabled.Swap(enabled) != enabled && enabled {
				ref.source.mu.Lock()
				if ref.source.wave != nil {
					ref.since = ref.source.wave.count
				}
				ref.source.mu.Unlock()
			}
		}
		return js.Undefined, nil
	}))
	_ = n.Set("rtcWaveform", newFn(realm, "rtcWaveform", func(call *js.Call) (js.Value, error) {
		if ref := get(call.Arg(0)); ref != nil {
			if array, ok := asObj(call.Arg(1)); ok {
				if dest, ok := array.Bytes(); ok {
					ref.waveform(dest, call.Bool(2), int(toInt(call.Arg(3))))
				}
			}
		}
		return js.Undefined, nil
	}))
	permitted := func(name string) bool {
		return doc.Err() == nil && c.isSecureContext() && c.origin() != "null" && c.capturePolicy(name) && c.page.b.PermissionState(name) != "denied"
	}
	_ = n.Set("rtcPermission", newFn(realm, "rtcPermission", func(call *js.Call) (js.Value, error) {
		name := call.String(0)
		if !permitted(name) {
			return js.Str("denied"), nil
		}
		if name == "microphone" && inputs.audio.Load() || name == "camera" && inputs.video.Load() {
			return js.Str("granted"), nil
		}
		return js.Str("prompt"), nil
	}))
	_ = n.Set("rtcDevices", newFn(realm, "rtcDevices", func(*js.Call) (js.Value, error) {
		var kinds []string
		if permitted("microphone") {
			kinds = append(kinds, "audio")
		}
		if permitted("camera") {
			kinds = append(kinds, "video")
		}
		promise, resolve, reject := realm.NewPromise()
		go func() {
			var list []rtcDevice
			var err error
			for _, kind := range kinds {
				if !inputs.allowed(kind) {
					// Before permission, reveal neither labels nor device counts.
					list = append(list, rtcDevice{kind: kind})
					continue
				}
				var devices []rtcDevice
				devices, err = inputs.list(kind)
				if err != nil {
					break
				}
				// Sort only the public list. Automatic selection still uses the
				// native default even when its name sorts after another input.
				slices.SortStableFunc(devices, func(a, b rtcDevice) int {
					return strings.Compare(strings.ToLower(a.Label), strings.ToLower(b.Label))
				})
				list = append(list, devices...)
			}
			c.post(func() {
				if c.disposed {
					return
				}
				if doc.Err() != nil {
					resolve(realm.NewArray().Value())
					return
				}
				if err != nil {
					reject(c.domExceptionValue("NotReadableError", "Cannot enumerate capture devices."))
					return
				}
				var devices []js.Value
				for _, dev := range list {
					devices = append(devices, realm.NewArray(js.Str(dev.kind+"input"), js.Str(dev.publicID), js.Str(dev.Label)).Value())
				}
				resolve(realm.NewArray(devices...).Value())
			})
		}()
		return promise.Value(), nil
	}))
	_ = n.Set("rtcCapture", newFn(realm, "rtcCapture", func(call *js.Call) (js.Value, error) {
		if doc.Err() != nil {
			return c.rejectedPromise(c.domExceptionValue("NotFoundError", "Requested device not found")), nil
		}
		var requests []rtcConstraint
		for i, kind := range []string{"audio", "video"} {
			arg, ok := asObj(call.Arg(i))
			if !ok {
				continue
			}
			if kind == "audio" && !permitted("microphone") || kind == "video" && !permitted("camera") {
				return c.rejectedPromise(c.domExceptionValue("NotAllowedError", "Media access is unavailable in this document.")), nil
			}
			requests = append(requests, rtcConstraint{kind, exportStrings(jsGet(arg, "0")), exportStrings(jsGet(arg, "1"))})
		}
		promise, resolve, reject := realm.NewPromise()
		go func() {
			captures, err := inputs.capture(requests)
			c.post(func() {
				if c.disposed {
					return
				}
				if doc.Err() != nil {
					err = "NotFoundError"
				}
				if err != "" {
					message := "Could not start the requested camera or microphone."
					if err == "NotAllowedError" {
						message = "Permission denied"
					}
					if err == "NotFoundError" {
						message = "Requested device not found"
					}
					reject(c.domExceptionValue(err, message))
					return
				}
				var result []js.Value
				for _, capture := range captures {
					source := capture.ref.source
					source.mu.Lock()
					format := source.format
					source.mu.Unlock()
					dev := capture.device
					result = append(result, realm.NewArray(js.Str(dev.kind), register(capture.ref),
						js.Int(int64(format.Width)), js.Int(int64(format.Height)), js.Int(int64(format.Channels)),
						js.Str(dev.publicID), js.Str(dev.Label)).Value())
				}
				resolve(realm.NewArray(result...).Value())
			})
		}()
		return promise.Value(), nil
	}))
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
