//go:build windows

package main

import (
	"fmt"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	winCF_DIB       = 8
	winGMEMMoveable = 0x0002
)

var (
	modClipUser32   = windows.NewLazySystemDLL("user32.dll")
	modClipKernel32 = windows.NewLazySystemDLL("kernel32.dll")

	procOpenClipboard    = modClipUser32.NewProc("OpenClipboard")
	procCloseClipboard   = modClipUser32.NewProc("CloseClipboard")
	procEmptyClipboard   = modClipUser32.NewProc("EmptyClipboard")
	procSetClipboardData = modClipUser32.NewProc("SetClipboardData")

	procGlobalAlloc   = modClipKernel32.NewProc("GlobalAlloc")
	procGlobalLock    = modClipKernel32.NewProc("GlobalLock")
	procGlobalUnlock  = modClipKernel32.NewProc("GlobalUnlock")
	procGlobalFree    = modClipKernel32.NewProc("GlobalFree")
	procRtlMoveMemory = modClipKernel32.NewProc("RtlMoveMemory")
)

func clipboardImageSupported() bool { return true }

// writeCFDIBToClipboard は CF_DIB データを Windows クリップボードへ書き込む
func writeCFDIBToClipboard(dib []byte) error {
	if len(dib) == 0 {
		return fmt.Errorf("CF_DIB データが空です")
	}
	hMem, _, allocErr := procGlobalAlloc.Call(winGMEMMoveable, uintptr(len(dib)))
	if hMem == 0 {
		return fmt.Errorf("GlobalAlloc failed: %w", allocErr)
	}
	ptr, _, lockErr := procGlobalLock.Call(hMem)
	if ptr == 0 {
		procGlobalFree.Call(hMem)
		return fmt.Errorf("GlobalLock failed: %w", lockErr)
	}
	procRtlMoveMemory.Call(ptr, uintptr(unsafe.Pointer(&dib[0])), uintptr(len(dib)))
	procGlobalUnlock.Call(hMem)

	ok, _, openErr := procOpenClipboard.Call(0)
	if ok == 0 {
		procGlobalFree.Call(hMem)
		return fmt.Errorf("OpenClipboard failed: %w", openErr)
	}
	defer procCloseClipboard.Call()

	procEmptyClipboard.Call()
	r, _, setErr := procSetClipboardData.Call(winCF_DIB, hMem)
	if r == 0 {
		procGlobalFree.Call(hMem)
		if errno, ok := setErr.(syscall.Errno); ok && errno != 0 {
			return fmt.Errorf("SetClipboardData failed: %w", errno)
		}
		return fmt.Errorf("SetClipboardData failed")
	}
	// 成功後はクリップボードが hMem を所有するため GlobalFree しない
	return nil
}
