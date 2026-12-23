package js

import "github.com/adrianliechti/scout/internal/side"

// An ObjectMap keeps values with objects for the host: unlike in a Go map,
// an entry lives no longer than its object does, also when the value refers
// to the object. The zero ObjectMap is ready to use; it must not be copied
// once used.
type ObjectMap[V any] struct{ m side.Map[V] }

// Get returns the value kept with o, or the zero value.
func (m *ObjectMap[V]) Get(o *Object) V {
	v, _ := m.Lookup(o)
	return v
}

// Lookup returns the value kept with o and whether there is one.
func (m *ObjectMap[V]) Lookup(o *Object) (v V, ok bool) {
	if o == nil {
		return v, false
	}
	return m.m.Get(o.side())
}

// Set keeps v with o.
func (m *ObjectMap[V]) Set(o *Object, v V) { m.m.Set(&o.extend().side, v) }

// Delete removes the value kept with o.
func (m *ObjectMap[V]) Delete(o *Object) {
	if o != nil {
		m.m.Delete(&o.extend().side)
	}
}

// Clear removes all values.
func (m *ObjectMap[V]) Clear() { m.m.Clear() }

// Some reports whether there may be a value: one was set and not deleted.
func (m *ObjectMap[V]) Some() bool { return m.m.Some() }
