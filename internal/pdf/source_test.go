package pdf

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image/color"
	"io"
	"strings"
	"testing"
)

// Place all the real objects of a small file beyond 32-bit offsets. A
// sequential read through the gap must fail instead of consuming gigabytes.
type sparsePDF struct {
	header, tail []byte
	offset       int64
	read         int
}

func (s *sparsePDF) ReadAt(b []byte, off int64) (int, error) {
	s.read += len(b)
	if s.read > 16*windowSize {
		return 0, errors.New("read too much of the file")
	}
	clear(b)
	if off < int64(len(s.header)) {
		copy(b, s.header[off:])
	}
	if off >= s.offset {
		copy(b, s.tail[off-s.offset:])
	} else if i := s.offset - off; i < int64(len(b)) {
		copy(b[i:], s.tail)
	}
	return len(b), nil
}

func TestIndexReaderLargeOffsets(t *testing.T) {
	t.Run("table", func(t *testing.T) { checkLargeOffsets(t, false) })
	t.Run("stream", func(t *testing.T) { checkLargeOffsets(t, true) })
}

func checkLargeOffsets(t *testing.T, useStream bool) {
	f := &sparsePDF{header: []byte("%PDF-1.7\n"), offset: 1<<32 + 1024}
	var b bytes.Buffer
	offsets := []int64{}
	for i, o := range []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Count 1 /Kids [3 0 R] /MediaBox [0 0 200 300] >>",
		"<< /Type /Page /Parent 2 0 R /Contents 4 0 R /Resources << /XObject << /I 5 0 R >> >> >>",
		testStream("", "20 0 0 20 0 0 cm /I Do"),
		testStream("/Type /XObject /Subtype /Image /Width 1 /Height 1 /BitsPerComponent 8 /ColorSpace /DeviceRGB", "\x40\x80\xff"),
	} {
		offsets = append(offsets, f.offset+int64(b.Len()))
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	start := f.offset + int64(b.Len())
	if useStream {
		// Type defaults to 1, generation to 0. All offsets require
		// more than four bytes, including the stream's own entry.
		var fields []byte
		for _, off := range append(offsets, start) {
			fields = binary.BigEndian.AppendUint64(fields, uint64(off))
		}
		const dict = "/Type /XRef /Size 7 /Root 1 0 R /Index [1 6] /W [0 8 0] /Filter /FlateDecode"
		fmt.Fprintf(&b, "6 0 obj\n%s\nendobj\n", testStream(dict, string(deflate(t, fields))))
	} else {
		b.WriteString("xref\n0 6\n0000000000 65535 f \n")
		for _, off := range offsets {
			fmt.Fprintf(&b, "%010d 00000 n \n", off)
		}
		b.WriteString("trailer << /Size 6 /Root 1 0 R >>\n")
	}
	fmt.Fprintf(&b, "startxref\n%d\n%%%%EOF\n", start)
	f.tail = b.Bytes()
	doc, err := IndexReader(t.Context(), f, f.offset+int64(len(f.tail)))
	if err != nil {
		t.Fatal(err)
	}
	if err := doc.LoadPage(t.Context(), 0); err != nil {
		t.Fatal(err)
	}
	items := doc.Pages[0].Items
	if len(items) != 1 || items[0].Image == nil {
		t.Fatalf("image missing: %+v", items)
	}
	if im := items[0].Image.Raster(color.NRGBA{}); im == nil || im.RGBAAt(0, 0) != (color.RGBA{64, 128, 255, 255}) {
		t.Fatal("lazy image was not read from its file section")
	}
}

func TestIndexReaderWindows(t *testing.T) {
	padding := strings.Repeat("x", windowSize*2)
	objs := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Count 1 /Kids [3 0 R] /MediaBox [0 0 100 100] >>",
		"<< /Padding (" + padding + ") /Type /Page /Parent 2 0 R /Contents 4 0 R >>",
		"<< /Length 1 >>\nstream\n%" + padding + "\n10 10 10 10 re f\r\nendstream",
	}
	for range 3600 {
		objs = append(objs, "null")
	}
	src, start := buildPDF("", "", objs...)
	broken := bytes.Replace(src, fmt.Appendf(nil, "startxref\n%d", start), []byte("startxref\n1"), 1)
	for _, data := range [][]byte{src, append([]byte("wrapper\r\n"), src...), broken} {
		doc, err := IndexReader(t.Context(), bytes.NewReader(data), int64(len(data)))
		if err != nil {
			t.Fatal(err)
		}
		if err := doc.LoadPage(t.Context(), 0); err != nil {
			t.Fatal(err)
		}
		if page := doc.Pages[0]; page.Unreadable || len(page.Items) != 1 {
			t.Fatalf("page: %+v", page)
		}
	}
	if _, err := IndexReader(t.Context(), bytes.NewReader(src), int64(len(src)+1)); !errors.Is(err, io.EOF) {
		t.Fatalf("short file: %v", err)
	}
}
