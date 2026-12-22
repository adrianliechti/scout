//go:build js && wasm

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"syscall/js"

	"github.com/adrianliechti/scout/app/web/proxy"
)

// fetchTransport makes Scout's requests with the host browser's fetch.
//
// With a proxy (see package proxy), each request goes to the proxy, which
// makes it as Scout asked: with its cookies and headers, to any site. Its
// status and headers come back as they were, redirects included, which
// Scout follows itself.
//
// Without one, the host browser makes the request to the site itself, as
// for a page of its own. That works for sites that allow other sites to
// read them (CORS) only, without Scout's cookies; and the host follows
// redirects, telling where they ended.
type fetchTransport struct {
	proxy string // the proxy's URL, "" for none
}

var (
	jsObject          = js.Global().Get("Object")
	jsHeaders         = js.Global().Get("Headers")
	jsUint8Array      = js.Global().Get("Uint8Array")
	jsAbortController = js.Global().Get("AbortController")
	jsArray           = js.Global().Get("Array")
)

func (t *fetchTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
		return nil, fmt.Errorf("unsupported protocol scheme %q", req.URL.Scheme)
	}
	if method := req.Header.Get("Access-Control-Request-Method"); t.proxy == "" && req.Method == http.MethodOptions && method != "" {
		// a preflight: the host browser makes its own ahead of the request
		h := http.Header{}
		h.Set("Access-Control-Allow-Origin", req.Header.Get("Origin"))
		h.Set("Access-Control-Allow-Credentials", "true")
		h.Set("Access-Control-Allow-Methods", method)
		h.Set("Access-Control-Allow-Headers", req.Header.Get("Access-Control-Request-Headers"))
		h.Set("Access-Control-Max-Age", "0")
		return &http.Response{Status: "204 No Content", StatusCode: http.StatusNoContent, Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
			Header: h, Body: http.NoBody, Request: req}, nil
	}
	ctx := req.Context()
	var body []byte
	if req.Body != nil && req.Body != http.NoBody {
		var err error
		body, err = io.ReadAll(req.Body)
		req.Body.Close()
		if err != nil {
			return nil, err
		}
	}

	init := jsObject.New()
	headers := jsHeaders.New()
	init.Set("headers", headers)
	init.Set("credentials", "omit") // (Scout has cookies of its own)
	init.Set("cache", "no-store")   // (and an HTTP cache)
	resource := req.URL.String()
	if t.proxy != "" {
		header := req.Header.Clone()
		if req.Host != "" && req.Host != req.URL.Host {
			header.Set("Host", req.Host)
		}
		resource = t.proxy + "?url=" + url.QueryEscape(resource)
		init.Set("method", http.MethodPost)
		init.Set("redirect", "error")
		headers.Call("set", proxy.RequestHeader, proxy.Encode(proxy.Request{Method: req.Method, Header: header}))
	} else {
		init.Set("method", req.Method)
		init.Set("redirect", "follow")
		for name, values := range req.Header {
			if hostHeader(name) {
				continue
			}
			for _, v := range values {
				if safelistedName(name) && !safelistedValue(v) {
					continue // (the host's own, then)
				}
				appendHeader(headers, name, v)
			}
		}
		if req.Method == http.MethodGet || req.Method == http.MethodHead {
			body = nil
		}
	}
	if len(body) > 0 {
		data := jsUint8Array.New(len(body))
		js.CopyBytesToJS(data, body)
		init.Set("body", data)
	}
	abort := jsAbortController.New()
	init.Set("signal", abort.Get("signal"))

	r, err := await(ctx, abort, js.Global().Call("fetch", resource, init))
	if err != nil {
		if t.proxy == "" && ctx.Err() == nil {
			err = fmt.Errorf("%w (without a proxy, Scout can load only the sites that allow cross-origin requests)", err)
		}
		return nil, err
	}
	resp := &http.Response{Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1, Request: req, ContentLength: -1}
	if t.proxy != "" {
		var pr proxy.Response
		value := r.Get("headers").Call("get", proxy.ResponseHeader)
		if value.IsNull() || proxy.Decode(value.String(), &pr) != nil {
			abort.Call("abort")
			return nil, fmt.Errorf("proxy: %s", r.Get("statusText").String())
		}
		if pr.Error != "" {
			abort.Call("abort")
			return nil, errors.New(pr.Error)
		}
		resp.StatusCode, resp.Header = pr.Status, pr.Header
		if resp.Header == nil {
			resp.Header = http.Header{}
		}
		if n, err := strconv.ParseInt(resp.Header.Get("Content-Length"), 10, 64); err == nil {
			resp.ContentLength = n
		}
	} else {
		resp.StatusCode = r.Get("status").Int()
		resp.Header = http.Header{}
		entries := jsArray.Call("from", r.Get("headers").Call("entries"))
		for i := range entries.Length() {
			kv := entries.Index(i)
			resp.Header.Add(kv.Index(0).String(), kv.Index(1).String())
		}
		// The host decoded the body: its length is unknown.
		resp.Header.Del("Content-Encoding")
		resp.Header.Del("Content-Length")
		if r.Get("redirected").Bool() {
			if u, err := url.Parse(r.Get("url").String()); err == nil {
				final := req.Clone(ctx)
				final.URL, final.Host = u, u.Host
				resp.Request = final
			}
		}
	}
	resp.Status = strconv.Itoa(resp.StatusCode) + " " + http.StatusText(resp.StatusCode)
	if stream := r.Get("body"); req.Method == http.MethodHead || stream.IsNull() {
		abort.Call("abort")
		resp.Body = http.NoBody
	} else {
		resp.Body = &streamBody{ctx: ctx, abort: abort, reader: stream.Call("getReader")}
	}
	return resp, nil
}

