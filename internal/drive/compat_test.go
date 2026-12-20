package drive

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// compatPrompt loads claude-compat.ts in Node as Pi does, in a repository with this .mcp.json, and gives what it adds
// to the system prompt. Node runs TypeScript as it is from 22.18 on; without it, the test is skipped.
func compatPrompt(t *testing.T, mcp string) string {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	if out, err := exec.Command(node, "-p", "Boolean(process.features.typescript)").Output(); err != nil || strings.TrimSpace(string(out)) != "true" {
		t.Skip("this node does not run TypeScript")
	}
	root := t.TempDir()
	write := func(name, content string) {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(root, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	if mcp != "" {
		write(".mcp.json", mcp)
	}
	write("claude-compat.ts", string(piCompat))
	write("run.mjs", `import load from "./claude-compat.ts"
const on = {}
load({
	on: (name, handler) => { on[name] = handler },
	registerTool() {},
	registerMcpServer(name) { if (name === "bad name") throw new Error("invalid name") },
})
console.log(on.before_agent_start({ systemPrompt: "BASE" }).systemPrompt)
`)
	cmd := exec.Command(node, "run.mjs")
	cmd.Dir = root
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	return string(out)
}

// A small model looks for mcp__server__tool in its tool list and gives up (MIM-98): the prompt says where they are.
func TestPiIsToldMCPToolsAreCalledFromCodemode(t *testing.T) {
	prompt := compatPrompt(t, `{"mcpServers":{"irko":{"type":"http","url":"https://example.test/mcp"},"my-db":{"command":"db"},"bad name":{"command":"x"},"old":{"type":"sse","url":"https://example.test/sse"}}}`)
	for _, want := range []string{
		"BASE",
		"not in your tool list",
		"`codemode`",
		"`tools.mcp__<server>__<tool>(args)`",
		"`return await api(\"irko\")`",
		"MCP servers of this project: irko, my-db.",
		"becomes `_`",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("no %q in:\n%s", want, prompt)
		}
	}
	for _, not := range []string{"bad name", "old"} {
		if strings.Contains(prompt, not) {
			t.Errorf("%q is named in:\n%s", not, prompt)
		}
	}
}

// With no .mcp.json the person's own servers may still be there: how to call them is said, and none is named.
func TestPiIsToldAboutCodemodeWithoutProjectServers(t *testing.T) {
	prompt := compatPrompt(t, "")
	if !strings.Contains(prompt, "`tools.mcp__<server>__<tool>(args)`") || strings.Contains(prompt, "MCP servers of this project") {
		t.Errorf("prompt:\n%s", prompt)
	}
}
