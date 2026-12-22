// Package side keeps values with objects, so that a value lives no longer
// than its object does, also when it refers to the object: a map whose keys
// are such objects would keep them all.
//
// An object has a list of the values of any number of maps, whose head it
// provides the place for.
package side

import (
	"sync/atomic"
	"unsafe"
)

// Entry heads a value kept with an object. A nil *Entry is an empty list.
type Entry struct {
	id   uint32 // the map's (tableID: a table of all entries)
	next *Entry
}

type entry[V any] struct {
	Entry
	v V
}

// A table has the entries of an object in more than listMax maps.
type table struct {
	Entry
	m map[uint32]*Entry
}

const (
	tableID = ^uint32(0)
	listMax = 24
)

var ids atomic.Uint32

// Map keeps values of type V with objects. The zero Map is empty and ready
// to use. It must not be copied once used.
type Map[V any] struct {
	id uint32
	n  int
}

func (m *Map[V]) find(e *Entry) *entry[V] {
	if e != nil && e.id == tableID {
		e = (*table)(unsafe.Pointer(e)).m[m.id]
		return (*entry[V])(unsafe.Pointer(e))
	}
	for ; e != nil; e = e.next {
		if e.id == m.id {
			// e heads an entry[V]: the id is this map's
			return (*entry[V])(unsafe.Pointer(e))
		}
	}
	return nil
}

// Get returns the value kept with the object whose list is head.
func (m *Map[V]) Get(head *Entry) (v V, ok bool) {
	if head == nil || m.id == 0 {
		return v, false
	}
	if e := m.find(head); e != nil {
		return e.v, true
	}
	return v, false
}

// Set keeps v with an object.
func (m *Map[V]) Set(head **Entry, v V) {
	if m.id == 0 {
		m.id = ids.Add(1)
	}
	if e := m.find(*head); e != nil {
		e.v = v
		return
	}
	m.n++
	e := &entry[V]{Entry: Entry{id: m.id}, v: v}
	h := *head
	switch {
	case h == nil:
		*head = &e.Entry
		return
	case h.id == tableID:
		(*table)(unsafe.Pointer(h)).m[m.id] = &e.Entry
		return
	}
	// The first entry stays the first: a node's is its wrapper, which is
	// asked for most.
	e.next, h.next = h.next, &e.Entry
	n := 0
	for x := h; x != nil; x = x.next {
		n++
	}
	if n > listMax {
		t := &table{Entry: Entry{id: tableID}, m: make(map[uint32]*Entry, 2*n)}
		for x := h; x != nil; {
			nx := x.next
			t.m[x.id], x.next = x, nil
			x = nx
		}
		*head = &t.Entry
	}
}

// Delete removes the value kept with an object and reports whether there
// was one.
func (m *Map[V]) Delete(head **Entry) bool {
	h := *head
	if h == nil || m.id == 0 {
		return false
	}
	if h.id == tableID {
		t := (*table)(unsafe.Pointer(h)).m
		if t[m.id] == nil {
			return false
		}
		delete(t, m.id)
		m.n--
		return true
	}
	for p := head; *p != nil; p = &(*p).next {
		if (*p).id == m.id {
			*p = (*p).next
			m.n--
			return true
		}
	}
	return false
}

// Clear forgets all values.
func (m *Map[V]) Clear() { m.id, m.n = 0, 0 }

// Some reports whether m may have a value: one was set and not deleted (its
// object may be gone).
func (m *Map[V]) Some() bool { return m.n > 0 }
