package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

func withDragOutHooks(t *testing.T, run func([]string) (dragOutResult, error)) *int {
	t.Helper()
	origRun, origClose := dragOutRunHook, dragOutCloseHook
	closes := 0
	dragOutRunHook = func(gen int, paths []string) (dragOutResult, error) { return run(paths) }
	dragOutCloseHook = func(gen int) { closes++ }
	t.Cleanup(func() { dragOutRunHook, dragOutCloseHook = origRun, origClose })
	return &closes
}

func markRows(m *model, names ...string) {
	ap := m.activePane()
	want := map[string]bool{}
	for _, n := range names {
		want[n] = true
	}
	for _, r := range ap.Rows {
		if !r.header && want[r.it.name] {
			ap.Marked[r.it.key()] = true
		}
	}
}

func TestDragOutPassesMarkedFiles(t *testing.T) {
	dir := t.TempDir()
	m := setupLocalModel(t, dir, []string{"a.txt", "b c.txt", "日本語.txt", "skip.txt"})
	m.cfg.DryRun = false
	markRows(m, "a.txt", "b c.txt", "日本語.txt")

	var got []string
	closes := withDragOutHooks(t, func(paths []string) (dragOutResult, error) {
		got = paths
		return dragOutResult{Count: len(paths), Dropped: true, Effect: dropEffectCopy}, nil
	})
	cmd := m.startDragOut()
	if runtime.GOOS != "windows" {
		if cmd != nil || m.status != winOnlyFeatureMsg {
			t.Fatalf("ほかの OS では理由を出して何もしない: cmd=%v status=%q", cmd != nil, m.status)
		}
		return
	}
	if cmd == nil {
		t.Fatalf("窓を開く処理が返らない: status=%q", m.status)
	}
	if *closes != 1 {
		t.Fatalf("開く前に前の窓を閉じる: closes=%d", *closes)
	}
	msg := cmd()
	if len(got) != 3 {
		t.Fatalf("マークした 3 件を渡す: %v", got)
	}
	for _, p := range got {
		if !filepath.IsAbs(p) || strings.Contains(p, "/") {
			t.Fatalf("Windows のパスで渡す: %q", p)
		}
	}
	done, ok := msg.(dragOutDoneMsg)
	if !ok {
		t.Fatalf("dragOutDoneMsg が返らない: %T", msg)
	}
	m.handleDragOutDone(done)
	if m.statusErr || !strings.Contains(m.status, "3件をドラッグで渡した (コピー)") {
		t.Fatalf("渡したことを出す: %q", m.status)
	}
}

func TestDragOutRejectsRemoteAndZip(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows のときだけ中身を確かめる (ほかの OS は TestDragOutPassesMarkedFiles で確かめる)")
	}
	dir := t.TempDir()
	m := setupLocalModel(t, dir, []string{"a.txt"})
	m.cfg.DryRun = false
	withDragOutHooks(t, func(paths []string) (dragOutResult, error) {
		t.Fatalf("開かない")
		return dragOutResult{}, nil
	})
	for _, kind := range []ProviderKind{ProvZip, ProvRemote} {
		m.activePane().Kind = kind
		if cmd := m.startDragOut(); cmd != nil || !m.statusErr {
			t.Fatalf("%v では理由を出して何もしない: status=%q", kind, m.status)
		}
	}
}

