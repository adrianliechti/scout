package browser

// WebCodecs decoding: media.js's VideoDecoder and AudioDecoder hand their
// chunks to a decoder here, which gives them to the page's CodecHost (or
// decodes PCM itself) and hands back VideoFrames and AudioData, the
// frames in presentation order.

import (
	"encoding/binary"
	"image"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/adrianliechti/scout/internal/codec"
	"github.com/adrianliechti/scout/js"
)

// A CodecHost decodes for a page's WebCodecs decoders (VideoDecoder,
// AudioDecoder). A MediaHost that is one too decodes them; without one,
// a page decodes PCM audio only, and reports other codecs unsupported.
// Decoding needs the browser to play the kind of media (Options.Video,
// Options.Audio).
//
// The page calls a host from its goroutines, for each decoder in order:
// OpenDecoder first, CloseDecoder last. The methods must not block.
type CodecHost interface {
	// Decodes reports whether the host decodes a track's samples. Its
	// Config may be missing: an H.264 stream whose parameter sets come
	// with its key frames gets its avcC when the first one does.
	Decodes(t MediaTrack) bool
	// OpenDecoder opens a decoder for a track's samples, which reports
	// to out.
	OpenDecoder(id int, t MediaTrack, out DecoderOutput)
	// ReformatDecoder changes the format of the samples given next (a
	// configure() of a configured decoder, or new parameter sets).
	ReformatDecoder(id int, t MediaTrack)
	// Decode gives a decoder a sample, in decoding order, its data valid
	// during the call. Its PTS and DTS are its timestamp, Duration its
	// duration (0: unknown), in microseconds: the track's Timescale.
	Decode(id int, s MediaSample)
	// FlushDecoder has a decoder report the samples given before; it
	// calls out.Flushed once it has.
	FlushDecoder(id int)
	// CloseDecoder closes a decoder; it reports nothing more.
	CloseDecoder(id int)
}

// DecoderOutput is where a decoder reports each sample it is given, once,
// from any goroutine: as a picture (in any order: the page shows them in
// presentation order), audio, or nothing.
type DecoderOutput interface {
	Picture(p DecodedPicture)
	Audio(a DecodedAudio)
	// Skipped: a sample decoded to nothing to show or hear.
	Skipped()
	// Flushed: the samples given before FlushDecoder are reported.
	Flushed()
	// Failed: the decoder can't go on (a decoding error).
	Failed(reason string)
}

// DecodedPicture is a decoded video frame. The page keeps its planes: the
// host doesn't change them after.
type DecodedPicture struct {
	// Timestamp is its sample's PTS.
	Timestamp int64
	// Format is its pixels' VideoPixelFormat: NV12, I420, I420P10, BGRA...
	Format string
	// Width and Height are its coded size; Visible, unless empty, the
	// part shown. DisplayWidth and DisplayHeight, unless 0, are the size
	// to show that at (its pixel aspect ratio).
	Width, Height               int
	Visible                     image.Rectangle
	DisplayWidth, DisplayHeight int
	// Planes are its planes, Strides their rows' lengths in bytes.
	Planes  [][]byte
	Strides []int
	// Matrix, Primaries, Transfer and FullRange are its color space, as
	// VideoColorSpace names them ("bt709", "smpte170m"...; "" unknown).
	Matrix, Primaries, Transfer string
	FullRange                   bool
}

// DecodedAudio is decoded audio. The page keeps Data.
type DecodedAudio struct {
	// Timestamp is its sample's PTS.
	Timestamp  int64
	SampleRate float64
	Channels   int
	// Data is its frames, planar: each channel's after the one before.
	Data []float32
}

// How many samples a decoder is given ahead of what it reported: with as
// many, it is saturated, and chunks wait in the codec's queue
// (decodeQueueSize).
const (
	decodeAheadVideo = 4
	decodeAheadAudio = 16
)

var decoderSeq atomic.Int64

// How a decoder's chunks are converted for its host.
const (
	convNone   = iota
	convAnnexB // H.264 Annex B: length-prefixed, the parameter sets as the avcC
	convADTS   // AAC in ADTS: raw, the header as the ES_Descriptor
)

