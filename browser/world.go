package browser

import (
	"golang.org/x/net/html"

	"github.com/adrianliechti/scout/js"
)

// Isolated worlds.
//
// A document has a main world, where its own scripts run, and may have
// isolated worlds, which automation clients create for their helper
// scripts (CDP's Page.createIsolatedWorld and worldName, WebDriver BiDi's
// sandboxes). A world is a Context of its own: its own JS realm, with its
// own built-ins, DOM interfaces and wrapper objects, over the document
// state it shares with the main world (docState). A page that replaces
// Array.prototype.map or Element.prototype.getBoundingClientRect, or that
// defines globals, changes nothing that runs in an isolated world, and
// sees nothing of what does: as in Chrome.
//
// What crosses worlds:
//   - events: a listener added in any world hears events dispatched in
//     any world, with an Event object of its own world (invokeListeners);
//   - mutation observers, timers and animation frames run in the world
//     that made them;
//   - values handed out by shared state (an event's target, a mutation
//     record's nodes) are converted to the receiving world (own).

// worldState is the docState part that lists the document's worlds.
type worldState struct {
	mainWorld *Context   // the document's main world
	worlds    []*Context // its isolated worlds, in creation order
}

// WorldName returns the name of c's world: "" for the main world.
func (c *Context) WorldName() string { return c.worldName }

// MainWorld returns the main world of c's document.
func (c *Context) MainWorld() *Context {
	if c.mainWorld != nil {
		return c.mainWorld
	}
	return c
}

// IsolatedWorlds returns the isolated worlds of c's document (not its
// private world).
func (c *Context) IsolatedWorlds() []*Context {
	var out []*Context
	for _, w := range c.worlds {
		if !w.hidden {
			out = append(out, w)
		}
	}
	return out
}

// privateWorldName names the private world, a name no client can give.
const privateWorldName = "\x00private"

// PrivateWorld returns the private world of c's document: an isolated
// world for the automation front-ends' own helper scripts (an element's
// rectangle, an XPath locator...), so that no page code observes them,
// as no page code observes Chrome's native implementations. No client
// lists it or hears of it (no ContextCreatedEvent), and it runs none of
// the scripts or bindings clients add. It is c itself where a document
// can have no worlds (a worker's).
func (c *Context) PrivateWorld() *Context {
	m := c.MainWorld()
	for _, w := range m.worlds {
		if w.hidden {
			return w
		}
	}
	if w := m.newWorld(privateWorldName, true); w != nil {
		return w
	}
	return c
}

// allWorlds lists the main world, then the isolated worlds.
func (c *Context) allWorlds() []*Context {
	return append([]*Context{c.MainWorld()}, c.worlds...)
}

// IsolatedWorld returns the isolated world named name of c's document,
// creating it (and announcing it with ContextCreatedEvent) if needed. The
// page's scripts and bindings for that world are installed in a new one.
// Only call it on the page loop.
func (c *Context) IsolatedWorld(name string) *Context {
	m := c.MainWorld()
	for _, w := range m.worlds {
		if w.worldName == name && !w.hidden {
			return w
		}
	}
	return m.newWorld(name, false)
}

// newWorld makes an isolated world of the main world m's document; a
// hidden one is its private world.
func (m *Context) newWorld(name string, hidden bool) *Context {
	if m.disposed || !m.hasRealm() || m.worker != nil {
		return nil
	}
	w := &Context{
		hidden:          hidden,
		docState:        m.docState,
		ID:              contextSeq.Add(1),
		page:            m.page,
		worldName:       name,
		mainWorld:       m,
		isolated:        m.isolated,
		wrappers:        map[*html.Node]*js.Object{},
		classesIfMade:   map[string]*class{},
		timerMap:        map[int]*jsTimer{},
		modules:         map[string]*js.Object{},
		modulePromises:  map[string]js.Value{},
		attrNodes:       map[attrKey]*js.Object{},
		tokenLists:      map[*html.Node]*js.Object{},
		styleObjs:       map[*html.Node]*js.Object{},
		datasets:        map[*html.Node]*js.Object{},
		nnms:            map[*html.Node]*js.Object{},
		docCollections:  map[*html.Node]map[string]js.Value{},
		otherTokenLists: map[attrKey]*js.Object{},
		Handles:         newHandleTable(),
	}
	w.lane.set(m.lane.load())
	if m.fr != nil {
		// The frame, its children and the inherited origin are the
		// document's; WindowProxy views and window.event are the realm's.
		fr := *m.fr
		fr.currentEvent = js.Undefined
		fr.xoLocations = nil
		fr.winProxies = map[*frame]*js.Object{}
		fr.winFrames = map[*js.Object]*frame{}
		fr.proxyFactory = nil
		fr.objToString = nil
		w.fr = &fr
	}
	m.worlds = append(m.worlds, w)
	w.installRealm()
	if !hidden {
		w.installConfigured()
		w.page.emit(ContextCreatedEvent{Context: w})
	}
	return w
}

