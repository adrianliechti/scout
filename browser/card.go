package browser

import (
	"cmp"
	"context"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/adrianliechti/scout/html"
)

// Saved payment cards (Options.Autofill) in checkout forms. Shops often have
// the fields for a card in frames of whoever takes the payment, one for each:
// cards go into any frame that the user picks one in, and into the others of
// its origin, and the popup names it. Cards never go into a page that is not
// encrypted.

type cardRole int

const (
	noCard cardRole = iota
	cardNumber
	cardExpiry // month and year
	cardMonth
	cardYear
	cardCode
	cardHolder
)

var cardTokens = map[string]cardRole{"cc-number": cardNumber, "cc-exp": cardExpiry, "cc-exp-month": cardMonth,
	"cc-exp-year": cardYear, "cc-csc": cardCode, "cc-name": cardHolder}

// What fields for cards are called, in plainText.
var (
	cardNot   = regexp.MustCompile(`gift|geschenk|gutschein|cadeau|regalo|loyal|voucher|coupon|member|kunden|treue|fidel|birth|geburt`)
	cardHints = []struct {
		role cardRole
		is   *regexp.Regexp
	}{
		{cardHolder, regexp.MustCompile(`\bcard ?(holder|owner)|\bholder ?name|name ?(as )?(it appears )?on ?(the |your )?(credit )?card|\b(cc|card) ?name|karten ?inhaber|titulaire|titolare|intestatario|titular\b|nom sur la carte`)},
		{cardCode, regexp.MustCompile(`\bc[vs][vc] ?\d?\b|\b(card|cc) ?(cvc|cvv|csc|cvn|cid)|\bcvn\b|(security|card|verification) ?(code|value)|pru?e?f(ziffer|nummer)|sicherheits ?(code|nummer)|karten ?code|cryptogramme|code de (securite|verification)|codice (di )?sicurezza|codigo de seguridad`)},
		{cardExpiry, regexp.MustCompile(`(\b|card|cc)exp(iry|iration|ires|date|month|year|\b)|\b(card|cc) ?(month|year)|valid (thru|until|to)|gu?e?ltig|ablauf|verfall|scadenza|caducidad|vencimiento|^mm (yy|jj|aa)`)},
		{cardNumber, regexp.MustCompile(`\b(card|cc|credit ?card) ?(number|num|no|nr)\b|\bpan\b|karten ?(nummer|nr)|numero (de |della )?(la )?cart[ea]|numero de (la )?tarjeta|^(credit ?card|kredit ?karte)$`)},
	}
	monthHint = regexp.MustCompile(`month|monat|\bmois\b|\bmese?\b|\bmm\b`)
	yearHint  = regexp.MustCompile(`year|jahr|annee|\banno\b|\bano\b|\b(yy|jj|aa)(yy|jj|aa)?\b`)
)

// card tells what of a card a field is for, and whether the page says so
// rather than its name.
func (l *labelTexts) card(c *Context, n *html.Node) (role cardRole, sure bool) {
	if !isTag(n, "select") {
		if !isTag(n, "input") {
			return noCard, false
		}
		switch inputType(n) {
		case "text", "tel", "number", "password", "month":
		default:
			return noCard, false
		}
	}
	if field, _ := autofillToken(n); field != "" {
		role = cardTokens[field]
		return role, role != noCard
	}
	texts := l.of(c, n)
	for _, text := range texts {
		if cardNot.MatchString(text) {
			return noCard, false
		}
	}
	for _, text := range texts {
		for _, h := range cardHints {
			if h.is.MatchString(text) {
				if h.role == cardExpiry {
					return c.expiryRole(n, texts), false
				}
				return h.role, false
			}
		}
	}
	return noCard, false
}

// expiryRole tells whether a field is for the month, the year or both.
func (c *Context) expiryRole(n *html.Node, texts [2]string) cardRole {
	for _, text := range texts {
		switch month, year := monthHint.MatchString(text), yearHint.MatchString(text); {
		case month && !year:
			return cardMonth
		case year && !month:
			return cardYear
		}
	}
	if !isTag(n, "select") {
		return cardExpiry
	}
	if months := len(c.selectOptions(n)); months == 12 || months == 13 {
		return cardMonth
	}
	return cardYear
}

// cardField is a field that a card fills in, in the document c.
type cardField struct {
	c    *Context
	n    *html.Node
	role cardRole
}

