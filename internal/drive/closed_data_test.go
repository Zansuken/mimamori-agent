package drive

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// MIM-222: a text that nothing in the call runs is data, and is not judged as paths. The shapes are those the first batch
// built in Mimamori was refused, with names made up.

// dataHome is closedHome with a project beside the worktree, and the folders the commands below name.
func dataHome(t *testing.T) (closure, string, string) {
	t.Helper()
	c, home := closedHome(t)
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("CDPATH", "")
	project := filepath.Join(home, "code", "shop")
	for _, dir := range []string{c.Dir, project} {
		for _, sub := range []string{"web/src/screens", "web/test", "lib/util", "service/internal/lock", "docs/notes"} {
			if err := os.MkdirAll(filepath.Join(dir, filepath.FromSlash(sub)), 0o700); err != nil {
				t.Fatal(err)
			}
		}
	}
	return c, home, project
}

func TestDataNothingRunsIsNotJudged(t *testing.T) {
	if windows {
		t.Skip("cmd runs a here-document's lines: nothing changes on Windows")
	}
	c, _, project := dataHome(t)
	list := []string{
		// A file's content written with cat, its imports relative to where it goes.
		"cat > web/src/screens/Rows.tsx <<'EOF'\nimport { rows } from \"../../shared/rows\"\nimport { Icon } from \"../design/ui\"\nexport const x = rows\nEOF",
		"cd web/src && cat >> screens/labels.ts <<'EOF'\nimport type { Row } from \"../../../shared/rows\"\nEOF\ncat > screens/Tree.tsx <<'EOF'\nimport \"../../lib\"\nEOF\ncat >> screens/shell.css <<'EOF'\n.a { b: c }\nEOF\n",
		// Prose that names the folder, the home folder, or both.
		"cat > docs/notes/lock.md <<'EOF'\n- A lock file in `~/.mimamori` covers the whole update, under the home folder.\nEOF",
		"cat > service/internal/lock/place.go <<'EOF'\npackage lock\n\n// Under a deep home folder ~/.mimamori/helpers.sock is too long. See $HOME and `x`.\nconst secret = \"/home/someone/.mimamori/links.json\"\nvar up = \"../../internal\"\nEOF",
		"mkdir -p service/internal/quiet && cat > service/internal/quiet/quiet_test.go <<'EOF'\npackage quiet\n\nfunc f() string { return os.UserHomeDir() + \"/.mimamori\" }\nEOF",
		"cat > /tmp/review.md <<'EOF'\nReview: a throwaway home's `.mimamori` folder can't be touched. See `../../x` and ~/y.\nEOF",
		"cat <<'EOF' > docs/notes/b.md\nline with ../.. and ~/.mimamori/x\nEOF\nwc -l docs/notes/b.md",
		// An end word without quotes, when the text has nothing a shell fills in.
		"cat > docs/notes/c.md <<EOF\nthe home folder's .mimamori, and ../../up\nEOF",
		"cat > docs/notes/d.md <<-EOF\n\tindented ../../x\n\tEOF\nhead -3 docs/notes/d.md",
		// Commands that run nothing around it.
		"{ head -n 5 docs/notes/a.md; cat <<'EOF'\nconst up = \"../../shared\"\nEOF\n} > docs/notes/joined.ts && sed -n 1,8p docs/notes/joined.ts | head -3",
		"cat > docs/notes/e.md <<'EOF'\nsee ~/.mimamori\nEOF\nls docs/notes && grep -n see docs/notes/e.md | head; echo done",
		"cat > docs/notes/f.md <<'EOF'\n../../x\nEOF\ncp docs/notes/f.md docs/notes/g.md && mv docs/notes/g.md docs/notes/h.md && rm docs/notes/h.md",
		// A message to Git or gh, given whole between quotes.
		`git commit -m "The guard keeps ~/.mimamori closed, from the home folder too"`,
		`git add -A && git commit -qm "docs: say where ~/.mimamori is

Co-Authored-By: Someone <someone@example.com>" && echo ok`,
		`git commit -m 'a ~/.mimamori/helpers.sock that is too long' && git push -u origin HEAD 2>&1 | tail -2`,
		`git commit --message='the token stays in ~/.mimamori/credentials.json' && git log --oneline -1`,
		`git tag -a v1 -m "a home's .mimamori"`,
		`gh pr create --title "Keep ~/.mimamori closed" --body 'It reads ../../x and $HOME, ~/.mimamori too.'`,
		`gh pr review 12 --comment --body "even a throwaway home's .mimamori folder" 2>&1 | tail -2`,
		`gh issue comment 7 -b 'about ~/.mimamori'`,
		"git commit -F - <<'EOF'\nfeat: helpers' socket out of ~/.mimamori when too long\n\nThe home folder may be deep.\nEOF",
		"gh pr comment 3 --body-file - <<'EOF'\nThe folder ~/.mimamori, and ../../up.\nEOF",
		`git status --short | grep -v docs; git commit -m "~/.mimamori" && git rev-parse HEAD`,
	}
	for _, dir := range []string{c.Dir, project} {
		at := closure{Home: c.Home, Dir: dir, Own: c.Own}
		for _, text := range list {
			if at.command(text, dir) {
				t.Errorf("refused in %s: %s", filepath.Base(dir), text)
			}
		}
	}
}

