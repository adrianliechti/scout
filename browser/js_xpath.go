package browser

// DOM XPath bindings: XPathEvaluator, XPathExpression, XPathResult and the
// Document methods evaluate/createExpression/createNSResolver. The classes
// are written in xpath.js on top of the native helpers installed here; the
// engine is xpath.go.

import (
	_ "embed"
	"fmt"
	"math"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
)

//go:embed xpath.js
var xpathSource string

var xpathProgram = func() *js.Script {
	p, err := js.CompileBuiltin("scout:xpath.js", xpathSource)
	if err != nil {
		panic(fmt.Sprintf("xpath.js: %v", err))
	}
	return p
}()

// installXPath defines the XPath interfaces (called from installDOMClasses).
func (c *Context) installXPath() {
	vm := c.realm()
	x := vm.NewObject()
	// evaluate(expression, contextNode, resolver, type, method, iface)
	_ = x.Set("evaluate", newFn(vm, "evaluate", func(call *js.Call) (js.Value, error) {
		method, iface := call.String(4), call.String(5)
		ctx := c.xpathContextNode(call.Arg(1), method, iface, 2)
		expr := c.xpathCompile(call.String(0), call.Arg(2), method, iface)
		return c.xpathRun(expr, ctx, call.Arg(3), method, iface), nil
	}))
	// compile(expression, resolver, method, iface) returns the function
	// run(contextNode, type) of an XPathExpression.
	_ = x.Set("compile", newFn(vm, "compile", func(call *js.Call) (js.Value, error) {
		expr := c.xpathCompile(call.String(0), call.Arg(1), call.String(2), call.String(3))
		return newFn(vm, "", func(call *js.Call) (js.Value, error) {
			ctx := c.xpathContextNode(call.Arg(0), "evaluate", "XPathExpression", 1)
			return c.xpathRun(expr, ctx, call.Arg(1), "evaluate", "XPathExpression"), nil
		}), nil
	}))
	_ = x.Set("version", newFn(vm, "version", func(*js.Call) (js.Value, error) { return js.Int(int64(c.treeVersion)), nil }))
	_ = x.Set("isNode", newFn(vm, "isNode", func(call *js.Call) (js.Value, error) {
		_, ok := c.xpathNodeOf(call.Arg(0))
		return js.Bool(ok), nil
	}))
	v, err := vm.Run(xpathProgram)
	if err != nil {
		throwErr(err)
	}
	fn, _ := assertFunction(v)
	if _, err := fn(js.Undefined, x.Value()); err != nil {
		throwErr(err)
	}
}

// xpathCtx is a context node: an XPath node, plus the Attr object standing
// for a detached attribute (held by the parentless element fake).
type xpathCtx struct {
	x        xnode
	fake     *html.Node
	fakeAttr js.Value
	xmlDoc   bool
}

// xpathNodeOf maps a Node (an Attr included) to an XPath context.
func (c *Context) xpathNodeOf(v js.Value) (xpathCtx, bool) {
	if n := c.nodeArg(v); n != nil {
		return xpathCtx{x: xnode{n, -1}, xmlDoc: !c.isHTMLDoc(n)}, true
	}
	o, ok := asObj(v)
	if !ok {
		return xpathCtx{}, false
	}
	name, isAttr := c.attrNamesOf.Lookup(o)
	if !isAttr {
		return xpathCtx{}, false
	}
	if owner := c.attrOwners.Get(o); owner != nil {
		for i, a := range owner.Attr {
			if qualifiedAttrName(a) == name {
				return xpathCtx{x: xnode{owner, i}, xmlDoc: !c.isHTMLDoc(owner)}, true
			}
		}
	}
	doc := c.attrDocs.Get(o)
	if doc == nil {
		doc = c.doc
	}
	val := c.attrValues.Get(o)
	if owner := c.attrOwners.Get(o); owner != nil {
		val = attr(owner, name)
	}
	fake := &html.Node{Type: html.ElementNode, Data: "#attr", Attr: []html.Attribute{{Key: name, Val: val}}}
	return xpathCtx{x: xnode{fake, 0}, fake: fake, fakeAttr: o.Value(), xmlDoc: c.xmlDocs.get(doc)}, true
}

func (c *Context) xpathContextNode(v js.Value, method, iface string, param int) xpathCtx {
	ctx, ok := c.xpathNodeOf(v)
	if !ok {
		c.throwType("Failed to execute '%s' on '%s': parameter %d is not of type 'Node'.", method, iface, param)
	}
	return ctx
}