// wcDecoder is a VideoDecoder's or AudioDecoder's decoder.
type wcDecoder struct {
	c       *Context
	sink    *js.Object // media.js's: (type, ...args)
	host    CodecHost
	id      int
	video   bool
	track   MediaTrack
	conv    int
	open    bool // the host has the decoder open
	reorder int  // pictures held back for presentation order
	cfg     wcConfig

	durations map[int64]int64
	inflight  int  // samples given, not reported
	busy      bool // saturated, as media.js knows
	held      []heldPicture
	flushes   []js.Value
	closed    bool

	mu     sync.Mutex
	events []func()
	posted bool
	gone   bool
}

type heldPicture struct {
	fr *vfFrame
	p  DecodedPicture
}

// wcConfig is what a VideoDecoderConfig says of the frames: their display
// aspect, rotation, flip and color space.
type wcConfig struct {
	aspectW, aspectH int
	rotation         int
	flip             bool
	matrix           string
	primaries        string
	transfer         string
	fullRange        *bool
}

// decoderTrack is the track of a decoder configuration (media.js's
// converted dictionary), and how its chunks are converted; ok is false
// for a codec scout doesn't know.
func decoderTrack(video bool, cfg *js.Object) (t MediaTrack, conv int, reorder int, ok bool) {
	name := toStr(jsGet(cfg, "codec"))
	var desc []byte
	if d := jsGet(cfg, "description"); !d.IsUndefined() {
		desc = append([]byte(nil), bytesOf(d)...)
	}
	t = MediaTrack{Codec: name, Timescale: 1_000_000}
	if video {
		t.Kind = "video"
		t.Width, t.Height = int(toInt(jsGet(cfg, "codedWidth"))), int(toInt(jsGet(cfg, "codedHeight")))
		t.CodedWidth, t.CodedHeight = t.Width, t.Height
		switch {
		case strings.HasPrefix(name, "avc1.") || strings.HasPrefix(name, "avc3."):
			if !hexCodec(name[5:], 6) {
				return t, 0, 0, false
			}
			t.Format, t.ConfigBox = "avc1", "avcC"
			if len(desc) == 0 {
				return t, convAnnexB, 0, true
			}
			t.Config = desc
			if sps, _ := codec.AVCParameterSets(desc); len(sps) > 0 {
				reorder = codec.AVCReorder(sps[0])
			}
			return t, convNone, reorder, true
		case strings.HasPrefix(name, "hvc1.") || strings.HasPrefix(name, "hev1."):
			if len(desc) < 23 {
				return t, 0, 0, false // (Annex B HEVC: not yet)
			}
			t.Format, t.ConfigBox, t.Config = "hvc1", "hvcC", desc
			return t, convNone, codec.HEVCReorder(desc), true
		case strings.HasPrefix(name, "vp09."):
			if t.Config = codec.VPCC(name); t.Config == nil {
				return t, 0, 0, false
			}
			t.Format, t.ConfigBox = "vp09", "vpcC"
			return t, convNone, 0, true
		case name == "vp8":
			t.Format = "vp08"
			return t, convNone, 0, true
		case strings.HasPrefix(name, "av01."):
			c := codec.AV1C(name)
			if c == nil {
				return t, 0, 0, false
			}
			if len(desc) >= 4 && desc[0] == 0x81 {
				c = desc
			}
			t.Format, t.ConfigBox, t.Config = "av01", "av1C", c
			return t, convNone, 0, true
		}
		return t, 0, 0, false
	}
	t.Kind = "audio"
	t.SampleRate = float64(toInt(jsGet(cfg, "sampleRate")))
	t.Channels = int(toInt(jsGet(cfg, "numberOfChannels")))
	lower := strings.ToLower(name)
	switch {
	case strings.HasPrefix(name, "mp4a.40."):
		if n, err := strconv.Atoi(name[8:]); err != nil || n <= 0 || n > 45 {
			return t, 0, 0, false
		}
		fallthrough
	case name == "mp4a.66" || name == "mp4a.67" || name == "mp4a.68":
		t.Format, t.ConfigBox, t.ObjectType = "mp4a", "esds", 0x40
		if len(desc) == 0 {
			return t, convADTS, 0, true
		}
		t.Config = codec.ESDescriptor(desc)
		return t, convNone, 0, true
	case name == "mp3" || lower == "mp4a.69" || lower == "mp4a.6b":
		t.Format, t.Codec, t.ObjectType = ".mp3", "mp3", 0x6B
		return t, convNone, 0, true
	case name == "opus":
		t.Format, t.ConfigBox = "Opus", "OpusHead"
		switch {
		case len(desc) >= 19 && string(desc[:8]) == "OpusHead":
			t.Config = desc
		case len(desc) == 0 && t.Channels <= 2:
			t.Config = codec.OpusHead(t.Channels, int(t.SampleRate))
		default:
			return t, 0, 0, false
		}
		t.SampleRate = 48000
		return t, convNone, 0, true
	case name == "flac":
		if len(desc) < 8 || string(desc[:4]) != "fLaC" {
			return t, 0, 0, false
		}
		t.Format, t.ConfigBox, t.Config = "fLaC", "dfLa", append([]byte{0, 0, 0, 0}, desc[4:]...)
		return t, convNone, 0, true
	case name == "vorbis":
		if len(desc) == 0 {
			return t, 0, 0, false
		}
		t.Format, t.ConfigBox, t.Config = "vorbis", "vorbis", desc
		return t, convNone, 0, true
	case pcmCodecs[name] != 0:
		t.Format = name
		return t, convNone, 0, true
	}
	return t, 0, 0, false
}