func TestDragOutDoneIgnoresReplacedPad(t *testing.T) {
	m := setupLocalModel(t, t.TempDir(), nil)
	m.dragOutGen = 2
	m.setStatus("そのまま", false)
	m.handleDragOutDone(dragOutDoneMsg{gen: 1, res: dragOutResult{Count: 1}})
	if m.status != "そのまま" {
		t.Fatalf("置き換えた前の窓の知らせは無視する: %q", m.status)
	}
	m.handleDragOutDone(dragOutDoneMsg{gen: 2, res: dragOutResult{Count: 2}})
	if m.status != "ドラッグ用の窓を閉じた" {
		t.Fatalf("渡さずに閉じた: %q", m.status)
	}
	m.handleDragOutDone(dragOutDoneMsg{gen: 2, res: dragOutResult{Count: 2, Dropped: true, Effect: dropEffectLink}})
	if !strings.Contains(m.status, "(リンク)") {
		t.Fatalf("リンクで渡した: %q", m.status)
	}
	m.handleDragOutDone(dragOutDoneMsg{gen: 2, err: errTest("x")})
	if !m.statusErr {
		t.Fatalf("失敗は赤で出す: %q", m.status)
	}
}

type errTest string

func (e errTest) Error() string { return string(e) }

func isQuitCmd(cmd tea.Cmd) bool {
	if cmd == nil {
		return false
	}
	_, ok := cmd().(tea.QuitMsg)
	return ok
}

func TestCtrlCCopiesInFilerAndQuitsElsewhere(t *testing.T) {
	dir := t.TempDir()
	m := setupLocalModel(t, dir, []string{"a.txt", "b.txt"})
	m.cfg.DryRun = false
	markRows(m, "a.txt", "b.txt")

	origSet := winClipSetHook
	t.Cleanup(func() { winClipSetHook = origSet })
	var clipped []string
	winClipSetHook = func(paths []string, cut bool) error { clipped = paths; return nil }
	ctrlC := tea.KeyMsg{Type: tea.KeyCtrlC}

	// ファイラー: Ctrl+C は CopyToClip (ほかの OS は理由を出すだけ)。終了しない
	if cmd := m.handleKey(ctrlC); isQuitCmd(cmd) {
		t.Fatalf("ファイラーの Ctrl+C で終了した")
	}
	if runtime.GOOS == "windows" {
		if len(clipped) != 2 {
			t.Fatalf("マークした 2 件をクリップボードへ: %v status=%q", clipped, m.status)
		}
	} else if m.status != winOnlyFeatureMsg {
		t.Fatalf("ほかの OS では理由を出す: %q", m.status)
	}

	// オーバーレイが開いているときは終了する
	m.ov = overlayState{kind: ovConfirm}
	if !isQuitCmd(m.handleKey(ctrlC)) {
		t.Fatalf("オーバーレイの Ctrl+C は終了")
	}
	m.ov = overlayState{}

	// 割り当てを外すと終了に戻る
	if err := m.appCfg.Keys.Bind(ModeFiler, "Ctrl+C", "-"); err != nil {
		t.Fatal(err)
	}
	if !isQuitCmd(m.handleKey(ctrlC)) {
		t.Fatalf(`"Ctrl+C" = "-" で終了に戻る`)
	}

	// 割り当ての無いモード (イメージビューア) は終了
	m2 := setupLocalModel(t, t.TempDir(), nil)
	m2.mode = ModeImageViewer
	if !isQuitCmd(m2.handleKey(ctrlC)) {
		t.Fatalf("イメージビューアの Ctrl+C は終了")
	}
}

func TestDefaultKeysForClipAndDragOut(t *testing.T) {
	km := defaultKeyMap()
	for key, want := range map[string]string{"ctrl+c": "CopyToClip", "ctrl+v": "Paste", "ctrl+e": "DragOut"} {
		kb, ok := km.Lookup(ModeFiler, key, false)
		if !ok || len(kb.Pipeline.Calls) == 0 || kb.Pipeline.Calls[0].Name != want {
			t.Fatalf("%s は %s: %+v ok=%v", key, want, kb, ok)
		}
	}
}

