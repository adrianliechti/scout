package browser

import (
	"strings"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
)

// Making a realm costs milliseconds and megabytes, and pages with
// advertising make hundreds of frames, many of which no script ever looks
// at: every frame starts with an about:blank document that its first
// navigation replaces, and many hold an image or nothing. So the realm of
// a child frame's document is made when something first needs it: a script
// of the document, or one of another document that reaches in, an event a
// content attribute handles, or an automation client.

// realm returns c's realm, making it if needed.
func (c *Context) realm() *js.Realm {
	if c.realmIfMade == nil {
		c.needRealm()
	}
	return c.realmIfMade
}

// window returns the global object of c's realm.
func (c *Context) window() *js.Object {
	if c.realmIfMade == nil {
		c.needRealm()
	}
	return c.windowIfMade
}

// native returns the object with the polyfills' native helpers.
func (c *Context) native() *js.Object {
	if c.realmIfMade == nil {
		c.needRealm()
	}
	return c.nativeIfMade
}

// classes returns the interfaces of c's realm by name.
func (c *Context) classes() map[string]*class {
	if c.realmIfMade == nil {
		c.needRealm()
	}
	return c.classesIfMade
}

// hasRealm reports whether c has a realm, or gets one when it is needed.
func (c *Context) hasRealm() bool { return c.realmIfMade != nil || c.deferred }

func (c *Context) needRealm() {
	if !c.deferred {
		return
	}
	c.deferred = false
	c.install()
	if c.disposed {
		c.unmapWindow() // as dispose does
		c.realmIfMade.SetCallbacksEnabled(false)
		return
	}
}

// wantsRealm reports whether a new document has its realm made at once:
// for the scripts and bindings of automation clients.
func (c *Context) wantsRealm() bool {
	p := c.page
	p.cfgMu.Lock()
	defer p.cfgMu.Unlock()
	return len(p.initScripts) > 0 || len(p.bindings) > 0 || len(p.worldNames) > 0
}

// unheard reports whether no event at c's document can have a listener:
// it has no realm, and no content attribute that handles events.
func (c *Context) unheard() bool { return c.deferred && !c.eventAttrs }

// fire fires a trusted, plain Event at n.
func (c *Context) fire(n *html.Node, typ string, bubbles, cancelable bool) bool {
	if c.unheard() {
		return true
	}
	return c.dispatchSimple(c.wrap(n), typ, bubbles, cancelable)
}

// fireWindow fires a trusted, plain Event at the window.
func (c *Context) fireWindow(typ string, bubbles, cancelable bool) bool {
	if c.unheard() {
		return true
	}
	return c.dispatchSimple(c.window().Value(), typ, bubbles, cancelable)
}

// noteEventAttrs notes the event handler content attributes among attrs.
func (c *Context) noteEventAttrs(attrs []html.Attribute) {
	if c.eventAttrs || !c.deferred {
		return
	}
	for i := range attrs {
		if strings.HasPrefix(attrs[i].Key, "on") {
			c.eventAttrs = true
			return
		}
	}
}
