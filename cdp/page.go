package cdp

import (
	"context"
	"encoding/base64"
	"errors"
	"net"
	"net/url"
	"os"
	"strings"
	"syscall"
	"time"

	"github.com/adrianliechti/scout/browser"
)

func init() {
	handlers["Page.enable"] = func(r *request) (any, error) { r.s.setEnabled("Page", true); return nil, nil }
	handlers["Page.disable"] = func(r *request) (any, error) { r.s.setEnabled("Page", false); return nil, nil }
	handlers["Page.navigate"] = pageNavigate
	handlers["Page.reload"] = func(r *request) (any, error) {
		r.s.target.page.Reload(func(string, error) {})
		return nil, nil
	}
	handlers["Page.stopLoading"] = func(r *request) (any, error) {
		r.s.target.page.StopLoading()
		return nil, nil
	}
	handlers["Page.getFrameTree"] = func(r *request) (any, error) {
		t := r.s.target
		var f map[string]any
		_ = t.page.Do(func(c *browser.Context) { f = t.frameInfo(c) })
		return map[string]any{"frameTree": map[string]any{"frame": f, "childFrames": []any{}}}, nil
	}
	handlers["Page.getResourceTree"] = func(r *request) (any, error) {
		t := r.s.target
		var f map[string]any
		_ = t.page.Do(func(c *browser.Context) { f = t.frameInfo(c) })
		return map[string]any{"frameTree": map[string]any{"frame": f, "childFrames": []any{}, "resources": []any{}}}, nil
	}
	handlers["Page.setLifecycleEventsEnabled"] = func(r *request) (any, error) {
		var p struct{ Enabled bool }
		if err := r.decode(&p); err != nil {
			return nil, err
		}
		r.s.mu.Lock()
		r.s.lifecycle = p.Enabled
		r.s.mu.Unlock()
		return nil, nil
	}
	handlers["Page.addScriptToEvaluateOnNewDocument"] = pageAddScript
	handlers["Page.removeScriptToEvaluateOnNewDocument"] = func(r *request) (any, error) {
		var p struct{ Identifier string }
		if err := r.decode(&p); err != nil {
			return nil, err
		}
		r.s.target.page.RemoveInitScript(p.Identifier)
		return nil, nil
	}
	handlers["Page.createIsolatedWorld"] = pageCreateIsolatedWorld
	handlers["Page.getNavigationHistory"] = func(r *request) (any, error) {
		urls, cur := r.s.target.page.HistoryEntries()
		entries := make([]any, 0, len(urls))
		for i, u := range urls {
			entries = append(entries, map[string]any{"id": i, "url": u, "userTypedURL": u, "title": "", "transitionType": "typed"})
		}
		return map[string]any{"currentIndex": cur, "entries": entries}, nil
	}
	handlers["Page.navigateToHistoryEntry"] = func(r *request) (any, error) {
		var p struct{ EntryID int }
		if err := r.decode(&p); err != nil {
			return nil, err
		}
		_, cur := r.s.target.page.HistoryEntries()
		r.s.target.page.GoHistory(p.EntryID - cur)
		return nil, nil
	}
	handlers["Page.resetNavigationHistory"] = func(r *request) (any, error) { return nil, nil }
	handlers["Page.getLayoutMetrics"] = pageLayoutMetrics
	handlers["Page.captureScreenshot"] = pageScreenshot
	handlers["Page.printToPDF"] = func(r *request) (any, error) {
		return nil, serverError("PrintToPDF is not implemented: scout does not render pages")
	}
	handlers["Page.handleJavaScriptDialog"] = func(r *request) (any, error) {
		var p struct {
			Accept     bool
			PromptText string
		}
		if err := r.decode(&p); err != nil {
			return nil, err
		}
		select {
		case r.s.target.dialogCh <- dialogAnswer{accept: p.Accept, text: p.PromptText}:
		default:
		}
		return nil, nil
	}
	handlers["Page.setDocumentContent"] = func(r *request) (any, error) {
		var p struct{ HTML string }
		if err := r.decode(&p); err != nil {
			return nil, err
		}
		var ferr error
		err := r.s.target.page.Do(func(c *browser.Context) {
			ferr = c.SetDocumentContent(p.HTML)
		})
		if err == nil {
			err = ferr
		}
		return nil, err
	}
	handlers["Page.close"] = func(r *request) (any, error) {
		go r.s.conn.srv.closeTarget(r.s.target)
		return nil, nil
	}
	handlers["Page.bringToFront"] = func(r *request) (any, error) { return nil, nil }
	handlers["Page.getAppManifest"] = func(r *request) (any, error) {
		return map[string]any{"url": "", "errors": []any{}}, nil
	}
	handlers["Page.getInstallabilityErrors"] = func(r *request) (any, error) {
		return map[string]any{"installabilityErrors": []any{}}, nil
	}

	// Emulation
	handlers["Emulation.setDeviceMetricsOverride"] = func(r *request) (any, error) {
		var p struct {
			Width, Height     int
			DeviceScaleFactor float64
		}
		if err := r.decode(&p); err != nil {
			return nil, err
		}
		if p.Width < 0 || p.Height < 0 || p.Width > 10000000 || p.Height > 10000000 {
			return nil, serverError("Width and height values must be positive, not greater than 10000000")
		}
		if p.DeviceScaleFactor < 0 {
			return nil, serverError("deviceScaleFactor must be non-negative")
		}
		pg := r.s.target.page
		if p.Width == 0 || p.Height == 0 {
			// 0 keeps the default for that dimension
			w, h := pg.Viewport()
			if p.Width == 0 {
				p.Width = w
			}
			if p.Height == 0 {
				p.Height = h
			}
		}
		pg.SetViewport(p.Width, p.Height)
		pg.SetDeviceScaleFactor(p.DeviceScaleFactor)
		return nil, nil
	}
	handlers["Emulation.clearDeviceMetricsOverride"] = func(r *request) (any, error) {
		r.s.target.page.SetViewport(0, 0)
		r.s.target.page.SetDeviceScaleFactor(0)
		return nil, nil
	}
	handlers["Emulation.setUserAgentOverride"] = setUserAgent
	handlers["Page.setBypassCSP"] = func(r *request) (any, error) {
		var p struct{ Enabled bool }
		if err := r.decode(&p); err != nil {
			return nil, err
		}
		r.s.target.page.SetBypassCSP(p.Enabled)
		return nil, nil
	}
	handlers["Emulation.setScriptExecutionDisabled"] = func(r *request) (any, error) {
		var p struct {
			Value bool `json:"value"`
		}
		if err := r.decode(&p); err != nil {
			return nil, err
		}
		r.s.target.page.SetScriptsEnabled(!p.Value)
		return nil, nil
	}
	handlers["Emulation.setEmulatedMedia"] = func(r *request) (any, error) {
		// prefers-color-scheme: a feature the call does not list (or
		// lists with an empty value) goes back to the browser's default
		var p struct {
			Features []struct{ Name, Value string }
		}
		if err := r.decode(&p); err != nil {
			return nil, err
		}
		pg := r.s.target.page
		dark := pg.Browser().Options().PrefersDark
		for _, f := range p.Features {
			if f.Name == "prefers-color-scheme" {
				switch f.Value {
				case "dark":
					dark = true
				case "light":
					dark = false
				}
			}
		}
		pg.SetPrefersDark(dark)
		return nil, nil
	}
	handlers["Emulation.canEmulate"] = func(r *request) (any, error) { return map[string]any{"result": true}, nil }
	handlers["Emulation.setTimezoneOverride"] = func(r *request) (any, error) {
		var p struct {
			TimezoneID string `json:"timezoneId"`
		}
		if err := r.decode(&p); err != nil {
			return nil, err
		}
		if err := r.s.target.page.SetTimeZone(p.TimezoneID); err != nil {
			return nil, serverError("Invalid timezone ID")
		}
		return nil, nil
	}

	// Performance
	handlers["Performance.getMetrics"] = func(r *request) (any, error) {
		t := r.s.target
		m := []any{
			map[string]any{"name": "Timestamp", "value": t.srv.monotonic()},
			map[string]any{"name": "Documents", "value": 1},
			map[string]any{"name": "Frames", "value": 1},
			map[string]any{"name": "JSEventListeners", "value": 0},
			map[string]any{"name": "Nodes", "value": 0},
			map[string]any{"name": "LayoutCount", "value": 0},
			map[string]any{"name": "RecalcStyleCount", "value": 0},
			map[string]any{"name": "JSHeapUsedSize", "value": 8 << 20},
			map[string]any{"name": "JSHeapTotalSize", "value": 16 << 20},
		}
		return map[string]any{"metrics": m}, nil
	}

	// Debugger (enough for coverage tools to not fail)
	handlers["Debugger.enable"] = func(r *request) (any, error) {
		return map[string]any{"debuggerId": "scout-" + r.s.target.id}, nil
	}
}

