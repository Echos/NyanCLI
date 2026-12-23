//go:build windows

package main

// DragOut の Windows の実装。専用のスレッドで OLE を初期化し、シェルのデータオブジェクト (CF_HDROP・ドラッグの画像などは
// シェルが用意する) を持った小さな窓を出す。窓の上で左ボタンを押して動かすと SHDoDragDrop でドラッグを始める
// (ドロップ元は SHDoDragDrop の既定のもの)。コピー・移動・リンクを許し、既定はコピー (prepareDragData)。
// 窓は 1 つだけで、相手が受け取るか Esc・× で閉じる。端末の窓や WebView2 の中からは始めないので、端末版・GUI 版で同じに動く。

import (
	"encoding/binary"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modGdi32ForDrag = windows.NewLazySystemDLL("gdi32.dll")

	procSHDoDragDrop       = modShell32.NewProc("SHDoDragDrop")
	procSHCreateDataObject = modShell32.NewProc("SHCreateDataObject")
	procSHBindToObject     = modShell32.NewProc("SHBindToObject")
	procILCombine          = modShell32.NewProc("ILCombine")
	procDragQueryFileW     = modShell32.NewProc("DragQueryFileW")
	procReleaseStgMedium   = modOle32.NewProc("ReleaseStgMedium")

	procDragDetect         = modUser32.NewProc("DragDetect")
	procDragClientToScreen = modUser32.NewProc("ClientToScreen")
	procDragBeginPaint     = modUser32.NewProc("BeginPaint")
	procDragEndPaint       = modUser32.NewProc("EndPaint")
	procDragDrawTextW      = modUser32.NewProc("DrawTextW")
	procDragGetClientRect  = modUser32.NewProc("GetClientRect")
	procDragGetMessageW    = modUser32.NewProc("GetMessageW")
	procDragTranslateMsg   = modUser32.NewProc("TranslateMessage")
	procDragDispatchMsg    = modUser32.NewProc("DispatchMessageW")
	procDragPostQuitMsg    = modUser32.NewProc("PostQuitMessage")
	procDragSetWindowPos   = modUser32.NewProc("SetWindowPos")
	procDragGetDpiForWnd   = modUser32.NewProc("GetDpiForWindow")
	procDragMonitorFromPt  = modUser32.NewProc("MonitorFromPoint")
	procDragGetMonitorInf  = modUser32.NewProc("GetMonitorInfoW")
	procDragLoadCursorW    = modUser32.NewProc("LoadCursorW")
	procDragGetSysColor    = modUser32.NewProc("GetSysColor")
	procDragShowWindow     = modUser32.NewProc("ShowWindow")

	procDragCreateFontW  = modGdi32ForDrag.NewProc("CreateFontW")
	procDragSelectObject = modGdi32ForDrag.NewProc("SelectObject")
	procDragDeleteObject = modGdi32ForDrag.NewProc("DeleteObject")
	procDragSetBkMode    = modGdi32ForDrag.NewProc("SetBkMode")
	procDragSetTextColor = modGdi32ForDrag.NewProc("SetTextColor")

	iidIDataObject = winGUID{0x0000010E, 0x0000, 0x0000, [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}}
)

const (
	dragSDrop         = 0x00040100 // DRAGDROP_S_DROP
	wmDragDestroy     = 0x0002
	wmDragPaint       = 0x000F
	wmDragClose       = 0x0010
	wmDragKeyDown     = 0x0100
	wmDragLButtonDown = 0x0201
	vkEscape          = 0x1B
	cfHDROPFormat     = 15
)

