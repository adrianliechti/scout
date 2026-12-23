package browser

import (
	"weak"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/internal/side"
	"github.com/adrianliechti/scout/js"
)

// What a document keeps with its nodes and script objects lives in
// nodeMaps and js.ObjectMaps, not in Go maps: a map would keep every node
// a page ever made, with its tree and its script object, and pages make
// and drop nodes all the time.

// A nodeMap keeps values with nodes: an entry lives no longer than its
// node does, also when the value refers to the node. The zero nodeMap is
// ready to use; it must not be copied once used.
type nodeMap[V any] struct{ m side.Map[V] }

func (m *nodeMap[V]) get(n *html.Node) V {
	v, _ := m.lookup(n)
	return v
}

func (m *nodeMap[V]) lookup(n *html.Node) (v V, ok bool) {
	if n == nil {
		return v, false
	}
	return m.m.Get(n.Side)
}

func (m *nodeMap[V]) set(n *html.Node, v V) { m.m.Set(&n.Side, v) }

func (m *nodeMap[V]) del(n *html.Node) bool { return n != nil && m.m.Delete(&n.Side) }

func (m *nodeMap[V]) clear() { m.m.Clear() }

// some reports whether there may be a value: one was set and not deleted.
func (m *nodeMap[V]) some() bool { return m.m.Some() }

// A stateMap is a nodeMap that tells which nodes' values change.
type stateMap[V comparable] struct {
	nodeMap[V]
	changed func(*html.Node)
}

func (m *stateMap[V]) set(n *html.Node, v V) {
	if old, ok := m.lookup(n); !ok || old != v {
		m.nodeMap.set(n, v)
		m.note(n)
	}
}

func (m *stateMap[V]) del(n *html.Node) {
	if m.nodeMap.del(n) {
		m.note(n)
	}
}

func (m *stateMap[V]) note(n *html.Node) {
	if m.changed != nil {
		m.changed(n)
	}
}

// A weakList lists objects without keeping them.
type weakList[T any] struct {
	items []weak.Pointer[T]
	limit int
}

// A nodeList lists nodes without keeping them.
type nodeList = weakList[html.Node]

func (l *weakList[T]) add(x *T) {
	if len(l.items) >= max(l.limit, 32) {
		l.all() // (forgets those that are gone)
		l.limit = 2 * len(l.items)
	}
	l.items = append(l.items, weak.Make(x))
}

// all returns the objects that are left, in the order they were added.
func (l *weakList[T]) all() []*T {
	var out []*T
	keep := l.items[:0]
	for _, p := range l.items {
		if x := p.Value(); x != nil {
			keep, out = append(keep, p), append(out, x)
		}
	}
	clear(l.items[len(keep):])
	l.items = keep
	return out
}

// nodeWrapper is a node's script object and the realm that made it.
type nodeWrapper struct {
	o *js.Object
	c *Context
}

// wrapper returns n's script object, nil if it has none: that of a frame
// that is gone is seen by the frame's own code only.
func (c *Context) wrapper(n *html.Node) *js.Object {
	w := c.wrappers.get(n)
	if w.o != nil && w.c != c && w.c.disposed {
		return nil
	}
	return w.o
}

// without returns a copy of s without its element i. (Appending what
// follows it to s[:i:i] would keep the array, with the element, when that
// is the only one.)
func without[T any](s []T, i int) []T {
	if len(s) == 1 {
		return nil
	}
	return append(s[:i:i], s[i+1:]...)
}