func pageNavigate(r *request) (any, error) {
	var p struct {
		URL      string
		Referrer string
	}
	if err := r.decode(&p); err != nil {
		return nil, err
	}
	t := r.s.target
	if p.URL == "" {
		return nil, invalidParams("Invalid parameters: url")
	}
	if _, err := url.Parse(p.URL); err != nil {
		return map[string]any{"frameId": t.id, "errorText": "Cannot navigate to invalid URL"}, nil
	}
	t.page.StartNavigation(p.URL, p.Referrer, func(loaderID string, err error) {
		if errors.Is(err, browser.ErrDownload) {
			r.reply(map[string]any{"frameId": t.id, "isDownload": true, "errorText": "net::ERR_ABORTED"}, nil)
			return
		}
		if err != nil {
			r.reply(map[string]any{"frameId": t.id, "loaderId": loaderID, "errorText": netErrorText(err)}, nil)
			return
		}
		r.reply(map[string]any{"frameId": t.id, "loaderId": loaderID}, nil)
	})
	return nil, errAsync
}

// netErrorText maps Go network errors to Chrome's net::ERR_* names.
func netErrorText(err error) string {
	var dns *net.DNSError
	var op *net.OpError
	s := err.Error()
	switch {
	case errors.Is(err, browser.ErrBlocked):
		return "net::ERR_BLOCKED_BY_CLIENT"
	case strings.HasPrefix(s, "net::ERR_"):
		s, _, _ = strings.Cut(s, " ")
		return strings.TrimSuffix(s, ":")
	case errors.As(err, &dns):
		return "net::ERR_NAME_NOT_RESOLVED"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "net::ERR_CONNECTION_REFUSED"
	case errors.Is(err, syscall.ECONNRESET):
		return "net::ERR_CONNECTION_RESET"
	case errors.Is(err, os.ErrDeadlineExceeded) || strings.Contains(s, "deadline exceeded") || strings.Contains(s, "Timeout"):
		return "net::ERR_TIMED_OUT"
	case strings.Contains(s, "x509") || strings.Contains(s, "certificate"):
		return "net::ERR_CERT_AUTHORITY_INVALID"
	case errors.Is(err, context.Canceled), strings.Contains(s, "unsupported protocol scheme"):
		return "net::ERR_ABORTED"
	case errors.As(err, &op):
		return "net::ERR_CONNECTION_FAILED"
	case strings.Contains(s, "redirect"):
		return "net::ERR_TOO_MANY_REDIRECTS"
	}
	return "net::ERR_FAILED"
}

