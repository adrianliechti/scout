package browser

import (
	_ "embed"
	"encoding/json/v2"
	"fmt"
	"image"
	"math"
	"strings"
	"time"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
	"github.com/adrianliechti/scout/layout"
	"github.com/adrianliechti/scout/paint"
)

// The popups of form controls: a select's options, the calendar of a date
// input, a color's picker, the suggestions of a datalist, the user's
// saved logins, cards and addresses (autofill.go). As in Chrome
// (WebPagePopup) a popup is a small document of its own (popup/popup.html),
// which the page's scripts never see. A Compositor's frames show it as
// their last layer, and the input over it goes to it. Pages have popups
// only where a person uses them (Page.ShowPopups): automation sets the
// controls itself.

//go:embed popup/popup.html
var popupHTML string

// popupMargin is the space around a popup's box for its shadow
// (popup.html's body padding).
var popupMargin = [4]float64{4, 12, 16, 12} // top, right, bottom, left

type popup struct {
	page   *Page // the popup's own
	owner  *Context
	target *html.Node // the control
	kind   string     // select, list, saved or the input's type
	before string     // the control's value as it opened
	picks  []*html.Node
	// where it shows, with the shadow's margin (CSS px of the top-level
	// viewport), and its box without it
	rect, box layout.Rect
	anchor    layout.Rect // the control
	above     bool
	held      bool // a press in the popup has the mouse
	key       bool // a list's suggestion is picked with the keys
	saved     *savedPopup

	// what was painted last, for a Compositor's layer
	tree      *layout.Tree
	highlight *paint.Highlight
	selection paint.TextSelection
	scale     float64
	id        int
}

// ShowPopups has the page show popups for form controls: a window's that
// a person uses. Frames of a Compositor show them.
func (p *Page) ShowPopups(on bool) {
	_ = p.Do(func(*Context) {
		if p.popups = on; !on {
			p.closePopup()
		}
	})
}

// popupKind returns the popup a control has ("" none).
func (c *Context) popupKind(n *html.Node) string {
	switch {
	case isTag(n, "select"):
		if !hasAttr(n, "multiple") && selectDisplaySize(n) <= 1 {
			return "select"
		}
	case isTag(n, "input"):
		switch t := inputType(n); t {
		case "date", "month", "week", "time", "datetime-local", "color":
			return t
		}
	}
	return ""
}

// openPicker shows a control's popup, and reports whether it did.
func (c *Context) openPicker(n *html.Node) bool {
	kind := c.popupKind(n)
	if !c.page.popups || kind == "" || c.isDisabled(n) || c.inertAttr(n) || hasAttr(n, "readonly") && kind != "select" && kind != "color" {
		return false
	}
	return c.showPopup(n, kind)
}

// showPicker is the method of inputs and selects.
func (c *Context) showPicker(n *html.Node) {
	fail := func(name, msg string) {
		on := "HTMLInputElement"
		if isTag(n, "select") {
			on = "HTMLSelectElement"
		} else {
			msg = "HTMLInputElement::" + msg
		}
		c.throwDOM(name, "Failed to execute 'showPicker' on '"+on+"': "+msg)
	}
	if c.isDisabled(n) || isTextLike(n) && hasAttr(n, "readonly") {
		fail("InvalidStateError", "showPicker() cannot be used on immutable controls.")
	}
	if t := inputType(n); c.origin() != c.page.ctx.origin() && (isTag(n, "select") || t != "file" && t != "color") {
		fail("SecurityError", "showPicker() called from cross-origin iframe.")
	}
	if _, active := c.activationState(); !active {
		fail("NotAllowedError", "showPicker() requires user activation.")
	}
	switch {
	case isTag(n, "input") && inputType(n) == "file":
		c.pickFiles(n)
		return
	case isTextLike(n) && hasAttr(n, "list") && c.popupKind(n) == "":
		c.suggest(n, true)
	default:
		c.openPicker(n)
	}
	c.consumeActivation()
}

