package htmlparse

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"golang.org/x/net/html/atom"
)

// This file adds incremental parsing to the x/net/html parser: input arrives
// in chunks (document.write, the HTML streaming methods), the parser runs as
// far as the input allows, stops after each script end tag so that the
// caller can run the script (which may insert input at the insertion
// point), and reports its tree mutations to hooks so that the caller can
// mirror them into a live DOM.

// Hooks observe the tree mutations of a parser. Insert is called after the
// parser inserted n into parent before ref (appended when ref is nil); n is
// either new or was removed from its parent before (Remove). AppendText
// reports text appended to an existing Text node; AddAttrs, attributes
// added to an existing element (<html> and <body> start tags).
type Hooks struct {
	Insert     func(parent, n, ref *Node)
	Remove     func(parent, n *Node)
	AppendText func(n *Node, s string)
	AddAttrs   func(n *Node, attrs []Attribute)
	// FormAssociate associates a form-associated element the parser just
	// inserted with the form of the form element pointer (it need not be
	// the element's ancestor: <table><form><tr><td><input>).
	FormAssociate func(n, form *Node)
}

func (p *parser) appendChild(parent, n *Node) {
	if pt := p.patches[parent]; pt != nil {
		p.insertBefore(pt.parent, n, pt.ref)
		return
	}
	parent.AppendChild(n)
	if p.hooks != nil && p.hooks.Insert != nil {
		p.hooks.Insert(parent, n, nil)
	}
}

func (p *parser) insertBefore(parent, n, ref *Node) {
	if pt := p.patches[parent]; pt != nil {
		if ref == nil || ref.Parent != pt.parent {
			ref = pt.ref
		}
		parent = pt.parent
	}
	parent.InsertBefore(n, ref)
	if p.hooks != nil && p.hooks.Insert != nil {
		p.hooks.Insert(parent, n, ref)
	}
}

func (p *parser) removeChild(parent, n *Node) {
	parent.RemoveChild(n)
	if p.hooks != nil && p.hooks.Remove != nil {
		p.hooks.Remove(parent, n)
	}
}

// reparentChildren reparents all of src's child nodes to dst.
func (p *parser) reparentChildren(dst, src *Node) {
	for {
		child := src.FirstChild
		if child == nil {
			break
		}
		p.removeChild(src, child)
		p.appendChild(dst, child)
	}
}

// skipLF drops the newline that follows a <pre>, <listing> or <textarea>
// start tag. It reports whether the whole token is dropped.
func (p *parser) skipLF() bool {
	if !p.ignoreLF {
		return false
	}
	p.ignoreLF = false
	if p.tok.Type != TextToken || !strings.HasPrefix(p.tok.Data, "\n") {
		return false
	}
	p.tok.Data = p.tok.Data[1:]
	return p.tok.Data == ""
}

// errNeedMore is what the input feed returns when the input available so
// far is exhausted but more may follow.
var errNeedMore = errors.New("htmlparse: need more input")

// feed is the unread input of an incremental parser. ips are the insertion
// points of the scripts running (innermost last): reads stop at the
// innermost one, and input written by the running script goes there.
type feed struct {
	buf    []byte
	ips    []int
	closed bool // the input ends after buf
}

func (f *feed) Read(b []byte) (int, error) {
	end := len(f.buf)
	if k := len(f.ips); k > 0 && f.ips[k-1] < end {
		end = f.ips[k-1]
	}
	if end == 0 {
		if f.closed && len(f.ips) == 0 && len(f.buf) == 0 {
			return 0, io.EOF
		}
		return 0, errNeedMore
	}
	n := copy(b, f.buf[:end])
	f.buf = f.buf[n:]
	for i := range f.ips {
		if f.ips[i] -= n; f.ips[i] < 0 {
			f.ips[i] = 0
		}
	}
	return n, nil
}

// insert adds input at the innermost insertion point, or at the end.
func (f *feed) insert(s string) {
	k := len(f.ips)
	if k == 0 {
		f.buf = append(f.buf, s...)
		return
	}
	ip := f.ips[k-1]
	b := make([]byte, 0, len(f.buf)+len(s))
	f.buf = append(append(append(b, f.buf[:ip]...), s...), f.buf[ip:]...)
	for i := range f.ips {
		if f.ips[i] >= ip {
			f.ips[i] += len(s)
		}
	}
}

