package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"golang.org/x/text/encoding/japanese"
)

func TestNormLocal(t *testing.T) {
	if runtime.GOOS != "windows" {
		if got := normLocal("/home/x/a b"); got != "/home/x/a b" {
			t.Errorf("normLocal = %q", got)
		}
		return
	}
	cases := map[string]string{
		`C:\Users\x\dev`:            "C:/Users/x/dev",
		"C:/Users/x/dev":            "C:/Users/x/dev",
		"/c/Users/x/dev":            "C:/Users/x/dev",
		"/cygdrive/d/work/資料":       "D:/work/資料",
		"/c":                        "C:/",
		"SOME-DIR":                  "SOME-DIR",
		"  C:\\Users\\x\\notes.md ": "C:/Users/x/notes.md",
	}
	for in, want := range cases {
		if got := normLocal(in); got != want {
			t.Errorf("normLocal(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestDecodeText(t *testing.T) {
	sjis, _ := japanese.ShiftJIS.NewEncoder().Bytes([]byte("日本語のログ\r\nline2"))
	u16 := []byte{0xff, 0xfe}
	for _, c := range utf16.Encode([]rune("ログ UTF-16\n")) {
		u16 = append(u16, byte(c), byte(c>>8))
	}
	full := []byte("あいう")
	cases := []struct {
		name      string
		in        []byte
		truncated bool
		wantOK    bool
		wantEnc   string
		wantHas   string
	}{
		{"utf8", []byte("こんにちは\nabc"), false, true, "UTF-8", "こんにちは"},
		{"bom", append([]byte{0xef, 0xbb, 0xbf}, "あ"...), false, true, "UTF-8 (BOM)", "あ"},
		{"utf16", u16, false, true, "UTF-16", "ログ UTF-16"},
		{"cp932", sjis, false, true, "cp932", "日本語のログ"},
		{"nul", []byte("PK\x03\x04\x00\x00abc"), false, false, "", ""},
		{"binary", []byte{0x89, 'P', 'N', 'G', 0x1a, 0x0b, 0xff, 0xfe, 0x80}, false, false, "", ""},
		// 先頭だけ読んで文字の途中で切れても、UTF-8 として扱う
		{"cut", full[:len(full)-1], true, true, "UTF-8", "あい"},
		// 多くが UTF-8 で不正なバイトが少しなら、cp932 とは見ずに UTF-8 として読む
		{"mostly-utf8", append([]byte(strings.Repeat("日本語", 5)), 0xff), false, true, "UTF-8 (一部不正)", "日本語日本語"},
	}
	for _, c := range cases {
		text, enc, ok := decodeText(c.in, c.truncated)
		if ok != c.wantOK || enc != c.wantEnc || (c.wantHas != "" && !strings.Contains(text, c.wantHas)) {
			t.Errorf("%s: decodeText = %q %q %v", c.name, text, enc, ok)
		}
	}
}

func TestBuildPreview(t *testing.T) {
	now := time.Now()
	// Markdown: 見出し・コードブロック・表の区切り
	md := "# 題\n本文\n## 節\n```go\n# not heading\n```\n> 引用\n|a|b|\n|---|---|\n"
	p := buildPreview("x.md", int64(len(md)), now, []byte(md))
	want := []int{stH1, stPlain, stH2, stDim, stCode, stDim, stQuote, stPlain, stDim}
	if p.kind != "text" || len(p.lines) != len(want) {
		t.Fatalf("md: kind=%s lines=%d", p.kind, len(p.lines))
	}
	for i, w := range want {
		if p.lines[i].style != w {
			t.Errorf("md line %d (%q) style = %d, want %d", i, p.lines[i].text, p.lines[i].style, w)
		}
	}
	// ANSI の色・制御文字は除く (端末を壊さない)
	log := "\x1b[31mERROR\x1b[0m\ttab\x07bell\r\nnext"
	p = buildPreview("a.log", int64(len(log)), now, []byte(log))
	if p.lines[0].text != "ERROR    tabbell" || p.lines[1].text != "next" {
		t.Errorf("log: %q", p.lines)
	}
	// JSON は 1 行なら整形する
	js := `{"a":1,"b":[1,2]}`
	p = buildPreview("a.json", int64(len(js)), now, []byte(js))
	if len(p.lines) < 5 {
		t.Errorf("json not indented: %v", p.lines)
	}
	// xlsx・pptx 等は中身を出さず、種類・大きさ・日時だけ
	for _, n := range []string{"a.xlsx", "b.PPTX", "c.docx", "d.pdf"} {
		p = buildPreview(n, 123456, now, []byte("PK\x03\x04..."))
		if p.kind != "binary" || len(p.lines) != 0 || !strings.Contains(p.info, "120.6 KB") || !strings.Contains(p.info, "更新") {
			t.Errorf("%s: %+v", n, p)
		}
	}
	// 大きいファイルは先頭だけ (注記が付く)
	big := strings.Repeat("行\n", 10)
	p = buildPreview("big.txt", 5*1024*1024, now, []byte(big))
	if !strings.Contains(p.info, "先頭") || !strings.Contains(p.info, "のみ") {
		t.Errorf("truncated note missing: %q", p.info)
	}
	// 行数の上限
	many := strings.Repeat("x\n", previewLines+50)
	p = buildPreview("m.txt", int64(len(many)), now, []byte(many))
	if len(p.lines) != previewLines || !strings.Contains(p.info, "行のみ") {
		t.Errorf("lines=%d info=%q", len(p.lines), p.info)
	}
}

func TestLoadPreviewLocal(t *testing.T) {
	dir := t.TempDir()
	cfg := Config{}
	txt := filepath.Join(dir, "メモ.md")
	os.WriteFile(txt, []byte("# 見出し\n本文"), 0o644)
	it := item{kind: itFile, machine: "local", path: filepath.ToSlash(txt), name: "メモ.md"}
	if p := loadPreview(cfg, it); p.kind != "text" || p.lines[0].style != stH1 {
		t.Errorf("text: %+v", p)
	}
	it.path = filepath.ToSlash(filepath.Join(dir, "none.md"))
	if p := loadPreview(cfg, it); p.kind != "missing" {
		t.Errorf("missing: %+v", p)
	}
	// 64 KB を超えるファイルは先頭だけ
	bigp := filepath.Join(dir, "big.log")
	os.WriteFile(bigp, []byte(strings.Repeat("0123456789\n", 20000)), 0o644)
	p := loadPreview(cfg, item{kind: itFile, machine: "local", path: filepath.ToSlash(bigp), name: "big.log"})
	if p.kind != "text" || !strings.Contains(p.info, "先頭 64.0 KB のみ") {
		t.Errorf("big: %q", p.info)
	}
}

func TestHardWrap(t *testing.T) {
	for _, w := range []int{2, 3, 7, 10, 30} {
		for _, s := range []string{"あいうえお漢字かな混じりABC  def", "    indented line", strings.Repeat("あ", 25)} {
			lines := hardWrap(s, w)
			if strings.Join(lines, "") != s {
				t.Errorf("w=%d: 結合が元と違う: %q", w, lines)
			}
			for _, l := range lines {
				if ansi.StringWidth(l) > max(w, 2) {
					t.Errorf("w=%d: 幅超過 %q (%d)", w, l, ansi.StringWidth(l))
				}
			}
		}
	}
}

func TestOpenSpec(t *testing.T) {
	none := func(string) bool { return false }
	only := func(names ...string) func(string) bool {
		return func(n string) bool {
			for _, x := range names {
				if x == n {
					return true
				}
			}
			return false
		}
	}
	s, err := openSpecFor("windows", `C:/Users/x/資料 一式/a&b.xlsx`, false, false, none)
	if err != nil || s.name != "explorer.exe" || len(s.args) != 1 || s.args[0] != `C:\Users\x\資料 一式\a&b.xlsx` {
		t.Errorf("windows open: %+v %v", s, err)
	}
	s, _ = openSpecFor("windows", "C:/a b/c.txt", true, false, none)
	if s.raw != `explorer.exe /select,"C:\a b\c.txt"` {
		t.Errorf("windows reveal: %+v", s)
	}
	s, _ = openSpecFor("windows", "C:/a b", true, true, none)
	if s.raw != "" || s.args[0] != `C:\a b` {
		t.Errorf("windows reveal dir: %+v", s)
	}
	s, _ = openSpecFor("darwin", "/Users/x/a.pdf", false, false, none)
	if s.name != "open" || s.args[0] != "/Users/x/a.pdf" {
		t.Errorf("darwin: %+v", s)
	}
	s, _ = openSpecFor("darwin", "/Users/x/a.pdf", true, false, none)
	if s.name != "open" || s.args[0] != "-R" {
		t.Errorf("darwin reveal: %+v", s)
	}
	s, err = openSpecFor("linux", "/home/x/a.md", false, false, only("xdg-open"))
	if err != nil || s.name != "xdg-open" || s.args[0] != "/home/x/a.md" {
		t.Errorf("linux: %+v %v", s, err)
	}
	s, _ = openSpecFor("linux", "/home/x/a.md", true, false, only("xdg-open"))
	if s.args[0] != "/home/x" {
		t.Errorf("linux reveal は親フォルダ: %+v", s)
	}
	s, _ = openSpecFor("linux", "/home/x/a.md", false, false, only("gio"))
	if s.name != "gio" || s.args[0] != "open" {
		t.Errorf("linux gio: %+v", s)
	}
	if _, err := openSpecFor("linux", "/x", false, false, none); err == nil {
		t.Error("開くコマンドが無いときはエラー")
	}
}

func TestClipSpec(t *testing.T) {
	s, in, err := clipSpec("windows", "C:\\資料", nil, false)
	if err != nil || s.name != "clip.exe" || in[0] != 0xff || in[1] != 0xfe || len(in) != 2+2*len([]rune("C:\\資料")) {
		t.Errorf("windows clip: %+v %v %v", s, in, err)
	}
	s, in, _ = clipSpec("darwin", "x", nil, false)
	if s.name != "pbcopy" || string(in) != "x" {
		t.Errorf("darwin clip: %+v", s)
	}
	s, _, err = clipSpec("linux", "x", func(n string) bool { return n == "xclip" }, false)
	if err != nil || s.name != "xclip" {
		t.Errorf("linux clip: %+v %v", s, err)
	}
	s, _, _ = clipSpec("linux", "x", func(n string) bool { return n == "clip.exe" }, true)
	if s.name != "clip.exe" {
		t.Errorf("wsl clip: %+v", s)
	}
	if _, _, err = clipSpec("linux", "x", func(string) bool { return false }, false); err == nil {
		t.Error("コマンドが無いときはエラー")
	}
}

func TestShQuote(t *testing.T) {
	if got := shQuote("/home/x/it's a file"); got != `'/home/x/it'\''s a file'` {
		t.Errorf("shQuote = %s", got)
	}
}

func TestCachePath(t *testing.T) {
	cfg := Config{Root: "C:/data"}
	a := cfg.cachePath(item{name: "a b.md", machine: "server1", path: "/x/a b.md"})
	if b := filepath.Base(a); !strings.HasPrefix(b, "server1-") || !strings.HasSuffix(b, "-a_b.md") || filepath.Base(filepath.Dir(a)) != "view-cache" {
		t.Errorf("cachePath = %s", a)
	}
	if b := cfg.cachePath(item{name: "a b.md", machine: "server1", path: "/y/a b.md"}); a == b {
		t.Errorf("別のフォルダの同じ名前のファイルが重なる: %s", b)
	}
}

func TestExecutable(t *testing.T) {
	for n, want := range map[string]bool{"a.bat": true, "A.PS1": true, "x.sh": true, "a.md": false, "b.xlsx": false, "c.exe": true} {
		if isExecutable(n) != want {
			t.Errorf("isExecutable(%s) = %v", n, !want)
		}
	}
}

// ---- 画面の動き ----

func testModel(t *testing.T) (*model, string) {
	t.Helper()
	root := t.TempDir()
	proj := filepath.Join(root, "proj")
	os.MkdirAll(filepath.Join(proj, "notes", "sub"), 0o755)
	os.WriteFile(filepath.Join(proj, "notes", "a.md"), []byte("# a"), 0o644)
	os.WriteFile(filepath.Join(proj, "notes", "sub", "b.txt"), []byte("b"), 0o644)
	os.WriteFile(filepath.Join(proj, "top.txt"), []byte("top"), 0o644)
	os.WriteFile(filepath.Join(proj, ".hidden"), []byte("h"), 0o644)
	os.MkdirAll(filepath.Join(root, "state"), 0o755)
	m := newModel(Config{Root: filepath.ToSlash(root), StartLeft: filepath.ToSlash(proj), StartRight: filepath.ToSlash(proj)})
	showFound(m, &m.tabs[0].Panes[0], filepath.Join(proj, "gone.md"), filepath.Join(proj, "notes", "a.md"), filepath.Join(proj, "top.txt"))
	m.w, m.h = 120, 30
	m.rebuild()
	return m, filepath.ToSlash(proj)
}

// showFound は画面 p を、paths を並べた検索結果の一覧にする
func showFound(m *model, p *PaneState, paths ...string) {
	p.Kind, p.Machine, p.Dir = ProvFind, "local", "@find:test"
	p.Hist, p.HistIdx = nil, -1
	p.Entries = nil
	for _, s := range paths {
		it := item{kind: itFile, machine: "local", path: filepath.ToSlash(s), name: filepath.Base(s)}
		if fi, err := os.Stat(s); err != nil {
			it.missing = true
		} else {
			it.size, it.mtime, it.hasStat = fi.Size(), fi.ModTime(), true
		}
		p.Entries = append(p.Entries, it)
	}
	p.Sel, p.SelKey = -1, ""
	m.rebuildPaneRows(p, m.listHeight())
	m.previewSync()
}

func rowTexts(m *model) []string {
	var out []string
	for _, r := range m.activePane().Rows {
		switch {
		case r.header:
			out = append(out, "# "+r.text)
		default:
			out = append(out, r.it.name)
		}
	}
	return out
}

func TestFoundListView(t *testing.T) {
	m, _ := testModel(t)
	got := strings.Join(rowTexts(m), "|")
	if got != "# @find:test|gone.md|a.md|top.txt" {
		t.Fatalf("rows = %s", got)
	}
	if m.current().name != "gone.md" || !m.current().missing {
		t.Errorf("先頭の項目が選ばれていない: %+v", m.current())
	}
	m.moveSel(1)
	if m.current().name != "a.md" {
		t.Errorf("down: %v", m.current().name)
	}
	m.moveSel(1)
	if m.current().name != "top.txt" {
		t.Errorf("down 2: %v", m.current().name)
	}
	m.appCfg.General.LoopCursor = false
	m.moveSel(1) // 端で止まる
	if m.current().name != "top.txt" {
		t.Errorf("末尾で止まる: %v", m.current().name)
	}
	m.selectEdge(false)
	if m.current().name != "gone.md" {
		t.Errorf("home: %v", m.current().name)
	}
	// インクリメンタル絞り込み
	m.mode = ModeIncSearch
	m.incFilterMask = true
	m.incQuery = "proj top"
	m.rebuild()
	if got := strings.Join(rowTexts(m), "|"); got != "# @find:test|top.txt" || m.current().name != "top.txt" {
		t.Errorf("filter rows = %s", got)
	}
	m.incQuery = "ない言葉"
	m.rebuild()
	if len(m.activePane().Rows) != 1 || m.current() != nil {
		t.Errorf("絞り込みで 0 件: %v", rowTexts(m))
	}
	// どの描画でも落ちない
	m.View()
}

func TestFoldersView(t *testing.T) {
	m, proj := testModel(t)
	p := m.activePane()
	p.Entries = []item{
		{kind: itDir, machine: "local", path: proj, name: "proj"},
		{kind: itDir, machine: "local", name: "unknown", noEnter: true},
	}
	p.SelKey = ""
	m.rebuild()
	m.selectEdge(true)
	if cmd := m.activate(*m.current()); cmd != nil || !m.statusErr {
		t.Errorf("入れないときは理由を出す: %q", m.status)
	}
	m.selectEdge(false)
	cmd := m.activate(*m.current())
	if cmd == nil || !p.Kind.IsDir() {
		t.Fatal("フォルダに入れない")
	}
	// 実際の動きと同じく、読み込みの間にも描き直す (選択位置が失われないこと)
	m.rebuild()
	m.Update(cmd())
	// 「..」・フォルダ (notes) が先、ファイルは名前順、. で始まるものは出さない (設定切替時)。入った直後は最初の項目を選ぶ
	p.ShowHidden = false
	_ = m.loadPaneDir(p, "first")
	m.Update(m.loadPaneDir(p, "first")())
	if got := strings.Join(rowTexts(m), "|"); got != "..|notes|top.txt" {
		t.Fatalf("browse rows = %s", got)
	}
	if m.current().name != "notes" || m.current().kind != itDir {
		t.Fatalf("入った直後は最初の項目 (notes) を選ぶ: %+v", m.current())
	}
	cmd = m.activate(*m.current())
	m.rebuild()
	m.Update(cmd())
	if got := strings.Join(rowTexts(m), "|"); got != "..|sub|a.md" || m.current().name != "sub" {
		t.Fatalf("notes rows = %s cur=%+v", got, m.current())
	}
	// 一つ上へ戻ると、出てきたフォルダが選ばれている
	m.moveSel(1)
	cmd = m.goUp()
	m.rebuild()
	m.Update(cmd())
	if m.current().name != "notes" || p.Dir != proj {
		t.Errorf("戻ったあと notes を選ぶ: %+v dir=%s", m.current(), p.Dir)
	}
	// 頂点からさらに上へは、元の一覧へ
	m.goUp()
	m.rebuild()
	if p.Kind != ProvFind || m.current() == nil || m.current().name != "proj" {
		t.Errorf("元の一覧に戻る: kind=%d cur=%+v", p.Kind, m.current())
	}
	m.View()
}

func TestOpenConfirmAndDryRun(t *testing.T) {
	m, proj := testModel(t)
	m.cfg.DryRun = true
	script := item{kind: itFile, machine: "local", path: proj + "/run.bat", name: "run.bat"}
	if cmd := m.startOpenOS(script, false); cmd != nil || m.ov.kind != ovConfirm {
		t.Fatal("スクリプトは確認が先")
	}
	m.handleKey(keyRune('n'))
	if m.ov.kind != ovNone || m.acting {
		t.Error("n で取り消し")
	}
	// 一覧にあるがファイルがないもの
	m.selectEdge(false)
	if cmd := m.activate(*m.current()); cmd != nil || !m.statusErr || !strings.Contains(m.status, "ファイルがない") {
		t.Errorf("missing: %q", m.status)
	}
	// テキストファイルは Enter で内蔵テキストビューア (V) を開く
	m.moveSel(1)
	if cmd := m.activate(*m.current()); cmd != nil || m.mode != ModeTextViewer {
		t.Errorf("テキストは Enter で内蔵ビューアを開く: mode=%v", m.mode)
	}
	m.setMode(ModeFiler)
	// OS アプリで開く (OpenByWin / dry-run) はバイナリや明示指定でコマンドを表示する
	pdf := item{kind: itFile, machine: "local", path: proj + "/notes/doc.pdf", name: "doc.pdf"}
	if cmd := m.activate(pdf); cmd != nil || !strings.Contains(m.status, "[dry-run]") {
		t.Errorf("binary dry-run status = %q", m.status)
	}
	if runtime.GOOS == "windows" && !strings.Contains(m.status, "explorer.exe ") {
		t.Errorf("windows open dry-run status = %q", m.status)
	}
}

func keyRune(r rune) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}} }

