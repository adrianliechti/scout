// Package mp3 reads MP3 (MPEG-1, MPEG-2 and MPEG-2.5 audio layer III) for
// playback: a byte stream appended in pieces of any size, as a file is read
// from its start. Parser returns the stream's track, once it finds its
// first frame, and its frames, in the types of internal/codec/mp4, so that MP3
// files feed the same track buffers as fragmented MP4 and WebM. Index
// reads where to seek: a VBR file's Xing table, or a CBR file's bitrate.
package mp3

import (
	"encoding/binary"
	"errors"
	"io"

	"github.com/adrianliechti/scout/internal/codec/mp4"
)

// header is an MPEG audio frame header.
type header struct {
	rate, bitrate, channels int
	size, samples           int
	mpeg1                   bool
}

var bitrates = [2][16]int{
	{0, 32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320, 0}, // MPEG-1 layer III
	{0, 8, 16, 24, 32, 40, 48, 56, 64, 80, 96, 112, 128, 144, 160, 0},     // MPEG-2, 2.5 layer III
}

var rates = [3][3]int{{44100, 48000, 32000}, {22050, 24000, 16000}, {11025, 12000, 8000}}

// parseHeader reads a layer III frame header.
func parseHeader(b []byte) (h header, ok bool) {
	if len(b) < 4 || b[0] != 0xff || b[1]&0xe0 != 0xe0 || b[1]>>1&3 != 1 {
		return h, false
	}
	var v int // 0 MPEG-1, 1 MPEG-2, 2 MPEG-2.5
	switch b[1] >> 3 & 3 {
	case 3:
		v = 0
	case 2:
		v = 1
	case 0:
		v = 2
	default:
		return h, false
	}
	bi, ri := b[2]>>4, b[2]>>2&3
	if bi == 0 || bi == 15 || ri == 3 {
		return h, false // (free format, bad bitrate, reserved rate)
	}
	h.mpeg1 = v == 0
	h.rate = rates[v][ri]
	h.bitrate = bitrates[min(v, 1)][bi] * 1000
	pad := int(b[2] >> 1 & 1)
	h.samples = 1152
	coef := 144
	if !h.mpeg1 {
		h.samples, coef = 576, 72
	}
	h.size = coef*h.bitrate/h.rate + pad
	h.channels = 2
	if b[3]>>6 == 3 {
		h.channels = 1
	}
	return h, h.size >= 4
}

// sideInfo is the size of a frame's side information, after its header:
// a Xing header follows it.
func (h header) sideInfo() int {
	switch {
	case h.mpeg1 && h.channels == 2:
		return 32
	case h.mpeg1, h.channels == 2:
		return 17
	}
	return 9
}

// xing reads a Xing or Info header in a frame: its frame count and its
// table of contents (offsets in 256ths of the bytes, at each percent).
func xing(frame []byte, h header) (frames uint32, bytes uint32, toc []byte, ok bool) {
	at := 4 + h.sideInfo()
	if len(frame) < at+8 {
		return 0, 0, nil, false
	}
	b := frame[at:]
	if tag := string(b[:4]); tag != "Xing" && tag != "Info" {
		return 0, 0, nil, false
	}
	flags := binary.BigEndian.Uint32(b[4:8])
	b = b[8:]
	if flags&1 != 0 && len(b) >= 4 {
		frames, b = binary.BigEndian.Uint32(b), b[4:]
	}
	if flags&2 != 0 && len(b) >= 4 {
		bytes, b = binary.BigEndian.Uint32(b), b[4:]
	}
	if flags&4 != 0 && len(b) >= 100 {
		toc = b[:100]
	}
	return frames, bytes, toc, true
}

// id3 returns the size of an ID3v2 tag at b (0: none), and whether b has
// enough of it to tell.
func id3(b []byte) (int, bool) {
	if len(b) < 10 {
		return 0, len(b) >= 3 && string(b[:3]) != "ID3"
	}
	if string(b[:3]) != "ID3" {
		return 0, true
	}
	n := int(b[6]&0x7f)<<21 | int(b[7]&0x7f)<<14 | int(b[8]&0x7f)<<7 | int(b[9]&0x7f)
	n += 10
	if b[5]&0x10 != 0 {
		n += 10 // (a footer)
	}
	return n, true
}

// Sniff reports whether data starts like an MP3 file: an ID3 tag, or a
// frame followed by another.
func Sniff(head []byte) bool {
	if len(head) >= 3 && string(head[:3]) == "ID3" {
		return true
	}
	h, ok := parseHeader(head)
	if !ok {
		return false
	}
	_, next := parseHeader(head[min(h.size, len(head)):])
	return next || len(head) < h.size+4
}

var errSync = errors.New("mp3: no frames")

// maxScan bounds the bytes scanned for a frame before the stream is no MP3.
const maxScan = 1 << 20

// Parser reads an MP3 byte stream.
type Parser struct {
	buf      []byte
	off      int64 // the stream offset of buf[0]
	skip     int   // bytes of an ID3 tag to skip
	size     int64 // the file's size, for a CBR duration (0: unknown)
	track    *mp4.Track
	init     *mp4.Init
	next     int64 // the time of the next frame, in samples
	synced   bool
	scanned  int
	held     *mp4.Frame // the last frame, until the next confirms it
	sawFirst bool
}

// SetSize gives the parser the file's size: a CBR file's duration follows.
func (p *Parser) SetSize(n int64) { p.size = n }