func hexCodec(s string, n int) bool {
	if len(s) != n {
		return false
	}
	for _, r := range s {
		if !strings.ContainsRune("0123456789abcdefABCDEF", r) {
			return false
		}
	}
	return true
}

// decoderHost returns who decodes a track: nil when nobody does.
func (c *Context) decoderHost(t MediaTrack) CodecHost {
	o := &c.page.b.opts
	if t.Kind == "video" && o.Video == nil || t.Kind == "audio" && o.Audio == nil {
		return nil
	}
	if pcmCodecs[t.Codec] != 0 {
		return pcmDecoder{}
	}
	if h, ok := c.page.mediaHostOf().(CodecHost); ok && h.Decodes(t) {
		return h
	}
	return nil
}

func readConfig(cfg *js.Object) wcConfig {
	w := wcConfig{
		aspectW: int(toInt(jsGet(cfg, "displayAspectWidth"))), aspectH: int(toInt(jsGet(cfg, "displayAspectHeight"))),
		rotation: int(toInt(jsGet(cfg, "rotation"))) % 360, flip: jsGet(cfg, "flip").Truthy(),
	}
	if cs, ok := asObj(jsGet(cfg, "colorSpace")); ok {
		w.matrix, w.primaries, w.transfer = optStr(jsGet(cs, "matrix")), optStr(jsGet(cs, "primaries")), optStr(jsGet(cs, "transfer"))
		if fr := jsGet(cs, "fullRange"); !isNullish(fr) {
			b := fr.Truthy()
			w.fullRange = &b
		}
	}
	return w
}

func optStr(v js.Value) string {
	if isNullish(v) {
		return ""
	}
	return toStr(v)
}

