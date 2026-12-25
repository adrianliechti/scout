package pdf

import (
	"bytes"
	"errors"
	"fmt"
	"strconv"
)

// cursor handles the small amount of file syntax outside PDF objects.
type cursor []byte

func (c *cursor) space() {
	for len(*c) > 0 {
		switch (*c)[0] {
		case ' ', '\t', '\r', '\n', '\f', 0:
			*c = (*c)[1:]
		case '%':
			i := bytes.IndexAny(*c, "\r\n")
			if i < 0 {
				*c = nil
				return
			}
			*c = (*c)[i:]
		default:
			return
		}
	}
}

func (c *cursor) take(token string) bool {
	c.space()
	if !bytes.HasPrefix(*c, []byte(token)) {
		return false
	}
	*c = (*c)[len(token):]
	return true
}

func (c *cursor) number() int {
	n := c.offset()
	if n > 1<<31-1 {
		return -1
	}
	return int(n)
}

func (c *cursor) offset() int64 {
	c.space()
	i := 0
	for i < len(*c) && (*c)[i] >= '0' && (*c)[i] <= '9' {
		i++
	}
	n, err := strconv.ParseUint(string((*c)[:i]), 10, 63)
	if err != nil {
		return -1
	}
	*c = (*c)[i:]
	return int64(n)
}

func (f *file) indirect(offset int64) (ref, object, error) {
	var r ref
	if offset < 0 || offset >= f.size {
		return r, nil, errors.New("pdf: invalid object offset")
	}
	buf := f.block(offset)
	c := cursor(buf)
	r.id, r.gen = c.number(), c.number()
	if r.id <= 0 || r.gen < 0 || !c.take("obj") {
		return r, nil, fmt.Errorf("pdf: expected indirect object at %d", offset)
	}
	at := offset + int64(len(buf)-len(c))
	o, n, err := f.objectAt(at)
	if err != nil {
		return r, nil, err
	}
	at += int64(n)
	buf = f.block(at)
	c = buf
	d, ok := o.(dict)
	if !ok || !c.take("stream") {
		return r, o, nil
	}
	c = bytes.TrimLeft(c, " \t")
	c = bytes.TrimPrefix(c, []byte("\r"))
	c = bytes.TrimPrefix(c, []byte("\n"))
	start := at + int64(len(buf)-len(c))
	length := f.number(d["Length"])
	if length < 0 || int64(length) > f.size-start || d["Length"] == nil ||
		!bytes.HasPrefix(bytes.TrimLeft(f.block(start+int64(length)), " \r\n\t"), []byte("endstream")) {
		// Some writers leave a stale /Length after editing a stream.
		end := f.index(start, start+min(f.size-start, maxStream+16), "endstream")
		if end < 0 {
			return r, nil, errors.New("pdf: missing endstream")
		}
		for _, newline := range []byte{'\n', '\r'} {
			if end > start {
				if b := f.block(end - 1); len(b) > 0 && b[0] == newline {
					end--
				}
			}
		}
		length = int(end - start)
	}
	return r, f.streamAt(d, start, length), nil
}

func xrefStart(c cursor) bool {
	if len(c) == 0 || c[0] < '0' || c[0] > '9' {
		return bytes.HasPrefix(c, []byte("xref"))
	}
	return c.number() > 0 && c.number() >= 0 && c.take("obj")
}

func (f *file) readXRefs(header int64) error {
	const marker = "startxref"
	pos := f.lastIndex(f.size, marker)
	if pos < 0 {
		return errors.New("pdf: missing startxref")
	}
	c := cursor(f.block(pos + int64(len(marker))))
	offset := c.offset()
	if offset <= 0 || offset >= f.size {
		return errors.New("pdf: invalid startxref")
	}
	// A byte-order mark or wrapper added after writing the PDF leaves all
	// offsets relative to the original header. Respect absolute offsets
	// when the writer has already accounted for the prefix.
	if header > 0 && header < f.size-offset && xrefStart(f.block(offset+header)) && !xrefStart(f.block(offset)) {
		f.base += header
		f.size -= header
		f.window = nil
		if f.reader == nil {
			f.data = f.data[header:]
		}
	}
	// Read revisions newest first. A free entry in a later revision must
	// mask an object previously stored at that number.
	seen := make(map[int64]bool)
	for offset > 0 {
		if err := f.ctx.Err(); err != nil {
			return err
		}
		if seen[offset] || offset >= f.size || len(seen) >= 256 {
			return errors.New("pdf: invalid cross-reference chain")
		}
		seen[offset] = true
		revision := uint16(len(seen))
		buf := f.block(offset)
		c = buf
		var trailer dict
		var err error
		if c.take("xref") {
			trailer, err = f.classicXRef(c, offset+int64(len(buf)), revision)
			if err == nil {
				if extra, _ := integer(f.resolve(trailer["XRefStm"])); extra > 0 {
					// Hybrid-reference files include compressed entries in
					// a supplemental stream in the same revision.
					_, err = f.streamXRef(extra, revision)
				}
			}
		} else {
			trailer, err = f.streamXRef(offset, 0)
		}
		if err != nil {
			return err
		}
		for key, value := range trailer {
			if _, exists := f.trailer[key]; !exists {
				f.trailer[key] = value
			}
		}
		offset, _ = integer(f.resolve(trailer["Prev"]))
	}
	return nil
}

