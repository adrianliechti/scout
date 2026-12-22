package zstd

import "math/bits"

// An fseTable decodes a finite state entropy code (RFC 8878 §4.1): the
// state indexes it, for its symbol, and the bits that make the next state.
type fseTable struct {
	t   []fseEntry
	log uint
}

type fseEntry struct {
	sym, bits uint8
	base      uint16
}

// readCounts reads a table description (RFC 8878 §4.1.1): the normalized
// counts of up to len(norm) symbols, whose number it returns, the table's
// log2 size and the description's size in bytes.
func readCounts(b []byte, norm []int16, maxLog uint) (nsym int, log uint, used int, err error) {
	pos := uint(0) // in bits
	peek := func() uint32 {
		var v uint32
		for i := range uint(4) {
			if k := pos/8 + i; k < uint(len(b)) {
				v |= uint32(b[k]) << (8 * i)
			}
		}
		return v >> (pos % 8)
	}
	if len(b) == 0 {
		return 0, 0, 0, errInvalid
	}
	log = uint(b[0]&15) + 5
	if log > maxLog {
		return 0, 0, 0, errInvalid
	}
	pos = 4
	remaining, threshold, width := 1<<log+1, 1<<log, log+1
	for remaining > 1 {
		if nsym >= len(norm) {
			return 0, 0, 0, errInvalid
		}
		v := int(peek())
		small := 2*threshold - 1 - remaining // the values that take a bit less
		count := v & (threshold - 1)
		if count < small {
			pos += width - 1
		} else {
			if count = v & (2*threshold - 1); count >= threshold {
				count -= small
			}
			pos += width
		}
		count--
		if count < 0 {
			remaining--
		} else {
			remaining -= count
		}
		if remaining < 1 {
			return 0, 0, 0, errInvalid
		}
		norm[nsym] = int16(count)
		nsym++
		if count == 0 { // runs of further zeros
			for {
				k := int(peek() & 3)
				pos += 2
				if nsym+k > len(norm) || pos > uint(len(b))*8 {
					return 0, 0, 0, errInvalid
				}
				nsym += k // (norm is zero there)
				if k < 3 {
					break
				}
			}
		}
		for remaining < threshold {
			width--
			threshold >>= 1
		}
	}
	used = int(pos+7) / 8
	if used > len(b) {
		return 0, 0, 0, errInvalid
	}
	return nsym, log, used, nil
}

// buildFSE makes the table of normalized counts (RFC 8878 §4.1.1), in buf
// if it is large enough.
func buildFSE(buf []fseEntry, norm []int16, log uint) []fseEntry {
	size := 1 << log
	if cap(buf) < size {
		buf = make([]fseEntry, size, 1<<9)
	}
	t := buf[:size]
	var next [256]uint16
	high := size - 1
	for sym, n := range norm {
		if n < 0 { // less than one: the cells at the end
			t[high].sym = uint8(sym)
			high--
			next[sym] = 1
		} else {
			next[sym] = uint16(n)
		}
	}
	step, mask, pos := size>>1+size>>3+3, size-1, 0
	for sym, n := range norm {
		for range max(n, 0) {
			t[pos].sym = uint8(sym)
			for {
				if pos = (pos + step) & mask; pos <= high {
					break
				}
			}
		}
	}
	for i := range t {
		e := &t[i]
		n := next[e.sym]
		next[e.sym]++
		e.bits = uint8(log) - uint8(bits.Len16(n)-1)
		e.base = n<<e.bits - uint16(size)
	}
	return t
}

// The tables of blocks that describe none (RFC 8878 §3.1.1.3.2.2).
var (
	litLenDefault = fseTable{buildFSE(nil, []int16{4, 3, 2, 2, 2, 2, 2, 2, 2, 2, 2, 2, 2, 1, 1, 1, 2, 2, 2, 2, 2, 2, 2, 2,
		2, 3, 2, 1, 1, 1, 1, 1, -1, -1, -1, -1}, 6), 6}
	matchDefault = fseTable{buildFSE(nil, []int16{1, 4, 3, 2, 2, 2, 2, 2, 2, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1,
		1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, -1, -1, -1, -1, -1, -1, -1}, 6), 6}
	offDefault = fseTable{buildFSE(nil, []int16{1, 1, 1, 1, 1, 1, 2, 2, 2, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1,
		-1, -1, -1, -1, -1}, 5), 5}
)
