package browser

import (
	"bytes"
	"context"
	"errors"
	"image"
	"net/url"
	"strings"

	"golang.org/x/image/draw"

	"github.com/adrianliechti/scout/internal/codec/ico"
	"github.com/adrianliechti/scout/paint"
)

// FaviconURL returns the document's preferred tab icon. Only a browser
// window asks for it, so automation and screenshots make no extra requests.
func (c *Context) FaviconURL() string {
	var best string
	score := 0
	if head := docHead(c.doc); head != nil {
		for n := head.FirstChild; n != nil; n = n.NextSibling {
			if !isHTMLTag(n, "link") || !hasToken(attr(n, "rel"), "icon") || strings.TrimSpace(attr(n, "href")) == "" {
				continue
			}
			u, err := c.resolve(attr(n, "href"))
			if err != nil || !iconScheme(u) {
				continue
			}
			rank := 1
			sizes := attr(n, "sizes")
			if hasToken(sizes, "32x32") || hasToken(sizes, "any") || strings.EqualFold(attr(n, "type"), "image/svg+xml") {
				rank = 2
			}
			if rank >= score {
				score, best = rank, u.String()
			}
		}
	}
	if best == "" && (c.url.Scheme == "http" || c.url.Scheme == "https") {
		return c.url.ResolveReference(&url.URL{Path: "/favicon.ico"}).String()
	}
	return best
}

func iconScheme(u *url.URL) bool {
	return u.Scheme == "http" || u.Scheme == "https" || u.Scheme == "data"
}

// LoadFavicon fetches a URL from Context.FaviconURL off the event loop.
// The result is a 32x32 premultiplied RGBA bitmap for a 16pt tab icon.
func (p *Page) LoadFavicon(ctx context.Context, raw string) (*image.RGBA, error) {
	u, err := url.Parse(raw)
	if err != nil || !iconScheme(u) {
		return nil, errors.New("invalid icon URL")
	}
	res, err := p.doRequest(ctx, resourceRequest{url: u, typ: "Image", dest: "image", site: p.cookies.Load()})
	if err != nil {
		return nil, err
	}
	if res.status < 200 || res.status >= 300 || len(res.body) > 4<<20 {
		return nil, errors.New("icon unavailable")
	}
	const size = 32
	var src image.Image
	data := res.body
	switch {
	case ico.IsIcon(data):
		src, err = ico.Decode(data, size)
	case strings.Contains(res.headers.Get("Content-Type"), "svg") || looksLikeSVG(data):
		if svg := parseSVGImage(data, u.Fragment); svg != nil {
			return svg.Render(size, size), nil
		}
	default:
		// Tab icons are static. Bound the dimensions before decoding.
		if cfg, e := paint.DecodeConfig(data); e == nil && cfg.Width > 0 && cfg.Height > 0 && cfg.Width <= 2048 && cfg.Height <= 2048 {
			if len(data) >= 12 && string(data[4:8]) == "ftyp" {
				src, err = paint.Decode(data)
			} else {
				src, _, err = image.Decode(bytes.NewReader(data))
			}
		}
	}
	if err != nil {
		return nil, err
	}
	if src == nil || src.Bounds().Empty() {
		return nil, errors.New("invalid icon image")
	}
	dst := image.NewRGBA(image.Rect(0, 0, size, size))
	bounds := src.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	side := max(w, h)
	w, h = max(1, w*size/side), max(1, h*size/side)
	x, y := (size-w)/2, (size-h)/2
	draw.CatmullRom.Scale(dst, image.Rect(x, y, x+w, y+h), src, bounds, draw.Src, nil)
	return dst, nil
}
