package browser

import (
	"strings"
	"testing"
)

// The expected numbers are Chromium's: a container's height and where each
// child is.
func TestColumnHeightAndWrap(t *testing.T) {
	for _, c := range []struct {
		name, css, kids, want string // kids: . a block of 20px, s one that spans, c and p ones after a forced break
	}{
		{"one", "columns:1;column-wrap:wrap", ".......", "170 0,0 0,20 0,40 0,70 0,90 0,120 0,140"},
		{"auto wraps with a height", "columns:1", ".......", "170 0,0 0,20 0,40 0,70 0,90 0,120 0,140"},
		{"nowrap", "columns:1;column-wrap:nowrap", ".....", "50 0,0 0,20 0,0 320,10 320,30"},
		{"two", "columns:2", ".......", "110 0,0 0,20 0,0 160,10 160,30 0,60 0,80"},
		{"last row balances", "columns:2;column-fill:balance", "..", "50 0,0 160,0"},
		{"normal gap", "columns:1;row-gap:normal", "....", "116 0,0 0,20 0,40 0,76"},
		{"fixed height", "columns:1;height:80px", ".....", "80 0,0 0,20 0,40 0,70 0,90"},
		{"column break", "columns:1", ".c.", "110 0,0 0,60 0,80"},
		{"breaks go to the next column, then row", "columns:2", ".cc.", "110 0,0 160,0 0,60 0,80"},
		{"spanning after rows", "columns:2", "......s..", "110 0,0 0,20 0,0 160,10 160,30 0,60 0,70 0,90 160,90"},
		{"spanning on another row", "columns:2", ".....s...", "110 0,0 0,20 0,0 160,10 160,30 0,60 0,80 0,80 160,90"},
		{"several spanning", "columns:2", "....sss.", "170 0,0 0,20 160,0 160,20 0,60 0,80 0,120 0,140"},
	} {
		var kids strings.Builder
		for _, k := range c.kids {
			kids.WriteString(`<div style="height:20px;` + map[rune]string{'s': "column-span:all", 'c': "break-before:column"}[k] + `"></div>`)
		}
		p := columnPage(t, `<body style="margin:0"><div id=c style="width:300px;`+strings.Replace(c.css+";", ";", ";column-gap:20px;row-gap:10px;column-height:50px;column-fill:auto;", 1)+`">`+kids.String()+`</div>`)
		got := eval(t, p, `(()=>{const b=c.getBoundingClientRect();return b.height+' '+[...c.children].map(x=>{const r=x.getBoundingClientRect();return r.x+','+r.y}).join(' ')})()`)
		if got != c.want {
			t.Errorf("%s:\n got %s\nwant %s", c.name, got, c.want)
		}
	}
	p := columnPage(t, `<div id=c style="columns:2 100px / 60px"></div>`)
	if got := eval(t, p, `(()=>{const s=getComputedStyle(c);return [s.columns,s.columnWrap,s.columnHeight,CSS.supports('columns','2 / 50px'),CSS.supports('column-height','50%')].join('|')})()`); got != "100px 2 / 60px|auto|60px|true|false" {
		t.Errorf("styles: %s", got)
	}
}

func columnPage(t *testing.T, src string) *Page {
	t.Helper()
	_, p := newTestPage(t)
	if err := p.SetContent(t.Context(), src); err != nil {
		t.Fatal(err)
	}
	return p
}

// Collapsed borders belong to the table, and go with its rows to the
// columns those are in.
func TestCollapsedBordersInColumns(t *testing.T) {
	p := columnPage(t, `<body style="margin:0;background:white"><div style="width:220px;columns:2;column-gap:20px;height:60px;column-fill:auto"><table style="border-collapse:collapse;width:100px">`+
		strings.Repeat(`<tr><td style="border:2px solid red;padding:0;height:18px"></td></tr>`, 5)+`</table></div>`)
	p.SetViewport(300, 200)
	img, err := p.ScreenshotImage(t.Context(), ScreenshotOptions{})
	if err != nil {
		t.Fatal(err)
	}
	red := func(x, y0, y1 int) bool { // a line across somewhere in y0 to y1
		for y := y0; y < y1; y++ {
			if c := img.RGBAAt(x, y); c.R == 255 && c.G == 0 {
				return true
			}
		}
		return false
	}
	if !red(50, 0, 4) || !red(170, 15, 45) || !red(121, 8, 9) {
		t.Error("the second column has no borders")
	}
	for y := 66; y < 120; y++ {
		if red(50, y, y+1) {
			t.Fatalf("a border below the columns, at %d", y)
		}
	}
}
