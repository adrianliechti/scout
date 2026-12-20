package main

// The testdriver bridge. Tests that use testdriver.js (user input, cookies,
// window rects) run in a WebDriver session of an in-process scout WebDriver
// server, like wptrunner's WebDriver executors run them: the runner's
// testdriver-vendor.js queues each test_driver_internal call in the test
// window, the runner polls the queue with Execute Script, performs the
// command with the WebDriver endpoint it maps to, and settles the call's
// promise with the result.

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"time"

	"github.com/adrianliechti/scout/internal/wire"
)

// testdriverVendor replaces WPT's (empty) /resources/testdriver-vendor.js.
// Commands carry the frame path (child frame indexes from the top-level
// window) of the browsing context they run in: the element's, the context
// argument's, or the calling window's, and for a context in another
// top-level window (a popup), the id the script gave that window, which the
// runner finds among the session's windows. Same-origin child frames and
// popups queue their commands in the test window's queue, which the runner
// polls.
const testdriverVendor = `(function () {
  'use strict';
  const TD = window.test_driver_internal;
  if (!TD) return;
  let hub = null;
  try { if (window.top !== window && window.top.__scoutTD) hub = window.top.__scoutTD; } catch (e) {}
  try { if (!hub && window.opener && window.opener.top.__scoutTD) hub = window.opener.top.__scoutTD; } catch (e) {}
  if (!hub) {
    const queue = [], pending = new Map();
    let seq = 0;
    hub = {
      take() { return queue.splice(0); },
      send(cmd, settle) { const id = ++seq; pending.set(id, settle); cmd.id = id; queue.push(cmd); },
      done(id, ok, result) { const s = pending.get(id); if (s) { pending.delete(id); s(ok, result); } },
    };
    window.__scoutTD = hub;
  }
  const framePath = (win) => {
    const path = [];
    try {
      while (win && win.parent !== win) {
        const parent = win.parent;
        let idx = -1;
        for (let i = 0; i < parent.frames.length; i++) if (parent.frames[i] === win) { idx = i; break; }
        if (idx < 0) return null;
        path.unshift(idx);
        win = parent;
      }
    } catch (e) { return null; }
    return path;
  };
  const winOf = (el) => {
    const w = el && el.ownerDocument && el.ownerDocument.defaultView;
    if (!w) throw new Error('Browsing context for element was detached');
    return w;
  };
  const send = (name, params, win) => new Promise((resolve, reject) => {
    if (typeof win === 'string') throw new Error(name + ': window handles are not supported');
    win = win || window;
    const frames = framePath(win);
    if (frames === null) throw new Error(name + ': the browsing context is not in this tab');
    let id = '';
    try {
      if (win.top !== window.top) {
        id = win.top.__scoutTDWin || (win.top.__scoutTDWin = 'w' + Math.random().toString(36).slice(2));
      }
    } catch (e) { throw new Error(name + ': the browsing context is not same-origin'); }
    hub.send({ name, params, frames, window: id }, (ok, result) => ok ? resolve(result) : reject(new Error(result)));
  });
  TD.in_automation = true;
  TD.click = (element) => send('click', { element }, winOf(element));
  TD.send_keys = (element, keys) => send('send_keys', { element, keys: String(keys) }, winOf(element));
  TD.action_sequence = (actions, context = null) => {
    let win = context;
    for (const s of actions) {
      for (const a of s.actions || []) {
        if (a.origin && typeof a.origin === 'object') {
          const w = winOf(a.origin);
          if (win && w !== win) throw new Error('Actions must be in a single context');
          win = w;
        }
      }
    }
    return send('action_sequence', { actions }, win);
  };
  TD.delete_all_cookies = (context = null) => send('delete_all_cookies', {}, context);
  TD.get_all_cookies = (context = null) => send('get_all_cookies', {}, context);
  TD.get_named_cookie = (name, context = null) => send('get_named_cookie', { name: String(name) }, context);
  TD.get_computed_label = (element) => send('get_computed_label', { element }, winOf(element));
  TD.get_computed_role = (element) => send('get_computed_role', { element }, winOf(element));
  TD.get_window_rect = (context = null) => send('get_window_rect', {}, context);
  TD.set_window_rect = (rect, context = null) => send('set_window_rect', { rect }, context);
  TD.minimize_window = (context = null) => send('minimize_window', {}, context);
  TD.set_permission = (permission_params, context = null) => send('set_permission', { permission_params }, context);
  TD.generate_test_report = (message, context = null) => send('generate_test_report', { message: String(message) }, context);
})();
`

// pollScript reports the test's results (once it completed) and the
// testdriver commands queued since the last poll.
const pollScript = `return [typeof window.__wptResults === 'string' ? window.__wptResults : null,
  window.__scoutTD ? window.__scoutTD.take() : []];`

// wdClient calls an in-process WebDriver server.
type wdClient struct {
	h    http.Handler
	sess string // "/session/<id>"
}

type wdError struct{ code, msg string }

func (e *wdError) Error() string { return e.code + ": " + e.msg }