// リモートの試験。実際に ssh で繋ぐので、環境変数で指定したときだけ動かす:
//
//	NYANCLI_TEST_MACHINE=wsl NYANCLI_TEST_FILE=/tmp/x.md NYANCLI_TEST_DIR=/home/me go test -run Remote
func TestRemote(t *testing.T) {
	machine, file, dir := os.Getenv("NYANCLI_TEST_MACHINE"), os.Getenv("NYANCLI_TEST_FILE"), os.Getenv("NYANCLI_TEST_DIR")
	if machine == "" || file == "" {
		t.Skip("NYANCLI_TEST_MACHINE・NYANCLI_TEST_FILE が未設定")
	}
	cfg := Config{Root: filepath.ToSlash(t.TempDir()), SSH: findSSH()}
	head, size, mt, err := cfg.remoteHead(machine, file, previewBytes)
	if err != nil || size <= 0 || len(head) == 0 || mt.IsZero() {
		t.Fatalf("remoteHead: %v size=%d mt=%v len=%d", err, size, mt, len(head))
	}
	p := loadPreview(cfg, item{kind: itFile, machine: machine, path: file, name: filepath.Base(file)})
	if p.kind != "text" || len(p.lines) == 0 {
		t.Errorf("preview: %+v", p)
	}
	if _, _, _, err := cfg.remoteHead(machine, file+".none", 100); err == nil {
		t.Error("無いファイルはエラー")
	}
	it := item{kind: itFile, machine: machine, path: file, name: filepath.Base(file)}
	lp, err := cfg.fetchRemote(it)
	if err != nil {
		t.Fatalf("fetchRemote: %v", err)
	}
	b, _ := os.ReadFile(lp)
	if int64(len(b)) != size {
		t.Errorf("写したファイルの大きさ %d, want %d", len(b), size)
	}
	if dir != "" {
		items, err := cfg.remoteList(machine, dir)
		if err != nil || len(items) == 0 {
			t.Errorf("remoteList: %v %d", err, len(items))
		}
	}
}

