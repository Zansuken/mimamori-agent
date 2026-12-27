package drive

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// movesHome is closedHome with folders to go to: OUT is deep outside of `~/.mimamori`, where `../../credentials.json`
// is nothing, and SUB is in the thread's own worktree.
func movesHome(t *testing.T) (closure, string, func(string) string) {
	t.Helper()
	c, home := closedHome(t)
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	out := filepath.Join(home, "outside", "a", "b", "c")
	for _, dir := range []string{filepath.Join(out, "d"), filepath.Join(c.Dir, "src", "deep"), filepath.Join(home, "code", "api", "src")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return c, home, strings.NewReplacer("OUT", filepath.ToSlash(out), "KEY", "../../credentials.json").Replace
}

// Each tool that is known to move, with its option in the one place it reads it from, then everywhere it doesn't. Where
// the option doesn't move the command, the file is read from the thread's worktree and is the real one.
func TestAMoveIsCertainOnlyWhereTheToolReadsIt(t *testing.T) {
	c, _, fill := movesHome(t)
	type forms struct{ moved, stays []string }
	table := map[string]forms{
		"git": {
			moved: []string{
				"git -C OUT diff --no-index x KEY", "git --no-pager -c a.b=c -C OUT show KEY", "git -C OUT -C d diff --no-index x KEY",
				"git --git-dir=x -C OUT show KEY", "/usr/bin/git -C OUT show KEY",
			},
			stays: []string{
				"git diff --no-index -C OUT KEY", "git diff --no-index -C /dev/null KEY", "git -C src diff -C OUT --no-index ../KEY",
				"git -- -C OUT KEY", "git -C=OUT show KEY", "git -COUT show KEY", "git -c -C OUT show KEY", "git --unheard-of -C OUT show KEY",
				"git show -C OUT -C OUT KEY", "exec -a git cat -C OUT KEY", "./git -C OUT KEY", "git() { cat $3; }; git -C OUT KEY",
			},
		},
		"make": {
			moved: []string{
				"make -C OUT -f KEY", "make -COUT -f KEY", "make --directory=OUT -f KEY", "make --directory OUT -f KEY", "make -C OUT -C d -f KEY",
				"make -j 4 -s -C OUT -f KEY", "make -j4 -C OUT -f KEY",
				// To make, a folder whose name starts with "=".
				"make -C=OUT -f KEY",
			},
			stays: []string{
				"make x -C OUT -f KEY", "make -- -C OUT KEY", "make -f -C OUT KEY", "make --unheard-of -C OUT -f KEY",
				"make x -C OUT -C OUT -f KEY",
			},
		},
		"go": {
			moved: []string{"go -C OUT run KEY", "go run -C OUT KEY", "go run -C=OUT KEY", "go -C=OUT vet KEY"},
			stays: []string{
				"go run x.go -C OUT KEY", "go run -- -C OUT KEY", "go run -x -C OUT KEY", "go -C OUT -C OUT run KEY", "go test x -args -C=OUT KEY",
			},
		},
		"pnpm": {
			moved: []string{"pnpm -C OUT exec cat KEY", "pnpm --prefix OUT exec cat KEY", "pnpm --dir=OUT exec cat KEY", "pnpm --prefix=OUT run x KEY"},
			stays: []string{
				"pnpm exec cat -C OUT KEY", "pnpm exec -- cat --prefix OUT KEY", "pnpm -- -C OUT exec cat KEY", "pnpm -C OUT dlx cat KEY",
				"pnpm -C OUT -C OUT exec cat KEY", "pnpm --prefix OUT --dir . exec cat KEY", "pnpm run x --prefix=OUT KEY",
			},
		},
		"bun": {
			moved: []string{"bun --cwd OUT run x KEY", "bun --cwd=OUT run x KEY"},
			stays: []string{"bun run x --cwd OUT KEY", "bun -- --cwd OUT KEY", "bun --cwd OUT --cwd . run x KEY", "bun run x --cwd=OUT KEY"},
		},
		"uv": {
			moved: []string{"uv --directory OUT run cat KEY", "uv --directory=OUT run cat KEY"},
			stays: []string{
				"uv run cat --directory OUT KEY", "uv -- --directory OUT KEY", "uv --directory OUT --directory . run cat KEY", "uv run cat --directory=OUT KEY",
			},
		},
		"tar": {
			moved: []string{
				"tar -C OUT -cf - KEY", "tar -cf - -C OUT KEY", "tar cf - -C OUT KEY", "tar cCf OUT - KEY", "tar -cf - -C OUT -C d KEY",
				"tar --directory=OUT -cf - KEY", "tar -cf - --directory OUT KEY", "tar -cf - -C OUT -- KEY", "tar -cf - a.txt -C OUT KEY", "tar -COUT -cf - KEY",
			},
			stays: []string{
				"tar -cf - KEY -C OUT", "tar -C OUT -xOf KEY", "tar -C OUT -cf - -T KEY", "tar xOf KEY -C OUT", "tar -cf - -- -C OUT KEY", "tar -f -C OUT -c KEY",
				"tar -C OUT --file=KEY -xO", "tar -C OUT -C d -xOf KEY", "tar -C=OUT -cf - -T KEY", "tar --unheard-of -C OUT -cf - KEY", "tar -cf - KEY --directory=OUT",
				"tar -C OUT --exclude-from KEY -cf - .", "tar -c -f x -g -C OUT KEY",
			},
		},
	}
	table["gmake"], table["bsdtar"] = forms{}, forms{}
	for from, to := range map[string]string{"make": "gmake", "tar": "bsdtar"} {
		var same forms
		for _, text := range table[from].moved {
			same.moved = append(same.moved, to+strings.TrimPrefix(text, from))
		}
		for _, text := range table[from].stays {
			same.stays = append(same.stays, to+strings.TrimPrefix(text, from))
		}
		table[to] = same
	}
	for _, name := range append(slices.Collect(maps.Keys(surely)), tars...) {
		if len(table[name].moved) == 0 || len(table[name].stays) == 0 {
			t.Errorf("%s is said to move, and isn't tried", name)
		}
	}
	for _, one := range table {
		for _, text := range one.moved {
			if text = fill(text); c.command(text, c.Dir) {
				t.Errorf("refused: %s", text)
			}
		}
		for _, text := range one.stays {
			if text = fill(text); !c.command(text, c.Dir) {
				t.Errorf("runs: %s", text)
			}
		}
	}
	// A tool whose option doesn't surely move it, or isn't one that does.
	for _, text := range []string{
		"npm --prefix OUT exec -- cat KEY", "npx --prefix OUT cat KEY", "yarn --cwd OUT x KEY", "cmake -C OUT KEY", "ctest -C OUT KEY", "ninja -C OUT -f KEY",
		"cargo -C OUT run KEY", "just -C OUT KEY", "env -C OUT cat KEY", "grep -C OUT x KEY", "X=OUT; X=.; git -C $X show KEY", "X=diff; X=-p; git $X -C OUT KEY",
		// The folder that is one more counts too, however it is written.
		"make x -C.. -f ../credentials.json", "tar --unheard-of -xC.. ../credentials.json", "pnpm x --dir .. ../credentials.json", "cmake -E chdir .. cat ../credentials.json",
		"xargs env --chdir=.. cat ../credentials.json",
		// Git runs an alias from the top of the repository.
		"git init; git -C src/deep -c alias.x='!cat KEY' x",
	} {
		if err := os.MkdirAll(filepath.Join(c.Dir, ".git"), 0o700); err != nil {
			t.Fatal(err)
		}
		if text = fill(text); !c.command(text, c.Dir) {
			t.Errorf("runs: %s", text)
		}
	}
}

// What moves for certain keeps what is above it open: a day's work in the thread's own worktree, and from the home folder.
func TestAMoveThatIsCertainStaysOpen(t *testing.T) {
	c, home, _ := movesHome(t)
	for _, text := range []string{
		"git -C src diff ../a.txt", "git -C src/deep log -p ../b.txt", "git -C src/deep -C .. diff ../a.txt", "git -C src add ../a.txt", "git --no-pager -C src diff -- ../a.txt",
		"time git -C src status", "git -C \"$PWD/src\" diff ../a.txt", "git diff -C HEAD~1", "git diff -C90% HEAD~1 -- src", "git log -C -C --stat",
		"pnpm --prefix src test", "pnpm --prefix src exec tsc -p ../tsconfig.json", "pnpm -C src add ../lib", "npm --prefix src run build", "yarn --cwd src build",
		"make -C src", "make -C src -f ../Makefile all", "make all -C src", "make -j 4 -C src test", "go -C src test ./...", "go build -C src -o ../x .",
		"tar -C src -cf x.tar .", "tar -czf x.tgz -C src .", "tar -xzf x.tgz -C src", "tar xzf x.tgz -C src --strip-components=1", "tar -cf x.tar -C src ../a.txt",
		"tar cf x.tar -C src . -C ../docs .", "uv --directory src run pytest ../tests", "bun --cwd src run build", "cmake -S . -B build", "grep -C 3 -rn foo src", "rg -C3 foo src",
		"docker run --rm -v \"$PWD:/x\" node npm --prefix /x test",
	} {
		if c.command(text, c.Dir) {
			t.Errorf("refused: %s", text)
		}
	}
	at := closure{Home: home, Dir: home, Own: c.Own[1:]}
	for _, text := range []string{
		"git -C code/api add .", "git -C code/api add -A", "git -C code/api diff --no-index src x", "tar -czf x.tgz -C code api", "tar -C code/api -cf x.tar .",
		"rg -C 3 foo code", "rg --max-columns 200 foo code", "grep --color=auto -rn foo code", "cd code/api && rg foo", "fd -e go x code", "make -C code/api",
	} {
		if at.command(text, home) {
			t.Errorf("refused at home: %s", text)
		}
	}
}

// Whatever else a judge leaves out because of a word before it: it does so only for certain.
func TestNothingIsLeftOutForAnOption(t *testing.T) {
	c, home, fill := movesHome(t)
	project := filepath.Join(home, "code", "api")
	at := closure{Home: home, Dir: home, Own: c.Own[1:]}
	for _, name := range []string{"projects", "always", "x.7z", "foo"} {
		if err := os.WriteFile(filepath.Join(home, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, text := range []string{
		// The text that is looked for, which is a folder when another option brought that text.
		"fd -H --glob 'cred*.json' ~ -x cat", "ack --match=mima_ ~", "ack --match mima_ ~", "ag -g cred ~", "rg -e mima_ ~", "grep -re mima_ ~", "grep -r ~ -e mima_",
		"rg --file=x ~", "rg --files ~", "grep -r --regex=mima_ ~", "ack -C mima_ ~", "ag --context mima_ ~", "git grep --no-index -e mima_ ~", "rg --unheard-of mima_ ~",
		"read X; grep -r $X -e mima_", "read X; rg --hidden --unheard-of mima_ $X", "read X; find -O3 $X -name 'cred*'",
		// The folder it runs in, which a word that is no folder to start from doesn't replace.
		"rg --hidden --color always projects", "rg --hidden -tjest projects", "rg --hidden -e mima_ --pre-glob projects", "rg --hidden -g '*' projects", "grep -r mima_ --unheard-of projects",
		"7z a x.7z", "forfiles /s /m projects /c \"cmd /c type @file\"", "findstr /s /m projects *.json", "gci -Recurse -a projects | gc", "del /s projects *.json",
		// Git: the files it works on, and which of its words is the subcommand.
		"git --work-tree=.. -C code add -A", "git -C code/api --work-tree ../.. add -A", "git -C code/api -c core.worktree=../../.. add -A", "GIT_WORK_TREE=~ git -C code/api add -A",
		"git -C code/api --work-tree=../.. add .", "git --unheard-of diff add -A", "git -c alias.a='add -A' a", "git -c alias.a=add a -A", "git stash --include-u", "git grep --untrack mima_",
		"git grep --no-ind mima_", "git diff ~ outside", "git -C code/api diff ~ ../x", "git difftool --no-index -x cat ~ outside", "sudo -u git find ~ -name x", "exec -a git grep -r mima_ ~",
	} {
		if !at.command(text, home) {
			t.Errorf("runs at home: %s", text)
		}
	}
	// A move that one shell knows and another doesn't.
	for _, text := range []string{
		"cd /d OUT; cat KEY", "cd -LiteralPath OUT; cat KEY", "Set-Location OUT; cat KEY", "sl OUT; cat KEY", "chdir OUT\ncat KEY", "/usr/bin/cd OUT; cat KEY",
		"CD OUT; cat KEY", `pwsh -c "gc ..\..\credentials.json"`, "docker run -v ../..:/x a", "docker run -v \"$PWD/../..:/x\" a", "bash -c 'pushd OUT; cat KEY'",
	} {
		if text = fill(text); !c.command(text, c.Dir) {
			t.Errorf("runs: %s", text)
		}
	}
	for _, text := range []string{
		"cd OUT && cat KEY", "cd /d OUT && type KEY", "Set-Location OUT && cat KEY", "cd src; cat ../a.txt", "Set-Location src; Get-Content b.txt", "cd src && cat ../a.txt",
	} {
		if text = fill(text); c.command(text, c.Dir) {
			t.Errorf("refused: %s", text)
		}
	}
	for _, text := range []string{
		"rg --color never foo src", "rg --files", "git diff main HEAD", "git diff ../other/a.txt src/b.txt", "git diff --no-index src ../other", "find . -newer x", "7z a x.7z src",
		"fd --glob '*.go' src", "ack --match=foo src", "gci src -r -Filter *.go", "findstr /s /n foo *.go", "Set-Location src; rg foo",
	} {
		one := closure{Home: home, Dir: project, Own: c.Own[1:]}
		if one.command(text, project) {
			t.Errorf("refused in a project: %s", text)
		}
	}
}
