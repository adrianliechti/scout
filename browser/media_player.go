package browser

// Media elements' loading and playback (HTML §4.8.11): the load algorithm,
// resource selection (the src attribute, or the <source> children in turn),
// the playback clock and the events of each step.
//
// What plays is the browser's (Options.Video and Options.Audio): scout
// reads MP4 resources (internal/codec/mp4), and an element gets the resource's
// real duration and video size, and plays for that duration. A page with a
// MediaHost has the host decode and present the samples (media_host.go);
// without one, media play silently, on their clock. A resource of another
// type, or of codecs the browser doesn't play, fails to load.

import (
	"context"
	"errors"
	"math"
	"net/url"
	"strings"
	"time"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/internal/codec/hls"
	"github.com/adrianliechti/scout/internal/codec/mp3"
	"github.com/adrianliechti/scout/internal/codec/mp4"
	"github.com/adrianliechti/scout/internal/codec/webm"
	"github.com/adrianliechti/scout/js"
)

const (
	haveNothing = iota
	haveMetadata
	haveCurrentData
	haveFutureData
	haveEnoughData
)

const (
	networkEmpty = iota
	networkIdle
	networkLoading
	networkNoSource
)

// The playback rates Chrome plays (0 aside).
const (
	minPlaybackRate = 0.0625
	maxPlaybackRate = 16
)

type playPromise struct{ resolve, reject func(js.Value) }

// mediaState is a media element's state, on the event loop.
type mediaState struct {
	n             *html.Node
	paused        bool
	readyState    int
	networkState  int
	volume        float64
	muted         bool
	rate, defRate float64
	preservePitch bool
	sinkID        string // the audio output device (setSinkId)

	gen         int // the load algorithm's runs: what an earlier one queued does nothing
	errCode     int // the element's error (MediaError code; 0 none)
	errMsg      string
	errObj      js.Value // (made when errMade)
	errMade     bool
	currentSrc  string
	showPoster  bool
	autoplaying bool
	delaying    bool                // the element delays the document's load event
	waiting     bool                // resource selection waits for another <source>
	tried       map[*html.Node]bool // the <source> elements tried
	requested   bool                // load() or play() overrides preload=none for this resource
	suspended   func()              // preload=none: the deferred fetch
	promises    []playPromise       // pending play promises
	cancel      context.CancelFunc  // the fetch
	res         *mediaResource
	movie       *mp4.Movie
	duration    float64 // NaN: no media resource
	videoW      int
	videoH      int
	startAt     float64 // the default playback start position

	// the clock: the official playback position is pos, plus the time
	// since since at rate while it runs
	pos         float64
	since       time.Time
	running     bool
	seeking     bool
	seekGen     int
	tick        *time.Timer
	feed        *mediaFeed // the page's host plays the resource
	rtcAttached bool       // a MediaStream is the element's media provider
	rtcSources  []*rtcMediaRef
	rtcPlayback []rtcPlayback
	lastTick    time.Time
	ms          *msObj      // the media source attached (media_source.go)
	fs          *fileSource // a segmented file read into ms (media_file.go)
	hls         *hlsSource  // playlists feeding the same track buffers
	hadData     bool        // loadeddata fired
	limit       float64     // the clock stops here: where a media source's data ends

	// the controls (media_controls.go)
	hoverUntil time.Time // the mouse moved over the video: its controls show until then
	hoverTimer *time.Timer
	scrubbing  bool // its timeline is dragged
}

func (c *Context) media(n *html.Node) *mediaState {
	hs := c.hstate()
	m := hs.media.get(n)
	if m == nil {
		m = &mediaState{n: n, paused: true, volume: 1, rate: 1, defRate: 1, muted: hasAttr(n, "muted"), preservePitch: true,
			duration: math.NaN(), showPoster: true, autoplaying: true, limit: math.Inf(1)}
		if hs.media.set(n, m); hs.busyMedia == nil {
			hs.busyMedia = map[*mediaState]bool{}
			c.onDispose = append(c.onDispose, c.mediaDispose)
		}
		hs.medias.add(n)
	}
	return m
}

// mediaDispose stops the media of a document that goes away.
func (c *Context) mediaDispose() {
	for _, m := range c.hstate().allMedia() {
		c.mediaAbort(m)
	}
}

