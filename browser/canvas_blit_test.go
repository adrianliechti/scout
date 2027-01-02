package browser

import (
	"image"
	"math/rand"
	"testing"
)

// blit must draw what the layers of drawImage do, give or take the
// rounding of a scaled color.
func TestBlit(t *testing.T) {
	rnd := rand.New(rand.NewSource(1))
	src := image.NewRGBA(image.Rect(0, 0, 37, 23))
	for i := range src.Pix {
		src.Pix[i] = byte(rnd.Intn(256))
		if i%4 == 3 {
			src.Pix[i] = 255
		}
	}
	surface := func() *cvSurface {
		s := &cvSurface{w: 60, h: 50}
		s.alloc()
		for i := range s.img.Pix {
			s.img.Pix[i] = 100
		}
		return s
	}
	direct := 0
	for range 400 {
		st := cvState{m: identity6, alpha: 1, smoothing: rnd.Intn(4) > 0}
		if rnd.Intn(3) == 0 {
			st.m = mat6{2, 0, 0, 0.5, float64(rnd.Intn(20) - 10), float64(rnd.Intn(8))}
		}
		if rnd.Intn(3) == 0 {
			x, y := float64(rnd.Intn(30)), float64(rnd.Intn(30))
			st.clip = newClip(60, 50, cvShape{polys: [][]vec{{{x, y}, {x + 20, y}, {x + 20, y + 15}, {x, y + 15}}}}, false, nil)
		}
		sx, sy, sw, sh := float64(rnd.Intn(12)-4), float64(rnd.Intn(12)-4), float64(1+rnd.Intn(40)), float64(1+rnd.Intn(30))
		dx, dy, dw, dh := float64(rnd.Intn(40)-10), float64(rnd.Intn(40)-10), sw, sh
		if rnd.Intn(2) == 0 {
			dw, dh = float64(2+2*rnd.Intn(40)), float64(2+2*rnd.Intn(30))
		}
		if rnd.Intn(5) == 0 {
			sx += 0.25
		}
		if sx+sw <= 0 || sy+sh <= 0 || sx >= 37 || sy >= 23 {
			continue
		}
		pix := cvPix{w: 37, h: 23, img: src}
		got, want := surface(), surface()
		before := got.version
		got.drawImage(pix, sx, sy, sw, sh, dx, dy, dw, dh, &st)
		if got.version != before {
			direct++
		}
		pix.glow = true // (which blit leaves to the layers)
		want.drawImage(pix, sx, sy, sw, sh, dx, dy, dw, dh, &st)
		for i, v := range got.img.Pix {
			if d := int(v) - int(want.img.Pix[i]); d < -1 || d > 1 || d != 0 && dw == sw && dh == sh && sx == float64(int(sx)) && st.m == identity6 {
				t.Fatalf("(%v %v %v %v) to (%v %v %v %v), %+v: byte %d (x %d, y %d) is %d, want %d",
					sx, sy, sw, sh, dx, dy, dw, dh, st, i, i/4%60, i/240, v, want.img.Pix[i])
			}
		}
	}
	if direct < 100 {
		t.Errorf("only %d drawings changed the canvas", direct)
	}
	// Translucent pictures, or translucent drawing, take the layers.
	s, st := surface(), cvState{m: identity6, alpha: 0.5, smoothing: true}
	if s.blit(cvPix{w: 37, h: 23, img: src}, 0, 0, 37, 23, identity6, &st) {
		t.Error("drew with globalAlpha")
	}
	st.alpha = 1
	if !s.blit(cvPix{w: 37, h: 23, img: src}, 0, 0, 37, 23, identity6, &st) {
		t.Error("didn't draw an opaque picture")
	}
	src.Pix[4*(37*11+36)+3] = 254
	if s.blit(cvPix{w: 37, h: 23, img: src}, 0, 0, 37, 23, identity6, &st) {
		t.Error("drew a translucent pixel")
	}
}

// The quick conversion of 8-bit frames must make the colors of the general
// one, which frames with alpha take.
func TestVideoFrameRows(t *testing.T) {
	rnd := rand.New(rand.NewSource(2))
	const w, h = 35, 21
	random := func(n int) []byte {
		b := make([]byte, n)
		rnd.Read(b)
		return b
	}
	opaque := make([]byte, w*h)
	for i := range opaque {
		opaque[i] = 255
	}
	for _, name := range []string{"I420", "I422", "I444"} {
		for _, color := range []vfColor{{"bt709", false}, {"bt709", true}, {"smpte170m", false}, {"bt2020-ncl", true}} {
			f := vfFormats[name]
			y, u, v := random(w*h), random(f.planeSize(1, w, h)), random(f.planeSize(2, w, h))
			r := image.Rect(3, 2, w, h-1)
			convert := func(fr *vfFrame, alpha bool) []byte {
				fr.w, fr.h, fr.color = w, h, color
				out := make([]byte, r.Dx()*r.Dy()*4)
				fr.rgba(r, out, r.Dx()*4, alpha)
				return out
			}
			want := convert(&vfFrame{f: vfFormats[name+"A"], planes: [][]byte{y, u, v, opaque}}, true)
			check := func(what string, got []byte) {
				for i := range got {
					if got[i] != want[i] {
						t.Fatalf("%s %+v: byte %d is %d, want %d", what, color, i, got[i], want[i])
					}
				}
			}
			check(name, convert(&vfFrame{f: f, planes: [][]byte{y, u, v}}, false))
			if name == "I420" {
				uv := make([]byte, 2*len(u))
				for i := range u {
					uv[2*i], uv[2*i+1] = u[i], v[i]
				}
				check("NV12", convert(&vfFrame{f: vfFormats["NV12"], planes: [][]byte{y, uv}}, false))
			}
		}
	}
}