// dragPadState は開いているドラッグ用の窓 (同時に 1 つだけ。runMu で順に開く)
var dragPad struct {
	runMu sync.Mutex // 窓を開いている間持つ (次の窓は前の窓が閉じるまで待つ)

	mu       sync.Mutex
	latest   int // この番号より前の窓は開かない・閉じる (closeDragOutPad が上げる)
	hwnd     uintptr
	gen      int  // 開いている窓の番号
	byApp    bool // ファイラーが閉じた (新しい窓に置き換えた・終了した)。閉じたあとにフォーカスを戻さない
	data     *comObject
	allowed  uint32 // 許す受け取られ方 (DROPEFFECT の組)
	lines    [3][]uint16
	font     uintptr
	result   dragOutResult
	classErr error
	class    *uint16
	once     sync.Once
}

// dragPadShow は窓を画面に出すか (テストでは出さずに、開く・閉じるだけを確かめる)
var dragPadShow = true

// dragPadOpened は窓を作った直後に呼ばれる (テスト用)
var dragPadOpened func(hwnd uintptr)

// closeDragOutPad は gen 番より前のドラッグ用の窓を閉じる。まだ開いていない古い依頼は開かない
// (Bubble Tea は処理を順不同のゴルーチンで動かすため、番号で新旧を決める)
func closeDragOutPad(gen int) {
	dragPad.mu.Lock()
	if gen > dragPad.latest {
		dragPad.latest = gen
	}
	h := dragPad.hwnd
	if h != 0 && dragPad.gen < gen {
		dragPad.byApp = true
	} else {
		h = 0
	}
	dragPad.mu.Unlock()
	if h != 0 {
		procPostMessageW.Call(h, wmDragClose, 0, 0)
	}
}

// runDragOutPad はドラッグ用の窓を出し、閉じるまで待つ。窓は専用の OS スレッドで動かす
// (OLE の初期化とメッセージの処理をそのスレッドに閉じ込める。終わったらスレッドごと捨てる)
func runDragOutPad(gen int, paths []string) (dragOutResult, error) {
	type out struct {
		res dragOutResult
		err error
	}
	ch := make(chan out, 1)
	go func() {
		runtime.LockOSThread() // 戻さない: ゴルーチンが終わるとこのスレッドも終わる (OLE の状態を残さない)
		res, err := dragPadThread(gen, paths)
		ch <- out{res, err}
	}()
	o := <-ch
	return o.res, o.err
}

