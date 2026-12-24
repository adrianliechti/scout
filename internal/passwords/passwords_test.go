package passwords

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/adrianliechti/scout/browser"
)

type fakeProvider struct {
	mu            sync.Mutex
	logins        []Login
	err           error
	secret        error
	waitForCancel bool
	asked         [][]string
	rest          []string // the other kinds listed
}

func (f *fakeProvider) list(kind string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rest = append(f.rest, kind)
	return f.err
}

func (f *fakeProvider) Cards(context.Context, []string) ([]browser.Card, error) {
	time.Sleep(time.Second)
	return []browser.Card{{ID: "c2", Title: "visa"}, {ID: "c1", Title: "Amex"}}, f.list("cards")
}

func (f *fakeProvider) Card(_ context.Context, id string) (browser.CardDetails, error) {
	return browser.CardDetails{Number: "4242"}, f.secret
}

func (f *fakeProvider) Addresses(context.Context, []string) ([]browser.Address, error) {
	time.Sleep(time.Second)
	return []browser.Address{{ID: "a1", Title: "Home"}}, f.list("addresses")
}

func (f *fakeProvider) Address(_ context.Context, id string) (browser.AddressDetails, error) {
	return browser.AddressDetails{City: "Zürich"}, f.secret
}

func (f *fakeProvider) Vaults(context.Context) ([]Vault, error) { return nil, nil }

func (f *fakeProvider) Logins(ctx context.Context, vaults []string) ([]Login, error) {
	f.mu.Lock()
	f.asked = append(f.asked, vaults)
	f.mu.Unlock()
	select {
	case <-time.After(3 * time.Second):
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.logins, f.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (f *fakeProvider) set(logins []Login, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.logins, f.err = logins, err
}

func (f *fakeProvider) Secret(ctx context.Context, id string, _ browser.LoginSecret) (string, error) {
	if f.waitForCancel {
		<-ctx.Done() // the result arrives after the user switched vaults
	}
	return "pw-" + id, f.secret
}

func login(id, title, username string, urls ...string) Login {
	l := Login{Login: browser.Login{ID: id, Title: title, Username: username}}
	for _, u := range urls {
		l.Rules = append(l.Rules, Rule{URL: u})
	}
	return l
}

func ids(l browser.Saved[browser.Login]) string {
	var out []string
	for _, x := range l.Items {
		out = append(out, x.ID)
	}
	return strings.Join(out, " ")
}

// Neither preparing the provider nor running its tool belongs on the path
// to the first frame. A field can ask while either is still in progress.
func TestManagerStartup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := NewManager(t.Context())
		f := &fakeProvider{logins: []Login{login("1", "Mail", "ada", "example.com")}}
		release := make(chan struct{})
		opens := 0
		m.open = func(string) (Provider, error) {
			opens++
			<-release
			return f, nil
		}
		set := Settings{Provider: "fake", Vaults: []string{"work"}, Cards: true}
		m.Use(set)
		synctest.Wait()
		if opens != 0 || !m.AutofillEnabled(browser.AutofillLogins) {
			t.Fatal("configuring autofill should enable it without starting the helper")
		}
		m.Start()
		m.Start() // another tab
		synctest.Wait()
		if opens != 1 {
			t.Fatalf("opened %d times after the first frame", opens)
		}
		m.Use(set)
		page, _ := url.Parse("https://example.com/")
		list := m.FindLogins(page)
		if list.Status != "Loading logins…" || list.Changed == nil || m.SearchLogins("").Changed != list.Changed {
			t.Fatalf("while opening: %+v", list)
		}
		cards := m.Cards()
		close(release)
		synctest.Wait()
		if opens != 1 || len(f.asked) != 1 || cards.Changed == nil {
			t.Fatalf("while listing: %d opens, vaults %v, cards %+v", opens, f.asked, cards)
		}
		<-list.Changed
		if got := ids(m.FindLogins(page)); got != "1" {
			t.Fatalf("after listing: %q", got)
		}
	})
}

func TestManagerDisableWhileOpening(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := NewManager(t.Context())
		f := &fakeProvider{}
		release := make(chan struct{})
		m.open = func(string) (Provider, error) {
			<-release
			return f, nil
		}
		m.Start()
		m.Use(Settings{Provider: "fake"})
		synctest.Wait()
		changed := m.SearchLogins("").Changed
		m.Use(Settings{})
		<-changed
		close(release)
		synctest.Wait()
		if len(f.asked) != 0 || m.AutofillEnabled(browser.AutofillLogins) {
			t.Fatal("an obsolete provider started listing")
		}
	})
}

