//go:build windows

package main

import (
	"os"
	"path/filepath"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

var procGetMenuItemID = modUser32.NewProc("GetMenuItemID")

// シェルのメニューは 1 本の専用スレッドで動き、そのスレッドは STA のまま残る (プロパティの窓が呼び返す先)
func TestWindowsShellThreadIsReusedSTA(t *testing.T) {
	var id1, id2 uint32
	var hr uintptr
	runOnShellThread(func() {
		id1 = windows.GetCurrentThreadId()
		hr, _, _ = procCoInitializeEx.Call(0, coinitApartmentThreaded)
		if hr == comSOK || hr == comSFalse {
			procCoUninitialize.Call()
		}
	})
	runOnShellThread(func() { id2 = windows.GetCurrentThreadId() })
	if id1 == 0 || id1 != id2 {
		t.Fatalf("shell thread should be reused: %d, %d", id1, id2)
	}
	if hr != comSFalse {
		t.Fatalf("shell thread should already be STA (S_FALSE), got 0x%x", hr)
	}
}

// winCtxOffsetOf はメニューの最上位の項目から verb の項目を探し、QueryContextMenu の最初の ID からの差を返す
func winCtxOffsetOf(cm *winCtxMenuHandle, verb string) (uintptr, bool) {
	for i := 0; i < cm.itemCount; i++ {
		id, _, _ := procGetMenuItemID.Call(cm.hMenu, uintptr(i))
		if int32(id) <= 0 {
			continue
		}
		if winCtxVerb(cm.icm, id-1) == verb {
			return id - 1, true
		}
	}
	return 0, false
}

// メニューの「パスのコピー」「コピー」で、クリップボードにパス・ファイルが入る。
// クリップボードを書き換えるので NYANCLI_CLIPBOARD_TEST=1 のときだけ動く (前の文字は戻す)
func TestWindowsShellMenuClipboardVerbs(t *testing.T) {
	if os.Getenv("NYANCLI_CLIPBOARD_TEST") != "1" {
		t.Skip("クリップボードを書き換えるので NYANCLI_CLIPBOARD_TEST=1 のときだけ")
	}
	if prev, err := readTextFromClipboard(); err == nil && prev != "" {
		t.Cleanup(func() { _ = copyToClipboard(prev) })
	}
	f := filepath.Join(t.TempDir(), "one.txt")
	if err := os.WriteFile(f, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	invoke := func(verb string) {
		t.Helper()
		var msg string
		runOnShellThread(func() {
			className, err := ensureWinCtxMenuClass()
			if err != nil {
				msg = err.Error()
				return
			}
			hInst, _, _ := procGetModuleHandleW.Call(0)
			owner, _, _ := procCreateWindowExW.Call(wsExToolWindow, uintptr(unsafe.Pointer(className)), 0, wsPopup, 0, 0, 0, 0, 0, 0, hInst, 0)
			defer procDestroyWindow.Call(owner)
			cm, err := buildWinIContextMenu([]string{normLocal(f)}, owner)
			if err != nil {
				msg = err.Error()
				return
			}
			defer cm.close()
			off, ok := winCtxOffsetOf(cm, verb)
			if !ok {
				msg = "メニューに " + verb + " が無い"
				return
			}
			if hr := invokeWinCtxCommand(cm, off, owner, winPoint{}); int32(hr) < 0 {
				msg = "InvokeCommand failed"
			}
		})
		if msg != "" {
			t.Fatalf("%s: %s", verb, msg)
		}
	}

	invoke("copyaspath")
	if got, err := readTextFromClipboard(); err != nil || got != `"`+f+`"` {
		t.Fatalf("copyaspath: clipboard = %q, %v; want %q", got, err, `"`+f+`"`)
	}
	invoke("copy")
	files, cut, err := winClipboardGetFiles()
	if err != nil || cut || len(files) != 1 || files[0] != f {
		t.Fatalf("copy: clipboard files = %q cut=%v err=%v; want [%q]", files, cut, err, f)
	}
}
