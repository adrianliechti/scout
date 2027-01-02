package browser

import (
	"math"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/internal/codec/mp4"
	"github.com/adrianliechti/scout/layout"
)

// A MediaHost plays the media of a page's audio and video elements for a
// window: it decodes the samples the page gives it and presents them, on
// a clock the page sets, the video in the compositor's video layers
// (VideoLayer). The Scout app's host decodes with VideoToolbox and
// AudioToolbox. What it gets is what the browser plays (Options.Video and
// Options.Audio). A page without a host plays its media silently: their
// clocks run and their events fire as they would.
//
// The page calls a host from its goroutines, for each player in order:
// OpenPlayer first, ClosePlayer last. The methods must not block.
type MediaHost interface {
	// OpenPlayer opens a player for a media element's resource.
	OpenPlayer(id int, tracks []MediaTrack)
	// Enqueue gives a player samples of one of its tracks (an index of
	// its tracks), in decode order. Their data is valid during the call.
	Enqueue(id, track int, samples []MediaSample)
	// Flush drops the samples a player was given, before those of a new
	// position (a seek).
	Flush(id int)
	// Reformat changes the format of a track's samples, from the next
	// ones given: a Media Source's new initialization segment (another
	// quality of a stream, say).
	Reformat(id, track int, t MediaTrack)
	// SetPlayback sets a player's clock and volume.
	SetPlayback(id int, p MediaPlayback)
	// ClosePlayer closes a player.
	ClosePlayer(id int)
}

// VideoVisibilityHost is an optional MediaHost extension. The window
// calls visible when a video comes into view or leaves it. A nil callback
// unregisters the player. Audio keeps playing out of view.
type VideoVisibilityHost interface {
	WatchVideo(id int, visible func(bool))
}

// MediaTrack is a track of a player's resource.
type MediaTrack struct {
	Kind string // "video" or "audio"
	// Format is the sample entry's type (avc1, hvc1, mp4a...), Codec its
	// RFC 6381 codecs parameter ("avc1.64001f", "mp4a.40.2").
	Format, Codec string
	// ConfigBox names the decoder configuration (avcC, hvcC, av1C, esds,
	// dOps, dfLa) and Config is its payload: for esds, the ES_Descriptor.
	ConfigBox string
	Config    []byte
	// ObjectType is an MPEG-4 audio track's objectTypeIndication (0x40
	// AAC, 0x6B MP3).
	ObjectType byte
	// Timescale is the units in a second of the samples' times.
	Timescale uint32
	// Width and Height are a video's display size, CodedWidth and
	// CodedHeight its pictures'.
	Width, Height, CodedWidth, CodedHeight int
	// Reordered (a WebCodecs decoder's): the video may have pictures that
	// are decoded before others shown first. LowLatency: the page wants
	// each picture as soon as it is decoded.
	Reordered, LowLatency bool
	// FullRange: the video's samples use all of their range.
	FullRange bool
	color     wcColorSpace // what its parameter sets say, for WebCodecs
	// SampleRate and Channels are an audio track's.
	SampleRate float64
	Channels   int
}

// MediaSample is a coded sample: a picture, or audio frames.
type MediaSample struct {
	Data []byte
	// DTS and PTS are its decode and presentation times, Duration its
	// duration, in its track's Timescale.
	DTS, PTS int64
	Duration uint32
	// Sync: decoding can start at it (a key frame).
	Sync bool
	// Preroll: it is decoded but not shown or heard; it precedes the
	// position played from.
	Preroll bool
}

// MediaPlayback is a player's clock and volume.
type MediaPlayback struct {
	// Time is the position in the media, in seconds, Rate how fast it
	// advances (0: stopped).
	Time, Rate float64
	Volume     float64 // 0 to 1
	Muted      bool
}

// SetMediaHost sets the host that plays the page's media; nil plays them
// silently. Media loaded already keep playing as they were.
func (p *Page) SetMediaHost(h MediaHost) {
	p.mediaMu.Lock()
	p.mediaHost = h
	p.mediaMu.Unlock()
}

// ReopenPlayers closes the players of the page's media in their host and
// opens them again, each at the position it plays. A host that moves to
// another window needs it: a decoder's frames belong to the window it was
// made for. The page doesn't notice.
func (p *Page) ReopenPlayers() {
	p.mediaMu.Lock()
	defer p.mediaMu.Unlock()
	for f := range p.feeds {
		f.reopen()
	}
}

