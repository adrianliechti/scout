package browser

// Media Source Extensions: MediaSource, SourceBuffer and SourceBufferList.
// A page builds a media element's resource from segments it fetches
// itself, as streaming players do (hls.js, dash.js, Shaka, YouTube's):
// fragmented MP4 (internal/codec/mp4), parsed into track buffers of coded
// frames by the coded frame processing algorithm. The element's ready
// state follows what is buffered at its position: it plays while the data
// lasts, and waits for more. Its host plays the frames (media_host.go).
//
// The interfaces exist where the browser plays media (Options.Video or
// Options.Audio).

import (
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/adrianliechti/scout/internal/codec/mp3"
	"github.com/adrianliechti/scout/internal/codec/mp4"
	"github.com/adrianliechti/scout/internal/codec/webm"
	"github.com/adrianliechti/scout/js"
)

// segmentParser parses a byte stream of segments: fragmented MP4
// (mp4.SegmentParser), WebM (webm.Parser) or MP3 frames (mp3.Parser).
type segmentParser interface {
	Append(data []byte) ([]*mp4.Init, []mp4.Frame, error)
	Reset()
}

// newSegmentParser returns the parser of a type's byte stream, and its
// container.
func newSegmentParser(typ string) (segmentParser, string) {
	mime, _, _ := parseMediaType(typ)
	switch {
	case strings.HasSuffix(mime, "/webm"):
		return &webm.Parser{}, "webm"
	case mime == "audio/mpeg" || mime == "audio/mp3":
		return &mp3.Parser{}, "mp3"
	}
	return &mp4.SegmentParser{}, "mp4"
}

// msObj is a MediaSource.
type msObj struct {
	c          *Context
	obj        *js.Object
	readyState string // closed, open, ended
	duration   float64
	buffers    []*sbObj // sourceBuffers
	active     []*sbObj // activeSourceBuffers
	list       *js.Object
	activeList *js.Object
	el         *mediaState // the element it is attached to
	file       bool        // a segmented file's (media_file.go)
	live       [2]float64  // the live seekable range (live[1] < live[0]: none)

	// mu guards the track buffers' frames, and ended, which the feed
	// reads from its goroutine
	mu    sync.Mutex
	ended bool
}

// sbObj is a SourceBuffer.
type sbObj struct {
	ms        *msObj
	obj       *js.Object
	typ       string
	parser    segmentParser
	container string // the byte stream's: mp4, webm
	updating  bool
	removed   bool
	op        int // operations queued: abort() cancels the one pending
	mode      string
	offset    float64 // timestampOffset
	winStart  float64
	winEnd    float64
	video     *trackBuffer
	audio     *trackBuffer
	formats   map[*mp4.Track]*msFormat
	inited    bool   // the first initialization segment received flag
	videoID   uint32 // the tracks of the initialization segments played
	audioID   uint32
	appends   int // appendBuffer() calls: the frames of the current one are not dependents to drop

	groupStart    float64
	groupStartSet bool
	groupEnd      float64
	size          int64 // bytes of the frames buffered
	limit         int64
}

// msFormat is the format of a track buffer's frames: an initialization
// segment's track.
type msFormat struct{ track MediaTrack }

// trackBuffer holds the coded frames of a track, in decode order, in its
// timescale (the first initialization segment's).
type trackBuffer struct {
	kind      mp4.Kind
	timescale uint32
	format    *msFormat
	frames    []msFrame
	maxEnd    int64 // the end of the latest frame presented
	maxDur    int64

	lastDTS, lastDur float64
	lastSet          bool
	highestEnd       float64
	highestSet       bool
	needRAP          bool
	cache            []float64 // buffered ranges, while not dirty
	dirty            bool
}

type msFrame struct {
	dts, pts int64
	dur      uint32
	sync     bool
	data     []byte
	format   *msFormat
	append   int
}

func (tb *trackBuffer) units(s float64) int64   { return int64(math.Round(s * float64(tb.timescale))) }
func (tb *trackBuffer) seconds(v int64) float64 { return float64(v) / float64(tb.timescale) }

// Chrome's buffer limits, by SourceBuffer.
const (
	msVideoLimit = 150 << 20
	msAudioLimit = 12 << 20
)

// mediaSourceEnabled reports whether the page has Media Source
// Extensions: where the browser plays media.
func (c *Context) mediaSourceEnabled() bool { return c.page != nil && c.playsMedia() }

func (c *Context) msState() (map[*js.Object]*msObj, map[*js.Object]*sbObj) {
	hs := c.hstate()
	if hs.mediaSources == nil {
		hs.mediaSources = map[*js.Object]*msObj{}
		hs.sourceBuffers = map[*js.Object]*sbObj{}
	}
	return hs.mediaSources, hs.sourceBuffers
}

func (c *Context) thisMS(this js.Value) *msObj {
	o, _ := asObj(this)
	mss, _ := c.msState()
	ms := mss[o]
	if ms == nil {
		c.throwType("Illegal invocation")
	}
	return ms
}

func (c *Context) thisSB(this js.Value) *sbObj {
	o, _ := asObj(this)
	_, sbs := c.msState()
	sb := sbs[o]
	if sb == nil {
		c.throwType("Illegal invocation")
	}
	return sb
}

// msTask queues a task, which does nothing once the document is gone.
func (c *Context) msTask(fn func()) {
	c.addTimer(newFn(c.realm, "", func(*js.Call) (js.Value, error) {
		if !c.disposed {
			fn()
		}
		return js.Undefined, nil
	}), 0, false, nil)
}

func newSourceBuffer(m *msObj, obj *js.Object, typ string) *sbObj {
	s := &sbObj{ms: m, obj: obj, typ: typ, mode: "segments", winEnd: math.Inf(1), formats: map[*mp4.Track]*msFormat{},
		limit: msAudioLimit}
	s.parser, s.container = newSegmentParser(typ)
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(typ)), "video/") {
		s.limit = msVideoLimit
	}
	return s
}

