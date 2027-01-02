package browser

// WebCodecs decoding: media.js's VideoDecoder and AudioDecoder hand their
// chunks to a decoder here, which gives them to the page's CodecHost (or
// decodes PCM and H.264 itself) and hands back VideoFrames and AudioData, the
// frames in presentation order. webcodecs_encoder.go encodes.

import (
	"bytes"
	"encoding/binary"
	"image"
	"math"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/adrianliechti/scout/internal/codec"
	"github.com/adrianliechti/scout/js"
)

// A CodecHost decodes for a page's WebCodecs decoders (VideoDecoder,
// AudioDecoder). A MediaHost that is one too decodes them. What it doesn't
// decode, or without one, a page decodes itself if it is PCM audio or
// progressive H.264 video; it reports other codecs unsupported.
// Decoding needs the browser to play the kind of media (Options.Video,
// Options.Audio).
//
// The page calls a host from its goroutines, for each decoder in order:
// OpenDecoder first, CloseDecoder last. The methods must not block.
type CodecHost interface {
	// Decodes reports whether the host decodes a track's samples. Its
	// Config and size may be missing: a stream whose parameter sets come
	// with its key frames (H.264 and H.265 in Annex B, AV1) gets them when
	// the first one does.
	Decodes(t MediaTrack) bool
	// OpenDecoder opens a decoder for a track's samples, which reports
	// to out.
	OpenDecoder(id int, t MediaTrack, out DecoderOutput)
	// ReformatDecoder changes the format of the samples given next (a
	// configure() of a configured decoder, or new parameter sets). The
	// page drains the previous format with FlushDecoder first.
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
	// Held: the decoder took a sample whose picture or audio comes later,
	// and then doesn't count as another sample's.
	Held()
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
	// Ordered: the decoder reports its pictures in presentation order, so
	// the page holds none back.
	Ordered bool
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
	// VideoColorSpace names them ("bt709", "smpte170m"...). Without a
	// Matrix, the page takes the range of the track.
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

var codecSeq atomic.Int64

// How a decoder's chunks are converted for its host.
const (
	convNone   = iota
	convAnnexB // H.264 or H.265 in Annex B: length-prefixed, the parameter sets as the avcC or hvcC
	convAV1    // the sequence header as the av1C
	convVP9    // as they are; the size from the key frames
	convADTS   // AAC in ADTS: raw, the header as the ES_Descriptor
)

// wcCodec is what a decoder and an encoder share: what they were given and
// haven't reported, and what they say to media.js from the event loop.
type wcCodec struct {
	c     *Context
	sink  *js.Object // media.js's: (type, ...args)
	id    int
	limit int // the inputs given ahead of what is reported

	inflight int  // inputs given, not reported
	busy     bool // saturated, as media.js knows
	closed   bool
	dirty    bool // input since the last flush request
	draining bool // waiting for the last flush before a format change
	inputs   []wcInput
	flushes  []wcFlush

	mu     sync.Mutex
	events []func()
	posted bool
	gone   bool
}

// Timestamps may repeat. Keep the metadata of the few pictures in flight
// in submission order, separately on each side of a flush. A picture the
// host drops must not supply metadata to the next stream.
type wcInput struct {
	timestamp int64
	duration  js.Value
	space     wcColorSpace // for the encoder
}

type wcFlush struct {
	token  js.Value // undefined for a flush before a format change
	inputs []wcInput
}

// wcDecoder is a VideoDecoder's or AudioDecoder's decoder.
type wcDecoder struct {
	wcCodec
	host    CodecHost
	video   bool
	track   MediaTrack
	conv    int
	open    bool // the host has the decoder open
	stale   bool // but not yet with the track
	reorder int  // pictures held back for presentation order
	guessed bool // reorder is a guess, to raise when a picture comes late
	last    int64
	late    int // samples held: what they decode to comes later
	cfg     wcConfig
	held    []heldPicture
}

type heldPicture struct {
	fr       *vfFrame
	p        DecodedPicture
	duration js.Value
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
	// Without a description, or one that says how the stream reorders its
	// pictures, a page that asks for low latency gets each at once.
	t.LowLatency = jsGet(cfg, "optimizeForLatency").Truthy()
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
			reorder = t.parameters(false)
			return t, convNone, reorder, true
		case strings.HasPrefix(name, "hvc1.") || strings.HasPrefix(name, "hev1."):
			t.Format, t.ConfigBox = "hvc1", "hvcC"
			if len(desc) == 0 {
				return t, convAnnexB, 0, true
			}
			if len(desc) < 23 {
				return t, 0, 0, false
			}
			t.Config = desc
			reorder = t.parameters(false)
			return t, convNone, reorder, true
		case strings.HasPrefix(name, "vp09."):
			if t.Config = codec.VPCC(name); t.Config == nil {
				return t, 0, 0, false
			}
			t.Format, t.ConfigBox = "vp09", "vpcC"
			c := t.Config
			t.stream(codec.Stream{ReorderKnown: true, Color: codec.Color{Known: true,
				Primaries: int(c[7]), Transfer: int(c[8]), Matrix: int(c[9]), Full: c[6]&1 != 0}}, false)
			return t, convVP9, 0, true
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
			return t, convAV1, 0, true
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

// parameters reads the parameter sets of a track's Config: it sets the
// track's color space, and its size unless that is known and stays. It
// returns how many pictures to hold back for presentation order.
func (t *MediaTrack) parameters(resize bool) (reorder int) {
	var st codec.Stream
	switch t.Format {
	case "avc1":
		if sps, _ := codec.AVCParameterSets(t.Config); len(sps) > 0 {
			st = codec.AVCStream(sps[0])
		}
	case "hvc1":
		st = codec.HEVCStream(t.Config)
	}
	return t.stream(st, resize)
}

func (t *MediaTrack) stream(st codec.Stream, resize bool) (reorder int) {
	if st.Width > 0 && st.Height > 0 && (resize || t.CodedWidth == 0) {
		t.Width, t.Height, t.CodedWidth, t.CodedHeight = st.Width, st.Height, st.Width, st.Height
	}
	t.color = streamColor(st.Color)
	t.FullRange = st.Color.Full
	reorder = st.Reorder
	if t.LowLatency && !st.ReorderKnown {
		reorder = 0
	}
	t.Reordered = reorder > 0
	return reorder
}

// streamColor names a stream's color space as VideoColorSpace does.
func streamColor(c codec.Color) wcColorSpace {
	out := wcColorSpace{full: c.Full}
	if !c.Known {
		return out
	}
	out.primaries = map[int]string{1: "bt709", 5: "bt470bg", 6: "smpte170m", 9: "bt2020", 12: "smpte432"}[c.Primaries]
	out.transfer = map[int]string{1: "bt709", 6: "smpte170m", 8: "linear", 13: "iec61966-2-1", 16: "pq", 18: "hlg"}[c.Transfer]
	out.matrix = map[int]string{0: "rgb", 1: "bt709", 5: "bt470bg", 6: "smpte170m", 9: "bt2020-ncl"}[c.Matrix]
	return out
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
	if h := (h264Host{}); h.Decodes(t) {
		return h
	}
	return nil
}

// reorders sets how many pictures the decoder holds back.
func (d *wcDecoder) reorders(n int) {
	d.reorder, d.guessed, d.last = n, n == 0 && d.video, math.MinInt64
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
	// A host holds onto its output (and thus the realm) until Close.
	// Keep only live codecs in the disposal hook, including in workers.
	type closer interface{ close() }
	var live map[closer]struct{}
	keep := func(v closer) js.Value {
		if live == nil {
			live = make(map[closer]struct{})
			c.onDispose = append(c.onDispose, func() {
				for v := range live {
					v.close()
				}
				live = nil
			})
		}
		live[v] = struct{}{}
		return c.cvHandle(v)
	}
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
	encoderOf := func(v js.Value) *wcEncoder {
		e, _ := cvHost(v).(*wcEncoder)
		if e == nil || e.closed {
			return nil
		}
		return e
	}
	// codecSupported(kind, config): whether a configuration is, of a
	// decoder (kind "video" or "audio") or an encoder ("video-encoder").
	def("codecSupported", func(call *js.Call) js.Value {
		cfg, ok := asObj(call.Arg(1))
		if !ok {
			return js.False
		}
		if call.String(0) == "video-encoder" {
			ec, ok := encoderConfig(cfg)
			return js.Bool(ok && c.encoderHost(ec.EncoderConfig) != nil)
		}
		t, _, _, ok := decoderTrack(call.String(0) == "video", cfg)
		return js.Bool(ok && c.decoderHost(t) != nil)
	})
	// codecOpen(kind, config, sink): a decoder or an encoder, or null for a
	// configuration nobody decodes or encodes.
	def("codecOpen", func(call *js.Call) js.Value {
		cfg, ok1 := asObj(call.Arg(1))
		sink, ok2 := asObj(call.Arg(2))
		if !ok1 || !ok2 || c.disposed {
			return js.Null
		}
		if call.String(0) == "video-encoder" {
			if e := c.openEncoder(cfg, sink); e != nil {
				return keep(e)
			}
			return js.Null
		}
		video := call.String(0) == "video"
		t, conv, reorder, ok := decoderTrack(video, cfg)
		host := c.decoderHost(t)
		if !ok || host == nil {
			return js.Null
		}
		limit := decodeAheadAudio
		if video {
			limit = decodeAheadVideo
		}
		d := &wcDecoder{wcCodec: wcCodec{c: c, sink: sink, id: int(codecSeq.Add(1)), limit: limit},
			host: host, video: video, track: t, conv: conv, cfg: readConfig(cfg)}
		d.reorders(reorder)
		if conv == convNone { // (the others with their first key frame)
			d.reopen()
		}
		return keep(d)
	})
	// codecConfigure(codec, config): configures a configured decoder or
	// encoder anew; false when nobody takes the configuration.
	def("codecConfigure", func(call *js.Call) js.Value {
		cfg, ok := asObj(call.Arg(1))
		if e := encoderOf(call.Arg(0)); e != nil {
			return js.Bool(ok && e.configure(cfg))
		}
		d := decoderOf(call.Arg(0))
		if d == nil || !ok {
			return js.False
		}
		t, conv, reorder, ok := decoderTrack(d.video, cfg)
		host := c.decoderHost(t)
		if !ok || host == nil {
			return js.False
		}
		// A host can be a value containing a slice or map. When it
		// cannot be compared, open a new decoder instead of reusing one.
		if !reflect.ValueOf(host).Comparable() || host != d.host {
			if d.open {
				d.host.CloseDecoder(d.id)
				d.id = int(codecSeq.Add(1))
			}
			d.host, d.open = host, false
		}
		d.track, d.conv, d.cfg = t, conv, readConfig(cfg)
		d.reorders(reorder)
		d.stale = d.open
		if conv == convNone {
			d.reopen()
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
		dur := call.Arg(4)
		if !isNullish(dur) {
			s.Duration = uint32(min(toInt(dur), math.MaxUint32))
		}
		if msg := d.prepare(&s); msg != "" {
			return js.Str(msg)
		}
		if d.draining {
			return js.False // retry this chunk after the previous format drains
		}
		if d.video {
			d.inputs = append(d.inputs, wcInput{timestamp: s.PTS, duration: dur})
		}
		d.given()
		d.host.Decode(d.id, s)
		return js.Undefined
	})
	// codecEncode(encoder, frame, visible, display space, timestamp,
	// duration, key): gives it a frame's visible rectangle [x, y, w, h].
	def("codecEncode", func(call *js.Call) js.Value {
		e, fr := encoderOf(call.Arg(0)), vfHost(call.Arg(1))
		cs, ok := asObj(call.Arg(3))
		if e == nil || fr == nil || !ok {
			return js.Undefined
		}
		v := ints(call.Arg(2))
		if len(v) != 4 {
			return js.Undefined
		}
		e.encode(fr, image.Rect(v[0], v[1], v[0]+v[2], v[1]+v[3]), cs, toInt(call.Arg(4)), call.Arg(5), call.Bool(6))
		return js.Undefined
	})
	// codecDrained(codec): only reconfigure once earlier output is out.
	def("codecDrained", func(call *js.Call) js.Value {
		if e := encoderOf(call.Arg(0)); e != nil {
			return js.Bool(e.drain(e.host.FlushEncoder))
		}
		d := decoderOf(call.Arg(0))
		return js.Bool(d == nil || d.drain(d.host.FlushDecoder))
	})
	// codecBusy(codec): saturated (it says "ready" when it no longer is).
	def("codecBusy", func(call *js.Call) js.Value {
		if e := encoderOf(call.Arg(0)); e != nil {
			return js.Bool(e.busy)
		}
		d := decoderOf(call.Arg(0))
		return js.Bool(d != nil && d.busy)
	})
	// codecFlush(codec, token): it says "flushed" with token once what
	// it was given is out.
	def("codecFlush", func(call *js.Call) js.Value {
		if e := encoderOf(call.Arg(0)); e != nil {
			e.queueFlush(call.Arg(1))
			e.host.FlushEncoder(e.id)
			return js.Undefined
		}
		d := decoderOf(call.Arg(0))
		if d == nil {
			return js.Undefined
		}
		d.queueFlush(call.Arg(1))
		if d.open {
			d.host.FlushDecoder(d.id)
		} else {
			d.post(d.flushed)
		}
		return js.Undefined
	})
	// codecClose(codec): closes it; it says nothing more.
	def("codecClose", func(call *js.Call) js.Value {
		v, _ := cvHost(call.Arg(0)).(closer)
		if _, ok := live[v]; ok {
			delete(live, v)
			v.close()
		}
		return js.Undefined
	})
}

// prepare converts a sample for the host, opening the decoder or
// changing its format when its parameter sets come.
func (d *wcDecoder) prepare(s *MediaSample) string {
	t, reorder := d.track, d.reorder
	change := !d.open || d.stale
	switch d.conv {
	case convAnnexB:
		if !codec.IsAnnexB(s.Data) {
			if change {
				return d.needsSets()
			}
			return ""
		}
		var vps, sps, pps, rest [][]byte
		hevc := t.Format == "hvc1"
		for _, u := range codec.SplitAnnexB(s.Data) {
			typ := int(u[0] & 0x1F)
			if hevc {
				typ = int(u[0] >> 1 & 0x3F)
			}
			switch {
			case hevc && typ == 32:
				vps = append(vps, u)
			case hevc && typ == 33 || !hevc && typ == 7:
				sps = append(sps, u)
			case hevc && typ == 34 || !hevc && typ == 8:
				pps = append(pps, u)
			case hevc && typ == 35 || !hevc && typ == 9: // access unit delimiter
			default:
				rest = append(rest, u)
			}
		}
		var cfg []byte
		if hevc {
			cfg = codec.HEVCConfig(vps, sps, pps)
		} else {
			cfg = codec.AVCConfig(sps, pps)
		}
		if cfg != nil && !bytes.Equal(cfg, t.Config) {
			t.Config = cfg
			reorder, change = t.parameters(true), true
		}
		if len(t.Config) == 0 {
			return d.needsSets()
		}
		s.Data = codec.LengthPrefixed(rest)
	case convAV1:
		cfg, data, stream := codec.AV1Sample(s.Data)
		if s.Sync && cfg != nil && (change || !bytes.Equal(cfg, t.Config)) {
			t.Config = cfg
			reorder, change = t.stream(stream, true), true
		}
		s.Data = data
	case convVP9:
		if !s.Sync {
			break
		}
		// Apple's decoders take no frames smaller than they were opened
		// for either. (The first frame of a chunk in spatial layers is
		// smaller than what the page configured.)
		if w, h := codec.VP9Size(s.Data); w > 0 && (w > t.CodedWidth || h > t.CodedHeight ||
			(w != t.CodedWidth || h != t.CodedHeight) && !codec.VP9Superframe(s.Data)) {
			t.Width, t.Height, t.CodedWidth, t.CodedHeight = w, h, w, h
			change = true
		}
	case convADTS:
		asc, payload, ok := codec.ADTS(s.Data)
		if !ok {
			if change {
				return "AAC without a description must be in ADTS."
			}
			return ""
		}
		if cfg := codec.ESDescriptor(asc); !bytes.Equal(cfg, t.Config) {
			t.Config, change = cfg, true
		}
		s.Data = payload
	}
	if change && d.drain(d.host.FlushDecoder) {
		d.track = t
		d.reorders(reorder)
		d.reopen()
	}
	return ""
}

func (d *wcDecoder) needsSets() string {
	if d.track.Format == "hvc1" {
		return "A key frame is required to have VPS, SPS and PPS."
	}
	return "A key frame is required to have SPS and PPS."
}

// reopen has the host take the track's new configuration, opening the
// decoder with the first.
func (d *wcDecoder) reopen() {
	d.stale = false
	if d.open {
		d.host.ReformatDecoder(d.id, d.track)
		return
	}
	d.open = true
	d.host.OpenDecoder(d.id, d.track, wcOutput{d})
}

func (d *wcDecoder) close() {
	d.end()
	if d.open {
		d.open = false
		d.host.CloseDecoder(d.id)
	}
	d.held = nil
}

// end stops a codec from saying anything more.
func (d *wcCodec) end() {
	d.closed, d.flushes, d.inputs = true, nil, nil
	d.mu.Lock()
	d.gone, d.events = true, nil
	d.mu.Unlock()
}

// given counts an input given to the host.
func (d *wcCodec) given() {
	d.dirty = true
	d.inflight++
	if d.inflight >= d.limit {
		d.busy = true
	}
}

// post runs fn on the event loop, after what was posted before.
func (d *wcCodec) post(fn func()) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.gone {
		return
	}
	d.events = append(d.events, fn)
	if !d.posted {
		d.posted = true
		d.c.post(d.deliver)
	}
}

func (d *wcCodec) deliver() {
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

func (d *wcCodec) say(typ string, args ...js.Value) {
	if d.closed || d.c.disposed {
		return
	}
	if _, err := d.sink.Call(js.Undefined, append([]js.Value{js.Str(typ)}, args...)...); err != nil {
		d.c.reportException(err)
	}
}

// reported counts an input reported, and says when the codec is no longer
// saturated.
func (d *wcCodec) reported() {
	if d.inflight > 0 {
		d.inflight--
	}
	if d.busy && d.inflight < d.limit {
		d.busy = false
		d.say("ready")
	}
}

// colors completes a picture's color space: what the page configured goes
// before what the host says, and that before the stream's headers.
func (d *wcDecoder) colors(p *DecodedPicture) {
	if f := vfFormats[p.Format]; f != nil && f.rgb {
		p.FullRange = true
		return
	}
	first := func(names ...string) string {
		for _, n := range names {
			if n != "" {
				return n
			}
		}
		return ""
	}
	if p.Matrix == "" {
		p.FullRange = d.track.FullRange
	}
	if d.cfg.fullRange != nil {
		p.FullRange = *d.cfg.fullRange
	}
	p.Matrix = first(d.cfg.matrix, p.Matrix, d.track.color.matrix)
	p.Primaries = first(d.cfg.primaries, p.Primaries, d.track.color.primaries)
	p.Transfer = first(d.cfg.transfer, p.Transfer, d.track.color.transfer)
}

// arrived counts a picture or audio that came: a held sample's, or that of
// the sample given last.
func (d *wcDecoder) arrived() {
	if d.late > 0 {
		d.late--
		return
	}
	d.reported()
}

func (d *wcDecoder) picture(p DecodedPicture) {
	dur := d.take(p.Timestamp).duration
	d.arrived()
	d.colors(&p)
	fr := pictureFrame(p)
	if fr == nil {
		return
	}
	h := heldPicture{fr, p, dur}
	if !p.Ordered && d.guessed && p.Timestamp < d.last && d.reorder < 16 {
		d.reorder++ // the stream does reorder its pictures
	}
	if p.Ordered || d.reorder == 0 {
		d.emit(h)
		return
	}
	i := sort.Search(len(d.held), func(i int) bool { return d.held[i].p.Timestamp > p.Timestamp })
	d.held = slices.Insert(d.held, i, h)
	for len(d.held) > d.reorder {
		h := d.held[0]
		d.held = slices.Delete(d.held, 0, 1)
		d.emit(h)
	}
}

func (d *wcDecoder) flushed() {
	for len(d.held) > 0 && !d.closed {
		h := d.held[0]
		d.held = slices.Delete(d.held, 0, 1)
		d.emit(h)
	}
	d.late, d.last = 0, math.MinInt64
	d.flushDone()
}

// pending is the batch currently coming out, up to the first flush.
func (d *wcCodec) pending() *[]wcInput {
	if len(d.flushes) > 0 {
		return &d.flushes[0].inputs
	}
	return &d.inputs
}

// take returns the metadata of the first matching picture.
func (d *wcCodec) take(timestamp int64) wcInput {
	inputs := d.pending()
	for i, in := range *inputs {
		if in.timestamp == timestamp {
			*inputs = slices.Delete(*inputs, i, i+1)
			return in
		}
	}
	return wcInput{duration: js.Null}
}

func (d *wcCodec) queueFlush(token js.Value) {
	d.flushes = append(d.flushes, wcFlush{token, d.inputs})
	d.inputs, d.dirty = nil, false
}

// drain waits for all earlier flushes, including an empty one, and asks
// for another only if more inputs followed them. While waiting, media.js
// leaves the configuration or chunk at the front of its queue.
func (d *wcCodec) drain(flush func(int)) bool {
	if d.dirty {
		d.queueFlush(js.Undefined)
		flush(d.id)
	}
	d.draining = len(d.flushes) != 0
	return !d.draining
}

func (d *wcCodec) flushDone() {
	if len(d.flushes) == 0 {
		return
	}
	tok := d.flushes[0].token
	d.flushes[0] = wcFlush{}
	d.flushes = d.flushes[1:]
	if !tok.IsUndefined() {
		d.say("flushed", tok)
	}
	if d.draining && len(d.flushes) == 0 {
		d.draining = false
		d.say("ready")
	}
}

// emit gives media.js a picture as a VideoFrame's arguments.
func (d *wcDecoder) emit(h heldPicture) {
	p, fr := h.p, h.fr
	d.last = max(d.last, p.Timestamp)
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
	def := wcColorSpace{matrix: "bt709", primaries: "bt709", transfer: "bt709"}
	if vfFormats[p.Format].rgb {
		def = wcColorSpace{matrix: "rgb", primaries: "bt709", transfer: "iec61966-2-1"}
	}
	_ = cs.Set("matrix", pick(p.Matrix, def.matrix, enumsMatrix))
	_ = cs.Set("primaries", pick(p.Primaries, def.primaries, enumsPrimaries))
	_ = cs.Set("transfer", pick(p.Transfer, def.transfer, enumsTransfer))
	_ = cs.Set("fullRange", js.Bool(p.FullRange))
	ints := func(v ...int) js.Value {
		vals := make([]js.Value, len(v))
		for i, x := range v {
			vals[i] = js.Int(int64(x))
		}
		return c.array(vals).Value()
	}
	d.say("frame", c.cvHandle(fr), js.Str(fr.f.name), js.Int(int64(fr.w)), js.Int(int64(fr.h)),
		ints(vis.Min.X, vis.Min.Y, vw, vh), ints(dw, dh), js.Int(int64(d.cfg.rotation)), js.Bool(d.cfg.flip),
		js.Int(p.Timestamp), h.duration, cs.Value())
}

var (
	enumsPrimaries = []string{"bt709", "bt470bg", "smpte170m", "bt2020", "smpte432"}
	enumsTransfer  = []string{"bt709", "smpte170m", "iec61966-2-1", "linear", "pq", "hlg"}
	enumsMatrix    = []string{"rgb", "bt709", "bt470bg", "smpte170m", "bt2020-ncl"}
)

// pictureFormat returns the format if the planes hold the whole picture.
func (p DecodedPicture) pictureFormat() *vfFormat {
	f := vfFormats[p.Format]
	if f == nil || p.Width <= 0 || p.Height <= 0 || p.Width > cvMaxPixels/p.Height || len(p.Planes) != len(f.planes) || len(p.Strides) != len(f.planes) {
		return nil
	}
	for i, plane := range f.planes {
		if !planeFits(len(p.Planes[i]), 0, p.Strides[i], f.stride(i, p.Width), plane.rows(p.Height)) {
			return nil
		}
	}
	return f
}

// pictureFrame makes a VideoFrame of a picture. Planes with no padding
// are already in the right layout.
func pictureFrame(p DecodedPicture) *vfFrame {
	f := p.pictureFormat()
	if f == nil {
		return nil
	}
	fr := &vfFrame{f: f, w: p.Width, h: p.Height, planes: make([][]byte, len(f.planes)), color: vfColor{matrix: p.Matrix, full: p.FullRange}}
	if fr.color.matrix == "" {
		fr.color.matrix = "bt709"
	}
	for i, plane := range f.planes {
		rb, rows := f.stride(i, p.Width), plane.rows(p.Height)
		if p.Strides[i] == rb {
			fr.planes[i] = p.Planes[i][:rb*rows]
		} else {
			fr.planes[i] = packPlane(p.Planes[i], p.Strides[i], rb, rows)
		}
	}
	return fr
}

func (d *wcDecoder) audio(a DecodedAudio) {
	d.arrived()
	if a.Channels <= 0 || len(a.Data) < a.Channels || a.SampleRate <= 0 {
		return
	}
	frames := len(a.Data) / a.Channels
	buf := make([]byte, frames*a.Channels*4)
	for i, v := range a.Data[:frames*a.Channels] {
		binary.LittleEndian.PutUint32(buf[i*4:], math.Float32bits(v))
	}
	d.say("audio", d.c.realm().NewArrayBuffer(buf).Value(), js.Number(a.SampleRate), js.Int(int64(frames)), js.Int(int64(a.Channels)), js.Int(a.Timestamp))
}

// wcOutput is a decoder's DecoderOutput.
type wcOutput struct{ d *wcDecoder }

func (o wcOutput) Picture(p DecodedPicture) { o.d.post(func() { o.d.picture(p) }) }
func (o wcOutput) Audio(a DecodedAudio)     { o.d.post(func() { o.d.audio(a) }) }
func (o wcOutput) Skipped() {
	d := o.d
	d.post(func() {
		// An earlier held sample can still produce a picture.
		if inputs := d.pending(); d.late < len(*inputs) {
			*inputs = slices.Delete(*inputs, d.late, d.late+1)
		}
		d.reported()
	})
}
func (o wcOutput) Held() {
	o.d.post(func() {
		o.d.late++
		o.d.reported()
	})
}
func (o wcOutput) Flushed() { o.d.post(o.d.flushed) }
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
