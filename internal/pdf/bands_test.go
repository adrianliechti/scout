package pdf

import (
	"image/color"
	"sync"
	"testing"
)

func TestPDFScanStrips(t *testing.T) {
	// A small stand-in for an exported web page. Every row depends on
	// the row above it, including at the beginning of a new strip.
	const w, h = 24, 4099
	data := make([]byte, (3*w+1)*h)
	for y := range h {
		row := data[y*(3*w+1):]
		row[0] = 2
		for x := range w {
			row[1+x*3] = byte(y/1024 + 1)
			row[2+x*3] = 1
			row[3+x*3] = 2
		}
	}
	in := interpreter{decoder: &decoder{file: &file{ctx: t.Context()}}}
	cache := new(imageCache)
	img := &Image{w: w, h: h, bits: 8, components: 3, src: stream{raw: deflate(t, data)}, cache: cache}
	opts := dict{"Predictor": int64(15), "Columns": int64(w), "Colors": int64(3)}
	if !in.splitImage(img, array{name("FlateDecode")}, array{opts}) {
		t.Fatal("failed to split image")
	}
	parts := img.bands.parts
	if len(parts) != 5 || parts[4].h != 3 {
		t.Fatalf("strip count: %d", len(parts))
	}
	check := func(i int) {
		part := parts[i]
		im := part.Raster(color.NRGBA{})
		if im == nil {
			t.Errorf("strip %d failed", i)
			return
		}
		last := part.h - 1
		want := color.RGBA{byte((last + 1) * (i + 1)), byte(last + 1), byte(2 * (last + 1)), 255}
		if got := im.RGBAAt(w-1, last); got != want {
			t.Errorf("strip %d: got %v, want %v", i, got, want)
		}
	}
	check(0)
	if cache.scan == nil || cache.scan.next != 1 || parts[1].pixels != nil {
		t.Fatal("decoded outside the first strip")
	}
	var wg sync.WaitGroup
	for _, i := range []int{2, 1, 4, 0, 3, 4} {
		wg.Go(func() { check(i) })
	}
	wg.Wait()
	if cache.scan != nil {
		t.Error("decoder retained after final row")
	}
	cache.remove(parts[0])
	check(0)
	check(4)
	if cache.bytes != 4*w*h {
		t.Errorf("cached %d bytes", cache.bytes)
	}
}

func TestPDFUncompressedStripJump(t *testing.T) {
	const w, h = 8, 2050
	in := interpreter{decoder: &decoder{file: &file{ctx: t.Context()}}}
	data := make([]byte, w*h)
	data[len(data)-1] = 173
	cache := new(imageCache)
	im := &Image{w: w, h: h, bits: 8, components: 1, src: stream{raw: data}, cache: cache}
	if !in.splitImage(im, nil, nil) {
		t.Fatal("uncompressed strips unavailable")
	}
	last := im.bands.parts[2].Raster(color.NRGBA{})
	if last == nil || last.RGBAAt(w-1, 1) != (color.RGBA{173, 173, 173, 255}) || cache.bytes != 4*w*2 {
		t.Fatal("direct jump did not isolate the last strip")
	}
}
