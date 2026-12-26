package agent

import (
	"context"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/browser/ax"
	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/internal/jsport"
	"github.com/adrianliechti/scout/js"
	"github.com/adrianliechti/scout/markdown"
)

// Click clicks the element with the given id.
func (s *Session) Click(ctx context.Context, id int) (Result, error) {
	t := s.Active()
	var what string
	var check error
	_ = t.do(func(c *browser.Context) error {
		n, err := t.node(c, id)
		if err != nil {
			check = err
			return nil
		}
		what = t.describe(c, n)
		a := ax.NewBuilder(c).Node(n)
		switch {
		case !c.IsVisible(n):
			check = fmt.Errorf("target hidden: %s is not visible; nothing was clicked", what)
		case a.States.Disabled:
			check = fmt.Errorf("target disabled: %s; nothing was clicked", what)
		case isTagName(n, "select"):
			check = fmt.Errorf("%s is a native <select>: use select with one of its options instead of clicking", what)
		case isTagName(n, "input") && strings.EqualFold(attr(n, "type"), "file"):
			check = fmt.Errorf("%s is a file input: uploading files is not supported", what)
		}
		return nil
	})
	if check != nil {
		return Result{}, check
	}
	return s.act(ctx, t, "click "+what, func(c *browser.Context) error {
		n, err := t.node(c, id)
		if err != nil {
			return err
		}
		c.Click(n)
		return nil
	})
}

var textInputTypes = map[string]bool{
	"": true, "text": true, "search": true, "email": true, "url": true, "tel": true, "password": true, "number": true,
}

var valueInputTypes = map[string]bool{
	"date": true, "datetime-local": true, "time": true, "month": true, "week": true, "color": true, "range": true,
}

// Type replaces the text of a field with text (select elements choose the
// option whose label or value matches). With submit, Enter is pressed after.
func (s *Session) Type(ctx context.Context, id int, text string, submit bool) (Result, error) {
	t := s.Active()
	var what, kind string
	var check error
	_ = t.do(func(c *browser.Context) error {
		n, err := t.node(c, id)
		if err != nil {
			check = err
			return nil
		}
		what = t.describe(c, n)
		a := ax.NewBuilder(c).Node(n)
		typ := strings.ToLower(attr(n, "type"))
		switch {
		case a.States.Disabled:
			check = fmt.Errorf("target disabled: %s; nothing was typed", what)
		case isTagName(n, "select"):
			kind = "select"
		case isTagName(n, "input") && valueInputTypes[typ]:
			kind = "value"
		case isTagName(n, "input") && (typ == "checkbox" || typ == "radio"):
			check = fmt.Errorf("%s is a %s: use click to toggle it", what, typ)
		case isTagName(n, "input") && typ == "file":
			check = fmt.Errorf("%s is a file input: uploading files is not supported", what)
		case isTagName(n, "input") && !textInputTypes[typ]:
			check = fmt.Errorf("%s is an input of type %s, which takes no text", what, typ)
		case isTagName(n, "input") || isTagName(n, "textarea"):
			if a.States.ReadOnly {
				check = fmt.Errorf("target is read-only: %s; nothing was typed", what)
			}
			kind = "text"
		case a.States.Editable || strings.EqualFold(attr(n, "contenteditable"), "true") || attr(n, "contenteditable") == "":
			if _, ok := getAttr(n, "contenteditable"); ok {
				kind = "editable"
			} else {
				check = fmt.Errorf("%s is not a text field; click it first if it opens one", what)
			}
		default:
			check = fmt.Errorf("%s is not a text field; click it first if it opens one", what)
		}
		return nil
	})
	if check != nil {
		return Result{}, check
	}
	if kind == "select" {
		return s.selectOption(ctx, t, id, text, what)
	}
	var shows string
	res, err := s.act(ctx, t, fmt.Sprintf("type %s into %s", quote(maskIf(text, what), 60), what), func(c *browser.Context) error {
		n, err := t.node(c, id)
		if err != nil {
			return err
		}
		c.Focus(n)
		switch kind {
		case "value":
			// as a pick from the control's picker: trusted input and change
			if err := c.CommitValue(n, text); err != nil {
				return err
			}
		case "editable":
			if err := c.ClearEditable(n); err != nil {
				return err
			}
			c.InsertText(text)
		default:
			// Select everything so the insertion replaces it.
			if _, err := helperCall(c, `function () { if (typeof this.select === 'function') this.select(); }`, n); err != nil {
				return err
			}
			if text == "" {
				if c.Value(n) != "" {
					c.KeyDown(browser.KeyInit{Key: "Backspace", Code: "Backspace", KeyCode: 8})
					c.KeyUp(browser.KeyInit{Key: "Backspace", Code: "Backspace", KeyCode: 8})
				}
				break
			}
			// All but the last character as one insertion, then a real key
			// event: autocompletes and pickers often react to key events.
			r := []rune(text)
			if len(r) > 1 {
				c.InsertText(string(r[:len(r)-1]))
			}
			k := keyFor(r[len(r)-1])
			c.KeyDown(k)
			c.KeyUp(k)
		}
		if submit {
			enter := browser.KeyInit{Key: "Enter", Code: "Enter", KeyCode: 13, Text: "\r"}
			c.KeyDown(enter)
			if !c.Disposed() {
				c.KeyUp(enter)
			}
		}
		if kind != "editable" && !submit && c.IsConnected(n) {
			shows = c.Value(n)
		}
		return nil
	})
	if err != nil {
		return res, err
	}
	if kind != "editable" && !submit && shows != text {
		if strings.Contains(what, "<") || isPasswordDesc(what) {
			res.Notes = append(res.Notes, "the field's value differs from the typed text (it may be formatted or limited)")
		} else {
			res.Notes = append(res.Notes, fmt.Sprintf("the field now shows %s, which differs from the typed text (formatting, a length limit, or an autocomplete)", quote(shows, 100)))
		}
	}
	return res, nil
}

