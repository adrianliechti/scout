package paint

import (
	"encoding/binary"
	"image"
	"image/draw"
)

// scaleBilinear scales all of img to fill r and paints the part of it in
// vis over dst (or, with src, in its place), alpha/255 as opaque: with
// bilinear filtering, as golang.org/x/image/draw's ApproxBiLinear does. A
// pixel is the same whatever vis is, so that tiles fit together.
//
// It goes over a row twice: a row of img is scaled horizontally once, and
// a row of dst mixes two of those. Colors are packed into words to compute
// a pixel's channels at once; the weights have 8 bits.
func scaleBilinear(dst *image.RGBA, vis, r image.Rectangle, img image.Image, alpha uint32, src bool) {
	vis = vis.Intersect(r).Intersect(dst.Rect)
	sb := img.Bounds()
	if vis.Empty() || sb.Empty() || alpha == 0 && !src {
		return
	}
	if rgba, ok := img.(*image.RGBA); ok && !src && alpha == 255 && r.Size() == sb.Size().Mul(2) && rgba != dst {
		scale2xOver(dst, vis, r, rgba)
		return
	}
	// what of img the columns are made of
	n := vis.Dx()
	cols := make([]weight, n)
	for i := range cols {
		cols[i] = weigh(vis.Min.X-r.Min.X+i, r.Dx(), sb.Dx())
	}
	x0, x1 := int(cols[0].at), int(cols[n-1].next)+1
	for i := range cols {
		cols[i].at -= int32(x0)
		cols[i].next -= int32(x0)
	}

	var line *image.RGBA // a row of img, unless img has it as it is
	rgba, direct := img.(*image.RGBA)
	if !direct {
		line = image.NewRGBA(image.Rect(0, 0, x1-x0, 1))
	}
	buf := make([]uint64, 2*n)
	rows := [2]struct {
		y  int32
		px []uint64 // 16 bits a channel
	}{{-1, buf[:n]}, {-1, buf[n:]}}
	row := func(y, keep int32) []uint64 {
		k := 0
		for i := range rows {
			if rows[i].y == y {
				return rows[i].px
			}
			if rows[i].y != keep {
				k = i
			}
		}
		var pix []byte
		if direct {
			at := rgba.PixOffset(sb.Min.X+x0, sb.Min.Y+int(y))
			pix = rgba.Pix[at : at+4*(x1-x0)]
		} else {
			draw.Draw(line, line.Rect, img, image.Pt(sb.Min.X+x0, sb.Min.Y+int(y)), draw.Src)
			pix = line.Pix
		}
		rows[k].y = y
		scaleRow(rows[k].px, pix, cols)
		return rows[k].px
	}
	for y := vis.Min.Y; y < vis.Max.Y; y++ {
		w := weigh(y-r.Min.Y, r.Dy(), sb.Dy())
		a := row(w.at, w.next)
		b := row(w.next, w.at)
		at := dst.PixOffset(vis.Min.X, y)
		mixRows(dst.Pix[at:at+4*n], a, b, uint64(w.part), alpha, src)
	}
}

// weight says what a pixel is made of: next, part of 256, and at the rest.
type weight struct {
	at, next int32
	part     uint32
}

// weigh returns it for pixel i of to, from from pixels.
func weigh(i, to, from int) weight {
	// (i+0.5)*from/to - 0.5, in 256ths, rounded
	p := ((2*int64(i)+1)*int64(from)*256 - int64(to)*256 + int64(to)) / (2 * int64(to))
	if p <= 0 {
		return weight{}
	}
	at := int32(p >> 8)
	if last := int32(from - 1); at >= last {
		return weight{at: last, next: last}
	}
	return weight{at, at + 1, uint32(p & 255)}
}

const (
	evenBytes = 0x00ff00ff00ff00ff
	evenWords = 0x0000ffff0000ffff
)

// spread has the four bytes of a pixel in words of 16 bits.
func spread(p uint32) uint64 {
	v := uint64(p)
	v = (v | v<<16) & evenWords
	return (v | v<<8) & evenBytes
}

func scaleRow(out []uint64, pix []byte, cols []weight) {
	out = out[:len(cols)]
	for i, c := range cols {
		a := spread(binary.LittleEndian.Uint32(pix[4*c.at:]))
		if c.part == 0 {
			out[i] = a << 8
			continue
		}
		b := spread(binary.LittleEndian.Uint32(pix[4*c.next:]))
		out[i] = a*uint64(256-c.part) + b*uint64(c.part)
	}
}

