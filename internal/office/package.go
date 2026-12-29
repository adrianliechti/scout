// Package office reads Office Open XML documents (ECMA-376): Word, Excel
// and PowerPoint files. It turns them into HTML and SVG elements for
// Scout's own layout: text stays text, tables stay tables, and nothing in
// a file becomes markup, a style sheet or a script.
package office

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"io"
	"path"
	"strconv"
	"strings"
)

var (
	ErrFormat    = errors.New("office: not a document")
	ErrEncrypted = errors.New("office: encrypted document")
	ErrLegacy    = errors.New("office: binary Office 97 document")
	ErrLimit     = errors.New("office: document too large")
)

// A small file can expand enormously. These bound what a document can
// make the reader hold.
const (
	maxPart  = 192 << 20 // bytes of a part
	maxTotal = 512 << 20 // bytes of all parts read
	maxElems = 6_000_000 // elements of all parts read
	maxDepth = 200
	maxParts = 20_000
)

// Kind is what a document is.
type Kind uint8

const (
	Word Kind = iota + 1
	Excel
	PowerPoint
)

type rel struct {
	typ, target string
	external    bool
}

type pack struct {
	ctx   context.Context
	files map[string]*zip.File
	types map[string]string // content types by extension (".png") and part
	rels  map[string]map[string]rel
	left  int64 // of maxTotal
	elems int   // of maxElems
	err   error // a limit that was reached
}

var ole = []byte{0xd0, 0xcf, 0x11, 0xe0, 0xa1, 0xb1, 0x1a, 0xe1}

// utf16 is an ASCII name as an OLE directory has it.
func utf16(s string) []byte {
	var b []byte
	for i := range len(s) {
		b = append(b, s[i], 0)
	}
	return b
}

func openPack(ctx context.Context, r io.ReaderAt, size int64) (*pack, error) {
	var head [8]byte
	if n, err := r.ReadAt(head[:], 0); n < len(head) && err != nil && err != io.EOF {
		return nil, err
	}
	if bytes.Equal(head[:], ole) {
		// Encrypted packages are in the container of the old formats.
		b, _ := io.ReadAll(io.NewSectionReader(r, 0, min(size, 8<<20)))
		if bytes.Contains(b, utf16("EncryptedPackage")) {
			return nil, ErrEncrypted
		}
		return nil, ErrLegacy
	}
	z, err := zip.NewReader(r, size)
	if err != nil {
		return nil, ErrFormat
	}
	if len(z.File) > maxParts {
		return nil, ErrLimit
	}
	p := &pack{ctx: ctx, files: make(map[string]*zip.File, len(z.File)), types: map[string]string{}, rels: map[string]map[string]rel{}, left: maxTotal}
	for _, f := range z.File {
		name := strings.ToLower(strings.TrimPrefix(strings.ReplaceAll(f.Name, "\\", "/"), "/"))
		if _, ok := p.files[name]; !ok {
			p.files[name] = f
		}
	}
	types := p.xml("[Content_Types].xml")
	if types == nil {
		return nil, p.fail()
	}
	for _, e := range types.kids {
		switch e.name {
		case "Default":
			p.types["."+strings.ToLower(e.attr("Extension"))] = strings.ToLower(e.attr("ContentType"))
		case "Override":
			p.types[strings.ToLower(strings.TrimPrefix(e.attr("PartName"), "/"))] = strings.ToLower(e.attr("ContentType"))
		}
	}
	return p, nil
}

func (p *pack) fail() error {
	if p.err != nil {
		return p.err
	}
	if err := p.ctx.Err(); err != nil {
		return err
	}
	return ErrFormat
}

func (p *pack) contentType(part string) string {
	part = strings.ToLower(part)
	if t := p.types[part]; t != "" {
		return t
	}
	return p.types[path.Ext(part)]
}

func (p *pack) has(part string) bool { return p.files[strings.ToLower(part)] != nil }

