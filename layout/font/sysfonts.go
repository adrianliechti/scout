package font

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
)

// Installed fonts as fallback faces (fallback.go): the font directories of
// the system are indexed by the characters each font's cmap maps, reading
// only its table directory and cmap; a font is loaded the first time it
// is picked for a character. Fonts whose names browsers prefer for a
// script (PingFang, Microsoft YaHei, Noto Sans CJK, ...) come first.

// SystemFontDirs are the directories searched for installed fonts; nil:
// the usual ones of the operating system. Set it before any text is
// measured (tests set it to none).
var SystemFontDirs []string

func defaultFontDirs() []string {
	home, _ := os.UserHomeDir()
	switch runtime.GOOS {
	case "darwin":
		return []string{"/System/Library/Fonts", "/System/Library/Fonts/Supplemental", "/Library/Fonts",
			filepath.Join(home, "Library/Fonts")}
	case "windows":
		dirs := []string{filepath.Join(os.Getenv("WINDIR"), "Fonts")}
		if la := os.Getenv("LOCALAPPDATA"); la != "" {
			dirs = append(dirs, filepath.Join(la, "Microsoft", "Windows", "Fonts"))
		}
		return dirs
	}
	return []string{"/usr/share/fonts", "/usr/local/share/fonts", filepath.Join(home, ".local/share/fonts"),
		filepath.Join(home, ".fonts")}
}

// preferredFonts are file name parts of the fonts picked first, in order:
// the system fonts browsers fall back to for CJK, Thai, Indic and symbols
// on macOS, Windows and Linux.
var preferredFonts = []string{
	"pingfang", "hiragino", "applesdgothicneo", "stheiti", "thonburi", "kohinoor", "applegothic", "applesymbols",
	"msyh", "yugoth", "malgun", "simsun", "msgothic", "leelawui", "nirmala", "seguisym", "segoeui",
	"notosanscjk", "notosans", "sourcehansans", "wqy-zenhei", "wqy-microhei", "droidsansfallback", "arialunicode",
	"dejavusans", "freesans",
}

// sysFace is an indexed installed font.
type sysFace struct {
	path   string
	ranges []Range // the characters its cmap maps, sorted
	once   sync.Once
	f      *Font
}

func (s *sysFace) has(r rune) bool {
	i := sort.Search(len(s.ranges), func(i int) bool { return s.ranges[i].Hi >= r })
	return i < len(s.ranges) && s.ranges[i].Lo <= r
}

func (s *sysFace) font() *Font {
	s.once.Do(func() {
		if s.f = loadInstalled(s.path, -1); s.f != nil {
			s.f.file = strings.TrimSuffix(filepath.Base(s.path), filepath.Ext(s.path))
		}
	})
	return s.f
}

var sysFonts struct {
	once  sync.Once
	faces []*sysFace
	emoji []string // the emoji fonts' files (sysemoji.go)
	mu    sync.Mutex
	pick  map[rune]*Font
}

func indexSystemFonts() {
	var faces []*sysFace
	var emoji []string
	fontFiles(func(path string, d os.DirEntry) {
		low := strings.ToLower(filepath.Base(path))
		if strings.Contains(low, "emoji") || low == "seguiemj.ttf" {
			// emoji fonts are picked for emoji presentation only
			emoji = append(emoji, path)
			return
		}
		if ranges := cmapRanges(path); len(ranges) > 0 {
			faces = append(faces, &sysFace{path: path, ranges: ranges})
		}
	})
	rank := func(f *sysFace) (int, int) {
		low := strings.ToLower(filepath.Base(f.path))
		pref := len(preferredFonts)
		for i, p := range preferredFonts {
			if strings.Contains(low, p) {
				pref = i
				break
			}
		}
		if strings.Contains(low, "unifont") {
			// GNU Unifont, which covers most of the BMP with glyphs drawn
			// on a pixel grid, only when no other font has the character
			// (fontconfig puts it last: Chrome on Linux sets Gujarati in
			// FreeSerif, Telugu in Unifont)
			pref = len(preferredFonts) + 1
		}
		// regular faces before the other weights and slants
		style := 0
		for _, w := range []string{"bold", "black", "heavy", "light", "thin", "medium", "semi", "italic", "oblique", "condensed", "mono"} {
			if strings.Contains(low, w) {
				style = 1
				break
			}
		}
		return pref, style
	}
	sort.SliceStable(faces, func(i, j int) bool {
		pi, si := rank(faces[i])
		pj, sj := rank(faces[j])
		if pi != pj {
			return pi < pj
		}
		if si != sj {
			return si < sj
		}
		return faces[i].path < faces[j].path
	})
	sysFonts.faces = faces
	sysFonts.emoji = emoji
}

