package office

import (
	"math"
	"net/url"
	"strconv"
	"strings"

	"github.com/adrianliechti/scout/html"
	"golang.org/x/net/html/atom"
)

func node(tag, style string, kids ...*html.Node) *html.Node {
	n := &html.Node{Type: html.ElementNode, Data: tag, DataAtom: atom.Lookup([]byte(tag))}
	if style != "" {
		set(n, "style", strings.TrimSuffix(style, ";"))
	}
	for _, k := range kids {
		if k != nil {
			n.AppendChild(k)
		}
	}
	return n
}

// svg makes an SVG element with attributes in pairs.
func svg(tag string, attrs ...string) *html.Node {
	n := &html.Node{Type: html.ElementNode, Data: tag, DataAtom: atom.Lookup([]byte(tag)), Namespace: "svg"}
	for i := 0; i+1 < len(attrs); i += 2 {
		if attrs[i+1] != "" {
			set(n, attrs[i], attrs[i+1])
		}
	}
	return n
}

func text(s string) *html.Node { return &html.Node{Type: html.TextNode, Data: clean(s)} }

// clean drops the control characters no text has.
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 32 && r != '\t' && r != '\n' {
			return -1
		}
		return r
	}, s)
}

func set(n *html.Node, k, v string) { n.Attr = append(n.Attr, html.Attribute{Key: k, Val: v}) }

func addStyle(n *html.Node, style string) {
	for i := range n.Attr {
		if n.Attr[i].Key == "style" {
			n.Attr[i].Val += ";" + style
			return
		}
	}
	set(n, "style", style)
}

// f formats a number for a style or an attribute.
func f(v float64) string {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return "0"
	}
	return strconv.FormatFloat(math.Round(v*1e4)/1e4, 'f', -1, 64)
}

func px(v float64) string { return f(v) + "px" }

// safeLink returns the URL of a link that a document may have.
func safeLink(s string) string {
	u, err := url.Parse(strings.TrimSpace(s))
	if err != nil {
		return ""
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		if u.Hostname() == "" {
			return ""
		}
	case "mailto", "tel":
	default:
		return ""
	}
	return u.String()
}

// lines are the heights of a line in common fonts, by their size. Layout
// uses them also where another font has to stand in, so that a document
// keeps its length.
var lines = map[string]float64{"calibri": 1.2207, "calibri light": 1.2207, "carlito": 1.2207, "cambria": 1.1724, "cambria math": 1.1724, "arial": 1.1499, "helvetica": 1.1499,
	"times new roman": 1.1499, "times": 1.1499, "courier new": 1.1328, "aptos": 1.2207, "aptos display": 1.2207, "verdana": 1.2153, "tahoma": 1.2070, "georgia": 1.1362, "segoe ui": 1.3301,
	"trebuchet ms": 1.1611, "consolas": 1.1709, "garamond": 1.125, "century gothic": 1.2261, "book antiqua": 1.2476, "palatino linotype": 1.3496, "candara": 1.2207,
	"corbel": 1.2207, "constantia": 1.2207, "franklin gothic book": 1.1328, "gill sans mt": 1.1597, "impact": 1.2197, "comic sans ms": 1.3936, "noto sans": 1.362,
	"noto serif": 1.362, "open sans": 1.3618, "roboto": 1.1719, "lato": 1.2, "montserrat": 1.219, "inter": 1.2102, "yu gothic": 1.7, "yu mincho": 1.7, "meiryo": 1.95, "ms gothic": 1.0, "ms mincho": 1.0, "simsun": 1.1406}

func lineOf(font string) float64 {
	if v := lines[strings.ToLower(font)]; v > 0 {
		return v
	}
	return 1.2
}

var serifs = []string{"times", "cambria", "georgia", "garamond", "serif", "book antiqua", "palatino", "constantia", "mincho", "century", "baskerville", "bodoni", "song", "simsun", "ming"}
var monos = []string{"courier", "consolas", "mono", "menlo", "lucida console", "cascadia"}

// family returns a font-family value: names from a file go in as strings.
func family(names ...string) string {
	var out []string
	generic := "sans-serif"
	for _, n := range names {
		n = strings.Map(func(r rune) rune {
			if r < 32 || strings.ContainsRune(`"\;{}<>`, r) {
				return -1
			}
			return r
		}, n)
		if n == "" || len(n) > 100 {
			continue
		}
		l := strings.ToLower(n)
		out = append(out, `"`+n+`"`)
		if len(out) > 1 {
			continue // (the first one says what stands in)
		}
		switch l {
		case "calibri", "calibri light":
			out = append(out, "Carlito")
		case "cambria":
			out = append(out, "Caladea")
		}
		if s := substituteOf[l]; s != "" {
			out = append(out, `"`+s+`"`)
		}
		for _, s := range serifs {
			if strings.Contains(l, s) && !strings.Contains(l, "sans") && !strings.Contains(l, "gothic") {
				generic = "serif"
			}
		}
		for _, s := range monos {
			if strings.Contains(l, s) {
				generic = "monospace"
			}
		}
	}
	return strings.Join(append(out, generic), ",")
}