// allMedia returns the state of the document's media elements.
func (hs *htmlState) allMedia() []*mediaState {
	var out []*mediaState
	for _, n := range hs.medias.all() {
		if m := hs.media.get(n); m != nil {
			out = append(out, m)
		}
	}
	return out
}

// ---------------------------------------------------------------------------
// Tasks

// mediaTask queues a media element task: fn runs later on the event loop,
// unless a later load began meanwhile.
func (c *Context) mediaTask(m *mediaState, fn func()) {
	gen := m.gen
	c.queueTask(0, func() {
		if !c.disposed && m.gen == gen {
			fn()
		}
	})
}

// mediaFire queues a task that fires a simple event at the element.
func (c *Context) mediaFire(m *mediaState, typ string) {
	c.mediaTask(m, func() { c.fire(m.n, typ, false, false) })
}

// mediaPost runs fn on the event loop, from another goroutine, unless a
// later load began meanwhile.
func (c *Context) mediaPost(m *mediaState, gen int, fn func()) {
	c.post(func() {
		if !c.disposed && m.gen == gen {
			fn()
		}
	})
}

func (c *Context) mediaDelay(m *mediaState) {
	if !m.delaying && c.delayLoad() {
		m.delaying = true
	}
}

func (c *Context) mediaUndelay(m *mediaState) {
	if m.delaying {
		m.delaying = false
		c.undelayLoad()
	}
}

// takePromises takes the pending play promises.
func (m *mediaState) takePromises() []playPromise {
	ps := m.promises
	m.promises = nil
	return ps
}

// mediaResolve queues the resolution of play promises.
func (c *Context) mediaResolve(m *mediaState, ps []playPromise) {
	if len(ps) == 0 {
		return
	}
	c.mediaTask(m, func() {
		for _, p := range ps {
			p.resolve(js.Undefined)
		}
	})
}

// mediaReject rejects play promises with a DOMException, now (the load
// algorithm's do: a later load would not run a queued task).
func (c *Context) mediaReject(ps []playPromise, name, msg string) {
	for _, p := range ps {
		p.reject(c.domExceptionValue(name, msg))
	}
}

// ---------------------------------------------------------------------------
// Load and resource selection

// mediaAbort abandons the element's resource: its fetch, its host player
// and its clock.
func (c *Context) mediaAbort(m *mediaState) {
	c.stopRTC(m)
	m.gen++
	delete(c.hstate().busyMedia, m)
	if m.cancel != nil {
		m.cancel()
		m.cancel = nil
	}
	if m.res != nil {
		m.res.close()
		m.res = nil
	}
	if m.feed != nil {
		m.feed.close()
		m.feed = nil
		c.mediaShown(m)
	}
	if m.fs != nil {
		c.fsClose(m.fs)
		m.fs = nil
	}
	m.hls = nil
	if m.ms != nil {
		c.msDetach(m.ms)
	}
	m.limit = math.Inf(1)
	c.mediaStopTick(m)
	m.suspended = nil
	m.waiting = false
	c.mediaUndelay(m)
}

// mediaLoad runs the media element load algorithm. An explicit load()
// asks for the resource even if the element normally defers preloading.
func (c *Context) mediaLoad(n *html.Node, explicit bool) {
	m := c.media(n)
	busy := m.networkState == networkLoading || m.networkState == networkIdle
	c.mediaAbort(m)
	if busy {
		c.mediaFire(m, "abort")
	}
	if m.networkState != networkEmpty {
		c.mediaFire(m, "emptied")
		m.networkState = networkEmpty
		m.readyState = haveNothing
		m.paused = true
		m.seeking = false
		m.running = false
		if m.pos != 0 {
			m.pos = 0
			c.mediaFire(m, "timeupdate")
		}
		m.duration = math.NaN()
		if m.videoW != 0 || m.videoH != 0 {
			m.videoW, m.videoH = 0, 0
			c.lyImageChanged(n)
		}
	}
	c.mediaReject(m.takePromises(), "AbortError", "The play() request was interrupted by a new load request. https://goo.gl/LdLk22")
	m.rate = m.defRate
	m.errCode, m.errMsg, m.errMade = 0, "", false
	m.autoplaying = true
	m.requested = explicit
	m.movie, m.currentSrc, m.hadData = nil, "", false
	m.tried = nil
	c.mediaSelect(m)
}