func TestFinalDropEffectAndWords(t *testing.T) {
	cases := []struct{ ret, perf, logical, want uint32 }{
		{dropEffectCopy, 0, 0, dropEffectCopy},
		{0, dropEffectMove, dropEffectMove, dropEffectMove}, // エクスプローラーの移動 (戻りは 0)
		{0, dropEffectMove, 0, dropEffectMove},
		{dropEffectMove, 0, 0, dropEffectMove},
		{0, 0, 0, 0},
	}
	for _, c := range cases {
		if got := finalDropEffect(c.ret, c.perf, c.logical); got != c.want {
			t.Fatalf("finalDropEffect(%d,%d,%d)=%d want %d", c.ret, c.perf, c.logical, got, c.want)
		}
	}
	for eff, want := range map[uint32]string{dropEffectCopy: "コピー", dropEffectMove: "移動", dropEffectLink: "リンク", 0: "受け取られ方は不明"} {
		if got := dragEffectWord(eff); got != want {
			t.Fatalf("dragEffectWord(%d)=%q want %q", eff, got, want)
		}
	}
}

// applyCmd は cmd を動かし、出たメッセージ (Batch は中身) を Update に渡す (1 段だけ)
func applyCmd(m *model, cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	msg := cmd()
	if b, ok := msg.(tea.BatchMsg); ok {
		for _, c := range b {
			applyCmd(m, c)
		}
		return
	}
	if msg != nil {
		m.Update(msg)
	}
}

func rowNames(m *model) map[string]bool {
	out := map[string]bool{}
	for _, r := range m.activePane().Rows {
		if !r.header {
			out[r.it.name] = true
		}
	}
	return out
}

// 移動されたら、元のファイルが消えるのを待って元のフォルダの一覧を読み直す。コピーなら読み直さない
func TestDragOutMoveReloadsSourceList(t *testing.T) {
	origStep, origQuiet, origMax := dragOutMoveWatchStep, dragOutMoveWatchQuiet, dragOutMoveWatchMax
	t.Cleanup(func() {
		dragOutMoveWatchStep, dragOutMoveWatchQuiet, dragOutMoveWatchMax = origStep, origQuiet, origMax
	})
	dragOutMoveWatchStep, dragOutMoveWatchQuiet, dragOutMoveWatchMax = 10*time.Millisecond, 200*time.Millisecond, 2*time.Second

	dir := t.TempDir()
	m := setupLocalModel(t, dir, []string{"a.txt", "b.txt", "keep.txt"})
	m.dragOutGen = 1
	paths := []string{filepath.Join(dir, "a.txt"), filepath.Join(dir, "b.txt")}

	copied := dragOutDoneMsg{gen: 1, res: dragOutResult{Count: 2, Dropped: true, Effect: dropEffectCopy}, paths: paths, dir: m.activePane().Dir}
	if cmd := m.handleDragOutDone(copied); cmd != nil {
		t.Fatalf("コピーでは読み直さない")
	}

	// 相手が裏で移動する (少し遅れて消える)
	go func() {
		time.Sleep(50 * time.Millisecond)
		for _, p := range paths {
			os.Remove(p)
		}
	}()
	moved := copied
	moved.res.Effect = dropEffectMove
	cmd := m.handleDragOutDone(moved)
	if cmd == nil || !strings.Contains(m.status, "2件をドラッグで渡した (移動)") {
		t.Fatalf("移動では見張って読み直す: cmd=%v status=%q", cmd != nil, m.status)
	}
	msg, ok := cmd().(dragOutMovedMsg)
	if !ok || msg.moved != 2 || msg.total != 2 {
		t.Fatalf("消えた件数: %+v", msg)
	}
	applyCmd(m, m.handleDragOutMoved(msg))
	names := rowNames(m)
	if names["a.txt"] || names["b.txt"] || !names["keep.txt"] {
		t.Fatalf("読み直した一覧: %v", names)
	}

	// 置き換えた前の窓の移動の知らせでも、読み直しはする (状態の行は変えない)
	m.dragOutGen = 2
	m.setStatus("新しい窓", false)
	if cmd := m.handleDragOutDone(moved); cmd == nil || m.status != "新しい窓" {
		t.Fatalf("前の窓の移動: cmd=%v status=%q", cmd != nil, m.status)
	}
}
