package install

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// fakeEditor does what the editor's command does with a VSIX (checked with the Grok Build editor 3.33.23 on
// 2026-12-08): --install-extension unpacks it into ~/.cursor/extensions/<publisher>.<name>-<version>, and
// --uninstall-extension removes that folder.
type fakeEditor struct {
	t     *testing.T
	cli   string
	home  string
	calls [][]string
	vsix  map[string][]byte
}

func (f *fakeEditor) run(args ...string) ([]byte, error) {
	f.calls = append(f.calls, args)
	dir := filepath.Join(f.home, ".cursor", "extensions")
	switch args[0] {
	case "--install-extension":
		raw, err := os.ReadFile(args[1])
		if err != nil {
			f.t.Fatal(err)
		}
		f.vsix = unzip(f.t, raw)
		version := regexp.MustCompile(`Version="([0-9.]+)" Publisher`).FindSubmatch(f.vsix["extension.vsixmanifest"])
		if version == nil {
			f.t.Fatalf("no version in the manifest:\n%s", f.vsix["extension.vsixmanifest"])
		}
		old, _ := filepath.Glob(filepath.Join(dir, ExtensionID+"-*"))
		for _, path := range old {
			_ = os.RemoveAll(path)
		}
		mkdir(f.t, filepath.Join(dir, ExtensionID+"-"+string(version[1])))
	case "--uninstall-extension":
		old, _ := filepath.Glob(filepath.Join(dir, ExtensionID+"-*"))
		for _, path := range old {
			_ = os.RemoveAll(path)
		}
	}
	return nil, nil
}

func unzip(t *testing.T, raw []byte) map[string][]byte {
	r, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{}
	for _, f := range r.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		files[f.Name], _ = io.ReadAll(rc)
		_ = rc.Close()
	}
	return files
}

func TestInstallPutsTheExtensionInTheEditorFound(t *testing.T) {
	m := newMachine(t, "editor")
	writeFile(t, filepath.Join(m.home, ".mimamori", "credentials.json"), `{"api":"https://staging.test","token":"mima_x"}`)
	out := m.install(t, true)
	if !strings.Contains(out, "Install the Mimamori extension in the editor") {
		t.Errorf("output:\n%s", out)
	}
	if len(m.editor.calls) != 1 || m.editor.calls[0][0] != "--install-extension" || m.editor.calls[0][2] != "--force" {
		t.Fatalf("editor calls: %v", m.editor.calls)
	}
	for _, name := range []string{"extension.vsixmanifest", "[Content_Types].xml", "extension/package.json", "extension/extension.js", "extension/view.js", "extension/media/mark.svg", "extension/media/icon.png", "extension/media/icons.woff"} {
		if _, ok := m.editor.vsix[name]; !ok {
			t.Errorf("the VSIX lacks %s", name)
		}
	}
	var manifest struct {
		Name, Publisher, Version, Main string
		Contributes                    struct {
			Configuration struct {
				Properties map[string]struct{ Default string }
			}
		}
	}
	if err := json.Unmarshal(m.editor.vsix["extension/package.json"], &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.Publisher+"."+manifest.Name != ExtensionID || !regexp.MustCompile(`^1\.0\.\d+$`).MatchString(manifest.Version) {
		t.Errorf("manifest: %+v", manifest)
	}
	if got := manifest.Contributes.Configuration.Properties["mimamori.server"].Default; got != "https://staging.test" {
		t.Errorf("server = %q, want the machine's link", got)
	}
	if bytes.Contains(m.editor.vsix["extension/package.json"], []byte("__")) {
		t.Error("unfilled placeholder in package.json")
	}

	// Installed and unchanged: nothing to do.
	m.editor.calls = nil
	if out := m.install(t, true); len(m.editor.calls) != 0 || strings.Contains(out, "extension") && !strings.Contains(out, "Editor:") {
		t.Errorf("second install ran %v:\n%s", m.editor.calls, out)
	}
	if got := Check(m.opts(false)); got[2] != (Tool{Name: "Editor extension", State: Installed}) {
		t.Errorf("check: %+v", got)
	}
}

func TestTheExtensionReadsMimamoriDevWhenTheMachineIsNotLinked(t *testing.T) {
	files, version := renderEditor(t.TempDir())
	if !bytes.Contains(files["package.json"], []byte(`"default": "`+DefaultAPI+`"`)) || !bytes.Contains(files["package.json"], []byte(version)) {
		t.Errorf("package.json:\n%s", files["package.json"])
	}
}

func TestUninstallRemovesTheExtension(t *testing.T) {
	m := newMachine(t, "editor")
	m.install(t, true)
	m.editor.calls = nil
	out := m.uninstall(t, true)
	if !strings.Contains(out, "Remove the Mimamori extension") || len(m.editor.calls) != 1 || m.editor.calls[0][1] != ExtensionID {
		t.Errorf("calls %v:\n%s", m.editor.calls, out)
	}
	if got := Check(m.opts(false)); got[2].State != Missing {
		t.Errorf("check after uninstall: %+v", got)
	}
}

func TestNoEditorCommandNoExtension(t *testing.T) {
	m := newMachine(t, "cursor")
	if out := m.install(t, true); strings.Contains(out, "extension") {
		t.Errorf("output:\n%s", out)
	}
}
