package font

import (
	"encoding/binary"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"unicode/utf16"

	"golang.org/x/image/font/sfnt"
)

// The installed fonts by name: a browser at a person's computer sets text
// in the fonts of the system, which a font-family list names. The fonts'
// files are indexed once, reading only the tables that name and describe
// each face; a face is loaded when text is set in it.

// InstalledFace is a face of an installed font.
type InstalledFace struct {
	// Weight and Stretch (percent) are the ranges it covers: its own
	// weight and width, unless it is variable.
	Weight  [2]int
	Stretch [2]float64
	Italic  bool
	Optical bool // it is variable by its optical size (opsz)

	path   string
	base   int64 // where the font starts in its file (a collection has many)
	once   sync.Once
	font   *Font
	load   func() *Font // substitute outlines when the original format is unsupported
	ronce  sync.Once
	ranges []Range
}

// Font returns the face's font, nil if scout cannot read it.
func (f *InstalledFace) Font() *Font {
	f.once.Do(func() {
		if f.load != nil {
			f.font = f.load()
		} else {
			f.font = loadInstalled(f.path, f.base)
		}
	})
	return f.font
}

// Has reports whether the face maps r, without loading it.
func (f *InstalledFace) Has(r rune) bool {
	f.ronce.Do(func() { f.ranges = cmapRangesAt(f.path, f.base) })
	s := segment{Part: Part{Ranges: f.ranges}}
	return f.ranges != nil && s.covers(r)
}

var installed struct {
	once     sync.Once
	families map[string][]*InstalledFace // by name, in lower case
	names    map[string]*InstalledFace   // by full and PostScript name
}

// Installed returns the faces of an installed font family, nil for none.
// The case of its name does not matter.
func Installed(family string) []*InstalledFace {
	installed.once.Do(indexInstalled)
	return installed.families[strings.ToLower(family)]
}

// InstalledNamed returns the installed face of a full or PostScript name
// ("Arial Bold", "Arial-BoldMT"), nil for none.
func InstalledNamed(name string) *InstalledFace {
	installed.once.Do(indexInstalled)
	return installed.names[strings.ToLower(name)]
}

// systemUI is the family name indexInstalled gives the system's own font on
// macOS, whose names are hidden from pages.
const systemUI = "system-ui"

// GenericFamilies returns the installed fonts that Chrome sets a generic
// family in, on the operating system scout runs on, the first installed
// first; "" is the standard font, of text no family is found for. ok is
// false for names that are not generic families.
func GenericFamilies(name string) (families []string, ok bool) {
	name = strings.ToLower(name)
	if name == "blinkmacsystemfont" {
		if runtime.GOOS != "darwin" {
			return nil, false
		}
		name = "system-ui"
	}
	switch runtime.GOOS {
	case "darwin":
		families, ok = macGenerics[name]
	case "windows":
		families, ok = windowsGenerics[name]
	default:
		families, ok = linuxGenerics[name]
	}
	return families, ok
}

var macGenerics = map[string][]string{"": {"times"}, "serif": {"times"}, "sans-serif": {"helvetica"}, "monospace": {"courier"},
	"cursive": {"apple chancery"}, "fantasy": {"papyrus"}, "system-ui": {systemUI, "helvetica neue"}, "math": {"stix two math"}}

var windowsGenerics = map[string][]string{"": {"times new roman"}, "serif": {"times new roman"}, "sans-serif": {"arial"},
	"monospace": {"consolas", "courier new"}, "cursive": {"comic sans ms"}, "fantasy": {"impact"}, "system-ui": {"segoe ui"},
	"math": {"cambria math"}}

var linuxGenerics = map[string][]string{"": {"times new roman"}, "serif": {"times new roman"}, "sans-serif": {"arial"},
	"monospace": {"dejavu sans mono", "liberation mono"}, "cursive": {"comic sans ms"}, "fantasy": {"impact"},
	"system-ui": {"cantarell", "ubuntu", "noto sans", "dejavu sans"}, "math": {"latin modern math"}}

// FamilyAlias returns the family that stands for another that is not
// installed ("Helvetica" for "Arial"), "" for none, as in Chrome.
func FamilyAlias(name string) string {
	switch strings.ToLower(name) {
	case "arial":
		return "helvetica"
	case "helvetica":
		return "arial"
	case "times":
		return "times new roman"
	case "times new roman":
		return "times"
	case "courier":
		return "courier new"
	case "courier new":
		return "courier"
	}
	return ""
}

