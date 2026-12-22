//go:build windows

package windows

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"syscall"
	"unsafe"

	"github.com/nao1215/kago/internal/driver"
	"github.com/nao1215/kago/internal/process"
	win "golang.org/x/sys/windows"
)

// job owns the application's processes: the launched process joins it
// before its first instruction runs, every process it starts joins it too
// and cannot leave, and closing the job ends them all, also when kago itself
// ends. A process started through the shell, COM or a service is outside
// it, and kago neither waits for nor ends it.
type job struct {
	handle win.Handle
}

func newJob() (*job, error) {
	j, err := createJob()
	if err != nil {
		return nil, err
	}
	var limits win.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limits.BasicLimitInformation.LimitFlags = win.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	// #nosec G103 G115 -- SetInformationJobObject reads the structure it is given; its size is a small constant.
	if _, err := win.SetInformationJobObject(j.handle, win.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		return nil, errors.Join(fmt.Errorf("SetInformationJobObject: %w", err), j.close())
	}
	return j, nil
}

// createJob is a job whose processes outlive it: closing it ends nothing.
func createJob() (*job, error) {
	h, err := win.CreateJobObject(nil, nil)
	if err != nil {
		return nil, fmt.Errorf("CreateJobObject: %w", err)
	}
	return &job{handle: h}, nil
}

// owned starts a child suspended, puts it into the job and resumes it, so
// no process it starts escapes. Stopping ends every process of the job at
// once; Windows has no request a GUI application handles between a close
// request and termination.
func (j *job) owned() process.Options {
	return process.Options{
		Attributes: &syscall.SysProcAttr{CreationFlags: win.CREATE_SUSPENDED},
		Started:    j.adopt,
		Stop:       func(int, bool) error { return j.terminate() },
		Alive:      func(int) bool { return j.alive() },
	}
}

// adopt puts the suspended process pid into the job and resumes its threads.
func (j *job) adopt(pid int) (err error) {
	// #nosec G115 -- Process IDs are positive 32-bit values.
	h, err := win.OpenProcess(win.PROCESS_SET_QUOTA|win.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		return fmt.Errorf("OpenProcess %d: %w", pid, err)
	}
	defer func() { err = errors.Join(err, win.CloseHandle(h)) }()
	if err := win.AssignProcessToJobObject(j.handle, h); err != nil {
		return fmt.Errorf("AssignProcessToJobObject: %w", err)
	}
	// #nosec G115 -- Process IDs are positive 32-bit values.
	return resumeThreads(uint32(pid))
}

// resumeThreads resumes every thread of the process pid; a process created
// suspended has one.
func resumeThreads(pid uint32) (err error) {
	snapshot, err := win.CreateToolhelp32Snapshot(win.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return fmt.Errorf("CreateToolhelp32Snapshot: %w", err)
	}
	defer func() { err = errors.Join(err, win.CloseHandle(snapshot)) }()
	entry := win.ThreadEntry32{Size: uint32(unsafe.Sizeof(win.ThreadEntry32{}))}
	resumed := 0
	for err = win.Thread32First(snapshot, &entry); err == nil; err = win.Thread32Next(snapshot, &entry) {
		if entry.OwnerProcessID != pid {
			continue
		}
		thread, err := win.OpenThread(win.THREAD_SUSPEND_RESUME, false, entry.ThreadID)
		if err != nil {
			return fmt.Errorf("OpenThread %d: %w", entry.ThreadID, err)
		}
		_, err = win.ResumeThread(thread)
		err = errors.Join(err, win.CloseHandle(thread))
		if err != nil {
			return fmt.Errorf("ResumeThread: %w", err)
		}
		resumed++
	}
	if resumed == 0 {
		return fmt.Errorf("process %d has no thread to resume", pid)
	}
	return nil
}

// processListSize bounds the process IDs one query returns.
const processListSize = 1024

// processIDs is JOBOBJECT_BASIC_PROCESS_ID_LIST with room for processListSize IDs.
type processIDs struct {
	assigned, listed uint32
	ids              [processListSize]uintptr
}

// processes returns the IDs of the job's running processes.
func (j *job) processes() ([]uint32, error) {
	list := new(processIDs)
	// #nosec G103 G115 -- QueryInformationJobObject fills the list it is given; its size is a constant.
	err := win.QueryInformationJobObject(j.handle, win.JobObjectBasicProcessIdList, uintptr(unsafe.Pointer(list)), uint32(unsafe.Sizeof(*list)), nil)
	if err != nil && !errors.Is(err, win.ERROR_MORE_DATA) {
		return nil, fmt.Errorf("QueryInformationJobObject: %w", err)
	}
	ids := make([]uint32, 0, list.listed)
	for _, id := range list.ids[:min(list.listed, processListSize)] {
		// #nosec G115 -- The list holds 32-bit process IDs widened to ULONG_PTR.
		ids = append(ids, uint32(id))
	}
	return ids, nil
}

// alive reports whether a process of the job still runs; a failed query
// counts as running, so a wait does not end early.
func (j *job) alive() bool {
	ids, err := j.processes()
	return err != nil || len(ids) > 0
}

// terminate ends every process of the job.
func (j *job) terminate() error {
	if err := win.TerminateJobObject(j.handle, terminatedCode); err != nil {
		return fmt.Errorf("TerminateJobObject: %w", err)
	}
	return nil
}

// terminatedCode is the exit code of a process kago ended.
const terminatedCode = 1

func (j *job) close() error { return win.CloseHandle(j.handle) }

// memory sums the working sets of the job's processes, in bytes. Shared
// pages count once per process, as the Linux drivers' RSS does. A process
// that ends while it is read is skipped.
func (j *job) memory(ctx context.Context) (uint64, error) {
	ids, err := j.processes()
	if err != nil {
		return 0, err
	}
	if len(ids) == 0 {
		return 0, driver.ErrExited
	}
	var total uint64
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		set, err := workingSet(id)
		if err != nil {
			continue
		}
		total += set
	}
	return total, nil
}

func workingSet(pid uint32) (set uint64, err error) {
	h, err := win.OpenProcess(win.PROCESS_QUERY_LIMITED_INFORMATION|win.PROCESS_VM_READ, false, pid)
	if err != nil {
		return 0, err
	}
	defer func() { err = errors.Join(err, win.CloseHandle(h)) }()
	counters := memoryCounters{cb: uint32(unsafe.Sizeof(memoryCounters{}))}
	// #nosec G103 -- K32GetProcessMemoryInfo fills the counters it is given.
	if err := check(procK32GetProcessMemoryInfo, uintptr(h), uintptr(unsafe.Pointer(&counters)), uintptr(counters.cb)); err != nil {
		return 0, err
	}
	return uint64(counters.workingSet), nil
}

// inJob reports whether pid is one of ids.
func inJob(ids []uint32, pid uint32) bool { return pid != 0 && slices.Contains(ids, pid) }