func dragPadThread(gen int, paths []string) (dragOutResult, error) {
	dragPad.runMu.Lock()
	defer dragPad.runMu.Unlock()
	if dragPadSuperseded(gen) {
		return dragOutResult{Count: len(paths)}, nil // 待つ間に新しい依頼が来た (知らせはファイラーが無視する)
	}

	hr, _, _ := procOleInitialize.Call(0)
	if int32(hr) < 0 {
		return dragOutResult{}, fmt.Errorf("OleInitialize に失敗した: 0x%x", uint32(hr))
	}
	defer procOleUninitialize.Call()

	data, allowed, err := prepareDragData(paths)
	if err != nil {
		return dragOutResult{}, err
	}
	defer comRelease(data)

	class, err := dragPadClass()
	if err != nil {
		return dragOutResult{}, err
	}

	// 出す位置: GUI 版は選んでいる行の下、端末版は端末の窓の上のマウスの位置 (OS のメニューと同じ決め方)
	host, rect, hasRect := findTerminalWindow()
	var cur winPoint
	curOK, _, _ := procGetCursorPos.Call(uintptr(unsafe.Pointer(&cur)))
	pt := calcPopupScreenPos(rect, hasRect, cur, curOK != 0)
	if guiShellMenuHost != nil {
		if h, x, y, ok := guiShellMenuHost(); ok {
			host, pt = h, winPoint{X: x, Y: y}
		}
	}

	dragPad.mu.Lock()
	dragPad.data, dragPad.allowed = data, allowed
	dragPad.byApp = false
	dragPad.result = dragOutResult{Count: len(paths)}
	dragPad.lines = dragPadLines(paths)
	dragPad.mu.Unlock()

	title, _ := windows.UTF16PtrFromString("nyancli: ドラッグ")
	hInst, _, _ := procGetModuleHandleW.Call(0)
	const (
		wsCaption     = 0x00C00000
		wsSysMenu     = 0x00080000
		wsExTopMost   = 0x00000008
		swShowNormalN = 1
	)
	hwnd, _, cErr := procCreateWindowExW.Call(
		wsExTopMost|wsExToolWindow,
		uintptr(unsafe.Pointer(class)),
		uintptr(unsafe.Pointer(title)),
		wsPopup|wsCaption|wsSysMenu,
		uintptr(pt.X), uintptr(pt.Y), 380, 140,
		0, 0, hInst, 0,
	)
	if hwnd == 0 {
		return dragOutResult{}, fmt.Errorf("ドラッグ用の窓を作れない: %v", cErr)
	}
	dragPad.mu.Lock()
	dragPad.hwnd, dragPad.gen = hwnd, gen
	superseded := gen < dragPad.latest
	if superseded {
		dragPad.byApp = true
	}
	dragPad.mu.Unlock()
	if superseded {
		procPostMessageW.Call(hwnd, wmDragClose, 0, 0) // 作るあいだに新しい依頼が来た
	}

	placeDragPad(hwnd, pt)
	if dragPadShow {
		procDragShowWindow.Call(hwnd, swShowNormalN)
		procSetForegroundWindow.Call(hwnd)
	}
	if dragPadOpened != nil {
		dragPadOpened(hwnd)
	}

	var msg struct {
		hwnd    uintptr
		message uint32
		wParam  uintptr
		lParam  uintptr
		time    uint32
		pt      winPoint
		private uint32
	}
	for {
		r, _, _ := procDragGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		procDragTranslateMsg.Call(uintptr(unsafe.Pointer(&msg)))
		procDragDispatchMsg.Call(uintptr(unsafe.Pointer(&msg)))
	}

	dragPad.mu.Lock()
	res, byApp := dragPad.result, dragPad.byApp
	dragPad.hwnd = 0
	dragPad.data = nil
	if dragPad.font != 0 {
		procDragDeleteObject.Call(dragPad.font)
		dragPad.font = 0
	}
	dragPad.mu.Unlock()
	if !byApp && host != 0 {
		procSetForegroundWindow.Call(host) // 閉じたらファイラーへ戻す (OS のメニューと同じ)
	}
	return res, nil
}

func dragPadSuperseded(gen int) bool {
	dragPad.mu.Lock()
	defer dragPad.mu.Unlock()
	return gen < dragPad.latest
}

// dragPadLines は窓に出す 3 行 (件数・先頭の名前・操作の説明)
func dragPadLines(paths []string) [3][]uint16 {
	name := filepath.Base(paths[0])
	if len(paths) > 1 {
		name = fmt.Sprintf("%s ほか %d件", name, len(paths)-1)
	}
	var l [3][]uint16
	l[0], _ = windows.UTF16FromString(fmt.Sprintf("%d件 - ここを押したまま相手の窓へドラッグ", len(paths)))
	l[1], _ = windows.UTF16FromString(name)
	l[2], _ = windows.UTF16FromString("そのままはコピー・Shift で移動。渡すと閉じる (Esc・×)")
	return l
}

