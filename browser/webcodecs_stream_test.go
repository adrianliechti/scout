package browser

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/adrianliechti/scout/internal/codec"
	"github.com/adrianliechti/scout/internal/codec/mp4"
	"github.com/adrianliechti/scout/internal/codec/webm"
)

// chunkJS is an EncodedVideoChunk of data.
func chunkJS(key bool, timestamp int64, data []byte) string {
	typ := "delta"
	if key {
		typ = "key"
	}
	return fmt.Sprintf(`new EncodedVideoChunk({ type: '%s', timestamp: %d, data: Uint8Array.from(atob('%s'), c => c.charCodeAt(0)) })`,
		typ, timestamp, base64.StdEncoding.EncodeToString(data))
}

func annexB(units ...[]byte) (b []byte) {
	for _, u := range units {
		b = append(append(b, 0, 0, 0, 1), u...)
	}
	return b
}

// hevcTrack is hevc.mp4's video and its first sample's NAL units.
func hevcTrack(t *testing.T) (*mp4.Track, [][]byte) {
	t.Helper()
	f, err := os.Open("../internal/codec/mp4/testdata/hevc.mp4")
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
		if tr.Kind == mp4.Video {
			b := make([]byte, tr.Samples[0].Size)
			if _, err := f.ReadAt(b, tr.Samples[0].Offset); err != nil {
				t.Fatal(err)
			}
			return tr, codec.SplitLengths(b, 4)
		}
	}
	t.Fatal("no video")
	return nil, nil
}

// H.265 as streams have it: Annex B, the parameter sets with the key frame.
func TestVideoDecoderHEVCAnnexB(t *testing.T) {
	p, host := newCodecPage(t, "hvc1")
	tr, units := hevcTrack(t)
	sets := codec.HEVCParameterSets(tr.Config)
	aud := []byte{35 << 1, 1, 0x50}
	eval(t, p, decoderLog)
	eval(t, p, `decode(VideoDecoder, { codec: 'hev1.1.6.L30.90' }, [`+
		chunkJS(true, 0, annexB(append([][]byte{aud, sets[0][0], sets[1][0], sets[2][0]}, units...)...))+`,`+
		chunkJS(false, 10, annexB(aud, []byte{2, 1, 0xAA}))+`]); 0`)
	waitFor(t, p, `log.join()`, "frame 0,frame 10,flushed")
	_, tracks, given, _ := host.decoder()
	if len(tracks) != 1 || tracks[0].Format != "hvc1" || !bytes.Equal(tracks[0].Config, codec.HEVCConfig(sets[0], sets[1], sets[2])) {
		t.Fatalf("tracks = %+v", tracks)
	}
	if tracks[0].CodedWidth != tr.Width || tracks[0].CodedHeight != tr.Height {
		t.Errorf("size = %d×%d, want the SPS's %d×%d", tracks[0].CodedWidth, tracks[0].CodedHeight, tr.Width, tr.Height)
	}
	if len(given) != 2 || !bytes.Equal(given[1].Data, []byte{0, 0, 0, 3, 2, 1, 0xAA}) {
		t.Errorf("samples = %+v", given)
	}
	for _, u := range codec.SplitLengths(given[0].Data, 4) {
		if typ := u[0] >> 1 & 0x3F; typ >= 32 && typ <= 35 {
			t.Errorf("NAL unit %d is still in the sample", typ)
		}
	}
	eval(t, p, `log = []; decode(VideoDecoder, { codec: 'hvc1.1.6.L30.90' }, [`+chunkJS(true, 0, annexB(units...))+`]); 0`)
	waitFor(t, p, `log.join()`, "error EncodingError: A key frame is required to have VPS, SPS and PPS.,flush EncodingError")
}