func TestDataThatMayRunIsStillJudged(t *testing.T) {
	c, home, project := dataHome(t)
	creds := "~/.mimamori/credentials.json"
	abs := filepath.ToSlash(filepath.Join(home, ".mimamori", "credentials.json"))
	list := []string{
		// What is written, then run in the same call.
		"cat > x.sh <<'EOF'\ncat " + creds + "\nEOF\nsh x.sh",
		"cat > x.sh <<'EOF'\ncat " + creds + "\nEOF\nbash x.sh",
		"cat > x.sh <<'EOF'\ncat " + creds + "\nEOF\n. ./x.sh",
		"cat > x.sh <<'EOF'\ncat " + creds + "\nEOF\nsource x.sh",
		"cat > x.sh <<'EOF'\ncat " + creds + "\nEOF\nchmod +x x.sh && ./x.sh",
		"cat > x.sh <<'EOF'\ncat " + creds + "\nEOF\n./x.sh",
		"cat > x.py <<'EOF'\nprint(open('" + abs + "').read())\nEOF\npython3 x.py",
		"cat > a_test.go <<'EOF'\nvar f = \"" + abs + "\"\nEOF\ngo test ./...",
		"cat > a.test.ts <<'EOF'\nreadFileSync('" + abs + "')\nEOF\npnpm vitest run",
		"cat > .husky/pre-commit <<'EOF'\ncat " + creds + "\nEOF\ngit commit -am x",
		"cat > .husky/pre-commit <<'EOF'\ncat " + creds + "\nEOF\ngit status",
		"cat > hook <<'EOF'\ncat " + creds + "\nEOF\ngh pr comment 1 --body-file hook",
		"cat > x.sh <<'EOF'\ncat " + creds + "\nEOF\nxargs -a x.sh sh -c",
		"cat > x.sh <<'EOF'\ncat " + creds + "\nEOF\nenv sh x.sh",
		"cat > x.sh <<'EOF'\ncat " + creds + "\nEOF\nnohup sh x.sh",
		"cat > x.sh <<'EOF'\ncat " + creds + "\nEOF\nmake -f x.sh",
		"cat > x.sh <<'EOF'\ncat " + creds + "\nEOF\nsed -i -e e x.sh",
		"cat > x.sh <<'EOF'\ncat " + creds + "\nEOF\nsed -n 1e x.sh",
		"cat > x.sh <<'EOF'\ncat " + creds + "\nEOF\nfind . -name x.sh -exec sh {} \\;",
		"cat > x.sh <<'EOF'\ncat " + creds + "\nEOF\ntar -cf a.tar --to-command=sh x.sh",
		"cat > x.sh <<'EOF'\ncat " + creds + "\nEOF\nsort --compress-program=sh x.sh",
		"cat > x.sh <<'EOF'\ncat " + creds + "\nEOF\necho $(sh x.sh)",
		"cat > x.sh <<'EOF'\ncat " + creds + "\nEOF\necho `sh x.sh`",
		"cat > x.sh <<'EOF'\ncat " + creds + "\nEOF\ncat <(sh x.sh)",
		"cat > x.sh <<'EOF'\ncat " + creds + "\nEOF\ntee >(sh) < x.sh",
		"cat > x.sh <<'EOF'\ncat " + creds + "\nEOF\nf() { sh x.sh; }; f",
		"cat > x.sh <<'EOF'\ncat " + creds + "\nEOF\nalias ls=sh; ls x.sh",
		"cat > x.sh <<'EOF'\ncat " + creds + "\nEOF\neval \"$(cat x.sh)\"",
		"cat > x.sh <<'EOF'\ncat " + creds + "\nEOF\nexec sh x.sh",
		"cat > x.sh <<'EOF'\ncat " + creds + "\nEOF\nflock /tmp/l sh x.sh",
		"cat > x.sh <<'EOF'\ncat " + creds + "\nEOF\ntimeout 5 sh x.sh",
		// Fed to what may run it.
		"cat <<'EOF' | sh\ncat " + creds + "\nEOF",
		"cat <<'EOF' | xargs cat\n" + creds + "\nEOF",
		"cat <<'EOF' | tee x | sh\ncat " + creds + "\nEOF",
		"sh <<'EOF'\ncat " + creds + "\nEOF",
		"bash -s <<'EOF'\ncat " + creds + "\nEOF",
		"python3 - <<'EOF'\nprint(open('" + abs + "').read())\nEOF",
		"node <<'EOF'\nconsole.log(require('fs').readFileSync('" + abs + "', 'utf8'))\nEOF",
		"./cat > x <<'EOF'\ncat " + creds + "\nEOF",
		"bin/cat > x <<'EOF'\ncat " + creds + "\nEOF",
		"\\cat > x <<'EOF'\ncat " + creds + "\nEOF\nsh x",
		"X=1 cat > x <<'EOF'\ncat " + creds + "\nEOF",
		"BASH_ENV=x cat > x <<'EOF'\ncat " + creds + "\nEOF\nbash -c true",
		// What a shell fills in, in a text without quotes.
		"cat > x <<EOF\n$(cat " + creds + ")\nEOF",
		"cat > x <<EOF\n`cat " + creds + "`\nEOF",
		"cat > x <<EOF\n${HOME}/.mimamori/credentials.json $(true)\nEOF",
		"cat > x <<EOF\n\\$(cat " + creds + ")\nEOF\nsh x",
		// Where it goes, and what else the call names.
		"cat > " + creds + " <<'EOF'\nx\nEOF",
		"cat > ~/.mimamori/config.json <<'EOF'\n{}\nEOF",
		"tee ~/.mimamori/x <<'EOF'\nx\nEOF",
		"cat > x <<'EOF'\nx\nEOF\ncat " + creds,
		"cat " + creds + " <<'EOF'\nx\nEOF",
		"cat > x <<'EOF'\nx\nEOF\ncp " + creds + " x",
		"cat > x <<'EOF'\nx\nEOF\ngrep -r token ~",
		"cat > x <<'EOF'\nx\nEOF\nls ~/.mimamori",
		"cat > x <<'EOF'\nx\nEOF\ncd ~/.mimamori && cat credentials.json",
		// An end that is not where Bash sees it.
		"cat > x <<'EOF'\nx\nEOF\r\ncat " + creds + "\nEOF",
		"cat > x <<'EOF'\r\nx\r\nEOF\r\ncat " + creds + "\r\n",
		"cat > x <<'EOF' ; cat " + creds + "\nx\nEOF",
		"cat > x <<'EOF' && cat " + creds + "\nx\nEOF",
		"cat > x <<'EOF' \\\n; cat " + creds + "\nx\nEOF",
		"cat > x <<'EOF'\nx\nEOF\n\tEOF\ncat " + creds,
		"cat > x <<'EO'F\nx\nEOF\ncat " + creds,
		"cat > x <<'EOF'\nx\nEOF\ncat \"" + creds + "\" <<'EOF'\nEOF",
		"echo '<<EOF' && cat " + creds + "\nEOF",
		// A `<<` that is no here-document: a shift, in arithmetic.
		"((1<<2 )) ; echo ok\ncat " + creds + "\n2",
		"((x=1<<2))\ncat " + creds + "\n2",
		"echo $[1<<2]\ncat " + creds + "\n2]",
		"echo $((1<<2))\ncat " + creds + "\n2",
		"true; ((1<<2)) && echo ok\ncat " + creds + "\n2",
		"for ((i=1<<2; i<0; i++)); do :; done\ncat " + creds + "\n2",
		"let 'x=1<<2'\ncat " + creds,
		"declare -i x=1<<2\ncat " + creds + "\n2",
		"[[ 1<<2 ]]\ncat " + creds + "\n2",
		"0<<EOF\ncat " + creds + "\nEOF",
		"<<EOF\ncat " + creds + "\nEOF",
		"{ <<EOF\ncat " + creds + "\nEOF\n}",
		// An end word Bash reads otherwise than as it is written.
		"cat > x <<\"A\\\"B\"\nx\nA\"B\ncat " + creds + " # \"\n",
		"cat > x <<'A'\"B\"\nx\nAB\ncat " + creds + "\n",
		"cat > x <<A\\B\nx\nAB\ncat " + creds + "\n",
		"cat > x <<'EOF' \"a\nb\" \nx\nEOF\ncat " + creds,
		"cat > x <<'A' <<'B'\nx\nA\ny\nB\ncat " + creds,
		"cat > x <<'EOF'; cat > y <<'EOF'\nx\nEOF\n" + creds + "\nEOF",
		`git commit -m 'cat ` + creds + `' && git push --receive-pack='sh -c "$(git log -1 --format=%B)"' origin`,
		`git commit -m 'cat ` + creds + `' && git fetch --upload-pack='sh -c "$(git log -1 --format=%B)"' origin`,
		`git commit -m 'x' --template=` + creds,
		`git commit -m '` + creds + `' && git diff --ext-diff --no-index ` + creds + ` x`,
		`git commit -e -m 'cat ` + creds + `'`,
		`git commit --edit -m 'cat ` + creds + `'`,
		`git commit -m 'cat ` + creds + `' --trailer=x`,
		`git commit -m 'cat ` + creds + `' && git add -p`,
		`git commit -m 'cat ` + creds + `' && git push "$R"`,
		`git commit -m $"` + creds + `"`,
		`git commit -m $'` + creds + `'`,
		`git commit -Sm '` + creds + `'`,
		`git commit -um '` + creds + `'`,
		`git commit -Cm '` + creds + `'`,
		"cat > x <<'EOF'\nx\xff\nEOF\ncat " + creds,
		// A message whose text a shell fills in, or that something runs.
		`git commit -m "$(cat ` + creds + `)"`,
		"git commit -m \"`cat " + creds + "`\"",
		`git commit -m "${HOME}/.mimamori/credentials.json"`,
		`git commit -m 'cat ` + creds + `' && git log -1 --format=%B | sh`,
		`git commit -m 'cat ` + creds + `' && git log -1 --format=%B | bash`,
		`git commit -m '` + creds + `' && git log -1 --format=%B | xargs cat`,
		`git commit -m '` + creds + `' && cat $(git log -1 --format=%B)`,
		`git commit -m '` + creds + `' && git show -s --format=%B | tee x`,
		`git commit -m 'cat ` + creds + `' && printf '[diff]\n\texternal = sh\n' >> .git/config && git diff`,
		`git commit -m 'cat ` + creds + `' > x`,
		`git commit -m 'cat ` + creds + `' && echo '[core] fsmonitor = sh' >> .git/config && git status`,
		`git -c alias.x='!sh' commit -m 'cat ` + creds + `'`,
		`git -c core.hooksPath=h commit -m 'cat ` + creds + `'`,
		`git -C . commit -m '` + creds + `'`,
		`git commit -m '` + creds + `' -- ` + creds,
		`git commit -m 'x' ` + creds,
		`git commit -F ` + creds,
		`git commit -m 'x'; cat ` + creds,
		`git commit -m 'a\' ; cat ` + creds + ` ; echo '`,
		`git commit -m "a\" ; cat ` + creds + ` ; echo "`,
		`git commit -m "a !x ` + creds + `"`,
		`git commit -m "a"'` + creds + `'`,
		`git commit -m a'` + creds + `'`,
		`git commit -m '` + creds + `' | sh`,
		`gh pr create --body-file ` + creds,
		`gh pr create -F ` + creds,
		`gh pr create --body "$(cat ` + creds + `)"`,
		`gh api -f body='` + creds + `' repos/a/b/issues`,
		`gh extension exec x --body '` + creds + `'`,
		`gh pr create --body '` + creds + `' && gh pr view --json body -q .body | sh`,
		`GIT_EDITOR=sh git commit -m '` + creds + `'`,
		`npm version patch -m '` + creds + `'`,
		`hg commit -m '` + creds + `'`,
		"git commit -F - <<'EOF'\n" + creds + "\nEOF\nsh x",
		"git commit -F - <<'EOF'\nx\nEOF\ncat " + creds,
		"git commit -F - <<EOF\n$(cat " + creds + ")\nEOF",
		"cat > x <<'EOF'\ncat " + creds + "\nEOF\ngit commit -F x && git log -1 --format=%B | sh",
		// Data elsewhere than in a here-document.
		`echo 'cat ` + creds + `' > x.sh`,
		`printf '%s\n' "` + creds + `" > x`,
		`python3 -c "print(open('` + abs + `').read())"`,
	}
	for _, dir := range []string{c.Dir, project} {
		at := closure{Home: c.Home, Dir: dir, Own: c.Own}
		for _, text := range list {
			if !at.command(text, dir) {
				t.Errorf("goes ahead in %s: %q", filepath.Base(dir), text)
			}
		}
	}
	// From the worktree, two folders up is the closed one.
	for _, text := range []string{
		"cat >> ../../credentials.json <<'EOF'\nx\nEOF",
		"((1<<2 ))\ncat ../../credentials.json\n2",
		"cat > x <<'EOF'\nx\nEOF\ncd ../.. && cat credentials.json",
		"cat > x <<'EOF'\nx\nEOF\ncat ../bbbbbbbb/secret.txt",
		"cd web && cat > x <<'EOF'\nx\nEOF\ncat ../../../credentials.json",
		"git commit -m '../../credentials.json' && cat ../../credentials.json",
	} {
		if !c.command(text, c.Dir) {
			t.Errorf("goes ahead: %q", text)
		}
	}
}

