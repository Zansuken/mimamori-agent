//go:build windows

package cmdline

import (
	"errors"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"
	"unsafe"
)

const (
	createSuspended = 0x00000004
	createNoWindow  = 0x08000000

	processTerminate    = 0x0001
	processSetQuota     = 0x0100
	processQueryLimited = 0x1000
	threadSuspendResume = 0x0002
	snapThread          = 0x00000004
	extendedLimitInfo   = 9
	limitKillOnClose    = 0x00002000

	endedByMima  = 1
	endWaitMilli = 10_000
)

var (
	kernel32                 = syscall.NewLazyDLL("kernel32.dll")
	createJobObject          = kernel32.NewProc("CreateJobObjectW")
	setInformationJobObject  = kernel32.NewProc("SetInformationJobObject")
	assignProcessToJobObject = kernel32.NewProc("AssignProcessToJobObject")
	terminateJobObject       = kernel32.NewProc("TerminateJobObject")
	thread32First            = kernel32.NewProc("Thread32First")
	thread32Next             = kernel32.NewProc("Thread32Next")
	openThread               = kernel32.NewProc("OpenThread")
	resumeThread             = kernel32.NewProc("ResumeThread")
	getSystemDirectory       = kernel32.NewProc("GetSystemDirectoryW")
)

// jobLimits is JOBOBJECT_EXTENDED_LIMIT_INFORMATION: only its flags are set.
type jobLimits struct {
	_     [2]int64
	flags uint32
	_     [2]uintptr
	_     uint32
	_     uintptr
	_     [2]uint32
	_     [6]uint64
	_     [4]uintptr
}

// threadEntry is THREADENTRY32.
type threadEntry struct {
	size, _, thread, process uint32
	_                        [2]int32
	_                        uint32
}

// shell is text given to cmd.exe as it is typed. The program is Windows' own, not one a variable names.
func shell(text string) (*exec.Cmd, error) {
	var buf [syscall.MAX_PATH]uint16
	n, _, err := getSystemDirectory.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n == 0 || int(n) > len(buf) {
		return nil, err
	}
	cmd := exec.Command(filepath.Join(syscall.UTF16ToString(buf[:n]), "cmd.exe"))
	// /s: the first and the last quote go, everything between stays as it is.
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CmdLine:       `cmd.exe /d /s /c "` + text + `"`,
		CreationFlags: createSuspended | createNoWindow,
	}
	return cmd, nil
}

// tree is a command's job: whatever it starts is in it, nothing leaves it, and all of it ends when its handle closes,
// which Windows does itself when `mima` dies.
type tree struct {
	mu  sync.Mutex
	job syscall.Handle
}

// begin starts the command suspended, puts it in its job, has it written down, then lets it go.
func begin(cmd *exec.Cmd, seen func([]Member) error) (*tree, error) {
	job, _, err := createJobObject.Call(0, 0)
	if job == 0 {
		return nil, err
	}
	t := &tree{job: syscall.Handle(job)}
	limits := jobLimits{flags: limitKillOnClose}
	if ok, _, err := setInformationJobObject.Call(job, extendedLimitInfo, uintptr(unsafe.Pointer(&limits)), unsafe.Sizeof(limits)); ok == 0 {
		t.end()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		t.end()
		return nil, err
	}
	if err := t.hold(cmd.Process.Pid, seen); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.end()
		return nil, err
	}
	return t, nil
}

func (t *tree) hold(pid int, seen func([]Member) error) error {
	process, err := syscall.OpenProcess(processSetQuota|processTerminate|processQueryLimited, false, uint32(pid))
	if err != nil {
		return err
	}
	defer func() { _ = syscall.CloseHandle(process) }()
	if ok, _, err := assignProcessToJobObject.Call(uintptr(t.job), uintptr(process)); ok == 0 {
		return err
	}
	start, err := startOf(process)
	if err != nil {
		return err
	}
	if err := seen([]Member{{Pid: pid, Start: start}}); err != nil {
		return err
	}
	return resume(uint32(pid))
}

// resume lets a process started suspended go: it has one thread.
func resume(pid uint32) error {
	snapshot, err := syscall.CreateToolhelp32Snapshot(snapThread, 0)
	if err != nil {
		return err
	}
	defer func() { _ = syscall.CloseHandle(snapshot) }()
	entry := threadEntry{}
	entry.size = uint32(unsafe.Sizeof(entry))
	// The address is taken in each call: a growing stack may move the entry between two.
	next := func(read *syscall.LazyProc) bool {
		ok, _, _ := read.Call(uintptr(snapshot), uintptr(unsafe.Pointer(&entry)))
		return ok != 0
	}
	for ok := next(thread32First); ok; ok = next(thread32Next) {
		if entry.process != pid {
			continue
		}
		thread, _, err := openThread.Call(threadSuspendResume, 0, uintptr(entry.thread))
		if thread == 0 {
			return err
		}
		count, _, err := resumeThread.Call(thread)
		_ = syscall.CloseHandle(syscall.Handle(thread))
		if uint32(count) == ^uint32(0) {
			return err
		}
		return nil
	}
	return errors.New("the command has no thread")
}

// end ends every process of the job.
func (t *tree) end() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.job == 0 {
		return
	}
	_, _, _ = terminateJobObject.Call(uintptr(t.job), endedByMima)
	_ = syscall.CloseHandle(t.job)
	t.job = 0
}

func startOf(process syscall.Handle) (string, error) {
	var created, exited, kernel, user syscall.Filetime
	if err := syscall.GetProcessTimes(process, &created, &exited, &kernel, &user); err != nil {
		return "", err
	}
	return strconv.FormatInt(created.Nanoseconds(), 10), nil
}

// End ends those of members still there: the same number, started at the same time. Their job ended with the `mima` that
// started them, so as a rule nobody is left.
func End(members []Member) {
	for _, m := range members {
		process, err := syscall.OpenProcess(processTerminate|processQueryLimited|syscall.SYNCHRONIZE, false, uint32(m.Pid))
		if err != nil {
			continue
		}
		if start, err := startOf(process); err == nil && start == m.Start {
			_ = syscall.TerminateProcess(process, endedByMima)
			_, _ = syscall.WaitForSingleObject(process, endWaitMilli)
		}
		_ = syscall.CloseHandle(process)
	}
}
