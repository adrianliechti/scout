package browser

// WebCodecs encoding: media.js's VideoEncoder hands its frames to an
// encoder here, which gives them to the page's EncoderHost and hands back
// its chunks, in Annex B when the page asked for that.

import (
	"image"
	"strconv"
	"strings"

	"github.com/adrianliechti/scout/internal/codec"
	"github.com/adrianliechti/scout/js"
)

// An EncoderHost encodes for a page's VideoEncoders. A MediaHost that is
// one too encodes for them; without one, every configuration is
// unsupported.
//
// The page calls a host from its goroutines, for each encoder in order:
// OpenEncoder first, CloseEncoder last. The methods must not block.
type EncoderHost interface {
	// Encodes reports whether the host encodes a configuration.
	Encodes(c EncoderConfig) bool
	// OpenEncoder opens an encoder, which reports to out.
	OpenEncoder(id int, c EncoderConfig, out EncoderOutput)
	// Encode gives an encoder a picture, as a key frame if key. Its planes
	// don't change: the host converts them (DecodedPicture.NV12) on a
	// goroutine of its own.
	Encode(id int, p DecodedPicture, key bool)
	// FlushEncoder has an encoder report the chunks of the pictures given
	// before; it calls out.Flushed once it has.
	FlushEncoder(id int)
	// CloseEncoder closes an encoder; it reports nothing more.
	CloseEncoder(id int)
}

// EncoderConfig is what a VideoEncoder is configured to produce.
type EncoderConfig struct {
	Codec         string // its RFC 6381 codecs parameter: "avc1.42e01f"
	Width, Height int    // the pictures are scaled to
	// Bitrate is in bits a second, 0 for the host's choice. Constant keeps
	// to it at each moment rather than over time.
	Bitrate   int
	Constant  bool
	Framerate float64 // 0: unknown
	// Realtime prefers low latency to quality.
	Realtime bool
}

// EncoderOutput is where an encoder reports, from any goroutine.
type EncoderOutput interface {
	// Taken: the encoder is done with the pixels of a picture it was
	// given, and can take another.
	Taken()
	// Chunk gives a coded picture, in decoding order.
	Chunk(c EncodedPicture)
	// Flushed: the pictures given before FlushEncoder are reported.
	Flushed()
	// Failed: the encoder can't go on.
	Failed(reason string)
}

// EncodedPicture is a coded picture. The page keeps Data and Config.
type EncodedPicture struct {
	Timestamp int64 // its picture's
	Key       bool
	Data      []byte // NAL units with 4-byte lengths
	Config    []byte // the stream's decoder configuration: an avcC
}

// How many pictures an encoder is given ahead of those it took.
const encodeAhead = 4

type wcEncoderConfig struct {
	EncoderConfig
	annexB bool
}

// wcEncoder is a VideoEncoder's encoder.
type wcEncoder struct {
	wcCodec
	host    EncoderHost
	cfg     wcEncoderConfig
	drains  bool                   // a flush of ours is under way, before a new configuration
	spaces  map[int64]wcColorSpace // of the pictures given and not out, by timestamp
	hasTold bool                   // media.js knows the decoder configuration:
	config  []byte
	told    wcColorSpace
}

// wcColorSpace is a VideoColorSpace.
type wcColorSpace struct {
	matrix, primaries, transfer string
	full                        bool
}

