package engine

import (
	_ "embed"
	"math"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/layout"
)

// PageJS is the module that shows a Tab in a web page: it paints the packets
// of EncodeFrame into canvases and sends the user's Input.
//
//go:embed page.js
var PageJS string

// Input is a message of PageJS for a Tab: Width and Height are the viewport
// in CSS px, Scale device px per CSS px, Render the scale to render a pinched
// page at, Window where the window is, and a scroll scrolls the page to
// Mouse.X, Y and shows the Visual part of the viewport, which a pinch
// magnifies Pinch times. Glide: it is on its way to where a key scrolled the
// page (Tab.Glide).
type Input struct {
	Type, Text           string
	Width, Height, Scale float64
	Render, Pinch        float64
	Window               browser.Window
	Visual               layout.Rect
	Mouse                browser.MouseInit
	Key                  browser.KeyInit
	Seq                  uint64
	Shift                float64
	Hidden, Scroll, Dark bool
	Glide                bool
}

// Limits of the viewport: at most maxScale device px per CSS px, maxPixels
// device px in all, and pinches up to maxPinch.
const (
	maxScale  = 16
	maxPixels = 32 << 20
	maxPinch  = 5
)

// ValidSize reports whether Scout can paint the viewport.
func (in Input) ValidSize() bool {
	return in.Width >= 1 && in.Width <= 8192 && in.Height >= 1 && in.Height <= 8192 &&
		in.Scale > 0 && in.Scale <= maxScale && in.Width*in.Height*in.Scale*in.Scale <= maxPixels
}

// render is the scale to render the page at while a pinch magnifies it,
// 0 for the page's own.
func (in Input) render() float64 {
	if in.Render > in.Scale && in.Render <= maxScale && in.Width*in.Height*in.Render*in.Render <= maxPixels {
		return in.Render
	}
	return 0
}

// visual is the part of the viewport a pinch shows, empty for all of it.
func (in Input) visual() layout.Rect {
	v := in.Visual
	finite := func(x float64) bool { return math.Abs(x) <= 1<<20 } // (not NaN)
	if in.Pinch <= 1 || in.Pinch > maxPinch || !finite(v.X) || !finite(v.Y) ||
		v.W < 0 || v.H < 0 || !finite(v.W) || !finite(v.H) {
		return layout.Rect{}
	}
	return v
}

// Apply gives t the input.
func (in Input) Apply(t *Tab) {
	m := in.Mouse
	switch in.Type {
	case "resize":
		if in.ValidSize() {
			t.SetWindow(in.Window)
			t.Resize(in.Width, in.Height, in.Scale)
			t.Magnify(in.render())
		}
	case "window":
		t.SetWindow(in.Window)
	case "magnify":
		if in.ValidSize() {
			t.Magnify(in.render())
		}
	case "hidden":
		t.SetHidden(in.Hidden)
	case "appearance":
		t.SetPrefersDark(in.Dark)
	case "navigate":
		t.Navigate(in.Text)
	case "exit-fullscreen":
		t.ExitFullscreen()
	case "home":
		t.Home()
	case "back":
		t.Back()
	case "forward":
		t.Forward()
	case "reload":
		t.Reload()
	case "stop":
		t.Stop()
	case "move":
		t.MouseMove(m.X, m.Y, m.Buttons)
	case "down":
		t.MouseDown(m.X, m.Y, m.Button, m.ClickCount, m.Modifiers)
	case "up":
		t.MouseUp(m.X, m.Y, m.Button, m.ClickCount, m.Modifiers)
	case "wheel":
		t.Wheel(m.X, m.Y, m.DeltaX, m.DeltaY, in.Scroll)
	case "scroll":
		if in.Glide {
			t.Glide(m.X, m.Y, in.Shift)
		} else {
			t.ScrollTo(m.X, m.Y, in.Shift, in.Seq)
		}
		t.SetVisualViewport(in.visual())
	case "keydown", "keyup":
		t.Key(in.Type == "keydown", in.Key)
	case "insert":
		t.InsertText(in.Text)
	case "copy":
		t.Copy()
	case "cut":
		t.Cut()
	case "paste":
		// The page read the clipboard: the text came with the message.
		text := in.Text
		t.Paste(func() browser.ClipboardItem { return browser.ClipboardItem{"text/plain": []byte(text)} })
	case "selectAll":
		t.SelectAll()
	}
}
