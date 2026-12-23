package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func pathEditTestModel(t *testing.T) (*model, string) {
	t.Helper()
	t.Setenv("APPDATA", t.TempDir())
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "a.txt"), []byte("a"), 0o644)
	_ = os.Mkdir(filepath.Join(dir, "sub"), 0o755)
	cfg := Config{Root: filepath.ToSlash(t.TempDir()), DryRun: true,
		HistoryFile: filepath.Join(t.TempDir(), "h.json"), StartLeft: filepath.ToSlash(dir), StartRight: filepath.ToSlash(dir)}
	m := newModel(cfg)
	m.w, m.h = 120, 30
	tab := m.activeTab()
	for i := range tab.Panes {
		m.rebuildPaneRows(&tab.Panes[i], m.listHeight())
	}
	return m, normLocal(dir)
}

// pathEditEnter はパス欄に s を入れて Enter を押す
func pathEditEnter(m *model, s string) {
	m.pathEdit.input.SetValue(s)
	m.handleKey(tea.KeyMsg{Type: tea.KeyEnter})
}

func TestInputDirEditAndOpen(t *testing.T) {
	m, dir := pathEditTestModel(t)
	lp := &m.activeTab().Panes[0]

	// Ctrl+L で今の画面のパス欄の編集に入る。見出しに入力欄が出る
	m.handleKey(tea.KeyMsg{Type: tea.KeyCtrlL})
	if !m.pathEdit.on || m.pathEdit.pane != 0 || m.pathEdit.input.Value() != lp.DisplayURI() {
		t.Fatalf("Ctrl+L で編集に入る: on=%v pane=%d value=%q", m.pathEdit.on, m.pathEdit.pane, m.pathEdit.input.Value())
	}
	// 文字を打つと入力欄に入り、一覧のキー (j など) としては働かない
	sel := lp.Sel
	m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("j")})
	if !strings.HasSuffix(m.pathEdit.input.Value(), "j") || lp.Sel != sel {
		t.Fatalf("打った文字は入力欄へ: value=%q sel %d -> %d", m.pathEdit.input.Value(), sel, lp.Sel)
	}
	if h := m.header(); !strings.Contains(h[1], "j") {
		t.Fatalf("見出しの 2 行目に入力欄が出る: %q", h[1])
	}
	// Esc で取り消す (移らない)
	m.handleKey(tea.KeyMsg{Type: tea.KeyEsc})
	if m.pathEdit.on || !sameKey(lp.Dir, dir) {
		t.Fatalf("Esc で取り消す: on=%v dir=%s", m.pathEdit.on, lp.Dir)
	}

	// フォルダはそこへ移る
	m.handleKey(tea.KeyMsg{Type: tea.KeyCtrlL})
	pathEditEnter(m, dir+"/sub")
	if m.pathEdit.on || !sameKey(lp.Dir, dir+"/sub") {
		t.Fatalf("フォルダへ移る: on=%v dir=%s", m.pathEdit.on, lp.Dir)
	}

	// ファイルは親へ移ってカーソルを合わせる。エクスプローラーの「パスのコピー」の形 ("C:\...") も開ける
	m.handleKey(tea.KeyMsg{Type: tea.KeyCtrlL})
	pathEditEnter(m, `"`+nativePath(goos(), dir+"/a.txt")+`"`)
	if m.pathEdit.on || !sameKey(lp.Dir, dir) || !sameKey(lp.Pick, dir+"/a.txt") {
		t.Fatalf("ファイルは親へ移ってカーソル: on=%v dir=%s pick=%s", m.pathEdit.on, lp.Dir, lp.Pick)
	}

	// 無いパスは理由を出して移らない (編集は続く)
	m.handleKey(tea.KeyMsg{Type: tea.KeyCtrlL})
	pathEditEnter(m, dir+"/nope")
	if !m.pathEdit.on || !sameKey(lp.Dir, dir) || !strings.Contains(m.status, "見つかりません") {
		t.Fatalf("無いパス: on=%v dir=%s status=%q", m.pathEdit.on, lp.Dir, m.status)
	}
	m.handleKey(tea.KeyMsg{Type: tea.KeyEsc})

	// 環境変数 (%NAME%)・~・相対パス
	t.Setenv("NYANCLI_PATHEDIT_TEST", nativePath(goos(), dir))
	m.handleKey(tea.KeyMsg{Type: tea.KeyCtrlL})
	pathEditEnter(m, "%NYANCLI_PATHEDIT_TEST%/sub")
	if !sameKey(lp.Dir, dir+"/sub") {
		t.Fatalf("%%NAME%% を展開する: dir=%s", lp.Dir)
	}
	m.handleKey(tea.KeyMsg{Type: tea.KeyCtrlL})
	pathEditEnter(m, "..")
	if !sameKey(lp.Dir, dir) {
		t.Fatalf("相対パスは今のフォルダから: dir=%s", lp.Dir)
	}
	t.Setenv("USERPROFILE", filepath.FromSlash(dir))
	t.Setenv("HOME", filepath.FromSlash(dir))
	m.handleKey(tea.KeyMsg{Type: tea.KeyCtrlL})
	pathEditEnter(m, "~/sub")
	if !sameKey(lp.Dir, dir+"/sub") {
		t.Fatalf("~ はホーム: dir=%s", lp.Dir)
	}

	// :ChangeDir (引数なし) もパス欄の編集に入る
	m.executeCommandString("ChangeDir", false)
	if !m.pathEdit.on {
		t.Fatal(":ChangeDir (引数なし) でパス欄の編集に入る")
	}
	pathEditEnter(m, dir)
	if !sameKey(lp.Dir, dir) || lp.PathMask != "" {
		t.Fatalf(":ChangeDir の入力で移る: dir=%s mask=%q", lp.Dir, lp.PathMask)
	}
}

