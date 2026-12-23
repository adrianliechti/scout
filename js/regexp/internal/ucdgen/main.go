//go:build ignore

// Command ucdgen generates js/regexp/ucd_tables.go, the Unicode property
// data that ECMAScript regular expressions need beyond Go's unicode
// package (which must be the same Unicode version), and
// internal/uni/tables.go (normalization and special casing):
//
//	go run js/regexp/internal/ucdgen/main.go -ucd DIR \
//		-out js/regexp/ucd_tables.go -uni-out internal/uni/tables.go
//
// DIR holds these files of the Unicode Character Database (UCD) of that
// version: PropertyAliases.txt, PropertyValueAliases.txt, PropList.txt,
// DerivedCoreProperties.txt, DerivedNormalizationProps.txt,
// DerivedBinaryProperties.txt (extracted/), ScriptExtensions.txt,
// emoji-data.txt (emoji/), emoji-sequences.txt and emoji-zwj-sequences.txt
// (Public/<version>/emoji/), and for -uni-out UnicodeData.txt and
// SpecialCasing.txt. The UCD files are not part of the repository;
// the generated tables are covered by LICENSE-UNICODE.
package main

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"flag"
	"fmt"
	"go/format"
	"log"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// esBinary is the table of binary Unicode properties of ECMAScript
// (table-binary-unicode-properties), except Any, ASCII and Assigned.
var esBinary = []string{
	"ASCII_Hex_Digit", "Alphabetic", "Bidi_Control", "Bidi_Mirrored", "Case_Ignorable", "Cased",
	"Changes_When_Casefolded", "Changes_When_Casemapped", "Changes_When_Lowercased",
	"Changes_When_NFKC_Casefolded", "Changes_When_Titlecased", "Changes_When_Uppercased", "Dash",
	"Default_Ignorable_Code_Point", "Deprecated", "Diacritic", "Emoji", "Emoji_Component", "Emoji_Modifier",
	"Emoji_Modifier_Base", "Emoji_Presentation", "Extended_Pictographic", "Extender", "Grapheme_Base",
	"Grapheme_Extend", "Hex_Digit", "IDS_Binary_Operator", "IDS_Trinary_Operator", "ID_Continue", "ID_Start",
	"Ideographic", "Join_Control", "Logical_Order_Exception", "Lowercase", "Math", "Noncharacter_Code_Point",
	"Pattern_Syntax", "Pattern_White_Space", "Quotation_Mark", "Radical", "Regional_Indicator",
	"Sentence_Terminal", "Soft_Dotted", "Terminal_Punctuation", "Unified_Ideograph", "Uppercase",
	"Variation_Selector", "White_Space", "XID_Continue", "XID_Start",
}

// esStrings are the properties of strings (table-binary-unicode-properties-of-strings).
var esStrings = []string{
	"Basic_Emoji", "Emoji_Keycap_Sequence", "RGI_Emoji_Modifier_Sequence", "RGI_Emoji_Flag_Sequence",
	"RGI_Emoji_Tag_Sequence", "RGI_Emoji_ZWJ_Sequence", "RGI_Emoji",
}

type rng struct{ lo, hi rune }

var dir string

