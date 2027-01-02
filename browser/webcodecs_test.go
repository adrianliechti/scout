package browser

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"sync"
	"testing"

	"github.com/adrianliechti/scout/internal/codec"
	"github.com/adrianliechti/scout/internal/codec/mp4"
)

// codecHost is a fake CodecHost: it "decodes" on its own goroutine, in
// decoding order, a video sample to a 4×2 I420 picture whose luma is the
// sample's first byte, an audio one to 4 stereo frames.
type codecHost struct {
	*fakeHost
	formats map[string]bool // what it decodes
	cmu     sync.Mutex
	work    chan func()
	stop    chan struct{}
	tracks  map[int][]MediaTrack // opened, then reformatted
	given   map[int][]MediaSample
	outs    map[int]DecoderOutput
	closed  map[int]bool
	fail    bool // the next sample fails
}

func newCodecHost(formats ...string) *codecHost {
	h := &codecHost{fakeHost: newFakeHost(), formats: map[string]bool{}, work: make(chan func(), 1024), stop: make(chan struct{}),
		tracks: map[int][]MediaTrack{}, given: map[int][]MediaSample{}, outs: map[int]DecoderOutput{}, closed: map[int]bool{}}
	for _, f := range formats {
		h.formats[f] = true
	}
	go func() {
		for {
			select {
			case fn := <-h.work:
				fn()
			case <-h.stop:
				return
			}
		}
	}()
	return h
}

func (h *codecHost) Decodes(t MediaTrack) bool { return h.formats[t.Format] }

func (h *codecHost) OpenDecoder(id int, t MediaTrack, out DecoderOutput) {
	h.cmu.Lock()
	defer h.cmu.Unlock()
	h.tracks[id] = append(h.tracks[id], t)
	h.outs[id] = out
}

func (h *codecHost) ReformatDecoder(id int, t MediaTrack) {
	h.cmu.Lock()
	defer h.cmu.Unlock()
	h.tracks[id] = append(h.tracks[id], t)
}

func (h *codecHost) Decode(id int, s MediaSample) {
	h.cmu.Lock()
	defer h.cmu.Unlock()
	s.Data = bytes.Clone(s.Data)
	h.given[id] = append(h.given[id], s)
	out, t, fail := h.outs[id], h.tracks[id][len(h.tracks[id])-1], h.fail
	h.fail = false
	h.do(func() {
		switch {
		case fail:
			out.Failed("")
		case t.Kind == "video":
			y := []byte{s.Data[0], s.Data[0], s.Data[0], s.Data[0], s.Data[0], s.Data[0], s.Data[0], s.Data[0]}
			out.Picture(DecodedPicture{Timestamp: s.PTS, Format: "I420", Width: 4, Height: 2,
				Planes: [][]byte{y, {128, 128}, {128, 128}}, Strides: []int{4, 2, 2}, Matrix: "bt709", FullRange: true})
		default:
			out.Audio(DecodedAudio{Timestamp: s.PTS, SampleRate: 48000, Channels: 2, Data: []float32{0.5, 0.5, 0.5, 0.5, -0.5, -0.5, -0.5, -0.5}})
		}
	})
}

// do runs fn on the host's goroutine, in order.
func (h *codecHost) do(fn func()) {
	select {
	case h.work <- fn:
	case <-h.stop:
	}
}

func (h *codecHost) FlushDecoder(id int) {
	h.cmu.Lock()
	out := h.outs[id]
	h.cmu.Unlock()
	h.do(out.Flushed)
}

func (h *codecHost) CloseDecoder(id int) {
	h.cmu.Lock()
	defer h.cmu.Unlock()
	h.closed[id] = true
}

// decoder returns the decoder opened last: its tracks and samples.
func (h *codecHost) decoder() (id int, tracks []MediaTrack, given []MediaSample, closed bool) {
	h.cmu.Lock()
	defer h.cmu.Unlock()
	for i := range h.tracks {
		if i > id {
			id = i
		}
	}
	return id, h.tracks[id], h.given[id], h.closed[id]
}

func newCodecPage(t *testing.T, formats ...string) (*Page, *codecHost) {
	t.Helper()
	p := newMediaPage(t)
	h := newCodecHost(formats...)
	t.Cleanup(func() { close(h.stop) })
	p.SetMediaHost(h)
	return p, h
}

