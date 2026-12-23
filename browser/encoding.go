package browser

// Character encodings of documents, classic scripts and URL queries, from
// the WHATWG Encoding standard ("get an encoding", BOM sniffing) and the
// HTML standard ("determining the character encoding": the encoding
// sniffing algorithm, the prescan, "change the encoding"; "fetch a classic
// script"; the URL standard's "percent-encode after encoding").
//
// Encodings are carried by their canonical names as the Encoding standard
// spells them ("UTF-8", "GBK", "windows-1252", "Shift_JIS", ...), which is
// what document.characterSet returns.

import (
	"bytes"
	"mime"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/html/charset"
	"golang.org/x/text/encoding/htmlindex"

	"github.com/adrianliechti/scout/html"
)

const encUTF8 = "UTF-8"

// encCanonical maps the lowercase names of x/net/html/charset (the
// Encoding standard's names, lowercased) to their canonical spelling.
var encCanonical = map[string]string{
	"utf-8": "UTF-8", "ibm866": "IBM866",
	"iso-8859-2": "ISO-8859-2", "iso-8859-3": "ISO-8859-3", "iso-8859-4": "ISO-8859-4",
	"iso-8859-5": "ISO-8859-5", "iso-8859-6": "ISO-8859-6", "iso-8859-7": "ISO-8859-7",
	"iso-8859-8": "ISO-8859-8", "iso-8859-8-i": "ISO-8859-8-I", "iso-8859-10": "ISO-8859-10",
	"iso-8859-13": "ISO-8859-13", "iso-8859-14": "ISO-8859-14", "iso-8859-15": "ISO-8859-15",
	"iso-8859-16": "ISO-8859-16", "koi8-r": "KOI8-R", "koi8-u": "KOI8-U",
	"macintosh": "macintosh", "windows-874": "windows-874",
	"windows-1250": "windows-1250", "windows-1251": "windows-1251", "windows-1252": "windows-1252",
	"windows-1253": "windows-1253", "windows-1254": "windows-1254", "windows-1255": "windows-1255",
	"windows-1256": "windows-1256", "windows-1257": "windows-1257", "windows-1258": "windows-1258",
	"x-mac-cyrillic": "x-mac-cyrillic", "gbk": "GBK", "gb18030": "gb18030", "big5": "Big5",
	"euc-jp": "EUC-JP", "iso-2022-jp": "ISO-2022-JP", "shift_jis": "Shift_JIS", "euc-kr": "EUC-KR",
	"replacement": "replacement", "utf-16be": "UTF-16BE", "utf-16le": "UTF-16LE",
	"x-user-defined": "x-user-defined",
}

// encGetEncoding is the Encoding standard's "get an encoding": the
// canonical name of the encoding a label names, or "" (failure).
func encGetEncoding(label string) string {
	label = strings.ToLower(strings.Trim(label, "\t\n\f\r "))
	switch label {
	case "utf-8", "utf8", "unicode-1-1-utf-8", "unicode11utf8", "unicode20utf8", "x-unicode20utf8":
		return encUTF8
	case "":
		return ""
	}
	if !encLabelChars(label) { // js_codec.go
		return ""
	}
	_, name := charset.Lookup(label)
	return encCanonical[name]
}

// encASCIICompatible reports whether ASCII bytes decode to themselves in
// the encoding (so ASCII-only input needs no decoding).
func encASCIICompatible(name string) bool {
	switch name {
	case "UTF-16LE", "UTF-16BE", "replacement", "ISO-2022-JP":
		return false
	}
	return true
}

// encBOM sniffs a byte order mark: the encoding it names and its length.
func encBOM(b []byte) (string, int) {
	switch {
	case len(b) >= 3 && b[0] == 0xEF && b[1] == 0xBB && b[2] == 0xBF:
		return encUTF8, 3
	case len(b) >= 2 && b[0] == 0xFE && b[1] == 0xFF:
		return "UTF-16BE", 2
	case len(b) >= 2 && b[0] == 0xFF && b[1] == 0xFE:
		return "UTF-16LE", 2
	}
	return "", 0
}

func encIsASCII(b []byte) bool {
	for _, c := range b {
		if c >= 0x80 {
			return false
		}
	}
	return true
}