func main() {
	flag.StringVar(&dir, "ucd", "", "directory with the UCD files")
	out := flag.String("out", "", "output Go file")
	uniOut := flag.String("uni-out", "", "output Go file of package uni (normalization, casing)")
	flag.Parse()
	if dir == "" || *out == "" {
		log.Fatal("-ucd and -out are required")
	}
	version := ucdVersion("PropList.txt")
	if version != unicode.Version {
		log.Fatalf("UCD %s does not match Go's unicode package (%s)", version, unicode.Version)
	}

	// binary properties: every ES property Go's unicode.Properties lacks
	props := map[string][]rng{}
	for _, f := range []string{"PropList.txt", "DerivedCoreProperties.txt", "DerivedNormalizationProps.txt",
		"DerivedBinaryProperties.txt", "emoji-data.txt"} {
		eachLine(f, func(fields []string) {
			if len(fields) != 2 {
				return // properties with values (InCB, NFKC_CF, …)
			}
			lo, hi := parseRange(fields[0])
			props[fields[1]] = append(props[fields[1]], rng{lo, hi})
		})
	}
	var fromGo []string
	binary := map[string]string{}
	for _, name := range esBinary {
		if _, ok := unicode.Properties[name]; ok {
			fromGo = append(fromGo, name)
			continue
		}
		rs, ok := props[name]
		if !ok {
			log.Fatalf("no data for %s", name)
		}
		binary[name] = encodeRanges(rs)
	}

	// aliases
	binAliases := map[string]string{}
	isES := map[string]bool{}
	for _, n := range esBinary {
		isES[n] = true
	}
	eachLine("PropertyAliases.txt", func(f []string) {
		if len(f) >= 2 && isES[f[1]] {
			for _, a := range append([]string{f[0]}, f[2:]...) {
				if a != f[1] {
					binAliases[a] = f[1]
				}
			}
		}
	})
	gcAliases := map[string]string{}
	scAliases := map[string]string{}
	shortScript := map[string]string{}
	eachLine("PropertyValueAliases.txt", func(f []string) {
		switch {
		case len(f) >= 3 && f[0] == "gc":
			for _, a := range append([]string{f[2]}, f[3:]...) {
				if a != f[1] {
					gcAliases[a] = f[1]
				}
			}
		case len(f) >= 3 && f[0] == "sc":
			long := f[2]
			shortScript[f[1]] = long
			for _, a := range append([]string{f[1]}, f[3:]...) {
				if a != long {
					scAliases[a] = long
				}
			}
		}
	})

	// Script_Extensions: the code points listed in ScriptExtensions.txt and,
	// per script, those whose extensions include it
	var listed []rng
	scx := map[string][]rng{}
	eachLine("ScriptExtensions.txt", func(f []string) {
		lo, hi := parseRange(f[0])
		listed = append(listed, rng{lo, hi})
		for _, s := range strings.Fields(f[1]) {
			long, ok := shortScript[s]
			if !ok {
				log.Fatalf("unknown script %s", s)
			}
			scx[long] = append(scx[long], rng{lo, hi})
		}
	})
	scxEnc := map[string]string{}
	for k, v := range scx {
		scxEnc[k] = encodeRanges(v)
	}

	// properties of strings
	strs := map[string][][]rune{}
	for _, f := range []string{"emoji-sequences.txt", "emoji-zwj-sequences.txt"} {
		eachLine(f, func(fields []string) {
			if len(fields) < 2 {
				return
			}
			name := fields[1]
			if strings.Contains(fields[0], "..") {
				lo, hi := parseRange(fields[0])
				for c := lo; c <= hi; c++ {
					strs[name] = append(strs[name], []rune{c})
				}
				return
			}
			var seq []rune
			for _, h := range strings.Fields(fields[0]) {
				seq = append(seq, parseCP(h))
			}
			strs[name] = append(strs[name], seq)
		})
	}
	strEnc := map[string]string{} // RGI_Emoji is the union of the others
	for _, name := range esStrings[:len(esStrings)-1] {
		if len(strs[name]) == 0 {
			log.Fatalf("no data for %s", name)
		}
		strEnc[name] = encodeStrings(strs[name])
	}

	var b bytes.Buffer
	fmt.Fprintf(&b, "// Code generated by internal/ucdgen from the Unicode Character Database %s; DO NOT EDIT.\n", version)
	fmt.Fprintf(&b, "// The data is covered by LICENSE-UNICODE.\n\npackage regexp\n\n")
	fmt.Fprintf(&b, "const ucdVersion = %q\n\n", version)
	fmt.Fprintf(&b, "// ucdBinaryFromGo are the ECMAScript binary properties taken from unicode.Properties.\nvar ucdBinaryFromGo = %#v\n\n", fromGo)
	writeMap(&b, "ucdBinary", "binary properties missing from unicode.Properties (encodeRanges)", binary)
	writeMap(&b, "ucdBinaryAliases", "binary property aliases", binAliases)
	writeMap(&b, "ucdCategoryAliases", "General_Category aliases (to the short names of unicode.Categories)", gcAliases)
	writeMap(&b, "ucdScriptAliases", "Script aliases (to the long names of unicode.Scripts)", scAliases)
	fmt.Fprintf(&b, "// ucdScxListed are the code points that have Script_Extensions.\nconst ucdScxListed = %q\n\n", encodeRanges(listed))
	writeMap(&b, "ucdScx", "Script_Extensions: the listed code points whose extensions include the script", scxEnc)
	writeMap(&b, "ucdStrings", "properties of strings except RGI_Emoji, their union (encodeStrings)", strEnc)
	src, err := format.Source(b.Bytes())
	if err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile(*out, src, 0o644); err != nil {
		log.Fatal(err)
	}
	fmt.Printf("wrote %s: %d bytes of source; %d generated binary properties, %d from Go\n", *out, len(src), len(binary), len(fromGo))
	if *uniOut != "" {
		genUni(*uniOut, version, props)
	}
}

