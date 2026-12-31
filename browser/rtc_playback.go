package browser

import (
	"bytes"
	"context"
	"math"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"

	"github.com/adrianliechti/scout/internal/codec/mp4"
	"github.com/adrianliechti/scout/js"
)

// rtcMediaSource distributes a peer's encoded track to the elements showing it.
type rtcMediaSource struct {
	mu        sync.Mutex
	started   sync.Once
	refs      int
	ended     bool
	wave      *rtcWaveform
	capture   context.Context // ends with the input, nil for remote tracks
	cancel    context.CancelFunc
	kind      mp4.Kind
	timescale uint32
	format    MediaTrack
	wantKey   atomic.Bool // a player started without a key frame to decode from
	sinks     map[*rtcFeedTrack]struct{}
	senders   map[*rtcWatcher]struct{}
}

func (s *rtcMediaSource) deliver(format MediaTrack, sample MediaSample) {
	s.mu.Lock()
	if format.Timescale == s.timescale {
		s.format = format
	}
	for sink := range s.sinks {
		if sink.ref.enabled.Load() && !sink.ref.stopped.Load() {
			sink.push(format, sample)
		}
	}
	var senders []*rtcWatcher
	for sender := range s.senders {
		senders = append(senders, sender)
	}
	s.mu.Unlock()
	for _, sender := range senders {
		if !sender.ref.stopped.Load() && sender.ref.enabled.Load() {
			sender.frame(format, sample)
		}
	}
}

type rtcWatcher struct {
	ref   *rtcMediaRef
	frame func(MediaTrack, MediaSample)
}

func (r *rtcMediaRef) subscribe(frame func(MediaTrack, MediaSample)) func() {
	watcher := &rtcWatcher{r, frame}
	s := r.source
	s.mu.Lock()
	if s.senders == nil {
		s.senders = make(map[*rtcWatcher]struct{})
	}
	s.senders[watcher] = struct{}{}
	s.mu.Unlock()
	return func() {
		s.mu.Lock()
		delete(s.senders, watcher)
		s.mu.Unlock()
	}
}

type rtcPlayback struct {
	source *rtcMediaSource
	track  *rtcFeedTrack
}

type rtcFeedTrack struct {
	ref     *rtcMediaRef
	mu      sync.Mutex
	frames  []rtcFeedFrame
	bytes   int
	initial float64
	offset  int64
	media   MediaTrack // the format of the last frame received
	format  MediaTrack
	size    uint32
	typ     mp4.Kind
	opened  bool // the document has handed this track to its media host
	notify  func()
	wake    func()
}

type rtcFeedFrame struct {
	info   MediaTrack
	sample MediaSample
}

func (t *rtcFeedTrack) kind() mp4.Kind    { return t.typ }
func (t *rtcFeedTrack) timescale() uint32 { return t.size }

func (t *rtcFeedTrack) info() MediaTrack {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.media
}

func sameRTCFormat(a, b MediaTrack) bool {
	return a.Codec == b.Codec && a.Width == b.Width && a.Height == b.Height &&
		a.Channels == b.Channels && bytes.Equal(a.Config, b.Config)
}

func (t *rtcFeedTrack) push(format MediaTrack, sample MediaSample) {
	if format.Timescale != t.size {
		return
	}
	t.mu.Lock()
	first := t.media.Codec == ""
	changed := first || t.media.Width != format.Width || t.media.Height != format.Height
	if first {
		t.offset = int64((t.initial+0.15)*float64(t.size)) - sample.PTS
	}
	t.media = format
	sample.PTS += t.offset
	sample.DTS += t.offset
	t.frames = append(t.frames, rtcFeedFrame{format, sample})
	t.bytes += len(sample.Data)
	for len(t.frames) > 150 || t.bytes > 12<<20 {
		t.drop()
	}
	wake := t.wake
	t.mu.Unlock()
	if wake != nil {
		wake()
	}
	if changed {
		t.notify()
	}
}

func (t *rtcFeedTrack) drop() {
	t.bytes -= len(t.frames[0].sample.Data)
	t.frames[0] = rtcFeedFrame{}
	t.frames = t.frames[1:]
}

func (t *rtcFeedTrack) seek(seconds float64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	time := int64(seconds * float64(t.size))
	for len(t.frames) != 0 && (t.frames[0].sample.PTS+int64(t.frames[0].sample.Duration) < time ||
		t.typ == mp4.Video && !t.frames[0].sample.Sync) {
		t.drop()
	}
	if t.typ == mp4.Video && len(t.frames) == 0 {
		t.ref.source.wantKey.Store(true) // (what follows can't be decoded without)
	}
	t.format = MediaTrack{}
}

func (t *rtcFeedTrack) next(limit float64) (MediaSample, *MediaTrack, feedState) {
	t.mu.Lock()
	defer t.mu.Unlock()
	// A new decoder needs a key frame. More dependent frames can arrive
	// after seek emptied the queue, while the peer answers the request.
	if t.typ == mp4.Video && t.format.Codec == "" {
		for len(t.frames) > 0 && !t.frames[0].sample.Sync {
			t.drop()
		}
	}
	if len(t.frames) == 0 || float64(t.frames[0].sample.DTS)/float64(t.size) >= limit {
		return MediaSample{}, nil, feedWait
	}
	frame := t.frames[0]
	t.drop()
	if sameRTCFormat(t.format, frame.info) {
		return frame.sample, nil, feedSample
	}
	t.format = frame.info
	return frame.sample, &frame.info, feedSample
}

