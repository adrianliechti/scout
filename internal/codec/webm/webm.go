// Package webm reads WebM (Matroska) for playback: a byte stream appended
// in pieces of any size, as Media Source Extensions append it and as a
// file is read from its start. Parser returns the initialization segment
// (the tracks) and the coded frames of the clusters as they complete, in
// the types of internal/codec/mp4, so that both formats feed the same track
// buffers. Index reads a file's cues, where to seek to.
//
// It reads VP8, VP9, AV1, Opus and Vorbis tracks. Encrypted or compressed
// tracks are left out.
package webm

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"

	"github.com/adrianliechti/scout/internal/codec/mp4"
)

// Element IDs.
const (
	idEBML        = 0x1A45DFA3
	idDocType     = 0x4282
	idSegment     = 0x18538067
	idSeekHead    = 0x114D9B74
	idSeek        = 0x4DBB
	idSeekID      = 0x53AB
	idSeekPos     = 0x53AC
	idInfo        = 0x1549A966
	idTimecodeSc  = 0x2AD7B1
	idDuration    = 0x4489
	idTracks      = 0x1654AE6B
	idTrackEntry  = 0xAE
	idTrackNumber = 0xD7
	idTrackType   = 0x83
	idCodecID     = 0x86
	idCodecPriv   = 0x63A2
	idDefaultDur  = 0x23E383
	idVideo       = 0xE0
	idPixelWidth  = 0xB0
	idPixelHeight = 0xBA
	idDispWidth   = 0x54B0
	idDispHeight  = 0x54BA
	idAudio       = 0xE1
	idSampleFreq  = 0xB5
	idChannels    = 0x9F
	idEncodings   = 0x6D80
	idCues        = 0x1C53BB6B
	idCuePoint    = 0xBB
	idCueTime     = 0xB3
	idCuePos      = 0xB7
	idCueCluster  = 0xF1
	idCluster     = 0x1F43B675
	idTimecode    = 0xE7
	idSimpleBlock = 0xA3
	idBlockGroup  = 0xA0
	idBlock       = 0xA1
	idBlockDur    = 0x9B
	idRefBlock    = 0xFB
)

// segmentChildren are the elements of a segment: one starts after a
// cluster of unknown size ends.
var segmentChildren = map[uint64]bool{idSeekHead: true, idInfo: true, idTracks: true, idCues: true, idCluster: true,
	0x1254C367 /* Tags */ : true, 0x1043A770 /* Chapters */ : true, 0x1941A469 /* Attachments */ : true}

var (
	errInvalid = errors.New("webm: invalid stream")
	// ErrNoInit is returned for a cluster before the segment's tracks.
	ErrNoInit = errors.New("webm: cluster before the tracks")
)

// maxElement bounds the size of an element read whole.
const maxElement = 256 << 20

// unknown is the size of an element of unknown size.
const unknown = -1

// vint reads an EBML variable-length integer at b: its value (without the
// length marker unless id), its length, and whether b has it all. A size
// of all ones is unknown.
func vint(b []byte, id bool) (v uint64, n int, ok bool, err error) {
	if len(b) == 0 {
		return 0, 0, false, nil
	}
	first := b[0]
	n = 1
	for mask := byte(0x80); n <= 8 && first&mask == 0; mask >>= 1 {
		n++
	}
	if n > 8 || id && n > 4 {
		return 0, 0, false, errInvalid
	}
	if len(b) < n {
		return 0, 0, false, nil
	}
	v = uint64(first)
	if !id {
		v &= 0xff >> n
	}
	allOnes := v == 0xff>>n
	for _, x := range b[1:n] {
		v = v<<8 | uint64(x)
		allOnes = allOnes && x == 0xff
	}
	if !id && allOnes {
		return math.MaxUint64, n, true, nil
	}
	return v, n, true, nil
}

