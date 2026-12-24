package browser

import (
	"cmp"
	"context"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
)

// Saved addresses (Options.Autofill) in forms that ask who someone is and
// where they live. One field alone says little: a form has to have three of
// an address's, or two that the page marks as such.

type addressRole int

const (
	noAddress addressRole = iota
	addressCountry
	addressState
	addressName
	addressFirst
	addressMiddle
	addressLast
	addressOrg
	addressStreet
	addressHouse // the number of the street, where it has a field of its own
	addressExtra // the floor
	addressPostal
	addressCity
	addressPostalCity // both in one
	addressPhone
	addressEmail
)

var addressTokens = map[string]addressRole{"name": addressName, "given-name": addressFirst, "additional-name": addressMiddle,
	"family-name": addressLast, "organization": addressOrg, "street-address": addressStreet, "address-line1": addressStreet,
	"address-line2": addressExtra, "address-level1": addressState, "address-level2": addressCity, "postal-code": addressPostal,
	"country": addressCountry, "country-name": addressCountry, "tel": addressPhone, "email": addressEmail}

// What fields for addresses are called, in plainText. The first that matches
// tells: a "billing address city" is a city.
var addressHints = []struct {
	role addressRole
	is   *regexp.Regexp
}{
	{noAddress, regexp.MustCompile(`search|suche|coupon|voucher|gutschein|user ?name|benutzer|utilisateur|utente|usuario|nick|passwor|\burl\b|website|birth|geburt|\bdate\b|datum|gender|title|anrede|\bfax\b|vat\b|mwst|tax|iban|(address|line|street|addr|adresse) ?[3-9]\b|ip address|(country|area|dial) ?code (tel|phone)|(tel|phone) ?(country|area|ext|prefix)|vorwahl|message|nachricht|comment|kommentar|bemerkung`)},
	{addressEmail, regexp.MustCompile(`e ?mail`)},
	{addressPhone, regexp.MustCompile(`phone|telefon|\btel\b|mobile|\bhandy|\bnatel\b|cellulare|\bcell\b`)},
	{addressName, regexp.MustCompile(`vor ?(und )?(nach|zu)name|full ?name|nom et prenom|prenom et nom|nom complet|nome e cognome|nominativo`)},
	{addressFirst, regexp.MustCompile(`first ?name|\bf ?name\b|given ?name|vorname|prenom|\bfirst$`)},
	{addressMiddle, regexp.MustCompile(`middle ?(name|initial)|second name|additional ?name`)},
	{addressLast, regexp.MustCompile(`last ?name|\bl ?name\b|sur ?name|family ?name|nachname|zuname|familienname|cognome|apellido|nom de famille|\blast$`)},
	{addressOrg, regexp.MustCompile(`company|organi[sz]ation|business|\bfirma|unternehmen|societe|entreprise|azienda|\bditta\b|empresa`)},
	{addressCountry, regexp.MustCompile(`country|\bland\b|\bpays\b|\bpaese\b|nazione|\bpais\b|\bstaat\b`)},
	{addressPostalCity, regexp.MustCompile(`(plz|postleitzahl|zip( ?code)?|post(al)? ?code|npa|cap)( und| and| et| e)? (wohn)?(ort|stadt|city|town|ville|localite|citta|localita)\b`)},
	{addressPostal, regexp.MustCompile(`\bzip|post(al)? ?code|postcode|\bplz\b|postleitzahl|code postal|\bnpa\b|\bcap\b|codigo postal`)},
	{addressCity, regexp.MustCompile(`\bcity\b|\btown\b|\b(wohn)?ort\b|\bstadt\b|\bville\b|localit[ey]?|citta|\bcomune\b|ciudad`)},
	{addressState, regexp.MustCompile(`\bstate\b|province|provincia|\bregion|county|kanton|canton|bundesland`)},
	{addressHouse, regexp.MustCompile(`house ?(number|num|no|nr)\b|haus ?(nummer|nr)\b|str(eet|asse)? ?(number|num|no|nr)\b|strassennummer|numero civico|^(nr|no|n)$`)},
	{addressExtra, regexp.MustCompile(`(address|addr|street|line|adresse|strasse)( line)? ?2\b|\bapt\b|apartment|\bsuite\b|\bfloor\b|zusatz|complement|stockwerk|\betage\b`)},
	{addressStreet, regexp.MustCompile(`street|strasse|\bstr\b|address|\baddr\b|adresse|anschrift|\brue\b|\bvia\b|indirizzo|direccion|\bcalle\b`)},
	{addressName, regexp.MustCompile(`^(name|nom|nome|nombre)\b|(your|contact|recipient|customer|billing|shipping|delivery) name|empfanger|destinataire|destinatario|\bname$`)},
}

