package browser

import (
	"context"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/adrianliechti/scout/html"
)

// Saved logins (Options.Autofill) in sign-in forms. Pressing a username,
// password or one-time code field shows the logins for the site in a popup,
// from which the user can search all others. What a page is offered goes by
// the origin the engine loaded it from; a frame of another origin than the
// window's page gets nothing. Nothing is put into a page, and no script of
// it can tell, before the user picks a login.

// ---------------------------------------------------------------------------
// Finding the fields

type loginRole int

const (
	notLogin loginRole = iota
	loginUser
	loginPass
	loginNewPass // to choose a password: nothing saved goes there
	loginOTP
)

var (
	otpHint   = regexp.MustCompile(`(?i)(^|[^a-z])(otp|totp|2 ?fa|mfa|tfa)([^a-z]|$)|one.?time|two.?factor|verif\w*.?code|auth\w*.?code|otp(code|input|field|pin)`)
	otpLabel  = regexp.MustCompile(`\b(t?otp|(authenticator( app)?|authentication|verification) (code|passcode)|one time (code|password|passcode|pin))\b|bestatigungs ?code|einmal(code|passwort)|code (de verification|de validation|d authentification)|codice di (verifica|autenticazione)`)
	otherCode = regexp.MustCompile(`\b(card|cvv|cvc|coupon|promo|voucher|postal|zip|gift)\b`)
	codeName  = regexp.MustCompile(`(?i)^(code|pin|token|otc)$`)
	userHint  = regexp.MustCompile(`(?i)user|login|log.?on|sign.?in|account|identifier`)
	mailHint  = regexp.MustCompile(`(?i)e.?mail`)
	formHint  = regexp.MustCompile(`(?i)log.?(in|on)|sign.?in|authenticat`)
)

func loginFormText(form *html.Node) string {
	return attr(form, "id") + " " + attr(form, "name") + " " + attr(form, "class") + " " + attr(form, "action")
}

// A PIN or a code alone could belong to a card or a promotion. Look for
// a verification label or a numeric field in an authentication challenge.
// Google Authenticator uses a telephone input named Pin and permits spaces.
func (l *labelTexts) oneTimeCode(c *Context, n *html.Node) bool {
	texts := l.of(c, n)
	if otherCode.MatchString(texts[0]) || otherCode.MatchString(texts[1]) {
		return false
	}
	if otpHint.MatchString(texts[0]) || otpLabel.MatchString(texts[1]) {
		return true
	}
	if !codeName.MatchString(attr(n, "name")) && !codeName.MatchString(attr(n, "id")) {
		return false
	}
	t := inputType(n)
	if t != "tel" && t != "number" && attr(n, "inputmode") != "numeric" {
		return false
	}
	about, _, _ := strings.Cut(loginFormText(c.formOwner(n)), "?")
	if c.url != nil {
		about += " " + c.url.Path
	}
	if otpHint.MatchString(about) {
		return true
	}
	if t == "tel" && strings.EqualFold(attr(n, "name"), "pin") && attr(n, "pattern") == "[0-9 ]*" {
		return formHint.MatchString(about) || strings.Contains(texts[1], "code")
	}
	return false
}

// login tells what of a login a field is for, and whether the page says so.
func (l *labelTexts) login(c *Context, n *html.Node) (role loginRole, sure bool) {
	if !isTag(n, "input") {
		return notLogin, false
	}
	t := inputType(n)
	switch t {
	case "text", "email", "tel", "number", "password":
	default:
		return notLogin, false
	}
	field, _ := autofillToken(n)
	switch field {
	case "username":
		return loginUser, true
	case "current-password":
		return loginPass, true
	case "new-password":
		return loginNewPass, true
	case "one-time-code":
		return loginOTP, true
	case "", "email":
	default: // a card's number, a name
		return notLogin, false
	}
	switch {
	case t != "email" && field == "" && l.oneTimeCode(c, n):
		return loginOTP, true
	case t == "password":
		return loginPass, true
	case t == "number" || t == "tel" && strings.EqualFold(attr(n, "name"), "pin"):
		return notLogin, false
	}
	return loginUser, false
}

// loginFields are the fields of a form that a login goes into.
type loginFields struct {
	role     loginRole // of the field the user is in
	sure     bool      // it is one, whether there are logins for the site or not
	username *html.Node
	password *html.Node
	code     []*html.Node // one, or one for each digit
}

