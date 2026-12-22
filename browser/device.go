package browser

import (
	"math"

	"github.com/adrianliechti/scout/js"
)

// A Device is what pages may learn of the computer a browser runs on, as
// Chrome tells them. What is zero is derived from the user agent (see
// Profile). See Options.Device.
type Device struct {
	// Cores is the number of logical processors
	// (navigator.hardwareConcurrency).
	Cores int
	// Memory is the computer's memory in bytes. Pages see it rounded to
	// 2, 4, 8, 16 or 32 GiB (navigator.deviceMemory).
	Memory int64
	// PlatformVersion is the operating system's version, as Chrome gives
	// it on request (Sec-CH-UA-Platform-Version): "26.1.0" on macOS; on
	// Windows, the version of its API contract: "19.0.0".
	PlatformVersion string
	// Architecture is the processor's: "arm" or "x86".
	Architecture string
}

// describe sets what is known of the device in the profile.
func (d *Device) describe(p *Profile) {
	if d == nil {
		return
	}
	if d.Cores > 0 {
		p.HardwareConcurrency = d.Cores
	}
	if d.Memory > 0 && p.DeviceMemory > 0 { // (only Chromium tells it)
		p.DeviceMemory = memoryClass(d.Memory)
	}
	if p.Chromium {
		if d.PlatformVersion != "" {
			p.PlatformVersion = d.PlatformVersion
		}
		if d.Architecture != "" {
			p.Architecture = d.Architecture
		}
	}
}

// memoryClass is navigator.deviceMemory for a memory size: the nearest
// power of two in GiB, from 2 to 32 on desktops (Device Memory API).
func memoryClass(bytes int64) int {
	gib := float64(bytes) / (1 << 30)
	class := 2
	for class < 32 && gib >= 1.5*float64(class) {
		class *= 2
	}
	return class
}

// A Window is the window a page is shown in and the screen it is on, in
// CSS px of the screen, whose origin is the primary screen's top left
// corner. See Page.SetWindow.
type Window struct {
	// The window with its frame (screenX, outerWidth…).
	X, Y, Width, Height int
	// ViewX and ViewY are where the page's viewport starts, below the
	// window's tab strip and toolbar: the screenX and screenY of a mouse
	// event at its top left corner.
	ViewX, ViewY float64
	// Zoom is the page zoom: CSS px of the screen per CSS px of the page
	// (0: 1).
	Zoom   float64
	Screen Screen
}

// A Screen is the screen a window is on: its size, and the part of it that
// a menu bar, dock or taskbar leaves to windows.
type Screen struct {
	Width, Height                                int
	AvailLeft, AvailTop, AvailWidth, AvailHeight int
	ColorDepth                                   int  // bits per pixel (0: 24)
	Extended                                     bool // the computer has further screens
}

// place sets the window's geometry in the profile.
func (w Window) place(p *Profile) {
	if w.Width <= 0 || w.Height <= 0 || w.Screen.Width <= 0 || w.Screen.Height <= 0 {
		return
	}
	s := w.Screen
	p.WindowX, p.WindowY, p.OuterWidth, p.OuterHeight = w.X, w.Y, w.Width, w.Height
	p.ScreenWidth, p.ScreenHeight = s.Width, s.Height
	p.AvailLeft, p.AvailTop, p.AvailRight, p.AvailBottom = 0, 0, 0, 0
	if s.AvailWidth > 0 && s.AvailHeight > 0 {
		p.AvailLeft, p.AvailTop = s.AvailLeft, s.AvailTop
		p.AvailRight = s.Width - s.AvailLeft - s.AvailWidth
		p.AvailBottom = s.Height - s.AvailTop - s.AvailHeight
	}
	if s.ColorDepth > 0 {
		p.ColorDepth = s.ColorDepth
	}
	p.extended = s.Extended
}

