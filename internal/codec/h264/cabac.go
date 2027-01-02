package h264

import (
	"encoding/binary"
	"math/bits"
)

// contexts are those of pictures in 4:2:0 and without color.
const contexts = 460

// cabac is the arithmetic decoder (9.3.3.2).
type cabac struct {
	b []byte
	// at is the next byte to load. val is the offset, with n bits after it
	// that were loaded and not used yet.
	at    int
	val   uint64
	n     int
	rng   uint32
	state [contexts]uint8 // pStateIdx<<1 | valMPS
}

// rangeLPS is Table 9-44, nextLPS the transIdxLPS of Table 9-45.
var rangeLPS = [64][4]uint8{
	{128, 176, 208, 240}, {128, 167, 197, 227}, {128, 158, 187, 216}, {123, 150, 178, 205},
	{116, 142, 169, 195}, {111, 135, 160, 185}, {105, 128, 152, 175}, {100, 122, 144, 166},
	{95, 116, 137, 158}, {90, 110, 130, 150}, {85, 104, 123, 142}, {81, 99, 117, 135},
	{77, 94, 111, 128}, {73, 89, 105, 122}, {69, 85, 100, 116}, {66, 80, 95, 110},
	{62, 76, 90, 104}, {59, 72, 86, 99}, {56, 69, 81, 94}, {53, 65, 77, 89},
	{51, 62, 73, 85}, {48, 59, 69, 80}, {46, 56, 66, 76}, {43, 53, 63, 72},
	{41, 50, 59, 69}, {39, 48, 56, 65}, {37, 45, 54, 62}, {35, 43, 51, 59},
	{33, 41, 48, 56}, {32, 39, 46, 53}, {30, 37, 43, 50}, {29, 35, 41, 48},
	{27, 33, 39, 45}, {26, 31, 37, 43}, {24, 30, 35, 41}, {23, 28, 33, 39},
	{22, 27, 32, 37}, {21, 26, 30, 35}, {20, 24, 29, 33}, {19, 23, 27, 31},
	{18, 22, 26, 30}, {17, 21, 25, 28}, {16, 20, 23, 27}, {15, 19, 22, 25},
	{14, 18, 21, 24}, {14, 17, 20, 23}, {13, 16, 19, 22}, {12, 15, 18, 21},
	{12, 14, 17, 20}, {11, 14, 16, 19}, {11, 13, 15, 18}, {10, 12, 15, 17},
	{10, 12, 14, 16}, {9, 11, 13, 15}, {9, 11, 12, 14}, {8, 10, 12, 14},
	{8, 9, 11, 13}, {7, 9, 11, 12}, {7, 9, 10, 12}, {7, 8, 10, 11},
	{6, 8, 9, 11}, {6, 7, 9, 10}, {6, 7, 8, 9}, {2, 2, 2, 2},
}

var nextLPS = [64]uint8{
	0, 0, 1, 2, 2, 4, 4, 5, 6, 7, 8, 9, 9, 11, 11, 12, 13, 13, 15, 15, 16, 16, 18, 18, 19, 19, 21, 21, 22, 22, 23, 24,
	24, 25, 26, 26, 27, 27, 28, 29, 29, 30, 30, 30, 31, 32, 32, 33, 33, 33, 34, 34, 35, 35, 35, 36, 36, 36, 37, 37, 37, 38, 38, 63,
}

// afterMPS and afterLPS are the states that follow a state.
var afterMPS, afterLPS = func() (m, l [128]uint8) {
	for i := range 128 {
		s, mps := i>>1, i&1
		m[i] = uint8(min(s+1, 62)<<1 | mps)
		if s == 63 {
			m[i] = uint8(i)
		}
		if s == 0 {
			mps ^= 1
		}
		l[i] = nextLPS[s]<<1 | uint8(mps)
	}
	return
}()

// reset initializes the contexts for a slice (9.3.1.1): table 0 is that of
// I slices.
func (c *cabac) reset(table, qp int) {
	qp = max(0, min(qp, 51))
	for i, mn := range &cabacInit[table] {
		pre := max(1, min(int(mn[0])*qp>>4+int(mn[1]), 126))
		if pre <= 63 {
			c.state[i] = uint8((63 - pre) << 1)
		} else {
			c.state[i] = uint8((pre-64)<<1 | 1)
		}
	}
}

// start starts decoding at a byte of b, which has padding after it.
func (c *cabac) start(b []byte, at int) {
	c.b, c.at = b, at
	c.rng, c.val, c.n = 510, 0, -9
	c.fill()
}

// fill loads 32 bits.
func (c *cabac) fill() {
	var v uint32
	if c.at+4 <= len(c.b) {
		v = binary.BigEndian.Uint32(c.b[c.at:])
	}
	c.at += 4
	c.val = c.val<<32 | uint64(v)
	c.n += 32
}

// pos is the byte after those used.
func (c *cabac) pos() int { return (c.at*8 - c.n + 7) / 8 }

// over tells whether more was read than there is.
func (c *cabac) over() bool { return c.at*8-c.n > (len(c.b)-padding+4)*8 }

// bit decodes a bin with a context.
func (c *cabac) bit(ctx int) int {
	p := &c.state[ctx]
	s := *p
	lps := uint32(rangeLPS[s>>1][c.rng>>6&3])
	c.rng -= lps
	if at := uint64(c.rng) << (c.n & 63); c.val < at {
		*p = afterMPS[s&127]
		if c.rng >= 256 {
			return int(s & 1)
		}
		c.rng <<= 1
		c.n--
	} else {
		c.val -= at
		*p = afterLPS[s&127]
		k := bits.LeadingZeros32(lps) - 23
		c.rng = lps << k
		c.n -= k
		s ^= 1
	}
	if c.n < 8 {
		c.fill()
	}
	return int(s & 1)
}

// bypass decodes a bin without a context.
func (c *cabac) bypass() int {
	c.n--
	at := uint64(c.rng) << (c.n & 63)
	v := 0
	if c.val >= at {
		c.val -= at
		v = 1
	}
	if c.n < 8 {
		c.fill()
	}
	return v
}

// terminate decodes the bin before the end of a slice, or PCM samples.
func (c *cabac) terminate() bool {
	c.rng -= 2
	if c.val >= uint64(c.rng)<<(c.n&63) {
		return true
	}
	if c.rng < 256 {
		c.rng <<= 1
		c.n--
		if c.n < 8 {
			c.fill()
		}
	}
	return false
}