func isPasswordDesc(what string) bool { return strings.Contains(strings.ToLower(what), "password") }

func maskIf(text, what string) string {
	if isPasswordDesc(what) {
		return strings.Repeat("•", len([]rune(text)))
	}
	return text
}

func getAttr(n *html.Node, k string) (string, bool) {
	for _, a := range n.Attr {
		if a.Namespace == "" && a.Key == k {
			return a.Val, true
		}
	}
	return "", false
}

// Select chooses the option of a native <select> whose label or value
// matches option (exact first, then case-insensitive, then substring).
func (s *Session) Select(ctx context.Context, id int, option string) (Result, error) {
	t := s.Active()
	var what string
	var check error
	_ = t.do(func(c *browser.Context) error {
		n, err := t.node(c, id)
		if err != nil {
			check = err
			return nil
		}
		what = t.describe(c, n)
		if !isTagName(n, "select") {
			check = fmt.Errorf("%s is not a native <select>: click it to open it, then click the option", what)
		}
		return nil
	})
	if check != nil {
		return Result{}, check
	}
	return s.selectOption(ctx, t, id, option, what)
}

const selectJS = `function (want) {
	const opts = Array.from(this.options);
	const label = o => (o.label || o.text || '').trim();
	const lw = want.trim().toLowerCase();
	const pick = opts.find(o => label(o) === want || o.value === want)
		|| opts.find(o => label(o).toLowerCase() === lw || o.value.toLowerCase() === lw)
		|| opts.find(o => label(o).toLowerCase().includes(lw));
	if (!pick) return {ok: false, options: opts.slice(0, 30).map(label), total: opts.length};
	if (pick.disabled) return {ok: false, disabled: label(pick)};
	return {ok: true, label: label(pick), option: pick};
}`

