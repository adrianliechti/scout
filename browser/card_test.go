package browser

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func someCards() *fakeLogins {
	f := someLogins()
	f.cards = []Card{
		{ID: "old", Title: "Old card", Brand: "Mastercard", Last4: "4444", Month: 3, Year: 2020, Vault: "Personal"},
		{ID: "visa", Title: "Main card", Brand: "Visa", Last4: "4242", Month: 8, Year: 2031, Vault: "Personal"},
		{ID: "amex", Title: "Travel", Last4: "0005", Vault: "Work"},
	}
	return f
}

const someCardRows = "Main card/Visa •••• 4242 · 08/31/Personal | Travel/•••• 0005/Work | Old card/Mastercard •••• 4444 · expired 03/20/Personal"

// fields says what the fields with an id have.
const fieldsNow = `[...document.querySelectorAll('input, select, textarea')].filter(e => e.value && e.id).map(e => e.id + '=' + e.value).join(' ')`

// offered presses nothing, but has the popup of a field in some frame show.
func (w *popupWindow) offered(id string) (ok bool) {
	_ = w.p.Do(func(c *Context) {
		for _, d := range append([]*Context{c}, c.page.frameContexts()...) {
			if n := d.elementByID(d.doc, id); n != nil {
				ok = d.offerSaved(n, false)
				return
			}
		}
		w.t.Errorf("there is no %s", id)
	})
	return ok
}

// inFrames says what the fields of all documents have.
func (w *popupWindow) inFrames() (s string) {
	_ = w.p.Do(func(c *Context) {
		for _, d := range append([]*Context{c}, c.page.frameContexts()...) {
			if v, err := d.Evaluate(fieldsNow); err == nil && v.String() != "" {
				s = strings.TrimSpace(s + " " + v.String())
			}
		}
	})
	return s
}

func TestCardPopup(t *testing.T) {
	f := someCards()
	w := newLoginWindow(t, f, `<form><input id=n autocomplete=cc-number><br><input id=e autocomplete=cc-exp placeholder="MM / YY"><br><input id=c autocomplete=cc-csc type=password><br><input id=h autocomplete=cc-name><br><input id=q name=notes></form>`)
	w.on("n")
	w.shows(someCardRows)
	w.frame("cards")
	if got := f.took(); got != nil {
		t.Errorf("fetched %q before the user did anything", got)
	}
	w.want("before", fieldsNow+"+log", "")
	w.click(w.at("Main card"))
	w.until(fieldsNow, "n=4242424242424242 e=08 / 31 c=123 h=Ada Lovelace")
	w.want("events", takeLog, "input@n change@n input@e change@e input@c change@c input@h change@h")

	// a field that is filled in offers another card, by a key even after an edit
	w.on("n")
	w.shows(someCardRows)
	w.press("5")
	if kind, _ := w.open(); kind != "" {
		t.Error("typing a number leaves the cards open")
	}
	w.on("n")
	if kind, _ := w.open(); kind != "" {
		t.Error("a press on the user's own number offers cards")
	}
	w.press("ArrowDown")
	w.shows(">" + someCardRows)
	w.press("Escape")
	w.on("q")
	if got := w.text(); got != "" {
		t.Errorf("another field offers %s", got)
	}

	f.set(func() { f.off = map[AutofillKind]bool{AutofillCards: true} })
	eval(t, w.p, "document.forms[0].reset()")
	for _, id := range []string{"n", "c"} {
		if w.on(id); w.text() != "" {
			t.Errorf("%s offers %s though cards are off", id, w.text())
		}
	}
	f.set(func() { f.off, f.cards = nil, nil })
	if w.on("n"); w.text() != "" {
		t.Errorf("offers %s without a card", w.text())
	}
	f.set(func() { f.status = "Proton Pass is locked." })
	w.on("n")
	w.shows("Proton Pass is locked.")
}

