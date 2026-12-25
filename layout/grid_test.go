package layout

import (
	"math"
	"testing"
)

// Return a grid with fixed column count (row count for column flow)
// and the given spans along that axis.
func placementGrid(flow GridAutoFlow, tracks int, spans ...int) *Box {
	b := &Box{Style: NewStyle()}
	b.Style.GridAutoFlow = flow
	col := flow == FlowColumn || flow == FlowColumnDense
	list := []TrackEntry{{Count: tracks, Sizes: []TrackSize{{}}}}
	if col {
		b.Style.GridTemplateRows = list
	} else {
		b.Style.GridTemplateColumns = list
	}
	for _, n := range spans {
		s := NewStyle()
		if col {
			s.GridRowStart = GridLine{Span: n}
		} else {
			s.GridColumnStart = GridLine{Span: n}
		}
		b.Children = append(b.Children, &Box{Style: s})
	}
	return b
}

func TestGridPlacement(t *testing.T) {
	for _, flow := range []GridAutoFlow{FlowRow, FlowColumn, FlowRowDense, FlowColumnDense} {
		col := flow == FlowColumn || flow == FlowColumnDense
		dense := flow == FlowRowDense || flow == FlowColumnDense
		b := placementGrid(flow, 3, 2, 2, 1)
		_, _, items, _, _ := new(lctx).gridSetup(b, -1, -1)
		wantC, wantR := 2, 1
		if dense {
			wantR = 0
		}
		if col {
			wantC, wantR = wantR, wantC
		}
		if it := items[2]; it.c0 != wantC || it.r0 != wantR {
			t.Errorf("flow %d: item after gap at (%d,%d), want (%d,%d)", flow, it.c0, it.r0, wantC, wantR)
		}
		// A later item can extend the implicit grid before the first
		// fully automatic item is placed.
		for _, fixed := range []bool{false, true} {
			b = placementGrid(flow, 1, 1, 1, 3)
			if fixed {
				s := b.Children[2].Style
				if col {
					s.GridRowStart = GridLine{Line: 3}
				} else {
					s.GridColumnStart = GridLine{Line: 3}
				}
			}
			_, _, items, _, _ = new(lctx).gridSetup(b, -1, -1)
			wantC, wantR = 1, 0
			if col {
				wantC, wantR = wantR, wantC
			}
			if it := items[1]; it.c0 != wantC || it.r0 != wantR {
				t.Errorf("flow %d, fixed %v: item before wider grid at (%d,%d), want (%d,%d)", flow, fixed, it.c0, it.r0, wantC, wantR)
			}
		}
	}
}

func TestGridLockedRows(t *testing.T) {
	// A two-column item starting in a definite row leaves a gap
	// before a fixed item spanning both rows.
	for _, flow := range []GridAutoFlow{FlowRow, FlowRowDense} {
		b := placementGrid(flow, 4, 1, 2, 1)
		b.Children[0].Style.GridColumnStart = GridLine{Line: 2}
		b.Children[0].Style.GridRowStart = GridLine{Line: 1}
		b.Children[0].Style.GridRowEnd = GridLine{Span: 2}
		for _, child := range b.Children[1:] {
			child.Style.GridRowStart = GridLine{Line: 2}
		}
		cols, _, items, _, _ := new(lctx).gridSetup(b, -1, -1)
		want := 4
		if flow == FlowRowDense {
			want = 0
		}
		if items[1].c0 != 2 || items[2].c0 != want || len(cols) != max(4, want+1) {
			t.Errorf("flow %d: starts %d, %d (%d columns), want 2, %d", flow, items[1].c0, items[2].c0, len(cols), want)
		}
	}
}

func TestGridImplicitLines(t *testing.T) {
	b := &Box{Style: NewStyle(), Children: []*Box{{Style: NewStyle()}, {Style: NewStyle()}}}
	a, z := b.Children[0].Style, b.Children[1].Style
	a.GridColumnStart, a.GridRowStart = GridLine{Line: -10000}, GridLine{Line: -10000}
	z.GridColumnEnd, z.GridRowEnd = GridLine{Line: 10000}, GridLine{Line: 10000}
	cols, rows, items, _, _ := new(lctx).gridSetup(b, -1, -1)
	if len(cols) != 19998 || len(rows) != 19998 || items[0].c0 != 0 || items[1].c1 != 19998 {
		t.Fatalf("lines -10000 to 10000: grid %d x %d, want 19998 x 19998", len(cols), len(rows))
	}
}

