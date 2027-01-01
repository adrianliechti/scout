package passwords

import (
	"context"
	"errors"
	"slices"

	"github.com/adrianliechti/scout/browser"
)

// Passkey is the part of a saved credential needed to offer it. Login URL
// matching (wildcards, path rules, etc.) never applies to passkeys.
type Passkey struct {
	Username, Vault string
	login, rp, id   string
}

func (k Passkey) matches(r browser.PasskeyRequest) bool {
	return k.rp == r.RPID && (len(r.IDs) == 0 || slices.ContainsFunc(r.IDs, func(id []byte) bool { return string(id) == k.id }))
}

// ErrNoPasskey means that none of the selected vaults has a match.
var ErrNoPasskey = errors.New("no matching passkey")

// PasskeyChoice is the account approved in the browser's own UI. Verified
// requires a successful identity check for this specific challenge.
type PasskeyChoice struct {
	Index    int
	Verified bool
}

type passkeyProvider interface {
	assertPasskey(context.Context, Passkey, browser.PasskeyRequest, bool) (browser.PasskeyCredential, error)
}

func (m *Manager) PasskeysEnabled() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.provider != nil && m.set.Passkeys
}

// Called with m.mu.
func (m *Manager) matchingPasskeys(r browser.PasskeyRequest) (keys []Passkey) {
	for _, e := range m.logins.items {
		for _, k := range e.Passkeys {
			if k.matches(r) {
				keys = append(keys, k)
			}
		}
	}
	return
}

// UsePasskey asks the user to choose a matching login and, if required,
// authenticate locally for this request. Only then may the provider read
// the selected credential to sign. A change of vaults revokes the choice.
func (m *Manager) UsePasskey(ctx context.Context, r browser.PasskeyRequest, choose func(context.Context, []Passkey) (PasskeyChoice, error)) (browser.PasskeyCredential, error) {
	var none browser.PasskeyCredential
	m.mu.Lock()
	src := m.provider
	if src == nil || !m.set.Passkeys {
		m.mu.Unlock()
		return none, ErrNoPasskey
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(src.ctx, cancel)()
	// Reuse the login index. If there is no match, wait for a refresh
	// already in progress or one started because the index is stale.
	keys := m.matchingPasskeys(r)
	age := staleAfter
	if len(keys) == 0 {
		age = missingAfter
	}
	saved := list(m, &m.logins, keys, age)
	m.mu.Unlock()
	if saved.Changed != nil && len(keys) == 0 {
		select {
		case <-saved.Changed:
			m.mu.Lock()
			if m.provider == src {
				keys = m.matchingPasskeys(r)
			}
			m.mu.Unlock()
		case <-ctx.Done():
			return none, ctx.Err()
		}
	}
	if err := ctx.Err(); err != nil {
		return none, err
	}
	if src.ctx.Err() != nil {
		return none, context.Canceled
	}
	if len(keys) == 0 {
		return none, ErrNoPasskey
	}
	choice, err := choose(ctx, keys)
	if err != nil {
		return none, err
	}
	if choice.Index < 0 || choice.Index >= len(keys) || ctx.Err() != nil || src.ctx.Err() != nil ||
		r.Verification == "required" && !choice.Verified {
		return none, context.Canceled
	}
	k := keys[choice.Index]
	result, err := fetch(ctx, m, "passkey", &m.logins, func(e entry) bool {
		return m.provider == src && e.ID == k.login && slices.Contains(e.Passkeys, k)
	}, func(ctx context.Context, p Provider) (browser.PasskeyCredential, error) {
		provider, ok := p.(passkeyProvider)
		if !ok {
			return none, ErrNoPasskey
		}
		return provider.assertPasskey(ctx, k, r, choice.Verified)
	})
	if ctx.Err() != nil || src.ctx.Err() != nil {
		return none, context.Canceled
	}
	return result, err
}
