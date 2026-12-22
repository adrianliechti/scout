package side

import (
	"math/rand"
	"runtime"
	"testing"
	"weak"
)

type object struct{ side *Entry }

func TestRandom(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	maps := make([]Map[int], 40)
	strs := make([]Map[string], 5)
	want := make([]map[*object]int, len(maps))
	for i := range want {
		want[i] = map[*object]int{}
	}
	objs := make([]*object, 20)
	for i := range objs {
		objs[i] = &object{}
	}
	for i := 0; i < 200000; i++ {
		o, k := objs[r.Intn(len(objs))], r.Intn(len(maps))
		if r.Intn(2) == 0 {
			k = r.Intn(6)
		}
		m := &maps[k]
		switch r.Intn(4) {
		case 0:
			m.Set(&o.side, i)
			want[k][o] = i
		case 1:
			_, ok := want[k][o]
			if got := m.Delete(&o.side); got != ok {
				t.Fatalf("Delete = %v, want %v", got, ok)
			}
			delete(want[k], o)
		default:
			w, ok := want[k][o]
			if v, got := m.Get(o.side); got != ok || v != w {
				t.Fatalf("Get = %v %v, want %v %v", v, got, w, ok)
			}
		}
		if m.Some() != (len(want[k]) > 0) {
			t.Fatal("Some")
		}
		if r.Intn(1000) == 0 {
			m.Clear()
			clear(want[k])
		}
		s := &strs[k%5]
		if v, ok := s.Get(o.side); ok && v != "s" {
			t.Fatal("a value of another map")
		}
		s.Set(&o.side, "s")
	}
}

func TestFree(t *testing.T) {
	var m Map[*object]
	var ps []weak.Pointer[object]
	for range 100 {
		o := &object{}
		m.Set(&o.side, o)
		ps = append(ps, weak.Make(o))
	}
	runtime.GC()
	for _, p := range ps {
		if p.Value() != nil {
			t.Fatal("an object lives on with its value")
		}
	}
}
