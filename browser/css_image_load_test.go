package browser

import (
	"net/http"
	"slices"
	"testing"
)

func TestBackgroundBeforeFrameLoad(t *testing.T) {
	for _, test := range []struct {
		policy string
		want   bool
	}{
		{"default-src 'self' 'unsafe-inline'", true},
		{"default-src 'none'", false},
		{"style-src 'unsafe-inline'; img-src 'none'", false},
	} {
		t.Run(test.policy, func(t *testing.T) {
			s := &policySite{pages: map[string]string{
				"a.test/":       "\n\n<!doctype html><div style='visibility:hidden;overflow:hidden;height:0'><iframe src=/child onload=\"fetch('/loaded')\"></iframe></div>",
				"a.test/child":  "Content-Security-Policy: " + test.policy + "\n\n<!doctype html><body><style>body{background:url(/bg)} .hidden{display:none; background:url(/unused)}</style><div class=hidden></div>",
				"a.test/loaded": "\n\n",
				"a.test/bg":     "Content-Type: image/svg+xml\n\n<svg xmlns='http://www.w3.org/2000/svg' width='10' height='10'></svg>",
			}}
			var order []string
			s.heard = func(req *http.Request) { order = append(order, req.URL.Path) }
			policyPage(t, s, Options{LoadImages: true}, "https://a.test/")
			s.mu.Lock()
			defer s.mu.Unlock()
			bg, load := slices.Index(order, "/bg"), slices.Index(order, "/loaded")
			if load < 0 || (bg >= 0) != test.want || bg >= load || slices.Contains(order, "/unused") {
				t.Errorf("request order %v", order)
			}
		})
	}
}

func TestStyleLoadBeforeBackgrounds(t *testing.T) {
	site := &policySite{pages: map[string]string{
		"a.test/": `

<!doctype html><script>
window.result = [];
const el = document.createElement("style");
document.head.appendChild(el);
el.appendChild(document.createTextNode("@import url(/missing.css);"));
el.appendChild(document.createTextNode("body { background: url(/image) }"));
el.onload = () => result.push("style load");
el.onerror = () => result.push("style error");
window.onload = () => result.push("document load");
</script><body>loaded`,
		"a.test/image": "Content-Type: image/svg+xml\n\n<svg xmlns='http://www.w3.org/2000/svg' width='10' height='10'></svg>",
	}}
	p, _ := policyPage(t, site, Options{LoadImages: true}, "https://a.test/")
	expect(t, p, "result.join(',')", "style load,document load")
	if !site.saw("https://a.test/image") {
		t.Error("background image did not load")
	}
}

func TestStyleBackgroundTiming(t *testing.T) {
	for _, origin := range []string{"a.test", "b.test"} {
		t.Run(origin, func(t *testing.T) {
			site := &policySite{pages: map[string]string{
				"a.test/":             "\n\n<!doctype html><link rel=stylesheet href='https://" + origin + "/style.css'><body>loaded",
				origin + "/style.css": "Content-Type: text/css\n\nbody {background-image:url(/image)}",
				origin + "/image":     "Content-Type: image/svg+xml\n\n<svg xmlns='http://www.w3.org/2000/svg' width='10' height='10'></svg>",
			}}
			p, _ := policyPage(t, site, Options{LoadImages: true}, "https://a.test/")
			want := "0"
			if origin == "a.test" {
				want = "1"
			}
			expect(t, p, "String(performance.getEntriesByName('https://"+origin+"/image').length)", want)
		})
	}
}
