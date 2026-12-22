// Package consent reads the data tables of "I still don’t care about
// cookies". It never evaluates downloaded JavaScript or handles clicks.
package consent

import (
	"archive/zip"
	"bytes"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/adrianliechti/scout/js/parser"
)

// The repository publishes site rule updates between extension releases.
const URL = "https://codeload.github.com/OhMyGuus/I-Still-Dont-Care-About-Cookies/zip/refs/heads/master"
const prefix = "I-Still-Dont-Care-About-Cookies-master/src/"

// Rules is immutable. Filters uses Scout's existing ABP indexes. CSS holds
// the remaining layout fixes, such as allowing a page to scroll again.
type Rules struct {
	Filters string
	CSS     string
	sites   map[string]string
}

func Parse(data []byte) (*Rules, error) {
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	r := new(Rules)
	data, err = read(z, "data/rules.js")
	if err != nil {
		return nil, err
	}
	if err = r.tables(string(data)); err != nil {
		return nil, err
	}
	var filters strings.Builder
	data, err = read(z, "rules.json")
	if err != nil {
		return nil, err
	}
	if err = network(&filters, data); err != nil {
		return nil, err
	}
	css, err := read(z, "data/css/common.css")
	if err != nil {
		return nil, err
	}
	networkSize := filters.Len()
	r.CSS = styles(&filters, string(css))
	if filters.Len() == networkSize {
		return nil, errors.New("missing common cookie selectors")
	}
	r.Filters = filters.String()
	return r, nil
}

