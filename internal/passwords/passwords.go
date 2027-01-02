// Package passwords offers logins, passkeys, payment cards and addresses
// from the user's password manager. It asks the manager's command-line
// tool and keeps only what it takes to list the items.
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

// Vault is a collection of items in a password manager.
type Vault struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Login is a login as the index has it. Its Site is filled in from the rules.
type Login struct {
	browser.Login
	Rules    []Rule
	Passkeys []Passkey
}

// Provider is a password manager. Its errors are for the user to read. The
// methods that list items take the vaults to list, none for all: what they
// could read comes with the error about the rest.
type Provider interface {
	// Vaults lists the vaults the user has access to.
	Vaults(ctx context.Context) ([]Vault, error)

	Logins(ctx context.Context, vaults []string) ([]Login, error)
	// Secret fetches the password or the one-time code of a login.
	Secret(ctx context.Context, id string, secret browser.LoginSecret) (string, error)

	Cards(ctx context.Context, vaults []string) ([]browser.Card, error)
	Card(ctx context.Context, id string) (browser.CardDetails, error)

	Addresses(ctx context.Context, vaults []string) ([]browser.Address, error)
	Address(ctx context.Context, id string) (browser.AddressDetails, error)
}

// ErrLocked is wrapped by the errors of a password manager that is locked or
// signed out: its items are not shown any more.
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
		return newProton(runPassCLI), nil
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
)

// Settings says what a Manager offers.
type Settings struct {
	Provider                   string   // the password manager's name, "" for none
	Vaults                     []string // the IDs of those to use, none for all
	Passkeys, Cards, Addresses bool     // besides logins
}

// Manager is the AutofillProvider of all windows. It has the items of the
// password manager chosen in the settings, if any, in memory.
type Manager struct {
	ctx  context.Context
	open func(string) (Provider, error)

	mu        sync.Mutex
	set       Settings
	started   bool
	provider  *source // nil: off
	logins    shelf[entry]
	cards     shelf[browser.Card]
	addresses shelf[browser.Address]
}

// The lists share one provider, opened by the first background reader.
// A change of provider or vaults creates a new source.
type source struct {
	ctx  context.Context
	stop context.CancelFunc
	open func() (Provider, error)
}

func (s *source) get(ctx context.Context) (Provider, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p, err := s.open()
	if err != nil {
		return nil, err
	}
	return p, ctx.Err() // the settings may have changed while opening
}

// shelf has the items of a kind.
type shelf[T any] struct {
	name    string
	read    func(context.Context, Provider, []string) ([]T, error)
	stop    context.CancelFunc
	items   []T
	loaded  time.Time // zero: never
	failed  time.Time
	status  string
	loading chan struct{} // closed when the load that runs is done
}

type entry struct {
	Login
	match []matcher
	text  string // what a search looks in
}

var _ browser.AutofillProvider = (*Manager)(nil)

// NewManager returns a manager that is off. It ends with ctx.
func NewManager(ctx context.Context) *Manager {
	return &Manager{ctx: ctx, open: Open,
		logins: shelf[entry]{name: "logins"},
		cards: shelf[browser.Card]{name: "cards", read: func(ctx context.Context, p Provider, vaults []string) ([]browser.Card, error) {
			cards, err := p.Cards(ctx, vaults)
			sortByTitle(cards, func(x browser.Card) (string, string) { return x.Title, x.Last4 })
			return cards, err
		}},
		addresses: shelf[browser.Address]{name: "addresses", read: func(ctx context.Context, p Provider, vaults []string) ([]browser.Address, error) {
			addresses, err := p.Addresses(ctx, vaults)
			sortByTitle(addresses, func(x browser.Address) (string, string) { return x.Title, x.Summary })
			return addresses, err
		}},
	}
}

// Start preloads the lists after the window has shown its first frame.
// An earlier request from a form can start a load on its own.
func (m *Manager) Start() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.started {
		return
	}
	m.started = true
	if m.provider != nil && m.logins.loaded.IsZero() && m.logins.failed.IsZero() {
		m.logins.load(m)
	}
}