func (f *file) classicXRef(c cursor, end int64, revision uint16) (dict, error) {
	// Entries have a fixed, short format, but a table can span many windows.
	refill := func() {
		if len(c) < 1024 && end < f.size {
			at := end - int64(len(c))
			c = f.block(at)
			end = at + int64(len(c))
		}
	}
	for {
		refill()
		if c.take("trailer") {
			break
		}
		first, count := c.number(), c.number()
		if first < 0 || count < 0 || first > 1<<31-1-count {
			return nil, errors.New("pdf: invalid cross-reference subsection")
		}
		if count > maxObjects {
			return nil, fmt.Errorf("%w: PDF cross-reference table", ErrLimit)
		}
		for i := range count {
			refill()
			offset, generation := c.offset(), c.number()
			if offset < 0 || generation < 0 {
				return nil, errors.New("pdf: invalid cross-reference entry")
			}
			if c.take("f") {
				offset = 0
			} else if !c.take("n") {
				return nil, errors.New("pdf: unknown cross-reference entry")
			}
			id := first + i
			if f.entries[id] == nil {
				if len(f.entries) >= maxObjects {
					return nil, fmt.Errorf("%w: PDF object count", ErrLimit)
				}
				e := &entry{offset: offset, generation: generation}
				if offset == 0 {
					e.freeRevision = revision
				}
				f.entries[id] = e
			}
		}
	}
	obj, _, err := f.objectAt(end - int64(len(c)))
	if err != nil {
		return nil, err
	}
	d, ok := obj.(dict)
	if !ok {
		return nil, errors.New("pdf: invalid trailer dictionary")
	}
	return d, nil
}

func (f *file) streamXRef(offset int64, hybridRevision uint16) (dict, error) {
	_, obj, err := f.indirect(offset)
	if err != nil {
		return nil, err
	}
	stream, ok := obj.(*stream)
	if !ok || stream.dict["Type"] != name("XRef") {
		return nil, errors.New("pdf: expected cross-reference stream")
	}
	d := stream.dict
	data, err := f.streamBytes(stream)
	if err != nil {
		return nil, err
	}
	w := f.array(d["W"])
	if len(w) != 3 {
		return nil, errors.New("pdf: invalid cross-reference field widths")
	}
	widths := [3]int{}
	rowSize := 0
	for i := range widths {
		widths[i] = f.number(w[i])
		if widths[i] < 0 || widths[i] > 8 {
			return nil, errors.New("pdf: invalid cross-reference field width")
		}
		rowSize += widths[i]
	}
	index := f.array(d["Index"])
	if len(index) == 0 {
		index = array{int64(0), d["Size"]}
	}
	if rowSize == 0 || len(index)%2 != 0 {
		return nil, errors.New("pdf: invalid cross-reference index")
	}
	for i := 0; i < len(index); i += 2 {
		first, count := f.number(index[i]), f.number(index[i+1])
		if first < 0 || count < 0 || first > 1<<31-1-count || count > len(data)/rowSize {
			return nil, errors.New("pdf: invalid cross-reference range")
		}
		if count > maxObjects {
			return nil, fmt.Errorf("%w: PDF cross-reference stream", ErrLimit)
		}
		for j := range count {
			var fields [3]uint64
			for k, width := range widths {
				for _, b := range data[:width] {
					fields[k] = fields[k]<<8 | uint64(b)
				}
				data = data[width:]
			}
			if widths[0] == 0 {
				fields[0] = 1
			}
			// Only ordinary entries have a file offset. Compressed
			// entries hold the number of the containing object instead.
			limit := uint64(1<<31 - 1)
			if fields[0] == 1 {
				limit = 1<<63 - 1
			}
			if fields[0] != 0 && (fields[0] > 1<<31-1 || fields[1] > limit || fields[2] > 1<<31-1) {
				return nil, errors.New("pdf: cross-reference value out of range")
			}
			id := first + j
			if old := f.entries[id]; old != nil && (hybridRevision == 0 || old.freeRevision != hybridRevision) {
				continue
			}
			if len(f.entries) >= maxObjects {
				return nil, fmt.Errorf("%w: PDF object count", ErrLimit)
			}
			e := &entry{}
			switch fields[0] {
			case 1:
				e.offset, e.generation = int64(fields[1]), int(fields[2])
			case 2:
				e.container, e.index = int(fields[1]), int(fields[2])
			}
			f.entries[id] = e
		}
	}
	return d, nil
}

