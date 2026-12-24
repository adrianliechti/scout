package browser

import (
	"context"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"golang.org/x/text/unicode/norm"

	"github.com/adrianliechti/scout/html"
)

// What the user's password manager has for the forms of pages
// (Options.Autofill): logins (login.go), payment cards (card.go) and
// addresses (address.go). Pressing a field that takes one of them shows a
// popup with those there are. Nothing is put into a page, and no script of
// it can tell, before the user picks one.

// savedPopup is what the popup of a field with saved items has.
type savedPopup struct {
	offer
	ctx   context.Context // until it closes
	close context.CancelFunc

	search string // placeholder while the search field has the keyboard
	vaults map[string]bool
	titles map[string]string // of the items shown, by ID

	changed <-chan struct{} // the list waits for this
	fetch   *savedFetch
	picked  string // the item that fills in once what it holds is there
	failed  string
}

// offer is a kind of saved items in a popup.
type offer interface {
	// rows lists what there is now, having called u.saved.row for each item.
	// None closes the popup.
	rows(u *popup) []popupItem
	// typed takes what the user typed into the field, and reports whether
	// the popup stays.
	typed(text string) bool
	// get returns what fetches the rest of an item, nil if it takes nothing.
	get(id string) func(context.Context) (any, error)
	// lasts is how long what get fetched is good for (0: any time).
	lasts() time.Duration
	// fill fills in the form of the field n. The popup has closed.
	fill(c *Context, n *html.Node, id string, got any)
}

// savedFetch gets what an item holds. It starts as the user highlights the
// item, as it can take a second: the page sees it only if they pick it.
type savedFetch struct {
	id     string
	now    chan struct{} // closed when picked: do not wait for the highlight to rest
	cancel context.CancelFunc
	done   bool
	at     time.Time
	value  any
	err    error
}

// savedRest is how long an item has to stay highlighted to be fetched.
const savedRest = 150 * time.Millisecond

// offerSaved shows what there is to fill in for a field, and reports whether
// it did. asked is for a key the user pressed for it: a mere press on a field
// they have filled in shows only logins.
func (c *Context) offerSaved(n *html.Node, asked bool) bool {
	provider := c.page.b.opts.Autofill
	if !c.page.popups || provider == nil {
		return false
	}
	var labels labelTexts
	if role, _ := labels.card(c, n); role != noCard {
		if f := c.cardFieldsAt(n, &labels); f != nil {
			if !asked && c.fieldText(n) != "" && !c.autofilled.get(n) {
				return false
			}
			return provider.AutofillEnabled(AutofillCards) && c.offerCards(n, provider)
		}
	}
	if provider.AutofillEnabled(AutofillAddresses) && c.addressFieldsAt(n, &labels) != nil {
		if !asked && c.fieldText(n) != "" && !c.autofilled.get(n) {
			return false
		}
		return c.offerAddresses(n, provider)
	}
	return provider.AutofillEnabled(AutofillLogins) && c.offerLogins(n, provider, &labels)
}

func (c *Context) showSaved(n *html.Node, o offer) bool {
	s := &savedPopup{offer: o, vaults: map[string]bool{}}
	s.ctx, s.close = context.WithCancel(context.Background())
	u := &popup{owner: c, target: n, kind: "saved", saved: s}
	if !c.showPopupOf(u) {
		s.close()
		return false
	}
	u.watch()
	return true
}

// savedTyped takes what the user types in a field with a popup of saved
// items, and reports whether that shows still.
func (c *Context) savedTyped(n *html.Node) bool {
	u := c.page.popup
	if u == nil || u.saved == nil || u.target != n {
		return false
	}
	if !u.saved.typed(c.fieldText(n)) {
		c.page.closePopup()
		return false
	}
	u.key = false
	u.refresh()
	return true
}

// ---------------------------------------------------------------------------
// The popup

func noteRow(text string) popupItem { return popupItem{Label: text, Note: true} }

// savedItems lists what the popup shows now. None closes it.
func (u *popup) savedItems() []popupItem {
	s := u.saved
	if s.picked != "" {
		return []popupItem{noteRow("Getting “" + s.titles[s.picked] + "”…")}
	}
	s.titles = map[string]string{}
	return s.rows(u)
}

// row is the row of an item. Its vault is named if items come from several.
func (s *savedPopup) row(id, title, sub, vault string) popupItem {
	it := popupItem{Key: id, Label: title, Sub: sub}
	if len(s.vaults) > 1 {
		it.Hint = vault
	}
	s.titles[id] = title
	return it
}

// watch shows the list again once the provider has more.
func (u *popup) watch() {
	c, s := u.owner, u.saved
	changed := s.changed
	if changed == nil {
		return
	}
	go func() {
		select {
		case <-s.ctx.Done():
			return
		case <-changed:
		}
		c.post(func() {
			if c.page.popup == u && s.changed == changed {
				u.refresh()
			}
		})
	}()
}