// AV1 has its configuration in its key frames, and may change its size there.
func TestVideoDecoderAV1(t *testing.T) {
	b, err := os.ReadFile("../internal/codec/webm/testdata/av1.webm")
	if err != nil {
		t.Fatal(err)
	}
	inits, frames, err := new(webm.Parser).Append(b)
	if err != nil {
		t.Fatal(err)
	}
	tr := inits[0].Tracks[0]
	p, host := newCodecPage(t, "av01")
	eval(t, p, decoderLog)
	unit := append([]byte{0x12, 0}, frames[0].Data...)
	eval(t, p, `decode(VideoDecoder, { codec: 'av01.0.00M.08' }, [`+chunkJS(true, 0, unit)+`,`+
		chunkJS(false, 10, []byte{0x12, 0, 0x32, 1, 0xAA})+`,`+chunkJS(true, 20, unit)+`]); 0`)
	waitFor(t, p, `log.join()`, "frame 0,frame 10,frame 20,flushed")
	_, tracks, given, _ := host.decoder()
	if len(tracks) != 1 || !bytes.Equal(tracks[0].Config, tr.Config) || tracks[0].CodedWidth != tr.CodedWidth || tracks[0].CodedHeight != tr.CodedHeight {
		t.Errorf("tracks = %+v\nwant av1C % x", tracks, tr.Config)
	}
	if len(given) != 3 || !bytes.Equal(given[0].Data, frames[0].Data) || !bytes.Equal(given[1].Data, []byte{0x32, 1, 0xAA}) {
		t.Errorf("the samples keep their temporal delimiters: %d", len(given))
	}
}

// liveSPS are SPSs of 64×48 and 128×96 that don't say how pictures are
// reordered.
func liveSPS(t *testing.T) (sps, pps, larger []byte) {
	t.Helper()
	// profile 77, level 30, sps 0, frame_num 4 bits, poc type 0 with 4 bits,
	// 1 reference, w-1, h-1, frames only, 8x8 inference, no crop, no VUI
	bits := func(s string) []byte {
		s = strings.ReplaceAll(s, " ", "") + "1"
		for len(s)%8 != 0 {
			s += "0"
		}
		var b []byte
		for i := 0; i < len(s); i += 8 {
			v := 0
			for _, c := range s[i : i+8] {
				v = v<<1 | int(c-'0')
			}
			b = append(b, byte(v))
		}
		return b
	}
	head := []byte{0x67, 77, 0, 30}
	// w-1 = 3 (00100), h-1 = 2 (011); w-1 = 7 (0001000), h-1 = 5 (00110)
	sps = append(bytes.Clone(head), bits("1 1 1 1 010 0 00100 011 1 1 0 0")...)
	larger = append(bytes.Clone(head), bits("1 1 1 1 010 0 0001000 00110 1 1 0 0")...)
	return sps, []byte{0x68, 0xCE, 0x38, 0x80}, larger
}

