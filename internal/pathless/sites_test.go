package pathless

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// MIM-218: `mima serve` logs no error whole. Every call of its log that is given an error as it is, by the name an error
// goes by, fails here: it goes through Bare, or the log says a code.
func TestNoLogCallIsGivenAnErrorAsItIs(t *testing.T) {
	agent, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	logs := map[string]bool{"Log": true, "log": true}
	seen := 0
	for _, root := range []string{filepath.Join(agent, "internal"), filepath.Join(agent, "cmd")} {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			if _, err := os.Stat(path); err != nil {
				return err
			}
			file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
			if err != nil {
				return err
			}
			ast.Inspect(file, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				isLogger := sel.Sel.Name == "Printf" && isIdent(sel.X, "logger")
				if !isLogger && !logs[sel.Sel.Name] {
					return true
				}
				seen++
				for _, arg := range call.Args {
					if isIdent(arg, "err") || isIdent(arg, "e") {
						t.Errorf("%s: a log call is given an error as it is: use Bare", filepath.Base(path))
					}
				}
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if seen < 50 {
		t.Errorf("only %d log calls found: the walk is wrong", seen)
	}
}

func isIdent(x ast.Expr, name string) bool {
	id, ok := x.(*ast.Ident)
	return ok && id.Name == name
}
