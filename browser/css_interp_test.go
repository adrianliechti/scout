package browser

import "testing"

func TestCSSInterpolationComponents(t *testing.T) {
	c := &Context{}
	for _, test := range []struct {
		prop, from, to string
		progress       float64
		want           string
	}{
		{"width", "10px", "1px", 1.5, "0px"},
		{"width", "10%", "1%", 1.5, "0%"},
		{"left", "10px", "20%", 0, "calc(0% + 10px)"},
		{"left", "10px", "20%", 1, "20%"},
		{"left", "0%", "16px", 1, "calc(0% + 16px)"},
		{"object-position", " 15%   -10px ", "12px 100%", .5, "calc(7.5% + 6px) calc(50% - 5px)"},
		{"background-position-x", " 25px ,   50% ", " 5px, 20%  ", .5, "15px, 35%"},
	} {
		a, b := cssParseComponents(test.from), cssParseComponents(test.to)
		x, y := cssSerializeValues(a), cssSerializeValues(b)
		v, ok := c.cssInterpValues(nil, test.prop, a, b, test.progress)
		if s := cssSerializeValues(v); !ok || s != test.want {
			t.Errorf("%s %q → %q at %g = %q, %v, want %q", test.prop, test.from, test.to, test.progress, s, ok, test.want)
		}
		if cssSerializeValues(a) != x || cssSerializeValues(b) != y {
			t.Errorf("sampling %s changed its inputs", test.prop)
		}
	}
	if _, ok := c.cssInterpValues(nil, "left", cssParseComponents("0px 0px"), cssParseComponents(" 10px "), .5); ok {
		t.Error("interpolated values with different arities")
	}
}