func (c *Context) installWebCodecs(n *js.Object) {
	vm := c.realm()
	def := func(name string, f func(call *js.Call) js.Value) {
		_ = n.Set(name, newFn(vm, name, func(call *js.Call) (js.Value, error) { return f(call), nil }))
	}
	decoderOf := func(v js.Value) *wcDecoder {
		d, _ := cvHost(v).(*wcDecoder)
		if d == nil || d.closed {
			return nil
		}
		return d
	}
	// codecSupported(kind, config): whether a decoder configuration is.
	def("codecSupported", func(call *js.Call) js.Value {
		cfg, ok := asObj(call.Arg(1))
		if !ok {
			return js.False
		}
		t, _, _, ok := decoderTrack(call.String(0) == "video", cfg)
		return js.Bool(ok && c.decoderHost(t) != nil)
	})
	// codecOpen(kind, config, sink): a decoder, or null for a
	// configuration nobody decodes.
	def("codecOpen", func(call *js.Call) js.Value {
		cfg, ok1 := asObj(call.Arg(1))
		sink, ok2 := asObj(call.Arg(2))
		if !ok1 || !ok2 {
			return js.Null
		}
		video := call.String(0) == "video"
		t, conv, reorder, ok := decoderTrack(video, cfg)
		host := c.decoderHost(t)
		if !ok || host == nil {
			return js.Null
		}
		d := &wcDecoder{c: c, sink: sink, host: host, id: int(decoderSeq.Add(1)), video: video, track: t, conv: conv,
			reorder: reorder, cfg: readConfig(cfg), durations: map[int64]int64{}}
		if conv == convNone { // (the others with their first key frame)
			d.open = true
			host.OpenDecoder(d.id, t, wcOutput{d})
		}
		return c.cvHandle(d)
	})
	// codecConfigure(decoder, config): configures a configured decoder
	// anew; false when nobody decodes the configuration.
	def("codecConfigure", func(call *js.Call) js.Value {
		d := decoderOf(call.Arg(0))
		cfg, ok := asObj(call.Arg(1))
		if d == nil || !ok {
			return js.False
		}
		t, conv, reorder, ok := decoderTrack(d.video, cfg)
		host := c.decoderHost(t)
		if !ok || host == nil {
			return js.False
		}
		if host != d.host {
			if d.open {
				d.host.CloseDecoder(d.id)
			}
			d.host, d.open = host, false
		}
		d.track, d.conv, d.reorder, d.cfg = t, conv, reorder, readConfig(cfg)
		switch {
		case conv != convNone: // (with the next key frame's configuration)
		case d.open:
			d.host.ReformatDecoder(d.id, t)
		default:
			d.open = true
			d.host.OpenDecoder(d.id, t, wcOutput{d})
		}
		return js.True
	})
	// codecDecode(decoder, data, key, timestamp, duration): gives it a
	// chunk; a message when it can't be decoded.
	def("codecDecode", func(call *js.Call) js.Value {
		d := decoderOf(call.Arg(0))
		if d == nil {
			return js.Undefined
		}
		s := MediaSample{Data: bytesOf(call.Arg(1)), Sync: call.Bool(2)}
		s.PTS = toInt(call.Arg(3))
		s.DTS = s.PTS
		if dur := call.Arg(4); !isNullish(dur) {
			s.Duration = uint32(min(toInt(dur), math.MaxUint32))
			d.durations[s.PTS] = toInt(dur)
		}
		if msg := d.prepare(&s); msg != "" {
			return js.Str(msg)
		}
		d.inflight++
		if d.inflight >= d.ahead() {
			d.busy = true
		}
		d.host.Decode(d.id, s)
		return js.Undefined
	})
	// codecBusy(decoder): saturated (it says "ready" when it no longer is).
	def("codecBusy", func(call *js.Call) js.Value {
		d := decoderOf(call.Arg(0))
		return js.Bool(d != nil && d.busy)
	})
	// codecFlush(decoder, token): it says "flushed" with token once what
	// it was given is out.
	def("codecFlush", func(call *js.Call) js.Value {
		d := decoderOf(call.Arg(0))
		if d == nil {
			return js.Undefined
		}
		d.flushes = append(d.flushes, call.Arg(1))
		if d.open {
			d.host.FlushDecoder(d.id)
		} else {
			d.post(d.flushed)
		}
		return js.Undefined
	})
	// codecClose(decoder): closes it; it says nothing more.
	def("codecClose", func(call *js.Call) js.Value {
		if d := decoderOf(call.Arg(0)); d != nil {
			d.close()
		}
		return js.Undefined
	})
}

func (d *wcDecoder) ahead() int {
	if d.video {
		return decodeAheadVideo
	}
	return decodeAheadAudio
}

// prepare converts a sample for the host, opening the decoder or
// changing its format when its parameter sets come.
func (d *wcDecoder) prepare(s *MediaSample) string {
	switch d.conv {
	case convAnnexB:
		if !codec.IsAnnexB(s.Data) {
			if !d.open {
				return "A key frame is required to have SPS and PPS."
			}
			return ""
		}
		var sps, pps, rest [][]byte
		for _, u := range codec.SplitAnnexB(s.Data) {
			switch u[0] & 0x1F {
			case 7:
				sps = append(sps, u)
			case 8:
				pps = append(pps, u)
			case 9: // access unit delimiter
			default:
				rest = append(rest, u)
			}
		}
		if cfg := codec.AVCConfig(sps, pps); cfg != nil && string(cfg) != string(d.track.Config) {
			d.track.Config = cfg
			d.reorder = codec.AVCReorder(sps[0])
			if d.open {
				d.host.ReformatDecoder(d.id, d.track)
			} else {
				d.open = true
				d.host.OpenDecoder(d.id, d.track, wcOutput{d})
			}
		}
		if !d.open {
			return "A key frame is required to have SPS and PPS."
		}
		s.Data = codec.LengthPrefixed(rest)
	case convADTS:
		asc, payload, ok := codec.ADTS(s.Data)
		if !ok {
			if !d.open {
				return "AAC without a description must be in ADTS."
			}
			return ""
		}
		if cfg := codec.ESDescriptor(asc); string(cfg) != string(d.track.Config) {
			d.track.Config = cfg
			if d.open {
				d.host.ReformatDecoder(d.id, d.track)
			} else {
				d.open = true
				d.host.OpenDecoder(d.id, d.track, wcOutput{d})
			}
		}
		s.Data = payload
	}
	return ""
}

