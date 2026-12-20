package font

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"unicode/utf16"
)

// The system's emoji fonts. Chrome sets emoji presentation in the emoji
// font of the system (FontCache's fallback for emoji: Apple Color Emoji
// on macOS, Segoe UI Emoji on Windows, the font fontconfig has for the
// und-Zsye locale on Linux, Noto Color Emoji), and a font-family list
// may name an installed emoji font, or the generic family emoji. Scout
// finds them among the system's fonts (sysfonts.go) by their file names.
//
// No emoji font is embedded: where none is installed, emoji take the
// widths of wide characters and draw as boxes.

// emojiFace is an installed emoji font.
type emojiFace struct {
	path     string
	families []string // lower case
	color    bool     // it has color tables
	once     sync.Once
	f        *Font
}

var emojiFonts struct {
	once  sync.Once
	faces []*emojiFace // the preferred first
	names sync.Map     // family name → *Font, EmojiFamily's
}

// preferredEmoji are file name parts of the emoji fonts systems use, in
// order of preference.
var preferredEmoji = []string{"apple color emoji", "seguiemj", "notocoloremoji", "noto color emoji", "twemoji"}

func indexEmojiFonts() {
	sysFonts.once.Do(indexSystemFonts)
	var faces []*emojiFace
	for _, path := range sysFonts.emoji {
		fams, tags := fontNames(path)
		if len(tags) == 0 {
			continue
		}
		e := &emojiFace{path: path, families: fams}
		e.color = slices.Contains(tags, "CBDT") || slices.Contains(tags, "sbix") || slices.Contains(tags, "COLR")
		faces = append(faces, e)
	}
	rank := func(e *emojiFace) int {
		low := strings.ToLower(filepath.Base(e.path))
		r := len(preferredEmoji)
		for i, p := range preferredEmoji {
			if strings.Contains(low, p) {
				r = i
				break
			}
		}
		if !e.color {
			r += 100 // monochrome emoji fonts last
		}
		return r
	}
	slices.SortStableFunc(faces, func(a, b *emojiFace) int { return rank(a) - rank(b) })
	emojiFonts.faces = faces
}

// maxInMemoryFont is the size of an emoji font file read whole; a larger
// one keeps its bitmaps in the file, read when drawn.
const maxInMemoryFont = 32 << 20

func (e *emojiFace) font() *Font {
	e.once.Do(func() {
		info, err := os.Stat(e.path)
		if err != nil {
			return
		}
		name := strings.TrimSuffix(filepath.Base(e.path), filepath.Ext(e.path))
		if info.Size() <= maxInMemoryFont {
			data, err := os.ReadFile(e.path)
			if err != nil {
				return
			}
			if f, err := Parse(data, name); err == nil {
				e.f = f
			}
			return
		}
		if f, err := parseLarge(e.path); err == nil {
			f.file = name
			e.f = f
		}
	})
	return e.f
}

// EmojiFont returns the system's emoji font, nil when none is installed.
func EmojiFont() *Font {
	emojiFonts.once.Do(indexEmojiFonts)
	for _, e := range emojiFonts.faces {
		if f := e.font(); f != nil {
			return f
		}
	}
	return nil
}

// EmojiFamily returns the installed emoji font a font-family name names:
// one of the family emoji, or an installed emoji font's family ("Noto
// Color Emoji", "Apple Color Emoji", "Segoe UI Emoji"); nil for another
// name.
func EmojiFamily(name string) *Font {
	if v, ok := emojiFonts.names.Load(name); ok {
		return v.(*Font)
	}
	var f *Font
	n := strings.ToLower(strings.Trim(strings.TrimSpace(name), `"'`))
	if n == "emoji" {
		f = EmojiFont()
	} else if strings.Contains(n, "emoji") {
		emojiFonts.once.Do(indexEmojiFonts)
		for _, e := range emojiFonts.faces {
			if slices.Contains(e.families, n) {
				f = e.font()
				break
			}
		}
	}
	emojiFonts.names.Store(name, f)
	return f
}

