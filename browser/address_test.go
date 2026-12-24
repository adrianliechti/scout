package browser

import (
	"testing"
)

func someAddresses() *fakeLogins {
	f := someLogins()
	f.homes = []Address{
		{ID: "home", Title: "Home", Summary: "Ada Lovelace, Bahnhofstrasse 12a, Zürich", Vault: "Personal"},
		{ID: "work", Title: "Work", Summary: "Bob Ross, 1 Main Street, New York", Vault: "Personal"},
	}
	return f
}

const someAddressRows = "Home/Ada Lovelace, Bahnhofstrasse 12a, Zürich | Work/Bob Ross, 1 Main Street, New York"

func TestAddressPopup(t *testing.T) {
	f := someAddresses()
	w := newLoginWindow(t, f, `<form><input id=n autocomplete=name><br><input id=s autocomplete=street-address><br><input id=z autocomplete=postal-code><br><input id=c autocomplete=address-level2 value=""><br><select id=l autocomplete=country><option value="">Land<option value=DE>Deutschland<option value=US>Vereinigte Staaten<option value=CH>Schweiz</select><br><input id=t autocomplete=tel></form>`)
	w.on("n")
	w.shows(someAddressRows)
	w.frame("addresses")
	w.want("before", fieldsNow+"+log", "")
	w.press("Escape")
	w.on("t")
	w.press("1")
	w.on("n")
	w.click(w.at("Home"))
	w.until(fieldsNow, "n=Ada Lovelace s=Bahnhofstrasse 12a, 3rd floor z=8001 c=Zürich l=CH t=1")
	w.want("events", `log.filter(e => !e.startsWith('key')).join(' ')`, "input@t change@t input@l change@l input@n change@n input@s change@s input@z change@z input@c change@c")

	// another address takes the place of what Scout filled in
	w.on("n")
	w.shows(someAddressRows)
	w.click(w.at("Work"))
	w.until(fieldsNow, "n=Bob Ross s=1 Main Street z=10001 c=New York l=US t=1")
	w.on("t")
	if got := w.text(); got != "" {
		t.Errorf("the user's own number offers %s", got)
	}
}