// loginFieldsAt finds what a login fills in around a field the user is in.
func (c *Context) loginFieldsAt(n *html.Node, labels *labelTexts) (f loginFields, ok bool) {
	if f.role, f.sure = labels.login(c, n); f.role == notLogin || f.role == loginNewPass || !c.canFill(n) {
		return f, false
	}
	form := c.formOwner(n)
	inputs := findAll(rootOf(n), func(o *html.Node) bool {
		return isTag(o, "input") && (o == n || c.formOwner(o) == form && c.canFill(o))
	})
	if f.role == loginOTP {
		f.code = codeFields(inputs, n)
		return f, true
	}
	var passwords []*html.Node
	current, choosing := false, false
	for _, o := range inputs {
		switch role, _ := labels.login(c, o); role {
		case loginPass:
			if marked := strings.Contains(autofillValue(o), "current-password"); marked && !current {
				passwords, current = nil, true
			} else if current && !marked {
				continue
			}
			passwords = append(passwords, o)
		case loginNewPass:
			choosing = true
		}
	}
	switch {
	case f.role == loginPass:
		f.password = n
		f.sure = current || !choosing && len(passwords) == 1
	case choosing && !current:
		return f, false // signing up
	case len(passwords) == 1 || current:
		f.password = passwords[0]
	case len(passwords) > 1:
		return f, false
	}
	// The username is the field that says so, or the last one before the
	// password whose type or name does, or that could be at all.
	best := 0
	for _, o := range inputs {
		if o == f.password {
			best = max(best, 3) // (after it, only one that says so)
			continue
		}
		role, sure := labels.login(c, o)
		if role != loginUser {
			continue
		}
		rank := 1
		if sure {
			rank = 4
		} else if name := attr(o, "name") + " " + attr(o, "id"); inputType(o) == "email" || userHint.MatchString(name) || mailHint.MatchString(name) {
			rank = 2
		}
		if rank > best || rank == best && rank < 3 {
			f.username, best = o, rank
		}
	}
	if f.role == loginUser {
		if f.username != n {
			return f, false
		}
		if f.password == nil && !f.sure {
			// the first step of two, going by the names
			return f, userHint.MatchString(attr(n, "name")+" "+attr(n, "id")) || formHint.MatchString(loginFormText(form))
		}
		f.sure = true
	}
	return f, true
}

// codeFields are the fields for a one-time code: often one for each digit.
func codeFields(inputs []*html.Node, n *html.Node) []*html.Node {
	digit := func(o *html.Node) bool {
		switch inputType(o) {
		case "text", "tel", "number", "password":
			return attr(o, "maxlength") == "1"
		}
		return false
	}
	at := slices.Index(inputs, n)
	if at < 0 || !digit(n) {
		return []*html.Node{n}
	}
	from, to := at, at+1
	for from > 0 && digit(inputs[from-1]) {
		from--
	}
	for to < len(inputs) && digit(inputs[to]) {
		to++
	}
	return inputs[from:to]
}

// loginURL is the address that logins are matched with, nil where the
// document gets none.
func (c *Context) loginURL() *url.URL {
	top := c.page.ctx
	origin := c.origin()
	if top == nil || c.disposed || origin != top.origin() {
		return nil
	}
	for f := c.bctx(); f != nil; f = f.parent { // (nor within a frame of another origin)
		if f.ctx != nil && f.ctx.origin() != origin {
			return nil
		}
	}
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Hostname() == "" {
		return nil
	}
	if urlOrigin(c.url) == origin { // (not an about:blank's, which has its opener's)
		u.Path, u.RawPath, u.RawQuery = c.url.Path, c.url.RawPath, c.url.RawQuery
	}
	return u
}

// ---------------------------------------------------------------------------
// The popup

// loginOffer is what the popup of a sign-in field has.
type loginOffer struct {
	provider AutofillProvider
	url      *url.URL
	fields   loginFields

	filter string // typed into the field since the popup opened
	text   string // in the search field
	shown  map[string]Login
}

const (
	codeFresh   = 10 * time.Second // how long a one-time code is good to use
	searchLimit = 100              // rows after filtering for the kind of field
)

// lastLogin is the login a page was signed in with last: the next step of
// signing in offers it first.
type lastLogin struct{ origin, id string }

// offerLogins shows the logins for a sign-in field, and reports whether it
// did.
func (c *Context) offerLogins(n *html.Node, provider AutofillProvider, labels *labelTexts) bool {
	f, ok := c.loginFieldsAt(n, labels)
	if !ok {
		return false
	}
	u := c.loginURL()
	return u != nil && c.showSaved(n, &loginOffer{provider: provider, url: u, fields: f})
}

// typed has a name narrow the logins. A password is the user's own.
func (l *loginOffer) typed(text string) bool {
	l.filter = strings.ToLower(strings.TrimSpace(text))
	return l.fields.role == loginUser
}

func (l *loginOffer) kind() string {
	if l.fields.role == loginOTP {
		return "one-time codes"
	}
	return "logins"
}