func (p *Page) mediaHostOf() MediaHost {
	p = p.tab()
	p.mediaMu.Lock()
	defer p.mediaMu.Unlock()
	return p.mediaHost
}

var mediaPlayerSeq atomic.Int64

// mediaLookahead is how far ahead of the clock samples are given, and
// mediaPrime how far ahead of a new position before the element has the
// data to play (the rest follows at once).
const (
	mediaLookahead = 3.0
	mediaPrime     = 0.5
)

// mediaFeed gives a host player the samples of an element's resource,
// ahead of the clock, from its own goroutine: those of a file (fileTrack)
// or of a media source's track buffers (sourceTrack).
type mediaFeed struct {
	host   MediaHost
	id     int
	tracks []feedTrack
	video  bool
	audio  bool
	done   <-chan struct{} // the page closed

	// Playback comes from the page, even between players. Serialize it
	// with opening and closing without holding mu across host callbacks.
	playerMu sync.Mutex
	open     bool

	mu      sync.Mutex
	wake    chan struct{}
	gen     int      // the positions asked for: a start, then seeks
	target  float64  // where the samples start
	waiting []func() // called once those around target are given
	clock   MediaPlayback
	since   time.Time
	ahead   float64 // the samples given reach this far
	hidden  bool    // offscreen video, if the host reports visibility
	moved   bool    // the host player is to be opened anew (ReopenPlayers)
	closed  bool
}

// feedTrack is a track whose samples a feed gives.
type feedTrack interface {
	kind() mp4.Kind
	timescale() uint32
	// info is the format to open a player with: next returns another one
	// once it changed from that.
	info() MediaTrack
	// seek makes the next samples those from the sync sample at or
	// before t.
	seek(t float64)
	// next returns the next sample if it is decoded before limit (in
	// seconds), and the format of the samples from it when that changed.
	next(limit float64) (s MediaSample, format *MediaTrack, st feedState)
}

type feedState int

const (
	feedSample feedState = iota
	feedWait             // none before limit, or none yet
	feedEnd              // no more
)

// fileTrack is a track of a file, read through its resource.
type fileTrack struct {
	t   *mp4.Track
	res *mediaResource
	i   int
}

func (t *fileTrack) kind() mp4.Kind    { return t.t.Kind }
func (t *fileTrack) timescale() uint32 { return t.t.Timescale }
func (t *fileTrack) info() MediaTrack  { return mediaTrackOf(t.t) }

func (t *fileTrack) seek(target float64) {
	t.i = t.t.DecodeStart(t.t.Time(target))
	if t.t.Kind == mp4.Audio && t.i > 0 {
		t.i-- // (a frame before, for the decoder's overlap)
	}
}

func (t *fileTrack) next(limit float64) (MediaSample, *MediaTrack, feedState) {
	if t.i >= len(t.t.Samples) {
		return MediaSample{}, nil, feedEnd
	}
	s := t.t.Samples[t.i]
	if t.t.Seconds(s.DTS) >= limit {
		return MediaSample{}, nil, feedWait
	}
	data := make([]byte, s.Size)
	if _, err := t.res.ReadAt(data, s.Offset); err != nil {
		t.i = len(t.t.Samples) // (the rest can't be read: the track ends here)
		return MediaSample{}, nil, feedEnd
	}
	t.i++
	return MediaSample{Data: data, DTS: s.DTS, PTS: s.PTS, Duration: s.Duration, Sync: s.Sync}, nil, feedSample
}

// sourceTrack is a track buffer of a media source: its frames come as the
// page appends them.
type sourceTrack struct {
	ms     *msObj
	tb     *trackBuffer
	target float64
	sought bool
	cursor int64 // the decode time of the last frame given
	format *msFormat
}

func (t *sourceTrack) kind() mp4.Kind    { return t.tb.kind }
func (t *sourceTrack) timescale() uint32 { return t.tb.timescale }

func (t *sourceTrack) info() MediaTrack {
	t.ms.mu.Lock()
	defer t.ms.mu.Unlock()
	return t.format.track
}

func (t *sourceTrack) seek(target float64) { t.target, t.sought = target, false }