// encoderConfig reads a VideoEncoderConfig (media.js's converted
// dictionary); ok is false for what no host is asked for.
func encoderConfig(cfg *js.Object) (c wcEncoderConfig, ok bool) {
	c.Codec = toStr(jsGet(cfg, "codec"))
	c.Width, c.Height = int(toInt(jsGet(cfg, "width"))), int(toInt(jsGet(cfg, "height")))
	if v := jsGet(cfg, "bitrate"); !isNullish(v) {
		c.Bitrate = int(toInt(v))
	}
	if v := jsGet(cfg, "framerate"); !isNullish(v) {
		c.Framerate = toNum(v)
	}
	c.Realtime = toStr(jsGet(cfg, "latencyMode")) == "realtime"
	mode := toStr(jsGet(cfg, "bitrateMode"))
	c.Constant = mode == "constant"
	if avc, ok := asObj(jsGet(cfg, "avc")); ok {
		c.annexB = toStr(jsGet(avc, "format")) == "annexb"
	}
	if mode == "quantizer" || toStr(jsGet(cfg, "alpha")) == "keep" {
		return c, false
	}
	if s := optStr(jsGet(cfg, "scalabilityMode")); s != "" && s != "L1T1" {
		return c, false
	}
	// H.264 of even sizes that fit the level.
	if !strings.HasPrefix(c.Codec, "avc1.") || !hexCodec(c.Codec[5:], 6) || c.Width%2 != 0 || c.Height%2 != 0 {
		return c, false
	}
	level, _ := strconv.ParseUint(c.Codec[9:], 16, 8)
	mbs := ((c.Width + 15) / 16) * ((c.Height + 15) / 16)
	return c, c.Width <= 8192 && c.Height <= 8192 && mbs <= codec.AVCMaxFrame(int(level))
}

// encoderHost returns who encodes a configuration: nil when nobody does.
func (c *Context) encoderHost(cfg EncoderConfig) EncoderHost {
	if h, ok := c.page.mediaHostOf().(EncoderHost); ok && c.page.b.opts.Video != nil && h.Encodes(cfg) {
		return h
	}
	return nil
}

func (c *Context) openEncoder(cfg, sink *js.Object) *wcEncoder {
	e := &wcEncoder{wcCodec: wcCodec{c: c, sink: sink, id: int(codecSeq.Add(1)), limit: encodeAhead, durations: map[int64]int64{}},
		spaces: map[int64]wcColorSpace{}}
	if !e.configure(cfg) {
		return nil
	}
	return e
}

// configure opens the host's encoder, a new one after the pictures given
// to the last are out (drain).
func (e *wcEncoder) configure(cfg *js.Object) bool {
	ec, ok := encoderConfig(cfg)
	if !ok {
		return false
	}
	host := e.c.encoderHost(ec.EncoderConfig)
	if host == nil {
		return false
	}
	if e.host != nil {
		e.host.CloseEncoder(e.id)
		e.id = int(codecSeq.Add(1))
	}
	e.host, e.cfg, e.config, e.hasTold = host, ec, nil, false
	host.OpenEncoder(e.id, ec.EncoderConfig, wcEncoderOutput{e, e.id})
	return true
}

func (e *wcEncoder) encode(fr *vfFrame, visible image.Rectangle, cs *js.Object, timestamp int64, duration js.Value, key bool) {
	p := DecodedPicture{Timestamp: timestamp, Format: fr.f.name, Width: fr.w, Height: fr.h, Visible: visible, Planes: fr.planes,
		Strides: make([]int, len(fr.planes)), Matrix: fr.color.matrix, FullRange: fr.color.full}
	for i := range p.Strides {
		p.Strides[i] = fr.f.stride(i, fr.w)
	}
	// RGB becomes BT.709 (NV12); YUV samples keep their color space.
	space := wcColorSpace{"bt709", "bt709", "bt709", false}
	if !fr.f.rgb {
		space = wcColorSpace{optStr(jsGet(cs, "matrix")), optStr(jsGet(cs, "primaries")), optStr(jsGet(cs, "transfer")), jsGet(cs, "fullRange").Truthy()}
	}
	e.spaces[timestamp] = space
	if !isNullish(duration) {
		e.durations[timestamp] = toInt(duration)
	}
	e.given()
	e.host.Encode(e.id, p, key)
}

func (e *wcEncoder) drain() bool {
	if len(e.spaces) == 0 {
		return true
	}
	if !e.drains {
		e.drains = true
		e.flushes = append(e.flushes, js.Undefined)
		e.host.FlushEncoder(e.id)
	}
	return false
}

