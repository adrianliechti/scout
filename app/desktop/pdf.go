package main

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"math"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/adrianliechti/scout/app/desktop/engine"
)

// The PDF of a page is one page as long as the web page, as Safari's
// Export as PDF makes it, which shows the picture of it (engine.Capture)
// at its size: a CSS px is 0.75 pt, as Chrome prints. Its links are link
// annotations: to their URL, or to the part of the page they point to.
//
// The picture keeps every pixel: its rows are PNG's, filtered and
// compressed with zlib, which PDF's FlateDecode with the PNG predictors
// reads as they are.

const (
	ptPerPx = 0.75
	// maxPageSize is the largest page side many readers take (Acrobat's
	// 200 in.): a longer page sets UserUnit, which scales its units.
	maxPageSize = 14400
)

// pdfWriter writes the objects of a PDF and remembers where each starts.
type pdfWriter struct {
	w       *bufio.Writer
	n       int64
	offsets []int64 // of objects 1, 2, ...
	err     error
}

func (p *pdfWriter) Write(b []byte) (int, error) {
	if p.err != nil {
		return 0, p.err
	}
	n, err := p.w.Write(b)
	p.n += int64(n)
	p.err = err
	return n, err
}

func (p *pdfWriter) printf(format string, args ...any) { fmt.Fprintf(p, format, args...) }

// object starts object id (they are written in order, from 1).
func (p *pdfWriter) object(id int) {
	for len(p.offsets) < id {
		p.offsets = append(p.offsets, 0)
	}
	p.offsets[id-1] = p.n
	p.printf("%d 0 obj\n", id)
}

// writePDF writes the PDF of a captured page. It flattens the picture
// onto white, in place.
func writePDF(out io.Writer, c *engine.Capture, created time.Time) error {
	img := c.Image
	iw, ih := img.Rect.Dx(), img.Rect.Dy()
	if iw <= 0 || ih <= 0 || c.Scale <= 0 {
		return errors.New("the page has no picture")
	}
	data, err := pngRows(img)
	if err != nil {
		return err
	}
	// the page in CSS px, and in the PDF's units (pt, or past the readers'
	// limit units of UserUnit pt)
	wpx, hpx := float64(iw)/c.Scale, float64(ih)/c.Scale
	unit := max(1, max(wpx, hpx)*ptPerPx/maxPageSize)
	k := ptPerPx / unit
	pw, ph := wpx*k, hpx*k

	// objects: 1 catalog, 2 pages, 3 page, 4 picture, 5 contents, 6 info,
	// then the links
	type annot struct {
		rect   [4]float64
		uri    string
		target float64
	}
	var annots []annot
	for _, l := range c.Links {
		x0, y0 := max(0, l.X), max(0, l.Y)
		x1, y1 := min(wpx, l.X+l.W), min(hpx, l.Y+l.H)
		if x1-x0 < 1 || y1-y0 < 1 {
			continue
		}
		a := annot{rect: [4]float64{x0 * k, ph - y1*k, x1 * k, ph - y0*k}, target: -1}
		if l.Target >= 0 {
			a.target = ph - min(l.Target, hpx)*k
		} else {
			a.uri = asciiURI(l.URL)
		}
		annots = append(annots, a)
	}

	p := &pdfWriter{w: bufio.NewWriterSize(out, 1<<16)}
	version := "1.4"
	if unit > 1 {
		version = "1.6" // (UserUnit)
	}
	p.printf("%%PDF-%s\n%%\xe2\xe3\xcf\xd3\n", version)
	p.object(1)
	p.printf("<< /Type /Catalog /Pages 2 0 R >>\nendobj\n")
	p.object(2)
	p.printf("<< /Type /Pages /Kids [3 0 R] /Count 1 >>\nendobj\n")
	p.object(3)
	p.printf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %s %s] /Resources << /XObject << /Im0 4 0 R >> >> /Contents 5 0 R",
		num(pw), num(ph))
	if unit > 1 {
		p.printf(" /UserUnit %s", num(unit))
	}
	if len(annots) > 0 {
		p.printf(" /Annots [")
		for i := range annots {
			p.printf(" %d 0 R", 7+i)
		}
		p.printf(" ]")
	}
	p.printf(" >>\nendobj\n")
	p.object(4)
	p.printf("<< /Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace /DeviceRGB /BitsPerComponent 8"+
		" /Filter /FlateDecode /DecodeParms << /Predictor 15 /Colors 3 /BitsPerComponent 8 /Columns %d >> /Length %d >>\nstream\n",
		iw, ih, iw, len(data))
	p.Write(data)
	p.printf("\nendstream\nendobj\n")
	contents := fmt.Sprintf("q %s 0 0 %s 0 0 cm /Im0 Do Q\n", num(pw), num(ph))
	p.object(5)
	p.printf("<< /Length %d >>\nstream\n%sendstream\nendobj\n", len(contents), contents)
	p.object(6)
	p.printf("<< /Producer %s /Creator %s /CreationDate %s", pdfText("Scout"), pdfText("Scout"), pdfDate(created))
	if c.Title != "" {
		p.printf(" /Title %s", pdfText(c.Title))
	}
	if c.URL != "" {
		p.printf(" /Subject %s", pdfText(c.URL))
	}
	p.printf(" >>\nendobj\n")
	for i, a := range annots {
		p.object(7 + i)
		p.printf("<< /Type /Annot /Subtype /Link /Rect [%s %s %s %s] /Border [0 0 0]",
			num(a.rect[0]), num(a.rect[1]), num(a.rect[2]), num(a.rect[3]))
		if a.target >= 0 {
			p.printf(" /Dest [3 0 R /XYZ 0 %s null]", num(a.target))
		} else {
			p.printf(" /A << /S /URI /URI %s >>", pdfString(a.uri))
		}
		p.printf(" >>\nendobj\n")
	}
	xref := p.n
	p.printf("xref\n0 %d\n0000000000 65535 f \n", len(p.offsets)+1)
	for _, off := range p.offsets {
		p.printf("%010d 00000 n \n", off)
	}
	p.printf("trailer\n<< /Size %d /Root 1 0 R /Info 6 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(p.offsets)+1, xref)
	if p.err != nil {
		return p.err
	}
	return p.w.Flush()
}