// Init returns the stream's initialization segment (nil: none yet).
func (p *Parser) Init() *mp4.Init { return p.init }

// Reset drops what is left of a frame (a seek): the parser finds the next
// frame. SeekTime says when that one starts.
func (p *Parser) Reset() {
	p.buf, p.synced, p.held, p.scanned = nil, false, nil, 0
}

// SeekTime sets the time of the next frame found, in seconds.
func (p *Parser) SeekTime(t float64) {
	if p.track != nil {
		p.next = int64(t * float64(p.track.Timescale))
	}
}

// Flush returns the last frame read, at the end of the stream.
func (p *Parser) Flush() []mp4.Frame {
	if f := p.held; f != nil {
		p.held = nil
		return []mp4.Frame{*f}
	}
	return nil
}

// Append adds bytes of the stream, and returns its initialization segment
// (once) and the frames they complete.
func (p *Parser) Append(data []byte) (inits []*mp4.Init, frames []mp4.Frame, err error) {
	p.buf = append(p.buf, data...)
	for {
		if p.skip > 0 {
			n := min(p.skip, len(p.buf))
			p.consume(n)
			p.skip -= n
			if p.skip > 0 {
				return inits, frames, nil
			}
		}
		if p.off == 0 && !p.sawFirst {
			n, known := id3(p.buf)
			if !known {
				return inits, frames, nil
			}
			if n > 0 {
				p.skip = n
				continue
			}
		}
		h, ok := parseHeader(p.buf)
		if ok && !p.synced {
			// a frame, if another follows it
			if len(p.buf) < h.size+4 {
				return inits, frames, nil
			}
			if _, next := parseHeader(p.buf[h.size:]); !next {
				ok = false
			}
		}
		if !ok {
			if len(p.buf) < 4 {
				return inits, frames, nil
			}
			p.synced = false
			p.consume(1)
			if p.scanned++; p.scanned > maxScan && p.track == nil {
				return inits, frames, errSync
			}
			continue
		}
		if len(p.buf) < h.size {
			return inits, frames, nil
		}
		p.synced, p.scanned = true, 0
		frame := p.buf[:h.size]
		if !p.sawFirst {
			p.sawFirst = true
			in := p.start(frame, h)
			inits = append(inits, in)
			if _, _, _, info := xing(frame, h); info {
				p.consume(h.size) // (the Xing frame tells, it plays nothing)
				continue
			}
		}
		if f := p.held; f != nil {
			frames = append(frames, *f)
		}
		p.held = &mp4.Frame{Track: p.track, DTS: p.next, PTS: p.next, Duration: uint32(h.samples), Sync: true,
			Data: append([]byte(nil), frame...)}
		p.next += int64(h.samples)
		p.consume(h.size)
	}
}

// start reads the track of the stream's first frame.
func (p *Parser) start(frame []byte, h header) *mp4.Init {
	t := &mp4.Track{ID: 1, Kind: mp4.Audio, Format: ".mp3", Codec: "mp3", ObjectType: 0x6B, Timescale: uint32(h.rate),
		SampleRate: float64(h.rate), Channels: h.channels}
	in := &mp4.Init{Tracks: []*mp4.Track{t}}
	if n, _, _, ok := xing(frame, h); ok && n > 0 {
		in.Duration = float64(n) * float64(h.samples) / float64(h.rate)
	} else if p.size > p.off && h.bitrate > 0 {
		in.Duration = float64(p.size-p.off) * 8 / float64(h.bitrate)
	}
	t.Duration = in.Duration
	p.track, p.init = t, in
	return in
}

func (p *Parser) consume(n int) {
	p.buf = p.buf[n:]
	p.off += int64(n)
	if len(p.buf) == 0 {
		p.buf = nil
	}
}

// Index returns where to seek in an MP3 file: its Xing table of contents
// at each percent, or for a file without one, every ten seconds of its
// bitrate. The offsets are estimates: the parser finds the frame after
// each.
func Index(r io.ReaderAt, size int64) []mp4.Cue {
	first := int64(0)
	var tag [10]byte
	if n, _ := r.ReadAt(tag[:], 0); n == len(tag) {
		if k, _ := id3(tag[:]); k > 0 {
			first = int64(k)
		}
	}
	if first >= size {
		return nil
	}
	b := make([]byte, min(size-first, 4096)) // (the first frame, its Xing header)
	n, _ := r.ReadAt(b, first)
	return index(b[:n], first, size)
}

func index(b []byte, first, size int64) []mp4.Cue {
	h, ok := parseHeader(b)
	if !ok {
		return nil
	}
	if frames, bytes, toc, ok := xing(b, h); ok && frames > 0 && toc != nil {
		dur := float64(frames) * float64(h.samples) / float64(h.rate)
		total := int64(bytes)
		if total == 0 {
			total = size - first
		}
		cues := make([]mp4.Cue, 0, 100)
		for i, v := range toc {
			cues = append(cues, mp4.Cue{Time: dur * float64(i) / 100, Offset: first + total*int64(v)/256})
		}
		return cues
	}
	if h.bitrate <= 0 {
		return nil
	}
	var cues []mp4.Cue
	for t := 0.0; ; t += 10 {
		off := first + int64(t*float64(h.bitrate)/8)
		if off >= size {
			break
		}
		cues = append(cues, mp4.Cue{Time: t, Offset: off})
	}
	return cues
}
