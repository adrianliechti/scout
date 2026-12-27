package main

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"image"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/internal/wire"
)

// The keys in the manifest's fuzzy table are [test URL, reference URL,
// relation]. A null key applies to all references without their own limits.
type referenceSet struct {
	links       [][2]string
	fuzzy       map[[3]string]limits
	unsupported string
}

type limits [2][2]int // min/max channel difference and min/max different pixels

func parseReferences(item []jsontext.Value) (*referenceSet, error) {
	r := &referenceSet{}
	if len(item) != 3 || json.Unmarshal(item[1], &r.links, wire.Decode) != nil || len(r.links) == 0 {
		return nil, fmt.Errorf("invalid visual references")
	}
	for _, link := range r.links {
		if link[0] == "" || (link[1] != "==" && link[1] != "!=") {
			return nil, fmt.Errorf("invalid visual reference %q", link)
		}
	}
	var meta struct {
		Viewport   string              `json:"viewport_size"`
		DPI        string              `json:"dpi"`
		Fuzzy      [][2]jsontext.Value `json:"fuzzy"`
		Testdriver bool                `json:"testdriver"`
	}
	if err := json.Unmarshal(item[2], &meta, wire.Decode); err != nil {
		return nil, err
	}
	if meta.Viewport != "" || meta.DPI != "" || meta.Testdriver {
		r.unsupported = "custom viewport, DPI or testdriver required"
	}
	if len(meta.Fuzzy) > 0 {
		r.fuzzy = make(map[[3]string]limits)
		for _, pair := range meta.Fuzzy {
			var key [3]string
			var value limits
			if string(pair[0]) != "null" {
				if err := json.Unmarshal(pair[0], &key, wire.Decode); err != nil {
					return nil, err
				}
			}
			if err := json.Unmarshal(pair[1], &value, wire.Decode); err != nil {
				return nil, err
			}
			r.fuzzy[key] = value
		}
	}
	return r, nil
}

func (r *referenceSet) tolerance(test string, link [2]string) limits {
	if value, ok := r.fuzzy[[3]string{test, link[0], link[1]}]; ok {
		return value
	}
	return r.fuzzy[[3]string{}]
}

// WPT uses the maximum difference in any color channel, and the count of
// non-identical pixels. Exact comparison is the all-zero limits case.
func compareReference(a, b *image.RGBA, allowed limits) (bool, string) {
	if a.Rect != b.Rect {
		return false, fmt.Sprintf("dimensions %v vs %v", a.Rect, b.Rect)
	}
	peak, pixels := 0, 0
	for y := 0; y < a.Rect.Dy(); y++ {
		xs, ys := a.Pix[y*a.Stride:], b.Pix[y*b.Stride:]
		for x := 0; x < a.Rect.Dx()*4; x += 4 {
			diff := 0
			for i := x; i < x+3; i++ {
				diff = max(diff, int(max(xs[i], ys[i])-min(xs[i], ys[i])))
			}
			if diff != 0 {
				peak = max(diff, peak)
				pixels++
			}
		}
	}
	ok := allowed[0][0] <= peak && peak <= allowed[0][1] && allowed[1][0] <= pixels && pixels <= allowed[1][1]
	return ok, fmt.Sprintf("%d different pixels, maximum channel difference %d", pixels, peak)
}

func runReference(t testCase, rawURL string, timeout time.Duration, tr http.RoundTripper) (res testResult) {
	start := time.Now()
	res.Test, res.Status = t.url, "ERROR"
	defer func() {
		res.Duration = time.Since(start).Milliseconds()
		if v := recover(); v != nil {
			res.Status, res.Message = "CRASH", ptr(fmt.Sprintf("panic: %v", v))
		}
	}()
	if t.refs.unsupported != "" {
		res.Message = ptr("unsupported reference test: " + t.refs.unsupported)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	render := func(u string) *image.RGBA {
		img, err := renderReference(ctx, u, timeout, tr)
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
				res.Status = "TIMEOUT"
			}
			res.Message = ptr(fmt.Sprintf("%s: %v", u, err))
			return nil
		}
		return img
	}
	base, err := url.Parse(rawURL)
	if err != nil {
		res.Message = ptr(err.Error())
		return
	}
	img := render(rawURL)
	if img == nil {
		return
	}
	// One of the positive references must match, if there are any.
	// Every negative reference must differ.
	var matches, matched bool
	var failures []string
	for _, link := range t.refs.links {
		u, err := base.Parse(link[0])
		if err != nil {
			res.Message = ptr(err.Error())
			return
		}
		ref := render(u.String())
		if ref == nil {
			return
		}
		same, detail := compareReference(img, ref, t.refs.tolerance(t.url, link))
		if link[1] == "==" {
			matches = true
			matched = matched || same
		} else if same {
			res.Status, res.Message = "FAIL", ptr(link[0]+" unexpectedly matched ("+detail+")")
			return
		}
		if !same && link[1] == "==" {
			failures = append(failures, link[0]+" ("+detail+")")
		}
	}
	res.Status = "PASS"
	if matches && !matched {
		res.Status, res.Message = "FAIL", ptr(strings.Join(failures, ", "))
	}
	return
}

func renderReference(ctx context.Context, rawURL string, timeout time.Duration, tr http.RoundTripper) (*image.RGBA, error) {
	b := browser.New(browser.Options{Transport: tr, Cache: browser.MemoryCache(), NavigationTimeout: timeout,
		ScriptTimeout: timeout, Logger: slog.New(slog.DiscardHandler), ViewportWidth: 800, ViewportHeight: 600,
		LoadImages: true, LoadFonts: true})
	defer b.Close()
	p := b.NewPage()
	p.SetDeviceScaleFactor(1)
	p.SetDialogBehavior(true, "")
	var status atomic.Int32
	p.Subscribe(func(ev browser.Event) {
		if n, ok := ev.(browser.NavigatedEvent); ok && !n.SameDocument {
			status.Store(int32(n.Status))
		}
	})
	if err := p.Navigate(ctx, rawURL); err != nil {
		return nil, err
	}
	if code := status.Load(); code >= 400 {
		return nil, fmt.Errorf("HTTP %d", code)
	}
	screenshot := func() (*image.RGBA, error) {
		return p.ScreenshotImage(ctx, browser.ScreenshotOptions{Scale: 1})
	}
	// The first paint also resolves pending images and web fonts. A
	// reftest-wait script may make further changes on TestRendered.
	img, err := screenshot()
	if err != nil {
		return nil, err
	}
	expr := `(() => {
		const root=document.documentElement;
		if (!root.classList.contains("reftest-wait")) return false;
		root.dispatchEvent(new Event("TestRendered", {bubbles:true}));
		return true;
	})()`
	for {
		var waiting bool
		var scriptErr error
		if err := p.Do(func(c *browser.Context) {
			if c == nil {
				scriptErr = errors.New("no document")
				return
			}
			v, err := c.Evaluate(expr)
			scriptErr = err
			if err == nil {
				waiting = v.Truthy()
			}
		}); err != nil {
			return nil, err
		}
		if scriptErr != nil {
			return nil, scriptErr
		}
		if !waiting {
			if img != nil {
				return img, nil
			}
			return screenshot()
		}
		img = nil
		expr = `document.documentElement.classList.contains("reftest-wait")`
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
}
