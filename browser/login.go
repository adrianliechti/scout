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

// Saved logins (Options.Logins) in sign-in forms. Pressing a username,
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
	otpHint  = regexp.MustCompile(`(?i)(^|[^a-z])(otp|totp|2fa|mfa|tfa)([^a-z]|$)|one.?time|two.?factor|verif\w*.?code|auth\w*.?code|otp(code|input|field)`)
	userHint = regexp.MustCompile(`(?i)user|login|log.?on|sign.?in|account|identifier`)
	mailHint = regexp.MustCompile(`(?i)e.?mail`)
	formHint = regexp.MustCompile(`(?i)log.?(in|on)|sign.?in|authenticat`)
)

// loginRoleOf tells what of a login a field is for, and whether the page
// says so rather than its name.
func loginRoleOf(n *html.Node) (role loginRole, sure bool) {
	if !isTag(n, "input") {
		return notLogin, false
	}
	t := inputType(n)
	switch t {
	case "text", "email", "tel", "number", "password":
	default:
		return notLogin, false
	}
	names := attr(n, "name") + " " + attr(n, "id")
	field := ""
	for _, f := range strings.Fields(autofillValue(n)) {
		if f != "webauthn" {
			field = f
		}
	}
	switch field {
	case "username":
		return loginUser, true
	case "current-password":
		return loginPass, true
	case "new-password":
		return loginNewPass, true
	case "one-time-code":
		return loginOTP, true
	case "", "on", "off", "email":
	default: // a card's number, a name
		return notLogin, false
	}
	switch {
	case otpHint.MatchString(names):
		return loginOTP, false
	case t == "password":
		return loginPass, true
	case t == "number":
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

// canFill reports whether the user could type into a field.
func (c *Context) canFill(n *html.Node) bool {
	if !c.isConnected(n) || c.isDisabled(n) || hasAttr(n, "readonly") || c.inertAttr(n) || !c.isRendered(n) ||
		c.cssComputedValue(n, "", "visibility") != "visible" {
		return false
	}
	b := c.box(n)
	return b.w > 3 && b.h > 3
}

// loginFieldsAt finds what a login fills in around a field the user is in.
func (c *Context) loginFieldsAt(n *html.Node) (f loginFields, ok bool) {
	if f.role, f.sure = loginRoleOf(n); f.role == notLogin || f.role == loginNewPass || !c.canFill(n) {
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
		switch role, _ := loginRoleOf(o); role {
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
		role, sure := loginRoleOf(o)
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
			about := attr(form, "id") + " " + attr(form, "name") + " " + attr(form, "class") + " " + attr(form, "action")
			return f, userHint.MatchString(attr(n, "name")+" "+attr(n, "id")) || formHint.MatchString(about)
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

// loginPopup is what the popup of a sign-in field has.
type loginPopup struct {
	provider LoginProvider
	ctx      context.Context // until it closes
	close    context.CancelFunc
	url      *url.URL
	fields   loginFields

	filter string // typed into the field since the popup opened
	search bool   // among all logins, by text
	text   string
	shown  map[string]Login
	vaults map[string]bool // that logins came from: they are named if there are several

	changed <-chan struct{} // the list waits for this
	fetch   *loginFetch
	picked  string // the login that fills in once its secret is there
	failed  string
}

// loginFetch gets a login's secret. It starts as the user highlights the
// login, as it can take a second: the page sees it only if they pick it.
type loginFetch struct {
	id     string
	secret LoginSecret
	now    chan struct{} // closed when picked: do not wait for the highlight to rest
	cancel context.CancelFunc
	done   bool
	at     time.Time
	value  string
	err    error
}

// loginRest is how long a login has to stay highlighted for its secret to be
// fetched, and codeFresh how long a one-time code is good to use.
const (
	loginRest = 150 * time.Millisecond
	codeFresh = 10 * time.Second
)

// lastLogin is the login a page was signed in with last: the next step of
// signing in offers it first.
type lastLogin struct{ origin, id string }

// offerLogins shows the logins for a sign-in field, and reports whether it
// did.
func (c *Context) offerLogins(n *html.Node) bool {
	p := c.page
	provider := p.b.opts.Logins
	if !p.popups || provider == nil || !provider.LoginsEnabled() {
		return false
	}
	f, ok := c.loginFieldsAt(n)
	if !ok {
		return false
	}
	u := c.loginURL()
	if u == nil {
		return false
	}
	l := &loginPopup{provider: provider, url: u, fields: f, vaults: map[string]bool{}}
	l.ctx, l.close = context.WithCancel(context.Background())
	pop := &popup{owner: c, target: n, kind: "login", login: l}
	if !c.showPopupOf(pop) {
		l.close()
		return false
	}
	pop.watch()
	return true
}

// loginsTyped takes what the user types in a field with logins: a name
// narrows them, a password is their own.
func (c *Context) loginsTyped(n *html.Node) bool {
	u := c.page.popup
	if u == nil || u.login == nil || u.target != n {
		return false
	}
	if u.login.fields.role != loginUser {
		c.page.closePopup()
		return true
	}
	u.login.filter = strings.ToLower(strings.TrimSpace(c.fieldText(n)))
	u.key = false
	u.refresh()
	return true
}

// loginItems lists what the popup shows now. Nothing closes it.
func (c *Context) loginItems(u *popup) []popupItem {
	l := u.login
	note := func(text string) popupItem { return popupItem{Label: text, Note: true} }
	var items []popupItem
	if l.url.Scheme == "http" && !potentiallyTrustworthy(l.url) {
		items = append(items, note("This page is not encrypted. Others on the network can read what you fill in."))
	}
	if l.picked != "" {
		return append(items, note("Getting “"+l.shown[l.picked].Title+"”…"))
	}
	var list LoginList
	if l.search {
		list = l.provider.SearchLogins(l.text)
	} else {
		list = l.provider.FindLogins(l.url)
	}
	l.changed = list.Changed
	logins := slices.Clone(list.Logins)
	if l.fields.role == loginOTP {
		logins = slices.DeleteFunc(logins, func(x Login) bool { return !x.Code })
	}
	found := len(logins)
	for _, x := range logins {
		l.vaults[x.Vault] = true
	}
	if !l.search {
		if l.filter != "" {
			logins = slices.DeleteFunc(logins, func(x Login) bool {
				return !strings.Contains(strings.ToLower(x.Title+"\n"+x.Username+"\n"+x.Email), l.filter)
			})
			if len(logins) == 0 {
				return nil
			}
		}
		if found == 0 && !l.fields.sure {
			return nil // (it may be another kind of field)
		}
		c.usedFirst(l, logins)
	}
	l.shown = map[string]Login{}
	for _, x := range logins {
		it := popupItem{Key: x.ID, Label: x.Title, Sub: x.Username}
		if it.Label == "" {
			it.Label = x.Site
		}
		if l.search && x.Site != "" {
			if it.Sub != "" {
				it.Sub += " · "
			}
			it.Sub += x.Site
		}
		if len(l.vaults) > 1 {
			it.Hint = x.Vault
		}
		l.shown[x.ID] = x
		items = append(items, it)
	}
	if found == 0 && list.Status == "" {
		what := "logins"
		if l.fields.role == loginOTP {
			what = "one-time codes"
		}
		if l.search {
			items = append(items, note("No "+what+" found."))
		} else {
			items = append(items, note("No "+what+" for "+l.url.Hostname()+"."))
		}
	}
	for _, text := range []string{list.Status, l.failed} {
		if text != "" {
			items = append(items, note(text))
		}
	}
	if !l.search {
		items = append(items, popupItem{Rule: true}, popupItem{Key: "search", Label: "Search all logins…"})
	}
	return items
}

// usedFirst moves the login the user is signing in with to the front: the
// one they picked last, or whose name the form has.
func (c *Context) usedFirst(l *loginPopup, logins []Login) {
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

// watch shows the list again once the provider has more.
func (u *popup) watch() {
	c, l := u.owner, u.login
	changed := l.changed
	if changed == nil {
		return
	}
	go func() {
		select {
		case <-l.ctx.Done():
			return
		case <-changed:
		}
		c.post(func() {
			if c.page.popup == u && l.changed == changed {
				u.refresh()
			}
		})
	}()
}

// refresh shows what the popup has now.
func (u *popup) refresh() {
	before := u.login.changed
	u.update()
	if u.owner.page.popup == u && u.login.changed != before {
		u.watch()
	}
}

// loginPicked takes what the user did in the popup.
func (u *popup) loginPicked(what, v string) {
	c, l := u.owner, u.login
	switch what {
	case "cancel", "done":
		c.page.closePopup()
	case "active": // the login highlighted ("" none)
		if x, ok := l.shown[v]; ok && l.picked == "" {
			u.fetchLogin(x)
		} else if l.fetch != nil && l.picked == "" {
			l.fetch.cancel()
			l.fetch = nil
		}
	case "search":
		if l.search && l.picked == "" {
			l.text = v
			u.refresh()
		}
	case "pick":
		if v == "search" && !l.search {
			l.search, l.failed = true, ""
			u.refresh()
			return
		}
		x, ok := l.shown[v]
		if !ok || l.picked != "" {
			return
		}
		c.notifyActivation()
		l.failed = ""
		if _, needed := l.needs(x); !needed {
			c.fillLogin(u, x, "")
			return
		}
		u.fetchLogin(x)
		if l.fetch.done {
			u.fetched()
			return
		}
		close(l.fetch.now)
		l.picked = x.ID
		u.refresh()
	}
}

// needs returns the secret that the form takes of a login, if any.
func (l *loginPopup) needs(x Login) (LoginSecret, bool) {
	if l.fields.role == loginOTP {
		return LoginCode, true
	}
	return LoginPassword, l.fields.password != nil && x.Password
}

// fetchLogin has the secret of a login on its way.
func (u *popup) fetchLogin(x Login) {
	c, l := u.owner, u.login
	secret, needed := l.needs(x)
	if f := l.fetch; f != nil {
		if needed && f.id == x.ID && f.err == nil && !(f.done && secret == LoginCode && time.Since(f.at) > codeFresh) {
			return
		}
		f.cancel()
		l.fetch = nil
	}
	if !needed {
		return
	}
	ctx, cancel := context.WithCancel(l.ctx)
	f := &loginFetch{id: x.ID, secret: secret, now: make(chan struct{}), cancel: cancel}
	l.fetch = f
	go func() {
		defer cancel()
		rest := time.NewTimer(loginRest)
		defer rest.Stop()
		select {
		case <-ctx.Done():
			return
		case <-f.now:
		case <-rest.C:
		}
		v, err := l.provider.LoginSecret(ctx, x.ID, secret)
		if ctx.Err() != nil {
			return
		}
		c.post(func() {
			if c.page.popup != u || l.fetch != f {
				return
			}
			f.value, f.err, f.at, f.done = v, err, time.Now(), true
			if l.picked == x.ID {
				u.fetched()
			}
		})
	}()
}

// fetched fills in the login the user picked, or tells why it cannot.
func (u *popup) fetched() {
	l := u.login
	f := l.fetch
	l.fetch, l.picked = nil, ""
	if f.err != nil {
		l.failed = f.err.Error()
		u.refresh()
		return
	}
	u.owner.fillLogin(u, l.shown[f.id], f.value)
}

// ---------------------------------------------------------------------------
// Filling in

// fillLogin puts a login into the form of the popup's field, as edits of the
// user's. The page's scripts run in between, and may change the form: each
// field is looked up right before it is filled.
func (c *Context) fillLogin(u *popup, x Login, secret string) {
	n, was := u.target, u.login.url
	c.page.closePopup()
	now := func() (loginFields, bool) {
		if c.disposed || !c.isConnected(n) {
			return loginFields{}, false
		}
		at := c.loginURL()
		if at == nil || at.Scheme != was.Scheme || at.Host != was.Host {
			return loginFields{}, false
		}
		return c.loginFieldsAt(n)
	}
	f, ok := now()
	if !ok {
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

func (c *Context) fillField(n *html.Node, v string) {
	c.editField(n, 0, utf16Len(c.fieldText(n)), v, editAlone, editEvent{typ: "insertReplacementText"})
	if !c.disposed && c.isConnected(n) {
		c.commitChange(n)
	}
}
