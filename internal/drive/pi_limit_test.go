package drive

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Pi's extension reads the rules `mima` gives it (decision 0115) against each provider answer Pi reports through
// `after_provider_response`: its status and headers, and the provider of the model asked. It says a limit only for a
// provider, a status and a header value a rule names. Seen with Pi 1.10.0: the event has no provider, so the model's
// own is read, and the headers come lowercased.
func TestPiExtensionSaysALimitOnlyForARule(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	if out, err := exec.Command(node, "-p", "Boolean(process.features.typescript)").Output(); err != nil || strings.TrimSpace(string(out)) != "true" {
		t.Skip("this node does not run TypeScript")
	}
	dir := t.TempDir()
	for name, content := range map[string]string{"mimamori.ts": string(piExtension), "run.mjs": `const on = {}
const said = []
const { default: load } = await import("./mimamori.ts")
load({ on: (event, handler) => { on[event] = handler }, registerTool() {} })
const call = JSON.parse(process.argv[2])
if (!call) console.log(JSON.stringify({ listens: Object.keys(on).includes("after_provider_response") }))
else {
	await on.after_provider_response?.({ status: call.status, headers: call.headers }, { model: call.model, ui: { notify: (words, kind) => said.push([words, kind]) } })
	console.log(JSON.stringify({ listens: "after_provider_response" in on, said }))
}
`} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	rules := func(list ...piLimitRule) string {
		raw, _ := json.Marshal(list)
		return piLimitsEnv + "=" + string(raw)
	}
	run := func(env string, call any) (listens bool, said [][]string) {
		t.Helper()
		raw, _ := json.Marshal(call)
		cmd := exec.Command(node, "run.mjs", string(raw))
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), env)
		out, err := cmd.CombinedOutput()
		var got struct {
			Listens bool       `json:"listens"`
			Said    [][]string `json:"said"`
		}
		if err != nil || json.Unmarshal(out, &got) != nil {
			t.Fatalf("node: %v %s", err, out)
		}
		return got.Listens, got.Said
	}
	// What a plan's refusal would look like: a rule names the provider, the status and the header that says exhausted
	// as against a short rate limit, and where the reset is. These are made up for the test, not any provider's.
	epoch := piLimitRule{Provider: "plan", Status: 429, Header: "x-plan-status", Equals: "exhausted", Reset: "x-plan-reset", Unit: "epoch"}
	after := piLimitRule{Provider: "plan-b", Status: 429, Header: "x-plan-left", Equals: "0", Reset: "x-plan-in", Unit: "seconds"}
	answer := func(provider string, status int, headers map[string]string) map[string]any {
		return map[string]any{"status": status, "headers": headers, "model": map[string]any{"id": "m", "provider": provider}}
	}
	t.Run("no rule, no listening", func(t *testing.T) {
		if listens, _ := run("X=1", nil); listens {
			t.Error("the extension listens with no rule")
		}
		if listens, _ := run(rules(), nil); listens {
			t.Error("the extension listens to an empty list")
		}
		if listens, _ := run(piLimitsEnv+"=not json", nil); listens {
			t.Error("the extension listens to a list it can't read")
		}
	})
	env := rules(epoch, after)
	for name, c := range map[string]struct {
		call any
		want string
	}{
		"epoch seconds":       {answer("plan", 429, map[string]string{"x-plan-status": "exhausted", "x-plan-reset": "1798560000"}), "1798560000000"},
		"no reset given":      {answer("plan", 429, map[string]string{"x-plan-status": "exhausted"}), "0"},
		"a reset that isn't":  {answer("plan", 429, map[string]string{"x-plan-status": "exhausted", "x-plan-reset": "SECRET"}), "0"},
		"a short rate limit":  {answer("plan", 429, map[string]string{"x-plan-status": "ok", "x-plan-reset": "1798560000"}), ""},
		"a bare 429":          {answer("plan", 429, map[string]string{"retry-after": "5400"}), ""},
		"another status":      {answer("plan", 503, map[string]string{"x-plan-status": "exhausted"}), ""},
		"another provider":    {answer("other", 429, map[string]string{"x-plan-status": "exhausted"}), ""},
		"a local model":       {answer("laptop", 429, map[string]string{"x-plan-status": "exhausted"}), ""},
		"no model":            {map[string]any{"status": 429, "headers": map[string]string{"x-plan-status": "exhausted"}}, ""},
		"a rule of the other": {answer("plan-b", 429, map[string]string{"x-plan-status": "exhausted"}), ""},
	} {
		t.Run(name, func(t *testing.T) {
			listens, said := run(env, c.call)
			if !listens {
				t.Fatal("the extension doesn't listen")
			}
			switch {
			case c.want == "" && len(said) != 0:
				t.Errorf("said %q", said)
			case c.want != "" && (len(said) != 1 || said[0][0] != piLimit+c.want):
				t.Errorf("said %q, want %q", said, piLimit+c.want)
			}
		})
	}
	t.Run("seconds from now", func(t *testing.T) {
		_, said := run(env, answer("plan-b", 429, map[string]string{"x-plan-left": "0", "x-plan-in": "5400"}))
		if len(said) != 1 || !strings.HasPrefix(said[0][0], piLimit) {
			t.Fatalf("said %q", said)
		}
		at, err := strconv.ParseInt(strings.TrimPrefix(said[0][0], piLimit), 10, 64)
		if want := time.Now().Add(5400 * time.Second).UnixMilli(); err != nil || at < want-30000 || at > want+30000 {
			t.Errorf("resets at %d, want about %d", at, want)
		}
	})
}
