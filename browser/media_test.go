package browser

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/adrianliechti/scout/internal/codec/mp4"
	"github.com/adrianliechti/scout/layout"
)

// mediaServer serves the MP4 test files with range requests (http.ServeContent)
// under /, without them under /noranges/, and a 404 and a WebM header.
type mediaServer struct {
	*httptest.Server
	mu      sync.Mutex
	headers map[string]http.Header // the last request's, by path
	ranges  atomic.Int32           // range requests served
	hits    atomic.Int32           // requests
}

func newMediaServer(t *testing.T) *mediaServer {
	t.Helper()
	ms := &mediaServer{}
	ms.headers = map[string]http.Header{}
	ms.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ms.hits.Add(1)
		ms.mu.Lock()
		ms.headers[r.URL.Path] = r.Header.Clone()
		ms.mu.Unlock()
		w.Header().Set("Access-Control-Allow-Origin", "*") // (the tests' pages are blank ones)
		name := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, "/"), "noranges/")
		switch name {
		case "clip.webm":
			w.Header().Set("Content-Type", "video/webm")
			w.Write([]byte("\x1a\x45\xdf\xa3\x9f\x42\x86\x81\x01webm-but-not-really"))
			return
		case "missing.mp4":
			http.NotFound(w, r)
			return
		}
		data, err := os.ReadFile("../internal/codec/mp4/testdata/" + name)
		if err != nil {
			data, err = os.ReadFile("../internal/codec/webm/testdata/" + name)
		}
		if err != nil {
			data, err = os.ReadFile("../internal/codec/mp3/testdata/" + name)
		}
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "video/mp4")
		if strings.HasPrefix(r.URL.Path, "/noranges/") {
			w.Write(data)
			return
		}
		if r.Header.Get("Range") != "" {
			ms.ranges.Add(1)
		}
		http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(data))
	}))
	t.Cleanup(ms.Close)
	return ms
}

// newHostPage returns a page that plays Chrome's types, whose host is a
// fakeHost.
func newHostPage(t *testing.T) (*Page, *fakeHost) {
	t.Helper()
	p := newMediaPage(t)
	h := newFakeHost()
	p.SetMediaHost(h)
	return p, h
}

func newMediaPage(t *testing.T) *Page {
	t.Helper()
	b := New(Options{Video: ChromeVideo, Audio: ChromeAudio})
	t.Cleanup(b.Close)
	return b.NewPage()
}

