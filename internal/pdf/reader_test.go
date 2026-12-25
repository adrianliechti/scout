package pdf

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"testing"
)

func classicPDF(prefix, kids string) ([]byte, int) {
	return buildPDF(prefix, "/Info 9 0 R",
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /MediaBox [10 20 310 220] /Resources << /Font << /A 5 0 R >> >> /Kids ["+kids+"] >>",
		"<< /Type /Page /Parent 2 0 R /Contents [4 0 R 6 0 R] >>",
		"<< /Length 7 0 R >>\nstream\nBT (endstream) Tj\nendstream",
		"<< /Type /Font /BaseFont /Helvetica >>",
		"<< /Length 99 >>\nstream\nET\nendstream",
		"17",
		"<< /Type /Page /Parent 2 0 R /CropBox [12 25 303 200] >>",
		"<< /Title (Original) >>",
	)
}

func buildPDF(prefix, trailer string, objects ...string) ([]byte, int) {
	var b bytes.Buffer
	b.WriteString(prefix + "%PDF-1.4\n")
	offsets := make([]int, len(objects))
	for i, obj := range objects {
		offsets[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, obj)
	}
	start := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objects)+1)
	for _, offset := range offsets {
		fmt.Fprintf(&b, "%010d 00000 n \n", offset)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d %s /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, trailer, start)
	return b.Bytes(), start
}

func TestInheritedPagesAndStreamLengths(t *testing.T) {
	const kids = "3 0 R 20 0 R 8 0 R"
	const prefix = "\xef\xbb\xbf\r\n"
	data, start := classicPDF("", kids)
	absolute, _ := classicPDF(prefix, kids)
	shifted := bytes.Replace(data, fmt.Appendf(nil, "startxref\n%d", start), fmt.Appendf(nil, "startxref\n%d", start+2), 1)
	for _, input := range [][]byte{data, shifted, absolute, append([]byte(prefix), data...)} {
		f, err := readFile(t.Context(), input)
		if err != nil {
			t.Fatal(err)
		}
		if len(f.pages) != 3 || f.pages[0].mediaBox == nil || *f.pages[0].mediaBox != [4]float64{10, 20, 310, 220} {
			t.Fatalf("unexpected pages: %+v", f.pages)
		}
		a, missing, blank := f.pages[0], f.pages[1], f.pages[2]
		if a.cropBox != nil || blank.cropBox == nil || blank.cropBox[0] != 12 || blank.mediaBox == nil {
			t.Fatal("incorrect inherited page boxes")
		}
		if font := f.dict(f.dict(a.resources["Font"])["A"]); font["BaseFont"] != name("Helvetica") {
			t.Fatalf("font = %v", font)
		}
		got, err := f.pageContent(a)
		if err != nil || string(got) != "BT (endstream) Tj\nET\n" {
			t.Fatalf("contents = %q, %v", got, err)
		}
		if _, err := f.pageContent(missing); err == nil {
			t.Fatal("missing page should report an error")
		}
		if b, err := f.pageContent(blank); err != nil || len(b) != 0 {
			t.Fatalf("blank page = %q, %v", b, err)
		}
	}
}

func TestIncrementalRevisionWins(t *testing.T) {
	data, prev := classicPDF("", "3 0 R")
	b := bytes.NewBuffer(data)
	info := b.Len()
	b.WriteString("9 1 obj\n<< /Title (Revised) >>\nendobj\n")
	start := b.Len()
	fmt.Fprintf(b, "xref\n4 1\n0000000000 00001 f \n9 1\n%010d 00001 n \n", info)
	fmt.Fprintf(b, "trailer << /Prev %d /Size 10 /Info 9 1 R >>\nstartxref\n%d\n%%%%EOF", prev, start)
	f, err := readFile(t.Context(), b.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if v, ok := f.info["Title"].(pdfString); !ok || string(v) != "Revised" {
		t.Fatalf("title = %v", f.info)
	}
	if f.resolve(ref{id: 9}) != nil || f.resolve(ref{id: 4}) != nil {
		t.Fatal("old object generation or freed object was resolved")
	}
	if got, err := f.pageContent(f.pages[0]); err == nil || !bytes.Contains(got, []byte("ET")) {
		t.Fatalf("expected surviving stream and an error, got %q, %v", got, err)
	}
}

func TestInvalidPageAndCrossReferenceTrees(t *testing.T) {
	cycle, _ := classicPDF("", "2 0 R")
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := readFile(canceled, cycle); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled open: %v", err)
	}
	for _, data := range [][]byte{cycle, []byte("%PDF-1.5\nxref\ntrailer << /Prev 9 >>\nstartxref\n9"), []byte("%PDF-1.7\nstartxref\n999")} {
		if _, err := readFile(t.Context(), data); err == nil {
			t.Errorf("accepted invalid page tree or cross-reference")
		}
	}
	data := []byte("%PDF-1.4\nxref\n0 1000001\nstartxref\n9")
	if _, err := readFile(t.Context(), data); !errors.Is(err, ErrLimit) {
		t.Fatalf("large object count error = %v", err)
	}
}

func FuzzOpen(f *testing.F) {
	data, _ := classicPDF("", "3 0 R")
	f.Add(data)
	f.Add([]byte("%PDF-1.4\nxref\nstartxref\n9"))
	f.Fuzz(func(t *testing.T, data []byte) {
		_, _ = Open(t.Context(), data)
	})
}

func TestRecoverClassicIndex(t *testing.T) {
	data, _ := classicPDF("", "3 0 R")
	// Offset all objects except the catalog. The original numbers no
	// longer match the file, including the offset of the index itself.
	damaged := bytes.Replace(data, []byte("2 0 obj"), []byte("Print job 41 started\r\n2 0 obj"), 1)
	f, err := readFile(t.Context(), damaged)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.pages) != 1 {
		t.Fatalf("got %d pages", len(f.pages))
	}
	if body, err := f.pageContent(f.pages[0]); err != nil || string(body) != "BT (endstream) Tj\nET\n" {
		t.Fatalf("page contents: %q, %v", body, err)
	}
	for _, bad := range [][]byte{
		bytes.Replace(damaged, []byte("/Size 10"), []byte("/Prev 123 /Size 10"), 1),
		bytes.Replace(damaged, []byte("2 0 obj"), []byte("1 0 obj\n<<>>\nendobj\n2 0 obj"), 1),
	} {
		if _, err := readFile(t.Context(), bad); err == nil {
			t.Fatal("accepted ambiguous index")
		}
	}
}