// systemFont returns an installed font that has r, nil for none.
func systemFont(r rune) *Font {
	if r < 0x20 || r >= 0xe000 && r < 0xf900 || ignored(r) { // controls, private use, what nothing shows
		return nil
	}
	sysFonts.once.Do(indexSystemFonts)
	sysFonts.mu.Lock()
	defer sysFonts.mu.Unlock()
	if f, ok := sysFonts.pick[r]; ok {
		return f
	}
	var found *Font
	for _, s := range sysFonts.faces {
		if s.has(r) {
			if f := s.font(); f != nil && f.glyph(r).g != 0 {
				found = f
				break
			}
		}
	}
	if found == nil && !isIgnorable(r) {
		// a character only the emoji font has, in text presentation
		if e := EmojiFont(); e != nil && e.glyph(r).g != 0 {
			found = e
		}
	}
	if sysFonts.pick == nil {
		sysFonts.pick = map[rune]*Font{}
	}
	sysFonts.pick[r] = found
	return found
}

// cmapRanges reads the characters the Unicode cmap of a font file maps
// (the first font of a collection), reading only the tables it needs.
func cmapRanges(path string) []Range { return cmapRangesAt(path, -1) }

// cmapRangesAt is cmapRanges for the font at base of the file (-1: the
// first).
func cmapRangesAt(path string, base int64) []Range {
	file, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer file.Close()
	f := fontFile{file}
	if base < 0 {
		all := f.fonts()
		if len(all) == 0 {
			return nil
		}
		base = all[0]
	}
	var cmap []byte
	for _, t := range f.tables(base) {
		if t.tag == "cmap" && t.n <= 16<<20 {
			cmap = f.read(t.off, int(t.n))
		}
	}
	best, bestFormat := unicodeCmap(cmap)
	be := binary.BigEndian
	var out []Range
	switch bestFormat {
	case 12:
		if len(best) < 16 {
			return nil
		}
		groups := int(min(be.Uint32(best[12:]), uint32((len(best)-16)/12)))
		out = make([]Range, 0, groups)
		for i := range groups {
			g := best[16+i*12:]
			lo, hi := rune(be.Uint32(g)), rune(be.Uint32(g[4:]))
			if be.Uint32(g[8:]) != 0 || lo != 0 { // (a group mapping to .notdef from 0)
				out = append(out, Range{lo, hi})
			}
		}
	case 4:
		if len(best) < 14 {
			return nil
		}
		segs := int(be.Uint16(best[6:])) / 2
		end, start := 14, 14+segs*2+2
		if start+segs*2 > len(best) {
			return nil
		}
		out = make([]Range, 0, segs)
		for i := 0; i < segs; i++ {
			lo, hi := rune(be.Uint16(best[start+i*2:])), rune(be.Uint16(best[end+i*2:]))
			if lo == 0xffff {
				continue
			}
			out = append(out, Range{lo, hi})
		}
	}
	slices.SortFunc(out, func(a, b Range) int { return int(a.Lo - b.Lo) })
	return out
}

// unicodeCmap chooses the full Unicode mapping, or the BMP one in its absence.
func unicodeCmap(cmap []byte) ([]byte, int) {
	if len(cmap) < 4 {
		return nil, 0
	}
	be := binary.BigEndian
	// the best Unicode subtable: format 12 (full repertoire), else 4 (BMP)
	var best []byte
	bestFormat := 0
	n := int(be.Uint16(cmap[2:]))
	for i := 0; i < n && 4+i*8+8 <= len(cmap); i++ {
		rec := cmap[4+i*8:]
		pid, eid, off := be.Uint16(rec), be.Uint16(rec[2:]), int(be.Uint32(rec[4:]))
		if !(pid == 0 || pid == 3 && (eid == 1 || eid == 10)) || off < 0 || off > len(cmap)-4 {
			continue
		}
		format := int(be.Uint16(cmap[off:]))
		if format == 12 && bestFormat != 12 || format == 4 && bestFormat == 0 {
			best, bestFormat = cmap[off:], format
		}
	}
	return best, bestFormat
}
