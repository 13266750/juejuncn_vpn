package engine

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// PROC_THREAD_ATTRIBUTE_JOB_LIST, Windows 10+. No fallback to creating a
// process outside the job, even momentarily.
const jobList = 0x0002000d

var isProcessInJob = windows.NewLazySystemDLL("kernel32.dll").NewProc("IsProcessInJob")

type winProcess struct {
	handle, job windows.Handle
	id          identity
	drain       sync.WaitGroup
}

func (p *winProcess) inspect() (identity, bool) {
	var member int32
	ok, _, _ := isProcessInJob.Call(uintptr(p.handle), uintptr(p.job), uintptr(unsafe.Pointer(&member)))
	if ok == 0 || member == 0 {
		return identity{}, false
	}
	pid, err := windows.GetProcessId(p.handle)
	if err != nil || pid == 0 {
		return identity{}, false
	}
	var created, end, kernel, user windows.Filetime
	if windows.GetProcessTimes(p.handle, &created, &end, &kernel, &user) != nil {
		return identity{}, false
	}
	var path [32768]uint16
	n := uint32(len(path))
	if windows.QueryFullProcessImageName(p.handle, 0, &path[0], &n) != nil {
		return identity{}, false
	}
	name := windows.UTF16ToString(path[:n])
	if !strings.EqualFold(name, p.id.image) {
		return identity{}, false
	}
	return identity{pid, uint64(created.HighDateTime)<<32 | uint64(created.LowDateTime), p.id.image}, true
}

// Captured while suspended, even for a command that exits before launch returns.
func (p *winProcess) initialIdentity() identity { return p.id }

func (p *winProcess) identity() (identity, bool) { return p.id, p.live() }

func (p *winProcess) live() bool {
	if p.job == 0 || p.id.pid == 0 {
		return false
	}
	id, ok := p.inspect()
	var code uint32
	return ok && id == p.id && windows.GetExitCodeProcess(p.handle, &code) == nil && code == 259
}

func (p *winProcess) interrupt() bool {
	// Only a process group created by this launcher can be addressed. A GUI
	// host without a shared console may fail here; never signal group zero.
	return p.live() && p.id.pid != 0 && windows.GenerateConsoleCtrlEvent(windows.CTRL_BREAK_EVENT, p.id.pid) == nil
}
func (p *winProcess) terminateJob() bool {
	return p.live() && windows.TerminateJobObject(p.job, 1) == nil
}
func (p *winProcess) close() {
	windows.CloseHandle(p.handle)
	if p.job != 0 {
		windows.CloseHandle(p.job)
	}
}

func (p *winProcess) wait() (uint32, bool) {
	status, err := windows.WaitForSingleObject(p.handle, windows.INFINITE)
	if err != nil || status != windows.WAIT_OBJECT_0 {
		return 0, false
	}
	var code uint32
	err = windows.GetExitCodeProcess(p.handle, &code)
	p.drain.Wait()
	return code, err == nil
}

func windowsEnvironment() ([]uint16, bool) {
	dir, err := windows.GetSystemWindowsDirectory()
	if err != nil || !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
		return nil, false
	}
	env, err := windows.UTF16FromString("SystemRoot=" + dir)
	if err != nil {
		return nil, false
	}
	win, err := windows.UTF16FromString("WINDIR=" + dir)
	return append(append(env, win...), 0), err == nil
}

