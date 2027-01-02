package font

import (
	"os"
	"runtime"
	"slices"
	"strings"
)

// HanFallback returns the preferred installed fallback for Han text. On
// macOS the language, or the family if there is no Chinese language hint,
// decides whether the same ideographs are set in PingFang SC.
func HanFallback(families []string, lang string) string {
	if runtime.GOOS != "darwin" || SystemFontDirs != nil {
		return ""
	}
	return macHanFallback(families, lang)
}

func macHanFallback(families []string, lang string) string {
	l := strings.ToLower(lang)
	base, _, _ := strings.Cut(l, "-")
	switch base {
	case "ja", "ko":
		return ""
	case "zh":
		if l == "zh" || strings.HasPrefix(l, "zh-hans") || l == "zh-cn" || l == "zh-sg" {
			return "pingfang sc"
		}
		return ""
	}
	for _, name := range families {
		switch strings.ToLower(name) {
		case "arial", "helvetica", "sans-serif":
			return "pingfang sc"
		case "serif", "monospace", "system-ui":
			return ""
		}
	}
	return ""
}

// Recent macOS versions keep PingFang SC in a collection whose glyph
// outlines sfnt cannot draw. Use its own metrics and tracking with the
// outlines of Hiragino Sans GB, without changing an explicit Hiragino.
func indexPingFang() {
	outlines := installed.names["hiraginosansgb-w3"]
	if outlines == nil {
		return
	}
	const path = "/System/Library/PrivateFrameworks/FontServices.framework/Resources/Reserved/PingFangUI.ttc"
	file, err := os.Open(path)
	if err != nil {
		return
	}
	defer file.Close()
	f := fontFile{file}
	for _, base := range f.fonts() {
		var families []string
		for _, t := range f.tables(base) {
			if t.tag == "name" && t.n <= 1<<20 {
				families = nameRecords(f.read(t.off, int(t.n)))[1]
				break
			}
		}
		if !slices.Contains(families, "pingfang sc") {
			continue
		}
		// The installed collection's default weight is Medium. Match
		// its named weights before looking up the variable advances.
		var faces []*InstalledFace
		weights := []string{"Ultralight", "Thin", "Light", "Regular", "Medium", "Semibold"}
		for i, suffix := range weights {
			outline := outlines
			weight := (i + 1) * 100
			if b := installed.names["hiraginosansgb-w6"]; weight >= 600 && b != nil {
				outline = b
			}
			name := "PingFangSC-" + suffix
			face := &InstalledFace{
				Weight: [2]int{weight, weight}, Stretch: outline.Stretch, path: outline.path, base: outline.base,
				load: func() *Font { return loadPingFang(path, base, outline.Font(), name, weight) },
			}
			faces = append(faces, face)
			if key := strings.ToLower(name); installed.names[key] == nil {
				installed.names[key] = face
			}
		}
		// macOS also accepts PostScript names for font-family. Keep
		// the named weight for normal text and select Semibold for bold.
		for i, suffix := range weights {
			key := "pingfangsc-" + strings.ToLower(suffix)
			if len(installed.families[key]) == 0 {
				installed.families[key] = []*InstalledFace{faces[i]}
				if i < len(faces)-1 {
					installed.families[key] = append(installed.families[key], faces[len(faces)-1])
				}
			}
		}
		for _, name := range families {
			if name != "" && name[0] != '.' && len(installed.families[name]) == 0 {
				installed.families[name] = faces
			}
		}
		return
	}
}

func loadPingFang(path string, base int64, outlines *Font, name string, weight int) *Font {
	if outlines == nil {
		return nil
	}
	file, err := os.Open(path)
	if err != nil {
		return outlines
	}
	defer file.Close()
	f := fontFile{file}
	tabs := map[string][]byte{}
	for _, t := range f.tables(base) {
		switch t.tag {
		case "head", "hhea", "trak", "hmtx", "cmap", "fvar", "avar", "HVAR":
			if t.n <= 1<<20 {
				tabs[t.tag] = f.read(t.off, int(t.n))
			}
		}
	}
	return outlines.withPingFangMetrics(tabs, name, weight)
}

// withPingFangMetrics keeps the outlines, taking the metrics from another face.
// Both faces have full-width ideographs. The proportional characters in
// the dense table (including Latin text and digits) have different widths.
func (f *Font) withPingFangMetrics(tabs map[string][]byte, name string, weight int) *Font {
	head, hhea, hmtx := tabs["head"], tabs["hhea"], tabs["hmtx"]
	if len(head) < 20 || len(hhea) < 36 || u16(head, 18) == 0 {
		return f
	}
	trak := readTracking(tabs["trak"])
	m, format := unicodeCmap(tabs["cmap"])
	n := int(u16(hhea, 34))
	if len(trak) == 0 || format != 12 || len(m) < 16 || n == 0 || n > len(hmtx)/4 {
		return f
	}
	groups := u32(m, 12)
	if groups == 0 || groups > uint32((len(m)-16)/12) || u32(m, 4) < 16+12*groups || u32(m, 4) > uint32(len(m)) {
		return f
	}
	g := f.derive()
	g.file = name
	scale := f.upem / float64(u16(head, 18))
	for i := range trak {
		trak[i].spacing *= scale
	}
	g.trak = trak
	g.ascent = float64(i16(hhea, 4)) * scale
	g.descent = -float64(i16(hhea, 6)) * scale
	g.lineGap = float64(i16(hhea, 8)) * scale
	var delta func(int) float64
	if axes := parseFvar(tabs["fvar"]); len(axes) > 0 {
		delta = newInstancer(tabs, axes, map[string]float64{"wght": float64(weight)}).advanceVariation()
	}
	g.dense = slices.Clone(f.dense)
	for i := range groups {
		b := m[16+12*i:]
		lo, hi, id := u32(b, 0), u32(b, 4), u32(b, 8)
		if lo >= uint32(len(g.dense)) {
			break
		}
		for r := lo; r <= hi && r < uint32(len(g.dense)) && id < uint32(n); r, id = r+1, id+1 {
			if g.dense[r].g != 0 && id > 0 {
				w := float64(u16(hmtx, 4*int(id)))
				if delta != nil {
					w += delta(int(id))
				}
				w *= scale
				if w >= 0 && w < 65535.5 {
					g.dense[r].adv = uint16(w + 0.5)
				}
			}
		}
	}
	return g
}
