package passwords

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/adrianliechti/scout/browser"
)

// proton is Proton Pass, by its command-line tool pass-cli. The tool keeps
// the session: the user signs in and unlocks it in a terminal. Nothing
// secret is in the arguments, which other programs of the user can see, and
// neither is what it prints ever logged.
type proton struct {
	// run runs pass-cli and has read take its output.
	run   func(ctx context.Context, args []string, read func(io.Reader) error) error
	slots chan struct{} // bounds how many vaults are read at once
}

func newProton(run func(context.Context, []string, func(io.Reader) error) error) *proton {
	return &proton{run: run, slots: make(chan struct{}, 4)}
}

func (p *proton) Vaults(ctx context.Context) ([]Vault, error) {
	var out struct {
		Vaults []struct {
			Name    string `json:"name"`
			ShareID string `json:"share_id"`
		} `json:"vaults"`
	}
	err := p.run(ctx, []string{"vault", "list", "--output", "json"}, func(r io.Reader) error {
		return json.UnmarshalRead(r, &out)
	})
	if err != nil {
		return nil, err
	}
	vaults := make([]Vault, 0, len(out.Vaults))
	for _, v := range out.Vaults {
		if protonID.MatchString(v.ShareID) {
			vaults = append(vaults, Vault{ID: v.ShareID, Name: v.Name})
		}
	}
	return vaults, nil
}

// protonID is what the IDs look like: base64url. They go into arguments,
// after --share-id= and in references, where one may start with a dash.
var protonID = regexp.MustCompile(`^[A-Za-z0-9_=-]+$`)

// secretSet is a string of which only whether there is one is kept.
type secretSet bool

func (s *secretSet) UnmarshalJSONFrom(d *jsontext.Decoder) error {
	v, err := d.ReadValue()
	if err != nil {
		return err
	}
	*s = v.Kind() == '"' && len(v) > len(`""`)
	return nil
}

// protonItem is what the index takes of an item. The rest of the output,
// with the notes and passkey material, is skipped as it is read.
type protonItem struct {
	ID      string                      `json:"id"`
	ShareID string                      `json:"share_id"`
	Content protonContent[protonListed] `json:"content"`
}

func (it *protonItem) ref() string { return it.ShareID + "/" + it.ID }

type protonContent[T any] struct {
	Title   string        `json:"title"`
	Content protonKind[T] `json:"content"`
}

// protonKind is an item's content, by the name of its kind.
type protonKind[T any] struct{ is T }

func (c *protonKind[T]) UnmarshalJSONFrom(d *jsontext.Decoder) error {
	if d.PeekKind() != '{' { // a kind without content is only its name
		return d.SkipValue()
	}
	return json.UnmarshalDecode(d, &c.is)
}

type protonListed struct { // nil: of another kind
	Login    *protonLogin    `json:"Login"`
	Card     *protonCard     `json:"CreditCard"`
	Identity *protonIdentity `json:"Identity"`
}

type protonLogin struct {
	Email        string          `json:"email"`
	Username     string          `json:"username"`
	Password     secretSet       `json:"password"`
	TOTP         secretSet       `json:"totp_uri"`
	Passkeys     []protonPasskey `json:"passkeys"`
	URLs         []string        `json:"urls"`
	AutofillURLs []struct {
		URL  string `json:"url"`
		Mode string `json:"mode"`
	} `json:"autofill_urls"`
}

type protonCard struct {
	Number  cardEnd `json:"number"`
	Expires string  `json:"expiration_date"`
}

type protonIdentity struct {
	Name   string `json:"full_name"`
	First  string `json:"first_name"`
	Last   string `json:"last_name"`
	Street string `json:"street_address"`
	City   string `json:"city"`
}

// cardEnd is a card's number of which only its brand and end are kept.
type cardEnd struct{ brand, last4 string }

func (c *cardEnd) UnmarshalJSONFrom(d *jsontext.Decoder) error {
	v, err := d.ReadValue()
	if err != nil {
		return err
	}
	number := digits(string(v))
	c.brand = cardBrand(number)
	if len(number) >= 12 {
		c.last4 = strings.Clone(number[len(number)-4:])
	}
	return nil
}

func digits(s string) string {
	return strings.Map(func(r rune) rune {
		if r < '0' || r > '9' {
			return -1
		}
		return r
	}, s)
}

