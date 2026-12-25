package parser

// Node is any AST node. Pos returns the byte offset of the node in the source.
type Node interface{ Pos() int }

// Expr is an expression node. Binding and assignment patterns are also
// expressions (Identifier, ObjectPattern, ArrayPattern, AssignPattern,
// RestElement, MemberExpr).
type Expr interface {
	Node
	exprNode()
	paren() int // where the parentheses start that it is in, or -1
	setParen(int)
}

// Stmt is a statement node.
type Stmt interface {
	Node
	stmtNode()
}

// pos is the offset of a node in the low 32 bits, and above them, for an
// expression in parentheses, the offset of the outermost one, plus 1.
type pos struct{ at int }

func (p pos) Pos() int            { return int(uint32(p.at)) }
func (p pos) paren() int          { return p.at>>32 - 1 }
func (p *pos) setParen(start int) { p.at = p.Pos() | (start+1)<<32 }

// ---- expressions ----

type (
	Identifier struct {
		pos
		Name string
	}
	NumberLit struct {
		pos
		Value float64
	}
	StringLit struct {
		pos
		Value string // WTF-8
	}
	BigIntLit struct {
		pos
		Digits string // decimal digits
	}
	RegExpLit struct {
		pos
		Pattern, Flags string
	}
	BoolLit struct {
		pos
		Value bool
	}
	NullLit       struct{ pos }
	ThisExpr      struct{ pos }
	SuperExpr     struct{ pos }
	NewTargetExpr struct{ pos }
	ImportMeta    struct{ pos }
	// TemplateLit is an untagged or tagged template literal.
	TemplateLit struct {
		pos
		Quasis []TemplateElement
		Exprs  []Expr
	}
	TaggedTemplate struct {
		pos
		Tag   Expr
		Quasi *TemplateLit
	}
	ArrayLit struct {
		pos
		Elems []Expr // nil entries are holes; may contain *SpreadElement
	}
	ObjectLit struct {
		pos
		Props []*Property
		// CoverInit is set when the literal contains a shorthand property
		// with an initializer ({a = 1}); such a literal is only valid as a
		// destructuring assignment target.
		CoverInit bool
		// DupProto is the offset of a second __proto__: key plus one, or 0;
		// a duplicate is an error unless the literal is a pattern.
		DupProto int
	}
	FuncLit struct {
		pos
		F *Func
	}
	ClassLit struct {
		pos
		C *ClassDef
	}
	UnaryExpr struct {
		pos
		Op Tok // Not BitNot Plus Minus Typeof Void Delete
		X  Expr
	}
	UpdateExpr struct {
		pos
		Op     Tok // Inc Dec
		Prefix bool
		X      Expr
	}
	// BinaryExpr covers arithmetic, comparison and logical (And Or Nullish)
	// operators. For `#x in obj`, L is a *PrivateIdent.
	BinaryExpr struct {
		pos
		Op   Tok
		L, R Expr
	}
	AssignExpr struct {
		pos
		Op     Tok // Assign or a compound assignment token
		Target Expr
		Value  Expr
		At     int // the operator, where V8 places the store
	}
	CondExpr struct {
		pos
		Test, Cons, Alt Expr
	}
	CallExpr struct {
		pos
		Callee   Expr // may be *SuperExpr
		Args     []Expr
		Optional bool // callee?.(args)
		// At is where V8 places the call in stack traces: the callee's
		// last token when it is an identifier (f() and o.m()), else the
		// opening parenthesis.
		At int
	}
	NewExpr struct {
		pos
		Callee Expr
		Args   []Expr
	}
	// MemberExpr is obj.name, obj[expr] or obj.#name.
	MemberExpr struct {
		pos
		Obj      Expr // may be *SuperExpr
		Name     string
		Prop     Expr // when Computed
		Computed bool
		Private  bool
		Optional bool // obj?.name
		// At is the position of the name, or of '[' when Computed (where
		// V8 reports the access).
		At int
	}
	// OptionalChain delimits an optional chain: a short-circuit anywhere in
	// X yields undefined for the whole chain.
	OptionalChain struct {
		pos
		X Expr
	}
	SeqExpr struct {
		pos
		List []Expr
	}
	SpreadElement struct {
		pos
		X Expr
	}
	YieldExpr struct {
		pos
		X        Expr // may be nil
		Delegate bool
	}
	AwaitExpr struct {
		pos
		X Expr
	}
	ImportCall struct {
		pos
		X       Expr
		Options Expr
	}
	PrivateIdent struct {
		pos
		Name string
	}
	// Patterns
	ObjectPattern struct {
		pos
		Props []*PatternProp
		Rest  Expr // may be nil
	}
	ArrayPattern struct {
		pos
		Elems []Expr // nil holes; elements may be *AssignPattern
		Rest  Expr   // may be nil
	}
	AssignPattern struct {
		pos
		Target  Expr
		Default Expr
	}
	RestElement struct {
		pos
		Target Expr
	}
)

