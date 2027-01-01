package passwords

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/adrianliechti/scout/browser"
)

// standIn puts a script in place of pass-cli, which prints what the tool
// does, going by its source (2.8.2). It logs its arguments.
func standIn(t *testing.T, script string) (p *proton, args func() string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("needs a shell")
	}
	dir := t.TempDir()
	log := filepath.Join(dir, "log")
	script = "#!/bin/sh\necho \"$*\" >> '" + log + "'\n" + script
	if err := os.WriteFile(filepath.Join(dir, "pass-cli"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	return newProton(runPassCLI), func() string {
		data, _ := os.ReadFile(log)
		os.Remove(log)
		lines := strings.Split(strings.TrimSpace(string(data)), "\n")
		slices.Sort(lines)
		return strings.Join(lines, "\n")
	}
}

const vaultList = `echo '{"vaults":[{"name":"Personal","vault_id":"v1","share_id":"-s1=="},{"name":"Work","vault_id":"v2","share_id":"s2"},{"name":"Odd","vault_id":"v3","share_id":"a/b"}]}'`

const itemLists = `case "$*" in
"vault list --output json") ` + vaultList + ` ;;
*--share-id=-s1==*) cat <<'JSON'
{"items":[
 {"id":"i1","share_id":"-s1==","vault_id":"v1","content":{"title":"Example","note":"a note","item_uuid":"u","content":{"Login":{
   "email":"ada@example.com","username":"","password":"hunter2","urls":["https://old.example.com","https://example.com"],"totp_uri":"otpauth://x","passkeys":[{"private":"key"}],
   "autofill_urls":[{"url":"https://example.com","mode":"Exact"},{"url":"https://example.com/no","mode":"Never"},{"url":"x","mode":"Later"}]}},"extra_fields":[]},
  "platform_specific":null,"state":"Active","flags":[],"create_time":"2026-01-01T00:00:00","pinned":false},
 {"id":"i2","share_id":"-s1==","vault_id":"v1","content":{"title":"Bare","content":{"Login":{"email":"","username":"ada","password":"","urls":[],"totp_uri":"","passkeys":[],"autofill_urls":[]}}}},
 {"id":"../i3","share_id":"-s1==","content":{"title":"Odd","content":{"Login":{}}}},
 {"id":"i4","share_id":"-s1==","content":{"title":"A note","content":"Note"}}
],"folders":[]}
JSON
;;
*--share-id=s2*) SECOND ;;
esac
`

func TestProtonLogins(t *testing.T) {
	p, args := standIn(t, strings.Replace(itemLists, "SECOND", `echo '{"items":[],"folders":[]}'`, 1))
	got, err := p.Logins(t.Context(), nil)
	want := []Login{
		{browser.Login{ID: "-s1==/i1", Title: "Example", Username: "ada@example.com", Email: "ada@example.com", Vault: "Personal", Password: true, Code: true},
			[]Rule{{"https://example.com", SameHost}, {"https://example.com/no", Never}, {"https://old.example.com", SameSite}}, nil},
		{browser.Login{ID: "-s1==/i2", Title: "Bare", Username: "ada", Vault: "Personal"}, nil, nil},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, %v\nwant %+v", got, err, want)
	}
	const list = " --filter-type login --filter-state active --show-secrets --output json"
	if got, want := args(), "item list --share-id=-s1=="+list+"\nitem list --share-id=s2"+list+"\nvault list --output json"; got != want {
		t.Errorf("ran\n%s\nwant\n%s", got, want)
	}
	if got, err := p.Logins(t.Context(), []string{"s2"}); err != nil || len(got) != 0 || strings.Contains(args(), "s1") {
		t.Errorf("one vault: %+v, %v", got, err)
	}
	if _, err := p.Logins(t.Context(), []string{"gone"}); err == nil {
		t.Error("read vaults that are not there")
	}

	// a vault that may not be read does not take the others with it
	p, _ = standIn(t, strings.Replace(itemLists, "SECOND", `echo "Error: hidden" >&2; exit 1`, 1))
	got, err = p.Logins(t.Context(), nil)
	if len(got) != 2 || err == nil || err.Error() != "Proton Pass could not read: Work." {
		t.Errorf("one unreadable: %d logins, %v", len(got), err)
	}
	p, _ = standIn(t, strings.Replace(itemLists, "SECOND", `echo "Session is locked. Please unlock" >&2; exit 1`, 1))
	if got, err = p.Logins(t.Context(), nil); got != nil || !errors.Is(err, ErrLocked) {
		t.Errorf("locked meanwhile: %d logins, %v", len(got), err)
	}
}

func TestProtonSecret(t *testing.T) {
	p, args := standIn(t, `case "$3" in */totp) echo 123456 ;; */empty/*) echo ;; *) printf ' p"w\\ \n' ;; esac`)
	if v, err := p.Secret(t.Context(), "-s1==/i1", browser.LoginPassword); v != ` p"w\ ` || err != nil {
		t.Errorf("password: %q, %v", v, err)
	}
	if v, err := p.Secret(t.Context(), "s/i", browser.LoginCode); v != "123456" || err != nil {
		t.Errorf("code: %q, %v", v, err)
	}
	if got, want := args(), "item view pass://-s1==/i1/password\nitem view pass://s/i/totp"; got != want {
		t.Errorf("ran\n%s\nwant\n%s", got, want)
	}
	if _, err := p.Secret(t.Context(), "s/empty", browser.LoginPassword); err == nil {
		t.Error("no password is one")
	}
	for _, id := range []string{"", "s", "s/", "s/i/note", "s/i?totp=uri", "s/i j"} {
		if _, err := p.Secret(t.Context(), id, browser.LoginPassword); err == nil {
			t.Errorf("fetched %q", id)
		}
	}
}

func TestProtonErrors(t *testing.T) {
	for _, tt := range []struct {
		script, want string
		locked       bool
	}{
		{`echo "Session is locked. Please unlock your session and try again." >&2; echo "Error: Error listing vaults" >&2; exit 1`, "pass-cli session unlock", true},
		{`echo "Error: This operation requires an authenticated client" >&2; exit 1`, "pass-cli login", true},
		{`echo "Your session has been invalidated and you have been logged out automatically." >&2; exit 1`, "pass-cli login", true},
		{`echo "error: unexpected argument '--show-secrets' found" >&2; exit 2`, "newer pass-cli", false},
		{`printf 'Error: Error listing vaults\n\nCaused by:\n    dns\n' >&2; exit 1`, "Proton Pass: Error listing vaults", false},
		{`exit 3`, "could not do that", false},
		{`echo 'secret garbage'`, "could not read what pass-cli printed", false},
	} {
		p, _ := standIn(t, tt.script)
		_, err := p.Vaults(t.Context())
		if err == nil || !strings.Contains(err.Error(), tt.want) || errors.Is(err, ErrLocked) != tt.locked || strings.Contains(err.Error(), "garbage") {
			t.Errorf("%s: got %v, want %q", tt.script, err, tt.want)
		}
	}
	t.Setenv("PATH", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	if path := passCLI(); path != "" {
		t.Skipf("there is a pass-cli at %s", path)
	}
	if _, err := (&proton{run: runPassCLI}).Vaults(t.Context()); err == nil || !strings.Contains(err.Error(), "can’t find pass-cli") {
		t.Errorf("not installed: %v", err)
	}
}

func TestProtonGivesUp(t *testing.T) {
	p, _ := standIn(t, "exec sleep 20")
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := p.Vaults(ctx); err == nil || !strings.Contains(err.Error(), "in time") || time.Since(start) > 5*time.Second {
		t.Errorf("after %v: %v", time.Since(start), err)
	}
}

func TestProtonCancelsQueuedVaults(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newProton(func(ctx context.Context, args []string, read func(io.Reader) error) error {
			if args[0] != "vault" {
				t.Errorf("unexpected command %q", args)
			}
			return read(strings.NewReader(`{"vaults":[{"share_id":"s1"}]}`))
		})
		for range cap(p.slots) {
			p.slots <- struct{}{}
		}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() {
			_, err := p.Logins(ctx, nil)
			done <- err
		}()
		synctest.Wait()
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Errorf("queued vault: %v", err)
		}
	})
}