func TestAddressFields(t *testing.T) {
	f := someAddresses()
	for _, tt := range []struct{ name, body, press, want string }{
		{"shop's names", `<input id=a name=billing_first_name><input id=b name=billing_last_name><input id=c name=billing_company><input id=d name=billing_address_1><input id=e name=billing_address_2><input id=f name=billing_postcode><input id=g name=billing_city><input id=h name=billing_state><input id=i name=billing_phone type=tel><input id=j name=billing_email type=email>`,
			"a", "a=Ada b=Lovelace c=Analytical AG d=Bahnhofstrasse 12a e=3rd floor f=8001 g=Zürich h=Zürich i=+41 79 123 45 67 j=ada@example.com"},
		{"German labels", `<label>Anrede <input id=x></label><label>Vorname <input id=a></label><label>Nachname <input id=b></label><label>Strasse <input id=c></label><label>Nr. <input id=d></label><label>Adresszusatz <input id=e></label><label>PLZ <input id=f></label><label>Ort <input id=g></label><label>Land <input id=h></label>`,
			"c", "a=Ada b=Lovelace c=Bahnhofstrasse d=12a e=3rd floor f=8001 g=Zürich h=Switzerland"},
		{"French labels", `<label>Prénom <input id=a></label><label>Nom <input id=b></label><label>Rue et numéro <input id=c></label><label>Complément d’adresse <input id=d></label><label>Code postal <input id=e></label><label>Localité <input id=f></label><label>Pays <select id=g><option>Choisir<option>France<option>Suisse</select></label><label>Téléphone <input id=h></label>`,
			"b", "a=Ada b=Lovelace c=Bahnhofstrasse 12a d=3rd floor e=8001 f=Zürich g=Suisse h=+41 79 123 45 67"},
		{"a last name called name", `<label>Name <input id=a></label><label>Vorname <input id=b></label><label>PLZ <input id=c></label>`, "a", "a=Lovelace b=Ada c=8001"},
		{"a French name alone", `<label>Nom <input id=a></label><label>Nom d’utilisateur <input id=x></label><label>Ville <input id=b></label><label>Code postal <input id=c></label>`, "a", "a=Ada Lovelace b=Zürich c=8001"},
		{"Italian labels", `<label>Nome e cognome <input id=a></label><label>Indirizzo <input id=b></label><label>CAP <input id=c></label><label>Città <input id=d></label><label>Paese <select id=e><option>Scegli<option>Italia<option>Svizzera</select></label><label>Cellulare <input id=f></label>`,
			"b", "a=Ada Lovelace b=Bahnhofstrasse 12a, 3rd floor c=8001 d=Zürich e=Svizzera f=+41 79 123 45 67"},
		{"Italian first and last names", `<label>Nome <input id=a></label><label>Cognome <input id=b></label><label>Via <input id=c></label><label>Comune <input id=d></label>`,
			"b", "a=Ada b=Lovelace c=Bahnhofstrasse 12a, 3rd floor d=Zürich"},
		{"in one", `<label>Vor- und Nachname <input id=a></label><label>Straße, Nr. <textarea id=b></textarea></label><label>PLZ / Ort <input id=c></label><label>E-Mail <input id=d></label><label>E-Mail wiederholen <input id=e></label>`,
			"a", "a=Ada Lovelace b=Bahnhofstrasse 12a\n3rd floor c=8001 Zürich d=ada@example.com e=ada@example.com"},
		{"two lines", `<input id=a name=fullname><input id=b name="street[0]"><input id=c name="street[1]"><input id=d name=postcode>`, "a", "a=Ada Lovelace b=Bahnhofstrasse 12a c=3rd floor d=8001"},
		{"state", `<input id=a name=city><input id=b name=zip><select id=c name=region_id><option value=0>Please select<option value=7>Zug (ZG)<option value=9>Zürich (ZH)</select>`, "a", "a=Zürich b=8001 c=9"},
		{"country's code", `<input id=a name=city><input id=b name=zip><input id=c name=country maxlength=2>`, "a", "a=Zürich b=8001 c=CH"},
		{"shipping and billing", `<input id=a autocomplete="shipping name"><input id=b autocomplete="shipping street-address"><input id=c autocomplete="billing name"><input id=d autocomplete="billing street-address">`, "c", "c=Ada Lovelace d=Bahnhofstrasse 12a, 3rd floor"},
		{"two unmarked", `<input id=a name=name><input id=b name=street><input id=c name=city><input id=d name=name><input id=e name=street><input id=f name=city>`, "e", "d=Ada Lovelace e=Bahnhofstrasse 12a, 3rd floor f=Zürich"},
		{"the first of two", `<input id=a name=name><input id=b name=street><input id=c name=city><input id=d name=name><input id=e name=street><input id=f name=city>`, "a", "a=Ada Lovelace b=Bahnhofstrasse 12a, 3rd floor c=Zürich"},
		{"signing up", `<input id=a name=firstname><input id=b name=lastname><input id=c type=email name=email><input id=d type=password name=password>`, "c", "a=Ada b=Lovelace c=ada@example.com"},
		{"hidden from the user", `<input id=a name=name><input id=b name=email><input id=c name=city><div style="position:absolute;top:-500px"><input id=d name=street><input id=e name=phone></div>`, "a", "a=Ada Lovelace b=ada@example.com c=Zürich"},
		{"a form that changes", `<select id=a name=country onchange="more.innerHTML = '<input id=s name=state>'"><option>Germany<option>Switzerland</select><input id=b name=zip><input id=c name=city><span id=more></span>`, "b", "a=Switzerland b=8001 c=Zürich s=Zürich"},
		{"a contact form", `<input id=a name=name><input id=b name=email><textarea id=c name=message></textarea>`, "a", ""},
		{"a newsletter", `<input id=a autocomplete=email>`, "a", ""},
		{"a search", `<input id=a name=q placeholder="Search for a city, street or postcode"><input id=b name=city><input id=c name=zip>`, "a", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			w := newLoginWindow(t, f, `<form>`+tt.body+`</form>`)
			w.on(tt.press)
			if tt.want == "" {
				if got := w.text(); got != "" {
					t.Errorf("offers %s", got)
				}
				return
			}
			w.click(w.at("Home"))
			w.until(`(e => e.filter(e => e.id && (e.tagName !== 'SELECT' || e.selectedIndex)).filter(e => e.value).map(e => e.id + '=' + e.value).join(' '))([...document.querySelectorAll('input, select, textarea')])`, tt.want)
		})
	}

	// passwords in the same form are for logins still
	w := newLoginWindow(t, f, `<form><input id=a name=firstname><input id=b name=lastname><input id=c type=email name=email><input id=d type=password name=password></form>`)
	w.on("d")
	w.shows(twoLogins)
}

func TestCountries(t *testing.T) {
	for name, want := range map[string]string{"Switzerland": "CH", "schweiz": "CH", "Suisse": "CH", "Svizzera": "CH", "ch": "CH", "USA": "US", "U.S.": "",
		"Vereinigte Staaten": "US", "UK": "GB", "United Kingdom": "GB", "Österreich": "AT", "Côte d’Ivoire": "CI", "日本": "JP", "Narnia": "", "xq": "", "": ""} {
		if got := countryCode(name, "ja"); got != want {
			t.Errorf("%q is %q, want %q", name, got, want)
		}
	}
	for s, want := range map[string][2]string{"Bahnhofstrasse 12a": {"Bahnhofstrasse", "12a"}, "Am Platz 3-5": {"Am Platz", "3-5"}, "12 Main Street": {"Main Street", "12"},
		"Via Roma, 7": {"Via Roma", "7"}, "Postfach": {"Postfach", ""}, "Strasse des 17. Juni 135": {"Strasse des 17. Juni", "135"}} {
		if street, house := splitStreet(s); street != want[0] || house != want[1] {
			t.Errorf("%q is %q and %q, want %q", s, street, house, want)
		}
	}
}
