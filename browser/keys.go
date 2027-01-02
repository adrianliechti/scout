package browser

import (
	"math"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/layout"
)

// What keys do to the controls that have the focus, as Chrome's input
// types and selects: the arrows choose a radio button, a select's option
// and step a number, letters look an option up, Escape clears a search
// field. Then the keys that scroll (Blink's KeyboardEventManager).

// The bits of KeyInit.Modifiers.
const (
	modAlt = 1 << iota
	modCtrl
	modMeta
	modShift
)

// onMac reports whether the keyboard is a Mac's.
func (c *Context) onMac() bool { return c.page.profile().UAPlatform == "macOS" }

// controlKey runs the default action of a key's keydown on the control
// with the focus, and reports whether the key is the control's.
func (c *Context) controlKey(n *html.Node, k KeyInit) bool {
	switch {
	case isTag(n, "select"):
		if layout.ListBox(n) {
			return c.listBoxKey(n, k)
		}
		return c.menuKey(n, k)
	case !isTag(n, "input"):
		return false
	}
	if k.Key == "ArrowDown" && k.Modifiers == 0 && isTextLike(n) && c.offerSaved(n, true) {
		return c.popupKey(k, true) // (which highlights the first)
	}
	switch t := inputType(n); t {
	case "range":
		return c.sliderKey(n, k)
	case "radio":
		return c.radioKey(n, k)
	case "number":
		return c.numberKey(n, k)
	case "date", "month", "week", "time", "datetime-local":
		return c.dateKeyDown(n, k)
	case "search":
		if k.Key != "Escape" || c.isDisabled(n) || hasAttr(n, "readonly") || c.controlValue(n) == "" {
			return false
		}
		c.clearSearch(n)
		return true
	}
	return false
}

// radioKey moves among the radio buttons of a group, around its ends, and
// clicks the one it gets to.
func (c *Context) radioKey(n *html.Node, k KeyInit) bool {
	next := false
	switch k.Key {
	case "ArrowDown", "ArrowRight":
		next = true
	case "ArrowUp", "ArrowLeft":
	default:
		return false
	}
	if k.Modifiers&(modAlt|modCtrl|modMeta) != 0 {
		return false
	}
	if b := c.lyBox(n); b != nil && b.Style != nil && b.Style.RTL && (k.Key == "ArrowLeft" || k.Key == "ArrowRight") {
		next = !next
	}
	group := c.radioGroup(n)
	at := -1
	for i, o := range group {
		if o == n {
			at = i
		}
	}
	for i := 1; i < len(group); i++ {
		o := group[(at+i)%len(group)]
		if !next {
			o = group[(at-i+len(group))%len(group)]
		}
		if !c.isFocusable(o) || !c.isRendered(o) {
			continue
		}
		c.focusTo(o, focusHow{keys: true})
		if !c.disposed && c.focused == o {
			c.keyboardClick(o)
		}
		return true
	}
	return false
}

// numberKey steps a number with ArrowUp and ArrowDown.
func (c *Context) numberKey(n *html.Node, k KeyInit) bool {
	if k.Key != "ArrowUp" && k.Key != "ArrowDown" || c.isDisabled(n) || hasAttr(n, "readonly") {
		return false
	}
	dir := 1.0
	if k.Key == "ArrowDown" {
		dir = -1
	}
	if c.stepNumber(n, dir) {
		c.fireInputChange(n)
		c.edited.del(n)
	}
	return true
}

// stepNumber steps a number as its user does: from outside the range to
// its end, without a step by 1. It reports whether the value changed.
func (c *Context) stepNumber(n *html.Node, dir float64) bool {
	si := c.inputSteps(n, "number")
	if si.any {
		si.any, si.step = false, 1
	}
	old := c.controlValue(n)
	cur, ok := inputToNumber("number", old)
	if !ok {
		cur = 0
		if d := dir * si.step; si.hasMin && cur < si.min-d {
			cur = si.min - d
		} else if si.hasMax && cur > si.max-d {
			cur = si.max - d
		}
	}
	up := dir > 0
	switch {
	case up && si.hasMin && cur < si.min:
		cur = si.min
	case !up && si.hasMax && cur > si.max:
		cur = si.max
	case up && si.hasMax && cur >= si.max, !up && si.hasMin && cur <= si.min:
		return false
	default:
		v, ok := c.stepped(n, si, cur, dir, 1)
		if !ok || !c.fireInputEvent(n, "beforeinput", "insertText", c.numberToInput("number", v)) || c.disposed {
			return false
		}
		cur = v
	}
	v := c.numberToInput("number", cur)
	if v == old {
		return false
	}
	c.setControlValue(n, v)
	c.userValidity.set(n, true)
	return true
}