// genUni writes the tables of package uni: full canonical and
// compatibility decompositions (UAX #15), canonical combining classes,
// primary composites, unconditional special casing, and the Cased and
// Case_Ignorable properties (Final_Sigma).
func genUni(out, version string, props map[string][]rng) {
	type entry struct {
		compat bool
		m      []rune
	}
	raw := map[rune]entry{}
	ccc := map[rune]int{}
	eachLine("UnicodeData.txt", func(f []string) {
		c := parseCP(f[0])
		if n, _ := strconv.Atoi(f[3]); n != 0 {
			ccc[c] = n
		}
		if f[5] == "" {
			return
		}
		e := entry{}
		for _, h := range strings.Fields(f[5]) {
			if strings.HasPrefix(h, "<") {
				e.compat = true
				continue
			}
			e.m = append(e.m, parseCP(h))
		}
		raw[c] = e
	})
	var full func(c rune, compat bool) []rune
	full = func(c rune, compat bool) []rune {
		e, ok := raw[c]
		if !ok || (e.compat && !compat) {
			return []rune{c}
		}
		var res []rune
		for _, d := range e.m {
			res = append(res, full(d, compat)...)
		}
		return res
	}
	excluded := map[rune]bool{}
	for _, r := range props["Full_Composition_Exclusion"] {
		for c := r.lo; c <= r.hi; c++ {
			excluded[c] = true
		}
	}
	if len(excluded) == 0 {
		log.Fatal("no Full_Composition_Exclusion data")
	}
	cps := make([]rune, 0, len(raw))
	for c := range raw {
		cps = append(cps, c)
	}
	slices.Sort(cps)
	var canon, compat, comp []byte
	var prevCanon, prevCompat, prevComp rune = -1, -1, -1
	for _, c := range cps {
		e := raw[c]
		cd := full(c, false)
		kd := full(c, true)
		if !e.compat {
			canon = binary.AppendUvarint(canon, uint64(c-prevCanon-1))
			prevCanon = c
			canon = appendSeq(canon, cd)
			// primary composites: canonical pairs not excluded
			if len(e.m) == 2 && !excluded[c] {
				comp = binary.AppendUvarint(comp, uint64(c-prevComp-1))
				prevComp = c
				comp = binary.AppendUvarint(comp, uint64(e.m[0]))
				comp = binary.AppendUvarint(comp, uint64(e.m[1]))
			}
		}
		if !slices.Equal(kd, cd) {
			compat = binary.AppendUvarint(compat, uint64(c-prevCompat-1))
			prevCompat = c
			compat = appendSeq(compat, kd)
		}
	}
	// combining classes as ranges of equal class
	var cccEnc []byte
	keys := make([]rune, 0, len(ccc))
	for c := range ccc {
		keys = append(keys, c)
	}
	slices.Sort(keys)
	prev := rune(-1)
	for i := 0; i < len(keys); {
		j := i
		for j+1 < len(keys) && keys[j+1] == keys[j]+1 && ccc[keys[j+1]] == ccc[keys[i]] {
			j++
		}
		cccEnc = binary.AppendUvarint(cccEnc, uint64(keys[i]-prev-1))
		cccEnc = binary.AppendUvarint(cccEnc, uint64(keys[j]-keys[i]))
		cccEnc = append(cccEnc, byte(ccc[keys[i]]))
		prev = keys[j]
		i = j + 1
	}
	// unconditional special casing (lower, title, upper)
	var lower, upper []byte
	var prevL, prevU rune = -1, -1
	eachLine("SpecialCasing.txt", func(f []string) {
		if len(f) > 4 && f[4] != "" {
			return // conditional (Final_Sigma, language-sensitive)
		}
		c := parseCP(f[0])
		seq := func(s string) []rune {
			var r []rune
			for _, h := range strings.Fields(s) {
				r = append(r, parseCP(h))
			}
			return r
		}
		if l := seq(f[1]); !slices.Equal(l, []rune{c}) {
			lower = binary.AppendUvarint(lower, uint64(c-prevL-1))
			prevL = c
			lower = appendSeq(lower, l)
		}
		if u := seq(f[3]); !slices.Equal(u, []rune{c}) {
			upper = binary.AppendUvarint(upper, uint64(c-prevU-1))
			prevU = c
			upper = appendSeq(upper, u)
		}
	})
	var b bytes.Buffer
	fmt.Fprintf(&b, "// Code generated by js/regexp/internal/ucdgen from the Unicode Character Database %s; DO NOT EDIT.\n", version)
	fmt.Fprintf(&b, "// The data is covered by LICENSE-UNICODE.\n\npackage uni\n\n")
	fmt.Fprintf(&b, "// Version is the Unicode version of the tables.\nconst Version = %q\n\n", version)
	consts := []struct{ name, doc, v string }{
		{"canonDecomp", "full canonical decompositions: code point delta, length, code points (uvarints)", string(canon)},
		{"compatDecomp", "full compatibility decompositions that differ from the canonical ones", string(compat)},
		{"composites", "primary composites: code point delta, first, second", string(comp)},
		{"combiningClass", "canonical combining classes: gap, length-1 (uvarints), class byte", string(cccEnc)},
		{"specialLower", "unconditional SpecialCasing lowercase mappings", string(lower)},
		{"specialUpper", "unconditional SpecialCasing uppercase mappings", string(upper)},
		{"cased", "Cased ranges (gap, length-1)", encodeRanges(props["Cased"])},
		{"caseIgnorable", "Case_Ignorable ranges (gap, length-1)", encodeRanges(props["Case_Ignorable"])},
	}
	for _, k := range consts {
		fmt.Fprintf(&b, "// %s: %s.\nconst %s = %q\n\n", k.name, k.doc, k.name, k.v)
	}
	src, err := format.Source(b.Bytes())
	if err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile(out, src, 0o644); err != nil {
		log.Fatal(err)
	}
	n := 0
	for _, k := range consts {
		n += len(k.v)
	}
	fmt.Printf("wrote %s: %d bytes of source, %d bytes of data\n", out, len(src), n)
}