func (d *wcDecoder) close() {
	d.closed = true
	d.mu.Lock()
	d.gone, d.events = true, nil
	d.mu.Unlock()
	if d.open {
		d.open = false
		d.host.CloseDecoder(d.id)
	}
	d.held, d.flushes = nil, nil
}

// post runs fn on the event loop, after what was posted before.
func (d *wcDecoder) post(fn func()) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.gone {
		return
	}
	d.events = append(d.events, fn)
	if !d.posted {
		d.posted = true
		d.c.page.post(d.drain)
	}
}

func (d *wcDecoder) drain() {
	d.mu.Lock()
	events := d.events
	d.events, d.posted = nil, false
	d.mu.Unlock()
	for _, fn := range events {
		if d.closed || d.c.disposed {
			return
		}
		fn()
	}
}

func (d *wcDecoder) say(typ string, args ...js.Value) {
	if d.closed || d.c.disposed {
		return
	}
	if _, err := d.sink.Call(js.Undefined, append([]js.Value{js.Str(typ)}, args...)...); err != nil {
		d.c.reportException(err)
	}
}

// reported counts a sample reported, and says when the decoder is no
// longer saturated.
func (d *wcDecoder) reported() {
	if d.inflight > 0 {
		d.inflight--
	}
	if d.busy && d.inflight < d.ahead() {
		d.busy = false
		d.say("ready")
	}
}

func (d *wcDecoder) picture(p DecodedPicture) {
	d.reported()
	fr := pictureFrame(p)
	if fr == nil {
		return
	}
	i := sort.Search(len(d.held), func(i int) bool { return d.held[i].p.Timestamp > p.Timestamp })
	d.held = append(d.held, heldPicture{})
	copy(d.held[i+1:], d.held[i:])
	d.held[i] = heldPicture{fr, p}
	for len(d.held) > d.reorder {
		h := d.held[0]
		d.held = d.held[1:]
		d.emit(h)
	}
}

func (d *wcDecoder) flushed() {
	for len(d.held) > 0 && !d.closed {
		h := d.held[0]
		d.held = d.held[1:]
		d.emit(h)
	}
	if len(d.flushes) > 0 {
		tok := d.flushes[0]
		d.flushes = d.flushes[1:]
		d.say("flushed", tok)
	}
}

