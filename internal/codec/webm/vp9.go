package webm

import (
	"bytes"
	"fmt"

	"github.com/adrianliechti/scout/internal/codec/mp4"
)

// vp9Header is what a VP9 key frame's uncompressed header says of the
// stream (VP9 bitstream specification, 6.2).
type vp9Header struct {
	profile, depth int
	subsampling    int // vpcC's chroma subsampling: 1 4:2:0, 2 4:2:2, 3 4:4:4
	colorSpace     int
	fullRange      bool
	width, height  int
}

type bits struct {
	b   []byte
	pos int
}

func (r *bits) read(n int) int {
	v := 0
	for range n {
		bit := 0
		if i := r.pos >> 3; i < len(r.b) {
			bit = int(r.b[i]>>(7-r.pos&7)) & 1
		}
		v = v<<1 | bit
		r.pos++
	}
	return v
}

// parseVP9 reads the header of a VP9 key frame.
func parseVP9(frame []byte) (h vp9Header, ok bool) {
	if len(frame) < 10 {
		return h, false
	}
	r := &bits{b: frame}
	if r.read(2) != 2 {
		return h, false
	}
	low, high := r.read(1), r.read(1)
	h.profile = high<<1 | low
	if h.profile == 3 {
		r.read(1)
	}
	if r.read(1) == 1 || r.read(1) != 0 { // show_existing_frame, frame_type
		return h, false
	}
	r.read(2) // show_frame, error_resilient_mode
	if r.read(24) != 0x498342 {
		return h, false
	}
	h.depth = 8
	if h.profile >= 2 {
		h.depth = 10
		if r.read(1) == 1 {
			h.depth = 12
		}
	}
	h.colorSpace = r.read(3)
	h.subsampling = 1
	if h.colorSpace != 7 { // (not sRGB)
		h.fullRange = r.read(1) == 1
		if h.profile == 1 || h.profile == 3 {
			sx, sy := r.read(1), r.read(1)
			r.read(1)
			switch {
			case sx == 1 && sy == 0:
				h.subsampling = 2
			case sx == 0 && sy == 0:
				h.subsampling = 3
			}
		}
	} else {
		h.fullRange = true
		if h.profile == 1 || h.profile == 3 {
			h.subsampling = 3
			r.read(1)
		}
	}
	h.width, h.height = r.read(16)+1, r.read(16)+1
	return h, true
}

// setVP9 sets a VP9 track's configuration (vpcC) and codecs parameter
// from a key frame's header, and reports whether they changed.
func setVP9(t *mp4.Track, h vp9Header) bool {
	primaries, transfer, matrix := 2, 2, 2 // unspecified
	switch h.colorSpace {
	case 1, 3: // BT.601, SMPTE 170M
		primaries, transfer, matrix = 6, 6, 6
	case 2: // BT.709
		primaries, transfer, matrix = 1, 1, 1
	case 4: // SMPTE 240M
		primaries, transfer, matrix = 7, 7, 7
	case 5: // BT.2020
		primaries, transfer, matrix = 9, 14, 9
		if h.depth == 12 {
			transfer = 15
		}
	case 7: // sRGB
		primaries, transfer, matrix = 1, 13, 0
	}
	const level = 31
	full := 0
	if h.fullRange {
		full = 1
	}
	cfg := []byte{1, 0, 0, 0, byte(h.profile), level, byte(h.depth<<4 | h.subsampling<<1 | full),
		byte(primaries), byte(transfer), byte(matrix), 0, 0}
	codec := fmt.Sprintf("vp09.%02d.%02d.%02d", h.profile, level, h.depth)
	changed := !bytes.Equal(cfg, t.Config) || codec != t.Codec ||
		h.width > 0 && (h.width != t.CodedWidth || h.height != t.CodedHeight)
	t.Codec, t.ConfigBox, t.Config = codec, "vpcC", cfg
	if h.width > 0 {
		t.CodedWidth, t.CodedHeight = h.width, h.height
	}
	return changed
}
