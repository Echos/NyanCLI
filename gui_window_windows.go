//go:build gui && windows

package main

// GUI 版の窓の位置・大きさを覚える (%LOCALAPPDATA%/nyancli/gui-window.json。この PC だけ)。
// 落ちたときの記録 (%LOCALAPPDATA%/nyancli/crash.log) も置く (GUI の exe には標準エラーが無いため)

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime/debug"
	"unsafe"
)

var (
	pGetWindowPlacement = user32.NewProc("GetWindowPlacement")
	pSetWindowPlacement = user32.NewProc("SetWindowPlacement")
	pMonitorFromRect    = user32.NewProc("MonitorFromRect")
)

type winPlacement struct {
	Length   uint32
	Flags    uint32
	ShowCmd  uint32
	MinPos   [2]int32
	MaxPos   [2]int32
	NormRect guiRect
}

// guiWindowState は保存する窓の状態
type guiWindowState struct {
	Left, Top, Right, Bottom int32
	Maximized                bool
}

func guiWindowStatePath() string { return filepath.Join(localCacheDir(), "gui-window.json") }

// guiLastDirsPath は前回終わったときの左右のフォルダの記録 (gui_lastdirs.go)
func guiLastDirsPath() string { return filepath.Join(localCacheDir(), guiLastDirsFile) }

// saveWindowState は閉じる前の窓の位置・大きさ (最大化なら元の大きさも) を書く
func saveWindowState(h uintptr) {
	if h == 0 {
		return
	}
	wp := winPlacement{Length: uint32(unsafe.Sizeof(winPlacement{}))}
	if r, _, _ := pGetWindowPlacement.Call(h, uintptr(unsafe.Pointer(&wp))); r == 0 {
		return
	}
	st := guiWindowState{Left: wp.NormRect.Left, Top: wp.NormRect.Top, Right: wp.NormRect.Right, Bottom: wp.NormRect.Bottom, Maximized: wp.ShowCmd == 3}
	b, _ := json.Marshal(st)
	_ = os.MkdirAll(localCacheDir(), 0o755)
	_ = os.WriteFile(guiWindowStatePath(), b, 0o644)
}

// restoreWindowState は覚えた位置・大きさで窓を出す。覚えていない・画面の外なら false
func restoreWindowState(h uintptr, activate bool) bool {
	b, err := os.ReadFile(guiWindowStatePath())
	if err != nil {
		return false
	}
	var st guiWindowState
	if json.Unmarshal(b, &st) != nil || st.Right-st.Left < 200 || st.Bottom-st.Top < 150 {
		return false
	}
	r := guiRect{st.Left, st.Top, st.Right, st.Bottom}
	if mon, _, _ := pMonitorFromRect.Call(uintptr(unsafe.Pointer(&r)), 0); mon == 0 { // MONITOR_DEFAULTTONULL
		return false // 画面の構成が変わって見えない位置
	}
	wp := winPlacement{Length: uint32(unsafe.Sizeof(winPlacement{})), ShowCmd: 1, NormRect: r}
	switch {
	case st.Maximized:
		wp.ShowCmd = 3 // SW_SHOWMAXIMIZED
	case !activate:
		wp.ShowCmd = 4 // SW_SHOWNOACTIVATE
	}
	ok, _, _ := pSetWindowPlacement.Call(h, uintptr(unsafe.Pointer(&wp)))
	return ok != 0
}

// setupCrashLog は落ちたときの記録の置き場所を決め、前回落ちていれば説明を返す
func setupCrashLog() string {
	path := filepath.Join(localCacheDir(), "crash.log")
	note := ""
	if st, err := os.Stat(path); err == nil && st.Size() > 0 {
		note = "前回は異常終了した (記録: " + filepath.ToSlash(path) + " " + st.ModTime().Format("01/02 15:04") + ")"
		_ = os.Rename(path, path+".prev")
	}
	_ = os.MkdirAll(localCacheDir(), 0o755)
	if f, err := os.Create(path); err == nil {
		_ = debug.SetCrashOutput(f, debug.CrashOptions{})
		f.Close()
	}
	return note
}
