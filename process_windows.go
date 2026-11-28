package main

import (
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"unsafe"
)

var (
	kernel = syscall.NewLazyDLL("kernel32.dll")
	createJob = kernel.NewProc("CreateJobObjectW")
	setJob = kernel.NewProc("SetInformationJobObject")
	assignJob = kernel.NewProc("AssignProcessToJobObject")
	terminateJob = kernel.NewProc("TerminateJobObject")
)

type jobBasicLimits struct {
	ProcessTime int64
	JobTime int64
	Flags uint32
	MinWorkingSet uintptr
	MaxWorkingSet uintptr
	ActiveProcessLimit uint32
	Affinity uintptr
	PriorityClass uint32
	SchedulingClass uint32
}

type jobExtendedLimits struct {
	Basic jobBasicLimits
	IO [6]uint64
	ProcessMemory uintptr
	JobMemory uintptr
	PeakProcessMemory uintptr
	PeakJobMemory uintptr
}

type processTree struct {
	handle syscall.Handle
}

func prepareProcess(cmd *exec.Cmd) {}

func attachProcess(cmd *exec.Cmd) (processTree, error) {
	h, _, err := createJob.Call(0, 0)
	if h == 0 {
		return processTree{}, fmt.Errorf("Не удалось создать Job Object: %w", err)
	}
	tree := processTree{handle: syscall.Handle(h)}
	info := jobExtendedLimits{}
	info.Basic.Flags = 0x2000
	n, _, err := setJob.Call(h, 9, uintptr(unsafe.Pointer(&info)), unsafe.Sizeof(info))
	if n == 0 {
		tree.close()
		return processTree{}, fmt.Errorf("Не удалось настроить Job Object: %w", err)
	}
	p, err := syscall.OpenProcess(0x0100|0x0001, false, uint32(cmd.Process.Pid))
	if err != nil {
		tree.close()
		return processTree{}, err
	}
	defer syscall.CloseHandle(p)
	n, _, err = assignJob.Call(h, uintptr(p))
	if n == 0 {
		tree.close()
		return processTree{}, fmt.Errorf("Не удалось привязать процесс к Job Object: %w", err)
	}
	return tree, nil
}

func (t processTree) label() string {
	if t.handle == 0 {
		return "основной процесс"
	}
	return "Job Object Windows"
}

func (t processTree) kill(p *os.Process) error {
	if t.handle == 0 {
		return p.Kill()
	}
	n, _, err := terminateJob.Call(uintptr(t.handle), 1)
	if n == 0 {
		return err
	}
	return nil
}

func (t processTree) close() {
	if t.handle != 0 {
		syscall.CloseHandle(t.handle)
	}
}