// TemplateElement is one literal chunk of a template.
type TemplateElement struct {
	Cooked   string // WTF-8; meaningless if !CookedOK
	CookedOK bool
	Raw      string
}

// PropKind is the kind of an object literal property.
type PropKind int

const (
	PropInit PropKind = iota
	PropGet
	PropSet
	PropMethod
	PropShorthand
	PropSpread
	PropProto // __proto__: value
)

// Property is an object literal member.
type Property struct {
	pos
	Kind     PropKind
	Key      string // static key (WTF-8), when !Computed
	KeyExpr  Expr   // when Computed
	Computed bool
	Value    Expr // value, method (*FuncLit) or spread argument
	// CoverInit is the initializer of a shorthand {a = init} (pattern only).
	CoverInit Expr
}

// PatternProp is an object pattern property.
type PatternProp struct {
	pos
	Key      string
	KeyExpr  Expr
	Computed bool
	Value    Expr // target pattern, possibly *AssignPattern
}

// AssignmentName is the name inferred for an anonymous function assigned
// to id. Only a bare identifier is an IdentifierReference for this purpose.
func (id *Identifier) AssignmentName() string {
	if id.paren() >= 0 {
		return ""
	}
	return id.Name
}

func (*Identifier) exprNode()     {}
func (*NumberLit) exprNode()      {}
func (*StringLit) exprNode()      {}
func (*BigIntLit) exprNode()      {}
func (*RegExpLit) exprNode()      {}
func (*BoolLit) exprNode()        {}
func (*NullLit) exprNode()        {}
func (*ThisExpr) exprNode()       {}
func (*SuperExpr) exprNode()      {}
func (*NewTargetExpr) exprNode()  {}
func (*ImportMeta) exprNode()     {}
func (*TemplateLit) exprNode()    {}
func (*TaggedTemplate) exprNode() {}
func (*ArrayLit) exprNode()       {}
func (*ObjectLit) exprNode()      {}
func (*FuncLit) exprNode()        {}
func (*ClassLit) exprNode()       {}
func (*UnaryExpr) exprNode()      {}
func (*UpdateExpr) exprNode()     {}
func (*BinaryExpr) exprNode()     {}
func (*AssignExpr) exprNode()     {}
func (*CondExpr) exprNode()       {}
func (*CallExpr) exprNode()       {}
func (*NewExpr) exprNode()        {}
func (*MemberExpr) exprNode()     {}
func (*OptionalChain) exprNode()  {}
func (*SeqExpr) exprNode()        {}
func (*SpreadElement) exprNode()  {}
func (*YieldExpr) exprNode()      {}
func (*AwaitExpr) exprNode()      {}
func (*ImportCall) exprNode()     {}
func (*PrivateIdent) exprNode()   {}
func (*ObjectPattern) exprNode()  {}
func (*ArrayPattern) exprNode()   {}
func (*AssignPattern) exprNode()  {}
func (*RestElement) exprNode()    {}

