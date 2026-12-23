//go:build windows

package main

import (
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

type winGUID struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

type winPoint struct {
	X int32
	Y int32
}

type winRect struct {
	Left   int32
	Top    int32
	Right  int32
	Bottom int32
}

type winWndClassExW struct {
	cbSize        uint32
	style         uint32
	lpfnWndProc   uintptr
	cbClsExtra    int32
	cbWndExtra    int32
	hInstance     uintptr
	hIcon         uintptr
	hCursor       uintptr
	hbrBackground uintptr
	lpszMenuName  *uint16
	lpszClassName *uint16
	hIconSm       uintptr
}

type cmInvokeCommandInfoEx struct {
	cbSize       uint32
	fMask        uint32
	hwnd         uintptr
	lpVerb       uintptr
	lpParameters uintptr
	lpDirectory  uintptr
	nShow        int32
	dwHotKey     uint32
	hIcon        uintptr
	lpTitle      uintptr
	lpVerbW      uintptr
	lpParamsW    uintptr
	lpDirW       uintptr
	lpTitleW     uintptr
	ptInvoke     winPoint
}

var (
	iidIShellFolder  = winGUID{0x000214E6, 0x0000, 0x0000, [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}}
	iidIContextMenu  = winGUID{0x000214E4, 0x0000, 0x0000, [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}}
	iidIContextMenu2 = winGUID{0x000214F4, 0x0000, 0x0000, [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}}
	iidIContextMenu3 = winGUID{0xBCFCE0A0, 0xEC17, 0x11D0, [8]byte{0x8D, 0x10, 0x00, 0xA0, 0xC9, 0x0F, 0x27, 0x19}}

	modShell32  = windows.NewLazySystemDLL("shell32.dll")
	modOle32    = windows.NewLazySystemDLL("ole32.dll")
	modUser32   = windows.NewLazySystemDLL("user32.dll")
	modKernel32 = windows.NewLazySystemDLL("kernel32.dll")

	procSHParseDisplayName = modShell32.NewProc("SHParseDisplayName")
	procSHBindToParent     = modShell32.NewProc("SHBindToParent")
	procILFindLastID       = modShell32.NewProc("ILFindLastID")

	procOleInitialize     = modOle32.NewProc("OleInitialize")
	procOleUninitialize   = modOle32.NewProc("OleUninitialize")
	procOleFlushClipboard = modOle32.NewProc("OleFlushClipboard")
	procCoInitializeEx    = modOle32.NewProc("CoInitializeEx")
	procCoUninitialize    = modOle32.NewProc("CoUninitialize")
	procCoTaskMemFree     = modOle32.NewProc("CoTaskMemFree")

	procGetForegroundWindow = modUser32.NewProc("GetForegroundWindow")
	procGetWindowRect       = modUser32.NewProc("GetWindowRect")
	procIsWindowVisible     = modUser32.NewProc("IsWindowVisible")
	procGetCursorPos        = modUser32.NewProc("GetCursorPos")
	procSetForegroundWindow = modUser32.NewProc("SetForegroundWindow")
	procRegisterClassExW    = modUser32.NewProc("RegisterClassExW")
	procCreateWindowExW     = modUser32.NewProc("CreateWindowExW")
	procDestroyWindow       = modUser32.NewProc("DestroyWindow")
	procDefWindowProcW      = modUser32.NewProc("DefWindowProcW")
	procPostMessageW        = modUser32.NewProc("PostMessageW")
	procCreatePopupMenu     = modUser32.NewProc("CreatePopupMenu")
	procDestroyMenu         = modUser32.NewProc("DestroyMenu")
	procTrackPopupMenuEx    = modUser32.NewProc("TrackPopupMenuEx")
	procGetMenuItemCount    = modUser32.NewProc("GetMenuItemCount")

	procGetConsoleWindow = modKernel32.NewProc("GetConsoleWindow")
	procGetModuleHandleW = modKernel32.NewProc("GetModuleHandleW")
)

const (
	cmfNormal        = 0x00000000
	cmfExplore       = 0x00000004
	tpmLeftAlign     = 0x0000
	tpmTopAlign      = 0x0000
	tpmRightButton   = 0x0002
	tpmReturnCmd     = 0x0100
	cmicMaskUnicode  = 0x00004000
	cmicMaskPtInvoke = 0x20000000
	swShowNormal     = 1
	gcsVerbW         = 0x4

	wmNull          = 0x0000
	wmInitMenuPopup = 0x0117
	wmDrawItem      = 0x002B
	wmMeasureItem   = 0x002C
	wmMenuChar      = 0x0120

	wsPopup        = 0x80000000
	wsExToolWindow = 0x00000080

	coinitApartmentThreaded = 0x2
	comSOK                  = 0x00000000
	comSFalse               = 0x00000001
	rpcEChangedMode         = 0x80010106
)

var (
	winCtxMu        sync.Mutex
	activeICM2      *comObject
	activeICM3      *comObject
	winClassOnce    sync.Once
	winClassErr     error
	winClassNamePtr *uint16
)

type comObject struct {
	vtbl *[32]uintptr
}

func vtblCall(obj *comObject, index int, args ...uintptr) uintptr {
	fn := obj.vtbl[index]
	all := make([]uintptr, 1+len(args))
	all[0] = uintptr(unsafe.Pointer(obj))
	copy(all[1:], args)
	r1, _, _ := syscall.SyscallN(fn, all...)
	return r1
}

func comQueryInterface(obj *comObject, iid *winGUID) *comObject {
	var out *comObject
	hr := vtblCall(obj, 0, uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&out)))
	if int32(hr) < 0 {
		return nil
	}
	return out
}

