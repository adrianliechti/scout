package layout

import (
	"slices"
	"testing"
)

func TestFlexOrder(t *testing.T) {
	child := func(order int) *Box {
		st := NewStyle()
		st.Order = order
		return &Box{Style: st}
	}
	a, b, c, d := child(1), child(0), child(1), child(-1)
	abs := child(-2)
	abs.Style.Position = PositionAbsolute
	for i, tc := range []struct{ input, want []*Box }{
		{[]*Box{d, b, a, c}, []*Box{d, b, a, c}},
		{[]*Box{d, abs, b}, []*Box{d, b}},
		{[]*Box{a, abs, c, d, b}, []*Box{d, b, a, c}},
		{[]*Box{c, a, d, b}, []*Box{d, b, c, a}},
		{[]*Box{abs}, nil},
	} {
		box := &Box{Children: slices.Clone(tc.input)}
		if got := flexOrder(box); !slices.Equal(got, tc.want) {
			t.Errorf("case %d returned children in the wrong order", i)
		}
		if !slices.Equal(box.Children, tc.input) {
			t.Fatal("layout changed the original child order")
		}
	}
}
