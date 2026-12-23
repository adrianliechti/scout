package font

// Where lookups may start (context.go): the glyphs of a lookup's first
// coverage, but those only sequences with combining marks start with (the
// i that loses its dot under an accent). Text with combining marks is
// shaped by the engine anyway.

// starts calls add with the glyphs the subtable may apply at without a
// mark next to them; mark reports the marks.
func (s *otSubtable) starts(gsub bool, mark func(uint16) bool, add func(uint16) bool) {
	st := s.r
	cov := firstCoverage(st, s.typ, gsub)
	ctx, chain := uint16(5), uint16(6)
	if !gsub {
		ctx, chain = 7, 8
	}
	covered := func(yes func(i int, g uint16) bool) {
		for i, g := range coverageGlyphs(cov) {
			if !mark(g) && yes(i, g) {
				add(g)
			}
		}
	}
	always := func(int, uint16) bool { return true }
	switch {
	case gsub && s.typ == 4:
		covered(func(i int, _ uint16) bool {
			if i >= st.u16(4) {
				return false
			}
			set := st.sub(st.u16(6 + 2*i))
			for j, n := 0, count(set, 0, 2); j < n; j++ {
				lig := set.sub(set.u16(2 + 2*j))
				if !anyOf(values{lig, 4}, lig.u16(2)-1, func(v int) bool { return mark(uint16(v)) }) {
					return true
				}
			}
			return false
		})
	case (s.typ == ctx || s.typ == chain) && st.u16(0) == 3:
		onlyMarks := func(off int) bool { return allMarks(st.sub(off), mark) }
		if s.typ == ctx {
			if n := st.u16(2); !anyOf(values{st, 6}, n, onlyMarks) {
				covered(always)
			}
			return
		}
		o := 2
		for range 3 { // backtrack, input, lookahead
			n := st.u16(o)
			if anyOf(values{st, o + 2}, n, onlyMarks) {
				return
			}
			o += 2 + 2*n
		}
		covered(always)
	case s.typ == ctx || s.typ == chain:
		first := 4 // the offset of the rule sets' count
		kinds := [3]func(int) bool{}
		byGlyph := func(v int) bool { return mark(uint16(v)) }
		kinds[0], kinds[1], kinds[2] = byGlyph, byGlyph, byGlyph
		var cls reader
		if st.u16(0) == 2 {
			if s.typ == ctx {
				first, cls = 6, st.sub(st.u16(4))
				kinds[1] = markClasses(cls, mark)
			} else {
				first, cls = 10, st.sub(st.u16(6))
				kinds[0], kinds[1], kinds[2] = markClasses(st.sub(st.u16(4)), mark), markClasses(cls, mark), markClasses(st.sub(st.u16(8)), mark)
			}
		}
		// by rule set: whether one of its rules needs no mark
		n := st.u16(first)
		plain := make([]int8, min(n, 1<<16))
		free := func(i int) bool {
			if i >= len(plain) {
				return false
			}
			if plain[i] == 0 {
				plain[i] = -1
				if ruleWithoutMarks(st.sub(st.u16(first+2+2*i)), s.typ == chain, kinds) {
					plain[i] = 1
				}
			}
			return plain[i] > 0
		}
		covered(func(i int, g uint16) bool {
			if st.u16(0) == 2 {
				i = classOf(cls, g)
			}
			return free(i)
		})
	default:
		covered(always)
	}
}

// ruleWithoutMarks reports whether a rule set has a rule none of whose
// sequences (backtrack, input, lookahead) needs a mark.
func ruleWithoutMarks(rs reader, chain bool, marks [3]func(int) bool) bool {
	for i, n := 0, count(rs, 0, 2); i < n; i++ {
		r := rs.sub(rs.u16(2 + 2*i))
		if !chain {
			if c := r.u16(0); c > 0 && !anyOf(values{r, 4}, c-1, marks[1]) {
				return true
			}
			continue
		}
		nb := r.u16(0)
		o := 2 + 2*nb
		ni := r.u16(o)
		if ni == 0 {
			continue
		}
		o2 := o + 2 + 2*(ni-1)
		if !anyOf(values{r, 2}, nb, marks[0]) && !anyOf(values{r, o + 2}, ni-1, marks[1]) &&
			!anyOf(values{r, o2 + 2}, r.u16(o2), marks[2]) {
			return true
		}
	}
	return false
}

// anyOf reports whether one of the n values satisfies f.
func anyOf(v values, n int, f func(int) bool) bool {
	for i := range min(n, len(v.r.b)/2) {
		if f(v.at(i)) {
			return true
		}
	}
	return false
}

// allMarks reports whether a coverage table has marks and nothing else.
func allMarks(cov reader, mark func(uint16) bool) bool {
	gs := coverageGlyphs(cov)
	for _, g := range gs {
		if !mark(g) {
			return false
		}
	}
	return len(gs) > 0
}

// markClasses returns which classes of a class definition have marks and
// nothing else.
func markClasses(c reader, mark func(uint16) bool) func(int) bool {
	other, marks := map[int]bool{0: true}, map[int]bool{}
	note := func(g uint16, v int) {
		if mark(g) {
			marks[v] = true
		} else {
			other[v] = true
		}
	}
	switch c.u16(0) {
	case 1:
		start := c.u16(2)
		for i, n := 0, count(c, 4, 2); i < n; i++ {
			note(uint16(start+i), c.u16(6+2*i))
		}
	case 2:
		for i, n := 0, count(c, 2, 6); i < n; i++ {
			o := 4 + 6*i
			for g := c.u16(o); g <= c.u16(o+2); g++ {
				note(uint16(g), c.u16(o+4))
			}
		}
	}
	return func(v int) bool { return marks[v] && !other[v] }
}