func (c *Context) installRTCPlayback(n *js.Object, sources *js.ObjectMap[*rtcMediaRef]) {
	realm := c.realm()
	_ = n.Set("rtcAttach", newFn(realm, "rtcAttach", func(call *js.Call) (js.Value, error) {
		element := c.thisElement(call.Arg(0))
		if !isMediaElement(element) {
			return js.Undefined, js.TypeError("Illegal invocation")
		}
		m := c.media(element)
		var selected []*rtcMediaRef
		attached := false
		if list, ok := asObj(call.Arg(1)); ok {
			if length, ok := arrayLen(list); ok {
				attached = true
				var audio, video bool
				for i := range length {
					handle, _ := asObj(jsGet(list, strconv.Itoa(i)))
					if handle == nil {
						continue
					}
					if ref := sources.Get(handle); ref != nil {
						switch {
						case ref.source.kind == mp4.Audio && !audio:
							selected, audio = append(selected, ref), true
						case ref.source.kind == mp4.Video && !video && isHTMLTag(element, "video"):
							selected, video = append(selected, ref), true
						}
					}
				}
			}
		}
		replace := call.Bool(2)
		if attached == m.rtcAttached && !replace && slices.Equal(m.rtcSources, selected) {
			return js.Undefined, nil
		}
		m.rtcSources, m.rtcAttached = selected, attached
		if replace {
			c.mediaLoad(element, false)
		} else {
			c.updateRTCPlayback(m)
		}
		return js.Undefined, nil
	}))
	c.onDispose = append(c.onDispose, c.mediaDispose)
}

func (c *Context) playRTC(m *mediaState) {
	m.networkState = networkLoading
	c.mediaFire(m, "loadstart")
	c.startRTC(m)
}

func (c *Context) startRTC(m *mediaState) {
	gen := m.gen
	for _, ref := range m.rtcSources {
		source := ref.source
		source.mu.Lock()
		t := &rtcFeedTrack{ref: ref, typ: source.kind, size: source.timescale, initial: m.position()}
		t.notify = func() {
			c.post(func() {
				if c.disposed || m.gen != gen {
					return
				}
				c.rtcMediaReady(m)
			})
		}
		if source.sinks == nil {
			source.sinks = make(map[*rtcFeedTrack]struct{})
		}
		source.sinks[t] = struct{}{}
		source.mu.Unlock()
		m.rtcPlayback = append(m.rtcPlayback, rtcPlayback{source, t})
	}
}

func (c *Context) updateRTCPlayback(m *mediaState) {
	c.stopRTC(m)
	if m.feed != nil {
		m.feed.close()
		m.feed = nil
	}
	if len(m.rtcSources) == 0 {
		if m.readyState >= haveMetadata && math.IsInf(m.duration, 1) {
			m.duration = m.position()
			c.mediaFire(m, "durationchange")
			m.autoplaying = hasAttr(m.n, "autoplay")
			c.mediaReachedEnd(m)
		}
		c.mediaShown(m)
		return
	}
	if m.readyState >= haveMetadata && !math.IsInf(m.duration, 1) {
		m.duration = math.Inf(1)
		c.mediaFire(m, "durationchange")
	}
	m.readyState = min(m.readyState, haveMetadata)
	c.mediaClock(m)
	c.startRTC(m)
}

func (c *Context) stopRTC(m *mediaState) {
	for _, input := range m.rtcPlayback {
		input.source.mu.Lock()
		delete(input.source.sinks, input.track)
		input.source.mu.Unlock()
	}
	m.rtcPlayback = nil
}

func (c *Context) rtcMediaReady(m *mediaState) {
	var tracks []feedTrack
	newTrack := false
	for _, input := range m.rtcPlayback {
		track := input.track
		track.mu.Lock()
		format := track.media
		track.mu.Unlock()
		if format.Codec == "" || format.Kind == "video" && !isHTMLTag(m.n, "video") {
			continue
		}
		tracks = append(tracks, track)
		newTrack = newTrack || !track.opened
		track.opened = true
		if format.Kind == "video" && (m.videoW != format.Width || m.videoH != format.Height) {
			m.videoW, m.videoH = format.Width, format.Height
			c.mediaFire(m, "resize")
		}
	}
	if len(tracks) == 0 {
		return
	}
	if newTrack {
		if m.feed != nil {
			m.feed.close()
			m.feed = nil
		}
		if host := c.page.mediaHostOf(); host != nil {
			m.feed = c.openFeed(m, host, tracks)
			for _, input := range m.rtcPlayback {
				input.track.mu.Lock()
				input.track.wake = m.feed.signal
				input.track.mu.Unlock()
			}
			m.feed.start(m.position(), nil)
		}
		c.mediaShown(m)
	}
	if m.readyState == haveNothing {
		m.readyState = haveMetadata
		m.duration = math.Inf(1)
		c.mediaFire(m, "durationchange")
		c.mediaFire(m, "loadedmetadata")
	}
	c.mediaReady(m)
	c.mediaClock(m)
}