func (l *loginOffer) rows(u *popup) []popupItem {
	s := u.saved
	search := s.search != ""
	var items []popupItem
	if l.url.Scheme == "http" && !potentiallyTrustworthy(l.url) {
		items = append(items, noteRow(notEncrypted))
	}
	var list Saved[Login]
	if search {
		list = l.provider.SearchLogins(l.text)
	} else {
		list = l.provider.FindLogins(l.url)
	}
	s.changed = list.Changed
	logins := make([]Login, 0, min(len(list.Items), searchLimit))
	for _, x := range list.Items {
		if l.fields.role == loginOTP && !x.Code {
			continue
		}
		logins = append(logins, x)
		s.vaults[x.Vault] = true
		if search && len(logins) == searchLimit {
			break
		}
	}
	if !search {
		if l.filter != "" {
			logins = slices.DeleteFunc(logins, func(x Login) bool {
				return !strings.Contains(strings.ToLower(x.Title+"\n"+x.Username+"\n"+x.Email), l.filter)
			})
			if len(logins) == 0 {
				return nil
			}
		}
		if len(logins) == 0 && !l.fields.sure {
			return nil // (it may be another kind of field)
		}
		u.owner.usedFirst(l, logins)
	}
	l.shown = map[string]Login{}
	for _, x := range logins {
		title, sub := x.Title, x.Username
		if title == "" {
			title = x.Site
		}
		if l.fields.role == loginOTP {
			sub = "One-time code"
			if (search || len(logins) > 1) && x.Username != "" {
				sub += " · " + x.Username
			}
		}
		if search && x.Site != "" {
			if sub != "" {
				sub += " · "
			}
			sub += x.Site
		}
		l.shown[x.ID] = x
		items = append(items, s.row(x.ID, title, sub, x.Vault))
	}
	if len(logins) == 0 && list.Status == "" {
		what := l.kind()
		if search {
			items = append(items, noteRow("No "+what+" found."))
		} else {
			items = append(items, noteRow("No "+what+" for "+l.url.Hostname()+"."))
		}
	}
	for _, text := range []string{list.Status, s.failed} {
		if text != "" {
			items = append(items, noteRow(text))
		}
	}
	if !search {
		items = append(items, popupItem{Rule: true}, popupItem{Key: "search", Label: "Search all " + l.kind() + "…"})
	}
	return items
}

const notEncrypted = "This page is not encrypted. Others on the network can read what you fill in."

// usedFirst moves the login the user is signing in with to the front: the
// one they picked last, or whose name the form has.
func (c *Context) usedFirst(l *loginOffer, logins []Login) {
	name := ""
	if f := l.fields; f.role != loginUser && f.username != nil {
		name = c.fieldText(f.username)
	}
	last := c.page.lastLogin
	rank := func(x Login) int {
		switch {
		case name != "" && (strings.EqualFold(x.Username, name) || strings.EqualFold(x.Email, name)):
			return 0
		case last.id == x.ID && last.origin == c.origin():
			return 1
		}
		return 2
	}
	slices.SortStableFunc(logins, func(a, b Login) int { return rank(a) - rank(b) })
}

// get fetches the secret that the form takes of a login, if any.
func (l *loginOffer) get(id string) func(context.Context) (any, error) {
	secret := LoginPassword
	if l.fields.role == loginOTP {
		secret = LoginCode
	} else if l.fields.password == nil || !l.shown[id].Password {
		return nil
	}
	return func(ctx context.Context) (any, error) { return l.provider.LoginSecret(ctx, id, secret) }
}

func (l *loginOffer) lasts() time.Duration {
	if l.fields.role == loginOTP {
		return codeFresh
	}
	return 0
}

// ---------------------------------------------------------------------------
// Filling in

// fill puts a login into the form of a field, as edits of the user's. The
// page's scripts run in between, and may change the form: each field is
// looked up right before it is filled.
func (l *loginOffer) fill(c *Context, n *html.Node, id string, got any) {
	x := l.shown[id]
	secret, _ := got.(string)
	now := func() (loginFields, bool) {
		if c.disposed || !c.isConnected(n) {
			return loginFields{}, false
		}
		at := c.loginURL()
		if at == nil || at.Scheme != l.url.Scheme || at.Host != l.url.Host {
			return loginFields{}, false
		}
		var labels labelTexts
		return c.loginFieldsAt(n, &labels)
	}
	f, ok := now()
	if !ok || f.role != l.fields.role {
		return
	}
	c.page.lastLogin = lastLogin{c.origin(), x.ID}
	if f.role == loginOTP {
		c.fillCode(n, f.code, secret)
		return
	}
	if name := x.Username; f.username != nil {
		if inputType(f.username) == "email" && !strings.Contains(name, "@") && x.Email != "" {
			name = x.Email
		}
		if name != "" {
			c.fillField(f.username, name)
		}
	}
	if secret == "" {
		return
	}
	if f, ok = now(); ok && f.password != nil {
		c.fillField(f.password, secret)
	}
}

// fillCode puts a one-time code into its field, or a digit into each.
func (c *Context) fillCode(n *html.Node, fields []*html.Node, code string) {
	digits := []rune(code)
	if len(fields) < len(digits) || len(fields) == 1 {
		c.fillField(n, code)
		return
	}
	for i, d := range digits {
		if c.disposed || !c.canFill(fields[i]) {
			return
		}
		c.fillField(fields[i], string(d))
	}
}
