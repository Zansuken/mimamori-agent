package credentials

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestSaveKeepsTheFileToItsOwner(t *testing.T) {
	home := t.TempDir()
	want := Credentials{API: "https://mimamori.test", Token: "mima_secret", MachineID: "m1", Name: "laptop", Team: "Acme", RunnerToken: "mimr_secret"}
	if err := Save(home, want); err != nil {
		t.Fatal(err)
	}
	got, err := Load(home)
	if err != nil {
		t.Fatal(err)
	}
	if *got != want {
		t.Errorf("got %+v, want %+v", *got, want)
	}
	if runtime.GOOS == "windows" {
		return
	}
	file, _ := os.Stat(filepath.Join(home, ".mimamori", "credentials.json"))
	if mode := file.Mode().Perm(); mode != 0o600 {
		t.Errorf("credentials.json mode %o, want 600", mode)
	}
	dir, _ := os.Stat(filepath.Join(home, ".mimamori"))
	if mode := dir.Mode().Perm(); mode != 0o700 {
		t.Errorf(".mimamori mode %o, want 700", mode)
	}
}

func TestSaveTightensAnExistingFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no Unix modes")
	}
	home := t.TempDir()
	dir := filepath.Join(home, ".mimamori")
	_ = os.MkdirAll(dir, 0o755)
	_ = os.WriteFile(filepath.Join(dir, "credentials.json"), []byte("{}"), 0o644)
	if err := Save(home, Credentials{API: "https://a.test", Token: "mima_x"}); err != nil {
		t.Fatal(err)
	}
	file, _ := os.Stat(filepath.Join(dir, "credentials.json"))
	if mode := file.Mode().Perm(); mode != 0o600 {
		t.Errorf("mode %o, want 600", mode)
	}
	d, _ := os.Stat(dir)
	if mode := d.Mode().Perm(); mode != 0o700 {
		t.Errorf("dir mode %o, want 700", mode)
	}
}

func TestLoadRefusesMissingOrIncompleteCredentials(t *testing.T) {
	home := t.TempDir()
	if _, err := Load(home); err == nil {
		t.Error("want an error for a machine never linked")
	}
	_ = os.MkdirAll(filepath.Join(home, ".mimamori"), 0o700)
	_ = os.WriteFile(filepath.Join(home, ".mimamori", "credentials.json"), []byte(`{"api":"https://a.test"}`), 0o600)
	if _, err := Load(home); err == nil {
		t.Error("want an error without a token")
	}
}
