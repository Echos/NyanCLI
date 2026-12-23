package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// fakeClipboard はクリップボードの文字を s に差し替える (読んだ回数を数える)
func fakeClipboard(t *testing.T, s string) *int {
	t.Helper()
	n := 0
	orig := clipboardTextReader
	clipboardTextReader = func() (string, error) { n++; return s, nil }
	t.Cleanup(func() { clipboardTextReader = orig })
	return &n
}

// pasteFields は文字の入力欄を開く操作 (欄ごと)
var pasteFields = []struct {
	name string
	open func(m *model)
}{
	{"RenameDlg", func(m *model) { pasteSelectFile(m, "a.txt"); m.executeCommandString("RenameDlg", false) }},
	{"NewFile", func(m *model) { m.executeCommandString("NewFile", false) }},
	{"CreateDir", func(m *model) { m.executeCommandString("CreateDir", false) }},
	{"InputDir", func(m *model) { m.handleKey(tea.KeyMsg{Type: tea.KeyCtrlL}) }},
	{"IncSearch", func(m *model) { m.executeCommandString("IncSearch", false) }},
	{"CommandLine", func(m *model) { m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(":")}) }},
	{"FindFileDlg", func(m *model) { m.executeCommandString("FindFileDlg", false) }},
}

// pasteWays は貼り付けの操作
var pasteWays = []struct {
	name string
	do   func(m *model)
}{
	{"Ctrl+V", func(m *model) { m.handleKey(tea.KeyMsg{Type: tea.KeyCtrlV}) }},
	{"Shift+Insert", func(m *model) { m.Update(guiKeyToMsg(guiKeyEvent{Key: "Insert", Code: "Insert", Shift: true})) }},
	{"右クリック", func(m *model) {
		m.handleMouse(tea.MouseMsg{X: 40, Y: 12, Button: tea.MouseButtonRight, Action: tea.MouseActionPress})
	}},
}

func pasteSelectFile(m *model, name string) {
	p := m.activePane()
	for i, r := range p.Rows {
		if !r.header && r.it.name == name {
			p.setSel(i, m.listHeight())
			return
		}
	}
}

// openPasteField は欄を開き、中身を空にする
func openPasteField(t *testing.T, m *model, open func(m *model)) {
	t.Helper()
	open(m)
	in := m.activeTextInput()
	if in == nil {
		t.Fatalf("入力欄が開いていない: ov=%v mode=%v pathEdit=%v", m.ov.kind, m.mode, m.pathEdit.on)
	}
	in.SetValue("")
}

func TestPasteIntoEveryTextInput(t *testing.T) {
	const clip = `貼り付け C:\作業\長い名前.txt`
	for _, f := range pasteFields {
		for _, w := range pasteWays {
			t.Run(f.name+"/"+w.name, func(t *testing.T) {
				m, _ := pathEditTestModel(t)
				fakeClipboard(t, clip)
				openPasteField(t, m, f.open)
				w.do(m)
				in := m.activeTextInput()
				if in == nil || in.Value() != clip {
					v := "(欄が閉じた)"
					if in != nil {
						v = in.Value()
					}
					t.Fatalf("貼れていない: %q (status=%q)", v, m.status)
				}
			})
		}
	}
}

func TestPasteMultiLineTakesFirstLine(t *testing.T) {
	m, _ := pathEditTestModel(t)
	fakeClipboard(t, "\r\n一行目の名前\r\n二行目\r\n")
	openPasteField(t, m, pasteFields[0].open)
	m.handleKey(tea.KeyMsg{Type: tea.KeyCtrlV})
	if got := m.activeTextInput().Value(); got != "一行目の名前" {
		t.Fatalf("1 行目だけ: %q", got)
	}
	if !strings.Contains(m.status, "1 行目だけ") {
		t.Fatalf("案内が出る: %q", m.status)
	}
	if m.ov.kind == ovNone {
		t.Fatal("改行で確定してはいけない (欄が閉じた)")
	}
}

func TestPasteTrailingNewlineAndCursor(t *testing.T) {
	m, _ := pathEditTestModel(t)
	fakeClipboard(t, "abc\r\n")
	openPasteField(t, m, pasteFields[3].open) // パス欄
	m.pathEdit.input.SetValue("C:/x/")
	m.pathEdit.input.CursorEnd()
	m.handleKey(tea.KeyMsg{Type: tea.KeyCtrlV})
	if got := m.pathEdit.input.Value(); got != "C:/x/abc" {
		t.Fatalf("末尾の改行は外してカーソルの位置に入る: %q", got)
	}
	if strings.Contains(m.status, "1 行目") {
		t.Fatalf("1 行なので案内は出ない: %q", m.status)
	}
}