func comRelease(obj *comObject) {
	if obj != nil {
		vtblCall(obj, 2)
	}
}

// winGroupSameParent は複数項目が同じ親ディレクトリ内にあるか検証する (Explorer COM 複数選択の制約)。
func winGroupSameParent(paths []string) (parent string, ok bool) {
	if len(paths) == 0 {
		return "", false
	}
	p0 := filepath.Dir(filepath.FromSlash(paths[0]))
	for _, p := range paths[1:] {
		pi := filepath.Dir(filepath.FromSlash(p))
		if !strings.EqualFold(p0, pi) {
			return filepath.ToSlash(p0), false
		}
	}
	return filepath.ToSlash(p0), true
}

// calcPopupScreenPos は端末ウィンドウの矩形と現在のマウス位置から、
// コンテキストメニューを確実に画面内かつ端末上に表示する座標を決める。
func calcPopupScreenPos(termRect winRect, hasTerm bool, cursor winPoint, hasCursor bool) winPoint {
	w := termRect.Right - termRect.Left
	h := termRect.Bottom - termRect.Top
	validTerm := hasTerm && w > 20 && h > 20
	if validTerm {
		if hasCursor && cursor.X >= termRect.Left && cursor.X <= termRect.Right &&
			cursor.Y >= termRect.Top && cursor.Y <= termRect.Bottom {
			return cursor
		}
		return winPoint{
			X: termRect.Left + w/3,
			Y: termRect.Top + h/2,
		}
	}
	if hasCursor {
		return cursor
	}
	return winPoint{X: 200, Y: 200}
}

func winMenuWndProc(hwnd, msg, wParam, lParam uintptr) uintptr {
	switch uint32(msg) {
	case wmInitMenuPopup, wmDrawItem, wmMeasureItem, wmMenuChar:
		if activeICM3 != nil {
			var lres uintptr
			hr := vtblCall(activeICM3, 7, msg, wParam, lParam, uintptr(unsafe.Pointer(&lres)))
			if int32(hr) >= 0 {
				if uint32(msg) == wmMenuChar {
					return lres
				}
				return 1
			}
		} else if activeICM2 != nil {
			hr := vtblCall(activeICM2, 6, msg, wParam, lParam)
			if int32(hr) >= 0 {
				return 0
			}
		}
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, msg, wParam, lParam)
	return r
}

func ensureWinCtxMenuClass() (*uint16, error) {
	winClassOnce.Do(func() {
		name, err := windows.UTF16PtrFromString("ctFilesShellCtxMenuWnd")
		if err != nil {
			winClassErr = err
			return
		}
		hInst, _, _ := procGetModuleHandleW.Call(0)
		cb := syscall.NewCallback(winMenuWndProc)
		wc := winWndClassExW{
			cbSize:        uint32(unsafe.Sizeof(winWndClassExW{})),
			lpfnWndProc:   cb,
			hInstance:     hInst,
			lpszClassName: name,
		}
		atom, _, callErr := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
		if atom == 0 {
			winClassErr = fmt.Errorf("RegisterClassExW failed: %v", callErr)
			return
		}
		winClassNamePtr = name
	})
	return winClassNamePtr, winClassErr
}

