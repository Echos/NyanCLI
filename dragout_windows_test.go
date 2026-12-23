//go:build windows

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"unsafe"
)

// onOLEThread は OLE を初期化した専用のスレッドで f を動かす (ドラッグ用の窓と同じ条件)
func onOLEThread(t *testing.T, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		runtime.LockOSThread()
		hr, _, _ := procOleInitialize.Call(0)
		if int32(hr) < 0 {
			t.Errorf("OleInitialize: 0x%x", uint32(hr))
			return
		}
		defer procOleUninitialize.Call()
		f()
	}()
	<-done
}

func makeFiles(t *testing.T, dir string, n int) []string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	var out []string
	for i := 0; i < n; i++ {
		name := fmt.Sprintf("ファイル %04d.txt", i) // 空白と日本語を含む名前
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		out = append(out, p)
	}
	return out
}

func assertSamePaths(t *testing.T, want, got []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("CF_HDROP の件数: want %d got %d", len(want), len(got))
	}
	seen := map[string]bool{}
	for _, g := range got {
		seen[strings.ToLower(g)] = true
	}
	for _, w := range want {
		if !seen[strings.ToLower(w)] {
			t.Fatalf("CF_HDROP に無い: %s", w)
		}
	}
}

// 相手のアプリが受け取る CF_HDROP に、数千件 (同じフォルダ) がそのまま入る
func TestShellDataObjectManyFilesSameFolder(t *testing.T) {
	paths := makeFiles(t, filepath.Join(t.TempDir(), "多数 dir"), 3000)
	onOLEThread(t, func() {
		start := time.Now()
		data, err := shellDataObjectFor(paths)
		if err != nil {
			t.Error(err)
			return
		}
		defer comRelease(data)
		built := time.Since(start)
		got, err := dataObjectHDROPPaths(data)
		if err != nil {
			t.Error(err)
			return
		}
		t.Logf("3000 件: データオブジェクト %v、CF_HDROP の読み出しまで %v", built, time.Since(start))
		assertSamePaths(t, paths, got)
	})
}

// 違うフォルダにまたがる選択 (検索結果など) も渡せる
func TestShellDataObjectMixedFolders(t *testing.T) {
	root := t.TempDir()
	paths := append(makeFiles(t, filepath.Join(root, "a"), 300), makeFiles(t, filepath.Join(root, "b b", "深い"), 300)...)
	onOLEThread(t, func() {
		data, err := shellDataObjectFor(paths)
		if err != nil {
			t.Error(err)
			return
		}
		defer comRelease(data)
		got, err := dataObjectHDROPPaths(data)
		if err != nil {
			t.Error(err)
			return
		}
		assertSamePaths(t, paths, got)
	})
}

func TestShellDataObjectMissingFile(t *testing.T) {
	onOLEThread(t, func() {
		_, err := shellDataObjectFor([]string{filepath.Join(t.TempDir(), "無い.txt")})
		if err == nil || !strings.Contains(err.Error(), "無い.txt") {
			t.Errorf("無いファイルは名前を添えて断る: %v", err)
		}
	})
}

// resetDragPad はほかのテスト (終了の処理など) が上げた番号を戻し、窓を画面に出さないようにする
func resetDragPad(t *testing.T) chan uintptr {
	t.Helper()
	origShow, origOpened := dragPadShow, dragPadOpened
	t.Cleanup(func() { dragPadShow, dragPadOpened = origShow, origOpened })
	dragPad.mu.Lock()
	dragPad.latest = 0
	dragPad.mu.Unlock()
	dragPadShow = false
	opened := make(chan uintptr, 8)
	dragPadOpened = func(h uintptr) { opened <- h }
	return opened
}

func waitOpened(t *testing.T, opened chan uintptr) uintptr {
	t.Helper()
	select {
	case h := <-opened:
		if h == 0 {
			t.Fatal("窓のハンドルが 0")
		}
		return h
	case <-time.After(20 * time.Second):
		t.Fatal("窓が開かない")
	}
	return 0
}

func runPadAsync(t *testing.T, gen int, paths []string) chan dragOutResult {
	done := make(chan dragOutResult, 1)
	go func() {
		res, err := runDragOutPad(gen, paths)
		if err != nil {
			t.Errorf("runDragOutPad(%d): %v", gen, err)
		}
		done <- res
	}()
	return done
}

func waitDone(t *testing.T, done chan dragOutResult) dragOutResult {
	t.Helper()
	select {
	case res := <-done:
		return res
	case <-time.After(20 * time.Second):
		t.Fatal("閉じても戻らない")
	}
	return dragOutResult{}
}

// 窓を (画面に出さずに) 作り、ファイラーから閉じると runDragOutPad が戻る。続けて開き直せる
func TestDragOutPadOpenAndCloseHidden(t *testing.T) {
	paths := makeFiles(t, t.TempDir(), 5)
	opened := resetDragPad(t)
	for gen := 1; gen <= 2; gen++ {
		done := runPadAsync(t, gen, paths)
		waitOpened(t, opened)
		closeDragOutPad(gen + 1)
		if res := waitDone(t, done); res.Count != 5 || res.Dropped {
			t.Fatalf("渡さずに閉じた結果: %+v", res)
		}
	}
	dragPad.mu.Lock()
	defer dragPad.mu.Unlock()
	if dragPad.hwnd != 0 || dragPad.data != nil || dragPad.font != 0 {
		t.Fatalf("閉じたあとに残っている: hwnd=%x data=%v font=%x", dragPad.hwnd, dragPad.data != nil, dragPad.font)
	}
}

