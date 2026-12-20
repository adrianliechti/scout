//go:build ignore

// Run go run gen_indic.go DIR > indic_table.go here. DIR holds
// IndicSyllabicCategory.txt, IndicPositionalCategory.txt and Blocks.txt
// from https://www.unicode.org/Public/UCD/latest/ucd/.
//
// It derives the shaping categories and positions of the Indic, Khmer
// and Myanmar shapers as HarfBuzz's gen-indic-table.py does: Unicode's
// syllabic and positional categories mapped to the shapers' classes,
// with HarfBuzz's overrides.
package main

import (
	"bytes"
	"fmt"
	"go/format"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

var allowedBlocks = map[string]bool{
	"Basic Latin": true, "Latin-1 Supplement": true, "Devanagari": true, "Bengali": true, "Gurmukhi": true,
	"Gujarati": true, "Oriya": true, "Tamil": true, "Telugu": true, "Kannada": true, "Malayalam": true,
	"Myanmar": true, "Khmer": true, "Vedic Extensions": true, "General Punctuation": true,
	"Superscripts and Subscripts": true, "Devanagari Extended": true, "Myanmar Extended-B": true,
	"Myanmar Extended-A": true, "Myanmar Extended-C": true, "Devanagari Extended-A": true, "Bengali Supplement": true,
}

var allowedSingles = []rune{0x00a0, 0x25cc}

var categoryMap = map[string]string{
	"Other": "X", "Avagraha": "Symbol", "Bindu": "SM", "Brahmi_Joining_Number": "PLACEHOLDER",
	"Cantillation_Mark": "A", "Consonant": "C", "Consonant_Dead": "C", "Consonant_Final": "CM",
	"Consonant_Head_Letter": "C", "Consonant_Initial_Postfixed": "C", "Consonant_Killer": "M",
	"Consonant_Medial": "CM", "Consonant_Placeholder": "PLACEHOLDER", "Consonant_Preceding_Repha": "Repha",
	"Consonant_Prefixed": "X", "Consonant_Subjoined": "CM", "Consonant_Succeeding_Repha": "CM",
	"Consonant_With_Stacker": "CS", "Gemination_Mark": "SM", "Invisible_Stacker": "H", "Joiner": "ZWJ",
	"Modifying_Letter": "X", "Non_Joiner": "ZWNJ", "Nukta": "N", "Number": "PLACEHOLDER",
	"Number_Joiner": "PLACEHOLDER", "Pure_Killer": "M", "Register_Shifter": "RS", "Syllable_Modifier": "SM",
	"Tone_Letter": "X", "Tone_Mark": "N", "Virama": "H", "Visarga": "SM", "Vowel": "V",
	"Vowel_Dependent": "M", "Vowel_Independent": "V",
}

var positionMap = map[string]string{
	"Not_Applicable": "END", "Left": "PRE_C", "Top": "ABOVE_C", "Bottom": "BELOW_C", "Right": "POST_C",
	"Bottom_And_Right": "POST_C", "Left_And_Right": "POST_C", "Top_And_Bottom": "BELOW_C",
	"Top_And_Bottom_And_Left": "BELOW_C", "Top_And_Bottom_And_Right": "POST_C", "Top_And_Left": "ABOVE_C",
	"Top_And_Left_And_Right": "POST_C", "Top_And_Right": "POST_C", "Overstruck": "AFTER_MAIN",
	"Visual_order_left": "PRE_M",
}

var categoryOverrides = map[rune]string{
	// variation selectors (in the Myanmar grammar)
	0xfe00: "VS", 0xfe01: "VS", 0xfe02: "VS", 0xfe03: "VS", 0xfe04: "VS", 0xfe05: "VS", 0xfe06: "VS",
	0xfe07: "VS", 0xfe08: "VS", 0xfe09: "VS", 0xfe0a: "VS", 0xfe0b: "VS", 0xfe0c: "VS", 0xfe0d: "VS",
	0xfe0e: "VS", 0xfe0f: "VS",
	// in the OpenType Myanmar specification
	0x2015: "PLACEHOLDER", 0x2022: "PLACEHOLDER", 0x25fb: "PLACEHOLDER", 0x25fc: "PLACEHOLDER",
	0x25fd: "PLACEHOLDER", 0x25fe: "PLACEHOLDER",
	// Indic
	0x0930: "Ra", 0x09b0: "Ra", 0x09f0: "Ra", 0x0a30: "Ra", 0x0ab0: "Ra", 0x0b30: "Ra", 0x0bb0: "Ra",
	0x0c30: "Ra", 0x0cb0: "Ra", 0x0d30: "Ra",
	0x0953: "SM", 0x0954: "SM",
	0x0a40: "MPst",
	0x0a72: "C", 0x0a73: "C",
	0x1ce2: "A", 0x1ce3: "A", 0x1ce4: "A", 0x1ce5: "A", 0x1ce6: "A", 0x1ce7: "A", 0x1ce8: "A",
	0x1ced: "A",
	0xa8f2: "Symbol", 0xa8f3: "Symbol", 0xa8f4: "Symbol", 0xa8f5: "Symbol", 0xa8f6: "Symbol",
	0xa8f7: "Symbol", 0x1ce9: "Symbol", 0x1cea: "Symbol", 0x1ceb: "Symbol", 0x1cec: "Symbol",
	0x1cee: "Symbol", 0x1cef: "Symbol", 0x1cf0: "Symbol", 0x1cf1: "Symbol",
	0x0a51:  "M",
	0x11301: "SM", 0x11302: "SM", 0x11303: "SM", 0x1133b: "N", 0x1133c: "N",
	0x0afb: "N", 0x0b55: "N",
	0x09fc: "PLACEHOLDER", 0x0c80: "PLACEHOLDER", 0x0d04: "PLACEHOLDER",
	0x25cc: "DOTTEDCIRCLE",
	// Khmer
	0x179a: "Ra",
	0x17cc: "Robatic", 0x17c9: "Robatic", 0x17ca: "Robatic",
	0x17c6: "Xgroup", 0x17cb: "Xgroup", 0x17cd: "Xgroup", 0x17ce: "Xgroup", 0x17cf: "Xgroup",
	0x17d0: "Xgroup", 0x17d1: "Xgroup",
	0x17c7: "Ygroup", 0x17c8: "Ygroup", 0x17dd: "Ygroup", 0x17d3: "Ygroup",
	0x17d9: "PLACEHOLDER",
	// Myanmar
	0x104e: "C",
	0x1004: "Ra", 0x101b: "Ra", 0x105a: "Ra",
	0x1032: "A", 0x1036: "A",
	0x103a: "As",
	0x103e: "MH", 0x1060: "ML", 0x103c: "MR", 0x103d: "MW", 0x1082: "MW", 0x103b: "MY", 0x105e: "MY",
	0x105f: "MY",
	0x1063: "PT", 0x1064: "PT", 0x1069: "PT", 0x106a: "PT", 0x106b: "PT", 0x106c: "PT", 0x106d: "PT",
	0xaa7b: "PT",
	0x1038: "SM", 0x1087: "SM", 0x1088: "SM", 0x1089: "SM", 0x108a: "SM", 0x108b: "SM", 0x108c: "SM",
	0x108d: "SM", 0x108f: "SM", 0x109a: "SM", 0x109b: "SM", 0x109c: "SM",
	0x104a: "PLACEHOLDER",
}

var positionOverrides = map[rune]string{0x0a51: "BELOW_C", 0x0b01: "BEFORE_SUB"}

func matraPos(u rune, pos, block string) string {
	switch pos {
	case "PRE_C":
		return "PRE_M"
	case "POST_C":
		switch block {
		case "Devanagari":
			return "AFTER_SUB"
		case "Bengali", "Gurmukhi", "Gujarati", "Oriya", "Tamil", "Malayalam":
			return "AFTER_POST"
		case "Telugu":
			if u <= 0x0c42 {
				return "BEFORE_SUB"
			}
			return "AFTER_SUB"
		case "Kannada":
			if u < 0x0cc3 || u > 0x0cd6 {
				return "BEFORE_SUB"
			}
			return "AFTER_SUB"
		}
		return "AFTER_SUB"
	case "ABOVE_C":
		switch block {
		case "Devanagari", "Gujarati", "Tamil":
			return "AFTER_SUB"
		case "Gurmukhi":
			return "AFTER_POST"
		case "Oriya":
			return "AFTER_MAIN"
		case "Telugu", "Kannada":
			return "BEFORE_SUB"
		}
		return "AFTER_SUB"
	case "BELOW_C":
		switch block {
		case "Devanagari", "Bengali", "Oriya":
			return "AFTER_SUB"
		case "Gurmukhi", "Gujarati", "Tamil", "Malayalam":
			return "AFTER_POST"
		case "Telugu", "Kannada":
			return "BEFORE_SUB"
		}
		return "AFTER_SUB"
	}
	log.Fatalf("matra position %s", pos)
	return ""
}

func positionToCategory(pos string) string {
	switch pos {
	case "PRE_C":
		return "VPre"
	case "ABOVE_C":
		return "VAbv"
	case "BELOW_C":
		return "VBlw"
	case "POST_C":
		return "VPst"
	}
	log.Fatalf("position %s", pos)
	return ""
}

// the values of the shapers' syllable machines
var catValues = map[string]int{
	"X": 0, "C": 1, "V": 2, "N": 3, "H": 4, "ZWNJ": 5, "ZWJ": 6, "M": 7, "SM": 8, "A": 9, "VD": 9,
	"PLACEHOLDER": 10, "DOTTEDCIRCLE": 11, "RS": 12, "MPst": 13, "Repha": 14, "Ra": 15, "CM": 16,
	"Symbol": 17, "CS": 18, "SMPst": 57,
	"VAbv": 20, "VBlw": 21, "VPre": 22, "VPst": 23, "Robatic": 25, "Xgroup": 26, "Ygroup": 27,
	"IV": 2, "As": 32, "DB": 3, "GB": 10, "MH": 35, "MR": 36, "MW": 37, "MY": 38, "PT": 39, "VS": 40, "ML": 41,
}

var posValues = map[string]int{
	"START": 0, "RA_TO_BECOME_REPH": 1, "PRE_M": 2, "PRE_C": 3, "BASE_C": 4, "AFTER_MAIN": 5,
	"ABOVE_C": 6, "BEFORE_SUB": 7, "BELOW_C": 8, "AFTER_SUB": 9, "BEFORE_POST": 10, "POST_C": 11,
	"AFTER_POST": 12, "SMVD": 13, "END": 14,
}

func main() {
	if len(os.Args) != 2 {
		log.Fatal("usage: go run gen_indic.go DIR")
	}
	var data [2]map[rune]string
	type block struct {
		lo, hi rune
		name   string
	}
	var blocks []block
	blockOf := func(u rune) string {
		for _, b := range blocks {
			if b.lo <= u && u <= b.hi {
				return b.name
			}
		}
		return "No_Block"
	}
	for i, name := range []string{"IndicSyllabicCategory.txt", "IndicPositionalCategory.txt", "Blocks.txt"} {
		src, err := os.ReadFile(filepath.Join(os.Args[1], name))
		if err != nil {
			log.Fatal(err)
		}
		if i < 2 {
			data[i] = map[rune]string{}
		}
		for line := range strings.SplitSeq(string(src), "\n") {
			line, _, _ = strings.Cut(line, "#")
			span, val, ok := strings.Cut(line, ";")
			if !ok {
				continue
			}
			lo, hi, pair := strings.Cut(strings.TrimSpace(span), "..")
			if !pair {
				hi = lo
			}
			a, err1 := strconv.ParseUint(lo, 16, 32)
			b, err2 := strconv.ParseUint(hi, 16, 32)
			if err1 != nil || err2 != nil {
				log.Fatal(line)
			}
			if i == 2 {
				blocks = append(blocks, block{rune(a), rune(b), strings.TrimSpace(val)})
				continue
			}
			for u := rune(a); u <= rune(b); u++ {
				data[i][u] = strings.TrimSpace(val)
			}
		}
	}
	type entry struct{ cat, pos, block string }
	combined := map[rune]*entry{}
	for i := range 2 {
		for u, v := range data[i] {
			e := combined[u]
			if e == nil {
				e = &entry{"Other", "Not_Applicable", "No_Block"}
				combined[u] = e
			}
			if i == 0 {
				e.cat = v
			} else {
				e.pos = v
			}
		}
	}
	for u, e := range combined {
		e.block = blockOf(u)
	}
	indic := map[rune]*entry{}
	for u, e := range combined {
		allowed := allowedBlocks[e.block]
		for _, s := range allowedSingles {
			allowed = allowed || u == s
		}
		if !allowed {
			continue
		}
		cat := categoryMap[e.cat]
		if cat == "" {
			log.Fatalf("category %s", e.cat)
		}
		if cat == "SM" && e.pos == "Not_Applicable" {
			cat = "SMPst"
		}
		indic[u] = &entry{cat, positionMap[e.pos], e.block}
	}
	for u, cat := range categoryOverrides {
		e := indic[u]
		if e == nil {
			e = &entry{"X", "END", ""}
			indic[u] = e
		}
		e.cat, e.block = cat, blockOf(u)
	}
	positioned := map[string]bool{"CM": true, "SM": true, "RS": true, "H": true, "M": true, "MPst": true}
	for _, e := range indic {
		if !positioned[e.cat] {
			e.pos = "END"
		}
	}
	consonant := map[string]bool{"C": true, "CS": true, "Ra": true, "CM": true, "V": true, "PLACEHOLDER": true,
		"DOTTEDCIRCLE": true}
	for u, e := range indic {
		switch {
		case consonant[e.cat]:
			e.pos = "BASE_C"
		case e.cat == "M" || e.cat == "MPst":
			if strings.HasPrefix(e.block, "Khmer") || strings.HasPrefix(e.block, "Myanmar") {
				e.cat = positionToCategory(e.pos)
			} else {
				e.pos = matraPos(u, e.pos, e.block)
			}
		case e.cat == "SM" || e.cat == "SMPst" || e.cat == "VD" || e.cat == "A" || e.cat == "Symbol":
			e.pos = "SMVD"
		}
	}
	for u, pos := range positionOverrides {
		e := indic[u]
		if e == nil {
			e = &entry{"X", "END", ""}
			indic[u] = e
		}
		e.pos = pos
	}
	// ranges of characters with the same values, those of X, END left out
	var runes []rune
	for u, e := range indic {
		if catValues[e.cat] != 0 || posValues[e.pos] != posValues["END"] {
			runes = append(runes, u)
		}
	}
	sort.Slice(runes, func(i, j int) bool { return runes[i] < runes[j] })
	var out bytes.Buffer
	fmt.Fprint(&out, "// Code generated by gen_indic.go from Unicode 18.0.0; DO NOT EDIT.\n\npackage font\n\n")
	fmt.Fprint(&out, "// indicRanges are the shaping categories (low byte) and positions (high\n")
	fmt.Fprint(&out, "// byte) of characters, from lo to hi, as HarfBuzz's gen-indic-table.py\n")
	fmt.Fprint(&out, "// derives them; any other character is X at END.\n")
	fmt.Fprint(&out, "var indicRanges = []indicRange{\n")
	for i := 0; i < len(runes); {
		u := runes[i]
		v := catValues[indic[u].cat] | posValues[indic[u].pos]<<8
		j := i + 1
		for j < len(runes) && runes[j] == runes[j-1]+1 &&
			catValues[indic[runes[j]].cat]|posValues[indic[runes[j]].pos]<<8 == v {
			j++
		}
		fmt.Fprintf(&out, "{0x%04X, 0x%04X, 0x%04X},\n", u, runes[j-1], v)
		i = j
	}
	fmt.Fprint(&out, "}\n")
	src, err := format.Source(out.Bytes())
	if err != nil {
		log.Fatal(err)
	}
	os.Stdout.Write(src)
}