// cardBrand tells who issued a card, by how its number begins.
func cardBrand(number string) string {
	if len(number) < 6 {
		return ""
	}
	n, _ := strconv.Atoi(number[:4])
	switch {
	case n/1000 == 4:
		return "Visa"
	case n/100 >= 51 && n/100 <= 55 || n >= 2221 && n <= 2720:
		return "Mastercard"
	case n/100 == 34 || n/100 == 37:
		return "American Express"
	case n == 6011 || n/100 == 65 || n/10 >= 644 && n/10 <= 649:
		return "Discover"
	case n/10 >= 300 && n/10 <= 305 || n/100 == 36 || n/100 == 38:
		return "Diners Club"
	case n >= 3528 && n <= 3589:
		return "JCB"
	case n/100 == 62:
		return "UnionPay"
	case n/100 == 50 || n/100 >= 56 && n/100 <= 69:
		return "Maestro"
	}
	return ""
}

var expiry = regexp.MustCompile(`^(?:(\d{4})\D?(\d{2})|(\d{2})\D?(\d{2}|\d{4}))$`)

// expires reads an expiry date: 2031-08 as Proton Pass has it now, or as
// people write it (0 for neither).
func expires(s string) (month, year int) {
	m := expiry.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return 0, 0
	}
	month, _ = strconv.Atoi(m[2] + m[3])
	year, _ = strconv.Atoi(m[1] + m[4])
	if year < 100 {
		year += 2000
	}
	if month < 1 || month > 12 || year < 1970 || year > 2200 {
		// (082031 reads as the year 0820 first)
		if m[1] != "" && len(s) == 6 {
			return expires(s[:2] + "/" + s[2:])
		}
		return 0, 0
	}
	return month, year
}

var protonModes = map[string]Mode{"Default": SameSite, "Exact": SameHost, "ExactPath": SamePath, "StartWith": PathStart,
	"Pattern": Glob, "RegularExpression": Regexp, "Never": Never}

func (p *proton) Logins(ctx context.Context, only []string) ([]Login, error) {
	return protonList(ctx, p, only, "login", func(it *protonItem, vault string) (l Login, ok bool) {
		in := it.Content.Content.is.Login
		if in == nil {
			return l, false
		}
		l.Login = browser.Login{ID: it.ref(), Title: it.Content.Title, Username: in.Username, Email: in.Email,
			Vault: vault, Password: bool(in.Password), Code: bool(in.TOTP)}
		if l.Username == "" {
			l.Username = l.Email
		}
		for _, key := range in.Passkeys {
			if k, ok := key.listed(); ok {
				k.Username = cmp.Or(k.Username, l.Username, l.Title)
				k.Vault, k.login = vault, l.ID
				l.Passkeys = append(l.Passkeys, k)
			}
		}
		ruled := map[string]bool{}
		for _, u := range in.AutofillURLs {
			// (a mode this does not know could mean fewer pages)
			if mode, ok := protonModes[u.Mode]; ok {
				l.Rules = append(l.Rules, Rule{u.URL, mode})
			}
			ruled[u.URL] = true
		}
		for _, u := range in.URLs { // of items saved before there were rules
			if !ruled[u] {
				l.Rules = append(l.Rules, Rule{u, SameSite})
			}
		}
		return l, true
	})
}

func (p *proton) Cards(ctx context.Context, only []string) ([]browser.Card, error) {
	return protonList(ctx, p, only, "credit-card", func(it *protonItem, vault string) (x browser.Card, ok bool) {
		in := it.Content.Content.is.Card
		if in == nil {
			return x, false
		}
		x = browser.Card{ID: it.ref(), Title: it.Content.Title, Brand: in.Number.brand, Last4: in.Number.last4, Vault: vault}
		x.Month, x.Year = expires(in.Expires)
		return x, true
	})
}

func (p *proton) Addresses(ctx context.Context, only []string) ([]browser.Address, error) {
	return protonList(ctx, p, only, "identity", func(it *protonItem, vault string) (x browser.Address, ok bool) {
		in := it.Content.Content.is.Identity
		if in == nil {
			return x, false
		}
		name := cmp.Or(in.Name, strings.TrimSpace(in.First+" "+in.Last))
		parts := slices.DeleteFunc([]string{name, in.Street, in.City}, func(s string) bool { return s == "" })
		return browser.Address{ID: it.ref(), Title: it.Content.Title, Summary: strings.Join(parts, ", "), Vault: vault}, true
	})
}

