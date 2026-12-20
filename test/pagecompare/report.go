package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"regexp"
	"sort"
	"strings"
)

// report summarizes a -json results file (Markdown): the pages ranked by
// how much they differ, the computed styles that differ on the most pages
// (the first differing boxes of a page usually point at the cause), what
// the CSS audit found scout dropping, and the errors scout's pages threw.
func report(w io.Writer, file string, top int) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	var all []pageResult
	seen := map[string]int{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 256<<20)
	for sc.Scan() {
		var r pageResult
		if err := json.Unmarshal(sc.Bytes(), &r); err != nil {
			continue
		}
		if i, ok := seen[r.Page]; ok { // a page run again: the last result
			all[i] = r
			continue
		}
		seen[r.Page] = len(all)
		all = append(all, r)
	}
	if err := sc.Err(); err != nil {
		return err
	}
	var ok, failed []pageResult
	for _, r := range all {
		if r.Error != "" {
			failed = append(failed, r)
		} else {
			ok = append(ok, r)
		}
	}
	fmt.Fprintf(w, "# Site compatibility: scout vs Chrome\n\n%d pages compared, %d failed.\n\n", len(ok), len(failed))
	if len(ok) == 0 {
		return nil
	}

	// pages by difference
	sort.Slice(ok, func(i, j int) bool { return ok[i].Pixels > ok[j].Pixels })
	buckets := []struct {
		max  float64
		name string
	}{{0.01, "< 1%"}, {0.02, "1–2%"}, {0.05, "2–5%"}, {0.10, "5–10%"}, {2, "≥ 10%"}}
	counts := make([]int, len(buckets))
	for _, r := range ok {
		for i, b := range buckets {
			if r.Pixels < b.max {
				counts[i]++
				break
			}
		}
	}
	fmt.Fprintf(w, "## Pixel difference\n\n| differing pixels | pages |\n|---|---|\n")
	for i, b := range buckets {
		fmt.Fprintf(w, "| %s | %d |\n", b.name, counts[i])
	}
	fmt.Fprintf(w, "\n## Pages that differ most\n\n| page | category | pixels | boxes off | first differing box |\n|---|---|---|---|---|\n")
	for i, r := range ok {
		if i == top {
			break
		}
		first := ""
		for _, d := range r.Diffs {
			if len(d.Styles) > 0 {
				first = "`" + d.Sel + "`: " + strings.Join(d.Styles[:min(2, len(d.Styles))], "; ")
				break
			}
		}
		fmt.Fprintf(w, "| %s | %s | %.1f%% | %d | %s |\n", r.Page, r.Category, r.Pixels*100, r.BoxDiffs, mdCell(first))
	}

	// computed styles that differ
	type agg struct {
		pages, n int
		ex       []string
	}
	add := func(m map[string]*agg, k, page, ex string, counted map[string]bool) {
		a := m[k]
		if a == nil {
			a = &agg{}
			m[k] = a
		}
		a.n++
		if !counted[k] {
			counted[k] = true
			a.pages++
			if len(a.ex) < 3 {
				a.ex = append(a.ex, ex)
			}
		}
	}
	ranked := func(m map[string]*agg) []string {
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool {
			if m[keys[i]].pages != m[keys[j]].pages {
				return m[keys[i]].pages > m[keys[j]].pages
			}
			return keys[i] < keys[j]
		})
		return keys
	}
	styles := map[string]*agg{}
	for _, r := range ok {
		counted := map[string]bool{}
		for _, d := range r.Diffs {
			for _, st := range d.Styles {
				prop, _, _ := strings.Cut(st, ":")
				add(styles, prop, r.Page, r.Name+" `"+d.Sel+"` "+st, counted)
			}
		}
	}
	fmt.Fprintf(w, "\n## Computed styles that differ on misplaced boxes\n\n| property | pages | boxes | examples |\n|---|---|---|---|\n")
	for i, k := range ranked(styles) {
		if i == top {
			break
		}
		a := styles[k]
		fmt.Fprintf(w, "| %s | %d | %d | %s |\n", k, a.pages, a.n, mdCell(strings.Join(a.ex, "<br>")))
	}

	// CSS audit
	dropped, extra, values, rules, conds := map[string]*agg{}, map[string]*agg{}, map[string]*agg{}, map[string]*agg{}, map[string]*agg{}
	audited, sheets, chromeDecls, droppedDecls := 0, 0, 0, 0
	for _, r := range ok {
		a := r.CSS
		if a == nil {
			continue
		}
		audited++
		sheets += a.Sheets
		chromeDecls += a.ChromeDecls
		droppedDecls += len(a.DroppedDecl)
		c1, c2, c3, c4, c5 := map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}
		for _, d := range a.CondDiffs {
			holds := "holds in Chrome only"
			if !d.Holds {
				holds = "holds in scout only"
			}
			add(conds, trimTo(strings.ToLower(d.Chrome), 120)+" — "+holds, r.Page, r.Name+": scout reads `"+trimTo(d.Scout, 80)+"`", c5)
		}
		for _, d := range a.DroppedDecl {
			add(dropped, d.Prop, r.Page, r.Name+": `"+trimTo(d.Chrome, 80)+"`", c1)
		}
		for _, d := range a.ExtraDecl {
			add(extra, d.Prop, r.Page, r.Name+": `"+trimTo(d.Scout, 80)+"`", c2)
		}
		for _, d := range a.ValueDiffs {
			add(values, d.Prop, r.Page, r.Name+": `"+trimTo(d.Chrome, 60)+"` ≠ `"+trimTo(d.Scout, 60)+"`", c3)
		}
		for _, k := range a.Dropped {
			for _, ft := range ruleFeatures(k) {
				add(rules, ft, r.Page, r.Name+": `"+trimTo(k, 100)+"`", c4)
			}
		}
	}
	if audited > 0 {
		fmt.Fprintf(w, "\n## CSS audit\n\n%d pages, %d style sheets: Chrome keeps %d declarations, of which scout drops %d.\n", audited, sheets, chromeDecls, droppedDecls)
		section := func(title, unit string, m map[string]*agg) {
			if len(m) == 0 {
				return
			}
			fmt.Fprintf(w, "\n### %s\n\n| %s | pages | count | examples |\n|---|---|---|---|\n", title, unit)
			for i, k := range ranked(m) {
				if i == top {
					break
				}
				a := m[k]
				fmt.Fprintf(w, "| %s | %d | %d | %s |\n", mdCell(k), a.pages, a.n, mdCell(strings.Join(a.ex, "<br>")))
			}
		}
		section("@media and @supports conditions that hold in one browser only", "condition (Chrome's text)", conds)
		section("Declarations Chrome keeps and scout drops", "property", dropped)
		section("Rules Chrome keeps and scout drops, by feature", "feature", rules)
		section("Declarations only scout keeps", "property", extra)
		section("Values both keep but serialize differently", "property", values)
	}

	// scout's page errors
	errs := map[string]*agg{}
	for _, r := range ok {
		counted := map[string]bool{}
		for _, e := range r.ScoutErrors {
			add(errs, normalizeError(e), r.Page, r.Name, counted)
		}
	}
	if len(errs) > 0 {
		fmt.Fprintf(w, "\n## Errors scout's pages threw (while the snapshot loaded)\n\n| error | pages | count | pages seen |\n|---|---|---|---|\n")
		for i, k := range ranked(errs) {
			if i == top {
				break
			}
			a := errs[k]
			fmt.Fprintf(w, "| %s | %d | %d | %s |\n", mdCell(trimTo(k, 140)), a.pages, a.n, mdCell(strings.Join(a.ex, ", ")))
		}
	}
	if len(failed) > 0 {
		fmt.Fprintf(w, "\n## Pages that failed\n\n")
		for _, r := range failed {
			fmt.Fprintf(w, "- %s: %s\n", r.Page, trimTo(r.Error, 160))
		}
	}
	return nil
}

