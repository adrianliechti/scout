package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"sync"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/js"
)

// scoutPage is one scout page, loaded the way chrome.load loads Chrome's.
type scoutPage struct {
	b *browser.Browser
	p *browser.Page

	mu     sync.Mutex
	errors []pageError
	status int
}

func newScout(o options) *scoutPage {
	b := browser.New(browser.Options{
		SystemFonts:       o.systemFonts,
		Transport:         o.transport,
		ViewportWidth:     o.w,
		ViewportHeight:    o.h,
		NavigationTimeout: o.timeout,
		LoadFonts:         true, // (geometry with web fonts, as Chrome's)
		LoadImages:        true, // (and with the images that fail to load)
		PrefersDark:       o.dark,
		Logger:            slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	pp := &scoutPage{b: b, p: b.NewPage()}
	// Chrome renders at a device scale factor of 1 (chrome.load); scout's
	// Mac profile would have 2, and match (min-resolution: 2dppx) and
	// (color-gamut: p3) where Chrome does not.
	pp.p.SetDeviceScaleFactor(1)
	pp.p.Subscribe(func(ev browser.Event) {
		if n, ok := ev.(browser.NavigatedEvent); ok && !n.SameDocument {
			pp.mu.Lock()
			pp.status = n.Status
			pp.mu.Unlock()
		}
		if e, ok := ev.(browser.ExceptionEvent); ok {
			stack := e.Stack
			// the stack repeats the message on its first line
			if first, rest, ok := strings.Cut(stack, "\n"); ok && strings.Contains(first, e.Message) {
				stack = rest
			} else if !ok && strings.Contains(stack, e.Message) {
				stack = ""
			}
			pp.mu.Lock()
			pp.errors = append(pp.errors, pageError{e.Message, stack})
			pp.mu.Unlock()
		}
	})
	return pp
}

func (pp *scoutPage) pageErrors() []pageError {
	pp.mu.Lock()
	defer pp.mu.Unlock()
	return append([]pageError(nil), pp.errors...)
}

func (pp *scoutPage) close() { pp.b.Close() }

func (pp *scoutPage) load(ctx context.Context, o options, url string) error {
	if o.noJS {
		pp.p.SetScriptsEnabled(false)
	}
	lctx, cancel := context.WithTimeout(ctx, o.timeout)
	err := pp.p.Navigate(lctx, url)
	cancel()
	if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil && o.recording == "" {
		fmt.Fprintf(errOut, "pagecompare: scout: no load event after %s, comparing anyway\n", o.timeout)
	} else if err != nil {
		return err
	}
	if err := sleep(ctx, o.wait); err != nil {
		return err
	}
	pp.mu.Lock()
	defer pp.mu.Unlock()
	if pp.status >= 400 {
		return fmt.Errorf("document returned HTTP %d", pp.status)
	}
	return nil
}

// eval evaluates an expression that returns a string. It works with the
// page's scripts disabled, like CDP's Runtime.evaluate.
func (pp *scoutPage) eval(expr string) (string, error) {
	var out string
	var evalErr error
	err := pp.p.Do(func(c *browser.Context) {
		if c == nil {
			evalErr = errors.New("scout: no document")
			return
		}
		var v js.Value
		v, evalErr = c.Evaluate(expr)
		if evalErr == nil {
			out = v.String()
		}
	})
	if err != nil {
		return "", err
	}
	return out, evalErr
}

func (pp *scoutPage) screenshot(ctx context.Context, o options) ([]byte, error) {
	return pp.p.Screenshot(ctx, browser.ScreenshotOptions{Format: "png", FullPage: o.full, MaxHeight: o.maxHeight, Scale: 1})
}

// snapshotJS turns the loaded document into static HTML both browsers can
// render from the same bytes: scripts go, a <base> keeps relative URLs
// pointing at the original page, style sheets that scripts filled through
// the CSSOM (CSS-in-JS libraries call insertRule) get their rules written
// out as text, and linked style sheets become <style> elements, so Chrome
// needs none of the site's files but images (bot protection may refuse it
// them). A linked sheet's element holds a /*pc-sheet:N*/ marker and the
// rules scout loaded; snapshot replaces them with the sheet's own text
// when it can fetch it, so that both browsers parse what the site wrote
// (scout's serialization leaves out what scout dropped). It is a function
// of scripted: whether the page was loaded with scripts, whose <noscript>
// content must then not show once both browsers render the copy without
// them. It returns {html, links: [href], inline: [text]}.
const snapshotJS = `((scripted) => {
  const abs = (text, base) => text.replace(/url\(\s*(["']?)(.*?)\1\s*\)/g, (m, q, u) => {
    if (/^(data:|#)/i.test(u)) return m;
    try { return 'url("' + new URL(u, base).href + '")'; } catch (e) { return m; }
  });
  const sheetText = (sheet, depth) => {
    const base = sheet.href || document.baseURI;
    const out = [];
    for (const r of sheet.cssRules) {
      if (r.type === 3 && r.styleSheet && depth < 8) { // @import
        const inner = sheetText(r.styleSheet, depth + 1);
        const media = r.media && r.media.mediaText;
        out.push(media ? '@media ' + media + ' {\n' + inner + '\n}' : inner);
      } else {
        out.push(abs(r.cssText, base));
      }
    }
    return out.join('\n');
  };
  const links = [], inline = [];
  for (const l of document.querySelectorAll('link[rel~="stylesheet" i]')) {
    try {
      if (!l.sheet) continue;
      const s = document.createElement('style');
      if (l.media) s.media = l.media;
      s.textContent = '/*pc-sheet:' + links.length + '*/\n' + sheetText(l.sheet, 0);
      links.push(l.href);
      l.replaceWith(s);
    } catch (e) {}
  }
  for (const s of document.querySelectorAll('style')) {
    try {
      if (s.textContent.startsWith('/*pc-sheet:')) continue;
      const rules = s.sheet ? [...s.sheet.cssRules].map(r => r.cssText).join('\n') : '';
      if (rules && s.textContent.trim().length < rules.length / 2) s.textContent = rules;
      else if (s.textContent.trim()) inline.push(s.textContent);
    } catch (e) {}
  }
  const baseURL = document.baseURI;
  for (const s of document.querySelectorAll(scripted ? 'script, base, noscript' : 'script, base')) s.remove();
  // (through Element.prototype: a bot check may trap an element's own
  // properties, as walmart.com's does on an iframe, whose attributes is
  // then undefined)
  const attrNames = Element.prototype.getAttributeNames, removeAttr = Element.prototype.removeAttribute;
  for (const el of document.querySelectorAll('*')) {
    for (const n of attrNames.call(el)) if (/^on/i.test(n)) removeAttr.call(el, n);
  }
  // (which lazy images load depends on how far each browser gets to scroll)
  for (const i of document.querySelectorAll('img[loading]')) removeAttr.call(i, 'loading');
  // (Chrome turns scripts off in the page's own process only: the frames of
  // other sites, such as consent dialogs, would run theirs there)
  for (const f of document.querySelectorAll('iframe')) f.setAttribute('sandbox', '');
  const head = document.head || document.documentElement;
  const base = document.createElement('base');
  base.href = baseURL;
  head.prepend(base);
  const d = document.doctype;
  const quoted = s => s.includes('"') ? "'" + s + "'" : '"' + s + '"';
  const dt = d ? '<!DOCTYPE ' + d.name +
    (d.publicId ? ' PUBLIC ' + quoted(d.publicId) : d.systemId ? ' SYSTEM' : '') +
    (d.systemId ? ' ' + quoted(d.systemId) : '') + '>' : '';
  return JSON.stringify({ html: dt + document.documentElement.outerHTML, links, inline });
})`

// sheetSrc is a style sheet of a snapshot: its URL ("" for a <style>
// element) and text, the site's own when it could be fetched.
type sheetSrc struct {
	URL  string `json:"url"`
	Text string `json:"-"`
	Raw  bool   `json:"raw"` // the site's text (else scout's serialization)
}

// snap is a snapshot: its HTML, its style sheets and the errors the page
// threw in scout while it loaded.
type snap struct {
	html   string
	sheets []sheetSrc
	errors []pageError
	status int
}

// snapshot loads url in scout (scripts per o.noJS) and returns static HTML.
func snapshot(ctx context.Context, o options, url string) (snap, error) {
	pp := newScout(o)
	defer pp.close()
	if err := pp.load(ctx, o, url); err != nil {
		return snap{}, err
	}
	errs := pp.pageErrors()
	if !o.noJS {
		pp.p.SetScriptsEnabled(false)
	}
	out, err := pp.eval(snapshotJS + "(" + strconv.FormatBool(!o.noJS) + ")")
	if err != nil {
		return snap{}, err
	}
	var r struct {
		HTML   string   `json:"html"`
		Links  []string `json:"links"`
		Inline []string `json:"inline"`
	}
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		return snap{}, err
	}
	s := snap{html: r.HTML, errors: errs}
	for i, href := range r.Links {
		marker := "/*pc-sheet:" + strconv.Itoa(i) + "*/"
		at := strings.Index(s.html, marker)
		if at < 0 {
			continue
		}
		end := strings.Index(s.html[at:], "</style>")
		if end < 0 {
			continue
		}
		end += at
		src := sheetSrc{URL: href, Text: s.html[at+len(marker) : end]}
		if text, ok := fetchCSS(ctx, o.transport, href); ok {
			src.Text, src.Raw = text, true
			body := absCSS(text, href)
			body = strings.ReplaceAll(body, "</style", `<\/style`)
			s.html = s.html[:at] + body + s.html[end:]
		}
		s.sheets = append(s.sheets, src)
	}
	for _, t := range r.Inline {
		s.sheets = append(s.sheets, sheetSrc{Text: t, Raw: true})
	}
	return s, nil
}