// open returns the contents of a part, nil when it has none.
func (p *pack) open(part string) io.ReadCloser {
	f := p.files[strings.ToLower(part)]
	if f == nil || p.err != nil {
		return nil
	}
	r, err := f.Open()
	if err != nil {
		return nil
	}
	return struct {
		io.Reader
		io.Closer
	}{&partReader{p: p, r: r, left: maxPart}, r}
}

type partReader struct {
	p    *pack
	r    io.Reader
	left int64
}

func (r *partReader) Read(b []byte) (int, error) {
	if err := r.p.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := r.r.Read(b)
	r.left -= int64(n)
	r.p.left -= int64(n)
	if r.left < 0 || r.p.left < 0 {
		r.p.err = ErrLimit
		return 0, ErrLimit
	}
	return n, err
}

func (p *pack) bytes(part string) []byte {
	r := p.open(part)
	if r == nil {
		return nil
	}
	defer r.Close()
	b, err := io.ReadAll(r)
	if err != nil {
		return nil
	}
	return b
}

// relations returns the relationships of a part, "" for the package's.
func (p *pack) relations(part string) map[string]rel {
	if m, ok := p.rels[part]; ok {
		return m
	}
	m := map[string]rel{}
	p.rels[part] = m
	dir, base := path.Split(part)
	x := p.xml(dir + "_rels/" + base + ".rels")
	if x == nil {
		return m
	}
	for _, e := range x.list("Relationship") {
		t := e.attr("Target")
		r := rel{typ: path.Base(e.attr("Type")), target: t, external: e.attr("TargetMode") == "External"}
		if !r.external {
			if strings.HasPrefix(t, "/") {
				r.target = t[1:]
			} else {
				r.target = path.Join(dir, t)
			}
		}
		m[e.attr("Id")] = r
	}
	return m
}

// related returns the first part of a kind another one refers to.
func (p *pack) related(part, typ string) string {
	best, id := "", ""
	for k, r := range p.relations(part) {
		if r.typ == typ && !r.external && (id == "" || k < id) {
			best, id = r.target, k
		}
	}
	return best
}

// elem is an XML element. Names have no prefix, but for those of math
// ("m:r") and the attributes that name a relationship ("r:id").
type elem struct {
	name  string
	attrs []attr
	kids  []*elem
	text  string
}

type attr struct{ name, val string }

func localName(n xml.Name) string {
	if strings.HasSuffix(n.Space, "/math") {
		return "m:" + n.Local
	}
	return n.Local
}

func newElem(t xml.StartElement) *elem {
	e := &elem{name: localName(t.Name)}
	if len(t.Attr) > 0 {
		e.attrs = make([]attr, 0, len(t.Attr))
	}
	for _, a := range t.Attr {
		if a.Name.Space == "xmlns" || a.Name.Local == "xmlns" {
			continue
		}
		n := a.Name.Local
		if strings.HasSuffix(a.Name.Space, "/relationships") {
			n = "r:" + n
		}
		e.attrs = append(e.attrs, attr{n, a.Value})
	}
	return e
}

func (p *pack) decoder(r io.Reader) *xml.Decoder {
	d := xml.NewDecoder(r)
	d.Strict = false
	d.CharsetReader = func(_ string, r io.Reader) (io.Reader, error) { return r, nil }
	return d
}

// xml reads a part, nil when it is missing or damaged.
func (p *pack) xml(part string) *elem {
	r := p.open(part)
	if r == nil {
		return nil
	}
	defer r.Close()
	d := p.decoder(r)
	for {
		t, err := d.Token()
		if err != nil {
			return nil
		}
		if s, ok := t.(xml.StartElement); ok {
			e, err := p.tree(d, s, 0)
			if err != nil && p.err != nil {
				return nil
			}
			return e // (as far as it goes, when the rest is damaged)
		}
	}
}

// understood are the namespaces a mc:Choice may need, by their usual
// prefixes.
var understood = map[string]bool{"wps": true, "wpg": true, "wpc": true, "w14": true, "w15": true, "wp14": true, "a14": true, "p14": true, "x14": true, "x14ac": true, "c14": true, "a16": true, "p15": true, "v": true, "sle15": true}