// numberText keeps of a text typed or pasted into a number what can go on
// from the text before it: digits, one point, one exponent, and a sign at
// the start or after the exponent.
func numberText(before, text, after string) string {
	var sb strings.Builder
	at := func() string { return before + sb.String() }
	for _, r := range text {
		s := at()
		switch {
		case r >= '0' && r <= '9':
			if s == "" && after != "" && (after[0] == '-' || after[0] == '+') {
				continue
			}
		case r == '.':
			if strings.ContainsAny(s+after, ".") || strings.ContainsAny(s, "eE") {
				continue
			}
		case r == 'e' || r == 'E':
			if strings.ContainsAny(s+after, "eE") {
				continue
			}
		case r == '-' || r == '+':
			if s != "" && !strings.HasSuffix(s, "e") && !strings.HasSuffix(s, "E") || after != "" && (after[0] == '-' || after[0] == '+') {
				continue
			}
		default:
			continue
		}
		sb.WriteRune(r)
	}
	return sb.String()
}

// ---------------------------------------------------------------------------
// Selects

// listItem is an item of a select's list; the groups' labels and the
// rules count when a key moves by pages.
type listItem struct {
	n  *html.Node
	ok bool // it can be chosen
}

func (c *Context) itemsOf(sel *html.Node) []listItem {
	options := map[*html.Node]bool{}
	for _, o := range c.selectOptions(sel) {
		options[o] = true
	}
	var out []listItem
	var walk func(p *html.Node)
	walk = func(p *html.Node) {
		for ch := p.FirstChild; ch != nil; ch = ch.NextSibling {
			switch {
			case options[ch]:
				out = append(out, listItem{ch, !c.isDisabled(ch) && c.cssComputedValue(ch, "", "display") != "none"})
			case isTag(ch, "optgroup", "hr"):
				out = append(out, listItem{n: ch})
				walk(ch)
			case ch.Type == html.ElementNode && !isTag(ch, "select", "datalist"):
				walk(ch)
			}
		}
	}
	walk(sel)
	return out
}

// optionFrom returns the option to choose skip items from item i, or the
// farthest one there is.
func optionFrom(items []listItem, i, dir, skip int) *html.Node {
	var last *html.Node
	for i += dir; i >= 0 && i < len(items); i += dir {
		skip--
		if items[i].ok {
			if last = items[i].n; skip <= 0 {
				break
			}
		}
	}
	return last
}

// menuKey chooses an option of a drop-down select, or opens it.
func (c *Context) menuKey(n *html.Node, k KeyInit) bool {
	arrow := k.Key == "ArrowDown" || k.Key == "ArrowUp"
	if mac := c.onMac(); c.page.popups && (arrow && (mac || k.Modifiers == modAlt) || k.Key == "F4" && !mac && k.Modifiers == 0) {
		return c.openPicker(n)
	}
	if k.Modifiers != 0 {
		return false
	}
	items := c.itemsOf(n)
	at := -1
	for i, it := range items {
		if isTag(it.n, "option") && c.optionSelected(it.n) {
			at = i
		}
	}
	var o *html.Node
	switch k.Key {
	case "ArrowDown", "ArrowRight":
		o = optionFrom(items, at, 1, 1)
	case "ArrowUp", "ArrowLeft":
		o = optionFrom(items, at, -1, 1)
	case "PageDown":
		o = optionFrom(items, at, 1, 3)
	case "PageUp":
		o = optionFrom(items, at, -1, 3)
	case "Home":
		o = optionFrom(items, -1, 1, 1)
	case "End":
		o = optionFrom(items, len(items), -1, 1)
	default:
		return false
	}
	if o != nil {
		c.chooseOption(n, o)
	}
	return true
}

