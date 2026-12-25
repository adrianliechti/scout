package browser

import (
	"strings"
	"testing"
)

func TestEncGetEncoding(t *testing.T) {
	for label, want := range map[string]string{
		"utf-8": "UTF-8", " UTF8\n": "UTF-8", "unicode-1-1-utf-8": "UTF-8",
		"gb2312": "GBK", "GBK": "GBK", "x-gbk": "GBK", "gb18030": "gb18030",
		"latin1": "windows-1252", "ISO-8859-1": "windows-1252", "ascii": "windows-1252",
		"unicode": "UTF-16LE", "utf-16": "UTF-16LE", "utf-16be": "UTF-16BE",
		"shift_jis": "Shift_JIS", "sjis": "Shift_JIS", "euc-jp": "EUC-JP", "big5": "Big5",
		"iso-8859-8-i": "ISO-8859-8-I", "koi8-r": "KOI8-R", "windows-1251": "windows-1251",
		"iso-2022-kr": "replacement", "x-user-defined": "x-user-defined",
		"": "", "bogus": "", "utf-7": "", "utf-8\u00a0": "",
	} {
		if got := encGetEncoding(label); got != want {
			t.Errorf("encGetEncoding(%q) = %q, want %q", label, got, want)
		}
	}
}

func TestEncPrescan(t *testing.T) {
	for in, want := range map[string]string{
		`<meta charset="gbk">`:                                                          "GBK",
		`<META CHARSET=Shift_JIS>`:                                                      "Shift_JIS",
		`<meta charset='iso-8859-1'/>`:                                                  "windows-1252",
		`<html><head><meta charset=utf-16></head>`:                                      "UTF-8", // UTF-16 labels mean UTF-8
		`<meta charset="x-user-defined">`:                                               "windows-1252",
		`<meta http-equiv=Content-Type content="text/html; charset=unicode">`:           "UTF-8",
		`<meta content="text/html; charset=koi8-r" http-equiv="content-type">`:          "KOI8-R",
		`<meta content="text/html; charset=koi8-r">`:                                    "", // no pragma
		`<meta http-equiv="content-type" content="text/html; charset = 'big5'">`:        "Big5",
		`<meta charset="bogus"><meta charset="gbk">`:                                    "GBK",
		`<!-- <meta charset="gbk"> --><p>`:                                              "",
		`<!--><meta charset="gbk">`:                                                     "GBK",
		`<p title="<meta charset=gbk>">`:                                                "",
		`<meta name=x charset=gbk charset=big5>`:                                        "GBK", // the first of duplicates
		`<meta charset=bogus content="text/html; charset=gbk" http-equiv=content-type>`: "",
		`<metal charset=gbk>`:                                                           "",
		`<meta charset="gbk`:                                                            "", // runs off the end
		`<html><body>no meta`:                                                           "",
		"\x3C\x00\x3F\x00\x78\x00":                                                      "UTF-16LE",
	} {
		if got := encPrescan([]byte(in)); got != want {
			t.Errorf("encPrescan(%q) = %q, want %q", in, got, want)
		}
	}
	late := "<head><script>" + strings.Repeat("x", 1100) + "</script><meta charset=gbk>"
	if got := encPrescan([]byte(late)); got != "" {
		t.Errorf("prescan past 1024 bytes = %q", got)
	}
}