// tree reads the element that s starts.
func (p *pack) tree(d *xml.Decoder, s xml.StartElement, depth int) (*elem, error) {
	e := newElem(s)
	if p.elems++; p.elems > maxElems || depth > maxDepth {
		p.err = ErrLimit
		return e, ErrLimit
	}
	for {
		t, err := d.Token()
		if err != nil {
			return e, err
		}
		switch t := t.(type) {
		case xml.StartElement:
			k, err := p.tree(d, t, depth+1)
			if k.name == "AlternateContent" {
				e.kids = append(e.kids, k.chosen()...)
			} else {
				e.kids = append(e.kids, k)
			}
			if err != nil {
				return e, err
			}
		case xml.EndElement:
			if len(e.kids) > 0 && e.name != "t" {
				e.text = ""
			}
			return e, nil
		case xml.CharData:
			e.text += string(t)
		}
	}
}

func (e *elem) chosen() []*elem {
next:
	for _, c := range e.list("Choice") {
		for need := range strings.FieldsSeq(c.attr("Requires")) {
			if !understood[need] {
				continue next
			}
		}
		return c.kids
	}
	if f := e.child("Fallback"); f != nil {
		return f.kids
	}
	return nil
}

// The accessors below take nil elements: most of a document's properties
// are optional.

func (e *elem) attr(name string) string {
	v, _ := e.get(name)
	return v
}

func (e *elem) get(name string) (string, bool) {
	if e != nil {
		for i := range e.attrs {
			if e.attrs[i].name == name {
				return e.attrs[i].val, true
			}
		}
	}
	return "", false
}

func (e *elem) child(name string) *elem {
	if e != nil {
		for _, k := range e.kids {
			if k.name == name {
				return k
			}
		}
	}
	return nil
}

// at follows a path of children: "spPr/xfrm/off".
func (e *elem) at(p string) *elem {
	for name := range strings.SplitSeq(p, "/") {
		if e = e.child(name); e == nil {
			return nil
		}
	}
	return e
}

func (e *elem) list(name string) []*elem {
	var out []*elem
	if e != nil {
		for _, k := range e.kids {
			if k.name == name {
				out = append(out, k)
			}
		}
	}
	return out
}

func (e *elem) children() []*elem {
	if e == nil {
		return nil
	}
	return e.kids
}

// find returns the first descendant with a name.
func (e *elem) find(name string) *elem {
	for _, k := range e.children() {
		if k.name == name {
			return k
		}
		if f := k.find(name); f != nil {
			return f
		}
	}
	return nil
}

// val is the val attribute most of the elements have.
func (e *elem) val() string { return e.attr("val") }

// num returns a number attribute, or def without one.
func (e *elem) num(name string, def float64) float64 {
	v, ok := e.get(name)
	if !ok {
		return def
	}
	return number(v, def)
}

func number(v string, def float64) float64 {
	pct := strings.HasSuffix(v, "%")
	f, err := strconv.ParseFloat(strings.TrimSuffix(strings.TrimSpace(v), "%"), 64)
	if err != nil || f != f || f > 1e12 || f < -1e12 {
		return def
	}
	if pct {
		f *= 1000 // (strict documents: 100% is 100000)
	}
	return f
}

func truth(v string, def bool) bool {
	switch v {
	case "1", "true", "on":
		return true
	case "0", "false", "off", "none":
		return false
	}
	return def
}

func (e *elem) flag(name string) bool { return truth(e.attr(name), false) }

// on reports whether a toggle such as <w:b/> is there and not off.
func (e *elem) on() bool { return e != nil && truth(e.val(), true) }

func emu(v float64) float64  { return v / 9525 }
func twip(v float64) float64 { return v / 15 }
func pt(v float64) float64   { return v * 96 / 72 }

// Sniff reports whether data begins like an office document: a ZIP
// archive, or the container of old and of encrypted ones.
func Sniff(data []byte) bool {
	return bytes.HasPrefix(data, []byte("PK\x03\x04")) || bytes.HasPrefix(data, []byte("\xd0\xcf\x11\xe0\xa1\xb1\x1a\xe1"))
}
