package changes

import (
	"errors"
	"os"
	"syscall"
	"unsafe"
)

// walksLinks says that Git walks into a junction as into a folder.
const walksLinks = true

var finalPath = syscall.NewLazyDLL("kernel32.dll").NewProc("GetFinalPathNameByHandleW")

// walkedInto says whether Git takes what is at this path for a folder though it leads to another one: a junction, or a
// disk mounted there. A symbolic link is a link to Git too.
func walkedInto(file string) (bool, error) {
	info, err := os.Lstat(file)
	if errors.Is(err, os.ErrPermission) {
		return false, err
	}
	// With another error nothing is there, or has a name Windows doesn't take: nothing Git could read either.
	if err != nil || info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return false, nil
	}
	data, ok := info.Sys().(*syscall.Win32FileAttributeData)
	return ok && data.FileAttributes&syscall.FILE_ATTRIBUTE_DIRECTORY != 0, nil
}

// realPath is where the disk has what is at this path: every link and junction followed, whatever the drive, the case or
// the form it is written in. The standard library's EvalSymlinks leaves junctions as they are.
func realPath(file string) (string, error) {
	name, err := syscall.UTF16PtrFromString(file)
	if err != nil {
		return "", err
	}
	const shared = syscall.FILE_SHARE_READ | syscall.FILE_SHARE_WRITE | syscall.FILE_SHARE_DELETE
	handle, err := syscall.CreateFile(name, 0, shared, nil, syscall.OPEN_EXISTING, syscall.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return "", err
	}
	defer func() { _ = syscall.CloseHandle(handle) }()
	buffer := make([]uint16, 1<<15)
	// By its drive's letter, else by its volume's own name when it has none.
	for _, form := range []uintptr{0, 1} {
		size, _, failure := finalPath.Call(uintptr(handle), uintptr(unsafe.Pointer(&buffer[0])), uintptr(len(buffer)), form)
		if size > 0 && int(size) < len(buffer) {
			return syscall.UTF16ToString(buffer[:size]), nil
		}
		err = failure
	}
	return "", err
}