func pageAddScript(r *request) (any, error) {
	var p struct {
		Source         string
		WorldName      string
		RunImmediately bool
	}
	if err := r.decode(&p); err != nil {
		return nil, err
	}
	t := r.s.target
	// A script with a world name runs in that isolated world, which every
	// new document gets for it.
	id := t.page.AddWorldInitScript(p.WorldName, p.Source)
	if p.RunImmediately && strings.TrimSpace(p.Source) != "" {
		_ = t.page.Do(func(c *browser.Context) {
			if p.WorldName != "" {
				c = c.IsolatedWorld(p.WorldName)
			}
			if c != nil {
				_, _ = c.Evaluate(p.Source)
			}
		})
	}
	return map[string]any{"identifier": id}, nil
}

func pageCreateIsolatedWorld(r *request) (any, error) {
	var p struct {
		FrameID   string
		WorldName string
	}
	if err := r.decode(&p); err != nil {
		return nil, err
	}
	t := r.s.target
	if p.FrameID != "" && p.FrameID != t.id {
		return nil, serverError("No frame for given id found")
	}
	t.page.AddWorld(p.WorldName)
	var id int64
	err := t.page.Do(func(c *browser.Context) {
		if w := c.IsolatedWorld(p.WorldName); w != nil {
			if ec := t.execOf(w); ec != nil {
				id = ec.id
			}
		}
	})
	if err == nil && id == 0 {
		return nil, serverError("Cannot create isolated world")
	}
	if err != nil {
		return nil, err
	}
	return map[string]any{"executionContextId": id}, nil
}

