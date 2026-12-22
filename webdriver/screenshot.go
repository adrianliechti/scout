package webdriver

import (
	"context"
	"encoding/base64"
	"time"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/html"
)

func (ss *Session) capture(o browser.ScreenshotOptions) (any, error) {
	w, _, err := ss.current()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	o.Format = "png"
	data, err := w.ps.page.Screenshot(ctx, o)
	if err != nil {
		return nil, errorf(errUnableToCaptureScreen, "unable to capture screen: %v", err)
	}
	return base64.StdEncoding.EncodeToString(data), nil
}

// topLevelOnly fails for popup windows: scout renders a page's own
// top-level document only.
func (ss *Session) topLevelOnly() error {
	return ss.inTop(func(c *browser.Context) error {
		if c.Frame().IsPopup() {
			return errorf(errUnsupportedOperation, "unsupported operation: screenshots of popup windows are not supported")
		}
		return nil
	})
}

func screenshot(_ *Server, ss *Session, _ *request) (any, error) {
	if err := ss.topLevelOnly(); err != nil {
		return nil, err
	}
	return ss.capture(browser.ScreenshotOptions{})
}

const frameOffsetJS = `function () {
	const r = this.getBoundingClientRect(), cs = getComputedStyle(this);
	return [r.left + this.clientLeft + (parseFloat(cs.paddingLeft) || 0), r.top + this.clientTop + (parseFloat(cs.paddingTop) || 0)];
}`

func elementScreenshot(_ *Server, ss *Session, r *request) (any, error) {
	if err := ss.topLevelOnly(); err != nil {
		return nil, err
	}
	var o browser.ScreenshotOptions
	err := ss.withElement(r, func(c *browser.Context, n *html.Node) error {
		c.ScrollIntoView(n)
		if c.Frame().Parent().IsZero() {
			o.Element = n
			return nil
		}
		// an element of a frame: its box in the top-level document
		v, _, err := helperCall(c, `function () { const r = this.getBoundingClientRect(); return [r.left, r.top, r.width, r.height]; }`, n)
		if err != nil {
			return asError(err)
		}
		box := numbers(v)
		if len(box) < 4 {
			return errorf(errUnableToCaptureScreen, "unable to capture screen: no element box")
		}
		x, y := box[0], box[1]
		f := c.Frame()
		for !f.Parent().IsZero() {
			pc := f.Parent().Context()
			el := f.Element()
			if pc == nil || el == nil {
				return errorf(errUnableToCaptureScreen, "unable to capture screen: the frame is gone")
			}
			off, _, err := helperCall(pc, frameOffsetJS, el)
			if err != nil {
				return asError(err)
			}
			d := numbers(off)
			if len(d) == 2 {
				x, y = x+d[0], y+d[1]
			}
			f = f.Parent()
		}
		if tc := f.Context(); tc != nil {
			if s, _, err := helperEval(tc, "[window.scrollX, window.scrollY]"); err == nil {
				if d := numbers(s); len(d) == 2 {
					x, y = x+d[0], y+d[1]
				}
			}
		}
		if box[2] <= 0 || box[3] <= 0 {
			return errorf(errUnableToCaptureScreen, "unable to capture screen: the element has no size")
		}
		o.Clip = &browser.Rect{X: x, Y: y, Width: box[2], Height: box[3]}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return ss.capture(o)
}

func printPage(_ *Server, _ *Session, _ *request) (any, error) {
	return nil, errorf(errUnsupportedOperation, "unsupported operation: printing to PDF is not supported")
}
