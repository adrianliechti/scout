package browser

import (
	"bufio"
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"io"
	"net/http"
	"strings"

	"github.com/adrianliechti/scout/internal/codec/brotli"
	"github.com/adrianliechti/scout/internal/codec/zstd"
)

// codingTransport asks servers for compressed responses and decodes them,
// as net/http does for gzip alone, with the codings Chrome takes. (Text
// takes about a fifth less in br or zstd than in gzip.) A decoded response
// has no Content-Encoding and Content-Length, for what reads it on the way
// to the page, which gets to see them again (restoreCoding).
type codingTransport struct{ next http.RoundTripper }

func (t codingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	h := req.Header
	if h.Get("Accept-Encoding") != "" || h.Get("Range") != "" {
		return t.next.RoundTrip(req) // (the caller takes what it asked for)
	}
	req = req.Clone(req.Context())
	if potentiallyTrustworthy(req.URL) {
		req.Header.Set("Accept-Encoding", "gzip, deflate, br, zstd")
	} else {
		// (proxies on the way may not know the others)
		req.Header.Set("Accept-Encoding", "gzip, deflate")
	}
	res, err := t.next.RoundTrip(req)
	if err != nil || req.Method == http.MethodHead || res.Body == nil || res.Body == http.NoBody || res.StatusCode == http.StatusSwitchingProtocols {
		return res, err
	}
	if coding := contentCoding(res.Header.Get("Content-Encoding")); coding != "" {
		res.Body = &decodedBody{coding: coding, body: res.Body}
		for _, k := range codingHeaders {
			if vs := res.Header[k]; vs != nil {
				delete(res.Header, k)
				res.Header[strings.ToLower(k)] = vs
			}
		}
		res.ContentLength = -1
		res.Uncompressed = true
	}
	return res, nil
}

// codingHeaders describe a body as it was sent. codingTransport keeps them
// under their names in lower case, which net/http gives no header.
var codingHeaders = [...]string{"Content-Encoding", "Content-Length"}

// restoreCoding gives a response the headers back that codingTransport put
// aside, and reports whether that decoded the body.
func restoreCoding(h http.Header) bool {
	decoded := false
	for _, k := range codingHeaders {
		if vs, ok := h[strings.ToLower(k)]; ok {
			delete(h, strings.ToLower(k))
			h[k] = vs
			decoded = true
		}
	}
	return decoded
}

// contentCoding is the canonical name of a Content-Encoding that scout
// decodes, "" for others (and for none).
func contentCoding(header string) string {
	switch c := strings.ToLower(strings.TrimSpace(header)); c {
	case "gzip", "x-gzip":
		return "gzip"
	case "deflate", "br", "zstd":
		return c
	}
	return ""
}

// contentDecoder decodes r, which has a coding of contentCoding.
func contentDecoder(coding string, r io.Reader) (io.Reader, error) {
	switch coding {
	case "br":
		return brotli.NewReader(r), nil
	case "zstd":
		return zstd.NewReader(r), nil
	case "gzip":
		return gzip.NewReader(r)
	}
	// deflate: zlib, or without its header, as some servers send it
	b := bufio.NewReader(r)
	if h, _ := b.Peek(2); len(h) == 2 && h[0]&15 == 8 && (int(h[0])<<8|int(h[1]))%31 == 0 {
		return zlib.NewReader(b)
	}
	return flate.NewReader(b), nil
}

// decodedBody is a response body past its coding. The decoder starts with
// the first read: an empty body has none.
type decodedBody struct {
	coding string
	body   io.ReadCloser
	r      io.Reader
	err    error
}

func (d *decodedBody) Read(p []byte) (int, error) {
	if d.r == nil && d.err == nil {
		b := bufio.NewReader(d.body)
		if _, err := b.Peek(1); err != nil {
			d.err = err // (io.EOF: nothing to decode)
		} else {
			d.r, d.err = contentDecoder(d.coding, b)
		}
	}
	if d.err != nil {
		return 0, d.err
	}
	return d.r.Read(p)
}

func (d *decodedBody) Close() error { return d.body.Close() }

// decodeContent undoes a Content-Encoding that the transport left (it was
// not scout's own); codings scout does not know are left as they are.
func decodeContent(encoding string, body []byte) ([]byte, error) {
	coding := contentCoding(encoding)
	switch coding {
	case "":
		return body, nil
	case "br":
		return brotli.Decode(body, maxBodySize)
	}
	r, err := contentDecoder(coding, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	return io.ReadAll(io.LimitReader(r, maxBodySize))
}
