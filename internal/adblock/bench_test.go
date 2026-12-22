package adblock

import (
	"flag"
	"os"
	"strings"
	"testing"
)

// Measure the actual subscriptions without downloading anything in tests.
// go test ./internal/adblock -bench=. -benchmem -args /path/to/filters/*.txt
func BenchmarkLists(b *testing.B) {
	var lists []string
	for _, path := range flag.Args() {
		data, err := os.ReadFile(path)
		if err != nil {
			b.Fatal(err)
		}
		lists = append(lists, string(data))
	}
	if len(lists) == 0 {
		b.Skip("pass filter list paths after -args")
	}
	b.Run("Parse", func(b *testing.B) {
		for b.Loop() {
			Parse(lists...)
		}
	})
	rules := Parse(lists...)
	doc := address("https://news.example/story")
	for _, c := range []struct {
		name, url string
		kind      Resource
	}{
		{"Stylesheet", "https://news.example/assets/styles/master-v.1.23.4.css", Stylesheet},
		{"Image", "https://img.news.example/assets/static/image/123456768.jpg?w=240&h=240&crop=1&source=123456", Image},
		{"Script", "https://cdn.example.org/static/app/js/engine-7.29.3.bundle.js", Script},
		{"Ad", "https://pagead2.googlesyndication.com/pagead/js/adsbygoogle.js", Script},
		{"Tracker", "https://www.google-analytics.com/analytics.js", Script},
		{"LongURL", "https://cdn.example.net/content/?" + strings.Repeat("image/", 350), Image},
	} {
		b.Run(c.name, func(b *testing.B) {
			u := address(c.url)
			for b.Loop() {
				rules.Blocks(u, doc, c.kind)
			}
		})
	}
	b.Run("Elements", func(b *testing.B) {
		for b.Loop() {
			rules.Elements(doc)
		}
	})
}
