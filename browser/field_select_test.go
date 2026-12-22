package browser

import "testing"

// Clicking twice or three times in a field selects a word or paragraph,
// which dragging and a click with Shift extend by words or paragraphs, as
// in Chrome (whose offsets these are).
func TestFieldSelectsUnits(t *testing.T) {
	p := inputPage(t, `<style>input,textarea{position:absolute;left:8px;margin:0;padding:1px;border:1px solid;font:16px/20px Courier New;outline:0}
		#i{top:8px;width:400px;height:22px;box-sizing:border-box}#t{top:60px;width:400px;height:100px}</style>
		<input id=i><textarea id=t></textarea>`, "")
	const set = "i.value = 'one two-three it\\'s 7.5 x'; t.value = 'first line\\nsecond  one\\n\\nlast'; i.setSelectionRange(0, 0); t.setSelectionRange(0, 0); document.activeElement.blur(); getSelection().removeAllRanges();"
	// a place in the text: between characters, a little into the next
	at := func(field string, row, col float64) (float64, float64) {
		if field == "i" {
			return 10 + col*9.6015625 + 2, 19
		}
		return 10 + col*9.6015625 + 2, 72 + row*20
	}
	mouse := func(kind string, x, y float64, count, modifiers int) {
		_ = p.Do(func(c *Context) {
			m := MouseInit{X: x, Y: y, ClickCount: count, Modifiers: modifiers}
			if kind == "mouseMoved" && count > 0 {
				m.Buttons = 1
			}
			c.MouseEvent(kind, m)
		})
	}
	type point struct{ row, col float64 }
	for _, tc := range []struct {
		name, field string
		press       point
		count       int
		drag        []point
		shift       *point
		want        string
	}{
		{"word", "i", point{0, 1}, 2, nil, nil, "0-3"},
		{"space", "i", point{0, 3}, 2, nil, nil, "3-4"},
		{"hyphen", "i", point{0, 7}, 2, nil, nil, "7-8"},
		{"apostrophe", "i", point{0, 15}, 2, nil, nil, "14-18"},
		{"number", "i", point{0, 20}, 2, nil, nil, "19-22"},
		{"past the end", "i", point{0, 30}, 2, nil, nil, "23-24"},
		{"all of an input", "i", point{0, 5}, 3, nil, nil, "0-24"},
		{"characters", "i", point{0, 2}, 1, []point{{0, 8}}, nil, "2-8"},
		{"words on", "i", point{0, 5}, 2, []point{{0, 6}, {0, 9}}, nil, "4-13"},
		{"words back", "i", point{0, 5}, 2, []point{{0, 9}, {0, 1}}, nil, "0-7 backward"},
		{"with Shift", "i", point{0, 2}, 1, nil, &point{0, 8}, "2-8"},
		{"words with Shift", "i", point{0, 5}, 2, nil, &point{0, 10}, "4-13"},
		{"line's word", "t", point{0, 1}, 2, nil, nil, "0-5"},
		{"two spaces", "t", point{1, 6}, 2, nil, nil, "17-19"},
		{"empty line", "t", point{2, 0}, 2, nil, nil, "23-24"},
		{"line end", "t", point{0, 20}, 2, nil, nil, "10-11"},
		{"paragraph", "t", point{1, 2}, 3, nil, nil, "11-23"},
		{"paragraphs on", "t", point{1, 2}, 3, []point{{3, 2}}, nil, "11-28"},
		{"paragraphs back", "t", point{1, 2}, 3, []point{{0, 2}}, nil, "0-23 backward"},
	} {
		eval(t, p, set+"0")
		x, y := at(tc.field, tc.press.row, tc.press.col)
		mouse("mouseMoved", x, y, 0, 0)
		for i := 1; i <= tc.count; i++ {
			mouse("mousePressed", x, y, i, 0)
			if i == tc.count {
				for _, d := range tc.drag {
					x, y = at(tc.field, d.row, d.col)
					mouse("mouseMoved", x, y, i, 0)
				}
			}
			mouse("mouseReleased", x, y, i, 0)
		}
		if tc.shift != nil {
			x, y = at(tc.field, tc.shift.row, tc.shift.col)
			mouse("mousePressed", x, y, 1, modShift)
			mouse("mouseReleased", x, y, 1, modShift)
		}
		got := eval(t, p, "((e) => e.selectionStart + '-' + e.selectionEnd + (e.selectionDirection === 'backward' ? ' backward' : ''))("+tc.field+")")
		if got != tc.want {
			t.Errorf("%s: %s, want %s", tc.name, got, tc.want)
		}
	}
}
