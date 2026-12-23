//go:build windows

package main

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestWindowsShellContextMenuCOMPreparation(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	// CoInitializeEx 戻り値分類 (S_OK, S_FALSE, RPC_E_CHANGED_MODE, 失敗 HRESULT)
	if uninit, chg, err := classifyCoInitHR(comSOK); !uninit || chg || err != nil {
		t.Fatalf("S_OK: got (%v,%v,%v)", uninit, chg, err)
	}
	if uninit, chg, err := classifyCoInitHR(comSFalse); !uninit || chg || err != nil {
		t.Fatalf("S_FALSE: got (%v,%v,%v)", uninit, chg, err)
	}
	if uninit, chg, err := classifyCoInitHR(rpcEChangedMode); uninit || !chg || err != nil {
		t.Fatalf("RPC_E_CHANGED_MODE: got (%v,%v,%v)", uninit, chg, err)
	}
	if uninit, chg, err := classifyCoInitHR(0x80004005); uninit || chg || err == nil {
		t.Fatalf("E_FAIL should return error: got (%v,%v,%v)", uninit, chg, err)
	}
	dir := t.TempDir()
	f1 := filepath.Join(dir, "one.txt")
	f2 := filepath.Join(dir, "two.txt")
	otherDir := t.TempDir()
	f3 := filepath.Join(otherDir, "three.txt")

	for _, p := range []string{f1, f2, f3} {
		if err := os.WriteFile(p, []byte("test"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// 1. 親ディレクトリ同一チェック
	if _, same := winGroupSameParent([]string{normLocal(f1), normLocal(f2)}); !same {
		t.Fatal("same parent files should pass winGroupSameParent")
	}
	if _, same := winGroupSameParent([]string{normLocal(f1), normLocal(f3)}); same {
		t.Fatal("different parent files must fail winGroupSameParent")
	}

	// 2. ポップアップ座標計算 (端末内のマウス位置優先、画面外なら端末内中央寄り)
	term := winRect{Left: 100, Top: 100, Right: 1000, Bottom: 700}
	ptInside := calcPopupScreenPos(term, true, winPoint{X: 300, Y: 250}, true)
	if ptInside.X != 300 || ptInside.Y != 250 {
		t.Fatalf("cursor inside term got %+v, want {300 250}", ptInside)
	}
	ptOutside := calcPopupScreenPos(term, true, winPoint{X: 1800, Y: 50}, true)
	if ptOutside.X <= term.Left || ptOutside.X >= term.Right || ptOutside.Y <= term.Top || ptOutside.Y >= term.Bottom {
		t.Fatalf("cursor outside term should clamp inside %+v, got %+v", term, ptOutside)
	}

	// 3. Windows COM (OleInitialize + SHParseDisplayName + SHBindToParent + GetUIObjectOf + QueryContextMenu)
	//    TrackPopupMenuEx はブロックするため呼ばず、メニュー構築完了と解放までを検証する
	cm1, err := buildWinIContextMenu([]string{normLocal(f1)}, 0)
	if err != nil {
		t.Fatalf("buildWinIContextMenu single failed: %v", err)
	}
	if cm1.itemCount <= 0 || cm1.icm == nil || cm1.hMenu == 0 {
		cm1.close()
		t.Fatalf("unexpected menu handle state: itemCount=%d icm=%v hMenu=%v", cm1.itemCount, cm1.icm, cm1.hMenu)
	}
	cm1.close()

	// 同フォルダ複数選択での IContextMenu 構築も検証
	cmMulti, err := buildWinIContextMenu([]string{normLocal(f1), normLocal(f2)}, 0)
	if err != nil {
		t.Fatalf("buildWinIContextMenu multi failed: %v", err)
	}
	if cmMulti.itemCount <= 0 {
		cmMulti.close()
		t.Fatalf("multi-select QueryContextMenu itemCount = %d", cmMulti.itemCount)
	}
	cmMulti.close()

	// 実際の x キーと同様に別ゴルーチンから buildWinIContextMenu -> close しても同一 OS スレッド固定で通ること
	errCh := make(chan error, 1)
	go func() {
		cmGoroutine, gErr := buildWinIContextMenu([]string{normLocal(f1)}, 0)
		if gErr != nil {
			errCh <- gErr
			return
		}
		cmGoroutine.close()
		errCh <- nil
	}()
	if gErr := <-errCh; gErr != nil {
		t.Fatalf("goroutine buildWinIContextMenu failed: %v", gErr)
	}
}
