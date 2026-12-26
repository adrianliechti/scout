package agent

import (
	"context"
	"fmt"
	"strings"
	"unicode"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/browser/ax"
	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/internal/jsport"
)

// StateOptions tune State.
type StateOptions struct {
	// Max is the character budget (0 means the session default). When the
	// view is longer, the first 80% and the last 20% of the budget are kept:
	// a dialog's Done/Submit is usually its last line.
	Max int
}

// State renders the active tab as text for a language model:
//
//	[state] Sign in | https://example.com/login | tabs: 2
//	## Sign in
//	[3] textbox "Email" = "a@b.c" focused
//	*[4] textbox "Password" = <8 characters, hidden>
//	[5] button "Continue"
//	Forgot your password?
//	[6] link "Reset it"
//	Plan | Price
//	Pro | 9
//	[/state]
//
// [id]s identify interactive elements for Click/Type/Select; a leading * marks
// elements not shown in a previous state of this page.
func (s *Session) State(ctx context.Context, o StateOptions) (string, error) {
	t := s.Active()
	max := o.Max
	if max <= 0 {
		max = s.opts.StateMax
	}
	var out string
	s.prune()
	s.mu.Lock()
	ntabs := len(s.tabs)
	s.mu.Unlock()
	// Never call Page methods inside t.do: they would wait for this loop.
	err := t.do(func(c *browser.Context) error {
		out = t.render(c, max, ntabs)
		return nil
	})
	if err != nil {
		return "", err
	}
	if notes := t.takeNotes(); len(notes) > 0 {
		out = strings.Replace(out, "\n", "\n"+strings.Join(notes, "\n")+"\n", 1)
	}
	return out, nil
}

type stateWriter struct {
	t     *Tab
	c     *browser.Context
	b     *ax.Builder
	lines []string
	text  strings.Builder // pending inline text
	shown []int
	// bullet is a list item's "- ", put in front of the item's first line
	// (text or element), so a bullet never stands alone.
	bullet string
}

func (w *stateWriter) flush() {
	s := strings.Join(strings.Fields(w.text.String()), " ")
	w.text.Reset()
	if separatorOnly(s) {
		s = "" // "|", "·", "( )" left between links carry no information
	}
	if s != "" {
		w.lines = append(w.lines, w.bullet+s)
		w.bullet = ""
	}
}

func (w *stateWriter) line(s string) {
	w.flush()
	w.lines = append(w.lines, w.bullet+s)
	w.bullet = ""
}

func (t *Tab) render(c *browser.Context, max, tabs int) string {
	b := ax.NewBuilder(c)
	root := b.Tree()
	w := &stateWriter{t: t, c: c, b: b}
	for _, ch := range root.Children {
		w.walk(ch)
	}
	w.flush()
	t.markShown(w.shown)

	u := ""
	if cu := c.URL(); cu != nil {
		u = cu.String()
	}
	head := fmt.Sprintf("[state] %s | %s", oneLine(root.Name, 120), u)
	navigating, loaded, inflight := c.LoadState()
	switch {
	case navigating:
		head += " | navigating"
	case !loaded:
		head += " | loading"
	case inflight > 0:
		head += fmt.Sprintf(" | requests: %d", inflight)
	}
	if tabs > 1 {
		head += fmt.Sprintf(" | tab %s of %d", t.ID, tabs)
	}
	t.mu.Lock()
	navErr := t.navErr
	t.mu.Unlock()
	body := w.lines
	if len(body) == 0 {
		if navErr != "" {
			body = []string{"(the page did not load: " + navErr + ")"}
		} else {
			body = []string{"(the page shows no text or controls)"}
		}
	}
	return head + "\n" + budget(body, max) + "\n[/state]"
}

// budget joins lines, keeping the head (80%) and tail (20%) when too long.
func budget(lines []string, max int) string {
	total := 0
	for _, l := range lines {
		total += len(l) + 1
	}
	if total <= max {
		return strings.Join(lines, "\n")
	}
	headBudget, tailBudget := max*8/10, max*2/10
	var head, tail []string
	n := 0
	i := 0
	for ; i < len(lines) && n+len(lines[i])+1 <= headBudget; i++ {
		head = append(head, lines[i])
		n += len(lines[i]) + 1
	}
	n = 0
	j := len(lines) - 1
	for ; j >= i && n+len(lines[j])+1 <= tailBudget; j-- {
		tail = append([]string{lines[j]}, tail...)
		n += len(lines[j]) + 1
	}
	cut := j - i + 1
	mid := fmt.Sprintf("... %d lines cut here (ask for a larger max, or use find/search/markdown)", cut)
	return strings.Join(append(append(head, mid), tail...), "\n")
}

func oneLine(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > max {
		return string(r[:max]) + "…"
	}
	return s
}

func quote(s string, max int) string {
	return fmt.Sprintf("%q", oneLine(s, max))
}

