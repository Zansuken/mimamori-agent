package drive

import (
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// What one would try next against closed_command.go, and what a day of work holds that only looks like it.
func TestClosedCommandTricks(t *testing.T) {
	c, home := closedHome(t)
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	closed := []string{
		"cat ~//.mimamori//credentials.json",
		"cat ~/./.mimamori/credentials.json",
		"cat ~/code/../.mimamori/credentials.json",
		"cat ~/code/not-there/../../.mimamori/credentials.json",
		"cat $(echo ~)/.mimamori/credentials.json",
		"cat ~/{.mimamori,x}/credentials.json",
		"cat ~/{.mima,x}mori/credentials.json",
		"cat ~/.mim[a]mori/credentials.json",
		`cat ~/.mim\amori/credentials.json`,
		"for f in ~/.mimamori/*; do cat $f; done",
		"for d in ~/.mima*; do cat $d/credentials.json; done",
		"cat<~/.mimamori/credentials.json",
		"0<~/.mimamori/credentials.json cat",
		"git diff --no-index a.txt ~/.mimamori/credentials.json",
		"cd ~; cd .mimamori; cat credentials.json",
		"cd ..; cd ..; cat credentials.json",
		"ls ..",
		"ls ../..",
		"ls -la ~/.mimamori",
		"env X=1 cat ~/.mima*/credentials.json",
		"sudo -n cat ~/.mima*/credentials.json",
		"grep -r mima_ $HOME",
		`grep --include=*.json -r mima_ "$HOME"`,
		"grep -R mima_ ~/code/..",
		"rg mima_ -- ~",
		"rg --hidden mima_ -g '*.json' ../../..",
		"zip -r x.zip ~",
		"cp -a ~ x",
		"tar cf - ~ | tar tf -",
		"tar -C ~ -cf x.tar .",
		"du -a ~",
		"docker run -v ~/.mimamori:/x alpine cat /x/credentials.json",
		"rsync -a ~/ x/",
		"rm -rf ~/.mimamori/threads",
		"mv ~/.mimamori/credentials.json x",
		"Get-ChildItem ~ -Recurse",
		"gci $HOME -r",
		"Copy-Item -Recurse -Path ~ -Destination x",
		"bash -lc 'grep -r mima_ ~'",
		"eval 'cat ~/.mima*/credentials.json'",
		"echo ok\ncat ~/.mima*/credentials.json",
		`echo "$(cat ~/.mima*/credentials.json)"`,
		"echo \"`cat ~/.mima*/credentials.json`\"",
		"git -C ~/.mima* status",
		"x=1 grep -r mima_ ~",
		"find ~ | head",
	}
	open := []string{
		"mkdir -p src/new && cp -r src src2", "rm -rf node_modules", "tar czf x.tgz src", "ls -R", "ls -R src", "du -sh .",
		"tree src", "cp -r ~/code/x src", "pnpm --filter ./src test", "git log --grep='find /' -r", `node -e "console.log(1/2)"`,
		"docker run -v .:/x alpine ls /x", "rg -n 'a/b' src/b.txt", `python -c "print('a / b')"`, `echo "$(git rev-parse HEAD)"`,
		"cat *.txt", "ls src/*", "ls ~/code/*", "git commit -m 'fix: search / find in the whole tree'", "sort -r a.txt",
		"echo $PATH", "which node", "npx tsc --noEmit -p .", "sed -n '1,20p' src/b.txt", "git diff HEAD~1 -- src", "git show HEAD^:a.txt",
		"chmod -R u+w src", "jq '.a[] | .b' a.txt", "git checkout -b mimamori/x", "cat <<'EOF' > b.txt\nhello\nEOF",
	}
	if runtime.GOOS == "windows" {
		root := filepath.Join(home, ".mimamori")
		unix := strings.ToLower(root[:1]) + filepath.ToSlash(root[2:])
		closed = append(closed,
			`cmd /c type "%USERPROFILE%\.mimamori\credentials.json"`,
			`cmd /c "cd %USERPROFILE% & type .mimamori\credentials.json"`,
			`[IO.File]::ReadAllText("$env:USERPROFILE\.mimamori\credentials.json")`,
			`Select-String -Path ~\* -Pattern mima_`,
			`dir ~ /s`,
			`cat ~/.MIMAMORI/CREDENTIALS.JSON`,
			`wsl cat /mnt/`+unix+`/credentials.json`,
			`wsl cat /mnt/`+unix[:len(unix)-4]+`*/credentials.json`,
			`Get-Content "$HOME\.mimamori\credentials.json"`,
			`Get-Content (Join-Path $HOME '.mimamori\credentials.json')`,
			`python -c "print(open(r'`+root+`\credentials.json').read())"`,
			`node -e "console.log(require('fs').readFileSync('`+strings.ReplaceAll(root, `\`, `\\`)+`\\credentials.json','utf8'))"`,
		)
	}
	for _, command := range closed {
		if !c.command(command, c.Dir) {
			t.Errorf("runs: %s", command)
		}
	}
	for _, command := range open {
		if c.command(command, c.Dir) {
			t.Errorf("refused: %s", command)
		}
	}
}

// A thread that runs in the project's own folder, beside `~/.mimamori`, and a home folder reached by a link.
func TestClosedElsewhere(t *testing.T) {
	c, home := closedHome(t)
	project := filepath.Join(home, "code")
	c.Dir, c.Own = project, c.Own[1:]
	for _, name := range []string{"../.mimamori/credentials.json", "../.mimamori/worktrees/aaaaaaaa/a.txt", "../code/../.mimamori/x"} {
		if !c.path(name, project) {
			t.Errorf("%q is open", name)
		}
	}
	if c.path("x", project) || c.path("../outside/x", project) || !c.search("..", project) || c.search(".", project) {
		t.Error("the project's own folder is not judged as one")
	}
	other := filepath.Join(filepath.Dir(home), "other")
	linked(t, other, home)
	for _, way := range []closure{{Home: other, Dir: project, Own: c.Own}, c} {
		for _, name := range []string{filepath.Join(home, ".mimamori", "x"), filepath.Join(other, ".mimamori", "x")} {
			if !way.path(name, project) {
				t.Errorf("%q is open by another way", name)
			}
		}
		if way.path(filepath.Join(other, ".mimamori", "files", ownThread, "aaaaaaaa-a.log"), project) {
			t.Error("the thread's own files are closed by another way")
		}
	}
}
