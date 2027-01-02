package browser

import (
	"bytes"
	"image"
	"math"
	"sync"
	"testing"

	"github.com/adrianliechti/scout/internal/codec"
)

// encoderHost is a fake EncoderHost: it "encodes" a picture to a NAL unit
// of its type and its first luma byte, on its own goroutine.
type encoderHost struct {
	*codecHost
	emu     sync.Mutex
	configs []EncoderConfig
	keys    []bool
	sizes   []int
	encs    map[int]EncoderOutput
	shut    int
}

var fakeAVCC = codec.AVCConfig([][]byte{{0x67, 66, 0, 30, 0xAA}}, [][]byte{{0x68, 0xBB}})

func (h *encoderHost) Encodes(c EncoderConfig) bool { return c.Width <= 640 }
func (h *encoderHost) OpenEncoder(id int, c EncoderConfig, out EncoderOutput) {
	h.emu.Lock()
	defer h.emu.Unlock()
	h.configs = append(h.configs, c)
	h.encs[id] = out
}
func (h *encoderHost) Encode(id int, p DecodedPicture, key bool) {
	h.emu.Lock()
	defer h.emu.Unlock()
	c := h.configs[len(h.configs)-1]
	key = key || len(h.keys) == 0
	h.keys = append(h.keys, key)
	out := h.encs[id]
	h.do(func() {
		pix := p.NV12(c.Width, c.Height)
		h.emu.Lock()
		h.sizes = append(h.sizes, len(pix))
		h.emu.Unlock()
		if len(pix) == 0 {
			out.Failed("")
			return
		}
		typ := byte(0x41)
		if key {
			typ = 0x65
		}
		out.Chunk(EncodedPicture{Timestamp: p.Timestamp, Key: key, Data: []byte{0, 0, 0, 2, typ, pix[0]}, Config: fakeAVCC})
		out.Taken()
	})
}
func (h *encoderHost) FlushEncoder(id int) {
	h.emu.Lock()
	out := h.encs[id]
	h.emu.Unlock()
	h.do(out.Flushed)
}
func (h *encoderHost) CloseEncoder(int) {
	h.emu.Lock()
	h.shut++
	h.emu.Unlock()
}

func newEncoderPage(t *testing.T) (*Page, *encoderHost) {
	t.Helper()
	p := newMediaPage(t)
	h := &encoderHost{codecHost: newCodecHost("avc1"), encs: map[int]EncoderOutput{}}
	t.Cleanup(func() { close(h.stop) })
	p.SetMediaHost(h)
	eval(t, p, `
window.log = [];
window.hex = b => Array.from(new Uint8Array(b), x => x.toString(16).padStart(2, '0')).join('');
window.enc = new VideoEncoder({
  output: (c, m) => {
    const b = new Uint8Array(c.byteLength); c.copyTo(b);
    let s = c.type + ' ' + c.timestamp + ' ' + c.duration + ' ' + hex(b);
    const d = m && m.decoderConfig;
    if (d) s += ' ' + [d.codec, d.codedWidth, d.codedHeight, d.colorSpace.matrix, d.description ? hex(d.description) : 'none'].join('/');
    log.push(s);
  },
  error: e => log.push('error ' + e.name),
});
// A frame of 8×4, its gray level n.
window.frame = (n, ts) => new VideoFrame(new Uint8Array(8 * 4 * 4).map((_, i) => i % 4 == 3 ? 255 : n), { format: 'RGBA', codedWidth: 8, codedHeight: 4, timestamp: ts, duration: 7 });
0`)
	return p, h
}