func TestRenderMarkdown(t *testing.T) {
	src := "# 見出し\n\n" + strings.Repeat("日本語の長い段落で空白がありません。", 8) + "\n\n- 項目1\n- **強調**\n\n```go\nfunc main() {}\n```\n\n| a | b |\n|---|---|\n| 1 | 2 |\n"
	for _, dark := range []bool{true, false} {
		for _, w := range []int{20, 40, 77} {
			lines, err := renderMarkdown(src, w, dark)
			if err != nil {
				t.Fatalf("w=%d: %v", w, err)
			}
			all := ansi.Strip(strings.Join(lines, "\n"))
			for _, want := range []string{"見出し", "項目1", "強調", "func main"} {
				if !strings.Contains(all, want) {
					t.Errorf("w=%d: %q が無い", w, want)
				}
			}
			if strings.Contains(all, "**") || strings.Contains(all, "```") {
				t.Errorf("w=%d: 記法が残っている", w)
			}
			for _, l := range lines {
				if ansi.StringWidth(l) > w {
					t.Errorf("w=%d: 幅超過 %d %q", w, ansi.StringWidth(l), ansi.Strip(l))
				}
			}
		}
	}
}

// 色はすべて true color (#RRGGBB)。番号の色は端末の配色で置き換わるため使わない
func TestColorsAreTrueColor(t *testing.T) {
	check := func(name string, c lipgloss.AdaptiveColor) {
		for _, v := range []string{c.Dark, c.Light} {
			if len(v) != 7 || v[0] != '#' {
				t.Errorf("%s: true color ではない: %q", name, v)
			}
		}
	}
	for k, c := range statusColors {
		check("status "+k, c)
	}
	for k, c := range kindColors {
		check(fmt.Sprint("kind ", k), c)
	}
	for i, c := range []lipgloss.AdaptiveColor{cSub, cErr, cNote, cWait, cBand, cSelBg, cSelFg, cBandFg} {
		check(fmt.Sprint("color ", i), c)
	}
	st := mdStyle(true)
	for _, c := range []*string{st.Document.Color, st.H1.Color, st.H1.BackgroundColor, st.H2.Color, st.Code.Color, st.Code.BackgroundColor, st.Link.Color} {
		if c == nil || (*c)[0] != '#' {
			t.Errorf("markdown の色が true color ではない: %v", c)
		}
	}
}