// msFire fires an event at a media source's object (none for a file's).
func (c *Context) msFire(o *js.Object, typ string) {
	if o == nil {
		return
	}
	c.msTask(func() { c.dispatchSimple(o.Value(), typ, false, false) })
}

func (c *Context) installMediaSource() {
	et := c.classes["EventTarget"]
	list := c.defineClass("SourceBufferList", et, nil)
	list.getter("length", func(this js.Value) (js.Value, error) {
		o, _ := asObj(this)
		for _, ms := range c.hstate().mediaSources {
			if ms.list == o {
				return js.Int(int64(len(ms.buffers))), nil
			}
			if ms.activeList == o {
				return js.Int(int64(len(ms.active))), nil
			}
		}
		c.throwType("Illegal invocation")
		return js.Undefined, nil
	})
	c.defineHandlerProps(list.proto, []string{"addsourcebuffer", "removesourcebuffer"})

	sb := c.defineClass("SourceBuffer", et, nil)
	sb.accessor("mode", func(this js.Value) (js.Value, error) { return js.Str(c.thisSB(this).mode), nil },
		func(this js.Value, v js.Value) error { return c.sbSetMode(c.thisSB(this), toStr(v)) })
	sb.getter("updating", func(this js.Value) (js.Value, error) { return js.Bool(c.thisSB(this).updating), nil })
	sb.getter("buffered", func(this js.Value) (js.Value, error) {
		s := c.thisSB(this)
		if s.removed {
			return js.Undefined, js.DOMException("InvalidStateError", "Failed to read the 'buffered' property from 'SourceBuffer': This SourceBuffer has been removed from the parent media source.")
		}
		return c.newTimeRanges(s.buffered()), nil
	})
	sb.accessor("timestampOffset", func(this js.Value) (js.Value, error) { return js.Number(c.thisSB(this).offset), nil },
		func(this js.Value, v js.Value) error {
			s := c.thisSB(this)
			if err := c.sbCheck(s, "set the 'timestampOffset' property on"); err != nil {
				return err
			}
			c.msReopen(s.ms)
			s.offset = c.finiteDouble(v)
			if s.mode == "sequence" {
				s.groupStart, s.groupStartSet = s.offset, true
			}
			return nil
		})
	sb.accessor("appendWindowStart", func(this js.Value) (js.Value, error) { return js.Number(c.thisSB(this).winStart), nil },
		func(this js.Value, v js.Value) error {
			s := c.thisSB(this)
			if err := c.sbCheck(s, "set the 'appendWindowStart' property on"); err != nil {
				return err
			}
			f := c.finiteDouble(v)
			if f < 0 || f >= s.winEnd {
				return js.TypeError("Failed to set the 'appendWindowStart' property on 'SourceBuffer': The value provided (%v) is outside the range [0, %v).", f, s.winEnd)
			}
			s.winStart = f
			return nil
		})
	sb.accessor("appendWindowEnd", func(this js.Value) (js.Value, error) { return js.Number(c.thisSB(this).winEnd), nil },
		func(this js.Value, v js.Value) error {
			s := c.thisSB(this)
			if err := c.sbCheck(s, "set the 'appendWindowEnd' property on"); err != nil {
				return err
			}
			f := toNum(v)
			if math.IsNaN(f) || f <= s.winStart {
				return js.TypeError("Failed to set the 'appendWindowEnd' property on 'SourceBuffer': The value provided (%v) is less than or equal to the minimum value (%v).", f, s.winStart)
			}
			s.winEnd = f
			return nil
		})
	c.defineHandlerProps(sb.proto, []string{"updatestart", "update", "updateend", "error", "abort"})
	sb.method("appendBuffer", func(call *js.Call) (js.Value, error) {
		s := c.thisSB(call.This())
		if call.Len() < 1 {
			return js.Undefined, js.TypeError("Failed to execute 'appendBuffer' on 'SourceBuffer': 1 argument required, but only 0 present.")
		}
		o, ok := asObj(call.Arg(0))
		var data []byte
		if ok {
			data, ok = o.Bytes()
		}
		if !ok {
			return js.Undefined, js.TypeError("Failed to execute 'appendBuffer' on 'SourceBuffer': The provided value is not of type '(ArrayBuffer or ArrayBufferView)'.")
		}
		return js.Undefined, c.sbAppend(s, append([]byte(nil), data...))
	})
	sb.method("abort", func(call *js.Call) (js.Value, error) { return js.Undefined, c.sbAbort(c.thisSB(call.This())) })
	sb.method("changeType", func(call *js.Call) (js.Value, error) {
		s := c.thisSB(call.This())
		t := call.String(0)
		if t == "" {
			return js.Undefined, js.TypeError("Failed to execute 'changeType' on 'SourceBuffer': The type provided is empty.")
		}
		if err := c.sbCheck(s, "execute 'changeType' on"); err != nil {
			return js.Undefined, err
		}
		if !c.msSupports(t) {
			return js.Undefined, js.DOMException("NotSupportedError", "Failed to execute 'changeType' on 'SourceBuffer': Changing to the type provided ('"+t+"') is not supported.")
		}
		c.msReopen(s.ms)
		s.parser, s.container = newSegmentParser(t)
		s.typ = t
		if s.mode == "sequence" {
			s.groupStart, s.groupStartSet = s.groupEnd, true
		}
		return js.Undefined, nil
	})
	sb.method("remove", func(call *js.Call) (js.Value, error) {
		s := c.thisSB(call.This())
		return js.Undefined, c.sbRemove(s, toNum(call.Arg(0)), toNum(call.Arg(1)))
	})

	ms := c.defineClass("MediaSource", et, func(call *js.Call, this *js.Object) (*js.Object, error) {
		mss, _ := c.msState()
		m := &msObj{c: c, obj: this, readyState: "closed", duration: math.NaN(), live: [2]float64{0, -1}}
		m.list, m.activeList = list.instance(), list.instance()
		mss[this] = m
		return nil, nil
	})
	ms.getter("sourceBuffers", func(this js.Value) (js.Value, error) { return c.thisMS(this).list.Value(), nil })
	ms.getter("activeSourceBuffers", func(this js.Value) (js.Value, error) { return c.thisMS(this).activeList.Value(), nil })
	ms.accessor("duration", func(this js.Value) (js.Value, error) { return js.Number(c.thisMS(this).duration), nil },
		func(this js.Value, v js.Value) error { return c.msSetDuration(c.thisMS(this), toNum(v)) })
	c.defineHandlerProps(ms.proto, []string{"sourceopen", "sourceended", "sourceclose"})
	ms.getter("readyState", func(this js.Value) (js.Value, error) { return js.Str(c.thisMS(this).readyState), nil })
	ms.method("addSourceBuffer", func(call *js.Call) (js.Value, error) {
		m := c.thisMS(call.This())
		t := call.String(0)
		const what = "Failed to execute 'addSourceBuffer' on 'MediaSource': "
		switch {
		case t == "":
			return js.Undefined, js.TypeError(what + "The type provided is empty.")
		case !c.msSupports(t):
			return js.Undefined, js.DOMException("NotSupportedError", what+"The type provided ('"+t+"') is unsupported.")
		case m.readyState != "open":
			return js.Undefined, js.DOMException("InvalidStateError", what+"The MediaSource's readyState is not 'open'.")
		}
		s := newSourceBuffer(m, sb.instance(), t)
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(t)), "video/") {
			s.limit = msVideoLimit
		}
		_, sbs := c.msState()
		sbs[s.obj] = s
		m.buffers = append(m.buffers, s)
		c.msSyncList(m.list, m.buffers)
		c.msFire(m.list, "addsourcebuffer")
		return s.obj.Value(), nil
	})
	ms.method("removeSourceBuffer", func(call *js.Call) (js.Value, error) {
		m := c.thisMS(call.This())
		o, _ := asObj(call.Arg(0))
		_, sbs := c.msState()
		s := sbs[o]
		if s == nil {
			return js.Undefined, js.TypeError("Failed to execute 'removeSourceBuffer' on 'MediaSource': parameter 1 is not of type 'SourceBuffer'.")
		}
		i := indexOf(m.buffers, s)
		if i < 0 {
			return js.Undefined, js.DOMException("NotFoundError", "Failed to execute 'removeSourceBuffer' on 'MediaSource': The SourceBuffer provided is not contained in this MediaSource.")
		}
		c.msRemoveBuffer(m, s)
		return js.Undefined, nil
	})
	ms.method("endOfStream", func(call *js.Call) (js.Value, error) {
		m := c.thisMS(call.This())
		const what = "Failed to execute 'endOfStream' on 'MediaSource': "
		reason := ""
		if a := call.Arg(0); !a.IsUndefined() {
			reason = toStr(a)
			if reason != "network" && reason != "decode" {
				return js.Undefined, js.TypeError(what+"The provided value '%s' is not a valid enum value of type EndOfStreamError.", reason)
			}
		}
		if m.readyState != "open" {
			return js.Undefined, js.DOMException("InvalidStateError", what+"The MediaSource's readyState is not 'open'.")
		}
		for _, s := range m.buffers {
			if s.updating {
				return js.Undefined, js.DOMException("InvalidStateError", what+"The 'updating' attribute is true on one or more of this MediaSource's SourceBuffers.")
			}
		}
		c.msEndOfStream(m, reason)
		return js.Undefined, nil
	})
	ms.method("setLiveSeekableRange", func(call *js.Call) (js.Value, error) {
		m := c.thisMS(call.This())
		const what = "Failed to execute 'setLiveSeekableRange' on 'MediaSource': "
		if m.readyState != "open" {
			return js.Undefined, js.DOMException("InvalidStateError", what+"The MediaSource's readyState is not 'open'.")
		}
		start, end := toNum(call.Arg(0)), toNum(call.Arg(1))
		if start < 0 || start > end || math.IsNaN(start) || math.IsNaN(end) {
			return js.Undefined, js.TypeError(what + "The start provided is outside the range [0, end].")
		}
		m.live = [2]float64{start, end}
		return js.Undefined, nil
	})
	ms.method("clearLiveSeekableRange", func(call *js.Call) (js.Value, error) {
		m := c.thisMS(call.This())
		if m.readyState != "open" {
			return js.Undefined, js.DOMException("InvalidStateError", "Failed to execute 'clearLiveSeekableRange' on 'MediaSource': The MediaSource's readyState is not 'open'.")
		}
		m.live = [2]float64{0, -1}
		return js.Undefined, nil
	})
	ms.staticMethod("isTypeSupported", 1, func(call *js.Call) (js.Value, error) {
		if call.Len() < 1 {
			return js.Undefined, js.TypeError("Failed to execute 'isTypeSupported' on 'MediaSource': 1 argument required, but only 0 present.")
		}
		return js.Bool(c.msSupports(call.String(0))), nil
	})
	ms.static("canConstructInDedicatedWorker", false) // (no media sources in workers)
}

