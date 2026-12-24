package browser

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeLogins is a password manager in memory.
type fakeLogins struct {
	mu      sync.Mutex
	off     map[AutofillKind]bool
	cards   []Card
	homes   []Address
	site    []Login // for any page
	all     []Login
	status  string
	changed chan struct{}
	pages   []string
	fetched []string
	err     error
	hold    chan struct{} // secrets wait for it
}

func (f *fakeLogins) AutofillEnabled(k AutofillKind) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return !f.off[k]
}

func (f *fakeLogins) FindLogins(u *url.URL) Saved[Login] {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pages = append(f.pages, u.Path)
	return Saved[Login]{Items: f.site, Status: f.status, Changed: f.changed}
}

func (f *fakeLogins) SearchLogins(text string) (l Saved[Login]) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, x := range f.all {
		if strings.Contains(strings.ToLower(x.Title), strings.ToLower(text)) {
			l.Items = append(l.Items, x)
		}
	}
	return l
}

// fetch waits as long as the test wants.
func (f *fakeLogins) fetch(ctx context.Context, id string) error {
	f.mu.Lock()
	f.fetched = append(f.fetched, id)
	hold, err := f.hold, f.err
	f.mu.Unlock()
	if hold != nil {
		select {
		case <-hold:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return err
}

func (f *fakeLogins) LoginSecret(ctx context.Context, id string, secret LoginSecret) (string, error) {
	if err := f.fetch(ctx, id); err != nil {
		return "", err
	}
	if secret == LoginCode {
		return "123456", nil
	}
	return "pw-" + id, nil
}

func (f *fakeLogins) Cards() Saved[Card] {
	f.mu.Lock()
	defer f.mu.Unlock()
	return Saved[Card]{Items: f.cards, Status: f.status, Changed: f.changed}
}

func (f *fakeLogins) Card(ctx context.Context, id string) (CardDetails, error) {
	return CardDetails{Holder: "Ada Lovelace", Number: "4242424242424242", Code: "123", Month: 8, Year: 2031}, f.fetch(ctx, id)
}

func (f *fakeLogins) Addresses() Saved[Address] {
	f.mu.Lock()
	defer f.mu.Unlock()
	return Saved[Address]{Items: f.homes, Status: f.status, Changed: f.changed}
}

func (f *fakeLogins) Address(ctx context.Context, id string) (AddressDetails, error) {
	x := AddressDetails{Name: "Ada Lovelace", Organization: "Analytical AG", Street: "Bahnhofstrasse 12a", Extra: "3rd floor",
		PostalCode: "8001", City: "Zürich", State: "Zürich", Country: "Switzerland", Phone: "+41 79 123 45 67", Email: "ada@example.com"}
	if id == "work" {
		x = AddressDetails{First: "Bob", Last: "Ross", Street: "1 Main Street", PostalCode: "10001", City: "New York", State: "NY", Country: "USA", Email: "bob@example.com"}
	}
	return x, f.fetch(ctx, id)
}

func (f *fakeLogins) set(fn func()) { f.mu.Lock(); defer f.mu.Unlock(); fn() }

func (f *fakeLogins) took() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.fetched
	f.fetched = nil
	return out
}

func someLogins() *fakeLogins {
	ada := Login{ID: "ada", Title: "Example", Username: "ada", Email: "ada@example.com", Site: "example.com", Vault: "Personal", Password: true, Code: true}
	bob := Login{ID: "bob", Title: "Example (work)", Username: "bob@example.com", Site: "example.com", Vault: "Work", Password: true}
	return &fakeLogins{site: []Login{ada, bob},
		all: []Login{ada, bob, {ID: "bank", Title: "My Bank", Username: "ada", Site: "bank.example", Vault: "Personal", Password: true}}}
}

const loginPage = `<form action=/in><p>Name <input id=u name=user></p><p>Password <input type=password id=p name=pass></p><button id=b>Go</button></form>`

// newLoginWindow is a window with a page of a web site.
func newLoginWindow(t *testing.T, f *fakeLogins, body string) *popupWindow {
	t.Helper()
	const head = `<!DOCTYPE html><style>body{margin:20px;font:16px/20px Arial}</style>`
	const tail = `<script>window.log = []; for (const t of ['input', 'change', 'keydown']) addEventListener(t, (e) => log.push(t + '@' + e.target.id), true);</script>`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		if r.URL.Path == "/form" {
			w.Write([]byte(head + loginPage))
			return
		}
		w.Write([]byte(head + body + tail))
	}))
	t.Cleanup(srv.Close)
	b := New(Options{Autofill: f})
	t.Cleanup(b.Close)
	p := b.NewPage()
	p.SetViewport(500, 400)
	p.ShowPopups(true)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := p.Navigate(ctx, srv.URL+"/sign-in?next=1"); err != nil {
		t.Fatal(err)
	}
	return &popupWindow{newTestWindow(t), p, p.NewCompositor(nil)}
}