// encDecode decodes b (its BOM already removed) from the named encoding
// to UTF-8, replacing errors with U+FFFD. Input that already reads the
// same (valid UTF-8, ASCII in an ASCII-compatible encoding) is returned
// as is.
func encDecode(name string, b []byte) []byte {
	if name == "" || name == encUTF8 {
		if utf8.Valid(b) {
			return b
		}
	} else if encASCIICompatible(name) && encIsASCII(b) {
		return b
	}
	d := newTextDecoder(strings.ToLower(name)) // js_codec.go
	if d == nil {
		return b
	}
	s, _ := d.decode(b, true, false)
	return []byte(s)
}

// encUTF8Decode is the Encoding standard's "UTF-8 decode": a leading BOM
// is dropped and invalid sequences become U+FFFD.
func encUTF8Decode(b []byte) string {
	if len(b) >= 3 && b[0] == 0xEF && b[1] == 0xBB && b[2] == 0xBF {
		b = b[3:]
	}
	return string(encDecode(encUTF8, b))
}

// encContentTypeCharset returns the charset parameter of a Content-Type
// value ("" if none), tolerating values mime.ParseMediaType rejects.
func encContentTypeCharset(ct string) string {
	if ct == "" || !strings.Contains(strings.ToLower(ct), "charset") {
		return ""
	}
	if _, params, err := mime.ParseMediaType(ct); err == nil {
		return params["charset"]
	}
	parts := strings.Split(ct, ";")
	for _, p := range parts[1:] {
		if k, v, ok := strings.Cut(p, "="); ok && strings.EqualFold(strings.TrimSpace(k), "charset") {
			return strings.Trim(strings.TrimSpace(v), `"'`)
		}
	}
	return ""
}

// ---------------------------------------------------------------------------
// HTML documents

// docDecoding is the outcome of decoding a document's bytes.
type docDecoding struct {
	body     []byte // UTF-8
	encoding string // canonical name
	// undeclared: no BOM, Content-Type charset or <meta> named the
	// encoding, so it was detected (or defaulted); a same-origin child
	// document inherits its container's encoding instead.
	undeclared bool
	raw        []byte // the original bytes when undeclared and not ASCII-only
}

// decodeHTMLDocument runs the encoding sniffing algorithm on an HTML
// document's bytes and decodes them: a BOM, else the Content-Type charset,
// else a <meta> found by the prescan of the first 1024 bytes, else one the
// tree builder would meet in the head ("change the encoding"), else
// detection: UTF-8 when the non-ASCII bytes are mostly valid UTF-8,
// windows-1252 otherwise.
func decodeHTMLDocument(raw []byte, contentType string) docDecoding {
	if enc, n := encBOM(raw); enc != "" {
		return docDecoding{body: encDecode(enc, raw[n:]), encoding: enc}
	}
	if enc := encGetEncoding(encContentTypeCharset(contentType)); enc != "" {
		return docDecoding{body: encDecode(enc, raw), encoding: enc}
	}
	if enc := encPrescan(raw); enc != "" {
		return docDecoding{body: encDecode(enc, raw), encoding: enc}
	}
	if enc := encHeadMeta(raw); enc != "" {
		return docDecoding{body: encDecode(enc, raw), encoding: enc}
	}
	enc := encDetect(raw)
	d := docDecoding{body: encDecode(enc, raw), encoding: enc, undeclared: true}
	if !encIsASCII(raw) {
		d.raw = raw
	}
	return d
}

// decodeXMLDocument decodes an XML document: a BOM, else the Content-Type
// charset, else the XML declaration's encoding, else UTF-8.
func decodeXMLDocument(raw []byte, contentType string) docDecoding {
	if enc, n := encBOM(raw); enc != "" {
		return docDecoding{body: encDecode(enc, raw[n:]), encoding: enc}
	}
	enc := encGetEncoding(encContentTypeCharset(contentType))
	if enc == "" {
		enc = encGetEncoding(encXMLDeclEncoding(raw))
		if enc == "UTF-16LE" || enc == "UTF-16BE" {
			enc = encUTF8 // the declaration was readable as ASCII
		}
	}
	if enc == "" {
		enc = encUTF8
	}
	return docDecoding{body: encDecode(enc, raw), encoding: enc}
}

