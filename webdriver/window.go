package webdriver

import (
	"encoding/json/v2"
	"math"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/internal/wire"
)

func windowHandle(_ *Server, ss *Session, _ *request) (any, error) {
	ss.syncWindows()
	w, _, err := ss.current()
	if err != nil {
		return nil, err
	}
	return w.handle, nil
}

func windowHandles(_ *Server, ss *Session, _ *request) (any, error) {
	ss.syncWindows()
	return ss.handles(), nil
}

func (ss *Session) handles() []string {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	out := []string{}
	for _, w := range ss.windows {
		if !w.closed {
			out = append(out, w.handle)
		}
	}
	return out
}

func switchToWindow(_ *Server, ss *Session, r *request) (any, error) {
	h, err := r.str("handle")
	if err != nil {
		return nil, err
	}
	ss.syncWindows()
	w := ss.windowByHandle(h)
	if w == nil {
		return nil, errorf(errNoSuchWindow, "no such window")
	}
	ss.mu.Lock()
	ss.cur, ss.frame = w, browser.Frame{}
	ss.mu.Unlock()
	return nil, nil
}

func closeWindow(s *Server, ss *Session, _ *request) (any, error) {
	ss.syncWindows()
	w, _, err := ss.current()
	if err != nil {
		return nil, err
	}
	isTop := false
	derr := w.ps.do(func(*browser.Context) {
		isTop = w.ps.page.TopFrame() == w.frame
		if !isTop {
			w.frame.Close()
		}
	})
	if derr != nil && !isTop {
		return nil, ss.loadErr(derr)
	}
	if isTop {
		ss.shutdownPage(w.ps)
	}
	ss.mu.Lock()
	w.closed = true
	ss.mu.Unlock()
	ss.syncWindows()
	hs := ss.handles()
	if len(hs) == 0 {
		s.removeSession(ss)
		ss.close()
	}
	return hs, nil
}

func newWindow(_ *Server, ss *Session, r *request) (any, error) {
	var typ string
	if err := r.decode("type", &typ); err != nil {
		return nil, err
	}
	if typ != "window" {
		typ = "tab"
	}
	ps, err := ss.openPage("default")
	if err != nil {
		return nil, err
	}
	ss.syncWindows()
	return map[string]any{"handle": ps.page.ID, "type": typ}, nil
}

func switchToFrame(_ *Server, ss *Session, r *request) (any, error) {
	raw, ok := r.body["id"]
	if !ok {
		return nil, errorf(errInvalidArgument, "missing 'id'")
	}
	w, _, err := ss.current()
	if err != nil {
		return nil, err
	}
	if string(raw) == "null" {
		// the top-level browsing context, if it is still open
		if err := ss.inTop(func(*browser.Context) error { return nil }); err != nil {
			return nil, err
		}
		ss.mu.Lock()
		ss.frame = browser.Frame{}
		ss.mu.Unlock()
		return nil, nil
	}
	var idx float64
	var ref map[string]any
	byIndex := json.Unmarshal(raw, &idx, wire.Decode) == nil
	if byIndex {
		if idx < 0 || idx > math.MaxUint16 || idx != math.Trunc(idx) {
			return nil, errorf(errInvalidArgument, "frame index must be an integer between 0 and 65535")
		}
	} else if json.Unmarshal(raw, &ref, wire.Decode) != nil || ref[elementKey] == nil {
		return nil, errorf(errInvalidArgument, "frame id must be null, a number or an element reference")
	}
	var next browser.Frame
	err = ss.inContext(func(c *browser.Context) error {
		if byIndex {
			kids := c.ChildFrames()
			if int(idx) >= len(kids) {
				return errorf(errNoSuchFrame, "no such frame")
			}
			next = kids[int(idx)]
			return nil
		}
		id, _ := ref[elementKey].(string)
		n, err := ss.element(c, id)
		if err != nil {
			return err
		}
		if n.Type != html.ElementNode || n.Namespace != "" || (n.Data != "iframe" && n.Data != "frame") {
			return errorf(errNoSuchFrame, "no such frame: element is not a frame")
		}
		next = c.ChildFrame(n)
		if next.IsZero() || next.Context() == nil {
			return errorf(errNoSuchFrame, "no such frame")
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	ss.mu.Lock()
	if ss.cur == w {
		ss.frame = next
	}
	ss.mu.Unlock()
	return nil, nil
}

func switchToParentFrame(_ *Server, ss *Session, _ *request) (any, error) {
	w, f, err := ss.current()
	if err != nil {
		return nil, err
	}
	var parent browser.Frame
	err = ss.inFrame(w, f, func(*browser.Context) error {
		if f == w.frame {
			parent = w.frame
			return nil
		}
		parent = f.Parent()
		if parent.IsZero() || parent.Context() == nil {
			return errorf(errNoSuchWindow, "no such window: the parent browsing context is gone")
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	ss.mu.Lock()
	if parent == w.frame {
		ss.frame = browser.Frame{}
	} else {
		ss.frame = parent
	}
	ss.mu.Unlock()
	return nil, nil
}

// ---------------------------------------------------------------------------
// Window rect (the window is the viewport: headless, no chrome)

func (ss *Session) rect() (map[string]any, error) {
	w, _, err := ss.current()
	if err != nil {
		return nil, err
	}
	vw, vh := w.ps.page.Viewport()
	return map[string]any{"x": 0, "y": 0, "width": vw, "height": vh}, nil
}

func getWindowRect(_ *Server, ss *Session, _ *request) (any, error) { return ss.rect() }

func setWindowRect(_ *Server, ss *Session, r *request) (any, error) {
	num := func(k string, lo, hi float64) (float64, bool, error) {
		raw, ok := r.body[k]
		if !ok || string(raw) == "null" {
			return 0, false, nil
		}
		var v float64
		if err := json.Unmarshal(raw, &v, wire.Decode); err != nil || v < lo || v > hi {
			return 0, false, errorf(errInvalidArgument, "%s must be a number between %v and %v", k, lo, hi)
		}
		return v, true, nil
	}
	wv, hasW, err := num("width", 0, math.MaxInt32)
	if err != nil {
		return nil, err
	}
	hv, hasH, err := num("height", 0, math.MaxInt32)
	if err != nil {
		return nil, err
	}
	if _, _, err := num("x", math.MinInt32, math.MaxInt32); err != nil {
		return nil, err
	}
	if _, _, err := num("y", math.MinInt32, math.MaxInt32); err != nil {
		return nil, err
	}
	w, _, err := ss.current()
	if err != nil {
		return nil, err
	}
	if hasW || hasH {
		cw, ch := w.ps.page.Viewport()
		if hasW {
			cw = max(int(wv), 1)
		}
		if hasH {
			ch = max(int(hv), 1)
		}
		w.ps.page.SetViewport(cw, ch)
	}
	return ss.rect()
}

func maximizeWindow(_ *Server, ss *Session, _ *request) (any, error) { return ss.rect() }
func minimizeWindow(_ *Server, ss *Session, _ *request) (any, error) { return ss.rect() }