// mediaCandidate is a resource to try: the src attribute's, or a <source>
// element's (src).
type mediaCandidate struct {
	src *html.Node
	url *url.URL
}

// mediaSelect runs the resource selection algorithm.
func (c *Context) mediaSelect(m *mediaState) {
	if m.rtcAttached {
		c.playRTC(m)
		return
	}
	m.networkState = networkNoSource
	m.showPoster = true
	c.hstate().busyMedia[m] = true
	c.mediaDelay(m)
	c.mediaTask(m, func() { // (await a stable state)
		n := m.n
		if v, ok := getAttr(n, "src"); ok {
			m.networkState = networkLoading
			c.fire(n, "loadstart", false, false)
			u, err := url.Parse(c.reflectedURL(n, "src"))
			if v == "" || err != nil {
				c.mediaFailed(m, false)
				return
			}
			c.mediaFetch(m, []mediaCandidate{{url: u}}, false)
			return
		}
		cands := c.mediaCandidates(m)
		if len(cands) == 0 && !m.waiting {
			if len(elementChildrenTag(n, "source")) == 0 {
				m.networkState = networkEmpty
				c.mediaUndelay(m)
				return
			}
		}
		if !m.waiting {
			m.networkState = networkLoading
			c.fire(n, "loadstart", false, false)
		}
		m.waiting = false
		c.mediaFetch(m, cands, true)
	})
}

// mediaCandidates lists the <source> children not tried yet that may
// play; those that can't get an error event.
func (c *Context) mediaCandidates(m *mediaState) []mediaCandidate {
	if m.tried == nil {
		m.tried = map[*html.Node]bool{}
	}
	var out []mediaCandidate
	for _, s := range elementChildrenTag(m.n, "source") {
		if m.tried[s] {
			continue
		}
		m.tried[s] = true
		v, ok := getAttr(s, "src")
		u, err := url.Parse(c.reflectedURL(s, "src"))
		if !ok || v == "" || err != nil {
			c.mediaSourceError(m, s)
			continue
		}
		if t, ok := getAttr(s, "type"); ok && c.canPlayType(t) == "" {
			c.mediaSourceError(m, s)
			continue
		}
		out = append(out, mediaCandidate{src: s, url: u})
	}
	return out
}

func (c *Context) mediaSourceError(m *mediaState, s *html.Node) {
	c.mediaTask(m, func() { c.fire(s, "error", false, false) })
}

// mediaOutcome is what fetching a candidate found.
type mediaOutcome int

const (
	mediaOK mediaOutcome = iota
	mediaUnsupported
	mediaFailedFetch
)

// mediaFetch fetches the candidates in turn, in the background, until one
// is a resource scout reads. children: they are <source> elements.
func (c *Context) mediaFetch(m *mediaState, cands []mediaCandidate, children bool) {
	start := func() {
		m.networkState = networkLoading
		gen := m.gen
		p := c.page
		ctx, cancel := context.WithCancel(context.Background())
		m.cancel = cancel
		reqs := make([]resourceRequest, len(cands))
		for i, cd := range cands {
			reqs[i] = c.mediaRequest(m.n, cd.url)
		}
		timeout := p.resourceTimeout()
		ref := c.navigationReferrer(m.n)
		requests := p.requestStarted()
		go func() {
			defer c.post(requests.finished)
			loaded := false
			defer func() {
				if !loaded {
					cancel() // (a resource that loaded lives until the element lets it go)
				}
			}()
			go func() {
				select {
				case <-p.closed:
					cancel()
				case <-ctx.Done():
				}
			}()
			for i, req := range reqs {
				// A timeout fails this candidate. Only replacing the load
				// or closing the page should abandon source selection.
				attempt, stop := context.WithCancel(ctx)
				timer := time.AfterFunc(timeout, stop)
				found, out := fetchMedia(attempt, p, req, ref, c.playsCodec)
				if !timer.Stop() {
					out = mediaFailedFetch
				}
				if ctx.Err() != nil {
					stop()
					return
				}
				if out == mediaOK {
					loaded = true
					src := cands[i].url.String()
					c.mediaPost(m, gen, func() {
						if found.hls != nil {
							c.hlsStart(m, found.hls, src)
							return
						}
						if found.typ != "" {
							c.fsStart(m, found.res, found.typ, found.cues, src)
							return
						}
						c.mediaLoaded(m, found.res, found.movie, src)
					})
					return
				}
				stop()
				if children {
					s := cands[i].src
					c.mediaPost(m, gen, func() { c.fire(s, "error", false, false) })
				}
			}
			c.mediaPost(m, gen, func() { c.mediaFailed(m, children) })
		}()
	}
	if len(cands) == 0 {
		c.mediaFailed(m, children)
		return
	}
	if ms := c.msForURL(cands[0].url.String()); ms != nil {
		c.msAttach(m, ms, cands[0].url.String())
		return
	}
	if !c.playsMedia() {
		c.mediaFailed(m, children) // (the browser plays no media)
		return
	}
	m.currentSrc = cands[0].url.String()
	if !m.requested && !hasAttr(m.n, "autoplay") && strings.EqualFold(attr(m.n, "preload"), "none") {
		m.networkState = networkIdle
		c.mediaFire(m, "suspend")
		c.mediaUndelay(m)
		m.suspended = start
		return
	}
	start()
}