// symbols are the characters of the Symbol and Wingdings fonts that lists
// use, in fonts that every system has.
var symbols = map[string]map[rune]string{
	"symbol":    {0xb7: "•", 0xa7: "♣", 0xa8: "♦", 0xae: "→", 0xac: "←", 0xad: "↑", 0xaf: "↓", 0xb0: "°", 0xb1: "±", 0xb3: "≥", 0xa3: "≤", 0xb4: "×", 0xb8: "÷", 0xb9: "≠", 0xbb: "≈", 0xd6: "√", 0xe5: "∑", 0xa5: "∞", 0x2d: "−", 0x6d: "μ", 0x61: "α", 0x62: "β", 0x67: "γ", 0x64: "δ", 0x70: "π", 0x57: "Ω", 0x44: "Δ", 0x53: "Σ", 0x71: "θ", 0x6c: "λ", 0x73: "σ"},
	"wingdings": {0xa7: "▪", 0x6c: "●", 0x6e: "■", 0x6f: "□", 0x71: "❑", 0x72: "❒", 0x75: "◆", 0x76: "❖", 0x77: "⬥", 0x9f: "•", 0xa8: "◻", 0xd8: "➢", 0xe0: "→", 0xe8: "➔", 0xf0: "⇨", 0xfc: "✓", 0xfb: "✗", 0xfe: "☑", 0xfd: "☒", 0x46: "☞", 0x4a: "☺", 0xdf: "←", 0xe1: "↑", 0xe2: "↓", 0xab: "★", 0x28: "☎", 0x2a: "✉", 0xa1: "○", 0x9e: "·"},
}

// symbol translates text in a symbol font.
func symbol(font, s string) (string, bool) {
	l := strings.ToLower(font)
	if strings.HasPrefix(l, "wingdings") {
		l = "wingdings"
	}
	m := symbols[l]
	if m == nil {
		return s, false
	}
	var b strings.Builder
	for _, r := range s {
		if r >= 0xf000 && r < 0xf100 {
			r -= 0xf000
		}
		switch to, ok := m[r]; {
		case ok:
			b.WriteString(to)
		case r <= ' ':
			b.WriteRune(r)
		case l == "wingdings":
			b.WriteString("▪")
		default:
			b.WriteRune(r)
		}
	}
	return b.String(), true
}

// counter formats a number of a list. Word and PowerPoint name the formats
// differently.
func counter(n int, format string) string {
	letters := func(a rune) string {
		if n < 1 {
			return ""
		}
		return strings.Repeat(string(a+rune((n-1)%26)), min(20, (n-1)/26+1))
	}
	switch {
	case strings.HasPrefix(format, "lowerLetter"), strings.HasPrefix(format, "alphaLc"):
		return letters('a')
	case strings.HasPrefix(format, "upperLetter"), strings.HasPrefix(format, "alphaUc"):
		return letters('A')
	case strings.HasPrefix(format, "lowerRoman"), strings.HasPrefix(format, "romanLc"):
		return strings.ToLower(roman(n))
	case strings.HasPrefix(format, "upperRoman"), strings.HasPrefix(format, "romanUc"):
		return roman(n)
	case format == "decimalZero" && n < 10:
		return "0" + strconv.Itoa(n)
	case format == "ordinal":
		s := "th"
		if d := n % 10; n%100 < 10 || n%100 > 20 {
			s = map[int]string{1: "st", 2: "nd", 3: "rd"}[d]
			if s == "" {
				s = "th"
			}
		}
		return strconv.Itoa(n) + s
	case format == "none":
		return ""
	case format == "bullet":
		return "•"
	}
	return strconv.Itoa(n)
}

func roman(n int) string {
	if n < 1 || n > 9999 {
		return strconv.Itoa(n)
	}
	var b strings.Builder
	for _, d := range []struct {
		v int
		s string
	}{{1000, "M"}, {900, "CM"}, {500, "D"}, {400, "CD"}, {100, "C"}, {90, "XC"}, {50, "L"}, {40, "XL"}, {10, "X"}, {9, "IX"}, {5, "V"}, {4, "IV"}, {1, "I"}} {
		for n >= d.v {
			b.WriteString(d.s)
			n -= d.v
		}
	}
	return b.String()
}