// A form can request the list before startup preloading. Changing vaults
// must cancel even a secret the user already picked from the old list.
func TestManagerChangeWhileFetching(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fakeProvider{logins: []Login{login("1", "Mail", "ada", "example.com")}, waitForCancel: true}
		m := NewManager(t.Context())
		m.open = func(string) (Provider, error) { return f, nil }
		m.Use(Settings{Provider: "fake"})
		ready := m.SearchLogins("").Changed
		m.Start()
		<-ready
		if len(f.asked) != 1 {
			t.Fatalf("listed %d times", len(f.asked))
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			if got, err := m.LoginSecret(t.Context(), "1", browser.LoginPassword); err == nil || got != "" {
				t.Error("returned a secret from the previous vault")
			}
		}()
		synctest.Wait()
		m.Use(Settings{Provider: "fake", Vaults: []string{"other"}})
		synctest.Wait()
		select {
		case <-done:
		default:
			t.Fatal("fetch still running")
		}
	})
}

func TestManager(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fakeProvider{logins: []Login{
			login("2", "Shop", "ada", "https://shop.example.com", "https://old.example.net"),
			login("1", "Mail", "ada", "https://example.com"),
			login("3", "Attic", "bob"),
		}}
		m := NewManager(t.Context())
		m.open = func(string) (Provider, error) { return f, nil }
		m.Start()
		page, _ := url.Parse("https://example.com/in")
		if m.AutofillEnabled(browser.AutofillLogins) || ids(m.FindLogins(page)) != "" || len(f.asked) != 0 {
			t.Fatal("not off to begin with")
		}
		m.Use(Settings{Provider: "fake", Vaults: []string{"v"}})
		if l := m.FindLogins(page); !m.AutofillEnabled(browser.AutofillLogins) || l.Status != "Loading logins…" || l.Changed == nil {
			t.Fatalf("while loading: %+v", l)
		} else {
			<-l.Changed
		}
		l := m.FindLogins(page)
		if ids(l) != "1 2" || l.Status != "" || l.Changed != nil || l.Items[0].Site != "example.com" {
			t.Fatalf("loaded: %+v", l)
		}
		for text, want := range map[string]string{"": "3 1 2", "ada": "1 2", "ada sh": "2", "example.net": "2", "a": "3 1 2", "zz": ""} {
			if got := ids(m.SearchLogins(text)); got != want {
				t.Errorf("search %q: got %q, want %q", text, got, want)
			}
		}
		if v, err := m.LoginSecret(t.Context(), "1", browser.LoginPassword); v != "pw-1" || err != nil {
			t.Errorf("secret: %q, %v", v, err)
		}
		if _, err := m.LoginSecret(t.Context(), "nope", browser.LoginPassword); err == nil {
			t.Error("fetched a login it does not list")
		}

		// the same settings load nothing, and neither do questions for a while
		m.Use(Settings{Provider: "fake", Vaults: []string{"v"}})
		m.FindLogins(page)
		time.Sleep(time.Minute)
		if l := m.FindLogins(page); l.Changed != nil || len(f.asked) != 1 {
			t.Fatalf("asked again: %v", f.asked)
		}
		// a site without a login: it may be a new one
		other, _ := url.Parse("https://new.example.org/")
		f.set(append(f.logins, login("4", "New", "ada", "new.example.org")), nil)
		<-m.FindLogins(other).Changed
		if got := ids(m.FindLogins(other)); got != "4" {
			t.Errorf("new: got %q", got)
		}
		// an old list shows until there is another
		time.Sleep(time.Hour)
		if l := m.FindLogins(page); ids(l) != "1 2" || l.Status != "" || l.Changed == nil {
			t.Errorf("old list: %+v", l)
		}
		time.Sleep(time.Minute)

		// a failure keeps the list, being locked does not
		f.set(nil, errors.New("offline"))
		time.Sleep(time.Hour)
		<-m.FindLogins(page).Changed
		if l := m.FindLogins(page); ids(l) != "1 2" || l.Status != "offline" || l.Changed != nil {
			t.Errorf("offline: %+v", l)
		}
		f.set(nil, &userError{"unlock it", ErrLocked})
		time.Sleep(time.Minute)
		<-m.FindLogins(page).Changed
		if l := m.FindLogins(page); ids(l) != "" || l.Status != "unlock it" || ids(m.SearchLogins("")) != "" {
			t.Errorf("locked: %+v", l)
		}
		f.set([]Login{login("1", "Mail", "ada", "https://example.com")}, nil)
		time.Sleep(3 * time.Second)
		<-m.FindLogins(page).Changed
		if got := ids(m.FindLogins(page)); got != "1" {
			t.Errorf("unlocked: got %q", got)
		}
		f.secret = &userError{"locked again", ErrLocked}
		if _, err := m.LoginSecret(t.Context(), "1", browser.LoginPassword); err == nil || err.Error() != "locked again" {
			t.Errorf("secret while locked: %v", err)
		}
		if l := m.FindLogins(page); ids(l) != "" || l.Status != "locked again" {
			t.Errorf("after it: %+v", l)
		}

		// other vaults end the load that runs
		time.Sleep(time.Minute)
		changed := m.FindLogins(page).Changed
		m.Use(Settings{Provider: "fake"})
		<-changed
		<-m.FindLogins(page).Changed
		if got := ids(m.FindLogins(page)); got != "1" {
			t.Errorf("other vaults: got %q", got)
		}
		m.Use(Settings{})
		if m.AutofillEnabled(browser.AutofillLogins) || ids(m.SearchLogins("")) != "" {
			t.Error("still on")
		}
	})
}