// FuncKind classifies functions.
type FuncKind int

const (
	FuncNormal FuncKind = iota
	FuncArrow
	FuncMethod // object/class method (has a home object, not a constructor)
	FuncGetter
	FuncSetter
	FuncClassConstructor
	FuncDerivedConstructor
	FuncClassFieldInit // synthesized: instance/static field initializer
	FuncStaticBlock
)

// Func is a function, arrow function, method or class constructor.
type Func struct {
	pos
	Name        *Identifier // binding identifier (declarations and named expressions)
	Params      []Expr      // patterns; the last may be *RestElement
	Body        []Stmt
	ExprBody    Expr // concise arrow body
	Kind        FuncKind
	IsAsync     bool
	IsGenerator bool
	IsDecl      bool
	IsDynamic   bool // Function constructor: the synthetic name has no local binding
	Strict      bool
	// SimpleParams is true when all params are plain identifiers without
	// defaults or rest.
	SimpleParams bool
	// Start and End delimit the function's source text.
	Start, End int
	// Class is that of a function the compiler makes for a class: a missing
	// constructor, or what gives the fields their values. (Those of the source
	// don't have it: they would keep all of the class.)
	Class *ClassDef
	// InferredName names an anonymous function in stack traces as V8
	// would ("o.f" for o.f = function () {}); see infer.go.
	InferredName string
	// Dropped is set if the function has no parameters and body here: they
	// were checked and dropped (Options.Drop).
	Dropped *Dropped
}

// ClassMemberKind classifies class elements.
type ClassMemberKind int

const (
	ClassMethod ClassMemberKind = iota
	ClassGetter
	ClassSetter
	ClassField
	ClassStaticBlock
	ClassConstructor
	ClassAccessor // `accessor` auto-accessor field
)

// ClassMember is a class element.
type ClassMember struct {
	pos
	Kind     ClassMemberKind
	Static   bool
	Key      string // static or private name (without '#')
	KeyExpr  Expr
	Computed bool
	Private  bool
	Func     *Func // methods, accessors, constructor, static blocks
	Value    Expr  // field initializer (may be nil)
	// ValueStart/ValueEnd delimit the source of a field initializer.
}

// ClassDef is a class declaration or expression.
type ClassDef struct {
	pos
	Name       *Identifier
	Super      Expr
	Members    []*ClassMember
	Start, End int
	// Constructor is the explicit constructor (nil for the default one).
	Constructor *Func
	// InferredName names an anonymous class's constructor (infer.go).
	InferredName string
}

// ---- statements ----

// DeclKind is the kind of a variable declaration.
type DeclKind int

const (
	DeclVar DeclKind = iota
	DeclLet
	DeclConst
	DeclUsing
	DeclAwaitUsing
)