func TestFileType(t *testing.T) {
	cases := map[string]fkind{"a.md": fkMarkdown, "b.XLSX": fkOffice, "c.go": fkSource, "d.json": fkData, "e.pdf": fkPDF,
		"f.png": fkImage, "g.zip": fkArchive, "h.exe": fkExec, "i.ps1": fkScript, "j.log": fkText, "noext": fkOther, ".gitignore": fkData}
	for n, want := range cases {
		ft := fileType(item{kind: itFile, name: n})
		if ft.kind != want {
			t.Errorf("%s: kind=%d want %d", n, ft.kind, want)
		}
		if ansi.StringWidth(ft.icon) != 1 {
			t.Errorf("%s: アイコンの幅が 1 でない: %d", n, ansi.StringWidth(ft.icon))
		}
	}
	if fileType(item{kind: itDir, name: "x"}).kind != fkDir || fileType(item{kind: itUp}).icon != icUp {
		t.Error("フォルダ")
	}
	for ext, ft := range extTypes {
		if ansi.StringWidth(ft.icon) != 1 {
			t.Errorf("%s: アイコンの幅が 1 でない", ext)
		}
	}
}

// 一覧の行の幅は、アイコン・全角・選択行の背景があっても列の幅ちょうど
func TestListWidth(t *testing.T) {
	m, _ := testModel(t)
	for _, icons := range []bool{true, false} {
		showIcons = icons
		for _, w := range []int{30, 45, 60} {
			for _, l := range m.renderList(w, 10) {
				if ansi.StringWidth(l) != w {
					t.Errorf("icons=%v w=%d: 幅 %d %q", icons, w, ansi.StringWidth(l), ansi.Strip(l))
				}
			}
		}
	}
	showIcons = true
}

