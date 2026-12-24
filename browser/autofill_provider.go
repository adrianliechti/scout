package browser

import (
	"context"
	"net/url"
)

// Login is a saved login that an AutofillProvider offers, without its
// secrets.
type Login struct {
	ID       string // names it to the provider
	Title    string
	Username string
	Email    string // another name to sign in with, where Username is not an address
	Site     string // the host it is saved for
	Vault    string // where the password manager keeps it

	Password, Code bool // it has a password, one-time codes
}

// LoginSecret is what of a login an AutofillProvider fetches on its own.
type LoginSecret int

const (
	LoginPassword LoginSecret = iota
	LoginCode                 // the current one-time code
)

// Card is a saved payment card that an AutofillProvider offers.
type Card struct {
	ID          string
	Title       string
	Brand       string // Visa
	Last4       string // the end of its number
	Month, Year int    // of its expiry, 0 if not known
	Vault       string
}

// CardDetails is what fills in a form with a card.
type CardDetails struct {
	Holder      string
	Number      string // digits only
	Code        string // on its back
	Month, Year int
}

// Address is a person with an address that an AutofillProvider offers.
type Address struct {
	ID      string
	Title   string
	Summary string // tells it from others: a name, a street
	Vault   string
}

// AddressDetails is what fills in a form with an address.
type AddressDetails struct {
	Name, First, Middle, Last string // Name is the full name
	Organization              string
	Street, Extra             string // with the house number; the floor
	PostalCode, City, State   string
	Country                   string // a name in any language, or its code
	Phone, Email              string
}

// Saved is what an AutofillProvider has of a kind.
type Saved[T any] struct {
	Items []T // the best first
	// Status tells the user what is wrong, or that the items are loading.
	Status string
	// Changed is closed once asking again may give another answer (nil: the
	// list is complete).
	Changed <-chan struct{}
}

// AutofillKind is a kind of what an AutofillProvider has.
type AutofillKind int

const (
	AutofillLogins AutofillKind = iota
	AutofillCards
	AutofillAddresses
)

// AutofillProvider has what the user's password manager keeps, for the forms
// of pages a person uses (Page.ShowPopups). Pages see nothing of it until
// the user picks an item. The methods without a context are called on a
// page's event loop: they answer from memory. Those with one fetch what an
// item holds, on goroutines of their own; their errors are for the user to
// read.
type AutofillProvider interface {
	// AutofillEnabled reports whether fields offer items of a kind.
	AutofillEnabled(kind AutofillKind) bool

	// FindLogins returns the logins for the page at an http(s) URL.
	FindLogins(page *url.URL) Saved[Login]
	// SearchLogins returns the logins of any site that match a text.
	SearchLogins(text string) Saved[Login]
	LoginSecret(ctx context.Context, id string, secret LoginSecret) (string, error)

	Cards() Saved[Card]
	Card(ctx context.Context, id string) (CardDetails, error)

	Addresses() Saved[Address]
	Address(ctx context.Context, id string) (AddressDetails, error)
}