// avcChunks is av.mp4's video: its avcC and samples, for pages.
func avcChunks(t *testing.T) (track *mp4.Track, js string) {
	t.Helper()
	f, err := os.Open("../internal/codec/mp4/testdata/av.mp4")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	st, _ := f.Stat()
	m, err := mp4.Open(f, st.Size())
	if err != nil {
		t.Fatal(err)
	}
	for _, tr := range m.Tracks {
		if tr.Kind != mp4.Video {
			continue
		}
		type chunk struct {
			Data      string `json:"data"`
			Key       bool   `json:"key"`
			Timestamp int64  `json:"timestamp"`
			Duration  int64  `json:"duration"`
		}
		var chunks []chunk
		for _, s := range tr.Samples {
			data := make([]byte, s.Size)
			if _, err := f.ReadAt(data, s.Offset); err != nil {
				t.Fatal(err)
			}
			us := func(v int64) int64 { return v * 1_000_000 / int64(tr.Timescale) }
			chunks = append(chunks, chunk{base64.StdEncoding.EncodeToString(data), s.Sync, us(s.PTS), us(int64(s.Duration))})
		}
		b, _ := json.Marshal(chunks)
		return tr, fmt.Sprintf(`window.avcC = Uint8Array.from(atob(%q), c => c.charCodeAt(0));
window.chunks = %s.map(c => new EncodedVideoChunk({ type: c.key ? 'key' : 'delta', timestamp: c.timestamp, duration: c.duration, data: Uint8Array.from(atob(c.data), x => x.charCodeAt(0)) }));
'ok'`, base64.StdEncoding.EncodeToString(tr.Config), b)
	}
	t.Fatal("no video")
	return nil, ""
}

// decoderLog defines window.decode(kind, config, chunks): it decodes
// them, flushes, and records the outputs and errors in window.log.
const decoderLog = `
window.log = [];
window.frames = [];
window.decode = async (Cls, config, chunks, opts = {}) => {
  const d = new Cls({
    output: o => { frames.push(o); log.push(o instanceof VideoFrame ? 'frame ' + o.timestamp : 'audio ' + o.timestamp + ' ' + o.numberOfFrames + ' ' + o.format); },
    error: e => log.push('error ' + e.name + ': ' + e.message),
  });
  window.dec = d;
  d.ondequeue = () => { window.dequeues = (window.dequeues || 0) + 1; };
  d.configure(config);
  let most = 0;
  for (const c of chunks) { d.decode(c); most = Math.max(most, d.decodeQueueSize); }
  window.most = most;
  if (opts.noFlush) return;
  try { await d.flush(); log.push('flushed'); } catch (e) { log.push('flush ' + e.name); }
};
'ok'`