// typeAhead is the text typed to find an option.
type typeAhead struct {
	n    *html.Node
	at   time.Time
	text string
	same rune // typed again and again, it goes through the options with it
}

func (a *typeAhead) active(n *html.Node) bool {
	return a.n == n && time.Since(a.at) < time.Second
}

// controlChar runs the default action of a key's keypress on the control
// with the focus.
func (c *Context) controlChar(n *html.Node, k KeyInit) bool {
	r := []rune(k.Text)
	if len(r) == 0 || k.Modifiers&(modAlt|modCtrl|modMeta) != 0 {
		return false
	}
	if isDateInput(n) {
		return c.dateChar(n, r[0])
	}
	if !isTag(n, "select") {
		return false
	}
	if r[0] == '\r' || r[0] == '\n' {
		return true
	}
	list := layout.ListBox(n)
	if r[0] == ' ' && !c.typed.active(n) {
		if list {
			return c.listBoxSpace(n)
		}
		return c.openPicker(n)
	}
	if !unicode.IsPrint(r[0]) {
		return false
	}
	o := c.typeAheadFind(n, r[0])
	if o == nil {
		return true
	}
	if !list {
		c.chooseOption(n, o)
		return true
	}
	c.listBoxChoose(n, o)
	return true
}

// typeAheadFind returns the option that a letter typed looks up.
func (c *Context) typeAheadFind(sel *html.Node, r rune) *html.Node {
	options := c.selectOptions(sel)
	at := slices.IndexFunc(options, c.optionSelected)
	i := c.typeAheadIndex(sel, r, len(options), at, func(i int) (string, bool) {
		return c.optionLabel(options[i]), !c.isDisabled(options[i])
	})
	if i < 0 {
		return nil
	}
	return options[i]
}

// typeAheadIndex returns which of count labels a letter typed in n looks
// up, at being the selected one, or -1 (Blink's TypeAhead).
func (c *Context) typeAheadIndex(n *html.Node, r rune, count, at int, label func(int) (string, bool)) int {
	a := &c.typed
	if !a.active(n) {
		*a = typeAhead{n: n}
	}
	a.at = time.Now()
	a.text += string(r)
	from, find := 1, a.text
	switch {
	case r == a.same:
		find = string(r)
	case len([]rune(a.text)) > 1:
		a.same, from = 0, 0
	default:
		a.same = r
	}
	from += max(at, 0)
	find = strings.ToLower(find)
	for i := range count {
		i = (from + i) % count
		if s, ok := label(i); ok && strings.HasPrefix(strings.ToLower(strings.TrimLeft(s, " \t\r\n\f")), find) {
			return i
		}
	}
	return -1
}

// ---------------------------------------------------------------------------
// List boxes

// listBox is what the user is selecting in a select shown as a list: from
// the option anchor to end.
type listBox struct {
	anchor, end *html.Node
	on          bool                // the options between are selected, or not
	kept        map[*html.Node]bool // the selection as the anchor was set
	last        string              // selectedSet as change was told last
	apart       bool                // Ctrl moves end without selecting
}

func (c *Context) listBoxOf(n *html.Node) *listBox {
	l := c.hstate().listBox.get(n)
	if l == nil {
		l = &listBox{}
		c.hstate().listBox.set(n, l)
	}
	if l.end != nil && c.selectOf(l.end) != n {
		l.end = nil
	}
	if l.anchor != nil && c.selectOf(l.anchor) != n {
		l.anchor = nil
	}
	return l
}

// listBoxAnchor starts a selection at o, which adds to what is selected,
// or, with only, replaces it.
func (c *Context) listBoxAnchor(n *html.Node, l *listBox, o *html.Node, only bool) {
	l.anchor, l.kept = o, map[*html.Node]bool{}
	for _, o := range c.selectOptions(n) {
		if !only && c.optionSelected(o) {
			l.kept[o] = true
		}
	}
}

// listBoxSelect selects the options from anchor to end, and the others as
// they were, or not at all with only.
func (c *Context) listBoxSelect(n *html.Node, l *listBox, only bool) {
	inside, hs := false, c.hstate()
	for _, it := range c.itemsOf(n) {
		edge := it.n == l.anchor || it.n == l.end
		in := inside || edge
		if edge && l.anchor != l.end {
			inside = !inside
		}
		if !it.ok {
			continue
		}
		on := !only && l.kept[it.n]
		if in {
			on = l.on
		}
		if on != c.optionSelected(it.n) {
			c.selectedState.set(it.n, on)
			c.lyStateChanged(it.n)
		}
		hs.optDirty.set(it.n, true)
	}
}

