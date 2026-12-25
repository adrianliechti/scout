package webgpu

import (
	"encoding/binary"
	"errors"

	"github.com/adrianliechti/scout/gpu"
)

type QuerySet struct {
	device     *Device
	counters   []*gpu.Counter
	count      int
	timestamps bool
}

func (d *Device) CreateQuerySet(kind string, count int) (*QuerySet, error) {
	if d.closed {
		return nil, ErrDestroyed
	}
	timed := kind == "timestamp" && d.TimestampQuery && d.SupportsTimestamps()
	if kind != "occlusion" && !timed || count < 1 || count > 4096 {
		return nil, errors.New("unsupported query type or invalid count")
	}
	return &QuerySet{device: d, counters: make([]*gpu.Counter, count), count: count, timestamps: timed}, nil
}
func (q *QuerySet) Count() int { return q.count }
func (q *QuerySet) Destroy()   { q.counters = nil }
func (e *Encoder) query(q *QuerySet) bool {
	if q == nil || q.device != e.device || q.counters == nil {
		e.fail("invalid query set")
		return false
	}
	if e.queries == nil {
		e.queries = map[*QuerySet]bool{}
	}
	e.queries[q] = true
	return true
}

// TimestampWrites selects the queries written at the boundaries of a
// render or compute pass. Set an unused index to -1.
type TimestampWrites struct {
	QuerySet   *QuerySet
	Begin, End int
}

func (p *Pass) timestamps(w *TimestampWrites) {
	if w == nil || !p.active() || !p.e.query(w.QuerySet) {
		return
	}
	q, begin, end := w.QuerySet, w.Begin, w.End
	if !q.timestamps || begin == end || begin < -1 || end < -1 || begin >= q.count || end >= q.count {
		p.e.fail("invalid pass timestamp writes")
		return
	}
	driver := p.e.device.driver.(gpu.TimedDriver)
	p.e.add(func() {
		t := driver.BeginTiming()
		if begin >= 0 {
			q.counters[begin] = &t.Start
		}
		if end >= 0 {
			q.counters[end] = &t.End
		}
	})
	p.endTiming = driver.EndTiming
}

func (p *Pass) BeginOcclusionQuery(index int) {
	if !p.active() {
		return
	}
	q := p.queries
	if q == nil || index < 0 || index >= q.count || p.usedQueries[index] || p.state.counter != nil {
		p.e.fail("invalid occlusion query")
		return
	}
	c := &gpu.Counter{}
	p.usedQueries[index] = true
	p.state.counter = c
	p.e.add(func() { q.counters[index] = c })
}
func (p *Pass) EndOcclusionQuery() {
	if !p.active() {
		return
	}
	if p.state.counter == nil {
		p.e.fail("no active occlusion query")
		return
	}
	p.state.counter = nil
}
func (e *Encoder) ResolveQuerySet(q *QuerySet, first, count int, dst *Buffer, offset int) {
	if !e.ready() || !e.query(q) || !e.buffer(dst, QueryResolve) {
		return
	}
	if !contains(q.count, first, count) || !contains(dst.Size, offset, 8*count) || offset%256 != 0 {
		e.fail("invalid resolveQuerySet range")
		return
	}
	e.add(func() {
		e.device.Finish()
		data := make([]byte, count*8)
		for i, c := range q.counters[first : first+count] {
			if c == nil {
				continue
			}
			var result uint64
			if q.timestamps {
				// Expose nanoseconds at 100 µs granularity. Reserve zero
				// for queries which have never been written.
				const tick = 100_000
				result = (uint64(c.N)/tick + 1) * tick
			} else if c.N > 0 {
				result = 1
			}
			binary.LittleEndian.PutUint64(data[8*i:], result)
		}
		dst.writable().Write(offset, data)
	})
}