// hostHeader reports whether the host browser sets a header itself, or one
// asking for it would make the request one that needs a preflight, which
// most sites that allow other sites' requests don't answer. Scout sets
// these for every request; headers a page sets go through.
func hostHeader(name string) bool {
	switch name = http.CanonicalHeaderKey(name); name {
	case "User-Agent", "Upgrade-Insecure-Requests", "Cache-Control", "Pragma", "Priority",
		"If-None-Match", "If-Modified-Since", "Cookie", "Origin", "Referer", "Connection":
		return true
	}
	return strings.HasPrefix(name, "Sec-")
}

// safelistedName reports whether a header leaves a request without a
// preflight when its value is safelistedValue (Fetch's CORS-safelisted
// request headers; Content-Type is one only for form and text bodies,
// which a page sets).
func safelistedName(name string) bool {
	switch http.CanonicalHeaderKey(name) {
	case "Accept", "Accept-Language", "Content-Language":
		return true
	}
	return false
}

// safelistedValue reports whether the value of a safelisted header keeps
// it so: Chrome's Accept for documents, for one, is too long.
func safelistedValue(v string) bool {
	if len(v) > 128 {
		return false
	}
	for _, c := range []byte(v) {
		if c < 0x20 && c != '\t' || c == 0x7f || strings.IndexByte(`"():<>?@[\]{}`, c) >= 0 {
			return false
		}
	}
	return true
}

// appendHeader appends a header to a fetch's, unless the host browser
// refuses its value.
func appendHeader(headers js.Value, name, value string) {
	defer func() { _ = recover() }()
	headers.Call("append", name, value)
}

// await waits for a promise. Canceling ctx aborts the fetch, and waits
// for its promise to settle still: its callbacks must not be released
// before.
func await(ctx context.Context, abort js.Value, promise js.Value) (js.Value, error) {
	done := make(chan js.Value, 1)
	fail := make(chan error, 1)
	onDone := js.FuncOf(func(_ js.Value, args []js.Value) any {
		done <- args[0]
		return nil
	})
	onFail := js.FuncOf(func(_ js.Value, args []js.Value) any {
		fail <- jsError(args[0])
		return nil
	})
	defer onDone.Release()
	defer onFail.Release()
	promise.Call("then", onDone, onFail)
	select {
	case v := <-done:
		return v, nil
	case err := <-fail:
		return js.Value{}, err
	case <-ctx.Done():
		abort.Call("abort")
		select {
		case <-done:
		case <-fail:
		}
		return js.Value{}, ctx.Err()
	}
}

func jsError(v js.Value) error {
	if v.Type() == js.TypeObject && v.Get("message").Type() == js.TypeString {
		return errors.New(v.Get("message").String())
	}
	return errors.New(v.String())
}

// streamBody reads the body of a fetch's response as it arrives.
type streamBody struct {
	ctx    context.Context
	abort  js.Value
	reader js.Value
	buf    []byte
	err    error
}

func (b *streamBody) Read(p []byte) (int, error) {
	if len(b.buf) == 0 {
		if b.err != nil {
			return 0, b.err
		}
		r, err := await(b.ctx, b.abort, b.reader.Call("read"))
		if err != nil {
			b.err = err
			return 0, err
		}
		if r.Get("done").Bool() {
			b.err = io.EOF
			return 0, io.EOF
		}
		chunk := r.Get("value")
		b.buf = make([]byte, chunk.Get("byteLength").Int())
		js.CopyBytesToGo(b.buf, chunk)
	}
	n := copy(p, b.buf)
	b.buf = b.buf[n:]
	return n, nil
}

func (b *streamBody) Close() error {
	if b.err == nil {
		b.err = errors.New("read on closed response body")
		b.abort.Call("abort") // (stops the download)
	}
	return nil
}
