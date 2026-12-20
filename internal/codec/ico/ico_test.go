package ico

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"
)

func icon(items ...entry) []byte {
	data := make([]byte, 6+16*len(items))
	data[2] = 1
	le.PutUint16(data[4:], uint16(len(items)))
	for i, e := range items {
		d := data[6+16*i:]
		d[0], d[1], d[4], d[6] = byte(e.w), byte(e.h), 1, byte(e.bits)
		le.PutUint32(d[8:], uint32(len(e.data)))
		le.PutUint32(d[12:], uint32(len(data)))
		data = append(data, e.data...)
	}
	return data
}
func pngEntry(t testing.TB, size int) entry {
	var buf bytes.Buffer
	im := image.NewNRGBA(image.Rect(0, 0, size, size))
	im.SetNRGBA(0, 0, color.NRGBA{R: 255, A: 255})
	if err := png.Encode(&buf, im); err != nil {
		t.Fatal(err)
	}
	return entry{w: size, h: size, bits: 32, data: buf.Bytes()}
}
func dib(bits int, pixels ...byte) entry {
	header := make([]byte, 40)
	header[0], header[4], header[8], header[12], header[14] = 40, 2, 4, 1, byte(bits)
	return entry{w: 2, h: 2, bits: bits, data: append(header, pixels...)}
}
func TestIconSizes(t *testing.T) {
	data := icon(pngEntry(t, 16), pngEntry(t, 256), pngEntry(t, 32))
	cfg, err := DecodeConfig(data)
	if err != nil || cfg.Width != 256 || cfg.Height != 256 {
		t.Fatalf("config %v %v", cfg, err)
	}
	for target, want := range map[int]int{0: 256, 12: 16, 32: 32, 24: 32, 512: 256} {
		got, err := Decode(data, target)
		if err != nil || got.Bounds().Dx() != want {
			t.Errorf("size %d want %d got %v %v", target, want, got, err)
		}
	}
	le.PutUint32(data[6+16+12:], 0xffffffff)
	if got, err := Decode(data, 0); err != nil || got.Bounds().Dx() != 32 {
		t.Fatal("invalid entry hid a valid one")
	}
}
func TestIconBitmap(t *testing.T) {
	for _, tc := range []struct {
		name        string
		e           entry
		top, bottom color.NRGBA
	}{
		{"palette", dib(1, 0, 0, 255, 0, 255, 0, 0, 0, 128, 0, 0, 0, 0, 0, 0, 0, 128, 0, 0, 0, 0, 0, 0, 0), color.NRGBA{255, 0, 0, 255}, color.NRGBA{0, 0, 255, 0}},
		{"24bit", dib(24, 255, 0, 0, 0, 0, 0, 0, 0, 0, 0, 255, 0, 0, 0, 0, 0, 128, 0, 0, 0, 0, 0, 0, 0), color.NRGBA{255, 0, 0, 255}, color.NRGBA{0, 0, 255, 0}},
		{"alpha", dib(32, 255, 0, 0, 127, 0, 0, 0, 0, 0, 0, 255, 255, 0, 0, 0, 0, 128, 0, 0, 0, 0, 0, 0, 0), color.NRGBA{255, 0, 0, 255}, color.NRGBA{0, 0, 255, 127}},
		{"legacy", dib(32, 255, 0, 0, 0, 0, 0, 0, 0, 0, 0, 255, 0, 0, 0, 0, 0, 128, 0, 0, 0, 0, 0, 0, 0), color.NRGBA{255, 0, 0, 255}, color.NRGBA{0, 0, 255, 0}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := icon(tc.e)
			got, err := Decode(data, 0)
			if err != nil {
				t.Fatal(err)
			}
			if got.At(0, 0) != tc.top || got.At(0, 1) != tc.bottom {
				t.Errorf("colors %v %v", got.At(0, 0), got.At(0, 1))
			}
			if _, err := Decode(data[:len(data)-1], 0); err == nil {
				t.Error("accepted truncated image")
			}
		})
	}
}
func FuzzIcon(f *testing.F) {
	f.Add(icon(dib(32, make([]byte, 24)...)))
	f.Add(icon(pngEntry(f, 16)))
	f.Fuzz(func(t *testing.T, data []byte) {
		if m, err := Decode(data, 32); err == nil && (m.Bounds().Dx() > 256 || m.Bounds().Dy() > 256) {
			t.Fatal("invalid icon size")
		}
	})
}
