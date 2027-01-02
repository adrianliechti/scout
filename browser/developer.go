package browser

import (
	"errors"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
)

// DeveloperSettings holds live, independent exceptions for trusted
// development pages. Its zero value and a nil pointer keep both checks on.
// Each browser using the same settings sees changes on the next request.
type DeveloperSettings struct {
	AllowLocalFiles atomic.Bool
	DisableCORS     atomic.Bool
}

func (b *Browser) corsDisabled() bool {
	return b.opts.Developer != nil && b.opts.Developer.DisableCORS.Load()
}

// Local pages can use file: resources. Network pages cannot turn a CORS
// exception into filesystem access. A top-level file must come from the
// browser UI (including reload and history), or another local page.
func (b *Browser) localFileAllowed(r *resourceRequest) bool {
	if b.opts.AllowFileURLs {
		return true // explicit trusted embedding or CLI option
	}
	document := r.typ == "Document" && r.dest == "document" && r.userNav
	if document && r.initiator == nil && b.opts.AllowFileDocument != nil && b.opts.AllowFileDocument(r.url.String()) {
		return true
	}
	if b.opts.Developer == nil || !b.opts.Developer.AllowLocalFiles.Load() {
		return false
	}
	if r.initiator != nil {
		return r.initiator.Scheme == "file"
	}
	return document
}

// Bind the directory to this top-level document at navigation time. A
// <base> element or a change to the address cannot move the boundary.
func (c *Context) openFileImages() {
	opts := &c.page.b.opts
	if !opts.AllowFileDocumentImages || opts.AllowFileDocument == nil || opts.AllowFileURLs {
		return
	}
	if (c.mimeType != "text/html" && c.mimeType != "application/xhtml+xml") || !opts.AllowFileDocument(c.url.String()) {
		return
	}
	path, ok := localFilePath(c.url)
	if !ok {
		return
	}
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return
	}
	c.fileImages = root
	c.onDispose = append(c.onDispose, func() { root.Close() })
}

var errFileDisabled = errors.New("file URLs are disabled")

// Only the image loader can use the document's directory. Root keeps
// the read inside it even when a path component is a symbolic link.
func (r *resourceRequest) fileImage() (*resourceResponse, error) {
	if r.typ != "Image" || r.dest != "image" || r.mode != "no-cors" || r.client == nil || r.client.fileImages == nil {
		return nil, errFileDisabled
	}
	path, ok := localFilePath(r.url)
	typ := mime.TypeByExtension(filepath.Ext(path))
	if !ok || !imageDocumentType(typ) {
		return nil, errFileDisabled
	}
	root := r.client.fileImages
	name, err := filepath.Rel(root.Name(), path)
	if err != nil || !filepath.IsLocal(name) {
		return nil, errFileDisabled
	}
	info, err := root.Stat(name)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxBodySize {
		return nil, errFileDisabled
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	body, err := readLimitedBody(f, info.Size(), maxBodySize)
	if err != nil {
		return nil, err
	}
	return &resourceResponse{url: r.url, status: 200, statusText: "OK", headers: http.Header{"Content-Type": {typ}}, body: body, opaqueFile: true}, nil
}

func localFilePath(u *url.URL) (string, bool) {
	if u.User != nil || u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
		return "", false
	}
	path := u.Path
	if runtime.GOOS == "windows" {
		// The URL path of a local drive starts with /C:/. Do not turn
		// a host or UNC path into a network share.
		path = strings.TrimPrefix(path, "/")
		if len(path) < 3 || path[1] != ':' || path[2] != '/' {
			return "", false
		}
	}
	path = filepath.FromSlash(path)
	return path, filepath.IsAbs(path)
}
