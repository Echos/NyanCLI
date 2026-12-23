package main

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// 窓の keydown が、TUI と同じ正規化した名前になるか
func TestGuiKeyToMsgCanon(t *testing.T) {
	cases := []struct {
		ev   guiKeyEvent
		want string
	}{
		{guiKeyEvent{Key: "Enter", Code: "Enter"}, "enter"},
		{guiKeyEvent{Key: "Enter", Code: "Enter", Ctrl: true}, "ctrl+enter"},
		{guiKeyEvent{Key: "Enter", Code: "Enter", Shift: true}, "shift+enter"},
		{guiKeyEvent{Key: "S", Code: "KeyS", Ctrl: true, Shift: true}, "ctrl+shift+s"},
		{guiKeyEvent{Key: "s", Code: "KeyS", Ctrl: true}, "ctrl+s"},
		{guiKeyEvent{Key: "i", Code: "KeyI", Ctrl: true}, "ctrl+i"},
		{guiKeyEvent{Key: "O", Code: "KeyO", Alt: true, Shift: true}, "shift+alt+o"},
		{guiKeyEvent{Key: "o", Code: "KeyO", Alt: true}, "alt+o"},
		{guiKeyEvent{Key: "ArrowUp", Code: "ArrowUp", Shift: true}, "shift+up"},
		{guiKeyEvent{Key: "ArrowDown", Code: "ArrowDown", Alt: true}, "alt+down"},
		{guiKeyEvent{Key: "Backspace", Code: "Backspace"}, "bksp"},
		{guiKeyEvent{Key: "PageDown", Code: "PageDown"}, "pgdn"},
		{guiKeyEvent{Key: "Tab", Code: "Tab", Shift: true}, "shift+tab"},
		{guiKeyEvent{Key: "Escape", Code: "Escape"}, "esc"},
		{guiKeyEvent{Key: "F5", Code: "F5"}, "f5"},
		{guiKeyEvent{Key: "1", Code: "Digit1", Alt: true}, "alt+1"},
		{guiKeyEvent{Key: "D", Code: "KeyD", Ctrl: true, Shift: true, Alt: true}, "ctrl+shift+alt+d"},
		{guiKeyEvent{Key: " ", Code: "Space", Ctrl: true}, "ctrl+space"},
	}
	for _, c := range cases {
		msg := guiKeyToMsg(c.ev)
		var got string
		switch m := msg.(type) {
		case tea.KeyMsg:
			got = keyMsgToCanon(m)
		case guiKeyMsg:
			guiKeyCanon = m.canon
			got = keyMsgToCanon(tea.KeyMsg{Type: keyTypeGUI})
		default:
			t.Fatalf("%+v: メッセージにならない (%T)", c.ev, msg)
		}
		if got != c.want {
			t.Errorf("%+v: %q, want %q", c.ev, got, c.want)
		}
	}
	if guiKeyToMsg(guiKeyEvent{Key: "Shift", Code: "ShiftLeft", Shift: true}) != nil {
		t.Error("修飾キーだけの keydown は送らない")
	}
	// 入力欄が使う種類は Bubble Tea の KeyMsg のまま (bubbles textinput がそのまま動く)
	if k, ok := guiKeyToMsg(guiKeyEvent{Key: "Backspace", Code: "Backspace"}).(tea.KeyMsg); !ok || k.Type != tea.KeyBackspace {
		t.Errorf("Backspace は KeyBackspace: %#v", k)
	}
	if k, ok := guiKeyToMsg(guiKeyEvent{Key: "a", Code: "KeyA", Ctrl: true}).(tea.KeyMsg); !ok || k.Type != tea.KeyCtrlA {
		t.Errorf("Ctrl+A は KeyCtrlA: %#v", k)
	}
}

