package avif

import _ "embed"

// AV1 §9.5.3 Quantizer_Matrix[15][2][3344], one byte per entry in
// specification order (level, luma/chroma, transform, coefficient).
//
//go:embed quant.bin
var quantMatrices string

// Qm_Offset by log2(width)-2 and log2(height)-2. A 64-point axis
// transmits only the first 32 frequencies.
func (f *frame) quantMatrix(typ, p, w, h int) string {
	level := f.qm[p]
	if level == 15 || typ >= identity || f.lossless {
		return ""
	}
	offsets := [4][4]int{
		{0, 1360, 2704, 0},
		{1392, 16, 1424, 2832},
		{2768, 1552, 80, 1680},
		{0, 3088, 2192, 336},
	}
	w, h = min(w, 32), min(h, 32)
	start := (level*2+min(p, 1))*3344 + offsets[log2(w)-2][log2(h)-2]
	return quantMatrices[start : start+w*h]
}