// placeDragPad は窓の大きさを画面の DPI に合わせ、pt の近くで作業領域からはみ出さない位置に置く
func placeDragPad(hwnd uintptr, pt winPoint) {
	dpi := uintptr(96)
	if procDragGetDpiForWnd.Find() == nil {
		if d, _, _ := procDragGetDpiForWnd.Call(hwnd); d != 0 {
			dpi = d
		}
	}
	w := int32(420 * dpi / 96)
	h := int32(120 * dpi / 96)
	x, y := pt.X+8, pt.Y+4
	type monitorInfo struct {
		cbSize  uint32
		monitor winRect
		work    winRect
		flags   uint32
	}
	mon, _, _ := procDragMonitorFromPt.Call(uintptr(uint32(pt.X))|uintptr(uint32(pt.Y))<<32, 2) // MONITOR_DEFAULTTONEAREST
	if mon != 0 {
		mi := monitorInfo{cbSize: uint32(unsafe.Sizeof(monitorInfo{}))}
		if ok, _, _ := procDragGetMonitorInf.Call(mon, uintptr(unsafe.Pointer(&mi))); ok != 0 {
			wa := mi.work
			if x+w > wa.Right {
				x = wa.Right - w
			}
			if y+h > wa.Bottom {
				y = wa.Bottom - h
			}
			if x < wa.Left {
				x = wa.Left
			}
			if y < wa.Top {
				y = wa.Top
			}
		}
	}
	const swpNoZOrder, swpNoActivate = 0x0004, 0x0010
	procDragSetWindowPos.Call(hwnd, 0, uintptr(x), uintptr(y), uintptr(w), uintptr(h), swpNoZOrder|swpNoActivate)

	font, _, _ := procDragCreateFontW.Call(uintptr(-int32(10*dpi/72)), 0, 0, 0, 400, 0, 0, 0, 1, 0, 0, 5, 0,
		uintptr(unsafe.Pointer(windows.StringToUTF16Ptr("Yu Gothic UI"))))
	dragPad.mu.Lock()
	dragPad.font = font
	dragPad.mu.Unlock()
}

func dragPadClass() (*uint16, error) {
	dragPad.once.Do(func() {
		name, err := windows.UTF16PtrFromString("NyanCLIDragOutPad")
		if err != nil {
			dragPad.classErr = err
			return
		}
		hInst, _, _ := procGetModuleHandleW.Call(0)
		cursor, _, _ := procDragLoadCursorW.Call(0, 32649) // IDC_HAND
		wc := winWndClassExW{
			cbSize:        uint32(unsafe.Sizeof(winWndClassExW{})),
			lpfnWndProc:   syscall.NewCallback(dragPadWndProc),
			hInstance:     hInst,
			hCursor:       cursor,
			hbrBackground: 5 + 1, // COLOR_WINDOW + 1
			lpszClassName: name,
		}
		if atom, _, e := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc))); atom == 0 {
			dragPad.classErr = fmt.Errorf("RegisterClassExW に失敗した: %v", e)
			return
		}
		dragPad.class = name
	})
	return dragPad.class, dragPad.classErr
}

func dragPadWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	switch msg {
	case wmDragLButtonDown:
		pt := winPoint{X: int32(int16(lParam & 0xFFFF)), Y: int32(int16((lParam >> 16) & 0xFFFF))}
		procDragClientToScreen.Call(hwnd, uintptr(unsafe.Pointer(&pt)))
		if r, _, _ := procDragDetect.Call(hwnd, uintptr(uint32(pt.X))|uintptr(uint32(pt.Y))<<32); r == 0 {
			return 0 // 押して離しただけ
		}
		dragPad.mu.Lock()
		data, allowed := dragPad.data, dragPad.allowed
		dragPad.mu.Unlock()
		if data == nil {
			return 0
		}
		var effect uint32
		hr, _, _ := procSHDoDragDrop.Call(hwnd, uintptr(unsafe.Pointer(data)), 0,
			uintptr(allowed), uintptr(unsafe.Pointer(&effect)))
		if uint32(hr) != dragSDrop {
			return 0 // やめた (Esc・受け取らない場所)
		}
		// 移動を自分で済ませた相手は戻りを 0 にし、データに移動と書く
		if final := dragDropOutcome(data, effect); final != 0 {
			dragPad.mu.Lock()
			dragPad.result.Dropped = true
			dragPad.result.Effect = final
			dragPad.mu.Unlock()
			procDestroyWindow.Call(hwnd)
		}
		return 0
	case wmDragKeyDown:
		if wParam == vkEscape {
			procDestroyWindow.Call(hwnd)
			return 0
		}
	case wmDragPaint:
		dragPadPaint(hwnd)
		return 0
	case wmDragDestroy:
		procDragPostQuitMsg.Call(0)
		return 0
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return r
}