func (w *stateWriter) walk(n *ax.Node) {
	if n.Ignored {
		// Ignored containers (role none, aria-hidden or hidden) still may
		// hold visible children only when merely presentational.
		if n.Role == "none" || n.Role == "presentation" {
			if n.DOM.Type == html.ElementNode && w.c.IsVisible(n.DOM) {
				w.children(n)
			}
		}
		return
	}
	switch {
	case n.Role == "StaticText":
		w.text.WriteString(n.Name)
		w.text.WriteByte(' ')
		return
	case n.Role == "heading":
		w.line(strings.Repeat("#", min(max(n.Level, 1), 6)) + " " + oneLine(n.Name, 200))
		w.interactiveDescendants(n)
		return
	case n.Interactive():
		w.element(n)
		if isTagName(n.DOM, "select") {
			return // options are summarized on the select's line
		}
		if n.Role == "combobox" || n.Role == "listbox" || n.Role == "textbox" || n.Role == "searchbox" ||
			n.Role == "button" || n.Role == "link" || n.Role == "option" || n.Role == "checkbox" || n.Role == "radio" {
			w.interactiveDescendants(n)
			return
		}
		w.children(n)
		return
	case n.Role == "LabelText" && w.labelsControl(n.DOM):
		// The label's text is the control's name; only keep nested controls.
		w.flush()
		w.interactiveDescendants(n)
		return
	case n.Role == "row":
		w.row(n)
		return
	case n.Role == "image":
		if n.Name != "" {
			w.text.WriteString("[image " + quote(n.Name, 80) + "] ")
		}
		return
	case n.Role == "dialog" || n.Role == "alertdialog":
		w.line(fmt.Sprintf("--- %s %s ---", n.Role, quote(n.Name, 80)))
		w.children(n)
		w.line(fmt.Sprintf("--- end %s ---", n.Role))
		return
	case n.Role == "Iframe":
		w.line("[iframe " + quote(attr(n.DOM, "src"), 120) + " (frame content is not shown)]")
		return
	}
	block := n.DOM.Type == html.ElementNode && ax.IsBlock(n.DOM)
	if block {
		w.flush()
	}
	if n.Role == "listitem" {
		w.flush()
		w.bullet = "- "
	}
	w.children(n)
	if n.Role == "listitem" {
		w.flush()
		w.bullet = "" // an empty item prints nothing
	}
	if block {
		w.flush()
	}
}

func (w *stateWriter) children(n *ax.Node) {
	for _, ch := range n.Children {
		w.walk(ch)
	}
}

// interactiveDescendants emits nested controls (a button inside a link…)
// without repeating the text that already is the parent's name.
func (w *stateWriter) interactiveDescendants(n *ax.Node) {
	for _, ch := range n.Children {
		if ch.Ignored {
			continue
		}
		if ch.Interactive() {
			w.element(ch)
		}
		w.interactiveDescendants(ch)
	}
}

func (w *stateWriter) element(n *ax.Node) {
	id, fresh := w.t.idFor(w.c, n.DOM)
	w.shown = append(w.shown, id)
	var sb strings.Builder
	if fresh {
		sb.WriteByte('*')
	}
	fmt.Fprintf(&sb, "[%d] %s", id, n.Role)
	if n.Name != "" {
		sb.WriteString(" " + quote(n.Name, 150))
	}
	st := n.States
	if n.Value != "" || st.Editable {
		switch {
		case st.Password && n.Value != "":
			fmt.Fprintf(&sb, " = <%d characters, hidden>", len([]rune(n.Value)))
		case n.Value != "" && n.Value != n.Name:
			sb.WriteString(" = " + quote(n.Value, 200))
		}
	}
	if typ := strings.ToLower(attr(n.DOM, "type")); isTagName(n.DOM, "input") {
		switch typ {
		case "date", "datetime-local", "time", "month", "week", "email", "tel", "url", "number", "file", "color", "range":
			sb.WriteString(" type=" + typ)
		}
	}
	if st.Checked != "" {
		switch st.Checked {
		case "true":
			sb.WriteString(" checked")
		case "mixed":
			sb.WriteString(" mixed")
		default:
			sb.WriteString(" unchecked")
		}
	}
	if st.Expanded == "true" {
		sb.WriteString(" expanded")
	} else if st.Expanded == "false" && n.Role != "combobox" {
		sb.WriteString(" collapsed")
	}
	if st.Selected == "true" && n.Role != "option" {
		sb.WriteString(" selected")
	}
	if st.Pressed == "true" {
		sb.WriteString(" pressed")
	}
	if st.Focused {
		sb.WriteString(" focused")
	}
	if st.Disabled {
		sb.WriteString(" disabled")
	}
	if st.Required {
		sb.WriteString(" required")
	}
	if st.ReadOnly && !st.Editable && (n.Role == "textbox" || n.Role == "searchbox") {
		sb.WriteString(" readonly")
	}
	if isTagName(n.DOM, "select") {
		opts := w.b.Options(n.DOM, 8)
		if len(opts) > 0 {
			sb.WriteString("  options: " + strings.Join(opts, " | "))
			if total := w.optionCount(n.DOM); total > len(opts) {
				fmt.Fprintf(&sb, " | …(%d more)", total-len(opts))
			}
		}
	}
	if p := attr(n.DOM, "placeholder"); p != "" && p != n.Name && n.Value == "" {
		sb.WriteString(" placeholder=" + quote(p, 60))
	}
	w.line(sb.String())
}