// address tells what of an address a field is for, and whether the page says
// so rather than its name.
func (l *labelTexts) address(c *Context, n *html.Node) (role addressRole, sure bool) {
	kind := ""
	switch {
	case isTag(n, "input"):
		switch kind = inputType(n); kind {
		case "text", "email", "tel", "number":
		default:
			return noAddress, false
		}
	case !isTag(n, "select", "textarea"):
		return noAddress, false
	}
	field, _ := autofillToken(n)
	if field != "" {
		role = addressTokens[field]
		return role, role != noAddress
	}
	if role, _ := l.card(c, n); role != noCard {
		return noAddress, false // (a name on a card)
	}
	for _, text := range l.of(c, n) {
		for _, h := range addressHints {
			if !h.is.MatchString(text) {
				continue
			}
			switch role = h.role; {
			case kind == "email" && role != addressEmail:
				role = noAddress
			case isTag(n, "textarea") && role != addressStreet && role != addressHouse: // (of a message, mostly)
				role = noAddress
			}
			return role, false
		}
	}
	switch kind {
	case "email":
		return addressEmail, false
	case "tel":
		return addressPhone, false
	}
	return noAddress, false
}

type addressField struct {
	n    *html.Node
	role addressRole
}

// addressFieldsAt finds what an address fills in around a field the user is
// in: nil if that isn't for an address.
func (c *Context) addressFieldsAt(n *html.Node, labels *labelTexts) []addressField {
	if role, _ := labels.address(c, n); role == noAddress || !c.canFill(n) {
		return nil
	}
	form := c.formOwner(n)
	_, group := autofillToken(n)
	var run []addressField
	roles := map[addressRole]bool{}
	marked, found := 0, false
	for _, o := range findAll(rootOf(n), func(o *html.Node) bool {
		return isTag(o, "input", "select", "textarea") && (o == n || c.formOwner(o) == form)
	}) {
		role, sure := labels.address(c, o)
		if role == noAddress || o != n && !c.inSight(o) {
			continue
		}
		if _, g := autofillToken(o); g != group {
			continue
		}
		if roles[role] {
			last := run[len(run)-1].role
			switch {
			case role == addressStreet && last == addressStreet && !roles[addressExtra]:
				role = addressExtra // the second line has the name of the first
			case role == addressEmail && last == addressEmail: // to type it again
			case (role == addressEmail || role == addressPhone || role == addressOrg || role == addressExtra) && o != n:
				continue // another one
			case found:
				goto done
			default: // the start of another address
				run, marked = nil, 0
				clear(roles)
			}
		}
		run = append(run, addressField{o, role})
		roles[role] = true
		found = found || o == n
		if sure {
			marked++
		}
	}
done:
	if !found || len(roles) < 3 && (len(roles) < 2 || marked < 2) {
		return nil
	}
	// A name beside a first name is the last name, and the other way round.
	alone := roles[addressFirst] != roles[addressLast]
	for i := range run {
		if field, _ := autofillToken(run[i].n); run[i].role != addressName || field != "" || !alone {
			continue
		}
		if run[i].role = addressLast; roles[addressLast] {
			run[i].role = addressFirst
		}
	}
	if roles[addressHouse] && !roles[addressStreet] { // "Strasse, Nr." is all of it
		run[slices.IndexFunc(run, func(f addressField) bool { return f.role == addressHouse })].role = addressStreet
	}
	return run
}

// ---------------------------------------------------------------------------
// The popup

type addressOffer struct {
	provider AutofillProvider
	origin   string
	other    string
	secure   bool
}

func (c *Context) offerAddresses(n *html.Node, provider AutofillProvider) bool {
	other, secure, ok := c.formSite()
	return ok && c.showSaved(n, &addressOffer{provider, c.originKey(), other, secure})
}

