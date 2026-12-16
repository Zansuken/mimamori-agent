package gitfolders

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

const contract = "../../testdata/contract"

func decode(t *testing.T, path string) (Report, error) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var report Report
	if err := decoder.Decode(&report); err != nil {
		return report, err
	}
	return report, report.Validate()
}

func TestValidReportsMatchTheContract(t *testing.T) {
	files, _ := filepath.Glob(filepath.Join(contract, "git-folders", "*.expected.json"))
	if len(files) == 0 {
		t.Fatal("no fixtures")
	}
	for _, file := range files {
		if _, err := decode(t, file); err != nil {
			t.Errorf("%s: %v", file, err)
		}
	}
}

func TestInvalidReportsAreRefused(t *testing.T) {
	files, _ := filepath.Glob(filepath.Join(contract, "git-folders-invalid", "*.json"))
	if len(files) == 0 {
		t.Fatal("no fixtures")
	}
	for _, file := range files {
		if _, err := decode(t, file); err == nil {
			t.Errorf("%s: accepted", file)
		}
	}
}

func TestNormalizeRemoteMatchesTheServer(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(contract, "git-folders", "remotes.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Input  string  `json:"input"`
		Remote *string `json:"remote"`
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		want := ""
		if c.Remote != nil {
			want = *c.Remote
		}
		if got := NormalizeRemote(c.Input); got != want {
			t.Errorf("NormalizeRemote(%q) = %q, want %q", c.Input, got, want)
		}
		if want != "" && NormalizeRemote(want) != want {
			t.Errorf("NormalizeRemote(%q) is not idempotent", want)
		}
	}
}

func TestReportEncodesAsTheContract(t *testing.T) {
	remote := "github.com/Acme/api"
	got, err := json.Marshal(Report{V: Version, Folders: []Folder{{Path: "~/code/api", Remote: &remote}, {Path: "~/notes"}}})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"v":1,"folders":[{"path":"~/code/api","remote":"github.com/Acme/api"},{"path":"~/notes","remote":null}]}`
	if string(got) != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

func TestHomePath(t *testing.T) {
	home := filepath.FromSlash("/home/ada")
	if runtime.GOOS == "windows" {
		home = `C:\Users\ada`
	}
	cases := []struct {
		dir  string
		want string
		ok   bool
	}{
		{filepath.Join(home, "code", "api"), "~/code/api", true},
		{home, "~", true},
		{filepath.Join(home, "..", "bob", "api"), "", false},
		{filepath.Dir(home), "", false},
		{"", "", false},
	}
	for _, c := range cases {
		got, ok := HomePath(c.dir, home)
		if got != c.want || ok != c.ok {
			t.Errorf("HomePath(%q) = %q, %v; want %q, %v", c.dir, got, ok, c.want, c.ok)
		}
	}
}
