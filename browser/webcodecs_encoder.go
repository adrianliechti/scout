package browser

// WebCodecs encoding: media.js's VideoEncoder hands its frames to an
// encoder here, which gives them to the page's EncoderHost and hands back
// its chunks, in Annex B when the page asked for that.

import (
	"bytes"
	"encoding/binary"
	"image"
	"slices"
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
	Config    []byte // the stream's decoder configuration (avcC) on key frames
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
	last    wcColorSpace // of the last input
	hasTold bool         // media.js knows the decoder configuration:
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
	if !strings.HasPrefix(c.Codec, "avc1.") || !hexCodec(c.Codec[5:], 6) ||
		c.Width <= 0 || c.Height <= 0 || c.Width > 8192 || c.Height > 8192 ||
		c.Width%2 != 0 || c.Height%2 != 0 || c.Width*c.Height > cvMaxPixels {
		return c, false
	}
	level, _ := strconv.ParseUint(c.Codec[9:], 16, 8)
	mbs := ((c.Width + 15) / 16) * ((c.Height + 15) / 16)
	return c, mbs <= codec.AVCMaxFrame(int(level))
}

// encoderHost returns who encodes a configuration: nil when nobody does.
func (c *Context) encoderHost(cfg EncoderConfig) EncoderHost {
	if h, ok := c.page.mediaHostOf().(EncoderHost); ok && c.page.b.opts.Video != nil && h.Encodes(cfg) {
		return h
	}
	return nil
}

func (c *Context) openEncoder(cfg, sink *js.Object) *wcEncoder {
	e := &wcEncoder{wcCodec: wcCodec{c: c, sink: sink, id: int(codecSeq.Add(1)), limit: encodeAhead}}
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
	// A new decoder configuration can only be sent on a key frame.
	key = key || space != e.last
	e.last = space
	e.inputs = append(e.inputs, wcInput{timestamp, duration, space})
	e.given()
	e.host.Encode(e.id, p, key)
}

func (e *wcEncoder) close() {
	e.end()
	e.host.CloseEncoder(e.id)
}

