package devtools

import (
	"net/url"
	"path"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/html"
)

type styleRule struct {
	Origin     string      `json:"origin"`
	Selector   string      `json:"selector"`
	Source     string      `json:"source,omitzero"`    // what the frontend shows: a file name, <style>...
	SourceURL  string      `json:"sourceURL,omitzero"` // the style sheet's URL
	Conditions []string    `json:"conditions,omitzero"`
	Decls      []styleDecl `json:"decls"`
	Editable   bool        `json:"editable,omitzero"` // the style attribute
	Owner      int         `json:"owner,omitzero"`    // the <style> element's id
}

type styleDecl struct {
	Name       string `json:"name"`
	Value      string `json:"value"`
	Important  bool   `json:"important,omitzero"`
	Overridden bool   `json:"overridden,omitzero"`
}

type inheritedRules struct {
	From  string      `json:"from"` // the ancestor, as div#id.class
	ID    int         `json:"id"`
	Rules []styleRule `json:"rules"`
}

// boxModel is the box model diagram's: the widths of the margin, border
// and padding (top, right, bottom, left) and the content's size.
type boxModel struct {
	Margin  [4]float64 `json:"margin"`
	Border  [4]float64 `json:"border"`
	Padding [4]float64 `json:"padding"`
	Width   float64    `json:"width"`
	Height  float64    `json:"height"`
}

func init() {
	// CSS.getStyles gives what the styles and computed panes show of an
	// element: the rules that apply to it, those it inherits from, its
	// computed style and its box model.
	methods["CSS.getStyles"] = domMethod(func(f *Frontend, e domEntry, p domParams) (any, error) {
		n, c := e.n, e.c
		if n.Type != html.ElementNode {
			return map[string]any{"rules": []styleRule{}, "computed": [][2]string{}}, nil
		}
		matched, inherited := c.MatchedStyles(n)
		res := map[string]any{
			"rules":    f.dom.styleRules(c, matched),
			"computed": c.ComputedStyle(n),
		}
		var inh []inheritedRules
		for _, in := range inherited {
			inh = append(inh, inheritedRules{From: nodeLabel(in.From), ID: f.dom.register(in.From, c), Rules: f.dom.styleRules(c, in.Rules)})
		}
		res["inherited"] = inh
		if content, padding, border, margin, ok := c.BoxModel(n); ok {
			edges := func(outer, inner [4]float64) [4]float64 {
				return [4]float64{
					round2(inner[1] - outer[1]), round2(outer[0] + outer[2] - inner[0] - inner[2]),
					round2(outer[1] + outer[3] - inner[1] - inner[3]), round2(inner[0] - outer[0]),
				}
			}
			res["box"] = boxModel{
				Margin: edges(margin, border), Border: edges(border, padding), Padding: edges(padding, content),
				Width: round2(content[2]), Height: round2(content[3]),
			}
		}
		return res, nil
	})
}

func round2(f float64) float64 {
	if f > -0.005 && f < 0.005 {
		return 0
	}
	return float64(int64(f*100+sign(f)*0.5)) / 100
}

func sign(f float64) float64 {
	if f < 0 {
		return -1
	}
	return 1
}

func (d *domState) styleRules(c *browser.Context, rules []browser.StyleRule) []styleRule {
	out := make([]styleRule, 0, len(rules))
	for _, r := range rules {
		sr := styleRule{Origin: r.Origin, Selector: r.Selector, Conditions: r.Conditions, SourceURL: r.Source}
		switch r.Origin {
		case "inline":
			sr.Selector, sr.Editable = "element.style", true
		case "attributes":
			sr.Selector = "attributes style"
		case "user-agent":
			sr.Source = "user agent stylesheet"
		default:
			switch {
			case r.Source != "":
				sr.Source = sheetName(r.Source)
			case r.Owner != nil:
				sr.Source = "<style>"
				sr.Owner = d.register(r.Owner, c)
			default:
				sr.Source = "constructed stylesheet"
			}
		}
		sr.Decls = make([]styleDecl, len(r.Declarations))
		for i, dl := range r.Declarations {
			sr.Decls[i] = styleDecl{Name: dl.Name, Value: dl.Value, Important: dl.Important, Overridden: dl.Overridden}
		}
		out = append(out, sr)
	}
	return out
}

// sheetName is the name a style sheet is shown by: its file name.
func sheetName(u string) string {
	p, err := url.Parse(u)
	if err != nil || p.Scheme == "data" {
		return "(inline)"
	}
	name := path.Base(p.Path)
	if name == "/" || name == "." {
		name = p.Host
	}
	return name
}