func indexOf(l []*sbObj, s *sbObj) int {
	for i, x := range l {
		if x == s {
			return i
		}
	}
	return -1
}

// msSyncList makes a SourceBufferList's indexed properties its buffers.
func (c *Context) msSyncList(list *js.Object, buffers []*sbObj) {
	if list == nil {
		return
	}
	for i := len(buffers); ; i++ {
		k := itoa(i)
		if v, _ := list.Get(k); v.IsUndefined() {
			break
		}
		_ = list.Delete(k)
	}
	for i, s := range buffers {
		_ = defineData(list, itoa(i), s.obj.Value(), false, true, true)
	}
}

// msSupports answers isTypeSupported: a type of a byte stream scout
// parses (fragmented MP4, WebM) that the browser plays.
func (c *Context) msSupports(typ string) bool {
	mime, _, _ := parseMediaType(typ)
	switch mime {
	case "video/mp4", "audio/mp4", "video/webm", "audio/webm":
		return c.canPlayType(typ) != ""
	}
	return false
}

// sbCheck runs the checks of the members that change a SourceBuffer.
func (c *Context) sbCheck(s *sbObj, what string) error {
	if s.removed {
		return js.DOMException("InvalidStateError", "Failed to "+what+" 'SourceBuffer': This SourceBuffer has been removed from the parent media source.")
	}
	if s.updating {
		return js.DOMException("InvalidStateError", "Failed to "+what+" 'SourceBuffer': This SourceBuffer is still processing an 'appendBuffer' or 'remove' operation.")
	}
	return nil
}