// popupData is what popup.html's init and update take.
type popupData struct {
	Kind       string      `json:"kind"`
	Lang       string      `json:"lang"`
	RTL        bool        `json:"rtl"`
	Dark       bool        `json:"dark"`
	Font       string      `json:"font"`
	Width      float64     `json:"width"`  // at least the control's
	Room       float64     `json:"room"`   // at most
	Height     float64     `json:"height"` // at most
	Background string      `json:"background,omitempty"`
	Color      string      `json:"color,omitempty"`
	Items      []popupItem `json:"items"`
	Value      string      `json:"value"`
	Min        string      `json:"min"`
	Max        string      `json:"max"`
	Step       string      `json:"step"`
	Required   bool        `json:"required"`
	Today      string      `json:"today"`
	Time       string      `json:"time"`
	Search     string      `json:"search,omitempty"` // saved: placeholder for a search field
}

type popupItem struct {
	Key     string `json:"key,omitempty"` // of a saved item, which it is picked by
	Label   string `json:"label"`
	Sub     string `json:"sub,omitempty"` // a second line
	Note    bool   `json:"note,omitempty"`
	Hint    string `json:"hint,omitempty"`
	Style   string `json:"style,omitempty"`
	Group   bool   `json:"group,omitempty"`
	In      bool   `json:"in,omitempty"`
	Off     bool   `json:"off,omitempty"`
	Rule    bool   `json:"rule,omitempty"`
	Checked bool   `json:"checked,omitempty"`
}

func (c *Context) showPopup(n *html.Node, kind string) bool {
	return c.showPopupOf(&popup{owner: c, target: n, kind: kind, before: c.controlValue(n)})
}

func (c *Context) showPopupOf(u *popup) bool {
	p, n, kind := c.page, u.target, u.kind
	b := c.lyBox(n)
	if b == nil || b.Style == nil || !c.isConnected(n) {
		return false
	}
	d := c.popupData(u, b)
	if (kind == "list" || kind == "saved") && len(d.Items) == 0 {
		return false
	}
	p.closePopup()
	u.anchor = c.inTopViewport(c.box(n))
	top := p.ctx
	vw, vh := top.viewport()
	// below the control, or above it where there is more room
	below, above := vh-(u.anchor.Y+u.anchor.H), u.anchor.Y
	u.above = below < 200 && above > below
	d.Height, d.Room = math.Max(80, vh-8), math.Max(100, vw-8)
	if kind == "select" || kind == "list" {
		d.Height = math.Max(80, math.Min(math.Max(below, above)-8, 480))
		d.Width = math.Min(u.anchor.W, d.Room)
	}
	if kind == "saved" {
		d.Height = math.Max(80, math.Min(math.Max(below, above)-8, 340))
		least := 280.0
		if login, ok := u.saved.offer.(*loginOffer); !ok {
			least = 340 // (their second lines are longer)
		} else if login.fields.role == loginOTP && len(login.shown) != 1 {
			least = 380 // leave room for the account beside “One-time code”
		}
		d.Width = math.Min(math.Max(least, math.Min(u.anchor.W, 420)), d.Room)
	}
	u.page = p.b.newPage(p.BrowserContextID, false, popupHTML)
	u.page.SetViewport(int(vw+24), int(vh+20))
	ok := false
	_ = u.page.Do(func(pc *Context) {
		if pc == nil {
			return
		}
		_ = pc.window().Set("post", newFn(pc.realm(), "post", func(call *js.Call) (js.Value, error) {
			what, v := call.String(0), call.String(1)
			c.post(func() { // (on the page's event loop)
				if p.popup == u {
					u.picked(what, v)
				}
			})
			return js.Undefined, nil
		}))
		ok = u.call(pc, "init", d)
	})
	if !ok {
		go u.page.Close()
		return false
	}
	u.fit()
	p.nextPopup++
	u.id = -p.nextPopup
	p.popup = u
	c.queueFrame(time.Time{})
	return true
}