func TestEncFromMetaContent(t *testing.T) {
	for in, want := range map[string]string{
		"text/html; charset=gbk":           "GBK",
		"text/html;charset=\"big5\"":       "Big5",
		"text/html; CHARSET = euc-kr ;x":   "EUC-KR",
		"text/html; charsetx; charset=gbk": "GBK",
		"text/html; charset=\"gbk":         "",
		"text/html":                        "",
	} {
		if got := encFromMetaContent(in); got != want {
			t.Errorf("encFromMetaContent(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestEncHeadMeta(t *testing.T) {
	pad := "<script>// " + strings.Repeat("x", 1100) + "\n</script>"
	for in, want := range map[string]string{
		"<html><head>" + pad + `<meta http-equiv="Content-Type" content="text/html; charset=windows-1251"><title>x</title></head>`: "windows-1251",
		"<head>" + pad + `<meta charset=gbk>`:                                "GBK",
		"<head>" + pad + `<meta charset=utf-16>`:                             "UTF-8",
		"<head>" + pad + `</head><body><meta charset=gbk>`:                   "",
		"<head>" + pad + `<p>text</p><meta charset=gbk>`:                     "",
		"<head><script>document.write('<meta charset=gbk>')</script></head>": "",
		"<head><title><meta charset=gbk></title>":                            "",
		"no meta at all": "",
	} {
		if got := encHeadMeta([]byte(in)); got != want {
			t.Errorf("encHeadMeta(%.60q...) = %q, want %q", in, got, want)
		}
	}
}

func TestEncDetect(t *testing.T) {
	for in, want := range map[string]string{
		"plain ascii":                           "windows-1252",
		"caf\xC3\xA9 r\xC3\xA9sum\xC3\xA9":      "UTF-8",
		"caf\xC3\xA9 r\xC3\xA9sum\xC3\xA9 \xE9": "UTF-8", // mostly valid
		"Caf\xE9 na\xEFve":                      "windows-1252",
		"\xD6\xD0\xCE\xC4":                      "windows-1252",
	} {
		if got := encDetect([]byte(in)); got != want {
			t.Errorf("encDetect(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestDecodeHTMLDocument(t *testing.T) {
	type tc struct {
		body, ct         string
		wantEnc, wantSub string
		undeclared       bool
	}
	for _, c := range []tc{
		{"\xEF\xBB\xBF<p>\xE4\xB8\xAD</p>", "text/html; charset=GB2312", "UTF-8", "<p>中</p>", false},
		{"\xFF\xFE<\x00p\x00>\x00\x2D\x4E", "text/html", "UTF-16LE", "<p>中", false},
		{"<p>\xD6\xD0\xCE\xC4</p>", "text/html; charset=GB2312", "GBK", "中文", false},
		{"<meta charset=shift_jis><p>\x93\xFA\x96\x7B\x8C\xEA", "text/html", "Shift_JIS", "日本語", false},
		{"<meta charset=iso-8859-1><p>Caf\xE9", "text/html", "windows-1252", "Café", false},
		{"<p>Caf\xE9", "text/html", "windows-1252", "Café", true},
		{"<p>caf\xC3\xA9 r\xC3\xA9 \xE9", "text/html", "UTF-8", "café ré \uFFFD", true},
		{"<p>ascii", "", "windows-1252", "<p>ascii", true},
		{"<head><script>" + strings.Repeat("x", 1100) + "</script><meta charset=windows-1251><p>\xCF\xF0", "", "windows-1251", "Пр", false},
	} {
		d := decodeHTMLDocument([]byte(c.body), c.ct)
		if d.encoding != c.wantEnc || !strings.Contains(string(d.body), c.wantSub) || d.undeclared != c.undeclared {
			t.Errorf("decodeHTMLDocument(%.40q, %q) = %q %v %.60q, want %q %v containing %q",
				c.body, c.ct, d.encoding, d.undeclared, d.body, c.wantEnc, c.undeclared, c.wantSub)
		}
		if strings.HasPrefix(string(d.body), "\uFEFF") {
			t.Errorf("decodeHTMLDocument(%.40q): the BOM is content", c.body)
		}
	}
	// The undeclared same-origin case: no detection, the inherited
	// encoding decodes (each bad byte is its own U+FFFD).
	if got := string(encDecode("UTF-8", []byte("\xD6\xD0\xCE\xC4"))); got != "\uFFFD\uFFFD\uFFFD\uFFFD" {
		t.Errorf("UTF-8 decode = %q", got)
	}
}

func TestDecodeXMLDocument(t *testing.T) {
	d := decodeXMLDocument([]byte(`<?xml version="1.0" encoding="ISO-8859-1"?><p>caf`+"\xE9</p>"), "application/xhtml+xml")
	if d.encoding != "windows-1252" || !strings.Contains(string(d.body), "café") {
		t.Errorf("decodeXMLDocument = %q %q", d.encoding, d.body)
	}
	d = decodeXMLDocument([]byte(`<p>x</p>`), "application/xhtml+xml")
	if d.encoding != "UTF-8" {
		t.Errorf("decodeXMLDocument default = %q", d.encoding)
	}
}

func TestEncPctEncodeQuery(t *testing.T) {
	for _, c := range []struct{ in, enc, want string }{
		{"q=中", "GBK", "q=%D6%D0"},
		{"q=\u3D34", "GBK", "q=%26%2315668%3B"},
		{"q=中\u3D34x", "GBK", "q=%D6%D0%26%2315668%3Bx"},
		{"q=café x", "windows-1252", "q=caf%E9%20x"},
		{"q=\u20AC", "windows-1252", "q=%80"},
		{"q=\u4E2D!", "windows-1252", "q=%26%2320013%3B!"},
		{"q=\U0001F600", "Shift_JIS", "q=%26%23128512%3B"},
		{"a b'", "GBK", "a%20b%27"},
	} {
		if got := encPctEncodeQuery(c.in, c.enc, inSpecialQuerySet); got != c.want {
			t.Errorf("encPctEncodeQuery(%q, %s) = %q, want %q", c.in, c.enc, got, c.want)
		}
	}
	u, err := whatwgParseEnc("http://example.com/p中?q=中#中", nil, "GBK")
	if err != nil || u.String() != "http://example.com/p%E4%B8%AD?q=%D6%D0#%E4%B8%AD" {
		t.Errorf("whatwgParseEnc = %v %v", u, err)
	}
	u, _ = whatwgParseEnc("ws://example.com/?q=中", nil, "GBK")
	if u.String() != "ws://example.com/?q=%E4%B8%AD" {
		t.Errorf("ws query = %v", u)
	}
}

func TestExternalScriptText(t *testing.T) {
	c := &Context{docState: &docState{}}
	run := func(body, ct, fallback string, kind scriptKind) string {
		f := &scriptFetch{}
		f.setBody([]byte(body), ct)
		return c.externalScriptText(&scriptRun{kind: kind, fetch: f, encoding: fallback})
	}
	for _, x := range []struct {
		body, ct, fallback string
		kind               scriptKind
		want               string
	}{
		{"x='caf\xE9'", "text/javascript; charset=iso-8859-1", "UTF-8", scriptClassic, "x='café'"},
		{"\xEF\xBB\xBFx='caf\xC3\xA9'", "text/javascript; charset=iso-8859-1", "UTF-8", scriptClassic, "x='café'"},
		{"x='caf\xE9'", "text/javascript", "windows-1252", scriptClassic, "x='café'"},
		{"x='caf\xE9'", "text/javascript", "UTF-8", scriptClassic, "x='caf\uFFFD'"},
		{"x='caf\xE9'", "text/javascript", "windows-1252", scriptModule, "x='caf\uFFFD'"},
		{"x='caf\xE9'", "text/javascript; charset=bogus", "windows-1252", scriptClassic, "x='café'"},
		{"x=1", "text/javascript", "windows-1252", scriptClassic, "x=1"},
	} {
		if got := run(x.body, x.ct, x.fallback, x.kind); got != x.want {
			t.Errorf("externalScriptText(%q, %q, %q) = %q, want %q", x.body, x.ct, x.fallback, got, x.want)
		}
	}
}

func TestDecodeUTF8Chunks(t *testing.T) {
	const text = "body{font-family:'Grüße🙂'}"
	for i := 0; i <= len(text); i++ {
		d := newTextDecoder("utf-8")
		a, ok := d.decode([]byte(text[:i]), false, true)
		b, end := d.decode([]byte(text[i:]), true, true)
		if !ok || !end || a+b != text {
			t.Fatalf("split at %d: %q + %q", i, a, b)
		}
	}
	d := newTextDecoder("utf-8")
	d.decode([]byte{0xe2}, false, true)
	if _, ok := d.decode([]byte("a"), true, true); ok {
		t.Fatal("incomplete sequence followed by ASCII")
	}
}

func BenchmarkDecodeCSS(b *testing.B) {
	input := []byte(strings.Repeat(".card{color:#456;padding:1rem}/*é*/", 30000))
	b.SetBytes(int64(len(input)))
	b.ReportAllocs()
	for b.Loop() {
		if len(cssDecodeSheet(input, "text/css")) != len(input) {
			b.Fatal()
		}
	}
}

func TestLegacyOutputEncoding(t *testing.T) {
	for _, test := range []struct{ enc, text, encoded string }{
		{"EUC-JP", "¥‾−ｶ丂", "\\~\xa1\xdd\x8e\xb6&#19970;"},
		{"Shift_JIS", "¥‾−ｶ\u0080劜甁", "\\~\x81\x7c\xb6\x80\xfa\x85\xfb\x6e"},
		{"Shift_JIS", "\ue000", "&#57344;"},
		{"ISO-2022-JP", "¥x‾", "\x1b(J\\x~\x1b(B"},
		{"ISO-2022-JP", "¥\\‾~", "\x1b(J\\\x1b(B\\\x1b(J~\x1b(B~"},
		{"ISO-2022-JP", "あい😀う", "\x1b$B$\"$$\x1b(B&#128512;\x1b$B$&\x1b(B"},
		{"ISO-2022-JP", "ｶﾞ", "\x1b$B%+!+\x1b(B"},
		{"ISO-2022-JP", "\x0e\x0f\x1b", "&#65533;&#65533;&#65533;"},
		{"Big5", "港十卅", "\xb4\xe4\xa4\x51\xa4\xca"},
		{"Big5", "\u9ea6", "&#40614;"},
		{"EUC-KR", "한글", "\xc7\xd1\xb1\xdb"},
		{"windows-1252", "①é😀", "&#9312;\xe9&#128512;"},
		{"windows-1252", strings.Repeat("é", 550) + "😀€", strings.Repeat("\xe9", 550) + "&#128512;\x80"},
	} {
		if got := string(encEncodeNCR(test.text, test.enc)); got != test.encoded {
			t.Errorf("%s %q encoded to %q, want %q", test.enc, test.text, got, test.encoded)
		}
	}
	// A bare & is legal in the query, but never at the start of a
	// synthesized reference.
	if got := encPctEncodeQuery("x=港&y=麦", "Big5", inSpecialQuerySet); got != "x=%B4%E4&y=%26%2340614%3B" {
		t.Errorf("Big5 query = %q", got)
	}
}

func BenchmarkLegacyQuery(b *testing.B) {
	const query = "q=新しいカメラ&city=東京&currency=¥&label=限定版😀"
	for _, name := range []string{"EUC-JP", "Shift_JIS", "ISO-2022-JP", "Big5", "EUC-KR", "windows-1252"} {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				encPctEncodeQuery(query, name, inSpecialQuerySet)
			}
		})
	}
}

func TestTextDocumentEncoding(t *testing.T) {
	site := &policySite{pages: map[string]string{
		"test.example/plain": "Content-Type: text/plain;charset=windows-1252\n\n\n\x80 <script>document.title='oops'</script> &amp;",
		"test.example/bom":   "Content-Type: text/plain;charset=windows-1252\n\n\xff\xfe<\x00i\x00>\x00",
		"test.example/meta":  "Content-Type: text/plain\n\n<meta charset=windows-1252>€",
	}}
	p, _ := policyPage(t, site, Options{}, "http://test.example/plain")
	const text = "document.characterSet+' '+document.inputEncoding+' '+document.querySelector('pre').textContent"
	expect(t, p, text, "windows-1252 windows-1252 \n€ <script>document.title='oops'</script> &amp;")
	expect(t, p, "document.querySelectorAll('script').length + ' ' + document.compatMode", "0 CSS1Compat")
	policyLoad(t, p, "http://test.example/bom")
	expect(t, p, text, "UTF-16LE UTF-16LE <i>")
	policyLoad(t, p, "http://test.example/meta")
	expect(t, p, text, "UTF-8 UTF-8 <meta charset=windows-1252>€")
}