// msReopen: a change to an ended media source opens it again.
func (c *Context) msReopen(m *msObj) {
	if m.readyState == "ended" {
		m.readyState = "open"
		m.mu.Lock()
		m.ended = false
		m.mu.Unlock()
		c.msFire(m.obj, "sourceopen")
	}
}

func (c *Context) sbSetMode(s *sbObj, mode string) error {
	if mode != "segments" && mode != "sequence" {
		return nil // (an invalid enum value is ignored)
	}
	if err := c.sbCheck(s, "set the 'mode' property on"); err != nil {
		return err
	}
	c.msReopen(s.ms)
	s.mode = mode
	if mode == "sequence" {
		s.groupStart, s.groupStartSet = s.groupEnd, true
	}
	return nil
}

// ---------------------------------------------------------------------------
// Attachment

// msForURL returns the media source an object URL names.
func (c *Context) msForURL(u string) *msObj {
	return c.hstate().msURLs[u]
}

// msAttach attaches a media source to an element, for its resource.
func (c *Context) msAttach(m *mediaState, ms *msObj, src string) {
	if ms.readyState != "closed" || ms.el != nil {
		c.mediaFailed(m, false)
		return
	}
	ms.el, m.ms = m, ms
	ms.readyState = "open"
	m.currentSrc = src
	m.networkState = networkLoading
	c.mediaUndelay(m) // (the page appends when it likes)
	c.msFire(ms.obj, "sourceopen")
}

// msDetach detaches a media source from its element (a new load).
func (c *Context) msDetach(ms *msObj) {
	if ms.el != nil {
		ms.el.ms = nil
		ms.el = nil
	}
	ms.readyState = "closed"
	ms.duration = math.NaN()
	for len(ms.buffers) > 0 {
		c.msRemoveBuffer(ms, ms.buffers[len(ms.buffers)-1])
	}
	c.msFire(ms.obj, "sourceclose")
}

func (c *Context) msRemoveBuffer(m *msObj, s *sbObj) {
	if s.updating {
		s.op++
		s.updating = false
		c.msFire(s.obj, "abort")
		c.msFire(s.obj, "updateend")
	}
	if i := indexOf(m.active, s); i >= 0 {
		m.active = append(m.active[:i:i], m.active[i+1:]...)
		c.msSyncList(m.activeList, m.active)
		c.msFire(m.activeList, "removesourcebuffer")
	}
	if i := indexOf(m.buffers, s); i >= 0 {
		m.buffers = append(m.buffers[:i:i], m.buffers[i+1:]...)
		c.msSyncList(m.list, m.buffers)
		c.msFire(m.list, "removesourcebuffer")
	}
	m.mu.Lock()
	s.video, s.audio = nil, nil
	m.mu.Unlock()
	s.removed = true
}

// ---------------------------------------------------------------------------
// Appending and removing

func (c *Context) sbAppend(s *sbObj, data []byte) error {
	if err := c.sbCheck(s, "execute 'appendBuffer' on"); err != nil {
		return err
	}
	m := s.ms
	if el := m.el; el != nil && el.errCode != 0 {
		return js.DOMException("InvalidStateError", "Failed to execute 'appendBuffer' on 'SourceBuffer': The HTMLMediaElement.error attribute is not null.")
	}
	c.msReopen(m)
	if s.size+int64(len(data)) > s.limit {
		c.sbEvict(s, int64(len(data)))
		if s.size+int64(len(data)) > s.limit {
			return js.DOMException("QuotaExceededError", "Failed to execute 'appendBuffer' on 'SourceBuffer': The SourceBuffer is full, and cannot free space to append additional buffers.")
		}
	}
	s.updating = true
	s.op++
	op := s.op
	c.msFire(s.obj, "updatestart")
	c.msTask(func() {
		if s.op != op || s.removed {
			return
		}
		s.appends++
		inits, frames, err := s.parser.Append(data)
		for _, in := range inits {
			if err == nil {
				err = c.sbInit(s, in)
			}
		}
		if err != nil {
			c.sbAppendError(s)
			return
		}
		c.sbProcess(s, frames)
		s.updating = false
		c.dispatchSimple(s.obj.Value(), "update", false, false)
		c.dispatchSimple(s.obj.Value(), "updateend", false, false)
		c.msChanged(m)
	})
	return nil
}

// sbAppendError runs the append error algorithm: a decode error.
func (c *Context) sbAppendError(s *sbObj) {
	s.parser.Reset()
	s.updating = false
	c.dispatchSimple(s.obj.Value(), "error", false, false)
	c.dispatchSimple(s.obj.Value(), "updateend", false, false)
	if s.ms.readyState == "open" {
		c.msEndOfStream(s.ms, "decode")
	}
}