// emit gives media.js a picture as a VideoFrame's arguments.
func (d *wcDecoder) emit(h heldPicture) {
	p, fr := h.p, h.fr
	vis := p.Visible
	if vis.Empty() {
		vis = image.Rect(0, 0, fr.w, fr.h)
	}
	vw, vh := vis.Dx(), vis.Dy()
	dw, dh := vw, vh
	if a := d.cfg; a.aspectW > 0 && a.aspectH > 0 {
		// The visible size grown to the aspect ratio (media's natural size).
		if float64(a.aspectW)/float64(a.aspectH) > float64(vw)/float64(vh) {
			dw = int(math.Round(float64(vh) * float64(a.aspectW) / float64(a.aspectH)))
		} else {
			dh = int(math.Round(float64(vw) * float64(a.aspectH) / float64(a.aspectW)))
		}
	} else if p.DisplayWidth > 0 && p.DisplayHeight > 0 {
		dw, dh = p.DisplayWidth, p.DisplayHeight
	}
	if d.cfg.rotation%180 != 0 {
		dw, dh = dh, dw
	}
	dur := js.Null
	if v, ok := d.durations[p.Timestamp]; ok {
		dur = js.Int(v)
		delete(d.durations, p.Timestamp)
	}
	c := d.c
	cs := c.realm().NewObject()
	pick := func(v, def string, valid []string) js.Value {
		for _, s := range []string{v, def} {
			for _, ok := range valid {
				if s == ok {
					return js.Str(s)
				}
			}
		}
		return js.Null
	}
	rgb := vfFormats[p.Format].rgb
	def := wcConfig{matrix: "bt709", primaries: "bt709", transfer: "bt709"}
	if rgb {
		def = wcConfig{matrix: "rgb", primaries: "bt709", transfer: "iec61966-2-1"}
	}
	cfg := d.cfg
	first := func(a, b string) string {
		if a != "" {
			return a
		}
		return b
	}
	_ = cs.Set("matrix", pick(first(p.Matrix, cfg.matrix), def.matrix, enumsMatrix))
	_ = cs.Set("primaries", pick(first(p.Primaries, cfg.primaries), def.primaries, enumsPrimaries))
	_ = cs.Set("transfer", pick(first(p.Transfer, cfg.transfer), def.transfer, enumsTransfer))
	full := p.FullRange || rgb
	if p.Matrix == "" && cfg.fullRange != nil {
		full = *cfg.fullRange
	}
	_ = cs.Set("fullRange", js.Bool(full))
	ints := func(v ...int) js.Value {
		vals := make([]js.Value, len(v))
		for i, x := range v {
			vals[i] = js.Int(int64(x))
		}
		return c.array(vals).Value()
	}
	d.say("frame", c.cvHandle(fr), js.Str(fr.f.name), js.Int(int64(fr.w)), js.Int(int64(fr.h)),
		ints(vis.Min.X, vis.Min.Y, vw, vh), ints(dw, dh), js.Int(int64(d.cfg.rotation)), js.Bool(d.cfg.flip),
		js.Int(p.Timestamp), dur, cs.Value())
}

var (
	enumsPrimaries = []string{"bt709", "bt470bg", "smpte170m", "bt2020", "smpte432"}
	enumsTransfer  = []string{"bt709", "smpte170m", "iec61966-2-1", "linear", "pq", "hlg"}
	enumsMatrix    = []string{"rgb", "bt709", "bt470bg", "smpte170m", "bt2020-ncl"}
)

// pictureFrame makes a VideoFrame's pixels of a picture; nil when its
// planes don't hold its format at its size.
func pictureFrame(p DecodedPicture) *vfFrame {
	f := vfFormats[p.Format]
	if f == nil || p.Width <= 0 || p.Height <= 0 || p.Width > cvMaxPixels/p.Height || len(p.Planes) != len(f.planes) || len(p.Strides) != len(f.planes) {
		return nil
	}
	fr := &vfFrame{f: f, w: p.Width, h: p.Height, planes: make([][]byte, len(f.planes)), color: vfColor{matrix: p.Matrix, full: p.FullRange}}
	if fr.color.matrix == "" {
		fr.color.matrix = "bt709"
	}
	for i := range f.planes {
		rb, rows := f.stride(i, p.Width), f.planes[i].rows(p.Height)
		src, stride := p.Planes[i], p.Strides[i]
		if stride < rb || len(src) < stride*(rows-1)+rb {
			return nil
		}
		if stride == rb {
			fr.planes[i] = src[:rb*rows]
			continue
		}
		plane := make([]byte, rb*rows)
		for y := 0; y < rows; y++ {
			copy(plane[y*rb:(y+1)*rb], src[y*stride:])
		}
		fr.planes[i] = plane
	}
	return fr
}

func (d *wcDecoder) audio(a DecodedAudio) {
	d.reported()
	if a.Channels <= 0 || len(a.Data) < a.Channels || a.SampleRate <= 0 {
		return
	}
	frames := len(a.Data) / a.Channels
	buf := make([]byte, frames*a.Channels*4)
	for i, v := range a.Data[:frames*a.Channels] {
		binary.LittleEndian.PutUint32(buf[i*4:], math.Float32bits(v))
	}
	delete(d.durations, a.Timestamp)
	d.say("audio", d.c.realm().NewArrayBuffer(buf).Value(), js.Number(a.SampleRate), js.Int(int64(frames)), js.Int(int64(a.Channels)), js.Int(a.Timestamp))
}