// listBoxChanged tells input and change if the selection is another.
func (c *Context) listBoxChanged(n *html.Node, l *listBox) {
	if now := c.selectedSet(n); now != l.last {
		l.last = now
		c.userValidity.set(n, true)
		c.fireInputChange(n)
	}
}

// listBoxChoose selects only o.
func (c *Context) listBoxChoose(n, o *html.Node) {
	l := c.listBoxOf(n)
	l.last = c.selectedSet(n)
	l.on, l.end = true, o
	c.listBoxAnchor(n, l, o, true)
	c.listBoxSelect(n, l, true)
	c.listBoxReveal(o)
	c.listBoxChanged(n, l)
}

// listFocusChanged notes that list boxes got or lost the focus: the
// options selected have other colors.
func (c *Context) listFocusChanged(selects ...*html.Node) {
	for _, n := range selects {
		if n != nil && layout.ListBox(n) {
			c.lyStateChanged(c.selectOptions(n)...)
		}
	}
}

func (c *Context) listBoxReveal(o *html.Node) {
	c.scrollIntoViewIn(o, "nearest", "nearest", "instant", reachNearest)
}

// listBoxKey moves through a list box's options.
func (c *Context) listBoxKey(n *html.Node, k KeyInit) bool {
	l := c.listBoxOf(n)
	multiple := hasAttr(n, "multiple")
	items := c.itemsOf(n)
	page := max(1, int(selectDisplaySize(n))-1)
	if b := c.lyBox(n); b != nil && len(items) > 0 {
		if ib := c.lyBox(items[0].n); ib != nil && ib.H > 0 {
			page = max(1, int(b.ContentBox().H/ib.H+.01)-1)
		}
	}
	at := -1
	for i, it := range items {
		if l.end != nil {
			if it.n == l.end {
				at = i
			}
		} else if isTag(it.n, "option") && c.optionSelected(it.n) {
			at = i
			if k.Key == "ArrowUp" || k.Key == "PageUp" {
				break
			}
		}
	}
	if up := k.Key == "ArrowUp" || k.Key == "PageUp"; up && at < 0 {
		at = len(items)
	}
	var o *html.Node
	switch k.Key {
	case "ArrowDown":
		o = optionFrom(items, at, 1, 1)
	case "ArrowUp":
		o = optionFrom(items, at, -1, 1)
	case "PageDown":
		o = optionFrom(items, at, 1, page)
	case "PageUp":
		o = optionFrom(items, at, -1, page)
	case "Home":
		o = optionFrom(items, -1, 1, 1)
	case "End":
		o = optionFrom(items, len(items), -1, 1)
	case "a", "A":
		if !multiple || k.Modifiers != modCtrl && k.Modifiers != modMeta {
			return false
		}
		l.last = c.selectedSet(n)
		l.on = true
		c.listBoxAnchor(n, l, optionFrom(items, -1, 1, 1), false)
		l.end = optionFrom(items, len(items), -1, 1)
		c.listBoxSelect(n, l, false)
		c.listBoxChanged(n, l)
		return true
	case " ":
		return k.Modifiers == modCtrl && c.listBoxSpace(n)
	default:
		return false
	}
	if o == nil {
		return true
	}
	shift := k.Modifiers&modShift != 0
	l.last = c.selectedSet(n)
	l.end = o
	l.apart = multiple && k.Modifiers&(modCtrl|modMeta) != 0
	selects := !multiple || shift || !l.apart
	only := !multiple || !shift && selects
	if selects {
		l.on = true
	}
	if l.anchor == nil || only {
		c.listBoxAnchor(n, l, o, only)
	}
	c.listBoxReveal(o)
	if selects {
		c.listBoxSelect(n, l, only)
		c.listBoxChanged(n, l)
	}
	return true
}