func (c *Context) sbAbort(s *sbObj) error {
	const what = "Failed to execute 'abort' on 'SourceBuffer': "
	if s.removed {
		return js.DOMException("InvalidStateError", what+"This SourceBuffer has been removed from the parent media source.")
	}
	if s.ms.readyState != "open" {
		return js.DOMException("InvalidStateError", what+"The MediaSource's readyState is not 'open'.")
	}
	if s.updating {
		s.op++
		s.updating = false
		c.msFire(s.obj, "abort")
		c.msFire(s.obj, "updateend")
	}
	s.parser.Reset()
	s.winStart, s.winEnd = 0, math.Inf(1)
	return nil
}

func (c *Context) sbRemove(s *sbObj, start, end float64) error {
	const what = "Failed to execute 'remove' on 'SourceBuffer': "
	m := s.ms
	switch {
	case s.removed:
		return js.DOMException("InvalidStateError", what+"This SourceBuffer has been removed from the parent media source.")
	case s.updating:
		return js.DOMException("InvalidStateError", what+"This SourceBuffer is still processing an 'appendBuffer' or 'remove' operation.")
	case math.IsNaN(m.duration) || start < 0 || start > m.duration || math.IsNaN(start):
		return js.TypeError(what+"The start provided (%v) is outside the range (0, %v).", start, m.duration)
	case end <= start || math.IsNaN(end):
		return js.TypeError(what+"The end value provided (%v) must be greater than the start value provided (%v).", end, start)
	}
	c.msReopen(m)
	s.updating = true
	s.op++
	op := s.op
	c.msFire(s.obj, "updatestart")
	c.msTask(func() {
		if s.op != op || s.removed {
			return
		}
		m.mu.Lock()
		for _, tb := range s.tracks() {
			lo, hi := tb.units(start), tb.units(end)
			tb.remove(func(f *msFrame) bool { return f.pts >= lo && f.pts < hi }, -1)
		}
		s.recount()
		m.mu.Unlock()
		s.updating = false
		c.dispatchSimple(s.obj.Value(), "update", false, false)
		c.dispatchSimple(s.obj.Value(), "updateend", false, false)
		c.msChanged(m)
	})
	return nil
}

// sbEvict runs the coded frame eviction algorithm: it frees the frames
// played already, a group of pictures at a time, keeping a second before
// the position.
func (c *Context) sbEvict(s *sbObj, need int64) {
	pos := 0.0
	if el := s.ms.el; el != nil {
		pos = el.position()
	}
	s.ms.mu.Lock()
	defer s.ms.mu.Unlock()
	for _, tb := range s.tracks() {
		keep := tb.units(pos - 1)
		cut := int64(math.MinInt64)
		for _, f := range tb.frames {
			if f.sync && f.pts <= keep {
				cut = f.dts
			}
		}
		if cut != math.MinInt64 {
			tb.remove(func(f *msFrame) bool { return f.dts < cut }, -1)
		}
	}
	s.recount()
}

func (s *sbObj) tracks() []*trackBuffer {
	var out []*trackBuffer
	if s.video != nil {
		out = append(out, s.video)
	}
	if s.audio != nil {
		out = append(out, s.audio)
	}
	return out
}

func (s *sbObj) recount() {
	s.size = 0
	for _, tb := range s.tracks() {
		for _, f := range tb.frames {
			s.size += int64(len(f.data))
		}
	}
}

// sbInit runs the initialization segment received algorithm.
func (c *Context) sbInit(s *sbObj, in *mp4.Init) error {
	m := s.ms
	if math.IsNaN(m.duration) {
		d := in.Duration
		if d <= 0 {
			d = math.Inf(1)
		}
		c.msDurationChange(m, d)
	}
	var video, audio *mp4.Track
	for _, t := range in.Tracks {
		switch {
		case !c.playsCodec(s.container, t.Codec):
		case t.Kind == mp4.Video && video == nil:
			video = t
		case t.Kind == mp4.Audio && audio == nil:
			audio = t
		}
	}
	if video == nil && audio == nil {
		return mp4.ErrNoTracks
	}
	m.mu.Lock()
	for _, x := range []struct {
		t  *mp4.Track
		tb **trackBuffer
	}{{video, &s.video}, {audio, &s.audio}} {
		if x.t == nil {
			continue
		}
		if *x.tb == nil {
			if s.inited {
				continue // (a track the first initialization segment didn't have)
			}
			*x.tb = &trackBuffer{kind: x.t.Kind, timescale: x.t.Timescale, dirty: true}
		}
		tb := *x.tb
		tb.format = s.format(x.t, tb)
		tb.needRAP = true
		if x.t.Kind == mp4.Video {
			s.videoID = x.t.ID
		} else {
			s.audioID = x.t.ID
		}
	}
	m.mu.Unlock()
	if !s.inited {
		s.inited = true
		if indexOf(m.active, s) < 0 {
			m.active = append(m.active, s)
			c.msSyncList(m.activeList, m.active)
			c.msFire(m.activeList, "addsourcebuffer")
		}
	}
	if el := m.el; el != nil && s.video != nil && video != nil {
		if el.videoW != video.Width || el.videoH != video.Height {
			resized := el.videoW != 0
			el.videoW, el.videoH = video.Width, video.Height
			c.lyImageChanged(el.n)
			if resized {
				c.mediaFire(el, "resize")
			}
		}
	}
	return nil
}

// format returns the format of a track's frames (the track buffer's
// timescale).
func (s *sbObj) format(t *mp4.Track, tb *trackBuffer) *msFormat {
	f := &msFormat{track: mediaTrackOf(t)}
	f.track.Timescale = tb.timescale // (the frames' times are the track buffer's)
	s.formats[t] = f
	return f
}