func TestWebCodecsSupport(t *testing.T) {
	supported := func(p *Page, cls, config string) string {
		eval(t, p, `window.out = 'pending'; `+cls+`.isConfigSupported(`+config+`).then(r => { out = String(r.supported); }, e => { out = e.name; }); 0`)
		waitFor(t, p, `out === 'pending' ? 'pending' : 'done'`, "done")
		return eval(t, p, `out`)
	}
	headless := newMediaPage(t)
	p, _ := newCodecPage(t, "avc1", "vp09", "mp4a", "Opus")
	none := New(Options{})
	t.Cleanup(none.Close)
	off := none.NewPage()
	off.SetMediaHost(newCodecHost("avc1"))
	for _, c := range []struct {
		cls, config              string
		headless, host, disabled string
	}{
		{"VideoDecoder", `{ codec: 'avc1.64001f' }`, "true", "true", "false"},
		{"VideoDecoder", `{ codec: 'avc1.64001f', description: avcC }`, "true", "true", "false"},
		{"VideoDecoder", `{ codec: 'avc1.7a001f' }`, "false", "true", "false"}, // (4:2:2)
		{"VideoDecoder", `{ codec: 'avc1.6400' }`, "false", "false", "false"},
		{"VideoDecoder", `{ codec: 'vp09.00.10.08' }`, "false", "true", "false"},
		{"VideoDecoder", `{ codec: 'vp9' }`, "false", "false", "false"},
		{"VideoDecoder", `{ codec: 'hvc1.1.6.L93.B0' }`, "false", "false", "false"},
		{"VideoDecoder", `{ codec: 'av01.0.04M.08' }`, "false", "false", "false"},
		{"VideoDecoder", `{ codec: '' }`, "TypeError", "TypeError", "TypeError"},
		{"AudioDecoder", `{ codec: 'mp4a.40.2', sampleRate: 44100, numberOfChannels: 2 }`, "false", "true", "false"},
		{"AudioDecoder", `{ codec: 'opus', sampleRate: 48000, numberOfChannels: 2 }`, "false", "true", "false"},
		{"AudioDecoder", `{ codec: 'opus', sampleRate: 48000, numberOfChannels: 6 }`, "false", "false", "false"},
		{"AudioDecoder", `{ codec: 'pcm-s16', sampleRate: 8000, numberOfChannels: 1 }`, "true", "true", "false"},
		{"AudioDecoder", `{ codec: 'ulaw', sampleRate: 8000, numberOfChannels: 1 }`, "true", "true", "false"},
		{"AudioDecoder", `{ codec: 'vorbis', sampleRate: 48000, numberOfChannels: 2 }`, "false", "false", "false"},
		{"VideoEncoder", `{ codec: 'avc1.64001f', width: 64, height: 64 }`, "false", "false", "false"},
	} {
		for _, pc := range []struct {
			p    *Page
			want string
		}{{headless, c.headless}, {p, c.host}, {off, c.disabled}} {
			eval(t, pc.p, `window.avcC = new Uint8Array([1, 0x64, 0, 0x1f, 0xff, 0xe0, 0]); 0`)
			if got := supported(pc.p, c.cls, c.config); got != pc.want {
				t.Errorf("%s.isConfigSupported(%s) = %s, want %s", c.cls, c.config, got, pc.want)
			}
		}
	}
	// A configuration nobody decodes closes the decoder.
	eval(t, headless, decoderLog)
	eval(t, headless, `decode(VideoDecoder, { codec: 'vp8' }, []); 0`)
	waitFor(t, headless, `log.join()`, "error NotSupportedError: Unsupported configuration.,flush NotSupportedError")
}

func TestVideoDecoder(t *testing.T) {
	p, host := newCodecPage(t, "avc1")
	tr, setup := avcChunks(t)
	eval(t, p, setup)
	eval(t, p, decoderLog)
	eval(t, p, `decode(VideoDecoder, { codec: 'avc1.4d401e', description: avcC, codedWidth: 64, codedHeight: 48 }, chunks); 0`)
	waitFor(t, p, `log[log.length - 1]`, "flushed")
	// The frames come in presentation order, all of them, then the flush.
	var want []string
	var pts []int64
	for _, s := range tr.Samples {
		pts = append(pts, s.PTS*1_000_000/int64(tr.Timescale))
	}
	for i := 1; i < len(pts); i++ {
		for j := i; j > 0 && pts[j] < pts[j-1]; j-- {
			pts[j], pts[j-1] = pts[j-1], pts[j]
		}
	}
	for _, v := range pts {
		want = append(want, fmt.Sprint("frame ", v))
	}
	want = append(want, "flushed")
	if got := eval(t, p, `log.join()`); got != joinComma(want) {
		t.Errorf("log = %s\nwant %s", got, joinComma(want))
	}
	// The host got the avcC, and the samples in decoding order with their
	// timestamps; it was saturated at 4.
	_, tracks, given, _ := host.decoder()
	if len(tracks) != 1 || tracks[0].Format != "avc1" || !bytes.Equal(tracks[0].Config, tr.Config) || tracks[0].Timescale != 1_000_000 || tracks[0].Width != 64 {
		t.Errorf("track = %+v", tracks)
	}
	if len(given) != len(tr.Samples) || !given[0].Sync || given[1].Sync {
		t.Errorf("%d samples given, want %d", len(given), len(tr.Samples))
	}
	if got := eval(t, p, `[most > 0, dequeues > 0, dec.decodeQueueSize, dec.state].join()`); got != "true,true,0,configured" {
		t.Errorf("queue: %s", got)
	}
	// The frames: their format, size, color, timing, and pixels.
	for _, c := range []struct{ expr, want string }{
		{`(() => { const f = frames[1]; return [f.format, f.codedWidth, f.codedHeight, f.displayWidth, f.displayHeight, f.timestamp, f.duration > 0, f.colorSpace.matrix, f.colorSpace.fullRange].join(); })()`,
			fmt.Sprint("I420,4,2,4,2,", pts[1], ",true,bt709,true")},
		{`(() => { const cv = document.createElement('canvas'); const x = cv.getContext('2d'); x.drawImage(frames[0], 0, 0); return x.getImageData(0, 0, 1, 1).data[3]; })()`, "255"},
	} {
		if got := eval(t, p, c.expr); got != c.want {
			t.Errorf("%s = %q, want %q", c.expr, got, c.want)
		}
	}
	// reset drops what is pending; close closes the host's decoder.
	eval(t, p, `log = []; dec.decode(chunks[0]); dec.reset(); window.st = dec.state; 0`)
	waitFor(t, p, `st + ':' + log.join()`, "unconfigured:")
	if _, _, _, closed := host.decoder(); !closed {
		t.Error("reset left the host's decoder open")
	}
}

