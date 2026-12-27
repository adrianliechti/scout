package font

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"testing"
	"time"
	"unicode/utf16"

	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
)

func embeddedData(t *testing.T, name string) []byte {
	t.Helper()
	gz, err := files.Open("fonts/" + name + ".ttf.gz")
	if err != nil {
		t.Fatal(err)
	}
	defer gz.Close()
	zr, err := gzip.NewReader(gz)
	if err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// collection puts fonts in a TrueType collection.
func collection(fonts ...[]byte) []byte {
	be := binary.BigEndian
	out := append([]byte("ttcf\x00\x01\x00\x00"), be.AppendUint32(nil, uint32(len(fonts)))...)
	at := len(out) + 4*len(fonts)
	for _, f := range fonts {
		out = be.AppendUint32(out, uint32(at))
		at += len(f)
	}
	for _, f := range fonts {
		base := len(out)
		out = append(out, f...)
		for i := range int(u16(f, 4)) { // (offsets are of the file)
			rec := base + 12 + 16*i + 8
			be.PutUint32(out[rec:], u32(out, rec)+uint32(base))
		}
	}
	return out
}

func TestReadCollectionTables(t *testing.T) {
	regular := embeddedData(t, "LiberationSans-Regular")
	bold := embeddedData(t, "LiberationSans-Bold")
	file := fontFile{bytes.NewReader(collection(regular, bold))}
	base := file.fonts()[1]
	data, name, err := file.sfnt(u32(bold, 0), file.tables(base))
	if err != nil {
		t.Fatal(err)
	}
	checkSFNT(t, data)
	if !bytes.Equal(data, sfntFromTables(u32(bold, 0), tableDir(bold))) {
		t.Fatal("packing the second face from disk and from memory differs")
	}
	if len(name) == 0 || &name[0] != &tableDir(data)["name"][0] {
		t.Fatal("name is not the packed name table")
	}
	for _, tables := range [][]tableAt{
		{{"test", 0, maxFontData}},
		{{"test", 1 << 32, 12}},
		{{"name", 4, 20}, {"name", 24, 20}},
	} {
		if _, _, err := file.sfnt(0x10000, tables); err == nil {
			t.Errorf("accepted invalid table directory %v", tables)
		}
	}
}

// renamed changes a name in a font's name table to one of the same length.
func renamed(font []byte, from, to string) []byte {
	wide := func(s string) (b []byte) {
		for _, u := range utf16.Encode([]rune(s)) {
			b = binary.BigEndian.AppendUint16(b, u)
		}
		return b
	}
	return bytes.ReplaceAll(bytes.ReplaceAll(font, []byte(from), []byte(to)), wide(from), wide(to))
}

func TestInstalled(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, b []byte) {
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	face := func(name string) []byte {
		return renamed(embeddedData(t, name), "Liberation", "Avenir Nxt")
	}
	write("Avenir.ttc", collection(face("LiberationSans-Regular"), face("LiberationSans-Bold"), face("LiberationSans-Italic")))
	write("AvenirMono.ttf", face("LiberationMono-Regular"))
	write("Hidden.ttf", renamed(embeddedData(t, "LiberationSerif-Regular"), "Liberation", ".Hidden.UI"))
	write("Broken.ttf", []byte("\x00\x01\x00\x00\xff\xff"))
	reset := func(dirs []string) {
		SystemFontDirs = dirs
		installed.once, installed.families, installed.names = sync.Once{}, nil, nil
	}
	reset([]string{dir})
	defer reset([]string{})

	fam := Installed("AVENIR NXT Sans")
	if len(fam) != 3 {
		t.Fatalf("%d faces, want 3", len(fam))
	}
	for i, want := range []struct {
		weight int
		italic bool
		width  float64
	}{{400, false, 88.028}, {700, false, 0}, {400, true, 0}} {
		f := fam[i]
		if f.Weight != [2]int{want.weight, want.weight} || f.Italic != want.italic || f.Stretch != [2]float64{100, 100} {
			t.Errorf("face %d: %+v, want %+v", i, f, want)
		}
		if !f.Has('é') || f.Has('一') || f.font != nil {
			t.Errorf("face %d: é %v, 一 %v, loaded %v", i, f.Has('é'), f.Has('一'), f.font != nil)
		}
		if fo := f.Font(); fo == nil || fo.Italic() != want.italic || fo.Bold() != (want.weight == 700) || !fo.HasGlyph('é') {
			t.Errorf("face %d loaded: %v", i, fo)
		}
	}
	if f := InstalledNamed("avenir nxt sans bold"); f != fam[1] {
		t.Errorf("by full name: %+v", f)
	}
	if f := InstalledNamed("Avenir NxtSans-Italic"); f != fam[2] {
		t.Errorf("by PostScript name: %+v", f)
	}
	if n := len(Installed("avenir nxt mono")); n != 1 {
		t.Errorf("%d faces of a single font, want 1", n)
	}
	for name := range installed.families {
		if name[0] == '.' {
			t.Errorf("%s is not hidden", name)
		}
	}
}

// Padding the outline table puts the second face on the same path as
// large system fonts without depending on the machine's installed faces.
func TestLargeInstalledFace(t *testing.T) {
	bold := embeddedData(t, "LiberationSans-Bold")
	tables := tableDir(bold)
	outlines := make([]byte, 2<<20)
	copy(outlines, tables["glyf"])
	tables["glyf"] = outlines
	large := sfntFromTables(u32(bold, 0), tables)
	path := filepath.Join(t.TempDir(), "large.ttc")
	data := collection(embeddedData(t, "LiberationSans-Regular"), large)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	want, err := Parse(bold, "")
	if err != nil {
		t.Fatal(err)
	}
	before := len(outlineFiles)
	func() {
		f := loadInstalled(path, int64(u32(data, 16)))
		if f == nil || len(f.data) >= len(bold) || len(outlineFiles) != before+1 {
			t.Fatal("the second face should leave its outlines on disk")
		}
		var wg sync.WaitGroup
		for i := range 5 {
			wg.Go(func() {
				var a, b sfnt.Buffer
				for _, r := range "Wé!fMЖλ" {
					g := f.Glyph(r)
					size := fixed.I(13 + i)
					got, err := f.SFNT().LoadGlyph(&a, g, size, nil)
					expected, e := want.SFNT().LoadGlyph(&b, want.Glyph(r), size, nil)
					if err != nil || e != nil || g != want.Glyph(r) || !slices.Equal(got, expected) || f.Advance(r, 16) != want.Advance(r, 16) {
						t.Errorf("glyph %q differs (%v, %v)", r, err, e)
					}
				}
			})
		}
		runtime.GC()
		wg.Wait()
	}()
	for end := time.Now().Add(5 * time.Second); len(outlineFiles) > before; {
		if time.Now().After(end) {
			t.Fatal("the file remained open after dropping the face")
		}
		runtime.GC()
		time.Sleep(time.Millisecond)
	}
}

// Older collections can have only a Unicode 1.1 format 4 record, as
// Helvetica Neue does on macOS. Keep the glyphs of the selected face.
func TestInstalledUnicodeBMP(t *testing.T) {
	src := embeddedData(t, "LiberationSans-Regular")
	tabs := tableDir(src)
	c := tabs["cmap"]
	var sub []byte
	for i := range int(u16(c, 2)) {
		p := int(u32(c, 8+8*i))
		if u16(c, p) == 4 {
			sub = c[p : p+int(u16(c, p+2))]
			break
		}
	}
	if len(sub) == 0 {
		t.Fatal("no format 4 subtable")
	}
	tabs["cmap"] = append([]byte{0, 0, 0, 1, 0, 0, 0, 1, 0, 0, 0, 12}, sub...)
	path := filepath.Join(t.TempDir(), "legacy.ttc")
	if err := os.WriteFile(path, collection(sfntFromTables(u32(src, 0), tabs)), 0600); err != nil {
		t.Fatal(err)
	}
	face := loadInstalled(path, -1)
	if face == nil || !face.HasGlyph('a') || !face.HasGlyph('ü') {
		t.Fatal("legacy face missing glyphs")
	}
}

func TestMacGenericFamilies(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS font selection")
	}
	if _, ok := GenericFamilies("-apple-system"); ok {
		t.Error("expected the next font in the CSS family list")
	}
	if a, ok := GenericFamilies("BlinkMacSystemFont"); !ok || !slices.Equal(a, macGenerics["system-ui"]) {
		t.Errorf("BlinkMacSystemFont resolved to %v", a)
	}
	if a, ok := GenericFamilies("monospace"); !ok || !slices.Equal(a, []string{"courier"}) {
		t.Errorf("monospace resolved to %v", a)
	}
}
