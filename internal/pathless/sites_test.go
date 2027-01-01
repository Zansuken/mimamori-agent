package pathless

import (
	"go/ast"
	"go/build"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

// MIM-218: `mima serve` logs no error whole. Every call of its log that is given a value of type error as it is, or the
// text of one (err.Error()), fails here, whatever the value is named: it goes through Bare, or the log says a code. The
// calls are type-checked, so a renamed variable, a field or a result passed straight in is found too.
func TestNoLogCallIsGivenAnErrorAsItIs(t *testing.T) {
	agent, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	var dirs []string
	for _, root := range []string{filepath.Join(agent, "internal"), filepath.Join(agent, "cmd")} {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err == nil && d.IsDir() {
				dirs = append(dirs, path)
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	errorType := types.Universe.Lookup("error").Type()
	isError := func(typ types.Type) bool {
		return typ != nil && types.Implements(typ, errorType.Underlying().(*types.Interface))
	}
	seen, typed := 0, 0
	// One importer for all: each new one reads the whole standard library again.
	fset := token.NewFileSet()
	source := importer.ForCompiler(fset, "source", nil)
	for _, dir := range dirs {
		pkg, err := build.Default.ImportDir(dir, 0)
		if err != nil {
			continue
		}
		var files []*ast.File
		for _, name := range pkg.GoFiles {
			file, err := parser.ParseFile(fset, filepath.Join(dir, name), nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			files = append(files, file)
		}
		info := &types.Info{Types: map[ast.Expr]types.TypeAndValue{}}
		// What can't be checked (a package that failed to load) leaves the type of an argument unknown: the name is then
		// all there is to go by, below.
		conf := types.Config{Importer: source, Error: func(error) {}}
		_, _ = conf.Check(pkg.ImportPath, fset, files, info)
		for _, file := range files {
			ast.Inspect(file, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok || !logs(call) {
					return true
				}
				seen++
				for _, arg := range call.Args {
					if bared(arg) {
						continue
					}
					at := fset.Position(arg.Pos())
					if tv, ok := info.Types[arg]; ok && tv.Type != nil {
						typed++
						if isError(tv.Type) {
							t.Errorf("%s:%d: a log call is given an error as it is: use pathless.Bare", filepath.Base(at.Filename), at.Line)
						}
					} else if id, ok := arg.(*ast.Ident); ok && (id.Name == "err" || id.Name == "e") {
						t.Errorf("%s:%d: a log call is given %s as it is: use pathless.Bare", filepath.Base(at.Filename), at.Line, id.Name)
					}
					if text := errorText(arg); text != nil {
						if tv, ok := info.Types[text]; (ok && isError(tv.Type)) || (!ok && isIdent(text, "err")) {
							t.Errorf("%s:%d: a log call is given the text of an error: use pathless.Bare", filepath.Base(at.Filename), at.Line)
						}
					}
				}
				return true
			})
		}
	}
	if seen < 50 || typed < 50 {
		t.Errorf("%d log calls found, %d of their arguments typed: the walk or the check is wrong", seen, typed)
	}
}

// logs says whether a call is the daemon's log, or a line of the terminal that `mima serve` writes.
func logs(call *ast.CallExpr) bool {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	switch sel.Sel.Name {
	case "Log", "log":
		return true
	case "Printf":
		return isIdent(sel.X, "logger")
	case "Fprintf", "Fprintln", "Fprint":
		// What `mima serve` says in the terminal: its words start with its own name.
		if len(call.Args) > 1 && isStderr(call.Args[0]) {
			for _, arg := range call.Args[1:] {
				if lit, ok := arg.(*ast.BasicLit); ok && strings.HasPrefix(strings.Trim(lit.Value, "\"`"), "mima serve") {
					return true
				}
			}
		}
	}
	return false
}

func isStderr(x ast.Expr) bool {
	sel, ok := x.(*ast.SelectorExpr)
	return ok && sel.Sel.Name == "Stderr" && isIdent(sel.X, "os")
}

// bared says whether an argument is the result of Bare.
func bared(x ast.Expr) bool {
	call, ok := x.(*ast.CallExpr)
	if !ok {
		return false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	return ok && sel.Sel.Name == "Bare" && isIdent(sel.X, "pathless")
}

// errorText is e of an argument written e.Error(), nil for any other.
func errorText(x ast.Expr) ast.Expr {
	call, ok := x.(*ast.CallExpr)
	if !ok || len(call.Args) != 0 {
		return nil
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Error" {
		return nil
	}
	return sel.X
}

func isIdent(x ast.Expr, name string) bool {
	id, ok := x.(*ast.Ident)
	return ok && id.Name == name
}
