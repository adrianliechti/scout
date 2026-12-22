package paint

import (
	"image"
	"image/color"
	"image/draw"
	"math"
)

// downscale returns src scaled down to w×h pixels (at least one of which is
// smaller by half or more): averages of blocks of whole source pixels, as
// many as fit into a pixel, and those interpolated. Chrome's mipmaps and
// bilinear filter do the like. The cost per source pixel is an addition.
func downscale(src image.Image, w, h int) *image.RGBA {
	sb := src.Bounds()
	kx, ky := min(max(sb.Dx()/w, 1), 255), min(max(sb.Dy()/h, 1), 255) // (their sums are 32 bits)
	im := reduce(src, kx, ky)
	if im.Rect.Dx() == w && im.Rect.Dy() == h && sb.Dx() == kx*w && sb.Dy() == ky*h {
		return im
	}
	return bilinear(im, float64(sb.Dx())/float64(kx), float64(sb.Dy())/float64(ky), w, h)
}

// reduce averages blocks of kx×ky pixels (what is left of them at the right
// and bottom edges).
func reduce(src image.Image, kx, ky int) *image.RGBA {
	sb := src.Bounds()
	sw, sh := sb.Dx(), sb.Dy()
	w, h := (sw+kx-1)/kx, (sh+ky-1)/ky
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	sum := make([][4]uint32, w)
	add := rowAdder(src, kx, sum)
	for y := range h {
		n := min(ky, sh-y*ky)
		clear(sum)
		done := add(y*ky, n)
		out := dst.Pix[y*dst.Stride:][:4*w]
		if done != nil {
			done(out, n)
			continue
		}
		mul := averager(kx * n)
		for x := range w {
			if x == w-1 {
				mul = averager((sw - x*kx) * n)
			}
			s, o := &sum[x], out[4*x:][:4]
			for i := range s {
				o[i] = average(s[i], mul)
			}
		}
	}
	return dst
}

// averager returns what average divides a sum of n bytes by n with.
func averager(n int) uint64 { return (1<<32 + uint64(n) - 1) / uint64(n) }

func average(sum uint32, mul uint64) uint8 { return uint8((uint64(sum)*mul + 1<<31) >> 32) }

// rowAdder returns a function that adds n rows of src from y (from its
// top), as premultiplied pixels, to the sums of blocks of kx pixels. If
// the sums are of something else, it returns what finishes a row of them.
func rowAdder(src image.Image, kx int, sum [][4]uint32) func(y, n int) (done func(out []uint8, n int)) {
	sb := src.Bounds()
	sw := sb.Dx()
	addRGBA := func(row []uint8) {
		for i := range sum {
			s := &sum[i]
			for j := 4 * i * kx; j < min(4*(i+1)*kx, len(row)); j += 4 {
				p := row[j : j+4 : j+4]
				s[0] += uint32(p[0])
				s[1] += uint32(p[1])
				s[2] += uint32(p[2])
				s[3] += uint32(p[3])
			}
		}
	}
	switch src := src.(type) {
	case *image.RGBA:
		return func(y, n int) func([]uint8, int) {
			for ; n > 0; n, y = n-1, y+1 {
				addRGBA(src.Pix[src.PixOffset(sb.Min.X, sb.Min.Y+y):][:4*sw])
			}
			return nil
		}
	case *image.NRGBA:
		return func(y, n int) func([]uint8, int) {
			for ; n > 0; n, y = n-1, y+1 {
				row := src.Pix[src.PixOffset(sb.Min.X, sb.Min.Y+y):][:4*sw]
				for i := range sum {
					s := &sum[i]
					for j := 4 * i * kx; j < min(4*(i+1)*kx, len(row)); j += 4 {
						p := row[j : j+4 : j+4]
						switch a := uint32(p[3]); a {
						case 0:
						case 255:
							s[0] += uint32(p[0])
							s[1] += uint32(p[1])
							s[2] += uint32(p[2])
							s[3] += 255
						default:
							s[0] += div255(uint32(p[0]) * a)
							s[1] += div255(uint32(p[1]) * a)
							s[2] += div255(uint32(p[2]) * a)
							s[3] += a
						}
					}
				}
			}
			return nil
		}
	case *image.YCbCr:
		return ycbcrAdder(src, kx, sum)
	}
	// others by way of rows of RGBA
	row := image.NewRGBA(image.Rect(0, 0, sw, 1))
	return func(y, n int) func([]uint8, int) {
		for ; n > 0; n, y = n-1, y+1 {
			draw.Draw(row, row.Rect, src, image.Pt(sb.Min.X, sb.Min.Y+y), draw.Src)
			addRGBA(row.Pix)
		}
		return nil
	}
}