func (s *Session) selectOption(ctx context.Context, t *Tab, id int, option, what string) (Result, error) {
	var fail error
	var chosen string
	res, err := s.act(ctx, t, fmt.Sprintf("select %s in %s", quote(option, 60), what), func(c *browser.Context) error {
		n, err := t.node(c, id)
		if err != nil {
			return err
		}
		// the option is looked up in the private world, then picked natively
		w := c.PrivateWorld()
		v, err := w.CallFunction(selectJS, w.Wrap(n), js.Str(option))
		if err != nil {
			return err
		}
		o := jsport.ToObj(v)
		if jsport.Get(o, "ok").Truthy() {
			chosen = jsport.ToStr(jsport.Get(o, "label"))
			c.Focus(n)
			return c.PickOption(w.NodeOf(jsport.Get(o, "option")))
		}
		if d := jsport.Get(o, "disabled"); !d.IsUndefined() {
			fail = fmt.Errorf("option %q of %s is disabled", jsport.ToStr(d), what)
			return nil
		}
		var labels []string
		_ = jsport.ExportTo(jsport.Get(o, "options"), &labels)
		msg := fmt.Sprintf("no option matching %q in %s; options: %s", option, what, strings.Join(labels, " | "))
		if total := jsport.ToInt(jsport.Get(o, "total")); int(total) > len(labels) {
			msg += fmt.Sprintf(" | …(%d more)", int(total)-len(labels))
		}
		fail = errors.New(msg)
		return nil
	})
	if err == nil && fail != nil {
		return Result{}, fail
	}
	if err == nil && chosen != "" && chosen != option {
		res.Notes = append(res.Notes, fmt.Sprintf("selected option %q", chosen))
	}
	return res, err
}

// ---------------------------------------------------------------------------
// Keys

var namedKeys = map[string]browser.KeyInit{
	"enter":      {Key: "Enter", Code: "Enter", KeyCode: 13, Text: "\r"},
	"return":     {Key: "Enter", Code: "Enter", KeyCode: 13, Text: "\r"},
	"tab":        {Key: "Tab", Code: "Tab", KeyCode: 9},
	"escape":     {Key: "Escape", Code: "Escape", KeyCode: 27},
	"esc":        {Key: "Escape", Code: "Escape", KeyCode: 27},
	"backspace":  {Key: "Backspace", Code: "Backspace", KeyCode: 8},
	"delete":     {Key: "Delete", Code: "Delete", KeyCode: 46},
	"space":      {Key: " ", Code: "Space", KeyCode: 32, Text: " "},
	"arrowup":    {Key: "ArrowUp", Code: "ArrowUp", KeyCode: 38},
	"arrowdown":  {Key: "ArrowDown", Code: "ArrowDown", KeyCode: 40},
	"arrowleft":  {Key: "ArrowLeft", Code: "ArrowLeft", KeyCode: 37},
	"arrowright": {Key: "ArrowRight", Code: "ArrowRight", KeyCode: 39},
	"up":         {Key: "ArrowUp", Code: "ArrowUp", KeyCode: 38},
	"down":       {Key: "ArrowDown", Code: "ArrowDown", KeyCode: 40},
	"left":       {Key: "ArrowLeft", Code: "ArrowLeft", KeyCode: 37},
	"right":      {Key: "ArrowRight", Code: "ArrowRight", KeyCode: 39},
	"home":       {Key: "Home", Code: "Home", KeyCode: 36},
	"end":        {Key: "End", Code: "End", KeyCode: 35},
	"pageup":     {Key: "PageUp", Code: "PageUp", KeyCode: 33},
	"pagedown":   {Key: "PageDown", Code: "PageDown", KeyCode: 34},
	"insert":     {Key: "Insert", Code: "Insert", KeyCode: 45},
}

var modifierBits = map[string]int{"alt": 1, "option": 1, "control": 2, "ctrl": 2, "meta": 4, "cmd": 4, "command": 4, "shift": 8}