// header reads an element's header at b: its ID, its size (unknown: -1),
// the header's length, and whether b has it.
func header(b []byte) (id uint64, size int64, n int, ok bool, err error) {
	id, a, ok, err := vint(b, true)
	if !ok || err != nil {
		return 0, 0, 0, ok, err
	}
	sz, c, ok, err := vint(b[a:], false)
	if !ok || err != nil {
		return 0, 0, 0, ok, err
	}
	size = int64(sz)
	if sz == math.MaxUint64 {
		size = unknown
	} else if sz > maxElement*16 {
		return 0, 0, 0, false, errInvalid
	}
	return id, size, a + c, true, nil
}

// children iterates the child elements of a master element's body.
func children(body []byte, fn func(id uint64, data []byte) error) error {
	for len(body) > 0 {
		id, size, n, ok, err := header(body)
		if err != nil {
			return err
		}
		if !ok || size < 0 || int64(len(body)-n) < size {
			return errInvalid
		}
		if err := fn(id, body[n:n+int(size)]); err != nil {
			return err
		}
		body = body[n+int(size):]
	}
	return nil
}

func uintOf(b []byte) uint64 {
	var v uint64
	for _, x := range b {
		v = v<<8 | uint64(x)
	}
	return v
}

func floatOf(b []byte) float64 {
	switch len(b) {
	case 4:
		return float64(math.Float32frombits(binary.BigEndian.Uint32(b)))
	case 8:
		return math.Float64frombits(binary.BigEndian.Uint64(b))
	}
	return 0
}

// track is a track's state in the parser.
type track struct {
	t       *mp4.Track
	defDur  int64 // the default duration of its frames, in its timescale (0: none)
	lastDur int64
	pending *mp4.Frame // its last frame, whose duration the next one gives
	vp9     bool
}

// Parser reads a WebM byte stream.
type Parser struct {
	buf       []byte
	off       int64 // the stream offset of buf[0]
	skip      int64 // bytes of an element to skip still
	scale     uint64
	duration  float64
	init      *mp4.Init
	tracks    map[uint64]*track
	inCluster bool
	clusterAt int64 // the stream offset where the cluster ends (-1: unknown)
	cluster   int64 // the cluster's timecode
}

// Init returns the last initialization segment read (nil: none yet).
func (p *Parser) Init() *mp4.Init { return p.init }

// Reset drops what is left of an element not complete (an abort(), or a
// seek to a cluster): the next bytes start an element of the segment.
// The tracks stay.
func (p *Parser) Reset() {
	p.buf, p.off, p.skip = nil, 0, 0
	p.inCluster, p.clusterAt = false, -1
	for _, t := range p.tracks {
		t.pending = nil
	}
}