func TestPasteLongPathIntoPathEdit(t *testing.T) {
	m, _ := pathEditTestModel(t)
	long := "C:/" + strings.Repeat("とても長いフォルダ名/", 40) + "end"
	fakeClipboard(t, long)
	openPasteField(t, m, pasteFields[3].open)
	m.handleKey(tea.KeyMsg{Type: tea.KeyCtrlV})
	if got := m.pathEdit.input.Value(); got != long {
		t.Fatalf("長いパスも全部入る: %d 文字 / %d 文字", len([]rune(got)), len([]rune(long)))
	}
	if h := m.header(); !strings.Contains(h[1], "end") {
		t.Fatalf("カーソル (末尾) が見える: %q", h[1])
	}
}

// 窓・端末が「貼り付け」として送ってきた文字 (xterm.js の貼り付けなど) も 1 行にする
func TestBracketedPasteIsOneLine(t *testing.T) {
	m, _ := pathEditTestModel(t)
	openPasteField(t, m, pasteFields[0].open)
	for _, msg := range guiTextToMsgs("\x1b[200~name1\r\nname2\x1b[201~") {
		m.Update(msg)
	}
	if got := m.activeTextInput().Value(); got != "name1" || m.ov.kind == ovNone {
		t.Fatalf("1 行目だけ・確定しない: %q ov=%v", got, m.ov.kind)
	}
}

func TestPasteEmptyClipboard(t *testing.T) {
	m, _ := pathEditTestModel(t)
	fakeClipboard(t, "")
	openPasteField(t, m, pasteFields[0].open)
	m.handleKey(tea.KeyMsg{Type: tea.KeyCtrlV})
	if m.activeTextInput().Value() != "" || !strings.Contains(m.status, "文字がありません") {
		t.Fatalf("空のときは理由を出す: %q", m.status)
	}
}

// 入力欄が無いときの Ctrl+V は、ファイルの貼り付け (Paste)。右クリックは OS のメニュー
func TestPasteKeysOutsideInputUnchanged(t *testing.T) {
	m, _ := pathEditTestModel(t)
	n := fakeClipboard(t, "x")
	m.handleKey(tea.KeyMsg{Type: tea.KeyCtrlV})
	if *n != 0 {
		t.Fatalf("ファイラーの Ctrl+V で文字のクリップボードを読んではいけない")
	}
	// パス欄の編集中は、右クリックで編集を取り消さず貼る
	m.handleKey(tea.KeyMsg{Type: tea.KeyCtrlL})
	m.handleMouse(tea.MouseMsg{X: 5, Y: 20, Button: tea.MouseButtonRight, Action: tea.MouseActionPress})
	if !m.pathEdit.on || !strings.HasSuffix(m.pathEdit.input.Value(), "x") {
		t.Fatalf("編集中の右クリックは貼り付け: on=%v value=%q", m.pathEdit.on, m.pathEdit.input.Value())
	}
}

func TestNewTextInputPasteKeyOff(t *testing.T) {
	ti := newTextInput()
	if ti.KeyMap.Paste.Enabled() {
		t.Fatal("textinput の Ctrl+V は止める (結果が欄に届かないため。handleKey が貼る)")
	}
}

func TestPasteLine(t *testing.T) {
	for _, c := range []struct {
		in, want string
		multi    bool
	}{
		{"abc", "abc", false},
		{"abc\n", "abc", false},
		{"abc\r\n\r\n", "abc", false},
		{"a\rb", "a", true},
		{"\n\n  \nx\ny", "x", true},
		{"\n \n", "", true},
	} {
		got, multi := pasteLine(c.in)
		if got != c.want || multi != c.multi {
			t.Errorf("pasteLine(%q) = %q,%v; want %q,%v", c.in, got, multi, c.want, c.multi)
		}
	}
}

// 端末版のマウス (パス欄のクリックで編集など) は既定でオン。[general] tui_mouse = false で切れる
func TestTUIMouseSetting(t *testing.T) {
	tmp := t.TempDir()
	if c, _ := loadAppConfig(tmp, filepath.Join(tmp, "none.toml")); !c.General.TUIMouse {
		t.Fatal("既定はオン")
	}
	f := filepath.Join(tmp, "nyancli.toml")
	_ = os.WriteFile(f, []byte("[general]\ntui_mouse = false\n"), 0o644)
	c, warns := loadAppConfig(tmp, f)
	if len(warns) != 0 || c.General.TUIMouse {
		t.Fatalf("tui_mouse = false: %v warns=%v", c.General.TUIMouse, warns)
	}
}

// パス欄の 1 回の左クリックで、そのパス欄の編集に入る (端末版も同じ handleMouse を通る)
func TestPathBarSingleClickEdits(t *testing.T) {
	m, _ := pathEditTestModel(t)
	for _, x := range []int{3, 30, 100} {
		m.cancelPathEdit("")
		m.handleMouse(tea.MouseMsg{X: x, Y: 1, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
		if !m.pathEdit.on {
			t.Fatalf("x=%d: 1 回のクリックで編集に入る", x)
		}
		// 離したとき (端末版はリリースも届く) に取り消さない
		m.handleMouse(tea.MouseMsg{X: x, Y: 1, Button: tea.MouseButtonLeft, Action: tea.MouseActionRelease})
		if !m.pathEdit.on {
			t.Fatalf("x=%d: ボタンを離しても編集が続く", x)
		}
	}
}
