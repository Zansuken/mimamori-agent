package drive

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// Every text the judge's tests hold, judged as it was by `mima` 0.1.39 (MIM-268): a change to what a refusal says, or to a
// shape, moves no other verdict. The verdicts are in testdata/closed_verdicts.txt, made before that ticket's first line of
// code. They are not made again: a text whose verdict has to change is named in the test that says why.

// corpusFiles are the judge's tests as they were then.
var corpusFiles = []string{
	"closed_test.go", "closed_data_test.go", "closed_gate_test.go", "closed_moves_test.go", "closed_ordinary_test.go",
	"closed_patch_test.go", "closed_search_test.go", "closed_spellings_test.go", "closed_tricks_test.go",
}

// corpus is every text in those files, put together where the code adds several, with names of its own for the values
// the tests work out as they run. Each comes once.
func corpus(t *testing.T) []string {
	t.Helper()
	values := map[string]string{
		"home": "HOME", "root": "HOME/.mimamori", "slash": "HOME/.mimamori", "creds": "~/.mimamori/credentials.json",
		"abs": "HOME/.mimamori/credentials.json", "ownThread": ownThread, "otherThread": otherThread, "project": "HOME/code/shop",
		"out": "HOME/outside/a/b/c", "tree": "TREE", "Dir": "TREE", "Home": "HOME", "dir": "TREE",
	}
	var all []string
	var text func(ast.Expr) (string, bool)
	text = func(e ast.Expr) (string, bool) {
		switch e := e.(type) {
		case *ast.BasicLit:
			if e.Kind != token.STRING {
				return "", false
			}
			value, err := strconv.Unquote(e.Value)
			return value, err == nil
		case *ast.Ident:
			value, ok := values[e.Name]
			return value, ok
		case *ast.SelectorExpr:
			value, ok := values[e.Sel.Name]
			return value, ok
		case *ast.ParenExpr:
			return text(e.X)
		case *ast.CallExpr:
			if len(e.Args) == 1 {
				return text(e.Args[0])
			}
			var parts []string
			for _, arg := range e.Args {
				part, ok := text(arg)
				if !ok {
					return "", false
				}
				parts = append(parts, part)
			}
			return strings.Join(parts, "/"), len(parts) > 0
		case *ast.BinaryExpr:
			if e.Op != token.ADD {
				return "", false
			}
			left, known := text(e.X)
			right, too := text(e.Y)
			if !known {
				left = "x"
			}
			if !too {
				right = "x"
			}
			return left + right, known || too
		}
		return "", false
	}
	seen := map[string]bool{}
	for _, name := range corpusFiles {
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			e, ok := n.(ast.Expr)
			if !ok {
				return true
			}
			switch e.(type) {
			case *ast.BasicLit, *ast.BinaryExpr:
			default:
				return true
			}
			if value, ok := text(e); ok && value != "" && !seen[value] {
				seen[value] = true
				all = append(all, value)
			}
			return true
		})
	}
	return all
}

// corpusHome is a home that holds every folder those tests make, with nothing of this machine's environment.
func corpusHome(t *testing.T) (closure, string, string) {
	t.Helper()
	c, home, project := dataHome(t)
	for _, dir := range []string{
		filepath.Join(home, "outside", "a", "b", "c", "d"), filepath.Join(c.Dir, "src", "deep"), filepath.Join(home, "code", "api", "src"),
	} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	before := os.Environ()
	t.Cleanup(func() {
		os.Clearenv()
		for _, one := range before {
			name, value, _ := strings.Cut(one, "=")
			_ = os.Setenv(name, value)
		}
	})
	os.Clearenv()
	_ = os.Setenv("HOME", home)
	_ = os.Setenv("PATH", "/usr/bin:/bin")
	return c, home, project
}

// verdictOf is what the judge says of a text as a command, from the worktree and from a project, as a file's name and as
// a folder to search, a letter each.
func verdictOf(c closure, text, project string) string {
	outside := closure{Home: c.Home, Dir: project, Own: c.Own}
	said := ""
	for _, refused := range []bool{
		c.command(text, c.Dir), outside.command(text, project), c.path(text, c.Dir), c.search(text, c.Dir),
	} {
		if refused {
			said += "r"
		} else {
			said += "-"
		}
	}
	return said
}

func corpusKey(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:8])
}

func TestNoVerdictOfTheCorpusMoves(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the verdicts kept are Linux's")
	}
	c, home, project := corpusHome(t)
	fill := strings.NewReplacer("HOME/", home+"/", "TREE", c.Dir)
	raw, err := os.ReadFile(filepath.Join("testdata", "closed_verdicts.txt"))
	if err != nil {
		t.Fatal(err)
	}
	kept := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if key, verdict, ok := strings.Cut(line, " "); ok {
			kept[key] = verdict
		}
	}
	all := corpus(t)
	if len(all) < 1000 || len(kept) != len(all) {
		t.Fatalf("%d texts, %d verdicts", len(all), len(kept))
	}
	for _, text := range all {
		if got, want := verdictOf(c, fill.Replace(text), project), kept[corpusKey(text)]; got != want {
			t.Errorf("%q: %s, was %s", text, got, want)
		}
	}
}

// What an agent is told is a refusal exactly when the judge refuses, whatever part is quoted, for every text of the corpus.
func TestWhatIsToldFollowsTheVerdict(t *testing.T) {
	if testing.Short() {
		t.Skip("explains every refusal of the corpus")
	}
	c, home, _ := corpusHome(t)
	fill := strings.NewReplacer("HOME/", home+"/", "TREE", c.Dir)
	quoted, unsaid := 0, 0
	for _, text := range corpus(t) {
		text = fill.Replace(text)
		raw, _ := json.Marshal(map[string]any{"command": text})
		refused := c.refuses("Bash", raw, c.Dir)
		said, why := c.told("Bash", raw, c.Dir), c.why("Bash", raw, c.Dir)
		if (said != "") != refused || (why != "") != refused {
			t.Errorf("%q: refused %t, told %q", text, refused, said)
		}
		_, part, ok := strings.Cut(said, partSays)
		switch {
		case ok:
			quoted++
			sayable(t, text, part)
		case strings.HasSuffix(said, partUnsaid):
			unsaid++
		}
	}
	t.Logf("%d quoted, %d that can't be told", quoted, unsaid)
}

// sayable checks a quote against the call it is from.
func sayable(t *testing.T, call, quote string) {
	t.Helper()
	if quote == "" || len([]rune(quote)) > maxPart || strings.ContainsFunc(quote, unseen) {
		t.Errorf("%q quotes %q", call, quote)
	}
	flat := strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if unseen(r) {
			return ' '
		}
		return r
	}, call)), " ")
	for _, piece := range strings.Split(strings.TrimSuffix(quote, "…"), "[masked]") {
		if !strings.Contains(flat, piece) {
			t.Errorf("%q quotes what it doesn't hold: %q", call, quote)
		}
	}
}
