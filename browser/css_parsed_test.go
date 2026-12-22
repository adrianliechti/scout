package browser

import "testing"

// The tests check that nothing changes the component values that
// cssParseComponents shares.
func init() { cssParsed.verify = true }

func TestCSSParsedShared(t *testing.T) {
	var c cssParsedCache
	a, b := c.get("1px solid  red"), c.get("1px solid  red")
	if len(a) != 5 || &a[0] != &b[0] {
		t.Fatalf("not shared: %v %v", a, b)
	}
	if cap(a) != len(a) {
		t.Error("appending would write to the shared values")
	}
	for i := range 3 * cssParsedCount {
		c.get(cssNum(float64(i)) + "px")
	}
	if n := len(c.now) + len(c.old); n > 2*cssParsedCount {
		t.Errorf("%d kept", n)
	}
	if d := c.get("1px solid  red"); &a[0] == &d[0] {
		t.Error("kept longer than two generations")
	}
}
