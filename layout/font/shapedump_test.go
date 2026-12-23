package font

import (
	"bufio"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
)

// TestShapeDump shapes the lines of $SCOUT_SHAPE_DUMP ("font\tscript\ttext",
// the font a file, one at a weight of a variable font as file@weight)
// and prints the glyphs as hb-shape does, for comparing with HarfBuzz.
func TestShapeDump(t *testing.T) {
	in := os.Getenv("SCOUT_SHAPE_DUMP")
	if in == "" {
		t.Skip("SCOUT_SHAPE_DUMP not set")
	}
	scripts := map[string]*otScript{"deva": scriptDevanagari, "beng": scriptBengali, "guru": scriptGurmukhi,
		"gujr": scriptGujarati, "orya": scriptOriya, "taml": scriptTamil, "telu": scriptTelugu,
		"knda": scriptKannada, "mlym": scriptMalayalam, "thai": scriptThai, "lao": scriptLao, "khmr": scriptKhmer, "mymr": scriptMyanmar, "sinh": scriptSinhala,
		"arab": scriptArabic, "syrc": scriptSyriac}
	for _, b := range useBlocks {
		scripts[tagString(b.sc.tags[0])] = b.sc
	}
	fonts := map[string]*Font{}
	if os.Getenv("SCOUT_SHAPE_TRACE") != "" {
		shapeTrace = func(msg string, b *otBuffer) {
			var s strings.Builder
			for i, g := range b.info {
				if i > 0 {
					s.WriteByte('|')
				}
				fmt.Fprintf(&s, "%d=%d", g.gid, g.cluster)
			}
			fmt.Println(msg, b.successful, s.String())
		}
		defer func() { shapeTrace = nil }()
	}
	file, err := os.Open(in)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	out := bufio.NewWriter(os.Stdout)
	defer out.Flush()
	sc := bufio.NewScanner(file)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		parts := strings.SplitN(sc.Text(), "\t", 3)
		if len(parts) != 3 {
			continue
		}
		f := fonts[parts[0]]
		if f == nil {
			name, wght, varied := strings.Cut(parts[0], "@")
			data, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			if f, err = Parse(data, ""); err != nil {
				t.Fatal(err)
			}
			if varied {
				w, err := strconv.ParseFloat(wght, 64)
				if err != nil {
					t.Fatal(err)
				}
				f = f.Instance(map[string]float64{"wght": w})
			}
			fonts[parts[0]] = f
		}
		gs := f.shape(parts[2], 0, joinCtx{}, scripts[parts[1]], otLanguage(""), 0, nil)
		// clusters as character indices
		idx := map[int32]int{}
		n := 0
		for i := range parts[2] {
			idx[int32(i)] = n
			n++
		}
		var b strings.Builder
		for i, g := range gs {
			if i > 0 {
				b.WriteByte('|')
			}
			fmt.Fprintf(&b, "%d=%d+%d", g.gid, idx[g.cluster], g.xAdv)
			if g.xOff != 0 || g.yOff != 0 {
				fmt.Fprintf(&b, "@%d,%d", g.xOff, g.yOff)
			}
		}
		fmt.Fprintln(out, b.String())
	}
}