// waitFor evaluates expr until it is want.
func waitFor(t *testing.T, p *Page, expr, want string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	var got string
	for time.Now().Before(deadline) {
		if got = eval(t, p, expr); got == want {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("%s = %q, want %q", expr, got, want)
}

// mediaLog is a script that records the events of the media elements.
const mediaLog = `<script>
window.log = [];
window.ranges = r => Array.from({length: r.length}, (_, i) => r.start(i).toFixed(2) + '-' + r.end(i).toFixed(2)).join(' ');
for (const t of ['loadstart','durationchange','resize','loadedmetadata','loadeddata','canplay','canplaythrough','play','playing','pause','ended','seeking','seeked','emptied','abort','error','suspend','waiting'])
  document.addEventListener(t, e => log.push((e.target.id || e.target.localName) + ':' + t), true);
</script>`

func TestMediaMetadata(t *testing.T) {
	ms := newMediaServer(t)
	for _, file := range []string{"av.mp4", "faststart.mp4", "noranges/av.mp4"} {
		t.Run(file, func(t *testing.T) {
			p := newMediaPage(t)
			loadHTML(t, p, mediaLog+`<video id=v src="`+ms.URL+`/`+file+`"></video>`)
			waitFor(t, p, `log.includes('v:canplaythrough')`, "true")
			for expr, want := range map[string]string{
				`log.join()`: "v:loadstart,v:durationchange,v:resize,v:loadedmetadata,v:loadeddata,v:canplay,v:canplaythrough",
				`[v.duration, v.videoWidth, v.videoHeight, v.readyState, v.networkState, v.paused, v.ended].join()`: "1,64,48,4,1,true,false",
				`v.currentSrc == '` + ms.URL + `/` + file + `'`:                                                     "true",
				`[v.seekable.length, v.seekable.end(0), v.buffered.end(0), v.error].join()`:                         "1,1,1,",
				// the video's natural size
				`[v.offsetWidth, v.offsetHeight].join()`: "64,48",
			} {
				if got := eval(t, p, expr); got != want {
					t.Errorf("%s = %q, want %q", expr, got, want)
				}
			}
		})
	}
}

// Media resources are read in ranges: the first, then chunks as needed.
func TestMediaRanges(t *testing.T) {
	defer func(f, c int64) { mediaFirst, mediaChunk = f, c }(mediaFirst, mediaChunk)
	mediaFirst, mediaChunk = 512, 1024 // (av.mp4 has its movie box at the end)
	ms := newMediaServer(t)
	p := newMediaPage(t)
	loadHTML(t, p, mediaLog+`<video id=v src="`+ms.URL+`/av.mp4"></video>`)
	waitFor(t, p, `log.includes('v:canplaythrough')`, "true")
	if got := eval(t, p, `[v.duration, v.videoWidth].join()`); got != "1,64" {
		t.Errorf("duration, width: %s", got)
	}
	if n := ms.ranges.Load(); n < 2 {
		t.Errorf("%d range requests", n)
	}
}

func TestMediaPlayToEnd(t *testing.T) {
	ms := newMediaServer(t)
	p := newMediaPage(t)
	loadHTML(t, p, mediaLog+`<script>
window.a = new Audio('`+ms.URL+`/audio.m4a'); a.id = 'a';
for (const t of ['play','playing','pause','ended','seeking','seeked']) a.addEventListener(t, e => log.push('a:' + t));
a.addEventListener('timeupdate', () => window.updates = (window.updates || 0) + 1);
window.played = 'pending';
a.play().then(() => played = 'resolved', e => played = e.name);
</script>`)
	waitFor(t, p, `played`, "resolved")
	if got := eval(t, p, `[a.paused, a.duration].join()`); got != "false,0.5" {
		t.Errorf("playing: %s", got)
	}
	waitFor(t, p, `log.includes('a:ended')`, "true")
	if got := eval(t, p, `[a.paused, a.ended, a.currentTime, updates > 1].join()`); got != "true,true,0.5,true" {
		t.Errorf("ended: %s", got)
	}
	if got := eval(t, p, `log.filter(e => e.startsWith('a:')).join()`); got != "a:play,a:playing,a:pause,a:ended" {
		t.Errorf("events: %s", got)
	}
	// playing an ended element starts over
	eval(t, p, `log = []; a.play(); 0`)
	waitFor(t, p, `log.includes('a:seeked')`, "true")
	if got := eval(t, p, `[a.paused, a.ended, a.currentTime < 0.4].join()`); got != "false,false,true" {
		t.Errorf("again: %s", got)
	}
	// pause rejects a pending play() and stops the clock
	eval(t, p, `a.pause(); window.t0 = a.currentTime; 0`)
	time.Sleep(100 * time.Millisecond)
	if got := eval(t, p, `a.currentTime == t0 && a.paused`); got != "true" {
		t.Errorf("paused clock moved: %s", got)
	}
}

func TestMediaLoop(t *testing.T) {
	ms := newMediaServer(t)
	p := newMediaPage(t)
	loadHTML(t, p, mediaLog+`<audio id=a loop src="`+ms.URL+`/audio.m4a"></audio><script>a.play()</script>`)
	waitFor(t, p, `log.filter(e => e == 'a:seeked').length >= 2`, "true")
	if got := eval(t, p, `[a.paused, a.ended, log.includes('a:ended')].join()`); got != "false,false,false" {
		t.Errorf("looping: %s", got)
	}
}

func TestMediaSeek(t *testing.T) {
	ms := newMediaServer(t)
	p := newMediaPage(t)
	loadHTML(t, p, mediaLog+`<video id=v src="`+ms.URL+`/av.mp4"></video>`)
	waitFor(t, p, `v.readyState`, "4")
	if got := eval(t, p, `log = []; v.currentTime = 0.6; [v.seeking, v.currentTime].join()`); got != "true,0.6" {
		t.Errorf("seeking: %s", got)
	}
	waitFor(t, p, `v.seeking`, "false")
	if got := eval(t, p, `[log.join(), v.currentTime].join()`); got != "v:seeking,v:seeked,0.6" {
		t.Errorf("seeked: %s", got)
	}
	// past the end: the end
	eval(t, p, `v.currentTime = 5; 0`)
	waitFor(t, p, `v.seeking`, "false")
	if got := eval(t, p, `[v.currentTime, v.ended].join()`); got != "1,true" {
		t.Errorf("seek past the end: %s", got)
	}
	// before the metadata: the default playback start position
	eval(t, p, `window.w = document.createElement('video'); w.currentTime = 0.25; w.src = '`+ms.URL+`/av.mp4'; 0`)
	waitFor(t, p, `w.readyState`, "4")
	if got := eval(t, p, `w.currentTime`); got != "0.25" {
		t.Errorf("start position: %s", got)
	}
}

// Resource selection tries the <source> elements in turn: one of a type
// that can't play, one that fails to load, one in a format scout doesn't
// read, then one it does.
func TestMediaSourceFallback(t *testing.T) {
	ms := newMediaServer(t)
	p := newMediaPage(t)
	loadHTML(t, p, mediaLog+`<video id=v>
<source id=s1 src="`+ms.URL+`/clip.ogv" type="video/x-unknown">
<source id=s2 src="`+ms.URL+`/missing.mp4" type="video/mp4">
<source id=s3 src="`+ms.URL+`/clip.webm" type="video/webm">
<source id=s4 src="`+ms.URL+`/faststart.mp4" type="video/mp4">
</video>`)
	waitFor(t, p, `log.includes('v:canplaythrough')`, "true")
	if got := eval(t, p, `log.filter(e => e.endsWith(':error')).join()`); got != "s1:error,s2:error,s3:error" {
		t.Errorf("errors: %s", got)
	}
	if got := eval(t, p, `[v.currentSrc.endsWith('/faststart.mp4'), v.duration, v.error].join()`); got != "true,1," {
		t.Errorf("selected: %s", got)
	}
}

// A resource of a type the browser doesn't read fails to load; without
// players, no media do (and nothing is fetched).
func TestMediaUnplayable(t *testing.T) {
	ms := newMediaServer(t)
	p := newMediaPage(t)
	loadHTML(t, p, mediaLog+`<video id=v src="`+ms.URL+`/clip.ogv"></video>`)
	waitFor(t, p, `log.includes('v:error')`, "true")
	if got := eval(t, p, `[v.error.code, v.networkState, v.readyState].join()`); got != "4,3,0" {
		t.Errorf("unread type: %s", got)
	}

	_, q := newTestPage(t) // (no players)
	before := ms.hits.Load()
	loadHTML(t, q, mediaLog+`<video id=v src="`+ms.URL+`/av.mp4"></video><script>
window.played = 'pending'; v.play().then(() => played = 'resolved', e => played = e.name);
</script>`)
	waitFor(t, q, `log.includes('v:error')`, "true")
	waitFor(t, q, `played`, "NotSupportedError")
	if got := eval(t, q, `[v.error.code, v.canPlayType('video/mp4'), typeof MediaSource].join()`); got != "4,,undefined" {
		t.Errorf("without players: %s", got)
	}
	if n := ms.hits.Load() - before; n != 0 {
		t.Errorf("without players: %d requests", n)
	}
}

// The players' types: what canPlayType answers, and the tracks that play.
func TestMediaPlayers(t *testing.T) {
	b := New(Options{Video: &VideoPlayer{Types: []MediaType{{"video/mp4", []string{"avc1"}}}},
		Audio: &AudioPlayer{Types: []MediaType{{"audio/mpeg", nil}}}})
	t.Cleanup(b.Close)
	p := b.NewPage()
	ms := newMediaServer(t)
	loadHTML(t, p, mediaLog+`<video id=v src="`+ms.URL+`/av.mp4"></video><audio id=a src="`+ms.URL+`/audio.m4a"></audio>`)
	for expr, want := range map[string]string{
		`v.canPlayType('video/mp4; codecs="avc1.42E01E"')`:               "probably",
		`v.canPlayType('video/mp4; codecs="avc1"')`:                      "maybe",
		`v.canPlayType('video/mp4')`:                                     "maybe",
		`v.canPlayType('video/mp4; codecs="avc1.42E01E, mp4a.40.2"')`:    "",
		`v.canPlayType('video/webm')`:                                    "",
		`v.canPlayType('audio/mpeg')`:                                    "probably",
		`v.canPlayType('audio/mp4')`:                                     "",
		`MediaSource.isTypeSupported('video/mp4; codecs="avc1.4d400a"')`: "true",
	} {
		if got := eval(t, p, expr); got != want {
			t.Errorf("%s = %q, want %q", expr, got, want)
		}
	}
	// the video plays without its audio track (no AAC); the AAC file
	// doesn't
	waitFor(t, p, `log.includes('v:canplaythrough') && log.includes('a:error')`, "true")
}

func TestMediaNotFound(t *testing.T) {
	ms := newMediaServer(t)
	p := newMediaPage(t)
	loadHTML(t, p, mediaLog+`<video id=v src="`+ms.URL+`/missing.mp4"></video>`)
	waitFor(t, p, `log.includes('v:error')`, "true")
	if got := eval(t, p, `[v.error.code, v.error.message, v.networkState, v.readyState].join()`); got != "4,MEDIA_ELEMENT_ERROR: Format error,3,0" {
		t.Errorf("error: %s", got)
	}
	eval(t, p, `window.played = 'pending'; v.play().then(() => played = 'resolved', e => played = e.name); 0`)
	waitFor(t, p, `played`, "NotSupportedError")
}

func TestMediaPreloadNone(t *testing.T) {
	ms := newMediaServer(t)
	p := newMediaPage(t)
	before := ms.hits.Load()
	loadHTML(t, p, mediaLog+`<video id=v preload=none src="`+ms.URL+`/faststart.mp4"></video>`)
	waitFor(t, p, `log.join()`, "v:loadstart,v:suspend")
	if n := ms.hits.Load() - before; n != 0 {
		t.Errorf("preload=none fetched %d times", n)
	}
	if got := eval(t, p, `[v.networkState, v.readyState].join()`); got != "1,0" {
		t.Errorf("suspended: %s", got)
	}
	if got := eval(t, p, "v.currentSrc"); got != ms.URL+"/faststart.mp4" {
		t.Errorf("selected source: %s", got)
	}
	eval(t, p, `v.play(); 0`)
	waitFor(t, p, `log.includes('v:playing')`, "true")
	if got := eval(t, p, `v.duration`); got != "1" {
		t.Errorf("duration after play: %s", got)
	}
}

func TestMediaExplicitLoad(t *testing.T) {
	ms := newMediaServer(t)
	p := newMediaPage(t)
	// A custom player replaces a placeholder and waits for canplay to
	// call play(). It never clears the original preload hint.
	loadHTML(t, p, mediaLog+`<video id=v preload=none><source id=s></video>`)
	eval(t, p, `v.oncanplay = () => v.play(); s.src = '`+ms.URL+`/av.mp4'; v.load(); 0`)
	waitFor(t, p, `log.includes('v:playing')`, "true")

	// A new URL restores the hint. Changing the hint resumes the fetch.
	before := ms.hits.Load()
	eval(t, p, `log = []; v.oncanplay = null; v.src = '`+ms.URL+`/faststart.mp4'; 0`)
	waitFor(t, p, `log.includes('v:suspend')`, "true")
	if ms.hits.Load() != before {
		t.Error("load() overrode preload on a later resource")
	}
	eval(t, p, `v.preload = 'metadata'`)
	waitFor(t, p, `v.readyState`, "4")
	if got := eval(t, p, `v.paused`); got != "true" {
		t.Error("preloading started playback")
	}

	// Source selection has not yet run when play() is called here.
	eval(t, p, `log=[]; v.preload = 'none'; v.src = '`+ms.URL+`/av.mp4'; v.play(); 0`)
	waitFor(t, p, `log.includes('v:playing')`, "true")
}

func TestMediaFailedCandidate(t *testing.T) {
	stuck := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	t.Cleanup(stuck.Close)
	ms := newMediaServer(t)
	b := New(Options{Video: ChromeVideo, Audio: ChromeAudio, NavigationTimeout: 350 * time.Millisecond})
	t.Cleanup(b.Close)
	p := b.NewPage()
	p.SetRequestFilter(func(r RequestInfo) error {
		if r.URL.Path == "/blocked.mp4" {
			return ErrBlocked
		}
		return nil
	})
	loadHTML(t, p, mediaLog+`<video id=v preload=none>
<source id=blocked src="`+ms.URL+`/blocked.mp4">
<source id=slow src="`+stuck.URL+`/stalled.mp4">
<source id=good src="`+ms.URL+`/av.mp4">
</video>`)
	eval(t, p, "v.play(); 0")
	waitFor(t, p, `log.includes('v:playing')`, "true")
	if got := eval(t, p, `log.filter(e => e.endsWith(':error')).join()`); got != "blocked:error,slow:error" {
		t.Errorf("source errors: %s", got)
	}
	if got := eval(t, p, "v.currentSrc"); got != ms.URL+"/av.mp4" {
		t.Errorf("selected source: %s", got)
	}
	// An explicit src has no alternatives. Report failure to the page
	// so its own player can move on.
	eval(t, p, `log=[]; v.src='`+stuck.URL+`/stalled.mp4'; v.play().catch(e => window.failed=e.name); 0`)
	waitFor(t, p, `log.includes('v:error') && window.failed`, "NotSupportedError")
}

func TestMediaLoadAndRemove(t *testing.T) {
	ms := newMediaServer(t)
	p := newMediaPage(t)
	loadHTML(t, p, mediaLog+`<video id=v autoplay muted src="`+ms.URL+`/av.mp4"></video>`)
	waitFor(t, p, `log.includes('v:playing')`, "true")
	// removed from the document: it pauses
	eval(t, p, `window.vid = v; log = []; vid.remove(); 0`)
	waitFor(t, p, `vid.paused`, "true")
	if got := eval(t, p, `log.join()`); got != "" { // (detached: the events don't reach the document)
		t.Errorf("removed: %s", got)
	}
	// a new src: the load algorithm starts over
	eval(t, p, `document.body.append(vid); log = []; v.src = '`+ms.URL+`/hevc.mp4'; 0`)
	waitFor(t, p, `log.includes('v:canplaythrough')`, "true")
	if got := eval(t, p, `[log.slice(0, 3).join(' '), v.duration, v.paused].join()`); got != "v:abort v:emptied v:loadstart,0.5,false" { // (autoplay again)
		t.Errorf("new src: %s", got)
	}
}

// A click on a media element with controls plays or pauses it.
func TestMediaControlsClick(t *testing.T) {
	ms := newMediaServer(t)
	p := newMediaPage(t)
	loadHTML(t, p, mediaLog+`<video id=v controls src="`+ms.URL+`/av.mp4"></video>`)
	waitFor(t, p, `v.readyState`, "4")
	eval(t, p, `v.click(); 0`)
	waitFor(t, p, `v.paused`, "false")
	eval(t, p, `v.click(); 0`)
	waitFor(t, p, `v.paused`, "true")
}

// fakeHost records what a page asks of its MediaHost.
type fakeHost struct {
	gate     chan struct{} // Enqueue waits until it is closed (nil: never)
	mu       sync.Mutex
	reformat map[int][]int // by player, the tracks reformatted
	opened   map[int][]MediaTrack
	opens    []int                   // the players opened, in order
	samples  map[int][][]MediaSample // by player, by track
	flushes  map[int]int
	playback map[int][]MediaPlayback
	closed   map[int]bool
}

func newFakeHost() *fakeHost {
	return &fakeHost{opened: map[int][]MediaTrack{}, samples: map[int][][]MediaSample{}, flushes: map[int]int{},
		playback: map[int][]MediaPlayback{}, closed: map[int]bool{}}
}

func (h *fakeHost) OpenPlayer(id int, tracks []MediaTrack) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.opened[id], h.closed[id] = tracks, false
	h.opens = append(h.opens, id)
	h.samples[id] = make([][]MediaSample, len(tracks))
}

func (h *fakeHost) Enqueue(id, track int, samples []MediaSample) {
	if h.gate != nil {
		<-h.gate
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed[id] || h.opened[id] == nil {
		panic(fmt.Sprintf("samples for player %d, not open", id))
	}
	for _, s := range samples {
		s.Data = bytes.Clone(s.Data)
		h.samples[id][track] = append(h.samples[id][track], s)
	}
}

func (h *fakeHost) Flush(id int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.flushes[id]++
	for i := range h.samples[id] {
		h.samples[id][i] = nil
	}
}

func (h *fakeHost) SetPlayback(id int, p MediaPlayback) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.playback[id] = append(h.playback[id], p)
}

func (h *fakeHost) Reformat(id, track int, t MediaTrack) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.reformat == nil {
		h.reformat = map[int][]int{}
	}
	h.reformat[id] = append(h.reformat[id], track)
}

