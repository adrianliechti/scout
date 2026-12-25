package font

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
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
	file, err := os.Open(path)
	if err != nil {
		return nil, nil
	}
	defer file.Close()
	f := fontFile{file}
	all := f.fonts()
	if len(all) == 0 {
		return nil, nil
	}
	for _, t := range f.tables(all[0]) {
		tags = append(tags, t.tag)
		if t.tag == "name" && t.n <= 1<<20 {
			names := nameRecords(f.read(t.off, int(t.n)))
			families = append(names[1], names[16]...)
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
	ff := fontFile{file}
	bases := ff.fonts()
	if len(bases) == 0 {
		return nil, ErrFormat
	}
	hdr := ff.read(bases[0], 4)
	if hdr == nil {
		return nil, ErrFormat
	}
	tables := ff.tables(bases[0])
	lazy := map[string]blob{}
	tables = slices.DeleteFunc(tables, func(t tableAt) bool {
		if !slices.Contains(lazyTables, t.tag) {
			return false
		}
		lazy[t.tag] = blob{r: file, off: t.off, n: int(t.n)}
		return true
	})
	data, _, err := ff.sfnt(u32(hdr, 0), tables)
	if err != nil {
		return nil, err
	}
	return parseSFNT(data, lazy)
}