func (o *addressOffer) typed(string) bool { return false } // an address of their own

func (o *addressOffer) rows(u *popup) []popupItem {
	s := u.saved
	list := o.provider.Addresses()
	s.changed = list.Changed
	if len(list.Items) == 0 && list.Status == "" {
		return nil
	}
	var items []popupItem
	if !o.secure {
		items = append(items, noteRow(notEncrypted))
	}
	if o.other != "" {
		items = append(items, noteRow("This form is from "+o.other+"."))
	}
	for _, x := range list.Items {
		s.vaults[x.Vault] = true
	}
	for _, x := range list.Items {
		title, sub := x.Title, x.Summary
		if title == "" {
			title, sub = sub, ""
		}
		items = append(items, s.row(x.ID, cmp.Or(title, "Address"), sub, x.Vault))
	}
	for _, text := range []string{list.Status, s.failed} {
		if text != "" {
			items = append(items, noteRow(text))
		}
	}
	return items
}

func (o *addressOffer) get(id string) func(context.Context) (any, error) {
	return func(ctx context.Context) (any, error) { return o.provider.Address(ctx, id) }
}

func (o *addressOffer) lasts() time.Duration { return 0 }

// ---------------------------------------------------------------------------
// Filling in

// fill puts an address into the form of a field, but not over what the user
// typed. The country comes first, as pages change the form with it.
func (o *addressOffer) fill(c *Context, n *html.Node, _ string, got any) {
	x := got.(AddressDetails)
	// (counted by role, not by node: scripts may put new ones in place)
	done := map[addressRole]int{}
	for {
		if c.disposed || !c.isConnected(n) || c.originKey() != o.origin {
			return
		}
		var labels labelTexts
		fields := c.addressFieldsAt(n, &labels)
		has := func(role addressRole) bool {
			return slices.ContainsFunc(fields, func(f addressField) bool { return f.role == role })
		}
		var next *addressField
		seen := map[addressRole]int{}
		for i := range fields {
			f := &fields[i]
			if seen[f.role]++; seen[f.role] > done[f.role] && (next == nil || rankOf(f.role) < rankOf(next.role)) {
				next = f
			}
		}
		if next == nil {
			return
		}
		done[next.role]++
		mine := c.fieldText(next.n) != ""
		if isTag(next.n, "select") {
			mine = c.userValidity.get(next.n)
		}
		if mine && next.n != n && !c.autofilled.get(next.n) {
			continue
		}
		c.fillAddress(next.n, x, next.role, has)
	}
}

func rankOf(role addressRole) int { return int(min(role, addressName)) }

func (c *Context) fillAddress(n *html.Node, x AddressDetails, role addressRole, has func(addressRole) bool) {
	text := addressText(x, role, has)
	if text == "" {
		return
	}
	switch role {
	case addressCountry:
		code := countryCode(text, "")
		if field, _ := autofillToken(n); code != "" && (field == "country" || attr(n, "maxlength") == "2") && !isTag(n, "select") {
			text = code
		}
		c.fillControl(n, text, func(options []*html.Node) *html.Node { return c.countryOption(options, text, code) })
		return
	case addressStreet:
		if !isTag(n, "textarea") {
			text = strings.Join(strings.FieldsFunc(text, func(r rune) bool { return r == '\n' || r == '\r' }), ", ")
		}
	}
	c.fillControl(n, text, func(options []*html.Node) *html.Node {
		if o := c.sameOption(options, text); o != nil {
			return o
		}
		// ZH for Zürich (ZH)
		var hit *html.Node
		for _, o := range options {
			if strings.Contains(" "+plainText(c.optionLabel(o))+" ", " "+plainText(text)+" ") {
				if hit != nil {
					return nil
				}
				hit = o
			}
		}
		return hit
	})
}