func dragPadPaint(hwnd uintptr) {
	var ps struct {
		hdc       uintptr
		erase     int32
		rc        winRect
		restore   int32
		incUpdate int32
		reserved  [32]byte
	}
	hdc, _, _ := procDragBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
	defer procDragEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
	dragPad.mu.Lock()
	lines, font := dragPad.lines, dragPad.font
	dragPad.mu.Unlock()
	if font != 0 {
		procDragSelectObject.Call(hdc, font)
	}
	procDragSetBkMode.Call(hdc, 1) // TRANSPARENT
	var rc winRect
	procDragGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&rc)))
	lh := (rc.Bottom - rc.Top) / 3
	const dtCenter, dtVCenter, dtSingle, dtEndEllipsis = 0x1, 0x4, 0x20, 0x8000
	for i, l := range lines {
		if len(l) == 0 {
			continue
		}
		c, _, _ := procDragGetSysColor.Call(8) // COLOR_WINDOWTEXT
		if i == 2 {
			c, _, _ = procDragGetSysColor.Call(17) // COLOR_GRAYTEXT
		}
		procDragSetTextColor.Call(hdc, c)
		r := winRect{Left: rc.Left + 8, Top: rc.Top + int32(i)*lh, Right: rc.Right - 8, Bottom: rc.Top + int32(i+1)*lh}
		flags := uintptr(dtCenter | dtVCenter | dtSingle | dtEndEllipsis)
		procDragDrawTextW.Call(hdc, uintptr(unsafe.Pointer(&l[0])), ^uintptr(0), uintptr(unsafe.Pointer(&r)), flags)
	}
}

// shellDataObjectFor はファイル群のシェルの IDataObject を作る (呼んだスレッドで OLE を初期化済みであること)。
// 同じフォルダのものはそのフォルダの IShellFolder から (エクスプローラで選んでドラッグしたときと同じもの)、
// 違うフォルダにまたがるものはデスクトップを根にして SHCreateDataObject で作る。
// 名前はフォルダごとに IShellFolder::ParseDisplayName で解く (フルパスの SHParseDisplayName は 1 件 3ms ほどかかり、
// 数千件で数秒待たせるため。こちらは 3000 件で 0.1 秒ほど)。
func shellDataObjectFor(paths []string) (*comObject, error) {
	if len(paths) == 0 {
		return nil, fmt.Errorf("渡すファイルがない")
	}
	folders := map[string]*shellFolderRef{}
	var rels, abss []uintptr // 各ファイルのフォルダからの相対 / 絶対の ID リスト
	defer func() {
		for _, f := range folders {
			f.release()
		}
		for _, p := range rels {
			procCoTaskMemFree.Call(p)
		}
		for _, p := range abss {
			procCoTaskMemFree.Call(p)
		}
	}()
	var first *shellFolderRef
	for _, p := range paths {
		dir := filepath.Dir(p)
		f := folders[strings.ToLower(dir)]
		if f == nil {
			var err error
			if f, err = bindShellFolder(dir); err != nil {
				return nil, err
			}
			folders[strings.ToLower(dir)] = f
		}
		if first == nil {
			first = f
		}
		name, err := windows.UTF16PtrFromString(filepath.Base(p))
		if err != nil {
			return nil, err
		}
		var eaten uint32
		var rel uintptr
		hr := vtblCall(f.folder, 3, 0, 0, uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(&eaten)),
			uintptr(unsafe.Pointer(&rel)), 0) // IShellFolder::ParseDisplayName
		if int32(hr) < 0 || rel == 0 {
			return nil, fmt.Errorf("見つからない・開けない: %s (0x%x)", p, uint32(hr))
		}
		rels = append(rels, rel)
	}

	var data *comObject
	if len(folders) == 1 {
		hr := vtblCall(first.folder, 10, 0, uintptr(len(rels)), uintptr(unsafe.Pointer(&rels[0])),
			uintptr(unsafe.Pointer(&iidIDataObject)), 0, uintptr(unsafe.Pointer(&data))) // IShellFolder::GetUIObjectOf
		if int32(hr) < 0 || data == nil {
			return nil, fmt.Errorf("GetUIObjectOf(IDataObject) に失敗した: 0x%x", uint32(hr))
		}
		return data, nil
	}
	for i, p := range paths {
		f := folders[strings.ToLower(filepath.Dir(p))]
		abs, _, _ := procILCombine.Call(f.pidl, rels[i])
		if abs == 0 {
			return nil, fmt.Errorf("ILCombine に失敗した: %s", p)
		}
		abss = append(abss, abs)
	}
	desktop := make([]byte, 2) // 空の ID リスト = デスクトップ (絶対の ID リストの根)
	hr, _, _ := procSHCreateDataObject.Call(uintptr(unsafe.Pointer(&desktop[0])), uintptr(len(abss)),
		uintptr(unsafe.Pointer(&abss[0])), 0, uintptr(unsafe.Pointer(&iidIDataObject)), uintptr(unsafe.Pointer(&data)))
	if int32(hr) < 0 || data == nil {
		return nil, fmt.Errorf("SHCreateDataObject に失敗した: 0x%x", uint32(hr))
	}
	return data, nil
}

