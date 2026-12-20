package mp4

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
)

// Fragmented MP4, as Media Source Extensions append it (the ISO BMFF byte
// stream format): initialization segments, a movie box whose tracks have
// no samples of their own, and media segments, movie fragments (moof) with
// the media data (mdat) of their samples.

// Init is an initialization segment.
type Init struct {
	// Duration in seconds (0: unknown, as in most live streams).
	Duration float64
	// Tracks are its audio and video tracks, without samples.
	Tracks []*Track
	trex   map[uint32]trackDefaults
}

// trackDefaults are a track's sample defaults (trex): its fragments'
// samples have them unless they say otherwise.
type trackDefaults struct {
	duration, size, flags uint32
}

// Frame is a coded frame of a media segment.
type Frame struct {
	// Track is the track of the initialization segment it belongs to.
	Track *Track
	// DTS, PTS and Duration are in the track's timescale, its edit list
	// applied.
	DTS, PTS int64
	Duration uint32
	Sync     bool
	Data     []byte
}

// ErrNoInit is returned for a media segment before an initialization
// segment.
var ErrNoInit = errors.New("mp4: media segment before an initialization segment")

// maxSegmentBox bounds the size of a top-level box of a byte stream.
const maxSegmentBox = 256 << 20

// SegmentParser reads a fragmented MP4 byte stream, appended in pieces of
// any size: it returns the segments as they complete.
type SegmentParser struct {
	buf  []byte
	off  int64 // the stream offset of buf[0]
	init *Init
	next map[uint32]int64 // a track's decode time after its last fragment
}

// Init returns the last initialization segment read (nil: none yet).
func (p *SegmentParser) Init() *Init { return p.init }

// Reset drops what is left of a segment not complete (an abort()): the
// next bytes start a segment. The initialization segment stays.
func (p *SegmentParser) Reset() {
	p.buf, p.off = nil, 0
	p.next = nil
}

// Append adds bytes of the stream, and returns the initialization
// segments and the frames of the media segments they complete.
func (p *SegmentParser) Append(data []byte) (inits []*Init, frames []Frame, err error) {
	p.buf = append(p.buf, data...)
	for {
		kind, size, head, ok, err := p.boxAt(0)
		if err != nil {
			return inits, frames, err
		}
		if !ok {
			return inits, frames, nil
		}
		switch kind {
		case "moov":
			in, err := parseInit(p.buf[head:size])
			if err != nil {
				return inits, frames, err
			}
			p.init, p.next = in, nil
			inits = append(inits, in)
		case "moof":
			if p.init == nil {
				return inits, frames, ErrNoInit
			}
			// its media data comes next: wait for it
			mkind, msize, mhead, ok, err := p.boxAt(size)
			if err != nil {
				return inits, frames, err
			}
			if !ok {
				return inits, frames, nil
			}
			if mkind != "mdat" {
				return inits, frames, errors.New("mp4: a movie fragment without media data")
			}
			fs, err := p.fragment(p.buf[head:size], size+mhead, msize)
			if err != nil {
				return inits, frames, err
			}
			frames = append(frames, fs...)
			size = msize
		case "mdat":
			// media data no fragment refers to: skipped
		case "ftyp", "styp", "sidx", "ssix", "prft", "emsg", "free", "skip", "uuid", "mfra", "meta":
		default:
			// (other boxes are skipped as well)
		}
		p.buf = p.buf[size:]
		p.off += size
		if len(p.buf) == 0 {
			p.buf = nil
		}
	}
}

// boxAt reads the header of the box at offset at of the buffer: its type,
// where it ends (an offset of the buffer), its header's size, and whether
// the buffer has all of it.
func (p *SegmentParser) boxAt(at int64) (kind string, end, head int64, ok bool, err error) {
	b := p.buf[at:]
	if len(b) < 8 {
		return "", 0, 0, false, nil
	}
	size := int64(binary.BigEndian.Uint32(b))
	head = 8
	kind = string(b[4:8])
	switch size {
	case 1:
		if len(b) < 16 {
			return "", 0, 0, false, nil
		}
		size, head = int64(binary.BigEndian.Uint64(b[8:16])), 16
	case 0:
		return "", 0, 0, false, errors.New("mp4: a box to the end of the stream")
	}
	if size < head || size > maxSegmentBox {
		return "", 0, 0, false, fmt.Errorf("mp4: a %q box of %d bytes", kind, size)
	}
	return kind, at + size, head, int64(len(b)) >= size, nil
}

