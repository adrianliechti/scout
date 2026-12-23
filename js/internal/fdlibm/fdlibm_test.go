package fdlibm

import (
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"path/filepath"
	"strings"
	"testing"
)

// TestProducts checks in the source that Go cannot fuse a product and a sum:
// that every product is converted (float64(x*y)), unless it is a factor or
// divided. Comparing results does not find all: Go fused one in Pow on ARM64
// without changing any of a million results.
func TestProducts(t *testing.T) {
	names, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	var files []*ast.File
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, f)
	}
	if len(files) == 0 {
		t.Skip("no source here")
	}
	info := &types.Info{Types: map[ast.Expr]types.TypeAndValue{}}
	conf := types.Config{Importer: importer.ForCompiler(fset, "source", nil)}
	if _, err := conf.Check("fdlibm", fset, files, info); err != nil {
		t.Skip("no source of the standard library here:", err)
	}
	float := func(e ast.Expr) bool {
		tv := info.Types[e]
		b, ok := tv.Type.Underlying().(*types.Basic)
		return ok && b.Info()&types.IsFloat != 0 && tv.Value == nil
	}
	products := 0
	for _, f := range files {
		var parents []ast.Node
		ast.Inspect(f, func(n ast.Node) bool {
			if n == nil {
				parents = parents[:len(parents)-1]
				return true
			}
			parents = append(parents, n)
			switch n := n.(type) {
			case *ast.AssignStmt:
				if n.Tok == token.MUL_ASSIGN && float(n.Lhs[0]) {
					t.Errorf("%s: product without a conversion", fset.Position(n.Pos()))
				}
			case *ast.BinaryExpr:
				if n.Op != token.MUL || !float(n) {
					break
				}
				products++
				i := len(parents) - 2
				for ; i > 0; i-- {
					if _, ok := parents[i].(*ast.ParenExpr); !ok {
						break
					}
				}
				switch p := parents[i].(type) {
				case *ast.BinaryExpr:
					if p.Op == token.MUL || p.Op == token.QUO {
						return true
					}
				case *ast.CallExpr:
					if info.Types[p.Fun].IsType() {
						return true
					}
				}
				t.Errorf("%s: product without a conversion", fset.Position(n.Pos()))
			}
			return true
		})
	}
	if products < 300 {
		t.Errorf("only %d products found", products)
	}
}