// 文字入力 (IME の確定・貼り付けを含む) の読み替え
func TestGuiTextToMsgs(t *testing.T) {
	got := guiTextToMsgs("j")
	if len(got) != 1 || keyMsgToCanon(got[0].(tea.KeyMsg)) != "j" {
		t.Fatalf("j: %#v", got)
	}
	got = guiTextToMsgs("G")
	if keyMsgToCanon(got[0].(tea.KeyMsg)) != "shift+g" {
		t.Fatalf("G: %#v", got)
	}
	got = guiTextToMsgs("日本語")
	if k := got[0].(tea.KeyMsg); len(got) != 1 || string(k.Runes) != "日本語" || k.Paste {
		t.Fatalf("IME の確定: %#v", got)
	}
	got = guiTextToMsgs("\x1b[200~a\r\nb\x1b[201~")
	if k := got[0].(tea.KeyMsg); len(got) != 1 || !k.Paste || string(k.Runes) != "a\nb" {
		t.Fatalf("貼り付け: %#v", got)
	}
	got = guiTextToMsgs(" ")
	if k := got[0].(tea.KeyMsg); k.Type != tea.KeySpace || keyMsgToCanon(k) != "space" {
		t.Fatalf("空白: %#v", got)
	}
	got = guiTextToMsgs("\x1b[I")
	if len(got) != 0 {
		t.Fatalf("問い合わせの応答は捨てる: %#v", got)
	}
}

// Kitty graphics の命令を OSC 5379 に読み替え、画像を取り出せるか
func TestKittyFilterTranslate(t *testing.T) {
	img := newGuiImages()
	f := newKittyFilter(img)
	png := []byte("\x89PNG-dummy-data-0123456789")
	upload := kittyUpload(png, 4401)
	place := kittyPlace(4401, 20, 10, 5)
	frame := upload + "line1\r\n" + place + "line2"
	// 書き込みの途中で切れても読める
	cut := len(upload) - 3
	out := string(f.translate([]byte(frame[:cut]))) + string(f.translate([]byte(frame[cut:])))
	want := "line1\r\n" + "\x1b]5379;place;4401;1;20;10\x07" + "line2"
	if out != want {
		t.Fatalf("読み替え:\n got %q\nwant %q", out, want)
	}
	// 分割送信 (4096 文字ごと) の a=T
	big := []byte(strings.Repeat("x", 7000))
	out = string(f.translate([]byte("A" + kittyTransmit(big, 4411, 3, 2) + "B")))
	if out != "A\x1b]5379;place;4411;1;3;2\x07B" {
		t.Fatalf("a=T: %q", out)
	}
	rec := httptest.NewRecorder()
	img.ServeHTTP(rec, httptest.NewRequest("GET", "/ctimg/4411/1", nil))
	if rec.Code != 200 || rec.Body.Len() != len(big) {
		t.Fatalf("画像の取り出し: %d %d", rec.Code, rec.Body.Len())
	}
	out = string(f.translate([]byte(kittyDelete(4401))))
	if out != "\x1b]5379;del;4401\x07" {
		t.Fatalf("消す: %q", out)
	}
	rec = httptest.NewRecorder()
	img.ServeHTTP(rec, httptest.NewRequest("GET", "/ctimg/4401/1", nil))
	if rec.Code != 404 {
		t.Fatalf("消した画像は返さない: %d", rec.Code)
	}
	// Kitty の命令を含まない文字列はそのまま
	if s := string(f.translate([]byte("plain \x1b[31mred\x1b[0m"))); s != "plain \x1b[31mred\x1b[0m" {
		t.Fatalf("そのまま: %q", s)
	}
}

// termOut (画像の送り直し・消す処理) を GUI の書き込み先につないでも動くか
func TestTermOutWriterToGuiScreen(t *testing.T) {
	var got []string
	scr := &guiScreen{filter: newKittyFilter(newGuiImages()), send: func(s string) { got = append(got, s) }}
	o := newTermOutWriter(scr, 4401)
	o.setWant(true)
	o.setUpload("k1", kittyUpload([]byte("png1"), 4401))
	_, _ = o.Write([]byte("row " + kittyPlace(4401, 4, 2, 7)))
	o.setWant(false)
	_, _ = o.Write([]byte("next"))
	all := strings.Join(got, "|")
	if !strings.Contains(all, "\x1b]5379;place;4401;1;4;2\x07") || !strings.Contains(all, "\x1b]5379;del;4401\x07") {
		t.Fatalf("置く・消す: %q", all)
	}
	if strings.Contains(all, "\x1b_G") {
		t.Fatalf("Kitty の命令が窓へ漏れた: %q", all)
	}
}

