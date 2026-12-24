package browser

import (
	"context"
	"net/url"
)

// Login is a saved login that a LoginProvider offers, without its secrets.
type Login struct {
	ID       string // names it to the provider
	Title    string
	Username string
	Email    string // another name to sign in with, where Username is not an address
	Site     string // the host it is saved for
	Vault    string // where the password manager keeps it

	Password, Code bool // it has a password, one-time codes
}

// LoginList is what a LoginProvider has for a page or a search.
type LoginList struct {
	Logins []Login // the best first
	// Status tells the user what is wrong, or that the logins are loading.
	Status string
	// Changed is closed once asking again may give another answer (nil: the
	// list is complete).
	Changed <-chan struct{}
}

// LoginSecret is what of a login a LoginProvider fetches on its own.
type LoginSecret int

const (
	LoginPassword LoginSecret = iota
	LoginCode                 // the current one-time code
)

// LoginProvider has the logins that the user's password manager keeps, for
// the sign-in forms of pages a person uses (Page.ShowPopups). Pages see
// nothing of it until the user picks a login. All but LoginSecret are called
// on a page's event loop: they answer from memory.
type LoginProvider interface {
	// LoginsEnabled reports whether sign-in fields offer logins.
	LoginsEnabled() bool
	// FindLogins returns the logins for the page at an http(s) URL.
	FindLogins(page *url.URL) LoginList
	// SearchLogins returns the logins of any site that match a text.
	SearchLogins(text string) LoginList
	// LoginSecret fetches a secret of a login, on a goroutine of its own.
	// Its errors are for the user to read.
	LoginSecret(ctx context.Context, id string, secret LoginSecret) (string, error)
}