// protonList lists the items of a kind in some vaults, all for none.
func protonList[T any](ctx context.Context, p *proton, only []string, kind string, take func(it *protonItem, vault string) (T, bool)) ([]T, error) {
	vaults, err := p.Vaults(ctx)
	if err != nil {
		return nil, err
	}
	if len(only) > 0 {
		vaults = slices.DeleteFunc(vaults, func(v Vault) bool { return !slices.Contains(only, v.ID) })
		if len(vaults) == 0 {
			return nil, errors.New("The vaults chosen in Settings are no longer in Proton Pass.")
		}
	}
	found, errs := make([][]T, len(vaults)), make([]error, len(vaults))
	var wg sync.WaitGroup
	for i, v := range vaults {
		wg.Go(func() {
			select {
			case p.slots <- struct{}{}:
			case <-ctx.Done():
				errs[i] = ctx.Err()
				return
			}
			defer func() { <-p.slots }()
			var out struct {
				Items []protonItem `json:"items"`
			}
			// Only with its secrets does the list say more than titles.
			args := []string{"item", "list", "--share-id=" + v.ID, "--filter-type", kind, "--filter-state", "active", "--show-secrets", "--output", "json"}
			errs[i] = p.run(ctx, args, func(r io.Reader) error { return json.UnmarshalRead(r, &out) })
			if errs[i] != nil {
				return
			}
			for j := range out.Items {
				it := &out.Items[j]
				if !protonID.MatchString(it.ID) || it.ShareID != v.ID {
					continue
				}
				if x, ok := take(it, v.Name); ok {
					found[i] = append(found[i], x)
				}
			}
		})
	}
	wg.Wait()
	var failed []string
	for i, err := range errs {
		switch {
		case err == nil:
		case errors.Is(err, ErrLocked) || len(vaults) == 1:
			return nil, err
		default:
			failed = append(failed, vaults[i].Name)
		}
	}
	all := slices.Concat(found...)
	switch {
	case len(failed) == 0:
		return all, nil
	case len(failed) == len(vaults):
		return nil, errs[0]
	}
	return all, fmt.Errorf("Proton Pass could not read: %s.", strings.Join(failed, ", "))
}

func (p *proton) Card(ctx context.Context, id string) (x browser.CardDetails, err error) {
	var out struct {
		Card *struct {
			Holder  string `json:"cardholder_name"`
			Number  string `json:"number"`
			Code    string `json:"verification_number"`
			Expires string `json:"expiration_date"`
		} `json:"CreditCard"`
	}
	if err := protonView(ctx, p, id, &out); err != nil {
		return x, err
	}
	if out.Card == nil {
		return x, errors.New("This card is no longer available.")
	}
	x = browser.CardDetails{Holder: out.Card.Holder, Number: digits(out.Card.Number), Code: strings.TrimSpace(out.Card.Code)}
	x.Month, x.Year = expires(out.Card.Expires)
	return x, nil
}

func (p *proton) Address(ctx context.Context, id string) (x browser.AddressDetails, err error) {
	var out struct {
		Identity *struct {
			Name         string `json:"full_name"`
			First        string `json:"first_name"`
			Middle       string `json:"middle_name"`
			Last         string `json:"last_name"`
			Organization string `json:"organization"`
			Company      string `json:"company"`
			Street       string `json:"street_address"`
			Floor        string `json:"floor"`
			PostalCode   string `json:"zip_or_postal_code"`
			City         string `json:"city"`
			State        string `json:"state_or_province"`
			County       string `json:"county"`
			Country      string `json:"country_or_region"`
			Phone        string `json:"phone_number"`
			SecondPhone  string `json:"second_phone_number"`
			WorkPhone    string `json:"work_phone_number"`
			Email        string `json:"email"`
			WorkEmail    string `json:"work_email"`
		} `json:"Identity"`
	}
	if err := protonView(ctx, p, id, &out); err != nil {
		return x, err
	}
	in := out.Identity
	if in == nil {
		return x, errors.New("This address is no longer available.")
	}
	return browser.AddressDetails{Name: in.Name, First: in.First, Middle: in.Middle, Last: in.Last,
		Organization: cmp.Or(in.Organization, in.Company), Street: in.Street, Extra: in.Floor,
		PostalCode: in.PostalCode, City: in.City, State: cmp.Or(in.State, in.County), Country: in.Country,
		Phone: cmp.Or(in.Phone, in.SecondPhone, in.WorkPhone), Email: cmp.Or(in.Email, in.WorkEmail)}, nil
}

// protonView reads the content of an item. What T has no field for is
// skipped as it is read.
func protonView[T any](ctx context.Context, p *proton, id string, content *T) error {
	share, item, _ := strings.Cut(id, "/")
	if !protonID.MatchString(share) || !protonID.MatchString(item) {
		return errors.New("This item is no longer available.")
	}
	var out struct {
		Item struct {
			Content protonContent[T] `json:"content"`
		} `json:"item"`
	}
	err := p.run(ctx, []string{"item", "view", "--output", "json", "pass://" + share + "/" + item}, func(r io.Reader) error {
		return json.UnmarshalRead(r, &out)
	})
	*content = out.Item.Content.Content.is
	return err
}