// sbProcess runs the coded frame processing algorithm on the frames of an
// append.
func (c *Context) sbProcess(s *sbObj, frames []mp4.Frame) {
	m := s.ms
	m.mu.Lock()
	for _, fr := range frames {
		var tb *trackBuffer
		switch fr.Track.Kind {
		case mp4.Video:
			tb = s.video
		case mp4.Audio:
			tb = s.audio
		}
		if tb == nil || fr.Track.ID != map[mp4.Kind]uint32{mp4.Video: s.videoID, mp4.Audio: s.audioID}[fr.Track.Kind] {
			continue
		}
		format := s.formats[fr.Track]
		if format == nil {
			// (a track a key frame described anew: a VP9 stream's)
			format = s.format(fr.Track, tb)
		}
		ts := float64(fr.Track.Timescale)
		var pts, dts, dur float64
		for {
			pts, dts, dur = float64(fr.PTS)/ts, float64(fr.DTS)/ts, float64(fr.Duration)/ts
			if s.mode == "sequence" && s.groupStartSet {
				s.offset = s.groupStart - pts
				s.groupEnd = s.groupStart
				for _, t := range s.tracks() {
					t.needRAP = true
				}
				s.groupStartSet = false
			}
			pts += s.offset
			dts += s.offset
			if tb.lastSet && (dts < tb.lastDTS || dts-tb.lastDTS > 2*tb.lastDur) {
				// a discontinuity: a new coded frame group
				if s.mode == "segments" {
					s.groupEnd = pts
				} else {
					s.groupStart, s.groupStartSet = s.groupEnd, true
				}
				for _, t := range s.tracks() {
					t.lastSet, t.highestSet, t.needRAP = false, false, true
				}
				continue
			}
			break
		}
		end := pts + dur
		if pts < s.winStart || end > s.winEnd {
			tb.needRAP = true
			continue
		}
		if tb.needRAP {
			if !fr.Sync {
				continue
			}
			tb.needRAP = false
		}
		// remove the frames this one overlaps, and those that depend on them
		lo, hi := tb.units(pts), tb.units(end)
		if !tb.highestSet {
			if lo < tb.maxEnd {
				tb.remove(func(f *msFrame) bool { return f.pts >= lo && f.pts < hi }, s.appends)
			}
		} else if tb.highestEnd <= pts {
			if hl := tb.units(tb.highestEnd); lo < tb.maxEnd || hl < tb.maxEnd {
				tb.remove(func(f *msFrame) bool { return f.pts >= hl && f.pts < hi }, s.appends)
			}
		}
		tb.insert(msFrame{dts: tb.units(dts), pts: lo, dur: uint32(max(1, tb.units(end)-lo)), sync: fr.Sync, data: fr.Data,
			format: format, append: s.appends})
		tb.lastDTS, tb.lastDur, tb.lastSet = dts, dur, true
		if !tb.highestSet || end > tb.highestEnd {
			tb.highestEnd, tb.highestSet = end, true
		}
		s.groupEnd = max(s.groupEnd, end)
	}
	s.recount()
	m.mu.Unlock()
	if end := s.groupEnd; !math.IsNaN(m.duration) && end > m.duration {
		c.msDurationChange(m, end)
	}
}

// insert adds a frame in decode order.
func (tb *trackBuffer) insert(f msFrame) {
	i := len(tb.frames)
	if i > 0 && tb.frames[i-1].dts > f.dts {
		i = sort.Search(len(tb.frames), func(k int) bool { return tb.frames[k].dts > f.dts })
	}
	tb.frames = append(tb.frames, msFrame{})
	copy(tb.frames[i+1:], tb.frames[i:])
	tb.frames[i] = f
	tb.maxEnd = max(tb.maxEnd, f.pts+int64(f.dur))
	tb.maxDur = max(tb.maxDur, int64(f.dur))
	tb.dirty = true
}

// remove removes the frames drop selects, and those that depend on them:
// the frames after each in decode order up to the next sync frame (but
// those of append keep, the append in progress's).
func (tb *trackBuffer) remove(drop func(*msFrame) bool, keep int) {
	out := tb.frames[:0]
	dropping, removed := false, false
	for i := range tb.frames {
		f := tb.frames[i]
		switch {
		case drop(&f):
			dropping, removed = true, true
			continue
		case dropping && !f.sync && f.append != keep:
			continue
		}
		dropping = false
		out = append(out, f)
	}
	if !removed {
		return
	}
	clear(tb.frames[len(out):])
	tb.frames = out
	tb.maxEnd = 0
	for _, f := range out {
		tb.maxEnd = max(tb.maxEnd, f.pts+int64(f.dur))
	}
	tb.dirty = true
}

// ranges returns the presentation intervals of the frames, merged where
// they are less than two frames apart (seconds, start and end pairs).
func (tb *trackBuffer) ranges() []float64 {
	if !tb.dirty {
		return tb.cache
	}
	iv := make([][2]int64, len(tb.frames))
	for i, f := range tb.frames {
		iv[i] = [2]int64{f.pts, f.pts + int64(f.dur)}
	}
	sort.Slice(iv, func(a, b int) bool { return iv[a][0] < iv[b][0] })
	gap := 2 * tb.maxDur
	var out []float64
	var cur [2]int64
	for i, v := range iv {
		if i > 0 && v[0] <= cur[1]+gap {
			cur[1] = max(cur[1], v[1])
			continue
		}
		if i > 0 {
			out = append(out, tb.seconds(cur[0]), tb.seconds(cur[1]))
		}
		cur = v
	}
	if len(iv) > 0 {
		out = append(out, tb.seconds(cur[0]), tb.seconds(cur[1]))
	}
	tb.cache, tb.dirty = out, false
	return out
}