// parseInit reads an initialization segment's movie box.
func parseInit(body []byte) (in *Init, err error) {
	defer func() {
		if r := recover(); r != nil {
			if e, ok := r.(error); ok && e == errInvalid {
				in, err = nil, e
				return
			}
			panic(r)
		}
	}()
	c := cursor(body)
	in = &Init{trex: map[uint32]trackDefaults{}}
	var timescale uint32
	var duration uint64
	var traks []cursor
	for len(c) > 0 {
		b := c.box()
		switch b.kind {
		case "mvhd":
			v, _ := b.body.fullBox()
			if v == 1 {
				b.body.skip(16)
				timescale = uint32(b.body.uint(4))
				duration = b.body.uint(8)
			} else {
				b.body.skip(8)
				timescale = uint32(b.body.uint(4))
				duration = b.body.uint(4)
			}
		case "trak":
			traks = append(traks, b.body)
		case "mvex":
			for len(b.body) > 0 {
				e := b.body.box()
				switch e.kind {
				case "mehd":
					v, _ := e.body.fullBox()
					if v == 1 {
						duration = e.body.uint(8)
					} else {
						duration = e.body.uint(4)
					}
				case "trex":
					e.body.fullBox()
					id := uint32(e.body.uint(4))
					e.body.skip(4) // sample description index
					in.trex[id] = trackDefaults{uint32(e.body.uint(4)), uint32(e.body.uint(4)), uint32(e.body.uint(4))}
				}
			}
		}
	}
	if timescale == 0 {
		timescale = 1000
	}
	if duration > 0 && duration != 0xffffffff && duration != 1<<64-1 {
		in.Duration = float64(duration) / float64(timescale)
	}
	for _, tc := range traks {
		if t := parseTrack(tc, timescale, maxSegmentBox, true); t != nil {
			t.Samples = nil
			in.Tracks = append(in.Tracks, t)
		}
	}
	if len(in.Tracks) == 0 {
		return nil, ErrNoTracks
	}
	return in, nil
}

// fragment reads a movie fragment whose media data is the buffer's
// [data, end): the frames of its tracks.
func (p *SegmentParser) fragment(moof []byte, data, end int64) (frames []Frame, err error) {
	defer func() {
		if r := recover(); r != nil {
			if e, ok := r.(error); ok && e == errInvalid {
				frames, err = nil, e
				return
			}
			panic(r)
		}
	}()
	if p.next == nil {
		p.next = map[uint32]int64{}
	}
	moofStart := p.off // (the moof is at the start of the buffer)
	c := cursor(moof)
	prevEnd := int64(-1) // the end of the previous track fragment's data
	for len(c) > 0 {
		b := c.box()
		if b.kind != "traf" {
			continue
		}
		var t *Track
		var def trackDefaults
		var base int64
		var dts int64
		hasDTS := false
		tc := b.body
		for len(tc) > 0 {
			x := tc.box()
			switch x.kind {
			case "tfhd":
				_, flags := x.body.fullBox()
				id := uint32(x.body.uint(4))
				for _, tr := range p.init.Tracks {
					if tr.ID == id {
						t = tr
					}
				}
				def = p.init.trex[id]
				switch {
				case flags&0x1 != 0:
					base = int64(x.body.uint(8)) // (the stream's offset)
				case flags&0x20000 != 0 || prevEnd < 0:
					base = moofStart
				default:
					base = prevEnd
				}
				if flags&0x2 != 0 {
					x.body.skip(4)
				}
				if flags&0x8 != 0 {
					def.duration = uint32(x.body.uint(4))
				}
				if flags&0x10 != 0 {
					def.size = uint32(x.body.uint(4))
				}
				if flags&0x20 != 0 {
					def.flags = uint32(x.body.uint(4))
				}
			case "tfdt":
				v, _ := x.body.fullBox()
				if v == 1 {
					dts = int64(x.body.uint(8))
				} else {
					dts = int64(x.body.uint(4))
				}
				hasDTS = true
			}
		}
		if t == nil {
			continue // a track the initialization segment doesn't have
		}
		if !hasDTS {
			dts = p.next[t.ID]
		}
		pos := base
		tc = b.body
		for len(tc) > 0 {
			x := tc.box()
			if x.kind != "trun" {
				continue
			}
			_, flags := x.body.fullBox()
			n := int(x.body.uint(4))
			if n > maxSamples {
				return nil, errInvalid
			}
			if flags&0x1 != 0 {
				pos = base + int64(int32(x.body.uint(4)))
			}
			first, hasFirst := uint32(0), flags&0x4 != 0
			if hasFirst {
				first = uint32(x.body.uint(4))
			}
			for i := range n {
				dur, size, sflags, cto := def.duration, def.size, def.flags, int64(0)
				if flags&0x100 != 0 {
					dur = uint32(x.body.uint(4))
				}
				if flags&0x200 != 0 {
					size = uint32(x.body.uint(4))
				}
				if flags&0x400 != 0 {
					sflags = uint32(x.body.uint(4))
				} else if i == 0 && hasFirst {
					sflags = first
				}
				if flags&0x800 != 0 {
					cto = int64(int32(x.body.uint(4))) // (version 0's are signed in practice)
				}
				at, stop := pos-p.off, pos-p.off+int64(size)
				if at < data || stop > end {
					return nil, errInvalid
				}
				frames = append(frames, Frame{Track: t, DTS: dts + t.shift, PTS: dts + cto + t.shift, Duration: dur,
					Sync: t.Kind == Audio || sflags&0x10000 == 0, Data: bytes.Clone(p.buf[at:stop])})
				pos += int64(size)
				dts += int64(dur)
			}
		}
		p.next[t.ID] = dts
		prevEnd = pos
	}
	return frames, nil
}