// Embedded returns the class of the embedded fonts that stand for a family
// as if it were installed. The Liberation fonts supply the metrics of
// these families. Their own names, like any other explicit family in
// system font mode, only match when actually installed.
func Embedded(name string) (c Class, ok bool) {
	switch strings.ToLower(name) {
	case "arial", "helvetica":
		return Sans, true
	case "times", "times new roman":
		return Serif, true
	case "courier", "courier new":
		return Mono, true
	}
	return 0, false
}

// fontFiles calls f for the installed font files, each name once.
func fontFiles(f func(path string, d os.DirEntry)) {
	dirs := SystemFontDirs
	if dirs == nil {
		dirs = defaultFontDirs()
	}
	seen := map[string]bool{}
	for _, dir := range dirs {
		_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			switch strings.ToLower(filepath.Ext(path)) {
			case ".ttf", ".otf", ".ttc", ".otc":
			default:
				return nil
			}
			low := strings.ToLower(filepath.Base(path))
			if seen[low] || strings.Contains(low, "lastresort") {
				return nil
			}
			seen[low] = true
			f(path, d)
			return nil
		})
	}
}

func indexInstalled() {
	installed.families = map[string][]*InstalledFace{}
	installed.names = map[string]*InstalledFace{}
	fontFiles(func(path string, _ os.DirEntry) {
		f, err := os.Open(path)
		if err != nil {
			return
		}
		defer f.Close()
		ff := fontFile{f}
		for _, base := range ff.fonts() {
			ff.index(path, base)
		}
	})
	if runtime.GOOS == "darwin" && SystemFontDirs == nil && len(installed.families["pingfang sc"]) == 0 {
		indexPingFang()
	}
}

// fontFile reads the tables of a font file.
type fontFile struct{ io.ReaderAt }

func (f fontFile) read(off int64, n int) []byte {
	b := make([]byte, n)
	if m, err := f.ReadAt(b, off); m < n && err != nil {
		return nil
	}
	return b
}

// fonts returns where each font of the file starts.
func (f fontFile) fonts() []int64 {
	hdr := f.read(0, 12)
	if hdr == nil {
		return nil
	}
	if string(hdr[:4]) != "ttcf" {
		return []int64{0}
	}
	n := min(int(u32(hdr, 8)), maxWebFontTables)
	offs := f.read(12, 4*n)
	out := make([]int64, len(offs)/4)
	for i := range out {
		out[i] = int64(u32(offs, 4*i))
	}
	return out
}

type tableAt struct {
	tag    string
	off, n int64
}

func (f fontFile) tables(base int64) []tableAt {
	hdr := f.read(base, 12)
	if hdr == nil {
		return nil
	}
	n := int(u16(hdr, 4))
	if n > maxWebFontTables {
		return nil
	}
	dir := f.read(base+12, 16*n)
	out := make([]tableAt, len(dir)/16)
	for i := range out {
		r := 16 * i
		out[i] = tableAt{string(dir[r : r+4]), int64(u32(dir, r+8)), int64(u32(dir, r+12))}
	}
	return out
}

// widthClasses are the font-stretch percentages of OS/2's usWidthClass.
var widthClasses = [...]float64{50, 62.5, 75, 87.5, 100, 112.5, 125, 150, 200}