// encXMLDeclEncoding returns the encoding pseudo-attribute of a leading
// XML declaration, or "".
func encXMLDeclEncoding(b []byte) string {
	if !bytes.HasPrefix(b, []byte("<?xml")) {
		return ""
	}
	end := bytes.Index(b, []byte("?>"))
	if end < 0 || end > 1024 {
		return ""
	}
	decl := string(b[5:end])
	i := strings.Index(decl, "encoding")
	if i < 0 {
		return ""
	}
	rest := strings.TrimLeft(decl[i+len("encoding"):], " \t\r\n")
	if !strings.HasPrefix(rest, "=") {
		return ""
	}
	rest = strings.TrimLeft(rest[1:], " \t\r\n")
	if rest == "" || (rest[0] != '"' && rest[0] != '\'') {
		return ""
	}
	if j := strings.IndexByte(rest[1:], rest[0]); j >= 0 {
		return rest[1 : 1+j]
	}
	return ""
}

// encDetect guesses the encoding of a document that declares none: UTF-8
// when its non-ASCII bytes form more valid UTF-8 sequences than invalid
// ones, else windows-1252 (the default for unknown and ASCII-only input).
func encDetect(b []byte) string {
	valid, invalid := 0, 0
	for i := 0; i < len(b); {
		if b[i] < 0x80 {
			i++
			continue
		}
		r, size := utf8.DecodeRune(b[i:])
		if r == utf8.RuneError && size <= 1 {
			invalid++
			i++
			continue
		}
		valid++
		i += size
	}
	if valid > invalid {
		return encUTF8
	}
	return "windows-1252"
}

// encMetaResult applies the prescan's and "change the encoding"'s fixups
// to an encoding a <meta> names: UTF-16 means UTF-8 (the page was readable
// as ASCII), x-user-defined means windows-1252.
func encMetaResult(enc string) string {
	switch enc {
	case "UTF-16LE", "UTF-16BE":
		return encUTF8
	case "x-user-defined":
		return "windows-1252"
	}
	return enc
}

// encFromMetaContent is "extracting a character encoding from a meta
// element" (the content attribute of <meta http-equiv=content-type>).
func encFromMetaContent(s string) string {
	pos := 0
	for {
		i := indexFold(s[pos:], "charset")
		if i < 0 {
			return ""
		}
		pos += i + len("charset")
		j := pos
		for j < len(s) && isEncWS(s[j]) {
			j++
		}
		if j >= len(s) || s[j] != '=' {
			pos = j
			continue
		}
		j++
		for j < len(s) && isEncWS(s[j]) {
			j++
		}
		if j >= len(s) {
			return ""
		}
		if q := s[j]; q == '"' || q == '\'' {
			k := strings.IndexByte(s[j+1:], q)
			if k < 0 {
				return ""
			}
			return encGetEncoding(s[j+1 : j+1+k])
		}
		k := j
		for k < len(s) && !isEncWS(s[k]) && s[k] != ';' {
			k++
		}
		return encGetEncoding(s[j:k])
	}
}

func isEncWS(c byte) bool { return c == '\t' || c == '\n' || c == '\f' || c == '\r' || c == ' ' }

// indexFold finds an ASCII case-insensitive match of the lowercase word in s.
func indexFold[T string | []byte](s T, word string) int {
	for i := 0; i+len(word) <= len(s); i++ {
		match := true
		for k := 0; k < len(word); k++ {
			c := s[i+k]
			if c >= 'A' && c <= 'Z' {
				c += 0x20
			}
			if c != word[k] {
				match = false
				break
			}
		}
		if match {
			return i
		}
	}
	return -1
}

