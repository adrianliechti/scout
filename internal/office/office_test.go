package office

import (
	"archive/zip"
	"bytes"
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/adrianliechti/scout/html"
)

func archive(t *testing.T, parts map[string]string) []byte {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for name, s := range parts {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		w.Write([]byte(s))
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

const officeRel = `http://schemas.openxmlformats.org/officeDocument/2006/relationships/`

func rels(list ...string) string {
	var b strings.Builder
	b.WriteString(`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">`)
	for i := 0; i+2 < len(list); i += 3 {
		b.WriteString(`<Relationship Id="` + list[i] + `" Type="` + officeRel + list[i+1] + `" Target="` + list[i+2] + `"/>`)
	}
	return b.String() + `</Relationships>`
}

func workbook(sheet string, more map[string]string) map[string]string {
	p := map[string]string{
		"[Content_Types].xml":        `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/xml"/><Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/></Types>`,
		"_rels/.rels":                rels("rId1", "officeDocument", "xl/workbook.xml"),
		"xl/workbook.xml":            `<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets><sheet name="One" sheetId="1" r:id="rId1"/></sheets></workbook>`,
		"xl/_rels/workbook.xml.rels": rels("rId1", "worksheet", "worksheets/sheet1.xml"),
		"xl/worksheets/sheet1.xml":   `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">` + sheet + `</worksheet>`,
	}
	for k, v := range more {
		p[k] = v
	}
	return p
}

func markup(t *testing.T, nodes []*html.Node) string {
	t.Helper()
	var b strings.Builder
	for _, n := range nodes {
		if err := html.Render(&b, n); err != nil {
			t.Fatal(err)
		}
	}
	return b.String()
}

func TestFormatNumber(t *testing.T) {
	for _, c := range []struct {
		v          float64
		code, want string
	}{
		{1234.5, "General", "1234.5"},
		{1234.567, "#,##0.00", "1,234.57"},
		{0.0625, "0.00%", "6.25%"},
		{299792458, "0.000E+00", "2.998E+08"},
		{-273.15, "#,##0.00;(#,##0.00)", "(273.15)"},
		{25569, "yyyy-mm-dd", "1970-01-01"},
		{60, "yyyy-mm-dd", "1900-02-29"}, // Excel's leap day that never was
		{0.5, "hh:mm:ss", "12:00:00"},
		{1.5, "[h]:mm", "36:00"},
		{0.75, "h:mm AM/PM", "6:00 PM"},
		{0.75, "# ?/?", "3/4"},
		{2.25, "# ?/?", "2 1/4"},
		{8849, `[<1000]0" m";0.0," km"`, "8.8 km"},
		{7, "000", "007"},
		{0, "0;-0;;@", ""},
	} {
		if got, _ := formatNumber(c.v, c.code, false); strings.TrimSpace(got) != c.want {
			t.Errorf("%v as %s = %q, want %q", c.v, c.code, got, c.want)
		}
	}
	if s, color := formatNumber(-5, "0;[Red]-0", false); s != "-5" || color == "" {
		t.Errorf("colored section: %q %q", s, color)
	}
}

func TestCustomGeometryUnits(t *testing.T) {
	e := func(name string, attrs []attr, kids ...*elem) *elem {
		return &elem{name: name, attrs: attrs, kids: kids}
	}
	pt := func(x, y string) *elem { return e("pt", []attr{{"x", x}, {"y", y}}) }
	path := func(size []attr, x, y string) *elem {
		return e("path", size, e("moveTo", nil, pt("l", "t")), e("lnTo", nil, pt(x, y)))
	}
	size := []attr{{"w", "952500"}, {"h", "476250"}} // 100 by 50 px
	c := e("custGeom", nil,
		e("rect", []attr{{"l", "hc"}, {"t", "0"}, {"r", "952500"}, {"b", "b"}}),
		e("pathLst", nil, path(size, "hc", "vc"), path(nil, "476250", "vc"), path([]attr{{"w", "10"}, {"h", "10"}}, "5", "5")))
	g := customShape(c, 100, 50)
	if g.text != [4]float64{50, 0, 100, 50} {
		t.Errorf("text at %v", g.text)
	}
	for i, p := range g.paths {
		if q := p.points[len(p.points)-1]; math.Abs(q.x-50) > 0.01 || math.Abs(q.y-25) > 0.01 {
			t.Errorf("path %d ends at %v", i, q)
		}
	}
}

func TestOpenErrors(t *testing.T) {
	cfb := "\xd0\xcf\x11\xe0\xa1\xb1\x1a\xe1" + strings.Repeat("\x00", 1024)
	for name, c := range map[string]struct {
		data string
		want error
	}{
		"text":      {"hello", ErrFormat},
		"empty":     {"", ErrFormat},
		"zip":       {string(archive(t, map[string]string{"a.txt": "a"})), ErrFormat},
		"legacy":    {cfb, ErrLegacy},
		"encrypted": {cfb + string(utf16("EncryptedPackage")), ErrEncrypted},
		"truncated": {string(archive(t, workbook("<sheetData/>", nil))[:300]), ErrFormat},
	} {
		if _, err := Open(t.Context(), strings.NewReader(c.data), int64(len(c.data))); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
}

func TestHostileFiles(t *testing.T) {
	open := func(data []byte) (string, error) {
		d, err := Open(t.Context(), bytes.NewReader(data), int64(len(data)))
		if err != nil {
			return "", err
		}
		n, err := d.Load(t.Context(), 0)
		return markup(t, n), err
	}
	// nesting without end
	deep := strings.Repeat("<a>", 100000)
	if _, err := open(archive(t, workbook("<sheetData>"+deep, nil))); err == nil {
		t.Log("deep nesting: shown as far as it goes")
	}
	// cells and merges far out don't make a page of that size
	out, err := open(archive(t, workbook(`<sheetData><row r="1048576"><c r="XFD1048576" t="str"><v>far</v></c></row></sheetData><mergeCells><mergeCell ref="A1:XFD1048576"/></mergeCells>`, nil)))
	if err != nil || len(out) > 64<<20 {
		t.Errorf("far cell: %d bytes, %v", len(out), err)
	}
	// text stays text, and links only lead to places a page may link to
	out, err = open(archive(t, workbook(`<sheetData><row r="1"><c r="A1" t="str"><v>&lt;script&gt;alert(1)&lt;/script&gt;</v></c><c r="B1" t="str"><v>link</v></c></row></sheetData><hyperlinks><hyperlink ref="B1" r:id="rId1" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"/></hyperlinks>`,
		map[string]string{"xl/worksheets/_rels/sheet1.xml.rels": strings.Replace(rels("rId1", "hyperlink", "javascript:alert(1)"), `/>`, ` TargetMode="External"/>`, 1)})))
	if err != nil || strings.Contains(out, "<script") || strings.Contains(out, "javascript:") || !strings.Contains(out, "&lt;script&gt;") {
		t.Errorf("markup in a cell: %v %s", err, out)
	}
}

func TestResolution(t *testing.T) {
	png := func(n string, unit string) []byte {
		return []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\x09pHYs" + n + n + unit + "0000")
	}
	if x, y := resolution(png("\x00\x00\x0b\x13", "\x01")); math.Round(x) != 72 || math.Round(y) != 72 {
		t.Errorf("2835 per meter = %v, %v dpi", x, y)
	}
	for _, b := range [][]byte{nil, png("\x00\x00\x0b\x13", "\x00"), png("\x00\x00\x00\x00", "\x01"), []byte("\x89PNG pHYs")} {
		if x, y := resolution(b); x != 96 || y != 96 {
			t.Errorf("%q = %v, %v dpi", b, x, y)
		}
	}
}

// A picture in a placeholder is where the layout puts it, not the master,
// and has the layout's shape.
func TestPicturePlaceholder(t *testing.T) {
	e := func(name string, attrs []attr, kids ...*elem) *elem {
		return &elem{name: name, attrs: attrs, kids: kids}
	}
	at := func(x string, kids ...*elem) *elem {
		return e("sp", nil, e("spPr", nil, append(kids, e("xfrm", nil, e("off", []attr{{"x", x}, {"y", "0"}}), e("ext", []attr{{"cx", "952500"}, {"cy", "952500"}})))...))
	}
	from := []*elem{at("952500"), at("1905000", e("prstGeom", []attr{{"prst", "ellipse"}}))}
	d := &canvas{doc: &Document{pack: &pack{ctx: t.Context(), rels: map[string]map[string]rel{}}}, pal: &palette{}, u: px}
	pic := e("pic", nil, e("nvPicPr", nil, e("nvPr", nil, e("ph", nil))), e("spPr", nil), e("blipFill", nil, e("blip", []attr{{"r:embed", "missing"}})))
	n := d.pic(pic, group{}, func(*elem) []*elem { return from })
	if n == nil {
		t.Fatal("no picture")
	}
	if s := markup(t, []*html.Node{n}); !strings.Contains(s, "left:200") || !strings.Contains(s, "clip-path:polygon") {
		t.Errorf("not as in the layout: %s", s[:min(len(s), 400)])
	}
}