func (t *sourceTrack) next(limit float64) (MediaSample, *MediaTrack, feedState) {
	t.ms.mu.Lock()
	defer t.ms.mu.Unlock()
	fr := t.tb.frames
	if !t.sought {
		// the sync frame at or before the position, else the first after
		at, first := -1, -1
		pos := t.tb.units(t.target)
		for i, f := range fr {
			if !f.sync {
				continue
			}
			if f.pts <= pos {
				at = i
			} else if first < 0 || f.pts < fr[first].pts {
				first = i
			}
		}
		if at < 0 {
			at = first
		}
		if at < 0 {
			if t.ms.ended {
				return MediaSample{}, nil, feedEnd
			}
			return MediaSample{}, nil, feedWait
		}
		t.sought, t.cursor = true, fr[at].dts-1
	}
	i := sort.Search(len(fr), func(k int) bool { return fr[k].dts > t.cursor })
	if i >= len(fr) {
		if t.ms.ended {
			return MediaSample{}, nil, feedEnd
		}
		return MediaSample{}, nil, feedWait
	}
	f := fr[i]
	if t.tb.seconds(f.dts) >= limit {
		return MediaSample{}, nil, feedWait
	}
	t.cursor = f.dts
	var format *MediaTrack
	if f.format != t.format {
		t.format = f.format
		ft := f.format.track
		format = &ft
	}
	return MediaSample{Data: f.data, DTS: f.dts, PTS: f.pts, Duration: f.dur, Sync: f.sync}, format, feedSample
}

// newMediaFeed opens a host player for an element's file: its first video
// track and its first audio track. It returns nil when the file has
// neither.
func (c *Context) newMediaFeed(m *mediaState, host MediaHost, res *mediaResource, movie *mp4.Movie) *mediaFeed {
	var tracks []feedTrack
	var hasVideo, hasAudio bool
	for _, t := range movie.Tracks {
		if len(t.Samples) == 0 || t.Kind == mp4.Video && hasVideo || t.Kind == mp4.Audio && hasAudio {
			continue
		}
		hasVideo = hasVideo || t.Kind == mp4.Video
		hasAudio = hasAudio || t.Kind == mp4.Audio
		tracks = append(tracks, &fileTrack{t: t, res: res})
	}
	return c.openFeed(m, host, tracks)
}

// newSourceFeed opens a host player for an element's media source: its
// track buffers.
func (c *Context) newSourceFeed(m *mediaState, host MediaHost, tbs []*trackBuffer) *mediaFeed {
	var tracks []feedTrack
	m.ms.mu.Lock()
	for _, tb := range tbs {
		tracks = append(tracks, &sourceTrack{ms: m.ms, tb: tb, format: tb.format})
	}
	m.ms.mu.Unlock()
	return c.openFeed(m, host, tracks)
}

func (c *Context) openFeed(m *mediaState, host MediaHost, tracks []feedTrack) *mediaFeed {
	if len(tracks) == 0 {
		return nil
	}
	f := &mediaFeed{host: host, id: int(mediaPlayerSeq.Add(1)), tracks: tracks, wake: make(chan struct{}, 1), done: c.page.closed}
	for _, t := range tracks {
		f.video = f.video || t.kind() == mp4.Video && isHTMLTag(m.n, "video")
		f.audio = f.audio || t.kind() == mp4.Audio
	}
	f.clock.Volume, f.clock.Muted = m.volume, m.muted
	// Register first. If the window changes while OpenPlayer prepares its
	// decoder, the new window will need this feed reopened too.
	p := c.page
	p.mediaMu.Lock()
	if p.feeds == nil {
		p.feeds = map[*mediaFeed]struct{}{}
	}
	p.feeds[f] = struct{}{}
	p.mediaMu.Unlock()
	f.openPlayer()
	go func() {
		defer func() {
			p.mediaMu.Lock()
			delete(p.feeds, f)
			p.mediaMu.Unlock()
		}()
		f.run()
	}()
	return f
}

func (f *mediaFeed) openPlayer() {
	infos := make([]MediaTrack, len(f.tracks))
	for i, t := range f.tracks {
		infos[i] = t.info()
	}
	f.host.OpenPlayer(f.id, infos)
	if v, ok := f.host.(VideoVisibilityHost); ok && f.video {
		v.WatchVideo(f.id, f.setVisible)
	}
	f.playerMu.Lock()
	defer f.playerMu.Unlock()
	f.open = true
	f.mu.Lock()
	p, since, closed := f.clock, f.since, f.closed
	f.mu.Unlock()
	if !closed && !since.IsZero() {
		p.Time += p.Rate * time.Since(since).Seconds()
		f.host.SetPlayback(f.id, p)
	}
}

