package parser

// The nodes of the syntax tree come from blocks, as do the lists in them. That
// is faster than one by one, but the point of it is Options.Drop: what was made
// for a function is not needed any more once that is dropped, and is used again
// for the next one. Parsing a script full of functions takes little memory then.

// nodes are the blocks of a parser, for the kinds of nodes that there are many
// of.
type nodes struct {
	idents    slab[Identifier]
	members   slab[MemberExpr]
	calls     slab[CallExpr]
	news      slab[NewExpr]
	binaries  slab[BinaryExpr]
	unaries   slab[UnaryExpr]
	assigns   slab[AssignExpr]
	conds     slab[CondExpr]
	seqs      slab[SeqExpr]
	numbers   slab[NumberLit]
	strings   slab[StringLit]
	bools     slab[BoolLit]
	this      slab[ThisExpr]
	funcs     slab[FuncLit]
	arrays    slab[ArrayLit]
	objects   slab[ObjectLit]
	props     slab[Property]
	exprStmts slab[ExprStmt]
	returns   slab[ReturnStmt]
	ifs       slab[IfStmt]
	blocks    slab[BlockStmt]
	vars      slab[VarDecl]
	decls     slab[Declarator]

	exprs     list[Expr]
	stmts     list[Stmt]
	propLists list[*Property]
	declLists list[*Declarator]
}

// nodesMark is how much of the nodes was in use.
type nodesMark [27]slabMark

// each calls f for all of the blocks.
func (n *nodes) each(f func(i int, s marker)) {
	for i, s := range [...]marker{&n.idents, &n.members, &n.calls, &n.news, &n.binaries, &n.unaries, &n.assigns, &n.conds, &n.seqs,
		&n.numbers, &n.strings, &n.bools, &n.this, &n.funcs, &n.arrays, &n.objects, &n.props, &n.exprStmts, &n.returns, &n.ifs, &n.blocks,
		&n.vars, &n.decls, &n.exprs.slab, &n.stmts.slab, &n.propLists.slab, &n.declLists.slab} {
		f(i, s)
	}
}

type marker interface {
	mark() slabMark
	reset(slabMark)
}

func (n *nodes) mark() (m nodesMark) {
	n.each(func(i int, s marker) { m[i] = s.mark() })
	return m
}

// reset has what was made since m be used again.
func (n *nodes) reset(m *nodesMark) {
	n.each(func(i int, s marker) { s.reset(m[i]) })
}

// ClearDropped has the nodes of dropped functions cleared, for tests: whoever
// still uses one fails then.
var ClearDropped bool

// The first block of a slab has room for slabFirst values, and the next ones for
// twice as many as the one before, slabDoubles times.
const (
	slabFirst   = 16
	slabDoubles = 5
)

// A slab has values of a kind, in blocks.
type slab[T any] struct {
	blocks [][]T
	block  []T // the current one, which is the last in use
	at, n  int // its index, and how many of its values are in use
}

type slabMark struct{ at, n int32 }

func (s *slab[T]) mark() slabMark { return slabMark{int32(s.at), int32(s.n)} }

func (s *slab[T]) reset(m slabMark) {
	if ClearDropped {
		for i := int(m.at); i <= s.at && i < len(s.blocks); i++ {
			from := 0
			if i == int(m.at) {
				from = int(m.n)
			}
			clear(s.blocks[i][from:])
		}
	}
	if s.at != int(m.at) {
		s.at, s.block = int(m.at), s.blocks[m.at]
	}
	s.n = int(m.n)
}

// add returns the address of a copy of x.
func (s *slab[T]) add(x T) *T {
	if s.n == len(s.block) {
		s.grow(1)
	}
	p := &s.block[s.n]
	s.n++
	*p = x
	return p
}

// grow goes on with a block that has room for n values.
func (s *slab[T]) grow(n int) {
	if s.block != nil {
		s.at++
	}
	s.n = 0
	if s.at < len(s.blocks) && len(s.blocks[s.at]) >= n {
		s.block = s.blocks[s.at]
		return
	}
	// (a block that is too small for a list, and those after it, are in no use)
	s.block = make([]T, max(n, slabFirst<<min(s.at, slabDoubles)))
	s.blocks = append(s.blocks[:s.at], s.block)
}

// A list makes lists of a kind: the items are pushed on a stack first, on
// which the lists around it are too.
type list[T any] struct {
	stack []T
	slab  slab[T]
}

func (l *list[T]) push(x T) { l.stack = append(l.stack, x) }

// take takes the items from from on from the stack and returns them.
func (l *list[T]) take(from int) []T {
	items := l.stack[from:]
	n := len(items)
	if n == 0 {
		return nil
	}
	s := &l.slab
	if len(s.block)-s.n < n {
		s.grow(n)
	}
	x := s.block[s.n : s.n+n : s.n+n]
	s.n += n
	copy(x, items)
	clear(items)
	l.stack = l.stack[:from]
	return x
}
