package browser

import (
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"context"
	"encoding/binary"
	"encoding/json"
	"image"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/adrianliechti/scout/layout/font"
)

// Canvas text against Chrome 158: its measureText values for the fonts
// scout embeds (Liberation, metric-compatible with Arial, Times New Roman
// and Courier New; Chrome measured them as web fonts and its Linux aliases),
// and the ink fillText leaves.

// jsonEval evaluates src, which returns a JSON string, into out.
func jsonEval(t *testing.T, p *Page, src string, out any) {
	t.Helper()
	s := eval(t, p, src)
	if err := json.Unmarshal([]byte(s), out); err != nil {
		t.Fatalf("%s: %v (%s)", src, err, s)
	}
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-3 }

func newCanvasPage(t *testing.T, html string) *Page {
	t.Helper()
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, html); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestCanvasMeasureTextWidths(t *testing.T) {
	p := newCanvasPage(t, `<canvas id=c></canvas><script>const g = c.getContext('2d');</script>`)
	for _, tc := range []struct {
		font, text string
		want       float64
	}{
		{`10px Arial`, "Hello, world!", 55.01953125},
		{`10px Arial`, "AVATAR WAVE To Ty", 94.8291015625},
		{`10px Arial`, "The quick brown fox jumps over the lazy dog", 197.8759765625},
		{`10px Arial`, "fi fl ffi", 23.154296875},
		{`10px Arial`, "  spaced  out  ", 62.8173828125},
		{`10px Arial`, "Ünïcödé àçcénts €£¥", 93.9501953125},
		{`10px Arial`, "tab\there", 36.6943359375},
		{`10px Arial`, "abc\ndef", 32.802734375},
		{`10px Arial`, "Ωμέγα", 28.4765625},
		{`10px Arial`, "Привет", 33.3447265625},
		{`10px Arial`, "שלום", 21.9775390625},
		{`10px Arial`, "", 0},
		{`16px Arial`, "Hello, world!", 88.03125},
		{`16px Arial`, "AVATAR WAVE To Ty", 151.7265625},
		{`16px Arial`, "The quick brown fox jumps over the lazy dog", 316.6015625},
		{`16px Arial`, "fi fl ffi", 37.046875},
		{`16px Arial`, "  spaced  out  ", 100.5078125},
		{`16px Arial`, "Ünïcödé àçcénts €£¥", 150.3203125},
		{`16px Arial`, "tab\there", 58.7109375},
		{`16px Arial`, "abc\ndef", 52.484375},
		{`16px Arial`, "Ωμέγα", 45.5625},
		{`16px Arial`, "Привет", 53.3515625},
		{`16px Arial`, "שלום", 35.1640625},
		{`16px Arial`, "", 0},
		{`24.5px Arial`, "Hello, world!", 134.7978515625},
		{`24.5px Arial`, "AVATAR WAVE To Ty", 232.331298828125},
		{`24.5px Arial`, "The quick brown fox jumps over the lazy dog", 484.796142578125},
		{`24.5px Arial`, "fi fl ffi", 56.72802734375},
		{`24.5px Arial`, "  spaced  out  ", 153.902587890625},
		{`24.5px Arial`, "Ünïcödé àçcénts €£¥", 230.177978515625},
		{`24.5px Arial`, "tab\there", 89.901123046875},
		{`24.5px Arial`, "abc\ndef", 80.36669921875},
		{`24.5px Arial`, "Ωμέγα", 69.767578125},
		{`24.5px Arial`, "Привет", 81.694580078125},
		{`24.5px Arial`, "שלום", 53.844970703125},
		{`24.5px Arial`, "", 0},
		{`10px "Times New Roman"`, "Hello, world!", 53.876953125},
		{`10px "Times New Roman"`, "AVATAR WAVE To Ty", 93.0908203125},
		{`10px "Times New Roman"`, "The quick brown fox jumps over the lazy dog", 182.734375},
		{`10px "Times New Roman"`, "fi fl ffi", 26.474609375},
		{`10px "Times New Roman"`, "  spaced  out  ", 54.9853515625},
		{`10px "Times New Roman"`, "Ünïcödé àçcénts €£¥", 83.30078125},
		{`10px "Times New Roman"`, "tab\there", 31.923828125},
		{`10px "Times New Roman"`, "abc\ndef", 29.1455078125},
		{`10px "Times New Roman"`, "Ωμέγα", 26.650390625},
		{`10px "Times New Roman"`, "Привет", 31.044921875},
		{`10px "Times New Roman"`, "שלום", 20.556640625},
		{`10px "Times New Roman"`, "", 0},
		{`16px "Times New Roman"`, "Hello, world!", 86.203125},
		{`16px "Times New Roman"`, "AVATAR WAVE To Ty", 148.9453125},
		{`16px "Times New Roman"`, "The quick brown fox jumps over the lazy dog", 292.375},
		{`16px "Times New Roman"`, "fi fl ffi", 42.359375},
		{`16px "Times New Roman"`, "  spaced  out  ", 87.9765625},
		{`16px "Times New Roman"`, "Ünïcödé àçcénts €£¥", 133.28125},
		{`16px "Times New Roman"`, "tab\there", 51.078125},
		{`16px "Times New Roman"`, "abc\ndef", 46.6328125},
		{`16px "Times New Roman"`, "Ωμέγα", 42.640625},
		{`16px "Times New Roman"`, "Привет", 49.671875},
		{`16px "Times New Roman"`, "שלום", 32.890625},
		{`16px "Times New Roman"`, "", 0},
		{`24.5px "Times New Roman"`, "Hello, world!", 131.99853515625},
		{`24.5px "Times New Roman"`, "AVATAR WAVE To Ty", 228.072509765625},
		{`24.5px "Times New Roman"`, "The quick brown fox jumps over the lazy dog", 447.69921875},
		{`24.5px "Times New Roman"`, "fi fl ffi", 64.86279296875},
		{`24.5px "Times New Roman"`, "  spaced  out  ", 134.714111328125},
		{`24.5px "Times New Roman"`, "Ünïcödé àçcénts €£¥", 204.0869140625},
		{`24.5px "Times New Roman"`, "tab\there", 78.21337890625},
		{`24.5px "Times New Roman"`, "abc\ndef", 71.406494140625},
		{`24.5px "Times New Roman"`, "Ωμέγα", 65.29345703125},
		{`24.5px "Times New Roman"`, "Привет", 76.06005859375},
		{`24.5px "Times New Roman"`, "שלום", 50.36376953125},
		{`24.5px "Times New Roman"`, "", 0},
		{`10px "Courier New"`, "Hello, world!", 78.0126953125},
		{`10px "Courier New"`, "AVATAR WAVE To Ty", 102.0166015625},
		{`10px "Courier New"`, "The quick brown fox jumps over the lazy dog", 258.0419921875},
		{`10px "Courier New"`, "fi fl ffi", 54.0087890625},
		{`10px "Courier New"`, "  spaced  out  ", 90.0146484375},
		{`10px "Courier New"`, "Ünïcödé àçcénts €£¥", 114.0185546875},
		{`10px "Courier New"`, "tab\there", 48.0078125},
		{`10px "Courier New"`, "abc\ndef", 42.0068359375},
		{`10px "Courier New"`, "Ωμέγα", 30.0048828125},
		{`10px "Courier New"`, "Привет", 36.005859375},
		{`10px "Courier New"`, "שלום", 24.00390625},
		{`10px "Courier New"`, "", 0},
		{`16px "Courier New"`, "Hello, world!", 124.8203125},
		{`16px "Courier New"`, "AVATAR WAVE To Ty", 163.2265625},
		{`16px "Courier New"`, "The quick brown fox jumps over the lazy dog", 412.8671875},
		{`16px "Courier New"`, "fi fl ffi", 86.4140625},
		{`16px "Courier New"`, "  spaced  out  ", 144.0234375},
		{`16px "Courier New"`, "Ünïcödé àçcénts €£¥", 182.4296875},
		{`16px "Courier New"`, "tab\there", 76.8125},
		{`16px "Courier New"`, "abc\ndef", 67.2109375},
		{`16px "Courier New"`, "Ωμέγα", 48.0078125},
		{`16px "Courier New"`, "Привет", 57.609375},
		{`16px "Courier New"`, "שלום", 38.40625},
		{`16px "Courier New"`, "", 0},
		{`24.5px "Courier New"`, "Hello, world!", 191.131103515625},
		{`24.5px "Courier New"`, "AVATAR WAVE To Ty", 249.940673828125},
		{`24.5px "Courier New"`, "The quick brown fox jumps over the lazy dog", 632.202880859375},
		{`24.5px "Courier New"`, "fi fl ffi", 132.321533203125},
		{`24.5px "Courier New"`, "  spaced  out  ", 220.535888671875},
		{`24.5px "Courier New"`, "Ünïcödé àçcénts €£¥", 279.345458984375},
		{`24.5px "Courier New"`, "tab\there", 117.619140625},
		{`24.5px "Courier New"`, "abc\ndef", 102.916748046875},
		{`24.5px "Courier New"`, "Ωμέγα", 73.511962890625},
		{`24.5px "Courier New"`, "Привет", 88.21435546875},
		{`24.5px "Courier New"`, "שלום", 58.8095703125},
		{`24.5px "Courier New"`, "", 0},
		{`bold 16px Arial`, "Hello, world!", 96},
		{`bold 16px Arial`, "AVATAR WAVE To Ty", 157.0234375},
		{`bold 16px Arial`, "The quick brown fox jumps over the lazy dog", 342.265625},
		{`italic 16px Arial`, "Hello, world!", 88.03125},
		{`italic 16px Arial`, "AVATAR WAVE To Ty", 152.9453125},
		{`italic 16px Arial`, "The quick brown fox jumps over the lazy dog", 316.6015625},
		{`bold 16px "Times New Roman"`, "Hello, world!", 89.765625},
		{`bold 16px "Times New Roman"`, "AVATAR WAVE To Ty", 154.578125},
		{`bold 16px "Times New Roman"`, "The quick brown fox jumps over the lazy dog", 309.0625},
		{`italic 16px "Courier New"`, "Hello, world!", 124.8203125},
		{`italic 16px "Courier New"`, "AVATAR WAVE To Ty", 163.2265625},
		{`italic 16px "Courier New"`, "The quick brown fox jumps over the lazy dog", 412.8671875},
		{`600 16px Arial`, "Hello, world!", 96},
		{`600 16px Arial`, "AVATAR WAVE To Ty", 157.0234375},
		{`600 16px Arial`, "The quick brown fox jumps over the lazy dog", 342.265625},
		{`500 16px Arial`, "Hello, world!", 88.03125},
		{`500 16px Arial`, "AVATAR WAVE To Ty", 151.7265625},
		{`500 16px Arial`, "The quick brown fox jumps over the lazy dog", 316.6015625},
	} {
		var got float64
		jsonEval(t, p, `g.font = `+jsQuote(tc.font)+`; JSON.stringify(g.measureText(`+jsQuote(tc.text)+`).width)`, &got)
		if !near(got, tc.want) {
			t.Errorf("%s %q: width %v, want %v", tc.font, tc.text, got, tc.want)
		}
	}
}

func jsQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

const metricsJS = `(m => JSON.stringify([m.width, m.actualBoundingBoxLeft, m.actualBoundingBoxRight, m.fontBoundingBoxAscent,
	m.fontBoundingBoxDescent, m.actualBoundingBoxAscent, m.actualBoundingBoxDescent, m.hangingBaseline, m.alphabeticBaseline,
	m.ideographicBaseline]))`

var metricNames = [10]string{"width", "actualBoundingBoxLeft", "actualBoundingBoxRight", "fontBoundingBoxAscent",
	"fontBoundingBoxDescent", "actualBoundingBoxAscent", "actualBoundingBoxDescent", "hangingBaseline",
	"alphabeticBaseline", "ideographicBaseline"}

func checkMetrics(t *testing.T, what string, got, want [10]float64) {
	t.Helper()
	for i := range got {
		if !near(got[i], want[i]) {
			t.Errorf("%s: %s %v, want %v", what, metricNames[i], got[i], want[i])
		}
	}
}

func TestCanvasMeasureTextMetrics(t *testing.T) {
	p := newCanvasPage(t, `<canvas id=c></canvas><script>const g = c.getContext('2d');</script>`)
	for _, tc := range []struct {
		font, text string
		want       [10]float64
	}{
		{`16px "Times New Roman"`, "Hello", [10]float64{35.546875, 0, 35.546875, 14, 3, 12, 1, 11.199999809265137, 0, -3}},
		{`16px "Times New Roman"`, "g", [10]float64{8, 0, 8, 14, 3, 9, 4, 11.199999809265137, 0, -3}},
		{`16px "Times New Roman"`, " ", [10]float64{4, 0, 0, 14, 3, 0, 0, 11.199999809265137, 0, -3}},
		{`16px "Times New Roman"`, "Éj", [10]float64{14.21875, 0, 13.7734375, 14, 3, 14, 4, 11.199999809265137, 0, -3}},
		{`16px "Times New Roman"`, "AVA", [10]float64{30.5390625, 0, 30.984375, 14, 3, 11, 1, 11.199999809265137, 0, -3}},
		{`16px "Times New Roman"`, "_", [10]float64{8, 1, 9, 14, 3, -1, 3, 11.199999809265137, 0, -3}},
		{`16px "Times New Roman"`, "—", [10]float64{16, 1, 17, 14, 3, 5, -3, 11.199999809265137, 0, -3}},
		{`16px "Times New Roman"`, "f", [10]float64{5.328125, 0, 6, 14, 3, 12, 0, 11.199999809265137, 0, -3}},
		{`16px "Courier New"`, "Hello", [10]float64{48.0078125, -1, 47.40625, 13, 5, 12, 1, 10.399999618530273, 0, -5}},
		{`16px "Courier New"`, "g", [10]float64{9.6015625, -1, 9, 13, 5, 9, 4, 10.399999618530273, 0, -5}},
		{`16px "Courier New"`, " ", [10]float64{9.6015625, 0, 0, 13, 5, 0, 0, 10.399999618530273, 0, -5}},
		{`16px "Courier New"`, "Éj", [10]float64{19.203125, -1, 16.6015625, 13, 5, 14, 4, 10.399999618530273, 0, -5}},
		{`16px "Courier New"`, "AVA", [10]float64{28.8046875, 0, 29.203125, 13, 5, 11, 0, 10.399999618530273, 0, -5}},
		{`16px "Courier New"`, "_", [10]float64{9.6015625, 1, 10, 13, 5, 0, 2, 10.399999618530273, 0, -5}},
		{`16px "Courier New"`, "—", [10]float64{9.6015625, 1, 10, 13, 5, 5, -3, 10.399999618530273, 0, -5}},
		{`16px "Courier New"`, "f", [10]float64{9.6015625, -1, 9, 13, 5, 12, 0, 10.399999618530273, 0, -5}},
		{`bold 16px Arial`, "Hello", [10]float64{39.1171875, -1, 39.34375, 14, 3, 12, 1, 11.199999809265137, 0, -3}},
		{`bold 16px Arial`, "g", [10]float64{9.7734375, 0, 9, 14, 3, 9, 4, 11.199999809265137, 0, -3}},
		{`bold 16px Arial`, " ", [10]float64{4.4453125, 0, 0, 14, 3, 0, 0, 11.199999809265137, 0, -3}},
		{`bold 16px Arial`, "Éj", [10]float64{15.1171875, -1, 14.671875, 14, 3, 15, 4, 11.199999809265137, 0, -3}},
		{`bold 16px Arial`, "AVA", [10]float64{31.40625, 0, 31.8515625, 14, 3, 12, 0, 11.199999809265137, 0, -3}},
		{`bold 16px Arial`, "_", [10]float64{8.8984375, 1, 10, 14, 3, -1, 2, 11.199999809265137, 0, -3}},
		{`bold 16px Arial`, "—", [10]float64{16, 0, 16, 14, 3, 6, -3, 11.199999809265137, 0, -3}},
		{`bold 16px Arial`, "f", [10]float64{5.328125, 0, 6, 14, 3, 12, 0, 11.199999809265137, 0, -3}},
		{`italic 48px Arial`, "Hello", [10]float64{109.3828125, -1, 108.6875, 43, 10, 35, 1, 34.400001525878906, 0, -10}},
		{`italic 48px Arial`, "g", [10]float64{26.6953125, 0, 27, 43, 10, 26, 10, 34.400001525878906, 0, -10}},
		{`italic 48px Arial`, " ", [10]float64{13.3359375, 0, 0, 43, 10, 0, 0, 34.400001525878906, 0, -10}},
		{`italic 48px Arial`, "Éj", [10]float64{42.6796875, -1, 44.015625, 43, 10, 42, 10, 34.400001525878906, 0, -10}},
		{`italic 48px Arial`, "AVA", [10]float64{90.75, 3, 88.734375, 43, 10, 34, 0, 34.400001525878906, 0, -10}},
		{`italic 48px Arial`, "_", [10]float64{26.6953125, 4, 24, 43, 10, -4, 6, 34.400001525878906, 0, -10}},
		{`italic 48px Arial`, "—", [10]float64{48, 1, 49, 43, 10, 14, -10, 34.400001525878906, 0, -10}},
		{`italic 48px Arial`, "f", [10]float64{13.3359375, -1, 18, 43, 10, 35, 0, 34.400001525878906, 0, -10}},
		{`10px Arial`, "Hello", [10]float64{22.7880859375, 0, 23.2265625, 9, 2, 8, 1, 7.199999809265137, 0, -2}},
		{`10px Arial`, "g", [10]float64{5.5615234375, 0, 5, 9, 2, 6, 3, 7.199999809265137, 0, -2}},
		{`10px Arial`, " ", [10]float64{2.7783203125, 0, 0, 9, 2, 0, 0, 7.199999809265137, 0, -2}},
		{`10px Arial`, "Éj", [10]float64{8.8916015625, 0, 8.669921875, 9, 2, 9, 3, 7.199999809265137, 0, -2}},
		{`10px Arial`, "AVA", [10]float64{18.525390625, 0, 18.85546875, 9, 2, 7, 0, 7.199999809265137, 0, -2}},
		{`10px Arial`, "_", [10]float64{5.5615234375, 1, 6, 9, 2, -1, 2, 7.199999809265137, 0, -2}},
		{`10px Arial`, "—", [10]float64{10, 0, 10, 9, 2, 3, -2, 7.199999809265137, 0, -2}},
		{`10px Arial`, "f", [10]float64{2.7783203125, 0, 3, 9, 2, 8, 0, 7.199999809265137, 0, -2}},
		{`48px Arial`, "Hello", [10]float64{109.3828125, -3, 107.6875, 43, 10, 35, 1, 34.400001525878906, 0, -10}},
		{`48px Arial`, "g", [10]float64{26.6953125, -2, 24, 43, 10, 26, 10, 34.400001525878906, 0, -10}},
		{`48px Arial`, " ", [10]float64{13.3359375, 0, 0, 43, 10, 0, 0, 34.400001525878906, 0, -10}},
		{`48px Arial`, "Éj", [10]float64{42.6796875, -3, 40.015625, 43, 10, 42, 10, 34.400001525878906, 0, -10}},
		{`48px Arial`, "AVA", [10]float64{88.921875, 0, 88.90625, 43, 10, 34, 0, 34.400001525878906, 0, -10}},
		{`48px Arial`, "_", [10]float64{26.6953125, 1, 28, 43, 10, -6, 10, 34.400001525878906, 0, -10}},
		{`48px Arial`, "—", [10]float64{48, 0, 48, 43, 10, 14, -10, 34.400001525878906, 0, -10}},
		{`48px Arial`, "f", [10]float64{13.3359375, 0, 14, 43, 10, 35, 0, 34.400001525878906, 0, -10}},
		{`7.5px Arial`, "Hello", [10]float64{17.091064453125, 0, 16.919921875, 7, 2, 6, 1, 5.599999904632568, 0, -2}},
		{`7.5px Arial`, "g", [10]float64{4.171142578125, 0, 4, 7, 2, 5, 2, 5.599999904632568, 0, -2}},
		{`7.5px Arial`, " ", [10]float64{2.083740234375, 0, 0, 7, 2, 0, 0, 5.599999904632568, 0, -2}},
		{`7.5px Arial`, "Éj", [10]float64{6.668701171875, 0, 7.00244140625, 7, 2, 7, 2, 5.599999904632568, 0, -2}},
		{`7.5px Arial`, "AVA", [10]float64{13.89404296875, 0, 13.8916015625, 7, 2, 6, 0, 5.599999904632568, 0, -2}},
		{`7.5px Arial`, "_", [10]float64{4.171142578125, 1, 5, 7, 2, -1, 2, 5.599999904632568, 0, -2}},
		{`7.5px Arial`, "—", [10]float64{7.5, 0, 8, 7, 2, 3, -1, 5.599999904632568, 0, -2}},
		{`7.5px Arial`, "f", [10]float64{2.083740234375, 0, 3, 7, 2, 6, 0, 5.599999904632568, 0, -2}},
	} {
		var got [10]float64
		jsonEval(t, p, `g.font = `+jsQuote(tc.font)+`; `+metricsJS+`(g.measureText(`+jsQuote(tc.text)+`))`, &got)
		checkMetrics(t, tc.font+" "+jsQuote(tc.text), got, tc.want)
	}
	if got := eval(t, p, `'emHeightAscent' in TextMetrics.prototype`); got != "false" {
		t.Errorf("TextMetrics has emHeightAscent: %s (Chrome's lacks it)", got)
	}
}

