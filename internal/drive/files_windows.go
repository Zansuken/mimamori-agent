package drive

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"unsafe"
)

// others are the groups that stand for other people: by their ids, the same in every language, and by the two letters a
// descriptor may write for them.
var others = map[string]string{
	"S-1-1-0":      "WD", // Everyone
	"S-1-5-32-545": "BU", // Users
	"S-1-5-11":     "AU", // Authenticated Users
	"S-1-5-32-546": "BG", // Guests
	"S-1-5-7":      "AN", // Anonymous
}

// keepPrivate keeps a folder for the member on Windows too, where a mode says nothing. Where none of the others reach it,
// it goes on inheriting its rights: what a member's own agent lets in on `~/.mimamori` for itself (Codex's sandbox, on
// its first run) reaches the files, whichever came first (MIM-201). Where one of them does, or the rights can't be read,
// what it inherits is copied, then the others are taken out.
func keepPrivate(dir string) error {
	if who, err := allowed(dir); err == nil && !letsOthersIn(who) {
		return nil
	}
	root := os.Getenv("SystemRoot")
	if root == "" {
		root = `C:\Windows`
	}
	icacls := filepath.Join(root, "System32", "icacls.exe")
	remove := []string{dir, "/remove:g"}
	for id := range others {
		remove = append(remove, "*"+id)
	}
	for _, args := range [][]string{{dir, "/inheritance:d"}, remove} {
		cmd := exec.Command(icacls, args...)
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
		if err := cmd.Run(); err != nil {
			return err
		}
	}
	return nil
}

func letsOthersIn(who []string) bool {
	return slices.ContainsFunc(who, func(one string) bool {
		for id, letters := range others {
			if one == id || one == letters {
				return true
			}
		}
		return false
	})
}

var (
	advapi32             = syscall.NewLazyDLL("advapi32.dll")
	getNamedSecurityInfo = advapi32.NewProc("GetNamedSecurityInfoW")
	descriptorToString   = advapi32.NewProc("ConvertSecurityDescriptorToStringSecurityDescriptorW")
)

// allowed lists who the rights of path let in, for anything, as a descriptor names them.
func allowed(path string) ([]string, error) {
	const (
		fileObject = 1 // SE_FILE_OBJECT
		dacl       = 4 // DACL_SECURITY_INFORMATION
		revision   = 1 // SDDL_REVISION_1
	)
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	var descriptor syscall.Handle
	if code, _, _ := getNamedSecurityInfo.Call(uintptr(unsafe.Pointer(name)), fileObject, dacl, 0, 0, 0, 0,
		uintptr(unsafe.Pointer(&descriptor))); code != 0 {
		return nil, syscall.Errno(code)
	}
	defer func() { _, _ = syscall.LocalFree(descriptor) }()
	var text *uint16
	var length uint32
	if ok, _, err := descriptorToString.Call(uintptr(descriptor), revision, dacl, uintptr(unsafe.Pointer(&text)),
		uintptr(unsafe.Pointer(&length))); ok == 0 {
		return nil, err
	}
	defer func() { _, _ = syscall.LocalFree(syscall.Handle(unsafe.Pointer(text))) }()
	return allowedIn(syscall.UTF16ToString(unsafe.Slice(text, length))), nil
}

// allowedIn reads who a descriptor's list lets in: `D:<flags>(<type>;<flags>;<rights>;<object>;<object>;<who>)…`. No
// list lets everyone in, and so does one that can't be made out: the folder is closed then.
func allowedIn(sddl string) []string {
	open := []string{"WD"}
	list, ok := strings.CutPrefix(sddl, "D:")
	if !ok || strings.Contains(list, "NO_ACCESS_CONTROL") {
		return open
	}
	var who []string
	depth, start, quoted := 0, 0, false
	for at, r := range list {
		switch {
		case r == '"':
			quoted = !quoted
		case quoted:
		case r == '(':
			if depth++; depth == 1 {
				start = at + 1
			}
		case r == ')':
			if depth--; depth != 0 {
				continue
			}
			fields := strings.SplitN(list[start:at], ";", 7)
			if len(fields) < 6 {
				return open
			}
			// A, OA, XA, ZA let in; D, OD, XD and the rest do not.
			if strings.HasSuffix(fields[0], "A") {
				who = append(who, fields[5])
			}
		}
	}
	if depth != 0 || quoted {
		return open
	}
	return who
}

var getDriveType = kernel32.NewProc("GetDriveTypeW")

// otherDisks are the roots of the machine's own disks but that of path. A network one may not answer: it is left out.
func otherDisks(path string) []string {
	var all []string
	for letter := 'A'; letter <= 'Z'; letter++ {
		root := string(letter) + `:\`
		name, err := syscall.UTF16PtrFromString(root)
		if err != nil || strings.EqualFold(filepath.VolumeName(path)+`\`, root) {
			continue
		}
		// DRIVE_REMOVABLE, DRIVE_FIXED and DRIVE_RAMDISK.
		if kind, _, _ := getDriveType.Call(uintptr(unsafe.Pointer(name))); kind == 2 || kind == 3 || kind == 6 {
			if _, err := os.Stat(root); err == nil {
				all = append(all, root)
			}
		}
	}
	return all
}
