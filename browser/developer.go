package browser

import (
	"net/url"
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
