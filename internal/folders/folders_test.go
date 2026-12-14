package folders

import (
	"os"
	"path/filepath"
	"testing"
)

func mkdir(t *testing.T, path string) string {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	return real
}

func TestAddNormalisesHomeAndTrailingSlash(t *testing.T) {
	home := t.TempDir()
	acme := mkdir(t, filepath.Join(home, "code", "acme"))
	got, added, err := Add(home, "~/code/acme/")
	if err != nil || !added || got != acme {
		t.Fatalf("Add = %q, %v, %v; want %q, true", got, added, err, acme)
	}
	if _, added, _ := Add(home, filepath.Join(home, "code", "acme")); added {
		t.Fatal("the same folder spelled another way was added twice")
	}
	if list := Load(home); len(list) != 1 || list[0] != acme {
		t.Fatalf("Load = %v", list)
	}
}

func TestAddResolvesSymbolicLinks(t *testing.T) {
	home := t.TempDir()
	acme := mkdir(t, filepath.Join(home, "code", "acme"))
	link := filepath.Join(home, "acme-link")
	if err := os.Symlink(acme, link); err != nil {
		t.Skip("no symbolic links here:", err)
	}
	got, _, err := Add(home, link)
	if err != nil || got != acme {
		t.Fatalf("Add(link) = %q, %v; want %q", got, err, acme)
	}
	if !Covers(Load(home), filepath.Join(link, "api")) {
		t.Fatal("a project reached through the link is not covered")
	}
}

func TestAddRefusesWhatIsNotAFolder(t *testing.T) {
	home := t.TempDir()
	if _, _, err := Add(home, filepath.Join(home, "missing")); err == nil {
		t.Fatal("a missing folder was added")
	}
	file := filepath.Join(home, "notes.txt")
	_ = os.WriteFile(file, []byte("x"), 0o600)
	if _, _, err := Add(home, file); err == nil {
		t.Fatal("a file was added")
	}
	if _, _, err := Add(home, "  "); err == nil {
		t.Fatal("an empty folder was added")
	}
}

func TestRemoveEvenAfterTheFolderIsGone(t *testing.T) {
	home := t.TempDir()
	acme := mkdir(t, filepath.Join(home, "acme"))
	other := mkdir(t, filepath.Join(home, "other"))
	_, _, _ = Add(home, acme)
	_, _, _ = Add(home, other)
	if err := os.RemoveAll(acme); err != nil {
		t.Fatal(err)
	}
	if _, removed, err := Remove(home, acme); err != nil || !removed {
		t.Fatalf("Remove(gone) = %v, %v", removed, err)
	}
	if _, removed, _ := Remove(home, acme); removed {
		t.Fatal("a folder was removed twice")
	}
	if list := Load(home); len(list) != 1 || list[0] != other {
		t.Fatalf("Load = %v", list)
	}
}

func TestCoversSubFoldersOnly(t *testing.T) {
	home := t.TempDir()
	acme := mkdir(t, filepath.Join(home, "code", "acme"))
	mkdir(t, filepath.Join(acme, "api"))
	mkdir(t, filepath.Join(home, "code", "acme-side"))
	list := []string{acme}
	cases := map[string]bool{
		acme:                                     true,
		filepath.Join(acme, "api"):               true,
		filepath.Join(acme, "web", "deep"):       true, // not created: still below
		filepath.Join(home, "code", "acme-side"): false,
		filepath.Join(home, "code"):              false,
		"":                                       false,
		"relative/acme":                          false,
	}
	for dir, want := range cases {
		if got := Covers(list, dir); got != want {
			t.Errorf("Covers(%q) = %v, want %v", dir, got, want)
		}
	}
	if Covers(nil, acme) {
		t.Error("no folder covers everything")
	}
}

func TestBrokenFileDeclaresNone(t *testing.T) {
	home := t.TempDir()
	_ = os.MkdirAll(credentialsDir(home), 0o700)
	_ = os.WriteFile(Path(home), []byte("{"), 0o600)
	if list := Load(home); len(list) != 0 {
		t.Fatalf("Load = %v", list)
	}
}

func credentialsDir(home string) string { return filepath.Dir(Path(home)) }

// An editor on Windows can write its workspace root as `/c:/Users/ada/acme`, or with forward slashes.
func TestNativeSpellsWindowsPathsTheWindowsWay(t *testing.T) {
	cases := map[string]string{
		"/c:/Users/ada/acme": `c:\Users\ada\acme`,
		"C:/Users/ada/acme":  `C:\Users\ada\acme`,
		`C:\Users\ada\acme`:  `C:\Users\ada\acme`,
		"":                   "",
	}
	for in, want := range cases {
		if got := native(in, "windows"); got != want {
			t.Errorf("native(%q) = %q, want %q", in, got, want)
		}
	}
	if got := native("/Users/ada/acme", "darwin"); got != "/Users/ada/acme" {
		t.Errorf("darwin: %q", got)
	}
}