func (p *proton) Secret(ctx context.Context, id string, secret browser.LoginSecret) (string, error) {
	share, item, _ := strings.Cut(id, "/")
	if !protonID.MatchString(share) || !protonID.MatchString(item) {
		return "", errors.New("This login is no longer available.")
	}
	field, name := "password", "password"
	if secret == browser.LoginCode {
		field, name = "totp", "one-time code"
	}
	var out []byte
	err := p.run(ctx, []string{"item", "view", "pass://" + share + "/" + item + "/" + field}, func(r io.Reader) (err error) {
		out, err = io.ReadAll(io.LimitReader(r, 64<<10))
		return err
	})
	defer clear(out)
	if err != nil {
		return "", err
	}
	// println's line end, and no more: a password may end in a space
	v := strings.TrimSuffix(strings.TrimSuffix(string(out), "\n"), "\r")
	if v == "" {
		return "", fmt.Errorf("Proton Pass has no %s for this login.", name)
	}
	return v, nil
}

// runPassCLI runs pass-cli, without a shell.
func runPassCLI(ctx context.Context, args []string, read func(io.Reader) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	path := passCLI()
	if path == "" {
		return errors.New("Scout can’t find pass-cli, Proton Pass’s command-line tool. Install it, then try again.")
	}
	return runCommand(ctx, path, args, read)
}

func runCommand(ctx context.Context, path string, args []string, read func(io.Reader) error) error {
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.WaitDelay = 2 * time.Second
	hideConsole(cmd)
	stderr := &tail{max: 16 << 10}
	cmd.Stderr = stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return errors.New("Scout could not run pass-cli.")
	}
	if err := cmd.Start(); err != nil {
		return errors.New("Scout could not run pass-cli.")
	}
	readErr := read(stdout)
	_, _ = io.Copy(io.Discard, stdout) // (it must be able to end)
	err = cmd.Wait()
	switch {
	case ctx.Err() == context.DeadlineExceeded:
		return errors.New("Proton Pass did not answer in time.")
	case ctx.Err() != nil:
		return ctx.Err()
	case err != nil:
		return protonError(stderr.String())
	case readErr != nil: // (whose text could quote the output)
		return errors.New("Scout could not read what pass-cli printed. It may need an update.")
	}
	return nil
}

// protonError puts what pass-cli says went wrong in words for the user.
func protonError(stderr string) error {
	has := func(texts ...string) bool {
		return slices.ContainsFunc(texts, func(t string) bool { return strings.Contains(stderr, t) })
	}
	switch {
	case has("Session is locked", "SessionLocked"):
		return &userError{"Proton Pass is locked. Run “pass-cli session unlock” in a terminal, then try again.", ErrLocked}
	case has("requires an authenticated client", "session has been invalidated", "No session to resume"):
		return &userError{"Proton Pass is signed out. Run “pass-cli login” in a terminal, then try again.", ErrLocked}
	case has("unexpected argument '--show-secrets'"):
		return errors.New("Scout needs a newer pass-cli. Run “pass-cli update” in a terminal.")
	}
	for line := range strings.Lines(stderr) {
		if text, ok := strings.CutPrefix(strings.TrimSpace(line), "Error: "); ok {
			if r := []rune(text); len(r) > 160 {
				text = string(r[:160]) + "…"
			}
			return fmt.Errorf("Proton Pass: %s", text)
		}
	}
	return errors.New("Proton Pass could not do that. Try pass-cli in a terminal.")
}

// tail keeps the end of what is written to it.
type tail struct {
	bytes.Buffer
	max int
}

func (t *tail) Write(p []byte) (int, error) {
	n, _ := t.Buffer.Write(p)
	if over := t.Len() - t.max; over > 0 {
		t.Next(over)
	}
	return n, nil
}

// passCLI finds pass-cli. An app started from the Dock has not the PATH of
// the user's shell, so the places its installers use are searched too.
func passCLI() string {
	name := "pass-cli"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if path, err := exec.LookPath(name); err == nil && filepath.IsAbs(path) {
		return path
	}
	home, _ := os.UserHomeDir()
	dirs := []string{os.Getenv("PROTON_PASS_CLI_INSTALL_DIR")}
	if runtime.GOOS == "windows" {
		if local := os.Getenv("LOCALAPPDATA"); local != "" {
			dirs = append(dirs, filepath.Join(local, "Programs", "ProtonPass"))
		}
	} else {
		if home != "" {
			dirs = append(dirs, filepath.Join(home, ".local", "bin"))
		}
		dirs = append(dirs, "/opt/homebrew/bin", "/usr/local/bin", "/home/linuxbrew/.linuxbrew/bin")
	}
	for _, dir := range dirs {
		if !filepath.IsAbs(dir) {
			continue
		}
		path := filepath.Join(dir, name)
		if st, err := os.Stat(path); err == nil && st.Mode().IsRegular() && (runtime.GOOS == "windows" || st.Mode()&0o111 != 0) {
			return path
		}
	}
	return ""
}
