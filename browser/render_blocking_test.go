package browser

import (
	"net/url"
	"testing"
	"time"
)

// A queued frame may overtake parsing just after a script or stylesheet.
// Wait for ready work only, and never restart the first-frame budget.
func TestFirstFrameParserYield(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, "<!doctype html><body>text")
	if err := p.Do(func(c *Context) {
		lp := &liveParser{main: true, posted: true}
		c.mainParser, c.fontBlockDone = lp, false
		defer func() { c.mainParser = nil }()
		if !c.renderBlocked() || c.parserFrameDeadline.IsZero() {
			t.Error("frame overtook queued parser work")
		}
		c.parserFrameDeadline = time.Now().Add(-time.Millisecond)
		if c.renderBlocked() {
			t.Error("a long parse held the first frame past its budget")
		}
		c.parserFrameDeadline = time.Time{}
		if c.renderBlocked() {
			t.Error("parser blocked rendering again")
		}
		c.fontBlockDone = false
		lp.waiting = true
		lp.blocking = &scriptRun{fetch: &scriptFetch{done: make(chan struct{})}}
		if c.renderBlocked() {
			t.Error("waited on an external script before painting preceding content")
		}
		close(lp.blocking.fetch.done)
		c.fontBlockDone = false
		if !c.renderBlocked() {
			t.Error("frame overtook parser with a downloaded script")
		}
		c.mainParser = nil
		if c.renderBlocked() {
			t.Error("kept waiting after parsing completed")
		}
	}); err != nil {
		t.Fatal(err)
	}
}

// The source of an entry module fetched speculatively can be ready
// when the parser gets there. Prepare the graph without evaluating it.
func TestReadyEntryModule(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, "<!doctype html><body>test")
	if err := p.Do(func(c *Context) {
		u, _ := url.Parse("https://example.test/app.js")
		f := &scriptFetch{url: u, done: make(chan struct{}), ctype: "text/javascript", src: "globalThis.moduleRan = true"}
		close(f.done)
		r := &scriptRun{external: true, kind: scriptModule, fetch: f}
		c.startModuleGraph(r)
		if !r.graphLoaded || r.graph == nil || r.graphErr != nil {
			t.Errorf("preloaded graph not prepared: %v", r.graphErr)
		}
	}); err != nil {
		t.Fatal(err)
	}
	if got := eval(t, p, "typeof moduleRan"); got != "undefined" {
		t.Errorf("module evaluated at preparation: %s", got)
	}
}