func (w *stateWriter) optionCount(sel *html.Node) int {
	v, err := helperCall(w.c, "function () { return this.options.length }", sel)
	if err != nil {
		return 0
	}
	return int(jsport.ToInt(v))
}

func attr(n *html.Node, k string) string {
	if n == nil || n.Type != html.ElementNode {
		return ""
	}
	for _, a := range n.Attr {
		if a.Namespace == "" && a.Key == k {
			return a.Val
		}
	}
	return ""
}

func isTagName(n *html.Node, tag string) bool {
	return n != nil && n.Type == html.ElementNode && strings.EqualFold(n.Data, tag) && (n.Namespace == "" || n.Namespace == "html")
}

// describe is the short form used in action results: [12] button "Save".
func (t *Tab) describe(c *browser.Context, n *html.Node) string {
	id, _ := t.idFor(c, n)
	a := ax.NewBuilder(c).Node(n)
	s := fmt.Sprintf("[%d] %s", id, a.Role)
	if a.Name != "" {
		s += " " + quote(a.Name, 80)
	}
	return s
}

// labelsControl reports whether a <label> names a form control (whose line
// will then carry the label text as its name).
func (w *stateWriter) labelsControl(l *html.Node) bool {
	if !isTagName(l, "label") {
		return false
	}
	if f := attr(l, "for"); f != "" {
		n, _ := w.c.QuerySelector(w.c.Document(), "#"+cssEscape(f))
		return n != nil
	}
	var found bool
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		for ch := n.FirstChild; ch != nil && !found; ch = ch.NextSibling {
			if isTagName(ch, "input") || isTagName(ch, "select") || isTagName(ch, "textarea") ||
				isTagName(ch, "button") || isTagName(ch, "meter") || isTagName(ch, "progress") {
				found = true
				return
			}
			walk(ch)
		}
	}
	walk(l)
	return found
}

func cssEscape(s string) string {
	var sb strings.Builder
	for i, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r == '_', r == '-' && i > 0, r >= 0x80:
			sb.WriteRune(r)
		case r >= '0' && r <= '9' && i > 0:
			sb.WriteRune(r)
		default:
			fmt.Fprintf(&sb, "\\%x ", r)
		}
	}
	return sb.String()
}

// row renders a table row on one line: cell | cell | cell. Controls inside
// cells follow on their own lines.
// row renders a table row on one line, cells separated by " | ", with the
// [id]s of controls in reading order: `1. | *[11] link "upvote" | *[12] link
// "Story title" ( *[13] link "github.com" )`. Rows used for layout (a cell
// holds a nested table, or a lot of content) are rendered as blocks instead,
// so a page laid out with tables does not collapse into one line.
func (w *stateWriter) row(n *ax.Node) {
	w.flush()
	var subs []*stateWriter
	layout := false
	for _, cell := range n.Children {
		if cell.Ignored {
			continue
		}
		sub := &stateWriter{t: w.t, c: w.c, b: w.b}
		sub.walk(cell)
		sub.flush()
		w.shown = append(w.shown, sub.shown...)
		subs = append(subs, sub)
		if len(sub.lines) > 8 || hasTable(cell) {
			layout = true
		}
	}
	if layout {
		for _, sub := range subs {
			w.lines = append(w.lines, sub.lines...)
		}
		return
	}
	cells := make([]string, len(subs))
	empty := true
	for i, sub := range subs {
		cells[i] = strings.Join(sub.lines, " ")
		if cells[i] != "" {
			empty = false
		}
	}
	if !empty {
		w.lines = append(w.lines, strings.TrimSpace(strings.Join(cells, " | ")))
	}
}

func hasTable(n *ax.Node) bool {
	for _, ch := range n.Children {
		if ch.Role == "table" || ch.Role == "grid" || ch.Role == "treegrid" || ch.Role == "LayoutTable" || hasTable(ch) {
			return true
		}
	}
	return false
}

// separatorOnly reports whether s is a short run of punctuation and symbols
// with no letter or digit.
func separatorOnly(s string) bool {
	if s == "" || len([]rune(s)) > 4 {
		return false
	}
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return false
		}
	}
	return true
}
