// Package passwords offers the logins of the user's password manager in
// sign-in forms. It asks the password manager's own command-line tool, and
// keeps only what it takes to list the logins: a password or a one-time code
// is fetched when the user goes for it.
package passwords

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/adrianliechti/scout/browser"
)

// Vault is a collection of logins in a password manager.
type Vault struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Login is a login as the index has it. Its Site is filled in from the rules.
type Login struct {
	browser.Login
	Rules []Rule
}

// Provider is a password manager. Its errors are for the user to read.
type Provider interface {
	// Vaults lists the vaults the user has access to.
	Vaults(ctx context.Context) ([]Vault, error)
	// Logins lists the logins of some vaults, of all for none. What it could
	// read comes with the error about the rest.
	Logins(ctx context.Context, vaults []string) ([]Login, error)
	// Secret fetches the password or the one-time code of a login.
	Secret(ctx context.Context, id string, secret browser.LoginSecret) (string, error)
}

// ErrLocked is wrapped by the errors of a password manager that is locked or
// signed out: its logins are not shown any more.
var ErrLocked = errors.New("locked")

// userError is an error in words for the user.
type userError struct {
	text string
	is   error
}

func (e *userError) Error() string { return e.text }
func (e *userError) Unwrap() error { return e.is }

// Open returns the password manager of a name in the settings.
func Open(name string) (Provider, error) {
	if name == "proton" {
		return &proton{run: runPassCLI}, nil
	}
	return nil, fmt.Errorf("unknown password manager %q", name)
}

const (
	// The index is read again when a form asks for it and it is this old,
	// or when it has nothing for a site: the login may be a new one.
	staleAfter   = 5 * time.Minute
	missingAfter = 20 * time.Second
	// Asking again after a failure soon notices that the user unlocked it.
	retryAfter = 2 * time.Second

	loadTimeout   = 2 * time.Minute
	secretTimeout = 45 * time.Second
	searchLimit   = 100
)

// Manager is the LoginProvider of all windows. It has the logins of the
// password manager chosen in the settings, if any, in memory.
type Manager struct {
	ctx  context.Context
	open func(string) (Provider, error)

	mu       sync.Mutex
	name     string
	vaults   []string
	provider Provider // nil: off
	stop     context.CancelFunc
	logins   []entry
	loaded   time.Time // zero: never
	failed   time.Time
	status   string
	loading  chan struct{} // closed when the load that runs is done
}

type entry struct {
	Login
	match []matcher
	text  string // what a search looks in
}

var _ browser.LoginProvider = (*Manager)(nil)

// NewManager returns a manager that is off. It ends with ctx.
func NewManager(ctx context.Context) *Manager { return &Manager{ctx: ctx, open: Open} }

// Use switches to a password manager ("" for none) and the vaults to
// offer logins from (none for all), and starts to list them.
func (m *Manager) Use(name string, vaults []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if name == m.name && slices.Equal(vaults, m.vaults) {
		return
	}
	if m.stop != nil {
		m.stop()
	}
	if m.loading != nil {
		close(m.loading)
	}
	m.name, m.vaults = name, slices.Clone(vaults)
	m.provider, m.stop, m.loading, m.logins = nil, nil, nil, nil
	m.loaded, m.failed, m.status = time.Time{}, time.Time{}, ""
	if name == "" {
		return
	}
	p, err := m.open(name)
	if err != nil {
		return
	}
	m.provider = p
	m.load()
}

// load reads the logins in the background, one at a time. Called with mu.
func (m *Manager) load() {
	if m.loading != nil || m.ctx.Err() != nil {
		return
	}
	ctx, cancel := context.WithTimeout(m.ctx, loadTimeout)
	done := make(chan struct{})
	m.stop, m.loading = cancel, done
	p, vaults := m.provider, m.vaults
	go func() {
		defer cancel()
		logins, err := p.Logins(ctx, vaults)
		entries := index(logins)
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.loading != done { // (other settings)
			return
		}
		m.stop, m.loading, m.status = nil, nil, ""
		if err != nil {
			m.status, m.failed = err.Error(), time.Now()
		}
		if err == nil || len(entries) > 0 || errors.Is(err, ErrLocked) {
			m.logins = entries
		}
		if err == nil || len(entries) > 0 {
			m.loaded = time.Now()
		}
		close(done)
	}()
}

