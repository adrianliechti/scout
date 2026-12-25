package browser

import (
	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/internal/htmlparse"
	"github.com/adrianliechti/scout/js"
)

// The script-created parser: document.open() empties the document and
// starts a parser that document.write() feeds and document.close() ends
// (HTML "dynamic markup insertion"). It is an incremental parser whose tree
// is mirrored into the document as it goes (liveparse.go): written scripts
// run at their end tags, and their writes go to the insertion point right
// after them.

type scriptParser struct {
	lp     *liveParser
	closed bool
}

// documentOpen implements document.open() for c's document.
func (c *Context) documentOpen(d *html.Node) {
	if d == c.doc {
		c.checkDynamicMarkup("open")
		if c.xmlDocs.get(d) {
			c.throwDOM("InvalidStateError", "Failed to execute 'open' on 'Document': Only HTML documents support open().")
		}
	}
	if d != c.doc || c.disposed || c.disposing || c.inBeforeUnload {
		return
	}
	if m := c.mainWorld; m != nil {
		m.documentOpen(d) // (the document's life is its page's)
		return
	}
	// A script run by an active parser: open() does nothing.
	if (c.mainParser != nil && c.mainParser.scriptDepth > 0) || (c.scriptParser != nil && c.scriptParser.lp.scriptDepth > 0) {
		return
	}
	if c.scriptParser != nil {
		return // already open
	}
	c.abortParser() // the parser of the source, waiting for a script
	c.parseGen++    // aborts the parser's remaining steps
	if c.iframeLoadInProgress {
		c.muteIframeLoad = true
	}
	c.eraseListeners()
	c.replaceChildren(c.doc, nil)
	c.edits = editHistory{}
	c.readyState = "loading"
	lp := newLiveParser(c, c.doc)
	// A navigated document allows declarative shadow roots, so its
	// script-created parser attaches them.
	lp.ps = htmlparse.NewParser(lp.hooks(), !c.page.scriptsOff() && !c.sandboxed(sandboxScripts))
	lp.real[lp.ps.Document()] = c.doc
	s := &scriptParser{lp: lp}
	lp.onDone = func() { c.maybeFinishScriptParser(s) } // after waiting for a script
	c.scriptParser = s
}

// eraseListeners removes the event listeners and handlers of the window,
// the document and its shadow-including descendants (document.open()).
func (c *Context) eraseListeners() {
	objs := []*js.Object{c.window()}
	c.walkShadowIncluding(c.doc, func(n *html.Node) {
		if o := c.wrapper(n); o != nil {
			objs = append(objs, o)
		}
	})
	for _, o := range objs {
		for _, l := range c.listeners.Get(o) {
			l.removed = true
		}
		c.listeners.Delete(o)
		c.handlerProps.Delete(o)
	}
}

// scriptParserWrite feeds markup to the script-created parser.
func (c *Context) scriptParserWrite(markup string) {
	s := c.scriptParser
	s.lp.write(markup)
	c.maybeFinishScriptParser(s)
}

// maybeFinishScriptParser runs "the end" once the closed input is parsed.
func (c *Context) maybeFinishScriptParser(s *scriptParser) {
	lp := s.lp
	if s.closed && lp.ps.Done() && lp.scriptDepth == 0 && lp.blocking == nil && c.scriptParser == s {
		c.finishScriptParser()
	}
}

// documentClose implements document.close().
func (c *Context) documentClose(d *html.Node) {
	if d == c.doc {
		c.checkDynamicMarkup("close")
		if c.xmlDocs.get(d) {
			c.throwDOM("InvalidStateError", "Failed to execute 'close' on 'Document': Only HTML documents support close().")
		}
	}
	if m := c.mainWorld; m != nil && d == c.doc {
		m.documentClose(d)
		return
	}
	s := c.scriptParser
	if d != c.doc || s == nil || s.closed {
		return
	}
	s.closed = true
	s.lp.ps.Close()
	if s.lp.scriptDepth > 0 {
		return // a written script closed the document: the parser goes on after it
	}
	s.lp.run()
	c.maybeFinishScriptParser(s)
}

// finishScriptParser runs "the end" for the script-created parser.
func (c *Context) finishScriptParser() {
	s := c.scriptParser
	c.scriptParser = nil
	if c.disposed {
		return
	}
	c.microtaskCheckpoint()
	c.setReadyState("interactive")
	c.runDeferred(s.lp.sp.deferred, func() {
		if c.firingLoad > 0 || c.muteIframeLoad {
			// Closed from a load handler: no nested load event.
			c.markTiming("domContentLoadedEventStart")
			c.fire(c.doc, "DOMContentLoaded", true, false)
			c.markTiming("domContentLoadedEventEnd")
			c.setReadyState("complete")
			return
		}
		c.afterParsing()
	})
}
