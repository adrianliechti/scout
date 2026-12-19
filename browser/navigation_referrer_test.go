package browser

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

// Record the headers that reached the transport, including the request net/http
// creates when following a redirect to a different origin.
type referrerSite chan string

func (site referrerSite) RoundTrip(r *http.Request) (*http.Response, error) {
	res := &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/html"}},
		Body: io.NopCloser(strings.NewReader("<title>Test</title>")), Request: r}
	switch r.URL.Path {
	case "/redirect":
		site <- r.Referer()
		res.StatusCode = http.StatusFound
		res.Header.Set("Location", "https://other.test/results")
	case "/results":
		site <- r.Referer()
	}
	return res, nil
}

func TestNavigationReferrer(t *testing.T) {
	const source = "https://source.test/start?q=abc"
	const origin = "https://source.test/"
	const dest = "https://source.test/redirect"
	const embedded = "data:text/html,<title>Home</title>"
	const link = `<a href="` + dest + `">Read</a>`
	for _, tc := range []struct {
		name, from, markup, action, first, next string
	}{
		{"embedded link", embedded, link, "document.links[0].click()", "", ""},
		{"embedded script", embedded, "<body>", `location.assign("` + dest + `")`, "", ""},
		{"embedded frame", embedded, "<body>", `document.body.appendChild(document.createElement("iframe")).src="` + dest + `"`, "", ""},
		{"same then cross origin", source + "#private", link, "document.links[0].click()", source, origin},
		{"link policy", source, `<a href="` + dest + `" referrerpolicy="origin">Read</a>`, "document.links[0].click()", origin, origin},
		{"no referrer", source, `<a href="` + dest + `" rel="external noreferrer">Read</a>`, "document.links[0].click()", "", ""},
		{"form policy", source, `<meta name="referrer" content="no-referrer"><form action="` + dest + `"></form>`, "document.forms[0].requestSubmit()", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			site := make(referrerSite, 4)
			b := New(Options{Transport: site})
			defer b.Close()
			p := b.NewPage()
			if err := p.Navigate(t.Context(), tc.from); err != nil {
				t.Fatal(err)
			}
			if err := p.SetContent(t.Context(), tc.markup); err != nil {
				t.Fatal(err)
			}
			eval(t, p, tc.action)
			for hop, want := range []string{tc.first, tc.next} {
				select {
				case got := <-site:
					if got != want {
						t.Errorf("hop %d sent Referer %.100q, want %q", hop, got, want)
					}
				case <-time.After(3 * time.Second):
					t.Fatalf("no request at hop %d", hop)
				}
			}
		})
	}
}
