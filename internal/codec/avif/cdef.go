package avif

import "slices"

// Constrained directional enhancement filter (AV1 §7.15). The direction
// comes from luma and is shared by the planes. Always read the unfiltered
// neighbors, even if their output block has already been written.
func (f *frame) enhance() {
	var dst [3][]sample
	for p := range f.channels() {
		dst[p] = slices.Clone(f.planes[p].pix)
		f.planes[p].surround()
	}
	r := responses{}
	shift := f.depth - 8
	luma := &f.planes[0]
	for y := 0; y < luma.h; y += 8 {
		for x := 0; x < luma.w; x += 8 {
			i := f.cdefIndex[y/64*((f.width+63)/64)+x/64]
			if i < 0 || f.strengths[i] == [2]int{} {
				continue
			}
			if luma.atBlock(x, y).skip && luma.atBlock(x+4, y).skip && luma.atBlock(x, y+4).skip && luma.atBlock(x+4, y+4).skip {
				continue
			}
			dir, variance := luma.direction(x, y)
			for p := range f.channels() {
				chroma := min(1, p)
				strength := f.strengths[i][chroma]
				pri, sec := strength>>2, strength&3
				angle := dir
				if pri == 0 {
					angle = 0
				}
				if sec == 3 {
					sec = 4
				}
				pri <<= shift
				sec <<= shift
				if p == 0 {
					gain := max(0, min(12, log2(variance>>6)))
					pri = (pri*(4+gain) + 8) >> 4
					if variance == 0 {
						pri = 0
					}
				}
				if pri == 0 && sec == 0 {
					continue
				}
				sx, sy := f.subsampling(p)
				if pri != 0 && sx != sy {
					angle = [8]int{7, 0, 2, 4, 5, 6, 6, 6}[dir] // (4:2:2: a sample is twice as wide as high)
				}
				r.enhance(&f.planes[p], dst[p], x>>sx, y>>sy, 8>>sx, 8>>sy, angle, pri, sec, f.damping+shift-chroma)
			}
		}
	}
	for p := range f.channels() {
		f.planes[p].pix = dst[p]
	}
}

// direction finds the direction in which the 8 by 8 samples at x, y vary the
// least, and how much less than across it: the one whose lines have the
// largest sums (squared, by the samples they have).
func (p *plane) direction(x, y int) (int, int) {
	var lines [8][16]int32
	shift := p.depth - 8
	for i := range 8 {
		for j, v := range p.pix[(y+i)*p.stride+x:][:8] {
			v := int32(v>>shift) - 128
			lines[0][(i+j)&15] += v
			lines[1][(i+j/2)&15] += v
			lines[2][i&15] += v
			lines[3][(3+i-j/2)&15] += v
			lines[4][(7+i-j)&15] += v
			lines[5][(3-i/2+j)&15] += v
			lines[6][j&15] += v
			lines[7][(i/2+j)&15] += v
		}
	}
	var score [8]int32
	best := 0
	for d := range &lines {
		sum := int32(0)
		switch {
		case d == 2 || d == 6: // 8 lines of 8
			for _, t := range lines[d][:8] {
				sum += t * t
			}
			sum *= 840 / 8
		case d&1 == 0: // 15 lines of 1 to 8 and back to 1
			l := &lines[d]
			for i := range int32(7) {
				sum += (l[i]*l[i] + l[14-i]*l[14-i]) * (840 / (i + 1))
			}
			sum += l[7] * l[7] * (840 / 8)
		default: // 11 lines of 2, 4, 6, 8 (five times), 6, 4, 2
			l := &lines[d]
			for i := range int32(3) {
				sum += (l[i]*l[i] + l[10-i]*l[10-i]) * (840 / (2*i + 2))
			}
			for _, t := range l[3:8] {
				sum += t * t * (840 / 8)
			}
		}
		score[d] = sum
		if sum > score[best] {
			best = d
		}
	}
	return best, int(score[best]-score[best^4]) >> 10
}

// outside marks the samples around a plane, which CDEF doesn't use. Its
// difference to any sample is in the part of a response that is 0.
const outside = 2048

