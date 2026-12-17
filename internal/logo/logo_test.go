package logo

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const contract = "../../testdata/contract"

const good = `<svg viewBox="0 0 8 8"/>`

func write(t *testing.T, dir, path, data string) {
	t.Helper()
	file := filepath.Join(dir, filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

func find(t *testing.T, dir string) string {
	t.Helper()
	got, err := Find(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got == nil {
		return ""
	}
	return got.Path
}

// Ironclad rule 5: mima looks where packages/protocol says, and nowhere else.
func TestPlacesMatchTheContract(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(contract, "logo-paths.json"))
	if err != nil {
		t.Fatal(err)
	}
	var want struct{ Names, Folders []string }
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(names, want.Names) || !slices.Equal(folders, want.Folders) {
		t.Errorf("names %q in folders %q", names, folders)
	}
}

func TestImagesMatchTheContract(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(contract, "logo-images.json"))
	if err != nil {
		t.Fatal(err)
	}
	var images []struct {
		Name  string
		Valid bool
		Data  []byte
	}
	if err := json.Unmarshal(raw, &images); err != nil || len(images) == 0 {
		t.Fatal(err)
	}
	for _, image := range images {
		if Valid(image.Data) != image.Valid {
			t.Errorf("%s: valid = %v", image.Name, !image.Valid)
		}
	}
}

func TestFindGoesByNameThenByFolder(t *testing.T) {
	dir := t.TempDir()
	if got := find(t, dir); got != "" {
		t.Errorf("an empty repository has %q", got)
	}
	// Each one placed wins over those before it.
	for _, path := range []string{"apps/web/public/logo.svg", "apps/admin/public/logo.svg", "src/assets/logo.svg",
		"logo.svg", "src/app/icon.svg", "public/favicon.svg", "favicon.svg"} {
		write(t, dir, path, good)
		if got := find(t, dir); got != path {
			t.Errorf("found %q, want %q", got, path)
		}
	}
}

func TestFindLooksNowhereElse(t *testing.T) {
	dir := t.TempDir()
	for _, path := range []string{"src/favicon.svg", "public/img/logo.svg", "apps/favicon.svg", "apps/web/logo.svg",
		"apps/.git/public/logo.svg", "apps/a/b/public/logo.svg", "public/brand.svg"} {
		write(t, dir, path, good)
	}
	if got := find(t, dir); got != "" {
		t.Errorf("found %q", got)
	}
}

func TestFindSkipsAFileThatDoesNotFit(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "favicon.svg", "")
	write(t, dir, "icon.svg", good+strings.Repeat(" ", MaxBytes))
	write(t, dir, "logo.svg", `<svg viewBox="0 0 300 40"/>`)
	write(t, dir, "icon.png", "SECRET=1")
	if err := os.Mkdir(filepath.Join(dir, "logo.png"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := find(t, dir); got != "" {
		t.Errorf("found %q", got)
	}
	write(t, dir, "assets/favicon.ico", good)
	if got := find(t, dir); got != "assets/favicon.ico" {
		t.Errorf("found %q: the content counts, not the extension", got)
	}
}

func TestFindFollowsNoLink(t *testing.T) {
	outside, dir := t.TempDir(), t.TempDir()
	write(t, outside, "favicon.svg", good)
	write(t, dir, "brand/favicon.svg", good)
	if err := os.Symlink(filepath.Join(outside, "favicon.svg"), filepath.Join(dir, "favicon.svg")); err != nil {
		t.Skip("no symbolic links here")
	}
	for name, target := range map[string]string{"public": outside, "static": "brand"} {
		if err := os.Symlink(target, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("brand/favicon.svg", filepath.Join(dir, "icon.svg")); err != nil {
		t.Fatal(err)
	}
	if got := find(t, dir); got != "" {
		t.Errorf("followed a link to %q", got)
	}
}

func TestFindSaysWhenTheFolderIsGone(t *testing.T) {
	if _, err := Find(filepath.Join(t.TempDir(), "gone")); err == nil {
		t.Error("a folder that can't be read is not a repository without a logo")
	}
}