type winCtxMenuHandle struct {
	hMenu        uintptr
	icm          *comObject
	icm2         *comObject
	icm3         *comObject
	parentDir    string
	itemCount    int
	comCleanUp   bool
	oleCleanUp   bool
	threadLocked bool
}

// classifyCoInitHR は CoInitializeEx の戻り値 HRESULT を解釈する。
// S_OK (0) / S_FALSE (1) は同一スレッドでの CoUninitialize が必要。
// RPC_E_CHANGED_MODE (0x80010106) は別モード (MTA 等) で初期化済みのためエラーにせず CoUninitialize を呼ばない。
func classifyCoInitHR(hr uintptr) (needUninit bool, changedMode bool, err error) {
	u := uint32(hr)
	switch u {
	case comSOK, comSFalse:
		return true, false, nil
	case rpcEChangedMode:
		return false, true, nil
	default:
		if int32(u) < 0 {
			return false, false, fmt.Errorf("CoInitializeEx failed: 0x%x", u)
		}
		return true, false, nil
	}
}

func (h *winCtxMenuHandle) close() {
	if h.hMenu != 0 {
		procDestroyMenu.Call(h.hMenu)
		h.hMenu = 0
	}
	comRelease(h.icm3)
	comRelease(h.icm2)
	comRelease(h.icm)
	h.icm, h.icm2, h.icm3 = nil, nil, nil
	if h.oleCleanUp {
		procOleUninitialize.Call()
		h.oleCleanUp = false
	}
	if h.comCleanUp {
		procCoUninitialize.Call()
		h.comCleanUp = false
	}
	if h.threadLocked {
		h.threadLocked = false
		runtime.UnlockOSThread()
	}
}