// textBaseline, textAlign and direction move the metrics' origin.
func TestCanvasMeasureTextAlignment(t *testing.T) {
	p := newCanvasPage(t, `<canvas id=c></canvas><script>const g = c.getContext('2d'); g.font = '20px Arial';</script>`)
	for _, tc := range []struct {
		set  string
		want [10]float64
	}{
		{`g.textBaseline = 'top'`, [10]float64{36.689453125, -1, 35.56640625, 2.484375, 19.515625, -0.515625, 20.515625, -1.115625, -15.515625, -19.515625}},
		{`g.textBaseline = 'hanging'`, [10]float64{36.689453125, -1, 35.56640625, 3.6, 18.4, 0.6, 19.4, 0, -14.4, -18.4}},
		{`g.textBaseline = 'middle'`, [10]float64{36.689453125, -1, 35.56640625, 12.484375, 9.515625, 9.484375, 10.515625, 8.884375, -5.515625, -9.515625}},
		{`g.textBaseline = 'alphabetic'`, [10]float64{36.689453125, -1, 35.56640625, 18, 4, 15, 5, 14.4, 0, -4}},
		{`g.textBaseline = 'ideographic'`, [10]float64{36.689453125, -1, 35.56640625, 22, 0, 19, 1, 18.4, 4, 0}},
		{`g.textBaseline = 'bottom'`, [10]float64{36.689453125, -1, 35.56640625, 22.484375, -0.484375, 19.484375, 0.515625, 18.884375, 4.484375, 0.484375}},
		{`g.textBaseline = 'alphabetic'; g.textAlign = 'right'`, [10]float64{36.689453125, 35.689453125, -1.123046875, 18, 4, 15, 5, 14.4, 0, -4}},
		{`g.textAlign = 'center'`, [10]float64{36.689453125, 17.3447265625, 17.2216796875, 18, 4, 15, 5, 14.4, 0, -4}},
		{`g.textAlign = 'start'; g.direction = 'rtl'`, [10]float64{36.689453125, 35.689453125, -1.123046875, 18, 4, 15, 5, 14.4, 0, -4}},
		{`g.textAlign = 'end'`, [10]float64{36.689453125, -1, 35.56640625, 18, 4, 15, 5, 14.4, 0, -4}},
		{`g.textAlign = 'left'`, [10]float64{36.689453125, -1, 35.56640625, 18, 4, 15, 5, 14.4, 0, -4}},
	} {
		var got [10]float64
		jsonEval(t, p, tc.set+`; `+metricsJS+`(g.measureText('Hég'))`, &got)
		checkMetrics(t, tc.set, got, tc.want)
	}
}

