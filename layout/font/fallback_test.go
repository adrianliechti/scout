package font

import (
	"bytes"
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestMain(m *testing.M) {
	// no installed fonts: results don't depend on the machine
	SystemFontDirs = []string{}
	os.Exit(m.Run())
}

// resetSystemFonts forgets the index of installed fonts.
func resetSystemFonts(dirs []string) {
	SystemFontDirs = dirs
	sysFonts.once = sync.Once{}
	sysFonts.faces, sysFonts.pick, sysFonts.emoji = nil, nil, nil
	emojiFonts.once = sync.Once{}
	emojiFonts.faces = nil
	emojiFonts.names.Clear()
	withEmoji.m = nil
}

func TestScriptFallback(t *testing.T) {
	sans, _ := Face(Sans, 400, false)
	for _, tc := range []struct {
		r    rune
		want string
	}{
		{'a', "LiberationSans-Regular"},
		{'ש', "LiberationSans-Regular"}, // Liberation has Hebrew
		{'ب', "LiberationSans-Regular"}, // no installed font: .notdef
		{'一', "LiberationSans-Regular"},
	} {
		run := WithFallback(sans, false).NewRun(16)
		if g, _, _ := run.Glyph(tc.r); g.Font.Name() != tc.want {
			t.Errorf("%q: %s, want %s", tc.r, g.Font.Name(), tc.want)
		}
	}
	// a web font's composite: Covers is about its own faces only
	c := NewComposite([]Part{{Font: sans, Ranges: []Range{{'a', 'z'}}}}, sans, false)
	if !c.Covers('a') || c.Covers('ש') {
		t.Errorf("Covers: a %v, ש %v", c.Covers('a'), c.Covers('ש'))
	}
}

func TestSystemFonts(t *testing.T) {
	dir := t.TempDir()
	gz, err := files.Open("fonts/LiberationMono-Regular.ttf.gz")
	if err != nil {
		t.Fatal(err)
	}
	zr, _ := gzip.NewReader(gz)
	var b bytes.Buffer
	_, _ = io.Copy(&b, zr)
	gz.Close()
	if err := os.WriteFile(filepath.Join(dir, "Installed.ttf"), b.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "broken.otf"), []byte("not a font"), 0o644); err != nil {
		t.Fatal(err)
	}
	resetSystemFonts([]string{dir})
	defer resetSystemFonts([]string{})
	if rs := cmapRanges(filepath.Join(dir, "Installed.ttf")); len(rs) == 0 || rs[0].Lo > 'A' {
		t.Fatalf("cmap ranges %v", rs)
	}
	if f := systemFont('A'); f == nil || f.Name() != "Installed" {
		t.Errorf("systemFont('A') = %v", f)
	}
	if f := systemFont('一'); f != nil {
		t.Errorf("systemFont('一') = %s, want none", f.Name())
	}
	// a composite falls back to it for what its faces lack: Liberation
	// Mono's box-drawing characters, which Liberation Serif has not
	serif, _ := Face(Serif, 400, false)
	if !serif.HasGlyph('─') {
		run := WithFallback(serif, false).NewRun(16)
		if g, _, _ := run.Glyph('─'); g.Font.Name() != "Installed" {
			t.Errorf("'─': %s, want the installed font", g.Font.Name())
		}
	}
	if f := FallbackFace('A'); f == nil || f.Name() != "Installed" {
		t.Errorf("FallbackFace('A') = %v", f)
	}
	if len(sysFonts.faces) != 1 {
		t.Errorf("%d indexed fonts, want 1 (the broken one skipped)", len(sysFonts.faces))
	}
}
