package browser

import (
	"encoding/base64"
	"image"
	"image/color"
	"net/http"
	"testing"
)

// Blick's player uses CSS backgrounds on inline SVGs. Each URL points
// at a different <view> of one file, including when a control changes.
func TestSVGViewBackground(t *testing.T) {
	const sprite = `<svg xmlns="http://www.w3.org/2000/svg" width="30" height="20" viewBox="0 0 30 20">
		<view id="play" viewBox="0 0 10 10"/><view id="mute+sound" viewBox="20 10 10 10"/>
		<rect width="10" height="10" fill="red"/>
		<svg x="20" y="10" width="10" height="10" viewBox="0 0 10 10"><rect width="10" height="10" fill="blue"/></svg>
	</svg>`
	b := New(Options{Transport: siteFunc(func(r *http.Request) *http.Response {
		return siteResponse(r, 200, "image/svg+xml", []byte(sprite))
	})})
	t.Cleanup(b.Close)
	p := b.NewPage()
	p.SetViewport(80, 40)
	loadHTML(t, p, `<!doctype html><style>
		body { margin:0; display:flex }
		svg { width:32px; height:32px; background-size:32px 32px; background-repeat:no-repeat }
		</style>
		<svg id="first" viewBox="0 0 240 240" style="background-image:url(https://test.example/player.svg#play)"></svg>
		<svg viewBox="0 0 240 240" style="background-image:url(https://test.example/player.svg#%6Dute+sound)"></svg>`)
	red, blue := color.RGBA{R: 255, A: 255}, color.RGBA{B: 255, A: 255}
	cp, window := p.NewCompositor(nil), newTestWindow(t)
	check := func(first color.RGBA) {
		t.Helper()
		shot, err := p.ScreenshotImage(t.Context(), ScreenshotOptions{Scale: 1})
		if err != nil {
			t.Fatal(err)
		}
		frame, err := cp.Frame(CompositeOptions{Live: true, Scale: 1})
		if err != nil {
			t.Fatal(err)
		}
		window.apply(frame)
		for mode, im := range map[string]*image.RGBA{"screenshot": shot, "tiles": window.compose(0, 0)} {
			for i, want := range []color.RGBA{first, blue} {
				for _, xy := range []int{2, 16, 29} {
					if got := im.RGBAAt(i*32+xy, xy); got != want {
						t.Errorf("%s icon %d at %d: got %v, want %v", mode, i, xy, got, want)
					}
				}
			}
		}
	}
	check(red)
	eval(t, p, `first.style.backgroundImage = "url(https://test.example/player.svg#mute+sound)"`)
	check(blue)
	eval(t, p, `first.style.backgroundImage = "url(https://test.example/player.svg#play)"`)
	check(red)
}

// A view supplies the aspect ratio if the file omits a dimension. The
// fragment must stay out of the base64 payload and reach drawImage too.
func TestSVGViewImage(t *testing.T) {
	_, p := newTestPage(t)
	const data = `<svg xmlns="http://www.w3.org/2000/svg" width="40" viewBox="0 0 40 20">
		<view id="red" viewBox="0 0 20 20"/><view id="blue" viewBox="20 0 20 20"/>
		<rect width="20" height="20" fill="red"/><rect x="20" width="20" height="20" fill="blue"/>
	</svg>`
	encoded := base64.StdEncoding.EncodeToString([]byte(data))
	loadHTML(t, p, `<!doctype html><img id="pic" src="data:image/svg+xml;base64,`+encoded+`#blue"><canvas id="cv" width="40" height="40"></canvas>`)
	if got := eval(t, p, `[pic.naturalWidth,pic.naturalHeight,pic.width,pic.height].join()`); got != "40,40,40,40" {
		t.Errorf("image dimensions: %s", got)
	}
	if got := eval(t, p, `const ctx = cv.getContext('2d'); ctx.drawImage(pic,0,0); [...ctx.getImageData(3,3,1,1).data].join()`); got != "0,0,255,255" {
		t.Errorf("canvas pixel: %s", got)
	}
	// Two views of a blob have the very same backing bytes. A canvas
	// must cache each view separately.
	got := evalAsync(t, p, `const url = URL.createObjectURL(new Blob([atob('`+encoded+`')], {type:'image/svg+xml'}));
		const colors = [];
		for (const id of ['red', 'blue', 'red']) {
			const img = new Image();
			img.src = url + '#' + id;
			await img.decode();
			ctx.drawImage(img, 0, 0);
			colors.push(ctx.getImageData(3, 3, 1, 1).data[0]);
		}
		URL.revokeObjectURL(url); colors.join()`)
	if got != "255,0,255" {
		t.Errorf("canvas red channels across views of one blob: %s", got)
	}
}
