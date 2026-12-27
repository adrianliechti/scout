// Package replay shares recorded HTTP responses between pageperf and pagecompare.
package replay

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

// Transport is a transport that answers requests from a directory of recorded
// responses, so that runs measure the browser, not the network or what the
// site serves this minute. With record, a request it has no response for goes
// to the network and is kept; without, it fails as an unreachable host does.
type Transport struct {
	Dir    string
	Record bool
	Next   http.RoundTripper
	Delay  Delay

	Hits, Misses atomic.Int64
}

func (r *Transport) RoundTrip(req *http.Request) (*http.Response, error) {
	var body []byte
	if req.Body != nil {
		var err error
		body, err = io.ReadAll(req.Body)
		req.Body.Close()
		if err != nil {
			return nil, err
		}
	}
	// The fragment belongs to the document, not the HTTP request.
	// One recorded iframe may be shown with several theme fragments.
	raw := req.URL.String()
	target, _, hasFragment := strings.Cut(raw, "#")
	exact := r.file(req.Method, target, body)
	var oldExact string
	if hasFragment && !r.Record {
		oldExact = r.file(req.Method, raw, body) // older recordings
	}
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
			base, _, _ := strings.Cut(target, "?")
			// A fallback must never replace a real queryless response.
			legacy = r.file(req.Method, base, nil)
			loose = legacy + ".fallback"
			if r.Record {
				legacy = ""
			}
		}
	}
	for _, name := range [...]string{exact, oldExact, loose, legacy} {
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
		r.Hits.Add(1)
		if err := r.Delay.wait(req.Context(), req.Header.Get("Sec-Fetch-Dest")); err != nil {
			res.Body.Close()
			return nil, err
		}
		return res, nil
	}
	r.Misses.Add(1)
	if !r.Record {
		return nil, &os.PathError{Op: "replay", Path: req.URL.String(), Err: os.ErrNotExist}
	}
	out := req.Clone(req.Context())
	if body != nil {
		out.Body, out.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
	}
	res, err := r.Next.RoundTrip(out)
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
	if err := keep.Write(&buf); err != nil {
		return nil, err
	}
	if err := r.keep(exact, buf.Bytes()); err != nil {
		return nil, err
	}
	if loose != "" {
		if _, err := os.Stat(loose); os.IsNotExist(err) {
			if err := r.keep(loose, buf.Bytes()); err != nil {
				return nil, err
			}
		}
	}
	res.Body = io.NopCloser(bytes.NewReader(data))
	return res, nil
}

func (r *Transport) file(method, url string, body []byte) string {
	h := sha256.New()
	io.WriteString(h, method+" "+url+"\n")
	h.Write(body)
	return filepath.Join(r.Dir, hex.EncodeToString(h.Sum(nil)[:16]))
}

// keep writes a file as one step: runs may share the directory.
func (r *Transport) keep(name string, data []byte) error {
	f, err := os.CreateTemp(r.Dir, "tmp-")
	if err != nil {
		return err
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
	return err
}

// Digest identifies the immutable inputs for comparisons. A path alone
// cannot tell if a recording was regenerated or moved.
func Digest(dir string) (string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	for _, entry := range entries {
		name := entry.Name()
		key := strings.TrimSuffix(name, ".fallback")
		if len(key) != 32 || !entry.Type().IsRegular() {
			continue
		}
		if _, err := hex.DecodeString(key); err != nil {
			continue
		}
		f, err := os.Open(filepath.Join(dir, name))
		if err != nil {
			return "", err
		}
		sum := sha256.New()
		_, err = io.Copy(sum, f)
		f.Close()
		if err != nil {
			return "", err
		}
		fmt.Fprintf(h, "%s %x\n", name, sum.Sum(nil))
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Delay simulates latency on recorded responses. Additional costs apply
// only when a resource actually comes from the network, not the HTTP cache.
type Delay struct {
	All, Font, Style, Image time.Duration
}

func (d *Delay) Flags(f *flag.FlagSet) {
	f.DurationVar(&d.All, "delay", 0, "delay every replayed response")
	f.DurationVar(&d.Font, "font-delay", 0, "extra delay for replayed fonts")
	f.DurationVar(&d.Style, "style-delay", 0, "extra delay for replayed style sheets")
	f.DurationVar(&d.Image, "image-delay", 0, "extra delay for replayed images")
}

func (d Delay) Valid() bool {
	return d.All >= 0 && d.Font >= 0 && d.Style >= 0 && d.Image >= 0 &&
		d.All+max(d.Font, d.Style, d.Image) >= 0
}

func (d Delay) latency(dest string) time.Duration {
	t := d.All
	switch dest {
	case "font":
		t += d.Font
	case "style":
		t += d.Style
	case "image":
		t += d.Image
	}
	return t
}

func (d Delay) wait(ctx context.Context, dest string) error {
	t := d.latency(dest)
	if t <= 0 {
		return nil
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(t):
		return nil
	}
}