func TestCardFields(t *testing.T) {
	f := someCards()
	const months = `<option value="">Month</option><option value=0>Januar<option value=1>Februar<option value=2>März<option value=3>April<option value=4>Mai<option value=5>Juni<option value=6>Juli<option value=7>August<option value=8>September<option value=9>Oktober<option value=10>November<option value=11>Dezember`
	for _, tt := range []struct{ name, body, press, want string }{
		{"by names", `<input id=a name=cardNumber><input id=b name=expiryDate maxlength=5><input id=c name=cvv><input id=d name=cardHolderName>`, "a", "a=4242424242424242 b=08/31 c=123 d=Ada Lovelace"},
		{"German labels", `<label for=a>Kartennummer</label><input id=a><label for=b>Gültig bis (MM/JJJJ)</label><input id=b placeholder="MM/JJJJ"><label>Prüfziffer <input id=c></label><label>Karteninhaber/in <input id=d></label>`, "c", "a=4242424242424242 b=08/2031 c=123 d=Ada Lovelace"},
		{"French labels", `<label>Numéro de carte <input id=a></label><label>Date d’expiration <input id=b placeholder="MM/AA"></label><label>Cryptogramme visuel <input id=c></label><label>Titulaire de la carte <input id=d></label>`, "a", "a=4242424242424242 b=08/31 c=123 d=Ada Lovelace"},
		{"Italian labels", `<label>Numero della carta <input id=a></label><label>Scadenza (MM/AA) <input id=b></label><label>Codice di sicurezza <input id=c></label><label>Titolare della carta <input id=d></label>`, "a", "a=4242424242424242 b=08/31 c=123 d=Ada Lovelace"},
		{"month and year", `<input id=a name=ccnumber><input id=b name=ccmonth><input id=c name=ccyear><input id=d name=cc-year maxlength=2><input id=e name=cccvc>`, "a", "a=4242424242424242 b=08 c=2031 e=123"},
		{"selects", `<input id=a autocomplete=cc-number><select id=b name=exp_month>` + months + `</select><select id=c name=exp_year><option>Year<option>2030<option>2031</select>`, "a", "a=4242424242424242 b=7 c=2031"},
		{"numbered months", `<input id=a autocomplete=cc-number><select id=b autocomplete=cc-exp-month><option>01 - January<option>08 - August</select><select id=c autocomplete=cc-exp-year><option value=30>2030<option value=31>2031</select>`, "a", "a=4242424242424242 b=08 - August c=31"},
		{"month input", `<input id=a autocomplete=cc-number><input id=b type=month autocomplete=cc-exp>`, "a", "a=4242424242424242 b=2031-08"},
		{"four parts", `<input id=a name=card_number maxlength=4><input id=b name=card_number maxlength=4><input id=c name=card_number maxlength=4><input id=d name=card_number maxlength=4><input id=e name=cvc>`, "b", "a=4242 b=4242 c=4242 d=4242 e=123"},
		{"too short", `<input id=a name=card_number maxlength=8><input id=e name=cvc>`, "a", "e=123"},
		{"length only", `<input id=a name=card_number><input id=e name=card_expiry maxlength=4>`, "a", "a=4242424242424242 e=0831"},
		{"unseen", `<input id=a autocomplete=cc-name><input id=b autocomplete=cc-number style="position:absolute;left:-999px"><div style="opacity:0"><input id=c autocomplete=cc-csc></div><div style="height:0;overflow:hidden"><input id=d autocomplete=cc-exp></div>`, "a", "a=Ada Lovelace"},
		{"another form", `<form><input id=a autocomplete=cc-number></form><form><input id=b autocomplete=cc-csc></form>`, "a", "a=4242424242424242"},
		{"a gift card", `<input id=a name=giftCardNumber><input id=b name=giftCardCode>`, "a", ""},
		{"a number alone", `<input id=a name=card_number>`, "a", ""},
		{"one-time code", `<input id=a name=verification_code><input id=b name=remember>`, "b", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			w := newLoginWindow(t, f, tt.body)
			w.on(tt.press)
			if tt.want == "" {
				if got := w.text(); strings.Contains(got, "card") {
					t.Errorf("offers %s", got)
				}
				return
			}
			w.click(w.at("Main card"))
			w.until(fieldsNow, tt.want)
		})
	}
}

// Payment services have each field in a frame of theirs.
func TestCardFrames(t *testing.T) {
	service := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		id := strings.TrimPrefix(r.URL.Path, "/")
		w.Write([]byte(`<!DOCTYPE html><body style="margin:0"><input id=` + id + ` autocomplete=cc-` + id + ` style="width:200px">`))
	}
	pay, evil := httptest.NewServer(http.HandlerFunc(service)), httptest.NewServer(http.HandlerFunc(service))
	defer pay.Close()
	defer evil.Close()
	frames := func(extra string) string {
		s := `<form><input id=holder name=cardholder><input id=mine name=card_number></form>` + extra
		for _, id := range []string{"number", "exp", "csc"} {
			s += `<iframe src="` + pay.URL + `/` + id + `" width=220 height=30></iframe>`
		}
		return s
	}
	f := someCards()
	w := newLoginWindow(t, f, frames(`<iframe src="`+evil.URL+`/name" width=220 height=30></iframe>`))
	if !w.offered("number") {
		t.Fatal("a payment service's frame offers no cards")
	}
	at, _ := url.Parse(pay.URL)
	w.shows("This form is from " + at.Host + ". | " + someCardRows)
	w.frame("card frames")
	w.click(w.at("Main card"))
	const want = "holder=Ada Lovelace number=4242424242424242 exp=08/31 csc=123"
	got := ""
	for range 400 {
		if got = w.inFrames(); got == want {
			break
		}
		_ = w.p.Do(func(*Context) {})
	}
	if got != want {
		t.Errorf("filled in %s, want %s", got, want)
	}

	// a frame that the user cannot see gets nothing
	w = newLoginWindow(t, f, `<iframe src="`+pay.URL+`/number" width=220 height=30></iframe><div style="opacity:0"><iframe src="`+pay.URL+`/csc" width=220 height=30></iframe></div>`)
	if !w.offered("number") {
		t.Fatal("no cards")
	}
	w.click(w.at("Main card"))
	for range 400 {
		if got = w.inFrames(); got != "" {
			break
		}
	}
	_ = w.p.Do(func(*Context) {})
	if got = w.inFrames(); got != "number=4242424242424242" {
		t.Errorf("filled in %s", got)
	}

	// nor does one without a site
	w = newLoginWindow(t, f, `<iframe sandbox src="`+pay.URL+`/number" width=220 height=30></iframe>`)
	if w.offered("number") {
		t.Error("a sandboxed frame is offered cards")
	}
}

func TestCardNotEncrypted(t *testing.T) {
	f := someCards()
	// Start the document on a non-loopback HTTP origin. Mutating the
	// URL of an already-loaded localhost page cannot change its origin.
	site := &policySite{pages: map[string]string{"shop.example/": "\n\n<!doctype html><input id=n autocomplete=cc-number>"}}
	p, _ := policyPage(t, site, Options{Autofill: f}, "http://shop.example/")
	p.ShowPopups(true)
	w := &popupWindow{newTestWindow(t), p, p.NewCompositor(nil)}
	if !w.offered("n") {
		t.Fatal("says nothing")
	}
	w.shows("This page is not encrypted. Scout does not fill in cards here.")
	f.set(func() { f.cards = nil })
	if w.offered("n") {
		t.Error("warns without a card")
	}
}
