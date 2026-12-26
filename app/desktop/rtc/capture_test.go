package rtc

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/internal/codec"
	"github.com/adrianliechti/scout/internal/codec/mp4"
	"github.com/adrianliechti/scout/js"
)

func rtcPage(t *testing.T, options browser.Options) (*browser.Page, func(string) js.Value) {
	t.Helper()
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<!doctype html><title>WebRTC test</title>"))
	}))
	t.Cleanup(site.Close)
	b := browser.New(options)
	t.Cleanup(b.Close)
	p := b.NewPage()
	if err := p.Navigate(t.Context(), site.URL); err != nil {
		t.Fatal(err)
	}
	eval := func(script string) js.Value {
		t.Helper()
		var result js.Value
		var err error
		if doErr := p.Do(func(c *browser.Context) { result, err = c.Evaluate(script) }); doErr != nil {
			t.Fatal(doErr)
		}
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	return p, eval
}

type syntheticCapture struct {
	aac   bool
	video browser.MediaTrack
	frame []byte
}

func testCapture(t *testing.T) syntheticCapture {
	t.Helper()
	data, err := os.ReadFile("../../../internal/codec/mp4/testdata/av.mp4")
	if err != nil {
		t.Fatal(err)
	}
	movie, err := mp4.Open(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	for _, track := range movie.Tracks {
		if track.Kind != mp4.Video {
			continue
		}
		for _, frame := range track.Samples {
			if frame.Sync {
				return syntheticCapture{
					video: browser.MediaTrack{Kind: "video", Format: "avc1", Codec: "avc1", ConfigBox: "avcC",
						Config: track.Config, Timescale: 90000, Width: track.Width, Height: track.Height},
					frame: data[frame.Offset : frame.Offset+int64(frame.Size)],
				}
			}
		}
	}
	t.Fatal("test MP4 has no AVC keyframe")
	return syntheticCapture{}
}

func (syntheticCapture) Allow(context.Context, string, bool, bool) bool { return true }

func (c syntheticCapture) Capture(ctx context.Context, kind string, emit func(browser.MediaTrack, browser.MediaSample)) error {
	format := browser.MediaTrack{Kind: "audio", Format: "Opus", Codec: "opus", ConfigBox: "OpusHead",
		Config: codec.OpusHead(1, 48000), SampleRate: 48000, Timescale: 48000, Channels: 1}
	data, step := []byte{0xf8, 0xff, 0xfe}, 960
	if c.aac && kind == "audio" {
		format.Format, format.Codec = "mp4a", "mp4a.40.2"
		format.ConfigBox, format.Config = "esds", codec.ESDescriptor([]byte{0x11, 0x88})
		// A silent mono AAC-LC access unit.
		data, step = []byte{1, 0x18, 0x20, 7}, 1024
	}
	if kind == "video" {
		format, data, step = c.video, c.frame, 1800
	}
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for pts := int64(0); ; pts += int64(step) {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
			emit(format, browser.MediaSample{Data: data, PTS: pts, DTS: pts, Duration: uint32(step), Sync: true})
		}
	}
}

type captureHost struct {
	mu      sync.Mutex
	players map[int][]browser.MediaTrack
	audio   int
	video   int
}

func (h *captureHost) OpenPlayer(id int, tracks []browser.MediaTrack) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.players[id] = tracks
}

func (h *captureHost) Enqueue(id, index int, samples []browser.MediaSample) {
	h.mu.Lock()
	defer h.mu.Unlock()
	track := h.players[id][index]
	switch track.Kind {
	case "audio":
		h.audio += len(samples)
	case "video":
		h.video += len(samples)
	}
}

func (h *captureHost) Reformat(int, int, browser.MediaTrack)  {}
func (h *captureHost) Flush(int)                              {}
func (h *captureHost) SetPlayback(int, browser.MediaPlayback) {}
func (h *captureHost) ClosePlayer(int)                        {}

