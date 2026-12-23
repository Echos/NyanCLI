//go:build windows

package main

import (
	"os/exec"
	"syscall"
	"unicode/utf8"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/text/encoding/japanese"
)

type platformManagedProc struct {
	job windows.Handle
}

// detachConsole は子プロセスをこの端末のコンソールから切り離す (CREATE_NO_WINDOW)。
// Git Bash (MSYS) のプログラムはコンソールのモードを書き換えることがあり、
// 同じコンソールに付いたままだと TUI のキー入力が乱れるため
func detachConsole(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= 0x08000000
	cmd.SysProcAttr.HideWindow = true
}

// detachGUI は OS のアプリを起動するコマンド用。HideWindow (SW_HIDE) を付けると、
// 起動したアプリの窓まで隠れることがあるため、コンソールの切り離しだけにする
func detachGUI(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= 0x08000000
}

// newConsoleWindow は端末で動くプログラム (nvim など) を新しいコンソールの窓で開く (GUI 版用。CREATE_NEW_CONSOLE)
func newConsoleWindow(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_NEW_CONSOLE
}

// rawCmdLine はコマンドラインを自分で組んだ文字列に置き換える。
// explorer の /select,"パス" は、Go の自動の引用 ("/select,パス" 全体を囲む) では読まれないため
func rawCmdLine(cmd *exec.Cmd, line string) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CmdLine = line
}

func preparePlatformManagedCmd(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	// CREATE_NEW_PROCESS_GROUP helps avoid child inheriting parent Ctrl+C console state quirks.
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_NEW_PROCESS_GROUP
}

func createKillOnCloseJob(pid int) windows.Handle {
	if pid <= 0 {
		return 0
	}
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0
	}
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	_, err = windows.SetInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	)
	if err != nil {
		_ = windows.CloseHandle(job)
		return 0
	}
	proc, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		_ = windows.CloseHandle(job)
		return 0
	}
	defer windows.CloseHandle(proc)
	if err := windows.AssignProcessToJobObject(job, proc); err != nil {
		_ = windows.CloseHandle(job)
		return 0
	}
	return job
}

func terminatePIDTreeWindows(rootPID int) {
	if rootPID <= 0 {
		return
	}
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	childrenByParent := map[uint32][]uint32{}
	if err == nil {
		defer windows.CloseHandle(snap)
		var pe windows.ProcessEntry32
		pe.Size = uint32(unsafe.Sizeof(pe))
		if windows.Process32First(snap, &pe) == nil {
			for {
				childrenByParent[pe.ParentProcessID] = append(childrenByParent[pe.ParentProcessID], pe.ProcessID)
				if windows.Process32Next(snap, &pe) != nil {
					break
				}
			}
		}
	}
	var walk func(pid uint32)
	seen := map[uint32]bool{}
	walk = func(pid uint32) {
		if pid == 0 || seen[pid] {
			return
		}
		seen[pid] = true
		for _, ch := range childrenByParent[pid] {
			walk(ch)
		}
		if h, oerr := windows.OpenProcess(windows.PROCESS_TERMINATE, false, pid); oerr == nil {
			_ = windows.TerminateProcess(h, 0xC000013A)
			_ = windows.CloseHandle(h)
		}
	}
	walk(uint32(rootPID))
}

func (mp *managedProc) attachPlatformLocked() {
	if mp.pid <= 0 || mp.plat.job != 0 {
		return
	}
	mp.plat.job = createKillOnCloseJob(mp.pid)
}

func (mp *managedProc) killPlatformLocked(pid int) {
	if mp.plat.job != 0 {
		_ = windows.TerminateJobObject(mp.plat.job, 0xC000013A)
		return
	}
	if pid > 0 {
		terminatePIDTreeWindows(pid)
	}
}

func (mp *managedProc) cleanupPlatformLocked() {
	if mp.plat.job != 0 {
		_ = windows.CloseHandle(mp.plat.job)
		mp.plat.job = 0
	}
}

// toUTF8 は子プロセスの出力を UTF-8 にする。UTF-8 で出すコマンドが多いが、
// Windows のコマンドのエラー文などは cp932 (Shift_JIS) で来ることがあるため、UTF-8 でなければ cp932 として読む
func toUTF8(b []byte) string {
	if utf8.Valid(b) {
		return string(b)
	}
	if s, err := japanese.ShiftJIS.NewDecoder().Bytes(b); err == nil {
		return string(s)
	}
	return string(b)
}