// wcOutput is a decoder's DecoderOutput.
type wcOutput struct{ d *wcDecoder }

func (o wcOutput) Picture(p DecodedPicture) { o.d.post(func() { o.d.picture(p) }) }
func (o wcOutput) Audio(a DecodedAudio)     { o.d.post(func() { o.d.audio(a) }) }
func (o wcOutput) Skipped()                 { o.d.post(o.d.reported) }
func (o wcOutput) Flushed()                 { o.d.post(o.d.flushed) }
func (o wcOutput) Failed(reason string) {
	o.d.post(func() {
		if reason == "" {
			reason = "Decoding error."
		}
		o.d.say("error", js.Str(reason))
	})
}

// pcmCodecs are the PCM codecs pages decode themselves: their bytes in a
// sample.
var pcmCodecs = map[string]int{"pcm-u8": 1, "pcm-s16": 2, "pcm-s24": 3, "pcm-s32": 4, "pcm-f32": 4, "ulaw": 1, "alaw": 1}

// pcmDecoder decodes PCM (WebCodecs' pcm-* codecs, μ-law and A-law):
// interleaved little-endian samples to planar float32.
type pcmDecoder struct{}

var pcmDecoders sync.Map // id -> pcmState

type pcmState struct {
	t   MediaTrack
	out DecoderOutput
}

func (pcmDecoder) Decodes(t MediaTrack) bool { return pcmCodecs[t.Codec] != 0 }
func (pcmDecoder) OpenDecoder(id int, t MediaTrack, out DecoderOutput) {
	pcmDecoders.Store(id, pcmState{t, out})
}
func (pcmDecoder) ReformatDecoder(id int, t MediaTrack) {
	if v, ok := pcmDecoders.Load(id); ok {
		st := v.(pcmState)
		st.t = t
		pcmDecoders.Store(id, st)
	}
}
func (pcmDecoder) FlushDecoder(id int) {
	if v, ok := pcmDecoders.Load(id); ok {
		v.(pcmState).out.Flushed()
	}
}
func (pcmDecoder) CloseDecoder(id int) { pcmDecoders.Delete(id) }

func (pcmDecoder) Decode(id int, s MediaSample) {
	v, ok := pcmDecoders.Load(id)
	if !ok {
		return
	}
	st := v.(pcmState)
	size, ch := pcmCodecs[st.t.Codec], st.t.Channels
	frames := len(s.Data) / (size * ch)
	if frames == 0 {
		st.out.Skipped()
		return
	}
	data := make([]float32, frames*ch)
	for f := 0; f < frames; f++ {
		for k := 0; k < ch; k++ {
			b := s.Data[(f*ch+k)*size:]
			var x float32
			switch st.t.Codec {
			case "pcm-u8":
				x = (float32(b[0]) - 128) / 128
			case "pcm-s16":
				x = float32(int16(binary.LittleEndian.Uint16(b))) / 32768
			case "pcm-s24":
				x = float32(int32(uint32(b[0])<<8|uint32(b[1])<<16|uint32(b[2])<<24)>>8) / 8388608
			case "pcm-s32":
				x = float32(float64(int32(binary.LittleEndian.Uint32(b))) / 2147483648)
			case "pcm-f32":
				x = math.Float32frombits(binary.LittleEndian.Uint32(b))
			case "ulaw":
				x = float32(ulaw(b[0])) / 32768
			case "alaw":
				x = float32(alaw(b[0])) / 32768
			}
			data[k*frames+f] = x
		}
	}
	st.out.Audio(DecodedAudio{Timestamp: s.PTS, SampleRate: st.t.SampleRate, Channels: ch, Data: data})
}

// ulaw and alaw expand G.711 samples to 16 bits.
func ulaw(u byte) int {
	u = ^u
	t := (int(u&0x0F)<<3 + 0x84) << ((u & 0x70) >> 4)
	if u&0x80 != 0 {
		return 0x84 - t
	}
	return t - 0x84
}

func alaw(a byte) int {
	a ^= 0x55
	t := int(a&0x0F) << 4
	seg := int(a&0x70) >> 4
	switch seg {
	case 0:
		t += 8
	case 1:
		t += 0x108
	default:
		t = (t + 0x108) << (seg - 1)
	}
	if a&0x80 != 0 {
		return t
	}
	return -t
}
