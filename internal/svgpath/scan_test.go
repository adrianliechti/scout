package svgpath

import (
	"strings"
	"testing"
)

func TestScan(t *testing.T) {
	for _, tc := range []struct {
		data, cmd string
		ok        bool
	}{
		{"", "", false},
		{" M0 0 10,10 -20 .5 z ", "MLLz", true},
		{"m1e-3-.5.75-.2a2 2 0 0110 0 2 2 0 10-10-1", "mlaa", true},
		{"M0 0H1 2v3 4zZ", "MHHvvzZ", true},
		{"M0,0 L 2 2 4", "ML", false},
		{"M0 0L1e 2", "M", false},
		{"m1 2 3. 4", "m", false},
		{"M0,0A1 1 90 2 0 10 10", "M", false},
		{"M0,0A1 1 0 01z", "M", false},
		{"M1,,2", "", false},
		{"M,1,2", "", false},
		{"M0 0z42", "Mz", false},
		{"M1 2z,", "Mz", false},
		{"M1 2L1e4096 0", "M", false},
		{"M1 2unknown", "M", false},
	} {
		s := New(tc.data)
		var commands strings.Builder
		for s.Next() {
			commands.WriteByte(s.Cmd)
		}
		if commands.String() != tc.cmd || s.Complete() != tc.ok {
			t.Errorf("%q produced %q complete=%t, want %q complete=%t", tc.data, commands.String(), s.Complete(), tc.cmd, tc.ok)
		}
	}
}

func BenchmarkScan(b *testing.B) {
	const d = "M12 2a10 10 0 100 20 10 10 0 000-20Zm-4.5 6.5v7l7-3.5z"
	b.ReportAllocs()
	for b.Loop() {
		s := New(d)
		for s.Next() {
		}
		if !s.Complete() {
			b.Fatal("incomplete path")
		}
	}
}
