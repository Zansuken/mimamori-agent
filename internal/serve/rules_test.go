package serve

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/Zansuken/mimamori-agent/internal/drive"
)

// The team's rules (MIM-140, decision 0112) reach the manager with a start, a message, a watch's turn and on their own.
func TestAThreadCommandCarriesTheTeamsRules(t *testing.T) {
	for file, want := range map[string]*drive.Rules{
		"thread-start-rules":         {Mode: "ask", Agents: []string{"claude-code", "codex"}},
		"thread-send-rules":          {Mode: "plan"},
		"thread-rules":               {Mode: "accept-edits", Agents: []string{"claude-code"}},
		"thread-rules-lifted":        {},
		"thread-rules-helpers":       {Mode: "accept-edits", Agents: []string{"claude-code"}, NoHelpers: true},
		"thread-start-rules-helpers": {NoHelpers: true},
		"thread-watch-go-turn-rules": {Mode: "accept-edits"},
		"thread-start":               nil,
		"thread-send":                nil,
		"thread-watch-go-turn":       nil,
	} {
		raw, err := os.ReadFile(filepath.Join(contract, "runner-commands", file+".json"))
		if err != nil {
			t.Fatal(err)
		}
		cmd, err := ParseCommand(string(raw))
		got := cmd.Rules
		if cmd.Type == "thread-watch-go" {
			got = cmd.Go.Rules
		}
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: rules %+v, %v", file, got, err)
		}
	}
}
