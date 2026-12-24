package js

import (
	"fmt"
	"testing"
)

// TestMapHash checks that the keys that programs use are spread well among the
// buckets of a map.
func TestMapHash(t *testing.T) {
	r := New()
	const n = 10000
	keys := map[string]func(i int) Value{
		"integers":          func(i int) Value { return Number(float64(i)) },
		"negative ones":     func(i int) Value { return Number(float64(-i)) },
		"multiples of 1000": func(i int) Value { return Number(float64(i * 1000)) },
		"multiples of 4096": func(i int) Value { return Number(float64(i * 4096)) },
		"pairs":             func(i int) Value { return Number(float64(i%100*65536 + i/100)) },
		"times":             func(i int) Value { return Number(1.7e12 + float64(i)*1000) },
		"fractions":         func(i int) Value { return Number(float64(i) / 8) },
		"thirds":            func(i int) Value { return Number(float64(i) / 3) },
		"addresses":         func(i int) Value { return Number(float64(i)*(1<<32) + 5) },
		"objects":           func(i int) Value { return objVal(r.newObjectProto(r.objectProto, classObject)) },
		"strings":           func(i int) Value { return StringValue(fmt.Sprint("key", i)) },
	}
	for what, key := range keys {
		m := newOrderedMap()
		for i := range n {
			m.add(key(i))
		}
		steps := 0
		for i := range m.entries {
			e := &m.entries[i]
			for at := m.buckets[e.hash&uint32(len(m.buckets)-1)]; int(at) != i+1; at = m.entries[at-1].chain {
				steps++
			}
			steps++
		}
		if int(m.size) != n && what != "negative ones" {
			t.Errorf("%s: %d keys of %d", what, m.size, n)
		}
		t.Logf("%s: %.2f entries looked at for each", what, float64(steps)/n)
		if steps > 3*n {
			t.Errorf("%s: %.1f entries looked at for each", what, float64(steps)/n)
		}
	}
}