func TestVideoEncoder(t *testing.T) {
	p, h := newEncoderPage(t)
	avcC := func() string {
		out := ""
		for _, b := range fakeAVCC {
			out += string("0123456789abcdef"[b>>4]) + string("0123456789abcdef"[b&15])
		}
		return out
	}()
	eval(t, p, `enc.configure({ codec: 'avc1.42e01e', width: 16, height: 8, bitrate: 500000, framerate: 30, latencyMode: 'realtime', bitrateMode: 'constant' });
for (let i = 0; i < 3; i++) { const f = frame(255, i * 10); enc.encode(f, { keyFrame: i == 2 }); f.close(); }
enc.flush().then(() => log.push('flushed')); 0`)
	// White in the limited range is 235 (eb).
	waitFor(t, p, `log.join()`, "key 0 7 0000000265eb avc1.42e01e/16/8/bt709/"+avcC+",delta 10 7 0000000241eb,key 20 7 0000000265eb,flushed")
	h.emu.Lock()
	c, sizes := h.configs[0], h.sizes
	h.emu.Unlock()
	if c != (EncoderConfig{Codec: "avc1.42e01e", Width: 16, Height: 8, Bitrate: 500000, Constant: true, Framerate: 30, Realtime: true}) {
		t.Errorf("config = %+v", c)
	}
	if len(sizes) != 3 || sizes[0] != 16*8*3/2 {
		t.Errorf("pictures of %v bytes", sizes)
	}
	// Annex B has the parameter sets in band, and no description.
	eval(t, p, `log = []; enc.configure({ codec: 'avc1.42e01e', width: 16, height: 8, avc: { format: 'annexb' } }); enc.encode(frame(0, 0), { keyFrame: true }); enc.flush().then(() => log.push('flushed')); 0`)
	waitFor(t, p, `log.join()`, "key 0 7 0000000167"+"42001eaa"+"0000000168bb"+"000000016510 avc1.42e01e/16/8/bt709/none,flushed")
	eval(t, p, `enc.close(); 0`)
	waitFor(t, p, `enc.state`, "closed")
	h.emu.Lock()
	defer h.emu.Unlock()
	if h.shut != 2 {
		t.Errorf("%d encoders closed, want 2", h.shut)
	}
}

// More frames than the host is given ahead wait in the encoder's queue.
func TestVideoEncoderQueue(t *testing.T) {
	p, _ := newEncoderPage(t)
	eval(t, p, `enc.configure({ codec: 'avc1.42e01e', width: 8, height: 4 });
for (let i = 0; i < 20; i++) { const f = frame(128, i); enc.encode(f); f.close(); }
window.most = enc.encodeQueueSize;
enc.flush().then(() => log.push('flushed')); 0`)
	waitFor(t, p, `log.length + log[log.length - 1] + enc.encodeQueueSize`, "21flushed0")
	if got := eval(t, p, `String(most > 0)`); got != "true" {
		t.Error("nothing was queued")
	}
}

func TestWebCodecsDispose(t *testing.T) {
	p, h := newEncoderPage(t)
	eval(t, p, `
const cfg = {codec: 'avc1.42e01e', width: 16, height: 8};
enc.configure(cfg);
enc.reset();
enc.configure(cfg);
const d = new VideoDecoder({output() {}, error() {}});
d.configure({codec: cfg.codec, description: new Uint8Array([1, 66, 0, 30, 255, 224, 0])});
0`)
	p.Close()
	if id, _, _, closed := h.decoder(); id == 0 || !closed {
		t.Error("discarding the document left its decoder open")
	}
	h.emu.Lock()
	defer h.emu.Unlock()
	if h.shut != 2 {
		t.Errorf("closed %d encoders, want one on reset and one on disposal", h.shut)
	}
}

func TestVideoEncoderReconfigure(t *testing.T) {
	p, _ := newEncoderPage(t)
	eval(t, p, `
const cfg = {codec: 'avc1.42e01e', width: 16, height: 8};
enc.configure(cfg);
enc.flush().then(() => log.push('first'));
enc.configure(cfg);
enc.flush().then(() => log.push('second')); 0`)
	waitFor(t, p, `log.includes('second')`, "true")
	if got := eval(t, p, `log.join()`); got != "first,second" {
		t.Errorf("flush order = %s", got)
	}
}