// Kerning (word by word by default), spacing and synthesized small
// capitals change the advance as in Chrome.
func TestCanvasMeasureTextTypesetting(t *testing.T) {
	p := newCanvasPage(t, `<canvas id=c></canvas><script>const g = c.getContext('2d');</script>`)
	for _, tc := range []struct {
		set, text string
		want      [2]float64 // width, actualBoundingBoxRight
	}{
		{`g.font = '40px Arial'; g.fontKerning = 'auto'`, "AVATAR To", [2]float64{201.5234375, -1}},
		{`g.fontKerning = 'normal'`, "AVATAR To", [2]float64{200.80078125, -1}},
		{`g.fontKerning = 'none'`, "AVATAR To", [2]float64{217.83203125, -1}},
		{`g.fontKerning = 'auto'; g.font = '20px Arial'; g.letterSpacing = '2px'`, "Hello world", [2]float64{120.92578125, 117.802734375}},
		{`g.letterSpacing = '0px'; g.wordSpacing = '5px'`, "Hello world", [2]float64{103.92578125, 102.802734375}},
		{`g.letterSpacing = '1.5px'; g.wordSpacing = '3px'`, "Hello world", [2]float64{118.42578125, 115.802734375}},
		{`g.letterSpacing = '0.1em'; g.wordSpacing = '0px'`, "Hello world", [2]float64{120.92578125, 117.802734375}},
		{`g.letterSpacing = '-1px'`, "Hello world", [2]float64{87.92578125, 87.802734375}},
		{`g.letterSpacing = '1pt'`, "Hello world", [2]float64{113.59239196777344, 111.13601684570312}},
		{`g.letterSpacing = '0px'; g.font = '40px Arial'; g.fontVariantCaps = 'small-caps'`, "Hello", [2]float64{100.486328125, -1}},
	} {
		var got [2]float64
		jsonEval(t, p, tc.set+`; (m => JSON.stringify([m.width, m.actualBoundingBoxRight]))(g.measureText(`+jsQuote(tc.text)+`))`, &got)
		if !near(got[0], tc.want[0]) || tc.want[1] >= 0 && !near(got[1], tc.want[1]) {
			t.Errorf("%s: %q width, right %v, want %v", tc.set, tc.text, got, tc.want)
		}
	}
	if got := eval(t, p, `g.font`); got != "small-caps 40px Arial" {
		t.Errorf("font with fontVariantCaps small-caps = %q", got)
	}
}

