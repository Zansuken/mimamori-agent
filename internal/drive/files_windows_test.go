package drive

import (
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Real rights on real folders (MIM-201, decision 0119). A group that is on every Windows and that nobody gave anything
// here stands for the one Codex makes for its sandbox.
const (
	sandboxGroup = "S-1-5-32-551" // Backup Operators, "BO" in a descriptor.
	usersGroup   = "S-1-5-32-545"
	everyone     = "S-1-1-0"
)

func icaclsRun(t *testing.T, args ...string) {
	t.Helper()
	if out, err := exec.Command("icacls", args...).CombinedOutput(); err != nil {
		t.Fatalf("icacls %v: %v %s", args, err, out)
	}
}

// parentDir is a folder only the member, the system and the administrators reach, then those of broad.
func parentDir(t *testing.T, broad ...string) string {
	t.Helper()
	me, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "parent")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	args := []string{dir, "/inheritance:r"}
	for _, id := range []string{me.Uid, "S-1-5-18", "S-1-5-32-544"} {
		args = append(args, "/grant", "*"+id+":(OI)(CI)F")
	}
	for _, id := range broad {
		args = append(args, "/grant", "*"+id+":(OI)(CI)RX")
	}
	icaclsRun(t, args...)
	return dir
}

// allows tells whether the rights of path let that group in.
func allows(t *testing.T, path, id string) bool {
	t.Helper()
	who, err := allowed(path)
	if err != nil {
		t.Fatal(err)
	}
	letters := others[id]
	if id == sandboxGroup {
		letters = "BO"
	}
	return slices.Contains(who, id) || slices.Contains(who, letters)
}

func grant(t *testing.T, dir, id string) {
	t.Helper()
	icaclsRun(t, dir, "/grant", "*"+id+":(OI)(CI)RX")
}

func saveAt(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("x"), 0o400); err != nil {
		t.Fatal(err)
	}
}

func TestAGrantOnTheParentReachesTheFilesFolder(t *testing.T) {
	parent := parentDir(t)
	files := filepath.Join(parent, "files")
	if err := os.Mkdir(files, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := keepPrivate(files); err != nil {
		t.Fatal(err)
	}
	before := filepath.Join(files, "before.log")
	saveAt(t, before)
	// Codex's first run, after the first message's file was saved.
	grant(t, parent, sandboxGroup)
	if err := keepPrivate(files); err != nil {
		t.Fatal(err)
	}
	after := filepath.Join(files, "after.log")
	saveAt(t, after)
	for _, path := range []string{files, before, after} {
		if !allows(t, path, sandboxGroup) {
			t.Errorf("%s: the group let in on the parent can't read it", filepath.Base(path))
		}
	}
}

func TestABroadGroupIsKeptOutOfTheFilesFolder(t *testing.T) {
	for _, broad := range []string{everyone, usersGroup, "S-1-5-11", "S-1-5-32-546", "S-1-5-7"} {
		t.Run(broad, func(t *testing.T) {
			parent := parentDir(t, broad)
			files := filepath.Join(parent, "files")
			if err := os.Mkdir(files, 0o700); err != nil {
				t.Fatal(err)
			}
			old := filepath.Join(files, "old.log")
			saveAt(t, old)
			if !allows(t, files, broad) {
				t.Fatal("the group did not reach the folder: the test shows nothing")
			}
			if err := keepPrivate(files); err != nil {
				t.Fatal(err)
			}
			fresh := filepath.Join(files, "new.log")
			saveAt(t, fresh)
			for _, path := range []string{files, old, fresh} {
				if allows(t, path, broad) {
					t.Errorf("%s: %s still reads it", filepath.Base(path), broad)
				}
			}
			if raw, err := os.ReadFile(fresh); err != nil || string(raw) != "x" {
				t.Errorf("the member can't read their own file: %v", err)
			}
		})
	}
}

// The parent was opened after the folder was made: the next file saved closes it again.
func TestABroadGroupThatComesLaterIsTakenOutAtTheNextFile(t *testing.T) {
	parent := parentDir(t)
	files := filepath.Join(parent, "files")
	if err := os.Mkdir(files, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := keepPrivate(files); err != nil {
		t.Fatal(err)
	}
	grant(t, parent, usersGroup)
	if err := keepPrivate(files); err != nil {
		t.Fatal(err)
	}
	if allows(t, files, usersGroup) {
		t.Error("the group let in on the parent reads the folder")
	}
}

func TestWhoADescriptorLetsIn(t *testing.T) {
	for name, tc := range map[string]struct {
		sddl  string
		broad bool
	}{
		"the member and the system":  {"D:PAI(A;OICI;FA;;;SY)(A;OICI;FA;;;S-1-5-21-1-2-3-1001)", false},
		"everyone, by its short name": {"D:AI(A;OICIID;0x1200a9;;;WD)", true},
		"users, by its id":           {"D:AI(A;OICIID;0x1200a9;;;S-1-5-32-545)", true},
		"signed-in users, narrowed":  {`D:(XA;;FR;;;AU;(@User.Title=="x (y)"))(A;;FA;;;SY)`, true},
		"everyone refused":           {"D:(D;;FA;;;WD)(A;;FA;;;SY)", false},
		"no list: open to all":       {"D:NO_ACCESS_CONTROL", true},
		"nothing that can be read":   {"", true},
	} {
		t.Run(name, func(t *testing.T) {
			if got := letsOthersIn(allowedIn(tc.sddl)); got != tc.broad {
				t.Errorf("letsOthersIn(%q) = %v", tc.sddl, got)
			}
		})
	}
}

func TestRightsThatCanNotBeReadCountAsOpen(t *testing.T) {
	who, err := allowed(filepath.Join(t.TempDir(), "missing"))
	if err == nil {
		t.Fatalf("read the rights of nothing: %s", strings.Join(who, " "))
	}
}