func (f *mediaFeed) closePlayer() {
	f.playerMu.Lock()
	f.open = false
	f.playerMu.Unlock()
	if v, ok := f.host.(VideoVisibilityHost); ok && f.video {
		v.WatchVideo(f.id, nil)
	}
	f.host.ClosePlayer(f.id)
}

// reopen has the feed's goroutine close the host player and open it again.
func (f *mediaFeed) reopen() {
	f.mu.Lock()
	f.moved = true
	f.mu.Unlock()
	f.signal()
}

// start starts giving samples from pos; primed (if not nil) is called
// once those around it are given.
func (f *mediaFeed) start(pos float64, primed func()) { f.seek(pos, primed) }

// seek starts again at pos: the host flushes what it was given. primed (if
// not nil) is called once the samples around pos are given (or those of a
// later seek: a seek doesn't wait for one it replaced).
func (f *mediaFeed) seek(pos float64, primed func()) {
	f.mu.Lock()
	f.gen++
	f.target = pos
	if primed != nil {
		f.waiting = append(f.waiting, primed)
	}
	f.mu.Unlock()
	f.signal()
}

// setPlayback sets the host player's clock and volume.
func (f *mediaFeed) setPlayback(p MediaPlayback) {
	f.playerMu.Lock()
	f.mu.Lock()
	f.clock, f.since = p, time.Now()
	closed := f.closed
	f.mu.Unlock()
	if !closed && f.open {
		f.host.SetPlayback(f.id, p)
	}
	f.playerMu.Unlock()
	f.signal()
}

func (f *mediaFeed) setVisible(visible bool) {
	f.mu.Lock()
	f.hidden = !visible
	f.mu.Unlock()
	f.signal()
}

// buffered returns how far the samples given reach, in seconds.
func (f *mediaFeed) buffered() float64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.ahead
}

// close stops the feed; its goroutine closes the host player. (The
// element closes the resource, which ends a read in progress.)
func (f *mediaFeed) close() {
	f.mu.Lock()
	f.closed = true
	f.mu.Unlock()
	f.signal()
}

func (f *mediaFeed) signal() {
	select {
	case f.wake <- struct{}{}:
	default:
	}
}

// state returns the position asked for, the clock's position (or that,
// when it is later), and whether the feed closed.
func (f *mediaFeed) state() (gen int, now float64, closed bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	now = f.clock.Time + f.clock.Rate*time.Since(f.since).Seconds()
	return f.gen, math.Max(now, f.target), f.closed
}