// Use changes the settings immediately. After Start it also preloads any
// new lists. Neither preparing the provider nor reading it holds the lock.
func (m *Manager) Use(set Settings) {
	m.mu.Lock()
	defer m.mu.Unlock()
	old := m.set
	set.Vaults = slices.Clone(set.Vaults)
	m.set = set
	if set.Provider != old.Provider || set.Passkeys != old.Passkeys || !slices.Equal(set.Vaults, old.Vaults) {
		if m.provider != nil {
			m.provider.stop()
			m.provider = nil
		}
		m.logins.clear("")
		m.cards.clear("")
		m.addresses.clear("")
		if set.Provider != "" {
			m.logins.read = func(ctx context.Context, p Provider, vaults []string) ([]entry, error) {
				logins, err := p.Logins(ctx, vaults)
				return index(logins, set.Passkeys), err
			}
			ctx, stop := context.WithCancel(m.ctx)
			open, name := m.open, set.Provider
			m.provider = &source{ctx: ctx, stop: stop, open: sync.OnceValues(func() (Provider, error) { return open(name) })}
			if m.started {
				m.logins.load(m)
			}
		}
		return
	}
	if !set.Cards {
		m.cards.clear("")
	}
	if !set.Addresses {
		m.addresses.clear("")
	}
	m.loadRest()
}

// loadRest lists the kinds that were not yet, once the logins are there: a
// sign-in form comes first more often than not. Called with mu.
func (m *Manager) loadRest() {
	if m.provider == nil || m.logins.loaded.IsZero() || m.logins.loading != nil {
		return
	}
	if m.set.Cards && m.cards.loaded.IsZero() {
		m.cards.load(m)
	}
	if m.set.Addresses && m.addresses.loaded.IsZero() {
		m.addresses.load(m)
	}
}

// clear forgets the items, and why they are not there any more. Called with
// the manager's mu.
func (s *shelf[T]) clear(status string) {
	if s.stop != nil {
		s.stop()
	}
	if s.loading != nil {
		close(s.loading)
	}
	*s = shelf[T]{name: s.name, read: s.read, status: status}
	if status != "" {
		s.failed = time.Now()
	}
}

// lock forgets everything of a password manager that is locked. Called with
// mu.
func (m *Manager) lock(err error) {
	m.logins.clear(err.Error())
	m.cards.clear(err.Error())
	m.addresses.clear(err.Error())
}