// cardFieldsAt finds what a card fills in around a field the user is in:
// nil if that isn't for a card.
func (c *Context) cardFieldsAt(n *html.Node, labels *labelTexts) []cardField {
	if !c.canFill(n) {
		return nil
	}
	var out []cardField
	sure := false
	add := func(d *Context, within *html.Node, of func(role cardRole, o *html.Node) bool) {
		for _, o := range findAll(within, func(o *html.Node) bool { return isTag(o, "input", "select") }) {
			role, s := labels.card(d, o)
			if role == noCard || !of(role, o) || o != n && !d.inSight(o) {
				continue
			}
			out, sure = append(out, cardField{d, o, role}), sure || s
		}
	}
	form := c.formOwner(n)
	add(c, rootOf(n), func(_ cardRole, o *html.Node) bool { return c.formOwner(o) == form })
	if !slices.ContainsFunc(out, func(f cardField) bool { return f.n == n }) {
		return nil
	}
	top := c.page.ctx
	for _, d := range append([]*Context{top}, c.page.frameContexts()...) {
		if d == c || d.disposed || d.doc == nil || c.bctx() == nil || d.bctx() == nil || d.bctx().top() != c.bctx().top() {
			continue
		}
		if _, secure, ok := d.formSite(); !ok || !secure {
			continue
		}
		switch {
		case d.originKey() == c.originKey():
			add(d, d.doc, func(cardRole, *html.Node) bool { return true })
		case d == top: // which has only the name beside the frames
			add(d, d.doc, func(role cardRole, _ *html.Node) bool { return role == cardHolder })
		}
	}
	// By their names alone, a number and the like make a card's.
	roles := map[cardRole]bool{}
	for _, f := range out {
		roles[f.role] = true
	}
	if !sure && (len(roles) < 2 || !roles[cardNumber] && !roles[cardCode]) {
		return nil
	}
	return out
}

// fieldsOf returns the field to fill in for a role, that the user is in if it
// is one, or several that take a part of the number each.
func fieldsOf(all []cardField, n *html.Node, role cardRole) []cardField {
	var out []cardField
	at := 0
	for _, f := range all {
		if f.role == role {
			if f.n == n {
				at = len(out)
			}
			out = append(out, f)
		}
	}
	if role == cardNumber && len(out) == 4 && !slices.ContainsFunc(out, func(f cardField) bool { return attr(f.n, "maxlength") != "4" || f.c != out[0].c }) {
		return out
	}
	return out[min(at, len(out)):min(at+1, len(out))]
}

// ---------------------------------------------------------------------------
// The popup

type cardOffer struct {
	provider AutofillProvider
	origin   string
	other    string // whose frame it is, if not the page's
	secure   bool
	shown    map[string]Card
}

func (c *Context) offerCards(n *html.Node, provider AutofillProvider) bool {
	other, secure, ok := c.formSite()
	return ok && c.showSaved(n, &cardOffer{provider: provider, origin: c.originKey(), other: other, secure: secure})
}

func (o *cardOffer) typed(string) bool { return false } // a card of their own

func (o *cardOffer) rows(u *popup) []popupItem {
	s := u.saved
	list := o.provider.Cards()
	s.changed = list.Changed
	if len(list.Items) == 0 && list.Status == "" {
		return nil
	}
	if !o.secure {
		s.changed = nil
		return []popupItem{noteRow("This page is not encrypted. Scout does not fill in cards here.")}
	}
	var items []popupItem
	if o.other != "" {
		items = append(items, noteRow("This form is from "+o.other+"."))
	}
	for _, x := range list.Items {
		s.vaults[x.Vault] = true
	}
	y, m, _ := time.Now().Date()
	expired := func(x Card) bool { return x.Year > 0 && (x.Year < y || x.Year == y && x.Month < int(m)) }
	o.shown = map[string]Card{}
	for _, late := range []bool{false, true} { // expired ones last
		for _, x := range list.Items {
			if expired(x) != late {
				continue
			}
			sub := x.Brand
			if x.Last4 != "" {
				sub = strings.TrimSpace(sub + " •••• " + x.Last4)
			}
			if x.Year > 0 {
				when := fmt.Sprintf("%02d/%02d", x.Month, x.Year%100)
				if late {
					when = "expired " + when
				}
				sub = strings.TrimPrefix(sub+" · "+when, " · ")
			}
			o.shown[x.ID] = x
			items = append(items, s.row(x.ID, cmp.Or(x.Title, "Card"), sub, x.Vault))
		}
	}
	for _, text := range []string{list.Status, s.failed} {
		if text != "" {
			items = append(items, noteRow(text))
		}
	}
	return items
}

