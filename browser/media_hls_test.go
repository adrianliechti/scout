package browser

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Use the existing one-second MP4 test movie, with the two tracks on
// separate playlists. There is no dependency on an external streaming site.
func TestHLSRenditions(t *testing.T) {
	var unsupported atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		switch r.URL.Path {
		case "/start":
			http.Redirect(w, r, "/lists/main.m3u8", http.StatusFound)
		case "/lists/main.m3u8":
			fmt.Fprint(w, `#EXTM3U
#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID="stereo",DEFAULT=YES,URI="a.m3u8"
#EXT-X-STREAM-INF:BANDWIDTH=950000,CODECS="unknown.10"
bad.m3u8
#EXT-X-STREAM-INF:BANDWIDTH=600000,CODECS="avc1.4d400a,mp4a.40.2",AUDIO="stereo"
v.m3u8
`)
		case "/lists/bad.m3u8":
			unsupported.Store(true)
			http.NotFound(w, r)
		case "/lists/a.m3u8", "/lists/v.m3u8":
			kind := r.URL.Path[len("/lists/") : len("/lists/")+1]
			fmt.Fprintf(w, "#EXTM3U\n#EXT-X-TARGETDURATION:1\n#EXT-X-MAP:URI=\"../%s-init.m4s\"\n", kind)
			for i, d := range []float64{0.4, 0.4, 0.2} {
				fmt.Fprintf(w, "#EXTINF:%g,\n../%s-%d.m4s\n", d, kind, i+1)
			}
			fmt.Fprint(w, "#EXT-X-ENDLIST\n")
		default:
			http.FileServer(http.Dir("../internal/codec/mp4/testdata/dash")).ServeHTTP(w, r)
		}
	}))
	t.Cleanup(server.Close)
	p, host := newHostPage(t)
	loadHTML(t, p, mediaLog+`<video id=v muted><source src="`+server.URL+`/start" type="application/x-mpegURL"></video>`)
	waitFor(t, p, "v.readyState", "4")
	for expr, want := range map[string]string{
		`[v.videoWidth,v.videoHeight,v.seekable.length,v.buffered.length,v.currentSrc.endsWith('/start')].join()`: "64,48,1,1,true",
		`v.canPlayType('application/vnd.apple.mpegurl; codecs="avc1.4d400a,mp4a.40.2"')`:                          "probably",
		`v.canPlayType("application/x-mpegURL")`:                                                                  "maybe",
		`MediaSource.isTypeSupported("application/vnd.apple.mpegurl")`:                                            "false",
	} {
		if got := eval(t, p, expr); got != want {
			t.Errorf("%s: got %s, want %s", expr, got, want)
		}
	}
	if unsupported.Load() {
		t.Error("selected incompatible variant")
	}
	_, tracks, _, _, _, _ := host.player()
	if len(tracks) != 2 || tracks[0].Kind != "video" || tracks[1].Kind != "audio" {
		t.Fatalf("wrong tracks: %+v", tracks)
	}
	eval(t, p, "v.currentTime=0.75; v.play(); 0")
	waitFor(t, p, "log.includes('v:seeked') && log.includes('v:ended')", "true")
}

func TestHLSExpandedPlaylist(t *testing.T) {
	// Some servers compute a range before filling in a playlist's
	// relative URLs. The body contains the complete, expanded playlist.
	const prefix = "#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=1500\nchild.m3u8?"
	const query = "quality=high&label=one%2Btwo"
	var masters, children atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/master.m3u8":
			masters.Add(1)
			w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-%d/%d", len(prefix)-1, len(prefix)))
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			w.WriteHeader(http.StatusPartialContent)
			fmt.Fprintln(w, prefix+query)
		case "/child.m3u8":
			children.Add(1)
			if r.URL.RawQuery != query {
				t.Errorf("missing or changed query: %q", r.URL.RawQuery)
				http.Error(w, "gone", http.StatusGone)
				return
			}
			fmt.Fprint(w, "#EXTM3U\n#EXT-X-MAP:URI=\"v-init.m4s\"\n#EXTINF:0.4,\nv-1.m4s\n#EXT-X-ENDLIST\n")
		default:
			http.FileServer(http.Dir("../internal/codec/mp4/testdata/dash")).ServeHTTP(w, r)
		}
	}))
	t.Cleanup(server.Close)
	p := newMediaPage(t)
	loadHTML(t, p, mediaLog+`<video id=v preload=none><source id=s></video>`)
	eval(t, p, `log = []; v.oncanplay = () => v.play(); s.src = '`+server.URL+`/master.m3u8'; v.load(); 0`)
	waitFor(t, p, `log.includes('v:playing') || log.includes('s:error')`, "true")
	if masters.Load() != 1 || children.Load() != 1 || eval(t, p, `v.videoWidth`) != "64" {
		t.Fatalf("masters %d, children %d, events %s", masters.Load(), children.Load(), eval(t, p, "log.join()"))
	}
}