var (
	atRuleRE  = regexp.MustCompile(`@[a-z-]+`)
	pseudoRE  = regexp.MustCompile(`:[a-z-]+\(?`)
	errNumRE  = regexp.MustCompile(`\b\d+\b`)
	errQuotRE = regexp.MustCompile(`'[^']*'|"[^"]*"`)
)

// ruleFeatures names what a dropped rule's key uses that may be why scout
// dropped it: its at-rules and pseudo-classes or -elements, else its
// selector.
func ruleFeatures(key string) []string {
	var out []string
	seen := map[string]bool{}
	for _, part := range strings.Split(key, ">") {
		for _, m := range atRuleRE.FindAllString(part, -1) {
			if !seen[m] {
				seen[m] = true
				out = append(out, m)
			}
		}
		if strings.HasPrefix(part, "@") {
			continue
		}
		for _, m := range pseudoRE.FindAllString(part, -1) {
			if !seen[m] {
				seen[m] = true
				out = append(out, m)
			}
		}
	}
	if len(out) == 0 {
		out = append(out, "(selector) "+trimTo(key, 60))
	}
	return out
}

func normalizeError(e string) string {
	e = strings.TrimSpace(strings.SplitN(e, "\n", 2)[0])
	e = errQuotRE.ReplaceAllString(e, "'…'")
	return errNumRE.ReplaceAllString(e, "N")
}

func trimTo(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}

func mdCell(s string) string {
	return strings.NewReplacer("|", `\|`, "\n", " ").Replace(s)
}