func (h *fakeHost) ClosePlayer(id int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closed[id] = true
}

func (h *fakeHost) player() (int, []MediaTrack, [][]MediaSample, []MediaPlayback, int, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for id, tr := range h.opened {
		return id, tr, append([][]MediaSample(nil), h.samples[id]...), append([]MediaPlayback(nil), h.playback[id]...), h.flushes[id], h.closed[id]
	}
	return 0, nil, nil, nil, 0, false
}

type visibilityHost struct {
	*fakeHost
	watch chan func(bool)
}

func (h *visibilityHost) WatchVideo(_ int, visible func(bool)) {
	if visible != nil {
		visible(false)
	}
	h.watch <- visible
}

func TestMediaOffscreen(t *testing.T) {
	ms := newMediaServer(t)
	for _, action := range []string{"show", "unmute"} {
		t.Run(action, func(t *testing.T) {
			h := &visibilityHost{newFakeHost(), make(chan func(bool), 2)}
			p := newMediaPage(t)
			p.SetMediaHost(h)
			loadHTML(t, p, mediaLog+`<video id=v muted autoplay src="`+ms.URL+`/av.mp4"></video>`)
			waitFor(t, p, `log.includes('v:playing')`, "true")
			visible := <-h.watch
			// The feed primes the first half second. The element's clock
			// and its events continue without rendering the rest.
			waitFor(t, p, "v.currentTime > 0.55", "true")
			_, _, samples, _, _, _ := h.player()
			if len(samples) != 2 || len(samples[0]) == 0 || len(samples[0]) >= 25 {
				t.Fatal("offscreen feed did not stop after priming")
			}
			if action == "show" {
				visible(true)
			} else {
				eval(t, p, "v.muted = false")
			}
			waitFor(t, p, "log.includes('v:ended')", "true")
			_, _, samples, _, flushes, _ := h.player()
			if flushes != 2 || len(samples[0]) == 0 || !samples[0][0].Preroll || len(samples[1]) == 0 {
				t.Fatalf("resumed without seeking both tracks, flushes=%d", flushes)
			}
			eval(t, p, "v.removeAttribute('src'); v.load(); 0")
			select {
			case update := <-h.watch:
				if update != nil {
					t.Fatal("expected player to unregister")
				}
			case <-time.After(2 * time.Second):
				t.Fatal("video still watched after close")
			}
		})
	}
}

