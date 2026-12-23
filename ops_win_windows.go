//go:build windows

package main

import (
	"encoding/binary"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"
)

var (
	s8Kernel32 = syscall.NewLazyDLL("kernel32.dll")
	s8User32   = syscall.NewLazyDLL("user32.dll")
	s8Shell32  = syscall.NewLazyDLL("shell32.dll")
	s8Ole32    = syscall.NewLazyDLL("ole32.dll")

	pGlobalAlloc       = s8Kernel32.NewProc("GlobalAlloc")
	pGlobalFree        = s8Kernel32.NewProc("GlobalFree")
	pGlobalLock        = s8Kernel32.NewProc("GlobalLock")
	pGlobalUnlock      = s8Kernel32.NewProc("GlobalUnlock")
	pGlobalSize        = s8Kernel32.NewProc("GlobalSize")
	pRtlMoveMemory     = s8Kernel32.NewProc("RtlMoveMemory")
	pCreateHardLinkW   = s8Kernel32.NewProc("CreateHardLinkW")
	pGetFileAttributes = s8Kernel32.NewProc("GetFileAttributesW")
	pSetFileAttributes = s8Kernel32.NewProc("SetFileAttributesW")

	pOpenClipboard              = s8User32.NewProc("OpenClipboard")
	pCloseClipboard             = s8User32.NewProc("CloseClipboard")
	pEmptyClipboard             = s8User32.NewProc("EmptyClipboard")
	pSetClipboardData           = s8User32.NewProc("SetClipboardData")
	pGetClipboardData           = s8User32.NewProc("GetClipboardData")
	pRegisterClipboardFormatW   = s8User32.NewProc("RegisterClipboardFormatW")
	pIsClipboardFormatAvailable = s8User32.NewProc("IsClipboardFormatAvailable")
	pSHObjectProperties         = s8Shell32.NewProc("SHObjectProperties")
	pS8CoInitializeEx           = s8Ole32.NewProc("CoInitializeEx")
	pS8CoUninitialize           = s8Ole32.NewProc("CoUninitialize")
	pS8CoCreateInstance         = s8Ole32.NewProc("CoCreateInstance")
)

const (
	cfHDROP         uint32  = 15
	gmemMoveable    uint32  = 0x0002
	gmemZeroInit    uint32  = 0x0040
	shopFilePath    uint32  = 0x00000002
	fileAttrHidden  uint32  = 0x00000002
	clsctxInprocSrv uintptr = 0x1
	coinitApartment uintptr = 0x2
)

var (
	clsidShellLink  = winGUID{0x00021401, 0x0000, 0x0000, [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}}
	iidIShellLinkW  = winGUID{0x000214F9, 0x0000, 0x0000, [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}}
	iidIPersistFile = winGUID{0x0000010B, 0x0000, 0x0000, [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}}
)

func allocGlobalBytes(data []byte) (uintptr, error) {
	hMem, _, err := pGlobalAlloc.Call(uintptr(gmemMoveable|gmemZeroInit), uintptr(len(data)))
	if hMem == 0 {
		return 0, fmt.Errorf("GlobalAlloc 失敗: %v", err)
	}
	ptr, _, lErr := pGlobalLock.Call(hMem)
	if ptr == 0 {
		pGlobalFree.Call(hMem)
		return 0, fmt.Errorf("GlobalLock 失敗: %v", lErr)
	}
	if len(data) > 0 {
		pRtlMoveMemory.Call(ptr, uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)))
	}
	pGlobalUnlock.Call(hMem)
	return hMem, nil
}

func preferredDropEffectFormat() uint32 {
	name, _ := syscall.UTF16PtrFromString("Preferred DropEffect")
	fmtID, _, _ := pRegisterClipboardFormatW.Call(uintptr(unsafe.Pointer(name)))
	return uint32(fmtID)
}