func TestHLSByteRangesAndFallback(t *testing.T) {
	data, err := os.ReadFile("../internal/codec/mp4/testdata/frag.mp4")
	if err != nil {
		t.Fatal(err)
	}
	split := bytes.Index(data, []byte("moof")) - 4
	var ranges, keys atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/private.m3u8":
			fmt.Fprint(w, "#EXTM3U\n#EXT-X-KEY:METHOD=AES-128,URI=\"key\"\n#EXTINF:1,\nmovie.mp4\n#EXT-X-ENDLIST\n")
		case "/key":
			keys.Add(1)
		case "/public.m3u8":
			fmt.Fprintf(w, "#EXTM3U\n#EXT-X-MAP:URI=\"movie.mp4\",BYTERANGE=\"%d@0\"\n#EXTINF:1,\n#EXT-X-BYTERANGE:%d@%d\nmovie.mp4\n#EXT-X-ENDLIST\n", split, len(data)-split, split)
		case "/movie.mp4":
			if r.Header.Get("Range") != "" {
				ranges.Add(1)
			}
			http.ServeContent(w, r, "movie.mp4", time.Time{}, bytes.NewReader(data))
		}
	}))
	t.Cleanup(server.Close)
	p := newMediaPage(t)
	loadHTML(t, p, mediaLog+`<video id=v><source src="`+server.URL+`/private.m3u8"><source src="`+server.URL+`/public.m3u8"></video>`)
	waitFor(t, p, "v.readyState", "4")
	if ranges.Load() != 2 || keys.Load() != 0 || eval(t, p, "v.currentSrc") != server.URL+"/public.m3u8" {
		t.Fatalf("ranges %d, key requests %d, source %s", ranges.Load(), keys.Load(), eval(t, p, "v.currentSrc"))
	}
}

func TestHLSSeekAndCancel(t *testing.T) {
	// A slow early read must not hold back an unbuffered seek. Each
	// segment starts a new timeline and repeats the first 0.4s of video.
	started, canceled := make(chan struct{}, 1), make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/index.m3u8":
			fmt.Fprint(w, "#EXTM3U\n#EXT-X-TARGETDURATION:1\n#EXT-X-MAP:URI=\"v-init.m4s\"\n")
			for i := range 60 {
				fmt.Fprintf(w, "#EXT-X-DISCONTINUITY\n#EXTINF:0.4,\npart%d.m4s\n", i)
			}
			fmt.Fprint(w, "#EXT-X-ENDLIST")
		case "/part1.m4s":
			started <- struct{}{}
			<-r.Context().Done()
			canceled <- struct{}{}
		default:
			if strings.HasPrefix(r.URL.Path, "/part") {
				r.URL.Path = "/v-1.m4s"
			}
			http.FileServer(http.Dir("../internal/codec/mp4/testdata/dash")).ServeHTTP(w, r)
		}
	}))
	t.Cleanup(server.Close)
	p, _ := newHostPage(t)
	loadHTML(t, p, mediaLog+`<video id=v></video>`)
	eval(t, p, `v.src='`+server.URL+`/index.m3u8';0`)
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("second segment not requested")
	}
	eval(t, p, "v.currentTime=22.9;0")
	waitFor(t, p, "log.includes('v:seeked') && v.currentTime===22.9", "true")
	select {
	case <-canceled:
	case <-time.After(5 * time.Second):
		t.Error("old segment request was not canceled")
	}
}

func TestHLSLive(t *testing.T) {
	var loads, middle atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/live" {
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			fmt.Fprint(w, "#EXTM3U\n#EXT-X-TARGETDURATION:1\n#EXT-X-MAP:URI=\"v-init.m4s\"\n")
			if loads.Add(1) == 1 {
				fmt.Fprint(w, "#EXT-X-MEDIA-SEQUENCE:123\n#EXTINF:0.4,\nv-1.m4s\n#EXTINF:0.4,\nv-2.m4s\n")
			} else {
				fmt.Fprint(w, "#EXT-X-MEDIA-SEQUENCE:124\n#EXTINF:0.4,\nv-2.m4s\n#EXTINF:0.2,\nv-3.m4s\n#EXT-X-ENDLIST\n")
			}
			return
		}
		if r.URL.Path == "/v-2.m4s" {
			middle.Add(1)
		}
		http.FileServer(http.Dir("../internal/codec/mp4/testdata/dash")).ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	p := newMediaPage(t)
	loadHTML(t, p, mediaLog+`<video id=v src="`+server.URL+`/live"></video>`)
	waitFor(t, p, "v.duration===Infinity && v.readyState>=3", "true")
	waitFor(t, p, "v.duration===1 && v.readyState===4", "true")
	if n := middle.Load(); n != 1 {
		t.Errorf("read overlapping segment %d times", n)
	}
}
