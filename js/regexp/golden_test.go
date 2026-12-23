package regexp_test

import (
	"crypto/sha256"
	"fmt"
	"testing"
	"unicode/utf16"

	"github.com/adrianliechti/scout/js/regexp"
)

// The golden hashes were produced by the previous (closure-based) matcher:
// for each pattern, the SHA-256 prefix of every Match result over all
// inputs, start positions and sticky modes. The backtracking VM must give
// identical captures. ([^a] with the i flag has V8's hash: that matcher
// matched "a" for "A" not being in the class.)
var diffPatterns = []struct{ p, f string }{
	{`a`, ""}, {`abc`, ""}, {`a|b|c`, ""}, {`(a)(b)?`, ""}, {`a*`, ""}, {`a+?`, ""}, {`a{2,3}`, ""}, {`a{2,}?b`, ""},
	{`(a|ab)(c|bcd)(d*)`, ""}, {`(a*)*b`, ""}, {`(a*)+`, ""}, {`(?:a|b)*c`, ""}, {`(a+|b)*`, ""}, {`(a+|b){0,}`, ""},
	{`(z)((a+)?(b+)?(c))*`, ""}, {`(?=(a+))a*b\1`, ""}, {`(?=(a+))`, ""}, {`(.*?)a(?!(a+)b\2c)\2(.*)`, ""},
	{`(?<=\$)\d+(\.\d*)?`, ""}, {`(?<!\$)\d+`, ""}, {`(?<=(\d+)(\d+))$`, ""}, {`(?<=\1(a))b`, ""}, {`(?<=(?<a>\w){3})f`, ""},
	{`^\s+|\s+$`, "g"}, {`,\s*`, ""}, {`\b(\w)(\w*)`, ""}, {`\B\w`, ""}, {`(\w+)@(\w+)\.com`, ""},
	{`^([a-z][a-z0-9+.-]*):\/\/([^\/?#:]+)(?::(\d+))?(\/[^?#]*)?(?:\?([^#]*))?(?:#(.*))?$`, "i"},
	{`ABC`, "i"}, {`[a-c]+`, "i"}, {`K`, "i"}, {`K`, "iu"}, {`k`, "iu"}, {`ß`, "i"}, {`[^a]`, "i"},
	{`^a`, "m"}, {`a$`, "m"}, {`^$`, "m"}, {`.`, ""}, {`.`, "s"}, {`.+`, "u"}, {`\u{1F600}`, "u"}, {`[\u{1F600}-\u{1F64F}]`, "u"},
	{`\ud83d`, "u"}, {`\ude00`, "u"}, {`\ud83d`, ""}, {`.`, "u"}, {`^.$`, "u"}, {`^.$`, ""},
	{`(a)|b`, ""}, {`(?:(a)|b)+`, ""}, {`(a\1)`, ""}, {`(a)\1`, "i"}, {`\1(a)`, ""}, {`(?<x>a)\k<x>`, ""},
	{`(?<x>a)|(?<x>b)`, ""}, {`x*y+$`, ""}, {`[xyz]*1`, ""}, {`(?:ab)*?c`, ""}, {`a??b`, ""}, {`(a?)??b`, ""},
	{`(?:)`, ""}, {`(?:a*)*`, ""}, {`(?:a?)*?b`, ""}, {`(?=a)*`, ""}, {`(a|b)*?c`, ""}, {`[^]`, ""}, {`[]`, ""},
	{`\d{3}-\d{4}`, ""}, {`[\w-]+\.(js|css)`, ""}, {`(?i:a)b`, ""}, {`(?-i:a)b`, "i"}, {`[\p{L}--[a-z]]`, "v"},
	{`[\q{abc|d}x]`, "v"}, {`\p{Lu}+`, "u"}, {`(a)(?:b(c))*`, ""}, {`(?:(a)|(b))+`, ""}, {`((a)|b)+`, ""},
	{`a(?=b)`, ""}, {`a(?!b)`, ""}, {`(?<=a)b`, ""}, {`(?<!a)b`, ""}, {`(?<=a+)b`, ""}, {`(?<=a*?)b`, ""}, {`(?<=^|,)\w`, ""},
	{`\s+$`, ""}, {`\s+$`, "m"}, {`[^,]+`, "g"}, {`(\d+)\s*(px|em)`, ""}, {`^(?:\+|-)?\d+$`, ""}, {`\$\{(\w+)\}`, "g"},
}

