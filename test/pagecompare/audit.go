package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/adrianliechti/scout/browser"
)

// ---------------------------------------------------------------------------
// Style sheet text

// fetchCSS fetches a style sheet's text the way a browser asks for it.
func fetchCSS(ctx context.Context, transport http.RoundTripper, href string) (string, bool) {
	if !strings.HasPrefix(href, "http://") && !strings.HasPrefix(href, "https://") {
		return "", false
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, href, nil)
	if err != nil {
		return "", false
	}
	req.Header.Set("User-Agent", browser.DefaultUserAgent)
	req.Header.Set("Accept", "text/css,*/*;q=0.1")
	req.Header.Set("Sec-Fetch-Dest", "style")
	cssClient := &http.Client{Timeout: 20 * time.Second, Transport: transport}
	resp, err := cssClient.Do(req)
	if err != nil {
		return "", false
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil || resp.StatusCode != http.StatusOK {
		return "", false
	}
	text := strings.TrimPrefix(string(b), "\ufeff")
	if t := strings.TrimSpace(text); strings.HasPrefix(t, "<") { // an HTML error page
		return "", false
	}
	return text, true
}

var importRE = regexp.MustCompile(`(?i)@import\s+(["'])([^"']+)["']`)

// absCSS makes the URLs of style sheet text from href absolute: url()s and
// @import strings.
func absCSS(text, href string) string {
	base, err := url.Parse(href)
	if err != nil {
		return text
	}
	resolve := func(u string) (string, bool) {
		u = strings.TrimSpace(u)
		if u == "" || strings.HasPrefix(u, "#") || strings.HasPrefix(strings.ToLower(u), "data:") {
			return "", false
		}
		r, err := base.Parse(u)
		if err != nil {
			return "", false
		}
		return r.String(), true
	}
	var sb strings.Builder
	lower := strings.ToLower(text)
	i := 0
	for {
		j := strings.Index(lower[i:], "url(")
		if j < 0 {
			break
		}
		j += i
		k := j + 4
		for k < len(text) && (text[k] == ' ' || text[k] == '\t' || text[k] == '\n') {
			k++
		}
		var raw string
		end := -1
		if k < len(text) && (text[k] == '"' || text[k] == '\'') {
			q := text[k]
			if e := strings.IndexByte(text[k+1:], q); e >= 0 {
				raw = text[k+1 : k+1+e]
				if p := strings.IndexByte(text[k+1+e:], ')'); p >= 0 {
					end = k + 1 + e + p + 1
				}
			}
		} else if e := strings.IndexByte(text[k:], ')'); e >= 0 {
			raw, end = text[k:k+e], k+e+1
		}
		if end < 0 {
			break
		}
		sb.WriteString(text[i:j])
		if u, ok := resolve(raw); ok {
			sb.WriteString(`url("` + strings.ReplaceAll(u, `"`, `%22`) + `")`)
		} else {
			sb.WriteString(text[j:end])
		}
		i = end
	}
	sb.WriteString(text[i:])
	return importRE.ReplaceAllStringFunc(sb.String(), func(m string) string {
		sub := importRE.FindStringSubmatch(m)
		if u, ok := resolve(sub[2]); ok {
			return `@import url("` + u + `")`
		}
		return m
	})
}

// ---------------------------------------------------------------------------
// CSS audit: the same style sheet text parsed by both browsers through
// constructable style sheets, rule by rule.

// auditJS parses a style sheet text and lists its rules: a key (the
// enclosing at-rules and the selector or at-rule prelude, normalized) and
// the declarations the browser kept (longhand: value).
const auditJS = `((text) => {
  const sh = new CSSStyleSheet();
  try { sh.replaceSync(text); } catch (e) { return JSON.stringify({ error: String(e) }); }
  // (the universal selector is left out before other simple selectors,
  // as Chrome serializes them)
  const norm = (s) => String(s || '').toLowerCase().replace(/::/g, ':').replace(/["']/g, '').replace(/\s+/g, '').replace(/\*(?=[.#:\[])/g, '');
  const rules = [], conds = [];
  const decls = (st) => {
    const d = {};
    if (st) for (let i = 0; i < st.length; i++) { const p = st[i]; d[p] = st.getPropertyValue(p); }
    return d;
  };
  const kind = (r) => (r.constructor && r.constructor.name || 'CSSRule').replace(/^CSS|Rule$/g, '').toLowerCase();
  const walk = (list, ctx, depth) => {
    if (depth > 12) return;
    const seen = {};
    for (const r of list) {
      if (r.selectorText !== undefined && r.style) {
        const key = ctx + norm(r.selectorText);
        rules.push([key, decls(r.style)]);
        if (r.cssRules && r.cssRules.length) walk(r.cssRules, key + '>', depth + 1);
        continue;
      }
      const k = kind(r);
      // grouping rules by position among their kind (both browsers keep
      // every one, whatever they make of its condition), with what each
      // browser makes of the condition alongside
      seen[k] = (seen[k] || 0) + 1;
      let pre = '@' + k;
      let cond = null;
      if (r.media && r.media.mediaText !== undefined && k !== 'import') {
        pre += '#' + seen[k];
        cond = [r.media.mediaText, matchMedia(r.media.mediaText).matches];
      } else if (r.conditionText !== undefined) {
        pre += '#' + seen[k];
        cond = [r.conditionText, k === 'supports' ? CSS.supports(r.conditionText) : null];
      } else if (typeof r.name === 'string') pre += ' ' + norm(r.name);
      else if (r.nameList) pre += ' ' + norm([...r.nameList].join(','));
      if (cond) conds.push([ctx + pre, cond[0], cond[1]]);
      if (r.cssRules) {
        rules.push([ctx + pre, null]);
        if (k !== 'keyframes') walk(r.cssRules, ctx + pre + '>', depth + 1);
      } else {
        rules.push([ctx + pre, r.style ? decls(r.style) : null]);
      }
    }
  };
  walk(sh.cssRules, '', 0);
  return JSON.stringify({ rules, conds });
})`

type auditRule struct {
	key   string
	decls map[string]string // nil for grouping rules
}

// auditCond is a grouping rule's condition: its key, text and whether it
// holds (matchMedia, CSS.supports; nil when not evaluated).
type auditCond struct {
	key, text string
	holds     *bool
}

func parseAudit(s string) ([]auditRule, []auditCond, error) {
	var r struct {
		Error string               `json:"error"`
		Rules [][2]json.RawMessage `json:"rules"`
		Conds [][3]json.RawMessage `json:"conds"`
	}
	if err := json.Unmarshal([]byte(s), &r); err != nil {
		return nil, nil, err
	}
	if r.Error != "" {
		return nil, nil, fmt.Errorf("%s", r.Error)
	}
	var conds []auditCond
	for _, x := range r.Conds {
		var c auditCond
		json.Unmarshal(x[0], &c.key)
		json.Unmarshal(x[1], &c.text)
		var h bool
		if string(x[2]) != "null" && json.Unmarshal(x[2], &h) == nil {
			c.holds = &h
		}
		conds = append(conds, c)
	}
	out := make([]auditRule, 0, len(r.Rules))
	for _, x := range r.Rules {
		var ar auditRule
		if err := json.Unmarshal(x[0], &ar.key); err != nil {
			return nil, nil, err
		}
		if string(x[1]) != "null" {
			if err := json.Unmarshal(x[1], &ar.decls); err != nil {
				return nil, nil, err
			}
		}
		out = append(out, ar)
	}
	return out, conds, nil
}

// cssAudit is what one page's style sheets lose in scout.
type cssAudit struct {
	Sheets      int         `json:"sheets"`
	ChromeRules int         `json:"chromeRules"`
	ScoutRules  int         `json:"scoutRules"`
	ChromeDecls int         `json:"chromeDecls"`
	ScoutDecls  int         `json:"scoutDecls"`
	Dropped     []string    `json:"droppedRules,omitempty"` // rules Chrome keeps and scout drops
	Extra       []string    `json:"extraRules,omitempty"`   // rules only scout keeps
	DroppedDecl []declIssue `json:"droppedDecls,omitempty"` // declarations Chrome keeps and scout drops
	ExtraDecl   []declIssue `json:"extraDecls,omitempty"`   // declarations only scout keeps
	ValueDiffs  []declIssue `json:"valueDiffs,omitempty"`   // kept by both, serialized differently
	CondDiffs   []condIssue `json:"condDiffs,omitempty"`    // @media and @supports conditions that hold in one browser only
	Errors      []string    `json:"errors,omitempty"`
}

type condIssue struct {
	Rule   string `json:"rule"`
	Chrome string `json:"chrome"` // Chrome's text of the condition
	Scout  string `json:"scout"`
	Holds  bool   `json:"holds"` // in Chrome
}

type declIssue struct {
	Rule   string `json:"rule"`
	Prop   string `json:"prop"`
	Chrome string `json:"chrome,omitempty"`
	Scout  string `json:"scout,omitempty"`
}

// auditSheets parses every sheet in both browsers and compares the rules
// and declarations they keep.
func auditSheets(ctx context.Context, ch *chrome, pp *scoutPage, sheets []sheetSrc) *cssAudit {
	a := &cssAudit{}
	const maxTotal = 6 << 20
	total := 0
	for _, sh := range sheets {
		if !sh.Raw || sh.Text == "" || total+len(sh.Text) > maxTotal {
			continue
		}
		total += len(sh.Text)
		a.Sheets++
		arg, _ := json.Marshal(sh.Text)
		expr := auditJS + "(" + string(arg) + ")"
		cs, err := ch.eval(ctx, expr)
		if err != nil {
			a.Errors = append(a.Errors, "chrome: "+err.Error())
			continue
		}
		ss, err := pp.eval(expr)
		if err != nil {
			a.Errors = append(a.Errors, "scout: "+err.Error())
			continue
		}
		cr, cc, err1 := parseAudit(cs)
		sr, sc, err2 := parseAudit(ss)
		if err1 != nil || err2 != nil {
			a.Errors = append(a.Errors, fmt.Sprintf("parse: %v %v", err1, err2))
			continue
		}
		a.compare(cr, sr)
		scout := map[string]auditCond{}
		for _, c := range sc {
			scout[c.key] = c
		}
		for _, c := range cc {
			if s, ok := scout[c.key]; ok && c.holds != nil && s.holds != nil && *c.holds != *s.holds {
				a.CondDiffs = append(a.CondDiffs, condIssue{Rule: c.key, Chrome: c.text, Scout: s.text, Holds: *c.holds})
			}
		}
	}
	return a
}

func (a *cssAudit) compare(cr, sr []auditRule) {
	a.ChromeRules += len(cr)
	a.ScoutRules += len(sr)
	// scout's rules by key, in order, matched to Chrome's occurrence by
	// occurrence
	byKey := map[string][]auditRule{}
	for _, r := range sr {
		byKey[r.key] = append(byKey[r.key], r)
		a.ScoutDecls += len(r.decls)
	}
	for _, c := range cr {
		a.ChromeDecls += len(c.decls)
		q := byKey[c.key]
		if len(q) == 0 {
			a.Dropped = append(a.Dropped, c.key)
			continue
		}
		s := q[0]
		byKey[c.key] = q[1:]
		props := make([]string, 0, len(c.decls))
		for p := range c.decls {
			props = append(props, p)
		}
		sort.Strings(props)
		for _, p := range props {
			sv, ok := s.decls[p]
			switch {
			case !ok:
				a.DroppedDecl = append(a.DroppedDecl, declIssue{Rule: c.key, Prop: p, Chrome: c.decls[p]})
			case sv != c.decls[p]:
				a.ValueDiffs = append(a.ValueDiffs, declIssue{Rule: c.key, Prop: p, Chrome: c.decls[p], Scout: sv})
			}
		}
		for p, v := range s.decls {
			if _, ok := c.decls[p]; !ok {
				a.ExtraDecl = append(a.ExtraDecl, declIssue{Rule: c.key, Prop: p, Scout: v})
			}
		}
	}
	for k, q := range byKey {
		for range q {
			a.Extra = append(a.Extra, k)
		}
	}
	sort.Strings(a.Extra)
}
