package main

import (
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/internal/engine"
	"github.com/adrianliechti/scout/layout"
)

func TestVideoViewport(t *testing.T) {
	v := new(view)
	var changes []bool
	v.WatchVideo(7, func(visible bool) { changes = append(changes, visible) })
	r := layout.Rect{X: 12, Y: 1050, W: 320, H: 180}
	f := browser.CompositorFrame{ViewportWidth: 390, ViewportHeight: 600, LayersChanged: true,
		Layers: []browser.CompositorLayer{{Kind: browser.VideoLayer, Video: browser.VideoPlacement{Player: 7, Show: true, Rect: r}}}}
	v.videos.update(&f, 0)
	layers := f.Layers
	f.Layers, f.LayersChanged = nil, false
	v.videos.scroll(0, 340, 0, 1) // close enough to start the decoder
	v.videos.update(&f, 0)        // a stale frame must not reverse it
	v.videos.setHidden(true)
	v.videos.setHidden(false)
	v.videos.scroll(0, 1700, 0, 2)
	f.ScrollY = 1700
	v.videos.update(&f, 2)
	if !slices.Equal(changes, []bool{false, true, false, true, false}) {
		t.Fatalf("scroll and background changes: %v", changes)
	}
	changes = nil
	f.Layers, f.LayersChanged = layers, true
	l := &layers[0]
	l.Video.Stuck = true
	nan := math.NaN()
	l.Sticky = layout.StickyConstraint{Rect: r, Container: layout.Rect{W: 390, H: 2400},
		Inset: [4]float64{10, nan, nan, nan}, Width: 390, Height: 600, Viewport: true}
	v.videos.update(&f, 2)
	l.Video.Clip = layout.Rect{X: 380, Y: 1050, W: 10, H: 20}
	v.videos.update(&f, 2)
	l.Video = browser.VideoPlacement{Player: 7, Show: true, Fixed: true, Rect: layout.Rect{W: 320, H: 180}}
	v.videos.update(&f, 2)
	v.videos.update(&browser.CompositorFrame{Reset: true}, 2)
	v.WatchVideo(7, nil)
	v.videos.update(&f, 2)
	if !slices.Equal(changes, []bool{true, false, true, false}) {
		t.Fatalf("sticky, clipping, fixed and reset changes: %v", changes)
	}
}

func TestPlayerCapabilities(t *testing.T) {
	for _, test := range []struct{ vp9, av1 bool }{{}, {true, false}, {false, true}, {true, true}} {
		v, a := players(test.vp9, test.av1)
		types := map[string][]string{}
		for _, typ := range slices.Concat(v.Types, a.Types) {
			types[typ.MIME] = typ.Codecs
		}
		for _, mime := range []string{"video/mp4", "video/quicktime"} {
			cs := types[mime]
			if !slices.Contains(cs, "avc1") || !slices.Contains(cs, "mp4a.40.2") ||
				slices.Contains(cs, "vp09") != test.vp9 || slices.Contains(cs, "av01") != test.av1 {
				t.Errorf("%s with %+v: %v", mime, test, cs)
			}
		}
		webm := types["video/webm"]
		if slices.Contains(webm, "vp9") != test.vp9 || slices.Contains(webm, "av1") != test.av1 ||
			slices.Contains(webm, "opus") != (test.vp9 || test.av1) {
			t.Errorf("WebM with %+v: %v", test, webm)
		}
	}
}

func TestWebCodecs(t *testing.T) {
	for _, tc := range []struct {
		track            browser.MediaTrack
		always, hardware bool
	}{
		{browser.MediaTrack{Kind: "video", Codec: "avc1.640015"}, true, true},
		{browser.MediaTrack{Kind: "video", Codec: "avc1.640015", CodedWidth: 8192, CodedHeight: 8192}, false, false},
		{browser.MediaTrack{Kind: "video", Codec: "vp09.00.10.08", CodedWidth: 640, CodedHeight: 360}, false, true},
		{browser.MediaTrack{Kind: "video", Codec: "av01.0.04M.08", CodedWidth: 640, CodedHeight: 360}, false, true},
		{browser.MediaTrack{Kind: "video", Codec: "hvc1.1.6.L93.B0"}, true, true},
		{browser.MediaTrack{Kind: "video", Codec: "av01.0.04M.08"}, false, true},
		{browser.MediaTrack{Kind: "video", Codec: "vp09.00.10.08"}, false, true},
		{browser.MediaTrack{Kind: "video", Codec: "vp8", CodedWidth: 640, CodedHeight: 360}, false, false},
		{browser.MediaTrack{Kind: "audio", Codec: "mp4a.40.2", Channels: 2, SampleRate: 48000}, true, true},
		{browser.MediaTrack{Kind: "audio", Codec: "mp4a.40.2", Channels: 6, SampleRate: 48000}, false, false},
		{browser.MediaTrack{Kind: "audio", Codec: "mp3", Channels: 2, SampleRate: 44100}, true, true},
		{browser.MediaTrack{Kind: "audio", Codec: "mp3", Channels: 3, SampleRate: 44100}, false, false},
		{browser.MediaTrack{Kind: "audio", Codec: "opus", Channels: 1, SampleRate: 48000}, true, true},
		{browser.MediaTrack{Kind: "audio", Codec: "opus", Channels: 2, SampleRate: 48000}, true, true},
		{browser.MediaTrack{Kind: "audio", Codec: "opus", Channels: 6, SampleRate: 48000}, false, false},
		{browser.MediaTrack{Kind: "audio", Codec: "flac", Channels: 1, SampleRate: 48000}, false, false},
	} {
		if canDecode(tc.track, false, false) != tc.always || canDecode(tc.track, true, true) != tc.hardware {
			t.Errorf("unexpected capabilities for %+v", tc.track)
		}
	}
}