func div255(v uint32) uint32 { return (v + 128 + (v+128)>>8) >> 8 }

// ycbcrAdder is rowAdder for YCbCr images: it averages the samples, and
// converts a block's average.
func ycbcrAdder(src *image.YCbCr, kx int, sum [][4]uint32) func(y, n int) func([]uint8, int) {
	sb := src.Rect
	sw := sb.Dx()
	// the chroma samples of a block: columns [cx[i][0], cx[i][1])
	x0c := src.COffset(sb.Min.X, sb.Min.Y)
	cols := make([][2]int, len(sum))
	for i := range cols {
		a, b := sb.Min.X+i*kx, sb.Min.X+min((i+1)*kx, sw)-1
		cols[i] = [2]int{src.COffset(a, sb.Min.Y) - x0c, src.COffset(b, sb.Min.Y) - x0c + 1}
	}
	return func(y, n int) func([]uint8, int) {
		for r := y; r < y+n; r++ {
			row := src.Y[src.YOffset(sb.Min.X, sb.Min.Y+r):][:sw]
			for i := range sum {
				t := uint32(0)
				for _, v := range row[i*kx : min((i+1)*kx, sw)] {
					t += uint32(v)
				}
				sum[i][0] += t
			}
		}
		rows := uint32(0)
		last := -1
		for r := y; r < y+n; r++ {
			o := src.COffset(sb.Min.X, sb.Min.Y+r)
			if o == last {
				continue // (rows that share samples)
			}
			last = o
			rows++
			cb, cr := src.Cb[o:], src.Cr[o:]
			for i, c := range cols {
				s := &sum[i]
				for j := c[0]; j < c[1]; j++ {
					s[1] += uint32(cb[j])
					s[2] += uint32(cr[j])
				}
			}
		}
		return func(out []uint8, n int) {
			for i := range sum {
				s := &sum[i]
				ny := averager((min((i+1)*kx, sw) - i*kx) * n)
				nc := averager((cols[i][1] - cols[i][0]) * int(rows))
				r, g, b := color.YCbCrToRGB(average(s[0], ny), average(s[1], nc), average(s[2], nc))
				o := out[4*i:][:4]
				o[0], o[1], o[2], o[3] = r, g, b, 255
			}
		}
	}
}

// bilinear scales the sw×sh area of src from its top left to w×h pixels,
// interpolating between the four pixels nearest.
func bilinear(src *image.RGBA, sw, sh float64, w, h int) *image.RGBA {
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	xs, ys := samples(sw, w, src.Rect.Dx()), samples(sh, h, src.Rect.Dy())
	for y, sy := range ys {
		r0 := src.Pix[sy.i*src.Stride:][:4*src.Rect.Dx()]
		r1 := src.Pix[sy.j*src.Stride:][:4*src.Rect.Dx()]
		out := dst.Pix[y*dst.Stride:][:4*w]
		v1 := sy.f
		v0 := 256 - v1
		for x, sx := range xs {
			a, b := r0[4*sx.i:][:4], r0[4*sx.j:][:4]
			c, d := r1[4*sx.i:][:4], r1[4*sx.j:][:4]
			o := out[4*x:][:4]
			u1 := sx.f
			u0 := 256 - u1
			for i := range o {
				t := (uint32(a[i])*u0+uint32(b[i])*u1)*v0 + (uint32(c[i])*u0+uint32(d[i])*u1)*v1
				o[i] = uint8((t + 1<<15) >> 16)
			}
		}
	}
	return dst
}

// sample is what a pixel is interpolated from: pixels i and j, f/256 of
// the latter.
type sample struct {
	i, j int
	f    uint32
}

// samples returns the samples of n pixels that span size pixels of max.
func samples(size float64, n, max int) []sample {
	out := make([]sample, n)
	for k := range out {
		c := (float64(k)+0.5)*size/float64(n) - 0.5
		c = math.Min(math.Max(c, 0), float64(max-1))
		i := int(c)
		out[k] = sample{i, min(i+1, max-1), uint32((c-float64(i))*256 + 0.5)}
	}
	return out
}