// call runs the popup's init or update, on its event loop, and takes the
// size it returns.
func (u *popup) call(pc *Context, fn string, d popupData) bool {
	arg, err := json.Marshal(d)
	if err != nil {
		return false
	}
	v, err := pc.CallFunction("function (d) { return "+fn+"(d) }", js.Undefined, js.Str(string(arg)))
	if err != nil {
		pc.page.log.Warn("popup", "error", err)
		return false
	}
	var w, h float64
	if _, err := fmt.Sscan(v.String(), &w, &h); err != nil || w < 1 || h < 1 {
		return false
	}
	u.rect.W, u.rect.H = w, h
	return true
}

// fit places the popup at its control, and sizes its viewport to it.
func (u *popup) fit() {
	vw, vh := u.owner.page.ctx.viewport()
	m := popupMargin
	u.box = layout.Rect{X: u.anchor.X, Y: u.anchor.Y + u.anchor.H, W: u.rect.W - m[1] - m[3], H: u.rect.H - m[0] - m[2]}
	if st := u.owner.lyBox(u.target); st != nil && st.Style != nil && st.Style.RTL {
		u.box.X = u.anchor.X + u.anchor.W - u.box.W
	}
	if u.above {
		u.box.Y = u.anchor.Y - u.box.H
	}
	u.box.X = math.Max(0, math.Min(u.box.X, vw-u.box.W))
	u.box.Y = math.Max(0, math.Min(u.box.Y, vh-u.box.H))
	u.rect.X, u.rect.Y = u.box.X-m[3], u.box.Y-m[0]
	u.page.SetViewport(int(u.rect.W), int(u.rect.H))
}

// inTopViewport maps a rectangle of c's viewport to the top-level one's.
func (c *Context) inTopViewport(r rect) layout.Rect {
	out := layout.Rect{X: r.x, Y: r.y, W: r.w, H: r.h}
	for f := c.bctx(); f != nil && f.owner != nil && f.element != nil; f = f.parent {
		if _, ox, oy := f.owner.frameDoc(f.element); true {
			out.X, out.Y = out.X+ox, out.Y+oy
		}
	}
	return out
}

// popupData collects what a control's popup shows.
func (c *Context) popupData(u *popup, b *layout.Box) popupData {
	n, st := u.target, b.Style
	now := time.Now()
	if z := c.page.zone(); z != nil {
		now = now.In(z)
	}
	d := popupData{Kind: u.kind, Lang: "en-US", RTL: st.RTL, Value: u.before, Dark: c.cssUsedDark(c.cssStyleOf(n, "")),
		Min: attr(n, "min"), Max: attr(n, "max"), Step: attr(n, "step"), Required: hasAttr(n, "required"),
		Today: now.Format("2006-01-02"), Time: now.Format("15:04")}
	if langs := c.page.profile().Languages; len(langs) > 0 {
		d.Lang = langs[0]
	}
	// (as Chrome on a Mac, whose menus have the control's size)
	d.Font = fmt.Sprintf("%gpx system-ui, sans-serif", math.Max(11, math.Min(st.FontSize, 28)))
	switch u.kind {
	case "select":
		d.Font = fmt.Sprintf("%gpx %s", math.Max(11, math.Min(st.FontSize, 28)), c.cssComputedValue(n, "", "font-family"))
		c.selectItems(u, &d)
	case "list":
		d.Items, u.picks = c.suggestions(n)
	case "saved":
		d.Font = fmt.Sprintf("%gpx system-ui, sans-serif", math.Max(12, math.Min(st.FontSize, 15)))
		d.Items, d.Search = u.savedItems(), u.saved.search
	case "color":
		if l := c.datalistOf(n); l != nil {
			for _, o := range c.datalistOptions(l) {
				if v := c.sanitize(n, "color", c.optionValue(o)); !c.isDisabled(o) {
					d.Items = append(d.Items, popupItem{Label: v})
				}
			}
		}
	}
	return d
}