func (e *wcEncoder) close() {
	e.end()
	e.host.CloseEncoder(e.id)
}

func (e *wcEncoder) flushed() {
	if len(e.flushes) == 1 && e.drains {
		e.flushes, e.drains, e.inflight, e.busy = nil, false, 0, false
		clear(e.spaces)
		clear(e.durations)
		e.say("ready")
		return
	}
	e.flushDone()
}

func (e *wcEncoder) chunk(p EncodedPicture) {
	space := e.spaces[p.Timestamp]
	delete(e.spaces, p.Timestamp)
	dur := js.Null
	if v, ok := e.durations[p.Timestamp]; ok {
		dur = js.Int(v)
		delete(e.durations, p.Timestamp)
	}
	vm := e.c.realm()
	// The decoder configuration comes with the first chunk, and each that
	// changes it.
	config := js.Null
	if p.Key && (!e.hasTold || string(p.Config) != string(e.config) || space != e.told) {
		e.hasTold, e.config, e.told = true, p.Config, space
		o, cs := vm.NewObject(), vm.NewObject()
		str := func(s string) js.Value {
			if s == "" {
				return js.Null
			}
			return js.Str(s)
		}
		_ = cs.Set("matrix", str(space.matrix))
		_ = cs.Set("primaries", str(space.primaries))
		_ = cs.Set("transfer", str(space.transfer))
		_ = cs.Set("fullRange", js.Bool(space.full))
		_ = o.Set("colorSpace", cs.Value())
		if !e.cfg.annexB {
			_ = o.Set("description", vm.NewArrayBuffer(append([]byte(nil), p.Config...)).Value())
		}
		config = o.Value()
	}
	data := p.Data
	if e.cfg.annexB {
		var units [][]byte
		if p.Key {
			sps, pps := codec.AVCParameterSets(p.Config)
			units = append(append(units, sps...), pps...)
		}
		data = codec.AnnexB(append(units, codec.SplitLengths(data, 4)...))
	}
	e.say("chunk", vm.NewArrayBuffer(data).Value(), js.Bool(p.Key), js.Int(p.Timestamp), dur, config)
}

// wcEncoderOutput is an encoder's EncoderOutput, for the host's encoder id.
type wcEncoderOutput struct {
	e  *wcEncoder
	id int
}

func (o wcEncoderOutput) post(fn func()) {
	o.e.post(func() {
		if o.id == o.e.id { // (not of an encoder replaced)
			fn()
		}
	})
}
func (o wcEncoderOutput) Taken()                 { o.post(o.e.reported) }
func (o wcEncoderOutput) Chunk(p EncodedPicture) { o.post(func() { o.e.chunk(p) }) }
func (o wcEncoderOutput) Flushed()               { o.post(o.e.flushed) }
func (o wcEncoderOutput) Failed(reason string) {
	o.post(func() {
		if reason == "" {
			reason = "Encoding error."
		}
		o.e.say("error", js.Str(reason))
	})
}