type mediaScreen struct {
	*testScreen
	tracks  chan []browser.MediaTrack
	frames  chan browser.VideoPlacement
	samples chan int
	play    chan browser.MediaPlayback
	closed  chan int
}

func (*mediaScreen) players() (*browser.VideoPlayer, *browser.AudioPlayer) {
	return players(false, false)
}
func (s *mediaScreen) OpenPlayer(_ int, tracks []browser.MediaTrack) { s.tracks <- tracks }
func (s *mediaScreen) Enqueue(_, index int, samples []browser.MediaSample) {
	if len(samples) > 0 && len(samples[0].Data) > 0 {
		s.samples <- index
	}
}
func (*mediaScreen) Reformat(int, int, browser.MediaTrack)        {}
func (*mediaScreen) Flush(int)                                    {}
func (s *mediaScreen) SetPlayback(_ int, p browser.MediaPlayback) { s.play <- p }
func (s *mediaScreen) ClosePlayer(id int)                         { s.closed <- id }
func (s *mediaScreen) draw(f browser.CompositorFrame, scroll engine.ScrollState) {
	for _, l := range f.Layers {
		if l.Kind == browser.VideoLayer {
			s.frames <- l.Video
		}
	}
}

// Load an embedded player through the app's actual tab. This exercises the
// browser's media host binding, track selection and layer placement together.
func TestEmbeddedVideo(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, `<!doctype html><body style="margin:0">
				<iframe style="display:block;border:none;margin:30px 12px;width:300px;height:140px" src="/embed"></iframe>`)
		case "/embed":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, `<!doctype html><body style="margin:0">
				<video muted autoplay playsinline controls style="display:block;width:320px;height:180px" src="/test.mp4"></video>`)
		case "/test.mp4":
			w.Header().Set("Content-Type", "video/mp4")
			http.ServeFile(w, r, "../../internal/codec/mp4/testdata/faststart.mp4")
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	s := &mediaScreen{testScreen: newScreen(), tracks: make(chan []browser.MediaTrack, 4),
		frames: make(chan browser.VideoPlacement, 16), samples: make(chan int, 16),
		play: make(chan browser.MediaPlayback, 16), closed: make(chan int, 4)}
	v := new(view)
	v.open(s, 390, 600, 2, false, device{major: 17})
	defer v.close()
	waitFor(t, s.locations, func(l engine.Location) bool { return !l.Loading && l.Title == "Scout" })
	v.input("navigate", server.URL+"/")
	tracks := waitFor(t, s.tracks, func(t []browser.MediaTrack) bool { return len(t) > 0 })
	if len(tracks) != 2 {
		t.Fatalf("got %d tracks, want H.264 and AAC", len(tracks))
	}
	got := map[string]bool{}
	for len(got) < len(tracks) {
		index := waitFor(t, s.samples, func(int) bool { return true })
		got[strings.Split(tracks[index].Codec, ".")[0]] = true
	}
	if !got["avc1"] || !got["mp4a"] {
		t.Errorf("unexpected codecs: %v", got)
	}
	waitFor(t, s.play, func(p browser.MediaPlayback) bool { return p.Muted && p.Rate == 1 })
	video := waitFor(t, s.frames, func(p browser.VideoPlacement) bool { return p.Show })
	if video.Rect.X != 12 || video.Rect.Y != 30 || video.Rect.W != 320 || video.Clip.W != 300 || video.Clip.H != 140 {
		t.Fatalf("wrong iframe placement: %+v", video)
	}
	v.input("home", "")
	waitFor(t, s.closed, func(id int) bool { return id == video.Player })
}