// The font attribute: a CSS font shorthand, serialized as Chrome does.
func TestCanvasFontAttribute(t *testing.T) {
	p := newCanvasPage(t, `<canvas id=c></canvas><canvas id=big style="font-size: 30px"></canvas>
		<script>const g = c.getContext('2d');</script>`)
	for in, want := range map[string]string{
		"bold 20px Arial":                      "bold 20px Arial",
		"italic bold 12px/30px Georgia, serif": "italic bold 12px Georgia, serif",
		"1em Arial":                            "16px Arial",
		"150% Arial":                           "24px Arial",
		"larger Arial":                         "19.2px Arial",
		"medium serif":                         "16px serif",
		"small-caps italic 400 12px/2 Unknown Font, sans-serif": `italic small-caps 12px "Unknown Font", sans-serif`,
		"condensed 20px Arial":                   "20px Arial",
		"300 20px Arial":                         "300 20px Arial",
		"bolder 20px Arial":                      "bold 20px Arial",
		"lighter 20px Arial":                     "100 20px Arial",
		"oblique 20px Arial":                     "italic 20px Arial",
		`20px "Times New Roman"`:                 `20px "Times New Roman"`,
		"20px 'Times New Roman', serif":          `20px "Times New Roman", serif`,
		"12pt Arial":                             "16px Arial",
		"1in Arial":                              "96px Arial",
		"10Q Arial":                              "9.44882px Arial",
		"20px -webkit-body":                      "20px -webkit-body",
		"20px inherit":                           "10px sans-serif",
		"20px Arial, inherit":                    "10px sans-serif",
		"normal normal normal normal 20px Arial": "20px Arial",
		"700 italic 20px a b":                    `italic bold 20px "a b"`,
		"20.5px Arial":                           "20.5px Arial",
		"0px Arial":                              "0px Arial",
		"20px  Arial ,  serif":                   "20px Arial, serif",
		"bold":                                   "10px sans-serif",
		"20px":                                   "10px sans-serif",
		"1.5e1px Arial":                          "15px Arial",
		"calc(10px + 5px) Arial":                 "15px Arial",
		`10px "A\"B"`:                            `10px "A\"B"`,
		"ultra-expanded 10px x":                  "10px x",
		"10px SANS-SERIF":                        "10px sans-serif",
		"10px Sans-Serif, MONOSPACE":             "10px sans-serif, monospace",
		"Italic BOLD 10PX Arial":                 "italic bold 10px Arial",
		"1rem Arial":                             "16px Arial",
		"xx-small Arial":                         "9px Arial",
	} {
		if got := eval(t, p, `g.font = '10px sans-serif'; g.font = `+jsQuote(in)+`; g.font`); got != want {
			t.Errorf("font = %q: %q, want %q", in, got, want)
		}
	}
	for src, want := range map[string]string{
		`(x => { x.font = '2em Arial'; return x.font })(big.getContext('2d'))`:                                                                         "60px Arial",
		`(x => { x.font = 'larger Arial'; return x.font })(big.getContext('2d'))`:                                                                      "36px Arial",
		`(x => { x.font = '50% Arial'; return x.font })(big.getContext('2d'))`:                                                                         "15px Arial",
		`(x => { x.font = '2em Arial'; return x.font })(Object.assign(document.createElement('canvas'), {style: 'font-size: 30px'}).getContext('2d'))`: "20px Arial",
		`(x => { x.font = '2em Arial'; return x.font })(new OffscreenCanvas(1, 1).getContext('2d'))`:                                                   "20px Arial",
		`(x => { x.font = 'condensed small-caps 20px Arial'; return x.fontStretch + ' ' + x.fontVariantCaps })(g)`:                                     "condensed small-caps",
	} {
		if got := eval(t, p, src); got != want {
			t.Errorf("%s = %q, want %q", src, got, want)
		}
	}
}

