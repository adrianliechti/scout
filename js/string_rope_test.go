package js

import (
	"runtime"
	"strings"
	"testing"
	"unsafe"
)

func TestStringSize(t *testing.T) {
	if n := unsafe.Sizeof(String{}); n != 32 {
		t.Errorf("a string takes %d bytes", n)
	}
}

func TestNewASCII(t *testing.T) {
	ss := make([]*String, 258)
	for n := range ss {
		s, b := newASCII(n)
		if len(b) != n || s.Len() != n {
			t.Fatalf("length %d produced a %d-byte buffer and a string of length %d", n, len(b), s.Len())
		}
		for i := range b {
			b[i] = byte((n + i) % 128)
		}
		ss[n] = s
	}
	runtime.GC()
	for n, s := range ss {
		v := s.String()
		for i := 0; i < n; i++ {
			if v[i] != byte((n+i)%128) {
				t.Fatalf("length %d corrupted at byte %d", n, i)
			}
		}
	}
}

func TestNewASCIIAllocations(t *testing.T) {
	var s *String
	for _, n := range []int{1, 16, 17, 32, 33, 48, 49, 64, 65, 80, 81, 96, 97, 112, 113, 128} {
		got := testing.AllocsPerRun(100, func() {
			var b []byte
			s, b = newASCII(n)
			b[n-1] = 'x'
		})
		if got > 1 {
			t.Fatalf("length %d took %g allocations", n, got)
		}
		runtime.KeepAlive(s)
	}
}

// TestRopes joins strings of all lengths in all ways.
func TestRopes(t *testing.T) {
	r := New()
	part := func(n int, wide bool) (*String, string) {
		s := strings.Repeat("abcdefghijklm", n/13+1)[:n]
		if wide && n > 0 {
			s = s[:n-1] + "ü"
		}
		return NewString(s), s
	}
	for n := range 40 {
		for m := range 40 {
			for form := range 8 {
				a, as := part(n, form&1 != 0)
				b, bs := part(m, form&2 != 0)
				c, cs := part(7, form&4 != 0)
				if got := r.concat(r.concat(a, b), c).String(); got != as+bs+cs {
					t.Fatalf("(%q + %q) + %q = %q", as, bs, cs, got)
				}
				if got := r.concat(a, r.concat(b, c)).String(); got != as+bs+cs {
					t.Fatalf("%q + (%q + %q) = %q", as, bs, cs, got)
				}
				d := r.concat(r.concat(a, c), r.concat(c, r.concat(c, b)))
				if got := d.String(); got != as+cs+cs+cs+bs || d.Len() != len([]rune(got)) {
					t.Fatalf("(%q + %q) + (%[2]q + (%[2]q + %q)) = %q", as, cs, bs, got)
				}
			}
		}
	}
	// (deep in both directions)
	left, right, want := NewString("x"), NewString("x"), "x"
	for i := range 5000 {
		c := string(rune('a' + i%26))
		left, right, want = r.concat(left, NewString(c)), r.concat(NewString(c), right), want+c
	}
	back := []byte(want[1:])
	for i, j := 0, len(back)-1; i < j; i, j = i+1, j-1 {
		back[i], back[j] = back[j], back[i]
	}
	if left.String() != want || right.String() != string(back)+"x" {
		t.Error("long ropes are wrong")
	}
}

// TestRopesRead checks that short strings that are read are not made as ropes
// for long, and that others are.
func TestRopesRead(t *testing.T) {
	r, a, b := New(), NewString("0123456789"), NewString("abcdefghij")
	count := func(read bool) (ropes int) {
		for range 20000 {
			s := r.concat(a, b)
			if s.form == stringRope {
				ropes++
			}
			if read {
				s.flatten()
			}
		}
		return ropes
	}
	if n := count(false); n != 20000 {
		t.Errorf("%d of 20000 that nobody read were ropes", n)
	}
	if n := count(true); n > 5000 {
		t.Errorf("%d of 20000 that were read were ropes", n)
	}
	count(false)
	if n := count(false); n < 15000 {
		t.Errorf("%d of 20000 that nobody read any more were ropes", n)
	}
}
