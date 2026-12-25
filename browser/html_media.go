package browser

// HTMLMediaElement (<audio>, <video>): the API over the element's load and
// playback (media_player.go).

import (
	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
)

func (c *Context) installHTMLMedia(media, audio, video *class) {
	for i, k := range []string{"NETWORK_EMPTY", "NETWORK_IDLE", "NETWORK_LOADING", "NETWORK_NO_SOURCE"} {
		media.constant(k, i)
	}
	for i, k := range []string{"HAVE_NOTHING", "HAVE_METADATA", "HAVE_CURRENT_DATA", "HAVE_FUTURE_DATA", "HAVE_ENOUGH_DATA"} {
		media.constant(k, i)
	}
	c.reflectURL(media, "src", "src")
	c.reflectCrossOrigin(media)
	c.reflectEnumerated(media, "preload", "preload", []string{"none", "metadata", "auto"}, "metadata", "metadata")
	media.accessor("preload", func(this js.Value) (js.Value, error) {
		n := c.thisElement(this)
		if v, ok := getAttr(n, "preload"); ok && v == "" {
			return js.Str("auto"), nil
		}
		return c.enumValue(n, "preload", []string{"none", "metadata", "auto"}, "metadata", "metadata"), nil
	}, func(this js.Value, v js.Value) error {
		c.setAttribute(c.thisElement(this), "preload", toStr(v))
		return nil
	})
	media.getter("currentSrc", func(this js.Value) (js.Value, error) {
		return js.Str(c.media(c.thisElement(this)).currentSrc), nil
	})
	// srcObject takes a MediaStream or MediaSourceHandle, which scout has
	// neither of: it stays null.
	media.accessor("srcObject", func(this js.Value) (js.Value, error) { return js.Null, nil }, func(this js.Value, v js.Value) error {
		if isNullish(v) {
			return nil
		}
		return js.TypeError("Failed to set the 'srcObject' property on 'HTMLMediaElement': The provided value is not of type '(MediaSourceHandle or MediaStream)'.")
	})
	media.getter("error", func(this js.Value) (js.Value, error) {
		return c.mediaErrorObject(c.media(c.thisElement(this))), nil
	})
	media.getter("paused", func(this js.Value) (js.Value, error) { return js.Bool(c.media(c.thisElement(this)).paused), nil })
	media.getter("ended", func(this js.Value) (js.Value, error) {
		return js.Bool(c.media(c.thisElement(this)).endedPlayback()), nil
	})
	media.getter("seeking", func(this js.Value) (js.Value, error) { return js.Bool(c.media(c.thisElement(this)).seeking), nil })
	media.getter("duration", func(this js.Value) (js.Value, error) { return js.Number(c.media(c.thisElement(this)).duration), nil })
	media.getter("readyState", func(this js.Value) (js.Value, error) {
		return js.Int(int64(c.media(c.thisElement(this)).readyState)), nil
	})
	media.getter("networkState", func(this js.Value) (js.Value, error) {
		return js.Int(int64(c.media(c.thisElement(this)).networkState)), nil
	})
	for _, name := range []string{"buffered", "seekable", "played"} {
		media.getter(name, func(this js.Value) (js.Value, error) {
			return c.newTimeRanges(c.mediaRanges(c.media(c.thisElement(this)), name)), nil
		})
	}
	media.accessor("currentTime", func(this js.Value) (js.Value, error) {
		m := c.media(c.thisElement(this))
		if m.readyState == haveNothing {
			return js.Number(m.startAt), nil
		}
		return js.Number(m.position()), nil
	}, func(this js.Value, v js.Value) error {
		c.mediaSeek(c.media(c.thisElement(this)), c.finiteDouble(v))
		return nil
	})
	media.accessor("volume", func(this js.Value) (js.Value, error) { return js.Number(c.media(c.thisElement(this)).volume), nil },
		func(this js.Value, v js.Value) error {
			n := c.thisElement(this)
			f := c.finiteDouble(v)
			if f < 0 || f > 1 {
				return js.DOMException("IndexSizeError", "The volume provided is outside the range [0, 1].")
			}
			if m := c.media(n); m.volume != f {
				m.volume = f
				c.queueMediaEvent(n, "volumechange")
				c.mediaClock(m)
			}
			return nil
		})
	media.accessor("muted", func(this js.Value) (js.Value, error) { return js.Bool(c.media(c.thisElement(this)).muted), nil },
		func(this js.Value, v js.Value) error {
			n := c.thisElement(this)
			if m := c.media(n); m.muted != v.Truthy() {
				m.muted = v.Truthy()
				c.queueMediaEvent(n, "volumechange")
				c.mediaClock(m)
			}
			return nil
		})
	media.accessor("playbackRate", func(this js.Value) (js.Value, error) {
		return js.Number(c.media(c.thisElement(this)).rateIf(true)), nil
	},
		func(this js.Value, v js.Value) error {
			m := c.media(c.thisElement(this))
			rate := c.finiteDouble(v)
			if m.rtcAttached {
				return nil
			}
			return c.mediaSetRate(m, rate)
		})
	media.accessor("defaultPlaybackRate", func(this js.Value) (js.Value, error) {
		m := c.media(c.thisElement(this))
		if m.rtcAttached {
			return js.Number(1), nil
		}
		return js.Number(m.defRate), nil
	}, func(this js.Value, v js.Value) error {
		m := c.media(c.thisElement(this))
		rate := c.finiteDouble(v)
		if !m.rtcAttached {
			m.defRate = rate
		}
		return nil
	})
	media.accessor("preservesPitch", func(this js.Value) (js.Value, error) {
		return js.Bool(c.media(c.thisElement(this)).preservePitch), nil
	}, func(this js.Value, v js.Value) error {
		c.media(c.thisElement(this)).preservePitch = v.Truthy()
		return nil
	})
	c.reflectBool(media, "autoplay", "autoplay")
	c.reflectBool(media, "loop", "loop")
	c.reflectBool(media, "controls", "controls")
	c.reflectBool(media, "defaultMuted", "muted")
	media.method("play", func(call *js.Call) (js.Value, error) {
		return c.mediaPlay(c.thisElement(call.This())), nil
	})
	media.method("pause", func(call *js.Call) (js.Value, error) {
		c.mediaPause(c.thisElement(call.This()))
		return js.Undefined, nil
	})
	media.method("load", func(call *js.Call) (js.Value, error) {
		c.mediaLoad(c.thisElement(call.This()), true)
		return js.Undefined, nil
	})
	media.method("canPlayType", func(call *js.Call) (js.Value, error) { return js.Str(c.canPlayType(call.String(0))), nil })
	// Chrome's: controlsList, Remote Playback's attribute, lazy loading,
	// Encrypted Media (no key systems) and Audio Output Devices (only the
	// default output); remote is media.js's.
	media.accessor("controlsList", func(this js.Value) (js.Value, error) {
		return c.tokenList(c.thisElement(this), "controlslist"), nil
	}, func(this js.Value, v js.Value) error { // [PutForwards=value]
		c.setAttribute(c.thisElement(this), "controlslist", toStr(v))
		return nil
	})
	c.reflectBool(media, "disableRemotePlayback", "disableremoteplayback")
	c.reflectEnumerated(media, "loading", "loading", []string{"lazy", "eager"}, "eager", "eager")
	media.getter("mediaKeys", func(this js.Value) (js.Value, error) {
		c.thisElement(this)
		return js.Null, nil
	})
	media.method("setMediaKeys", func(call *js.Call) (js.Value, error) {
		c.thisElement(call.This())
		if call.Len() < 1 {
			return c.rejectedPromise(c.realm().NewError(js.KindTypeError, "Failed to execute 'setMediaKeys' on 'HTMLMediaElement': 1 argument required, but only 0 present.").Value()), nil
		}
		if !call.Arg(0).IsNull() {
			return c.rejectedPromise(c.realm().NewError(js.KindTypeError, "Failed to execute 'setMediaKeys' on 'HTMLMediaElement': parameter 1 is not of type 'MediaKeys'.").Value()), nil
		}
		return c.resolvedPromise(js.Undefined), nil
	})
	media.getter("sinkId", func(this js.Value) (js.Value, error) {
		return js.Str(c.media(c.thisElement(this)).sinkID), nil
	})
	media.method("setSinkId", func(call *js.Call) (js.Value, error) {
		m := c.media(c.thisElement(call.This()))
		if call.Len() < 1 {
			return c.rejectedPromise(c.realm().NewError(js.KindTypeError, "Failed to execute 'setSinkId' on 'HTMLMediaElement': 1 argument required, but only 0 present.").Value()), nil
		}
		id := call.String(0)
		if id != "" && id != "default" {
			return c.rejectedPromise(c.domExceptionValue("SecurityError", "No permission to use requested device")), nil
		}
		m.sinkID = id
		return c.resolvedPromise(js.Undefined), nil
	})
	for _, k := range []string{"webkitAudioDecodedByteCount", "webkitVideoDecodedByteCount"} {
		media.getter(k, func(this js.Value) (js.Value, error) {
			c.thisElement(this)
			return js.Int(0), nil
		})
	}
	c.defineHandlerProps(media.proto, []string{"encrypted", "waitingforkey"})

	c.reflectURL(video, "poster", "poster")
	for _, name := range []string{"webkitEnterFullscreen", "webkitEnterFullScreen"} {
		video.method(name, c.webkitRequestFullscreen)
	}
	for _, name := range []string{"webkitExitFullscreen", "webkitExitFullScreen"} {
		video.method(name, c.webkitExitFullscreen)
	}
	video.getter("webkitDisplayingFullscreen", func(this js.Value) (js.Value, error) {
		return js.Bool(c.thisElement(this) == c.fullscreenElement()), nil
	})
	video.getter("webkitSupportsFullscreen", func(this js.Value) (js.Value, error) {
		c.thisElement(this)
		return js.Bool(c.fullscreenEnabled()), nil
	})
	c.reflectULong(video, "width", "width", 0, false)
	c.reflectULong(video, "height", "height", 0, false)
	c.reflectBool(video, "playsInline", "playsinline")
	c.reflectBool(video, "disablePictureInPicture", "disablepictureinpicture")
	for _, k := range []string{"webkitDecodedFrameCount", "webkitDroppedFrameCount"} {
		video.getter(k, func(this js.Value) (js.Value, error) {
			c.thisElement(this)
			return js.Int(0), nil
		})
	}
	c.defineHandlerProps(video.proto, []string{"enterpictureinpicture", "leavepictureinpicture"})
	video.getter("videoWidth", func(this js.Value) (js.Value, error) {
		return js.Int(int64(c.media(c.thisElement(this)).videoW)), nil
	})
	video.getter("videoHeight", func(this js.Value) (js.Value, error) {
		return js.Int(int64(c.media(c.thisElement(this)).videoH)), nil
	})

	c.legacyFactory("Audio", audio.proto, func(call *js.Call) *html.Node {
		n := c.createHTMLElement("audio")
		setAttrRaw(n, "preload", "auto")
		if src := call.Arg(0); !src.IsUndefined() {
			setAttrRaw(n, "src", toStr(src))
			c.mediaLoad(n, false)
		}
		return n
	})

	tr := c.defineClass("TimeRanges", nil, nil)
	tr.getter("length", func(this js.Value) (js.Value, error) { return js.Int(int64(len(c.timeRanges(this)) / 2)), nil })
	for i, name := range []string{"start", "end"} {
		i := i
		tr.method(name, func(call *js.Call) (js.Value, error) {
			r := c.timeRanges(call.This())
			k := int64(toUint32(call.Arg(0)))
			if k >= int64(len(r)/2) {
				return js.Undefined, js.DOMException("IndexSizeError", "The index provided is greater than or equal to the number of ranges.")
			}
			return js.Number(r[2*k+int64(i)]), nil
		})
	}
}

// newTimeRanges creates a TimeRanges object; r holds start/end pairs.
func (c *Context) newTimeRanges(r []float64) js.Value {
	o := c.classes()["TimeRanges"].instance()
	hs := c.hstate()
	hs.timeRanges.Set(o, r)
	return o.Value()
}

func (c *Context) timeRanges(this js.Value) []float64 {
	o, _ := asObj(this)
	r, ok := c.hstate().timeRanges.Lookup(o)
	if !ok {
		c.throwType("Illegal invocation")
	}
	return r
}

// queueMediaEvent fires a simple event at a media element from a task.
func (c *Context) queueMediaEvent(n *html.Node, typ string) {
	c.queueTask(0, func() {
		c.fire(n, typ, false, false)
	})
}
