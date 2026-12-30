package scripts

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

// interchaintest's testutil.WaitForBlocks takes the number of blocks to wait
// for, not a target height. int(currentHeight)+8 at height 60 waits 68 blocks,
// which passes and only makes the suite slow, so nothing else catches it.
func TestE2EWaitsForBlocksNotHeights(t *testing.T) {
	calls := 0
	err := filepath.WalkDir(filepath.Join("..", "e2e_tests"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") {
			return err
		}
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		n, bad := heightWaits(file)
		calls += n
		for _, pos := range bad {
			t.Errorf("%s: WaitForBlocks is given a chain height; pass only the number of blocks to wait", fset.Position(pos))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if calls == 0 {
		t.Fatal("found no WaitForBlocks call in e2e_tests")
	}
}

func TestHeightWaits(t *testing.T) {
	for _, c := range []struct {
		body string
		want int
	}{
		{"testutil.WaitForBlocks(ctx, int(currentHeight)+8, xion)", 1},
		{"testutil.WaitForBlocks(ctx, 8+int(chainHeight), xion)", 1},
		{"testutil.WaitForBlocks(ctx, int(currentHeight+8), xion)", 1},
		{"testutil.WaitForBlocks(ctx, int(currentHeight), xion)", 1},
		{"h, _ := xion.Height(ctx); testutil.WaitForBlocks(ctx, int(h)+8, xion)", 1},
		{"h, _ := xion.Height(ctx); n := int(h) + 8; testutil.WaitForBlocks(ctx, n, xion)", 1},
		{"testutil.WaitForBlocks(ctx, 8, xion)", 0},
		{"testutil.WaitForBlocks(ctx, waitBlocks+1, xion)", 0},
		{"testutil.WaitForBlocks(ctx, int(haltHeight-height), xion)", 0},
		{"testutil.WaitForBlocks(ctx, int(haltHeight-height)+1, xion)", 0},
		{"testutil.WaitForBlocks(ctx, int(haltHeightDelta), xion)", 0},
	} {
		file, err := parser.ParseFile(token.NewFileSet(), "x.go", "package x\nfunc f() { "+c.body+" }", parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		calls, bad := heightWaits(file)
		if calls != 1 || len(bad) != c.want {
			t.Errorf("%s: %d calls, %d flagged, want 1 call, %d flagged", c.body, calls, len(bad), c.want)
		}
	}
}

// heightWaits counts the WaitForBlocks calls in file and returns the positions
// of those whose block count is a chain height, or a height plus or minus a
// number. A difference of two heights is a number of blocks.
func heightWaits(file *ast.File) (calls int, bad []token.Pos) {
	for _, decl := range file.Decls {
		// Variables assigned from a height, whatever they are called.
		heights := map[string]bool{}
		ast.Inspect(decl, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.AssignStmt:
				// The first value also covers `h, err := chain.Height(ctx)`.
				if id, ok := n.Lhs[0].(*ast.Ident); ok && isHeight(n.Rhs[0], heights) {
					heights[id.Name] = true
				}
			case *ast.CallExpr:
				if calledName(n) == "WaitForBlocks" && len(n.Args) > 1 {
					calls++
					if isHeight(n.Args[1], heights) {
						bad = append(bad, n.Pos())
					}
				}
			}
			return true
		})
	}
	return calls, bad
}

func isHeight(e ast.Expr, heights map[string]bool) bool {
	switch e := e.(type) {
	case *ast.ParenExpr:
		return isHeight(e.X, heights)
	case *ast.Ident:
		return heights[e.Name] || namesHeight(e.Name)
	case *ast.SelectorExpr:
		return namesHeight(e.Sel.Name)
	case *ast.CallExpr:
		if calledName(e) == "Height" {
			return true
		}
		// A conversion such as int(height).
		fun, ok := e.Fun.(*ast.Ident)
		return ok && strings.Contains(fun.Name, "int") && len(e.Args) == 1 && isHeight(e.Args[0], heights)
	case *ast.BinaryExpr:
		x, y := isHeight(e.X, heights), isHeight(e.Y, heights)
		if e.Op == token.SUB {
			return x && !y
		}
		return e.Op == token.ADD && (x || y)
	}
	return false
}

// namesHeight matches currentHeight and haltHeight but not haltHeightDelta,
// which is a number of blocks.
func namesHeight(name string) bool {
	return strings.HasSuffix(strings.ToLower(name), "height")
}

func calledName(call *ast.CallExpr) string {
	switch fun := call.Fun.(type) {
	case *ast.SelectorExpr:
		return fun.Sel.Name
	case *ast.Ident:
		return fun.Name
	}
	return ""
}