// selectItems lists a select's options and groups as its popup shows
// them: in their own colors and fonts, where there is contrast.
func (c *Context) selectItems(u *popup, d *popupData) {
	dark := d.Dark
	color := func(n *html.Node, prop string) (cssRGBA, bool) {
		v := cssParseComponents(c.cssComputedValue(n, "", prop))
		if len(v) == 0 {
			return cssRGBA{}, false
		}
		col, _, ok := cssParseColorIn(&v[0], dark)
		return col, ok
	}
	base := cssRGBA{255, 255, 255, 1}
	if dark {
		base = cssRGBA{0x30, 0x32, 0x36, 1}
	}
	_, _, m, set := c.cssDeclFor(c.cssStyleOf(u.target, ""), "background-color")
	if bg, ok := color(u.target, "background-color"); ok && bg.a == 1 && set && (m == nil || !m.ua) {
		base = bg
		d.Background = bg.String()
		d.Color = contrasting(base).String()
	}
	add := func(o *html.Node, it popupItem) {
		if c.cssComputedValue(o, "", "display") == "none" {
			return
		}
		bg := base
		if col, ok := color(o, "background-color"); ok && col.a > 0 {
			bg = col.over(base)
			it.Style = "background:" + bg.String() + ";"
		}
		if col, ok := color(o, "color"); ok && contrastRatio(col.over(bg), bg) >= 2 {
			it.Style += "color:" + col.String() + ";"
		} else if it.Style != "" {
			it.Style += "color:" + contrasting(bg).String() + ";"
		}
		if w := c.cssComputedValue(o, "", "font-weight"); w != "400" && !it.Group {
			it.Style += "font-weight:" + w + ";"
		}
		if s := c.cssComputedValue(o, "", "font-style"); s != "normal" {
			it.Style += "font-style:italic;"
		}
		d.Items, u.picks = append(d.Items, it), append(u.picks, o)
	}
	var selected *html.Node
	options := map[*html.Node]bool{}
	for _, o := range c.selectOptions(u.target) {
		options[o] = true
		if c.optionSelected(o) {
			selected = o
		}
	}
	var walk func(p *html.Node, in, off bool)
	walk = func(p *html.Node, in, off bool) {
		for ch := p.FirstChild; ch != nil; ch = ch.NextSibling {
			switch {
			case options[ch]:
				add(ch, popupItem{Label: c.optionLabel(ch), In: in, Off: off || c.isDisabled(ch), Checked: ch == selected})
			case isTag(ch, "optgroup") && !in:
				add(ch, popupItem{Label: attr(ch, "label"), Group: true, Off: hasAttr(ch, "disabled")})
				walk(ch, true, hasAttr(ch, "disabled"))
			case isTag(ch, "hr") && !in:
				d.Items, u.picks = append(d.Items, popupItem{Rule: true}), append(u.picks, nil)
			case ch.Type == html.ElementNode && !isTag(ch, "select", "datalist", "hr", "optgroup"):
				walk(ch, in, off)
			}
		}
	}
	walk(u.target, false, false)
}

// over is a color painted over an opaque one.
func (c cssRGBA) over(b cssRGBA) cssRGBA {
	mix := func(x, y float64) float64 { return x*c.a + y*(1-c.a) }
	return cssRGBA{mix(c.r, b.r), mix(c.g, b.g), mix(c.b, b.b), 1}
}

// luminance is a color's relative luminance (WCAG).
func (c cssRGBA) luminance() float64 {
	lin := func(v float64) float64 {
		if v /= 255; v <= .04045 {
			return v / 12.92
		}
		return math.Pow((v+.055)/1.055, 2.4)
	}
	return .2126*lin(c.r) + .7152*lin(c.g) + .0722*lin(c.b)
}

func contrastRatio(a, b cssRGBA) float64 {
	x, y := a.luminance(), b.luminance()
	return (math.Max(x, y) + .05) / (math.Min(x, y) + .05)
}

// contrasting is black or white, whichever is better to read on bg.
func contrasting(bg cssRGBA) cssRGBA {
	white, black := cssRGBA{255, 255, 255, 1}, cssRGBA{0, 0, 0, 1}
	if contrastRatio(white, bg) > contrastRatio(black, bg) {
		return white
	}
	return black
}

