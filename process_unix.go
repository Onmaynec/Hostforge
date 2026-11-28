//go:build linux || darwin

package main

import (
	"os"
	"os/exec"
	"syscall"
)

type processTree struct {
	pid int
}

func prepareProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func attachProcess(cmd *exec.Cmd) (processTree, error) {
	return processTree{pid: cmd.Process.Pid}, nil
}

func (t processTree) label() string {
	return "группа процессов"
}

func (t processTree) kill(p *os.Process) error {
	if err := p.Signal(syscall.Signal(0)); err != nil {
		return err
	}
	return syscall.Kill(-t.pid, syscall.SIGKILL)
}

func (t processTree) close() {}
