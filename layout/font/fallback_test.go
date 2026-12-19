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
	sysFonts.faces, sysFonts.pick = nil, nil
}

func TestScriptFallback(t *testing.T) {
	sans, _ := Face(Sans, 400, false)
	bold, _ := Face(Sans, 700, false)
	for _, tc := range []struct {
		f    *Font
		r    rune
		want string
		bold bool
	}{
		{WithFallback(sans, false), 'a', "LiberationSans-Regular", false},
		{WithFallback(sans, false), 'ب', "NotoSansArabic-Regular", false},
		{WithFallback(bold, false), 'ب', "NotoSansArabic-Bold", false},
		{WithFallback(sans, false), 'ש', "LiberationSans-Regular", false}, // Liberation has Hebrew
		{WithFallback(sans, false), '一', "LiberationSans-Regular", false}, // no installed font: .notdef
	} {
		run := tc.f.NewRun(16)
		g, _, _ := run.Glyph(tc.r)
		if g.Font.Name() != tc.want || g.Bold != tc.bold {
			t.Errorf("%q: %s bold %v, want %s", tc.r, g.Font.Name(), g.Bold, tc.want)
		}
	}
	// a web font's composite: Covers is about its own faces only
	c := NewComposite([]Part{{Font: sans, Ranges: []Range{{'a', 'z'}}}}, sans, false)
	if !c.Covers('a') || c.Covers('ب') {
		t.Errorf("Covers: a %v, ب %v", c.Covers('a'), c.Covers('ب'))
	}
	if f := FallbackFace('ب', true); f == nil || f.Name() != "NotoSansArabic-Bold" {
		t.Errorf("FallbackFace: %v", f)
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
	if len(sysFonts.faces) != 1 {
		t.Errorf("%d indexed fonts, want 1 (the broken one skipped)", len(sysFonts.faces))
	}
}