// shellFolderRef はフォルダの IShellFolder とその絶対の ID リスト
type shellFolderRef struct {
	folder *comObject
	pidl   uintptr
}

func (f *shellFolderRef) release() {
	comRelease(f.folder)
	if f.pidl != 0 {
		procCoTaskMemFree.Call(f.pidl)
	}
}

func bindShellFolder(dir string) (*shellFolderRef, error) {
	ptr, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return nil, err
	}
	f := &shellFolderRef{}
	hr, _, _ := procSHParseDisplayName.Call(uintptr(unsafe.Pointer(ptr)), 0, uintptr(unsafe.Pointer(&f.pidl)), 0, 0)
	if int32(hr) < 0 || f.pidl == 0 {
		return nil, fmt.Errorf("フォルダが見つからない・開けない: %s (0x%x)", dir, uint32(hr))
	}
	hr, _, _ = procSHBindToObject.Call(0, f.pidl, 0, uintptr(unsafe.Pointer(&iidIShellFolder)), uintptr(unsafe.Pointer(&f.folder)))
	if int32(hr) < 0 || f.folder == nil {
		f.release()
		return nil, fmt.Errorf("フォルダを開けない: %s (0x%x)", dir, uint32(hr))
	}
	return f, nil
}

// prepareDragData はドラッグで渡すデータを作り、許す受け取られ方を返す。既定はコピーにする
// (Preferred DropEffect = コピー。付けないと、エクスプローラーは同じドライブへ落とされたときに移動を選ぶ)。
// 既定をコピーにできなければ、うっかり移動しないよう移動は許さない
func prepareDragData(paths []string) (*comObject, uint32, error) {
	data, err := shellDataObjectFor(paths)
	if err != nil {
		return nil, 0, err
	}
	if err := setDataObjectDWORD(data, "Preferred DropEffect", dropEffectCopy); err != nil {
		return data, dropEffectCopy | dropEffectLink, nil
	}
	return data, dropEffectCopy | dropEffectMove | dropEffectLink, nil
}

// dragDropOutcome は落とされたあとの実際の受け取られ方 (DoDragDrop の戻りと、相手がデータに書いたもの)
func dragDropOutcome(data *comObject, returned uint32) uint32 {
	performed, _ := dataObjectDWORD(data, "Performed DropEffect")
	logical, _ := dataObjectDWORD(data, "Logical Performed DropEffect")
	return finalDropEffect(returned, performed, logical)
}

type dragFormatEtc struct {
	cf     uint16
	ptd    uintptr
	aspect uint32
	lindex int32
	tymed  uint32
}