// suspend handles a token that the end of the available input cut short:
// the part of a text token that more input can't change is kept (it reports
// true), anything else is unread to be tokenized again with more input.
// rawTag is the tokenizer's rawTag before the token.
func (z *Tokenizer) suspend(rawTag string) bool {
	keep := z.raw.start
	if z.tt == TextToken && z.data.start == z.raw.start { // not CDATA
		b := z.buf[z.raw.start:z.raw.end]
		cut := len(b)
		switch rawTag {
		case "":
			// A '<' that may start a tag, comment or doctype.
			if i := strings.LastIndexByte(string(b), '<'); i >= 0 {
				if i+1 == len(b) || isMarkupStart(b[i+1]) {
					cut = i
				}
			}
			// A character reference that more input may extend.
			if i := strings.LastIndexByte(string(b[:cut]), '&'); i >= 0 && cut-i <= 40 && isRefTail(b[i+1:cut]) {
				cut = i
			}
		case "plaintext":
		case "script":
			cut = 0 // script data waits for its end tag (its escape states)
		default:
			// RCDATA and RAWTEXT end at an end tag: text before a '<' is final.
			if i := strings.LastIndexByte(string(b), '<'); i >= 0 {
				cut = i
			}
			if rawTag == "textarea" || rawTag == "title" {
				if i := strings.LastIndexByte(string(b[:cut]), '&'); i >= 0 && cut-i <= 40 && isRefTail(b[i+1:cut]) {
					cut = i
				}
			}
		}
		if cut > 0 && b[cut-1] == '\r' {
			cut-- // a CR LF pair is one newline
		}
		keep = z.raw.start + cut
	}
	z.err, z.readErr = nil, nil
	if keep > z.raw.start {
		z.raw.end, z.data.end = keep, keep
		if rawTag != "" {
			z.rawTag = rawTag
		}
		return true
	}
	z.raw.end = z.raw.start
	z.data.start, z.data.end = z.raw.start, z.raw.start
	z.rawTag = rawTag
	z.tt = ErrorToken
	return false
}

func isMarkupStart(c byte) bool {
	return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || c == '/' || c == '!' || c == '?'
}

func isRefTail(b []byte) bool {
	for _, c := range b {
		if !('a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' || c == '#') {
			return false
		}
	}
	return true
}

// unread moves the input the tokenizer buffered past the current token back
// to the front of the feed.
func (z *Tokenizer) unread(f *feed) {
	rest := z.buf[z.raw.end:]
	if len(rest) == 0 {
		return
	}
	f.buf = append(append([]byte(nil), rest...), f.buf...)
	for i := range f.ips {
		f.ips[i] += len(rest)
	}
	z.buf = z.buf[:z.raw.end]
}

// Parser is an incremental HTML parser.
type Parser struct {
	p     *parser
	f     *feed
	done  bool
	pause bool // (Pause)
	err   error
}

// NewParser returns an incremental parser for a document.
func NewParser(hooks *Hooks, scripting bool) *Parser {
	if hooks == nil {
		hooks = &Hooks{} // also makes text appends direct
	}
	f := &feed{}
	p := &parser{
		tokenizer:  NewTokenizer(f),
		doc:        &Node{Type: DocumentNode},
		scripting:  scripting,
		framesetOK: true,
		im:         initialIM,
		hooks:      hooks,
	}
	return &Parser{p: p, f: f}
}

// NewFragmentParser returns an incremental parser for a fragment parsed in
// the context of element context. Root returns the element the fragment's
// nodes are inserted into.
func NewFragmentParser(context *Node, hooks *Hooks, scripting bool) (*Parser, error) {
	if context == nil || context.Type != ElementNode {
		return nil, errors.New("htmlparse: fragment context is not an element")
	}
	if hooks == nil {
		hooks = &Hooks{}
	}
	if context.DataAtom != atom.Lookup([]byte(context.Data)) {
		return nil, fmt.Errorf("htmlparse: inconsistent Node: DataAtom=%q, Data=%q", context.DataAtom, context.Data)
	}
	f := &feed{}
	p := &parser{
		doc:       &Node{Type: DocumentNode},
		scripting: scripting,
		fragment:  true,
		context:   context,
	}
	if context.Namespace != "" {
		p.tokenizer = NewTokenizer(f)
	} else {
		p.tokenizer = NewTokenizerFragment(f, context.DataAtom.String())
	}
	root := &Node{Type: ElementNode, DataAtom: atom.Html, Data: atom.Html.String()}
	p.doc.AppendChild(root)
	p.oe = nodeStack{root}
	if context.DataAtom == atom.Template {
		p.templateStack = append(p.templateStack, inTemplateIM)
	}
	p.resetInsertionMode()
	for n := context; n != nil; n = n.Parent {
		if n.Type == ElementNode && n.DataAtom == atom.Form {
			p.form = n
			break
		}
	}
	p.hooks = hooks
	return &Parser{p: p, f: f}, nil
}

// Document returns the document node the parser builds.
func (ps *Parser) Document() *Node { return ps.p.doc }

// Root returns the element a fragment parser inserts top-level nodes into.
func (ps *Parser) Root() *Node { return ps.p.doc.FirstChild }

// Write adds input at the end.
func (ps *Parser) Write(s string) { ps.f.buf = append(ps.f.buf, s...) }

// Close ends the input.
func (ps *Parser) Close() { ps.f.closed = true }

// Done reports whether the parser has reached the end of the input.
func (ps *Parser) Done() bool { return ps.done }

// Err returns the error that stopped the parser, if any.
func (ps *Parser) Err() error { return ps.err }

// EnterScript sets an insertion point right after the script end tag just
// parsed: Insert adds input there and Pump stops there, until LeaveScript.
func (ps *Parser) EnterScript() {
	ps.p.tokenizer.unread(ps.f)
	ps.f.ips = append(ps.f.ips, 0)
}