func TestGridLimits(t *testing.T) {
	// No per-cell storage. The first item alone spans 100 million cells.
	b := placementGrid(FlowRow, math.MaxInt, gridLimit, 1)
	b.Style.GridTemplateRows = b.Style.GridTemplateColumns
	a := b.Children[0].Style
	a.GridColumnStart, a.GridRowStart = GridLine{Line: 1}, GridLine{Line: 1}
	a.GridColumnEnd, a.GridRowEnd = GridLine{Span: math.MaxInt}, GridLine{Span: math.MaxInt}
	cols, rows, items, _, _ := new(lctx).gridSetup(b, -1, -1)
	if len(cols) != gridLimit || len(rows) != gridLimit || items[0].c1 != gridLimit || items[0].r1 != gridLimit || items[1].r0 != gridLimit-1 || items[1].r1 != gridLimit {
		t.Fatalf("oversized grid %d x %d, first area end (%d,%d), next rows [%d,%d)", len(cols), len(rows), items[0].c1, items[0].r1, items[1].r0, items[1].r1)
	}
	for _, tc := range []struct {
		start, end GridLine
		lo, hi     int
	}{
		{GridLine{Line: math.MinInt}, GridLine{}, -gridLimit, 1 - gridLimit},
		{GridLine{}, GridLine{Line: math.MaxInt}, gridLimit - 1, gridLimit},
		{GridLine{Line: math.MaxInt, Name: "col"}, GridLine{Line: math.MinInt, Name: "col"}, -gridLimit, gridLimit},
		{GridLine{Line: gridLimit - 1}, GridLine{Span: math.MaxInt}, gridLimit - 2, gridLimit},
		{GridLine{Span: math.MaxInt}, GridLine{Line: 1}, -gridLimit, 0},
	} {
		lo, hi, ok := resolveLines(tc.start, tc.end, 2, nil)
		if !ok || lo != tc.lo || hi != tc.hi {
			t.Errorf("%v / %v: [%d,%d), want [%d,%d)", tc.start, tc.end, lo, hi, tc.lo, tc.hi)
		}
	}
}

func TestGridTrackContributions(t *testing.T) {
	// The item with the largest min-content size need not be the one
	// with an automatic minimum or the largest max-content size.
	items := []*gridItem{
		{c1: 1, rows: contribs{minimum: 8, minContent: 70, maxContent: 80}},
		{c1: 1, rows: contribs{minimum: 5, minContent: 32, maxContent: 37, autoMin: true}},
		{c1: 1, rows: contribs{minimum: 20, minContent: 21, maxContent: 111}},
	}
	length := func(l Length) TrackBreadth { return TrackBreadth{Kind: TrackLength, Len: l} }
	fr := TrackBreadth{Kind: TrackFr, Fr: 1}
	flex := TrackSize{Min: length(Px(0)), Max: fr}
	pct := Track(length(Pct(50)))
	auto := Track(TrackBreadth{Kind: TrackAuto})
	for _, tc := range []struct {
		name        string
		track       TrackSize
		avail, want float64
		measure     bool
	}{
		{"fixed", Track(length(Px(27))), 100, 27, false},
		{"known percentage", pct, 100, 50, false},
		{"indefinite percentage", pct, maxContentAvail, 111, true},
		{"fixed minimum with definite space", flex, 160, 160, false},
		{"fixed minimum without definite space", flex, maxContentAvail, 111, true},
		{"flex automatic minimum", Track(fr), 21, 32, true},
		{"automatic minimum", auto, minContentAvail, 32, true},
		{"automatic maximum", auto, maxContentAvail, 111, true},
	} {
		calls := 0
		got := sizeTracks([]TrackSize{tc.track}, items, true, tc.avail, 0, false, func(it *gridItem) contribs {
			calls++
			return it.rows
		})
		if got[0] != tc.want || (calls > 0) != tc.measure {
			t.Errorf("%s: %v, %d item measurements, want %g, measure=%v", tc.name, got, calls, tc.want, tc.measure)
		}
	}
}