// fontFiles reads the fonts scout embeds, for a site that serves them.
func fontFile(t *testing.T, name string) []byte {
	t.Helper()
	f, err := os.Open("../layout/font/fonts/" + name + ".ttf.gz")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// woffEncode wraps an OpenType font in WOFF 1.0.
func woffEncode(otf []byte) []byte {
	n := int(binary.BigEndian.Uint16(otf[4:]))
	var dir, body bytes.Buffer
	for i := 0; i < n; i++ {
		rec := otf[12+16*i:]
		off, ln := binary.BigEndian.Uint32(rec[8:]), binary.BigEndian.Uint32(rec[12:])
		data := otf[off : off+ln]
		var z bytes.Buffer
		zw := zlib.NewWriter(&z)
		_, _ = zw.Write(data)
		_ = zw.Close()
		comp := z.Bytes()
		if len(comp) >= len(data) {
			comp = data
		}
		dir.Write(rec[:4])
		for _, v := range []uint32{uint32(44 + 20*n + body.Len()), uint32(len(comp)), uint32(len(data)), binary.BigEndian.Uint32(rec[4:])} {
			_ = binary.Write(&dir, binary.BigEndian, v)
		}
		body.Write(comp)
		for body.Len()%4 != 0 {
			body.WriteByte(0)
		}
	}
	var head bytes.Buffer
	head.WriteString("wOFF")
	head.Write(otf[:4])
	for _, v := range []uint32{uint32(44 + dir.Len() + body.Len()), uint32(n) << 16, uint32(len(otf)), 1 << 16, 0, 0, 0, 0, 0} {
		_ = binary.Write(&head, binary.BigEndian, v)
	}
	return append(append(head.Bytes(), dir.Bytes()...), body.Bytes()...)
}

// A site's web fonts: @font-face faces load when a canvas's text or
// document.fonts.load() needs them, a source that fails (a missing WOFF2)
// gives way to the next (a WOFF), faces split by unicode-range compose,
// and a FontFace made from a buffer is used once added to document.fonts.
// Chrome's values.
func TestCanvasWebFont(t *testing.T) {
	mono, bold, serif := fontFile(t, "LiberationMono-Regular"), fontFile(t, "LiberationMono-Bold"), fontFile(t, "LiberationSerif-Regular")
	// Noto Serif as Google Fonts serves it in WOFF2 and in WOFF 1.0
	noto2, noto1 := notoFile(t, "woff2"), notoFile(t, "woff")
	var mu sync.Mutex
	var fetched []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body []byte
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html")
			_, _ = io.WriteString(w, `<!DOCTYPE html><meta charset=utf-8>
<style>
@font-face { font-family: Webby; src: url(missing.woff2) format("woff2"), url(mono.woff) format("woff"); }
@font-face { font-family: Webby; font-weight: bold; src: url(mono-bold.ttf); }
@font-face { font-family: Ranged; src: url(mono.ttf); unicode-range: U+0000-007F; }
@font-face { font-family: Ranged; src: url(serif.ttf); unicode-range: U+80-24F; }
@font-face { font-family: Twoff; src: url(noto.woff2) format("woff2"); }
@font-face { font-family: Woffy; src: url(noto.woff) format("woff"); }
</style><canvas id=c></canvas><script>
const R = window.R = {};
const g = c.getContext('2d');
const W = (f, s) => { g.font = f; return g.measureText(s).width; };
const M = (f, s) => { g.font = f; const m = g.measureText(s); return [m.width, m.actualBoundingBoxLeft, m.actualBoundingBoxRight, m.fontBoundingBoxAscent, m.fontBoundingBoxDescent, m.actualBoundingBoxAscent, m.actualBoundingBoxDescent]; };
R.checkBefore = document.fonts.check('16px Webby');
R.before = W('16px Webby', 'Hello, world!');
(async () => {
  await document.fonts.load('16px Webby');
  R.checkAfter = document.fonts.check('16px Webby');
  R.after = W('16px Webby', 'Hello, world!');
  R.metrics = M('16px Webby', 'Hello');
  R.checkBold = document.fonts.check('bold 16px Webby');
  await document.fonts.load('bold 16px Webby');
  R.bold = M('bold 16px Webby', 'Hello');
  W('16px Ranged', 'aé');
  R.rangedStatus = document.fonts.status;
  await document.fonts.ready;
  R.ranged = W('16px Ranged', 'aé');
  R.rangedA = W('16px Ranged', 'a');
  const buf = await (await fetch('serif.ttf')).arrayBuffer();
  const face = new FontFace('Buffy', buf); document.fonts.add(face);
  R.buffyStatus = face.status;
  R.buffy = W('16px Buffy', 'Hello');
  R.status = document.fonts.status;
  R.range = document.styleSheets[0].cssRules[2].cssText;
  R.twoffBefore = W('16px Twoff', 'Wimbledon');
  await document.fonts.load('16px Twoff');
  await document.fonts.load('16px Woffy');
  R.twoff = M('16px Twoff', 'Wimbledon');
  R.woffy = M('16px Woffy', 'Wimbledon');
  R.done = true;
})().catch((e) => { R.error = String(e); R.done = true; });
</script>`)
			return
		case "/mono.woff":
			body = woffEncode(mono)
		case "/mono-bold.ttf":
			body = bold
		case "/mono.ttf":
			body = mono
		case "/serif.ttf":
			body = serif
		case "/noto.woff2":
			body = noto2
		case "/noto.woff":
			body = noto1
		default:
			http.NotFound(w, r)
		}
		mu.Lock()
		fetched = append(fetched, r.URL.Path+" "+r.Header.Get("Sec-Fetch-Dest"))
		mu.Unlock()
		_, _ = w.Write(body)
	}))
	defer srv.Close()
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.Navigate(ctx, srv.URL); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Second); eval(t, p, `!!R.done`) != "true"; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the script did not finish: %s", eval(t, p, `JSON.stringify(R)`))
		}
	}
	var r struct {
		Error                          string
		CheckBefore, CheckAfter        bool
		CheckBold                      bool
		Before, After, Ranged, RangedA float64
		Buffy                          float64
		Metrics, Bold                  []float64
		TwoffBefore                    float64
		Twoff, Woffy                   []float64
		RangedStatus, BuffyStatus      string
		Status, Range                  string
	}
	jsonEval(t, p, `JSON.stringify(R)`, &r)
	if r.Error != "" {
		t.Fatal(r.Error)
	}
	// before it loads, text falls back to the face element text in an
	// unknown family uses
	if !near(r.Before, 88.03125) {
		t.Errorf("width before the font loaded = %v, want the fallback's (Arial's) 88.03125", r.Before)
	}
	if r.CheckBefore || !r.CheckAfter || r.CheckBold {
		t.Errorf("document.fonts.check before, after loading, of the bold face: %v %v %v, want false true false", r.CheckBefore, r.CheckAfter, r.CheckBold)
	}
	want := []float64{48.0078125, -1, 47.40625, 13, 5, 12, 1}
	if !near(r.After, 124.8203125) {
		t.Errorf("width of the web font = %v, want 124.8203125", r.After)
	}
	for i := range want {
		if len(r.Metrics) != len(want) || !near(r.Metrics[i], want[i]) || len(r.Bold) != len(want) || !near(r.Bold[i], want[i]) {
			t.Errorf("metrics of the web font = %v, bold %v; want %v", r.Metrics, r.Bold, want)
			break
		}
	}
	if !near(r.Ranged, 16.703125) || !near(r.RangedA, 9.6015625) || r.RangedStatus != "loading" {
		t.Errorf("unicode-range faces: 'aé' %v, 'a' %v (status %q while loading); want 16.703125, 9.6015625 (loading)", r.Ranged, r.RangedA, r.RangedStatus)
	}
	if !near(r.Buffy, 35.546875) || r.BuffyStatus != "loaded" || r.Status != "loaded" {
		t.Errorf("FontFace from a buffer: width %v, status %q, set %q; want 35.546875, loaded, loaded", r.Buffy, r.BuffyStatus, r.Status)
	}
	if !strings.Contains(r.Range, "unicode-range: U+0-7F;") {
		t.Errorf("the @font-face rule serializes as %q, want unicode-range: U+0-7F", r.Range)
	}
	// a face with only a WOFF2 source measures in its font once loaded: as
	// the same font does from WOFF 1.0, not as the fallback did
	if !near(r.TwoffBefore, 80.03125) || len(r.Twoff) != 7 || !slices.Equal(r.Twoff, r.Woffy) || math.Abs(r.Twoff[0]-r.TwoffBefore) < 1 {
		t.Errorf("the WOFF2 face measures 'Wimbledon' %v (%v before it loaded), want its WOFF's %v (the fallback's 80.03125 before)", r.Twoff, r.TwoffBefore, r.Woffy)
	}
	mu.Lock()
	defer mu.Unlock()
	got := strings.Join(fetched, ", ")
	for _, want := range []string{"/missing.woff2 font", "/mono.woff font", "/mono-bold.ttf font", "/mono.ttf font", "/serif.ttf font", "/noto.woff2 font", "/noto.woff font"} {
		if !strings.Contains(got, want) {
			t.Errorf("requests %q lack %q", got, want)
		}
	}
}

