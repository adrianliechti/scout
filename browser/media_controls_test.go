package browser

import (
	"context"
	"image"
	"math"
	"strconv"
	"testing"
	"time"

	"github.com/adrianliechti/scout/layout"
	"github.com/adrianliechti/scout/paint"
)

// controlsPage loads a video and an audio element with controls, the
// video at (0, 0), 320 × 180, the audio below it.
func controlsPage(t *testing.T, p *Page, base string) {
	t.Helper()
	loadHTML(t, p, mediaLog+`<body style="margin:0">
<video id=v controls src="`+base+`/av.mp4" style="display:block;width:320px;height:180px"></video>
<audio id=a controls src="`+base+`/audio.m4a" style="display:block"></audio></body>`)
	waitFor(t, p, `log.includes('v:canplaythrough') && log.includes('a:canplaythrough')`, "true")
}

// center returns the middle of a part of the controls, in the viewport.
func center(r layout.Rect, ox, oy float64) (float64, float64) {
	return ox + r.X + r.W/2, oy + r.Y + r.H/2
}

// click clicks at (x, y), as the user does.
func click(t *testing.T, p *Page, x, y float64) {
	t.Helper()
	if err := p.Do(func(c *Context) {
		m := MouseInit{X: x, Y: y, Button: 0, Buttons: 1, ClickCount: 1}
		c.MouseEvent("mouseMoved", MouseInit{X: x, Y: y})
		c.MouseEvent("mousePressed", m)
		m.Buttons = 0
		c.MouseEvent("mouseReleased", m)
	}); err != nil {
		t.Fatal(err)
	}
}

// clickPart clicks the middle of a part of the controls at (ox, oy).
func clickPart(t *testing.T, p *Page, r layout.Rect, ox, oy float64) {
	t.Helper()
	x, y := center(r, ox, oy)
	click(t, p, x, y)
}