// pngRows flattens img onto white and returns its rows as PNG encodes
// them: each filtered, all compressed into one zlib stream.
func pngRows(img *image.RGBA) ([]byte, error) {
	flatten(img)
	enc := png.Encoder{CompressionLevel: png.DefaultCompression}
	if img.Rect.Dx()*img.Rect.Dy() > 16<<20 {
		enc.CompressionLevel = png.BestSpeed // (a long page: time over size)
	}
	var buf bytes.Buffer
	if err := enc.Encode(&buf, img); err != nil {
		return nil, err
	}
	b := buf.Bytes()
	const signature = "\x89PNG\r\n\x1a\n"
	if !bytes.HasPrefix(b, []byte(signature)) {
		return nil, errors.New("png: no signature")
	}
	b = b[len(signature):]
	var idat []byte
	for len(b) >= 12 {
		n := int(binary.BigEndian.Uint32(b))
		typ := string(b[4:8])
		if n < 0 || 12+n > len(b) {
			break
		}
		chunk := b[8 : 8+n]
		switch typ {
		case "IHDR":
			// 8-bit RGB, not interlaced: what the predictors read
			if len(chunk) != 13 || chunk[8] != 8 || chunk[9] != 2 || chunk[12] != 0 {
				return nil, errors.New("png: not 8-bit RGB")
			}
		case "IDAT":
			idat = append(idat, chunk...)
		}
		b = b[12+n:]
	}
	if len(idat) == 0 {
		return nil, errors.New("png: no image data")
	}
	return idat, nil
}

// flatten composes img's pixels (premultiplied) over white, opaque.
func flatten(img *image.RGBA) {
	for y := img.Rect.Min.Y; y < img.Rect.Max.Y; y++ {
		row := img.Pix[img.PixOffset(img.Rect.Min.X, y):][:4*img.Rect.Dx()]
		for i := 0; i < len(row); i += 4 {
			if a := row[i+3]; a != 255 {
				w := 255 - a
				row[i] += w
				row[i+1] += w
				row[i+2] += w
				row[i+3] = 255
			}
		}
	}
}

// num formats a number of the PDF: at most 3 decimals, no exponent.
func num(x float64) string {
	if math.IsNaN(x) || math.IsInf(x, 0) {
		x = 0
	}
	s := fmt.Sprintf("%.3f", x)
	s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	if s == "-0" || s == "" {
		s = "0"
	}
	return s
}

// pdfString is a literal string of bytes.
func pdfString(s string) string {
	var b strings.Builder
	b.WriteByte('(')
	for i := 0; i < len(s); i++ {
		switch c := s[i]; c {
		case '(', ')', '\\':
			b.WriteByte('\\')
			b.WriteByte(c)
		case '\r':
			b.WriteString(`\r`)
		case '\n':
			b.WriteString(`\n`)
		default:
			b.WriteByte(c)
		}
	}
	b.WriteByte(')')
	return b.String()
}

// pdfText is a text string: UTF-16BE with a byte order mark.
func pdfText(s string) string {
	var b strings.Builder
	b.WriteString("<FEFF")
	for _, u := range utf16.Encode([]rune(s)) {
		fmt.Fprintf(&b, "%04X", u)
	}
	b.WriteByte('>')
	return b.String()
}

// pdfDate is a date of the PDF: D:YYYYMMDDHHmmSS+HH'mm'.
func pdfDate(t time.Time) string {
	_, offset := t.Zone()
	sign := '+'
	if offset < 0 {
		sign, offset = '-', -offset
	}
	return fmt.Sprintf("(D:%s%c%02d'%02d')", t.Format("20060102150405"), sign, offset/3600, offset%3600/60)
}

// asciiURI is a URI action's URI: 7-bit ASCII, other bytes escaped.
func asciiURI(u string) string {
	var b strings.Builder
	for i := 0; i < len(u); i++ {
		if c := u[i]; c < 0x20 || c >= 0x7f {
			fmt.Fprintf(&b, "%%%02X", c)
		} else {
			b.WriteByte(c)
		}
	}
	return b.String()
}
