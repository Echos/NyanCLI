package main

import (
	"archive/zip"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func keySpecial(kt tea.KeyType) tea.KeyMsg {
	return tea.KeyMsg{Type: kt}
}

func TestTOMLParserAndConfigOverride(t *testing.T) {
	src := `
# コメント行
[general]
use_trash = false
max_tasks = 4
protect_dirs = ["C:/", "D:/work"]

[[reg_dirs]]
key = "W"
label = "仕事"
path = "C:/work/proj"

[keys.F]
"h" = "-"
"Ctrl+L" = "ReloadList"
"SELECT+Space" = "ClearAll"
`
	doc, err := parseTOML(src)
	if err != nil {
		t.Fatalf("parseTOML: %v", err)
	}
	gen := doc.Tables["general"]
	if gen == nil || gen["use_trash"] != false {
		t.Fatalf("general: %#v", gen)
	}
	if n, ok := gen["max_tasks"].(int); !ok || n != 4 {
		t.Fatalf("max_tasks: %#v (%T)", gen["max_tasks"], gen["max_tasks"])
	}
	if len(doc.Arrays["reg_dirs"]) != 1 || doc.Arrays["reg_dirs"][0]["path"] != "C:/work/proj" {
		t.Fatalf("arrays: %#v", doc.Arrays["reg_dirs"])
	}

	tmp := t.TempDir()
	cfgFile := filepath.Join(tmp, "nyancli.toml")
	os.WriteFile(cfgFile, []byte(src), 0o644)
	appCfg, warns := loadAppConfig(tmp, cfgFile)
	if len(warns) != 0 {
		t.Fatalf("warnings: %v", warns)
	}
	if appCfg.General.UseTrash || appCfg.General.MaxTasks != 4 {
		t.Fatalf("general override failed: %+v", appCfg.General)
	}
	// h は "-" で解除されたので未割り当てになる
	if _, ok := appCfg.Keys.Lookup(ModeFiler, "h", false); ok {
		t.Error("h should be unbound by '-'")
	}
	if kb, ok := appCfg.Keys.Lookup(ModeFiler, "ctrl+l", false); !ok || kb.Raw != "ReloadList" {
		t.Errorf("ctrl+l override = %+v, %v", kb, ok)
	}
	// SELECT+Space は選択ありのとき優先
	if kb, ok := appCfg.Keys.Lookup(ModeFiler, "space", true); !ok || kb.Raw != "ClearAll" {
		t.Errorf("SELECT+Space = %+v, %v", kb, ok)
	}
	if kb, ok := appCfg.Keys.Lookup(ModeFiler, "space", false); !ok || kb.Raw != "Select" {
		t.Errorf("Space without sel = %+v, %v", kb, ok)
	}
}

func TestKeyMapModesCaseAndTwoStroke(t *testing.T) {
	km := defaultKeyMap()

	// Shift+G と g の区別 (Decision #4 + Vim)
	kbLowerG, ok1 := km.Lookup(ModeFiler, "g", false)
	kbUpperG, ok2 := km.Lookup(ModeFiler, "shift+g", false)
	if !ok1 || !ok2 || kbLowerG.Raw != "RegDirDlg" || kbUpperG.Raw != "CursorEnd" {
		t.Fatalf("g vs Shift+G: %v(%q) / %v(%q)", ok1, kbLowerG.Raw, ok2, kbUpperG.Raw)
	}

	// s は SortDlg
	kbs, _ := km.Lookup(ModeFiler, "s", false)
	_, hasCtrlS := km.Lookup(ModeFiler, "ctrl+s", false)
	if kbs.Raw != "SortDlg" || hasCtrlS {
		t.Fatalf("s=%q hasCtrlS=%v (want SortDlg, false)", kbs.Raw, hasCtrlS)
	}

	// 2 ストロークキー
	if !km.HasPrefix(ModeFiler, "ctrl+w") {
		t.Fatal("Ctrl+W should be 2-stroke prefix in F mode")
	}
	kbSwap, ok := km.LookupSecond(ModeFiler, "ctrl+w", "x")
	if !ok || kbSwap.Raw != "SwapLR" {
		t.Fatalf("Ctrl+W~x = %+v, %v", kbSwap, ok)
	}

	// テキストビューアでは g~g が先頭移動
	if !km.HasPrefix(ModeTextViewer, "g") {
		t.Fatal("g should be prefix in TextViewer mode")
	}
	kbTop, ok := km.LookupSecond(ModeTextViewer, "g", "g")
	if !ok || kbTop.Raw != "TextTop" {
		t.Fatalf("V:g~g = %+v, %v", kbTop, ok)
	}

	// WhichKeyHints が返る
	reg := buildCommandRegistry()
	hints := km.WhichKeyHints(ModeFiler, "ctrl+w", reg)
	if len(hints) == 0 {
		t.Fatal("WhichKeyHints should return entries for ctrl+w")
	}
}

func TestCommandPipelineAndMacros(t *testing.T) {
	pipe, err := parseCmdPipeline(`Select:CursorDown:SetSort_N "quoted arg"`)
	if err != nil {
		t.Fatalf("parseCmdPipeline: %v", err)
	}
	if len(pipe.Calls) != 3 || pipe.Calls[0].Name != "Select" || pipe.Calls[1].Name != "CursorDown" ||
		pipe.Calls[2].Name != "SetSort" || len(pipe.Calls[2].Params) != 1 || pipe.Calls[2].Params[0] != "N" ||
		pipe.Calls[2].Arg != `"quoted arg"` {
		t.Fatalf("calls = %+v", pipe.Calls)
	}

	m, proj := testModel(t)
	m.moveSel(1) // notes/a.md
	exp := m.expandMacros("$F|$B|$N|$E")
	if !strings.Contains(exp, "a.md|a.md|a|.md") {
		t.Fatalf("expandMacros = %q (proj=%s)", exp, proj)
	}

	// Pipeline 実行
	m.selectEdge(false)
	firstKey := m.current().key()
	m.handleKey(keySpecial(tea.KeySpace)) // Select
	if !m.activePane().Marked[firstKey] {
		t.Fatal("Space should select item via Select command")
	}
}

func TestVimFeaturesCountVisualMarksCommandLineRepeat(t *testing.T) {
	m, proj := testModel(t)
	// 右ペインのテスト用ディレクトリに移動してファイル複数並べる
	dir := filepath.Join(proj, "vimtest")
	os.MkdirAll(dir, 0o755)
	for _, fn := range []string{"01.txt", "02.txt", "03.txt", "04.txt", "05.txt"} {
		os.WriteFile(filepath.Join(dir, fn), []byte(fn), 0o644)
	}
	cmd := m.openPaneLocation(m.activePane(), ProvLocal, "local", dir, "first")
	if cmd != nil {
		m.Update(cmd())
	}
	if m.current().name != "01.txt" {
		t.Fatalf("start cur = %+v", m.current())
	}

	// 1. 数値前置 (3 + Down -> 04.txt)
	m.handleKey(keyRune('3'))
	m.handleKey(keySpecial(tea.KeyDown))
	if m.current().name != "04.txt" {
		t.Fatalf("3+Down = %s, want 04.txt", m.current().name)
	}

	// 2. マーク登録 (Shift+M -> a) して別場所へ移動後、' -> a で戻る
	m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'M'}}) // KeyMap checks "shift+m"
	if !m.pendingMarkSet {
		t.Fatal("Shift+M should enter pendingMarkSet")
	}
	m.handleKey(keyRune('a'))
	if _, ok := m.marks['a']; !ok {
		t.Fatal("mark 'a' not set")
	}
	m.openPaneLocation(m.activePane(), ProvLocal, "local", proj, "first")
	m.handleKey(keyRune('\''))
	if !m.pendingMarkJump {
		t.Fatal("' should enter pendingMarkJump")
	}
	jcmd := m.handleKey(keyRune('a'))
	if jcmd != nil {
		m.Update(jcmd())
	}
	if !sameKey(m.activePane().Dir, filepath.ToSlash(dir)) {
		t.Fatalf("'a jumped to %s, want %s", m.activePane().Dir, dir)
	}

	// 3. ビジュアル選択 (Shift+V + Down + Down -> 3件選択)
	m.activePane().setSel(1, 20) // 01.txt
	m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'V'}})
	if !m.activePane().VisualOn {
		t.Fatal("Shift+V should start Visual selection")
	}
	m.handleKey(keySpecial(tea.KeyDown))
	m.handleKey(keySpecial(tea.KeyDown))
	sel := m.activePane().selectedItems()
	if len(sel) != 3 {
		t.Fatalf("Visual selected %d items, want 3", len(sel))
	}
	m.handleKey(keySpecial(tea.KeyEsc))
	if m.activePane().VisualOn {
		t.Fatal("Esc should commit Visual selection")
	}

	// 4. ドット繰り返し (. で MarkNext / 直前コマンドを実行)
	m.activePane().clearMarks()
	m.activePane().setSel(1, 20)
	m.handleKey(keySpecial(tea.KeySpace)) // Select (records lastRepeat)
	m.handleKey(keySpecial(tea.KeyDown))
	m.handleKey(keyRune('.')) // Repeat Select on next row
	if len(m.activePane().selectedItems()) != 2 {
		t.Fatalf("dot repeat selected %d items, want 2", len(m.activePane().selectedItems()))
	}

	// 5. コマンドライン (: -> SwapLR 実行)
	beforeLeft := m.tabs[0].Panes[0].Dir
	beforeRight := m.tabs[0].Panes[1].Dir
	m.handleKey(keyRune(':'))
	if m.ov.kind != ovCommand {
		t.Fatalf("expected ovCommand, got %v", m.ov.kind)
	}
	for _, r := range "SwapLR" {
		m.handleKey(keyRune(r))
	}
	m.handleKey(keySpecial(tea.KeyEnter))
	if m.tabs[0].Panes[0].Dir != beforeRight || m.tabs[0].Panes[1].Dir != beforeLeft {
		t.Fatalf(":SwapLR failed: L=%s R=%s", m.tabs[0].Panes[0].Dir, m.tabs[0].Panes[1].Dir)
	}
}