// The places its installers use, for an app without the shell's PATH.
func TestFindPassCLI(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("other places")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", "")
	bin := filepath.Join(home, ".local", "bin")
	os.MkdirAll(bin, 0o755)
	want := filepath.Join(bin, "pass-cli")
	os.WriteFile(want, nil, 0o644)
	if got := passCLI(); got == want {
		t.Error("found a file that cannot run")
	}
	os.Chmod(want, 0o755)
	if got := passCLI(); got != want {
		t.Errorf("found %q", got)
	}
}

func TestProtonCards(t *testing.T) {
	p, args := standIn(t, `case "$*" in
"vault list --output json") `+vaultList+` ;;
*--share-id=-s1==*) cat <<'JSON'
{"items":[
 {"id":"c1","share_id":"-s1==","content":{"title":"Main","note":"PIN 1234","content":{"CreditCard":{"cardholder_name":"Ada Lovelace","card_type":"Unspecified","number":"4242 4242 4242 4242","verification_number":"123","expiration_date":"2031-08","pin":"9999"}}}},
 {"id":"c2","share_id":"-s1==","content":{"title":"Bare","content":{"CreditCard":{"cardholder_name":"","card_type":"Other","number":"","verification_number":"","expiration_date":"","pin":""}}}},
 {"id":"l1","share_id":"-s1==","content":{"title":"A login","content":{"Login":{}}}}
]}
JSON
;;
*--share-id=s2*) echo '{"items":[]}' ;;
"item view --output json pass://-s1==/c1") echo '{"item":{"id":"c1","content":{"title":"Main","content":{"CreditCard":{"cardholder_name":"Ada Lovelace","card_type":"Visa","number":"4242 4242 4242 4242","verification_number":"123","expiration_date":"2031-08","pin":"9999"}}}},"attachments":[]}' ;;
*) echo '{"item":{"content":{"title":"A note","content":"Note"}}}' ;;
esac`)
	got, err := p.Cards(t.Context(), nil)
	want := []browser.Card{{ID: "-s1==/c1", Title: "Main", Brand: "Visa", Last4: "4242", Month: 8, Year: 2031, Vault: "Personal"}, {ID: "-s1==/c2", Title: "Bare", Vault: "Personal"}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, %v\nwant %+v", got, err, want)
	}
	const list = " --filter-type credit-card --filter-state active --show-secrets --output json"
	if got, want := args(), "item list --share-id=-s1=="+list+"\nitem list --share-id=s2"+list+"\nvault list --output json"; got != want {
		t.Errorf("ran\n%s\nwant\n%s", got, want)
	}
	x, err := p.Card(t.Context(), "-s1==/c1")
	if want := (browser.CardDetails{Holder: "Ada Lovelace", Number: "4242424242424242", Code: "123", Month: 8, Year: 2031}); err != nil || x != want {
		t.Errorf("got %+v, %v", x, err)
	}
	for _, id := range []string{"s/other", "", "s", "s/i/number", "s/i j"} {
		if x, err := p.Card(t.Context(), id); err == nil {
			t.Errorf("%q is a card: %+v", id, x)
		}
	}
}

