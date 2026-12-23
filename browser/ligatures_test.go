package browser

import (
	"context"
	"testing"
	"time"

	"github.com/adrianliechti/scout/layout/font"
)

// font-variant-ligatures and font-feature-settings (also through the
// font and font-variant shorthands, and inherited) set the ligature
// features layout applies.
func TestLigatureStyles(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<style>#e { font-variant: no-common-ligatures } #f { font: 16px Arial }</style>
		<p id=a>text</p>
		<p id=b style="font-variant-ligatures: none">text <span id=c>inner</span></p>
		<p id=d style="font-feature-settings: 'liga' 0, 'rlig' off">text</p>
		<p id=e>text</p>
		<p id=g style="font-variant-ligatures: none"><span id=f>text</span></p>
		<p id=h style="-webkit-font-feature-settings: &quot;liga&quot; 1; font-variant-ligatures: none">text</p>
		<p id=i style="font-variant-ligatures: no-contextual discretionary-ligatures">text</p>`); err != nil {
		t.Fatal(err)
	}
	_ = p.Do(func(c *Context) {
		for id, want := range map[string][2]font.Features{
			"a": {0, 0},
			"b": {font.Liga | font.Clig | font.Calt, 0},
			"c": {font.Liga | font.Clig | font.Calt, 0},
			"d": {font.Liga | font.Rlig, 0},
			"e": {font.Liga | font.Clig, 0},
			"f": {0, 0}, // (the font shorthand resets font-variant-ligatures)
			"h": {font.Clig | font.Calt, font.Liga},
			"i": {font.Calt, 0},
		} {
			b := c.lyBox(c.byID(id))
			if b == nil {
				t.Errorf("#%s has no box", id)
				continue
			}
			if got := [2]font.Features{b.Style.LigaturesOff, b.Style.LigaturesOn}; got != want {
				t.Errorf("#%s: off %b on %b, want %b %b", id, got[0], got[1], want[0], want[1])
			}
		}
	})
}
