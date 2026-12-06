package event

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

var fixedNow = time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC)

func fixedID() string { return "evt_test" }

// The fixtures are shared with packages/protocol, which checks every .expected.json against its schema.
const contract = "../../testdata/contract"

func TestMapMatchesTheContract(t *testing.T) {
	inputs, _ := filepath.Glob(filepath.Join(contract, "hooks", "*", "*.input.json"))
	if len(inputs) == 0 {
		t.Fatal("no hook fixtures found")
	}
	for _, path := range inputs {
		t.Run(path, func(t *testing.T) {
			raw := read(t, path)
			ev, ok, err := Map(raw, fixedNow, fixedID)
			if err != nil || !ok {
				t.Fatalf("Map: ok=%v err=%v", ok, err)
			}
			got := roundTrip(t, ev)
			var want map[string]any
			if err := json.Unmarshal(read(t, strings.TrimSuffix(path, ".input.json")+".expected.json"), &want); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("got %v\nwant %v", got, want)
			}
		})
	}
}

func TestMapIgnoresHooksItDoesNotFollow(t *testing.T) {
	inputs, _ := filepath.Glob(filepath.Join(contract, "ignored", "*.input.json"))
	for _, path := range inputs {
		_, ok, err := Map(read(t, path), fixedNow, fixedID)
		if err != nil || ok {
			t.Errorf("%s: want ignored, got ok=%v err=%v", path, ok, err)
		}
	}
}

// Ironclad rule: every fixture hides content in strings containing SECRET. None may reach an event.
func TestMapNeverLeaksContent(t *testing.T) {
	inputs, _ := filepath.Glob(filepath.Join(contract, "*", "*", "*.input.json"))
	for _, path := range inputs {
		ev, ok, _ := Map(read(t, path), fixedNow, fixedID)
		if !ok {
			continue
		}
		out, _ := json.Marshal(ev)
		if strings.Contains(string(out), "SECRET") {
			t.Errorf("%s: content leaked into %s", path, out)
		}
	}
}

func read(t *testing.T, path string) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func roundTrip(t *testing.T, ev Event) map[string]any {
	t.Helper()
	out, err := json.Marshal(ev)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	return got
}