// listBoxSpace toggles the option that Ctrl moved to.
func (c *Context) listBoxSpace(n *html.Node) bool {
	l := c.listBoxOf(n)
	if !hasAttr(n, "multiple") || !l.apart || l.end == nil {
		return true
	}
	c.listBoxClick(n, l, l.end, false, true)
	c.listBoxChanged(n, l)
	return true
}

// listBoxClick selects o as a click does: only it, to it from the anchor
// (Shift), or it as well or no more (Ctrl, Command on a Mac).
func (c *Context) listBoxClick(n *html.Node, l *listBox, o *html.Node, shift, toggle bool) {
	multiple := hasAttr(n, "multiple")
	shift = shift && multiple
	toggle = toggle && multiple && !shift
	l.last = c.selectedSet(n)
	l.on = !(toggle && c.optionSelected(o))
	if l.anchor == nil && shift {
		for _, x := range c.selectOptions(n) {
			if c.optionSelected(x) {
				c.listBoxAnchor(n, l, x, false)
				break
			}
		}
	}
	if l.anchor == nil || !shift {
		c.listBoxAnchor(n, l, o, !toggle)
	}
	l.end = o
	c.listBoxSelect(n, l, !toggle)
}

// optionAt returns the list box and the option of a mouse event's target.
func (c *Context) optionAt(target *html.Node) (sel, o *html.Node) {
	for n := target; n != nil && n.Type == html.ElementNode; n = n.Parent {
		if isTag(n, "option") {
			o = n
		}
		if isTag(n, "select") {
			if layout.ListBox(n) {
				return n, o
			}
			break
		}
	}
	return nil, nil
}

// pressListBox starts selecting in a list box with the primary button.
func (c *Context) pressListBox(target *html.Node, m MouseInit) bool {
	n, o := c.optionAt(target)
	if m.Button != 0 || n == nil || c.isDisabled(n) {
		return false
	}
	l := c.listBoxOf(n)
	l.last = c.selectedSet(n)
	c.mouse.list = n
	if o != nil && !c.isDisabled(o) {
		l.apart = false
		c.listBoxClick(n, l, o, m.Modifiers&modShift != 0, m.Modifiers&modCtrl != 0 || c.onMac() && m.Modifiers&modMeta != 0)
	}
	return true
}

// dragListBox goes on selecting to the option under the mouse, or, off
// the list, to the one nearest to it.
func (c *Context) dragListBox(m MouseInit) {
	n := c.mouse.list
	if !c.isConnected(n) || c.isDisabled(n) {
		return
	}
	l := c.listBoxOf(n)
	var o *html.Node
	best := math.Inf(1)
	for _, x := range c.selectOptions(n) {
		if c.isDisabled(x) || !c.isRendered(x) {
			continue
		}
		r := c.box(x)
		if d := math.Max(0, math.Max(r.y-m.Y, m.Y-(r.y+r.h-.01))); d < best {
			o, best = x, d
		}
	}
	if o == nil || o == l.end {
		return
	}
	if !hasAttr(n, "multiple") {
		l.anchor = o
	} else if l.anchor == nil {
		return
	}
	l.end = o
	c.listBoxSelect(n, l, !hasAttr(n, "multiple"))
	c.listBoxReveal(o)
}

func (c *Context) releaseListBox() {
	n := c.mouse.list
	c.mouse.list = nil
	if n != nil && !c.disposed && c.isConnected(n) {
		c.listBoxChanged(n, c.listBoxOf(n))
	}
}

// HistoryKey returns which way a key goes in the session history: -1 or 1,
// or 0 for another key. On a Mac, Command and an arrow do, as in Chrome,
// where they don't move a caret.
func (c *Context) HistoryKey(k KeyInit) int {
	if !c.onMac() || k.Modifiers != modMeta || c.TextInputType() != "" {
		return 0
	}
	switch k.Key {
	case "ArrowLeft":
		return -1
	case "ArrowRight":
		return 1
	}
	return 0
}

// ---------------------------------------------------------------------------
// Scrolling

