package browser

import (
	"net/http"
	"net/url"
)

// Fetch metadata request headers (Fetch Metadata §2) of the requests the
// page makes itself — navigations and the scripts, style sheets, images and
// workers its documents load — sent the way Chromium and Firefox send them:
// to potentially trustworthy URLs only, with Sec-Fetch-Site recomputed on
// every redirect. Script-made requests (fetch, XHR) set theirs in
// buildRequest (netreq.go).

// setFetchMetadata adds r's Sec-Fetch-* headers to h, unless r has no
// destination or h already carries them, and hooks r's redirects to keep
// them right.
func setFetchMetadata(r *resourceRequest, h http.Header) {
	if r.dest == "" || h.Get("Sec-Fetch-Mode") != "" {
		return
	}
	mode := r.mode
	if mode == "" {
		mode = "no-cors"
	}
	initiator, dest, user := r.initiator, r.dest, r.userNav
	site := ""
	apply := func(h http.Header, u *url.URL) {
		// Every URL of the chain counts, a hop to a URL that gets no
		// headers (an http: one) as well.
		if initiator == nil {
			site = "none" // the user's own navigation, through every redirect
		} else {
			site = fetchSite(initiator, u, site)
		}
		if !metadataTarget(u) {
			for _, k := range []string{"Sec-Fetch-Site", "Sec-Fetch-Mode", "Sec-Fetch-User", "Sec-Fetch-Dest"} {
				h.Del(k)
			}
			return
		}
		h.Set("Sec-Fetch-Site", site)
		h.Set("Sec-Fetch-Mode", mode)
		if user {
			h.Set("Sec-Fetch-User", "?1")
		}
		h.Set("Sec-Fetch-Dest", dest)
	}
	apply(h, r.url)
	prev := r.onRedirect
	r.onRedirect = func(req *http.Request, via []*http.Request) error {
		if prev != nil {
			if err := prev(req, via); err != nil {
				return err
			}
		}
		apply(req.Header, req.URL)
		return nil
	}
}

// navigationAccept is the Accept header of a document request.
func (prof Profile) navigationAccept() string {
	if prof.Chromium {
		return "text/html,application/xhtml+xml,application/xml;q=0.9,image/avif,image/webp,image/apng,*/*;q=0.8,application/signed-exchange;v=b3;q=0.7"
	}
	return "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8"
}

// dest is the request destination of the navigation's document fetch.
func (req *navRequest) dest() string {
	if req.frameDest != "" {
		return req.frameDest
	}
	if req.nested {
		return "iframe"
	}
	return "document"
}

// userNav reports whether the navigation counts as user-activated for
// Sec-Fetch-User: one the user agent started (an address typed, a reload,
// its back button) or one whose initiator had transient activation (a
// click or key press on the page), not a script's own navigation.
func (req *navRequest) userNav() bool {
	return req.userActivated || req.browserUI && req.histEntry == nil
}