type dragStgMedium struct {
	tymed uint32
	h     uintptr
	unk   uintptr
}

func registeredFormat(name string) uint16 {
	p, _ := windows.UTF16PtrFromString(name)
	r, _, _ := pRegisterClipboardFormatW.Call(uintptr(unsafe.Pointer(p)))
	return uint16(r)
}

// setDataObjectDWORD はデータに 4 バイトの値の形式 (Preferred DropEffect など) を足す
func setDataObjectDWORD(data *comObject, format string, v uint32) error {
	cf := registeredFormat(format)
	if cf == 0 {
		return fmt.Errorf("RegisterClipboardFormat(%s) に失敗した", format)
	}
	var b [4]byte
	binary.LittleEndian.PutUint32(b[:], v)
	h, err := allocGlobalBytes(b[:])
	if err != nil {
		return err
	}
	fe := dragFormatEtc{cf: cf, aspect: 1, lindex: -1, tymed: 1}
	sm := dragStgMedium{tymed: 1, h: h}
	hr := vtblCall(data, 7, uintptr(unsafe.Pointer(&fe)), uintptr(unsafe.Pointer(&sm)), 1) // IDataObject::SetData (fRelease)
	if int32(hr) < 0 {
		pGlobalFree.Call(h)
		return fmt.Errorf("SetData(%s) に失敗した: 0x%x", format, uint32(hr))
	}
	return nil
}

// dataObjectDWORD はデータの 4 バイトの値の形式を読む (無ければ false)
func dataObjectDWORD(data *comObject, format string) (uint32, bool) {
	cf := registeredFormat(format)
	if cf == 0 {
		return 0, false
	}
	fe := dragFormatEtc{cf: cf, aspect: 1, lindex: -1, tymed: 1}
	var sm dragStgMedium
	if hr := vtblCall(data, 3, uintptr(unsafe.Pointer(&fe)), uintptr(unsafe.Pointer(&sm))); int32(hr) < 0 {
		return 0, false
	}
	defer procReleaseStgMedium.Call(uintptr(unsafe.Pointer(&sm)))
	p, _, _ := pGlobalLock.Call(sm.h)
	if p == 0 {
		return 0, false
	}
	defer pGlobalUnlock.Call(sm.h)
	if sz, _, _ := pGlobalSize.Call(sm.h); sz < 4 {
		return 0, false
	}
	var b [4]byte
	pRtlMoveMemory.Call(uintptr(unsafe.Pointer(&b[0])), p, 4)
	return binary.LittleEndian.Uint32(b[:]), true
}

// dataObjectHDROPPaths は IDataObject の CF_HDROP を読んでパスの一覧にする (相手のアプリが受け取るもの。テスト用)
func dataObjectHDROPPaths(data *comObject) ([]string, error) {
	fe := struct {
		cf     uint16
		ptd    uintptr
		aspect uint32
		lindex int32
		tymed  uint32
	}{cf: cfHDROPFormat, aspect: 1, lindex: -1, tymed: 1}
	var sm struct {
		tymed uint32
		h     uintptr
		unk   uintptr
	}
	hr := vtblCall(data, 3, uintptr(unsafe.Pointer(&fe)), uintptr(unsafe.Pointer(&sm))) // IDataObject::GetData
	if int32(hr) < 0 {
		return nil, fmt.Errorf("GetData(CF_HDROP) に失敗した: 0x%x", uint32(hr))
	}
	defer procReleaseStgMedium.Call(uintptr(unsafe.Pointer(&sm)))
	n, _, _ := procDragQueryFileW.Call(sm.h, 0xFFFFFFFF, 0, 0)
	out := make([]string, 0, n)
	buf := make([]uint16, 32768)
	for i := uintptr(0); i < n; i++ {
		l, _, _ := procDragQueryFileW.Call(sm.h, i, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
		out = append(out, strings.Clone(windows.UTF16ToString(buf[:l])))
	}
	return out, nil
}