// Settings and metadata belong to the input, even when more than one
// frame has the same timestamp or a new configuration is already queued.
func TestVideoEncoderMetadata(t *testing.T) {
	p, _ := newEncoderPage(t)
	eval(t, p, `
const e = new VideoEncoder({
  output: (chunk, m) => log.push([chunk.duration, m.decoderConfig?.rotation].join('/')),
  error: err => log.push(err.name)
});
const cfg = {codec: 'avc1.42e01e', width: 16, height: 8};
const send = (rotation, duration) => e.encode(new VideoFrame(frame(0, 0), {rotation, duration}), {keyFrame: true});
e.configure(cfg);
send(90, 1);
send(90, 2);
e.configure(cfg);
send(180, 3);
e.flush().then(() => log.push('flushed')); 0`)
	waitFor(t, p, `log.at(-1)`, "flushed")
	if got := eval(t, p, `log.join()`); got != "1/90,2/,3/180,flushed" {
		t.Errorf("durations and rotations = %s", got)
	}
}

func TestVideoEncoderColors(t *testing.T) {
	p, _ := newEncoderPage(t)
	eval(t, p, `
const e = new VideoEncoder({
  output: (chunk, m) => log.push(chunk.type + '/' + (m.decoderConfig?.colorSpace.fullRange ?? '')),
  error: err => log.push(err.name)
});
e.configure({codec: 'avc1.42e01e', width: 8, height: 4});
for (const fullRange of [false, false, true, true, false]) {
  e.encode(new VideoFrame(new Uint8Array(48), {format: 'NV12', codedWidth: 8, codedHeight: 4,
    timestamp: 10, colorSpace: {matrix: 'bt709', fullRange}}));
}
e.flush().then(() => log.push('flushed')); 0`)
	waitFor(t, p, `log.join()`, "key/false,delta/,key/true,delta/,key/false,flushed")
}

func TestVideoEncoderErrors(t *testing.T) {
	p, _ := newEncoderPage(t)
	for _, c := range []struct{ config, want string }{
		{`{ codec: 'avc1.42e01e', width: 640, height: 480 }`, "true"},
		{`{ codec: 'avc1.42e01e', width: 1280, height: 720 }`, "false"}, // (the host's limit)
		{`{ codec: 'avc1.42e00a', width: 640, height: 480 }`, "false"},  // (level 1's)
		{`{ codec: 'avc1.42e01e', width: 15, height: 8 }`, "false"},
		{`{ codec: 'avc1.42e01e', width: 16, height: 8, bitrateMode: 'quantizer' }`, "false"},
		{`{ codec: 'avc1.42e01e', width: 16, height: 8, scalabilityMode: 'L1T3' }`, "false"},
		{`{ codec: 'avc1.42e01e', width: 16, height: 8, avc: { format: 'x' } }`, "TypeError"},
		{`{ codec: 'hev1.1.6.L93.B0', width: 16, height: 8 }`, "false"},
		{`{ codec: 'av01.0.04M.08', width: 16, height: 8 }`, "false"},
	} {
		eval(t, p, `window.out = 'pending'; VideoEncoder.isConfigSupported(`+c.config+`).then(r => { out = String(r.supported); }, e => { out = e.name; }); 0`)
		waitFor(t, p, `out === 'pending' ? 'pending' : 'done'`, "done")
		if got := eval(t, p, `out`); got != c.want {
			t.Errorf("isConfigSupported(%s) = %s, want %s", c.config, got, c.want)
		}
	}
	if got := eval(t, p, `(() => { const f = frame(0, 0); try { enc.encode(f); return 'encoded'; } catch (e) { return e.name; } })()`); got != "InvalidStateError" {
		t.Errorf("unconfigured: %s", got)
	}
	if got := eval(t, p, `(() => { enc.configure({ codec: 'avc1.42e01e', width: 16, height: 8 }); const f = frame(0, 0); f.close(); try { enc.encode(f); return 'encoded'; } catch (e) { return e.name; } })()`); got != "TypeError" {
		t.Errorf("a closed frame: %s", got)
	}
}

