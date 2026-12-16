package serve

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// Ironclad rule 5: the hello the daemon sends matches the fixture packages/protocol checks (MIM-73).
func TestHelloMatchesTheContract(t *testing.T) {
	got, err := json.Marshal(NewHello("0.1.6", "windows"))
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(filepath.Join("..", "..", "testdata", "contract", "runner", "hello.expected.json"))
	if err != nil {
		t.Fatal(err)
	}
	var a, b any
	_ = json.Unmarshal(got, &a)
	_ = json.Unmarshal(want, &b)
	if !reflect.DeepEqual(a, b) {
		t.Errorf("hello %s\nwant %s", got, want)
	}
}

// The server accepts only darwin, linux and windows; a build for another OS says linux, the closest.
func TestHelloNamesOnlyAKnownOS(t *testing.T) {
	for goos, want := range map[string]string{"darwin": "darwin", "linux": "linux", "windows": "windows", "freebsd": "linux"} {
		if got := NewHello("dev", goos).OS; got != want {
			t.Errorf("%s: os %q, want %q", goos, got, want)
		}
	}
}