func joinComma(s []string) string {
	out := ""
	for i, v := range s {
		if i > 0 {
			out += ","
		}
		out += v
	}
	return out
}

func TestVideoDecoderAnnexB(t *testing.T) {
	p, host := newCodecPage(t, "avc1")
	tr, setup := avcChunks(t)
	eval(t, p, setup)
	eval(t, p, decoderLog)
	// The key frame in Annex B, its parameter sets in band.
	sps, pps := codec.AVCParameterSets(tr.Config)
	key := append(append(append([]byte{0, 0, 0, 1}, sps[0]...), append([]byte{0, 0, 0, 1}, pps[0]...)...), 0, 0, 0, 1)
	f, _ := os.Open("../internal/codec/mp4/testdata/av.mp4")
	defer f.Close()
	s := tr.Samples[0]
	raw := make([]byte, s.Size)
	f.ReadAt(raw, s.Offset)
	var nalus [][]byte
	for b := raw; len(b) >= 4; {
		n := int(b[0])<<24 | int(b[1])<<16 | int(b[2])<<8 | int(b[3])
		nalus = append(nalus, b[4:4+n])
		b = b[4+n:]
	}
	for i, u := range nalus {
		if i > 0 {
			key = append(key, 0, 0, 1)
		}
		key = append(key, u...)
	}
	eval(t, p, `window.key = new EncodedVideoChunk({ type: 'key', timestamp: 0, data: Uint8Array.from(atob('`+base64.StdEncoding.EncodeToString(key)+`'), c => c.charCodeAt(0)) }); 0`)
	eval(t, p, `decode(VideoDecoder, { codec: 'avc1.4d401e' }, [key]); 0`)
	waitFor(t, p, `log.join()`, "frame 0,flushed")
	_, tracks, given, _ := host.decoder()
	if len(tracks) != 1 || !bytes.Equal(tracks[0].Config, codec.AVCConfig(sps, pps)) {
		t.Errorf("tracks = %+v\nwant avcC % x", tracks, codec.AVCConfig(sps, pps))
	}
	if len(given) != 1 || !bytes.Equal(given[0].Data, codec.LengthPrefixed(nalus)) {
		t.Errorf("samples = %+v\nwant % x", given, codec.LengthPrefixed(nalus))
	}
	// A key frame without parameter sets can't start a stream.
	eval(t, p, `log = []; decode(VideoDecoder, { codec: 'avc1.4d401e' }, [new EncodedVideoChunk({ type: 'key', timestamp: 0, data: new Uint8Array([0, 0, 1, 0x65, 1]) })]); 0`)
	waitFor(t, p, `log.join()`, "error EncodingError: A key frame is required to have SPS and PPS.,flush EncodingError")
}