// buildWinIContextMenu はローカルファイル群に対する IContextMenu と HMENU を構築する。
// TrackPopupMenuEx の直前まで準備を行うため、ヘッドレステストでも COM 呼び出しまで検証できる。
// Go のゴルーチンは別 OS スレッドへ移動しうるため、close() まで同一 OS スレッドに固定する。
func buildWinIContextMenu(paths []string, ownerHwnd uintptr) (*winCtxMenuHandle, error) {
	parentDir, same := winGroupSameParent(paths)
	if !same {
		return nil, fmt.Errorf("異なるフォルダの複数選択には Windows シェルメニューをまとめて開けません")
	}

	runtime.LockOSThread()
	hrCo, _, _ := procCoInitializeEx.Call(0, coinitApartmentThreaded)
	comClean, changedMode, coErr := classifyCoInitHR(hrCo)
	if coErr != nil {
		runtime.UnlockOSThread()
		return nil, coErr
	}
	oleClean := false
	if !changedMode {
		hrOle, _, _ := procOleInitialize.Call(0)
		oleClean = hrOle == comSOK || hrOle == comSFalse
	}

	handle := &winCtxMenuHandle{
		parentDir:    filepath.FromSlash(parentDir),
		comCleanUp:   comClean,
		oleCleanUp:   oleClean,
		threadLocked: true,
	}

	var fullPIDLs []uintptr
	freePIDLs := func() {
		for _, p := range fullPIDLs {
			if p != 0 {
				procCoTaskMemFree.Call(p)
			}
		}
	}
	defer freePIDLs()

	for _, p := range paths {
		osPath := filepath.FromSlash(p)
		ptr, err := windows.UTF16PtrFromString(osPath)
		if err != nil {
			handle.close()
			return nil, err
		}
		var pidl uintptr
		hr, _, _ := procSHParseDisplayName.Call(
			uintptr(unsafe.Pointer(ptr)),
			0,
			uintptr(unsafe.Pointer(&pidl)),
			0,
			0,
		)
		if int32(hr) < 0 || pidl == 0 {
			handle.close()
			return nil, fmt.Errorf("SHParseDisplayName(%s) failed: 0x%x", osPath, uint32(hr))
		}
		fullPIDLs = append(fullPIDLs, pidl)
	}

	var psf *comObject
	var firstChild uintptr
	hr, _, _ := procSHBindToParent.Call(
		fullPIDLs[0],
		uintptr(unsafe.Pointer(&iidIShellFolder)),
		uintptr(unsafe.Pointer(&psf)),
		uintptr(unsafe.Pointer(&firstChild)),
	)
	if int32(hr) < 0 || psf == nil {
		handle.close()
		return nil, fmt.Errorf("SHBindToParent failed: 0x%x", uint32(hr))
	}
	defer comRelease(psf)

	childPIDLs := make([]uintptr, len(fullPIDLs))
	childPIDLs[0] = firstChild
	for i := 1; i < len(fullPIDLs); i++ {
		last, _, _ := procILFindLastID.Call(fullPIDLs[i])
		if last == 0 {
			handle.close()
			return nil, fmt.Errorf("ILFindLastID failed for index %d", i)
		}
		childPIDLs[i] = last
	}

	var icm *comObject
	hr = vtblCall(
		psf,
		10, // IShellFolder::GetUIObjectOf
		ownerHwnd,
		uintptr(len(childPIDLs)),
		uintptr(unsafe.Pointer(&childPIDLs[0])),
		uintptr(unsafe.Pointer(&iidIContextMenu)),
		0,
		uintptr(unsafe.Pointer(&icm)),
	)
	if int32(hr) < 0 || icm == nil {
		handle.close()
		return nil, fmt.Errorf("GetUIObjectOf(IContextMenu) failed: 0x%x", uint32(hr))
	}
	handle.icm = icm
	handle.icm2 = comQueryInterface(icm, &iidIContextMenu2)
	handle.icm3 = comQueryInterface(icm, &iidIContextMenu3)

	hMenu, _, _ := procCreatePopupMenu.Call()
	if hMenu == 0 {
		handle.close()
		return nil, fmt.Errorf("CreatePopupMenu failed")
	}
	handle.hMenu = hMenu

	hr = vtblCall(icm, 3, hMenu, 0, 1, 0x7FFF, cmfNormal|cmfExplore) // QueryContextMenu
	if int32(hr) < 0 {
		handle.close()
		return nil, fmt.Errorf("QueryContextMenu failed: 0x%x", uint32(hr))
	}
	cnt, _, _ := procGetMenuItemCount.Call(hMenu)
	handle.itemCount = int(int32(cnt))
	return handle, nil
}

// shellMenuLog は GUI 版の試験の記録 (NYANCLI_GUI_LOG) に書く口。GUI 版が設定する
var shellMenuLog = func(format string, a ...any) {}

// guiShellMenuHost は GUI 版 (nyancli-gui.exe) が設定する: 窓のハンドルと、OS のメニューを出す画面の座標 (選んでいる行の下)
var guiShellMenuHost func() (hwnd uintptr, x, y int32, ok bool)

func findTerminalWindow() (hwnd uintptr, rect winRect, hasRect bool) {
	fg, _, _ := procGetForegroundWindow.Call()
	if fg != 0 {
		var r winRect
		ok, _, _ := procGetWindowRect.Call(fg, uintptr(unsafe.Pointer(&r)))
		if ok != 0 && (r.Right-r.Left) > 20 && (r.Bottom-r.Top) > 20 {
			return fg, r, true
		}
		hwnd = fg
	}
	con, _, _ := procGetConsoleWindow.Call()
	if con != 0 {
		vis, _, _ := procIsWindowVisible.Call(con)
		var r winRect
		ok, _, _ := procGetWindowRect.Call(con, uintptr(unsafe.Pointer(&r)))
		if vis != 0 && ok != 0 && (r.Right-r.Left) > 20 && (r.Bottom-r.Top) > 20 {
			return con, r, true
		}
		if hwnd == 0 {
			hwnd = con
		}
	}
	return hwnd, rect, false
}

// シェルのメニューは専用のスレッド (shell thread) で開いて実行する。このスレッドは COM・OLE を STA で初期化したまま
// プロセスの終わりまで残り、要求の無いあいだもメッセージを回す。シェルの項目には、実行のあとも呼び出したスレッドへ
// 呼び返すものがある (「プロパティ」は別のスレッドで窓を作り、メニューのデータをこのスレッドから受け取る)。呼び出しの
// たびにスレッドの COM を終えたり、メッセージを回さないスレッドで開いたりすると、プロパティの窓が出ない
var shellThread struct {
	once sync.Once
	req  chan func()
	ev   windows.Handle
}