// closePopup closes the page's popup, if it shows one.
func (p *Page) closePopup() {
	u := p.popup
	if u == nil {
		return
	}
	p.popup = nil
	if u.saved != nil {
		u.saved.close()
	}
	go u.page.Close()
	if c := u.owner; !c.disposed {
		if u.kind == "color" && c.isConnected(u.target) && c.controlValue(u.target) != u.before {
			c.fire(u.target, "change", true, false)
		}
		c.queueFrame(time.Time{})
	}
}

// picked takes what the user did in the popup.
func (u *popup) picked(what, v string) {
	c, n, p := u.owner, u.target, u.owner.page
	if c.disposed || !c.isConnected(n) || c.isDisabled(n) {
		p.closePopup()
		return
	}
	if u.saved != nil {
		u.savedPicked(what, v)
		return
	}
	c.notifyActivation()
	switch what {
	case "cancel", "done":
		p.closePopup()
	case "pick": // an option or a suggestion
		p.closePopup()
		i := -1
		if _, err := fmt.Sscan(v, &i); err != nil || i < 0 || i >= len(u.picks) || u.picks[i] == nil {
			return
		}
		if o := u.picks[i]; u.kind == "list" {
			c.takeSuggestion(n, c.optionValue(o))
		} else if c.selectOf(o) == n {
			c.chooseOption(n, o)
		}
	case "input", "value":
		// a color changes as the user moves about in the picker, and tells
		// change once it closes
		if v = c.sanitize(n, inputType(n), v); v != c.controlValue(n) {
			c.setControlValue(n, v)
			c.userValidity.set(n, true)
			if u.kind == "color" {
				c.sliderInput(n)
			} else {
				c.fireInputChange(n)
				c.edited.del(n)
			}
		}
		if what == "value" && p.popup == u {
			p.closePopup()
		}
	}
}

// chooseOption selects an option of a drop-down select as its user does.
func (c *Context) chooseOption(sel, o *html.Node) {
	before := c.selectedSet(sel)
	c.setOptionSelected(o, true)
	if c.selectedSet(sel) != before {
		c.userValidity.set(sel, true)
		c.fireInputChange(sel)
	}
}

// ---------------------------------------------------------------------------
// Input

// contains reports whether the popup is at a point of the top-level
// viewport.
func (u *popup) contains(x, y float64) bool {
	if u == nil {
		return false
	}
	b := u.box
	return x >= b.X && x < b.X+b.W && y >= b.Y && y < b.Y+b.H
}

// popupMouse gives a mouse event to the popup if it is over it. A press
// elsewhere closes the popup, and does not open it again.
func (c *Context) popupMouse(kind string, m MouseInit) bool {
	p := c.page
	p.popupClosed = nil
	u := p.popup
	if u == nil {
		return false
	}
	in := u.contains(m.X, m.Y)
	switch {
	case u.held:
		if kind == "mouseReleased" {
			u.held = false
		}
	case !in:
		if kind == "mousePressed" {
			if u.kind != "list" {
				p.popupClosed = u.target
			}
			p.closePopup()
		}
		return false
	case kind == "mousePressed":
		u.held = true
	case kind == "mouseReleased" && c.mouse.buttons != 0:
		// the press that opened the popup ends over it: for the page, where
		// it saw the mouse last (as on a Mac, whose menus have the mouse)
		c.mouseInput(kind, MouseInit{X: c.mouse.x, Y: c.mouse.y, Button: m.Button, ClickCount: m.ClickCount}, inputRoute{root: c})
		if p.popup != u {
			return true
		}
	}
	m.X, m.Y = m.X-u.rect.X, m.Y-u.rect.Y
	_ = u.page.Do(func(pc *Context) {
		if pc != nil {
			pc.MouseEvent(kind, m)
		}
	})
	return true
}

// besideField reports whether the user goes on typing in the field while the
// popup shows: only the keys that pick from it are the popup's.
func (u *popup) besideField() bool {
	return u.kind == "list" || u.saved != nil && u.saved.search == ""
}

