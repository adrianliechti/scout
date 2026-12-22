package cdp

import (
	"github.com/adrianliechti/scout/browser"
)

func init() {
	handlers["Input.dispatchMouseEvent"] = inputMouse
	handlers["Input.dispatchKeyEvent"] = inputKey
	handlers["Input.insertText"] = func(r *request) (any, error) {
		var p struct{ Text string }
		if err := r.decode(&p); err != nil {
			return nil, err
		}
		return r.s.onPage(func(c *browser.Context) (any, error) {
			c.InsertText(p.Text)
			return nil, nil
		})
	}
	handlers["Input.imeSetComposition"] = func(r *request) (any, error) { return nil, nil }
	handlers["Input.dispatchTouchEvent"] = inputTouch
	handlers["Input.synthesizeTapGesture"] = func(r *request) (any, error) {
		var p struct{ X, Y float64 }
		if err := r.decode(&p); err != nil {
			return nil, err
		}
		return r.s.onPage(func(c *browser.Context) (any, error) {
			m := browser.MouseInit{X: p.X, Y: p.Y, ClickCount: 1}
			c.MouseEvent("mouseMoved", m)
			m.Buttons = 1
			c.MouseEvent("mousePressed", m)
			m.Buttons = 0
			c.MouseEvent("mouseReleased", m)
			return nil, nil
		})
	}
	handlers["Input.synthesizeScrollGesture"] = func(r *request) (any, error) { return nil, nil }
	handlers["Input.setInterceptDrags"] = func(r *request) (any, error) {
		var p struct{ Enabled bool }
		if err := r.decode(&p); err != nil {
			return nil, err
		}
		r.s.setEnabled("Input", p.Enabled) // (it gets Input.dragIntercepted)
		return r.s.onPage(func(c *browser.Context) (any, error) {
			c.Page().InterceptDrags(p.Enabled)
			return nil, nil
		})
	}
	handlers["Input.dispatchDragEvent"] = func(r *request) (any, error) {
		var p struct {
			Type      string
			X, Y      float64
			Modifiers int
		}
		if err := r.decode(&p); err != nil {
			return nil, err
		}
		switch p.Type {
		case "dragEnter", "dragOver", "drop", "dragCancel":
		default:
			return nil, invalidParams("Invalid parameters: type")
		}
		return r.s.onPage(func(c *browser.Context) (any, error) {
			c.DragEvent(p.Type, browser.MouseInit{X: p.X, Y: p.Y, Modifiers: p.Modifiers, Buttons: 1})
			return nil, nil
		})
	}
	handlers["Input.cancelDragging"] = func(r *request) (any, error) {
		return r.s.onPage(func(c *browser.Context) (any, error) {
			c.DragEvent("dragCancel", browser.MouseInit{})
			return nil, nil
		})
	}
	handlers["Input.emulateTouchFromMouseEvent"] = func(r *request) (any, error) { return nil, nil }
}

var buttonIndex = map[string]int{"none": 0, "left": 0, "middle": 1, "right": 2, "back": 3, "forward": 4}

func inputMouse(r *request) (any, error) {
	var p struct {
		Type           string
		X, Y           float64
		Modifiers      int
		Button         string
		Buttons        *int
		ClickCount     int
		Force          float64
		DeltaX, DeltaY float64
	}
	if err := r.decode(&p); err != nil {
		return nil, err
	}
	switch p.Type {
	case "mousePressed", "mouseReleased", "mouseMoved", "mouseWheel":
	default:
		return nil, invalidParams("Invalid parameters: type")
	}
	m := browser.MouseInit{X: p.X, Y: p.Y, Button: buttonIndex[p.Button], ClickCount: p.ClickCount, Modifiers: p.Modifiers,
		Force: p.Force, DeltaX: p.DeltaX, DeltaY: p.DeltaY}
	switch {
	case p.Buttons != nil:
		m.Buttons = *p.Buttons
	case p.Type == "mousePressed", p.Type == "mouseMoved" && p.Button != "" && p.Button != "none":
		// as Chrome: the button named is the one held down
		m.Buttons = browser.ButtonBit(m.Button)
	}
	return r.s.onPage(func(c *browser.Context) (any, error) {
		c.MouseEvent(p.Type, m)
		return nil, nil
	})
}

func inputKey(r *request) (any, error) {
	var p struct {
		Type                  string
		Modifiers             int
		Text                  string
		UnmodifiedText        string
		Key                   string
		Code                  string
		WindowsVirtualKeyCode int
		AutoRepeat            bool
		Location              int
	}
	if err := r.decode(&p); err != nil {
		return nil, err
	}
	k := browser.KeyInit{Key: p.Key, Code: p.Code, KeyCode: p.WindowsVirtualKeyCode, Text: p.Text,
		Modifiers: p.Modifiers, Location: p.Location, Repeat: p.AutoRepeat}
	if k.Key == "" && p.Text != "" {
		k.Key = p.Text
	}
	return r.s.onPage(func(c *browser.Context) (any, error) {
		switch p.Type {
		case "keyDown", "rawKeyDown":
			if p.Type == "rawKeyDown" {
				k.Text = ""
			}
			if c.KeyDown(k) {
				c.ClipboardKey(k)
			}
		case "keyUp":
			c.KeyUp(k)
		case "char":
			if p.Text != "" {
				c.InsertText(p.Text)
			}
		default:
			return nil, invalidParams("Invalid parameters: type")
		}
		return nil, nil
	})
}

func inputTouch(r *request) (any, error) {
	var p struct {
		Type        string
		TouchPoints []struct{ X, Y float64 }
		Modifiers   int
	}
	if err := r.decode(&p); err != nil {
		return nil, err
	}
	return r.s.onPage(func(c *browser.Context) (any, error) {
		var x, y float64
		if len(p.TouchPoints) > 0 {
			x, y = p.TouchPoints[0].X, p.TouchPoints[0].Y
		}
		m := browser.MouseInit{X: x, Y: y, ClickCount: 1, Modifiers: p.Modifiers}
		switch p.Type {
		case "touchStart":
			c.MouseEvent("mouseMoved", m)
			m.Buttons = 1
			c.MouseEvent("mousePressed", m)
		case "touchMove":
			m.Buttons = 1
			c.MouseEvent("mouseMoved", m)
		case "touchEnd":
			c.MouseEvent("mouseReleased", m)
		}
		return nil, nil
	})
}
