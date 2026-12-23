package soft

import (
	"math/rand/v2"
	"testing"

	"github.com/adrianliechti/scout/webgl"
)

// The direct ways to blend do what the general one does.
func TestBlendKinds(t *testing.T) {
	rnd := rand.New(rand.NewPCG(1, 2))
	factors := []webgl.Factor{webgl.FactorZero, webgl.FactorOne, webgl.SrcAlpha, webgl.OneMinusSrcAlpha, webgl.DstColor}
	seen := map[blendKind]bool{}
	for _, f := range []webgl.Format{webgl.RGBA8, webgl.RGBA16F} {
		tex := newTexture(webgl.TextureDesc{Format: f, W: 1, H: 1, D: 1, Levels: 1, Swizzle: webgl.NoSwizzle})
		m := &tex.levels[0]
		for _, enabled := range []bool{false, true} {
			for i := range 2 * len(factors) * len(factors) * len(factors) * len(factors) {
				pick := func() webgl.Factor {
					f := factors[i%len(factors)]
					i /= len(factors)
					return f
				}
				b := webgl.BlendState{Enabled: enabled, Write: [4]bool{true, true, true, true}}
				b.Src, b.Dst, b.SrcA, b.DstA = pick(), pick(), pick(), pick()
				b.Write[3] = i == 0
				kind := kindOf(b, tex)
				if kind == blendGeneral {
					continue
				}
				seen[kind] = true
				for range 50 {
					var c, d [4]float32
					for k := range c {
						c[k], d[k] = rnd.Float32()*1.4-0.2, rnd.Float32()
						if rnd.IntN(4) == 0 {
							c[k] = float32(rnd.IntN(2))
						}
					}
					tex.setTexel(m, 0, d)
					d = tex.texel(m, 0)
					tex.blend(m, 0, [4]uint32{fbits(c[0]), fbits(c[1]), fbits(c[2]), fbits(c[3])}, &b, &[4]float32{})
					want := tex.texel(m, 0)
					tex.setTexel(m, 0, d)
					if tex.store == storeFloat {
						putFloat(kind, m.f[:4:4], c[0], c[1], c[2], c[3])
					} else {
						put8(kind, m.u8[:4:4], c[0], c[1], c[2], c[3])
					}
					got := tex.texel(m, 0)
					for k := range got {
						if e := abs32(got[k] - want[k]); e > 1.01/255 || tex.store == storeFloat && e > 1e-5 || k == 3 && !b.Write[3] && e != 0 {
							t.Fatalf("format %v, %+v (%#x): %v over %v is %v, want %v", f, b, kind, c, d, got, want)
						}
					}
				}
			}
		}
	}
	if len(seen) != 11 { // where the alpha stays, the two with alpha are one
		t.Errorf("%d kinds of 11 seen: %v", len(seen), seen)
	}
}
