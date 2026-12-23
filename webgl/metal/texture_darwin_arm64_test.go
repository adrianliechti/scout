package metal

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"testing"

	"github.com/adrianliechti/scout/webgl"
)

func open(t testing.TB) *driver {
	t.Helper()
	d, err := New()
	if errors.Is(err, ErrUnavailable) {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	if d.Info().Software || d.Info().Name == "" {
		t.Fatalf("bad renderer: %+v", d.Info())
	}
	return d.(*driver)
}

func makeTexture(t testing.TB, d *driver, f webgl.Format, w, h, samples int) webgl.Surface {
	t.Helper()
	tex, err := d.NewTexture(webgl.TextureDesc{W: w, H: h, Format: f, Samples: samples, Target: true, Swizzle: webgl.NoSwizzle})
	if err != nil {
		t.Fatal(err)
	}
	return webgl.Surface{Texture: tex}
}

func TestFormats(t *testing.T) {
	d := open(t)
	t.Log(d.Info().Name)
	for f := webgl.R8; f <= webgl.Stencil8; f++ {
		t.Run(fmt.Sprint(f), func(t *testing.T) {
			a := makeTexture(t, d, f, 5, 3, 1)
			defer a.Texture.Free()
			info := f.Info()
			r := webgl.Rect{W: 5, H: 3}
			want := make([]byte, 15*info.Bytes)
			got := bytes.Repeat([]byte{255}, len(want))
			d.Read(a, r, got)
			if !bytes.Equal(got, want) {
				t.Fatalf("uninitialized texels: %x", got)
			}
			for i := range want {
				want[i] = byte(i*37 + 9)
			}
			for i := range 15 {
				p := want[i*info.Bytes:]
				switch f {
				case webgl.Depth24:
					p[3] = 0
				case webgl.Depth32F, webgl.Depth32FStencil8:
					binary.LittleEndian.PutUint32(p, math.Float32bits(float32(i)/16))
					if info.Stencil {
						clear(p[5:8])
					}
				}
			}
			a.Texture.Write(0, webgl.Box{W: 5, H: 3, D: 1}, want)
			b := makeTexture(t, d, f, 6, 6, 1)
			defer b.Texture.Free()
			d.Copy(b, 1, 2, a, r)
			d.Flush()
			d.Read(b, webgl.Rect{X: 1, Y: 2, W: 5, H: 3}, got)
			if !bytes.Equal(want, got) {
				t.Errorf("round trip got %x, want %x", got, want)
			}
		})
	}
}

func TestClearAndBlit(t *testing.T) {
	d := open(t)
	for _, samples := range []int{1, 4} {
		a := makeTexture(t, d, webgl.RGBA8, 4, 3, samples)
		b := makeTexture(t, d, webgl.RGBA8, 4, 3, 1)
		from := &webgl.Target{W: 4, H: 3, Colors: []webgl.Surface{a}}
		to := &webgl.Target{W: 4, H: 3, Colors: []webgl.Surface{b}}
		r := webgl.Rect{W: 4, H: 3}
		k := webgl.Clear{Target: from, Scissor: r, Color: []bool{true}, Write: allChannels, Value: [4]uint32{math.Float32bits(1), 0, 0, math.Float32bits(1)}}
		d.Clear(&k)
		k.Scissor = webgl.Rect{X: 1, Y: 1, W: 2, H: 1}
		k.Value = [4]uint32{0, math.Float32bits(1), 0, 0}
		k.Write = [4]bool{false, true, true, false}
		d.Clear(&k)
		d.Blit(&webgl.Blit{From: from, To: to, Src: r, Dst: r, Scissor: r, Color: true})
		got := make([]byte, 4*12)
		d.Read(b, r, got)
		want := bytes.Repeat([]byte{255, 0, 0, 255}, 12)
		want[4*5+1], want[4*6+1] = 255, 255
		if !bytes.Equal(got, want) {
			t.Errorf("%d samples: got %x, want %x", samples, got, want)
		}
		c := makeTexture(t, d, webgl.RGBA8, 8, 6, 1)
		target := &webgl.Target{W: 8, H: 6, Colors: []webgl.Surface{c}}
		dst := webgl.Rect{W: 8, H: 6}
		for _, linear := range []bool{false, true} {
			d.Blit(&webgl.Blit{From: to, To: target, Src: webgl.Rect{X: 4, W: -4, H: 3}, Dst: dst, Scissor: dst, Color: true, Linear: linear})
			d.Read(c, webgl.Rect{X: 2, Y: 2, W: 1, H: 1}, got)
			green := byte(255)
			if linear {
				green = 143
			}
			if [4]byte(got) != [4]byte{255, green, 0, 255} {
				t.Errorf("scaled (linear %v) got %v", linear, got[:4])
			}
		}
	}
}

func TestDepthStencil(t *testing.T) {
	d := open(t)
	a := makeTexture(t, d, webgl.Depth24Stencil8, 4, 4, 1)
	b := makeTexture(t, d, webgl.Depth24Stencil8, 4, 4, 1)
	from := &webgl.Target{W: 4, H: 4, Depth: a, Stencil: a}
	to := &webgl.Target{W: 4, H: 4, Depth: b, Stencil: b}
	r := webgl.Rect{W: 4, H: 4}
	k := webgl.Clear{Target: from, Scissor: r, Depth: true, DepthValue: 1, Stencil: true, StencilValue: 0xaf, StencilMask: 0xff}
	d.Clear(&k)
	k.Scissor = webgl.Rect{W: 2, H: 2}
	k.StencilMask, k.StencilValue, k.DepthValue = 0xf, 5, 0
	d.Clear(&k)
	d.Blit(&webgl.Blit{From: from, To: to, Src: r, Dst: webgl.Rect{X: 4, Y: 4, W: -4, H: -4}, Scissor: r, Depth: true, Stencil: true})
	got := make([]byte, 64)
	d.Read(b, r, got)
	if !bytes.Equal(got[:4], []byte{0xaf, 255, 255, 255}) || !bytes.Equal(got[60:], []byte{0xa5, 0, 0, 0}) {
		t.Fatalf("depth and stencil: %x", got)
	}
}

// Nonzero base levels require a texture view. Exercise face/layer/slice
// addressing on upload, mip generation, sampling and a scaled blit.
func TestTextureViews(t *testing.T) {
	d := open(t)
	for _, tc := range []struct {
		kind           webgl.Kind
		sampler, coord string
		layers, layer  int
	}{
		{webgl.Texture2D, "sampler2D", "vec2(0.5)", 1, 0},
		{webgl.TextureCube, "samplerCube", "vec3(0.,0.,-1.)", 6, 5},
		{webgl.Texture2DArray, "sampler2DArray", "vec3(0.5,0.5,2.)", 3, 2},
		{webgl.Texture3D, "sampler3D", "vec3(0.5,0.5,0.75)", 4, 1},
	} {
		t.Run(tc.sampler, func(t *testing.T) {
			desc := webgl.TextureDesc{Kind: tc.kind, W: 4, H: 4, D: tc.layers, Levels: 3, Samples: 1, Swizzle: [4]uint8{2, 0, webgl.SwizzleZero, webgl.SwizzleOne}, Format: webgl.RGBA8}
			if tc.kind == webgl.TextureCube {
				desc.D = 1
			}
			tex, err := d.NewTexture(desc)
			if err != nil {
				t.Fatal(err)
			}
			defer tex.Free()
			src := webgl.Surface{Texture: tex, Level: 1, Layer: tc.layer}
			rgba := [4]byte{64, 128, 192, 255}
			tex.Write(1, webgl.Box{Z: tc.layer, W: 2, H: 2, D: 1}, bytes.Repeat(rgba[:], 4))
			d.Mipmaps(tex, 1, 2)
			pixel(t, d, src, 1, 1, rgba)
			mip := webgl.Surface{Texture: tex, Level: 2, Layer: tc.layer}
			want := rgba
			if tc.kind == webgl.Texture3D {
				mip.Layer = 0
				want = [4]byte{32, 64, 96, 128}
			}
			pixel(t, d, mip, 0, 0, want)
			dst := canvas(t, d, 4, 4)
			p := link(t, d, triangle, "uniform highp "+tc.sampler+" s;out vec4 color;void main(){color=textureLod(s,"+tc.coord+",0.);}")
			c := draw(t, d, p, dst)
			c.Textures[0] = webgl.TextureUse{Texture: tex, Sampler: webgl.SamplerState{BaseLevel: 1, MaxLevel: 2, MaxLod: 10, Mip: webgl.NearestMip}}
			d.Draw(c)
			pixel(t, d, dst.Colors[0], 0, 0, [4]byte{192, 64, 0, 255})
			from := &webgl.Target{W: 2, H: 2, Colors: []webgl.Surface{src}}
			d.Blit(&webgl.Blit{From: from, To: dst, Src: webgl.Rect{W: 2, H: 2}, Dst: c.Viewport, Scissor: c.Viewport, Color: true, Linear: true})
			pixel(t, d, dst.Colors[0], 3, 3, rgba)
		})
	}
}

// TestReadLater has other goroutines wait for what was drawn, while more is.
func TestReadLater(t *testing.T) {
	d := open(t)
	a := makeTexture(t, d, webgl.RGBA8, 300, 200, 1)
	r := webgl.Rect{W: 300, H: 200}
	fill := func(n int) []byte { return bytes.Repeat([]byte{byte(n), byte(n >> 8), 7, 255}, 300*200) }
	const n = 50
	errs := make(chan error, n)
	for i := range n {
		a.Texture.Write(0, webgl.Box{W: 300, H: 200, D: 1}, fill(i))
		wait := d.ReadLater(a, r)
		if wait == nil {
			t.Fatal("ReadLater can't read colors")
		}
		go func() {
			err := wait(func(pix []byte) {
				if !bytes.Equal(pix, fill(i)) {
					errs <- fmt.Errorf("read %d: other pixels, the first are %v", i, pix[:4])
				} else {
					errs <- nil
				}
			})
			if err != nil {
				errs <- err
			}
		}()
	}
	for range n {
		if err := <-errs; err != nil {
			t.Error(err)
		}
	}
	got := make([]byte, 4*300*200)
	if d.Read(a, r, got); !bytes.Equal(got, fill(n-1)) {
		t.Error("Read after ReadLater has other pixels")
	}
	if ms := makeTexture(t, d, webgl.RGBA8, 4, 4, 4); d.ReadLater(ms, webgl.Rect{W: 4, H: 4}) != nil {
		t.Error("ReadLater of samples")
	}
	if z := makeTexture(t, d, webgl.Depth24, 4, 4, 1); d.ReadLater(z, webgl.Rect{W: 4, H: 4}) != nil {
		t.Error("ReadLater of depths")
	}
	// One that ends after the driver is closed.
	d2, err := New()
	if err != nil {
		t.Fatal(err)
	}
	b := makeTexture(t, d2.(*driver), webgl.RGBA8, 300, 200, 1)
	b.Texture.Write(0, webgl.Box{W: 300, H: 200, D: 1}, fill(9))
	wait := d2.(*driver).ReadLater(b, r)
	d2.Close()
	if err := wait(func(pix []byte) {
		if !bytes.Equal(pix, fill(9)) {
			t.Error("other pixels after Close")
		}
	}); err != nil {
		t.Error(err)
	}
}