// An object stream starts with pairs of object numbers and byte offsets
// relative to /First. Index the stream once and parse only requested objects.
func (f *file) compressed(id int, e *entry) (object, error) {
	stream, ok := f.resolve(ref{id: e.container}).(*stream)
	if !ok || stream.dict["Type"] != name("ObjStm") {
		return nil, errors.New("pdf: missing object stream")
	}
	data, err := f.streamBytes(stream)
	if err != nil {
		return nil, err
	}
	if container := f.entries[e.container]; !container.indexed {
		container.indexed = true
		first, count := f.number(stream.dict["First"]), f.number(stream.dict["N"])
		if first < 1 || first > len(data) || count < 1 || count > maxObjects {
			return nil, errors.New("pdf: invalid object stream header")
		}
		c := cursor(data[:first])
		for i := range count {
			number, off := c.number(), c.number()
			if number < 0 || off < 0 || off >= len(data)-first {
				return nil, errors.New("pdf: invalid compressed object offset")
			}
			if target := f.entries[number]; target != nil && target.container == e.container && target.index == i {
				target.offset = int64(first + off)
			}
		}
	}
	if e.offset == 0 || e.offset >= int64(len(data)) {
		return nil, fmt.Errorf("pdf: missing compressed object %d", id)
	}
	value, _, err := parseObject(data[e.offset:])
	return value, err
}

// rebuildIndex handles single-revision files whose offsets were invalidated
// by a downstream edit (for example, a print log inserted between objects).
// Require the final classic trailer and root. Never guess a catalog, combine
// revisions, or resolve page data before processing the encryption dictionary.
func (f *file) rebuildIndex() error {
	trailerPos := f.lastIndex(f.size, "trailer")
	if trailerPos < 0 {
		return errors.New("pdf: missing trailer")
	}
	o, _, err := f.objectAt(trailerPos + int64(len("trailer")))
	if err != nil {
		return err
	}
	trailer, ok := o.(dict)
	if !ok || trailer["Root"] == nil || trailer["Prev"] != nil || trailer["XRefStm"] != nil {
		return errors.New("pdf: cannot rebuild cross-reference chain")
	}
	end := f.lastIndex(trailerPos, "xref")
	if b := f.block(end - 1); len(b) == 0 || (b[0] != '\n' && b[0] != '\r') {
		end = trailerPos // the table itself may be missing
	}
	f.entries = make(map[int]*entry)
	f.trailer = trailer
	continuation := false
	for offset := int64(0); offset < end; {
		if err := f.ctx.Err(); err != nil {
			return err
		}
		base := offset
		line := f.block(base)
		if len(line) == 0 {
			return f.err
		}
		line = line[:min(int64(len(line)), end-base)]
		n := bytes.IndexAny(line, "\r\n")
		skip := continuation
		continuation = n < 0
		if n < 0 {
			n = len(line)
			offset += int64(n)
		} else {
			offset += int64(n) + 1
		}
		if skip {
			continue
		}
		c := cursor(bytes.TrimLeft(line[:n], " \t"))
		at := base + int64(n-len(c))
		if len(c) == 0 || c[0] < '0' || c[0] > '9' {
			continue
		}
		id, generation := c.number(), c.number()
		if id <= 0 || generation < 0 || generation > 65535 || !c.take("obj") {
			continue
		}
		if len(f.entries) >= maxObjects {
			return fmt.Errorf("%w: PDF object count", ErrLimit)
		}
		// Prefer the last definition of repeated content, but require
		// unambiguous catalog and security dictionaries.
		if f.entries[id] != nil {
			r := ref{id: id, gen: generation}
			if trailer["Root"] == r || trailer["Encrypt"] == r {
				return errors.New("pdf: ambiguous trailer reference")
			}
		}
		f.entries[id] = &entry{offset: at, generation: generation}
		// Advance past the object body. A stream can itself contain
		// object-looking lines that are not part of this index.
		if next := f.index(base, end, "endobj"); next >= 0 {
			offset = next + int64(len("endobj"))
			continuation = false
		} else {
			break
		}
	}
	return nil
}
