package animation

import (
	"bytes"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"testing"
	"time"
)

var red = color.RGBA{255, 0, 0, 255}
var blue = color.RGBA{0, 0, 255, 255}

func gifData(t testing.TB) []byte {
	var buf bytes.Buffer
	pal := color.Palette{red, blue}
	frame := func(x, w int, index uint8) *image.Paletted {
		im := image.NewPaletted(image.Rect(x, 0, x+w, 1), pal)
		for i := range im.Pix {
			im.Pix[i] = index
		}
		return im
	}
	err := gif.EncodeAll(&buf, &gif.GIF{
		Image:    []*image.Paletted{frame(0, 2, 0), frame(0, 1, 1), frame(1, 1, 1), frame(0, 1, 0)},
		Disposal: []byte{0, gif.DisposalPrevious, gif.DisposalBackground, 0},
		Delay:    []int{0, 5, 5, 10}, LoopCount: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestGIF(t *testing.T) {
	a := decode(t, gifData(t))
	for _, tc := range []struct {
		ms          int
		left, right color.RGBA
	}{
		{99, red, red}, {100, blue, red}, {150, red, blue}, {200, red, color.RGBA{}},
		{300, red, red}, {400, blue, red}, {600, red, color.RGBA{}},
	} {
		im, _ := a.Frame(time.Duration(tc.ms) * time.Millisecond)
		if im.RGBAAt(0, 0) != tc.left || im.RGBAAt(1, 0) != tc.right {
			t.Errorf("at %d ms got %v", tc.ms, im.Pix)
		}
	}
}

func pngData(t testing.TB, separate bool) []byte {
	pixel := func(w int, c color.NRGBA) []byte {
		m := image.NewNRGBA(image.Rect(0, 0, w, 1))
		for i := range w {
			m.SetNRGBA(i, 0, c)
		}
		var b bytes.Buffer
		if err := png.Encode(&b, m); err != nil {
			t.Fatal(err)
		}
		data := b.Bytes()
		return data[41 : 41+be.Uint32(data[33:])]
	}
	control := func(seq, x, w uint32, blend byte) []byte {
		var d []byte
		for _, v := range []uint32{seq, w, 1, x, 0} {
			d = be.AppendUint32(d, v)
		}
		return append(d, 0, 5, 0, 0, 0, blend) // 5/100 seconds
	}
	hdr := []byte{0, 0, 0, 2, 0, 0, 0, 1, 8, 6, 0, 0, 0}
	data := pngChunk([]byte(pngMagic), "IHDR", hdr)
	data = pngChunk(data, "acTL", []byte{0, 0, 0, 2, 0, 0, 0, 0})
	if separate {
		data = pngChunk(data, "IDAT", pixel(2, color.NRGBA{0, 255, 0, 128}))
	}
	data = pngChunk(data, "fcTL", control(0, 0, 2, 0))
	seq := uint32(1)
	first := pixel(2, color.NRGBA{255, 0, 0, 128})
	if separate {
		data = pngChunk(data, "fdAT", append(be.AppendUint32(nil, seq), first...))
		seq++
	} else {
		data = pngChunk(data, "IDAT", first)
	}
	data = pngChunk(data, "fcTL", control(seq, 1, 1, 1))
	second := pixel(1, color.NRGBA{0, 0, 255, 128})
	data = pngChunk(data, "fdAT", append(be.AppendUint32(nil, seq+1), second...))
	return pngChunk(data, "IEND", nil)
}

func TestAPNG(t *testing.T) {
	for _, separate := range []bool{false, true} {
		data := pngData(t, separate)
		a := decode(t, data)
		first, _ := a.Frame(100 * time.Millisecond)
		next, _ := a.Frame(50 * time.Millisecond)
		if c := first.RGBAAt(1, 0); c.R != 128 || c.A != 128 || c.G != 0 {
			t.Errorf("first %v", c)
		}
		if c := next.RGBAAt(1, 0); c.R < 63 || c.R > 64 || c.B != 128 || c.A < 191 || c.A > 192 || next.RGBAAt(0, 0) != first.RGBAAt(0, 0) {
			t.Errorf("over %v", c)
		}
		data[len(data)-1] ^= 1
		if _, err := Decode(data); err == nil {
			t.Error("accepted bad CRC")
		}
	}
}

// A palette and its transparency may follow the first frame control.
// They apply to that frame and are inherited by all later frames.
func TestAPNGLatePalette(t *testing.T) {
	im := image.NewPaletted(image.Rect(0, 0, 2, 1), color.Palette{red, color.Transparent})
	im.Pix[1] = 1
	var buf bytes.Buffer
	if err := png.Encode(&buf, im); err != nil {
		t.Fatal(err)
	}
	p := buf.Bytes()
	data := pngChunk(bytes.Clone(p[:33]), "acTL", []byte{0, 0, 0, 2, 0, 0, 0, 0})
	control := make([]byte, 26)
	control[7], control[11] = 2, 1
	data = pngChunk(data, "fcTL", control)
	data = append(data, p[33:len(p)-12]...) // PLTE, tRNS and IDAT
	control[3] = 1
	data = pngChunk(data, "fcTL", control)
	i := bytes.Index(p, []byte("IDAT"))
	idat := p[i+4:][:be.Uint32(p[i-4:])]
	data = pngChunk(data, "fdAT", append(be.AppendUint32(nil, 2), idat...))
	a := decode(t, pngChunk(data, "IEND", nil))
	for i, frame := range a.frames {
		if frame.RGBAAt(0, 0) != red || frame.RGBAAt(1, 0).A != 0 {
			t.Errorf("frame %d lost its palette or transparency", i)
		}
	}
}

// One VP8L pixel with five simple, single-symbol Huffman codes.
func webpData() []byte {
	chunk := func(kind string, v []byte) []byte {
		c := append(le.AppendUint32([]byte(kind), uint32(len(v))), v...)
		if len(v)%2 != 0 {
			c = append(c, 0)
		}
		return c
	}
	frame := func(x int, c color.RGBA, flags byte) []byte {
		var bits uint64
		pos := 3 // no transforms, color cache or meta Huffman codes
		for _, v := range []byte{c.G, c.R, c.B, c.A, 0} {
			bits |= (5 + uint64(v)<<3) << pos
			pos += 11
		}
		payload := le.AppendUint64([]byte{0x2f, 0, 0, 0, 0x10}, uint64(bits))
		frame := make([]byte, 16)
		frame[0], frame[12], frame[15] = byte(x/2), 70, flags
		return chunk("ANMF", append(frame, chunk("VP8L", payload)...))
	}
	data := append([]byte("RIFF....WEBP"), chunk("VP8X", []byte{18, 0, 0, 0, 2, 0, 0, 0, 0, 0})...)
	data = append(data, chunk("ANIM", []byte{0, 0, 0, 0, 1, 0})...)
	data = append(data, frame(0, red, 1)...)
	data = append(data, frame(2, blue, 0)...)
	data = append(data, frame(2, color.RGBA{}, 2)...)
	le.PutUint32(data[4:], uint32(len(data)-8))
	return data
}

func TestWebP(t *testing.T) {
	a := decode(t, webpData())
	first, _ := a.Frame(0)
	second, _ := a.Frame(70 * time.Millisecond)
	last, _ := a.Frame(time.Second)
	if first.RGBAAt(0, 0) != red || second.RGBAAt(0, 0).A != 0 || second.RGBAAt(2, 0) != blue || last.RGBAAt(2, 0).A != 0 {
		t.Fatalf("frames %v %v %v", first.Pix, second.Pix, last.Pix)
	}
}

func decode(t *testing.T, data []byte) *Image {
	t.Helper()
	im, err := Decode(data)
	if err != nil {
		t.Fatal(err)
	}
	a, ok := im.(*Image)
	if !ok {
		t.Fatalf("got %T", im)
	}
	return a
}

func FuzzDecode(f *testing.F) {
	f.Add(gifData(f))
	f.Add(pngData(f, true))
	f.Add(webpData())
	f.Fuzz(func(t *testing.T, data []byte) {
		im, err := Decode(data)
		if a, ok := im.(*Image); ok && err == nil {
			if frame, _ := a.Frame(time.Hour); frame.Bounds() != a.Bounds() {
				t.Fatal("wrong frame size")
			}
		}
	})
}