func createManaged(cmd command, job windows.Handle, handles [3]windows.Handle) (windows.ProcessInformation, Code) {
	var pi windows.ProcessInformation
	app, err := windows.UTF16PtrFromString(cmd.path)
	if err != nil || !filepath.IsAbs(cmd.path) || filepath.Clean(cmd.path) != cmd.path {
		return pi, InvalidPlan
	}
	dir, err := windows.UTF16PtrFromString(filepath.Dir(cmd.path))
	if err != nil {
		return pi, InvalidPlan
	}
	line, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(append([]string{cmd.path}, cmd.args...)))
	if err != nil {
		return pi, InvalidPlan
	}
	env, ok := windowsEnvironment()
	if !ok {
		return pi, LaunchFailed
	}
	attrs, err := windows.NewProcThreadAttributeList(2)
	if err != nil {
		return pi, JobFailed
	}
	defer attrs.Delete()
	if attrs.Update(jobList, unsafe.Pointer(&job), unsafe.Sizeof(job)) != nil ||
		attrs.Update(windows.PROC_THREAD_ATTRIBUTE_HANDLE_LIST, unsafe.Pointer(&handles[0]), unsafe.Sizeof(handles)) != nil {
		return pi, JobFailed
	}
	var si windows.StartupInfoEx
	si.Cb = uint32(unsafe.Sizeof(si))
	si.Flags = windows.STARTF_USESTDHANDLES | windows.STARTF_USESHOWWINDOW
	si.ShowWindow = windows.SW_HIDE
	si.StdInput, si.StdOutput, si.StdErr = handles[0], handles[1], handles[2]
	si.ProcThreadAttributeList = attrs.List()
	flags := uint32(windows.EXTENDED_STARTUPINFO_PRESENT | windows.CREATE_SUSPENDED | windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_UNICODE_ENVIRONMENT)
	syscall.ForkLock.Lock()
	defer syscall.ForkLock.Unlock()
	for _, h := range handles {
		if windows.SetHandleInformation(h, windows.HANDLE_FLAG_INHERIT, windows.HANDLE_FLAG_INHERIT) != nil {
			return pi, LaunchFailed
		}
		defer windows.SetHandleInformation(h, windows.HANDLE_FLAG_INHERIT, 0)
	}
	err = windows.CreateProcess(app, line, nil, nil, true, flags, &env[0], dir, &si.StartupInfo, &pi)
	runtime.KeepAlive(handles)
	runtime.KeepAlive(job)
	if err != nil {
		return pi, JobFailed
	}
	return pi, OK
}

func (native) launch(ctx context.Context, cmd command) (process, Code) {
	if runtime.GOARCH != "amd64" {
		return nil, Unsupported
	}
	if ctx.Err() != nil {
		return nil, Canceled
	}
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, JobFailed
	}
	owned := false
	defer func() {
		if !owned {
			windows.CloseHandle(job)
		}
	}()
	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE | windows.JOB_OBJECT_LIMIT_ACTIVE_PROCESS
	limits.BasicLimitInformation.ActiveProcessLimit = 1
	if _, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		return nil, JobFailed
	}
	in, err := os.Open(os.DevNull)
	if err != nil {
		return nil, LaunchFailed
	}
	defer in.Close()
	out, wout, err := os.Pipe()
	if err != nil {
		return nil, LaunchFailed
	}
	defer wout.Close()
	defer func() {
		if !owned {
			out.Close()
		}
	}()
	stderr, werr, err := os.Pipe()
	if err != nil {
		return nil, LaunchFailed
	}
	defer werr.Close()
	defer func() {
		if !owned {
			stderr.Close()
		}
	}()
	handles := [3]windows.Handle{windows.Handle(in.Fd()), windows.Handle(wout.Fd()), windows.Handle(werr.Fd())}
	pi, code := createManaged(cmd, job, handles)
	if code != "" {
		return nil, code
	}
	defer windows.CloseHandle(pi.Thread)
	p := &winProcess{handle: pi.Process, job: job, id: identity{image: cmd.path}}
	id, ok := p.inspect()
	if !ok || id.pid != pi.ProcessId || id.created == 0 || cmd.beforeResume != nil && !cmd.beforeResume() {
		// No application code has run. Closing the private job reclaims
		// the suspended process. Confirm exit before admitting more work.
		windows.CloseHandle(job)
		owned = true
		out.Close()
		stderr.Close()
		status, waitErr := windows.WaitForSingleObject(pi.Process, 3000)
		if waitErr != nil || status != windows.WAIT_OBJECT_0 {
			// Retain a waitable handle and block all new launches. The
			// unknown identity forbids both CTRL_BREAK and forced shutdown.
			p.job = 0
			p.id = identity{}
			return p, OwnerUnknown
		}
		windows.CloseHandle(pi.Process)
		return nil, JobFailed
	}
	p.id = id
	owned = true
	for src, dst := range map[*os.File]io.Writer{out: cmd.stdout, stderr: cmd.stderr} {
		p.drain.Go(func() { defer src.Close(); _, _ = io.Copy(dst, src) })
	}
	if ctx.Err() != nil {
		return p, Canceled
	}
	if n, err := windows.ResumeThread(pi.Thread); err != nil || n != 1 {
		return p, LaunchFailed
	}
	return p, OK
}
