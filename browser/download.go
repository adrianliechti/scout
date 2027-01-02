package browser

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"
	"unicode"
)

// ErrDownload is returned by Page.Navigate when a download takes the place
// of a navigation. The existing document and history stay in place.
var ErrDownload = errors.New("navigation became a download")

// Download is a response offered to Options.Download. Name is a suggested
// file name, never a destination. Size is -1 for an unknown length.
// The browser closes Body when the callback returns.
type Download struct {
	URL, Name, ContentType string
	Size                   int64
	Body                   io.ReadCloser
}

// downloadRequest records the policy on the page loop before a frame
// fetch can move to a network goroutine.
type downloadRequest struct {
	origin string
	name   *string // present for a same-origin <a download>, even if empty
	source ActionSource
}

func (req *navRequest) downloadPolicy(b *Browser, src *Context) *downloadRequest {
	if b.opts.Download == nil || !req.userNav() || req.histEntry != nil ||
		(req.url.Scheme != "http" && req.url.Scheme != "https") {
		return nil
	}
	if src != nil && !src.downloadsAllowed() {
		return nil
	}
	d := &downloadRequest{origin: urlOrigin(req.url), name: req.downloadName}
	if src != nil {
		d.source = src.actionSource()
	}
	return d
}

func (c *Context) downloadsAllowed() bool { return !c.sandboxed(sandboxDownloads) }

// A download attribute cannot choose a name for a cross-origin response.
// For a redirect to a file host, use that host's disposition or URL.
func (r *downloadRequest) file(u *url.URL, status int, h http.Header, size int64, body io.ReadCloser) *Download {
	if status < 200 || status >= 300 || status == 204 || status == 205 || status == 206 {
		return nil
	}
	disposition, params, _ := mime.ParseMediaType(h.Get("Content-Disposition"))
	ct := h.Get("Content-Type")
	explicit := r.name != nil && r.origin == urlOrigin(u)
	if !explicit && disposition != "attachment" {
		switch mimeOf(ct) {
		case "application/octet-stream", "application/zip", "application/gzip", "application/x-gzip",
			"application/x-tar", "application/x-7z-compressed", "application/vnd.rar", "application/x-rar-compressed":
		default:
			return nil
		}
	}
	name := params["filename"]
	if name == "" && explicit {
		name = *r.name
	}
	if name == "" {
		name = path.Base(u.Path)
	}
	return &Download{URL: u.String(), Name: downloadFilename(name), ContentType: ct, Size: size, Body: body}
}

func downloadFilename(name string) string {
	name = path.Base(strings.ReplaceAll(name, "\\", "/"))
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) || strings.ContainsRune(`<>:"/\|?*`, r) {
			return '_'
		}
		return r
	}, name)
	name = strings.Trim(name, " .")
	if name == "" || name == "_" {
		return "download"
	}
	return name
}

// Keep navigation deadlines through redirects and headers. Once a file
// takes over, the picker and transfer may outlive both the deadline and tab.
func (p *Page) loadNavigation(parent context.Context, r resourceRequest) (*resourceResponse, error) {
	b := p.b
	if r.download == nil {
		ctx, cancel := context.WithTimeout(parent, b.opts.NavigationTimeout)
		defer cancel()
		return p.doRequest(ctx, r)
	}
	ctx, cancel := context.WithCancel(b.downloadCtx)
	timer := time.AfterFunc(b.opts.NavigationTimeout, cancel)
	stop := context.AfterFunc(parent, cancel)
	res, err := p.doRequest(ctx, r)
	timer.Stop()
	if !stop() && err == nil {
		if res.download != nil {
			res.download.Body.Close()
		}
		err = parent.Err()
	}
	if err != nil || res.download == nil {
		cancel()
		return res, err
	}
	source := r.download.source
	source.PageID = p.tab().ID
	if err := b.mayDownload(source, res.download); err != nil { // hooks.go
		res.download.Body.Close()
		cancel()
		return nil, fmt.Errorf("%w: %w", ErrDownload, err)
	}
	go func() {
		defer cancel()
		b.saveDownload(ctx, *res.download)
	}()
	return nil, ErrDownload
}

func (b *Browser) saveDownload(ctx context.Context, d Download) {
	defer b.recoverLoad("download", nil)
	defer d.Body.Close()
	if err := b.opts.Download(ctx, d); err != nil && ctx.Err() == nil {
		b.log.Warn("download failed", "name", d.Name, "err", err)
	}
}

// Resolve a blob now, before a click handler can revoke its object URL.
func (c *Context) downloadLocal(u *url.URL, name string) {
	var body []byte
	var typ string
	switch u.Scheme {
	case "blob":
		entry, ok := c.localBlob(u.String())
		if !ok {
			return
		}
		body, typ = entry.data, entry.typ
	case "data":
		res, err := fetchDataURL(u)
		if err != nil {
			return
		}
		body, typ = res.body, res.headers.Get("Content-Type")
	}
	source := c.actionSource()
	c.consumeActivation()
	b := c.page.b
	d := Download{
		URL: u.String(), Name: downloadFilename(name), ContentType: typ,
		Size: int64(len(body)), Body: io.NopCloser(bytes.NewReader(body)),
	}
	go func() {
		if b.mayDownload(source, &d) == nil { // hooks.go
			b.saveDownload(b.downloadCtx, d)
		}
	}()
}