func (m *mediaState) resumeFetch() {
	if start := m.suspended; start != nil {
		m.suspended = nil
		start()
	}
}

// mediaFound is a media resource fetched: a progressive MP4 file and its
// movie, or a segmented file (typ: its byte stream's type) and its index.
type mediaFound struct {
	res   *mediaResource
	hls   *hlsSource
	movie *mp4.Movie
	typ   string
	cues  []mp4.Cue
}

// fetchMedia opens a media resource and reads its header: the tracks of
// the codecs the browser plays (plays).
func fetchMedia(ctx context.Context, p *Page, req resourceRequest, ref navigationReferrer, plays func(container, codec string) bool) (mediaFound, mediaOutcome) {
	res, err := openMediaResource(ctx, p, req)
	if err != nil {
		return mediaFound{}, mediaFailedFetch
	}
	fail := func(out mediaOutcome) (mediaFound, mediaOutcome) {
		res.close()
		return mediaFound{}, out
	}
	playable := func(container string, tracks []*mp4.Track) (kept []*mp4.Track, video bool) {
		for _, t := range tracks {
			if plays(container, t.Codec) {
				kept = append(kept, t)
				video = video || t.Kind == mp4.Video
			}
		}
		return kept, video
	}
	kind := func(video bool, container string) string {
		if video {
			return "video/" + container
		}
		return "audio/" + container
	}
	head := res.head(64 << 10)
	switch {
	case hls.Sniff(head):
		source, err := openHLS(res, ref, plays)
		if err != nil {
			return fail(mediaUnsupported)
		}
		return mediaFound{res: res, hls: source}, mediaOK
	case mp4.Sniff(head):
		movie, err := mp4.Open(res, res.size)
		if errors.Is(err, mp4.ErrFragmented) && movie != nil {
			tracks, video := playable("mp4", movie.Tracks)
			if len(tracks) == 0 {
				return fail(mediaUnsupported)
			}
			return mediaFound{res: res, typ: kind(video, "mp4"), cues: mp4.FragmentIndex(res, res.size, movie)}, mediaOK
		}
		if err != nil {
			if errors.Is(err, mp4.ErrNotMP4) || errors.Is(err, mp4.ErrNoTracks) {
				return fail(mediaUnsupported)
			}
			return fail(mediaFailedFetch)
		}
		tracks, _ := playable("mp4", movie.Tracks)
		if len(tracks) == 0 {
			return fail(mediaUnsupported)
		}
		movie.Tracks = tracks
		return mediaFound{res: res, movie: movie}, mediaOK
	case len(head) >= 4 && string(head[:4]) == "\x1a\x45\xdf\xa3": // EBML: WebM
		// its tracks, in its first bytes (else, unless they are all of a
		// small file, they come later)
		var wp webm.Parser
		_, _, err := wp.Append(head)
		in := wp.Init()
		if err != nil && in == nil || in == nil && int64(len(head)) >= res.size {
			return fail(mediaUnsupported)
		}
		video := true
		if in != nil {
			var tracks []*mp4.Track
			if tracks, video = playable("webm", in.Tracks); len(tracks) == 0 {
				return fail(mediaUnsupported)
			}
		}
		cues, _ := webm.Index(res, res.size)
		return mediaFound{res: res, typ: kind(video, "webm"), cues: cues}, mediaOK
	case mp3.Sniff(head):
		if !plays("mp3", "mp3") {
			return fail(mediaUnsupported)
		}
		return mediaFound{res: res, typ: "audio/mpeg", cues: mp3.Index(res, res.size)}, mediaOK
	}
	return fail(mediaUnsupported)
}