// マウス: 一覧の行のクリック・2 回クリック・ホイール・右クリック
func TestMouseOnLists(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	dir := t.TempDir()
	for _, n := range []string{"a.txt", "b.txt", "c.txt"} {
		_ = os.WriteFile(filepath.Join(dir, n), []byte(n), 0o644)
	}
	_ = os.Mkdir(filepath.Join(dir, "sub"), 0o755)
	cfg := Config{Root: filepath.ToSlash(t.TempDir()), DryRun: true,
		HistoryFile: filepath.Join(t.TempDir(), "h.json"), StartLeft: filepath.ToSlash(dir), StartRight: filepath.ToSlash(dir)}
	m := newModel(cfg)
	m.w, m.h = 120, 30 // 2 画面 (3 列にはならない幅)
	tab := m.activeTab()
	for i := range tab.Panes {
		m.rebuildPaneRows(&tab.Panes[i], m.listHeight())
	}
	lp := &tab.Panes[0]
	rowOf := func(p *PaneState, name string) int {
		for i, r := range p.Rows {
			if !r.header && r.it.name == name {
				return i
			}
		}
		t.Fatalf("%s が一覧に無い", name)
		return -1
	}
	lw, _ := splitListWidths(m.w, tab.Ratio)
	yOf := func(p *PaneState, row int) int { return mouseHeaderLines + row - p.Off }

	// 右の画面の b.txt をクリック → 右の画面に移って b.txt を選ぶ
	rp := &tab.Panes[1]
	rb := rowOf(rp, "b.txt")
	m.handleMouse(tea.MouseMsg{X: lw + 5, Y: yOf(rp, rb), Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	if tab.Active != 1 || rp.Sel != rb {
		t.Fatalf("右の画面の b.txt を選ぶ: active=%d sel=%d want %d", tab.Active, rp.Sel, rb)
	}
	// 左の画面の sub を 2 回クリック → sub に入る
	ls := rowOf(lp, "sub")
	click := tea.MouseMsg{X: 3, Y: yOf(lp, ls), Button: tea.MouseButtonLeft, Action: tea.MouseActionPress}
	m.handleMouse(click)
	if tab.Active != 0 || lp.Sel != ls {
		t.Fatalf("左の画面の sub を選ぶ: active=%d sel=%d", tab.Active, lp.Sel)
	}
	m.handleMouse(click)
	if !strings.HasSuffix(filepath.ToSlash(lp.Dir), "/sub") {
		t.Fatalf("2 回クリックで sub に入る: %s", lp.Dir)
	}
	// 一覧の外 (ヘッダー) は何もしない
	if _, _, ok := m.listHit(3, 0); ok {
		t.Fatal("ヘッダーは一覧ではない")
	}
	// ホイールで右の画面を動かす
	before := rp.Sel
	m.handleMouse(tea.MouseMsg{X: lw + 5, Y: mouseHeaderLines, Button: tea.MouseButtonWheelUp, Action: tea.MouseActionPress})
	if tab.Active != 1 || rp.Sel >= before {
		t.Fatalf("ホイールで上へ: sel %d -> %d", before, rp.Sel)
	}
	// 右クリックで、その行を選んで OS のメニュー (ShellContextMenu。dry-run なので開かずに状態行に出る)
	rc := rowOf(rp, "c.txt")
	m.handleMouse(tea.MouseMsg{X: lw + 5, Y: yOf(rp, rc), Button: tea.MouseButtonRight, Action: tea.MouseActionPress})
	if rp.Sel != rc || !strings.Contains(m.status, "OS コンテキストメニュー") {
		t.Fatalf("右クリックで OS のメニュー: sel=%d want %d status=%q", rp.Sel, rc, m.status)
	}
	// ダイアログの上のホイールは ↑↓ キーと同じ (落ちない)
	m.executeCommandString("ContextMenu", false)
	if m.ov.kind == ovNone {
		t.Fatal("ContextMenu が開かない")
	}
	m.handleMouse(tea.MouseMsg{X: 10, Y: 10, Button: tea.MouseButtonWheelDown, Action: tea.MouseActionPress})
}

// Enter (OpenStandard) で画像のビューアを開くと、画像の準備が始まって表示される
func TestEnterOpensImageViewerWithImage(t *testing.T) {
	m := imageModel(t, "big.png")
	drive(m, nil)
	if it := m.current(); it == nil || it.name != "big.png" {
		t.Fatalf("big.png を選んでいない: %+v", it)
	}
	drive(m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.mode != ModeImageViewer {
		t.Fatalf("画像のビューアにならない: %v", m.mode)
	}
	v := m.View()
	if !m.frameImg || strings.Contains(v, "画像を準備中") {
		t.Fatalf("ビューアに画像が出ない (frameImg=%v)", m.frameImg)
	}
}