// mixRows paints the pixels between two rows, part/256 of b.
func mixRows(d []byte, a, b []uint64, part uint64, alpha uint32, src bool) {
	const half = 0x0000800000008000
	b = b[:len(a)]
	for i, p := range a {
		if len(d) < 4 {
			return
		}
		q := b[i]
		if !src && p|q == 0 {
			d = d[4:]
			continue
		}
		// even has red and blue, odd green and alpha, 32 bits apart:
		// p*(256-part) + q*part, or p*256 + (q-p)*part
		even, odd := p&evenWords, p>>16&evenWords
		even = (even<<8 + (q&evenWords-even)*part + half) >> 16 & 0x000000ff000000ff
		odd = (odd<<8 + (q>>16&evenWords-odd)*part + half) >> 16 & 0x000000ff000000ff
		if alpha == 255 && odd>>32 == 255 {
			binary.LittleEndian.PutUint32(d, uint32(even|even>>16)|uint32(odd|odd>>16)<<8)
			d = d[4:]
			continue
		}
		if alpha != 255 {
			even, odd = divide(even*uint64(alpha)), divide(odd*uint64(alpha))
		}
		if k := 255 - odd>>32; k != 0 && !src {
			v := uint64(binary.LittleEndian.Uint32(d))
			// (a channel is at most alpha, so that nothing overflows)
			even += divide((v&0xff | v>>16&0xff<<32) * k)
			odd += divide((v>>8&0xff | v>>24<<32) * k)
		}
		binary.LittleEndian.PutUint32(d, uint32(even|even>>16)|uint32(odd|odd>>16)<<8)
		d = d[4:]
	}
}

// divide divides both halves, at most 255*255, by 255, rounded.
func divide(v uint64) uint64 {
	v += 0x0000008000000080
	return (v + v>>8&0x000000ff000000ff) >> 8 & 0x000000ff000000ff
}

// scale2xOver paints an RGBA bitmap at twice its size, a common case for a
// canvas on a high-density screen. Between consecutive source pixels, the
// two samples are at 1/4 and 3/4. Keep both axes in sixteenths until the
// final rounding, as in mixRows, without building rows or column weights.
func scale2xOver(dst *image.RGBA, vis, r image.Rectangle, img *image.RGBA) {
	v := vis.Sub(r.Min)
	x0, x1 := v.Min.X|1, (v.Max.X-1)|1 // whole pairs
	for y := v.Min.Y; y < v.Max.Y; {
		if y&1 == 0 || y+1 == v.Max.Y {
			for x := v.Min.X; x < v.Max.X; x++ {
				scale2xEdge(dst, r.Min, img, x, y)
			}
			y++
			continue
		}
		if v.Min.X < x0 {
			scale2xEdge(dst, r.Min, img, v.Min.X, y)
			scale2xEdge(dst, r.Min, img, v.Min.X, y+1)
		}
		if x1 < v.Max.X {
			scale2xEdge(dst, r.Min, img, x1, y)
			scale2xEdge(dst, r.Min, img, x1, y+1)
		}
		if x0 < x1 {
			at := (y/2)*img.Stride + 4*(x0/2)
			n := 2*(x1-x0) + 4
			s, t := img.Pix[at:at+n], img.Pix[at+img.Stride:at+img.Stride+n]
			out := dst.PixOffset(r.Min.X+x0, r.Min.Y+y)
			m := 4 * (x1 - x0)
			scale2xRows(dst.Pix[out:out+m], dst.Pix[out+dst.Stride:out+dst.Stride+m], s, t)
		}
		y += 2
	}
}

// scale2xEdge handles the outside of the image and half-pairs left by clipping.
func scale2xEdge(dst *image.RGBA, origin image.Point, img *image.RGBA, x, y int) {
	i, j := x/2, y/2
	u := min(max(i+2*(x&1)-1, 0), img.Rect.Dx()-1)
	v := min(max(j+2*(y&1)-1, 0), img.Rect.Dy()-1)
	pixel := func(i, j int) uint64 { return spread(binary.LittleEndian.Uint32(img.Pix[j*img.Stride+i*4:])) }
	sum := (3*pixel(i, j)+pixel(u, j))*3 + 3*pixel(i, v) + pixel(u, v)
	put2x(dst.Pix[dst.PixOffset(origin.X+x, origin.Y+y):], sum)
}

func scale2xRows(d, e, s, t []byte) {
	for len(d) >= 8 && len(e) >= 8 {
		p, q := binary.LittleEndian.Uint64(s), binary.LittleEndian.Uint64(t)
		switch {
		case p|q == 0: // transparent
		case p == q && uint32(p) == uint32(p>>32) && p>>56 == 255:
			binary.LittleEndian.PutUint64(d, p)
			binary.LittleEndian.PutUint64(e, p)
		default:
			a, b := spread(uint32(p)), spread(uint32(p>>32))
			c, f := spread(uint32(q)), spread(uint32(q>>32))
			l, r := a*3+b, a+b*3
			u, v := c*3+f, c+f*3
			put2x(d, l*3+u)
			put2x(d[4:], r*3+v)
			put2x(e, l+u*3)
			put2x(e[4:], r+v*3)
		}
		d, e, s, t = d[8:], e[8:], s[4:], t[4:]
	}
}

// put2x rounds four 16-bit lanes and applies the same source-over as mixRows.
func put2x(d []byte, sum uint64) {
	p := (sum + 0x0008000800080008) >> 4 & evenBytes
	if p == 0 {
		return
	}
	if k := 255 - p>>48; k != 0 {
		v := spread(binary.LittleEndian.Uint32(d))*k + 0x0080008000800080
		p += (v + v>>8&evenBytes) >> 8 & evenBytes
	}
	p = (p | p>>8) & evenWords
	binary.LittleEndian.PutUint32(d, uint32(p|p>>16))
}