// mediaFailed runs when no candidate could be fetched: for the src
// attribute the dedicated media source failure steps; for <source>
// children, resource selection waits for another.
func (c *Context) mediaFailed(m *mediaState, children bool) {
	m.cancel = nil
	m.networkState = networkNoSource
	m.showPoster = true
	c.mediaUndelay(m)
	if children {
		// sources inserted meanwhile, or else wait for another
		if cands := c.mediaCandidates(m); len(cands) > 0 {
			c.mediaFetch(m, cands, true)
			return
		}
		m.waiting = true
		return
	}
	m.errCode, m.errMsg, m.errMade = 4, "MEDIA_ELEMENT_ERROR: Format error", false
	c.mediaFire(m, "error")
	ps := m.takePromises()
	c.mediaTask(m, func() {
		c.mediaReject(ps, "NotSupportedError", "Failed to load because no supported source was found.")
	})
}

// mediaLoaded takes the movie of the resource fetched: the element has its
// metadata.
func (c *Context) mediaLoaded(m *mediaState, res *mediaResource, movie *mp4.Movie, src string) {
	m.res, m.movie, m.currentSrc = res, movie, src
	m.duration = movie.Duration
	var video *mp4.Track
	for _, t := range movie.Tracks {
		if t.Kind == mp4.Video {
			video = t
			break
		}
	}
	if video != nil {
		m.videoW, m.videoH = video.Width, video.Height
		c.lyImageChanged(m.n)
	}
	m.readyState = haveMetadata
	m.pos = math.Max(0, math.Min(m.startAt, m.duration))
	m.since, m.startAt = time.Now(), 0
	c.mediaFire(m, "durationchange")
	if video != nil {
		c.mediaFire(m, "resize")
	}
	c.mediaFire(m, "loadedmetadata")
	if host := c.page.mediaHostOf(); host != nil {
		if f := c.newMediaFeed(m, host, res, movie); f != nil {
			m.feed = f
			gen := m.gen
			f.start(m.pos, func() { c.mediaPost(m, gen, func() { c.mediaReady(m) }) })
			return
		}
	}
	c.mediaReady(m)
}

// mediaReady: the element has enough data to play through.
func (c *Context) mediaReady(m *mediaState) {
	was := m.readyState
	if was >= haveEnoughData {
		return
	}
	m.readyState = haveEnoughData
	m.networkState = networkIdle
	if m.feed == nil && m.res != nil {
		// nothing more to read without a host to play it
		m.res.close()
	}
	if was < haveCurrentData {
		m.hadData = true
		c.mediaFire(m, "loadeddata")
		c.mediaUndelay(m)
		c.mediaShown(m)
	}
	c.mediaFire(m, "canplay")
	if !m.paused {
		c.mediaNotifyPlaying(m)
	}
	c.mediaFire(m, "canplaythrough")
	if m.autoplaying && m.paused && hasAttr(m.n, "autoplay") {
		m.paused, m.autoplaying = false, false
		c.mediaHidePoster(m)
		c.mediaFire(m, "play")
		c.mediaNotifyPlaying(m)
	}
	c.mediaClock(m)
}

// mediaShown relays a video out when what its video layer shows may have
// changed: the compositor places the layers anew.
func (c *Context) mediaShown(m *mediaState) {
	if isHTMLTag(m.n, "video") {
		c.mediaBump(m.n)
	}
}

// mediaBump relays out a media element whose painting changed (a frame's:
// the page's layers change too).
func (c *Context) mediaBump(n *html.Node) {
	c.lyImageChanged(n)
	for f := c.bctx(); f != nil && f.parent != nil && f.owner != nil && f.element != nil && !f.owner.disposed; f = f.owner.bctx() {
		f.owner.lyImageChanged(f.element)
	}
}

// mediaHidePoster unsets the show poster flag: the video shows its frames.
func (c *Context) mediaHidePoster(m *mediaState) {
	if m.showPoster {
		m.showPoster = false
		c.mediaShown(m)
	}
}