func index(logins []Login) []entry {
	out := make([]entry, 0, len(logins))
	for _, l := range logins {
		e := entry{Login: l, match: matchers(l.Rules)}
		for i := range e.match {
			if u := e.match[i].url; u != nil && e.match[i].mode != Never {
				e.Site = u.Host
				break
			}
		}
		e.text = strings.ToLower(l.Title + "\n" + l.Username + "\n" + l.Email + "\n" + e.Site)
		for _, r := range l.Rules {
			e.text += "\n" + strings.ToLower(r.URL)
		}
		out = append(out, e)
	}
	slices.SortStableFunc(out, func(a, b entry) int {
		return cmp.Or(cmp.Compare(strings.ToLower(a.Title), strings.ToLower(b.Title)), cmp.Compare(a.Username, b.Username))
	})
	return out
}

// LoginsEnabled implements browser.LoginProvider.
func (m *Manager) LoginsEnabled() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.provider != nil
}

// list answers with some of the logins, and reads them again if they are
// older than an age. Called with mu.
func (m *Manager) list(logins []browser.Login, age time.Duration) browser.LoginList {
	if m.provider == nil {
		return browser.LoginList{}
	}
	if time.Since(m.loaded) > age && time.Since(m.failed) > retryAfter {
		m.load()
	}
	out := browser.LoginList{Logins: logins, Status: m.status}
	if m.loading != nil {
		if out.Changed = m.loading; m.loaded.IsZero() {
			out.Status = "Loading logins…"
		}
	}
	return out
}

// FindLogins implements browser.LoginProvider.
func (m *Manager) FindLogins(page *url.URL) browser.LoginList {
	m.mu.Lock()
	defer m.mu.Unlock()
	type hit struct {
		browser.Login
		score int
	}
	var hits []hit
	for i := range m.logins {
		if s := match(m.logins[i].match, page); s > 0 {
			hits = append(hits, hit{m.logins[i].Login.Login, s})
		}
	}
	slices.SortStableFunc(hits, func(a, b hit) int { return b.score - a.score })
	logins := make([]browser.Login, len(hits))
	for i, h := range hits {
		logins[i] = h.Login
	}
	if len(logins) == 0 {
		return m.list(nil, missingAfter)
	}
	return m.list(logins, staleAfter)
}

// SearchLogins implements browser.LoginProvider: every word is somewhere in
// a login's title, names or addresses. Titles that start with the text come
// first.
func (m *Manager) SearchLogins(text string) browser.LoginList {
	text = strings.ToLower(strings.TrimSpace(text))
	words := strings.Fields(text)
	m.mu.Lock()
	defer m.mu.Unlock()
	var first, rest []browser.Login
next:
	for i := range m.logins {
		e := &m.logins[i]
		for _, w := range words {
			if !strings.Contains(e.text, w) {
				continue next
			}
		}
		if strings.HasPrefix(e.text, text) {
			first = append(first, e.Login.Login)
		} else {
			rest = append(rest, e.Login.Login)
		}
	}
	all := append(first, rest...)
	return m.list(all[:min(len(all), searchLimit)], staleAfter)
}

// LoginSecret implements browser.LoginProvider.
func (m *Manager) LoginSecret(ctx context.Context, id string, secret browser.LoginSecret) (string, error) {
	m.mu.Lock()
	p := m.provider
	known := slices.ContainsFunc(m.logins, func(e entry) bool { return e.ID == id })
	m.mu.Unlock()
	if p == nil || !known {
		return "", errors.New("This login is no longer available.")
	}
	ctx, cancel := context.WithTimeout(ctx, secretTimeout)
	defer cancel()
	defer context.AfterFunc(m.ctx, cancel)()
	v, err := p.Secret(ctx, id, secret)
	if errors.Is(err, ErrLocked) {
		m.mu.Lock()
		if m.provider == p {
			m.logins, m.loaded, m.failed, m.status = nil, time.Time{}, time.Now(), err.Error()
		}
		m.mu.Unlock()
	}
	return v, err
}
