package office

import "strings"

// Office's own fonts are rarely there outside of Office. These faces make
// the metric-compatible ones that every system has as wide as they are on
// average, so that lines break about where they did for the author.
var substitutes = []struct {
	name, base string
	size       string
	of         []string
}{
	{"Office Calibri", "Arial", "90%", []string{"calibri", "calibri light", "candara", "corbel", "gill sans mt"}},
	{"Office Aptos", "Arial", "97%", []string{"aptos", "aptos display", "aptos narrow", "segoe ui", "lato", "trebuchet ms", "tahoma"}},
	{"Office Open", "Arial", "106%", []string{"noto sans", "open sans", "montserrat", "poppins", "century gothic"}},
	{"Office Verdana", "Arial", "116%", []string{"verdana"}},
	{"Office Cambria", "Times New Roman", "107%", []string{"cambria", "constantia", "noto serif", "palatino linotype", "book antiqua"}},
	{"Office Georgia", "Times New Roman", "112%", []string{"georgia"}},
	{"Office Garamond", "Times New Roman", "93%", []string{"garamond", "eb garamond"}},
	{"Office Consolas", "Courier New", "91.6%", []string{"consolas", "cascadia mono", "cascadia code"}},
}

var substituteOf = func() map[string]string {
	m := map[string]string{}
	for _, s := range substitutes {
		for _, n := range s.of {
			m[n] = s.name
		}
	}
	return m
}()

// Fonts is the style sheet that the elements of a document need.
func Fonts() string {
	var b strings.Builder
	for _, s := range substitutes {
		for _, v := range [][3]string{{"", "400", "normal"}, {" Bold", "700", "normal"}, {" Italic", "400", "italic"}, {" Bold Italic", "700", "italic"}} {
			b.WriteString(`@font-face{font-family:"` + s.name + `";src:local("` + s.base + v[0] + `");font-weight:` + v[1] + `;font-style:` + v[2] + `;size-adjust:` + s.size + "}\n")
		}
	}
	return b.String()
}