var (
	procMsgWaitForMultipleObjectsEx = modUser32.NewProc("MsgWaitForMultipleObjectsEx")
	procPeekMessageW                = modUser32.NewProc("PeekMessageW")
	procTranslateMessage            = modUser32.NewProc("TranslateMessage")
	procDispatchMessageW            = modUser32.NewProc("DispatchMessageW")
)

func startShellThread() {
	ev, err := windows.CreateEvent(nil, 0, 0, nil) // 自動で戻るイベント: 要求が来たことをスレッドに知らせる
	if err != nil {
		return
	}
	shellThread.req = make(chan func(), 4)
	shellThread.ev = ev
	ready := make(chan struct{})
	go func() {
		runtime.LockOSThread() // 外さない: このスレッドはプロセスの終わりまでシェルのメニューの STA として使う
		procCoInitializeEx.Call(0, coinitApartmentThreaded)
		procOleInitialize.Call(0)
		close(ready)
		const infinite, qsAllInput, mwmoInputAvailable, pmRemove = 0xFFFFFFFF, 0x04FF, 0x0004, 0x0001
		var msg [64]byte // MSG (64 ビットで 48 バイト)
		for {
			procMsgWaitForMultipleObjectsEx.Call(1, uintptr(unsafe.Pointer(&ev)), infinite, qsAllInput, mwmoInputAvailable)
			for drained := false; !drained; {
				select {
				case f := <-shellThread.req:
					f()
				default:
					drained = true
				}
			}
			for {
				r, _, _ := procPeekMessageW.Call(uintptr(unsafe.Pointer(&msg[0])), 0, 0, 0, pmRemove)
				if r == 0 {
					break
				}
				procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg[0])))
				procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg[0])))
			}
		}
	}()
	<-ready
}

// runOnShellThread は f をシェルのメニューのスレッドで実行し、終わるまで待つ。スレッドを作れなければ呼び出し元で実行する
func runOnShellThread(f func()) {
	shellThread.once.Do(startShellThread)
	if shellThread.req == nil {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		f()
		return
	}
	done := make(chan struct{})
	shellThread.req <- func() { defer close(done); f() }
	windows.SetEvent(shellThread.ev)
	<-done
}

func openNativeShellMenu(paths []string) (out shellContextOutcome, err error) {
	winCtxMu.Lock()
	defer winCtxMu.Unlock()
	runOnShellThread(func() { out, err = openNativeShellMenuOnThread(paths) })
	return out, err
}