// notoFile reads layout/font's Noto Serif test font in WOFF2 or WOFF.
func notoFile(t *testing.T, ext string) []byte {
	t.Helper()
	b, err := os.ReadFile("../layout/font/testdata/woff/notoserif-latin." + ext)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// inkBox is the box of a canvas's pixels whose channel ch exceeds 40.
const inkBoxJS = `function inkBox(x, w, h, ch = 3) {
  const d = x.getImageData(0, 0, w, h).data;
  let x0 = w, y0 = h, x1 = -1, y1 = -1;
  for (let y = 0; y < h; y++) for (let i = 0; i < w; i++) if (d[(y * w + i) * 4 + ch] > 40) { x0 = Math.min(x0, i); y0 = Math.min(y0, y); x1 = Math.max(x1, i); y1 = Math.max(y1, y); }
  return x1 < 0 ? [] : [x0, y0, x1 + 1, y1 + 1];
}`

// fillText and strokeText leave their ink where Chrome's does (within a
// pixel: rasterizing differs at the edges).
func TestCanvasFillTextInk(t *testing.T) {
	p := newCanvasPage(t, `<script>`+inkBoxJS+`
function draw(fn) {
  const cv = document.createElement('canvas'); cv.width = 200; cv.height = 80;
  const x = cv.getContext('2d'); x.font = '20px Arial'; fn(x);
  return JSON.stringify(inkBox(x, 200, 80));
}</script>`)
	for _, tc := range []struct {
		draw string
		want []int // x0, y0, x1, y1 Chrome's
	}{
		{`x.fillText('Hello', 10, 40)`, []int{11, 25, 55, 41}},
		{`x.textAlign = 'center'; x.fillText('Hello', 100, 40)`, []int{79, 25, 122, 41}},
		{`x.textAlign = 'right'; x.fillText('Hello', 100, 40)`, []int{56, 25, 100, 41}},
		{`x.direction = 'rtl'; x.textAlign = 'end'; x.fillText('Hello', 100, 40)`, []int{101, 25, 145, 41}},
		{`x.direction = 'rtl'; x.fillText('Hello', 100, 40)`, []int{56, 25, 100, 41}},
		{`x.textBaseline = 'top'; x.fillText('Hello', 10, 10)`, []int{11, 11, 55, 27}},
		{`x.textBaseline = 'middle'; x.fillText('Hello', 10, 40)`, []int{11, 31, 55, 47}},
		{`x.textBaseline = 'bottom'; x.fillText('Hello', 10, 40)`, []int{11, 21, 55, 37}},
		{`x.textBaseline = 'hanging'; x.fillText('Hello', 10, 40)`, []int{11, 39, 55, 55}},
		{`x.textBaseline = 'ideographic'; x.fillText('Hgy', 10, 40)`, []int{11, 22, 46, 41}},
		{`x.fillText('Hello world', 10, 40, 50)`, []int{10, 25, 60, 40}},
		{`x.textAlign = 'center'; x.fillText('Hello world', 100, 40, 50)`, []int{75, 25, 125, 40}},
		{`x.fillText('Hello', 10, 40, 500)`, []int{11, 25, 55, 41}},
		{`x.fillText('Hello', 10, 40, 0)`, nil},
		{`x.translate(50, 10); x.rotate(Math.PI / 2); x.fillText('Hello', 0, 0)`, []int{50, 11, 65, 55}},
		{`x.scale(2, 1); x.fillText('Hi', 10, 40)`, []int{23, 25, 56, 40}},
		{`x.lineWidth = 4; x.strokeText('Hello', 10, 40)`, []int{9, 23, 57, 43}},
		{`x.font = '60px Arial'; x.fillText('Wg', 5, 60)`, []int{5, 18, 92, 73}},
		{`x.font = '20px "Courier New"'; x.fillText('Hello', 10, 40)`, []int{11, 25, 69, 41}},
		{`x.letterSpacing = '5px'; x.fillText('Hello', 10, 40)`, []int{11, 25, 75, 41}},
		{`x.fillText('He\nllo', 10, 40)`, []int{11, 25, 61, 41}},
		{`x.font = '40px "Courier New"'; x.fillText('l', 20, 50)`, []int{25, 21, 42, 50}},
		{`x.font = 'italic 40px "Courier New"'; x.fillText('l', 20, 50)`, []int{31, 21, 43, 50}}, // synthesized
		{`x.font = 'bold 40px "Courier New"'; x.fillText('l', 20, 50)`, []int{24, 20, 43, 51}},
		{`x.fontVariantCaps = 'small-caps'; x.fillText('Hello', 10, 40)`, []int{11, 26, 60, 41}},
		{`x.font = '20px Arial'; x.fillText('', 10, 40)`, nil},
	} {
		var got []int
		jsonEval(t, p, `draw(x => { `+tc.draw+` })`, &got)
		ok := len(got) == len(tc.want)
		for i := 0; ok && i < len(got); i++ {
			ok = iabs(got[i]-tc.want[i]) <= 1
		}
		if !ok {
			t.Errorf("%s: ink %v, want %v", tc.draw, got, tc.want)
		}
	}
}

func iabs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// Text goes through the drawing model: fill style, global alpha,
// shadows, compositing, clipping; and shows in screenshots.
func TestCanvasFillTextPaint(t *testing.T) {
	p := newCanvasPage(t, `<body style="margin:0"><canvas id=c width=100 height=60></canvas><script>`+inkBoxJS+`
const R = {};
const cv = document.createElement('canvas'); cv.width = 100; cv.height = 60;
const x = cv.getContext('2d'); x.font = '40px Arial';
x.fillStyle = 'rgb(0, 128, 255)'; x.globalAlpha = 0.5; x.fillText('I', 10, 45);
{ const d = x.getImageData(0, 0, 100, 60).data; let best = 0; for (let i = 0; i < d.length; i += 4) if (d[i + 3] > best) { best = d[i + 3]; R.alpha = [d[i], d[i + 1], d[i + 2], d[i + 3]]; } }
x.reset(); x.font = '40px Arial'; x.shadowColor = 'red'; x.shadowOffsetX = 30; x.fillStyle = 'blue'; x.fillText('I', 10, 45);
R.red = inkBox(x, 100, 60, 0); R.blue = inkBox(x, 100, 60, 2);
x.reset(); x.fillRect(0, 0, 100, 60); x.globalCompositeOperation = 'destination-out'; x.font = '40px Arial'; x.fillText('I', 10, 45);
{ const d = x.getImageData(0, 0, 100, 60).data; R.cleared = 0; for (let i = 3; i < d.length; i += 4) if (d[i] < 128) R.cleared++; }
x.reset(); x.font = '40px Arial'; x.rect(0, 0, 100, 30); x.clip(); x.fillText('I', 10, 45);
R.clipped = inkBox(x, 100, 60);
const y = c.getContext('2d'); y.font = '40px Arial'; y.fillStyle = 'rgb(255, 0, 0)'; y.fillText('I', 10, 45);
</script>`)
	var r struct {
		Alpha     []int
		Red, Blue []int
		Cleared   int
		Clipped   []int
	}
	jsonEval(t, p, `JSON.stringify(R)`, &r)
	if len(r.Alpha) != 4 || r.Alpha[0] != 0 || iabs(r.Alpha[1]-128) > 1 || r.Alpha[2] != 255 || iabs(r.Alpha[3]-128) > 1 {
		t.Errorf("text at globalAlpha 0.5 = %v, want [0 128 255 128]", r.Alpha)
	}
	if len(r.Red) != 4 || len(r.Blue) != 4 || r.Red[0]-r.Blue[0] != 30 || iabs(r.Blue[0]-13) > 1 || iabs(r.Blue[1]-17) > 1 {
		t.Errorf("shadow %v of text %v: want the text at [13 17 18 45], the shadow 30px right", r.Red, r.Blue)
	}
	if r.Cleared < 70 || r.Cleared > 100 {
		t.Errorf("destination-out text cleared %d pixels, want about Chrome's 84", r.Cleared)
	}
	if len(r.Clipped) != 4 || r.Clipped[3] != 30 {
		t.Errorf("clipped text ink %v, want it to end at y 30", r.Clipped)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	img, err := p.ScreenshotImage(ctx, ScreenshotOptions{Selector: "#c"})
	if err != nil {
		t.Fatal(err)
	}
	var ink image.Rectangle
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if c := img.RGBAAt(x, y); c.R > 200 && c.G < 60 && c.B < 60 {
				ink = ink.Union(image.Rect(x, y, x+1, y+1))
			}
		}
	}
	if want := image.Rect(13, 17, 18, 45); ink.Empty() || iabs(ink.Min.X-want.Min.X) > 1 || iabs(ink.Min.Y-want.Min.Y) > 1 || iabs(ink.Max.X-want.Max.X) > 1 || iabs(ink.Max.Y-want.Max.Y) > 1 {
		t.Errorf("screenshot: red text at %v, want %v", ink, want)
	}
}