// encPrescan is "prescan a byte stream to determine its encoding" over the
// first 1024 bytes: the encoding of the first <meta charset> or
// <meta http-equiv=content-type content=...> found, or "".
func encPrescan(b []byte) string {
	if len(b) > 1024 {
		b = b[:1024]
	}
	// UTF-16 XML declarations ("<?x" in UTF-16).
	if bytes.HasPrefix(b, []byte{0x3C, 0, 0x3F, 0, 0x78, 0}) {
		return "UTF-16LE"
	}
	if bytes.HasPrefix(b, []byte{0, 0x3C, 0, 0x3F, 0, 0x78}) {
		return "UTF-16BE"
	}
	n := len(b)
	for pos := 0; pos < n; pos++ {
		if b[pos] != '<' {
			continue
		}
		rest := b[pos:]
		switch {
		case bytes.HasPrefix(rest, []byte("<!--")):
			// Skip to the end of a "-->" (its dashes may be the opening ones).
			end := bytes.Index(b[pos+2:], []byte("-->"))
			if end < 0 {
				return ""
			}
			pos += 2 + end + 2
		case len(rest) > 5 && indexFold(rest[:5], "<meta") == 0 && (isEncWS(rest[5]) || rest[5] == '/'):
			p := pos + 6
			var seen []string
			gotPragma := false
			needPragma := -1       // -1: null, 0: false, 1: true
			cs, csSet := "", false // csSet: not null ("" is failure)
			for {
				name, value, next, ok := encPrescanAttr(b, p)
				p = next
				if !ok {
					break
				}
				dup := false
				for _, s := range seen {
					if s == name {
						dup = true
					}
				}
				if dup {
					continue
				}
				seen = append(seen, name)
				switch name {
				case "http-equiv":
					if value == "content-type" {
						gotPragma = true
					}
				case "content":
					if e := encFromMetaContent(value); e != "" && !csSet {
						cs, csSet, needPragma = e, true, 1
					}
				case "charset":
					cs, csSet, needPragma = encGetEncoding(value), true, 0
				}
			}
			if p >= n {
				return "" // the end of the prescanned bytes
			}
			if needPragma == -1 || (needPragma == 1 && !gotPragma) || cs == "" {
				pos = p - 1
				continue
			}
			return encMetaResult(cs)
		case len(rest) > 1 && isASCIIAlphaByte(rest[1]), len(rest) > 2 && rest[1] == '/' && isASCIIAlphaByte(rest[2]):
			p := pos + 1
			for p < n && !isEncWS(b[p]) && b[p] != '>' {
				p++
			}
			for {
				_, _, next, ok := encPrescanAttr(b, p)
				p = next
				if !ok {
					break
				}
			}
			if p >= n {
				return ""
			}
			pos = p - 1
		case bytes.HasPrefix(rest, []byte("<!")), bytes.HasPrefix(rest, []byte("</")), bytes.HasPrefix(rest, []byte("<?")):
			end := bytes.IndexByte(b[pos+1:], '>')
			if end < 0 {
				return ""
			}
			pos += 1 + end
		}
	}
	return ""
}

func isASCIIAlphaByte(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }

// encPrescanAttr is the prescan's "get an attribute" starting at p: the
// (lowercased) name and value, the position after it, and whether there
// was one. Running off the end of b yields ok=false with next=len(b).
func encPrescanAttr(b []byte, p int) (name, value string, next int, ok bool) {
	n := len(b)
	lower := func(c byte) byte {
		if c >= 'A' && c <= 'Z' {
			return c + 0x20
		}
		return c
	}
	for p < n && (isEncWS(b[p]) || b[p] == '/') {
		p++
	}
	if p >= n || b[p] == '>' {
		return "", "", p, false
	}
	var nm, val []byte
	// Name.
	for {
		if p >= n {
			return "", "", n, false
		}
		c := b[p]
		if c == '=' && len(nm) > 0 {
			p++
			goto value
		}
		if isEncWS(c) {
			break
		}
		if c == '/' || c == '>' {
			return string(nm), "", p, true
		}
		nm = append(nm, lower(c))
		p++
	}
	// Spaces before a possible "=".
	for p < n && isEncWS(b[p]) {
		p++
	}
	if p >= n {
		return "", "", n, false
	}
	if b[p] != '=' {
		return string(nm), "", p, true
	}
	p++
value:
	for p < n && isEncWS(b[p]) {
		p++
	}
	if p >= n {
		return "", "", n, false
	}
	switch c := b[p]; c {
	case '"', '\'':
		p++
		for {
			if p >= n {
				return "", "", n, false
			}
			if b[p] == c {
				return string(nm), string(val), p + 1, true
			}
			val = append(val, lower(b[p]))
			p++
		}
	case '>':
		return string(nm), "", p, true
	default:
		val = append(val, lower(c))
		p++
	}
	for {
		if p >= n {
			return "", "", n, false
		}
		c := b[p]
		if isEncWS(c) || c == '>' {
			return string(nm), string(val), p, true
		}
		val = append(val, lower(c))
		p++
	}
}

