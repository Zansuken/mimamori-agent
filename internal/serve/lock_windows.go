//go:build windows

package serve

import (
	"errors"
	"syscall"
)

// errorSharingViolation is ERROR_SHARING_VIOLATION: another process has the file open without sharing it.
const errorSharingViolation = syscall.Errno(32)

// The file is opened without sharing: a second open fails until this process closes it or ends.
func lockFile(path string) (func(), error) {
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	handle, err := syscall.CreateFile(
		name,
		syscall.GENERIC_READ|syscall.GENERIC_WRITE,
		0,
		nil,
		syscall.OPEN_ALWAYS,
		syscall.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if err != nil {
		if errors.Is(err, errorSharingViolation) {
			return nil, ErrRunning
		}
		return nil, err
	}
	return func() { _ = syscall.CloseHandle(handle) }, nil
}