// scrollKey scrolls for a key that nothing else took: the scroller around
// the element with the focus, or else around where the mouse was pressed,
// that can still scroll there, or the viewport, and that of the documents
// the frame is in.
func (c *Context) scrollKey(k KeyInit) bool {
	key, mac := k.Key, c.onMac()
	if key == " " {
		key = "PageDown"
		if k.Modifiers&modShift != 0 {
			key = "PageUp"
		}
	} else {
		switch {
		case mac && k.Modifiers == modMeta && key == "ArrowUp":
			key = "Home"
		case mac && k.Modifiers == modMeta && key == "ArrowDown":
			key = "End"
		case mac && k.Modifiers == modAlt && key == "ArrowUp":
			key = "PageUp"
		case mac && k.Modifiers == modAlt && key == "ArrowDown":
			key = "PageDown"
		case k.Modifiers == modCtrl && (key == "Home" || key == "End"):
		case k.Modifiers != 0:
			return false
		}
	}
	dx, dy := 0.0, 0.0
	switch key {
	case "ArrowUp", "PageUp", "Home":
		dy = -1
	case "ArrowDown", "PageDown", "End":
		dy = 1
	case "ArrowLeft":
		dx = -1
	case "ArrowRight":
		dx = 1
	default:
		return false
	}
	// how far: a line, a page but for what stays in view, or all the way
	step := func(size float64) float64 {
		switch key {
		case "Home", "End":
			return math.Inf(1)
		case "PageUp", "PageDown":
			by := size * .875
			if mac {
				by = math.Max(by, size-40)
			}
			return math.Max(math.Floor(by), 1)
		}
		return 40
	}
	n := c.focused
	if n == nil || !c.isConnected(n) {
		if n = c.mouse.last; n != nil && !c.isConnected(n) {
			n = nil
		}
	}
	root := documentElement(c.doc)
	for p := n; p != nil && p.Type == html.ElementNode; p = c.cssInheritParent(p) {
		if p == root || isTag(p, "body") {
			break
		}
		b := c.lyBox(p).ScrollBox()
		if b == nil || b.Style == nil || !b.IsScrollContainer() ||
			dx != 0 && !userScrolls(b.Style.OverflowX) || dy != 0 && !userScrolls(b.Style.OverflowY) {
			continue
		}
		mx, my, ok := c.maxScroll(p)
		if !ok {
			continue
		}
		x, y := c.elementScroll(p)
		if i := c.rendering.smoothScrollOf(p); i >= 0 {
			x, y = c.rendering.smooth[i].to[0], c.rendering.smooth[i].to[1]
		}
		left, right := c.scrollRangeX(p, mx)
		top, bottom := c.scrollRangeY(p, my)
		nx, ny := x, y
		if dx != 0 {
			nx = math.Min(math.Max(x+dx*step(b.PaddingBox().W), left), right)
		} else {
			ny = math.Min(math.Max(y+dy*step(b.PaddingBox().H), top), bottom)
		}
		if nx == x && ny == y {
			continue
		}
		if c.page.popups { // (in a window)
			c.scrollTo(p, nx, ny, "smooth")
		} else {
			c.scrollElement(p, nx, ny, scrollByUser)
		}
		return true
	}
	if ux, uy := c.ViewportUserScrolls(); dx != 0 && ux || dy != 0 && uy {
		vw, vh := c.viewport()
		x, y := c.windowScroll()
		if to := c.page.scrollGoal; to != nil && c == c.page.ctx {
			x, y = to[0], to[1]
		}
		nx, ny := x, y
		if dx != 0 {
			nx += dx * step(vw)
		} else {
			ny += dy * step(vh)
		}
		if nx, ny = c.clampViewportScroll(nx, ny); nx != x || ny != y {
			c.scrollViewport(nx, ny, scrollByUser)
			if c == c.page.ctx {
				c.page.keyScrolled = true
			}
			return true
		}
	}
	if f := c.bctx(); f != nil && f.owner != nil && f.element != nil && !f.owner.disposed {
		return f.owner.scrollKey(k)
	}
	return false
}

// KeyScrolled reports whether a key scrolled the viewport since the last
// call: a window animates the way there.
func (c *Context) KeyScrolled() bool {
	on := c.page.keyScrolled
	c.page.keyScrolled = false
	return on
}

// SetScrollGoal tells where a window that still animates the scrolling of a
// key (KeyScrolled) is on its way to, for the next key to go on from there
// rather than from where the animation is. It is nil once the window is there.
func (c *Context) SetScrollGoal(goal *[2]float64) { c.page.scrollGoal = goal }
