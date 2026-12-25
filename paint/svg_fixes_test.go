package paint

import (
	"fmt"
	"testing"

	"github.com/adrianliechti/scout/internal/svgpath"
)

// The flags of an arc are one character each: path data may run them
// into the next number ("a1 1 0 001.03 1.714", as YouTube's icons do).
func TestPathArcFlags(t *testing.T) {
	cases := []struct{ d, want string }{
		{"a1 1 0 001.03 1.714", "a 1 1 0 0 0 1.03 1.714"},
		{"M12 2a10 10 0 100 20 10 10 0 000-20Z", "M 12 2 a 10 10 0 1 0 0 20 10 10 0 0 0 0 -20 Z"},
		{"A5 5 0 1 1 10 0", "A 5 5 0 1 1 10 0"},
		{"a2 2 0 0110 0l1.5.5", "a 2 2 0 0 1 10 0 l 1.5 0.5"},
	}
	for _, tc := range cases {
		got := ""
		scan := svgpath.New(tc.d)
		for scan.Next() {
			if !scan.Implicit {
				if got != "" {
					got += " "
				}
				got += string(scan.Cmd)
			}
			for _, n := range scan.Args[:scan.N] {
				got += " " + fmt.Sprint(n)
			}
		}
		if !scan.Complete() {
			t.Errorf("failed to consume %q", tc.d)
		}
		if got != tc.want {
			t.Errorf("%q:\n got %s\nwant %s", tc.d, got, tc.want)
		}
	}
}
