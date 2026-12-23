//go:build !windows

package main

import (
	"os/exec"
	"strings"
	"syscall"
)

type platformManagedProc struct{}

func detachConsole(cmd *exec.Cmd) {}

// detachGUI は、OS のアプリを起動するコマンド用 (端末と切り離す)
func detachGUI(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setsid = true
}

// rawCmdLine は Windows だけで使う (引数の引用符を自分で組むとき)
func rawCmdLine(cmd *exec.Cmd, line string) {}

// newConsoleWindow は Windows の GUI 版用 (ほかの OS では何もしない)
func newConsoleWindow(cmd *exec.Cmd) {}

func toUTF8(b []byte) string { return strings.ToValidUTF8(string(b), "?") }

func preparePlatformManagedCmd(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
	applyPdeathsig(cmd.SysProcAttr)
}

func (mp *managedProc) attachPlatformLocked() {}

func (mp *managedProc) killPlatformLocked(pid int) {
	if pid <= 0 {
		return
	}
	_ = syscall.Kill(-pid, syscall.SIGKILL)
	_ = syscall.Kill(pid, syscall.SIGKILL)
}

func (mp *managedProc) cleanupPlatformLocked() {}
