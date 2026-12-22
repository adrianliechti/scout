package browser

import (
	"flag"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/internal/consent"
)

// Optional paths after -args are local ABP subscriptions and the GitHub
// source archive. No downloads or requests to real websites in benchmarks.
func BenchmarkContentBlocker(b *testing.B) {
	var text []string
	var styles *ContentStyles
	for _, path := range flag.Args() {
		data, err := os.ReadFile(path)
		if err != nil {
			b.Fatal(err)
		}
		if strings.HasSuffix(path, ".zip") {
			r, err := consent.Parse(data)
			if err != nil {
				b.Fatal(err)
			}
			text = append(text, r.Filters)
			styles = &ContentStyles{CSS: r.CSS, Match: r.Match}
		} else {
			text = append(text, string(data))
		}
	}
	disabled, enabled := new(ContentBlocker), new(ContentBlocker)
	if len(text) == 0 {
		text = []string{"||ads.test^\n##.ads\nnews.test##aside.ad"}
	}
	b.Run("BuildIndex", func(b *testing.B) {
		for b.Loop() {
			enabled.SetFilters(text, styles)
		}
	})
	enabled.SetFilters(text, styles)
	doc := mustParse("https://news.test/story")
	other := mustParse("https://www.youtube.com/watch?v=123")
	script := mustParse("https://cdn.example.org/static/app/js/engine-7.29.3.bundle.js")
	advert := mustParse("https://pagead2.googlesyndication.com/pagead/js/adsbygoogle.js")
	req := &resourceRequest{typ: "Script", initiator: doc}
	for _, which := range []struct {
		name   string
		filter *ContentBlocker
	}{{"Off", disabled}, {"On", enabled}} {
		b.Run(which.name+"/Script", func(b *testing.B) {
			for b.Loop() {
				which.filter.blocks(req, script)
			}
		})
		b.Run(which.name+"/Ad", func(b *testing.B) {
			for b.Loop() {
				which.filter.blocks(req, advert)
			}
		})
		b.Run(which.name+"/Styles", func(b *testing.B) {
			for b.Loop() {
				var st cssState
				which.filter.styles(&st, doc)
			}
		})
		b.Run(which.name+"/SiteStyles", func(b *testing.B) {
			for b.Loop() {
				var st cssState
				which.filter.styles(&st, other)
			}
		})
	}
	// Load, parse and resolve styles on an otherwise identical article.
	body := []byte("<!doctype html><main>" + strings.Repeat(`<article class="entry"><a href="/story">Headline</a><p>Summary</p><button>Share</button></article>`, 250) + "</main>")
	site := siteFunc(func(r *http.Request) *http.Response { return siteResponse(r, 200, "text/html", body) })
	for _, which := range []struct {
		name   string
		filter *ContentBlocker
	}{{"None", nil}, {"Off", disabled}, {"On", enabled}} {
		b.Run(which.name+"/Article", func(b *testing.B) {
			browser := New(Options{Transport: site, ContentBlocker: which.filter})
			defer browser.Close()
			p := browser.NewPage()
			for b.Loop() {
				if err := p.Navigate(b.Context(), doc.String()); err != nil {
					b.Fatal(err)
				}
				if err := p.Do(func(c *Context) { c.InnerText(c.doc) }); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkCookiePrompt(b *testing.B) {
	root := &html.Node{Type: html.DocumentNode}
	for i := range 1000 {
		tag := "div"
		if i%20 == 0 {
			tag = "button"
		}
		n := &html.Node{Type: html.ElementNode, Data: tag}
		n.AppendChild(&html.Node{Type: html.TextNode, Data: "Read more"})
		root.AppendChild(n)
	}
	c := &Context{docState: &docState{doc: root, cookiePrompt: new(cookiePrompt)}}
	b.Run("Scan1000Elements", func(b *testing.B) {
		for b.Loop() {
			c.cookiePrompt.work = append(c.cookiePrompt.work, cookieWork{node: root, subtree: true})
			for len(c.cookiePrompt.work) > 0 {
				c.cookieBatch()
			}
		}
	})
	b.Run("CheckOneChange", func(b *testing.B) {
		for b.Loop() {
			c.cookiePrompt.work = append(c.cookiePrompt.work, cookieWork{node: root.LastChild})
			c.cookieBatch()
		}
	})
}