func TestMigemoAndIncSearch(t *testing.T) {
	// 組み込みローマ字テーブルでも基本的なひらがな・カタカナ展開が動く
	match1 := defaultMigemo.compileMatcher("toukyou", true)
	if !match1("とうきょう資料.txt") {
		t.Error("builtin migemo should match 'とうきょう'")
	}
	if match1("おおさか.txt") {
		t.Error("should not match unrelated word")
	}

	// AND と OR
	match2 := defaultMigemo.compileMatcher("foo|bar baz", false)
	if !match2("foo_baz.go") || !match2("bar/baz.md") || match2("foo_qux.go") {
		t.Error("AND / OR matcher failed")
	}

	// 実辞書が存在する場合のテスト
	dict := defaultMigemoDict()
	if dict != "" {
		eng := newMigemoEngine()
		b, err := loadMigemoDict(dict)
		if err != nil {
			t.Fatalf("loadMigemoDict: %v", err)
		}
		eng.buckets = b
		eng.dictLoad = true
		m := eng.compileMatcher("shashin", true)
		if !m("写真_旅行.jpg") {
			t.Errorf("migemo-dict failed to match 写真 for shashin (buckets=%d)", len(eng.buckets))
		}
	}
}

func TestTwoPaneSyncDiffSortAndHistory(t *testing.T) {
	// 自然順ソート
	if !naturalLess("img2.png", "img10.png") || naturalLess("img10.png", "img2.png") {
		t.Fatal("naturalLess failed for img2 vs img10")
	}

	m, _ := testModel(t)
	dL := filepath.Join(t.TempDir(), "L")
	dR := filepath.Join(t.TempDir(), "R")
	os.MkdirAll(dL, 0o755)
	os.MkdirAll(dR, 0o755)
	os.WriteFile(filepath.Join(dL, "same.txt"), []byte("123"), 0o644)
	os.WriteFile(filepath.Join(dR, "same.txt"), []byte("123"), 0o644)
	os.WriteFile(filepath.Join(dL, "onlyL.txt"), []byte("abc"), 0o644)
	os.WriteFile(filepath.Join(dR, "onlyR.txt"), []byte("def"), 0o644)

	m.Update(m.openPaneLocation(&m.tabs[0].Panes[0], ProvLocal, "local", dL, "")())
	m.Update(m.openPaneLocation(&m.tabs[0].Panes[1], ProvLocal, "local", dR, "")())

	// 相違比較 (DiffDir)
	m.runDiffDir(true)
	lp := &m.tabs[0].Panes[0]
	rp := &m.tabs[0].Panes[1]
	if len(lp.selectedItems()) != 1 || lp.selectedItems()[0].name != "onlyL.txt" {
		t.Fatalf("left diff = %+v", lp.selectedItems())
	}
	if len(rp.selectedItems()) != 1 || rp.selectedItems()[0].name != "onlyR.txt" {
		t.Fatalf("right diff = %+v", rp.selectedItems())
	}

	// 左右関係記号
	if rel := paneRelationSymbol(lp, rp); rel == "＝" {
		t.Fatalf("different dirs should not have ＝: %s", rel)
	}
	if rel := paneRelationSymbol(lp, lp); rel != "＝" {
		t.Fatalf("same dirs should have ＝: %s", rel)
	}
}

