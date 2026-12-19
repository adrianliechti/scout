package font

import (
	"encoding/binary"
	"math/bits"
	"slices"
)

// Kerning of an instance: the pair adjustments of the GPOS "kern" feature
// vary through VariationIndex tables in their value records' device
// offsets, pointing into GDEF's item variation store. Their deltas are
// added to the XAdvance of each pair's first value record, the one kern.go
// reads, as fontTools' instancer does (rounding each delta half up); the
// rest of GPOS is left as it is.

// applyKernVariations returns GPOS with the deltas of its kern pair
// advances at the instance applied (GPOS itself if it has none).
func (in *instancer) applyKernVariations(gpos, gdef []byte) []byte {
	// GDEF 1.3 has the item variation store
	if len(gdef) < 18 || u16(gdef, 0) != 1 || u16(gdef, 2) < 3 || len(gpos) < 10 {
		return gpos
	}
	store := in.itemStore(gdef, int(u32(gdef, 14)))
	if store == nil {
		return gpos
	}
	k := kernPatcher{gpos: gpos, store: store, done: make([]uint64, len(gpos)/64+1),
		visited: map[int]bool{}, work: len(gpos) + 1<<16}
	at := func(off int) int { // u16 at off, -1 if out of range
		if off < 0 || off+2 > len(gpos) {
			return -1
		}
		return int(u16(gpos, off))
	}
	fl, ll := at(6), at(8)
	if fl <= 0 || ll <= 0 {
		return gpos
	}
	// the lookups of the kern features, as kern.go finds them
	var lookups []int
	for i, n := 0, at(fl); i < n; i++ {
		rec := fl + 2 + 6*i
		if rec+6 > len(gpos) {
			break
		}
		if string(gpos[rec:rec+4]) != "kern" {
			continue
		}
		ft := at(rec + 4)
		if ft <= 0 {
			continue
		}
		ft += fl
		for j, m := 0, at(ft+2); j < m; j++ {
			if li := at(ft + 4 + 2*j); li >= 0 && !slices.Contains(lookups, li) {
				lookups = append(lookups, li)
			}
		}
	}
	for _, li := range lookups {
		if li >= at(ll) {
			continue
		}
		lk := at(ll + 2 + 2*li)
		if lk <= 0 {
			continue
		}
		lk += ll
		typ := at(lk)
		for si, n := 0, at(lk+4); si < n; si++ {
			off := at(lk + 6 + 2*si)
			if off <= 0 {
				continue
			}
			st, t := lk+off, typ
			if t == 9 && at(st) == 1 && st+8 <= len(gpos) {
				t, st = at(st+2), st+int(u32(gpos, st+4))
			}
			if t == 2 {
				k.pairPos(st)
			}
		}
	}
	if k.out == nil {
		return gpos
	}
	return k.out
}

// kernPatcher adds the deltas to the pair adjustments of a GPOS table.
type kernPatcher struct {
	gpos    []byte
	out     []byte // the copy, once a value changes
	store   *itemStore
	done    []uint64     // XAdvance fields done, as a bit set by offset
	visited map[int]bool // subtables done
	work    int          // value records left to look at
}

// pairPos patches the PairPos subtable at st.
func (k *kernPatcher) pairPos(st int) {
	b := k.gpos
	if st <= 0 || st+16 > len(b) || k.visited[st] {
		return
	}
	k.visited[st] = true
	vf1, vf2 := int(u16(b, st+4)), int(u16(b, st+6))
	if vf1&0x44 != 0x44 { // XAdvance and its device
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
				if !k.value(ps+2+j*rec+2, ps, vf1) {
					return
				}
			}
		}
	case 2:
		rec := sz1 + sz2
		cnt := min(int(u16(b, st+12))*int(u16(b, st+14)), (len(b)-st-16)/rec)
		for j := 0; j < cnt; j++ {
			if !k.value(st+16+j*rec, st, vf1) {
				return
			}
		}
	}
}

// value adds the delta of the value record at off (format vf, device
// offsets from base) to its XAdvance. It reports false when the work
// allowed is done.
func (k *kernPatcher) value(off, base, vf int) bool {
	if k.work--; k.work < 0 {
		return false
	}
	b := k.gpos
	xa, dev := off+2*bits.OnesCount(uint(vf&0x3)), off+2*bits.OnesCount(uint(vf&0x3f))
	if dev+2 > len(b) || k.done[xa/64]&(1<<(xa%64)) != 0 {
		return true
	}
	k.done[xa/64] |= 1 << (xa % 64)
	d := base + int(u16(b, dev))
	if d == base || d+6 > len(b) || u16(b, d+4) != 0x8000 { // not a VariationIndex table
		return true
	}
	delta := roundHalfUp(k.store.delta(int(u16(b, d)), int(u16(b, d+2))))
	if delta == 0 {
		return true
	}
	if k.out == nil {
		k.out = slices.Clone(b)
	}
	binary.BigEndian.PutUint16(k.out[xa:], uint16(clampInt(float64(i16(b, xa))+delta, -0x8000, 0x7fff)))
	return true
}