func keyFor(r rune) browser.KeyInit {
	k := browser.KeyInit{Key: string(r), Text: string(r)}
	switch {
	case r >= 'a' && r <= 'z':
		k.Code, k.KeyCode = "Key"+string(unicode.ToUpper(r)), int(unicode.ToUpper(r))
	case r >= 'A' && r <= 'Z':
		k.Code, k.KeyCode, k.Modifiers = "Key"+string(r), int(r), 8
	case r >= '0' && r <= '9':
		k.Code, k.KeyCode = "Digit"+string(r), int(r)
	case r == ' ':
		k.Code, k.KeyCode = "Space", 32
	case r == '\n' || r == '\r':
		return namedKeys["enter"]
	}
	return k
}

func parseKey(spec string) (browser.KeyInit, error) {
	parts := strings.Split(spec, "+")
	mods := 0
	for _, p := range parts[:len(parts)-1] {
		bit, ok := modifierBits[strings.ToLower(strings.TrimSpace(p))]
		if !ok {
			return browser.KeyInit{}, fmt.Errorf("unknown modifier %q in %q (use Control, Shift, Alt, Meta)", p, spec)
		}
		mods |= bit
	}
	last := parts[len(parts)-1]
	if last == "" && strings.HasSuffix(spec, "+") {
		last = "+"
	}
	var k browser.KeyInit
	if nk, ok := namedKeys[strings.ToLower(last)]; ok {
		k = nk
	} else if r := []rune(last); len(r) == 1 {
		k = keyFor(r[0])
	} else if len(last) >= 2 && (last[0] == 'F' || last[0] == 'f') && atoi(last[1:]) >= 1 && atoi(last[1:]) <= 12 {
		n := atoi(last[1:])
		k = browser.KeyInit{Key: "F" + last[1:], Code: "F" + last[1:], KeyCode: 111 + n}
	} else {
		return browser.KeyInit{}, fmt.Errorf("unknown key %q (examples: Enter, Escape, Tab, ArrowDown, Control+a)", last)
	}
	k.Modifiers |= mods
	if mods&(2|4) != 0 {
		k.Text = ""
	}
	return k, nil
}

func atoi(s string) int {
	v := 0
	if s == "" {
		return -1
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return -1
		}
		v = v*10 + int(r-'0')
	}
	return v
}

// Press sends keys to the focused element: one key or a space-separated
// sequence, each like "Enter", "Escape", "Tab", "ArrowDown" or "Control+a".
func (s *Session) Press(ctx context.Context, keys string) (Result, error) {
	var seq []browser.KeyInit
	for _, spec := range strings.Fields(keys) {
		k, err := parseKey(spec)
		if err != nil {
			return Result{}, err
		}
		seq = append(seq, k)
	}
	if len(seq) == 0 {
		return Result{}, errors.New("no keys given")
	}
	t := s.Active()
	return s.act(ctx, t, "press "+keys, func(c *browser.Context) error {
		for _, k := range seq {
			if k.Modifiers&2 != 0 && strings.EqualFold(k.Key, "a") {
				// Select all in the focused field, as Chrome's editing command does.
				_, _ = c.PrivateWorld().Evaluate(`(() => { const e = document.activeElement; if (e && typeof e.select === 'function') e.select(); })()`)
			}
			c.KeyDown(k)
			if c.Disposed() {
				return nil
			}
			c.KeyUp(k)
		}
		return nil
	})
}

// Scroll scrolls the page (id 0) or an element by a number of pages.
func (s *Session) Scroll(ctx context.Context, id int, down bool, pages float64) (Result, error) {
	if pages <= 0 {
		pages = 1
	}
	if !down {
		pages = -pages
	}
	t := s.Active()
	what := "page"
	return s.act(ctx, t, fmt.Sprintf("scroll %s %+.1f pages", what, pages), func(c *browser.Context) error {
		// a trusted wheel turn, which scrolls what a user's would
		_, vh := c.ViewportSize()
		if id == 0 {
			c.Wheel(nil, 0, math.Round(vh*pages))
			return nil
		}
		n, err := t.node(c, id)
		if err != nil {
			return err
		}
		h := vh
		if v, err := helperCall(c, `function () { return this.clientHeight; }`, n); err == nil && v.Truthy() {
			h = jsport.ToNum(v)
		}
		c.Wheel(n, 0, math.Round(h*pages))
		return nil
	})
}