func TestHTMLMediaStream(t *testing.T) {
	p, eval := rtcPage(t, browser.Options{MediaCapture: testCapture(t)})
	host := &captureHost{players: make(map[int][]browser.MediaTrack)}
	p.SetMediaHost(host)
	eval(`(async () => {
	  const stream = await navigator.mediaDevices.getUserMedia({audio: true, video: true});
	  window.capture = stream;
	  const video = document.createElement('video');
	  video.autoplay = true;
	  document.body.appendChild(video);
	  video.srcObject = stream;
	  window.remoteView = video;
	})().catch(e => { window.testError = String(e); })`)
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if message, ok := eval("window.testError").AsString(); ok {
			t.Fatal(message)
		}
		host.mu.Lock()
		audio, video := host.audio, host.video
		host.mu.Unlock()
		playing := eval("window.remoteView && !remoteView.paused").Truthy()
		if audio > 2 && video > 2 && playing {
			valid := eval(`(() => {
			  const video = window.remoteView;
			  video.pause();
			  const position = video.currentTime;
			  video.currentTime = 100;
			  video.playbackRate = 2;
			  video.volume = 0.3;
			  video.muted = true;
			  return video.paused && video.srcObject.getTracks().length === 2 && video.videoWidth > 0 &&
			    video.videoHeight > 0 && video.duration === Infinity && video.seekable.length === 0 &&
			    video.buffered.length === 0 && video.currentTime === position && video.playbackRate === 1 &&
			    video.volume === 0.3 && video.muted;
			})()`).Truthy()
			if !valid {
				t.Fatal("live HTMLMediaElement properties did not follow the stream")
			}
			eval(`remoteView.play().then(() => {
			  window.resumeResult = 'playing';
			  remoteView.onended = () => { window.resumeResult = 'ended' };
			  capture.getTracks().forEach(t => t.stop());
			}, e => { window.resumeResult = String(e) })`)
			for time.Now().Before(deadline) {
				if state, _ := eval("window.resumeResult").AsString(); state == "ended" {
					return
				}
				time.Sleep(25 * time.Millisecond)
			}
			t.Fatal("live media did not resume or dispatch ended")
		}
		time.Sleep(25 * time.Millisecond)
	}
	host.mu.Lock()
	t.Errorf("remote playback received %d audio and %d video samples", host.audio, host.video)
	host.mu.Unlock()
	state, _ := eval(`JSON.stringify(window.capture?.getTracks().map(track => [track.kind, track.readyState]))`).AsString()
	t.Log(state)
}

// Record the original microphone stream, then let an HTML audio element
// play the blob. The clip must reach the media host as real audio packets.
func TestMicrophoneRecording(t *testing.T) {
	for _, mode := range []string{"stop", "track", "chunks", "mp4", "aac"} {
		t.Run(mode, func(t *testing.T) {
			input := testCapture(t)
			input.aac = mode == "aac"
			p, eval := rtcPage(t, browser.Options{MediaCapture: input, Audio: browser.ChromeAudio})
			host := &captureHost{players: make(map[int][]browser.MediaTrack)}
			p.SetMediaHost(host)
			eval(`(async mode => {
				const stream = await navigator.mediaDevices.getUserMedia({audio:true});
				const recorder = new MediaRecorder(stream, mode === 'mp4' ? {mimeType:'audio/mp4'} : {});
				const expected = mode === 'aac' ? 'audio/mp4;codecs=mp4a.40.2'
					: mode === 'mp4' ? 'audio/mp4;codecs=opus' : 'audio/webm;codecs=opus';
				const chunks = [];
				const sleep = ms => new Promise(resolve => setTimeout(resolve, ms));
				const stopped = new Promise((resolve,reject) => {
					recorder.ondataavailable = e => chunks.push(e.data);
					recorder.onstop = resolve;
					recorder.onerror = e => reject(e.error);
				});
				if (mode === 'chunks') {
					recorder.start(60);
					await sleep(130);
					recorder.pause();
					recorder.requestData();
					await sleep(60);
					recorder.resume();
				} else {
					recorder.start();
				}
				await sleep(180);
				if (mode === 'track') stream.getTracks()[0].stop();
				else recorder.stop();
				await stopped;
				stream.getTracks()[0].stop();
				if (mode === 'chunks' && chunks.filter(b => b.size > 0).length < 2) throw Error("missing chunks");
				const blob = new Blob(chunks, {type:recorder.mimeType});
				if (!blob.size || blob.type !== expected) throw Error("empty or mislabeled recording");
				const url = URL.createObjectURL(blob);
				const el = new Audio(url);
				document.body.append(el);
				await new Promise((resolve,reject) => {
					el.onended = resolve;
					el.onerror = () => reject(Error(el.error.message));
					el.play().catch(reject);
				});
				URL.revokeObjectURL(url);
				if (!(el.duration > 0 && el.duration < 10)) throw Error("bad duration " + el.duration);
				window.result = 'played';
			})('` + mode + `').catch(e => window.result=String(e))`)
			deadline := time.Now().Add(10 * time.Second)
			for time.Now().Before(deadline) {
				if result, ok := eval("window.result").AsString(); ok {
					if result != "played" {
						t.Fatal(result)
					}
					host.mu.Lock()
					defer host.mu.Unlock()
					if host.audio < 2 || host.video != 0 {
						t.Fatalf("got %d audio, %d video samples", host.audio, host.video)
					}
					return
				}
				time.Sleep(20 * time.Millisecond)
			}
			t.Fatal("recording or playback did not finish")
		})
	}
}