func TestVideoDecoderErrors(t *testing.T) {
	p, host := newCodecPage(t, "vp09")
	eval(t, p, decoderLog)
	eval(t, p, `window.vp9 = (ts, key) => new EncodedVideoChunk({ type: key ? 'key' : 'delta', timestamp: ts, data: new Uint8Array([ts / 10 + 16]) }); 0`)
	eval(t, p, `decode(VideoDecoder, { codec: 'vp09.00.10.08', displayAspectWidth: 4, displayAspectHeight: 1, rotation: 90 }, [vp9(0, true), vp9(10)]); 0`)
	waitFor(t, p, `log.join()`, "frame 0,frame 10,flushed")
	if got := eval(t, p, `[frames[0].displayWidth, frames[0].displayHeight, frames[0].rotation].join()`); got != "2,8,90" {
		t.Errorf("display = %s", got)
	}
	_, tracks, _, _ := host.decoder()
	if len(tracks) != 1 || tracks[0].ConfigBox != "vpcC" || !bytes.Equal(tracks[0].Config, codec.VPCC("vp09.00.10.08")) {
		t.Errorf("track = %+v", tracks)
	}
	// A decoding error closes the decoder with EncodingError.
	host.cmu.Lock()
	host.fail = true
	host.cmu.Unlock()
	eval(t, p, `log = []; dec.decode(vp9(20, true)); 0`)
	waitFor(t, p, `log.join() + ':' + dec.state`, "error EncodingError: Decoding error.:closed")
	// Reconfiguring keeps the decoder: the host reformats it.
	eval(t, p, `log = []; decode(VideoDecoder, { codec: 'vp09.00.10.08' }, [vp9(0, true)], { noFlush: true }).then(() => { dec.configure({ codec: 'vp09.02.10.10' }); dec.decode(vp9(10, true)); return dec.flush(); }).then(() => log.push('flushed')); 0`)
	waitFor(t, p, `log.join()`, "frame 0,frame 10,flushed")
	if _, tracks, _, _ := host.decoder(); len(tracks) != 2 || tracks[1].Codec != "vp09.02.10.10" {
		t.Errorf("reformatted: %+v", tracks)
	}
}

func TestVideoDecoderValueHost(t *testing.T) {
	p, host := newCodecPage(t, "vp09")
	p.SetMediaHost(struct {
		*codecHost
		options []string
	}{host, nil})
	eval(t, p, decoderLog)
	eval(t, p, `
const config = {codec: 'vp09.00.10.08'};
const input = timestamp => new EncodedVideoChunk({type: 'key', timestamp, data: new Uint8Array([16])});
decode(VideoDecoder, config, [input(0)], {noFlush: true});
dec.configure(config);
dec.decode(input(1));
dec.flush().then(() => log.push('flushed')); 0`)
	waitFor(t, p, `log.join()`, "frame 0,frame 1,flushed")
}

// VP9's size comes with its key frames, whatever the page configured; that of
// several layers only when it is larger.
func TestVP9Size(t *testing.T) {
	p, host := newCodecPage(t, "vp09")
	eval(t, p, decoderLog)
	// A key frame of 386×218, one of 642×218, and the first again. The last
	// is of a chunk of two frames.
	eval(t, p, `window.key = (ts, w, ...index) => new EncodedVideoChunk({ type: 'key', timestamp: ts, data: new Uint8Array([0x82, 0x49, 0x83, 0x42, 0, w, 0x10, 0x0d, 0x96, 4, 0x38, 0x24, ...index]) }); 0`)
	sizes := func() (out []int) {
		_, tracks, _, _ := host.decoder()
		for _, tr := range tracks {
			out = append(out, tr.CodedWidth, tr.CodedHeight)
		}
		return out
	}
	eval(t, p, `decode(VideoDecoder, { codec: 'vp09.00.10.08' }, [key(0, 0x18), key(10, 0x18), key(20, 0x28), key(30, 0x18)]); 0`)
	waitFor(t, p, `log.join()`, "frame 0,frame 10,frame 20,frame 30,flushed")
	if got := sizes(); !slices.Equal(got, []int{386, 218, 642, 218, 386, 218}) {
		t.Errorf("sizes = %v", got)
	}
	for _, c := range []struct {
		chunk string
		want  []int
	}{
		{`key(0, 0x18)`, []int{386, 218}},
		{`key(0, 0x18, 0xc1, 6, 6, 0xc1)`, []int{640, 360}},
		{`key(0, 0x18, 0xc1, 7, 7, 0xc1)`, []int{386, 218}}, // unrelated marker bytes
	} {
		eval(t, p, `log = []; decode(VideoDecoder, { codec: 'vp09.00.10.08', codedWidth: 640, codedHeight: 360 }, [`+c.chunk+`]); 0`)
		waitFor(t, p, `log.join()`, "frame 0,flushed")
		if got := sizes(); !slices.Equal(got, c.want) {
			t.Errorf("%s: configured size = %v, want %v", c.chunk, got, c.want)
		}
	}
}

