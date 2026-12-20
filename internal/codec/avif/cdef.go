package avif

import "slices"

// Constrained directional enhancement filter (AV1 §7.15). The direction
// comes from luma and is shared by the planes. Always read the unfiltered
// neighbors, even if their output block has already been written.
func (f *frame) enhance() {
	var dst [3][]sample
	for p := range f.channels() {
		dst[p] = slices.Clone(f.planes[p].pix)
	}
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
				s := chroma * f.sub
				f.planes[p].enhanceBlock(dst[p], x>>s, y>>s, 8>>s, angle, pri, sec, f.damping+shift-chroma)
			}
		}
	}
	for p := range f.channels() {
		f.planes[p].pix = dst[p]
	}
}

func (p *plane) direction(x, y int) (int, int) {
	var sums, counts [8][15]int
	for i := range 8 {
		for j := range 8 {
			v := int(p.pix[(y+i)*p.stride+x+j])>>(p.depth-8) - 128
			for d, k := range [...]int{i + j, i + j/2, i, 3 + i - j/2, 7 + i - j, 3 - i/2 + j, j, i/2 + j} {
				sums[d][k] += v
				counts[d][k]++
			}
		}
	}
	var score [8]int
	best := 0
	for d := range 8 {
		for i, t := range sums[d] {
			if n := counts[d][i]; n != 0 {
				score[d] += t * t * (840 / n)
			}
		}
		if score[d] > score[best] {
			best = d
		}
	}
	return best, (score[best] - score[best^4]) >> 10
}

func (p *plane) enhanceBlock(dst []sample, x0, y0, n, dir, pri, sec, damping int) {
	offsets := [8][2][2]int{
		{{-1, 1}, {-2, 2}}, {{0, 1}, {-1, 2}}, {{0, 1}, {0, 2}}, {{0, 1}, {1, 2}},
		{{1, 1}, {2, 2}}, {{1, 0}, {2, 1}}, {{1, 0}, {2, 0}}, {{1, 0}, {2, -1}},
	}
	for y := y0; y < y0+n; y++ {
		for x := x0; x < x0+n; x++ {
			v := int(p.pix[y*p.stride+x])
			lo, hi, sum := v, v, 0
			for _, d := range [...]int{dir, (dir + 2) & 7, (dir + 6) & 7} {
				strength := sec
				weights := [2]int{2, 1}
				if d == dir {
					strength = pri
					weights = [2]int{4 - ((pri >> (p.depth - 8)) & 1), 2 + ((pri >> (p.depth - 8)) & 1)}
				}
				shift := max(0, damping-log2(strength))
				for k, t := range offsets[d] {
					for sign := -1; sign <= 1; sign += 2 {
						i, j := x+sign*t[1], y+sign*t[0]
						if i < 0 || j < 0 || i >= p.w || j >= p.h {
							continue
						}
						u := int(p.pix[j*p.stride+i])
						lo, hi = min(lo, u), max(hi, u)
						delta := abs(u - v)
						diff := min(delta, max(0, strength-(delta>>shift)))
						if u < v {
							diff = -diff
						}
						sum += weights[k] * diff
					}
				}
			}
			dst[y*p.stride+x] = sample(max(lo, min(hi, v+((sum+8-btoi(sum < 0))>>4))))
		}
	}
}
