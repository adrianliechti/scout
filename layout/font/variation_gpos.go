package font

import (
	"encoding/binary"
	"math/bits"
	"slices"
)

// Positioning of an instance: the values of GPOS (pair and single
// adjustments, the anchors of marks and joined letters) vary through
// VariationIndex tables in place of their device tables, pointing into
// GDEF's item variation store. Their deltas are added to the values, as
// fontTools' instancer does (rounding each delta half up).

// applyPosVariations returns GPOS with the deltas of its values at the
// instance applied (GPOS itself if it has none).
func (in *instancer) applyPosVariations(gpos, gdef []byte) []byte {
	// GDEF 1.3 has the item variation store
	if len(gdef) < 18 || u16(gdef, 0) != 1 || u16(gdef, 2) < 3 || len(gpos) < 10 {
		return gpos
	}
	store := in.itemStore(gdef, int(u32(gdef, 14)))
	if store == nil {
		return gpos
	}
	k := posPatcher{gpos: gpos, store: store, done: make([]uint64, len(gpos)/64+1),
		visited: map[int]bool{}, work: len(gpos) + 1<<16}
	ll := k.at(8)
	if ll <= 0 {
		return gpos
	}
	for li, nl := 0, k.at(ll); li < nl; li++ {
		lk := k.at(ll + 2 + 2*li)
		if lk <= 0 {
			continue
		}
		lk += ll
		typ := k.at(lk)
		for si, n := 0, k.at(lk+4); si < n; si++ {
			off := k.at(lk + 6 + 2*si)
			if off <= 0 {
				continue
			}
			st, t := lk+off, typ
			if t == 9 && k.at(st) == 1 && st+8 <= len(gpos) {
				t, st = k.at(st+2), st+int(u32(gpos, st+4))
			}
			if st <= 0 || st+6 > len(gpos) || k.visited[st] {
				continue
			}
			k.visited[st] = true
			switch t {
			case 1:
				k.singlePos(st)
			case 2:
				k.pairPos(st)
			case 3:
				for i, n := 0, 2*k.at(st+4); i < n; i++ {
					k.anchorAt(st, st+6+2*i)
				}
			case 4, 5, 6:
				k.markPos(st, t == 5)
			}
		}
	}
	if k.out == nil {
		return gpos
	}
	return k.out
}

// posPatcher adds the deltas to the values of a GPOS table.
type posPatcher struct {
	gpos    []byte
	out     []byte // the copy, once a value changes
	store   *itemStore
	done    []uint64     // values done, as a bit set by offset
	visited map[int]bool // subtables done
	work    int          // values left to look at
}

// at returns the u16 at off, -1 if it is out of range.
func (k *posPatcher) at(off int) int {
	if off < 0 || off+2 > len(k.gpos) {
		return -1
	}
	return int(u16(k.gpos, off))
}

// singlePos patches the SinglePos subtable at st.
func (k *posPatcher) singlePos(st int) {
	vf := k.at(st + 4)
	if vf&0xf0 == 0 {
		return
	}
	switch k.at(st) {
	case 1:
		k.record(st+6, st, vf)
	case 2:
		size := 2 * bits.OnesCount(uint(vf&0xff))
		for i, n := 0, k.at(st+6); i < n && k.record(st+8+i*size, st, vf); i++ {
		}
	}
}

// markPos patches the anchors of the MarkBasePos, MarkLigPos or
// MarkMarkPos subtable at st.
func (k *posPatcher) markPos(st int, lig bool) {
	classes, ma, ba := k.at(st+6), k.at(st+8), k.at(st+10)
	if classes <= 0 || ma <= 0 || ba <= 0 {
		return
	}
	ma, ba = st+ma, st+ba
	for i, n := 0, k.at(ma); i < n; i++ {
		if !k.anchorAt(ma, ma+2+4*i+2) {
			return
		}
	}
	matrix := func(t int) bool {
		for i, n := 0, k.at(t)*classes; i < n; i++ {
			if !k.anchorAt(t, t+2+2*i) {
				return false
			}
		}
		return true
	}
	if !lig {
		matrix(ba)
		return
	}
	for i, n := 0, k.at(ba); i < n; i++ {
		if off := k.at(ba + 2 + 2*i); off > 0 && !matrix(ba+off) {
			return
		}
	}
}

// anchorAt patches the anchor table whose offset from base is at off. It
// reports false when the work allowed is done or the table ends.
func (k *posPatcher) anchorAt(base, off int) bool {
	if k.work--; k.work < 0 {
		return false
	}
	a := k.at(off)
	if a <= 0 {
		return a == 0
	}
	if a += base; k.at(a) == 3 {
		k.value(a+2, a, a+6)
		k.value(a+4, a, a+8)
	}
	return true
}

// pairPos patches the PairPos subtable at st.
func (k *posPatcher) pairPos(st int) {
	b := k.gpos
	if st+16 > len(b) {
		return
	}
	vf1, vf2 := int(u16(b, st+4)), int(u16(b, st+6))
	if (vf1|vf2)&0xf0 == 0 { // no devices
		return
	}
	sz1, sz2 := 2*bits.OnesCount(uint(vf1&0xff)), 2*bits.OnesCount(uint(vf2&0xff))
	switch u16(b, st) {
	case 1:
		for i, n := 0, int(u16(b, st+8)); i < n && st+12+2*i <= len(b); i++ {
			ps := st + int(u16(b, st+10+2*i))
			if ps+2 > len(b) || k.visited[ps] {
				continue
			}
			k.visited[ps] = true
			rec := 2 + sz1 + sz2
			cnt := min(int(u16(b, ps)), (len(b)-ps-2)/rec)
			for j := 0; j < cnt; j++ {
				if o := ps + 2 + j*rec + 2; !k.record(o, ps, vf1) || !k.record(o+sz1, ps, vf2) {
					return
				}
			}
		}
	case 2:
		rec := sz1 + sz2
		cnt := min(int(u16(b, st+12))*int(u16(b, st+14)), (len(b)-st-16)/rec)
		for j := 0; j < cnt; j++ {
			if o := st + 16 + j*rec; !k.record(o, st, vf1) || !k.record(o+sz1, st, vf2) {
				return
			}
		}
	}
}

// record patches the value record at off (format vf, device offsets from
// base). It reports false when the work allowed is done.
func (k *posPatcher) record(off, base, vf int) bool {
	if k.work--; k.work < 0 {
		return false
	}
	dev := off + 2*bits.OnesCount(uint(vf&0xf))
	for i := range 4 {
		if vf&(0x10<<i) == 0 {
			continue
		}
		if vf&(1<<i) != 0 {
			k.value(off+2*bits.OnesCount(uint(vf&(1<<i-1))), base, dev)
		}
		dev += 2
	}
	return true
}

// value adds the delta of the VariationIndex table whose offset from base
// is at dev to the value at off.
func (k *posPatcher) value(off, base, dev int) {
	b := k.gpos
	if off+2 > len(b) || dev+2 > len(b) || k.done[off/64]&(1<<(off%64)) != 0 {
		return
	}
	k.done[off/64] |= 1 << (off % 64)
	d := base + int(u16(b, dev))
	if d == base || d+6 > len(b) || u16(b, d+4) != 0x8000 { // not a VariationIndex table
		return
	}
	delta := roundHalfUp(k.store.delta(int(u16(b, d)), int(u16(b, d+2))))
	if delta == 0 {
		return
	}
	if k.out == nil {
		k.out = slices.Clone(b)
	}
	binary.BigEndian.PutUint16(k.out[off:], uint16(clampInt(float64(i16(b, off))+delta, -0x8000, 0x7fff)))
}