func TestFileOpsCopyMoveTrashRenameZip(t *testing.T) {
	srcDir := t.TempDir()
	dstDir := t.TempDir()
	f1 := filepath.Join(srcDir, "hello.txt")
	os.WriteFile(f1, []byte("world"), 0o644)
	// 衝突用にあらかじめ dstDir にも同名ファイルを置く
	f1Dst := filepath.Join(dstDir, "hello.txt")
	os.WriteFile(f1Dst, []byte("old"), 0o644)

	it := item{kind: itFile, machine: "local", path: filepath.ToSlash(f1), name: "hello.txt", size: 5, hasStat: true}
	cfg := Config{}
	appCfg := defaultAppConfig()
	noopUpd := func(func(*TaskProgress)) {}
	askAuto := func(ConflictPrompt) ConflictChoice {
		return ConflictChoice{Action: ConflictAutoRename, ApplyAll: true}
	}

	// Copy with AutoRename
	done, err := executeCopyOrMove(context.Background(), cfg, appCfg, []item{it}, "local", filepath.ToSlash(dstDir), false, noopUpd, askAuto)
	if err != nil || done != 1 {
		t.Fatalf("copy error: %v done=%d", err, done)
	}
	matches, _ := filepath.Glob(filepath.Join(dstDir, "hello*.txt"))
	if len(matches) != 2 {
		t.Fatalf("expected auto-renamed copy alongside existing, got %v", matches)
	}

	// ProtectDir ガード
	if !isProtectedPath("C:/", appCfg.General.ProtectDirs) {
		t.Error("C:/ must be protected")
	}

	// CreateDir 禁則文字変換
	if got := sanitizeDirName("企画/案:v1?", true); strings.ContainsAny(got, "/:?") {
		t.Errorf("sanitizeDirName did not clean forbidden chars: %q", got)
	}

	// 一括連番リネーム (\N_\SN(01))
	renDir := t.TempDir()
	aPath := filepath.Join(renDir, "pic.jpg")
	bPath := filepath.Join(renDir, "shot.png")
	os.WriteFile(aPath, []byte("a"), 0o644)
	os.WriteFile(bPath, []byte("b"), 0o644)
	items := []item{
		{kind: itFile, machine: "local", path: filepath.ToSlash(aPath), name: "pic.jpg"},
		{kind: itFile, machine: "local", path: filepath.ToSlash(bPath), name: "shot.png"},
	}
	plan, err := buildRenamePlan(items, "serial", `\N_\SN(01)\E`, "")
	if err != nil || len(plan) != 2 || baseName(plan[0][1]) != "pic_01.jpg" || baseName(plan[1][1]) != "shot_02.png" {
		t.Fatalf("serial rename plan = %+v, err=%v", plan, err)
	}

	// ZIP 圧縮 & CD2 解凍
	zipPath := filepath.Join(dstDir, "archive.zip")
	if err := packZip(context.Background(), items, zipPath, noopUpd); err != nil {
		t.Fatalf("packZip: %v", err)
	}
	if zr, err := zip.OpenReader(zipPath); err != nil || len(zr.File) != 2 {
		t.Fatalf("zip verify: %v", err)
	} else {
		zr.Close()
	}
	outSub, err := unpackZipCD2(context.Background(), zipPath, dstDir, true, noopUpd)
	if err != nil {
		t.Fatalf("unpackZipCD2: %v", err)
	}
	if _, err := os.Stat(filepath.Join(outSub, "pic.jpg")); err != nil {
		t.Fatalf("unpacked file missing in %s: %v", outSub, err)
	}

	// 完全削除 (forcePermanent=true on temp file)
	delDone, err := executeDelete(context.Background(), cfg, appCfg, []item{it}, true, noopUpd)
	if err != nil || delDone != 1 {
		t.Fatalf("executeDelete: %v done=%d", err, delDone)
	}
	if _, err := os.Stat(f1); !os.IsNotExist(err) {
		t.Error("deleted file should not exist")
	}

	// findFilesLocal 再帰検索
	hits, err := findFilesLocal(context.Background(), renDir, "shot", false)
	if err != nil || len(hits) != 1 || hits[0].name != "shot.png" {
		t.Fatalf("findFilesLocal = %+v, err=%v", hits, err)
	}
}

