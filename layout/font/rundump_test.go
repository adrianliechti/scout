package font

import (
	"bufio"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
)

// TestRunDump prints the glyphs and pen positions runs set texts with, in
// font units, to compare them with HarfBuzz's: SCOUT_RUN_DUMP names a file
// of lines "font file\tfeatures (tag=value,...)\tlanguage\ttext".
func TestRunDump(t *testing.T) {
	name := os.Getenv("SCOUT_RUN_DUMP")
	if name == "" {
		t.Skip("SCOUT_RUN_DUMP is not set")
	}
	in, err := os.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out := bufio.NewWriter(os.Stdout)
	defer out.Flush()
	fonts := map[string]*Font{}
	sc := bufio.NewScanner(in)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		parts := strings.SplitN(sc.Text(), "\t", 4)
		if len(parts) != 4 {
			t.Fatalf("bad line %q", sc.Text())
		}
		f := fonts[parts[0]]
		if f == nil {
			data, err := os.ReadFile(parts[0])
			if err != nil {
				t.Fatal(err)
			}
			if f, err = Parse(data, ""); err != nil {
				t.Fatal(err)
			}
			fonts[parts[0]] = f
		}
		fmt.Fprintln(out, runGlyphs(f, parts[1], parts[2], parts[3]))
	}
}

// runGlyphs returns the glyphs a run sets text with, "id@x,y" in font
// units, and their advance. features are OpenType features, "tag=value"
// separated by commas.
func runGlyphs(f *Font, features, lang, text string) string {
	var fs []Feature
	var off, on Features
	for _, ft := range strings.Split(features, ",") {
		tg, v, ok := strings.Cut(ft, "=")
		if !ok {
			continue
		}
		n, _ := strconv.Atoi(v)
		bit := featureOf(tg)
		switch tg {
		case "calt":
			bit = Calt
		case "kern":
			bit = Kern
		case "ccmp":
			bit = 0
		}
		switch {
		case bit == 0:
			fs = append(fs, Feature{tg, n})
		case n == 0:
			off |= bit
		default:
			on |= bit
		}
	}
	g := f.Featured(FeatureSet(fs))
	r := g.NewRun(g.UnitsPerEm())
	r.Lang = lang
	r.Ligatures = (r.Ligatures | on) &^ off
	r.NoKern = off&Kern != 0
	var out strings.Builder
	pen := 0.0
	var gbuf [8]Glyph
	for i := 0; i < len(text); {
		gs, n, kern, adv := r.Glyphs(text[i:], gbuf[:0])
		pen += kern
		for _, gl := range gs {
			fmt.Fprintf(&out, "%d@%.0f,%.0f ", gl.ID, pen+gl.X, 0-gl.Y)
		}
		pen += adv
		i += n
	}
	fmt.Fprintf(&out, "%.0f", pen)
	return out.String()
}

// TestFeaturesAsHarfBuzz compares the glyphs of texts with OpenType
// features with those HarfBuzz sets (testdata/ot/runs.py).
func TestFeaturesAsHarfBuzz(t *testing.T) {
	const dir = "testdata/ot/"
	b, err := os.ReadFile(dir + "runs.txt")
	if err != nil {
		t.Fatal(err)
	}
	fonts := map[string]*Font{}
	for i, line := range strings.Split(strings.TrimSuffix(string(b), "\n"), "\n") {
		p := strings.Split(line, "\t")
		if len(p) != 5 {
			t.Fatalf("line %d: %q", i+1, line)
		}
		f := fonts[p[0]]
		if f == nil {
			data, err := os.ReadFile(dir + p[0] + "-Subset.ttf")
			if err != nil {
				t.Fatal(err)
			}
			if f, err = Parse(data, ""); err != nil {
				t.Fatal(err)
			}
			fonts[p[0]] = f
		}
		if got := runGlyphs(f, p[1], p[2], p[3]); got != p[4] {
			t.Errorf("%s [%s] %s %q:\n got %s\nwant %s", p[0], p[1], p[2], p[3], got, p[4])
		}
	}
}