func (o *cardOffer) get(id string) func(context.Context) (any, error) {
	return func(ctx context.Context) (any, error) { return o.provider.Card(ctx, id) }
}

func (o *cardOffer) lasts() time.Duration { return 0 }

// ---------------------------------------------------------------------------
// Filling in

func (o *cardOffer) fill(c *Context, n *html.Node, _ string, got any) {
	card := got.(CardDetails)
	for _, role := range []cardRole{cardNumber, cardExpiry, cardMonth, cardYear, cardCode, cardHolder} {
		// The page's scripts run in between, and may change the form.
		if c.disposed || !c.isConnected(n) {
			return
		}
		if _, secure, ok := c.formSite(); !ok || !secure || c.originKey() != o.origin {
			return
		}
		var labels labelTexts
		fields := fieldsOf(c.cardFieldsAt(n, &labels), n, role)
		for i, f := range fields {
			if !f.c.disposed && f.c.canFill(f.n) {
				f.c.fillCard(f.n, card, role, i, len(fields), labels.of(f.c, f.n)[1])
			}
		}
	}
}

// fillCard fills in one of a card's fields, the ith of those of its role.
func (c *Context) fillCard(n *html.Node, card CardDetails, role cardRole, i, of int, label string) {
	switch role {
	case cardNumber:
		number := card.Number
		if of > 1 {
			number = number[min(4*i, len(number)):]
			if i < of-1 {
				number = number[:min(4, len(number))]
			}
		}
		c.fillControl(n, number, func([]*html.Node) *html.Node { return nil })
	case cardCode:
		c.fillControl(n, card.Code, func([]*html.Node) *html.Node { return nil })
	case cardHolder:
		c.fillControl(n, card.Holder, func(options []*html.Node) *html.Node { return c.sameOption(options, card.Holder) })
	}
	if card.Month < 1 || card.Month > 12 || card.Year == 0 {
		return
	}
	month, year := fmt.Sprintf("%02d", card.Month), strconv.Itoa(card.Year)
	short := fmt.Sprintf("%02d", card.Year%100)
	limit, limited := parseHTMLNonNegInt(attr(n, "maxlength"))
	switch role {
	case cardExpiry:
		text := expiryText(month, year, attr(n, "placeholder")+" "+attr(n, "aria-label"), limit, limited)
		if inputType(n) == "month" {
			text = year + "-" + month
		}
		c.fillControl(n, text, func([]*html.Node) *html.Node { return nil })
	case cardMonth:
		c.fillControl(n, month, func(options []*html.Node) *html.Node { return c.monthOption(options, card.Month) })
	case cardYear:
		text := year
		if limited && limit < 4 || regexp.MustCompile(`\b(yy|jj|aa)\b`).MatchString(label) {
			text = short
		}
		c.fillControl(n, text, func(options []*html.Node) *html.Node { return c.sameOption(options, year, short) })
	}
}

var expiryForm = regexp.MustCompile(`(?i)\bmm?(\s*[/.\-]\s*|\s*)((?:yy|jj|aa){1,2})\b`)

// expiryText is an expiry date as a field takes it, going by the example it
// shows, or its length.
func expiryText(month, year, example string, limit int64, limited bool) string {
	short := year[len(year)-2:]
	if m := expiryForm.FindStringSubmatch(example); m != nil {
		if len(m[2]) == 2 {
			year = short
		}
		if text := month + m[1] + year; !limited || int64(len(text)) <= limit {
			return text
		}
	}
	switch {
	case limited && limit == 4:
		return month + short
	case limited && limit == 6:
		return month + year
	}
	return month + "/" + short
}

// monthOption finds the option of a month: by its number, or its place if
// the options have names. What comes before is no month.
func (c *Context) monthOption(options []*html.Node, month int) *html.Node {
	for _, o := range options {
		text, _, _ := strings.Cut(plainText(c.optionLabel(o)), " ")
		if m, err := strconv.Atoi(text); err == nil && m == month {
			return o
		}
	}
	if len(options) == 12 || len(options) == 13 {
		return options[len(options)-13+month]
	}
	return nil
}
