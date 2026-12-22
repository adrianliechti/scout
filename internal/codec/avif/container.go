package avif

// ISO BMFF boxes and HEIF item locations. Every cursor is restricted to
// the parent box, and every extent is checked against its data source.
type cursor []byte

func (c *cursor) take(n int) cursor {
	if n < 0 || n > len(*c) {
		panic(invalid)
	}
	v := (*c)[:n]
	*c = (*c)[n:]
	return v
}

func (c *cursor) uint(n int) uint64 {
	if n > 8 {
		panic(invalid)
	}
	var v uint64
	for _, b := range c.take(n) {
		v = v<<8 | uint64(b)
	}
	return v
}

func (c *cursor) fullBox() (int, int) {
	return int(c.uint(1)), int(c.uint(3))
}

type box struct {
	kind string
	body cursor
}

func (c *cursor) box() box {
	size := c.uint(4)
	kind := string(c.take(4))
	header := uint64(8)
	if size == 1 {
		size = c.uint(8)
		header = 16
	}
	if size == 0 && header == 8 {
		size = uint64(len(*c)) + header
	}
	if size < header || size-header > uint64(len(*c)) {
		panic(invalid)
	}
	return box{kind, c.take(int(size - header))}
}

type item struct {
	width, height, rotation, mirror int
	config, payload                 cursor
	codec, alpha, nclx, full        bool
	matrix                          int
	grid                            bool    // made of cells, row by row
	cells                           []*item // (of a grid)
	cols                            int
}

// picture is the primary image and what makes it transparent, which its
// colors may be multiplied with already.
type picture struct {
	main, alpha   *item
	premultiplied bool
}

// parts are the coded images of an item: itself, or a grid's cells.
func (it *item) parts() []*item {
	if it == nil {
		return nil
	}
	if it.grid {
		return it.cells
	}
	return []*item{it}
}

func parse(data cursor) picture {
	if len(data) > 64<<20 {
		panic(unsupported)
	}
	file := data
	ft := data.box()
	if ft.kind != "ftyp" {
		panic(invalid)
	}
	avif := string(ft.body.take(4)) == "avif"
	ft.body.take(4)
	for len(ft.body) > 0 {
		if string(ft.body.take(4)) == "avif" {
			avif = true
		}
	}
	if !avif {
		panic(unsupported)
	}
	var meta cursor
	for len(data) > 0 {
		b := data.box()
		if b.kind == "meta" {
			meta = b.body
			break
		}
	}
	if v, _ := meta.fullBox(); v != 0 {
		panic(unsupported)
	}
	var primary uint64
	var idat, iloc, iprp, iref, iinf cursor
	for len(meta) > 0 {
		b := meta.box()
		switch b.kind {
		case "pitm":
			v, _ := b.body.fullBox()
			primary = b.body.uint(2 + 2*v)
		case "iloc":
			iloc = b.body
		case "idat":
			idat = b.body
		case "iprp":
			iprp = b.body
		case "iref":
			iref = b.body
		case "iinf":
			iinf = b.body
		}
	}
	if primary == 0 {
		panic(invalid)
	}
	items := make(map[uint64]*item)
	version, _ := iinf.fullBox()
	count := iinf.uint(2 + 2*btoi(version != 0))
	if count > 1024 {
		panic(unsupported)
	}
	for range count {
		b := iinf.box()
		if b.kind != "infe" {
			continue
		}
		v, _ := b.body.fullBox()
		if v != 2 && v != 3 {
			continue
		}
		id := b.body.uint(2 + 2*(v-2))
		if b.body.uint(2) == 0 {
			switch string(b.body.take(4)) {
			case "av01":
				items[id] = &item{}
			case "grid":
				items[id] = &item{grid: true}
			}
		}
	}
	main := items[primary]
	if main == nil {
		panic(unsupported)
	}
	properties(iprp, items)
	pic := picture{main: main}
	if len(iref) > 0 {
		version, _ := iref.fullBox()
		size := 2 + 2*version
		for len(iref) > 0 {
			ref := iref.box()
			from := ref.body.uint(size)
			it := items[from]
			if it == nil {
				continue
			}
			for range ref.body.uint(2) {
				to := ref.body.uint(size)
				switch ref.kind {
				case "auxl":
					if to == primary && it.alpha {
						pic.alpha = it
					}
				case "prem":
					pic.premultiplied = pic.premultiplied || it == main
				case "dimg":
					cell := items[to]
					if !it.grid || cell == nil || cell.grid {
						panic(invalid)
					}
					it.cells = append(it.cells, cell)
				}
			}
		}
	}
	locations(iloc, file, idat, items, pic)
	for _, it := range []*item{pic.main, pic.alpha} {
		if it == nil {
			continue
		}
		if it.width <= 0 || it.height <= 0 || len(it.payload) == 0 {
			panic(invalid)
		}
		if it.grid {
			it.layout()
		}
		for _, c := range it.parts() {
			if !c.codec || c.width <= 0 || c.height <= 0 || len(c.payload) == 0 {
				panic(invalid)
			}
		}
		// Bound decoded memory independently of the number of tiles.
		if it.width > 16384 || it.height > 16384 || it.width > 16_777_216/it.height {
			panic(unsupported)
		}
	}
	return pic
}