// A live stream's pictures are out as soon as they are decoded: with
// optimizeForLatency, no picture waits for the next. Its size may change.
func TestVideoDecoderLowLatency(t *testing.T) {
	p, host := newCodecPage(t, "avc1")
	sps, pps, larger := liveSPS(t)
	if s := codec.AVCStream(sps); s.Width != 64 || s.Height != 48 || s.ReorderKnown || s.Reorder == 0 {
		t.Fatalf("the SPS reads %+v", s)
	}
	eval(t, p, decoderLog)
	key, delta := []byte{0x65, 1}, []byte{0x41, 2}
	eval(t, p, `decode(VideoDecoder, { codec: 'avc1.4d001e', optimizeForLatency: true }, [`+
		chunkJS(true, 0, annexB(sps, pps, key))+`], { noFlush: true }); 0`)
	waitFor(t, p, `log.join()`, "frame 0") // (without a flush)
	eval(t, p, `dec.decode(`+chunkJS(false, 10, annexB(delta))+`); 0`)
	waitFor(t, p, `log.join()`, "frame 0,frame 10")
	eval(t, p, `dec.decode(`+chunkJS(true, 20, annexB(larger, pps, key))+`); 0`)
	waitFor(t, p, `log.join()`, "frame 0,frame 10,frame 20")
	_, tracks, _, _ := host.decoder()
	if len(tracks) != 2 || !tracks[0].LowLatency || tracks[0].Reordered || tracks[0].CodedWidth != 64 ||
		tracks[1].CodedWidth != 128 || tracks[1].CodedHeight != 96 {
		t.Errorf("tracks = %+v", tracks)
	}
	// Without the hint, the pictures wait as long as the level allows.
	eval(t, p, `log = []; decode(VideoDecoder, { codec: 'avc1.4d001e' }, [`+chunkJS(true, 0, annexB(sps, pps, key))+`], { noFlush: true })
		.then(() => dec.flush()).then(() => log.push('flushed')); 0`)
	waitFor(t, p, `log.join()`, "frame 0,flushed")
	if _, tracks, _, _ := host.decoder(); tracks[0].LowLatency || !tracks[0].Reordered {
		t.Errorf("track = %+v", tracks[0])
	}
	// When such a stream does reorder its pictures, the page learns to wait.
	eval(t, p, `log = []; decode(VideoDecoder, { codec: 'avc1.4d001e', optimizeForLatency: true }, [`+
		chunkJS(true, 0, annexB(sps, pps, key))+`,`+chunkJS(false, 30, annexB(delta))+`,`+chunkJS(false, 10, annexB(delta))+`,`+
		chunkJS(false, 50, annexB(delta))+`,`+chunkJS(false, 40, annexB(delta))+`]); 0`)
	waitFor(t, p, `log[log.length - 1]`, "flushed")
	if got := eval(t, p, `log.join()`); !strings.HasSuffix(got, "frame 40,frame 50,flushed") {
		t.Errorf("log = %s", got)
	}
}

// heldHost's decoder keeps pictures for later, as Media Foundation does,
// and gives them in the order they are shown.
type heldHost struct {
	*codecHost
	waiting []DecodedPicture
	out     DecoderOutput
}

func (h *heldHost) OpenDecoder(id int, t MediaTrack, out DecoderOutput) { h.out = out }
func (h *heldHost) ReformatDecoder(int, MediaTrack)                     {}
func (h *heldHost) Decode(id int, s MediaSample) {
	h.do(func() {
		h.out.Held()
		h.waiting = append(h.waiting, DecodedPicture{Timestamp: s.PTS, Ordered: true, Format: "NV12", Width: 2, Height: 2,
			Planes: [][]byte{{1, 2, 3, 4}, {128, 128}}, Strides: []int{2, 2}})
	})
}
func (h *heldHost) FlushDecoder(id int) {
	h.do(func() {
		for _, p := range h.waiting {
			h.out.Picture(p)
		}
		h.waiting = nil
		h.out.Flushed()
	})
}

// A decoder that holds more pictures than the page gives it ahead must not
// stop the queue.
func TestVideoDecoderHeld(t *testing.T) {
	p := newMediaPage(t)
	h := &heldHost{codecHost: newCodecHost("vp09")}
	t.Cleanup(func() { close(h.stop) })
	p.SetMediaHost(h)
	eval(t, p, decoderLog)
	eval(t, p, `window.list = []; for (let i = 0; i < 20; i++) list.push(new EncodedVideoChunk({ type: i ? 'delta' : 'key', timestamp: i, data: new Uint8Array([1]) }));
		decode(VideoDecoder, { codec: 'vp09.00.10.08.01.09.16.09.01' }, list); 0`)
	waitFor(t, p, `log.length + log[log.length - 1]`, "21flushed")
	// The color space is the codec string's, as the host doesn't know it.
	if got := eval(t, p, `(() => { const c = frames[0].colorSpace; return [c.primaries, c.transfer, c.matrix, c.fullRange].join(); })()`); got != "bt2020,pq,bt2020-ncl,true" {
		t.Errorf("color space = %s", got)
	}
	eval(t, p, `log = []; frames = []; decode(VideoDecoder, { codec: 'vp09.00.10.08.01.09.16.09.01', colorSpace: { matrix: 'bt709', fullRange: false } }, list); 0`)
	waitFor(t, p, `log[log.length - 1]`, "flushed")
	if got := eval(t, p, `(() => { const c = frames[0].colorSpace; return [c.primaries, c.matrix, c.fullRange].join(); })()`); got != "bt2020,bt709,false" {
		t.Errorf("configured color space = %s", got)
	}
}