// Emoji in canvas text: set in the installed Noto Color Emoji and drawn
// in its colors at the fill style's alpha, as Chrome 158 on Linux does
// (fingerprinting scripts hash such pixels).
func TestCanvasEmoji(t *testing.T) {
	if e := font.EmojiFont(); e == nil || e.Name() != "NotoColorEmoji" {
		t.Skip("Noto Color Emoji is not installed")
	}
	p := newCanvasPage(t, `<canvas id=c width=200 height=100></canvas><script>const g = c.getContext('2d');</script>`)
	for _, tc := range []struct {
		font, text string
		want       [10]float64
	}{
		{`16px Arial`, "😀", [10]float64{19.963302612304688, 0, 20, 14, 3, 15, 4, 11.199999809265137, 0, -3}},
		{`12px Arial`, "👨‍👩‍👧", [10]float64{14.97247314453125, 0, 15, 11, 3, 12, 3, 8.800000190734863, 0, -3}},
		{`16px Arial`, "a😀b", [10]float64{37.76017761230469, 0, 37.86174011230469, 14, 3, 15, 4, 11.199999809265137, 0, -3}},
		{`16px emoji`, "😀", [10]float64{20, 0, 20, 15, 4, 15, 4, 12, 0, -4}},
		{`100px Arial`, "🇨🇭", [10]float64{124.7706298828125, 0, 125, 91, 21, 93, 25, 72.80000305175781, 0, -21}},
	} {
		var got [10]float64
		jsonEval(t, p, `g.font = `+jsQuote(tc.font)+`; `+metricsJS+`(g.measureText(`+jsQuote(tc.text)+`))`, &got)
		checkMetrics(t, tc.font+" "+jsQuote(tc.text), got, tc.want)
	}
	var px struct{ Face, Mouth, Half, None []int }
	jsonEval(t, p, `g.font = '48px Arial'; g.fillText('😀', 10, 60);
		g.fillStyle = 'rgba(0,0,0,0.5)'; g.fillText('😀', 100, 60);
		const at = (a, b) => [...g.getImageData(a, b, 1, 1).data];
		JSON.stringify({face: at(40, 43), mouth: at(40, 60), half: at(130, 43), none: at(5, 5)})`, &px)
	for _, tc := range []struct {
		name      string
		got, want []int
	}{
		{"face", px.Face, []int{253, 224, 48, 255}}, {"mouth", px.Mouth, []int{243, 162, 79, 255}},
		{"half alpha", px.Half, []int{253, 223, 48, 128}}, {"background", px.None, []int{0, 0, 0, 0}},
	} {
		ok := len(tc.got) == 4
		for i := 0; ok && i < 4; i++ {
			ok = iabs(tc.got[i]-tc.want[i]) <= 3
		}
		if !ok {
			t.Errorf("%s: %v, want Chrome's %v", tc.name, tc.got, tc.want)
		}
	}
}