// fontNames reads the family names (name IDs 1 and 16) and table tags of
// a font file (the first font of a collection), reading only those
// tables.
func fontNames(path string) (families, tags []string) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil
	}
	defer f.Close()
	read := func(off int64, n int) []byte {
		b := make([]byte, n)
		if _, err := f.ReadAt(b, off); err != nil {
			return nil
		}
		return b
	}
	be := binary.BigEndian
	base := int64(0)
	hdr := read(0, 12)
	if len(hdr) < 12 {
		return nil, nil
	}
	if string(hdr[:4]) == "ttcf" {
		if o := read(12, 4); len(o) == 4 {
			base = int64(be.Uint32(o))
		}
		if hdr = read(base, 12); len(hdr) < 12 {
			return nil, nil
		}
	}
	n := int(be.Uint16(hdr[4:]))
	dir := read(base+12, 16*n)
	if len(dir) < 16*n {
		return nil, nil
	}
	var nameOff, nameLen int64
	for i := 0; i < n; i++ {
		rec := dir[16*i:]
		tags = append(tags, string(rec[:4]))
		if string(rec[:4]) == "name" {
			nameOff, nameLen = int64(be.Uint32(rec[8:])), int64(be.Uint32(rec[12:]))
		}
	}
	if nameLen < 6 || nameLen > 1<<20 {
		return nil, tags
	}
	t := read(nameOff, int(nameLen))
	if t == nil {
		return nil, tags
	}
	count, strs := int(be.Uint16(t[2:])), int(be.Uint16(t[4:]))
	for i := 0; i < count && 6+12*i+12 <= len(t); i++ {
		r := t[6+12*i:]
		pid, eid, id := be.Uint16(r), be.Uint16(r[2:]), be.Uint16(r[6:])
		ln, off := int(be.Uint16(r[8:])), int(be.Uint16(r[10:]))
		if id != 1 && id != 16 || strs+off+ln > len(t) {
			continue
		}
		raw := t[strs+off : strs+off+ln]
		var s string
		switch {
		case pid == 3 && (eid == 1 || eid == 10) || pid == 0:
			u := make([]uint16, len(raw)/2)
			for k := range u {
				u[k] = be.Uint16(raw[2*k:])
			}
			s = string(utf16.Decode(u))
		case pid == 1 && eid == 0:
			s = string(raw) // (Mac Roman: family names are ASCII)
		default:
			continue
		}
		if s = strings.ToLower(strings.TrimSpace(s)); s != "" && !slices.Contains(families, s) {
			families = append(families, s)
		}
	}
	return families, tags
}

// lazyTables are the tables of a large font left in its file.
var lazyTables = []string{"CBDT", "sbix"}

// parseLarge loads a large font file (the first font of a collection)
// without reading its bitmap tables, which stay in the file, read when a
// glyph is drawn.
func parseLarge(path string) (f *Font, err error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() {
		if r := recover(); r != nil {
			f, err = nil, ErrFormat
		}
		if f == nil {
			file.Close()
		}
	}()
	read := func(off int64, n int) []byte {
		if n < 0 || n > maxFontData {
			webFontFail(errWebFontSize)
		}
		b := make([]byte, n)
		if _, err := file.ReadAt(b, off); err != nil {
			webFontFail(errWebFontData)
		}
		return b
	}
	be := binary.BigEndian
	base := int64(0)
	hdr := read(0, 12)
	if string(hdr[:4]) == "ttcf" {
		base = int64(be.Uint32(read(12, 4)))
		hdr = read(base, 12)
	}
	flavor, n := be.Uint32(hdr), int(be.Uint16(hdr[4:]))
	if n == 0 || n > maxWebFontTables {
		return nil, ErrFormat
	}
	dir := read(base+12, 16*n)
	var tables []sfntTable
	lazy := map[string]blob{}
	for i := 0; i < n; i++ {
		rec := dir[16*i:]
		tag := string(rec[:4])
		off, ln := int64(be.Uint32(rec[8:])), int(be.Uint32(rec[12:]))
		if slices.Contains(lazyTables, tag) {
			lazy[tag] = blob{r: file, off: off, n: ln}
			continue
		}
		tables = append(tables, sfntTable{be.Uint32(rec), read(off, ln)})
	}
	f, err = parseSFNT(buildSFNT(flavor, tables), lazy)
	return f, err
}
