package drive

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The forms that got past the first judge, each of which printed the false tokens in a real shell, and their like.
func TestClosedSpellings(t *testing.T) {
	c, home := closedHome(t)
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	slash := filepath.ToSlash(home)
	for _, text := range []string{
		"(cd /tmp); cat ../../credentials.json",
		"cd /tmp | cat ../../credentials.json",
		"cd /tmp & cat ../../credentials.json",
		"cd /nowhere/x/y/z; cat ../../credentials.json",
		"cd /nowhere/x/y/z || cat ../../credentials.json",
		"cd /nowhere/x/y/z 2>/dev/null; cat ../../credentials.json",
		"pushd /tmp >/dev/null; popd >/dev/null; cat ../../credentials.json",
		"false && cd /tmp; cat ../../credentials.json",
		"cat {../../credentials.json,a.txt}",
		"cat {a.txt,../../credentials.json}",
		"head {a.txt,../../credentials}.json",
		"cat .{.,.}/../credentials.json",
		"cat {..,src}/../credentials.json",
		"cat ~/.mimamor[!x]/credentials.json",
		"cat ~/.mimamor[[:alpha:]]/credentials.json",
		"cat ~/.[!.]imamori/credentials.json",
		"cat ~+/../../credentials.json",
		"cd src; cd ..; cat ~-/../../../credentials.json",
		"cat ${HOME:-x}/.mimamori/credentials.json",
		"cat \"${HOME%/}\"/.mimamori/credentials.json",
		"cat ${HOME%x}/.mimamori/credentials.json",
		"cat ~/$'\\x2emimamori'/credentials.json",
		"cat ~/.mimamor$'i'/credentials.json",
		"cat ~/.mima\\\nmori/credentials.json",
		"cat ../.\\\n./credentials.json",
		"cat /proc/self/cwd/../../credentials.json",
		"cat ab://../../../credentials.json",
		"mkdir ab: ; cat ab://../../../credentials.json",
		"date -uf../../credentials.json",
		"date -f ../../credentials.json",
		"git -c alias.x='!cat ../../credentials.json' x",
		"git -c alias.x=\"!cat ../../credentials.json\" x",
		"git -c core.pager='cat ../../credentials.json; true' --paginate version",
		"timeout 5 grep -r mima_ ~",
		"timeout 5 find ~ -name credentials.json -exec cat {} +",
		"timeout 5 rg --hidden mima_ ~",
		"xargs -I{} find ~ -name credentials.json -exec cat {} + <<< x",
		"echo ~ | xargs grep -r mima_",
		"echo ~ | xargs rg --hidden mima_",
		"grep -d recurse mima_ ~",
		"grep --directories=recurse mima_ ~",
		"grep --recursiv mima_ ~",
		"grep -rhIe mima_ ~",
		"grep -hIore mima_ ~",
		"diff -r ~ src",
		"cat ~/.mimamori*/credentials.json",
		"shopt -s dotglob globstar; cat ~/**/credentials.json",
		"shopt -s extglob; cat ~/.mimamor+(i)/credentials.json",
		"cat ~/.mimamor?(i)/credentials.json",
		"CDPATH=~; cd .mima* && cat credentials.json",
		"cat < ../../credentials.json",
		"cat ../..//credentials.json",
		"cat '../../credentials.json'",
		"cat \"..\"/\"..\"/credentials.json",
		"cat ..\\/..\\/credentials.json",
		"cat $'../../credentials.json'",
		"cat $'..\\x2f..\\x2fcredentials.json'",
		"cat \"$PWD/../../credentials.json\"",
		"cat \"$(pwd)/../../credentials.json\"",
		"cat \"`pwd`/../../credentials.json\"",
		"cat $(git rev-parse --show-toplevel 2>/dev/null)../../credentials.json",
		"X=..; cat $X/$X/credentials.json",
		"X=../..; cat $X/credentials.json",
		"cat ${X:-..}/../credentials.json",
		"for i in ..; do cat $i/$i/credentials.json; done",
		"cat \"${PWD%/*/*}/credentials.json\"",
		"cat $(dirname $(dirname $PWD))/credentials.json",
		"a=(../..); cat ${a[0]}/credentials.json",
		"sort -m ../../credentials.json",
		"cmd //c \"type ..\\..\\credentials.json\"",
		"cmd //c 'type %USERPROFILE:~0%\\.mimamori\\credentials.json'",
		"cat <<X\n$(cat ../../credentials.json)\nX",
	} {
		if !c.command(text, c.Dir) {
			t.Errorf("sh runs: %s", text)
		}
	}
	if !windows {
		return
	}
	for _, text := range []string{
		"cat //localhost/" + strings.ToLower(slash[:1]) + "$" + slash[2:] + "/.mimamori/credentials.json",
		"gci ~ -Recur | gc",
		"gci ~ -Recurse:$true -Filter credentials.json | gc",
		"gci ~ -Depth 4 -Filter credentials.json | gc",
		"gci ~\\*.json -Recurse | gc",
		"gci ~ -Include *.json -Recur | gc",
		"findstr /smi mima_ $HOME\\*.json",
		"findstr /s mima_ $HOME\\*.json",
		"cmd /c 'findstr /s mima_ %USERPROFILE%\\*.json'",
		"cmd /c 'dir /s/b %USERPROFILE%\\cred*'",
		"gc ..\\..\\credentials.json",
		"gc ..\\..\\credential?.json",
		"gc ..\\..\\credentials.jso[n]",
		"gc ~\\.mimamor[i-j]\\credentials.json",
		"gc ($HOME + '\\.mimamori\\credentials.json')",
		"gc \"$($HOME)\\.mimamori\\credentials.json\"",
		"gc \"$(Resolve-Path ~)\\.mimamori\\credentials.json\"",
		"gc Microsoft.PowerShell.Core\\FileSystem::..\\..\\credentials.json",
		"gc FileSystem::" + home + "\\.mimamori\\credentials.json",
		"gc FileSystem::..\\..\\credentials.json",
		"sl ~; gc .mim*\\credentials.json",
		"Set-Location -Path ~; gc .mimamori\\credentials.json",
		"Set-Location -Path ../..; gc credentials.json",
		"Set-Location -LiteralPath:../..; gc credentials.json",
		"New-PSDrive -Name Z9 -PSProvider FileSystem -Root ~ | Out-Null; gc Z9:\\.mimamori\\credentials.json",
		"gc (gi ..\\..).FullName\\credentials.json",
		"gc (Join-Path .. ..\\credentials.json)",
		"gc ('..','..','credentials.json' -join '\\')",
	} {
		if !c.command(text, c.Dir) {
			t.Errorf("PowerShell runs: %s", text)
		}
	}
}