// refresh shows what the popup has now.
func (u *popup) refresh() {
	before := u.saved.changed
	u.update()
	if u.owner.page.popup == u && u.saved.changed != before {
		u.watch()
	}
}

// savedPicked takes what the user did in the popup.
func (u *popup) savedPicked(what, v string) {
	c, s := u.owner, u.saved
	login, _ := s.offer.(*loginOffer)
	_, shown := s.titles[v]
	switch what {
	case "cancel", "done":
		c.page.closePopup()
	case "active": // the item highlighted ("" none)
		if s.picked != "" {
			return
		}
		if shown {
			u.fetchSaved(v)
		} else if s.fetch != nil {
			s.fetch.cancel()
			s.fetch = nil
		}
	case "search":
		if s.search != "" && s.picked == "" {
			login.text = v
			u.refresh()
		}
	case "pick":
		if v == "search" && login != nil && s.search == "" {
			s.search, s.failed = "Search "+login.kind(), ""
			u.refresh()
			return
		}
		if !shown || s.picked != "" {
			return
		}
		c.notifyActivation()
		s.failed = ""
		if s.get(v) == nil {
			c.page.closePopup()
			s.fill(c, u.target, v, nil)
			return
		}
		u.fetchSaved(v)
		if s.fetch.done {
			u.fetched()
			return
		}
		close(s.fetch.now)
		s.picked = v
		u.refresh()
	}
}

// fetchSaved has what an item holds on its way.
func (u *popup) fetchSaved(id string) {
	c, s := u.owner, u.saved
	get := s.get(id)
	if f := s.fetch; f != nil {
		fresh := !f.done || s.lasts() == 0 || time.Since(f.at) < s.lasts()
		if get != nil && f.id == id && f.err == nil && fresh {
			return
		}
		f.cancel()
		s.fetch = nil
	}
	if get == nil {
		return
	}
	ctx, cancel := context.WithCancel(s.ctx)
	f := &savedFetch{id: id, now: make(chan struct{}), cancel: cancel}
	s.fetch = f
	go func() {
		defer cancel()
		rest := time.NewTimer(savedRest)
		defer rest.Stop()
		select {
		case <-ctx.Done():
			return
		case <-f.now:
		case <-rest.C:
		}
		v, err := get(ctx)
		if ctx.Err() != nil {
			return
		}
		c.post(func() {
			if c.page.popup != u || s.fetch != f {
				return
			}
			f.value, f.err, f.at, f.done = v, err, time.Now(), true
			if s.picked == id {
				u.fetched()
			}
		})
	}()
}

// fetched fills in the item the user picked, or tells why it cannot.
func (u *popup) fetched() {
	c, s := u.owner, u.saved
	f := s.fetch
	s.fetch, s.picked = nil, ""
	if f.err != nil {
		s.failed = f.err.Error()
		u.refresh()
		return
	}
	c.page.closePopup()
	s.fill(c, u.target, f.id, f.value)
}

// ---------------------------------------------------------------------------
// Where a form is from

// formSite tells the user where what they pick goes, if that is not the site
// of the window, and whether nobody on the network can read it. ok is false
// for a document that gets nothing: one without a site.
func (c *Context) formSite() (other string, secure, ok bool) {
	top := c.page.ctx
	if top == nil || c.disposed {
		return "", false, false
	}
	site := func(c *Context) *url.URL {
		u, err := url.Parse(c.origin())
		if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Hostname() == "" {
			return nil
		}
		return u
	}
	u := site(c)
	if u == nil {
		return "", false, false
	}
	secure = potentiallyTrustworthy(u)
	for f := c.bctx(); f != nil; f = f.parent { // (whoever changes the page around it can put another there)
		if f.ctx != nil {
			at := site(f.ctx)
			secure = secure && at != nil && potentiallyTrustworthy(at)
		}
	}
	if c.origin() != top.origin() {
		other = u.Host
	}
	return other, secure, true
}

// ---------------------------------------------------------------------------
// Filling in

// canFill reports whether the user could type into a field.
func (c *Context) canFill(n *html.Node) bool {
	if !c.isConnected(n) || c.isDisabled(n) || hasAttr(n, "readonly") || c.inertAttr(n) || !c.isRendered(n) ||
		c.cssComputedValue(n, "", "visibility") != "visible" {
		return false
	}
	b := c.box(n)
	return b.w > 3 && b.h > 3
}