func TestAudioDecoder(t *testing.T) {
	p, host := newCodecPage(t, "mp4a")
	eval(t, p, decoderLog)
	// PCM decodes in the page: to f32-planar.
	eval(t, p, `decode(AudioDecoder, { codec: 'pcm-s16', sampleRate: 8000, numberOfChannels: 2 }, [new EncodedAudioChunk({ type: 'key', timestamp: 5, data: new Int16Array([16384, -16384, 8192, 0]) })]); 0`)
	waitFor(t, p, `log.join()`, "audio 5 2 f32-planar,flushed")
	eval(t, p, `window.out = 'pending'; (() => { const a = frames[0]; const l = new Float32Array(2), r = new Float32Array(2); a.copyTo(l, { planeIndex: 0 }); a.copyTo(r, { planeIndex: 1 }); const i = new Int16Array(4); a.copyTo(i, { planeIndex: 0, format: 's16' }); out = [a.sampleRate, a.duration, ...l, ...r, ...i].join(); })(); 0`)
	if got := eval(t, p, `out`); got != "8000,250,0.5,0.25,-0.5,0,16384,-16384,8192,0" {
		t.Errorf("pcm = %s", got)
	}
	if got := eval(t, p, `(() => {
		try { frames[0].allocationSize({planeIndex: 0, format: 'constructor'}); return 'accepted' }
		catch (e) { return e.name }
	})()`); got != "TypeError" {
		t.Errorf("invalid audio format = %s", got)
	}
	eval(t, p, `log = []; frames = []; decode(AudioDecoder, { codec: 'ulaw', sampleRate: 8000, numberOfChannels: 1 }, [new EncodedAudioChunk({ type: 'key', timestamp: 0, data: new Uint8Array([0xFF, 0x80, 0x00]) })]); 0`)
	waitFor(t, p, `log.join()`, "audio 0 3 f32-planar,flushed")
	eval(t, p, `(() => { const v = new Float32Array(3); frames[0].copyTo(v, { planeIndex: 0 }); out = Array.from(v, x => Math.round(x * 32768)).join(); })(); 0`)
	if got := eval(t, p, `out`); got != "0,32124,-32124" {
		t.Errorf("ulaw = %s", got)
	}
	// AAC in ADTS: the host gets raw frames and the ES_Descriptor.
	eval(t, p, `log = []; decode(AudioDecoder, { codec: 'mp4a.40.2', sampleRate: 44100, numberOfChannels: 2 }, [new EncodedAudioChunk({ type: 'key', timestamp: 0, data: new Uint8Array([0xFF, 0xF1, 0x50, 0x80, 0x01, 0x3F, 0xFC, 0xAA, 0xBB]) })]); 0`)
	waitFor(t, p, `log.join()`, "audio 0 4 f32-planar,flushed")
	_, tracks, given, _ := host.decoder()
	if len(tracks) != 1 || !bytes.Equal(tracks[0].Config, codec.ESDescriptor([]byte{0x12, 0x10})) || tracks[0].ObjectType != 0x40 {
		t.Errorf("track = %+v", tracks)
	}
	if len(given) != 1 || !bytes.Equal(given[0].Data, []byte{0xAA, 0xBB}) {
		t.Errorf("samples = %+v", given)
	}
}

func TestWebCodecsWorker(t *testing.T) {
	p, _ := newCodecPage(t)
	eval(t, p, `window.out = 'pending';
const src = "const d = new AudioDecoder({ output: a => { const f = new VideoFrame(new Uint8Array(8 * 4 * 4), { format: 'RGBA', codedWidth: 8, codedHeight: 4, timestamp: a.timestamp }); postMessage({ frames: a.numberOfFrames, frame: f }, [f]); }, error: e => postMessage(String(e)) });" +
  "d.configure({ codec: 'pcm-u8', sampleRate: 8000, numberOfChannels: 1 }); d.decode(new EncodedAudioChunk({ type: 'key', timestamp: 7, data: new Uint8Array([128, 255]) })); d.flush();";
const w = new Worker(URL.createObjectURL(new Blob([src])));
w.onmessage = e => { const f = e.data.frame; out = [e.data.frames, f instanceof VideoFrame, f.format, f.codedWidth, f.timestamp].join(); };
w.onerror = e => { out = 'error ' + e.message; };
0`)
	waitFor(t, p, `out`, "2,true,RGBA,8,7")
}