// encHeadTags are the start tags the tree builder keeps in (or before) the
// head; any other content starts the body.
var encHeadTags = map[string]bool{
	"html": true, "head": true, "meta": true, "link": true, "base": true, "basefont": true,
	"bgsound": true, "title": true, "style": true, "script": true, "noscript": true,
	"template": true, "noframes": true,
}

// encHeadMeta finds the encoding the first <meta> in the document's head
// declares, as the tree builder meets it ("change the encoding" while the
// confidence is tentative), for declarations the prescan missed (past the
// first 1024 bytes). It tokenizes the raw bytes, which is sound since
// every tentative encoding is ASCII-compatible.
func encHeadMeta(raw []byte) string {
	if indexFold(raw, "<meta") < 0 {
		return ""
	}
	z := html.NewTokenizer(bytes.NewReader(raw))
	rawText := false // the text token is a raw text element's content
	for {
		tt := z.Next()
		switch tt {
		case html.ErrorToken:
			return ""
		case html.TextToken:
			if rawText {
				rawText = false
				continue
			}
			if len(bytes.Trim(z.Text(), "\t\n\f\r ")) > 0 {
				return ""
			}
		case html.EndTagToken:
			rawText = false
			name, _ := z.TagName()
			if string(name) == "head" || string(name) == "body" || string(name) == "html" {
				return ""
			}
		case html.StartTagToken, html.SelfClosingTagToken:
			name, hasAttr := z.TagName()
			tag := string(name)
			if !encHeadTags[tag] {
				return ""
			}
			rawText = tt == html.StartTagToken && (tag == "script" || tag == "style" || tag == "title" || tag == "noscript" || tag == "noframes")
			if tag != "meta" || !hasAttr {
				continue
			}
			var cs, equiv, content string
			hasCharset, hasEquiv, hasContent := false, false, false
			for more := true; more; {
				var k, v []byte
				k, v, more = z.TagAttr()
				switch string(k) {
				case "charset":
					if !hasCharset {
						cs, hasCharset = string(v), true
					}
				case "http-equiv":
					if !hasEquiv {
						equiv, hasEquiv = string(v), true
					}
				case "content":
					if !hasContent {
						content, hasContent = string(v), true
					}
				}
			}
			if hasCharset {
				if e := encGetEncoding(cs); e != "" {
					return encMetaResult(e)
				}
			}
			if strings.EqualFold(strings.TrimSpace(equiv), "content-type") && hasContent {
				if e := encFromMetaContent(content); e != "" {
					return encMetaResult(e)
				}
			}
		}
	}
}

// inheritEncoding applies the encoding sniffing algorithm's step for child
// documents: one that declares no encoding takes its container document's
// encoding (instead of detection) when they are same origin and that
// encoding isn't UTF-16.
func (f *frame) inheritEncoding(res *fetchedDocument) {
	if !res.undeclared || f.parent == nil || f.owner == nil || f.owner.disposed || res.url == nil {
		return
	}
	pe := f.owner.charsetName()
	if pe == res.encoding || !encASCIICompatible(pe) {
		return
	}
	if o := urlOrigin(res.url); o == "null" || o != f.owner.origin() {
		return
	}
	if res.raw != nil {
		res.body = encDecode(pe, res.raw)
	}
	res.encoding = pe
}

// charsetName is the document's character encoding (canonical name).
func (c *Context) charsetName() string {
	if c.charset == "" {
		return encUTF8
	}
	return c.charset
}

// documentCharset is document.characterSet for d (documents created by
// script are UTF-8).
func (c *Context) documentCharset(d *html.Node) string {
	if d == c.doc {
		return c.charsetName()
	}
	return encUTF8
}

// ---------------------------------------------------------------------------
// Classic scripts

// setBody records a fetched script's body: its UTF-8 decoding in src (what
// module scripts use), and what a classic script needs to decode it
// otherwise.
func (f *scriptFetch) setBody(b []byte, contentType string) {
	f.text = scriptTexts.share(encUTF8Decode(b))
	f.src = f.text.s
	f.ctype = contentType
	if !encIsASCII(b) {
		f.raw = b
	}
}

