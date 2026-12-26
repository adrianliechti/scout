package browser

import (
	"context"
	"encoding/base64"
	"image"
	"image/color"
	"testing"
	"time"

	"github.com/adrianliechti/scout/js"
	"github.com/adrianliechti/scout/paint"
)

// Measure one frame from JavaScript through the canvas backing store.
// Repaint changes the paint only, moving changes every path as well.
func BenchmarkCanvasAnimation(b *testing.B) {
	const page = `<!doctype html><canvas width="768" height="512"></canvas><script>
		const g = document.querySelector("canvas").getContext("2d");
		g.fillRect(0, 0, 128, 128);
		let frame = 0;
		function curves(dy) {
			g.clearRect(0, 0, 768, 512);
			g.strokeStyle = ++frame % 2 ? "#267890" : "#5a307e";
			for (let i = 0; i < 256; i++) {
				const x = i % 16 * 48, y = Math.floor(i / 16) * 32 + 16;
				g.beginPath();
				g.moveTo(x, y);
				g.bezierCurveTo(x + 8, y - dy, x + 40, y + dy, x + 48, y);
				g.stroke();
			}
		}
		function repaint() { curves(12); }
		function moving() { curves(12 + 8 * Math.sin(frame / 10)); }
		function pixels() {
			const im = g.getImageData(0, 0, 128, 128);
			for (let i = 0; i < im.data.length; i += 4)
				im.data[i] = 255 - im.data[i];
			g.putImageData(im, 0, 0);
		}
	</script>`
	for _, name := range []string{"repaint", "moving", "pixels"} {
		b.Run(name, func(b *testing.B) {
			br := New(Options{})
			defer br.Close()
			p := br.NewPage()
			if err := p.SetContent(b.Context(), page); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			if err := p.Do(func(c *Context) {
				fn, err := c.Evaluate(name)
				if err != nil {
					b.Error(err)
					return
				}
				draw := fn.Object().Call
				// Warm up the JS function and repeated stroke cache.
				for range 3 {
					if _, err := c.Call(draw, js.Undefined); err != nil {
						b.Error(err)
						return
					}
				}
				for b.Loop() {
					if _, err := c.Call(draw, js.Undefined); err != nil {
						b.Error(err)
						return
					}
				}
			}); err != nil {
				b.Fatal(err)
			}
		})
	}
}

func TestCanvasImageDataPixels(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, `<!doctype html><canvas id="c" width="3" height="2"></canvas>`)
	for _, tc := range []struct{ src, want string }{
		{`const g=c.getContext('2d'), data=new Uint8ClampedArray([
			1,2,3,255, 255,0,0,255, 0,255,0,128, 5,6,7,0]);
		 const im=new ImageData(data,4,1);
		 g.putImageData(im,-1,1);
		 const snap=g.getImageData(-1,1,4,1);
		 [im.data===data,snap.width,snap.height,snap.data.join()].join('|')`,
			"true|4|1|0,0,0,0,255,0,0,255,0,255,0,128,0,0,0,0"},
		{`const copied=structuredClone(snap);
		 snap.data.fill(0);
		 [copied.data[4],g.getImageData(0,1,1,1).data[0],copied.colorSpace,copied.pixelFormat].join()`,
			"255,255,srgb,rgba-unorm8"},
		{`g.putImageData(im,0,0,3,1,-2,-1);
		 g.getImageData(0,0,3,1).data.join()`, "0,0,0,0,255,0,0,255,0,255,0,128"},
		{`const opaque=document.createElement('canvas').getContext('2d',{alpha:false});
		 opaque.putImageData(im,0,0); opaque.getImageData(2,0,2,1).data.join()`, "0,255,0,255,5,6,7,255"},
		{`const log=[], number=n=>({valueOf(){log.push(n);return n}});
		 try {g.putImageData(im,NaN,number(1),number(2),number(3),number(4),number(5))} catch(e){log.push(e.name)}
		 log.join()`, "1,2,3,4,5,TypeError"},
		{`try {Object.getOwnPropertyDescriptor(ImageData.prototype,'data').get.call({})} catch(e){e.name}`, "TypeError"},
	} {
		if got := eval(t, p, tc.src); got != tc.want {
			t.Fatalf("%s: got %q, want %q", tc.src, got, tc.want)
		}
	}
}

func TestCanvasDrawsBlobImage(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	tile := image.NewRGBA(image.Rect(0, 0, 2, 1))
	red, blue := color.RGBA{R: 255, A: 255}, color.RGBA{B: 255, A: 255}
	tile.SetRGBA(0, 0, red)
	tile.SetRGBA(1, 0, blue)
	data, err := paint.EncodeBytes(tile, "png", 0)
	if err != nil {
		t.Fatal(err)
	}
	content := `<body style="margin:0"><canvas id="surface" width="10" height="4"></canvas><script>
		const bitmap = new Image(), canvas = document.querySelector("canvas"), g = canvas.getContext("2d");
		const bytes = Uint8Array.from(atob("` + base64.StdEncoding.EncodeToString(data) + `"), c => c.charCodeAt(0));
		bitmap.onload = () => {
			URL.revokeObjectURL(bitmap.src);
			document.title = bitmap.naturalWidth + "x" + bitmap.naturalHeight;
			g.imageSmoothingEnabled = false;
			g.drawImage(bitmap, 0, 0);
			g.translate(1, 0);
			g.drawImage(bitmap, 1, 0, 1, 1, 2, 0, 4, 3);
			g.clearRect(3, 0, 1, 1);
			g.resetTransform();
			g.drawImage(canvas, 0, 0, 2, 1, 1, 3, 2, 1);
		};
		bitmap.src = URL.createObjectURL(new Blob([bytes], {type:"image/png"}));
	</script>`
	if err := p.SetContent(ctx, content); err != nil {
		t.Fatal(err)
	}
	if got := eval(t, p, `document.title`); got != "2x1" {
		t.Fatalf("loaded blob dimensions = %q, want 2x1", got)
	}
	screenshot := func() *image.RGBA {
		t.Helper()
		img, err := p.ScreenshotImage(ctx, ScreenshotOptions{Selector: "#surface"})
		if err != nil {
			t.Fatal(err)
		}
		return img
	}
	img := screenshot()
	white := color.RGBA{R: 255, G: 255, B: 255, A: 255}
	for pos, want := range map[image.Point]color.RGBA{
		{0, 0}: red, {1, 0}: blue, {3, 0}: blue, {4, 0}: white,
		{4, 1}: blue, {6, 2}: blue, {7, 2}: white, {1, 3}: red, {2, 3}: blue,
	} {
		if got := img.RGBAAt(pos.X, pos.Y); got != want {
			t.Errorf("pixel %v = %v, want %v", pos, got, want)
		}
	}
	eval(t, p, `canvas.setAttribute("width", canvas.width)`)
	if got := screenshot().RGBAAt(0, 0); got != white {
		t.Errorf("pixel after resetting canvas width = %v, want %v", got, white)
	}
}
