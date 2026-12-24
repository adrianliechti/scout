package passwords

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/adrianliechti/scout/browser"
)

type fakeProvider struct {
	mu     sync.Mutex
	logins []Login
	err    error
	secret error
	asked  [][]string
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

func (f *fakeProvider) Secret(_ context.Context, id string, _ browser.LoginSecret) (string, error) {
	return "pw-" + id, f.secret
}

func login(id, title, username string, urls ...string) Login {
	l := Login{Login: browser.Login{ID: id, Title: title, Username: username}}
	for _, u := range urls {
		l.Rules = append(l.Rules, Rule{URL: u})
	}
	return l
}

func ids(l browser.LoginList) string {
	var out []string
	for _, x := range l.Logins {
		out = append(out, x.ID)
	}
	return strings.Join(out, " ")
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
		page, _ := url.Parse("https://example.com/in")
		if m.LoginsEnabled() || ids(m.FindLogins(page)) != "" || len(f.asked) != 0 {
			t.Fatal("not off to begin with")
		}
		m.Use("fake", []string{"v"})
		if l := m.FindLogins(page); !m.LoginsEnabled() || l.Status != "Loading logins…" || l.Changed == nil {
			t.Fatalf("while loading: %+v", l)
		} else {
			<-l.Changed
		}
		l := m.FindLogins(page)
		if ids(l) != "1 2" || l.Status != "" || l.Changed != nil || l.Logins[0].Site != "example.com" {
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
		m.Use("fake", []string{"v"})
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
		m.Use("fake", nil)
		<-changed
		<-m.FindLogins(page).Changed
		if got := ids(m.FindLogins(page)); got != "1" {
			t.Errorf("other vaults: got %q", got)
		}
		m.Use("", nil)
		if m.LoginsEnabled() || ids(m.SearchLogins("")) != "" {
			t.Error("still on")
		}
	})
}