func openNativeShellMenuOnThread(paths []string) (shellContextOutcome, error) {
	termHwnd, termRect, hasTerm := findTerminalWindow()
	var cursor winPoint
	curOK, _, _ := procGetCursorPos.Call(uintptr(unsafe.Pointer(&cursor)))
	pt := calcPopupScreenPos(termRect, hasTerm, cursor, curOK != 0)
	if guiShellMenuHost != nil {
		// GUI 版: 窓 (メニューのあとにフォーカスを戻す先) と、選んでいる行の位置 (画面の座標) を窓から受け取る
		if h, x, y, ok := guiShellMenuHost(); ok {
			termHwnd, pt = h, winPoint{X: x, Y: y}
		}
	}

	className, err := ensureWinCtxMenuClass()
	if err != nil {
		return shellContextOutcome{}, err
	}
	hInst, _, _ := procGetModuleHandleW.Call(0)
	menuHwnd, _, createErr := procCreateWindowExW.Call(
		wsExToolWindow,
		uintptr(unsafe.Pointer(className)),
		0,
		wsPopup,
		uintptr(pt.X),
		uintptr(pt.Y),
		0, 0,
		0, 0, hInst, 0,
	)
	if menuHwnd == 0 {
		return shellContextOutcome{}, fmt.Errorf("CreateWindowExW failed: %v", createErr)
	}
	defer procDestroyWindow.Call(menuHwnd) // cm.close (下で defer) のあとに破棄する

	cm, err := buildWinIContextMenu(paths, menuHwnd)
	if err != nil {
		return shellContextOutcome{}, err
	}
	defer cm.close()

	activeICM2 = cm.icm2
	activeICM3 = cm.icm3
	defer func() {
		activeICM2 = nil
		activeICM3 = nil
	}()

	procSetForegroundWindow.Call(menuHwnd)
	cmdID, _, _ := procTrackPopupMenuEx.Call(
		cm.hMenu,
		tpmLeftAlign|tpmTopAlign|tpmReturnCmd|tpmRightButton,
		uintptr(pt.X),
		uintptr(pt.Y),
		menuHwnd,
		0,
	)
	procPostMessageW.Call(menuHwnd, wmNull, 0, 0)

	// メニュー終了後、InvokeCommand の前にまず端末へフォーカスを戻しておく
	// (キャンセルや非ウィンドウ操作時はそのまま端末がアクティブになり、Properties 等は起動アプリが前面に出る)
	// menuHwnd は InvokeCommand が済むまで破棄しない。GetUIObjectOf に持ち主として渡した窓で、
	// シェルは項目の実行にも使う (「パスのコピー」はこの窓でクリップボードを開く)。先に破棄すると
	// InvokeCommand が 0x80070578 (窓のハンドルが無効) で失敗し、クリップボードに入らない
	if termHwnd != 0 {
		procSetForegroundWindow.Call(termHwnd)
	}

	if cmdID == 0 {
		return shellContextOutcome{
			Handled: true,
			Status:  "Windows コンテキストメニューを閉じた",
			Targets: paths,
		}, nil
	}

	hr := invokeWinCtxCommand(cm, cmdID-1, termHwnd, pt)
	if int32(hr) < 0 {
		return shellContextOutcome{}, fmt.Errorf("InvokeCommand failed: 0x%x", hr)
	}
	return shellContextOutcome{
		Handled: true,
		Status:  fmt.Sprintf("Windows シェルメニューを実行した (%d件)", len(paths)),
		Targets: paths,
	}, nil
}

// invokeWinCtxCommand はメニューの項目 (QueryContextMenu の最初の ID からの差 offset) を実行し、HRESULT を返す。
// hwnd は実行で出る窓の持ち主。cm の持ち主の窓 (GetUIObjectOf に渡した窓) は、これが返るまで破棄しないこと
func invokeWinCtxCommand(cm *winCtxMenuHandle, offset, hwnd uintptr, pt winPoint) uint32 {
	parentUTF16, _ := windows.UTF16PtrFromString(cm.parentDir)
	cmi := cmInvokeCommandInfoEx{
		cbSize:   uint32(unsafe.Sizeof(cmInvokeCommandInfoEx{})),
		fMask:    cmicMaskUnicode | cmicMaskPtInvoke,
		hwnd:     hwnd,
		lpVerb:   offset,
		lpVerbW:  offset,
		lpDirW:   uintptr(unsafe.Pointer(parentUTF16)),
		nShow:    swShowNormal,
		ptInvoke: pt,
	}
	hr := vtblCall(cm.icm, 4, uintptr(unsafe.Pointer(&cmi))) // InvokeCommand
	// 「コピー」「切り取り」は OLE のクリップボードにデータを置き、貼り付けのときにこのスレッドが渡す。ファイラーを
	// 終えたあとも貼り付けられるよう、クリップボードへ確定させる (ほかが置いたデータには何もしない)
	flushHR, _, _ := procOleFlushClipboard.Call()
	shellMenuLog("shell menu invoke offset=%d verb=%q hwnd=%x hr=0x%x flush=0x%x", offset, winCtxVerb(cm.icm, offset), hwnd, uint32(hr), uint32(flushHR))
	return uint32(hr)
}

// winCtxVerb はメニューの項目 (QueryContextMenu の最初の ID からの差) の verb (copyaspath など)。無ければ空
func winCtxVerb(icm *comObject, offset uintptr) string {
	buf := make([]uint16, 260)
	hr := vtblCall(icm, 5, offset, gcsVerbW, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf))) // GetCommandString
	if int32(hr) < 0 {
		return ""
	}
	return windows.UTF16ToString(buf)
}

func execOSShellAction(act osShellAction) (string, string, bool, error) {
	return "", "", false, fmt.Errorf("Windows ではネイティブメニューから直接実行します")
}
