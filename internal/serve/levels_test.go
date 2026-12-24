package serve

import (
	"os"
	"path/filepath"
	"testing"
)

// The level a start or a message names (MIM-153, decision 0109) reaches the manager; any other command has none.
func TestAThreadCommandCarriesItsLevel(t *testing.T) {
	for file, level := range map[string]string{
		"thread-start-level": "high",
		"thread-send-level":  "xhigh",
		"thread-start":       "",
		"thread-send":        "",
	} {
		raw, err := os.ReadFile(filepath.Join(contract, "runner-commands", file+".json"))
		if err != nil {
			t.Fatal(err)
		}
		cmd, err := ParseCommand(string(raw))
		if err != nil || cmd.Level != level {
			t.Errorf("%s: level %q, %v", file, cmd.Level, err)
		}
	}
}