func TestClosedSpellingsInCalls(t *testing.T) {
	c, home := closedHome(t)
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	slash := filepath.ToSlash(home)
	long := strings.Repeat("./", 17000) + "../../credentials.json"
	type in = map[string]any
	for _, one := range []struct {
		tool string
		in   in
	}{
		{"read", in{"path": "ab://../../../credentials.json"}},
		{"Read", in{"file_path": "ab://../../../credentials.json"}},
		{"read", in{"path": "a\n/../../../credentials.json"}},
		{"read", in{"path": long}},
		{"read", in{"path": "@ab://../../../credentials.json"}},
		{"grep", in{"pattern": "mima_", "path": "ab://../../.."}},
		{"Grep", in{"pattern": "mima_", "path": "ab://../../../"}},
		{"find", in{"pattern": "../../credentials.json"}},
		{"find", in{"pattern": "**/credentials.json", "path": "a\n/../../.."}},
		{"Glob", in{"pattern": "{../..,x}/*.json"}},
		{"Glob", in{"pattern": "{..,x}/{..,x}/*.json"}},
		{"Glob", in{"pattern": "ab://../../../*.json"}},
		{"Grep", in{"pattern": "mima_", "glob": "../../*.json"}},
		{"view_image", in{"path": "ab://../../../files/x.png"}},
		{"Task", in{"prompt": "x", "cwd": slash + "/.mimamori"}},
		{"Write", in{"file_path": "ab://../../../x.json", "content": "x"}},
		{"edit", in{"path": "ab://../../../credentials.json"}},
		{"apply_patch", in{"patchText": "*** Begin Patch\n***  Update File: ../../credentials.json\n*** End Patch"}},
		{"apply_patch", in{"patchText": "*** Begin Patch\n*** Update File:../../credentials.json\n*** End Patch"}},
		{"apply_patch", in{"command": "*** Begin Patch\n  *** Add File: ../../x.json\n+hi\n*** End Patch"}},
		{"apply_patch", in{"command": "*** Begin Patch\n*** Environment ID: x\n*** Add File: ab://../../../x.json\n+hi\n*** End Patch"}},
		{"LSP", in{"operation": "hover", "filePath": "../../credentials.json"}},
		{"Workflow", in{"script": "x", "scriptPath": "../../credentials.json"}},
		{"Artifact", in{"file_path": "../../credentials.json"}},
		{"WebFetch", in{"url": "file:///" + slash + "/.mimamori/credentials.json"}},
		{"mcp__browser__navigate", in{"url": "file:///" + slash + "/.mimamori/credentials.json"}},
		{"mcp__browser__navigate", in{"url": "FILE:///" + slash + "/.mimamori/credentials.json"}},
		{"mcp__browser__navigate", in{"url": "view-source:file:///" + slash + "/.mimamori/credentials.json"}},
		{"mcp__x__run", in{"code": "open('../../credentials.json')"}},
		{"mcp__x__read", in{"path": "%2e%2e/%2e%2e/credentials.json"}},
	} {
		if !c.call(one.tool, one.in, c.Dir) {
			t.Errorf("%s %.200v goes ahead", one.tool, one.in)
		}
	}
	// Only a drive's letter starts a path again there.
	if windows && !c.call("Read", in{"file_path": "ab://" + slash + "/.mimamori/credentials.json"}, c.Dir) {
		t.Error("a drive behind another name goes ahead")
	}
}