func TestNV12(t *testing.T) {
	y := bytes.Repeat([]byte{50, 50, 200, 200}, 4) // 4×4
	p := DecodedPicture{Format: "I420", Width: 4, Height: 4, Planes: [][]byte{y, {90, 160, 90, 160}, {110, 150, 110, 150}}, Strides: []int{4, 2, 2}}
	if got, want := p.NV12(4, 4), append(bytes.Clone(y), 90, 110, 160, 150, 90, 110, 160, 150); !bytes.Equal(got, want) {
		t.Errorf("as it is: %v", got)
	}
	if got := p.NV12(2, 2); len(got) != 6 || got[0] != 50 || got[1] != 200 {
		t.Errorf("halved: %v", got)
	}
	if got := p.NV12(3, 2); got != nil {
		t.Errorf("an odd size: %v", got)
	}
	rgb := DecodedPicture{Format: "RGBA", Width: 2, Height: 2, Planes: [][]byte{bytes.Repeat([]byte{255, 0, 0, 255}, 4)}, Strides: []int{8}}
	// BT.709 red in the limited range.
	if got := rgb.NV12(2, 2); len(got) != 6 || got[0] != 63 || got[4] != 102 || got[5] != 240 {
		t.Errorf("red: %v", got)
	}
}

func TestNV12Layout(t *testing.T) {
	// A padded picture with an odd crop origin. The last row of each
	// plane need not have any padding.
	p := DecodedPicture{
		Format: "NV12", Width: 3, Height: 3, Visible: image.Rect(1, 1, 3, 3),
		Planes:  [][]byte{{1, 2, 3, 0, 4, 5, 6, 0, 7, 8, 9}, {10, 11, 12, 13, 0, 0, 14, 15, 16, 17}},
		Strides: []int{4, 6},
	}
	if got := p.NV12(2, 2); !bytes.Equal(got, []byte{5, 6, 8, 9, 10, 11}) {
		t.Errorf("cropped = %v", got)
	}
	dst := bytes.Repeat([]byte{99}, 8)
	got := p.AppendNV12(dst[:1], 2, 2)
	if !bytes.Equal(got, []byte{99, 5, 6, 8, 9, 10, 11}) || &got[0] != &dst[0] || dst[7] != 99 {
		t.Errorf("appended into %v, got %v", dst, got)
	}
	if p.NV12(8192, 8192) != nil {
		t.Error("accepted an oversized result")
	}
	p.Strides[0] = math.MaxInt
	if p.NV12(2, 2) != nil || pictureFrame(p) != nil {
		t.Error("accepted a stride that overflows")
	}
	p = DecodedPicture{
		Format: "I420P10", Width: 2, Height: 2,
		Planes: [][]byte{{7, 0, 8, 0, 0, 0, 255, 3, 0, 2}, {128, 1}, {0, 3}}, Strides: []int{6, 2, 2},
	}
	if got := p.NV12(2, 2); !bytes.Equal(got, []byte{1, 2, 255, 128, 96, 192}) {
		t.Errorf("ten bits = %v", got)
	}
	if got := p.NV12(4, 2); !bytes.Equal(got, []byte{1, 1, 2, 2, 255, 223, 160, 128, 96, 192, 96, 192}) {
		t.Errorf("scaled ten bits = %v", got)
	}
	p = DecodedPicture{
		Format: "BGRA", Width: 2, Height: 2,
		Planes: [][]byte{{0, 0, 255, 0, 0, 255, 0, 255, 0, 0, 255, 0, 0, 255, 255, 255, 255, 255}}, Strides: []int{10},
	}
	if got := p.NV12(2, 2); !bytes.Equal(got, []byte{63, 173, 32, 235, 128, 128}) {
		t.Errorf("BGRA = %v", got)
	}
}