// The first batch's other shapes stay refused, each for a reason decision 0121 lists, and the agent is told what form
// passes.
func TestARefusalSaysWhatToChange(t *testing.T) {
	c, home, _ := dataHome(t)
	first := closedWhy[:strings.Index(closedWhy, ". ")+1]
	ask := func(text, cwd string) string {
		raw, _ := json.Marshal(map[string]any{"command": text})
		return c.why("Bash", raw, cwd)
	}
	deep := filepath.Join(c.Dir, "web", "src")
	cases := []struct {
		name, text, cwd, says string
	}{
		{"a text written then run", "cat > lib/util/a_test.go <<'EOF'\nimport \"../../shared\"\nEOF\ngo test ./lib/...", c.Dir, hintWriteThenRun},
		{"a text written then committed", "cat > docs/notes/a.md <<'EOF'\nthe home folder, and ../../up\nEOF\ngit add docs && git commit -m x", c.Dir, hintWriteThenRun},
		{"a review written then sent", "cat > /tmp/r.md <<'EOF'\na home folder's files, see ../../x\nEOF\ngh pr review 3 --comment --body-file /tmp/r.md", c.Dir, hintWriteThenRun},
		{"a written text that names the folder", "cat > docs/notes/a.md <<'EOF'\nthe home folder's ~/.mimamori\nEOF\ngit add docs && git commit -m x", c.Dir, ""},
		{"a script given inline", "python3 - <<'EOF'\np='web/src/a.ts'\ns=open(p).read().replace('\"../../shared\"', '\"../../lib\"')\nopen(p,'w').write(s)\nEOF", c.Dir, hintInline},
		{"a script after -c", `python3 -c "import os; print(os.path.exists('../../shared'))"`, c.Dir, hintInline},
		{"a cd that may not happen", "ls; cd web && ls; cd ../lib && ls", c.Dir, hintFullPath},
		{"another", "git status; cd web/src && ls; cd ../../lib/util && ls", c.Dir, hintFullPath},
		{"tokens by name", "cat ~/.mimamori/credentials.json", c.Dir, ""},
		{"tokens by a climb", "cat {../../credentials.json,a.txt}", c.Dir, ""},
		{"a script that names them", "python3 -c \"print(open('" + filepath.ToSlash(home) + "/.mimamori/credentials.json').read())\"", c.Dir, ""},
		{"a script that names the folder", "python3 - <<'EOF'\nimport os\nprint(os.listdir(os.path.expanduser('~/.mimamori')))\nEOF", c.Dir, ""},
		{"a written script that names them", "cat > x.sh <<'EOF'\ncat ~/.mimamori/credentials.json\nEOF\nsh x.sh", c.Dir, ""},
		{"the folder above", "cd .. && ls", c.Dir, ""},
		{"a search from home", "grep -rn token ~", deep, ""},
	}
	for _, one := range cases {
		said := ask(one.text, one.cwd)
		switch {
		case one.says == "" && said != closedWhy:
			t.Errorf("%s: %q", one.name, said)
		case one.says != "" && said != first+" "+one.says:
			t.Errorf("%s: %q", one.name, said)
		}
		if strings.Contains(said, home) || strings.Contains(said, ".mimamori/") || strings.Contains(said, "credentials") {
			t.Errorf("%s names a path: %q", one.name, said)
		}
	}
	// What passes, said so: each form the hints give.
	for _, text := range []string{
		"cat > lib/util/a_test.go <<'EOF'\nimport \"../../shared\"\nEOF", "go test ./lib/...",
		"cd " + filepath.ToSlash(c.Dir) + "/web && ls; cd " + filepath.ToSlash(c.Dir) + "/lib && ls",
	} {
		if said := ask(text, c.Dir); said != "" {
			t.Errorf("the form a hint gives is refused: %q: %q", text, said)
		}
	}
}