func TestManagerKinds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fakeProvider{}
		m := NewManager(t.Context())
		m.open = func(string) (Provider, error) { return f, nil }
		m.Start()
		listed := func() string {
			synctest.Wait()
			f.mu.Lock()
			defer f.mu.Unlock()
			slices.Sort(f.rest)
			out := strings.Join(f.rest, " ")
			f.rest = nil
			return out
		}
		m.Use(Settings{Provider: "fake", Cards: true})
		if l := m.Cards(); !m.AutofillEnabled(browser.AutofillCards) || m.AutofillEnabled(browser.AutofillAddresses) || l.Status != "Loading cards…" {
			t.Errorf("while loading: %+v", l)
		}
		time.Sleep(5 * time.Second)
		if l := m.Cards(); len(l.Items) != 2 || l.Items[0].ID != "c1" || l.Status != "" || l.Changed != nil {
			t.Errorf("cards: %+v", l)
		}
		if l := m.Addresses(); len(l.Items) != 0 || l.Status != "" || listed() != "cards" {
			t.Errorf("addresses that are off: %+v", l)
		}
		if x, err := m.Card(t.Context(), "c1"); x.Number != "4242" || err != nil {
			t.Errorf("card: %+v, %v", x, err)
		}
		if _, err := m.Address(t.Context(), "a1"); err == nil {
			t.Error("fetched an address that is off")
		}

		// another kind is listed at once, and the others are not again
		m.Use(Settings{Provider: "fake", Cards: true, Addresses: true})
		time.Sleep(2 * time.Second)
		if l := m.Addresses(); len(l.Items) != 1 || listed() != "addresses" {
			t.Errorf("addresses: %+v", l)
		}
		if x, err := m.Address(t.Context(), "a1"); x.City != "Zürich" || err != nil {
			t.Errorf("address: %+v, %v", x, err)
		}
		m.Use(Settings{Provider: "fake", Addresses: true})
		if l := m.Cards(); len(l.Items) != 0 || m.AutofillEnabled(browser.AutofillCards) {
			t.Errorf("cards that are off: %+v", l)
		}

		// one that is locked forgets everything; it all comes back with the logins
		m.Use(Settings{Provider: "fake", Cards: true, Addresses: true})
		time.Sleep(2 * time.Second)
		listed()
		f.secret = &userError{"locked", ErrLocked}
		if _, err := m.Card(t.Context(), "c1"); err == nil {
			t.Error("no error")
		}
		if c, a := m.Cards(), m.Addresses(); len(c.Items)+len(a.Items) != 0 || c.Status != "locked" || a.Status != "locked" {
			t.Errorf("locked: %+v, %+v", c, a)
		}
		time.Sleep(3 * time.Second)
		page, _ := url.Parse("https://example.com/")
		<-m.FindLogins(page).Changed
		time.Sleep(2 * time.Second)
		if c, a := m.Cards(), m.Addresses(); len(c.Items) != 2 || len(a.Items) != 1 || c.Status != "" || listed() != "addresses cards" {
			t.Errorf("unlocked: %+v, %+v", c, a)
		}

		// what fails is not asked for over and over
		f.set(nil, errors.New("offline"))
		m.Use(Settings{Provider: "fake", Vaults: []string{"v"}, Cards: true})
		time.Sleep(time.Hour)
		f.set(nil, nil)
		f.mu.Lock()
		if len(f.rest) > 1 {
			t.Errorf("asked for %q", f.rest)
		}
		f.mu.Unlock()
	})
}