type (
	VarDecl struct {
		pos
		Kind DeclKind
		List []*Declarator
	}
	FuncDecl struct {
		pos
		F *Func
	}
	ClassDecl struct {
		pos
		C *ClassDef
	}
	ExprStmt struct {
		pos
		X Expr
	}
	BlockStmt struct {
		pos
		Body []Stmt
	}
	EmptyStmt struct{ pos }
	IfStmt    struct {
		pos
		Test      Expr
		Cons, Alt Stmt
	}
	ForStmt struct {
		pos
		Init   Node // *VarDecl, Expr or nil
		Test   Expr
		Update Expr
		Body   Stmt
	}
	ForInStmt struct {
		pos
		Left  Node // *VarDecl or pattern Expr
		Right Expr
		Body  Stmt
	}
	ForOfStmt struct {
		pos
		Left  Node
		Right Expr
		Body  Stmt
		Await bool
	}
	WhileStmt struct {
		pos
		Test Expr
		Body Stmt
	}
	DoWhileStmt struct {
		pos
		Body Stmt
		Test Expr
	}
	BreakStmt struct {
		pos
		Label string
	}
	ContinueStmt struct {
		pos
		Label string
	}
	ReturnStmt struct {
		pos
		X Expr
	}
	ThrowStmt struct {
		pos
		X Expr
	}
	TryStmt struct {
		pos
		Block     *BlockStmt
		Param     Expr // catch binding (nil for `catch {` or no catch)
		Handler   *BlockStmt
		Finalizer *BlockStmt
	}
	SwitchStmt struct {
		pos
		Disc  Expr
		Cases []*SwitchCase
	}
	LabeledStmt struct {
		pos
		Label string
		Body  Stmt
	}
	WithStmt struct {
		pos
		Obj  Expr
		Body Stmt
	}
	DebuggerStmt struct{ pos }

	// ImportDecl: import def, * as ns, {a as b} from "src"
	ImportDecl struct {
		pos
		Default   string
		Namespace string
		Specs     []*ImportSpec
		Source    string
		Attrs     map[string]string
	}
	// ExportNamed: export {a as b}; export {a} from "src"
	ExportNamed struct {
		pos
		Specs  []*ExportSpec
		Source string // "" when not a re-export
		HasSrc bool
		Attrs  map[string]string
	}
	// ExportAll: export * from "src"; export * as ns from "src"
	ExportAll struct {
		pos
		HasName  bool // export * as name, including the empty string
		Exported string
		Source   string
		Attrs    map[string]string
	}
	// ExportDefault: export default expr / function / class
	ExportDefault struct {
		pos
		Decl Stmt // *FuncDecl or *ClassDecl (possibly anonymous)
		X    Expr
	}
	// ExportDecl: export var/let/const/function/class
	ExportDecl struct {
		pos
		Decl Stmt
	}
)

// Declarator is one binding in a variable declaration.
type Declarator struct {
	pos
	Target Expr
	Init   Expr
}

// SwitchCase is a case or default clause.
type SwitchCase struct {
	pos
	Test Expr // nil for default
	Body []Stmt
}

// ImportSpec is `imported as local`.
type ImportSpec struct {
	Imported string
	Local    string
}

// ExportSpec is `local as exported`.
type ExportSpec struct {
	Local    string
	Exported string
}

func (*VarDecl) stmtNode()       {}
func (*FuncDecl) stmtNode()      {}
func (*ClassDecl) stmtNode()     {}
func (*ExprStmt) stmtNode()      {}
func (*BlockStmt) stmtNode()     {}
func (*EmptyStmt) stmtNode()     {}
func (*IfStmt) stmtNode()        {}
func (*ForStmt) stmtNode()       {}
func (*ForInStmt) stmtNode()     {}
func (*ForOfStmt) stmtNode()     {}
func (*WhileStmt) stmtNode()     {}
func (*DoWhileStmt) stmtNode()   {}
func (*BreakStmt) stmtNode()     {}
func (*ContinueStmt) stmtNode()  {}
func (*ReturnStmt) stmtNode()    {}
func (*ThrowStmt) stmtNode()     {}
func (*TryStmt) stmtNode()       {}
func (*SwitchStmt) stmtNode()    {}
func (*LabeledStmt) stmtNode()   {}
func (*WithStmt) stmtNode()      {}
func (*DebuggerStmt) stmtNode()  {}
func (*ImportDecl) stmtNode()    {}
func (*ExportNamed) stmtNode()   {}
func (*ExportAll) stmtNode()     {}
func (*ExportDefault) stmtNode() {}
func (*ExportDecl) stmtNode()    {}

// Program is a parsed script or module.
type Program struct {
	Body     []Stmt
	Strict   bool
	IsModule bool
	// HasTopLevelAwait is set for modules that use await at top level.
	HasTopLevelAwait bool
	Source           string
	File             string
	// SourceURL is the name a //# sourceURL= comment gives the script.
	SourceURL string
	lexer     *Lexer
}

// Position converts a byte offset into a 1-based line and column.
func (p *Program) Position(off int) (int, int) { return p.lexer.Position(off) }
