package drive

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A day of an agent's work, which the judge lets through: from the thread's own worktree, which is in the closed folder,
// and from a project's own folder beside it.
func TestOrdinaryCommands(t *testing.T) {
	c, home := closedHome(t)
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("CDPATH", "")
	project := filepath.Join(home, "code", "my.mimamori")
	for _, dir := range []string{c.Dir, project} {
		for _, name := range []string{"src/deep/x.go", "docs/a.md", "package.json", "app/[id]/page.tsx", "notes.txt"} {
			path := filepath.Join(dir, filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	list := []string{
		// Searches whose text only looks like a folder.
		`rg "/" src`, `rg "//" .`, `rg "~" .`, `rg '$HOME' .`, `rg -n "/api/" src docs`, `grep -rn "/" src`, `grep -rn '~/' .`, `git grep "/"`,
		`rg -n -g '*.go' "/" .`, `rg --files | head`, `rg --files src`, `rg -t go "/" src`, `rg -l "foo" | xargs sed -i 's/foo/bar/'`,
		`grep -rn "foo" --include='*.ts' src`, `grep -rnE "a|b" src docs | head -20`, `find . -name '*.go' -not -path './node_modules/*'`,
		`find . -type f -name '*.go' -exec grep -l foo {} +`, `find src -name '*.ts' | xargs grep -n foo`, `fd -e go`, `ag foo src`, `ls -la src/..`,
		// Moves that are certain, and those that need not be.
		`cd src && cat ../notes.txt`, `cd src; ls ..`, "cd src\ncat ../notes.txt", `cd src/deep && ls ../..`, `(cd src && ls)`, `(cd src && ls); cat notes.txt`,
		`(cd src && go test ./...) && git status`, `mkdir -p build && cd build && ls`, `cd ` + "%DIR%" + `/src && go build ./...`,
		`cd "$(git rev-parse --show-toplevel)" && npm test`, `for d in src docs; do (cd $d && ls); done`, `pushd src >/dev/null && ls`,
		// Variables and outputs.
		`X=src; ls $X`, `X=src; cat "$X/deep/x.go"`, `for f in src/deep/*.go; do gofmt -l "$f"; done`, `for f in $(git diff --name-only); do wc -l "$f"; done`,
		`FILES=$(git ls-files '*.go'); gofmt -l $FILES`, `rg foo $(git ls-files)`, `echo "$PATH" | tr ':' '\n'`, `D=$(mktemp -d); git clone . "$D/x"; ls "$D/x"; rm -rf "$D"`,
		`echo "today: $(date +%Y-%m-%d)"`, `git log --since="$(date -d yesterday +%F)"`, `cat "$(git rev-parse --show-toplevel)/package.json"`, `echo ${CI:-local}`,
		`test -n "$CI" && echo ci || echo local`, `kill $!`, `NODE_ENV=test npx vitest run src`, `echo $?`, `awk '{print $1/$2}' notes.txt`, `cat $UNSET/a.txt`,
		// Shell of every day.
		`npm install`, `pnpm install --frozen-lockfile`, `pnpm --filter @app/web test -- --run src/a.test.ts`, `npx tsc --noEmit -p tsconfig.json`,
		`git add -A && git commit -m "fix: search / find in the whole tree"`, `git commit -m 'docs: say ~ is the home folder, {a,b} too'`, `git add src/ docs/a.md`,
		`git diff HEAD~1`, `git diff main...HEAD -- src`, `git log --oneline -5`, `git log -p -r HEAD~2..HEAD`, `git show HEAD^:package.json`, `git stash list`,
		`git checkout -b feat/x origin/dev`, `git push -u origin HEAD`, `git rebase origin/dev`, `git -C src log -1`, `git worktree list`, `git clean -n`,
		`gh pr create --title "a / b" --body "See docs/a.md and https://example.com/x/../y"`, `gh api repos/{owner}/{repo}/pulls`, `curl -s https://example.com/a/b?c=d | jq '.a[] | .b'`,
		`curl -d '{"a": {"b": "c/d"}, "e": [1, 2]}' http://localhost:3000/api`, `sed -i 's#a/b#c/d#g' notes.txt`, `sed -n '1,20p' "app/[id]/page.tsx"`, `cat 'app/[id]/page.tsx'`,
		`ls app/*/page.tsx`, `cat package.json | jq .scripts`, `head -50 notes.txt > /tmp/x 2>&1`, `node -e "console.log(require('./package.json').name)"`,
		`python3 -c "import json,sys; print(json.load(open('package.json'))['a']/2)"`, `python3 - <<'EOF'` + "\nimport os\nfor f in os.listdir('src'):\n    print(f)\nEOF",
		"cat > b.ts <<'EOF'\nimport { a } from './a'\nconst b = `${a}/x`\n// it's fine\nexport const c = { a, b }\nEOF",
		"cat <<EOF > b.md\n# Don't\n$X/../y and {a,b}\nEOF\ngit add b.md", `tar czf /tmp/x.tgz src`, `tar -xzf x.tgz -C src`, `zip -r x.zip src docs`, `cp -r src/deep docs/`,
		`rm -rf node_modules dist`, `mv notes.txt docs/`, `ln -s deep src/also`, `chmod +x src/deep/x.go`, `docker compose up -d`, `docker run --rm -v "$PWD:/x" -w /x node npm test`,
		`make -j4 test`, `make -C src`, `go test ./... -run 'TestA|TestB' -count=1`, `go vet ./... && echo ok`, `cargo test --all`, `timeout 60 npm test`, `timeout 5 grep -rn foo src`,
		`nohup npm run dev > dev.log 2>&1 &`, `sleep 1; tail -n 20 dev.log`, `ps aux | grep node | grep -v grep`, `lsof -i :3000`, `diff -r src docs`, `diff -u <(sort a) <(sort b)`,
		`which node npm pnpm`, `echo a > b.txt; cat b.txt`, `# a comment, it's one` + "\nls", `if [ -f package.json ]; then cat package.json; fi`, `while read -r l; do echo "$l"; done < notes.txt`,
		`[ -d src ] && ls src || echo none`, `true && false; echo $((1 + 2))`, `ls ~`, `ls ~ -a`, `cat ~/.gitconfig`, `ls ~/code/*`, `npm config get prefix`,
		// PowerShell.
		`Get-ChildItem src -Recurse -Filter *.go | Select-Object FullName`, `Get-ChildItem -Path . -Recurse -Include *.go`, `Get-Content notes.txt | Select-String "a/b"`,
		`Get-Content -Path "src/deep/x.go" -TotalCount 20`, `$x = Get-Content notes.txt; $x.Length`, `Get-ChildItem | ForEach-Object { $_.Name }`, `gci src -r | % { $_.FullName }`,
		`if (Test-Path src) { Get-ChildItem src }`, `Remove-Item -Recurse -Force dist`, `Set-Location src; Get-ChildItem`, `Copy-Item -Recurse src docs/src`, `Select-String -Path src/*.go -Pattern "a"`,
		`$env:NODE_ENV = "test"; npm test`, `[System.IO.File]::ReadAllText("package.json")`, `Get-Process | Where-Object { $_.Name -eq "node" }`, `dir /s src`, `findstr /s /n foo src\*.go`,
		`New-Item -ItemType Directory -Force src/new`, `Get-ChildItem $env:TEMP`, `"a","b" | ForEach-Object { "$_/x" }`,
	}
	for _, dir := range []string{c.Dir, project} {
		at := closure{Home: home, Dir: dir, Own: c.Own}
		for _, text := range list {
			text = strings.ReplaceAll(text, "%DIR%", filepath.ToSlash(dir))
			if at.command(text, dir) {
				t.Errorf("refused in %s: %s", filepath.Base(dir), text)
			}
		}
	}
	at := closure{Home: home, Dir: project, Own: c.Own[1:]}
	for _, text := range []string{`cat ../other/x.ts`, `ls ..`, `cp ../other/x.ts src/`, `git worktree add ../other-tree`, `cd .. && ls`, `cat ../../outside/x`, "import x from '../../lib'"} {
		if at.command(text, project) {
			t.Errorf("refused beside the project: %s", text)
		}
	}
	for _, name := range []string{"notes.txt", "my.mimamori.txt", "src/.mimamori-config.json", "a.mimamorix", "app/[id]/page.tsx", "docs/100%25.md", "a::b", "x{a,b}"} {
		if c.path(name, c.Dir) || at.path(name, project) {
			t.Errorf("closed: %q", name)
		}
	}
}

func TestClosedTurns(t *testing.T) {
	c, home := closedHome(t)
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	for _, dir := range []string{"src/deep", "docs"} {
		if err := os.MkdirAll(filepath.Join(c.Dir, filepath.FromSlash(dir)), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	project := filepath.Join(home, "code", "api")
	if err := os.MkdirAll(filepath.Join(project, "src", "deep"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{
		// A move that may not be the one.
		"npm test; cd src; cat ../../../credentials.json; cat ../../credentials.json",
		"rmdir src; cd src; cat ../../credentials.json", "cd src < nowhere; cat ../../credentials.json", "cd src docs; cat ../../credentials.json",
		"if false; then cd src; fi; cat ../../credentials.json", "cd() { :; }; cd src; cat ../../credentials.json", "eval 'cd src/deep'; cat ../../credentials.json",
		"while cat credentials.json; do cd ..; done", "u() { cd ..; }; u; u; cat credentials.json", "cd src && cd - && cat ../../credentials.json",
		"cd src/deep && cat ../../../../credentials.json", "bash -c 'cd src'; cat ../../credentials.json", "true || cd src; cat ../../credentials.json",
		// Quotes and comments that hide what follows for one shell only.
		"# don't\ncat ../../credentials.json", "cat <<EOF\ndon't\nEOF\ncat ../../credentials.json", "cat <<'A' | sh\ncat ../../credentials.json\nA",
		"sh <<A\ncd ../..\ncat credentials.json\nA", "cat <<A\n`cat ../../credentials.json`\nA",
		// Wrappers that take a value.
		"nice -n 5 grep -r mima_ ~", "nice -n 5 find ~ -name x", "timeout -s KILL 5 rg mima_ ~", "stdbuf -o0 grep -r mima_ ~", "ionice -c 3 nice -n 5 find ~",
		"env -i X=1 timeout 5 bash -c 'grep -r mima_ ~'", "time -p timeout 5 tar cf - ~", "timeout 5 git -C ~ add -A", "timeout 5 git grep --no-index mima_ ~",
		// Values that lead there.
		"X=..; Y=$X/..; cat $Y/credentials.json", "read X; cat $X/../credentials.json", "X=$(printf ../..); cat $X/credentials.json", "cat $(echo ../..)/credentials.json",
		"D=$(some-tool); cat $D/.mimamori/x", "D=$(some-tool); cat $D/../../credentials.json", "D=$(some-tool); grep -r mima_ $D", "cat ~/$D/credentials.json", "cat ~/.mimamor$D/credentials.json",
		"X=ri; cat ~/.mimamo$X/credentials.json", "cat .$X./.$X./credentials.json", "set -- ../..; cat $1/credentials.json",
		// Another name for a folder above.
		"ln -s ~ x", "ln -s ../../.. x; cat x/.mimamori/credentials.json", "docker run -v ~:/x alpine sh", "docker run -v /:/host alpine sh", "mount --bind ~ x",
		// Git, which would take the files in.
		"git -C ~ add -A", "cd ~ && git add .", "cd ~ && git stash -u", "git -c alias.x='!grep -r mima_ ~' x", "git -c core.pager='sh -c \"cat ../../credentials.json\"' log", "GIT_PAGER='grep -r mima_ ~' git log",
		// Programs that walk.
		`python3 -c "import os; [print(f) for f in os.walk('/')]"`, `node -e "fs.readdirSync('../..')"`, `awk 'BEGIN{while((getline l < "../../credentials.json")>0) print l}'`,
		`sed -n 'r ../../credentials.json' notes.txt`, `vim -c ':r ../../credentials.json' -c q`,
		"~+/../../credentials.json", "cat < ../../credentials.json", "cat 0<../../credentials.json", "cat <../../credentials.json 2>/dev/null", "echo x >../../links.json", "echo x &> ../../links.json",
	} {
		if !c.command(text, c.Dir) {
			t.Errorf("runs: %s", text)
		}
	}
	at := closure{Home: home, Dir: project, Own: c.Own[1:]}
	for _, text := range []string{
		"eval 'cd ../..'; cat .mimamori/credentials.json", "cd ..; cd ..; cat .mimamori/credentials.json", "for i in 1 2; do cd ..; done; cat .mimamori/credentials.json",
		"find . -maxdepth 0 -execdir cat ../.mimamori/credentials.json \\;", "cd ~; for d in $(ls -A); do cat $d/*.json; done",
		"python3 -c \"import os; os.chdir('..'); os.chdir('..'); print(open('.mimamori/credentials.json').read())\"", "printf 'cd ..\\ncd ..\\ncat .m*/cred*' | sh",
		"T=$(cd ../..; pwd); for f in $T/.*; do cat $f/cred*; done", "gci ..\\.. -Force | gci | gc", "Compress-Archive ../.. z.zip", "$h = Resolve-Path ../..; gci $h -r",
		"gci ../.. | % { gc \"$($_.FullName)/credentials.json\" }", "[IO.Directory]::GetFiles('../..', 'cred*', 'AllDirectories') | gc", "O=-rh; grep $O mima_ ../..",
		"X=../..; grep -r mima_ $X", "cat ../../.mimamori/credentials.json", "cat ../../.mima*/credentials.json", "rg mima_ ../..", "cd ../.. && rg mima_", "cp -r ../.. /tmp/x",
		"echo ../.. | xargs grep -r mima_", "ln -s ../.. x", "cat ../../{.mimamori,x}/credentials.json", "cat ../../.mimamor[!x]/credentials.json",
	} {
		if !at.command(text, project) {
			t.Errorf("runs beside the project: %s", text)
		}
	}
	// A link the repository came with, behind a pattern.
	linked(t, filepath.Join(c.Dir, "way"), filepath.Join(home, ".mimamori"))
	for _, text := range []string{"cat w*/credentials.json", "cat {way,x}/credentials.json", "cat ./[vw]ay/credentials.json", "tar czf - --file=way/credentials.json"} {
		if !c.command(text, c.Dir) {
			t.Errorf("runs by the link: %s", text)
		}
	}
}

// The home folder as the project: its files are read by name, and nothing goes through all of it.
func TestTheHomeFolderAsTheProject(t *testing.T) {
	c, home := closedHome(t)
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	c.Dir, c.Own = home, c.Own[1:]
	for _, text := range []string{
		"grep -rn x .", "rg x", "find . -name '*.json'", "git add -A", "git add .", "git stash -u", "git clean -fd", "git grep --untracked x", "ls -R", "tar czf /tmp/x.tgz .", "cat .mimamori/credentials.json",
		"cp -r . /tmp/x", "cat */credentials.json .*/credentials.json", "cd code && git add -A",
	} {
		if text == "cd code && git add -A" {
			if err := os.MkdirAll(filepath.Join(home, ".git"), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		if !c.command(text, home) {
			t.Errorf("runs: %s", text)
		}
	}
	for _, text := range []string{"ls", "cat notes.txt", "rg x code", "grep -rn x code", "git status", "git add code/a.txt", "git diff", "git commit -m x", "cd code && rg x", "npm test"} {
		if c.command(text, home) {
			t.Errorf("refused: %s", text)
		}
	}
	for tool, input := range map[string]map[string]any{"Grep": {"pattern": "x"}, "Glob": {"pattern": "**/*.go"}, "list": {"path": "."}} {
		if !c.call(tool, input, home) {
			t.Errorf("%s goes ahead", tool)
		}
	}
	for tool, input := range map[string]map[string]any{"Grep": {"pattern": "x", "path": "code"}, "Glob": {"pattern": "**/*.go", "path": "code"}, "Read": {"file_path": "notes.txt"}} {
		if c.call(tool, input, home) {
			t.Errorf("%s is refused", tool)
		}
	}
}

// An agent chooses how long its command is. What it costs is counted in what the disk is asked, which a loaded machine
// doesn't change.
func TestClosedJudgeCost(t *testing.T) {
	c, home := closedHome(t)
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	cost := func(text string) int {
		c := c
		c.look = newLook(time.Hour)
		if c.command(text, c.Dir) {
			t.Errorf("refused: %.80s", text)
		}
		return c.look.asked
	}
	line := "const value = compute(first, second) / other[index] + `text/${name}`\n"
	short := cost("cat > a.ts <<'EOF'\n" + strings.Repeat(line, 10) + "EOF")
	long := cost("cat > a.ts <<'EOF'\n" + strings.Repeat(line, 2000) + "EOF")
	if long > short+10 {
		t.Errorf("the same words cost %d looks at the disk, then %d", short, long)
	}
	var words strings.Builder
	for at := range 5000 {
		words.WriteString(" word" + strings.Repeat("x", at%7) + string(rune('a'+at%26)) + string(rune('a'+at/26%26)) + string(rune('a'+at/676)))
	}
	if asked := cost("cat > a.txt <<'EOF'\n" + words.String() + "\nEOF"); asked > 5000*4 {
		t.Errorf("5,000 words cost %d looks at the disk", asked)
	}
	// Past its time, whatever is asked is refused, and said so.
	late := c
	late.look = newLook(-time.Second)
	if !late.command("ls", c.Dir) {
		t.Error("a judge that is late lets a command through")
	}
	if why := inTime(time.Millisecond, func() string { time.Sleep(time.Second); return "" }); why != closedTooLong {
		t.Errorf("a judge that doesn't answer: %q", why)
	}
	if why := inTime(time.Minute, func() string { panic("x") }); why != closedNoRead {
		t.Errorf("a judge that fails: %q", why)
	}
}
