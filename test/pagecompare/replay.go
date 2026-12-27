package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/json/jsontext"
	"io"
	"net/http"
	"strings"

	"github.com/adrianliechti/scout/test/internal/replay"
)

// A snapshot retains the page's URL and origin. Local fixtures still
// come from our own HTTP server, even when replaying remote resources.
type source struct {
	local, url, doc string
	tr              *replay.Transport
}

func (s *source) target(req *http.Request) bool {
	return s.url != "" && req.Method == "GET" && req.URL.String() == s.url
}

func (s *source) RoundTrip(req *http.Request) (*http.Response, error) {
	if s.target(req) {
		return &http.Response{Request: req, StatusCode: 200, Status: "200 OK", Header: http.Header{"Content-Type": {"text/html; charset=utf-8"}}, Body: io.NopCloser(strings.NewReader(s.doc)), ContentLength: int64(len(s.doc))}, nil
	}
	if req.URL.Host == s.local || s.tr == nil {
		return http.DefaultTransport.RoundTrip(req)
	}
	return s.tr.RoundTrip(req)
}

// replay serves Chrome's requests from the same responses as scout.
// Fetch commands wait on the CDP reader so each paused request is handled
// off that goroutine, including any simulated latency.
func (c *chrome) replay(ctx context.Context, src *source) error {
	c.mu.Lock()
	c.paused = func(raw jsontext.Value) {
		var ev struct {
			RequestID    string
			ResourceType string
			Request      struct{ Method, URL, PostData string }
		}
		if json.Unmarshal(raw, &ev) != nil {
			return
		}
		p := map[string]any{"requestId": ev.RequestID}
		method := "Fetch.failRequest"
		req, err := http.NewRequestWithContext(ctx, ev.Request.Method, ev.Request.URL, strings.NewReader(ev.Request.PostData))
		if err == nil && !src.target(req) && (src.tr == nil || req.URL.Host == src.local) {
			method = "Fetch.continueRequest"
		} else if err == nil {
			dest := strings.ToLower(ev.ResourceType)
			if dest == "stylesheet" {
				dest = "style"
			}
			req.Header.Set("Sec-Fetch-Dest", dest)
			res, err := src.RoundTrip(req)
			if err == nil {
				defer res.Body.Close()
				if b, err := io.ReadAll(res.Body); err == nil {
					method = "Fetch.fulfillRequest"
					p["responseCode"] = res.StatusCode
					p["body"] = base64.StdEncoding.EncodeToString(b)
					var headers []map[string]string
					for k, vv := range res.Header {
						if k == "Transfer-Encoding" || k == "Content-Length" || k == "Connection" {
							continue
						}
						for _, v := range vv {
							headers = append(headers, map[string]string{"name": k, "value": v})
						}
					}
					p["responseHeaders"] = headers
				}
			}
		}
		if method == "Fetch.failRequest" {
			p["errorReason"] = "Failed"
		}
		_ = c.call(ctx, method, p, nil)
	}
	c.mu.Unlock()
	patterns := []map[string]string{{"urlPattern": "http://*"}, {"urlPattern": "https://*"}}
	if src.tr == nil {
		patterns = []map[string]string{{"resourceType": "Document"}}
	}
	return c.call(ctx, "Fetch.enable", map[string]any{"patterns": patterns}, nil)
}