// intersect intersects two lists of ranges.
func intersect(a, b []float64) []float64 {
	var out []float64
	for i, j := 0, 0; i < len(a) && j < len(b); {
		s, e := math.Max(a[i], b[j]), math.Min(a[i+1], b[j+1])
		if s < e {
			out = append(out, s, e)
		}
		if a[i+1] < b[j+1] {
			i += 2
		} else {
			j += 2
		}
	}
	return out
}

// buffered is the SourceBuffer's buffered ranges: those of all its tracks.
func (s *sbObj) buffered() []float64 {
	s.ms.mu.Lock()
	defer s.ms.mu.Unlock()
	return s.bufferedLocked()
}

func (s *sbObj) bufferedLocked() []float64 { return s.rangesTo(s.highestEnd()) }

// rangesTo returns the ranges of all the SourceBuffer's tracks; once the
// stream ended, the last reaches end (the highest end time).
func (s *sbObj) rangesTo(end float64) []float64 {
	var out []float64
	for i, tb := range s.tracks() {
		if i == 0 {
			out = tb.ranges()
		} else {
			out = intersect(out, tb.ranges())
		}
	}
	if s.ms.ended && len(out) > 0 {
		out = append([]float64(nil), out...)
		out[len(out)-1] = math.Max(out[len(out)-1], end)
	}
	return out
}

func (s *sbObj) highestEnd() float64 {
	h := 0.0
	for _, tb := range s.tracks() {
		if n := len(tb.frames); n > 0 {
			h = math.Max(h, tb.seconds(tb.maxEnd))
		}
	}
	return h
}

// msBuffered is the element's buffered ranges: those of all the active
// source buffers.
func (c *Context) msBuffered(m *msObj) []float64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	highest := 0.0 // (of all the active source buffers)
	for _, s := range m.active {
		highest = math.Max(highest, s.highestEnd())
	}
	var out []float64
	for i, s := range m.active {
		r := s.rangesTo(highest)
		if i == 0 {
			out = r
		} else {
			out = intersect(out, r)
		}
	}
	if m.file && len(out) > 0 && out[0] > 0 && out[0] < 1 {
		// a file plays from 0, where its first frames are a little later
		out = append([]float64(nil), out...)
		out[0] = 0
	}
	return out
}

// msDurationChange runs the duration change algorithm.
func (c *Context) msDurationChange(m *msObj, d float64) {
	if m.duration == d {
		return
	}
	m.duration = d
	if el := m.el; el != nil {
		el.duration = d
		c.mediaFire(el, "durationchange")
		c.mediaClock(el)
	}
}

func (c *Context) msSetDuration(m *msObj, d float64) error {
	const what = "Failed to set the 'duration' property on 'MediaSource': "
	switch {
	case math.IsNaN(d):
		return js.TypeError(what + "The value provided is NaN.")
	case d < 0:
		return js.TypeError(what+"The value provided (%v) is negative.", d)
	case m.readyState != "open":
		return js.DOMException("InvalidStateError", what+"The MediaSource's readyState is not 'open'.")
	}
	h := 0.0
	m.mu.Lock()
	for _, s := range m.buffers {
		if s.updating {
			m.mu.Unlock()
			return js.DOMException("InvalidStateError", what+"The 'updating' attribute is true on one or more of this MediaSource's SourceBuffers.")
		}
		for _, tb := range s.tracks() {
			for _, f := range tb.frames {
				h = math.Max(h, tb.seconds(f.pts))
			}
		}
	}
	m.mu.Unlock()
	if d < h {
		return js.DOMException("InvalidStateError", what+"Setting duration below highest presentation timestamp of any buffered coded frames is disallowed. Instead, first do asynchronous remove("+js.Number(d).String()+", "+js.Number(h).String()+") on all sourceBuffers, where previous duration was "+js.Number(m.duration).String()+".")
	}
	c.msDurationChange(m, d)
	return nil
}

// msEndOfStream runs the end of stream algorithm.
func (c *Context) msEndOfStream(m *msObj, reason string) {
	for _, s := range m.buffers {
		// the frames a parser holds for their durations
		if f, ok := s.parser.(interface{ Flush() []mp4.Frame }); ok && reason == "" {
			c.sbProcess(s, f.Flush())
		}
	}
	m.readyState = "ended"
	m.mu.Lock()
	m.ended = true
	m.mu.Unlock()
	c.msFire(m.obj, "sourceended")
	el := m.el
	switch reason {
	case "":
		h := 0.0
		for _, s := range m.buffers {
			h = math.Max(h, s.highestEnd())
		}
		c.msDurationChange(m, h)
		if el != nil {
			el.networkState = networkIdle
		}
	case "network", "decode":
		if el == nil {
			break
		}
		if el.readyState == haveNothing {
			c.mediaFailed(el, false)
			break
		}
		code, msg := 2, "PIPELINE_ERROR_NETWORK"
		if reason == "decode" {
			code, msg = 3, "PIPELINE_ERROR_DECODE: the media source's data could not be decoded"
		}
		el.errCode, el.errMsg, el.errMade = code, msg, false
		c.mediaFire(el, "error")
	}
	c.msChanged(m)
}

// msChanged: the buffered media changed; the element's ready state
// follows, and its host gets the new frames.
func (c *Context) msChanged(m *msObj) {
	el := m.el
	if el == nil {
		return
	}
	if el.feed != nil {
		el.feed.signal()
	}
	c.msUpdateReadyState(el)
	c.mediaControlsChanged(el) // (what is buffered)
}

// ---------------------------------------------------------------------------
// The element