var diffInputs = []string{
	"", "a", "aa", "aaa", "ab", "abc", "aab", "abcd", "zaacbbbcac", "aaab", "baaabac", "$1.50 $2", "12345", "hello world",
	"   hello world, this is a test   ", "alpha, beta,gamma,  delta", "the quick brown fox", "mail someone@example.com now",
	"https://example.com:8080/path?x=1#frag", "HTTP://X.ORG/", "ABC abc AbC", "K k K", "ß SS", "a\nb\nc", "\n", "x\r\ny",
	"\U0001F600\U0001F601", "a\U0001F600b", "\x01", "\x02x", "\x01\x02", "a\x01b", "xyz1", "xxyy", "abababc", "ac", "bc", "aabbcc",
	"555-1234", "file-name.js x.css", "foo_bar", "a,b,,c", "10px 2em", "+42", "-x", "${a} ${bb}", "abcdef ABCDEF", "qwerty",
}

func toU16(s string) []uint16 {
	u := utf16.Encode([]rune(s))
	for i, c := range u {
		switch c {
		case 1:
			u[i] = 0xd83d
		case 2:
			u[i] = 0xde00
		}
	}
	return u
}

var golden = map[string]string{
	"a/":                          "423cffc94aa0b9dc",
	"abc/":                        "3173c1812597263e",
	"a|b|c/":                      "cea09dcfe5bcf28f",
	"(a)(b)?/":                    "b497e83a7447f8e5",
	"a*/":                         "f9e5c5231e7a8843",
	"a+?/":                        "423cffc94aa0b9dc",
	"a{2,3}/":                     "1b5e1f464efb2a89",
	"a{2,}?b/":                    "2fbe75484648c78e",
	"(a|ab)(c|bcd)(d*)/":          "065dfd189964641d",
	"(a*)*b/":                     "c0bdfe1134d49407",
	"(a*)+/":                      "d01f43497f38bac2",
	"(?:a|b)*c/":                  "14abfac62718823a",
	"(a+|b)*/":                    "5ee7e8fa65f15730",
	"(a+|b){0,}/":                 "5ee7e8fa65f15730",
	"(z)((a+)?(b+)?(c))*/":        "e47ff15358dc4ce1",
	"(?=(a+))a*b\\1/":             "b39ef66a2f2885ee",
	"(?=(a+))/":                   "8537950b54d55537",
	"(.*?)a(?!(a+)b\\2c)\\2(.*)/": "e061028b5667ac72",
	"(?<=\\$)\\d+(\\.\\d*)?/":     "b3d285bab88718bf",
	"(?<!\\$)\\d+/":               "8a23ff55b424c23c",
	"(?<=(\\d+)(\\d+))$/":         "bdb0591672151982",
	"(?<=\\1(a))b/":               "81d87bd565208630",
	"(?<=(?<a>\\w){3})f/":         "f4c73f25e34424bf",
	"^\\s+|\\s+$/g":               "d8c9c747abe5ea63",
	",\\s*/":                      "ec04a9c8c754eb46",
	"\\b(\\w)(\\w*)/":             "ec25c34de810c006",
	"\\B\\w/":                     "d075dfffceadf6b2",
	"(\\w+)@(\\w+)\\.com/":        "304c46a5f6711b85",
	"^([a-z][a-z0-9+.-]*):\\/\\/([^\\/?#:]+)(?::(\\d+))?(\\/[^?#]*)?(?:\\?([^#]*))?(?:#(.*))?$/i": "c905d3041e06593c",
	"ABC/i":                     "b8367bbad19f0e59",
	"[a-c]+/i":                  "62ba832132154876",
	"K/i":                       "f7f9b0515b955113",
	"K/iu":                      "1801db8ab4e9ba96",
	"k/iu":                      "1801db8ab4e9ba96",
	"ß/i":                       "12d0a49a16a6a17e",
	"[^a]/i":                    "a49988d2a25fe52f",
	"^a/m":                      "c0d516981a5c0de9",
	"a$/m":                      "47b8f590b62b4210",
	"^$/m":                      "9b6aeb071d1bb0eb",
	"./":                        "aed48e15cd7e8c69",
	"./s":                       "153013035f1ae44b",
	".+/u":                      "83003fc036f8c1a1",
	"\\u{1F600}/u":              "c9a0f8b42e5ca745",
	"[\\u{1F600}-\\u{1F64F}]/u": "eb9587a530948cc7",
	"\\ud83d/u":                 "ab432c52f6c5c347",
	"\\ude00/u":                 "ff837fec77e05f83",
	"\\ud83d/":                  "c1480842c602dda8",
	"./u":                       "914c01102a216362",
	"^.$/u":                     "90242df2bce421b8",
	"^.$/":                      "3f269039c2be2f53",
	"(a)|b/":                    "b75ba41296175971",
	"(?:(a)|b)+/":               "a57d89d1da397c15",
	"(a\\1)/":                   "e99a3477af22f4a5",
	"(a)\\1/i":                  "32e47bcbc43b68da",
	"\\1(a)/":                   "e99a3477af22f4a5",
	"(?<x>a)\\k<x>/":            "32e47bcbc43b68da",
	"(?<x>a)|(?<x>b)/":          "2c157f4660a7379a",
	"x*y+$/":                    "b91192d3fdf77973",
	"[xyz]*1/":                  "cc62001c2464bb34",
	"(?:ab)*?c/":                "311f6aefe50cbefc",
	"a??b/":                     "0e595a68f78a592d",
	"(a?)??b/":                  "912af17ac53eba9c",
	"(?:)/":                     "45e624367e6119b3",
	"(?:a*)*/":                  "f9e5c5231e7a8843",
	"(?:a?)*?b/":                "8c32a339cad7f3ec",
	"(?=a)*/":                   "45e624367e6119b3",
	"(a|b)*?c/":                 "573ff2a4b0a57c9d",
	"[^]/":                      "153013035f1ae44b",
	"[]/":                       "e3982b73bc953b3b",
	"\\d{3}-\\d{4}/":            "d724e06c79460a80",
	"[\\w-]+\\.(js|css)/":       "5205f6b2b4dee8ac",
	"(?i:a)b/":                  "34d220c315b2cf88",
	"(?-i:a)b/i":                "3da6d399f94734fa",
	"[\\p{L}--[a-z]]/v":         "4f90faea40552b0b",
	"[\\q{abc|d}x]/v":           "d1ded83c50394a41",
	"\\p{Lu}+/u":                "a6f144ce38f1b2bb",
	"(a)(?:b(c))*/":             "ffe9bb9eb03922f2",
	"(?:(a)|(b))+/":             "f843e0adfa5ceac9",
	"((a)|b)+/":                 "6f9a076f179397fe",
	"a(?=b)/":                   "bcf286be097c78ee",
	"a(?!b)/":                   "f7df1eaa71f0655b",
	"(?<=a)b/":                  "b3a9399d96adbee9",
	"(?<!a)b/":                  "eb39fb3ce6cbf061",
	"(?<=a+)b/":                 "b3a9399d96adbee9",
	"(?<=a*?)b/":                "e40245b2c0d870a3",
	"(?<=^|,)\\w/":              "a28a5053ce9d029a",
	"\\s+$/":                    "2a49df951c66bc1a",
	"\\s+$/m":                   "d226c6138db93467",
	"[^,]+/g":                   "a750b9211b469f9a",
	"(\\d+)\\s*(px|em)/":        "0bc6fae408d9a1a6",
	"^(?:\\+|-)?\\d+$/":         "afd7e39f14ba7c46",
	"\\$\\{(\\w+)\\}/g":         "e95353112c4c36ab",
}

func TestGolden(t *testing.T) {
	for _, pt := range diffPatterns {
		key := pt.p + "/" + pt.f
		want, ok := golden[key]
		if !ok {
			t.Errorf("%s: no golden hash", key)
			continue
		}
		re, err := regexp.Compile(toU16(pt.p), pt.f)
		if err != nil {
			if want != "error" {
				t.Errorf("%s: %v", key, err)
			}
			continue
		}
		h := sha256.New()
		for _, in := range diffInputs {
			u := toU16(in)
			for start := 0; start <= len(u); start++ {
				for _, sticky := range []bool{false, true} {
					fmt.Fprint(h, re.Match(u, start, sticky, nil), ";")
				}
			}
		}
		if got := fmt.Sprintf("%x", h.Sum(nil))[:16]; got != want {
			t.Errorf("%s: captures differ from the reference matcher", key)
		}
	}
}