// run gives the host the samples up to mediaLookahead ahead of the clock,
// and starts again at each seek.
func (f *mediaFeed) run() {
	defer f.closePlayer()
	gen := 0
	var asleep bool
	var target float64
	var primed []func() // (those of seeks replaced too)
	for {
		f.mu.Lock()
		if f.closed {
			f.mu.Unlock()
			return
		}
		if f.moved {
			f.moved = false
			if f.gen != 0 && gen == f.gen {
				// The samples given went with the player: give those
				// around the clock again, as after a seek.
				now := f.clock.Time + f.clock.Rate*time.Since(f.since).Seconds()
				f.target, gen = math.Max(now, f.target), 0
			}
			f.mu.Unlock()
			f.closePlayer()
			f.openPlayer()
			continue
		}
		// Prime explicit loads and seeks even out of view. Once primed,
		// a silent, invisible movie can advance on the element's clock
		// without sending more samples to a hardware decoder.
		quiet := f.hidden && (!f.audio || f.clock.Muted || f.clock.Volume == 0)
		if f.gen == 0 || quiet && len(f.waiting) == 0 && len(primed) == 0 {
			asleep = f.gen != 0
			f.mu.Unlock()
			select {
			case <-f.wake:
			case <-f.done:
				return
			}
			continue
		}
		if asleep {
			// Resume at the current position if the clock outran the
			// queued samples. seek() includes decoder preroll.
			now := f.clock.Time + f.clock.Rate*time.Since(f.since).Seconds()
			if now > f.target && (gen != f.gen || now > f.ahead) {
				f.target, gen = now, 0
			}
			asleep = false
		}
		if f.gen != gen {
			gen, target = f.gen, f.target
			primed = append(primed, f.waiting...)
			f.waiting, f.ahead = nil, target
			f.mu.Unlock()
			f.host.Flush(f.id)
			for _, t := range f.tracks {
				t.seek(target)
			}
		} else {
			f.mu.Unlock()
		}
		_, now, _ := f.state()
		limit := now + mediaLookahead
		if len(primed) > 0 {
			limit = now + mediaPrime
		}
		done, aborted := true, false
		ahead := math.Inf(1)
		for i, t := range f.tracks {
			var batch []MediaSample
			flush := func() {
				if len(batch) > 0 {
					f.host.Enqueue(f.id, i, batch)
					batch = nil
				}
			}
			ts := float64(t.timescale())
			reach := math.Inf(1)
			for !aborted {
				s, format, st := t.next(limit)
				if st == feedWait {
					done, reach = false, limit
					break
				}
				if st == feedEnd {
					break
				}
				if format != nil {
					flush()
					f.host.Reformat(f.id, i, *format)
				}
				s.Preroll = float64(s.PTS)/ts < target
				if t.kind() == mp4.Audio {
					s.Preroll = float64(s.PTS+int64(s.Duration))/ts <= target
				}
				batch = append(batch, s)
				if len(batch) == 32 {
					flush()
					if g, _, closed := f.state(); g != gen || closed {
						aborted = true
					}
				}
			}
			if !aborted {
				flush()
			}
			ahead = math.Min(ahead, reach)
		}
		if aborted {
			continue
		}
		f.mu.Lock()
		f.ahead = ahead
		f.mu.Unlock()
		if len(primed) > 0 {
			for _, fn := range primed {
				fn()
			}
			primed = nil
			continue // (the rest of the lookahead)
		}
		var timeout <-chan time.Time
		if !done {
			timeout = time.After(250 * time.Millisecond)
		}
		select {
		case <-f.wake:
		case <-timeout:
		case <-f.done:
			return
		}
	}
}

// ---------------------------------------------------------------------------
// Video layers

// A player behind a fullscreen element must not take one of the limited
// native video surfaces, or keep decoding while it is covered.
func (c *Context) videoInFullscreen(b *layout.Box) bool {
	n := c.fullscreenElement()
	if n == nil || n == documentElement(c.doc) {
		return true
	}
	for ; b != nil; b = b.Parent {
		if b.Node == n {
			return true
		}
	}
	return false
}

// videoPlacement returns where the compositor shows the frames of video
// box b (its content box, which object-fit fills), when a host plays its
// video.
func (c *Context) videoPlacement(b *layout.Box) (VideoPlacement, bool) {
	n := b.Node
	m := c.hstate().media.get(n)
	if m == nil || m.feed == nil || !m.feed.video || !c.videoInFullscreen(b) {
		return VideoPlacement{}, false
	}
	v := VideoPlacement{Player: m.feed.id, Rect: b.Xform().Rect(b.ContentBox()), Fixed: b.Fixed(),
		Show: c.videoShowsFrames(n)}
	switch b.Style.ObjectFit {
	case layout.ObjectFill:
		v.Fit = "fill"
	case layout.ObjectCover:
		v.Fit = "cover"
	case layout.ObjectNone:
		v.Fit = "none"
	case layout.ObjectScaleDown:
		v.Fit = "scale-down"
	default:
		v.Fit = "contain"
	}
	if clip, clipped := ancestorClip(b, v.Rect); clipped {
		v.Clip = clip
		// An empty Clip means "no clip" to the window. Hide a movie
		// scrolled entirely outside its container instead.
		v.Show = v.Show && !clip.Empty()
	}
	return v, true
}

// videoShowsFrames reports whether a video element that a host plays shows
// its frames rather than its poster: it has data, and has played or seeked
// or has no poster.
func (c *Context) videoShowsFrames(n *html.Node) bool {
	m := c.hstate().media.get(n)
	if m == nil || m.feed == nil || !m.feed.video || m.readyState < haveCurrentData {
		return false
	}
	return !m.showPoster || attr(n, "poster") == ""
}