// popupInput gives text to the popup, if that has the keyboard.
func (c *Context) popupInput(fn func(pc *Context)) bool {
	u := c.page.popup
	if u == nil || u.besideField() {
		return false
	}
	_ = u.page.Do(func(pc *Context) {
		if pc != nil {
			fn(pc)
		}
	})
	return true
}

// popupKey gives a key to the popup. The suggestions of a field take only
// the keys that pick one: the others go on to the field.
func (c *Context) popupKey(k KeyInit, down bool) bool {
	u := c.page.popup
	if u == nil {
		return false
	}
	if u.saved != nil && u.saved.picked != "" && k.Key != "Escape" {
		return true // (it fills in in a moment)
	}
	if u.besideField() {
		if !down || k.Modifiers != 0 {
			return false
		}
		switch k.Key {
		case "ArrowDown", "ArrowUp", "PageDown", "PageUp":
			u.key = true
		case "Enter", "Tab":
			if !u.key {
				c.page.closePopup()
				return false
			}
			if k.Key == "Tab" {
				k = KeyInit{Key: "Enter", Code: "Enter", KeyCode: 13, Text: "\r"}
			}
		case "Escape":
			c.page.closePopup()
			return true
		default:
			return false
		}
	}
	_ = u.page.Do(func(pc *Context) {
		if pc == nil {
			return
		}
		if down {
			pc.KeyDown(k)
		} else {
			pc.KeyUp(k)
		}
	})
	return true
}

// popupPress opens the popup of the control pressed with the primary
// button, or of a field with a datalist, as mousedown's default action.
func (c *Context) popupPress(target *html.Node, m MouseInit) {
	p := c.page
	if !p.popups || m.Button != 0 || target == nil {
		return
	}
	for n := target; n != nil && n.Type == html.ElementNode; n = n.Parent {
		switch kind := c.popupKind(n); kind {
		case "select":
			if p.popupClosed != n {
				c.openPicker(n)
			}
			return
		case "":
			if isTextLike(n) {
				if p.popupClosed != n && c.focused == n && !c.offerSaved(n, false) {
					c.suggest(n, true)
				}
				return
			}
		case "color": // (opens with the click)
			return
		default:
			// the indicator at the end of a date field opens its picker
			if p.popupClosed != n && c.datePartAt(n, m.X, m.Y) == len(c.dateEditOf(n).fields) {
				c.openPicker(n)
			}
			return
		}
	}
}

// ---------------------------------------------------------------------------
// Datalists

func (c *Context) datalistOf(n *html.Node) *html.Node {
	id := attr(n, "list")
	if id == "" || !isTag(n, "input") {
		return nil
	}
	if l := c.elementByID(rootOf(n), id); isTag(l, "datalist") {
		return l
	}
	return nil
}

func (c *Context) datalistOptions(l *html.Node) []*html.Node {
	return findAll(l, func(n *html.Node) bool { return isTag(n, "option") })
}

// suggestions are a field's datalist options that contain what it has,
// but for the one it has already.
func (c *Context) suggestions(n *html.Node) (items []popupItem, picks []*html.Node) {
	l := c.datalistOf(n)
	if l == nil || c.isDisabled(n) || hasAttr(n, "readonly") {
		return nil, nil
	}
	text := strings.ToLower(c.fieldText(n))
	if inputType(n) == "email" && hasAttr(n, "multiple") {
		text = strings.TrimSpace(text[strings.LastIndex(text, ",")+1:])
	}
	for _, o := range c.datalistOptions(l) {
		v, label := c.optionValue(o), c.optionLabel(o)
		if v == "" || c.isDisabled(o) || strings.ToLower(v) == text ||
			!strings.Contains(strings.ToLower(v), text) && !strings.Contains(strings.ToLower(label), text) {
			continue
		}
		it := popupItem{Label: v}
		if label != v {
			it.Hint = label
		}
		if items, picks = append(items, it), append(picks, o); len(items) == 512 {
			break
		}
	}
	return items, picks
}