// Append adds bytes of the stream, and returns the initialization
// segments and the coded frames they complete.
func (p *Parser) Append(data []byte) (inits []*mp4.Init, frames []mp4.Frame, err error) {
	p.buf = append(p.buf, data...)
	for {
		if p.skip > 0 {
			n := min(p.skip, int64(len(p.buf)))
			p.consume(n)
			p.skip -= n
			if p.skip > 0 {
				return inits, frames, nil
			}
			frames = p.endCluster(frames)
			continue
		}
		id, size, n, ok, err := header(p.buf)
		if err != nil {
			return inits, frames, err
		}
		if !ok {
			return inits, frames, nil
		}
		if p.inCluster && segmentChildren[id] {
			frames = p.flush(frames)
			p.inCluster = false
		}
		switch {
		case id == idSegment:
			p.consume(int64(n)) // (enter it)
			continue
		case id == idCluster:
			if p.init == nil {
				return inits, frames, ErrNoInit
			}
			frames = p.flush(frames)
			p.inCluster, p.clusterAt = true, -1
			if size >= 0 {
				p.clusterAt = p.off + int64(n) + size
			}
			p.consume(int64(n))
			continue
		case size == unknown:
			return inits, frames, fmt.Errorf("webm: element %x of unknown size", id)
		}
		want := id == idEBML || id == idInfo || id == idTracks ||
			p.inCluster && (id == idTimecode || id == idSimpleBlock || id == idBlockGroup)
		if !want {
			p.consume(min(int64(n), int64(len(p.buf))))
			p.skip = size
			continue
		}
		if size > maxElement {
			return inits, frames, errInvalid
		}
		if int64(len(p.buf)) < int64(n)+size {
			return inits, frames, nil
		}
		body := p.buf[n : int64(n)+size]
		switch id {
		case idEBML:
			if err := p.ebml(body); err != nil {
				return inits, frames, err
			}
		case idInfo:
			if err := p.info(body); err != nil {
				return inits, frames, err
			}
		case idTracks:
			in, err := p.parseTracks(body)
			if err != nil {
				return inits, frames, err
			}
			inits = append(inits, in)
		case idTimecode:
			p.cluster = int64(uintOf(body))
		case idSimpleBlock:
			fs, err := p.block(body, true, -1, false)
			if err != nil {
				return inits, frames, err
			}
			frames = append(frames, fs...)
		case idBlockGroup:
			fs, err := p.blockGroup(body)
			if err != nil {
				return inits, frames, err
			}
			frames = append(frames, fs...)
		}
		p.consume(int64(n) + size)
		frames = p.endCluster(frames)
	}
}

func (p *Parser) consume(n int64) {
	p.buf = p.buf[n:]
	p.off += n
	if len(p.buf) == 0 {
		p.buf = nil
	}
}

// endCluster ends a cluster of known size whose end the stream reached.
func (p *Parser) endCluster(frames []mp4.Frame) []mp4.Frame {
	if p.inCluster && p.clusterAt >= 0 && p.off >= p.clusterAt {
		p.inCluster = false
		return p.flush(frames)
	}
	return frames
}

// Flush returns the frames the parser holds for their durations (the
// next ones give them), with estimated ones: at the end of the stream.
func (p *Parser) Flush() []mp4.Frame { return p.flush(nil) }

// flush gives the frames held for their durations, with estimated ones.
func (p *Parser) flush(frames []mp4.Frame) []mp4.Frame {
	for _, t := range p.tracks {
		if f := t.pending; f != nil {
			if f.Duration == 0 {
				f.Duration = uint32(max(t.defDur, t.lastDur, 1))
			}
			frames = append(frames, *f)
			t.pending = nil
		}
	}
	return frames
}

func (p *Parser) ebml(body []byte) error {
	return children(body, func(id uint64, data []byte) error {
		if id == idDocType && string(data) != "webm" && string(data) != "matroska" {
			return fmt.Errorf("webm: document type %q", data)
		}
		return nil
	})
}

func (p *Parser) info(body []byte) error {
	p.scale = 1000000
	return children(body, func(id uint64, data []byte) error {
		switch id {
		case idTimecodeSc:
			if v := uintOf(data); v > 0 {
				p.scale = v
			}
		case idDuration:
			p.duration = floatOf(data)
		}
		return nil
	})
}

// timescale is the tracks' timescale: units of the timecode scale, or
// microseconds when it doesn't divide a second.
func (p *Parser) timescale() (uint32, int64) {
	if p.scale == 0 {
		p.scale = 1000000
	}
	if 1000000000%p.scale == 0 {
		return uint32(1000000000 / p.scale), 1
	}
	return 1000000, 0
}

// units converts a timecode to the tracks' timescale.
func (p *Parser) units(tc int64) int64 {
	if _, exact := p.timescale(); exact == 1 {
		return tc
	}
	return tc * int64(p.scale) / 1000
}