// scriptEncoding is the fallback encoding a classic script element fetches
// with: its charset attribute's encoding, else its document's.
func (c *Context) scriptEncoding(n *html.Node) string {
	if v, ok := getAttr(n, "charset"); ok {
		if e := encGetEncoding(v); e != "" {
			return e
		}
	}
	return c.charsetName()
}

// externalScriptText is the source text of an external script: module
// scripts are UTF-8; a classic script decodes by its BOM, else its
// Content-Type charset, else the element's fallback encoding.
func (c *Context) externalScriptText(r *scriptRun) string {
	f := r.fetch
	if r.kind != scriptClassic {
		return f.src
	}
	if f.raw != nil {
		if enc, n := encBOM(f.raw); enc != "" {
			if enc == encUTF8 {
				return f.src
			}
			return string(encDecode(enc, f.raw[n:]))
		}
	}
	enc := encGetEncoding(encContentTypeCharset(f.ctype))
	if enc == "" {
		enc = r.encoding
		if enc == "" {
			enc = c.scriptEncoding(r.n)
		}
	}
	if enc == encUTF8 {
		return f.src
	}
	if f.raw == nil {
		if encASCIICompatible(enc) {
			return f.src // ASCII-only
		}
		return string(encDecode(enc, []byte(f.src)))
	}
	return string(encDecode(enc, f.raw))
}

// ---------------------------------------------------------------------------
// URL queries

// encPctEncodeQuery is the URL standard's "percent-encode after encoding"
// of a query with a legacy encoding: unmappable code points become
// percent-encoded numeric character references (%26%23NNN%3B).
func encPctEncodeQuery(s, name string, set func(byte) bool) string {
	e, err := htmlindex.Get(strings.ToLower(name))
	if err != nil {
		return pctEncodeString(s, set)
	}
	var sb strings.Builder
	emit := func(b []byte) {
		for _, c := range b {
			if set(c) {
				sb.WriteByte('%')
				sb.WriteByte(upperHex[c>>4])
				sb.WriteByte(upperHex[c&15])
			} else {
				sb.WriteByte(c)
			}
		}
	}
	if out, err := e.NewEncoder().String(s); err == nil {
		emit([]byte(out))
		return sb.String()
	}
	// Some code point can't be encoded: encode the runs between them.
	runStart := 0
	flush := func(end int) {
		if end > runStart {
			out, err := e.NewEncoder().String(s[runStart:end])
			if err != nil {
				out = s[runStart:end] // unreachable: each rune encoded alone
			}
			emit([]byte(out))
		}
	}
	for i, r := range s {
		if _, err := e.NewEncoder().String(string(r)); err == nil {
			continue
		}
		flush(i)
		sb.WriteString("%26%23" + strconv.Itoa(int(r)) + "%3B")
		_, size := utf8.DecodeRuneInString(s[i:]) // (U+FFFD is 3 bytes, invalid UTF-8 1)
		runStart = i + size
	}
	flush(len(s))
	return sb.String()
}

// encEncodeNCR encodes s in a (legacy) encoding, code points it cannot
// encode as decimal numeric character references (&#NNN;), as form
// submission does.
func encEncodeNCR(s, name string) []byte {
	if name == "" || name == encUTF8 {
		return []byte(s)
	}
	e, err := htmlindex.Get(strings.ToLower(name))
	if err != nil {
		return []byte(s)
	}
	if out, err := e.NewEncoder().String(s); err == nil {
		return []byte(out)
	}
	var b []byte
	for _, r := range s {
		if out, err := e.NewEncoder().String(string(r)); err == nil {
			b = append(b, out...)
		} else {
			b = append(b, "&#"+strconv.Itoa(int(r))+";"...)
		}
	}
	return b
}

// urlEncoding is the document's encoding as URL parsing uses it for
// queries ("get an output encoding"), "" for UTF-8.
func (c *Context) urlEncoding() string {
	switch c.charset {
	case "", encUTF8, "UTF-16LE", "UTF-16BE", "replacement":
		return ""
	}
	return c.charset
}