// addressText is what of an address goes into a field, given what the form
// has fields for.
func addressText(x AddressDetails, role addressRole, has func(addressRole) bool) string {
	join := func(sep string, parts ...string) string {
		return strings.Join(slices.DeleteFunc(parts, func(s string) bool { return s == "" }), sep)
	}
	// (one name of several is the last, the rest are first ones)
	full := cmp.Or(x.Name, join(" ", x.First, x.Middle, x.Last))
	first, last := x.First, x.Last
	if first == "" && last == "" {
		if names := strings.Fields(full); len(names) > 1 {
			first, last = strings.Join(names[:len(names)-1], " "), names[len(names)-1]
		} else {
			last = full
		}
	}
	switch role {
	case addressName:
		return full
	case addressFirst:
		return first
	case addressMiddle:
		return x.Middle
	case addressLast:
		return last
	case addressOrg:
		return x.Organization
	case addressStreet, addressHouse:
		street, house := x.Street, ""
		if has(addressHouse) {
			street, house = splitStreet(street)
		}
		if role == addressHouse {
			return house
		}
		if !has(addressExtra) {
			return join("\n", street, x.Extra)
		}
		return street
	case addressExtra:
		return x.Extra
	case addressPostal:
		return x.PostalCode
	case addressCity:
		return x.City
	case addressPostalCity:
		return join(" ", x.PostalCode, x.City)
	case addressState:
		return x.State
	case addressCountry:
		return x.Country
	case addressPhone:
		return x.Phone
	case addressEmail:
		return x.Email
	}
	return ""
}

var (
	houseAfter  = regexp.MustCompile(`^(.*\D)[\s,]+(\d+\s?[a-zA-Z]?(?:\s?[-/]\s?\d+\s?[a-zA-Z]?)?)$`)
	houseBefore = regexp.MustCompile(`^(\d+[a-zA-Z]?(?:[-/]\d+[a-zA-Z]?)?)[\s,]+(\D.*)$`)
)

// splitStreet splits Bahnhofstrasse 12a, or 12 Main Street.
func splitStreet(s string) (street, house string) {
	s = strings.TrimSpace(s)
	if m := houseAfter.FindStringSubmatch(s); m != nil {
		return strings.TrimRight(m[1], " ,"), m[2]
	}
	if m := houseBefore.FindStringSubmatch(s); m != nil {
		return m[2], m[1]
	}
	return s, ""
}

// ---------------------------------------------------------------------------
// Countries

// countryLanguages are those that a saved country may be written in.
var countryLanguages = []string{"en", "de", "fr", "it", "es", "pt", "nl"}

var countries sync.Map // the codes of countries by their names in a language

func countriesIn(lang string) map[string]string {
	if m, ok := countries.Load(lang); ok {
		return m.(map[string]string)
	}
	m := map[string]string{}
	for _, short := range []bool{true, false} {
		for code, name := range js.RegionNames(lang, short) {
			m[plainText(name)] = code
		}
	}
	if lang == "en" {
		for name, code := range map[string]string{"usa": "US", "united states of america": "US", "great britain": "GB", "england": "GB",
			"czech republic": "CZ", "holland": "NL", "the netherlands": "NL", "turkey": "TR"} {
			m[name] = code
		}
	}
	countries.Store(lang, m)
	return m
}

var countryCodes = sync.OnceValue(func() map[string]bool {
	codes := map[string]bool{}
	for _, code := range countriesIn("en") {
		codes[code] = true
	}
	return codes
})

// countryCode returns the code of a country that is given by its name, in
// the page's language or one of some others, or by its code ("" for none).
func countryCode(name, lang string) string {
	text := plainText(name)
	if text == "" {
		return ""
	}
	langs := countryLanguages
	if lang != "" && !slices.Contains(langs, lang) {
		langs = append([]string{lang}, langs...)
	}
	for _, l := range langs {
		if code := countriesIn(l)[text]; code != "" {
			return code
		}
	}
	if code := strings.ToUpper(text); countryCodes()[code] {
		return code
	}
	return ""
}

// countryOption finds the option of a country: by its code or its name, in
// any language that the page may be in.
func (c *Context) countryOption(options []*html.Node, name, code string) *html.Node {
	if o := c.sameOption(options, name, code); o != nil || code == "" {
		return o
	}
	lang := ""
	if root := documentElement(c.doc); root != nil {
		lang, _, _ = strings.Cut(strings.ToLower(attr(root, "lang")), "-")
	}
	for _, o := range options {
		if countryCode(c.optionLabel(o), lang) == code {
			return o
		}
	}
	return nil
}