func (e *wcEncoder) chunk(p EncodedPicture) {
	in := e.take(p.Timestamp)
	space := in.space
	vm := e.c.realm()
	// The decoder configuration comes with the first chunk, and each that
	// changes it.
	config := js.Null
	if p.Key && (!e.hasTold || !bytes.Equal(p.Config, e.config) || space != e.told) {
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
	e.say("chunk", vm.NewArrayBuffer(data).Value(), js.Bool(p.Key), js.Int(p.Timestamp), in.duration, config)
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
func (o wcEncoderOutput) Flushed()               { o.post(o.e.flushDone) }
func (o wcEncoderOutput) Failed(reason string) {
	o.post(func() {
		if reason == "" {
			reason = "Encoding error."
		}
		o.e.say("error", js.Str(reason))
	})
}

// NV12FullRange reports whether NV12 produces full-range samples.
func (p DecodedPicture) NV12FullRange() bool {
	f := vfFormats[p.Format]
	return p.FullRange && f != nil && !f.rgb
}

// NV12 returns the picture's visible rectangle scaled to w×h (even), as
// NV12: w*h bytes of luma, then w*h/2 of interleaved chroma. RGB is
// converted to BT.709 in the limited range; YUV samples are kept, with 8
// bits. nil when the picture is not one.
func (p DecodedPicture) NV12(w, h int) []byte {
	return p.AppendNV12(nil, w, h)
}

// AppendNV12 appends NV12(w, h) to dst so an encoder can reuse its buffer.
// The destination must not overlap the picture. Invalid input returns nil.
func (p DecodedPicture) AppendNV12(dst []byte, w, h int) []byte {
	if w <= 0 || h <= 0 || w%2 != 0 || h%2 != 0 || w > cvMaxPixels/h {
		return nil
	}
	f := p.pictureFormat()
	if f == nil {
		return nil
	}
	vis := p.Visible
	bounds := image.Rect(0, 0, p.Width, p.Height)
	if vis.Empty() {
		vis = bounds
	} else if !vis.In(bounds) {
		return nil
	}
	n := w * h * 3 / 2
	result := slices.Grow(dst, n)[:len(dst)+n]
	out := result[len(dst):]
	uv := out[w*h:]
	if f.rgb {
		p.rgbNV12(vis, out, w, h, f.bgr)
		return result
	}
	if f.name == "NV12" && vis.Dx() == w && vis.Dy() == h {
		// Already interleaved. Crops may start partway along a row.
		for i, ps := range f.planes {
			stride := p.Strides[i]
			src := p.Planes[i][vis.Min.Y/ps.sy*stride+vis.Min.X/ps.sx*ps.n:]
			for y := range h / ps.sy {
				copy(out[:w], src[y*stride:])
				out = out[w:]
			}
		}
		return result
	}
	// Choose the first sample of each component in the crop, leaving
	// interleaved chroma, row padding and high bit depths in place.
	write := func(i, k int, dst []byte, w, h, step int) {
		ps := f.planes[i]
		stride := p.Strides[i]
		start := vis.Min.Y/ps.sy*stride + (vis.Min.X/ps.sx*ps.n+k)*f.bytes
		src := nvPlane{
			pix: p.Planes[i][start:], w: (vis.Dx() + ps.sx - 1) / ps.sx, h: ps.rows(vis.Dy()),
			stride: stride, step: ps.n * f.bytes, shift: f.depth - 8,
		}
		src.write(dst, w, h, step)
	}
	write(0, 0, out, w, h, 1)
	write(1, 0, uv, w/2, h/2, 2)
	if f.name == "NV12" {
		write(1, 1, uv[1:], w/2, h/2, 2)
	} else {
		write(2, 0, uv[1:], w/2, h/2, 2)
	}
	return result
}

// rgb709 converts one RGB pixel to limited-range BT.709. Round before
// averaging chroma so scaled and unscaled frames give the same samples.
func rgb709(p []byte, ri, bi int) (y byte, u, v int) {
	r, g, b := int(p[ri]), int(p[1]), int(p[bi])
	y = byte((11966*r + 40254*g + 4064*b + 16<<16 + 32768) >> 16)
	u = (-6596*r - 22189*g + 28785*b + 128<<16 + 32768) >> 16
	v = (28785*r - 26145*g - 2640*b + 128<<16 + 32768) >> 16
	return
}

func (p DecodedPicture) rgbNV12(r image.Rectangle, out []byte, w, h int, bgr bool) {
	ri, bi := 0, 2
	if bgr {
		ri, bi = 2, 0
	}
	stride := p.Strides[0]
	src := p.Planes[0][r.Min.Y*stride+r.Min.X*4:]
	uv := out[w*h:]
	if w == r.Dx() && h == r.Dy() {
		// Each 2×2 block gives four lumas and one chroma pair.
		inRows(0, h/2, w*2, func(y0, y1 int) {
			for y := y0; y < y1; y++ {
				top := src[y*2*stride:]
				bot := top[stride:]
				ys, cs := out[2*y*w:], uv[y*w:]
				for x := 0; x < w; x += 2 {
					a, u0, v0 := rgb709(top[x*4:], ri, bi)
					b, u1, v1 := rgb709(top[x*4+4:], ri, bi)
					c, u2, v2 := rgb709(bot[x*4:], ri, bi)
					d, u3, v3 := rgb709(bot[x*4+4:], ri, bi)
					ys[x], ys[x+1], ys[w+x], ys[w+x+1] = a, b, c, d
					cs[x] = byte((u0 + u1 + u2 + u3 + 2) / 4)
					cs[x+1] = byte((v0 + v1 + v2 + v3 + 2) / 4)
				}
			}
		})
		return
	}
	sw, sh := r.Dx(), r.Dy()
	y, u, v := make([]byte, sw*sh), make([]byte, sw*sh), make([]byte, sw*sh)
	inRows(0, sh, sw, func(y0, y1 int) {
		for row := y0; row < y1; row++ {
			in := src[row*stride:]
			for x := range sw {
				l, a, b := rgb709(in[x*4:], ri, bi)
				i := row*sw + x
				y[i], u[i], v[i] = l, byte(a), byte(b)
			}
		}
	})
	nvPlane{y, sw, sh, sw, 1, 0}.write(out, w, h, 1)
	nvPlane{u, sw, sh, sw, 1, 0}.write(uv, w/2, h/2, 2)
	nvPlane{v, sw, sh, sw, 1, 0}.write(uv[1:], w/2, h/2, 2)
}

// nvPlane is one component on its way to NV12. The source samples
// are bytes or little-endian words with shift low bits to discard.
type nvPlane struct {
	pix          []byte
	w, h         int
	stride, step int // bytes between rows and samples
	shift        int
}

func (p nvPlane) sample(row []byte, off int) int {
	if p.shift == 0 {
		return int(row[off])
	}
	return int(byte(binary.LittleEndian.Uint16(row[off:]) >> p.shift))
}

// write scales to w×h, storing every step-th byte of dst (2 for U or V).
func (p nvPlane) write(dst []byte, w, h, step int) {
	stride := w * step
	if p.w == w && p.h == h {
		if p.stride == w && p.step == 1 && step == 1 {
			copy(dst, p.pix[:w*h])
			return
		}
		inRows(0, h, w, func(y0, y1 int) {
			for y := y0; y < y1; y++ {
				src, d := p.pix[y*p.stride:], dst[y*stride:]
				switch {
				case p.step == 1 && step == 1:
					copy(d[:w], src)
				case p.step == 1:
					for x, v := range src[:w] {
						d[x*step] = v
					}
				default:
					for x := range w {
						d[x*step] = byte(p.sample(src, x*p.step))
					}
				}
			}
		})
		return
	}
	// Bilinear interpolation in 1/256 of a sample, between pixel
	// centers. Every row reads the same horizontal positions.
	type position struct{ a, b, f int }
	at := func(i, n, of, stride int) position {
		q := int64(2*i+1)*int64(of)*128/int64(n) - 128
		q = max(0, min(q, int64(of-1)*256))
		a := int(q >> 8)
		return position{a * stride, min(a+1, of-1) * stride, int(q & 255)}
	}
	xs := make([]position, w)
	for x := range xs {
		xs[x] = at(x, w, p.w, p.step)
	}
	inRows(0, h, w, func(start, end int) {
		for y := start; y < end; y++ {
			row := at(y, h, p.h, p.stride)
			r0, r1, d := p.pix[row.a:], p.pix[row.b:], dst[y*stride:]
			for x, c := range xs {
				top := p.sample(r0, c.a)*(256-c.f) + p.sample(r0, c.b)*c.f
				bot := p.sample(r1, c.a)*(256-c.f) + p.sample(r1, c.b)*c.f
				d[x*step] = byte((top*(256-row.f) + bot*row.f + 32768) >> 16)
			}
		}
	})
}
