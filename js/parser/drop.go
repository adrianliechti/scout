package parser

import "slices"

// Most functions of a page's scripts are never called. Parse can check a
// function and then drop what it has parsed of it, but for what the caller
// needs to go on without (Options.Drop); ParseDropped parses it again once it
// is called. The functions in it that were dropped before are skipped then: a
// function is parsed twice at most, however deep it is.
//
// Not dropped are functions that a direct eval or with statement concerns,
// which could refer to anything around them, or whose names could be anything
// (sawEval).

// Dropped is what is left of the parameters and the body of a function.
type Dropped struct {
	// Info is the caller's.
	Info any
	// Inner has the dropped functions in the function, by their positions.
	Inner []*Func
	from  dropFrom
}

// dropFrom is where and how to parse a function again.
type dropFrom struct {
	at  int    // of the "(", or of an arrow function
	own string // its name, for infer.go
	// of the code around it
	strict, isAsync, isGenerator, superCall, superProp, newTarget, inClassField bool
}

// dropCtx is the part of a fnCtx that is about dropping.
type dropCtx struct {
	at      int  // the position of the function
	keep    bool // it has a direct eval, or a function in it does
	within  bool // the names in functions in it may be anything
	dropped bool // a function in it was dropped
	// ofEval is within because of an eval, up to the end of the function
	ofEval bool
}

// dropPanic ends the parsing: a sloppy direct eval is in the function at at, of
// which functions have been dropped.
type dropPanic struct{ at int }

// maxWhole is how often parsing begins anew because of a dropPanic.
const maxWhole = 4

// enterDrop returns the dropCtx for a function at the position at.
func (p *Parser) enterDrop(at int) dropCtx {
	return dropCtx{at: at, within: p.ctx.within || p.ctx.ofEval, ofEval: slices.Contains(p.whole, at)}
}

func (ctx *fnCtx) dropFrom(at int, own string) dropFrom {
	return dropFrom{at: at, own: own, strict: ctx.strict, isAsync: ctx.isAsync, isGenerator: ctx.isGenerator,
		superCall: ctx.allowSuperCall, superProp: ctx.allowSuperProp, newTarget: ctx.allowNewTarget, inClassField: ctx.inClassField}
}

// dropMark returns the nodes there are when a function begins.
func (p *Parser) dropMark() (m nodesMark) {
	if p.opts.Drop != nil {
		m = p.nodes.mark()
	}
	return m
}

// drop drops the parameters and the body of f, whose context is ctx, if it can
// do without. The nodes made since mark are theirs.
func (p *Parser) drop(f *Func, ctx *fnCtx, from dropFrom, mark *nodesMark) {
	if p.opts.Drop == nil || ctx.keep || ctx.within || f.Start == p.root {
		return
	}
	d, err := p.opts.Drop(f)
	if err != nil {
		se, ok := err.(*SyntaxError)
		if !ok {
			panic(err)
		}
		p.errorAt(se.Offset, se.Msg)
	}
	if d == nil {
		return
	}
	d.from = from
	f.Dropped, f.Params, f.Body = d, nil, nil
	p.nodes.reset(mark)
	if f.Name != nil { // (which is a node of the function around it)
		name := *f.Name
		f.Name = &name
	}
	p.lastDrop = f.Start
	for c := ctx.parent; c != nil && !c.dropped; c = c.parent {
		c.dropped = true
	}
}

// sawEval notes that the current function has a direct eval.
func (p *Parser) sawEval() {
	if p.opts.Drop == nil {
		return
	}
	p.lastEval = p.prev.Pos
	if c := p.ctx; !c.strict && c.parent != nil {
		// (it may add variables to the function)
		if c.dropped {
			panic(dropPanic{c.at})
		}
		c.ofEval = true
	}
	for c := p.ctx; c != nil && !c.keep; c = c.parent {
		c.keep = true
	}
}

// evalInParams notes a direct eval in the parameters of the arrow function at
// start, with the context ctx: they were parsed as part of the code around it.
func (p *Parser) evalInParams(start int, ctx *fnCtx) {
	if p.opts.Drop == nil || p.lastEval < start {
		return
	}
	if p.lastDrop >= start {
		panic(dropPanic{start})
	}
	ctx.keep, ctx.ofEval = true, true
}

// skipDropped returns the function at start and goes on after it, if it was
// dropped when the function that is parsed again was parsed first.
func (p *Parser) skipDropped(start int) *Func {
	i, ok := slices.BinarySearchFunc(p.again, start, func(f *Func, at int) int { return f.Start - at })
	if !ok {
		return nil
	}
	f := *p.again[i]
	p.fniPIFE, p.fniClass = false, ""
	p.ahead = p.ahead[:0]
	p.lex.pos = f.End - 1
	p.next()
	p.expect(RBrace)
	return &f
}

// ParseDropped parses again the function f of the text src, which was dropped.
// The options have to be the ones it was parsed with.
func ParseDropped(src string, f *Func, opts Options) (g *Func, err error) {
	defer func() {
		if r := recover(); r != nil {
			lp, ok := r.(lexPanic)
			if !ok {
				panic(r)
			}
			g, err = nil, lp.err
		}
	}()
	p, from := newParser(src, opts), &f.Dropped.from
	p.again, p.root = f.Dropped.Inner, f.Start
	p.ctx = &fnCtx{parent: &fnCtx{}, strict: from.strict, isAsync: from.isAsync, isGenerator: from.isGenerator,
		allowSuperCall: from.superCall, allowSuperProp: from.superProp, allowNewTarget: from.newTarget, inClassField: from.inClassField}
	p.lex.pos = from.at
	p.next()
	p.fniSpecAt, p.fniSpecName = f.Start, from.own
	if f.Kind == FuncArrow {
		return p.parseAssign(false).(*FuncLit).F, nil
	}
	return p.parseFunctionRest(f.Start, f.Name, f.Kind, f.IsAsync, f.IsGenerator, f.IsDecl), nil
}
