package font

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"golang.org/x/image/font/sfnt"
)

// The test fonts are subsets of Roboto and Inter (see testdata/var), the
// expectations fontTools' instances of them (golden.py).

type goldenFont struct {
	Font      string
	Kern      [][3]int
	Instances []struct {
		Coords  map[string]float64
		Metrics map[string][]int
		Kern    [][3]int
		Glyphs  []struct {
			Name     string
			Adv, Lsb int
			Box      [4]int
			Pts      []int
		}
	}
}

func readGolden(t testing.TB) []goldenFont {
	b, err := os.ReadFile("testdata/var/golden.json")
	if err != nil {
		t.Fatal(err)
	}
	var g []goldenFont
	if err := json.Unmarshal(b, &g); err != nil {
		t.Fatal(err)
	}
	return g
}

func readVarFont(t testing.TB, name string) []byte {
	b, err := os.ReadFile(filepath.Join("testdata/var", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// staticGlyph is a glyph of a static font: its points, or its components'
// offsets (or aligned points), its bounds and horizontal metrics.
type staticGlyph struct {
	pts      []int
	box      [4]int
	adv, lsb int
}

func decodeStatic(t *testing.T, data []byte) []staticGlyph {
	t.Helper()
	tabs := tableDir(data)
	head, hhea, hmtx, loca, glyf := tabs["head"], tabs["hhea"], tabs["hmtx"], tabs["loca"], tabs["glyf"]
	n := int(u16(tabs["maxp"], 4))
	nh := int(u16(hhea, 34))
	in := &instancer{glyf: glyf}
	gs := make([]staticGlyph, n)
	for gid := range gs {
		var a, b int
		if i16(head, 50) != 0 {
			a, b = int(u32(loca, 4*gid)), int(u32(loca, 4*gid+4))
		} else {
			a, b = 2*int(u16(loca, 2*gid)), 2*int(u16(loca, 2*gid+2))
		}
		g := &gs[gid]
		if gid < nh {
			g.adv, g.lsb = int(u16(hmtx, 4*gid)), int(i16(hmtx, 4*gid+2))
		} else {
			g.adv, g.lsb = int(u16(hmtx, 4*nh-4)), int(i16(hmtx, 4*nh+2*(gid-nh)))
		}
		if a == b {
			continue
		}
		ig := instGlyph{off: a, end: b, nc: int(i16(glyf, a))}
		g.box = [4]int{int(i16(glyf, a+2)), int(i16(glyf, a+4)), int(i16(glyf, a+6)), int(i16(glyf, a+8))}
		if ig.nc > 0 {
			np, err := in.parseSimple(&ig)
			if err != nil {
				t.Fatalf("glyph %d: %v", gid, err)
			}
			for i := 0; i < np; i++ {
				g.pts = append(g.pts, int(in.ox[i]), int(in.oy[i]))
			}
		} else {
			if err := in.parseComposite(&ig); err != nil {
				t.Fatalf("glyph %d: %v", gid, err)
			}
			for _, c := range in.comps[ig.c0:] {
				if c.flags&0x2 != 0 {
					g.pts = append(g.pts, int(c.x), int(c.y))
				} else {
					g.pts = append(g.pts, c.p1, c.p2)
				}
			}
		}
	}
	return gs
}

func TestFontAxes(t *testing.T) {
	want := map[string][]Axis{
		"Roboto-subset.ttf": {{"wght", 100, 400, 900}, {"wdth", 75, 100, 100}},
		"Inter-subset.ttf":  {{"opsz", 14, 14, 32}, {"wght", 100, 400, 900}},
	}
	for name, axes := range want {
		if got := fontAxes(readVarFont(t, name)); !reflect.DeepEqual(got, axes) {
			t.Errorf("%s: %v, want %v", name, got, axes)
		}
	}
	static, err := instantiate(readVarFont(t, "Roboto-subset.ttf"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if axes := fontAxes(static); axes != nil {
		t.Errorf("static font: %v", axes)
	}
	if _, err := instantiate(static, nil); err == nil {
		t.Error("instantiated a static font")
	}
}

// TestInstantiate compares instances with fontTools': every glyph's points
// (or component offsets), bounds and metrics, and the font metrics.
func TestInstantiate(t *testing.T) {
	for _, gf := range readGolden(t) {
		data := readVarFont(t, gf.Font)
		vf, err := sfnt.Parse(data)
		if err != nil {
			t.Fatal(err)
		}
		// the advances from the phantom points when there is no HVAR
		tabs := tableDir(data)
		delete(tabs, "HVAR")
		noHVAR := sfntFromTables(u32(data, 0), tabs)
		for _, inst := range gf.Instances {
			out, err := instantiate(data, inst.Coords)
			if err != nil {
				t.Fatalf("%s %v: %v", gf.Font, inst.Coords, err)
			}
			checkInstance(t, gf.Font, vf, out)
			got := decodeStatic(t, out)
			if len(got) != len(inst.Glyphs) {
				t.Fatalf("%s %v: %d glyphs, want %d", gf.Font, inst.Coords, len(got), len(inst.Glyphs))
			}
			for gid, want := range inst.Glyphs {
				g := got[gid]
				if g.adv != want.Adv || g.lsb != want.Lsb || g.box != want.Box || !slices.Equal(g.pts, want.Pts) {
					t.Errorf("%s %v: glyph %d (%s): adv %d lsb %d box %v %v\nwant adv %d lsb %d box %v %v",
						gf.Font, inst.Coords, gid, want.Name, g.adv, g.lsb, g.box, g.pts, want.Adv, want.Lsb, want.Box, want.Pts)
				}
			}
			checkMetrics(t, gf.Font, inst.Coords, out, inst.Metrics)

			out, err = instantiate(noHVAR, inst.Coords)
			if err != nil {
				t.Fatal(err)
			}
			for gid, g := range decodeStatic(t, out) {
				if want := inst.Glyphs[gid]; g.adv != want.Adv {
					t.Errorf("%s %v without HVAR: glyph %d advance %d, want %d", gf.Font, inst.Coords, gid, g.adv, want.Adv)
				}
			}
		}
	}
}

// checkInstance checks that an instance is a static font sfnt reads: no
// variation tables, sound table records and every glyph the variable font
// has loading.
func checkInstance(t *testing.T, name string, vf *sfnt.Font, out []byte) {
	t.Helper()
	tabs := tableDir(out)
	for _, tag := range varTables {
		if tabs[tag] != nil {
			t.Errorf("%s: instance has %s", name, tag)
		}
	}
	n := int(u16(out, 4))
	if es := int(u16(out, 8)); u16(out, 6) != uint16(16<<es) || 2<<es <= n || 1<<es > n || int(u16(out, 10)) != 16*n-16<<es {
		t.Errorf("%s: bad search fields %x", name, out[4:12])
	}
	for i := 0; i < n; i++ {
		rec := out[12+16*i:]
		off, ln := int(u32(rec, 8)), int(u32(rec, 12))
		if i > 0 && string(rec[:4]) <= string(out[12+16*i-16:][:4]) {
			t.Errorf("%s: tables not sorted", name)
		}
		tb := out[off : off+(ln+3)&^3]
		if string(rec[:4]) == "head" {
			tb = append([]byte(nil), tb...)
			binary.BigEndian.PutUint32(tb[8:], 0)
		}
		if off&3 != 0 || sfntWordSum(tb) != u32(rec, 4) {
			t.Errorf("%s: table %s misaligned or wrong checksum", name, rec[:4])
		}
	}
	if sum := sfntWordSum(out); sum != 0xb1b0afba {
		t.Errorf("%s: font checksum %x", name, sum)
	}
	f, err := sfnt.Parse(out)
	if err != nil {
		t.Fatalf("%s: sfnt: %v", name, err)
	}
	var buf sfnt.Buffer
	for g := 0; g < f.NumGlyphs(); g++ {
		if _, err := vf.LoadGlyph(&buf, sfnt.GlyphIndex(g), 1000<<6, nil); err != nil {
			continue // not even in the variable font (sfnt can't align components by points)
		}
		if _, err := f.LoadGlyph(&buf, sfnt.GlyphIndex(g), 1000<<6, nil); err != nil {
			t.Errorf("%s: glyph %d: %v", name, g, err)
		}
	}
}

func checkMetrics(t *testing.T, name string, coords map[string]float64, out []byte, want map[string][]int) {
	t.Helper()
	tabs := tableDir(out)
	os2, hhea, head := tabs["OS/2"], tabs["hhea"], tabs["head"]
	got := map[string][]int{
		"hhea":      {int(i16(hhea, 4)), int(i16(hhea, 6)), int(i16(hhea, 8)), int(u16(hhea, 10))},
		"typo":      {int(i16(os2, 68)), int(i16(os2, 70)), int(i16(os2, 72))},
		"win":       {int(u16(os2, 74)), int(u16(os2, 76))},
		"heights":   {int(i16(os2, 86)), int(i16(os2, 88))},
		"strikeout": {int(i16(os2, 26)), int(i16(os2, 28))},
		"head":      {int(i16(head, 36)), int(i16(head, 38)), int(i16(head, 40)), int(i16(head, 42))},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s %v: metrics %v, want %v", name, coords, got, want)
	}
}

func instantiate(data []byte, coords map[string]float64) ([]byte, error) {
	b, _, err := instantiateWithMetrics(data, coords)
	return b, err
}

func TestFractionalVariableAdvance(t *testing.T) {
	f, err := Parse(readVarFont(t, "Roboto-subset.ttf"), "")
	if err != nil {
		t.Fatal(err)
	}
	f = f.Instance(map[string]float64{"wght": 650})
	// fontTools VarStoreInstancer interpolates the HVAR advance of “a”
	// to 1098.39984 units. The static hmtx stores only 1098.
	const size = 18
	const want = 1098.39984 * size / 2048
	r := f.NewRun(size)
	g, _, width := r.Glyph('a')
	for name, got := range map[string]float64{
		"paint":   width,
		"glyph":   f.GlyphAdvance(g.ID, size),
		"measure": f.Measure("aaaa", size) / 4,
		"next":    r.Next('a'),
	} {
		if math.Abs(got-want) > 0.00002 {
			t.Errorf("%s got %.7f, want %.7f", name, got, want)
		}
	}
}

// Some installed fonts put identity anchors outside the actual
// endpoint mappings. Those extra anchors must not change the end weight.
func TestAvarEndpointAnchors(t *testing.T) {
	seg := []byte{
		0xc0, 0, 0xc0, 0, // -1 to -1
		0xc0, 0, 0xe0, 0, // -1 to -0.5
		0, 0, 0, 0,
		0x40, 0, 0x10, 0, // 1 to 0.25
		0x40, 0, 0x40, 0, // 1 to 1
	}
	for x, want := range map[float64]float64{-1: -.5, -.5: -.25, 0: 0, .5: .125, 1: .25} {
		if got := avarMap(seg, x); got != want {
			t.Errorf("avar(%v) = %v, want %v", x, got, want)
		}
	}
}

func TestInstantiateCoords(t *testing.T) {
	data := readVarFont(t, "Roboto-subset.ttf")
	same := [][2]map[string]float64{
		{{"wght": 5000, "wdth": -1}, {"wght": 900, "wdth": 75}}, // clamped
		{{"wght": math.NaN(), "XXXX": 3}, {}},                   // NaN, unknown axes
		{{"wght": 400, "wdth": 100}, nil},                       // defaults
	}
	for _, c := range same {
		a, err := instantiate(data, c[0])
		if err != nil {
			t.Fatal(err)
		}
		b, err := instantiate(data, c[1])
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(a, b) {
			t.Errorf("%v and %v differ", c[0], c[1])
		}
	}
}

// TestKernDeviceTables checks that kerning reads the GPOS pair values of a
// variable font, whose value records have device (variation) offsets, as
// fontTools does.
func TestKernDeviceTables(t *testing.T) {
	for _, gf := range readGolden(t) {
		checkKern(t, gf.Font, readVarFont(t, gf.Font), gf.Kern)
	}
}

// TestInstantiateKern checks the kerning of instances, the deltas of their
// pair adjustments applied, against fontTools'.
func TestInstantiateKern(t *testing.T) {
	for _, gf := range readGolden(t) {
		data := readVarFont(t, gf.Font)
		for _, inst := range gf.Instances {
			out, err := instantiate(data, inst.Coords)
			if err != nil {
				t.Fatal(err)
			}
			checkKern(t, gf.Font, out, inst.Kern)
		}
	}
	// Roboto's "To" tightens from -99 to -208 units at weight 900
	data := readVarFont(t, "Roboto-subset.ttf")
	f, err := sfnt.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	var buf sfnt.Buffer
	T, _ := f.GlyphIndex(&buf, 'T')
	o, _ := f.GlyphIndex(&buf, 'o')
	for w, want := range map[float64]int16{400: -99, 900: -208} {
		out, err := instantiate(data, map[string]float64{"wght": w})
		if err != nil {
			t.Fatal(err)
		}
		tabs := tableDir(out)
		k := gposKern(tabs["GPOS"], int(u16(tabs["maxp"], 4)))
		if got := k.kern(uint16(T), uint16(o)); got != want {
			t.Errorf("To at weight %v: %d, want %d", w, got, want)
		}
	}
}

// gposKern reads the kerning of Latin text of a GPOS table.
func gposKern(b []byte, numGlyphs int) kernTable {
	t := parseOTTable(b, false, nil)
	return parseKern(&t, nil, numGlyphs, nil)
}

// checkKern compares the kerning kern.go reads of a font, for all glyph
// pairs, with the pairs want (the others: 0).
func checkKern(t *testing.T, name string, data []byte, want [][3]int) {
	t.Helper()
	tabs := tableDir(data)
	n := int(u16(tabs["maxp"], 4))
	k := gposKern(tabs["GPOS"], n)
	pairs := map[[2]int]int{}
	for _, p := range want {
		pairs[[2]int{p[0], p[1]}] = p[2]
	}
	for a := 0; a < n; a++ {
		for b := 0; b < n; b++ {
			if got, want := int(k.kern(uint16(a), uint16(b))), pairs[[2]int{a, b}]; got != want {
				t.Errorf("%s: kern %d %d: %d, want %d", name, a, b, got, want)
			}
		}
	}
}

func TestInstantiateCFF2(t *testing.T) {
	fvar := tableDir(readVarFont(t, "Inter-subset.ttf"))["fvar"]
	data := sfntFromTables(0x4f54544f, map[string][]byte{"fvar": fvar, "CFF2": make([]byte, 8)})
	if _, err := instantiate(data, nil); !errors.Is(err, errUnsupportedVariations) {
		t.Errorf("CFF2: %v", err)
	}
}

// TestInstantiateMalformed cuts and corrupts the test fonts: instantiate
// may fail but not panic.
func TestInstantiateMalformed(t *testing.T) {
	coords := map[string]float64{"wght": 650, "wdth": 80, "opsz": 20}
	for _, name := range []string{"Roboto-subset.ttf", "Inter-subset.ttf"} {
		data := readVarFont(t, name)
		for i := 0; i < len(data); i += 5 {
			instantiate(data[:i], coords)
			b := append([]byte(nil), data...)
			b[i] ^= 0xff
			instantiate(b, coords)
			b[i] ^= 0x7f
			instantiate(b, coords)
		}
	}
}

func FuzzInstantiate(f *testing.F) {
	for _, name := range []string{"Roboto-subset.ttf", "Inter-subset.ttf"} {
		b := readVarFont(f, name)
		f.Add(b, 650.0, 87.5)
		f.Add(b, 100.0, 1e9)
	}
	base := tableDir(readVarFont(f, "Roboto-subset.ttf"))
	f.Fuzz(func(t *testing.T, data []byte, a, b float64) {
		coords := map[string]float64{}
		for i, ax := range fontAxes(data) {
			coords[ax.Tag] = [2]float64{a, b}[i%2]
		}
		out, err := instantiate(data, coords)
		if err != nil {
			return
		}
		// sfnt reads the outlines and metrics of the instance as well as
		// the variable font's
		vf := outlineFont(tableDir(data), base)
		if vf == nil {
			return
		}
		inst := outlineFont(tableDir(out), base)
		if inst == nil {
			t.Fatal("sfnt can't parse the instance")
		}
		for g := 0; g < vf.NumGlyphs(); g++ {
			if loadsGlyph(vf, g) && !loadsGlyph(inst, g) {
				t.Fatalf("sfnt can't load glyph %d of the instance", g)
			}
		}
	})
}

// outlineFont returns the sfnt font of the outline and metrics tables of
// t, with cmap and post from base: sfnt reads past the end of malformed
// tables, so the others could make it fail on what follows them. It is nil
// if sfnt fails (or panics, as on a GPOS kern feature with a lookup index
// one past the last, in x/image v0.49.0).
func outlineFont(t, base map[string][]byte) (f *sfnt.Font) {
	defer func() {
		if recover() != nil {
			f = nil
		}
	}()
	tabs := map[string][]byte{"cmap": base["cmap"], "post": base["post"]}
	for _, tag := range []string{"head", "hhea", "hmtx", "maxp", "glyf", "loca"} {
		tabs[tag] = t[tag]
	}
	f, err := sfnt.Parse(sfntFromTables(0x00010000, tabs))
	if err != nil {
		return nil
	}
	return f
}

func loadsGlyph(f *sfnt.Font, g int) (ok bool) {
	defer func() {
		if recover() != nil {
			ok = false
		}
	}()
	var buf sfnt.Buffer
	_, err := f.LoadGlyph(&buf, sfnt.GlyphIndex(g), 1000<<6, nil)
	return err == nil
}

// BenchmarkInstantiate instantiates a font of 1020 glyphs: the Roboto
// subset's 17, 60 times over.
func BenchmarkInstantiate(b *testing.B) {
	data := replicateGlyphs(b, readVarFont(b, "Roboto-subset.ttf"), 60)
	coords := map[string]float64{"wght": 650, "wdth": 87.5}
	if _, err := instantiate(data, coords); err != nil {
		b.Fatal(err)
	}
	b.SetBytes(int64(len(data)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		instantiate(data, coords)
	}
}

// replicateGlyphs returns a variable font with the glyphs (outlines,
// metrics, variations) of data n times over.
func replicateGlyphs(tb testing.TB, data []byte, n int) []byte {
	tabs := tableDir(data)
	ng := int(u16(tabs["maxp"], 4))
	nh := int(u16(tabs["hhea"], 34))
	var glyf, loca, hmtx []byte
	gv := tabs["gvar"]
	gvarHead := append([]byte(nil), gv[:20]...)
	var gvarData, gvarOffs []byte
	loca = binary.BigEndian.AppendUint32(loca, 0)
	gvarOffs = binary.BigEndian.AppendUint32(gvarOffs, 0)
	shortLoca := i16(tabs["head"], 50) == 0
	axes := len(fontAxes(data))
	var g gvarTable
	g.parse(gv, &instancer{axes: fontAxes(data)})
	for r := 0; r < n; r++ {
		for gid := 0; gid < ng; gid++ {
			var a, b int
			if shortLoca {
				a, b = 2*int(u16(tabs["loca"], 2*gid)), 2*int(u16(tabs["loca"], 2*gid+2))
			} else {
				a, b = int(u32(tabs["loca"], 4*gid)), int(u32(tabs["loca"], 4*gid+4))
			}
			glyf = append(glyf, tabs["glyf"][a:b]...)
			loca = binary.BigEndian.AppendUint32(loca, uint32(len(glyf)))
			adv := u16(tabs["hmtx"], 4*min(gid, nh-1))
			lsb := u16(tabs["hmtx"], 4*gid+2)
			if gid >= nh {
				lsb = u16(tabs["hmtx"], 4*nh+2*(gid-nh))
			}
			hmtx = append(hmtx, byte(adv>>8), byte(adv), byte(lsb>>8), byte(lsb))
			gvarData = append(gvarData, g.glyph(gid)...)
			gvarOffs = binary.BigEndian.AppendUint32(gvarOffs, uint32(len(gvarData)))
		}
	}
	total := ng * n
	maxp := append([]byte(nil), tabs["maxp"]...)
	binary.BigEndian.PutUint16(maxp[4:], uint16(total))
	hhea := append([]byte(nil), tabs["hhea"]...)
	binary.BigEndian.PutUint16(hhea[34:], uint16(total))
	head := append([]byte(nil), tabs["head"]...)
	binary.BigEndian.PutUint16(head[50:], 1)
	// gvar: the shared tuples after the long offsets, then the data
	so := int(u32(gv, 8))
	shared := gv[so : so+2*axes*int(u16(gv, 6))]
	binary.BigEndian.PutUint16(gvarHead[12:], uint16(total))
	binary.BigEndian.PutUint16(gvarHead[14:], 1)
	binary.BigEndian.PutUint32(gvarHead[8:], uint32(20+len(gvarOffs)))
	binary.BigEndian.PutUint32(gvarHead[16:], uint32(20+len(gvarOffs)+len(shared)))
	gvar := append(append(append(gvarHead, gvarOffs...), shared...), gvarData...)
	tabs["glyf"], tabs["loca"], tabs["hmtx"], tabs["maxp"], tabs["hhea"], tabs["head"], tabs["gvar"] = glyf, loca, hmtx, maxp, hhea, head, gvar
	out := sfntFromTables(u32(data, 0), tabs)
	if _, err := sfnt.Parse(out); err != nil {
		tb.Fatal(err)
	}
	return out
}

func sfntFromTables(version uint32, tables map[string][]byte) []byte {
	data, err := packInstance(version, tables)
	if err != nil {
		panic(err)
	}
	return data
}

// sfntWordSum sums b, padded to whole words, as big-endian words.
func sfntWordSum(b []byte) uint32 {
	var s uint32
	for len(b) >= 4 {
		s += u32(b, 0)
		b = b[4:]
	}
	if len(b) > 0 {
		var w [4]byte
		copy(w[:], b)
		s += u32(w[:], 0)
	}
	return s
}