func TestViewersAndImportNyanFiINI(t *testing.T) {
	// TextViewer 状態切替
	tmp := t.TempDir()
	tf := filepath.Join(tmp, "sample.txt")
	os.WriteFile(tf, []byte("first line\nsecond match\nthird line\n"), 0o644)
	tv := loadTextViewer(Config{}, item{kind: itFile, machine: "local", path: filepath.ToSlash(tf), name: "sample.txt"}, 0, false)
	if len(tv.Lines) < 3 {
		t.Fatalf("lines = %d", len(tv.Lines))
	}
	tv.updateSearch("match")
	if len(tv.MatchLines) != 1 || tv.MatchLines[0] != 1 {
		t.Fatalf("MatchLines = %v", tv.MatchLines)
	}

	// INI を変換した結果が TOML として読めること
	iniPath := filepath.Join(tmp, "sample.ini")
	os.WriteFile(iniPath, []byte("[KeyFuncList]\nF:G=RegDirDlg\n[RegDirList]\nItem1=H,\"Home\",\"C:\\Users\\test\\\",\"\"\n"), 0o644)
	tomlText, err := importNyanFiINI(iniPath)
	if err != nil {
		t.Fatalf("importNyanFiINI: %v", err)
	}
	doc, err := parseTOML(tomlText)
	if err != nil {
		t.Fatalf("imported TOML parse error: %v\n%s", err, tomlText)
	}
	if len(doc.Arrays["reg_dirs"]) == 0 {
		t.Errorf("expected reg_dirs in imported TOML")
	}
}

func TestSnapshotNarrowAndWideRender(t *testing.T) {
	m, _ := testModel(t)
	for _, tc := range []struct{ w, h int }{
		{70, 22},  // Narrow: 上下2分割
		{160, 45}, // Wide: 左右2分割 + 下段プレビュー/ログ
	} {
		m.w, m.h = tc.w, tc.h
		m.rebuild()
		out := m.View()
		lines := strings.Split(out, "\n")
		if len(lines) != tc.h {
			t.Errorf("%dx%d: lines=%d want %d", tc.w, tc.h, len(lines), tc.h)
		}
		for i, l := range lines {
			if sw := ansi.StringWidth(l); sw != tc.w {
				t.Errorf("%dx%d line %d width=%d want %d", tc.w, tc.h, i, sw, tc.w)
			}
		}
	}
}

func TestFilerHJKLMovementCountAndMovedKeys(t *testing.T) {
	m, proj := testModel(t)
	dir := filepath.Join(proj, "hjkl")
	os.MkdirAll(dir, 0o755)
	for _, fn := range []string{"01.txt", "02.txt", "03.txt", "04.txt", "05.txt", "06.txt", "07.txt"} {
		os.WriteFile(filepath.Join(dir, fn), []byte(fn), 0o644)
	}

	// 右ペインを自然順にして開いてフォーカス
	m.activeTab().Active = 1
	m.activePane().Sort = SortNameNatural
	if cmd := m.openPaneLocation(m.activePane(), ProvLocal, "local", dir, "first"); cmd != nil {
		m.Update(cmd())
	}
	if m.current().name != "01.txt" {
		t.Fatalf("start cur = %+v", m.current())
	}

	// h / l で左右ペイン切替 (Arrow Left / Right と同じ ToLeft / ToRight)
	m.handleKey(keyRune('h'))
	if m.activeTab().Active != 0 {
		t.Fatalf("h should switch to left pane, got active=%d", m.activeTab().Active)
	}
	m.handleKey(keyRune('l'))
	if m.activeTab().Active != 1 {
		t.Fatalf("l should switch to right pane, got active=%d", m.activeTab().Active)
	}

	// j / k で上下カーソル移動
	m.handleKey(keyRune('j'))
	if m.current().name != "02.txt" {
		t.Fatalf("j moved to %q, want 02.txt", m.current().name)
	}
	m.handleKey(keyRune('k'))
	if m.current().name != "01.txt" {
		t.Fatalf("k moved to %q, want 01.txt", m.current().name)
	}

	// 数の前置き (5j / 3k)
	m.handleKey(keyRune('5'))
	m.handleKey(keyRune('j'))
	if m.current().name != "06.txt" {
		t.Fatalf("5j moved to %q, want 06.txt", m.current().name)
	}
	m.handleKey(keyRune('3'))
	m.handleKey(keyRune('k'))
	if m.current().name != "03.txt" {
		t.Fatalf("3k moved to %q, want 03.txt", m.current().name)
	}

	// 衝突して移動した機能 (Shift+H=DirHistory, Alt+K=CreateDir, Alt+L=DriveList)
	m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'H'}})
	if m.ov.kind != ovDirHist {
		t.Fatalf("Shift+H should open DirHistory (ovDirHist), got %v", m.ov.kind)
	}
	m.handleKey(keySpecial(tea.KeyEsc))

	m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'k'}, Alt: true})
	if m.ov.kind != ovInput || m.ov.inpPurpose != inpCreateDir {
		t.Fatalf("Alt+K should open CreateDir input, got kind=%v purpose=%v", m.ov.kind, m.ov.inpPurpose)
	}
	m.handleKey(keySpecial(tea.KeyEsc))

	m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'l'}, Alt: true})
	if m.ov.kind != ovDriveList {
		t.Fatalf("Alt+L should open DriveList, got %v", m.ov.kind)
	}
	m.handleKey(keySpecial(tea.KeyEsc))

	// フッター案内と ? ヘルプ一覧に反映されていること
	m.w, m.h = 180, 30
	foot := ansi.Strip(strings.Join(m.footer(), "\n"))
	for _, want := range []string{"hjkl:移動", "Alt+K:新DIR", "Alt+L:ドライブ", "Shift+H:履歴"} {
		if !strings.Contains(foot, want) {
			t.Errorf("footer missing %q: %s", want, foot)
		}
	}

	m.handleKey(keyRune('?'))
	if m.ov.kind != ovHelp {
		t.Fatalf("? should open ovHelp, got %v", m.ov.kind)
	}
	seen := map[string]string{}
	for _, it := range m.ov.items {
		seen[it.Shortcut+":"+it.Label] = it.Sub
	}
	for _, pair := range []string{
		"h:ToLeft", "j:CursorDown", "k:CursorUp", "l:ToRight",
		"Shift+H:DirHistory", "Alt+k:CreateDir", "Alt+l:DriveList",
	} {
		if _, ok := seen[pair]; !ok {
			t.Errorf("help overlay missing binding %q", pair)
		}
	}
	m.handleKey(keySpecial(tea.KeyEsc))
}