// worldContexts lists the isolated worlds of the documents cs.
func (p *Page) worldContexts(cs []*Context) []*Context {
	var out []*Context
	for _, c := range cs {
		if c.mainWorld == nil && !c.disposed {
			out = append(out, c.worlds...)
		}
	}
	return out
}

// createConfiguredWorlds creates the isolated worlds that the page's
// automation clients asked for in every new document.
func (c *Context) createConfiguredWorlds() {
	for _, name := range c.page.configuredWorlds() {
		c.IsolatedWorld(name)
	}
}

// disposeWorlds discards the isolated worlds of a discarded document.
func (c *Context) disposeWorlds() {
	ws := c.worlds
	c.worlds = nil
	for _, w := range ws {
		w.disposeRealm()
		if !w.hidden {
			w.page.emit(ContextDestroyedEvent{Context: w})
		}
	}
}

// inDocument reports whether the world c is still one of its document's.
func (c *Context) inDocument() bool {
	for _, w := range c.worlds {
		if w == c {
			return true
		}
	}
	return c.mainWorld == nil
}

// own converts a value that shared document state handed out in another
// world (a node wrapper or a window) to c's world.
func (c *Context) own(v js.Value) js.Value {
	if len(c.worlds) == 0 {
		return v
	}
	o, ok := asObj(v)
	if !ok {
		return v
	}
	for _, w := range c.allWorlds() {
		if w == c {
			continue
		}
		if o == w.window() {
			return c.window().Value()
		}
		if n := w.nodeOfObj(o); n != nil && w.wrappers[n] == o {
			return c.wrap(n)
		}
	}
	return v
}

// sameTarget returns w's object for the event target t of world c: the same
// node's wrapper or w's window; nil if w has none (it never touched the
// node, so it has no listeners there).
func (c *Context) sameTarget(w *Context, t *js.Object) *js.Object {
	if w == c {
		return t
	}
	if t == c.window() {
		return w.window()
	}
	if n := c.nodeOfObj(t); n != nil && c.wrappers[n] == t {
		return w.wrappers[n]
	}
	return nil
}

// eventIn returns the Event object of world w for the event ev of world c.
func (c *Context) eventIn(w *Context, ev *js.Object, es *eventState) *js.Object {
	if w == c {
		return ev
	}
	if es.worldObjs == nil {
		es.worldObjs = map[*Context]*js.Object{c: ev}
	}
	if o := es.worldObjs[w]; o != nil {
		return o
	}
	cl := w.classes()[es.class]
	if cl == nil {
		cl = w.classes()["Event"]
	}
	o := cl.instance()
	w.events[o] = es
	w.defineIsTrusted(o)
	es.worldObjs[w] = o
	return o
}

// disposeRealm stops a world's script: its timers, its wrappers, its
// callbacks.
func (c *Context) disposeRealm() {
	c.stopObserving() // observe.go
	c.timers = nil
	c.timerMap = map[int]*jsTimer{}
	c.unmapWrappers()
	if c.realmIfMade != nil {
		c.realm().SetCallbacksEnabled(false)
	}
	for _, f := range c.onDispose {
		f()
	}
	c.onDispose = nil
}
