package font

import (
	"encoding/binary"
	"io"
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
		data, err := os.ReadFile(s.path)
		if err != nil {
			return
		}
		name := strings.TrimSuffix(filepath.Base(s.path), filepath.Ext(s.path))
		if f, err := Parse(data, name); err == nil {
			s.f = f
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

// maxSystemFont bounds the size of an installed font file loaded as a
// fallback (macOS's CJK collections are near 80 MB; Parse bounds the
// font taken from a collection).
const maxSystemFont = 128 << 20

func indexSystemFonts() {
	dirs := SystemFontDirs
	if dirs == nil {
		dirs = defaultFontDirs()
	}
	var faces []*sysFace
	var emoji []string
	seen := map[string]bool{}
	for _, dir := range dirs {
		_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			switch strings.ToLower(filepath.Ext(path)) {
			case ".ttf", ".otf", ".ttc":
			default:
				return nil
			}
			low := strings.ToLower(filepath.Base(path))
			if seen[low] || strings.Contains(low, "lastresort") {
				return nil
			}
			if strings.Contains(low, "emoji") || low == "seguiemj.ttf" {
				// emoji fonts are picked for emoji presentation only
				seen[low] = true
				emoji = append(emoji, path)
				return nil
			}
			info, err := d.Info()
			if err != nil || info.Size() > maxSystemFont {
				return nil
			}
			seen[low] = true
			if ranges := cmapRanges(path); len(ranges) > 0 {
				faces = append(faces, &sysFace{path: path, ranges: ranges})
			}
			return nil
		})
	}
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
	if r < 0x20 || r >= 0xe000 && r < 0xf900 { // controls, private use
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
func cmapRanges(path string) []Range {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	read := func(off int64, n int) []byte {
		b := make([]byte, n)
		if _, err := f.ReadAt(b, off); err != nil && err != io.EOF {
			return nil
		}
		return b
	}
	be := binary.BigEndian
	base := int64(0)
	hdr := read(0, 12)
	if len(hdr) < 12 {
		return nil
	}
	if string(hdr[:4]) == "ttcf" {
		if o := read(12, 4); len(o) == 4 {
			base = int64(be.Uint32(o))
		}
		if hdr = read(base, 12); len(hdr) < 12 {
			return nil
		}
	}
	numTables := int(be.Uint16(hdr[4:]))
	dir := read(base+12, numTables*16)
	if len(dir) < numTables*16 {
		return nil
	}
	var cmapOff, cmapLen int64
	for i := 0; i < numTables; i++ {
		rec := dir[i*16:]
		if string(rec[:4]) == "cmap" {
			cmapOff, cmapLen = int64(be.Uint32(rec[8:])), int64(be.Uint32(rec[12:]))
		}
	}
	if cmapLen < 4 || cmapLen > 16<<20 {
		return nil
	}
	cmap := read(cmapOff, int(cmapLen))
	if len(cmap) < 4 {
		return nil
	}
	// the best Unicode subtable: format 12 (full repertoire), else 4 (BMP)
	var best []byte
	bestFormat := 0
	n := int(be.Uint16(cmap[2:]))
	for i := 0; i < n && 4+i*8+8 <= len(cmap); i++ {
		rec := cmap[4+i*8:]
		pid, eid, off := be.Uint16(rec), be.Uint16(rec[2:]), int(be.Uint32(rec[4:]))
		if !(pid == 0 || pid == 3 && (eid == 1 || eid == 10)) || off+4 > len(cmap) {
			continue
		}
		format := int(be.Uint16(cmap[off:]))
		if format == 12 && bestFormat != 12 || format == 4 && bestFormat == 0 {
			best, bestFormat = cmap[off:], format
		}
	}
	var out []Range
	switch bestFormat {
	case 12:
		if len(best) < 16 {
			return nil
		}
		groups := int(be.Uint32(best[12:]))
		for i := 0; i < groups && 16+i*12+12 <= len(best); i++ {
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