func (p *Parser) parseTracks(body []byte) (*mp4.Init, error) {
	ts, _ := p.timescale()
	in := &mp4.Init{}
	if p.duration > 0 {
		in.Duration = p.duration * float64(p.scale) / 1e9
	}
	old := p.tracks
	p.tracks = map[uint64]*track{}
	err := children(body, func(id uint64, data []byte) error {
		if id != idTrackEntry {
			return nil
		}
		t := &mp4.Track{Timescale: ts}
		var number uint64
		var codecID string
		var priv []byte
		var defDur uint64
		var encrypted bool
		err := children(data, func(id uint64, d []byte) error {
			switch id {
			case idTrackNumber:
				number = uintOf(d)
			case idTrackType:
				switch uintOf(d) {
				case 1:
					t.Kind = mp4.Video
				case 2:
					t.Kind = mp4.Audio
				}
			case idCodecID:
				codecID = string(d)
			case idCodecPriv:
				priv = append([]byte(nil), d...)
			case idDefaultDur:
				defDur = uintOf(d)
			case idEncodings:
				encrypted = true
			case idVideo:
				return children(d, func(id uint64, v []byte) error {
					switch id {
					case idPixelWidth:
						t.CodedWidth = int(uintOf(v))
					case idPixelHeight:
						t.CodedHeight = int(uintOf(v))
					case idDispWidth:
						t.Width = int(uintOf(v))
					case idDispHeight:
						t.Height = int(uintOf(v))
					}
					return nil
				})
			case idAudio:
				return children(d, func(id uint64, a []byte) error {
					switch id {
					case idSampleFreq:
						t.SampleRate = floatOf(a)
					case idChannels:
						t.Channels = int(uintOf(a))
					}
					return nil
				})
			}
			return nil
		})
		if err != nil {
			return err
		}
		if number == 0 || encrypted || t.Kind == mp4.Other {
			return nil
		}
		t.ID = uint32(number)
		if t.Width == 0 || t.Height == 0 {
			t.Width, t.Height = t.CodedWidth, t.CodedHeight
		}
		if t.Channels == 0 {
			t.Channels = 1
		}
		st := &track{t: t}
		switch codecID {
		case "V_VP8":
			t.Format, t.Codec = "vp08", "vp8"
		case "V_VP9":
			t.Format, st.vp9 = "vp09", true
			setVP9(t, vp9Header{depth: 8, subsampling: 1})
		case "V_AV1":
			t.Format, t.Codec, t.ConfigBox, t.Config = "av01", mp4.AV1Codec(priv), "av1C", priv
		case "A_OPUS":
			t.Format, t.Codec, t.ConfigBox, t.Config, t.SampleRate = "Opus", "opus", "OpusHead", priv, 48000
			if len(priv) >= 10 {
				t.Channels = int(priv[9])
			}
		case "A_VORBIS":
			t.Format, t.Codec, t.ConfigBox, t.Config = "vorbis", "vorbis", "vorbis", priv
		default:
			return nil // (a codec scout doesn't play)
		}
		if defDur > 0 {
			st.defDur = int64(float64(defDur) * float64(ts) / 1e9)
		}
		if o := old[number]; o != nil && o.vp9 && st.vp9 && o.t.CodedWidth == t.CodedWidth {
			st.t.Config, st.t.Codec = o.t.Config, o.t.Codec // (what its frames told)
		}
		p.tracks[number] = st
		in.Tracks = append(in.Tracks, t)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(in.Tracks) == 0 {
		return nil, mp4.ErrNoTracks
	}
	p.init = in
	return in, nil
}

func (p *Parser) blockGroup(body []byte) ([]mp4.Frame, error) {
	var block []byte
	dur := int64(-1)
	ref := false
	err := children(body, func(id uint64, d []byte) error {
		switch id {
		case idBlock:
			block = d
		case idBlockDur:
			dur = int64(uintOf(d))
		case idRefBlock:
			ref = true
		}
		return nil
	})
	if err != nil || block == nil {
		return nil, err
	}
	return p.block(block, false, dur, !ref)
}

// block reads a (Simple)Block: its frames. A SimpleBlock says whether it
// is a key frame; a Block is one when it refers to no other (key).
func (p *Parser) block(b []byte, simple bool, dur int64, key bool) ([]mp4.Frame, error) {
	num, n, ok, err := vint(b, false)
	if err != nil || !ok || len(b) < n+3 {
		return nil, errInvalid
	}
	st := p.tracks[num]
	if st == nil {
		return nil, nil // (a track left out)
	}
	tc := p.cluster + int64(int16(binary.BigEndian.Uint16(b[n:])))
	flags := b[n+2]
	if simple {
		key = flags&0x80 != 0
	}
	data := b[n+3:]
	frames, err := unlace(data, flags>>1&3)
	if err != nil {
		return nil, err
	}
	pts := p.units(tc)
	fd := int64(-1)
	if dur >= 0 {
		fd = p.units(dur) / int64(len(frames))
	}
	var out []mp4.Frame
	for i, fr := range frames {
		f := mp4.Frame{Track: st.t, DTS: pts, PTS: pts, Sync: key || st.t.Kind == mp4.Audio, Data: append([]byte(nil), fr...)}
		if fd >= 0 {
			f.Duration = uint32(max(fd, 1))
		} else if i+1 < len(frames) {
			f.Duration = uint32(max(st.defDur, st.lastDur, 1))
		}
		if st.vp9 && key && i == 0 {
			if h, ok := parseVP9(fr); ok {
				t := *st.t
				if setVP9(&t, h) {
					st.t = &t // (frames from here have the format their key frame says)
					f.Track = st.t
				}
			}
		}
		pts += int64(f.Duration)
		if prev := st.pending; prev != nil {
			if prev.Duration == 0 {
				if d := f.PTS - prev.PTS; d > 0 {
					prev.Duration = uint32(d)
					st.lastDur = d
				} else {
					prev.Duration = uint32(max(st.defDur, st.lastDur, 1))
				}
			}
			out = append(out, *prev)
		}
		st.pending = &f
	}
	return out, nil
}

// unlace splits a block's data into its frames.
func unlace(b []byte, lacing byte) ([][]byte, error) {
	if lacing == 0 {
		return [][]byte{b}, nil
	}
	if len(b) < 1 {
		return nil, errInvalid
	}
	count := int(b[0]) + 1
	b = b[1:]
	sizes := make([]int, count)
	switch lacing {
	case 1: // Xiph
		for i := 0; i < count-1; i++ {
			for {
				if len(b) == 0 {
					return nil, errInvalid
				}
				x := b[0]
				b = b[1:]
				sizes[i] += int(x)
				if x != 255 {
					break
				}
			}
		}
	case 2: // fixed
		if len(b)%count != 0 {
			return nil, errInvalid
		}
		for i := range sizes {
			sizes[i] = len(b) / count
		}
		count = 0 // (sizes all known)
	case 3: // EBML
		v, n, ok, err := vint(b, false)
		if err != nil || !ok {
			return nil, errInvalid
		}
		sizes[0], b = int(v), b[n:]
		for i := 1; i < len(sizes)-1; i++ {
			v, n, ok, err := vint(b, false)
			if err != nil || !ok {
				return nil, errInvalid
			}
			diff := int64(v) - (1<<(7*n-1) - 1)
			sizes[i], b = sizes[i-1]+int(diff), b[n:]
		}
	}
	if count > 0 {
		used := 0
		for _, s := range sizes[:len(sizes)-1] {
			if s < 0 {
				return nil, errInvalid
			}
			used += s
		}
		if used > len(b) {
			return nil, errInvalid
		}
		sizes[len(sizes)-1] = len(b) - used
	}
	out := make([][]byte, 0, len(sizes))
	for _, s := range sizes {
		if s < 0 || s > len(b) {
			return nil, errInvalid
		}
		out, b = append(out, b[:s]), b[s:]
	}
	return out, nil
}