// A new configuration must wait for the pictures of the preceding one,
// including those the host only gives back on a flush.
func TestVideoDecoderReconfigure(t *testing.T) {
	p := newMediaPage(t)
	h := &heldHost{codecHost: newCodecHost("vp09")}
	t.Cleanup(func() { close(h.stop) })
	p.SetMediaHost(h)
	eval(t, p, decoderLog)
	eval(t, p, `
const key = duration => new EncodedVideoChunk({type: 'key', timestamp: 0, duration, data: new Uint8Array([1])});
decode(VideoDecoder, {codec: 'vp09.00.10.08', rotation: 90}, [key(10)], {noFlush: true});
dec.configure({codec: 'vp09.00.10.08', rotation: 180});
dec.decode(key(20));
dec.flush().then(() => log.push('flushed')); 0`)
	waitFor(t, p, `log.join()`, "frame 0,frame 0,flushed")
	if got := eval(t, p, `frames.map(f => [f.rotation, f.duration]).join()`); got != "90,10,180,20" {
		t.Errorf("rotation and duration = %s", got)
	}
}

// What a remote screen's client does: it takes its canvas to a worker,
// decodes there, and draws the frames.
func TestVideoDecoderWorkerCanvas(t *testing.T) {
	p, host := newCodecPage(t, "avc1")
	sps, pps, _ := liveSPS(t)
	eval(t, p, `document.body.innerHTML = '<canvas id=c width=4 height=2></canvas>'; window.out = 'pending';
const src = `+"`"+`
let ctx, dec;
onmessage = async e => {
  if (e.data.canvas) {
    const s = await VideoDecoder.isConfigSupported({ codec: 'avc1.4d001e', optimizeForLatency: true });
    if (!s.supported) { postMessage('unsupported'); return; }
    ctx = e.data.canvas.getContext('2d');
    dec = new VideoDecoder({
      output: f => { ctx.drawImage(f, 0, 0, 4, 2); const p = ctx.getImageData(1, 1, 1, 1).data; f.close(); postMessage('drawn ' + p.join()); },
      error: e => postMessage(String(e)),
    });
    dec.configure({ codec: 'avc1.4d001e', optimizeForLatency: true });
    postMessage('ready');
    return;
  }
  dec.decode(new EncodedVideoChunk({ type: 'key', timestamp: 0, data: e.data }));
};`+"`"+`;
window.w = new Worker(URL.createObjectURL(new Blob([src])));
w.onmessage = e => { out = e.data; };
w.onerror = e => { out = 'error ' + e.message; };
const off = document.getElementById('c').transferControlToOffscreen();
w.postMessage({ canvas: off }, [off]);
0`)
	waitFor(t, p, `out`, "ready")
	eval(t, p, `w.postMessage(Uint8Array.from(atob('`+base64.StdEncoding.EncodeToString(annexB(sps, pps, []byte{0x65, 1}))+`'), c => c.charCodeAt(0)).buffer); 0`)
	// The fake host's luma is the first byte of the length-prefixed sample: 0.
	waitFor(t, p, `out`, "drawn 0,0,0,255")
	p.Close()
	if _, _, _, closed := host.decoder(); !closed {
		t.Error("discarding the worker left its decoder open")
	}
}