func TestMediaHost(t *testing.T) {
	ms := newMediaServer(t)
	p, host := newHostPage(t)
	loadHTML(t, p, mediaLog+`<video id=v src="`+ms.URL+`/av.mp4"></video>`)
	waitFor(t, p, `v.readyState`, "4")
	// (the rest of the lookahead follows the start)
	deadline := time.Now().Add(5 * time.Second)
	id, tracks, samples, _, _, _ := host.player()
	for len(samples) == 2 && (len(samples[0]) < 25 || len(samples[1]) < 23) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
		id, tracks, samples, _, _, _ = host.player()
	}
	if len(tracks) != 2 || tracks[0].Kind != "video" || tracks[0].Codec != "avc1.4d400a" || tracks[0].ConfigBox != "avcC" ||
		tracks[1].Kind != "audio" || tracks[1].Codec != "mp4a.40.2" || tracks[1].SampleRate != 22050 || tracks[0].Width != 64 {
		t.Fatalf("player %d tracks: %+v", id, tracks)
	}
	// the whole second is within the lookahead: every sample was given,
	// with its data, in decode order
	data, _ := os.ReadFile("../internal/codec/mp4/testdata/av.mp4")
	movie, err := mp4.Open(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	for k, tr := range movie.Tracks {
		got := samples[k]
		if len(got) != len(tr.Samples) {
			t.Fatalf("track %d: %d samples given, want %d", k, len(got), len(tr.Samples))
		}
		for i, s := range tr.Samples {
			g := got[i]
			if g.DTS != s.DTS || g.PTS != s.PTS || g.Sync != s.Sync || !bytes.Equal(g.Data, data[s.Offset:s.Offset+int64(s.Size)]) {
				t.Fatalf("track %d sample %d: %+v", k, i, g)
			}
		}
	}
	if !samples[1][0].Preroll || samples[1][1].Preroll || samples[0][0].Preroll {
		t.Errorf("preroll: audio %v %v, video %v", samples[1][0].Preroll, samples[1][1].Preroll, samples[0][0].Preroll)
	}

	// play: the host's clock runs; pause: it stops
	eval(t, p, `v.play(); 0`)
	waitFor(t, p, `log.includes('v:playing')`, "true")
	_, _, _, pb, _, _ := host.player()
	if last := pb[len(pb)-1]; last.Rate != 1 || last.Volume != 1 || last.Muted {
		t.Errorf("playing: %+v", last)
	}
	eval(t, p, `v.pause(); v.muted = true; 0`)
	_, _, _, pb, _, _ = host.player()
	if last := pb[len(pb)-1]; last.Rate != 0 || !last.Muted || last.Time <= 0 {
		t.Errorf("paused: %+v", last)
	}

	// a seek flushes, and gives the samples from the key frame before
	_, _, _, _, flushes, _ := host.player()
	eval(t, p, `v.currentTime = 0.5; 0`)
	waitFor(t, p, `v.seeking`, "false")
	_, _, samples, pb, f2, _ := host.player()
	if f2 != flushes+1 {
		t.Errorf("flushes: %d, then %d", flushes, f2)
	}
	if s := samples[0][0]; s.PTS != 5120 || !s.Sync || !s.Preroll || samples[0][1].PTS != 7168 && samples[0][1].Preroll {
		t.Errorf("after the seek, video starts with %+v", s)
	}
	if last := pb[len(pb)-1]; last.Time != 0.5 || last.Rate != 0 {
		t.Errorf("seeked: %+v", last)
	}

	// another document: the player closes
	loadHTML(t, p, `<p>next</p>`)
	deadline = time.Now().Add(5 * time.Second)
	for {
		if _, _, _, _, _, closed := host.player(); closed {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the player wasn't closed")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// The tab can move while its first decoder is still opening. The decoder
// belongs to the old window, so the new one must open its own.
type movingHost struct {
	*fakeHost
	move func()
}

func (h *movingHost) OpenPlayer(id int, tracks []MediaTrack) {
	h.fakeHost.OpenPlayer(id, tracks)
	h.move()
}

func TestMoveWhileOpeningPlayer(t *testing.T) {
	ms := newMediaServer(t)
	p := newMediaPage(t)
	h := &movingHost{newFakeHost(), sync.OnceFunc(p.ReopenPlayers)}
	p.SetMediaHost(h)
	loadHTML(t, p, mediaLog+`<video id=v src="`+ms.URL+`/av.mp4"></video>`)
	waitFor(t, p, `v.readyState`, "4")
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.opens) != 2 || h.opens[0] != h.opens[1] {
		t.Fatalf("players opened: %v, want the same player twice", h.opens)
	}
}

// A change from the page between the two players goes to the new one.
func TestPlaybackDuringMove(t *testing.T) {
	h := newFakeHost()
	f := &mediaFeed{host: h, id: 1}
	f.openPlayer()
	f.closePlayer()
	want := MediaPlayback{Time: 2, Volume: 0.5, Muted: true}
	f.setPlayback(want)
	if _, _, _, pb, _, _ := h.player(); len(pb) != 0 {
		t.Errorf("playback sent to the closed player: %v", pb)
	}
	f.openPlayer()
	defer f.closePlayer()
	if _, _, _, pb, _, _ := h.player(); len(pb) != 1 || pb[0] != want {
		t.Errorf("playback after the move: %v, want %v", pb, want)
	}
}

// A window that takes a page over opens its players anew, where they were.
func TestReopenPlayers(t *testing.T) {
	ms := newMediaServer(t)
	p, host := newHostPage(t)
	loadHTML(t, p, mediaLog+`<video id=v src="`+ms.URL+`/av.mp4"></video>`)
	waitFor(t, p, `v.readyState`, "4")
	eval(t, p, `v.muted = true; v.currentTime = 0.5; 0`)
	waitFor(t, p, `v.seeking`, "false")
	reopened := func(n int) (int, []MediaTrack, [][]MediaSample, []MediaPlayback) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for {
			host.mu.Lock()
			opens := len(host.opens)
			host.mu.Unlock()
			id, tracks, samples, pb, _, closed := host.player()
			if opens == n && !closed && len(samples[0]) > 1 && len(samples[1]) > 1 {
				return id, tracks, samples, pb
			}
			if time.Now().After(deadline) {
				t.Fatalf("%d players opened, want %d", opens, n)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	id, tracks, _, _ := reopened(1)
	host.mu.Lock()
	host.playback[id] = nil
	host.mu.Unlock()
	events := eval(t, p, `log.length`)
	p.ReopenPlayers()
	id2, tracks2, samples, pb := reopened(2)
	if id2 != id || fmt.Sprint(tracks2) != fmt.Sprint(tracks) {
		t.Errorf("player %d reopened as %d: %+v", id, id2, tracks2)
	}
	if s := samples[0][0]; s.PTS != 5120 || !s.Sync || !s.Preroll {
		t.Errorf("reopened at 0.5, video starts with %+v", s)
	}
	if len(pb) != 1 || pb[0].Time != 0.5 || pb[0].Rate != 0 || !pb[0].Muted {
		t.Errorf("clock of the player reopened: %+v", pb)
	}
	if got := eval(t, p, `log.length`); got != events {
		t.Errorf("the page saw events: %s", eval(t, p, `log.join()`))
	}
	// It is closed only once more, with its element's resource.
	eval(t, p, "v.removeAttribute('src'); v.load(); 0")
	deadline := time.Now().Add(5 * time.Second)
	for {
		p.mediaMu.Lock()
		feeds := len(p.feeds)
		p.mediaMu.Unlock()
		if _, _, _, _, _, closed := host.player(); closed && feeds == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the player wasn't closed")
		}
		time.Sleep(10 * time.Millisecond)
	}
	p.ReopenPlayers()
	time.Sleep(50 * time.Millisecond)
	host.mu.Lock()
	defer host.mu.Unlock()
	if len(host.opens) != 2 {
		t.Errorf("a closed player reopened: %v", host.opens)
	}
}

// Moving a playing WebRTC tab gives one decoder a fresh start. The other
// decoder on the same stream can keep using the pictures between key frames.
func TestRTCPlayerMove(t *testing.T) {
	source := &rtcMediaSource{kind: mp4.Video, timescale: 90000}
	player := func() *rtcFeedTrack {
		return &rtcFeedTrack{ref: newRTCMediaRef(source), typ: source.kind, size: source.timescale, notify: func() {}}
	}
	moved, other := player(), player()
	source.sinks = map[*rtcFeedTrack]struct{}{moved: {}, other: {}}
	track := &rtcMediaBinding{receive: source, config: rtcMediaConfig{PLIPayloads: []uint8{96}}}
	track.in.format = MediaTrack{Config: []byte{1}, Width: 320, Height: 240}
	s := rtcMediaSession{notify: func(string, string) {}}
	receive := func(seq uint16, nal byte) {
		s.receiveVideo(track, rtcVideoPacket{seq: seq, stamp: uint32(seq) * 3000, payload: 96, marker: true, data: []byte{nal, 1}})
	}
	receive(1, 0x65) // key frame
	for _, p := range []*rtcFeedTrack{moved, other} {
		if sample, _, state := p.next(1); state != feedSample || !sample.Sync {
			t.Fatal("missing first key frame")
		}
	}
	moved.seek(0)
	receive(2, 0x41)
	if track.in.lastPLI.IsZero() {
		t.Error("did not ask the peer for a key frame")
	}
	if _, _, state := moved.next(1); state != feedWait {
		t.Error("the new player got a frame that depends on the previous player")
	}
	if sample, _, state := other.next(1); state != feedSample || sample.Sync {
		t.Error("interrupted the other player")
	}
	receive(3, 0x65)
	if sample, _, state := moved.next(1); state != feedSample || !sample.Sync || source.wantKey.Load() {
		t.Error("did not resume at the new key frame")
	}
}

// The compositor puts a video the host plays in a layer of its own, in
// paint order: what is painted after it is in a document layer above.
func TestMediaVideoLayer(t *testing.T) {
	ms := newMediaServer(t)
	p, _ := newHostPage(t)
	loadHTML(t, p, `<body style="margin:0"><div style="height:100px"></div>
<video id=v src="`+ms.URL+`/av.mp4" poster="data:image/gif;base64,R0lGODlhAQABAIAAAP///wAAACH5BAEAAAAALAAAAAABAAEAAAICRAEAOw==" style="display:block;width:320px;height:240px;object-fit:cover"></video>
<p style="position:relative;margin-top:-20px">over the video</p></body>`)
	waitFor(t, p, `v.readyState`, "4")
	comp := p.NewCompositor(nil)
	layers := func() []CompositorLayer {
		t.Helper()
		f, err := comp.Frame(CompositeOptions{Scale: 1})
		if err != nil {
			t.Fatal(err)
		}
		if f.LayersChanged {
			return f.Layers
		}
		return nil
	}
	ls := layers()
	var kinds []LayerKind
	var video CompositorLayer
	for _, l := range ls {
		kinds = append(kinds, l.Kind)
		if l.Kind == VideoLayer {
			video = l
		}
	}
	if fmt.Sprint(kinds) != fmt.Sprint([]LayerKind{DocumentLayer, VideoLayer, DocumentLayer}) {
		t.Fatalf("layers: %v", kinds)
	}
	v := video.Video
	if v.Player == 0 || v.Rect.X != 0 || v.Rect.Y != 100 || v.Rect.W != 320 || v.Rect.H != 240 || v.Fit != "cover" || v.Fixed || v.Show {
		t.Errorf("video layer: %+v", v)
	}
	// once it plays, it shows its frames rather than its poster
	eval(t, p, `v.play(); 0`)
	waitFor(t, p, `v.paused`, "false")
	var shown bool
	for range 3 {
		for _, l := range layers() {
			if l.Kind == VideoLayer {
				shown = l.Video.Show
			}
		}
	}
	if !shown {
		t.Errorf("the playing video doesn't show its frames")
	}
}

// A long feed can exhaust the ordinary document or fixed layer budget.
// The last player's menu must still paint above its native video surface.
func TestMediaVideoOverlays(t *testing.T) {
	ms := newMediaServer(t)
	for _, position := range []string{"absolute", "fixed"} {
		t.Run(position, func(t *testing.T) {
			p, _ := newHostPage(t)
			var body strings.Builder
			body.WriteString(`<style>video,button {position:` + position + `;top:0;left:0;width:240px;height:120px}
				button {background:#32ca45;border:0;height:48px;z-index:2}</style>`)
			for range maxVideoLayers {
				fmt.Fprintf(&body, `<video src="%s/av.mp4"></video>`, ms.URL)
			}
			body.WriteString(`<button id=menu onclick="this.style.background='red'"></button>`)
			loadHTML(t, p, body.String())
			waitFor(t, p, `Array.from(document.querySelectorAll('video')).every(v=>v.readyState===4)`, "true")
			comp := p.NewCompositor(nil)
			w := newTestWindow(t)
			for i, want := range []color.RGBA{{0x32, 0xca, 0x45, 255}, {255, 0, 0, 255}} {
				if i == 1 {
					eval(t, p, `document.elementFromPoint(30,20).click();0`)
				}
				f, err := comp.Frame(CompositeOptions{Scale: 1, Full: true})
				if err != nil {
					t.Fatal(err)
				}
				w.apply(f)
				// Only what the window draws above the last opaque video can show.
				above := *w
				count := 0
				for i, l := range w.layers {
					if l.Kind == VideoLayer {
						count++
						above.layers = w.layers[i+1:]
					}
				}
				if count != maxVideoLayers {
					t.Fatalf("got %d videos, want %d", count, maxVideoLayers)
				}
				if got := above.compose(0, 0).RGBAAt(30, 20); got != want {
					t.Errorf("menu color above video = %v, want %v", got, want)
				}
			}
		})
	}
}

// A layout during a scroll must keep the movie, its clip and its controls
// together. The window applies the sticky offset to all three.
func TestMediaStickyVideo(t *testing.T) {
	ms := newMediaServer(t)
	for _, embed := range []bool{false, true} {
		t.Run(fmt.Sprintf("iframe=%t", embed), func(t *testing.T) {
			p, _ := newHostPage(t)
			player := `<video id=v controls src='` + ms.URL + `/av.mp4' style='display:block;width:320px;height:200px'></video>`
			ready := "v.readyState"
			if embed {
				player = `<iframe id=f style="display:block;width:320px;height:200px;border:0" srcdoc="<body style='margin:0'>` + player + `"></iframe>`
				ready = "f.contentDocument.getElementById('v').readyState"
			}
			loadHTML(t, p, `<body style="margin:0;height:5000px"><div style="height:100px"></div>
<div style="position:sticky;top:15px;width:300px;height:180px;overflow:hidden">`+player+`</div></body>`)
			waitFor(t, p, ready, "4")
			comp := p.NewCompositor(nil)
			for _, y := range []int{0, 320, 65} {
				eval(t, p, fmt.Sprintf("window.scrollTo(0,%d);0", y))
				g, err := comp.Frame(CompositeOptions{Scale: 1, Full: true})
				if err != nil {
					t.Fatal(err)
				}
				var movie, overlay bool
				for _, l := range g.Layers {
					switch l.Kind {
					case VideoLayer:
						movie = true
						v := l.Video
						_, dy := l.Sticky.Offset(0, float64(y))
						if !v.Show || !v.Stuck || v.Fixed || v.Rect.Y != 100 || v.Clip != (layout.Rect{Y: 100, W: 300, H: 180}) || v.Rect.Y+dy-float64(y) != max(15, 100-float64(y)) {
							t.Errorf("scroll %d: misplaced player %+v, offset %g", y, v, dy)
						}
					case StickyLayer:
						overlay = movie
					}
				}
				if !movie || !overlay {
					t.Errorf("scroll %d: video layer %v, controls above it %v", y, movie, overlay)
				}
			}
		})
	}
}

func TestMediaScrolledOutOfView(t *testing.T) {
	ms := newMediaServer(t)
	p, _ := newHostPage(t)
	loadHTML(t, p, `<body style="margin:0"><div id=sc style="height:150px;overflow:auto">
<video id=v src="`+ms.URL+`/av.mp4" style="display:block;width:320px;height:200px"></video>
<div style="height:900px"></div></div></body>`)
	waitFor(t, p, "v.readyState", "4")
	comp := p.NewCompositor(nil)
	for _, y := range []int{0, 100, 240, 0} {
		eval(t, p, fmt.Sprintf("sc.scrollTop=%d", y))
		g, err := comp.Frame(CompositeOptions{Scale: 1, Full: true})
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, l := range g.Layers {
			if l.Kind == VideoLayer {
				found = true
				if v := l.Video; v.Show != (y < 200) || v.Clip.H != float64(max(0, min(150, 200-y))) {
					t.Errorf("scroll %d: %+v", y, v)
				}
			}
		}
		if !found {
			t.Fatal("missing video layer")
		}
	}
}

// A seek before the samples of the start are given: the element still
// gets ready, and the seek completes.
func TestMediaSeekWhilePriming(t *testing.T) {
	ms := newMediaServer(t)
	p, host := newHostPage(t)
	host.gate = make(chan struct{})
	loadHTML(t, p, mediaLog) // (a video without data delays the load event)
	eval(t, p, `window.v = document.createElement('video'); v.id = 'v';
v.addEventListener('loadedmetadata', () => v.currentTime = 0.5);
v.src = '`+ms.URL+`/av.mp4'; document.body.append(v); 0`)
	waitFor(t, p, `log.includes('v:seeking')`, "true")
	if got := eval(t, p, `[v.readyState, v.seeking].join()`); got != "1,true" {
		t.Errorf("priming: %s", got)
	}
	close(host.gate)
	waitFor(t, p, `log.includes('v:canplaythrough') && log.includes('v:seeked')`, "true")
	if got := eval(t, p, `[v.readyState, v.seeking, v.currentTime].join()`); got != "4,false,0.5" {
		t.Errorf("primed: %s", got)
	}
}

// A video in a frame: the frame is painted in parts around it, and the
// video's layer is where the frame shows it.
func TestMediaFrameVideo(t *testing.T) {
	ms := newMediaServer(t)
	p, _ := newHostPage(t)
	frame := `<body style='margin:0;background:white;height:400px'>` +
		`<video id=fv src='` + ms.URL + `/av.mp4' poster='data:image/gif;base64,R0lGODlhAQABAIAAAP///wAAACH5BAEAAAAALAAAAAABAAEAAAICRAEAOw==' style='display:block;width:200px;height:100px;margin:10px 0 0 20px'></video>` +
		`<div style='position:absolute;left:30px;top:20px;width:40px;height:30px;background:rgb(255,0,0)'></div></body>`
	loadHTML(t, p, `<body style="margin:0"><div style="height:50px"></div>
<iframe id=f style="display:block;margin-left:5px;border:3px solid black;width:300px;height:150px" srcdoc="`+frame+`"></iframe>
<p style="position:relative">after</p></body>`)
	waitFor(t, p, `f.contentDocument.getElementById('fv').readyState`, "4")
	comp := p.NewCompositor(nil)
	var layers []CompositorLayer
	videoLayer := func() VideoPlacement {
		t.Helper()
		for range 3 { // (until the layers settle)
			g, err := comp.Frame(CompositeOptions{Scale: 1})
			if err != nil {
				t.Fatal(err)
			}
			if g.LayersChanged {
				layers = g.Layers
			}
		}
		for _, l := range layers {
			if l.Kind == VideoLayer {
				return l.Video
			}
		}
		t.Fatalf("no video layer")
		return VideoPlacement{}
	}
	v := videoLayer()
	var kinds []LayerKind
	for _, l := range layers {
		kinds = append(kinds, l.Kind)
	}
	if fmt.Sprint(kinds) != fmt.Sprint([]LayerKind{DocumentLayer, VideoLayer, DocumentLayer}) {
		t.Fatalf("layers: %v", kinds)
	}
	// the frame's content box is at (8, 53); the video at (20, 10) in it;
	// its poster shows until it plays
	want := layout.Rect{X: 28, Y: 63, W: 200, H: 100}
	if v.Rect != want || v.Clip != (layout.Rect{X: 8, Y: 53, W: 300, H: 150}) || v.Show || v.Fixed {
		t.Errorf("video layer: %+v, want rect %+v", v, want)
	}
	eval(t, p, `f.contentDocument.getElementById('fv').play(); 0`)
	waitFor(t, p, `f.contentDocument.getElementById('fv').paused`, "false")
	if v := videoLayer(); !v.Show {
		t.Errorf("the playing video in the frame doesn't show its frames")
	}
	// the frame scrolls: the video moves with it
	eval(t, p, `f.contentWindow.scrollTo(0, 5); 0`)
	if v := videoLayer(); v.Rect.Y != want.Y-5 {
		t.Errorf("after the frame scrolled: %+v", v.Rect)
	}
	eval(t, p, `f.contentWindow.scrollTo(0, 0); 0`)
	videoLayer()
	// the layer above has what the frame paints after the video, and not
	// the frame's canvas
	g, err := comp.Frame(CompositeOptions{Scale: 1, Full: true})
	if err != nil {
		t.Fatal(err)
	}
	px := func(layer int, x, y int) (r, a uint8) {
		for _, u := range g.Tiles {
			if u.Layer == layer {
				off := image.Pt(u.X*g.TileSize, u.Y*g.TileSize)
				if pt := image.Pt(x, y).Sub(off); pt.In(u.Image.Bounds()) {
					c := u.Image.RGBAAt(pt.X, pt.Y)
					return c.R, c.A
				}
			}
		}
		return 0, 0
	}
	above := g.Layers[len(g.Layers)-1]
	if r, a := px(above.ID, 8+30+5, 53+20+5); r != 255 || a != 255 {
		t.Errorf("the frame's overlay above the video: red %d alpha %d", r, a)
	}
	if _, a := px(above.ID, 8+150, 53+60); a != 0 {
		t.Errorf("the layer above paints over the video: alpha %d", a)
	}
	if r, a := px(g.Layers[0].ID, 8+250, 53+140); r != 255 || a != 255 {
		t.Errorf("the frame's canvas below: red %d alpha %d", r, a)
	}
}

// Media requests are Chrome's: no-cors, or CORS for crossorigin.
func TestMediaRequests(t *testing.T) {
	ms := newMediaServer(t)
	p := newMediaPage(t)
	loadHTML(t, p, mediaLog+`<video id=v src="`+ms.URL+`/av.mp4"></video><audio id=a crossorigin src="`+ms.URL+`/audio.m4a"></audio>`)
	waitFor(t, p, `log.includes('v:canplaythrough') && log.includes('a:canplaythrough')`, "true")
	ms.mu.Lock()
	v, a := ms.headers["/av.mp4"], ms.headers["/audio.m4a"]
	ms.mu.Unlock()
	if v.Get("Sec-Fetch-Dest") != "video" || v.Get("Sec-Fetch-Mode") != "no-cors" || v.Get("Range") == "" || v.Get("Origin") != "" {
		t.Errorf("video request: %v", v)
	}
	if a.Get("Sec-Fetch-Dest") != "audio" || a.Get("Sec-Fetch-Mode") != "cors" || a.Get("Origin") == "" {
		t.Errorf("crossorigin audio request: %v", a)
	}
}