// msUpdateReadyState sets the element's ready state from what is buffered
// at its position.
func (c *Context) msUpdateReadyState(el *mediaState) {
	m := el.ms
	if m == nil {
		return
	}
	rs := haveNothing
	ready := len(m.buffers) > 0
	for _, s := range m.buffers {
		ready = ready && s.inited
	}
	if ready || el.readyState > haveNothing {
		rs = haveMetadata
		r := c.msBuffered(m)
		// the clock stops where the data it runs on ends
		el.limit = el.pos
		for i := 0; i+1 < len(r); i += 2 {
			if el.pos >= r[i] && el.pos <= r[i+1] {
				el.limit = r[i+1]
				if m.readyState == "ended" && r[i+1] >= m.duration-1e-6 {
					el.limit = math.Inf(1)
				}
			}
		}
		pos := el.position()
		for i := 0; i+1 < len(r); i += 2 {
			if pos >= r[i] && pos <= r[i+1] {
				ahead := r[i+1] - pos
				switch {
				case m.readyState == "ended" && r[i+1] >= m.duration-1e-6, ahead >= 3:
					rs = haveEnoughData
				case ahead > 1e-3:
					rs = haveFutureData
				default:
					rs = haveCurrentData
				}
				break
			}
		}
		if m.readyState == "ended" && pos >= m.duration && len(r) > 0 {
			rs = haveEnoughData // (at the end)
		}
	}
	c.msSetReadyState(el, rs)
}

// msSetReadyState moves the element to a ready state, with the events of
// each step.
func (c *Context) msSetReadyState(el *mediaState, rs int) {
	old := el.readyState
	if rs == old {
		if el.seeking && rs >= haveCurrentData {
			c.msSeeked(el)
		}
		return
	}
	el.readyState = rs
	if old == haveNothing {
		if el.videoW > 0 {
			c.mediaFire(el, "resize")
		}
		c.mediaFire(el, "loadedmetadata")
		if host := c.page.mediaHostOf(); host != nil && el.feed == nil {
			if f := c.newSourceFeed(el, host, m2tracks(el.ms)); f != nil {
				el.feed = f
				f.start(el.position(), nil)
				c.mediaShown(el)
			}
		}
	}
	if old < haveCurrentData && rs >= haveCurrentData && !el.hadData {
		el.hadData = true
		c.mediaUndelay(el) // (a file's: the document's load event waited)
		c.mediaFire(el, "loadeddata")
		c.mediaShown(el)
	}
	if old >= haveFutureData && rs < haveFutureData && !el.paused && !el.seeking && !el.endedPlayback() {
		c.mediaFire(el, "timeupdate")
		c.mediaFire(el, "waiting")
	}
	if old < haveFutureData && rs >= haveFutureData {
		c.mediaFire(el, "canplay")
		if !el.paused {
			c.mediaNotifyPlaying(el)
		}
	}
	if rs == haveEnoughData && old < haveEnoughData {
		c.mediaFire(el, "canplaythrough")
		if el.autoplaying && el.paused && hasAttr(el.n, "autoplay") {
			el.paused, el.autoplaying = false, false
			c.mediaHidePoster(el)
			c.mediaFire(el, "play")
			c.mediaNotifyPlaying(el)
		}
	}
	if el.seeking && rs >= haveCurrentData {
		c.msSeeked(el)
	}
	c.mediaClock(el)
}

// msSeeked completes a seek whose position the source buffers have.
func (c *Context) msSeeked(el *mediaState) {
	sg := el.seekGen
	c.mediaTask(el, func() { c.mediaSeeked(el, sg) })
}

// msRangeEnd returns the end of the buffered range at the element's
// position, unless it is the end of the stream.
func (c *Context) msRangeEnd(el *mediaState) (float64, bool) {
	m := el.ms
	pos := el.position()
	r := c.msBuffered(m)
	for i := 0; i+1 < len(r); i += 2 {
		if pos >= r[i] && pos < r[i+1] {
			if m.readyState == "ended" && r[i+1] >= m.duration-1e-6 {
				return 0, false
			}
			return r[i+1], true
		}
	}
	return 0, false
}

// m2tracks returns the track buffers the element plays: the first video
// and the first audio track of its active source buffers.
func m2tracks(m *msObj) []*trackBuffer {
	var video, audio *trackBuffer
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range m.active {
		if video == nil {
			video = s.video
		}
		if audio == nil {
			audio = s.audio
		}
	}
	var out []*trackBuffer
	if video != nil {
		out = append(out, video)
	}
	if audio != nil {
		out = append(out, audio)
	}
	return out
}

// msSeekable is the element's seekable ranges for a media source.
func (c *Context) msSeekable(el *mediaState) []float64 {
	m := el.ms
	switch {
	case math.IsNaN(m.duration):
		return nil
	case !math.IsInf(m.duration, 1):
		return []float64{0, m.duration}
	case m.live[1] >= m.live[0]:
		return []float64{m.live[0], m.live[1]}
	}
	r := c.msBuffered(m)
	if len(r) == 0 {
		return nil
	}
	return []float64{r[0], r[len(r)-1]}
}

// mediaTrackOf is the MediaTrack of an MP4 track.
func mediaTrackOf(t *mp4.Track) MediaTrack {
	return MediaTrack{Kind: t.Kind.String(), Format: t.Format, Codec: t.Codec, ConfigBox: t.ConfigBox,
		Config: t.Config, ObjectType: t.ObjectType, Timescale: t.Timescale, Width: t.Width, Height: t.Height,
		CodedWidth: t.CodedWidth, CodedHeight: t.CodedHeight, SampleRate: t.SampleRate, Channels: t.Channels}
}

// msTick is the time until the element's buffered data runs out, at its
// rate (false: it doesn't).
func (c *Context) msTick(el *mediaState) (time.Duration, bool) {
	e, ok := c.msRangeEnd(el)
	if !ok || el.rate <= 0 {
		return 0, false
	}
	return time.Duration((e - el.position()) / el.rate * float64(time.Second)), true
}