func TestProtonAddresses(t *testing.T) {
	const ada = `{"title":"Home","note":"","content":{"Identity":{"full_name":"Ada Lovelace","email":"","phone_number":"+41 79 123 45 67","first_name":"","middle_name":"","last_name":"","birthdate":"1815-12-10","gender":"",
	"extra_personal_details":[],"organization":"","street_address":"Bahnhofstrasse 1","zip_or_postal_code":"8001","city":"Zürich","state_or_province":"","country_or_region":"Switzerland","floor":"3","county":"ZH",
	"social_security_number":"756.1234","passport_number":"X1","license_number":"","website":"","company":"Analytical AG","work_email":"ada@example.com","extra_sections":[{"section_name":"More","section_fields":[]}]}}}`
	p, args := standIn(t, `case "$*" in
"vault list --output json") echo '{"vaults":[{"name":"Personal","share_id":"s1"}]}' ;;
"item list"*) echo '{"items":[{"id":"a1","share_id":"s1","content":`+strings.ReplaceAll(ada, "\n", " ")+`},{"id":"a2","share_id":"s1","content":{"title":"Bob","content":{"Identity":{"first_name":"Bob","last_name":"Ross"}}}}]}' ;;
*) echo '{"item":{"content":`+strings.ReplaceAll(ada, "\n", " ")+`},"attachments":[]}' ;;
esac`)
	got, err := p.Addresses(t.Context(), nil)
	want := []browser.Address{{ID: "s1/a1", Title: "Home", Summary: "Ada Lovelace, Bahnhofstrasse 1, Zürich", Vault: "Personal"}, {ID: "s1/a2", Title: "Bob", Summary: "Bob Ross", Vault: "Personal"}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, %v\nwant %+v", got, err, want)
	}
	if got := args(); !strings.Contains(got, "--filter-type identity ") {
		t.Errorf("ran %s", got)
	}
	x, err := p.Address(t.Context(), "s1/a1")
	if want := (browser.AddressDetails{Name: "Ada Lovelace", Organization: "Analytical AG", Street: "Bahnhofstrasse 1", Extra: "3", PostalCode: "8001", City: "Zürich",
		State: "ZH", Country: "Switzerland", Phone: "+41 79 123 45 67", Email: "ada@example.com"}); err != nil || x != want {
		t.Errorf("got %+v, %v", x, err)
	}
	if got := args(); got != "item view --output json pass://s1/a1" {
		t.Errorf("ran %s", got)
	}
}

func TestCardNumbers(t *testing.T) {
	for number, want := range map[string]string{"4242424242424242": "Visa", "5555555555554444": "Mastercard", "2223003122003222": "Mastercard", "378282246310005": "American Express",
		"6011111111111117": "Discover", "3056930009020004": "Diners Club", "3566002020360505": "JCB", "6200000000000005": "UnionPay", "6759649826438453": "Maestro", "42": "", "": "", "9999999999999999": ""} {
		if got := cardBrand(number); got != want {
			t.Errorf("%s is %q, want %q", number, got, want)
		}
	}
	for s, want := range map[string][2]int{"2031-08": {8, 2031}, "08/31": {8, 2031}, "0831": {8, 2031}, "082031": {8, 2031}, "203108": {8, 2031}, "08/2031": {8, 2031}, " 12-2030 ": {12, 2030}, "2031-13": {}, "": {}, "soon": {}} {
		if m, y := expires(s); m != want[0] || y != want[1] {
			t.Errorf("%q is %d/%d, want %v", s, m, y, want)
		}
	}
}
