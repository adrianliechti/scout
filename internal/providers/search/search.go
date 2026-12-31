// Package search has the providers of web searches, each in a file of its
// own. A new one also goes in All, for the Settings page to offer it.
package search

import "net/url"

// Provider is a search engine: where text goes that is no address, from the
// address bar and the start page.
type Provider struct {
	ID   string `json:"id"` // in the settings
	Name string `json:"name"`
	// Page shows the results for the text in its query parameter q.
	Page string `json:"-"`
}

// All are the providers to choose from. The first is the default.
var All = []Provider{DuckDuckGo, Google}

// Default is the provider for who did not choose one.
func Default() Provider { return All[0] }

// Find returns the provider with an ID.
func Find(id string) (p Provider, ok bool) {
	for _, p := range All {
		if p.ID == id {
			return p, true
		}
	}
	return Provider{}, false
}

// URL is the address of a search for text.
func (p Provider) URL(text string) string {
	return p.Page + "?q=" + url.QueryEscape(text)
}
