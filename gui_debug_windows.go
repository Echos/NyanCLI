//go:build gui && windows

package main

// GUI 版の試験の道具 (環境変数で動く。ふだんは何もしない)
//   NYANCLI_GUI_LOG=<ファイル>      窓の状態・キー・時間を書く
//   NYANCLI_GUI_NOACTIVATE=1        窓を出してもフォーカスを奪わない (試験中にユーザーの入力が窓へ入らないように)
//   NYANCLI_GUI_RECT=x,y,w,h        窓の位置と大きさ (装置の画素)
//   NYANCLI_GUI_SCRIPT=<ファイル>   起動後に台本を 1 行ずつ実行する (下の runScript)

import (
	"bufio"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
	"unsafe"

	tea "github.com/charmbracelet/bubbletea"
	wruntime "github.com/wailsapp/wails/v2/pkg/runtime"
	"golang.org/x/sys/windows"
)

type guiDebug struct {
	mu         sync.Mutex
	logPath    string
	noActivate bool
	rect       []int
	script     string
	hwnd       uintptr
}

func newGuiDebug() *guiDebug {
	d := &guiDebug{
		logPath:    os.Getenv("NYANCLI_GUI_LOG"),
		noActivate: os.Getenv("NYANCLI_GUI_NOACTIVATE") == "1",
		script:     os.Getenv("NYANCLI_GUI_SCRIPT"),
	}
	if r := os.Getenv("NYANCLI_GUI_RECT"); r != "" {
		for _, s := range strings.Split(r, ",") {
			n, _ := strconv.Atoi(strings.TrimSpace(s))
			d.rect = append(d.rect, n)
		}
	}
	return d
}