// index adds the face of the font at base.
func (f fontFile) index(path string, base int64) {
	get := map[string][]byte{}
	glyphs := false
	for _, t := range f.tables(base) {
		switch t.tag {
		case "name", "OS/2", "head", "fvar":
			if t.n <= 1<<20 {
				get[t.tag] = f.read(t.off, int(t.n))
			}
		case "glyf", "CFF ":
			glyphs = true
		}
	}
	if !glyphs {
		return // (emoji fonts: sysemoji.go)
	}
	face := &InstalledFace{Weight: [2]int{400, 400}, Stretch: [2]float64{100, 100}, path: path, base: base}
	if t := get["OS/2"]; len(t) >= 64 {
		w := int(u16(t, 4))
		if w > 0 && w < 10 {
			w *= 100
		}
		w = min(max(w, 1), 1000)
		face.Weight = [2]int{w, w}
		if c := int(u16(t, 6)); c >= 1 && c <= len(widthClasses) {
			face.Stretch = [2]float64{widthClasses[c-1], widthClasses[c-1]}
		}
		face.Italic = u16(t, 62)&(1|1<<9) != 0
	} else if t := get["head"]; len(t) >= 46 {
		if style := u16(t, 44); true { // macStyle
			if style&1 != 0 {
				face.Weight = [2]int{700, 700}
			}
			face.Italic = style&2 != 0
		}
	}
	for _, a := range parseFvar(get["fvar"]) {
		switch a.Tag {
		case "wght":
			face.Weight = [2]int{int(a.Min), int(a.Max)}
		case "wdth":
			face.Stretch = [2]float64{a.Min, a.Max}
		case "opsz":
			face.Optical = true
		}
	}
	add := func(family string) {
		if list := installed.families[family]; !slices.Contains(list, face) {
			installed.families[family] = append(list, face)
		}
	}
	switch strings.ToLower(filepath.Base(path)) {
	case "sfns.ttf", "sfnsitalic.ttf":
		if runtime.GOOS == "darwin" {
			add(systemUI)
		}
	}
	for id, names := range nameRecords(get["name"]) {
		for _, n := range names {
			switch {
			case n == "" || n[0] == '.': // (hidden from pages)
			case id == 1 || id == 16:
				add(n)
			case installed.names[n] == nil:
				installed.names[n] = face
			}
		}
	}
}

// nameRecords returns the names of a name table by ID, in lower case: the
// family (1, 16), full (4) and PostScript (6) names.
func nameRecords(t []byte) map[int][]string {
	out := map[int][]string{}
	if len(t) < 6 {
		return out
	}
	count, strs := int(u16(t, 2)), int(u16(t, 4))
	for i := 0; i < count && 6+12*i+12 <= len(t); i++ {
		r := t[6+12*i:]
		pid, eid, id := u16(r, 0), u16(r, 2), int(u16(r, 6))
		ln, off := int(u16(r, 8)), int(u16(r, 10))
		if id != 1 && id != 4 && id != 6 && id != 16 || strs+off+ln > len(t) {
			continue
		}
		raw := t[strs+off : strs+off+ln]
		var s string
		switch {
		case pid == 3 && (eid == 1 || eid == 10) || pid == 0:
			u := make([]uint16, len(raw)/2)
			for k := range u {
				u[k] = binary.BigEndian.Uint16(raw[2*k:])
			}
			s = string(utf16.Decode(u))
		case pid == 1 && eid == 0:
			s = string(raw) // (Mac Roman: names are ASCII)
		default:
			continue
		}
		if s = strings.ToLower(strings.TrimSpace(s)); s != "" && !slices.Contains(out[id], s) {
			out[id] = append(out[id], s)
		}
	}
	return out
}

// loadInstalled reads the font at base of a file (-1: the first), and no
// other of its collection.
func loadInstalled(path string, base int64) *Font {
	file, err := os.Open(path)
	if err != nil {
		return nil
	}
	kept := false
	defer func() {
		if !kept {
			file.Close()
		}
	}()
	f := fontFile{file}
	if base < 0 {
		all := f.fonts()
		if len(all) == 0 {
			return nil
		}
		base = all[0]
	}
	hdr := f.read(base, 4)
	if hdr == nil {
		return nil
	}
	tables := f.tables(base)
	fo, name := f.largeOutline(file, base, u32(hdr, 0), tables)
	kept = fo != nil
	if !kept {
		data, names, err := f.sfnt(u32(hdr, 0), tables)
		if err != nil {
			return nil
		}
		name = names
		if fo, err = parseSFNT(data, nil); err != nil {
			return nil
		}
	}
	// The platform font supplies tracking. The same data loaded as a
	// web font has no platform tracking (Chrome drops its trak table).
	fo.trak = readTracking(tableDir(fo.data)["trak"])
	if runtime.GOOS == "darwin" {
		fo.tallenMac(name)
	}
	return fo
}

