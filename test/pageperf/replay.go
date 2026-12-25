package main

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
)

// replay is a transport that answers requests from a directory of recorded
// responses, so that runs measure the browser, not the network or what the
// site serves this minute. With record, a request it has no response for goes
// to the network and is kept; without, it fails as an unreachable host does.
type replay struct {
	dir    string
	record bool
	next   http.RoundTripper

	hits, misses atomic.Int64
}

func (r *replay) RoundTrip(req *http.Request) (*http.Response, error) {
	var body []byte
	if req.Body != nil {
		var err error
		body, err = io.ReadAll(req.Body)
		req.Body.Close()
		if err != nil {
			return nil, err
		}
	}
	exact := r.file(req.Method, req.URL.String(), body)
	// Some resources carry cache busters. Documents and executable
	// resources need their full URL even when recording. For example a
	// script may request its next stage at the same path with a new query.
	var loose, legacy string
	switch req.Header.Get("Sec-Fetch-Dest") {
	case "document", "frame", "iframe", "script", "worker", "sharedworker", "serviceworker", "audioworklet", "paintworklet":
	default:
		// A prefetch with destination "empty" can become the response
		// of a later script or navigation through the HTTP cache.
		if req.Header.Get("Sec-Purpose") != "prefetch" && (req.URL.RawQuery != "" || len(body) != 0) {
			base, _, _ := strings.Cut(req.URL.String(), "?")
			// A fallback must never replace a real queryless response.
			legacy = r.file(req.Method, base, nil)
			loose = legacy + ".fallback"
			if r.record {
				legacy = ""
			}
		}
	}
	for _, name := range [...]string{exact, loose, legacy} {
		if name == "" {
			continue
		}
		data, err := os.ReadFile(name)
		if err != nil {
			continue
		}
		res, err := http.ReadResponse(bufio.NewReader(bytes.NewReader(data)), req)
		if err != nil {
			continue
		}
		r.hits.Add(1)
		return res, nil
	}
	r.misses.Add(1)
	if !r.record {
		return nil, &os.PathError{Op: "replay", Path: req.URL.String(), Err: os.ErrNotExist}
	}
	out := req.Clone(req.Context())
	if body != nil {
		out.Body, out.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
	}
	res, err := r.next.RoundTrip(out)
	if err != nil {
		return nil, err
	}
	data, err := io.ReadAll(res.Body)
	res.Body.Close()
	if err != nil {
		return nil, err
	}
	res.Body, res.ContentLength, res.TransferEncoding = io.NopCloser(bytes.NewReader(data)), int64(len(data)), nil
	res.Header.Del("Content-Length")
	// (written as HTTP/1.1, whose reader wants a request to know a HEAD by)
	keep := *res
	keep.Proto, keep.ProtoMajor, keep.ProtoMinor, keep.Request = "HTTP/1.1", 1, 1, req
	var buf bytes.Buffer
	if err := keep.Write(&buf); err == nil {
		r.keep(exact, buf.Bytes())
		if loose != "" {
			if _, err := os.Stat(loose); err != nil {
				r.keep(loose, buf.Bytes())
			}
		}
	}
	res.Body = io.NopCloser(bytes.NewReader(data))
	return res, nil
}

func (r *replay) file(method, url string, body []byte) string {
	h := sha256.New()
	io.WriteString(h, method+" "+url+"\n")
	h.Write(body)
	return filepath.Join(r.dir, hex.EncodeToString(h.Sum(nil)[:16]))
}

// keep writes a file as one step: runs may share the directory.
func (r *replay) keep(name string, data []byte) {
	f, err := os.CreateTemp(r.dir, "tmp-")
	if err != nil {
		return
	}
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(f.Name(), name)
	}
	if err != nil {
		os.Remove(f.Name())
	}
}
