//go:build windows

package main

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"syscall"
	"unicode/utf16"
	"unsafe"
)

var (
	shell32DLL         = syscall.NewLazyDLL("shell32.dll")
	procSHFileOpW      = shell32DLL.NewProc("SHFileOperationW")
	procSHEmptyRecycle = shell32DLL.NewProc("SHEmptyRecycleBinW")
)

const (
	foDelete          = 0x0003
	fofSilent         = 0x0004
	fofNoConfirmation = 0x0010
	fofAllowUndo      = 0x0040
	fofNoErrorUI      = 0x0400

	sherbNoConfirmation = 0x00000001
	sherbNoProgressUI   = 0x00000002
	sherbNoSound        = 0x00000004
)

type shFileOpStructW struct {
	hwnd                  uintptr
	wFunc                 uint32
	pFrom                 *uint16
	pTo                   *uint16
	fFlags                uint16
	fAnyOperationsAborted int32
	hNameMappings         uintptr
	lpszProgressTitle     *uint16
}

// moveToTrash は Windows のごみ箱へ削除する (SHFileOperationW による FOF_ALLOWUNDO)。
func moveToTrash(paths []string) error {
	if len(paths) == 0 {
		return nil
	}
	var buf []uint16
	for _, p := range paths {
		np := filepath.Clean(filepath.FromSlash(p))
		buf = append(buf, utf16.Encode([]rune(np))...)
		buf = append(buf, 0)
	}
	buf = append(buf, 0) // ダブル NUL 終端

	op := shFileOpStructW{
		wFunc:  foDelete,
		pFrom:  &buf[0],
		fFlags: fofAllowUndo | fofNoConfirmation | fofSilent | fofNoErrorUI,
	}
	r, _, err := procSHFileOpW.Call(uintptr(unsafe.Pointer(&op)))
	if r != 0 {
		return fmt.Errorf("ごみ箱へ移動できない (code=0x%x): %v", r, err)
	}
	if op.fAnyOperationsAborted != 0 {
		return fmt.Errorf("ごみ箱への移動が中断された")
	}
	return nil
}

func openTrashFolder() error {
	cmd := exec.Command("explorer.exe", "shell:RecycleBinFolder")
	detachGUI(cmd)
	return cmd.Start()
}

// emptyTrash は Windows のごみ箱を空にする (事前確認ダイアログ済みのため SHERB_* フラグを指定)。
func emptyTrash() error {
	r, _, err := procSHEmptyRecycle.Call(0, 0, sherbNoConfirmation|sherbNoProgressUI|sherbNoSound)
	// 0 = S_OK, 0x8000FFFF (E_UNEXPECTED) = Windows でごみ箱が既に空のときに返ることがある
	if r == 0 || uint32(r) == 0x8000FFFF {
		return nil
	}
	return fmt.Errorf("ごみ箱を空にできない (code=0x%x): %v", r, err)
}
