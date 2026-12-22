package markdown

import (
	"encoding/json/v2"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/internal/wire"
)

// The page's metadata, as Readability reads it: JSON-LD first (schema.org
// articles), then Open Graph, Twitter, Dublin Core and plain meta tags,
// then the document's title.

// metadata is what front matter shows of a page.
type metadata struct {
	title, site, author, published, lang, description string
}

// articleTypes are the schema.org types of articles.
var articleTypes = regexp.MustCompile(`^(Article|AdvertiserContentArticle|NewsArticle|AnalysisNewsArticle|AskPublicNewsArticle|BackgroundNewsArticle|OpinionNewsArticle|ReportageNewsArticle|ReviewNewsArticle|Report|SatiricalArticle|ScholarlyArticle|MedicalScholarlyArticle|SocialMediaPosting|BlogPosting|LiveBlogPosting|DiscussionForumPosting|TechArticle|APIReference)$`)

// frontMatter returns the page's metadata as YAML front matter, "" when it
// has none.
func frontMatter(c *browser.Context) string {
	m := readMetadata(c)
	var sb strings.Builder
	for _, f := range [...]struct{ k, v string }{
		{"title", m.title}, {"site", m.site}, {"author", m.author}, {"published", m.published},
		{"lang", m.lang}, {"description", m.description},
	} {
		if v := strings.Join(strings.Fields(f.v), " "); v != "" {
			sb.WriteString(f.k + ": " + yamlValue(v) + "\n")
		}
	}
	if sb.Len() == 0 {
		return ""
	}
	return "---\n" + sb.String() + "---\n"
}

func readMetadata(c *browser.Context) metadata {
	meta := map[string]string{} // lowercased property or name: content (the first)
	var ld map[string]any       // the first JSON-LD article
	var lang string
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			switch strings.ToLower(n.Data) {
			case "html":
				if lang == "" {
					lang = strings.TrimSpace(attr(n, "lang"))
				}
			case "meta":
				content := strings.TrimSpace(attr(n, "content"))
				for _, k := range []string{attr(n, "property"), attr(n, "name"), attr(n, "itemprop")} {
					// property may list several: "og:title twitter:title"
					for _, k := range strings.Fields(strings.ToLower(k)) {
						if _, dup := meta[k]; !dup && content != "" {
							meta[k] = content
						}
					}
				}
				return
			case "script":
				if ld == nil && strings.EqualFold(strings.TrimSpace(attr(n, "type")), "application/ld+json") {
					var src strings.Builder
					for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
						if ch.Type == html.TextNode {
							src.WriteString(ch.Data)
						}
					}
					ld = jsonLDArticle(src.String())
				}
				return
			case "style", "template", "svg":
				return
			}
		}
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			walk(ch)
		}
	}
	walk(c.Document())

	var m metadata
	first := func(vs ...string) string {
		for _, v := range vs {
			if v = strings.TrimSpace(v); v != "" {
				return v
			}
		}
		return ""
	}
	notURL := func(v string) string {
		if strings.HasPrefix(v, "http://") || strings.HasPrefix(v, "https://") {
			return ""
		}
		return v
	}
	docTitle := c.Title()
	m.title = first(ldTitle(ld, docTitle), meta["og:title"], meta["twitter:title"], meta["dc.title"], meta["dcterm:title"], docTitle)
	m.site = first(meta["og:site_name"], ldName(ld["publisher"]), meta["application-name"])
	m.author = first(ldName(ld["author"]), meta["author"], notURL(meta["article:author"]), meta["dc.creator"], meta["dcterm:creator"], meta["parsely-author"])
	m.published = first(ldString(ld["datePublished"]), meta["article:published_time"], meta["datepublished"],
		meta["pubdate"], meta["publishdate"], meta["dc.date"], meta["dcterms.created"], meta["parsely-pub-date"])
	m.lang = lang
	m.description = first(ldString(ld["description"]), meta["og:description"], meta["description"], meta["twitter:description"], meta["dc.description"])
	if utf8.RuneCountInString(m.description) > 300 {
		r := []rune(m.description)
		m.description = strings.TrimSpace(string(r[:299])) + "…"
	}
	return m
}

// jsonLDArticle returns the first schema.org article in a JSON-LD script.
func jsonLDArticle(src string) map[string]any {
	src = strings.TrimSpace(src)
	src = strings.TrimSuffix(strings.TrimPrefix(src, "<![CDATA["), "]]>")
	var v any
	if json.Unmarshal([]byte(src), &v, wire.Decode) != nil {
		return nil
	}
	var found map[string]any
	var visit func(v any)
	visit = func(v any) {
		if found != nil {
			return
		}
		switch v := v.(type) {
		case []any:
			for _, x := range v {
				visit(x)
			}
		case map[string]any:
			if isArticle(v["@type"]) {
				found = v
				return
			}
			visit(v["@graph"])
		}
	}
	visit(v)
	return found
}

func isArticle(t any) bool {
	switch t := t.(type) {
	case string:
		return articleTypes.MatchString(t)
	case []any:
		for _, x := range t {
			if isArticle(x) {
				return true
			}
		}
	}
	return false
}

// ldTitle returns an article's headline or name: when they differ, the one
// the document's title contains (some sites put their own name in one).
func ldTitle(ld map[string]any, docTitle string) string {
	name, headline := ldString(ld["name"]), ldString(ld["headline"])
	switch {
	case name == "" || headline == "" || name == headline:
		return first2(headline, name)
	case strings.Contains(strings.ToLower(docTitle), strings.ToLower(headline)):
		return headline
	case strings.Contains(strings.ToLower(docTitle), strings.ToLower(name)):
		return name
	}
	return name
}

func first2(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func ldString(v any) string {
	s, _ := v.(string)
	return strings.TrimSpace(s)
}

// ldName returns the name of a person or organization (or of several).
func ldName(v any) string {
	switch v := v.(type) {
	case string:
		return strings.TrimSpace(v)
	case map[string]any:
		return ldString(v["name"])
	case []any:
		var names []string
		for _, x := range v {
			if n := ldName(x); n != "" {
				names = append(names, n)
			}
		}
		return strings.Join(names, ", ")
	}
	return ""
}

// yamlValue returns s as a YAML scalar: plain when it reads back as the
// same string, else double-quoted.
func yamlValue(s string) string {
	plain := !strings.ContainsAny(s[:1], "-?:,[]{}#&*!|>'\"%@`") && !strings.Contains(s, ": ") &&
		!strings.Contains(s, " #") && !strings.HasSuffix(s, ":")
	if plain {
		switch strings.ToLower(s) {
		case "true", "false", "yes", "no", "on", "off", "null", "~":
			plain = false
		}
	}
	if _, err := strconv.ParseFloat(s, 64); err == nil {
		plain = false
	}
	if plain {
		return s
	}
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}
