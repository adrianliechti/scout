package shader

import (
	"cmp"
	"slices"
)

// packs reports whether variables fit in rows of four components, by the
// algorithm of GLSL ES 1.00's appendix A.7. Shaders count on just that, so
// their uniforms and varyings are not to be counted another way.
func packs(types []*Type, rows int) bool {
	type item struct{ order, width, rows int }
	var items []item
	var add func(t *Type, n int)
	add = func(t *Type, n int) {
		switch {
		case t.Basic == Array:
			add(t.Elem, n*t.Len)
		case t.Basic == StructOf:
			for range n {
				for _, f := range t.Struct.Fields {
					add(f.Type, 1)
				}
			}
		case t.Basic == Sampler:
			items = append(items, item{6, 1, n})
		case t.Cols == 2 && t.Rows == 2: // takes whole rows
			items = append(items, item{1, 4, 2 * n})
		case t.Matrix():
			items = append(items, item{map[int]int{4: 0, 3: 3, 2: 5}[t.Rows], t.Rows, t.Cols * n})
		default:
			items = append(items, item{map[int]int{4: 2, 3: 4, 2: 5, 1: 6}[t.Rows], t.Rows, n})
		}
	}
	for _, t := range types {
		add(t, 1)
	}
	slices.SortStableFunc(items, func(a, b item) int {
		return cmp.Or(cmp.Compare(a.order, b.order), cmp.Compare(b.rows, a.rows))
	})
	used := 0
	i := 0
	for ; i < len(items) && items[i].width >= 3; i++ {
		if used += items[i].rows; used > rows {
			return false
		}
	}
	// what is left: the fourth column beside those of three, and all below
	four := 0
	for _, x := range items[:i] {
		if x.width == 4 {
			four += x.rows
		}
	}
	left, right := rows-used, rows-used
	for ; i < len(items) && items[i].width == 2; i++ {
		switch n := items[i].rows; {
		case n <= left:
			left -= n
		case n <= right:
			right -= n
		default:
			return false
		}
	}
	// what each column has free is in one piece: the pairs of the first two
	// columns are at its top, those of the others at the end
	free := [4]int{left, left, right, used - four + right}
	for ; i < len(items); i++ {
		n, column := items[i].rows, -1
		for c, f := range free {
			if f >= n && (column < 0 || f < free[column]) {
				column = c
			}
		}
		if column < 0 {
			return false
		}
		free[column] -= n
	}
	return true
}
