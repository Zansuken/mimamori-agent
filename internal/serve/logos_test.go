package serve

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const logoSVG = `<svg viewBox="0 0 8 8"/>`

// linkedRepo is a home whose ~/code/api is linked to p1 and holds these files.
func linkedRepo(t *testing.T, home string, files map[string]string) {
	t.Helper()
	dir := filepath.Join(home, "code", "api")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for path, data := range files {
		file := filepath.Join(dir, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := SaveLinks(home, []Link{{Project: "p1", Path: "~/code/api"}}); err != nil {
		t.Fatal(err)
	}
}

// Ironclad rule 5: each answer matches the fixture packages/protocol checks.
func TestLogoAnswersMatchTheContract(t *testing.T) {
	sum := sha256.Sum256([]byte(logoSVG))
	for name, test := range map[string]struct {
		files map[string]string
		hash  string
	}{
		"logo":      {map[string]string{"public/favicon.svg": logoSVG}, strings.Repeat("0", 64)},
		"logo-same": {map[string]string{"public/favicon.svg": logoSVG}, hex.EncodeToString(sum[:])},
		"logo-none": {map[string]string{"README.md": "# api"}, ""},
	} {
		home := t.TempDir()
		linkedRepo(t, home, test.files)
		answer, err := logoOf(home, Command{Type: "logo", Project: "p1", Hash: test.hash})
		if err != nil {
			t.Fatal(err)
		}
		got, _ := json.Marshal(answer)
		want, err := os.ReadFile(filepath.Join(contract, "runner", name+".expected.json"))
		if err != nil {
			t.Fatal(err)
		}
		var a, b any
		_ = json.Unmarshal(got, &a)
		_ = json.Unmarshal(want, &b)
		if !reflect.DeepEqual(a, b) {
			t.Errorf("%s: message %s\nwant %s", name, got, want)
		}
	}
}

func TestLogoOnlyOfALinkedFolder(t *testing.T) {
	home := t.TempDir()
	linkedRepo(t, home, map[string]string{"favicon.svg": logoSVG})
	if _, err := logoOf(home, Command{Project: "p2"}); err == nil {
		t.Error("a project not linked here was read")
	}
	if err := os.RemoveAll(filepath.Join(home, "code")); err != nil {
		t.Fatal(err)
	}
	if _, err := logoOf(home, Command{Project: "p1"}); err == nil {
		t.Error("a folder that is gone says nothing about its logo")
	}
}

// The room asks for a logo on the channel, and the daemon answers there; it goes on without one it can't read.
func TestRunAnswersALogoAsk(t *testing.T) {
	h := newHarness(t, "mimr_one")
	linkedRepo(t, h.home, map[string]string{"favicon.svg": logoSVG})
	conn := newFakeConn()
	h.stopAfter = 1
	h.next = func(n int) (Conn, int, error) {
		if n > 1 {
			return nil, 0, errors.New("down")
		}
		go func() {
			conn.reads <- readResult{text: `{"type":"logo","project":"elsewhere","hash":null}`}
			conn.reads <- readResult{text: `{"type":"logo","project":"p1","hash":null}`}
			waitFor(t, func() bool { return countPrefix(conn.wrote(), `{"type":"logo"`) == 1 })
			conn.reads <- readResult{err: errors.New("network gone")}
		}()
		return conn, 0, nil
	}
	if err := h.run(); err != nil {
		t.Fatal(err)
	}
	for _, text := range conn.wrote() {
		if strings.HasPrefix(text, `{"type":"logo"`) && !strings.Contains(text, `"project":"p1","logo":{"path":"favicon.svg","data":"`) {
			t.Errorf("answered %s", text)
		}
	}
}