// mediaNotifyPlaying fires playing and resolves the pending play promises.
func (c *Context) mediaNotifyPlaying(m *mediaState) {
	ps := m.takePromises()
	c.mediaTask(m, func() {
		c.fire(m.n, "playing", false, false)
		for _, p := range ps {
			p.resolve(js.Undefined)
		}
	})
}

// ---------------------------------------------------------------------------
// Playback

// position is the official playback position.
func (m *mediaState) position() float64 {
	p := m.pos
	if m.running {
		p = math.Min(p+m.rateIf(true)*time.Since(m.since).Seconds(), math.Max(m.limit, m.pos))
	}
	if !math.IsNaN(m.duration) {
		p = math.Min(p, m.duration)
	}
	return math.Max(p, 0)
}

// atEnd: the position is the end of the resource.
func (m *mediaState) atEnd() bool {
	return m.readyState >= haveMetadata && !math.IsNaN(m.duration) && m.position() >= m.duration
}

// endedPlayback is the ended attribute.
func (m *mediaState) endedPlayback() bool {
	return m.atEnd() && m.rateIf(true) >= 0 && (m.rtcAttached || !hasAttr(m.n, "loop"))
}

// mediaClock starts or stops the clock as the element is potentially
// playing or not, and tells the host.
func (c *Context) mediaClock(m *mediaState) {
	run := !m.paused && m.readyState >= haveFutureData && !m.seeking && m.rateIf(true) > 0 && !m.atEnd()
	m.pos, m.since = m.position(), time.Now()
	m.running = run
	if m.feed != nil {
		m.feed.setPlayback(MediaPlayback{Time: m.pos, Rate: m.rateIf(run), Volume: m.volume, Muted: m.muted})
	}
	c.mediaScheduleTick(m)
	c.mediaControlsChanged(m)
}

func (m *mediaState) rateIf(run bool) float64 {
	if run {
		if m.rtcAttached {
			return 1
		}
		return m.rate
	}
	return 0
}

// mediaPlay runs play(): its promise settles when the element plays.
func (c *Context) mediaPlay(n *html.Node) js.Value {
	m := c.media(n)
	if m.errCode == 4 {
		return c.rejectedPromise(c.domExceptionValue("NotSupportedError", "The element has no supported sources."))
	}
	p, resolve, reject := c.realm().NewPromise()
	m.promises = append(m.promises, playPromise{resolve, reject})
	c.mediaInternalPlay(m)
	return p.Value()
}

func (c *Context) mediaInternalPlay(m *mediaState) {
	// Source selection can still be queued when a script calls play()
	// in the same task that assigned the URL.
	m.requested = true
	if m.networkState == networkEmpty {
		c.mediaSelect(m)
	}
	m.resumeFetch()
	if m.endedPlayback() {
		c.mediaSeek(m, 0)
	}
	if m.paused {
		if m.rtcAttached && m.feed != nil {
			c.updateRTCPlayback(m)
		}
		m.paused = false
		c.mediaHidePoster(m)
		c.mediaFire(m, "play")
		if m.readyState <= haveCurrentData {
			c.mediaFire(m, "waiting")
		} else {
			c.mediaNotifyPlaying(m)
		}
	} else if m.readyState >= haveFutureData {
		c.mediaResolve(m, m.takePromises())
	}
	m.autoplaying = false
	c.mediaClock(m)
}

// mediaPause runs pause().
func (c *Context) mediaPause(n *html.Node) {
	m := c.media(n)
	if m.networkState == networkEmpty {
		c.mediaSelect(m)
	}
	m.autoplaying = false
	c.mediaInternalPause(m)
}

// mediaInternalPause runs the internal pause steps.
func (c *Context) mediaInternalPause(m *mediaState) {
	if !m.paused {
		m.paused = true
		ps := m.takePromises()
		c.mediaTask(m, func() {
			c.fire(m.n, "timeupdate", false, false)
			c.fire(m.n, "pause", false, false)
			c.mediaReject(ps, "AbortError", "The play() request was interrupted by a call to pause(). https://goo.gl/LdLk22")
		})
	}
	c.mediaClock(m)
}