// surround marks the two samples around each side of the plane.
func (p *plane) surround() {
	mark := func(row []sample) {
		for i := range row {
			row[i] = outside
		}
	}
	mark(p.all[:planeEdge*(p.stride+1)])
	for y := range p.h {
		mark(p.pix[y*p.stride+p.w : (y+1)*p.stride]) // (to the start of the next row)
	}
	mark(p.pix[p.h*p.stride:][:planeEdge*p.stride])
}

// A response is by how much a sample changes for one of its neighbors, by
// the difference to it (modulo 4096).
type response [4096]int8

type responses map[[2]int]*response

// of gives the response of a strength, with the damping given.
func (r responses) of(strength, damping int) *response {
	key := [2]int{strength, damping}
	t := r[key]
	if t == nil {
		t = new(response)
		r[key] = t
		shift := max(0, damping-log2(strength))
		for d := 1; d < 1024; d++ {
			v := min(d, strength-d>>shift)
			if v <= 0 {
				break
			}
			t[d], t[len(t)-d] = int8(v), int8(-v)
		}
	}
	return t
}

// directions are the two neighbors along each direction, down and right.
var directions = [8][2][2]int{
	{{-1, 1}, {-2, 2}}, {{0, 1}, {-1, 2}}, {{0, 1}, {0, 2}}, {{0, 1}, {1, 2}},
	{{1, 1}, {2, 2}}, {{1, 0}, {2, 1}}, {{1, 0}, {2, 0}}, {{1, 0}, {2, -1}},
}

func (r responses) enhance(p *plane, dst []sample, x0, y0, w, h, dir, pri, sec, damping int) {
	offset := func(dir, i int) int {
		d := &directions[dir&7][i]
		return d[0]*p.stride + d[1]
	}
	a, b := offset(dir, 0), offset(dir, 1)
	c, d, e, f := offset(dir+2, 0), offset(dir+6, 0), offset(dir+2, 1), offset(dir+6, 1)
	var first, second *response
	if pri != 0 {
		first = r.of(pri, damping)
	}
	if sec != 0 {
		second = r.of(sec, damping)
	}
	odd := pri >> (p.depth - 8) & 1
	near, far := 4-odd, 2+odd
	for y := y0; y < y0+h; y++ {
		out := dst[y*p.stride+x0:][:w]
		window := p.all[y*p.stride:][:(2*planeEdge+1)*p.stride] // the rows from two above to two below
		at := planeEdge*(p.stride+1) + x0
		for x := range out {
			i := at + x
			s := int(window[i])
			sum := 0
			if second == nil {
				sum = near*(int(first[(int(window[i+a])-s)&4095])+int(first[(int(window[i-a])-s)&4095])) +
					far*(int(first[(int(window[i+b])-s)&4095])+int(first[(int(window[i-b])-s)&4095]))
				out[x] = sample(s + (sum+8-btoi(sum < 0))>>4)
				continue
			}
			c0, c1, d0, d1 := int(window[i+c]), int(window[i-c]), int(window[i+d]), int(window[i-d])
			e0, e1, f0, f1 := int(window[i+e]), int(window[i-e]), int(window[i+f]), int(window[i-f])
			sum = 2*(int(second[(c0-s)&4095])+int(second[(c1-s)&4095])+int(second[(d0-s)&4095])+int(second[(d1-s)&4095])) +
				int(second[(e0-s)&4095]) + int(second[(e1-s)&4095]) + int(second[(f0-s)&4095]) + int(second[(f1-s)&4095])
			if first == nil {
				out[x] = sample(s + (sum+8-btoi(sum < 0))>>4)
				continue
			}
			a0, a1, b0, b1 := int(window[i+a]), int(window[i-a]), int(window[i+b]), int(window[i-b])
			sum += near*(int(first[(a0-s)&4095])+int(first[(a1-s)&4095])) + far*(int(first[(b0-s)&4095])+int(first[(b1-s)&4095]))
			v := s + (sum+8-btoi(sum < 0))>>4
			// Together the two can overshoot the samples that they use.
			if v > s {
				const m = outside - 1
				v = min(v, max(s, a0&m, a1&m, b0&m, b1&m, c0&m, c1&m, d0&m, d1&m, e0&m, e1&m, f0&m, f1&m))
			} else {
				v = max(v, min(s, a0, a1, b0, b1, c0, c1, d0, d1, e0, e1, f0, f1))
			}
			out[x] = sample(v)
		}
	}
}