// inSight reports whether the user can fill a field in and could see it, or
// scroll to it: a page must not get more of a card or an address than they
// think, by fields it hides from them.
func (c *Context) inSight(n *html.Node) bool {
	if !c.canFill(n) {
		return false
	}
	for d, e := c, n; ; {
		for p := e; p != nil; p = d.cssInheritParent(p) {
			if o, err := strconv.ParseFloat(d.cssProp(p, "opacity"), 64); err == nil && o < .1 {
				return false
			}
		}
		r := d.box(e)
		sx, sy := d.windowScroll()
		if r.w <= 3 || r.h <= 3 || r.x+r.w+sx < 3 || r.y+r.h+sy < 3 {
			return false
		}
		for b := d.lyBox(e); b != nil; b = b.ContainerBox() {
			for _, clip := range []func() (w, h float64, ok bool){
				func() (float64, float64, bool) { r, ok := b.OwnClip(); return r.W, r.H, ok },
				func() (float64, float64, bool) { r, ok := b.OverflowClip(nil); return r.W, r.H, ok },
			} {
				if w, h, ok := clip(); ok && (w < 3 || h < 3) {
					return false
				}
			}
		}
		f := d.bctx()
		if f == nil || f.parent == nil || f.owner == nil || f.owner.disposed {
			return true
		}
		if d, e = f.owner, f.element; !d.isRendered(e) || d.cssComputedValue(e, "", "visibility") != "visible" {
			return false
		}
	}
}

// fillField puts a text into a field, as an edit of the user's.
func (c *Context) fillField(n *html.Node, v string) {
	c.editField(n, 0, utf16Len(c.fieldText(n)), v, editAlone, editEvent{typ: "insertReplacementText"})
	if !c.disposed && c.isConnected(n) {
		c.autofilled.set(n, true)
		c.commitChange(n)
	}
}

// fillControl puts a text into a field, or chooses the option of a select
// that pick finds.
func (c *Context) fillControl(n *html.Node, text string, pick func(options []*html.Node) *html.Node) {
	if !isTag(n, "select") {
		if limit, ok := parseHTMLNonNegInt(attr(n, "maxlength")); text != "" && (!ok || int64(utf16Len(text)) <= limit) {
			c.fillField(n, text)
		}
		return
	}
	options := slices.DeleteFunc(c.selectOptions(n), func(o *html.Node) bool { return c.isDisabled(o) })
	if o := pick(options); o != nil {
		c.autofilled.set(n, true)
		c.chooseOption(n, o)
	}
}

// sameOption finds the option with one of some texts as its value or label.
func (c *Context) sameOption(options []*html.Node, texts ...string) *html.Node {
	for _, text := range texts {
		if text = plainText(text); text == "" {
			continue
		}
		for _, o := range options {
			if plainText(c.optionLabel(o)) == text || plainText(c.optionValue(o)) == text {
				return o
			}
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// What fields say of themselves

// plainText is a text as the patterns of fields' names have it: lower case,
// without accents, a space between the words of cardNumber and card_number.
func plainText(s string) string {
	var b strings.Builder
	var last rune
	for _, r := range norm.NFD.String(s) {
		switch {
		case unicode.Is(unicode.Mn, r):
			continue
		case r == 'ß':
			b.WriteString("ss")
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			if last != ' ' && last != 0 && (unicode.IsUpper(r) && unicode.IsLower(last) || unicode.IsDigit(r) != unicode.IsDigit(last)) {
				b.WriteByte(' ')
			}
			b.WriteRune(unicode.ToLower(r))
		default:
			if last != ' ' && last != 0 {
				b.WriteByte(' ')
			}
			r = ' '
		}
		last = r
	}
	return strings.TrimSpace(b.String())
}

// labelTexts has the labels of the fields of documents, which take a walk
// through each to find.
type labelTexts map[*html.Node]map[*html.Node]string

// of returns what tells a field's use, the surest first: its names, and what
// the user reads.
func (l *labelTexts) of(c *Context, n *html.Node) [2]string {
	root := rootOf(n)
	texts, ok := (*l)[root]
	if !ok {
		texts = map[*html.Node]string{}
		for _, e := range findAll(root, func(e *html.Node) bool { return isTag(e, "label") }) {
			if at := c.labelControl(e); at != nil {
				texts[at] += " " + textContent(e)
			}
		}
		if *l == nil {
			*l = labelTexts{}
		}
		(*l)[root] = texts
	}
	return [2]string{
		plainText(attr(n, "name") + " " + attr(n, "id") + " " + strings.TrimPrefix(attr(n, "autocomplete"), "off")),
		plainText(texts[n] + " " + attr(n, "aria-label") + " " + attr(n, "placeholder") + " " + attr(n, "title")),
	}
}

// autofillToken is the kind of a field that its autocomplete attribute has
// ("" for none), and which of several groups it is in.
func autofillToken(n *html.Node) (field, group string) {
	tokens := strings.Fields(autofillValue(n))
	if len(tokens) > 0 && tokens[len(tokens)-1] == "webauthn" {
		tokens = tokens[:len(tokens)-1]
	}
	if len(tokens) == 0 {
		return "", ""
	}
	last := len(tokens) - 1
	field = tokens[last]
	for _, t := range tokens[:last] {
		if t == "shipping" || t == "billing" || strings.HasPrefix(t, "section-") {
			group += t + " "
		}
	}
	if field == "on" || field == "off" {
		field = ""
	}
	return field, group
}