// on presses an element of the page.
func (w *popupWindow) on(id string) {
	w.t.Helper()
	var x, y float64
	_ = w.p.Do(func(c *Context) {
		r := c.box(c.elementByID(c.doc, id))
		x, y = r.x+r.w/2, r.y+r.h/2
	})
	w.click(x, y)
}

// until waits for the page to say something.
func (w *popupWindow) until(script, want string) {
	w.t.Helper()
	got := ""
	for range 400 {
		if got = eval(w.t, w.p, script); got == want {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	w.t.Fatalf("%s is %q, want %q", script, got, want)
}

// text is what the open popup says ("" none is).
func (w *popupWindow) text() (s string) {
	_ = w.p.Do(func(*Context) {
		if u := w.p.popup; u != nil {
			_ = u.page.Do(func(pc *Context) {
				v, _ := pc.Evaluate(`(box.querySelector('input') ? '[' + box.querySelector('input').value + '] ' : '') + [...rows.children].map(e => (e.className.includes('active') ? '>' : '') + [...e.querySelectorAll('b, i, small')].map(x => x.textContent).join('/') + (e.key ? '' : e.textContent)).join(' | ')`)
				s = v.String()
			})
		}
	})
	return s
}

func (w *popupWindow) shows(want string) {
	w.t.Helper()
	got := ""
	for range 400 {
		if got = w.text(); got == want {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	w.t.Fatalf("the popup shows\n%s\nwant\n%s", got, want)
}

const twoLogins = "Example/ada/Personal | Example (work)/bob@example.com/Work |  | Search all logins…"

func TestLoginPopup(t *testing.T) {
	f := someLogins()
	w := newLoginWindow(t, f, loginPage)
	w.on("u")
	w.shows(twoLogins)
	if !slices.Equal(f.pages, []string{"/sign-in"}) {
		t.Errorf("asked for %q", f.pages)
	}
	w.frame("logins")
	if got := f.took(); got != nil {
		t.Errorf("fetched %q before the user did anything", got)
	}
	w.want("before", "u.value+p.value+log", "")
	w.click(w.at("Example (work)"))
	w.until("u.value+' '+p.value", "bob@example.com pw-bob")
	w.want("events", takeLog, "input@u change@u input@p change@p")
	if kind, _ := w.open(); kind != "" {
		t.Error("the popup is open after a choice")
	}

	// the one used last comes first, and its password replaces what is there
	w.on("p")
	w.shows("Example (work)/bob@example.com/Work | Example/ada/Personal |  | Search all logins…")
	w.click(w.at("Example"))
	w.until("u.value+' '+p.value", "ada pw-ada")

	// a password of the user's own closes the list
	w.on("p")
	w.press("x")
	if kind, _ := w.open(); kind != "" {
		t.Error("typing a password leaves the logins open")
	}
}

func TestLoginPopupKeys(t *testing.T) {
	f := someLogins()
	w := newLoginWindow(t, f, loginPage)
	eval(t, w.p, "u.focus()")
	w.press("ArrowDown")
	w.shows(">" + twoLogins)
	for range 400 { // resting on a login has its password fetched
		if f.mu.Lock(); len(f.fetched) > 0 {
			f.mu.Unlock()
			break
		}
		f.mu.Unlock()
		time.Sleep(5 * time.Millisecond)
	}
	w.want("highlighted", "u.value+p.value", "")
	w.press("Escape")
	w.want("Escape", "u.value+p.value", "")
	if got := f.took(); !slices.Equal(got, []string{"ada"}) {
		t.Errorf("fetched %q", got)
	}

	// typing narrows the list; Enter without a choice is the form's
	w.press("b", "o")
	w.want("typed", "u.value", "bo")
	eval(t, w.p, "u.value = ''")
	w.press("ArrowDown", "b", "o")
	w.shows("Example (work)/bob@example.com/Work |  | Search all logins…")
	w.press("ArrowDown", "Enter")
	w.until("u.value+' '+p.value", "bob@example.com pw-bob")
	w.press("ArrowDown", "z")
	if kind, _ := w.open(); kind != "" {
		t.Error("the popup is open though nothing matches")
	}
}

func TestLoginSearch(t *testing.T) {
	f := someLogins()
	f.site = nil
	w := newLoginWindow(t, f, loginPage)
	w.on("p")
	w.shows("No logins for 127.0.0.1. |  | Search all logins…")
	w.click(w.at("Search all logins…"))
	w.shows("[] >Example/ada · example.com/Personal | Example (work)/bob@example.com · example.com/Work | My Bank/ada · bank.example/Personal")
	w.frame("search")
	w.press("b", "a")
	w.shows("[ba] >My Bank/ada · bank.example/Personal")
	_ = w.p.Do(func(c *Context) { c.InsertText("n") }) // (an input method's)
	w.shows("[ban] >My Bank/ada · bank.example/Personal")
	w.want("the page", "u.value+p.value+log", "")
	w.press("Enter")
	w.until("u.value+' '+p.value", "ada pw-bank")
	w.want("the page's events", takeLog, "input@u change@u input@p change@p")
	w.on("p")
	w.click(w.at("Search all logins…"))
	_ = w.p.Do(func(c *Context) { c.Paste(ClipboardItem{"text/plain": []byte("nothing")}) })
	w.shows("[nothing] No logins found.")
}

// The search field stays in sight over a long list.
func TestLoginSearchScrolls(t *testing.T) {
	f := someLogins()
	for i := range 40 {
		f.all = append(f.all, Login{ID: itoa(i), Title: "Login " + itoa(i), Username: "ada"})
	}
	w := newLoginWindow(t, f, loginPage)
	w.on("u")
	w.click(w.at("Search all logins…"))
	w.press("ArrowUp", "End", "PageDown", "PageDown", "PageDown", "PageDown", "PageDown", "PageDown", "PageDown", "PageDown", "PageDown", "PageDown", "PageDown")
	w.frame("long")
	x, y := w.at("Login 39")
	_ = w.p.Do(func(*Context) {
		u := w.p.popup
		if u == nil || !u.contains(x, y) || u.box.H > 341 || u.box.W != 280 {
			t.Fatalf("the last login is at %v, %v", x, y)
		}
		_ = u.page.Do(func(pc *Context) {
			if v, _ := pc.Evaluate("box.scrollTop + ' ' + (rows.scrollTop > 0) + ' ' + (box.querySelector('input').getBoundingClientRect().top > 0)"); v.String() != "0 true true" {
				t.Errorf("scrolled: %s", v)
			}
		})
	})
}

func TestLoginWaits(t *testing.T) {
	f := someLogins()
	f.hold = make(chan struct{})
	w := newLoginWindow(t, f, loginPage)
	w.on("p")
	w.click(w.at("Example"))
	w.shows("Getting “Example”…")
	w.press("Enter", "q")
	w.want("waiting", "u.value+p.value+log", "")
	w.press("Escape")
	close(f.hold)
	time.Sleep(20 * time.Millisecond)
	w.want("given up", "u.value+p.value+log", "")

	f.set(func() { f.err = errors.New("It is locked.") })
	w.on("p")
	w.click(w.at("Example"))
	w.shows("Example/ada/Personal | Example (work)/bob@example.com/Work | It is locked. |  | Search all logins…")
	w.want("failed", "u.value+p.value", "")
	f.set(func() { f.err = nil })
	w.click(w.at("Example"))
	w.until("u.value+' '+p.value", "ada pw-ada")

	// the list fills once the provider has read it
	changed := make(chan struct{})
	site := f.site
	f.set(func() { f.site, f.status, f.changed = nil, "Loading logins…", changed })
	w.on("p")
	w.shows("Loading logins… |  | Search all logins…")
	f.set(func() { f.site, f.status, f.changed = site, "", nil })
	close(changed)
	w.shows(twoLogins)
}

func TestLoginCode(t *testing.T) {
	w := newLoginWindow(t, someLogins(), `<form><input id=one autocomplete=one-time-code></form>
<form id=six><input id=c0 name=otp-0 maxlength=1><input id=c1 maxlength=1 name=otp-1><input maxlength=1 name=otp-2><input maxlength=1 name=otp-3><input maxlength=1 name=otp-4><input maxlength=1 name=otp-5></form>`)
	w.on("one")
	w.shows("Example/One-time code |  | Search all one-time codes…")
	w.click(w.at("Example"))
	w.until("one.value", "123456")
	w.on("c1")
	w.click(w.at("Example"))
	w.until("[...six.elements].map(e => e.value).join()", "1,2,3,4,5,6")
}

func TestAuthenticatorCode(t *testing.T) {
	const pin = `<input class="xyezD" jsname="Ufn6O" type="tel" name="Pin" pattern="[0-9 ]*" autocapitalize="off" autocorrect="off" dir="ltr">`
	for _, tt := range []struct{ name, body string }{
		{"sign-in challenge", `<form action="/v3/signin/challenge/totp"><label>` + pin + `</label></form>`},
		{"sign-in page", `<form><label>` + pin + `</label></form>`},
		{"wrapped label", `<form><label>` + pin + `<span>Enter code</span></label></form>`},
		{"named", `<form action="/signin"><input type=tel name=totpPin></form>`},
		{"labelled", `<form><label for=pin>Authenticator code</label><input id=pin inputmode=numeric></form>`},
		{"numeric", `<form id="two-factor"><input name="code" inputmode=numeric></form>`},
		{"German", `<form><input type=tel aria-label="Bestätigungscode"></form>`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := someLogins()
			f.site[0].Username = "ada@example.com"
			w := newLoginWindow(t, f, tt.body)
			eval(t, w.p, `document.querySelector("input").focus()`)
			w.press("ArrowDown")
			w.shows(">Example/One-time code |  | Search all one-time codes…")
			w.press("Enter")
			w.until(`document.querySelector("input").value`, "123456")
			if got := f.took(); !slices.Equal(got, []string{"ada"}) {
				t.Errorf("requested %v", got)
			}
		})
	}
}

func TestLoginCodeAccounts(t *testing.T) {
	f := someLogins()
	f.site[1].Code = true
	w := newLoginWindow(t, f, loginPage+`<form><input id=pin autocomplete=one-time-code></form>`)
	w.on("u")
	w.click(w.at("Example (work)"))
	w.until("u.value", "bob@example.com")
	w.on("pin")
	w.shows("Example (work)/One-time code · bob@example.com/Work | Example/One-time code · ada/Personal |  | Search all one-time codes…")
	w.press("ArrowDown", "Enter")
	w.until("pin.value", "123456")
	if got := f.took(); !slices.Equal(got, []string{"bob", "bob"}) {
		t.Errorf("requested %v", got)
	}
}

func TestLoginCodeSearch(t *testing.T) {
	f := someLogins()
	f.site = f.site[1:] // the matching login has no code
	f.all = append(make([]Login, searchLimit), f.all...)
	w := newLoginWindow(t, f, `<form><input id=pin autocomplete=one-time-code></form>`)
	w.on("pin")
	w.shows("No one-time codes for 127.0.0.1. |  | Search all one-time codes…")
	w.click(w.at("Search all one-time codes…"))
	w.shows("[] >Example/One-time code · ada · example.com")
	w.press("Enter")
	w.until("pin.value", "123456")
}

func TestLoginCodeFieldChanged(t *testing.T) {
	f := someLogins()
	f.hold = make(chan struct{})
	w := newLoginWindow(t, f, `<form><input id=pin autocomplete=one-time-code></form>`)
	w.on("pin")
	w.click(w.at("One-time code"))
	w.shows("Getting “Example”…")
	eval(t, w.p, `pin.autocomplete = "username"`)
	close(f.hold)
	w.shows("")
	w.want("field changed while fetching", "pin.value", "")
}

func TestLoginFields(t *testing.T) {
	f := someLogins()
	for _, tt := range []struct{ name, body, press, want string }{
		{"no form", `<input id=q name=q><p><input id=m type=email> <input id=p type=password>`, "m", "m p"},
		{"other field", `<input id=q name=q><p><input id=m type=email> <input id=p type=password>`, "q", ""},
		{"search in the form", `<form><input id=m name=email><input id=q name=company><input id=p type=password></form>`, "p", "m p"},
		{"marked", `<form><input id=m autocomplete="section-a username webauthn"><input id=q><input id=p type=password autocomplete=current-password></form>`, "p", "m p"},
		{"first of two steps", `<form><input id=m autocomplete=username></form>`, "m", "m"},
		{"first step by name", `<form><input id=m name=loginfmt type=email></form>`, "m", "m"},
		{"phone", `<form><input id=m type=tel autocomplete=tel></form>`, "m", ""},
		{"ordinary PIN", `<form><input id=m type=tel name=Pin></form>`, "m", ""},
		{"card PIN", `<form action="/signin"><label>Card PIN<input id=m type=tel name=Pin pattern="[0-9 ]*"></label></form>`, "m", ""},
		{"marked phone", `<form action="/signin"><input id=m type=tel name=Pin pattern="[0-9 ]*" autocomplete=tel></form>`, "m", ""},
		{"hidden password", `<form><input id=m name=identifier><input type=password id=p style="visibility:hidden"></form>`, "m", "m"},
		{"newsletter", `<form><input id=m type=email name=email></form>`, "m", ""},
		{"card", `<form><input id=m autocomplete=cc-number><input id=p type=password autocomplete=cc-csc></form>`, "p", ""},
		{"signing up", `<form><input id=m name=user><input id=p type=password autocomplete=new-password></form>`, "p", ""},
		{"signing up, the name", `<form><input id=m name=user><input id=p type=password autocomplete=new-password></form>`, "m", ""},
		{"signing up unmarked", `<form><input id=m name=user><input id=p type=password><input id=r type=password></form>`, "m", ""},
		{"changing it", `<form><input id=p type=password autocomplete=current-password><input id=n type=password autocomplete=new-password></form>`, "p", "p"},
		{"read only name", `<form><input id=m name=user value=x readonly><input id=p type=password></form>`, "p", "p"},
		{"disabled", `<form><input id=m name=user><input id=p type=password disabled></form>`, "p", ""},
		{"shadow tree", `<div id=h></div><script>h.attachShadow({mode: 'open'}).innerHTML = '<input id=m><input id=p type=password>'</script>`, "", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			w := newLoginWindow(t, f, tt.body)
			if tt.press == "" {
				_ = w.p.Do(func(c *Context) {
					r := c.shadowRoots.get(c.elementByID(c.doc, "h"))
					var labels labelTexts
					fields, ok := c.loginFieldsAt(c.elementByID(r, "p"), &labels)
					if !ok || fields.username != c.elementByID(r, "m") {
						t.Errorf("found %+v, %v", fields, ok)
					}
				})
				return
			}
			w.on(tt.press)
			if tt.want == "" {
				if got := w.text(); got != "" {
					t.Fatalf("offers %s", got)
				}
				return
			}
			w.click(w.at("Example"))
			w.until("[...document.querySelectorAll('input')].filter(e => e.value === 'ada' || e.value === 'ada@example.com' || e.value === 'pw-ada').map(e => e.id).join(' ')", tt.want)
		})
	}
}

func TestLoginFrames(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.Write([]byte(`<!DOCTYPE html>` + loginPage))
	}))
	defer other.Close()
	f := someLogins()
	for _, tt := range []struct {
		name, frame string
		want        bool
	}{
		{"same origin", `<iframe id=f src=/form>`, true},
		{"srcdoc", `<iframe id=f srcdoc="` + strings.ReplaceAll(loginPage, `"`, "") + `">`, true},
		{"another origin", `<iframe id=f src="` + other.URL + `">`, false},
		{"sandboxed", `<iframe id=f src=/form sandbox="allow-scripts allow-forms">`, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			w := newLoginWindow(t, f, tt.frame)
			offered, found := false, false
			_ = w.p.Do(func(c *Context) {
				for _, fc := range c.page.frameContexts() {
					if n := fc.elementByID(fc.doc, "p"); n != nil {
						found, offered = true, fc.offerSaved(n, false)
					}
				}
			})
			if !found || offered != tt.want {
				t.Errorf("found %v, offered %v, want %v", found, offered, tt.want)
			}
		})
	}
}

// A page that takes its form away while the password is on its way, or
// after the name is filled in, gets nothing more.
func TestLoginFormGone(t *testing.T) {
	w := newLoginWindow(t, someLogins(), loginPage+`<script>u.oninput = () => { p.type = 'text'; p.name = 'comment'; }</script>`)
	w.on("u")
	w.click(w.at("Example"))
	w.until("u.value", "ada")
	time.Sleep(20 * time.Millisecond)
	w.want("changed", "p.value", "")

	f := someLogins()
	w = newLoginWindow(t, f, loginPage)
	f.set(func() { f.off = map[AutofillKind]bool{AutofillLogins: true} })
	w.on("u")
	if kind, _ := w.open(); kind != "" {
		t.Error("offers logins though it is off")
	}
}