// xpathCompile parses an expression, resolving its namespace prefixes with
// resolver (an XPathNSResolver: a function or an object with a
// lookupNamespaceURI method, Nodes included).
func (c *Context) xpathCompile(src string, resolver js.Value, method, iface string) *xpathExpr {
	var resolve func(string) (string, bool)
	if !isNullish(resolver) {
		o, ok := asObj(resolver)
		if !ok {
			c.throwType("Failed to execute '%s' on '%s': The provided value is not of type 'XPathNSResolver'.", method, iface)
		}
		resolve = func(prefix string) (string, bool) {
			var res js.Value
			var err error
			if fn, ok := assertFunction(o.Value()); ok {
				res, err = fn(js.Undefined, js.Str(prefix))
			} else {
				fn, ok := assertFunction(jsGet(o, "lookupNamespaceURI"))
				if !ok {
					c.throwType("Failed to execute '%s' on '%s': The provided resolver has no 'lookupNamespaceURI' method.", method, iface)
				}
				res, err = fn(o.Value(), js.Str(prefix))
			}
			if err != nil {
				if ex, ok := err.(*js.Exception); ok {
					throwErr(js.Throw(ex.Value()))
				}
				throwErr(err)
			}
			if isNullish(res) {
				return "", false
			}
			return toStr(res), true
		}
	}
	expr, err := compileXPath(src, resolve)
	if err != nil {
		xe := err.(*xpathError)
		msg := fmt.Sprintf("Failed to execute '%s' on '%s': The string '%s' is not a valid XPath expression.", method, iface, src)
		if xe.code == "NamespaceError" {
			msg = fmt.Sprintf("Failed to execute '%s' on '%s': The string '%s' contains unresolvable namespaces.", method, iface, src)
		}
		c.throwDOM(xe.code, msg)
	}
	return expr
}

// xpathToUint16 converts a value like WebIDL unsigned short.
func xpathToUint16(v js.Value) int {
	if isNullish(v) {
		return 0
	}
	f := toNum(v)
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0
	}
	return int(uint16(int64(math.Trunc(f)) & 0xFFFF))
}

// xpathRun evaluates expr and returns the record behind an XPathResult:
// {type, value, length, item(i), version}.
func (c *Context) xpathRun(expr *xpathExpr, ctx xpathCtx, typeArg js.Value, method, iface string) js.Value {
	vm := c.realm()
	typ := xpathToUint16(typeArg)
	if typ > 9 {
		c.throwDOM("NotSupportedError", fmt.Sprintf("Failed to execute '%s' on '%s': The value provided (%d) is not a known XPathResult type.", method, iface, typ))
	}
	v, err := expr.evaluate(ctx.x, xpathEnv{xmlDoc: ctx.xmlDoc, piTarget: &c.piTarget}, ctx.fake)
	if err != nil {
		xe := err.(*xpathError)
		if xe.code == "TypeError" {
			c.throwType("Failed to execute '%s' on '%s': %s", method, iface, xe.msg)
		}
		c.throwDOM(xe.code, fmt.Sprintf("Failed to execute '%s' on '%s': %s", method, iface, xe.msg))
	}
	if typ == 0 {
		switch v.t {
		case xvNodes:
			typ = 4
		case xvNum:
			typ = 1
		case xvStr:
			typ = 2
		default:
			typ = 3
		}
	}
	rec := vm.NewObject()
	_ = rec.Set("type", js.Int(int64(typ)))
	_ = rec.Set("version", js.Int(int64(c.treeVersion)))
	switch typ {
	case 1:
		_ = rec.Set("value", js.Number(xtoNumber(v)))
		return rec.Value()
	case 2:
		_ = rec.Set("value", js.Str(xtoString(v)))
		return rec.Value()
	case 3:
		_ = rec.Set("value", js.Bool(xtoBool(v)))
		return rec.Value()
	}
	if v.t != xvNodes {
		c.throwType("Failed to execute '%s' on '%s': The result is not a node set, and therefore cannot be converted to the desired type.", method, iface)
	}
	nodes := v.nodes
	if typ >= 8 && len(nodes) > 1 {
		nodes = nodes[:1]
	}
	// Attributes resolve to their Attr objects now: their index in the
	// owner's list may change.
	var attrs []js.Value
	for i, x := range nodes {
		if x.a < 0 {
			continue
		}
		if attrs == nil {
			attrs = make([]js.Value, len(nodes))
		}
		if x.n == ctx.fake {
			attrs[i] = ctx.fakeAttr
		} else {
			attrs[i] = c.attrNode(x.n, qualifiedAttrName(x.n.Attr[x.a]))
		}
	}
	_ = rec.Set("length", js.Int(int64(len(nodes))))
	_ = rec.Set("item", newFn(vm, "item", func(call *js.Call) (js.Value, error) {
		i := toInt(call.Arg(0))
		if i < 0 || i >= int64(len(nodes)) {
			return js.Null, nil
		}
		if attrs != nil && !attrs[i].IsUndefined() {
			return attrs[i], nil
		}
		return c.wrap(nodes[i].n), nil
	}))
	return rec.Value()
}