func pageLayoutMetrics(r *request) (any, error) {
	var m browser.LayoutMetrics
	if err := r.s.target.page.Do(func(c *browser.Context) {
		if c != nil {
			m = c.LayoutMetrics()
		}
	}); err != nil {
		return nil, serverError(err.Error())
	}
	if m.ViewportW <= 0 {
		w, h := viewportOf(r.s.target)
		m = browser.LayoutMetrics{ViewportW: float64(w), ViewportH: float64(h), ContentW: float64(w), ContentH: float64(h), DeviceScale: 1}
	}
	// the legacy fields are in device pixels, the css* ones in CSS px
	metrics := func(f float64) (lv, vv, cs map[string]any) {
		lv = map[string]any{"pageX": int(m.ScrollX), "pageY": int(m.ScrollY), "clientWidth": int(m.ViewportW * f), "clientHeight": int(m.ViewportH * f)}
		vv = map[string]any{"offsetX": 0, "offsetY": 0, "pageX": m.ScrollX, "pageY": m.ScrollY,
			"clientWidth": m.ViewportW * f, "clientHeight": m.ViewportH * f, "scale": 1, "zoom": 1}
		cs = map[string]any{"x": 0, "y": 0, "width": m.ContentW * f, "height": m.ContentH * f}
		return
	}
	lv, vv, cs := metrics(m.DeviceScale)
	clv, cvv, ccs := metrics(1)
	return map[string]any{
		"layoutViewport": lv, "visualViewport": vv, "contentSize": cs,
		"cssLayoutViewport": clv, "cssVisualViewport": cvv, "cssContentSize": ccs,
	}, nil
}

func viewportOf(t *target) (int, int) {
	// native: reading innerWidth/innerHeight would run getters page code can hook
	if w, h := t.page.Viewport(); w > 0 && h > 0 {
		return w, h
	}
	o := t.srv.b.Options()
	return o.ViewportWidth, o.ViewportHeight
}

// pageScreenshot renders the page (scout/paint).
func pageScreenshot(r *request) (any, error) {
	var p struct {
		Format                string
		Quality               int
		Clip                  *struct{ X, Y, Width, Height, Scale float64 }
		FromSurface           *bool
		CaptureBeyondViewport bool
	}
	if err := r.decode(&p); err != nil {
		return nil, err
	}
	switch p.Format {
	case "", "png", "jpeg":
	case "webp":
		p.Format = "png" // no WebP encoder: PNG, which clients decode too
	default:
		return nil, serverError("Invalid image format")
	}
	o := browser.ScreenshotOptions{Format: p.Format, Quality: p.Quality}
	if p.Clip != nil {
		if p.Clip.Width <= 0 || p.Clip.Height <= 0 {
			return nil, serverError("Cannot take screenshot with 0 width.")
		}
		o.Clip = &browser.Rect{X: p.Clip.X, Y: p.Clip.Y, Width: p.Clip.Width, Height: p.Clip.Height}
		if p.Clip.Scale > 0 && p.Clip.Scale != 1 {
			f := r.s.target.page.DeviceScaleFactor()
			if f <= 0 {
				f = 1
			}
			o.Scale = f * p.Clip.Scale
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	data, err := r.s.target.page.Screenshot(ctx, o)
	if err != nil {
		return nil, serverError(err.Error())
	}
	return map[string]any{"data": base64.StdEncoding.EncodeToString(data)}, nil
}

func setUserAgent(r *request) (any, error) {
	var p struct{ UserAgent string }
	if err := r.decode(&p); err != nil {
		return nil, err
	}
	r.s.target.page.SetUserAgent(p.UserAgent)
	return nil, nil
}