// mediaSeek seeks to t seconds.
func (c *Context) mediaSeek(m *mediaState, t float64) {
	if m.rtcAttached {
		return
	}
	if m.readyState == haveNothing {
		m.startAt = t
		return
	}
	c.mediaHidePoster(m)
	if !math.IsNaN(m.duration) {
		t = math.Min(t, m.duration)
	}
	t = math.Max(t, 0)
	if m.hls != nil && m.ms.live[1] > m.ms.live[0] {
		t = min(max(t, m.ms.live[0]), m.ms.live[1])
	}
	m.seeking = true
	m.seekGen++
	m.running = false
	m.pos, m.since = t, time.Now()
	c.mediaClock(m)
	c.mediaFire(m, "seeking")
	sg, gen := m.seekGen, m.gen
	done := func() { c.mediaSeeked(m, sg) }
	if m.ms != nil {
		// (it completes once the source buffers have the position)
		if m.hls != nil {
			c.hlsSeek(m, t)
		}
		if m.feed != nil {
			m.feed.seek(t, nil)
		}
		c.msUpdateReadyState(m)
		c.fileTick(m)
		return
	}
	if m.feed != nil {
		m.feed.seek(t, func() { c.mediaPost(m, gen, done) })
		return
	}
	c.mediaTask(m, done)
}

// mediaSeeked completes seek sg, unless a later one replaced it.
func (c *Context) mediaSeeked(m *mediaState, sg int) {
	if sg != m.seekGen || !m.seeking {
		return
	}
	m.seeking = false
	c.mediaClock(m)
	c.fire(m.n, "timeupdate", false, false)
	c.fire(m.n, "seeked", false, false)
}

// mediaSetRate sets playbackRate.
func (c *Context) mediaSetRate(m *mediaState, r float64) error {
	if r != 0 && (r < minPlaybackRate || r > maxPlaybackRate) {
		return js.DOMException("NotSupportedError", "The provided playback rate ("+js.Number(r).String()+") is not in the supported playback range.")
	}
	if r == m.rate {
		return nil
	}
	m.pos, m.since = m.position(), time.Now()
	m.rate = r
	c.queueMediaEvent(m.n, "ratechange")
	c.mediaClock(m)
	return nil
}

// mediaScheduleTick schedules the next timeupdate, or the end, while the
// clock runs. (Go timers, not the page's: they don't keep the page busy.)
func (c *Context) mediaScheduleTick(m *mediaState) {
	c.mediaStopTick(m)
	if !m.running {
		return
	}
	d := 250 * time.Millisecond
	if !math.IsNaN(m.duration) && !math.IsInf(m.duration, 1) && m.rate > 0 {
		left := time.Duration((m.duration - m.position()) / m.rate * float64(time.Second))
		d = max(min(d, left), time.Millisecond)
	}
	if m.ms != nil {
		if left, ok := c.msTick(m); ok { // (the data runs out)
			d = max(min(d, left), time.Millisecond)
		}
	}
	gen := m.gen
	m.tick = time.AfterFunc(d, func() { c.mediaPost(m, gen, func() { c.mediaTick(m) }) })
}

func (c *Context) mediaStopTick(m *mediaState) {
	if m.tick != nil {
		m.tick.Stop()
		m.tick = nil
	}
}

// mediaTick fires timeupdate as the element plays, and reaches its end.
func (c *Context) mediaTick(m *mediaState) {
	m.tick = nil
	if !m.running {
		return
	}
	if m.atEnd() {
		c.mediaReachedEnd(m)
		return
	}
	if m.ms != nil {
		c.msUpdateReadyState(m) // (it waits where the data runs out)
		c.fileTick(m)
		if !m.running {
			return
		}
	}
	gen := m.gen
	if m.controlsShown() {
		c.mediaControlsChanged(m) // (the time moved on)
	}
	if time.Since(m.lastTick) >= 15*time.Millisecond {
		m.lastTick = time.Now()
		c.fire(m.n, "timeupdate", false, false)
	}
	if m.gen == gen && m.running && m.tick == nil {
		c.mediaScheduleTick(m)
	}
}