// 続けて依頼が来たら、古い窓を閉じ、待っている古い依頼は開かずに、いちばん新しいものだけを開く
func TestDragOutPadSupersededRequests(t *testing.T) {
	paths := makeFiles(t, t.TempDir(), 3)
	opened := resetDragPad(t)

	done1 := runPadAsync(t, 1, paths)
	waitOpened(t, opened)
	done2 := runPadAsync(t, 2, paths) // 1 番の窓が閉じるのを待つ
	time.Sleep(200 * time.Millisecond)
	closeDragOutPad(3) // 3 番の依頼: 1 番を閉じ、2 番は開かない
	done3 := runPadAsync(t, 3, paths)

	waitDone(t, done1)
	waitDone(t, done2)
	waitOpened(t, opened) // 3 番だけが開く
	select {
	case h := <-opened:
		t.Fatalf("古い依頼の窓も開いた: %x", h)
	case <-time.After(300 * time.Millisecond):
	}
	closeDragOutPad(4)
	waitDone(t, done3)
	select {
	case h := <-opened:
		t.Fatalf("閉じたあとに窓が開いた: %x", h)
	default:
	}
}

var iidIDropTarget = winGUID{0x00000122, 0x0000, 0x0000, [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}}

// explorerDropTarget はエクスプローラーのフォルダのドロップ先 (マウスを使わずに DragEnter・Drop を呼べる)
func explorerDropTarget(t *testing.T, dir string) *comObject {
	t.Helper()
	f, err := bindShellFolder(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer f.release()
	var dt *comObject
	hr := vtblCall(f.folder, 8, 0, uintptr(unsafe.Pointer(&iidIDropTarget)), uintptr(unsafe.Pointer(&dt))) // IShellFolder::CreateViewObject
	if int32(hr) < 0 || dt == nil {
		t.Fatalf("CreateViewObject(IDropTarget): 0x%x", uint32(hr))
	}
	return dt
}

const (
	mkLButton = 0x0001
	mkShift   = 0x0004
	mkControl = 0x0008
	mkAlt     = 0x0020
)

// エクスプローラーへ落とすとき: 何も押さなければコピー、Shift で移動、Ctrl でコピー、Alt でショートカット
// (同じドライブでも、移動が既定にならない)。実際に落として、コピー・移動の結果も確かめる
func TestDragDataExplorerDefaultIsCopy(t *testing.T) {
	root := t.TempDir()
	src := makeFiles(t, filepath.Join(root, "src"), 3)
	dstCopy, dstMove := filepath.Join(root, "dst-copy"), filepath.Join(root, "dst-move")
	for _, d := range []string{dstCopy, dstMove} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	onOLEThread(t, func() {
		data, allowed, err := prepareDragData(src)
		if err != nil {
			t.Error(err)
			return
		}
		defer comRelease(data)
		if allowed != dropEffectCopy|dropEffectMove|dropEffectLink {
			t.Errorf("許す受け取られ方: %d", allowed)
		}
		dt := explorerDropTarget(t, dstCopy)
		defer comRelease(dt)
		for keys, want := range map[uintptr]uint32{
			mkLButton:             dropEffectCopy,
			mkLButton | mkShift:   dropEffectMove,
			mkLButton | mkControl: dropEffectCopy,
			mkLButton | mkAlt:     dropEffectLink,
		} {
			eff := allowed
			hr := vtblCall(dt, 3, uintptr(unsafe.Pointer(data)), keys, 0, uintptr(unsafe.Pointer(&eff))) // DragEnter
			vtblCall(dt, 5)                                                                              // DragLeave
			if int32(hr) < 0 || eff != want {
				t.Errorf("キー 0x%x: 受け取られ方 %d (want %d, hr=0x%x)", keys, eff, want, uint32(hr))
			}
		}

		// 何も押さずに落とす: コピーされ、元は残る
		drop := func(dt *comObject, keys uintptr) uint32 {
			eff := allowed
			vtblCall(dt, 3, uintptr(unsafe.Pointer(data)), mkLButton|keys, 0, uintptr(unsafe.Pointer(&eff)))
			eff = allowed
			if hr := vtblCall(dt, 6, uintptr(unsafe.Pointer(data)), keys, 0, uintptr(unsafe.Pointer(&eff))); int32(hr) < 0 {
				t.Errorf("Drop: 0x%x", uint32(hr))
			}
			return dragDropOutcome(data, eff)
		}
		if got := drop(dt, 0); got != dropEffectCopy {
			t.Errorf("何も押さずに落とした結果: %d", got)
		}
		waitFiles(t, dstCopy, 3)
		if countExisting(src) != 3 {
			t.Errorf("コピーで元が消えた")
		}

		// Shift で落とす: 移動され、結果は「移動」と読める (エクスプローラーは戻りを 0 にしてデータに書く)
		dt2 := explorerDropTarget(t, dstMove)
		defer comRelease(dt2)
		if got := drop(dt2, mkShift); got != dropEffectMove {
			t.Errorf("Shift で落とした結果: %d", got)
		}
		waitFiles(t, dstMove, 3)
		deadline := time.Now().Add(10 * time.Second)
		for countExisting(src) != 0 && time.Now().Before(deadline) {
			time.Sleep(100 * time.Millisecond)
		}
		if n := countExisting(src); n != 0 {
			t.Errorf("移動で元が %d 件残った", n)
		}
	})
}

func waitFiles(t *testing.T, dir string, n int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		ents, _ := os.ReadDir(dir)
		if len(ents) >= n {
			return
		}
		if time.Now().After(deadline) {
			t.Errorf("%s に %d 件届かない (%d 件)", dir, n, len(ents))
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
}