// ---------------------------------------------------------------------------
// Evaluate

// Eval runs JavaScript in the page and returns its result as text (JSON when
// possible). A returned promise is awaited for up to timeout.
func (s *Session) Eval(ctx context.Context, src string, timeout time.Duration) (string, Result, error) {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	t := s.Active()
	var p *js.Object
	var out string
	var evalErr error
	res, err := s.act(ctx, t, "eval", func(c *browser.Context) error {
		v, err := c.Evaluate(src)
		if err != nil && strings.Contains(err.Error(), "Illegal return") {
			v, err = c.Evaluate("(function(){" + src + "\n})()")
		}
		if err != nil {
			evalErr = err
			return nil
		}
		if pr := v.Object(); pr != nil && pr.IsPromise() {
			p = pr
			return nil
		}
		out = format(c, v)
		return nil
	})
	if err != nil {
		return "", res, err
	}
	if evalErr != nil {
		return "", res, fmt.Errorf("JavaScript error: %v", evalErr)
	}
	if p != nil {
		deadline := time.Now().Add(timeout)
		for {
			var state js.PromiseState
			_ = t.do(func(c *browser.Context) error {
				state = jsport.PromiseState(p)
				switch state {
				case js.PromiseFulfilled:
					out = format(c, jsport.PromiseResult(p))
				case js.PromiseRejected:
					evalErr = fmt.Errorf("promise rejected: %s", c.FormatValue(jsport.PromiseResult(p), 2))
				}
				return nil
			})
			if state != js.PromisePending {
				break
			}
			if time.Now().After(deadline) {
				return "", res, fmt.Errorf("the promise did not settle within %s", timeout)
			}
			select {
			case <-ctx.Done():
				return "", res, ctx.Err()
			case <-time.After(20 * time.Millisecond):
			}
		}
		if evalErr != nil {
			return "", res, evalErr
		}
		t.settle(ctx)
	}
	const maxOut = 20000
	if len(out) > maxOut {
		out = out[:maxOut] + fmt.Sprintf("\n… (%d more characters)", len(out)-maxOut)
	}
	return out, res, nil
}

func format(c *browser.Context, v js.Value) string {
	if v.IsUndefined() {
		return "undefined"
	}
	if c.NodeOf(v) == nil {
		j, err := c.CallFunction(`function (v) {
			try { const s = JSON.stringify(v, null, 1); return s === undefined ? undefined : s; } catch (e) { return undefined; }
		}`, js.Undefined, v)
		if err == nil && !j.IsUndefined() && !j.IsUndefined() {
			return jsport.ToStr(j)
		}
	}
	return c.FormatValue(v, 3)
}

// ---------------------------------------------------------------------------
// Reading

// MarkdownOptions select the part of the page returned by Markdown.
type MarkdownOptions struct {
	StartFrom int    // byte offset into the full Markdown
	Max       int    // chunk size (default 20000)
	Links     bool   // include link URLs
	Images    bool   // include image URLs
	Selector  string // restrict to the first element matching this CSS selector
	// Meta starts the whole page's Markdown with front matter: its
	// title, site, author, publication date, language and description.
	// Not with a Selector.
	Meta bool
}

// Markdown returns the visible page content as Markdown, in chunks: next is
// the StartFrom of the following chunk (0 when this was the last).
func (s *Session) Markdown(ctx context.Context, o MarkdownOptions) (chunk string, next, total int, err error) {
	if o.Max <= 0 {
		o.Max = 20000
	}
	t := s.Active()
	var full string
	err = t.do(func(c *browser.Context) error {
		root, err := selectRoot(c, o.Selector)
		if err != nil {
			return err
		}
		full = markdown.Convert(c, root, markdown.Options{Links: o.Links, Images: o.Images, Meta: o.Meta && root == nil})
		return nil
	})
	if err != nil {
		return "", 0, 0, err
	}
	chunk, next = markdown.Chunk(full, o.StartFrom, o.Max)
	return chunk, next, len(full), nil
}