// LeaveScript removes the insertion point of EnterScript.
func (ps *Parser) LeaveScript() {
	if k := len(ps.f.ips); k > 0 {
		ps.f.ips = ps.f.ips[:k-1]
	}
}

// Insert adds input at the insertion point (a script's document.write), or
// at the end when no script runs.
func (ps *Parser) Insert(s string) { ps.f.insert(s) }

// Pump parses the available input. It returns the script element whose end
// tag it parsed last, to be run before pumping again, or nil once the
// input is exhausted or the parser is done.
func (ps *Parser) Pump() (script *Node) {
	script, _ = ps.PumpLimit(0)
	return script
}

// PumpLimit is Pump stopping after max tokens (0: no limit), with paused
// set, when the input goes on: the caller pumps again later.
func (ps *Parser) PumpLimit(max int) (script *Node, paused bool) {
	p := ps.p
	defer func() {
		if r := recover(); r != nil {
			ps.done, ps.err = true, fmt.Errorf("%v", r)
			script, paused = nil, false
		}
	}()
	ps.pause = false
	for count := 0; !ps.done; count++ {
		if max > 0 && count >= max {
			return nil, true
		}
		n := p.oe.top()
		p.tokenizer.AllowCDATA(n != nil && n.Namespace != "")
		rawTag := p.tokenizer.rawTag
		p.tokenizer.Next()
		if p.tokenizer.err == errNeedMore && !p.tokenizer.suspend(rawTag) {
			return nil, false
		}
		p.tok = p.tokenizer.Token()
		if p.tok.Type == ProcessingInstructionToken {
			p.tok.Type = CommentToken
		}
		if p.tok.Type == ErrorToken {
			ps.done = true
		}
		if p.skipLF() {
			continue
		}
		p.parseCurrentToken()
		if s := p.scriptEnded; s != nil {
			p.scriptEnded = nil
			return s, false
		}
		if ps.pause {
			return nil, true
		}
	}
	return nil, false
}

// Pause has PumpLimit stop after the token that it parses now, as after
// max tokens.
func (ps *Parser) Pause() { ps.pause = true }

// OpenElements returns the stack of open elements.
func (ps *Parser) OpenElements() []*Node { return ps.p.oe }

// Speculate returns a parser for the speculative HTML parser (the preload
// scanner): it parses a copy of the input not parsed yet, starting in this
// parser's state, without running scripts. Its tree is a skeleton copy of
// this parser's: the nodes the parser refers to (open elements, active
// formatting elements, head and form elements) and their ancestors, not
// necessarily in their order. The copy is independent of p: it may be
// parsed on another goroutine. hooks observe the speculative tree.
func (ps *Parser) Speculate(hooks *Hooks) *Parser {
	if hooks == nil {
		hooks = &Hooks{}
	}
	p := ps.p
	z := p.tokenizer
	input := make([]byte, 0, len(z.buf)-z.raw.end+len(ps.f.buf))
	input = append(append(input, z.buf[z.raw.end:]...), ps.f.buf...)
	f := &feed{buf: input, closed: true}

	doc := &Node{Type: DocumentNode}
	m := map[*Node]*Node{p.doc: doc}
	var clone func(n *Node) *Node
	clone = func(n *Node) *Node {
		if n == nil || n.Type == scopeMarkerNode {
			return n
		}
		if c, ok := m[n]; ok {
			return c
		}
		c := &Node{Type: n.Type, DataAtom: n.DataAtom, Data: n.Data, Namespace: n.Namespace, Attr: append([]Attribute(nil), n.Attr...)}
		m[n] = c
		if n.Parent != nil {
			clone(n.Parent).AppendChild(c)
		}
		return c
	}
	cloneStack := func(s nodeStack) nodeStack {
		out := make(nodeStack, len(s))
		for i, n := range s {
			out[i] = clone(n)
		}
		return out
	}
	q := &parser{
		tokenizer:           NewTokenizer(f),
		hasSelfClosingToken: p.hasSelfClosingToken,
		doc:                 doc,
		oe:                  cloneStack(p.oe),
		afe:                 cloneStack(p.afe),
		head:                clone(p.head),
		form:                clone(p.form),
		scripting:           p.scripting,
		framesetOK:          p.framesetOK,
		templateStack:       append(insertionModeStack(nil), p.templateStack...),
		im:                  p.im,
		originalIM:          p.originalIM,
		fosterParenting:     p.fosterParenting,
		quirks:              p.quirks,
		fragment:            p.fragment,
		context:             clone(p.context),
		hooks:               hooks,
		ignoreLF:            p.ignoreLF,
		headInHead:          p.headInHead,
		tableText:           p.tableText,
		tableTextIM:         p.tableTextIM,
	}
	for k, pt := range p.patches {
		if q.patches == nil {
			q.patches = map[*Node]*patch{}
		}
		cp := *pt
		cp.parent, cp.ref = clone(pt.parent), clone(pt.ref)
		cp.markers = cloneStack(pt.markers)
		q.patches[clone(k)] = &cp
	}
	q.tokenizer.rawTag = z.rawTag
	q.tokenizer.maxBuf = z.maxBuf
	return &Parser{p: q, f: f, done: ps.done}
}