// Only read the named members, in memory. Bound the expanded size too.
func read(z *zip.Reader, path string) ([]byte, error) {
	f, err := z.Open(prefix + path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	const maxSize = 2 << 20
	data, err := io.ReadAll(io.LimitReader(f, maxSize+1))
	if err != nil {
		return nil, err
	}
	if len(data) == 0 || len(data) > maxSize {
		return nil, fmt.Errorf("invalid size for %s", path)
	}
	return data, nil
}

// Match chooses the most specific site's CSS, including a subdomain
// with its own rule that deliberately omits the parent site's CSS.
func (r *Rules) Match(host string) string {
	for h := host; h != ""; {
		if css, ok := r.sites[h]; ok {
			return css
		}
		_, h, _ = strings.Cut(h, ".")
	}
	return ""
}

// Read literal tables from the JS module without evaluating it. In
// particular, neither the release's background script nor a script path
// from its data is ever executed.
func (r *Rules) tables(src string) error {
	src, _, _ = strings.Cut(src, "\nconst blockUrls =") // legacy block list
	p, err := parser.Parse(src, parser.Options{File: "data/rules.js", Module: true})
	if err != nil {
		return err
	}
	tables := make(map[string][]*parser.Property)
	for _, stmt := range p.Body {
		if decl, ok := stmt.(*parser.VarDecl); ok && decl.Kind == parser.DeclConst {
			for _, d := range decl.List {
				key, named := d.Target.(*parser.Identifier)
				obj, literal := d.Init.(*parser.ObjectLit)
				if named && literal {
					tables[key.Name] = obj.Props
				}
			}
		}
	}
	commons := make(map[string]string)
	for _, prop := range tables["commons"] {
		str, ok := prop.Value.(*parser.StringLit)
		if !ok || prop.Computed || prop.Key == "" {
			return errors.New("invalid shared cookie style")
		}
		commons[prop.Key] = str.Value
	}
	if len(commons) == 0 || len(tables["rules"]) == 0 {
		return errors.New("missing cookie rule tables")
	}
	r.sites = make(map[string]string, len(tables["rules"]))
	for _, prop := range tables["rules"] {
		obj, ok := prop.Value.(*parser.ObjectLit)
		if !ok || prop.Computed || prop.Key == "" {
			return errors.New("invalid cookie site rule")
		}
		var css string
		for _, field := range obj.Props {
			value, ok := literal(field.Value, 0)
			if !ok || field.Computed {
				return fmt.Errorf("expected literal cookie rule in %s", prop.Key)
			}
			switch field.Key {
			case "s":
				css += value
			case "c":
				shared, ok := commons[value]
				if !ok {
					return fmt.Errorf("unknown shared cookie style in %s", prop.Key)
				}
				css += shared
			case "j":
				// The extension's script handlers are deliberately skipped.
			default:
				return fmt.Errorf("unsupported cookie rule in %s", prop.Key)
			}
			if len(css) > 16<<10 {
				return fmt.Errorf("oversized cookie style in %s", prop.Key)
			}
		}
		r.sites[strings.ToLower(prop.Key)] = css
	}
	return nil
}

// Some long selectors span several concatenated literal strings.
func literal(expr parser.Expr, depth int) (string, bool) {
	switch v := expr.(type) {
	case *parser.StringLit:
		return v.Value, true
	case *parser.NumberLit:
		return strconv.FormatFloat(v.Value, 'f', -1, 64), true
	case *parser.BinaryExpr:
		if v.Op == parser.Plus && depth < 16 {
			l, ok := literal(v.L, depth+1)
			r, ok2 := literal(v.R, depth+1)
			return l + r, ok && ok2
		}
	}
	return "", false
}

// The published declarativeNetRequest rules use ABP-style urlFilter
// patterns. Reject changes to their conditions instead of broadening a rule.
func network(out *strings.Builder, data []byte) error {
	var rules []struct {
		ID       int `json:"id"`
		Priority int `json:"priority"`
		Action   struct {
			Type string `json:"type"`
		} `json:"action"`
		Condition struct {
			URL     string   `json:"urlFilter"`
			Types   []string `json:"resourceTypes"`
			Include []string `json:"initiatorDomains"`
			Exclude []string `json:"excludedInitiatorDomains"`
		} `json:"condition"`
	}
	if err := json.Unmarshal(data, &rules, json.RejectUnknownMembers(true)); err != nil {
		return err
	}
	if len(rules) == 0 {
		return errors.New("missing cookie network rules")
	}
	for _, rule := range rules {
		c := rule.Condition
		if rule.Action.Type != "block" || c.URL == "" || strings.ContainsAny(c.URL, "$# \t\r\n") || strings.HasPrefix(c.URL, "@@") || len(c.Types) == 0 {
			return fmt.Errorf("invalid cookie network rule %d", rule.ID)
		}
		for _, kind := range c.Types {
			switch kind {
			case "script", "image", "stylesheet", "xmlhttprequest":
			default:
				return fmt.Errorf("unsupported cookie request type %q", kind)
			}
		}
		// /.../ denotes a regexp in ABP but a literal path in urlFilter.
		if strings.HasPrefix(c.URL, "/") && strings.HasSuffix(c.URL, "/") {
			out.WriteByte('*')
		}
		out.WriteString(c.URL)
		out.WriteByte('$')
		out.WriteString(strings.Join(c.Types, ","))
		var domains []string
		for i, list := range [][]string{c.Include, c.Exclude} {
			for _, d := range list {
				if d == "" || strings.ContainsAny(d, " ~|,\t\r\n#$") {
					return errors.New("invalid cookie rule domain")
				}
				if i == 1 {
					d = "~" + d
				}
				domains = append(domains, d)
			}
		}
		if len(domains) > 0 {
			out.WriteString(",domain=")
			out.WriteString(strings.Join(domains, "|"))
		}
		out.WriteByte('\n')
	}
	return nil
}

// The common sheet groups hundreds of selectors per display:none block,
// one per line. Index those like EasyList, leaving other declarations to
// the style engine. Only a complete selector goes into a hiding rule.
func styles(out *strings.Builder, css string) string {
	var rest strings.Builder
	for block := range strings.SplitSeq(strings.ReplaceAll(css, "\r\n", "\n"), "}") {
		selectors, decls, ok := strings.Cut(block, "{")
		if !ok {
			continue
		}
		if !strings.HasPrefix(strings.TrimSpace(decls), "display: none !important;") {
			rest.WriteString(block)
			rest.WriteByte('}')
			continue
		}
		for sel := range strings.SplitSeq(strings.TrimSpace(selectors), ",\n") {
			sel = strings.TrimSpace(sel)
			if sel != "" && !strings.ContainsAny(sel, "\r\n{}") {
				out.WriteString("##")
				out.WriteString(sel)
				out.WriteByte('\n')
			}
		}
	}
	return rest.String()
}