// The receiving realm loads the codecs on demand. A transfer closes just
// the original object, and a clone may still use the same resource.
func TestWebCodecsMessages(t *testing.T) {
	p, _ := policyPage(t, &policySite{pages: map[string]string{
		"page.test/":     "\n\n<!doctype html>",
		"page.test/w.js": "\n\nonmessage = e => postMessage(e.data);",
	}}, Options{}, "https://page.test/")
	eval(t, p, `
		const w = new Worker('/w.js');
		const echo = (m, transfer) => new Promise((resolve, reject) => {
			w.onmessage = e => resolve(e.data);
			w.onerror = w.onmessageerror = reject;
			w.postMessage(m, transfer);
		});
		const sound = () => new AudioData({format: 's16', sampleRate: 8000, timestamp: 12, numberOfChannels: 1,
			numberOfFrames: 2, data: new Int16Array([7, -8])});
		const video = () => new VideoFrame(new Uint8Array([1,2,3,4,5,6]), {format: 'I420', codedWidth: 2,
			codedHeight: 2, timestamp: 8, rotation: 90, duration: 12, metadata: {rtpTimestamp: 99}});
		const a = new EncodedAudioChunk({type:'key', timestamp: 2, data: new Uint8Array([5,6])});
		const v = new EncodedVideoChunk({type:'delta', timestamp: -1, duration: 3, data: new Uint8Array([7,8])}); 0`)
	for _, tt := range []struct{ name, src, want string }{
		{"chunks", `
			const [x,y,z] = await echo([a,v,a]), b = new Uint8Array(4);
			x.copyTo(b); y.copyTo(b.subarray(2));
			[x instanceof EncodedAudioChunk, y instanceof EncodedVideoChunk, x===z, x.timestamp, x.duration, y.type, y.timestamp, y.duration, ...b].join()`,
			"true,true,true,2,,delta,-1,3,5,6,7,8"},
		{"audio", `
			const x = sound(), y = await echo(x), z = await echo(x, [x]);
			const b = new Int16Array(2);
			z.copyTo(b, {planeIndex: 0});
			[x.format, y instanceof AudioData, y.format, z.timestamp, z.sampleRate, z.numberOfFrames, ...b].join()`,
			",true,s16,12,8000,2,7,-8"},
		{"video", `
			const x = video(), c = x.clone(), y = await echo(x, [x]), b = new Uint8Array(6);
			c.close(); await y.copyTo(b);
			[x.format, y instanceof VideoFrame, y.format, y.rotation, y.duration, y.metadata().rtpTimestamp, ...b].join()`,
			",true,I420,90,12,99,1,2,3,4,5,6"},
		{"other realm", `
			const f = document.body.appendChild(document.createElement('iframe')), realm = f.contentWindow;
			const x = video(), y = sound(), b = new Uint8Array(6);
			const [p,q,r] = realm.structuredClone([x,y,v], {transfer: [x,y]});
			const result = [x.format, y.format, p instanceof realm.VideoFrame, q instanceof realm.AudioData, r instanceof realm.EncodedVideoChunk];
			const copy = structuredClone(p);
			f.remove();
			await copy.copyTo(b);
			[...result, copy.format, ...b].join()`, ",,true,true,true,I420,1,2,3,4,5,6"},
		{"failed transfer", `
			const x = video(), y = sound(), errors = [];
			y.close();
			for (const transfer of [[x, x], [x, y], [x, v]]) {
				try { structuredClone(x, {transfer}) } catch (e) { errors.push(e.name) }
			};
			[...errors, x.format].join()`, "DataCloneError,DataCloneError,DataCloneError,I420"},
		{"storage", `
			const errors = [sound(), video(), a, v].map(x => {
				try { history.replaceState(x, ''); return 'stored' } catch (e) { return e.name }
			});
			errors.join()`, "DataCloneError,DataCloneError,DataCloneError,DataCloneError"},
	} {
		if got := evalAsync(t, p, tt.src); got != tt.want {
			t.Errorf("%s = %s, want %s", tt.name, got, tt.want)
		}
	}
}