func TestInputDirMouse(t *testing.T) {
	m, dir := pathEditTestModel(t)
	tab := m.activeTab()
	lw, _ := splitListWidths(m.listsWidth(), tab.Ratio)

	// 右の画面のパス欄をクリック → 右の画面に移って編集に入る
	m.handleMouse(tea.MouseMsg{X: lw + 5, Y: 1, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	if !m.pathEdit.on || m.pathEdit.pane != 1 || tab.Active != 1 {
		t.Fatalf("右のパス欄をクリック: on=%v pane=%d active=%d", m.pathEdit.on, m.pathEdit.pane, tab.Active)
	}
	// 長いパスは末尾 (カーソルのある所) が見え、行の幅に収まる
	uri := tab.Panes[1].DisplayURI()
	if h := ansi.Strip(m.header()[1]); !strings.HasSuffix(strings.TrimRight(h, " "), uri[len(uri)-20:]) || ansi.StringWidth(h) != m.w {
		t.Fatalf("右のパス欄に入力欄 (末尾が見える): %q", h)
	}
	pathEditEnter(m, dir+"/sub")
	if !sameKey(tab.Panes[1].Dir, dir+"/sub") || !sameKey(tab.Panes[0].Dir, dir) {
		t.Fatalf("右の画面だけ移る: L=%s R=%s", tab.Panes[0].Dir, tab.Panes[1].Dir)
	}

	// 左のパス欄をクリックして編集中に、一覧をクリック → 取り消す
	m.handleMouse(tea.MouseMsg{X: 3, Y: 1, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	if !m.pathEdit.on || m.pathEdit.pane != 0 || tab.Active != 0 {
		t.Fatalf("左のパス欄をクリック: on=%v pane=%d active=%d", m.pathEdit.on, m.pathEdit.pane, tab.Active)
	}
	m.handleMouse(tea.MouseMsg{X: 3, Y: mouseHeaderLines + 1, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	if m.pathEdit.on {
		t.Fatal("一覧をクリックしたら編集を取り消す")
	}
}

func TestExpandPercentEnv(t *testing.T) {
	t.Setenv("NYANCLI_PE", "X")
	for in, want := range map[string]string{
		"%NYANCLI_PE%/a":           "X/a",
		"%NYANCLI_PE_NONE%/a":      "%NYANCLI_PE_NONE%/a",
		"100%/a":                   "100%/a",
		"%NYANCLI_PE%%NYANCLI_PE%": "XX",
	} {
		if got := expandPercentEnv(in); got != want {
			t.Errorf("expandPercentEnv(%q) = %q, want %q", in, got, want)
		}
	}
}
