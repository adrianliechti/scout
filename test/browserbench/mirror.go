package main

import (
	"bytes"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// mirror is a transport that answers requests for the benchmarks from a
// directory laid out as the site is. With record, it fetches what the
// directory lacks, and keeps it; without, that is not found.
type mirror struct {
	dir    string
	record bool
	next   http.RoundTripper
}

func (m *mirror) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Body != nil {
		req.Body.Close()
	}
	if req.URL.Host != host {
		return nil, fmt.Errorf("%s: only %s is mirrored", req.URL, host)
	}
	name := path.Clean("/" + req.URL.Path)
	if strings.HasSuffix(req.URL.Path, "/") {
		name = path.Join(name, "index.html")
	}
	file := filepath.Join(m.dir, filepath.FromSlash(name))
	data, err := os.ReadFile(file)
	if err != nil && m.record {
		data, err = m.fetch(req.URL, file)
	}
	if err != nil {
		return respond(req, http.StatusNotFound, "text/plain", nil), nil
	}
	return respond(req, http.StatusOK, contentType(name), data), nil
}

func contentType(name string) string {
	switch ext := path.Ext(name); ext {
	case ".js", ".mjs":
		return "text/javascript"
	case ".wasm":
		return "application/wasm"
	default:
		if t := mime.TypeByExtension(ext); t != "" {
			return t
		}
		return "application/octet-stream"
	}
}

func respond(req *http.Request, status int, contentType string, body []byte) *http.Response {
	return &http.Response{
		Status: http.StatusText(status), StatusCode: status, Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
		Header: http.Header{"Content-Type": {contentType}}, ContentLength: int64(len(body)),
		Body: io.NopCloser(bytes.NewReader(body)), Request: req,
	}
}

// fetch gets a file of the site and keeps it, as one step: runs may share
// the directory.
func (m *mirror) fetch(u *url.URL, file string) ([]byte, error) {
	plain := *u
	plain.RawQuery, plain.Fragment = "", ""
	res, err := (&http.Client{Transport: m.next}).Get(plain.String())
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", &plain, res.Status)
	}
	data, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return nil, err
	}
	f, err := os.CreateTemp(filepath.Dir(file), "tmp-")
	if err != nil {
		return nil, err
	}
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(f.Name(), file)
	}
	if err != nil {
		os.Remove(f.Name())
	}
	return data, err
}
