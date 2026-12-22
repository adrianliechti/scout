package browser

import (
	"fmt"
	"math"
	"strings"

	"github.com/adrianliechti/scout/js"
)

// canvasColor parses a CSS color for the 2D context (fillStyle, strokeStyle,
// gradient stops) and returns the HTML serialization of the color: #rrggbb
// when opaque, rgba(...) otherwise; colors in other spaces keep them
// (oklch(…), color(…)), as computed. currentcolor resolves to black, and
// light-dark() is not accepted.
func canvasColor(s string) (string, bool) {
	vals := cssTrimWS(cssParseComponents(s))
	if len(vals) != 1 {
		return "", false
	}
	v := &vals[0]
	if v.fn && strings.EqualFold(v.tok.value, "light-dark") {
		return "", false
	}
	if cssModernColorFunction(v) {
		black := cssColor{space: csSRGB, alpha: 1, legacy: true}
		p := cssColorParser{cur: &black}
		mc, ok := p.modern(v)
		if !ok {
			return "", false
		}
		if !mc.legacy {
			return mc.String(), true
		}
		return canvasRGBA(mc.rgba()), true
	}
	c, kw, ok := cssParseColor(v)
	if !ok {
		return "", false
	}
	if kw == "currentcolor" {
		return "#000000", true
	}
	return canvasRGBA(c), true
}

// canvasRGBA serializes an sRGB color the way the 2D context does.
func canvasRGBA(c cssRGBA) string {
	if c.a >= 1 {
		byte := func(v float64) int { return int(math.Max(0, math.Min(255, math.Round(v)))) }
		return fmt.Sprintf("#%02x%02x%02x", byte(c.r), byte(c.g), byte(c.b))
	}
	return c.String()
}

// installCanvasNatives adds the helpers canvas.js needs.
func (c *Context) installCanvasNatives(n *js.Object) {
	_ = n.Set("canvasColor", newFn(c.realm(), "canvasColor", func(call *js.Call) (js.Value, error) {
		s, ok := canvasColor(call.String(0))
		if !ok {
			return js.Null, nil
		}
		return js.Str(s), nil
	}))
}