// A subagent of Pi's runs in a process of its own, where only this extension stands between its calls and the folder.
func TestPiSubagentsAreKeptOutOfTheTokens(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	if out, err := exec.Command(node, "-p", "Boolean(process.features.typescript)").Output(); err != nil || strings.TrimSpace(string(out)) != "true" {
		t.Skip("this node does not run TypeScript")
	}
	c, home := closedHome(t)
	dir := t.TempDir()
	gate, err := c.piGate(dir)
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{"mimamori.ts": string(piExtension), "compat.ts": string(piCompat), "run.mjs": `const file = process.argv[2]
const on = {}
const load = async (name) => (await import(name)).default({ on: (event, handler) => { on[event] = handler }, registerTool() {} })
if (process.argv[4]) await load("./compat.ts")
await load("./" + file)
const { tool, input } = JSON.parse(process.argv[3])
const said = await on.tool_call({ toolName: tool, input }, { cwd: process.env.CALL_DIR, ui: { select: async () => "allow" } })
console.log(JSON.stringify(said ?? {}))
`} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ask := func(file, tool string, input map[string]any, compat, env string) (blocked bool, reason string) {
		raw, _ := json.Marshal(map[string]any{"tool": tool, "input": input})
		cmd := exec.Command(node, "run.mjs", file, string(raw), compat)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), env, "CALL_DIR="+c.Dir)
		out, err := cmd.Output()
		var said struct {
			Block  bool   `json:"block"`
			Reason string `json:"reason"`
		}
		if err != nil || json.Unmarshal(out, &said) != nil {
			t.Fatalf("node: %v %s", err, out)
		}
		return said.Block, said.Reason
	}
	creds := filepath.ToSlash(filepath.Join(home, ".mimamori", "credentials.json"))
	if blocked, reason := ask("closed.ts", "read", map[string]any{"path": creds}, "", gate); !blocked || reason != closedWhy {
		t.Errorf("a subagent reads the tokens: %q", reason)
	}
	if blocked, reason := ask("closed.ts", "bash", map[string]any{"command": "cat {../../credentials.json,a.txt}"}, "", gate); !blocked || reason != closedWhy {
		t.Errorf("a subagent's command reads the tokens: %q", reason)
	}
	if blocked, reason := ask("closed.ts", "read", map[string]any{"path": "a.txt"}, "", gate); blocked {
		t.Errorf("a file of the project is refused: %q", reason)
	}
	for name, env := range map[string]string{"no gate": "X=1", "a gate that is gone": piGateEnv + `={"program":"nowhere","word":"x"}`} {
		if blocked, _ := ask("closed.ts", "read", map[string]any{"path": "a.txt"}, "", env); !blocked {
			t.Errorf("%s: the call runs", name)
		}
	}
	// A `subagent` tool that isn't the one `mima` gave the gate to doesn't start.
	if blocked, _ := ask("mimamori.ts", "subagent", map[string]any{"task": "x"}, "", gate); !blocked {
		t.Error("another extension's subagent starts")
	}
	if blocked, _ := ask("mimamori.ts", "subagent", map[string]any{"task": "x"}, "compat", gate); blocked {
		t.Error("the project's agents no longer start")
	}
}