func TestHelpOverlayKeyListFeaturesCategoriesFilterAndNarrow(t *testing.T) {
	// 1. すべてのコマンド定義に説明と分類があること
	reg := buildCommandRegistry()
	for _, d := range reg.All() {
		if strings.TrimSpace(d.Desc) == "" {
			t.Errorf("command %q has empty Desc", d.Name)
		}
		if strings.TrimSpace(d.Category) == "" {
			t.Errorf("command %q has empty Category", d.Name)
		}
	}
	km := defaultKeyMap()
	for _, md := range []Mode{ModeFiler, ModeIncSearch, ModeTextViewer, ModeImageViewer, ModeLogTask} {
		for _, e := range km.Entries(md, reg) {
			if strings.TrimSpace(e.Key) == "" || strings.TrimSpace(e.Desc) == "" {
				t.Errorf("mode %s binding %+v missing key or desc", md.String(), e)
			}
		}
	}

	// 2. ? 押下で分類見出し・現在設定のキー・末尾の「キーなし」が出ること
	m, _ := testModel(t)
	_ = m.appCfg.Keys.Bind(ModeFiler, "x", "CreateDir")
	_ = m.appCfg.Keys.Bind(ModeFiler, "c", "-") // Copy をキーなしへ移す

	m.handleKey(keyRune('?'))
	if m.ov.kind != ovHelp {
		t.Fatalf("expected ovHelp, got %v", m.ov.kind)
	}
	var headers []string
	var customCreateDir, unkeyedCopy bool
	unkeyedHdrIdx := -1
	copyIdx := -1
	for i, it := range m.ov.items {
		if it.IsHeader {
			headers = append(headers, it.Label)
			if strings.Contains(it.Label, "キーなし") {
				unkeyedHdrIdx = i
			}
			continue
		}
		if it.Label == "CreateDir" && it.Shortcut == "x" {
			customCreateDir = true
		}
		if it.Label == "Copy" && it.Shortcut == "キーなし" && strings.Contains(it.Sub, "コピー") {
			unkeyedCopy = true
			copyIdx = i
		}
	}
	for _, wantCat := range []string{"移動", "選択", "ファイル操作", "表示", "検索", "キーなし (:機能名 で実行可)"} {
		found := false
		for _, h := range headers {
			if h == wantCat {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("help headers missing %q; got %v", wantCat, headers)
		}
	}
	if !customCreateDir {
		t.Error("expected overridden key 'x' -> CreateDir in help overlay")
	}
	if !unkeyedCopy || unkeyedHdrIdx < 0 || copyIdx <= unkeyedHdrIdx {
		t.Errorf("expected Copy in trailing キーなし section (hdr=%d copy=%d ok=%v)", unkeyedHdrIdx, copyIdx, unkeyedCopy)
	}

	// 3. j/k・矢印・PgDn/PgUp 移動が見出しを飛ばして動くこと
	if m.ov.items[m.ov.sel].IsHeader {
		t.Fatalf("initial sel=%d should not be a header", m.ov.sel)
	}
	startSel := m.ov.sel
	m.handleKey(keyRune('j'))
	if m.ov.items[m.ov.sel].IsHeader || m.ov.sel <= startSel {
		t.Fatalf("j move failed: start=%d sel=%d header=%v", startSel, m.ov.sel, m.ov.items[m.ov.sel].IsHeader)
	}
	m.handleKey(keySpecial(tea.KeyPgDown))
	pgSel := m.ov.sel
	if m.ov.items[pgSel].IsHeader || pgSel <= startSel+1 {
		t.Fatalf("PgDn failed: pgSel=%d header=%v", pgSel, m.ov.items[pgSel].IsHeader)
	}
	m.handleKey(keySpecial(tea.KeyPgUp))
	if m.ov.items[m.ov.sel].IsHeader || m.ov.sel >= pgSel {
		t.Fatalf("PgUp failed: sel=%d pgSel=%d", m.ov.sel, pgSel)
	}
	m.handleKey(keyRune('k'))
	if m.ov.items[m.ov.sel].IsHeader {
		t.Fatalf("k landed on header sel=%d", m.ov.sel)
	}

	// 4. '/' でキー・機能名・説明のどれでも絞り込め、Enter 後に j/k/q/?/Esc が効くこと
	m.handleKey(keyRune('/'))
	if !m.ov.helpFiltering {
		t.Fatal("'/' should enter helpFiltering mode")
	}
	for _, r := range "CountLines" {
		m.handleKey(keyRune(r))
	}
	foundSend := false
	for _, it := range m.ov.items {
		if !it.IsHeader && it.Label == "CountLines" {
			foundSend = true
		}
	}
	if !foundSend {
		t.Fatal("filter by function name 'CountLines' found nothing")
	}
	// Esc で絞り込みをクリアして一覧へ戻る
	m.handleKey(keySpecial(tea.KeyEsc))
	if m.ov.helpFiltering || m.ov.input.Value() != "" {
		t.Fatalf("Esc while filtering should clear filter: filtering=%v val=%q", m.ov.helpFiltering, m.ov.input.Value())
	}
	// 説明での絞り込み (Enter で確定後、? / q / Esc の各キーで閉じられること)
	m.handleKey(keyRune('/'))
	for _, r := range "クリップボード" {
		m.handleKey(keyRune(r))
	}
	foundClip := false
	for _, it := range m.ov.items {
		if !it.IsHeader && it.Label == "CopyPath" {
			foundClip = true
		}
	}
	if !foundClip {
		t.Fatal("filter by description 'クリップボード' did not match CopyPath")
	}
	m.handleKey(keySpecial(tea.KeyEnter))
	if m.ov.helpFiltering {
		t.Fatal("Enter should finish filtering and keep filtered items")
	}

	// 5. 狭い画面 (70x22) と広い画面 (160x45) の両方で枠・幅が崩れないこと
	// (絞込を解除して見出し+キー一覧を表示した状態でチェック)
	m.ov.input.SetValue("")
	m.refreshHelpItems()
	for _, tc := range []struct{ w, h int }{
		{70, 22},
		{160, 45},
	} {
		m.w, m.h = tc.w, tc.h
		out := m.View()
		lines := strings.Split(out, "\n")
		if len(lines) != tc.h {
			t.Errorf("%dx%d help View lines=%d want %d", tc.w, tc.h, len(lines), tc.h)
		}
		for i, l := range lines {
			if sw := ansi.StringWidth(l); sw != tc.w {
				t.Errorf("%dx%d help line %d width=%d want %d", tc.w, tc.h, i, sw, tc.w)
			}
		}
		plain := ansi.Strip(out)
		if !strings.Contains(plain, "── 移動") {
			t.Errorf("%dx%d help missing category header 移動", tc.w, tc.h)
		}
	}

	// '?' / 'q' / 'Esc' のいずれでも閉じられること
	m.handleKey(keyRune('?'))
	if m.ov.kind != ovNone {
		t.Fatalf("'?' should close ovHelp, got %v", m.ov.kind)
	}
	m.handleKey(keyRune('?'))
	m.handleKey(keyRune('q'))
	if m.ov.kind != ovNone {
		t.Fatalf("'q' should close ovHelp, got %v", m.ov.kind)
	}
	m.handleKey(keyRune('?'))
	m.handleKey(keySpecial(tea.KeyEsc))
	if m.ov.kind != ovNone {
		t.Fatalf("'Esc' should close ovHelp, got %v", m.ov.kind)
	}
}

func TestEditorResolutionAndTerminalDetection(t *testing.T) {
	noHave := func(string) bool { return false }
	noExists := func(string) bool { return false }
	emptyEnv := func(string) string { return "" }

	// 1. 優先順: NYANCLI_EDITOR > text_editor > VISUAL > EDITOR > nvim > OS既定
	env := func(k string) string {
		switch k {
		case "NYANCLI_EDITOR":
			return "micro"
		case "VISUAL":
			return "vim"
		case "EDITOR":
			return "nano"
		}
		return ""
	}
	ext := ExternalConfig{TextEditor: "code"}
	spec, isTerm := resolveEditorSpec(ext, "/tmp/a.txt", 12, env, noHave, noExists, "linux")
	if spec.name != "micro" || !isTerm {
		t.Fatalf("NYANCLI_EDITOR priority failed: spec=%+v isTerm=%v", spec, isTerm)
	}

	// NYANCLI_EDITOR 無し -> text_editor (code, GUI)
	envCustom := func(k string) string {
		if k == "NYANCLI_EDITOR" {
			return ""
		}
		return env(k)
	}
	spec, isTerm = resolveEditorSpec(ext, "/tmp/a.txt", 0, envCustom, noHave, noExists, "linux")
	if spec.name != "code" || isTerm {
		t.Fatalf("text_editor priority failed: spec=%+v isTerm=%v", spec, isTerm)
	}

	// text_editor 無し -> VISUAL -> EDITOR -> nvim -> OS既定
	spec, isTerm = resolveEditorSpec(ExternalConfig{}, "/tmp/a.txt", 5, envCustom, noHave, noExists, "linux")
	if spec.name != "vim" || !isTerm || len(spec.args) < 2 || spec.args[0] != "+5" {
		t.Fatalf("VISUAL priority failed: spec=%+v isTerm=%v", spec, isTerm)
	}
	envEditorOnly := func(k string) string {
		if k == "EDITOR" {
			return "emacs -nw"
		}
		return ""
	}
	spec, isTerm = resolveEditorSpec(ExternalConfig{}, "/tmp/a.txt", 3, envEditorOnly, noHave, noExists, "linux")
	if spec.name != "emacs" || !isTerm || len(spec.args) < 2 || spec.args[0] != "-nw" {
		t.Fatalf("emacs -nw detection failed: spec=%+v isTerm=%v", spec, isTerm)
	}
	haveNvim := func(c string) bool { return c == "nvim" }
	spec, isTerm = resolveEditorSpec(ExternalConfig{}, "C:/dir/a.txt", 0, emptyEnv, haveNvim, noExists, "windows")
	if spec.name != "nvim" || !isTerm {
		t.Fatalf("nvim fallback failed: spec=%+v isTerm=%v", spec, isTerm)
	}
	// nvim 不在時は Windows で nvim-qt / notepad.exe
	spec, isTerm = resolveEditorSpec(ExternalConfig{}, "C:/dir/a.txt", 0, emptyEnv, noHave, noExists, "windows")
	if spec.name != "notepad.exe" || isTerm {
		t.Fatalf("windows OS fallback failed: spec=%+v isTerm=%v", spec, isTerm)
	}
	// 空白を含む実在パスは分割されない
	winGUI := `C:\Program Files\Neovim\bin\nvim-qt.exe`
	spec, isTerm = resolveEditorSpec(ExternalConfig{TextEditor: winGUI}, "C:/dir/a.txt", 0, emptyEnv, noHave, func(p string) bool { return p == winGUI }, "windows")
	if spec.name != winGUI || isTerm {
		t.Fatalf("existing spaced path failed: spec=%+v isTerm=%v", spec, isTerm)
	}

	// 2. text_editor_terminal = true/false の TOML 明示上書き
	cfg := defaultAppConfig()
	if err := cfg.mergeTOML("[external]\ntext_editor = \"customed\"\ntext_editor_terminal = true\n"); err != nil {
		t.Fatal(err)
	}
	spec, isTerm = resolveEditorSpec(cfg.External, "/tmp/a.txt", 0, emptyEnv, noHave, noExists, "linux")
	if spec.name != "customed" || !isTerm {
		t.Fatalf("explicit text_editor_terminal=true failed: spec=%+v isTerm=%v", spec, isTerm)
	}
	if err := cfg.mergeTOML("[external]\ntext_editor = \"nvim\"\ntext_editor_terminal = false\n"); err != nil {
		t.Fatal(err)
	}
	spec, isTerm = resolveEditorSpec(cfg.External, "/tmp/a.txt", 0, emptyEnv, noHave, noExists, "linux")
	if spec.name != "nvim" || isTerm {
		t.Fatalf("explicit text_editor_terminal=false failed: spec=%+v isTerm=%v", spec, isTerm)
	}
	if _, err := parseTOML(defaultFilerTOML()); err != nil {
		t.Fatalf("defaultFilerTOML parse failed: %v", err)
	}
}

func TestStartEditTerminalExecAndReload(t *testing.T) {
	m, proj := testModel(t)
	m.cfg.DryRun = false
	t.Setenv("NYANCLI_EDITOR", "nvim")

	// Kitty graphics 出力モックを接続し、端末エディタ起動前に消去されることを確認
	ttyFile, err := os.CreateTemp(t.TempDir(), "tty-out")
	if err != nil {
		t.Fatal(err)
	}
	defer ttyFile.Close()
	out := newTermOut(ttyFile, defaultImageID+1)
	out.shown, out.want = true, true
	m.kit = newKittyState(out, defaultImageID+1, 9, 19, true)

	notesDir := filepath.Join(proj, "notes")
	if cmd := m.openPaneLocation(m.activePane(), ProvLocal, "local", notesDir, "local:"+filepath.ToSlash(filepath.Join(notesDir, "a.md"))); cmd != nil {
		m.Update(cmd())
	}
	// a.md が選ばれている
	if m.current() == nil || m.current().name != "a.md" {
		t.Fatalf("current = %+v, want a.md", m.current())
	}
	// 事前プレビューキャッシュを置いておく
	target := *m.current()
	m.previews[target.key()] = &preview{loaded: true, kind: "text", lines: []pline{{text: "before"}}}

	cmd := m.startEdit()
	if cmd == nil {
		t.Fatal("startEdit should return tea.ExecProcess cmd")
	}
	if out.shown {
		t.Fatal("kitty graphics state should be cleared before ExecProcess")
	}
	ttyBytes, _ := os.ReadFile(ttyFile.Name())
	if !strings.Contains(string(ttyBytes), kittyDelete(defaultImageID+1)) {
		t.Fatalf("expected kitty delete sequence in termOut, got %q", string(ttyBytes))
	}

	// TextViewer 内で編集して終了したシナリオを再現: a.md 更新後に editorDoneMsg を送る
	m.openTextViewerFor(target)
	if err := os.WriteFile(filepath.Join(notesDir, "a.md"), []byte("# updated line\nsecond line\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, reloadCmd := m.Update(editorDoneMsg{item: target, cmdStr: "nvim " + target.path, err: nil})
	if reloadCmd == nil {
		t.Fatal("editorDoneMsg should trigger directory & preview reload")
	}
	if _, stillCached := m.previews[target.key()]; stillCached {
		t.Fatal("edited item's stale preview cache should be cleared")
	}
	if len(m.tv.Lines) < 2 || m.tv.Lines[0] != "# updated line" {
		t.Fatalf("TextViewer did not reload updated file content: %+v", m.tv.Lines)
	}
}

func TestRegDirInteractiveAndTOMLPersistence(t *testing.T) {
	m, proj := testModel(t)
	root := filepath.FromSlash(m.cfg.Root)

	// nyancli.toml と 既存の comments/設定入り state/nyancli.local.toml を用意
	os.WriteFile(filepath.Join(root, "nyancli.toml"), []byte("[[reg_dirs]]\nkey = \"T\"\nlabel = \"TeamConfig\"\npath = "+tomlQuote(proj)+"\n"), 0o644)

	localPath := filepath.Join(root, "state", "nyancli.local.toml")
	initialLocal := "# ユーザー独自のローカル設定\n[general]\nuse_trash = false\n\n[[reg_dirs]]\nkey = \"O\"\nlabel = \"OldLocal\"\npath = " + tomlQuote(proj) + "\n\n# カスタムキー保持テスト\n[keys.F]\n\"Ctrl+T\" = \"ReloadList\"\n"
	os.WriteFile(localPath, []byte(initialLocal), 0o644)

	loadedCfg, warns := loadAppConfig(m.cfg.Root, "")
	if len(warns) > 0 {
		t.Fatalf("loadAppConfig warnings: %v", warns)
	}
	m.appCfg = loadedCfg

	// local / config / builtin の全ソースが揃っているか確認
	hasSrc := map[string]bool{}
	for _, r := range m.appCfg.RegDirs {
		hasSrc[r.Source] = true
	}
	if !hasSrc["local"] || !hasSrc["config"] || !hasSrc["builtin"] {
		t.Fatalf("expected local/config/builtin sources merged, got: %+v", m.appCfg.RegDirs)
	}

	// 新規サブフォルダへ移動して G -> a で登録
	subDir := filepath.ToSlash(filepath.Join(proj, "notes", "sub"))
	if cmd := m.openPaneLocation(m.activePane(), ProvLocal, "local", subDir, ""); cmd != nil {
		m.Update(cmd())
	}
	m.handleKey(keyRune('g'))
	if m.ov.kind != ovRegDir {
		t.Fatalf("g should open ovRegDir, got %v", m.ov.kind)
	}
	// a で現在フォルダ登録フォームを開く
	m.handleKey(keyRune('a'))
	if m.ov.regSub != "add" || !sameKey(m.ov.regPath, subDir) {
		t.Fatalf("a did not enter add sub-mode for %s: sub=%q path=%q", subDir, m.ov.regSub, m.ov.regPath)
	}
	m.ov.input.SetValue("p")
	m.ov.input2.SetValue("MySub")
	// 1回目 Enter: キー欄 -> ラベル欄、2回目 Enter: ラベル欄 -> パス欄、3回目 Enter: 保存確定
	m.handleKey(keySpecial(tea.KeyEnter))
	m.handleKey(keySpecial(tea.KeyEnter))
	m.handleKey(keySpecial(tea.KeyEnter))
	if m.ov.regSub != "" {
		t.Fatalf("add commit should return to ovRegDir list, regSub=%q (err=%q)", m.ov.regSub, m.ov.regErr)
	}

	// state/nyancli.local.toml を再読込して既存コメント・[general]・[keys.F] が壊れていないことを確認
	savedBytes, err := os.ReadFile(localPath)
	if err != nil {
		t.Fatal(err)
	}
	savedStr := string(savedBytes)
	if !strings.Contains(savedStr, "# ユーザー独自のローカル設定") ||
		!strings.Contains(savedStr, "use_trash = false") ||
		!strings.Contains(savedStr, "# カスタムキー保持テスト") ||
		!strings.Contains(savedStr, `"Ctrl+T" = "ReloadList"`) ||
		!strings.Contains(savedStr, `"MySub"`) {
		t.Fatalf("nyancli.local.toml lost comments/sections or missing MySub:\n%s", savedStr)
	}
	reloaded, warns2 := loadAppConfig(m.cfg.Root, "")
	if len(warns2) > 0 || reloaded.General.UseTrash {
		t.Fatalf("reloaded local config broken: warns=%v trash=%v", warns2, reloaded.General.UseTrash)
	}

	// MySub が選択されているので K (Shift+K) で先頭へ並べ替え
	m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'K'}})
	locals := m.appCfg.localRegDirs()
	if len(locals) != 2 || locals[0].Label != "MySub" || locals[1].Label != "OldLocal" {
		t.Fatalf("reorder up failed: locals=%+v", locals)
	}

	// r でキーとラベルを編集 (Ctrl+Enter でどの欄からでも即保存)
	m.handleKey(keyRune('r'))
	if m.ov.regSub != "edit" {
		t.Fatalf("r should enter edit sub-mode, got %q", m.ov.regSub)
	}
	m.ov.input.SetValue("Z")
	m.ov.input2.SetValue("RenamedSub")
	m.handleKey(keySpecial(tea.KeyEnter))
	m.handleKey(keySpecial(tea.KeyEnter))
	m.handleKey(keySpecial(tea.KeyEnter))
	locals = m.appCfg.localRegDirs()
	if locals[0].Key != "Z" || locals[0].Label != "RenamedSub" {
		t.Fatalf("edit did not update local entry: %+v", locals)
	}

	// 描画幅整合性 (70x22 / 160x45) 確認
	for _, sz := range [][2]int{{70, 22}, {160, 45}} {
		m.w, m.h = sz[0], sz[1]
		lines := strings.Split(m.View(), "\n")
		if len(lines) != sz[1] {
			t.Fatalf("%dx%d lines=%d want %d", sz[0], sz[1], len(lines), sz[1])
		}
		for i, l := range lines {
			if w := ansi.StringWidth(l); w != sz[0] {
				t.Fatalf("%dx%d line %d width=%d want %d", sz[0], sz[1], i, w, sz[0])
			}
		}
	}

	// d -> y で削除 (確認付き)
	m.handleKey(keyRune('d'))
	if m.ov.regSub != "delete" {
		t.Fatalf("d should open delete confirm inside ovRegDir, got %q", m.ov.regSub)
	}
	m.handleKey(keyRune('y'))
	locals = m.appCfg.localRegDirs()
	if len(locals) != 1 || locals[0].Label != "OldLocal" {
		t.Fatalf("delete confirm failed: locals=%+v", locals)
	}

	// builtin 項目上で d/r を押しても保護される
	for i, it := range m.ov.items {
		if rc, ok := it.Payload.(regDirChoice); ok && rc.entry.Source == "builtin" {
			m.ov.sel = i
			break
		}
	}
	m.handleKey(keyRune('d'))
	if m.ov.regSub == "delete" {
		t.Fatal("builtin reg_dir must not be deletable from ovRegDir")
	}

	// ovRegDir を閉じて、:RegDirAdd と Shift+X コンテキストメニューの「このフォルダを登録」を確認
	m.handleKey(keySpecial(tea.KeyEsc))
	if cmd := m.openPaneLocation(m.activePane(), ProvLocal, "local", proj, "local:"+filepath.ToSlash(filepath.Join(proj, "notes"))); cmd != nil {
		m.Update(cmd())
	}
	// Shift+X で notes フォルダ上のメニューに「このフォルダを登録」が含まれる
	m.handleKey(keyRune('X'))
	if m.ov.kind != ovContextMenu {
		t.Fatalf("Shift+X did not open context menu: %v", m.ov.kind)
	}
	foundRegMenu := false
	for i, it := range m.ov.items {
		if cmdStr, ok := it.Payload.(string); ok && strings.HasPrefix(cmdStr, "RegDirAdd") {
			foundRegMenu = true
			m.ov.sel = i
			break
		}
	}
	if !foundRegMenu {
		t.Fatal("Shift+X on directory should offer RegDirAdd ('このフォルダを登録')")
	}
	m.handleKey(keySpecial(tea.KeyEnter))
	if m.ov.kind != ovRegDir || m.ov.regSub != "add" || !sameKey(m.ov.regPath, filepath.ToSlash(filepath.Join(proj, "notes"))) {
		t.Fatalf("selecting RegDirAdd in Shift+X should open ovRegDir add form for notes, got kind=%v sub=%q path=%q", m.ov.kind, m.ov.regSub, m.ov.regPath)
	}
}

var _ = time.Now

// キーの無い機能も、設定ファイルで好きなキーに割り当てられる
func TestUserBoundKeyRunsCommand(t *testing.T) {
	m, _ := testModel(t)
	m.status = ""
	m.handleKey(tea.KeyMsg{Type: tea.KeyCtrlS})
	if strings.Contains(m.status, "生表示") {
		t.Fatalf("Ctrl+S に既定の割り当てがある: %q", m.status)
	}
	if err := m.appCfg.mergeTOML("[keys.F]\n\"Ctrl+S\" = \"ToggleRawMD\"\n"); err != nil {
		t.Fatal(err)
	}
	m.handleKey(tea.KeyMsg{Type: tea.KeyCtrlS})
	if !strings.Contains(m.status, "生表示") {
		t.Fatalf("割り当てたキーで動かない: %q", m.status)
	}
}