func TestTabJump(t *testing.T) {
	m, proj := testModel(t)
	p := m.activePane()
	m.moveSel(1) // notes/a.md
	if m.current().name != "a.md" {
		t.Fatalf("cur = %+v", m.current())
	}
	cmd := m.toggleItemFolder(p)
	if cmd == nil || !p.Kind.IsDir() || p.Dir != proj+"/notes" {
		t.Fatalf("ファイルのあるフォルダへ: kind=%d root=%s dir=%s", p.Kind, p.Root, p.Dir)
	}
	m.rebuild()
	m.Update(cmd())
	if m.current() == nil || m.current().name != "a.md" {
		t.Fatalf("そのファイルを選ぶ: %+v", m.current())
	}
	// もう一度 Tab で元の一覧の同じ項目に戻る
	m.toggleItemFolder(p)
	m.rebuild()
	if p.Kind != ProvFind || m.current().name != "a.md" {
		t.Errorf("元の一覧に戻る: kind=%d cur=%+v", p.Kind, m.current())
	}
	// ほかの項目に移ってから往復すると、その項目のフォルダを開く
	m.selectEdge(true)
	if m.current().name != "top.txt" {
		t.Fatalf("cur = %+v", m.current())
	}
	cmd = m.toggleItemFolder(p)
	m.rebuild()
	m.Update(cmd())
	if p.Root != proj || p.Dir != proj || m.current().name != "top.txt" {
		t.Errorf("末尾の項目: root=%s dir=%s cur=%+v", p.Root, p.Dir, m.current())
	}
}