func (d *guiDebug) logf(format string, a ...any) {
	if d.logPath == "" {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	f, err := os.OpenFile(d.logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "%s %s\n", time.Now().Format("15:04:05.000"), fmt.Sprintf(format, a...))
}

var (
	user32                  = windows.NewLazySystemDLL("user32.dll")
	gdi32                   = windows.NewLazySystemDLL("gdi32.dll")
	pEnumWindows            = user32.NewProc("EnumWindows")
	pGetWindowThreadProcess = user32.NewProc("GetWindowThreadProcessId")
	pGetWindowTextW         = user32.NewProc("GetWindowTextW")
	pShowWindow             = user32.NewProc("ShowWindow")
	pSetWindowPos           = user32.NewProc("SetWindowPos")
	pGetWindowRect          = user32.NewProc("GetWindowRect")
	pFindWindowW            = user32.NewProc("FindWindowW")
	pPostMessageW           = user32.NewProc("PostMessageW")
	pGetDC                  = user32.NewProc("GetDC")
	pReleaseDC              = user32.NewProc("ReleaseDC")
	pMessageBoxW            = user32.NewProc("MessageBoxW")
	pCreateCompatibleDC     = gdi32.NewProc("CreateCompatibleDC")
	pCreateCompatibleBitmap = gdi32.NewProc("CreateCompatibleBitmap")
	pSelectObject           = gdi32.NewProc("SelectObject")
	pGetDIBits              = gdi32.NewProc("GetDIBits")
	pDeleteObject           = gdi32.NewProc("DeleteObject")
	pDeleteDC               = gdi32.NewProc("DeleteDC")
	pPrintWindow            = user32.NewProc("PrintWindow")
	pClientToScreen         = user32.NewProc("ClientToScreen")
	pGetWindowLongPtrW      = user32.NewProc("GetWindowLongPtrW")
	pSetWindowLongPtrW      = user32.NewProc("SetWindowLongPtrW")
	pGetClassNameW          = user32.NewProc("GetClassNameW")
	pIsWindowVisible        = user32.NewProc("IsWindowVisible")
	pSendMessageW           = user32.NewProc("SendMessageW")
	pGetClassLongPtrW       = user32.NewProc("GetClassLongPtrW")
	pGetMenuItemCount       = user32.NewProc("GetMenuItemCount")
	pGetMenuStringW         = user32.NewProc("GetMenuStringW")
)

type guiRect struct{ Left, Top, Right, Bottom int32 }

func guiMessageBox(title, text string) {
	t, _ := windows.UTF16PtrFromString(title)
	m, _ := windows.UTF16PtrFromString(text)
	pMessageBoxW.Call(0, uintptr(unsafe.Pointer(m)), uintptr(unsafe.Pointer(t)), 0x10)
}

// ownWindow はこのプロセスの "nyancli" の窓を探す
func ownWindow() uintptr {
	pid := uint32(os.Getpid())
	var found uintptr
	cb := windows.NewCallback(func(h, _ uintptr) uintptr {
		var wp uint32
		pGetWindowThreadProcess.Call(h, uintptr(unsafe.Pointer(&wp)))
		if wp != pid {
			return 1
		}
		buf := make([]uint16, 64)
		pGetWindowTextW.Call(h, uintptr(unsafe.Pointer(&buf[0])), 64)
		if windows.UTF16ToString(buf) == "NyanCLI" {
			found = h
			return 0
		}
		return 1
	})
	pEnumWindows.Call(cb, 0)
	return found
}

// testWindow は試験用の窓の出し方 (位置・大きさの指定、フォーカスを奪わない) か
func (d *guiDebug) testWindow() bool { return d.noActivate || len(d.rect) == 4 }

// showWindow は試験用の位置・大きさに置き、出す (NYANCLI_GUI_NOACTIVATE ならフォーカスを奪わない)
func (d *guiDebug) showWindow() {
	h := ownWindow()
	d.hwnd = h
	if h == 0 {
		d.logf("own window not found")
		return
	}
	const swpNoActivate, swpNoZOrder = 0x0010, 0x0004
	if len(d.rect) == 4 {
		pSetWindowPos.Call(h, 0, uintptr(d.rect[0]), uintptr(d.rect[1]), uintptr(d.rect[2]), uintptr(d.rect[3]), swpNoActivate|swpNoZOrder)
	}
	if d.noActivate {
		// 試験の窓は、クリックされてもフォーカスを取らない (WS_EX_NOACTIVATE)。台本のキーは窓の中で起こすので要らない。
		// これが無いと、ユーザーが打ったキーが試験の窓に入ることがある
		ex, _, _ := pGetWindowLongPtrW.Call(h, uintptr(0xFFFFFFEC)) // GWL_EXSTYLE (-20)
		pSetWindowLongPtrW.Call(h, uintptr(0xFFFFFFEC), ex|0x08000000)
		pShowWindow.Call(h, 4) // SW_SHOWNOACTIVATE
	} else {
		pShowWindow.Call(h, 5) // SW_SHOW
	}
}

// clientToScreen は窓の中の座標を画面の座標にする
func clientToScreen(h uintptr, x, y int) (int32, int32) {
	pt := struct{ X, Y int32 }{int32(x), int32(y)}
	pClientToScreen.Call(h, uintptr(unsafe.Pointer(&pt)))
	return pt.X, pt.Y
}

func windowRect(h uintptr) guiRect {
	var r guiRect
	pGetWindowRect.Call(h, uintptr(unsafe.Pointer(&r)))
	return r
}

// captureWin は窓の中身 (PrintWindow) を PNG にする
func captureWin(hwnd uintptr, r guiRect, path string) error {
	if hwnd == 0 {
		return fmt.Errorf("窓が無い")
	}
	w, h := int(r.Right-r.Left), int(r.Bottom-r.Top)
	if w <= 0 || h <= 0 {
		return fmt.Errorf("大きさが 0")
	}
	sdc, _, _ := pGetDC.Call(0)
	defer pReleaseDC.Call(0, sdc)
	mdc, _, _ := pCreateCompatibleDC.Call(sdc)
	defer pDeleteDC.Call(mdc)
	bmp, _, _ := pCreateCompatibleBitmap.Call(sdc, uintptr(w), uintptr(h))
	defer pDeleteObject.Call(bmp)
	old, _, _ := pSelectObject.Call(mdc, bmp)
	bb, _, bbErr := pPrintWindow.Call(hwnd, mdc, 2) // PW_RENDERFULLCONTENT
	pSelectObject.Call(mdc, old)                    // GetDIBits は DC に選んだままのビットマップを読めない
	type bmiHeader struct {
		Size                          uint32
		Width, Height                 int32
		Planes, BitCount              uint16
		Compression, SizeImage        uint32
		XPels, YPels, ClrUsed, ClrImp int32
	}
	hdr := bmiHeader{Size: 40, Width: int32(w), Height: -int32(h), Planes: 1, BitCount: 32}
	buf := make([]byte, w*h*4)
	lines, _, _ := pGetDIBits.Call(mdc, bmp, 0, uintptr(h), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&hdr)), 0)
	if bb == 0 || int(lines) != h {
		return fmt.Errorf("PrintWindow=%d (%v) GetDIBits=%d", bb, bbErr, lines)
	}
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < w*h; i++ {
		img.Pix[i*4+0], img.Pix[i*4+1], img.Pix[i*4+2], img.Pix[i*4+3] = buf[i*4+2], buf[i*4+1], buf[i*4+0], 255
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return png.Encode(f, img)
}