// selectRoot returns the first element matching selector, or nil (the whole
// page) when selector is empty.
func selectRoot(c *browser.Context, selector string) (*html.Node, error) {
	if selector == "" {
		return nil, nil
	}
	n, err := c.QuerySelector(c.Document(), selector)
	if err != nil {
		return nil, fmt.Errorf("invalid selector %q: %v", selector, err)
	}
	if n == nil {
		return nil, fmt.Errorf("no element matches %q", selector)
	}
	return n, nil
}

// Text returns the visible content of the page, or of the first element
// matching selector, as plain text.
func (t *Tab) Text(selector string) (string, error) {
	var out string
	err := t.do(func(c *browser.Context) error {
		root, err := selectRoot(c, selector)
		if err == nil {
			out = markdown.Convert(c, root, markdown.Options{Plain: true})
		}
		return err
	})
	return out, err
}

// HTML serializes the current DOM (after scripts ran), or the first element
// matching selector.
func (t *Tab) HTML(selector string) (string, error) {
	if selector == "" {
		return t.Page.HTML(), nil
	}
	var out string
	err := t.do(func(c *browser.Context) error {
		root, err := selectRoot(c, selector)
		if err == nil {
			out = c.OuterHTML(root)
		}
		return err
	})
	return out, err
}

func pageText(c *browser.Context) string {
	return markdown.Convert(c, nil, markdown.Options{Plain: true})
}

// SearchOptions configure Search.
type SearchOptions struct {
	Pattern       string
	Regex         bool
	CaseSensitive bool
	Context       int    // characters around each match (default 150)
	Scope         string // CSS selector to search in
	MaxResults    int    // default 25
}

// Search greps the visible text of the page and returns matches with context.
func (s *Session) Search(ctx context.Context, o SearchOptions) (string, error) {
	if o.Pattern == "" {
		return "", errors.New("empty pattern")
	}
	if o.Context <= 0 {
		o.Context = 150
	}
	if o.MaxResults <= 0 {
		o.MaxResults = 25
	}
	expr := o.Pattern
	if !o.Regex {
		expr = regexp.QuoteMeta(expr)
	}
	if !o.CaseSensitive {
		expr = "(?i)" + expr
	}
	re, err := regexp.Compile(expr)
	if err != nil {
		return "", fmt.Errorf("invalid regular expression: %v", err)
	}
	t := s.Active()
	var text string
	err = t.do(func(c *browser.Context) error {
		var root *html.Node
		if o.Scope != "" {
			n, err := c.QuerySelector(c.Document(), o.Scope)
			if err != nil {
				return fmt.Errorf("invalid selector %q: %v", o.Scope, err)
			}
			if n == nil {
				return fmt.Errorf("no element matches %q", o.Scope)
			}
			root = n
		}
		text = markdown.Convert(c, root, markdown.Options{Plain: true})
		return nil
	})
	if err != nil {
		return "", err
	}
	locs := re.FindAllStringIndex(text, -1)
	if len(locs) == 0 {
		return fmt.Sprintf("no matches for %q on this page", o.Pattern), nil
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "%d matches for %q", len(locs), o.Pattern)
	if len(locs) > o.MaxResults {
		fmt.Fprintf(&sb, " (showing %d)", o.MaxResults)
	}
	sb.WriteString(":\n")
	for i, l := range locs {
		if i >= o.MaxResults {
			break
		}
		a, b := max(0, l[0]-o.Context), min(len(text), l[1]+o.Context)
		for a > 0 && !isRuneStart(text[a]) {
			a--
		}
		for b < len(text) && !isRuneStart(text[b]) {
			b++
		}
		snip := strings.Join(strings.Fields(text[a:l[0]]+"«"+text[l[0]:l[1]]+"»"+text[l[1]:b]), " ")
		pre, post := "", ""
		if a > 0 {
			pre = "…"
		}
		if b < len(text) {
			post = "…"
		}
		fmt.Fprintf(&sb, "%d. %s%s%s\n", i+1, pre, snip, post)
	}
	return sb.String(), nil
}

