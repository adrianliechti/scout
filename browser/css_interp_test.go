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

func TestCSSShapeInterpolation(t *testing.T) {
	c := &Context{}
	for _, test := range []struct {
		a, b string
		p    float64
		want string
	}{
		{"circle(10px)", "circle(50px at 30px 30px)", .25, "circle(20px at calc(37.5% + 7.5px) calc(37.5% + 7.5px))"},
		{"circle(at 10% 10%)", "circle(at 50% 30%)", .5, ""},
		{"circle(farthest-side at 10px 20px)", "circle(farthest-side at 20px 10px)", .5, ""},
		{"ellipse(10px 20px)", "ellipse(50px 40px)", -.5, "ellipse(0px 10px)"},
		{"inset(0px 10px 20px 30px)", "inset(20px 10px 30px)", .5, "inset(10px 10px 25px 20px)"},
		{"inset(1px)", "inset(9px round 10px 20px / 4px)", .5, "inset(5px round 5px 10px / 2px)"},
		{"polygon(0px 0px, 0px 50%, 50% 50%)", "polygon(round 10px, 0px 0px, 0px 100%, 100% 100%)", .5, "polygon(round 5px, 0px 0px, 0px 75%, 75% 75%)"},
		{"polygon(evenodd, 0px 0px)", "polygon(0px 20px)", .5, ""},
		{`path("M 10 0 h 20 V 4 Z")`, `path("M 20 10 H 40 v 2 Z")`, .5, `path("M 15 5 H 35 V 8 Z")`},
		{`path("M 10 0 h 20")`, `path("M 10 0 v 40")`, .5, ``},
		{`path("M 10 0")`, `path("M 10 0 Z")`, .5, ``},
		{`path("M 10 0 Z")`, `path("M 10 0")`, .5, ``},
	} {
		got, ok := c.cssInterpolate(nil, "clip-path", test.a, test.b, test.p)
		if ok != (test.want != "") || got != test.want {
			t.Errorf("%s → %s at %g = %q, %v, want %q", test.a, test.b, test.p, got, ok, test.want)
		}
	}
}