// layout reads the grid item (ISO/IEC 23008-12 §6.6.2.3): its cells, all of
// one size, cover it.
func (it *item) layout() {
	d := it.payload
	d.take(1)
	size := 2 + 2*int(d.uint(1)&1)
	rows := int(d.uint(1)) + 1
	it.cols = int(d.uint(1)) + 1
	if w, h := int(d.uint(size)), int(d.uint(size)); w != it.width || h != it.height || len(it.cells) != rows*it.cols {
		panic(invalid)
	}
	c := it.cells[0]
	if c.width*it.cols < it.width || c.height*rows < it.height {
		panic(invalid)
	}
	for _, o := range it.cells {
		if o.width != c.width || o.height != c.height {
			panic(invalid)
		}
	}
}

func properties(iprp cursor, items map[uint64]*item) {
	props := []box{{}}
	for len(iprp) > 0 {
		b := iprp.box()
		switch b.kind {
		case "ipco":
			for len(b.body) > 0 {
				if len(props) > 32767 {
					panic(invalid)
				}
				props = append(props, b.body.box())
			}
		case "ipma":
			v, flags := b.body.fullBox()
			size := 1 + flags&1
			mask := uint64(1) << (8*size - 1)
			for range b.body.uint(4) {
				it := items[b.body.uint(2+2*v)]
				for range b.body.uint(1) {
					a := b.body.uint(size)
					i := a & (mask - 1)
					if it == nil || i == 0 {
						continue
					}
					if i >= uint64(len(props)) {
						panic(invalid)
					}
					prop := props[i]
					d := prop.body
					switch prop.kind {
					case "ispe":
						d.take(4)
						it.width, it.height = int(d.uint(4)), int(d.uint(4))
					case "av1C":
						if d.uint(1) != 129 {
							panic(invalid)
						}
						d.take(3)
						it.codec, it.config = true, d
					case "colr":
						if string(d.take(4)) == "nclx" {
							d.take(4)
							it.nclx, it.matrix, it.full = true, int(d.uint(2)), d.uint(1)&128 != 0
						}
					case "irot":
						if it.mirror != 0 {
							panic(unsupported)
						}
						it.rotation = int(d.uint(1) & 3)
					case "imir":
						it.mirror = int(d.uint(1)&1) + 1
					case "auxC":
						d.take(4)
						const alpha = "urn:mpeg:mpegB:cicp:systems:auxiliary:alpha\x00"
						it.alpha = len(d) >= len(alpha) && string(d[:len(alpha)]) == alpha
					case "pixi", "pasp":
					default:
						if a&mask != 0 {
							panic(unsupported)
						}
					}
				}
			}
		}
	}
}

func locations(c, file, idat cursor, items map[uint64]*item, pic picture) {
	v, _ := c.fullBox()
	if v > 2 {
		panic(unsupported)
	}
	sizes := c.uint(2)
	offset, length, base, index := int(sizes>>12), int(sizes>>8&15), int(sizes>>4&15), int(sizes&15)
	idSize := 2 + 2*btoi(v == 2)
	used := map[*item]bool{pic.main: true, pic.alpha: true}
	for _, it := range [...]*item{pic.main, pic.alpha} {
		for _, c := range it.parts() {
			used[c] = true
		}
	}
	for range c.uint(idSize) {
		it := items[c.uint(idSize)]
		src := file
		if v != 0 {
			switch c.uint(2) & 15 {
			case 0:
			case 1:
				src = idat
			default:
				panic(unsupported)
			}
		}
		if c.uint(2) != 0 {
			panic(unsupported)
		}
		start := c.uint(base)
		if start > uint64(len(src)) {
			panic(invalid)
		}
		src = src[start:]
		count := c.uint(2)
		for part := range count {
			if v != 0 {
				c.uint(index)
			}
			off, n := c.uint(offset), c.uint(length)
			if off > uint64(len(src)) || n > uint64(len(src))-off {
				panic(invalid)
			}
			if n == 0 {
				n = uint64(len(src)) - off
			}
			if it != nil && used[it] {
				if part == 0 {
					it.payload = src[off : off+n]
				} else { // (a copy, of its parts)
					it.payload = append(it.payload[:len(it.payload):len(it.payload)], src[off:off+n]...)
				}
			}
		}
	}
}
