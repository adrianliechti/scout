package devtools

import (
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/internal/jsport"
	"github.com/adrianliechti/scout/js"
)

// consoleMessage is a message of the console.
type consoleMessage struct {
	Seq int64 `json:"seq"`
	// Source is console (a console method), exception (uncaught),
	// network (a request failed) or navigation (with the log preserved).
	Source string `json:"source"`
	// Level is log, info, warning, error or debug.
	Level string `json:"level"`
	// Type is the console method's, as Chrome's DevTools protocol names
	// them: log, dir, table, trace, assert, count, timeEnd, startGroup,
	// startGroupCollapsed, endGroup, clear...
	Type  string          `json:"type"`
	Text  string          `json:"text"`
	Args  []*remoteObject `json:"args,omitzero"`
	Table *consoleTable   `json:"table,omitzero"`
	URL   string          `json:"url,omitzero"`
	Stack string          `json:"stack,omitzero"`
	Time  float64         `json:"time"`

	group string // of its objects
}

// newGroup names the objects of a message. (The page and its workers log at
// the same time.)
func (in *Inspector) newGroup() string {
	in.mu.Lock()
	defer in.mu.Unlock()
	in.groupSeq++
	return "c" + strconv.FormatInt(in.groupSeq, 10)
}

// consoleTable is console.table's table: its columns, the first the rows'
// index, and its rows' cells (nil where a row has no such column).
type consoleTable struct {
	Columns []string             `json:"columns"`
	Rows    [][]*propertyPreview `json:"rows"`
}

func (in *Inspector) consoleEvent(e browser.ConsoleEvent) {
	c := e.Context
	if c == nil {
		return
	}
	m := &consoleMessage{Source: "console", Type: e.Level, Level: "log", Text: e.Text, Time: ms(e.Time)}
	switch e.Level {
	case "warning", "error", "info", "debug":
		m.Level = e.Level
	case "assert":
		m.Level = "error"
	case "trace":
		m.Level = "debug"
	case "clear":
		in.clearConsole(true)
		return
	}
	m.group = in.newGroup()
	for _, a := range e.Args {
		m.Args = append(m.Args, in.remote(c, a, m.group, true))
	}
	if e.Level == "table" && len(e.Args) > 0 {
		var cols js.Value
		if len(e.Args) > 1 {
			cols = e.Args[1]
		}
		m.Table = in.table(c, e.Args[0], cols)
	}
	in.addMessage(m)
}

func (in *Inspector) exceptionEvent(e browser.ExceptionEvent) {
	m := &consoleMessage{Source: "exception", Type: "error", Level: "error", URL: e.URL, Time: ms(time.Now())}
	// The browser already prefixes unhandled promise rejections.
	m.Text = e.Message
	if !strings.HasPrefix(m.Text, "Uncaught (in promise) ") {
		m.Text = "Uncaught " + m.Text
	}
	if s := e.Stack; s != "" {
		// the stack, without the message it may start with
		ls := lines(s)
		if len(ls) > 0 && !strings.HasPrefix(strings.TrimSpace(ls[0]), "at ") {
			ls = ls[1:]
		}
		m.Stack = strings.Join(ls, "\n")
	}
	if c := e.Context; c != nil && !e.Value.IsUndefined() {
		m.group = in.newGroup()
		ro := in.remote(c, e.Value, m.group, true)
		if ro.Subtype != "error" {
			m.Args = []*remoteObject{ro}
		}
	}
	in.addMessage(m)
}

func (in *Inspector) addMessage(m *consoleMessage) {
	in.mu.Lock()
	in.addMessageLocked(m)
	in.mu.Unlock()
}

func (in *Inspector) addMessageLocked(m *consoleMessage) {
	in.msgSeq++
	m.Seq = in.msgSeq
	if m.Time == 0 {
		m.Time = ms(time.Now())
	}
	in.msgs = append(in.msgs, m)
	if over := len(in.msgs) - in.opts.MaxMessages; over > 0 {
		for _, old := range in.msgs[:over] {
			in.releaseGroupLocked(old.group)
		}
		in.msgs = append(in.msgs[:0:0], in.msgs[over:]...)
	}
	in.emitLocked("Console.messageAdded", m)
}

func (in *Inspector) clearMessagesLocked() {
	for _, m := range in.msgs {
		in.releaseGroupLocked(m.group)
	}
	in.releaseGroupLocked("eval")
	in.msgs = nil
}

// clearConsole clears the console's messages (byPage: console.clear()).
func (in *Inspector) clearConsole(byPage bool) {
	in.mu.Lock()
	defer in.mu.Unlock()
	in.clearMessagesLocked()
	in.emitLocked("Console.cleared", map[string]any{"byPage": byPage})
}

