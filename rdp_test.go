package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
)

func rdpTestModel(t *testing.T, mode string) (*model, string) {
	t.Helper()
	dir := t.TempDir()
	for _, n := range []string{"a.txt", "b.txt", "c.txt", "d.txt"} {
		os.WriteFile(filepath.Join(dir, n), []byte("中身 "+n+"\n"), 0o644)
	}
	m := perfModel(t, filepath.ToSlash(dir), true)
	m.appCfg.RDP.Mode = mode
	m.applyLightMode()
	return m, dir
}

func selectName(m *model, name string) {
	ap := m.activePane()
	for i := range ap.Rows {
		if !ap.Rows[i].header && ap.Rows[i].it.name == name {
			ap.setSel(i, m.listHeight())
		}
	}
}

// 続けて動かしている間は前のプレビューのまま、止まってから今の項目に替わる
func TestPreviewKeptWhileMoving(t *testing.T) {
	m, _ := rdpTestModel(t, "off")
	selectName(m, "a.txt")
	drive(m, nil)
	if v := ansi.Strip(m.View()); !strings.Contains(v, "中身 a.txt") {
		t.Fatal("a.txt のプレビューが出ない")
	}
	m.pvMoved = time.Now() // 直前に動かしたことにする
	m.Update(keyRune('j')) // b.txt へ (続けて動かしている)
	if m.pvHold == nil {
		t.Fatal("続けて動かしているのに、前のプレビューを保たない")
	}
	v := ansi.Strip(m.View())
	if !strings.Contains(v, "中身 a.txt") || !strings.Contains(v, g.Link+" b.txt") {
		t.Fatalf("前のプレビュー (a.txt) と今の項目の名前 (b.txt) を出す:\n%s", v)
	}
	drive(m, previewSettleMsg{gen: m.pvGen})
	if v := ansi.Strip(m.View()); m.pvHold != nil || !strings.Contains(v, "中身 b.txt") {
		t.Fatalf("止まったら b.txt のプレビュー:\n%s", v)
	}
	// 古い知らせ (その後にまた動かした) は無視する
	m.pvMoved = time.Now()
	m.Update(keyRune('j'))
	old := m.pvGen - 1
	drive(m, previewSettleMsg{gen: old})
	if m.pvHold == nil {
		t.Fatal("古い知らせで止まったことにした")
	}
	// keep_while_moving = false なら、動かすたびに替える (前と同じ)
	m2, _ := rdpTestModel(t, "off")
	m2.appCfg.Preview.KeepWhileMoving = false
	selectName(m2, "a.txt")
	drive(m2, nil)
	m2.View()
	m2.pvMoved = time.Now()
	m2.Update(keyRune('j'))
	if m2.pvHold != nil {
		t.Fatal("keep_while_moving = false でも保った")
	}
}

// 今の項目のプレビューを読み込んでいる間も、「読み込み中」で欄を空けずに前のプレビューを出す
func TestPreviewKeptWhileLoading(t *testing.T) {
	m, _ := rdpTestModel(t, "off")
	selectName(m, "a.txt")
	drive(m, nil)
	m.View()
	m.pvPrevMove, m.pvMoved = time.Time{}, time.Time{}
	m.Update(keyRune('j')) // b.txt はまだ読み込んでいない
	v := ansi.Strip(m.View())
	if strings.Contains(v, "読み込み中") || !strings.Contains(v, "中身 a.txt") {
		t.Fatalf("読み込み中は前のプレビューを出す:\n%s", v)
	}
}

// 軽い表示: 画像をプレビュー欄に出さない (Alt+Shift+I で切り替え)・半ページずつ送る
func TestLightModeImagesAndScroll(t *testing.T) {
	m := imageModel(t, "big.png")
	m.appCfg.RDP.Mode = "on"
	m.applyLightMode()
	defer func() { listPageScroll = false }()
	drive(m, nil)
	m.View()
	if m.frameImg {
		t.Fatal("軽い表示なのにプレビュー欄に画像を出した")
	}
	for _, msg := range runCmds(m.executeCommandString("ToggleImagePreview", false)) {
		m.Update(msg)
	}
	drive(m, nil)
	m.View()
	if !m.frameImg {
		t.Fatal("Alt+Shift+I で画像を出さない")
	}
	// 半ページずつ送る
	p := &PaneState{Rows: make([]row, 100)}
	p.Sel = 20
	p.fixOff(20)
	if p.Off != 10 {
		t.Fatalf("端を越えたら半ページ送る: Off=%d want 10", p.Off)
	}
	listPageScroll = false
	p.Off = 0
	p.fixOff(20)
	if p.Off != 1 {
		t.Fatalf("軽い表示でなければ 1 行ずつ: Off=%d", p.Off)
	}
}

// RDP の見分け
func TestLightActive(t *testing.T) {
	t.Setenv("SESSIONNAME", "RDP-Tcp#0")
	if !(RDPConfig{Mode: "auto"}).lightActive() || (RDPConfig{Mode: "off"}).lightActive() {
		t.Fatal("RDP のとき")
	}
	t.Setenv("SESSIONNAME", "Console")
	if (RDPConfig{Mode: "auto"}).lightActive() || !(RDPConfig{Mode: "on"}).lightActive() {
		t.Fatal("RDP でないとき")
	}
}

// 試験は RDP で動かしても同じ結果になるよう、RDP の見分けに使う環境変数を外す (TestLightActive は t.Setenv で入れる)
func init() { os.Unsetenv("SESSIONNAME") }