// call performs a WebDriver command, giving up after wait (a page whose
// scripts keep its loop busy must not block the runner).
func (w *wdClient) call(wait time.Duration, method, path string, body any) (jsontext.Value, error) {
	type answer struct {
		v   jsontext.Value
		err error
	}
	ch := make(chan answer, 1)
	go func() {
		var rd io.Reader
		if body != nil {
			b, _ := json.Marshal(body, wire.Encode)
			rd = bytes.NewReader(b)
		}
		req := httptest.NewRequest(method, "http://127.0.0.1"+w.sess+path, rd)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		w.h.ServeHTTP(rec, req)
		var out struct {
			Value jsontext.Value `json:"value"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out, wire.Decode); err != nil {
			ch <- answer{err: fmt.Errorf("%s %s: bad response: %v", method, path, err)}
			return
		}
		if rec.Code != http.StatusOK {
			var e struct{ Error, Message string }
			_ = json.Unmarshal(out.Value, &e, wire.Decode)
			ch <- answer{err: &wdError{e.Error, e.Message}}
			return
		}
		ch <- answer{v: out.Value}
	}()
	select {
	case a := <-ch:
		return a.v, a.err
	case <-time.After(wait):
		return nil, &wdError{"timeout", method + " " + path + " did not answer"}
	}
}

// tdCommand is a queued test_driver_internal call.
type tdCommand struct {
	ID     int                       `json:"id"`
	Name   string                    `json:"name"`
	Params map[string]jsontext.Value `json:"params"`
	Frames []int                     `json:"frames"`
	Window string                    `json:"window"` // a top-level window other than the test's
}

// elementID returns the id of a web element reference.
func elementID(raw jsontext.Value) (string, error) {
	var ref map[string]string
	if err := json.Unmarshal(raw, &ref, wire.Decode); err != nil {
		return "", fmt.Errorf("not an element")
	}
	if id, ok := ref["element-6066-11e4-a52e-4f735466cecf"]; ok {
		return id, nil
	}
	return "", fmt.Errorf("not an element")
}

// switchToWindow makes the window the test's script named id the current
// one, and returns the handle of the window that was.
func (w *wdClient) switchToWindow(id string) (string, error) {
	const wait = 30 * time.Second
	v, err := w.call(wait, "GET", "/window", nil)
	if err != nil {
		return "", err
	}
	var orig string
	_ = json.Unmarshal(v, &orig, wire.Decode)
	if v, err = w.call(wait, "GET", "/window/handles", nil); err != nil {
		return "", err
	}
	var handles []string
	_ = json.Unmarshal(v, &handles, wire.Decode)
	for _, h := range handles {
		if h == orig {
			continue
		}
		if _, err := w.call(wait, "POST", "/window", map[string]any{"handle": h}); err != nil {
			continue
		}
		r, err := w.call(wait, "POST", "/execute/sync", map[string]any{"script": "return window.__scoutTDWin || null", "args": []any{}})
		var got string
		if err == nil && json.Unmarshal(r, &got, wire.Decode) == nil && got == id {
			return orig, nil
		}
	}
	_, _ = w.call(wait, "POST", "/window", map[string]any{"handle": orig})
	return "", fmt.Errorf("the window of the browsing context is gone")
}

// perform runs a testdriver command in the browsing context it names and
// returns its result.
func (w *wdClient) perform(cmd tdCommand) (any, error) {
	const wait = 30 * time.Second
	if cmd.Window != "" {
		orig, err := w.switchToWindow(cmd.Window)
		if err != nil {
			return nil, err
		}
		defer func() { _, _ = w.call(wait, "POST", "/window", map[string]any{"handle": orig}) }()
	}
	if _, err := w.call(wait, "POST", "/frame", map[string]any{"id": nil}); err != nil {
		return nil, err
	}
	for _, i := range cmd.Frames {
		if _, err := w.call(wait, "POST", "/frame", map[string]any{"id": i}); err != nil {
			return nil, err
		}
	}
	defer func() { _, _ = w.call(wait, "POST", "/frame", map[string]any{"id": nil}) }()
	elem := func() (string, error) { return elementID(cmd.Params["element"]) }
	var v jsontext.Value
	var err error
	switch cmd.Name {
	case "click", "send_keys", "get_computed_label", "get_computed_role":
		id, e := elem()
		if e != nil {
			return nil, e
		}
		switch cmd.Name {
		case "click":
			v, err = w.call(wait, "POST", "/element/"+id+"/click", map[string]any{})
		case "send_keys":
			var keys string
			_ = json.Unmarshal(cmd.Params["keys"], &keys, wire.Decode)
			v, err = w.call(wait, "POST", "/element/"+id+"/value", map[string]any{"text": keys})
		case "get_computed_label":
			v, err = w.call(wait, "GET", "/element/"+id+"/computedlabel", nil)
		case "get_computed_role":
			v, err = w.call(wait, "GET", "/element/"+id+"/computedrole", nil)
		}
	case "action_sequence":
		v, err = w.call(wait, "POST", "/actions", map[string]any{"actions": cmd.Params["actions"]})
	case "delete_all_cookies":
		v, err = w.call(wait, "DELETE", "/cookie", nil)
	case "get_all_cookies":
		v, err = w.call(wait, "GET", "/cookie", nil)
	case "get_named_cookie":
		var name string
		_ = json.Unmarshal(cmd.Params["name"], &name, wire.Decode)
		v, err = w.call(wait, "GET", "/cookie/"+url.PathEscape(name), nil)
	case "get_window_rect":
		v, err = w.call(wait, "GET", "/window/rect", nil)
	case "set_window_rect":
		v, err = w.call(wait, "POST", "/window/rect", cmd.Params["rect"])
	case "minimize_window":
		v, err = w.call(wait, "POST", "/window/minimize", map[string]any{})
	case "set_permission":
		v, err = w.call(wait, "POST", "/permissions", cmd.Params["permission_params"])
	case "generate_test_report":
		v, err = w.call(wait, "POST", "/reporting/generate_test_report", map[string]any{"message": cmd.Params["message"]})
	default:
		return nil, fmt.Errorf("%s() is not implemented by testdriver-vendor.js", cmd.Name)
	}
	if err != nil {
		return nil, err
	}
	var out any
	_ = json.Unmarshal(v, &out, wire.Decode)
	return out, nil
}

// runOneWebDriver runs a testdriver test in a session of srv.
func runOneWebDriver(t testCase, rawURL string, timeout time.Duration, srv http.Handler) (res testResult) {
	start := time.Now()
	res.Test = t.url
	defer func() {
		res.Duration = time.Since(start).Milliseconds()
		if r := recover(); r != nil {
			res.Status = "CRASH"
			res.Message = ptr(fmt.Sprintf("panic: %v", r))
		}
	}()
	w := &wdClient{h: srv}
	v, err := w.call(30*time.Second, "POST", "/session", map[string]any{"capabilities": map[string]any{"alwaysMatch": map[string]any{
		"pageLoadStrategy":        "none",
		"unhandledPromptBehavior": "accept",
		"timeouts":                map[string]any{"script": 5000},
	}}})
	if err != nil {
		res.Status, res.Message = "ERROR", ptr("webdriver session: "+err.Error())
		return
	}
	var sess struct {
		SessionID string `json:"sessionId"`
	}
	_ = json.Unmarshal(v, &sess, wire.Decode)
	w.sess = "/session/" + sess.SessionID
	defer func() { _, _ = w.call(15*time.Second, "DELETE", "", nil) }()
	if _, err := w.call(timeout, "POST", "/url", map[string]any{"url": rawURL}); err != nil {
		res.Status, res.Message = "ERROR", ptr("navigate: "+err.Error())
		return
	}

	deadline := time.Now().Add(timeout)
	timedOut := false
	for {
		var r []jsontext.Value
		if v, err := w.call(2*time.Second, "POST", "/execute/sync", map[string]any{"script": pollScript, "args": []any{}}); err == nil {
			_ = json.Unmarshal(v, &r, wire.Decode)
		}
		if len(r) == 2 {
			var cmds []tdCommand
			_ = json.Unmarshal(r[1], &cmds, wire.Decode)
			for _, cmd := range cmds {
				out, err := w.perform(cmd)
				ok, result := true, out
				if err != nil {
					ok, result = false, err.Error()
				}
				_, _ = w.call(5*time.Second, "POST", "/execute/sync", map[string]any{
					"script": "window.__scoutTD.done(arguments[0], arguments[1], arguments[2])",
					"args":   []any{cmd.ID, ok, result},
				})
			}
			var s string
			if json.Unmarshal(r[0], &s, wire.Decode) == nil && s != "" {
				var rr struct {
					Status   string    `json:"status"`
					Message  *string   `json:"message"`
					Subtests []subtest `json:"subtests"`
				}
				if err := json.Unmarshal([]byte(s), &rr, wire.Decode); err != nil {
					res.Status, res.Message = "ERROR", ptr("bad results: "+err.Error())
					return
				}
				res.Status, res.Message, res.Subtests = rr.Status, rr.Message, rr.Subtests
				if timedOut {
					res.Status = "TIMEOUT"
				}
				if res.Subtests == nil {
					res.Subtests = []subtest{}
				}
				return
			}
		}
		now := time.Now()
		if !timedOut && now.After(deadline) {
			// Like wptrunner: end the test, keeping the subtests that ran.
			timedOut = true
			go func() {
				_, _ = w.call(15*time.Second, "POST", "/execute/sync", map[string]any{"script": "typeof timeout === 'function' && timeout()", "args": []any{}})
			}()
			deadline = now.Add(15 * time.Second)
			continue
		}
		if timedOut && now.After(deadline) {
			res.Status = "TIMEOUT"
			res.Message = ptr("runner: no results after testharness timeout")
			res.Subtests = []subtest{}
			fmt.Fprintf(os.Stderr, "\nwpttest: unresponsive: %s\n", t.url)
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
}