// table builds console.table's table of data: its rows are data's
// properties (or a Map's or Set's entries), its columns the properties of
// the rows that are objects, or cols.
func (in *Inspector) table(c *browser.Context, data, cols js.Value) *consoleTable {
	o := data.Object()
	if o == nil {
		return nil
	}
	const maxRows = 1000
	var only []string
	if co := cols.Object(); co != nil && co.IsArray() {
		for _, p := range co.PeekOwnProperties() {
			if !p.Accessor && p.Name != "length" {
				if s, ok := p.Value.AsString(); ok {
					only = append(only, s)
				}
			}
		}
	}
	type row struct {
		index string
		v     js.Value
	}
	var rows []row
	if keys, vals, ok := o.PeekEntries(); ok {
		for i, k := range keys {
			v := k
			if vals != nil {
				v = vals[i]
			}
			rows = append(rows, row{strconv.Itoa(i), v})
		}
	} else {
		for _, p := range o.PeekOwnProperties() {
			if !p.Enumerable || p.Symbol || p.Accessor {
				continue
			}
			rows = append(rows, row{p.Name, p.Value})
		}
	}
	if len(rows) > maxRows {
		rows = rows[:maxRows]
	}
	t := &consoleTable{Columns: []string{"(index)"}}
	colIdx := map[string]int{}
	values := false
	cells := make([]map[string]*propertyPreview, len(rows))
	for i, r := range rows {
		cells[i] = map[string]*propertyPreview{}
		ro := r.v.Object()
		if ro == nil || ro.IsCallable() || c.NodeOf(r.v) != nil {
			p := in.previewValue(c, "", r.v)
			cells[i]["\x00"] = &p
			values = true
			continue
		}
		for _, p := range ro.PeekOwnProperties() {
			if !p.Enumerable || p.Symbol || p.Accessor || ro.IsArray() && p.Name == "length" {
				continue
			}
			if only != nil && !contains(only, p.Name) {
				continue
			}
			if _, ok := colIdx[p.Name]; !ok {
				colIdx[p.Name] = len(t.Columns)
				t.Columns = append(t.Columns, p.Name)
			}
			pv := in.previewValue(c, p.Name, p.Value)
			cells[i][p.Name] = &pv
		}
	}
	if values {
		t.Columns = append(t.Columns, "Value")
	}
	for i, r := range rows {
		cs := make([]*propertyPreview, len(t.Columns))
		cs[0] = &propertyPreview{Type: "string", Value: r.index}
		for name, p := range cells[i] {
			if name == "\x00" {
				cs[len(cs)-1] = p
			} else {
				cs[colIdx[name]] = p
			}
		}
		t.Rows = append(t.Rows, cs)
	}
	return t
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// Evaluation

func init() {
	methods["Console.clear"] = func(f *Frontend, r *request) (any, error) {
		f.in.clearConsole(false)
		return nil, nil
	}
	methods["Console.setPreserveLog"] = func(f *Frontend, r *request) (any, error) {
		p, err := decode[struct{ Enabled bool }](r)
		if err != nil {
			return nil, err
		}
		f.in.mu.Lock()
		f.in.preserveConsole = p.Enabled
		f.in.mu.Unlock()
		return nil, nil
	}

	// Console.evaluate runs the console's input in the page's main world:
	// a script, so that its declarations stay for the next input, or,
	// when it awaits, the body of an async function. The console's
	// command line API ($0, $_, $, $$, inspect, keys, values, dir, clear,
	// copy) is there while it runs, where the page has no such globals.
	methods["Console.evaluate"] = func(f *Frontend, r *request) (any, error) {
		p, err := decode[struct{ Expression string }](r)
		if err != nil {
			return nil, err
		}
		in := f.in
		err = in.onPage(func(c *browser.Context) error {
			in.evaluate(f, r.ID, c.MainWorld(), p.Expression)
			return nil
		})
		if err != nil {
			return nil, err
		}
		return nil, errAsync
	}
}

// evaluate evaluates src on the page's loop and replies to request id.
func (in *Inspector) evaluate(f *Frontend, id int64, c *browser.Context, src string) {
	cleanup := in.installCommandLineAPI(f, c)
	v, err, async := in.run(c, src)
	cleanup()
	result := func(v js.Value) {
		in.mu.Lock()
		in.lastEval = v
		in.mu.Unlock()
		f.reply(id, map[string]any{"result": in.remote(c, v, "eval", true)}, nil)
	}
	threw := func(ex *remoteObject) {
		f.reply(id, map[string]any{"exception": ex}, nil)
	}
	if err != nil {
		threw(in.thrown(c, err, "eval"))
		return
	}
	if !async {
		result(v)
		return
	}
	// the async function's promise
	po := v.Object()
	if po == nil || !po.IsPromise() {
		result(v)
		return
	}
	switch st, res := po.PromiseState(); st {
	case js.PromiseFulfilled:
		result(res)
		return
	case js.PromiseRejected:
		po.MarkHandled()
		threw(in.remote(c, res, "eval", true))
		return
	}
	vm := c.VM()
	onFul := jsport.NewFn(vm, "", func(call *js.Call) (js.Value, error) {
		result(call.Arg(0))
		return js.Undefined, nil
	})
	onRej := jsport.NewFn(vm, "", func(call *js.Call) (js.Value, error) {
		threw(in.remote(c, call.Arg(0), "eval", true))
		return js.Undefined, nil
	})
	if then := in.pristineOf(c).then; then.IsCallable() {
		if _, err := then.Object().Call(v, onFul, onRej); err == nil {
			return
		}
	}
	result(v)
}

var awaitWord = regexp.MustCompile(`\bawait\b`)

// run runs the console's input: an object literal in braces as an
// expression, input that awaits as the body of an async function (else a
// script, as await is a name in a script).
func (in *Inspector) run(c *browser.Context, src string) (v js.Value, err error, async bool) {
	t := strings.TrimSpace(src)
	if awaitWord.MatchString(src) {
		if v, err := c.Evaluate("(async () => (" + src + "\n))()"); !isSyntaxError(err) {
			return v, err, true
		}
		if v, err := c.Evaluate("(async () => {" + src + "\n})()"); !isSyntaxError(err) {
			return v, err, true
		}
	}
	if strings.HasPrefix(t, "{") && strings.HasSuffix(t, "}") {
		if v, err := c.Evaluate("(" + src + "\n)"); !isSyntaxError(err) {
			return v, err, false
		}
	}
	v, err = c.Evaluate(src)
	return v, err, false
}

func isSyntaxError(err error) bool {
	return err != nil && strings.HasPrefix(err.Error(), "SyntaxError")
}

// installCommandLineAPI defines the console's functions on the global
// object, where the page has no such properties, and returns a function
// that removes them.
func (in *Inspector) installCommandLineAPI(f *Frontend, c *browser.Context) func() {
	g := c.VM().Global()
	vm := c.VM()
	var added []string
	def := func(name string, v js.Value) {
		if _, _, found := g.Peek(name); found {
			return
		}
		if jsport.DefineData(g, name, v, true, true, false) == nil {
			added = append(added, name)
		}
	}
	fn := func(name string, impl func(call *js.Call) (js.Value, error)) {
		def(name, jsport.NewFn(vm, name, impl))
	}
	in.mu.Lock()
	last := in.lastEval
	in.mu.Unlock()
	selected := f.dom.selectedNode(c)
	if selected != nil {
		def("$0", c.Wrap(selected))
	} else {
		def("$0", js.Undefined)
	}
	def("$_", last)
	root := func(call *js.Call) *html.Node {
		if n := c.NodeOf(call.Arg(1)); n != nil {
			return n
		}
		return c.Document()
	}
	fn("$", func(call *js.Call) (js.Value, error) {
		n, err := c.QuerySelector(root(call), call.String(0))
		if err != nil {
			return js.Undefined, err
		}
		if n == nil {
			return js.Null, nil
		}
		return c.Wrap(n), nil
	})
	fn("$$", func(call *js.Call) (js.Value, error) {
		ns, err := c.QuerySelectorAll(root(call), call.String(0))
		if err != nil {
			return js.Undefined, err
		}
		vals := make([]js.Value, len(ns))
		for i, n := range ns {
			vals[i] = c.Wrap(n)
		}
		return vm.NewArray(vals...).Value(), nil
	})
	fn("inspect", func(call *js.Call) (js.Value, error) {
		if n := c.NodeOf(call.Arg(0)); n != nil {
			f.dom.reveal(c, n, true)
		}
		return js.Undefined, nil
	})
	fn("clear", func(call *js.Call) (js.Value, error) {
		in.clearConsole(false)
		return js.Undefined, nil
	})
	fn("copy", func(call *js.Call) (js.Value, error) {
		v := call.Arg(0)
		text := ""
		if s, ok := v.AsString(); ok {
			text = s
		} else if n := c.NodeOf(v); n != nil {
			text = c.OuterHTML(n)
		} else if s, err := c.CallFunction("function (v) { try { return JSON.stringify(v, null, 2) } catch (e) { return String(v) } }", js.Undefined, v); err == nil {
			text = s.String()
		}
		f.event("Console.copy", map[string]any{"text": text})
		return js.Undefined, nil
	})
	for _, name := range []string{"keys", "values"} {
		name := name
		fn(name, func(call *js.Call) (js.Value, error) {
			return c.CallFunction("function (o) { return Object."+name+"(o) }", js.Undefined, call.Arg(0))
		})
	}
	fn("dir", func(call *js.Call) (js.Value, error) {
		return c.CallFunction("function (...a) { console.dir(...a) }", js.Undefined, call.Args()...)
	})
	return func() {
		for _, name := range added {
			_ = g.Delete(name)
		}
	}
}

var errNoNode = errors.New("no such node")
