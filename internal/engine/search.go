package engine

import (
	"strings"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/internal/providers/search"
)

// Searcher chooses where a tab searches: a View that is one is asked at each
// search, from any goroutine. Other tabs use the default provider.
type Searcher interface {
	SearchProvider() search.Provider
}

func (t *Tab) searchProvider() search.Provider {
	if s, ok := t.view.(Searcher); ok {
		return s.SearchProvider()
	}
	return search.Default()
}

// startPage is the URL of the start page, which the tab shows as its own.
func (t *Tab) startPage() string {
	p := t.searchProvider()
	u := dataURL(strings.NewReplacer("{{action}}", p.Page, "{{search}}", p.Name).Replace(startPageHTML))
	t.mu.Lock()
	t.shown[u] = tabPage{}
	t.mu.Unlock()
	return u
}

// SearchProviderChanged updates an open start page in place. Reloading it
// would lose a query the user has begun to type.
func (t *Tab) SearchProviderChanged() {
	if t.Location().URL == "" {
		t.post(func() {
			t.do(func(c *browser.Context) {
				if page, ok := t.ownPage(c); ok && page.url == "" {
					t.updateSearchForm(c)
				}
			})
		})
	}
}

func (t *Tab) updateSearchForm(c *browser.Context) {
	form, _ := c.QuerySelector(c.Document(), "form")
	if form == nil {
		return
	}
	field, _ := c.QuerySelector(form, "input[name=q]")
	if field == nil {
		return
	}
	p := t.searchProvider()
	_ = c.SetAttribute(form, "action", p.Page)
	_ = c.SetAttribute(field, "placeholder", "Search "+p.Name)
	_ = c.SetAttribute(field, "aria-label", "Search "+p.Name)
}