func winClipboardSetFiles(paths []string, cut bool) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	ok, _, err := pOpenClipboard.Call(0)
	if ok == 0 {
		return fmt.Errorf("OpenClipboard 失敗: %v", err)
	}
	defer pCloseClipboard.Call()
	pEmptyClipboard.Call()

	nativePaths := make([]string, 0, len(paths))
	for _, p := range paths {
		nativePaths = append(nativePaths, filepath.FromSlash(p))
	}
	hDropMem, err := allocGlobalBytes(encodeDropFilesCFHDROP(nativePaths))
	if err != nil {
		return err
	}
	res, _, sErr := pSetClipboardData.Call(uintptr(cfHDROP), hDropMem)
	if res == 0 {
		pGlobalFree.Call(hDropMem)
		return fmt.Errorf("SetClipboardData(CF_HDROP) 失敗: %v", sErr)
	}

	if fmtEff := preferredDropEffectFormat(); fmtEff != 0 {
		var effBuf [4]byte
		eff := winDropEffectCopy
		if cut {
			eff = winDropEffectMove
		}
		binary.LittleEndian.PutUint32(effBuf[:], eff)
		if hEffMem, eErr := allocGlobalBytes(effBuf[:]); eErr == nil {
			r2, _, _ := pSetClipboardData.Call(uintptr(fmtEff), hEffMem)
			if r2 == 0 {
				pGlobalFree.Call(hEffMem)
			}
		}
	}
	return nil
}

func winClipboardGetFiles() (paths []string, isCut bool, err error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	avail, _, _ := pIsClipboardFormatAvailable.Call(uintptr(cfHDROP))
	if avail == 0 {
		return nil, false, nil
	}
	ok, _, oErr := pOpenClipboard.Call(0)
	if ok == 0 {
		return nil, false, fmt.Errorf("OpenClipboard 失敗: %v", oErr)
	}
	defer pCloseClipboard.Call()

	hMem, _, gErr := pGetClipboardData.Call(uintptr(cfHDROP))
	if hMem == 0 {
		return nil, false, fmt.Errorf("GetClipboardData(CF_HDROP) 失敗: %v", gErr)
	}
	sz, _, _ := pGlobalSize.Call(hMem)
	ptr, _, lErr := pGlobalLock.Call(hMem)
	if ptr == 0 || sz == 0 {
		return nil, false, fmt.Errorf("GlobalLock 失敗: %v", lErr)
	}
	buf := make([]byte, int(sz))
	if sz > 0 {
		pRtlMoveMemory.Call(uintptr(unsafe.Pointer(&buf[0])), ptr, sz)
	}
	pGlobalUnlock.Call(hMem)

	paths, err = decodeDropFilesCFHDROP(buf)
	if err != nil {
		return nil, false, err
	}
	if fmtEff := preferredDropEffectFormat(); fmtEff != 0 {
		if hEff, _, _ := pGetClipboardData.Call(uintptr(fmtEff)); hEff != 0 {
			if eSz, _, _ := pGlobalSize.Call(hEff); eSz >= 4 {
				if ePtr, _, _ := pGlobalLock.Call(hEff); ePtr != 0 {
					var effBuf [4]byte
					pRtlMoveMemory.Call(uintptr(unsafe.Pointer(&effBuf[0])), ePtr, 4)
					eff := binary.LittleEndian.Uint32(effBuf[:])
					isCut = (eff & winDropEffectMove) != 0
					pGlobalUnlock.Call(hEff)
				}
			}
		}
	}
	return paths, isCut, nil
}