func screenshot(t *testing.T, p *Page) *image.RGBA {
	t.Helper()
	img, err := p.ScreenshotImage(context.Background(), ScreenshotOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return img
}

func TestMediaControlsPaint(t *testing.T) {
	ms := newMediaServer(t)
	p := newMediaPage(t)
	controlsPage(t, p, ms.URL)
	img := screenshot(t, p)
	parts := paint.MediaControlsLayout(320, 180, false, false)
	// the video's bar: dark over the white page, a white play button
	if c := img.RGBAAt(2, 170); c.R > 180 || c.R < 60 {
		t.Errorf("the bar at (2, 170): %v", c)
	}
	x, y := center(parts.Play, 0, 0)
	if c := img.RGBAAt(int(x)-2, int(y)); c.R < 230 || c.G < 230 {
		t.Errorf("the play button at (%v, %v): %v", x, y, c)
	}
	if c := img.RGBAAt(160, 60); c.R < 250 {
		t.Errorf("the video above its bar is covered: %v", c)
	}
	// the audio's: a light grey pill, a dark play button
	ax, ay := center(paint.MediaControlsLayout(300, 54, true, false).Play, 0, 180)
	if c := img.RGBAAt(150, 180+8); c.R != 0xf1 || c.G != 0xf3 { // (above the timeline)
		t.Errorf("the audio's bar: %v", c)
	}
	if c := img.RGBAAt(int(ax)-2, int(ay)); c.R > 80 {
		t.Errorf("the audio's play button: %v", c)
	}
	// playing, a video's controls hide (an audio's stay)
	eval(t, p, `v.play(); a.play(); 0`)
	waitFor(t, p, `v.paused || a.paused`, "false")
	if err := p.Do(func(c *Context) {
		if c.mediaControls(c.byID("v")) != nil || c.mediaControls(c.byID("a")) == nil {
			t.Errorf("playing: the video's controls show, or the audio's don't")
		}
	}); err != nil {
		t.Fatal(err)
	}
}

func TestMediaControlsInput(t *testing.T) {
	defer func(d time.Duration) { controlsLinger = d }(controlsLinger)
	controlsLinger = 300 * time.Millisecond
	ms := newMediaServer(t)
	p := newMediaPage(t)
	controlsPage(t, p, ms.URL)
	parts := paint.MediaControlsLayout(320, 180, false, false)

	// the play button plays; the picture pauses
	clickPart(t, p, parts.Play, 0, 0)
	waitFor(t, p, `v.paused`, "false")
	click(t, p, 160, 60)
	waitFor(t, p, `v.paused`, "true")
	// the timeline seeks where it is clicked
	tl := parts.Timeline
	click(t, p, tl.X+tl.W*0.75, tl.Y+tl.H/2)
	waitFor(t, p, `log.includes('v:seeked')`, "true")
	if got := eval(t, p, `Math.abs(v.currentTime - 0.75 * v.duration) < 0.05 && v.paused`); got != "true" {
		t.Errorf("after a click at 75%% of the timeline: %s", eval(t, p, `v.currentTime`))
	}
	// the speaker mutes, and unmutes
	clickPart(t, p, parts.Mute, 0, 0)
	waitFor(t, p, `v.muted`, "true")
	clickPart(t, p, parts.Mute, 0, 0)
	waitFor(t, p, `v.muted`, "false")
	// dragging the timeline seeks as it goes
	if err := p.Do(func(c *Context) {
		y := tl.Y + tl.H/2
		c.MouseEvent("mousePressed", MouseInit{X: tl.X + tl.W*0.2, Y: y, Button: 0, Buttons: 1, ClickCount: 1})
		c.MouseEvent("mouseMoved", MouseInit{X: tl.X + tl.W*0.6, Y: y + 30, Buttons: 1})
	}); err != nil {
		t.Fatal(err)
	}
	if got, _ := strconv.ParseFloat(eval(t, p, `v.currentTime / v.duration`), 64); math.Abs(got-0.6) > 0.05 {
		t.Errorf("dragging to 60%%: %v", got)
	}
	if err := p.Do(func(c *Context) {
		c.MouseEvent("mouseReleased", MouseInit{X: tl.X + tl.W*0.6, Y: tl.Y + 30, Button: 0, ClickCount: 1})
		if c.scrubbing != nil {
			t.Errorf("still dragging after the release")
		}
	}); err != nil {
		t.Fatal(err)
	}

	// playing: the mouse over the video shows its controls a moment
	eval(t, p, `v.currentTime = 0; v.play(); 0`)
	waitFor(t, p, `v.paused`, "false")
	time.Sleep(controlsLinger + 100*time.Millisecond) // (the clicks' mouse was over it)
	shown := func() bool {
		var on bool
		_ = p.Do(func(c *Context) { on = c.mediaControls(c.byID("v")) != nil })
		return on
	}
	if shown() {
		t.Errorf("the controls show while it plays")
	}
	_ = p.Do(func(c *Context) { c.MouseEvent("mouseMoved", MouseInit{X: 100, Y: 50}) })
	if !shown() {
		t.Errorf("the mouse over the video doesn't show its controls")
	}
	time.Sleep(controlsLinger + 100*time.Millisecond)
	if shown() {
		t.Errorf("the controls stay after the mouse stopped")
	}
}

func TestTapMediaControls(t *testing.T) {
	ms := newMediaServer(t)
	p := newMediaPage(t)
	controlsPage(t, p, ms.URL)
	parts := paint.MediaControlsLayout(320, 180, false, false)
	eval(t, p, `v.loop=true; v.play(); 0`)
	waitFor(t, p, "v.paused", "false")
	// Tapping where a hidden control will appear only reveals the bar.
	for _, pos := range []layout.Rect{parts.Play, parts.Timeline, parts.Mute, parts.Fullscreen} {
		x, y := center(pos, 0, 0)
		if err := p.Do(func(c *Context) {
			m := c.media(c.byID("v"))
			m.hoverUntil = time.Time{}
			c.Tap(x, y)
			if !m.controlsShown() || m.paused || m.muted || m.seeking || c.fullscreenElement() != nil {
				t.Errorf("tap on hidden control at %.1f,%.1f did not just reveal the controls", x, y)
			}
		}); err != nil {
			t.Fatal(err)
		}
	}
	tapPage(t, p, 160, 70)
	expectEval(t, p, [][2]string{{"v.paused", "false"}})
	x, y := center(parts.Play, 0, 0)
	tapPage(t, p, x, y)
	expectEval(t, p, [][2]string{{"v.paused", "true"}})
	tapPage(t, p, 160, 70)
	expectEval(t, p, [][2]string{{"v.paused", "false"}})
}

// With a host, a video's controls are painted above its video layer.
func TestMediaControlsLayer(t *testing.T) {
	ms := newMediaServer(t)
	p, _ := newHostPage(t)
	loadHTML(t, p, `<body style="margin:0"><video id=v controls src="`+ms.URL+`/av.mp4" style="display:block;width:320px;height:180px"></video></body>`)
	waitFor(t, p, `v.readyState`, "4")
	comp := p.NewCompositor(nil)
	var f CompositorFrame
	for range 3 {
		g, err := comp.Frame(CompositeOptions{Scale: 1, Full: true})
		if err != nil {
			t.Fatal(err)
		}
		if g.LayersChanged {
			f = g
		}
	}
	var kinds []LayerKind
	for _, l := range f.Layers {
		kinds = append(kinds, l.Kind)
	}
	if len(kinds) != 3 || kinds[1] != VideoLayer || kinds[2] != DocumentLayer {
		t.Fatalf("layers: %v", kinds)
	}
	x, y := center(paint.MediaControlsLayout(320, 180, false, false).Play, 0, 0)
	px := func(layer int) (r, a uint8) {
		for _, u := range f.Tiles {
			if u.Layer == layer && image.Pt(int(x)-2, int(y)).In(u.Image.Bounds()) {
				c := u.Image.RGBAAt(int(x)-2, int(y))
				return c.R, c.A
			}
		}
		return 0, 0
	}
	if r, a := px(f.Layers[2].ID); r < 230 || a < 230 {
		t.Errorf("the play button above the video: red %d alpha %d", r, a)
	}
	if r, _ := px(f.Layers[0].ID); r < 250 {
		t.Errorf("the bar below the video (where it doesn't show): red %d", r)
	}
}

func TestMediaFullscreenControl(t *testing.T) {
	ms := newMediaServer(t)
	p, _ := newHostPage(t)
	p.SetViewport(800, 600)
	controlsPage(t, p, ms.URL)
	comp := p.NewCompositor(nil)
	check := func(full bool, w, h float64) int {
		t.Helper()
		f, err := comp.Frame(CompositeOptions{Scale: 1, Full: true})
		if err != nil {
			t.Fatal(err)
		}
		defer comp.ReleaseFrame(f)
		if f.Fullscreen != full || full && (f.UserScrollX || f.UserScrollY) {
			t.Errorf("fullscreen %v, scrolling %v,%v", f.Fullscreen, f.UserScrollX, f.UserScrollY)
		}
		player := 0
		above := false
		for _, l := range f.Layers {
			if l.Kind == VideoLayer {
				if l.Video.Rect != (layout.Rect{W: w, H: h}) || l.Video.Fixed != full || !l.Video.Show {
					t.Errorf("bad movie placement %+v", l.Video)
				}
				player = l.Video.Player
			} else if player != 0 && l.Kind == FixedLayer {
				above = true
			}
		}
		if player == 0 || full && !above {
			t.Errorf("player %d, controls above %v", player, above)
		}
		return player
	}
	before := check(false, 320, 180)
	clickPart(t, p, paint.MediaControlsLayout(320, 180, false, false).Fullscreen, 0, 0)
	if check(true, 800, 600) != before {
		t.Error("fullscreen replaced the player")
	}
	p.SetViewport(600, 800)
	check(true, 600, 800)
	clickPart(t, p, paint.MediaControlsLayout(600, 800, false, false).Fullscreen, 0, 0)
	if check(false, 320, 180) != before {
		t.Error("exit replaced the player")
	}
	if got := eval(t, p, `v.paused`); got != "true" {
		t.Errorf("fullscreen changed playback: paused = %s", got)
	}
	eval(t, p, `v.setAttribute("controlslist","nofullscreen");0`)
	clickPart(t, p, paint.MediaControlsLayout(320, 180, false, false).Fullscreen, 0, 0)
	if got := eval(t, p, `document.fullscreen`); got != "false" {
		t.Error("ignored controlsList")
	}
}
