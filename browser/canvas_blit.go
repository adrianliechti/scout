package browser

import (
	"encoding/binary"
	"image"
	"math"
	"runtime"
	"sync"
)

// Drawing an opaque picture in an upright rectangle of whole pixels: what
// players of decoded video do for each frame. It makes the pixels drawImage
// does, without its layer.

// inRows calls fn with the rows from y0 to y1 in parts, at once when there
// are many pixels.
func inRows(y0, y1, width int, fn func(y0, y1 int)) {
	rows := y1 - y0
	n := min(runtime.GOMAXPROCS(0), 8, rows, rows*width>>16)
	if n <= 1 {
		fn(y0, y1)
		return
	}
	var wg sync.WaitGroup
	wg.Add(n - 1)
	for i := 1; i < n; i++ {
		lo, hi := y0+rows*i/n, y0+rows*(i+1)/n
		go func() {
			fn(lo, hi)
			wg.Done()
		}()
	}
	fn(y0, y0+rows/n)
	wg.Wait()
}

// opaquePix reports whether every pixel of a rectangle of m is opaque.
func opaquePix(m *image.RGBA, r image.Rectangle) bool {
	const alphas = 0xFF000000_FF000000
	for y := r.Min.Y; y < r.Max.Y; y++ {
		row := m.Pix[m.PixOffset(r.Min.X, y):][:r.Dx()*4]
		for ; len(row) >= 32; row = row[32:] {
			if binary.LittleEndian.Uint64(row)&binary.LittleEndian.Uint64(row[8:])&
				binary.LittleEndian.Uint64(row[16:])&binary.LittleEndian.Uint64(row[24:])&alphas != alphas {
				return false
			}
		}
		for ; len(row) >= 4; row = row[4:] {
			if row[3] != 255 {
				return false
			}
		}
	}
	return true
}

// blit draws the source rectangle of src, all in it, where toDevice has it.
// It reports whether it did: otherwise nothing is drawn.
func (s *cvSurface) blit(src cvPix, sx, sy, sw, sh float64, toDevice mat6, st *cvState) bool {
	if s.float || s.img == nil || src.img == nil || src.f != nil || src.glow || st.op != 0 && st.op != cvOps["copy"] ||
		st.alpha != 1 || st.hasShadow() || !st.clip.whole() {
		return false
	}
	if !(toDevice[1] == 0 && toDevice[2] == 0 && toDevice[0] > 0 && toDevice[3] > 0) {
		return false
	}
	// The edges, whole pixels but for the error of their computation.
	whole := func(v float64) (int, bool) {
		n := math.Round(v)
		return int(n), math.Abs(v) < 1<<24 && math.Abs(v-n) < 1e-6
	}
	x0, ok0 := whole(toDevice[0]*sx + toDevice[4])
	y0, ok1 := whole(toDevice[3]*sy + toDevice[5])
	x1, ok2 := whole(toDevice[0]*(sx+sw) + toDevice[4])
	y1, ok3 := whole(toDevice[3]*(sy+sh) + toDevice[5])
	to := image.Rect(x0, y0, x1, y1)
	if !ok0 || !ok1 || !ok2 || !ok3 || to.Empty() {
		return false
	}
	r := st.clip.bound(to.Intersect(s.bounds()))
	if st.op != 0 && r != s.bounds() { // (copy clears the rest)
		return false
	}
	// The pixels of the source drawn from.
	b := src.img.Rect
	from := image.Rect(int(math.Floor(sx)), int(math.Floor(sy)), int(math.Ceil(sx+sw)), int(math.Ceil(sy+sh)))
	if from.Empty() || !from.In(image.Rect(0, 0, b.Dx(), b.Dy())) {
		return false
	}
	from = from.Add(b.Min)
	if r.Empty() {
		return true
	}
	if !opaquePix(src.img, from) {
		return false
	}
	s.changed()
	if fx, ok := whole(sx); ok && float64(to.Dx()) == sw && float64(to.Dy()) == sh {
		if fy, ok := whole(sy); ok {
			off := b.Min.Add(image.Pt(fx, fy)).Sub(to.Min)
			inRows(r.Min.Y, r.Max.Y, r.Dx(), func(y0, y1 int) {
				for y := y0; y < y1; y++ {
					copy(s.img.Pix[s.img.PixOffset(r.Min.X, y):][:r.Dx()*4], src.img.Pix[src.img.PixOffset(r.Min.X+off.X, y+off.Y):])
				}
			})
			return true
		}
	}
	kx, ky := sw/float64(to.Dx()), sh/float64(to.Dy())
	cols := scaleAxis(r.Min.X-to.Min.X, r.Dx(), sx+float64(b.Min.X), kx, from.Min.X, from.Max.X, st.smoothing)
	rows := scaleAxis(r.Min.Y-to.Min.Y, r.Dy(), sy+float64(b.Min.Y), ky, from.Min.Y, from.Max.Y, st.smoothing)
	for i := range cols {
		cols[i].a = (cols[i].a - b.Min.X) * 4
		cols[i].b = (cols[i].b - b.Min.X) * 4
	}
	inRows(r.Min.Y, r.Max.Y, r.Dx()*4, func(y0, y1 int) {
		for y := y0; y < y1; y++ {
			out := s.img.Pix[s.img.PixOffset(r.Min.X, y):][:r.Dx()*4]
			at := rows[y-r.Min.Y]
			top := src.img.Pix[src.img.PixOffset(b.Min.X, at.a):][:b.Dx()*4]
			bot := src.img.Pix[src.img.PixOffset(b.Min.X, at.b):][:b.Dx()*4]
			if !st.smoothing {
				for i, c := range cols {
					*(*[4]byte)(out[i*4:]) = [4]byte(top[c.a:])
				}
				continue
			}
			for i, c := range cols {
				p, q := (*[4]byte)(top[c.a:]), (*[4]byte)(top[c.b:])
				u, v := (*[4]byte)(bot[c.a:]), (*[4]byte)(bot[c.b:])
				d := (*[4]byte)(out[i*4:])
				for k := range 3 {
					t := float32(p[k]) + (float32(q[k])-float32(p[k]))*c.f
					w := float32(u[k]) + (float32(v[k])-float32(u[k]))*c.f
					d[k] = byte(t + (w-t)*at.f + 0.5)
				}
				d[3] = 255
			}
		}
	})
	return true
}

// scaled is where a pixel's color comes from on one axis: a share f of b,
// and the rest of a.
type scaled struct {
	a, b int
	f    float32
}

// scaleAxis samples n pixels from the first on, k source pixels apart after
// start, within [lo, hi).
func scaleAxis(first, n int, start, k float64, lo, hi int, smooth bool) []scaled {
	out := make([]scaled, n)
	for i := range out {
		at := start + (float64(first+i)+0.5)*k
		if !smooth {
			v := max(lo, min(int(math.Floor(at)), hi-1))
			out[i] = scaled{v, v, 0}
			continue
		}
		at -= 0.5
		v := math.Floor(at)
		out[i] = scaled{max(lo, min(int(v), hi-1)), max(lo, min(int(v)+1, hi-1)), float32(at - v)}
	}
	return out
}
