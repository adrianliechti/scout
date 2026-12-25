package font

// ParseSubset reads the glyph outlines of a TrueType or OpenType subset
// embedded in a PDF. These fonts need only work by glyph ID. Producers
// often omit the character map and PostScript names or pack tables
// without the padding required by an sfnt file. Keep Parse strict for
// web fonts.
func ParseSubset(data []byte, name string) (*Font, error) {
	if len(data) < 12 || len(data) > maxFontData {
		return nil, ErrFormat
	}
	switch string(data[:4]) {
	case "\x00\x01\x00\x00", "true", "OTTO":
	default:
		return nil, ErrFormat
	}
	t := tableDir(data)
	if t["head"] == nil || t["maxp"] == nil {
		return nil, ErrFormat
	}
	if len(t["cmap"]) == 0 {
		// A format 4 cmap containing just the required sentinel segment.
		t["cmap"] = []byte{
			0, 0, 0, 1, 0, 3, 0, 1, 0, 0, 0, 12,
			0, 4, 0, 24, 0, 0, 0, 2, 0, 2, 0, 0, 0, 0,
			255, 255, 0, 0, 255, 255, 0, 1, 0, 0,
		}
	}
	t["post"] = make([]byte, 32)
	t["post"][1] = 3 // format 3, no names
	var tables []sfntTable
	total := 0
	for _, key := range []string{"head", "hhea", "hmtx", "maxp", "cmap", "post", "loca", "glyf", "CFF ", "OS/2"} {
		if b := t[key]; len(b) > 0 {
			total += len(b)
			if total > len(data)+68 {
				return nil, errWebFontData
			}
			tables = append(tables, sfntTable{sfntTag(key), b})
		}
	}
	b, err := packTables(u32(data, 0), tables)
	if err != nil {
		return nil, err
	}
	return Parse(b, name)
}