// SetWindow tells the page the window that shows it: its place on the
// screen and the screen itself, which scripts read (window.screenX,
// outerWidth, screen, a mouse event's screenX) and media queries test
// (device-width). Without it, the page is in a window of its viewport's
// size on a common screen; see Profile.
func (p *Page) SetWindow(w Window) {
	_ = p.Do(func(c *Context) {
		if w == p.window {
			return
		}
		before := p.profile()
		p.cfgMu.Lock()
		p.window = w
		p.cfgMu.Unlock()
		if c != nil {
			c.windowMoved(before, p.profile())
		}
	})
}

// windowMoved fires what follows from a change of the window's screen:
// the change events of screen and its orientation, and of media queries.
func (c *Context) windowMoved(before, now Profile) {
	if before.sameScreen(now) {
		return
	}
	turned := before.orientation() != now.orientation()
	c.page.post(func() {
		if c.disposed || c.realmIfMade == nil || c.windowIfMade == nil {
			return
		}
		if c.screen != nil {
			c.dispatchSimple(c.screen.Value(), "change", false, false)
		}
		if turned && c.orientation != nil {
			c.dispatchSimple(c.orientation.Value(), "change", false, false)
		}
		c.evaluateMediaQueries()
	})
	for _, f := range c.childFrames() {
		if f.ctx != nil && !f.ctx.disposed {
			f.ctx.windowMoved(before, now)
		}
	}
}

// sameScreen reports whether two profiles have the same screen.
func (p Profile) sameScreen(o Profile) bool {
	return p.ScreenWidth == o.ScreenWidth && p.ScreenHeight == o.ScreenHeight &&
		p.AvailLeft == o.AvailLeft && p.AvailTop == o.AvailTop && p.AvailRight == o.AvailRight && p.AvailBottom == o.AvailBottom &&
		p.ColorDepth == o.ColorDepth && p.extended == o.extended
}

// orientation is the screen's: screen.orientation.type.
func (p Profile) orientation() string {
	if p.ScreenHeight > p.ScreenWidth {
		return "portrait-primary"
	}
	return "landscape-primary"
}

// installScreenOrientation defines ScreenOrientation (Screen Orientation
// API), whose lock phones have and desktops refuse, as Chrome's.
func (c *Context) installScreenOrientation() *js.Object {
	vm := c.realm()
	cl := c.defineClass("ScreenOrientation", c.classes()["EventTarget"], nil)
	o := cl.instance()
	cl.getter("angle", func(js.Value) (js.Value, error) {
		if p := c.page.profile(); !p.Mobile && p.orientation() != "landscape-primary" {
			return js.Int(90), nil // (a desktop's screen is turned)
		}
		return js.Int(0), nil
	})
	cl.getter("type", func(js.Value) (js.Value, error) { return js.Str(c.page.profile().orientation()), nil })
	c.defineHandlerProps(cl.proto, []string{"change"})
	cl.method("lock", func(call *js.Call) (js.Value, error) {
		if call.Len() == 0 {
			return js.Undefined, js.TypeError("Failed to execute 'lock' on 'ScreenOrientation': 1 argument required, but only 0 present.")
		}
		promise, _, reject := vm.NewPromise()
		reject(c.domExceptionValue("NotSupportedError", "screen.orientation.lock() is not available on this device."))
		return promise.Value(), nil
	})
	cl.method("unlock", func(*js.Call) (js.Value, error) { return js.Undefined, nil })
	c.orientation = o
	return o
}

// screenOrigin is the screen position of the viewport's top left corner:
// the window's position plus its frame (the tab strip and toolbar above).
// The zoom is the CSS px of the screen per CSS px of the page.
func (c *Context) screenOrigin() (x, y, zoom float64) {
	p := c.page
	prof := p.profile()
	if w := p.window; w.Width > 0 {
		if zoom = w.Zoom; zoom <= 0 {
			zoom = 1
		}
		return w.ViewX, w.ViewY, zoom
	}
	o := p.b.opts
	left := math.Max(0, float64(prof.OuterWidth-o.ViewportWidth)/2)
	top := math.Max(0, float64(prof.OuterHeight-o.ViewportHeight)-left)
	return float64(prof.WindowX) + left, float64(prof.WindowY) + top, 1
}