// NV12 returns the picture's visible rectangle scaled to w×h (even), as
// NV12: w*h bytes of luma, then w*h/2 of interleaved chroma. RGB is
// converted to BT.709 in the limited range; YUV samples are kept, with 8
// bits. nil when the picture is not one.
func (p DecodedPicture) NV12(w, h int) []byte {
	fr := pictureFrame(p)
	vis := p.Visible
	if fr != nil && vis.Empty() {
		vis = image.Rect(0, 0, fr.w, fr.h)
	}
	if fr == nil || w <= 0 || h <= 0 || w%2 != 0 || h%2 != 0 || vis != vis.Intersect(image.Rect(0, 0, fr.w, fr.h)) {
		return nil
	}
	out := make([]byte, w*h*3/2)
	uv := out[w*h:]
	if fr.f.rgb {
		y, u, v := fr.yuv709(vis)
		scalePlane(y, vis.Dx(), vis.Dy(), out, w, h, 1, w)
		scalePlane(u, vis.Dx(), vis.Dy(), uv, w/2, h/2, 2, w)
		scalePlane(v, vis.Dx(), vis.Dy(), uv[1:], w/2, h/2, 2, w)
		return out
	}
	plane := func(i, k int) ([]byte, int, int) {
		ps := fr.f.planes[i]
		x0, y0 := vis.Min.X/ps.sx, vis.Min.Y/ps.sy
		pw, ph := (vis.Dx()+ps.sx-1)/ps.sx, (vis.Dy()+ps.sy-1)/ps.sy
		if fr.f.bytes == 1 && ps.n == 1 && x0 == 0 && pw == fr.f.stride(i, fr.w) {
			return fr.planes[i][y0*pw:], pw, ph
		}
		b := make([]byte, pw*ph)
		for y := range ph {
			for x := range pw {
				b[y*pw+x] = byte(fr.sample(i, x0+x, y0+y, k) >> (fr.f.depth - 8))
			}
		}
		return b, pw, ph
	}
	y, pw, ph := plane(0, 0)
	scalePlane(y, pw, ph, out, w, h, 1, w)
	u, pw, ph := plane(1, 0)
	scalePlane(u, pw, ph, uv, w/2, h/2, 2, w)
	if fr.f.name == "NV12" {
		u, pw, ph = plane(1, 1)
	} else {
		u, pw, ph = plane(2, 0)
	}
	scalePlane(u, pw, ph, uv[1:], w/2, h/2, 2, w)
	return out
}

// yuv709 converts a rectangle of an RGB frame to BT.709 samples in the
// limited range, all planes at its full size.
func (fr *vfFrame) yuv709(r image.Rectangle) (y, u, v []byte) {
	w, h := r.Dx(), r.Dy()
	y, u, v = make([]byte, w*h), make([]byte, w*h), make([]byte, w*h)
	ri, bi := 0, 2
	if fr.f.bgr {
		ri, bi = 2, 0
	}
	for row := range h {
		src := fr.planes[0][((r.Min.Y+row)*fr.w+r.Min.X)*4:]
		for x := range w {
			s := src[x*4 : x*4+4]
			rr, g, b := int(s[ri]), int(s[1]), int(s[bi])
			i := row*w + x
			// (Kr 0.2126, Kb 0.0722; 219 and 224 steps, in 16 bits)
			y[i] = byte((11966*rr + 40254*g + 4064*b + 16<<16 + 32768) >> 16)
			u[i] = byte((-6596*rr - 22189*g + 28785*b + 128<<16 + 32768) >> 16)
			v[i] = byte((28785*rr - 26145*g - 2640*b + 128<<16 + 32768) >> 16)
		}
	}
	return y, u, v
}

// scalePlane scales a tightly packed plane to every step-th byte of dst,
// bilinearly: halving a size averages.
func scalePlane(src []byte, sw, sh int, dst []byte, dw, dh, step, stride int) {
	if sw == dw && sh == dh {
		for y := range dh {
			s, d := src[y*sw:(y+1)*sw], dst[y*stride:]
			if step == 1 {
				copy(d, s)
				continue
			}
			for x, v := range s {
				d[x*step] = v
			}
		}
		return
	}
	// Positions are in 1/256 of a source sample, between pixel centers.
	at := func(i, n, of int) (a, b, f int) {
		p := (2*i+1)*of*128/n - 128
		p = max(0, min(p, (of-1)*256))
		return p >> 8, min(p>>8+1, of-1), p & 255
	}
	for y := range dh {
		y0, y1, fy := at(y, dh, sh)
		r0, r1, d := src[y0*sw:], src[y1*sw:], dst[y*stride:]
		for x := range dw {
			x0, x1, fx := at(x, dw, sw)
			top := int(r0[x0])*(256-fx) + int(r0[x1])*fx
			bot := int(r1[x0])*(256-fx) + int(r1[x1])*fx
			d[x*step] = byte((top*(256-fy) + bot*fy + 32768) >> 16)
		}
	}
}