// menuPick は見えている OS のメニュー (#32768) から、文字に want を含む項目を選び、Enter を送って実行させる
func menuPick(want string) string {
	var menu uintptr
	cb := windows.NewCallback(func(h, _ uintptr) uintptr {
		buf := make([]uint16, 16)
		pGetClassNameW.Call(h, uintptr(unsafe.Pointer(&buf[0])), 16)
		if vis, _, _ := pIsWindowVisible.Call(h); vis != 0 && windows.UTF16ToString(buf) == "#32768" {
			menu = h
			return 0
		}
		return 1
	})
	pEnumWindows.Call(cb, 0)
	if menu == 0 {
		return "メニューが無い"
	}
	const mnGetHMenu, mnSelectItem = 0x01E1, 0x01E5
	hm, _, _ := pSendMessageW.Call(menu, mnGetHMenu, 0, 0)
	n, _, _ := pGetMenuItemCount.Call(hm)
	for i := 0; i < int(int32(n)); i++ {
		buf := make([]uint16, 256)
		pGetMenuStringW.Call(hm, uintptr(i), uintptr(unsafe.Pointer(&buf[0])), 256, 0x400) // MF_BYPOSITION
		label := windows.UTF16ToString(buf)
		if label != "" && strings.Contains(label, want) {
			pSendMessageW.Call(menu, mnSelectItem, uintptr(i), 0)
			pPostMessageW.Call(menu, 0x0100, 0x0D, 0) // WM_KEYDOWN VK_RETURN
			return fmt.Sprintf("%d 番目 %q を選んだ", i, label)
		}
	}
	pPostMessageW.Call(menu, 0x0100, 0x1B, 0)
	return "項目が無い (Esc で閉じた)"
}

