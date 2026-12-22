package paint

import (
	"image/color"
	"testing"

	"github.com/adrianliechti/scout/html"
)

// An icon sprite in another document (<use href="sprite.svg#icon">), as
// www.blick.ch draws its icons and logo, and fill set on the root <svg>.
func TestSVGExternalUse(t *testing.T) {
	sprite := ParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg">
		<style>.dark { fill: #000080 }</style>
		<symbol id="box" viewBox="0 0 10 10"><rect width="10" height="10"/></symbol>
		<symbol id="styled" viewBox="0 0 10 10"><rect class="dark" width="10" height="10"/></symbol>
	</svg>`))
	if sprite == nil {
		t.Fatal("sprite did not parse")
	}
	page := ParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="30" height="10" fill="#e20000">
		<use href="sprite.svg#box" width="10" height="10"/>
		<use href="sprite.svg#styled" x="10" width="10" height="10"/>
		<use href="sprite.svg#missing" x="20" width="10" height="10"/>
	</svg>`))
	var asked []string
	page.External = func(href string) (*html.Node, *SVG) {
		asked = append(asked, href)
		if len(href) > 11 && href[:11] == "sprite.svg#" {
			return sprite.Lookup(href[11:]), sprite
		}
		return nil, nil
	}
	img := page.Render(30, 10)
	at := func(x int) color.RGBA { return img.RGBAAt(x, 5) }
	if c := at(5); c != (color.RGBA{0xe2, 0, 0, 0xff}) {
		t.Errorf("symbol inherits the root's fill: %v", c)
	}
	if c := at(15); c != (color.RGBA{0, 0, 0x80, 0xff}) {
		t.Errorf("the sprite's own style rules apply: %v", c)
	}
	if c := at(25); c.A != 0 {
		t.Errorf("a missing symbol draws nothing: %v", c)
	}
	if len(asked) != 3 {
		t.Errorf("External called for %v", asked)
	}
}

// An inline <svg> that uses a symbol of another <svg> of its page (the
// icon sprite of www.hermes.com), resolved through ByID; a <use> without
// a size fills the viewport, and the symbol's preserveAspectRatio applies.
func TestSVGUseSprite(t *testing.T) {
	sprite := ParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg">
		<symbol id="logo" viewBox="0 0 10 10" preserveAspectRatio="none"><rect width="10" height="10" fill="#0000ff"/></symbol>
		<symbol id="meet" viewBox="0 0 10 10"><rect width="10" height="10" fill="#00ff00"/></symbol>
	</svg>`))
	page := ParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="40" height="10">
		<use href="#logo"/>
	</svg>`))
	page.ByID = sprite.Lookup
	img := page.Render(40, 10)
	for _, x := range []int{1, 20, 38} {
		if c := img.RGBAAt(x, 5); c != (color.RGBA{0, 0, 0xff, 0xff}) {
			t.Errorf("x=%d: the stretched symbol fills the 40×10 viewport: %v", x, c)
		}
	}
	// meet (the default) centres a square symbol in a wide viewport
	page = ParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="40" height="10"><use href="#meet"/></svg>`))
	page.ByID = sprite.Lookup
	img = page.Render(40, 10)
	if c := img.RGBAAt(20, 5); c != (color.RGBA{0, 0xff, 0, 0xff}) {
		t.Errorf("centre: %v", c)
	}
	if c := img.RGBAAt(2, 5); c.A != 0 {
		t.Errorf("left of the centred square: %v", c)
	}
	// the root's own ids come first; no ByID draws nothing for others
	page = ParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="10" height="10"><use href="#logo"/></svg>`))
	if c := page.Render(10, 10).RGBAAt(5, 5); c.A != 0 {
		t.Errorf("without ByID: %v", c)
	}
}