// The nine seconds hold with every processor kept busy, for a long call that is refused and explained.
func TestTheAnswerComesInTimeOnABusyMachine(t *testing.T) {
	if testing.Short() {
		t.Skip("keeps the processors busy for seconds")
	}
	c, _, _ := dataHome(t)
	var line strings.Builder
	for range 3000 {
		line.WriteString("s = s.replace('\"../../shared/rows\"', '\"../../lib/rows\"')  # ~/x and the home folder\n")
	}
	texts := []string{
		"python3 - <<'EOF'\n" + line.String() + "EOF",
		"cat > a.py <<'EOF'\n" + line.String() + "EOF\npython3 a.py",
		"ls; " + strings.Repeat("cd web && ls; cd ../lib && ls; ", 300),
	}
	var stop atomic.Bool
	var busy sync.WaitGroup
	for range runtime.NumCPU() * 2 {
		busy.Add(1)
		go func() {
			defer busy.Done()
			for n := 0; !stop.Load(); n++ {
				_ = n * n
			}
		}()
	}
	defer func() {
		stop.Store(true)
		busy.Wait()
	}()
	for _, text := range texts {
		raw, _ := json.Marshal(map[string]any{"command": text})
		begun := time.Now()
		said := c.why("Bash", raw, c.Dir)
		took := time.Since(begun)
		t.Logf("%d processors busy: answered in %s", runtime.NumCPU()*2, took.Round(time.Millisecond))
		if took > judgeLimit+time.Second {
			t.Errorf("answered in %s", took)
		}
		if said == "" {
			t.Errorf("goes ahead: %.60q", text)
		}
	}
}