func appendSeq(b []byte, s []rune) []byte {
	b = binary.AppendUvarint(b, uint64(len(s)))
	for _, c := range s {
		b = binary.AppendUvarint(b, uint64(c))
	}
	return b
}

func writeMap(b *bytes.Buffer, name, doc string, m map[string]string) {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	fmt.Fprintf(b, "// %s: %s.\nvar %s = map[string]string{\n", name, doc, name)
	for _, k := range keys {
		fmt.Fprintf(b, "\t%q: %q,\n", k, m[k])
	}
	b.WriteString("}\n\n")
}

// encodeRanges merges the ranges and encodes them as uvarint pairs: the gap
// from the previous range's end, and the range's length minus one.
func encodeRanges(rs []rng) string {
	slices.SortFunc(rs, func(a, b rng) int { return int(a.lo - b.lo) })
	var merged []rng
	for _, r := range rs {
		if n := len(merged); n > 0 && r.lo <= merged[n-1].hi+1 {
			merged[n-1].hi = max(merged[n-1].hi, r.hi)
			continue
		}
		merged = append(merged, r)
	}
	var out []byte
	prev := rune(-1)
	for _, r := range merged {
		out = binary.AppendUvarint(out, uint64(r.lo-prev-1))
		out = binary.AppendUvarint(out, uint64(r.hi-r.lo))
		prev = r.hi
	}
	return string(out)
}

// encodeStrings encodes sequences as a uvarint length followed by the code
// points (uvarints).
func encodeStrings(seqs [][]rune) string {
	var out []byte
	for _, s := range seqs {
		out = binary.AppendUvarint(out, uint64(len(s)))
		for _, c := range s {
			out = binary.AppendUvarint(out, uint64(c))
		}
	}
	return string(out)
}

func ucdVersion(file string) string {
	f, err := os.Open(filepath.Join(dir, file))
	if err != nil {
		log.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Scan()
	line := sc.Text() // "# PropList-17.0.0.txt"
	i := strings.LastIndex(line, "-")
	return strings.TrimSuffix(line[i+1:], ".txt")
}

// eachLine calls fn with the semicolon-separated fields of each data line.
func eachLine(file string, fn func(fields []string)) {
	f, err := os.Open(filepath.Join(dir, file))
	if err != nil {
		log.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		line := sc.Text()
		if i := strings.IndexByte(line, '#'); i >= 0 {
			line = line[:i]
		}
		if strings.TrimSpace(line) == "" {
			continue
		}
		fields := strings.Split(line, ";")
		for i := range fields {
			fields[i] = strings.TrimSpace(fields[i])
		}
		fn(fields)
	}
	if err := sc.Err(); err != nil {
		log.Fatal(err)
	}
}

func parseRange(s string) (rune, rune) {
	lo, hi, ok := strings.Cut(s, "..")
	if !ok {
		c := parseCP(s)
		return c, c
	}
	return parseCP(lo), parseCP(hi)
}

func parseCP(s string) rune {
	v, err := strconv.ParseUint(strings.TrimSpace(s), 16, 32)
	if err != nil {
		log.Fatalf("bad code point %q", s)
	}
	return rune(v)
}