// suggest shows a field's suggestions, or what is left of them as its text
// changes.
func (c *Context) suggest(n *html.Node, open bool) {
	p := c.page
	if !p.popups || !hasAttr(n, "list") || !isTextLike(n) {
		return
	}
	u := p.popup
	if u == nil || u.target != n || u.owner != c {
		if open {
			c.showPopup(n, "list")
		}
		return
	}
	if u.kind == "saved" {
		return
	}
	u.key = false
	u.update()
}

// update shows what is left of a list, and closes it when nothing is.
func (u *popup) update() {
	c, p := u.owner, u.owner.page
	b := c.lyBox(u.target)
	if b == nil || b.Style == nil {
		p.closePopup()
		return
	}
	d := c.popupData(u, b)
	if len(d.Items) == 0 {
		p.closePopup()
		return
	}
	_ = u.page.Do(func(pc *Context) {
		if pc != nil {
			u.call(pc, "update", d)
		}
	})
	u.fit()
	c.queueFrame(time.Time{})
}

// takeSuggestion puts a suggestion in its field, as an edit of the user's.
func (c *Context) takeSuggestion(n *html.Node, v string) {
	old := c.fieldText(n)
	start := 0
	if inputType(n) == "email" && hasAttr(n, "multiple") {
		start = utf16Len(old[:strings.LastIndex(old, ",")+1])
	}
	if c.isDisabled(n) || hasAttr(n, "readonly") {
		return
	}
	c.editField(n, start, utf16Len(old), v, editAlone, editEvent{typ: "insertReplacementText"})
	c.commitChange(n)
}

// ---------------------------------------------------------------------------
// Frames

// popupLayer adds the page's popup to a frame as its last layer, painted
// again if it changed.
func (cp *Compositor) popupLayer(c *Context, scale float64, f *CompositorFrame) {
	p := c.page
	u := p.popup
	if u != nil && (u.owner.disposed || !u.owner.isRendered(u.target)) {
		p.closePopup()
		u = nil
	}
	id := 0
	if u != nil {
		id = u.id
	}
	changed := id != cp.popup
	if changed || f.Reset || f.LayersChanged {
		if !f.LayersChanged {
			f.LayersChanged, f.Layers = true, nil
			for _, l := range cp.layers {
				f.Layers = append(f.Layers, l.CompositorLayer)
			}
		}
		if u != nil {
			f.Layers = append(f.Layers, CompositorLayer{ID: id, Kind: FixedLayer})
		}
	}
	if cp.popup = id; changed || f.Reset || f.ScrollersChanged {
		// the wheel over the popup is for the page
		if !f.ScrollersChanged {
			f.ScrollersChanged, f.Scrollers = true, cp.scroll
		}
		if u != nil {
			f.Scrollers = append(f.Scrollers[:len(f.Scrollers):len(f.Scrollers)],
				Scroller{Rect: u.box, Fixed: true, X: true, Y: true, ScrollX: 1, ScrollY: 1, MaxX: 2, MaxY: 2})
		}
	}
	if u == nil {
		return
	}
	if img := u.paint(scale, changed || f.Reset); img != nil {
		f.Contents = append(f.Contents, LayerContent{Layer: id, X: u.rect.X, Y: u.rect.Y, Image: img})
	}
}

// paint paints the popup's document, nil if it is as it was painted last.
func (u *popup) paint(scale float64, again bool) (img *image.RGBA) {
	_ = u.page.Do(func(c *Context) {
		if c == nil {
			return
		}
		selection := c.fieldSelection(true)
		tree := c.layoutTree()
		highlight := c.highlight(true)
		if tree == nil || !again && tree == u.tree && highlight == u.highlight && selection == u.selection && scale == u.scale {
			return
		}
		u.tree, u.highlight, u.selection, u.scale = tree, highlight, selection, scale
		w, h := c.viewport()
		img = image.NewRGBA(image.Rect(0, 0, devicePixels(w*scale), devicePixels(h*scale)))
		paint.PaintInto(img, img.Bounds(), tree, paint.Options{Clip: layout.Rect{W: w, H: h}, Scale: scale, NoCanvas: true,
			Highlight: highlight, Selection: selection, Checked: c.isChecked, URLImage: c.lyState().paintable, Refs: c.svgRefs})
	})
	return img
}
