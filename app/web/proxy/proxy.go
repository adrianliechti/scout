// Package proxy lets Scout, running in a web page, load any site. A web
// page can only read the responses of other sites that allow it (CORS),
// and its host browser sets the cookies, the user agent and other headers
// of its requests, and follows redirects without telling. So Scout sends
// each request to the proxy, on the page's own site, which makes it as
// Scout asked and gives back the response as it came.
//
// A request to the proxy is a POST to its URL with the URL to fetch in the
// url query parameter, the request's method and headers in the
// X-Scout-Request header (Encode of a Request) and its body as the body. The
// response has the status and headers in the X-Scout-Response header
// (Encode of a Response) and the response body, decoded, as the body. The
// proxy does not follow redirects: Scout does. A GET or HEAD tells whether
// a proxy is there (204).
package proxy

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// The headers that carry a Request and a Response.
const (
	RequestHeader  = "X-Scout-Request"
	ResponseHeader = "X-Scout-Response"
)

// MaxBody bounds the body of a request.
const MaxBody = 64 << 20

// Request is the request to make.
type Request struct {
	Method string
	Header http.Header
}

// Response is the response, or the error that prevented one.
type Response struct {
	Status int
	Header http.Header
	Error  string `json:",omitempty"`
}

// Encode encodes v as the value of a header: base64 of its JSON.
func Encode(v any) string {
	data, _ := json.Marshal(v)
	return base64.StdEncoding.EncodeToString(data)
}

// Decode decodes a header that Encode wrote into v.
func Decode(value string, v any) error {
	data, err := base64.StdEncoding.DecodeString(value)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, v)
}

// Handler serves the proxy with client (nil: one of its own). The client
// must not follow redirects.
//
// It fetches any URL for whoever can reach it: serve it on a loopback
// address. It only takes requests from pages of its own site, as browsers
// mark them, so that other sites the user visits cannot use it. And it
// sees requests in the end through the page's host: to keep sites from
// using it through a DNS name of theirs that resolves to the loopback
// address, accept only the host names the page is served under.
func Handler(client *http.Client) http.Handler {
	if client == nil {
		client = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}}
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead:
			w.WriteHeader(http.StatusNoContent)
			return
		case http.MethodPost:
		default:
			w.Header().Set("Allow", "GET, HEAD, POST")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		// Another site's page can't send RequestHeader without a preflight,
		// which the proxy doesn't answer; browsers mark where requests come
		// from besides.
		if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		var req Request
		if err := Decode(r.Header.Get(RequestHeader), &req); err != nil || req.Method == "" {
			http.Error(w, "missing or invalid "+RequestHeader, http.StatusBadRequest)
			return
		}
		target, err := url.Parse(r.URL.Query().Get("url"))
		if err != nil || (target.Scheme != "http" && target.Scheme != "https") || target.Host == "" {
			http.Error(w, "url must be an http or https URL", http.StatusBadRequest)
			return
		}
		var body io.Reader
		if r.ContentLength != 0 {
			body = http.MaxBytesReader(w, r.Body, MaxBody)
		}
		out, err := http.NewRequestWithContext(r.Context(), req.Method, target.String(), body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		out.ContentLength = r.ContentLength
		out.Header = withoutHopHeaders(req.Header)
		if host := out.Header.Get("Host"); host != "" {
			out.Host = host
			out.Header.Del("Host")
		}
		w.Header().Set("Cache-Control", "no-store")
		resp, err := client.Do(out)
		if err != nil {
			w.Header().Set(ResponseHeader, Encode(Response{Error: err.Error()}))
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		w.Header().Set(ResponseHeader, Encode(Response{Status: resp.StatusCode, Header: withoutHopHeaders(resp.Header)}))
		w.Header().Set("Content-Type", "application/octet-stream")
		w.WriteHeader(http.StatusOK)
		// Pass the body on as it comes (a stream of events, a long poll).
		flush := http.NewResponseController(w)
		buf := make([]byte, 32<<10)
		for {
			n, err := resp.Body.Read(buf)
			if n > 0 {
				if _, werr := w.Write(buf[:n]); werr != nil {
					return
				}
				_ = flush.Flush()
			}
			if err != nil {
				return
			}
		}
	})
}

// withoutHopHeaders is h without the headers of one connection, which the
// proxy's connections have their own of.
func withoutHopHeaders(h http.Header) http.Header {
	h = h.Clone()
	if h == nil {
		return http.Header{}
	}
	for _, field := range h.Values("Connection") {
		for name := range strings.SplitSeq(field, ",") {
			h.Del(strings.TrimSpace(name))
		}
	}
	for _, name := range []string{"Connection", "Keep-Alive", "Proxy-Authenticate", "Proxy-Authorization",
		"Proxy-Connection", "Te", "Trailer", "Transfer-Encoding", "Upgrade"} {
		h.Del(name)
	}
	return h
}