// mediaReachedEnd runs when the position reaches the end: a looping
// element seeks to the start; another ends.
func (c *Context) mediaReachedEnd(m *mediaState) {
	if !m.rtcAttached && hasAttr(m.n, "loop") {
		c.mediaSeek(m, 0)
		return
	}
	m.pos = m.duration
	c.mediaClock(m)
	paused := !m.paused
	if paused {
		m.paused = true
	}
	ps := m.takePromises()
	c.mediaTask(m, func() {
		c.fire(m.n, "timeupdate", false, false)
		if paused {
			c.fire(m.n, "pause", false, false)
			c.mediaReject(ps, "AbortError", "The play() request was interrupted by a call to pause(). https://goo.gl/LdLk22")
		}
		c.fire(m.n, "ended", false, false)
	})
}

// mediaErrorObject is the element's error attribute.
func (c *Context) mediaErrorObject(m *mediaState) js.Value {
	if m.errCode == 0 {
		return js.Null
	}
	if !m.errMade {
		fn, ok := assertFunction(jsGet(c.native(), "newMediaError"))
		if !ok {
			return js.Null
		}
		v, err := fn(js.Undefined, js.Int(int64(m.errCode)), js.Str(m.errMsg))
		if err != nil {
			return js.Null
		}
		m.errObj, m.errMade = v, true
	}
	return m.errObj
}

// mediaRanges returns the buffered and seekable ranges.
func (c *Context) mediaRanges(m *mediaState, which string) []float64 {
	if m.rtcAttached && which != "played" {
		return nil
	}
	if m.ms != nil {
		switch which {
		case "buffered":
			return c.msBuffered(m.ms)
		case "seekable":
			return c.msSeekable(m)
		}
		return nil
	}
	if m.readyState < haveMetadata || math.IsNaN(m.duration) {
		return nil
	}
	switch which {
	case "seekable":
		return []float64{0, m.duration}
	case "buffered":
		if m.feed != nil {
			return []float64{0, math.Min(m.duration, m.feed.buffered())}
		}
		return []float64{0, m.duration}
	}
	return nil
}

// ---------------------------------------------------------------------------
// DOM changes

// mediaMutation runs the media element steps of a DOM change: a src set
// loads, an inserted element or <source> starts resource selection, a
// removed element pauses.
func (c *Context) mediaMutation(rec *mutationRecord) {
	t := rec.target
	switch rec.typ {
	case "attributes":
		if !isMediaElement(t) {
			return
		}
		switch rec.attrName {
		case "src":
			if hasAttr(t, "src") && !c.media(t).rtcAttached {
				c.mediaLoad(t, false)
			}
		case "preload", "autoplay":
			if m := c.hstate().media.get(t); m != nil && m.suspended != nil &&
				(hasAttr(t, "autoplay") || !strings.EqualFold(attr(t, "preload"), "none")) {
				m.resumeFetch()
			}
		}
	case "childList":
		for _, n := range rec.added {
			if n.Type != html.ElementNode {
				continue
			}
			if isHTMLTag(n, "source") && isMediaElement(t) && !hasAttr(t, "src") {
				if m := c.hstate().media.get(t); m == nil || m.networkState == networkEmpty || m.waiting {
					c.mediaSelect(c.media(t))
				}
				continue
			}
			if !c.isConnected(n) {
				continue
			}
			walkElements(n, func(e *html.Node) {
				if isMediaElement(e) {
					if m := c.hstate().media.get(e); m == nil || m.networkState == networkEmpty {
						if hasAttr(e, "src") || len(elementChildrenTag(e, "source")) > 0 {
							c.mediaSelect(c.media(e))
						}
					}
				}
			})
		}
		if len(rec.removed) > 0 && c.hstate().media.some() {
			for _, n := range rec.removed {
				walkElements(n, func(e *html.Node) {
					if m := c.hstate().media.get(e); m != nil && !m.paused {
						c.mediaTask(m, func() {
							if !c.isConnected(e) {
								c.mediaInternalPause(m)
							}
						})
					}
				})
			}
		}
	}
}

func isMediaElement(n *html.Node) bool { return isHTMLTag(n, "video") || isHTMLTag(n, "audio") }

// walkElements calls fn for n, if an element, and its element descendants.
func walkElements(n *html.Node, fn func(*html.Node)) {
	if n.Type == html.ElementNode {
		fn(n)
	}
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		walkElements(ch, fn)
	}
}

// mediaToggle plays or pauses a media element.
func (c *Context) mediaToggle(n *html.Node) {
	m := c.media(n)
	if m.paused || m.endedPlayback() {
		c.mediaPlay(n)
		return
	}
	c.mediaPause(n)
}