func winOpenPropertyDlg(path string) error {
	if err := pSHObjectProperties.Find(); err != nil {
		return fmt.Errorf("SHObjectProperties が利用できない: %w", err)
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	pS8CoInitializeEx.Call(0, coinitApartment)
	defer pS8CoUninitialize.Call()

	native := filepath.FromSlash(path)
	pUTF16, err := syscall.UTF16PtrFromString(native)
	if err != nil {
		return err
	}
	ok, _, callErr := pSHObjectProperties.Call(0, uintptr(shopFilePath), uintptr(unsafe.Pointer(pUTF16)), 0)
	if ok == 0 {
		return fmt.Errorf("SHObjectProperties 失敗 (%s): %v", native, callErr)
	}
	return nil
}

func winCreateShortcut(targetPath, lnkPath, workDir, desc string) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	hrInit, _, _ := pS8CoInitializeEx.Call(0, coinitApartment)
	// S_OK (0) or S_FALSE (1) both require matching CoUninitialize.
	if int32(hrInit) == 0 || int32(hrInit) == 1 {
		defer pS8CoUninitialize.Call()
	}

	var pShellLink *comObject
	hr, _, _ := pS8CoCreateInstance.Call(
		uintptr(unsafe.Pointer(&clsidShellLink)),
		0,
		clsctxInprocSrv,
		uintptr(unsafe.Pointer(&iidIShellLinkW)),
		uintptr(unsafe.Pointer(&pShellLink)),
	)
	if int32(hr) < 0 || pShellLink == nil {
		return fmt.Errorf("CoCreateInstance(IShellLinkW) 失敗: 0x%x", uint32(hr))
	}
	defer comRelease(pShellLink)

	targetU16, err := syscall.UTF16PtrFromString(filepath.FromSlash(targetPath))
	if err != nil {
		return err
	}
	// IShellLinkW::SetPath = vtable[20]
	hr = vtblCall(pShellLink, 20, uintptr(unsafe.Pointer(targetU16)))
	if int32(hr) < 0 {
		return fmt.Errorf("IShellLinkW.SetPath 失敗: 0x%x", uint32(hr))
	}
	if strings.TrimSpace(workDir) != "" {
		if dirU16, dErr := syscall.UTF16PtrFromString(filepath.FromSlash(workDir)); dErr == nil {
			// IShellLinkW::SetWorkingDirectory = vtable[9]
			_ = vtblCall(pShellLink, 9, uintptr(unsafe.Pointer(dirU16)))
		}
	}
	if strings.TrimSpace(desc) != "" {
		if descU16, sErr := syscall.UTF16PtrFromString(desc); sErr == nil {
			// IShellLinkW::SetDescription = vtable[7]
			_ = vtblCall(pShellLink, 7, uintptr(unsafe.Pointer(descU16)))
		}
	}

	pPersist := comQueryInterface(pShellLink, &iidIPersistFile)
	if pPersist == nil {
		return fmt.Errorf("QueryInterface(IPersistFile) 失敗")
	}
	defer comRelease(pPersist)

	lnkU16, err := syscall.UTF16PtrFromString(filepath.FromSlash(lnkPath))
	if err != nil {
		return err
	}
	// IPersistFile::Save = vtable[6]
	hr = vtblCall(pPersist, 6, uintptr(unsafe.Pointer(lnkU16)), 1)
	if int32(hr) < 0 {
		return fmt.Errorf("IPersistFile.Save 失敗: 0x%x", uint32(hr))
	}
	return nil
}

func winCreateHardLink(newLinkPath, existingFilePath string) error {
	newU16, err := syscall.UTF16PtrFromString(filepath.FromSlash(newLinkPath))
	if err != nil {
		return err
	}
	existU16, err := syscall.UTF16PtrFromString(filepath.FromSlash(existingFilePath))
	if err != nil {
		return err
	}
	ok, _, callErr := pCreateHardLinkW.Call(
		uintptr(unsafe.Pointer(newU16)),
		uintptr(unsafe.Pointer(existU16)),
		0,
	)
	if ok == 0 {
		return fmt.Errorf("CreateHardLinkW 失敗: %v", callErr)
	}
	return nil
}

func markFileHiddenIfWindows(nativePath string) {
	u16, err := syscall.UTF16PtrFromString(nativePath)
	if err != nil {
		return
	}
	attr, _, _ := pGetFileAttributes.Call(uintptr(unsafe.Pointer(u16)))
	if uint32(attr) == 0xFFFFFFFF {
		return
	}
	_, _, _ = pSetFileAttributes.Call(uintptr(unsafe.Pointer(u16)), uintptr(uint32(attr)|fileAttrHidden))
}

func readTextFromClipboard() (string, error) {
	const cfUnicodeText uint32 = 13
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	avail, _, _ := pIsClipboardFormatAvailable.Call(uintptr(cfUnicodeText))
	if avail == 0 {
		return "", nil
	}
	ok, _, err := pOpenClipboard.Call(0)
	if ok == 0 {
		return "", err
	}
	defer pCloseClipboard.Call()
	hMem, _, gErr := pGetClipboardData.Call(uintptr(cfUnicodeText))
	if hMem == 0 {
		return "", gErr
	}
	sz, _, _ := pGlobalSize.Call(hMem)
	ptr, _, lErr := pGlobalLock.Call(hMem)
	if ptr == 0 || sz < 2 {
		return "", lErr
	}
	defer pGlobalUnlock.Call(hMem)
	nChars := int(sz) / 2
	u16 := make([]uint16, nChars)
	if nChars > 0 {
		pRtlMoveMemory.Call(uintptr(unsafe.Pointer(&u16[0])), ptr, uintptr(nChars*2))
	}
	for i, c := range u16 {
		if c == 0 {
			u16 = u16[:i]
			break
		}
	}
	return syscall.UTF16ToString(u16), nil
}