func isRuneStart(b byte) bool { return b&0xC0 != 0x80 }

// Find lists elements matching a CSS selector, giving each an [id] usable
// with Click, Type and Select.
func (s *Session) Find(ctx context.Context, selector string, attrs []string, maxResults int) (string, error) {
	if maxResults <= 0 {
		maxResults = 50
	}
	t := s.Active()
	var sb strings.Builder
	err := t.do(func(c *browser.Context) error {
		nodes, err := c.QuerySelectorAll(c.Document(), selector)
		if err != nil {
			return fmt.Errorf("invalid selector %q: %v", selector, err)
		}
		if len(nodes) == 0 {
			fmt.Fprintf(&sb, "no elements match %q", selector)
			return nil
		}
		fmt.Fprintf(&sb, "%d elements match %q", len(nodes), selector)
		if len(nodes) > maxResults {
			fmt.Fprintf(&sb, " (showing %d)", maxResults)
		}
		sb.WriteString(":\n")
		var ids []int
		md := markdown.New(c)
		for i, n := range nodes {
			if i >= maxResults {
				break
			}
			id, _ := t.idFor(c, n)
			ids = append(ids, id)
			fmt.Fprintf(&sb, "[%d] <%s", id, strings.ToLower(n.Data))
			show := attrs
			if len(show) == 0 {
				show = []string{"id", "class", "name", "type", "href", "role", "aria-label", "placeholder", "value", "title", "alt", "src"}
			}
			for _, k := range show {
				if v, ok := getAttr(n, k); ok {
					fmt.Fprintf(&sb, " %s=%s", k, quote(v, 80))
				}
			}
			sb.WriteString(">")
			if !c.IsVisible(n) {
				sb.WriteString(" (hidden)")
			}
			if txt := oneLine(md.Convert(n, markdown.Options{Plain: true}), 120); txt != "" {
				sb.WriteString(" " + quote(txt, 120))
			}
			sb.WriteByte('\n')
		}
		t.markShown(ids)
		return nil
	})
	return sb.String(), err
}

// ScreenshotOptions say what Screenshot captures.
type ScreenshotOptions struct {
	ID       int  // an element id from the state (0: the viewport)
	FullPage bool // the whole page, at most MaxHeight CSS px tall
	// Format is "png" or "jpeg" (default: png, jpeg for full pages);
	// Quality is the JPEG quality (default 80).
	Format  string
	Quality int
	// MaxHeight caps full-page captures (default 8000 CSS px).
	MaxHeight float64
}

// Screenshot renders the active tab. It returns the encoded image and its
// MIME type.
func (s *Session) Screenshot(ctx context.Context, o ScreenshotOptions) ([]byte, string, error) {
	t := s.Active()
	bo := browser.ScreenshotOptions{Format: o.Format, Quality: o.Quality, FullPage: o.FullPage, MaxHeight: o.MaxHeight}
	if bo.Format == "" {
		bo.Format = "png"
		if o.FullPage {
			bo.Format = "jpeg"
		}
	}
	if bo.Format == "jpg" {
		bo.Format = "jpeg"
	}
	if bo.Format != "png" && bo.Format != "jpeg" {
		return nil, "", fmt.Errorf("unknown image format %q (png or jpeg)", o.Format)
	}
	if bo.Quality <= 0 {
		bo.Quality = 80
	}
	if bo.MaxHeight <= 0 {
		bo.MaxHeight = 8000
	}
	if o.ID > 0 {
		err := t.do(func(c *browser.Context) error {
			n, err := t.node(c, o.ID)
			bo.Element = n
			return err
		})
		if err != nil {
			return nil, "", err
		}
	}
	data, err := t.Page.Screenshot(ctx, bo)
	if err != nil {
		return nil, "", err
	}
	return data, "image/" + bo.Format, nil
}