// load reads the items in the background, one load at a time. Called with
// the manager's mu.
func (s *shelf[T]) load(m *Manager) {
	if s.loading != nil || m.ctx.Err() != nil {
		return
	}
	ctx, cancel := context.WithTimeout(m.provider.ctx, loadTimeout)
	done := make(chan struct{})
	s.stop, s.loading = cancel, done
	src, vaults, read := m.provider, m.set.Vaults, s.read
	go func() {
		defer cancel()
		var items []T
		p, err := src.get(ctx)
		if err == nil {
			items, err = read(ctx, p, vaults)
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		if s.loading != done { // (other settings)
			return
		}
		if errors.Is(err, ErrLocked) {
			m.lock(err) // (which closes done)
			return
		}
		s.stop, s.loading, s.status = nil, nil, ""
		if err != nil {
			s.status, s.failed = err.Error(), time.Now()
		}
		if err == nil || len(items) > 0 {
			s.items, s.loaded = items, time.Now()
		}
		close(done)
		if any(s) == any(&m.logins) {
			m.loadRest()
		}
	}()
}

// list answers with some of the items, and reads them again if they are
// older than an age. Called with mu.
func list[T, V any](m *Manager, s *shelf[T], items []V, age time.Duration) browser.Saved[V] {
	if m.provider == nil {
		return browser.Saved[V]{}
	}
	if time.Since(s.loaded) > age && time.Since(s.failed) > retryAfter {
		s.load(m)
	}
	out := browser.Saved[V]{Items: items, Status: s.status}
	if s.loading != nil {
		if out.Changed = s.loading; s.loaded.IsZero() {
			out.Status = "Loading " + s.name + "…"
		}
	}
	return out
}

func sortByTitle[T any](items []T, key func(T) (title, rest string)) {
	slices.SortStableFunc(items, func(a, b T) int {
		at, ar := key(a)
		bt, br := key(b)
		return cmp.Or(cmp.Compare(strings.ToLower(at), strings.ToLower(bt)), cmp.Compare(ar, br))
	})
}

func index(logins []Login, passkeys bool) []entry {
	out := make([]entry, 0, len(logins))
	for _, l := range logins {
		if !passkeys {
			l.Passkeys = nil
		}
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
	sortByTitle(out, func(e entry) (string, string) { return e.Title, e.Username })
	return out
}

// AutofillEnabled implements browser.AutofillProvider.
func (m *Manager) AutofillEnabled(kind browser.AutofillKind) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	switch kind {
	case browser.AutofillCards:
		return m.provider != nil && m.set.Cards
	case browser.AutofillAddresses:
		return m.provider != nil && m.set.Addresses
	}
	return m.provider != nil
}

// FindLogins implements browser.AutofillProvider.
func (m *Manager) FindLogins(page *url.URL) browser.Saved[browser.Login] {
	m.mu.Lock()
	defer m.mu.Unlock()
	type hit struct {
		browser.Login
		score int
	}
	var hits []hit
	for i := range m.logins.items {
		e := &m.logins.items[i]
		if s := match(e.match, page); s > 0 {
			hits = append(hits, hit{e.Login.Login, s})
		}
	}
	slices.SortStableFunc(hits, func(a, b hit) int { return b.score - a.score })
	logins := make([]browser.Login, len(hits))
	for i, h := range hits {
		logins[i] = h.Login
	}
	if len(logins) == 0 {
		return list[entry, browser.Login](m, &m.logins, nil, missingAfter)
	}
	return list(m, &m.logins, logins, staleAfter)
}

// SearchLogins implements browser.AutofillProvider: every word is somewhere
// in a login's title, names or addresses. Titles that start with the text
// come first.
func (m *Manager) SearchLogins(text string) browser.Saved[browser.Login] {
	text = strings.ToLower(strings.TrimSpace(text))
	words := strings.Fields(text)
	m.mu.Lock()
	defer m.mu.Unlock()
	var first, rest []browser.Login
next:
	for i := range m.logins.items {
		e := &m.logins.items[i]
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
	return list(m, &m.logins, append(first, rest...), staleAfter)
}

// Cards implements browser.AutofillProvider.
func (m *Manager) Cards() browser.Saved[browser.Card] {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.set.Cards {
		return browser.Saved[browser.Card]{}
	}
	return list(m, &m.cards, m.cards.items, staleAfter)
}

// Addresses implements browser.AutofillProvider.
func (m *Manager) Addresses() browser.Saved[browser.Address] {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.set.Addresses {
		return browser.Saved[browser.Address]{}
	}
	return list(m, &m.addresses, m.addresses.items, staleAfter)
}

// LoginSecret implements browser.AutofillProvider.
func (m *Manager) LoginSecret(ctx context.Context, id string, secret browser.LoginSecret) (string, error) {
	return fetch(ctx, m, "login", &m.logins, func(e entry) bool { return e.ID == id },
		func(ctx context.Context, p Provider) (string, error) { return p.Secret(ctx, id, secret) })
}

// Card implements browser.AutofillProvider.
func (m *Manager) Card(ctx context.Context, id string) (browser.CardDetails, error) {
	return fetch(ctx, m, "card", &m.cards, func(x browser.Card) bool { return x.ID == id },
		func(ctx context.Context, p Provider) (browser.CardDetails, error) { return p.Card(ctx, id) })
}

// Address implements browser.AutofillProvider.
func (m *Manager) Address(ctx context.Context, id string) (browser.AddressDetails, error) {
	return fetch(ctx, m, "address", &m.addresses, func(x browser.Address) bool { return x.ID == id },
		func(ctx context.Context, p Provider) (browser.AddressDetails, error) { return p.Address(ctx, id) })
}

// fetch gets what an item on a shelf holds.
func fetch[T, V any](ctx context.Context, m *Manager, what string, s *shelf[T], is func(T) bool, get func(context.Context, Provider) (V, error)) (v V, err error) {
	m.mu.Lock()
	src := m.provider
	known := slices.ContainsFunc(s.items, is)
	m.mu.Unlock()
	if src == nil || !known {
		return v, errors.New("This " + what + " is no longer available.")
	}
	p, err := src.get(ctx) // already open: it supplied the list
	if err != nil {
		return v, err
	}
	ctx, cancel := context.WithTimeout(ctx, secretTimeout)
	defer cancel()
	defer context.AfterFunc(src.ctx, cancel)()
	v, err = get(ctx, p)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.provider != src || !slices.ContainsFunc(s.items, is) {
		var empty V
		return empty, errors.New("This " + what + " is no longer available.")
	}
	if errors.Is(err, ErrLocked) {
		m.lock(err)
	}
	return v, err
}
