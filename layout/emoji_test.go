package layout_test

import (
	"testing"

	"github.com/adrianliechti/scout/layout/font"
	"github.com/adrianliechti/scout/layout/layouttest"
)

func init() { layouttest.UseReferenceFonts() }

// Emoji, set in the installed Noto Color Emoji as in Chromium 158 on
// Linux: widths, line boxes and line breaks measured there.
func TestEmojiLayout(t *testing.T) {
	if e := font.EmojiFont(); e == nil || e.Name() != "NotoColorEmoji" {
		t.Skip("Noto Color Emoji is not installed")
	}
	d := lay(t, sans+`<div id=w>
		<span id=a>😀</span><br>
		<span id=b>a😀b</span><br>
		<span id=c style="font-size:12px">👨‍👩‍👧</span><br>
		<span id=d style="font-size:100px">🇨🇭</span><br>
		<span id=e style="letter-spacing:5px">👍🏽</span><br>
		<span id=f style="font-family:emoji">😀</span>
	</div>
	<div id=g>x😀</div>
	<div id=h style="font-size:48px">x😀</div>
	<div id=i style="line-height:20px">x😀</div>
	<div id=j>x</div>
	<div id=k style="width:50px">😀😀😀😀</div>
	<div id=l style="width:50px">👨‍👩‍👧👨‍👩‍👧👨‍👩‍👧</div>
	<div id=m style="width:40px">ab😀cd</div>
	<div id=n style="width:10px;overflow-wrap:anywhere">👨‍👩‍👧🇨🇭</div>`)
	// 136/109 em by fallback, rounded up to the layout unit; whole pixels
	// in the font the list names
	for id, w := range map[string]float64{"a": 19.96875, "b": 37.765625, "c": 14.984375, "d": 124.78125, "e": 24.96875, "f": 20} {
		d.eq("width of #"+id, d.find(id).W, w)
	}
	// with line-height normal, the emoji font's ascent and descent (15
	// and 4 at 16px, 45 and 12 at 48px) extend the line
	for id, h := range map[string]float64{"g": 19, "h": 57, "i": 20, "j": 18} {
		d.eq("height of #"+id, d.find(id).H, h)
	}
	// lines break between emoji and around them, never inside a sequence
	for id, want := range map[string][]string{
		"k": {"😀😀", "😀😀"},
		"l": {"👨‍👩‍👧👨‍👩‍👧", "👨‍👩‍👧"},
		"m": {"ab😀", "cd"},
		"n": {"👨‍👩‍👧", "🇨🇭"},
	} {
		got := lineTexts(d, id)
		if len(got) != len(want) {
			t.Errorf("#%s lines %q, want %q", id, got, want)
			continue
		}
		for i := range got {
			if got[i] != want[i] {
				t.Errorf("#%s lines %q, want %q", id, got, want)
				break
			}
		}
	}
}