// runScript は台本を実行する。1 行 1 命令:
//
//	wait <ミリ秒>
//	key <JSON>      本体へ直接キーを送る ({"key":"Enter","code":"Enter","ctrl":true})
//	jskey <JSON>    窓の中で keydown を起こす (JavaScript のキーの振り分けを通る)
//	text <文字>     xterm.js の文字入力として入れる (onData を通る)
//	ime <文字>      IME の変換 (compositionstart → update → end) をまねる
//	mouse <JSON>    マウス ({"x":10,"y":5,"button":"left"}。button は left / right / wheelup / wheeldown)
//	font <画素>     文字の大きさを変える
//	report <名前>   窓の状態を記録に書く
//	shot <png>      窓の中身を写す (PrintWindow。前にあるほかの窓は写らない)
//	menu            OS の右クリックメニュー (#32768) の位置を記録に書き、Esc で閉じる
//	menupick <文字> 見えている OS のメニューから、文字を含む項目を選んで実行する
//	clip            クリップボードの文字とファイルを記録に書く
//	wins            このプロセスの見えている窓の題名を記録に書く
//	icons           窓のアイコン (大・小・窓のクラス) が設定されているかを記録に書く
//	quit            終わる
func (d *guiDebug) runScript(a *FilerApp) {
	if d.script == "" {
		return
	}
	f, err := os.Open(d.script)
	if err != nil {
		d.logf("script: %v", err)
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		cmd, arg, _ := strings.Cut(line, " ")
		d.logf("script: %s", line)
		switch cmd {
		case "wait":
			n, _ := strconv.Atoi(arg)
			time.Sleep(time.Duration(n) * time.Millisecond)
		case "key":
			var ev guiKeyEvent
			if json.Unmarshal([]byte(arg), &ev) == nil {
				a.Key(ev)
			}
		case "jskey", "text", "ime", "report", "font", "mouse", "perfreset", "perf", "keys":
			wruntime.EventsEmit(a.ctx, "dbg", cmd, arg)
		case "shot":
			// 窓の中身だけを写す (PrintWindow)。画面から写すと、前にあるほかの窓が写り込むので使わない
			path, _, _ := strings.Cut(arg, " ")
			h := ownWindow()
			if err := captureWin(h, windowRect(h), path); err != nil {
				d.logf("shot: %v", err)
			}
		case "menu":
			// 見えている OS のメニュー (#32768) を探す (見えない #32768 も常にあるので、見えているものだけ)
			var menus []uintptr
			cb := windows.NewCallback(func(h, _ uintptr) uintptr {
				buf := make([]uint16, 16)
				pGetClassNameW.Call(h, uintptr(unsafe.Pointer(&buf[0])), 16)
				if vis, _, _ := pIsWindowVisible.Call(h); vis != 0 && windows.UTF16ToString(buf) == "#32768" {
					menus = append(menus, h)
				}
				return 1
			})
			pEnumWindows.Call(cb, 0)
			if len(menus) == 0 {
				d.logf("menu: なし")
				continue
			}
			for _, h := range menus {
				mr, wr := windowRect(h), windowRect(ownWindow())
				d.logf("menu: menu=%+v window=%+v rel=(%d,%d)", mr, wr, mr.Left-wr.Left, mr.Top-wr.Top)
				pPostMessageW.Call(h, 0x0100, 0x1B, 0) // WM_KEYDOWN VK_ESCAPE
			}
		case "menupick":
			// 見えている OS のメニューから、文字に arg を含む項目を選んで Enter で実行する (人がクリックしたのと同じ流れ)
			d.logf("menupick: %s", menuPick(arg))
		case "clip":
			// クリップボードの文字を記録に書く
			s, err := readTextFromClipboard()
			files, cut, ferr := winClipboardGetFiles()
			d.logf("clip: %q err=%v files=%q cut=%v ferr=%v", s, err, files, cut, ferr)
		case "wins":
			// このプロセスの見えている窓の題名を記録に書く (シェルのメニューから開いたプロパティなどの確認)
			pid := uint32(os.Getpid())
			var titles []string
			cb := windows.NewCallback(func(h, _ uintptr) uintptr {
				var wp uint32
				pGetWindowThreadProcess.Call(h, uintptr(unsafe.Pointer(&wp)))
				if vis, _, _ := pIsWindowVisible.Call(h); wp == pid && vis != 0 {
					buf := make([]uint16, 256)
					pGetWindowTextW.Call(h, uintptr(unsafe.Pointer(&buf[0])), 256)
					titles = append(titles, windows.UTF16ToString(buf))
				}
				return 1
			})
			pEnumWindows.Call(cb, 0)
			d.logf("wins: %q", titles)
		case "icons":
			// 窓のアイコン (WM_GETICON の大・小と、窓のクラスのアイコン) が設定されているか
			h := ownWindow()
			big, _, _ := pSendMessageW.Call(h, 0x007F, 1, 0)
			small, _, _ := pSendMessageW.Call(h, 0x007F, 0, 0)
			cls, _, _ := pGetClassLongPtrW.Call(h, uintptr(0xFFFFFFF2))   // GCLP_HICON (-14)
			clsSm, _, _ := pGetClassLongPtrW.Call(h, uintptr(0xFFFFFFDE)) // GCLP_HICONSM (-34)
			d.logf("icons: big=%x small=%x class=%x classSm=%x", big, small, cls, clsSm)
		case "quit":
			if p := a.program(); p != nil {
				p.Send(tea.Quit())
			}
			return
		}
	}
}