// sfnt reads the selected tables into a standalone font. name is its
// name table, within the same buffer.
func (f fontFile) sfnt(flavor uint32, tables []tableAt) (data, name []byte, err error) {
	data, err = packSFNT(flavor, tables,
		func(t tableAt) (uint32, int64) { return sfntTag(t.tag), t.n },
		func(t tableAt, dst []byte) bool {
			if t.tag == "name" {
				name = dst
			}
			n, _ := f.ReadAt(dst, t.off)
			// Some older installed fonts (Helvetica Neue) have only a
			// Unicode 1.x format 4 cmap. sfnt accepts the same BMP mapping
			// under Unicode 2.0. Normalize only that single encoding record,
			// in the private copy, before computing the table checksums.
			if t.tag == "cmap" && n >= 12 && u16(dst, 0) == 0 && u16(dst, 2) == 1 && u16(dst, 4) == 0 && u16(dst, 6) < 3 {
				if off := int(u32(dst, 8)); off >= 12 && off <= n-2 && u16(dst, off) == 4 {
					binary.BigEndian.PutUint16(dst[6:], 3)
				}
			}
			return n == len(dst)
		})
	return
}

// tallenMac makes the ascent of macOS's Times, Helvetica and Courier 15% of
// their height higher, as Chrome does: the metrics of the fonts pages are
// made for, Times New Roman, Arial and Courier New.
func (f *Font) tallenMac(name []byte) {
	for _, n := range nameRecords(name)[1] {
		switch n {
		case "times", "helvetica", "courier":
			f.tall = true
		}
	}
}

// Large static fonts can have tens of megabytes of outlines. Keep
// metrics and shaping tables in memory and let sfnt read the original
// file for glyph paths. Only a bounded number of faces may hold files.
var outlineFiles = make(chan struct{}, 32)

type outlineReader struct {
	file       *os.File
	cmap, hmtx blob
}

func (r *outlineReader) ReadAt(p []byte, off int64) (int, error) {
	// Every glyph lookup and advance during measurement reads these.
	for _, t := range [...]*blob{&r.cmap, &r.hmtx} {
		if i := off - t.off; i >= 0 && i <= int64(len(t.b)-len(p)) {
			return copy(p, t.b[i:]), nil
		}
	}
	n, err := r.file.ReadAt(p, off)
	runtime.KeepAlive(r)
	return n, err
}

func (f fontFile) largeOutline(file *os.File, base int64, flavor uint32, tables []tableAt) (face *Font, name []byte) {
	outline := -1
	for i, t := range tables {
		switch t.tag {
		case "fvar":
			return nil, nil // instances need the full data (variation.go)
		case "glyf", "CFF ":
			if t.n >= 2<<20 {
				outline = i
			}
		}
	}
	if outline < 0 {
		return nil, nil
	}
	select {
	case outlineFiles <- struct{}{}:
	default:
		return nil, nil
	}
	defer func() {
		if recover() != nil { // malformed file, as in parseSFNT
			face, name = nil, nil
		}
		if face == nil {
			<-outlineFiles
		}
	}()
	t := tables[outline]
	stat, err := file.Stat()
	if err != nil || t.off+t.n > stat.Size() || t.n > maxFontData {
		return nil, nil
	}
	idx := slices.Index(f.fonts(), base)
	if idx < 0 {
		return nil, nil
	}
	selected := slices.Clone(tables)
	selected[outline].n = 0 // retain the tag for color fonts
	data, name, err := f.sfnt(flavor, selected)
	if err != nil || len(data) > maxFontData-int(t.n) {
		return nil, nil
	}
	r := &outlineReader{file: file}
	dir := tableDir(data)
	for _, t := range selected {
		switch t.tag {
		case "cmap":
			r.cmap = blob{off: t.off, b: dir[t.tag]}
		case "hmtx":
			r.hmtx = blob{off: t.off, b: dir[t.tag]}
		}
	}
	c, err := sfnt.ParseCollectionReaderAt(r)
	if err != nil {
		return nil, nil
	}
	sf, err := c.Font(idx)
	if err != nil {
		return nil, nil
	}
	face, err = parseFace(data, nil, sf)
	if err != nil {
		return nil, nil
	}
	runtime.AddCleanup(r, func(file *os.File) {
		file.Close()
		<-outlineFiles
	}, file)
	return face, name
}
