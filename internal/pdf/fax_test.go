package pdf

import (
	"bytes"
	"image/color"
	"testing"
)

func packedBits(s string) []byte {
	var b []byte
	n := 0
	for _, c := range s {
		if c != '0' && c != '1' {
			continue
		}
		if n%8 == 0 {
			b = append(b, 0)
		}
		if c == '1' {
			b[n/8] |= 0x80 >> (n % 8)
		}
		n++
	}
	return b
}

func TestFaxRuns(t *testing.T) {
	for _, tc := range []struct {
		params faxParams
		data   string
		want   []byte
	}{
		{faxParams{}, "1011 011 10011", []byte{0xf0, 0xff}},
		{faxParams{blackIs1: true, align: true}, "1011 011 0 10011", []byte{0x0f, 0}},
		{faxParams{eol: true}, "000000000001 1011 011", []byte{0xf0}},
		{faxParams{k: 1}, "000000000001 1 1011 011 000000000001 0 11", []byte{0xf0, 0xf0}},
		{faxParams{k: -1}, "001 1011 011 11 0001", []byte{0xf0, 0xf0, 0xff}},
		{faxParams{k: -1}, "001 1011 011 010 1 000011 1", []byte{0xf0, 0xe0, 0xf8}},
		{faxParams{k: -1}, "0000010 1 0000011", []byte{0xf8, 0xff}},
	} {
		got := tc.params.decode(packedBits(tc.data), 8, len(tc.want))
		if !bytes.Equal(got, tc.want) {
			t.Errorf("%s: %x, want %x", tc.data, got, tc.want)
		}
	}
	for _, v := range []string{"", "0000001", "000001", "001 0111 0000110111"} {
		if got := (faxParams{k: -1}).decode(packedBits(v), 8, 1); got != nil {
			t.Errorf("invalid row %q decoded to %x", v, got)
		}
	}
}

func TestFaxImage(t *testing.T) {
	p := readPage(t, onePage("/XObject << /X 5 0 R >>", "", "/X Do",
		testStream("/Subtype /Image /Width 8 /Height 2 /ColorSpace /DeviceGray /BitsPerComponent 1 /Filter [/ASCIIHexDecode /CCITTFaxDecode] /DecodeParms [null << /Columns 8 /K -1 >>]", "36f0>")))
	if len(p.Items) != 1 {
		t.Fatal("missing fax")
	}
	im := p.Items[0].Image.Raster(color.NRGBA{})
	if im == nil || im.RGBAAt(2, 0).R != 255 || im.RGBAAt(6, 1).R != 0 {
		t.Fatal("bad fax image")
	}
}
