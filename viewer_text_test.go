package main

import (
	"bytes"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"golang.org/x/text/encoding/japanese"
)

func execViewerCmd(t *testing.T, m *model, raw string) {
	t.Helper()
	_ = m.executeCommandString(raw, false)
}

func TestDecisionsAndDefaultBindings(t *testing.T) {
	m, _ := testModel(t)
	km := m.appCfg.Keys

	// ShowLineNo を Shift+L へ移し、h/l はキャレット左右
	if kb, ok := km.Lookup(ModeTextViewer, normKeySpec("Shift+L"), false); !ok || kb.Raw != "ShowLineNo" {
		t.Fatalf("ModeTextViewer Shift+L = (%+v, %v), want ShowLineNo", kb, ok)
	}
	if kb, ok := km.Lookup(ModeTextViewer, "h", false); !ok || kb.Raw != "CursorLeft" {
		t.Fatalf("ModeTextViewer h = (%+v, %v), want CursorLeft", kb, ok)
	}
	if kb, ok := km.Lookup(ModeTextViewer, "l", false); !ok || kb.Raw != "CursorRight" {
		t.Fatalf("ModeTextViewer l = (%+v, %v), want CursorRight", kb, ok)
	}

	// 箱型選択は Ctrl+V のまま
	if kb, ok := km.Lookup(ModeTextViewer, normKeySpec("Ctrl+V"), false); !ok || kb.Raw != "BoxSelMode" {
		t.Fatalf("ModeTextViewer Ctrl+V = (%+v, %v), want BoxSelMode", kb, ok)
	}

	// 既定キー群・特殊記号 TOML キー
	checks := map[string]string{
		"0":          "LineTop",
		"$":          "LineEnd",
		"%":          "SearchPair",
		"v":          "SelectMode",
		"shift+v":    "SelLine",
		"ctrl+left":  "WordLeft",
		"ctrl+right": "WordRight",
		"c":          "ChangeCodePage",
		"r":          "ReloadFile",
		"alt+h":      "Highlight",
		"shift+f":    "WatchTail",
		"alt+f":      "FunctionList",
		"shift+m":    "Mark",
		"'":          "MarkList",
		"alt+b":      "Mark_FILE",
	}
	for k, want := range checks {
		if kb, ok := km.Lookup(ModeTextViewer, k, false); !ok || kb.Raw != want {
			t.Fatalf("ModeTextViewer %q = (%+v, %v), want %s", k, kb, ok, want)
		}
	}
	if kb, ok := km.LookupSecond(ModeTextViewer, "]", "f"); !ok || kb.Raw != "NextFile" {
		t.Fatalf("ModeTextViewer ] f = (%+v, %v), want NextFile", kb, ok)
	}
	if kb, ok := km.LookupSecond(ModeTextViewer, "[", "f"); !ok || kb.Raw != "PrevFile" {
		t.Fatalf("ModeTextViewer [ f = (%+v, %v), want PrevFile", kb, ok)
	}
	if kb, ok := km.LookupSecond(ModeTextViewer, "]", "m"); !ok || kb.Raw != "FindMarkDown" {
		t.Fatalf("ModeTextViewer ] m = (%+v, %v), want FindMarkDown", kb, ok)
	}
	if kb, ok := km.LookupSecond(ModeTextViewer, "[", "m"); !ok || kb.Raw != "FindMarkUp" {
		t.Fatalf("ModeTextViewer [ m = (%+v, %v), want FindMarkUp", kb, ok)
	}
	if kb, ok := km.LookupSecond(ModeTextViewer, "g", "x"); !ok || kb.Raw != "OpenURL" {
		t.Fatalf("ModeTextViewer g X = (%+v, %v), want OpenURL", kb, ok)
	}

	// TOML で "$" / "%" / "Ctrl+V" および [viewer] 設定が正しく読めること
	cfg := defaultAppConfig()
	tomlSrc := `
[viewer]
open_json_xml = "tree"
default_tab_width = 8

[keys.V]
"$" = "LineEnd"
"%" = "SearchPair"
Ctrl+V = "BoxSelMode"
`
	if err := cfg.mergeTOMLWithSource(tomlSrc, "config"); err != nil {
		t.Fatalf("mergeTOMLWithSource failed: %v", err)
	}
	if cfg.Viewer.OpenJsonXml != "tree" || cfg.Viewer.DefaultTabWidth != 8 {
		t.Fatalf("unexpected viewer config: %+v", cfg.Viewer)
	}
	if kb, ok := cfg.Keys.Lookup(ModeTextViewer, "$", false); !ok || kb.Raw != "LineEnd" {
		t.Fatalf("TOML $ binding failed: %+v (%v)", kb, ok)
	}
	if kb, ok := cfg.Keys.Lookup(ModeTextViewer, "%", false); !ok || kb.Raw != "SearchPair" {
		t.Fatalf("TOML %% binding failed: %+v (%v)", kb, ok)
	}
	if kb, ok := cfg.Keys.Lookup(ModeTextViewer, "ctrl+v", false); !ok || kb.Raw != "BoxSelMode" {
		t.Fatalf("TOML Ctrl+V binding failed: %+v (%v)", kb, ok)
	}
	dump := defaultFilerTOML()
	if !strings.Contains(dump, "[viewer]") || !strings.Contains(dump, "open_json_xml") {
		t.Fatalf("defaultFilerTOML missing [viewer] section")
	}
}

func TestCaretWidthAndWordMotion(t *testing.T) {
	m, proj := testModel(t)
	lines := []string{
		"\tab日本語e\u0301 end",
		"hi",
		"three words here",
	}
	for i := 4; i <= 15; i++ {
		lines = append(lines, "line "+string(rune('0'+i/10))+string(rune('0'+i%10)))
	}
	p := filepath.Join(proj, "caret.txt")
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")), 0o644); err != nil {
		t.Fatal(err)
	}
	openTestDirSync(t, m, m.activePane(), proj)
	m.openTextViewerFor(item{kind: itFile, machine: "local", path: normLocal(p), name: "caret.txt"})

	// Tab (width 4): col 0 -> right 1 -> col 4 -> a -> col 5 -> b -> col 6 -> 日 -> col 8 -> 本 -> col 10 -> 語 -> col 12 -> é -> col 13
	execViewerCmd(t, m, "CursorRight")
	if m.tv.CurCol != 4 {
		t.Fatalf("after Tab right expected col 4, got %d", m.tv.CurCol)
	}
	for i := 0; i < 3; i++ {
		execViewerCmd(t, m, "CursorRight") // a, b, 日
	}
	if m.tv.CurCol != 8 {
		t.Fatalf("expected col 8 after 3 clusters, got %d", m.tv.CurCol)
	}
	execViewerCmd(t, m, "WordRight") // space -> end
	execViewerCmd(t, m, "CursorLeft")
	execViewerCmd(t, m, "LineEnd")
	endW := lineDisplayWidth(m.tv.Lines[0], 4)
	if m.tv.CurCol != endW {
		t.Fatalf("LineEnd col = %d, want %d", m.tv.CurCol, endW)
	}
	// 短行 (hi = width 2) に下移動でスナップされ、次の長い行に戻ると WantCol 復元
	execViewerCmd(t, m, "CursorDown")
	if m.tv.CurLine != 1 || m.tv.CurCol != 2 {
		t.Fatalf("down to short line: line=%d col=%d", m.tv.CurLine, m.tv.CurCol)
	}
	execViewerCmd(t, m, "LineTop")
	if m.tv.CurCol != 0 {
		t.Fatalf("LineTop expected col 0, got %d", m.tv.CurCol)
	}
	// 単語移動
	execViewerCmd(t, m, "CursorDown")
	execViewerCmd(t, m, "WordRight")
	if m.tv.CurCol != 6 {
		t.Fatalf("WordRight expected col 6 on 'three words here', got %d", m.tv.CurCol)
	}
	execViewerCmd(t, m, "WordLeft")
	if m.tv.CurCol != 0 {
		t.Fatalf("WordLeft expected col 0, got %d", m.tv.CurCol)
	}

	// "0" が LineTop に割り当てられていても、1 -> 0 -> G で 10行目へ移動できること
	_ = m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'1'}})
	_ = m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'0'}})
	if m.countBuf != "10" {
		t.Fatalf("countBuf expected '10', got %q", m.countBuf)
	}
	_ = m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'G'}})
	if m.tv.CurLine != 9 {
		t.Fatalf("10G expected CurLine=9, got %d", m.tv.CurLine)
	}
}

func TestSelectionAndClipCopyOSC52(t *testing.T) {
	m, proj := testModel(t)
	p := filepath.Join(proj, "sel.txt")
	content := "alpha beta gamma\n1234567890\nabcdefghij\n日本語XYZ\n"
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	m.openTextViewerFor(item{kind: itFile, machine: "local", path: normLocal(p), name: "sel.txt"})

	var copiedLocal string
	var oscBuf bytes.Buffer
	origClip := clipboardCopyHook
	origOSC := osc52TestWriter
	clipboardCopyHook = func(s string) error {
		copiedLocal = s
		return nil
	}
	osc52TestWriter = &oscBuf
	defer func() {
		clipboardCopyHook = origClip
		osc52TestWriter = origOSC
	}()

	// 選択なし時の ClipCopy はファイルパスをコピー
	cmd := m.executeCommandString("ClipCopy", false)
	if cmd == nil {
		t.Fatal("ClipCopy without selection returned nil cmd")
	}
	_ = cmd()
	if copiedLocal != normLocal(p) {
		t.Fatalf("ClipCopy without sel copied %q, want %q", copiedLocal, normLocal(p))
	}
	wantOSCPath := "\x1b]52;c;" + base64.StdEncoding.EncodeToString([]byte(normLocal(p))) + "\x07"
	if !strings.Contains(oscBuf.String(), wantOSCPath) {
		t.Fatalf("OSC 52 sequence missing path payload: %q", oscBuf.String())
	}

	// 1. 文字選択 + SelectMode + 右移動
	oscBuf.Reset()
	execViewerCmd(t, m, "TextTop")
	execViewerCmd(t, m, "SelectMode")
	_ = m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'5'}})
	_ = m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'l'}})
	if got := m.tv.selectedText(); got != "alpha" {
		t.Fatalf("char selection got %q, want %q", got, "alpha")
	}
	cmd = m.executeCommandString("ClipCopy", false)
	_ = cmd()
	if copiedLocal != "alpha" {
		t.Fatalf("ClipCopy with sel copied %q, want alpha", copiedLocal)
	}
	wantOSCSel := "\x1b]52;c;" + base64.StdEncoding.EncodeToString([]byte("alpha")) + "\x07"
	if oscBuf.String() != wantOSCSel {
		t.Fatalf("OSC 52 got %q, want %q", oscBuf.String(), wantOSCSel)
	}

	// Esc はビューアを閉じずに選択のみ解除
	_ = m.handleKey(tea.KeyMsg{Type: tea.KeyEsc})
	if m.mode != ModeTextViewer || m.tv.hasSelection() {
		t.Fatalf("Esc with selection should clear selection without closing viewer: mode=%v hasSel=%v", m.mode, m.tv.hasSelection())
	}

	// 2. 行選択 (SelLine)
	execViewerCmd(t, m, "JumpLine 2")
	execViewerCmd(t, m, "SelLine")
	execViewerCmd(t, m, "CursorDown")
	if got := m.tv.selectedText(); got != "1234567890\nabcdefghij" {
		t.Fatalf("line selection got %q", got)
	}
	execViewerCmd(t, m, "SelLine") // toggle off

	// 3. 箱型選択 (Ctrl+V / BoxSelMode)
	execViewerCmd(t, m, "JumpLine 2")
	execViewerCmd(t, m, "LineTop")
	for i := 0; i < 2; i++ {
		execViewerCmd(t, m, "CursorRight") // col 2 ("3" / "c")
	}
	execViewerCmd(t, m, "BoxSelMode")
	for i := 0; i < 3; i++ {
		execViewerCmd(t, m, "CursorRight") // cols [2, 5) -> "345" / "cde"
	}
	execViewerCmd(t, m, "CursorDown")
	if got := m.tv.selectedText(); got != "345\ncde" {
		t.Fatalf("box selection got %q, want %q", got, "345\ncde")
	}
	_ = m.handleKey(tea.KeyMsg{Type: tea.KeyEsc})

	// 4. SelCurWord & SelectAll
	execViewerCmd(t, m, "JumpLine 1")
	for i := 0; i < 7; i++ {
		execViewerCmd(t, m, "CursorRight") // inside "beta"
	}
	execViewerCmd(t, m, "SelCurWord")
	if got := m.tv.selectedText(); got != "beta" {
		t.Fatalf("SelCurWord got %q, want beta", got)
	}
	execViewerCmd(t, m, "SelectAll")
	if !strings.Contains(m.tv.selectedText(), "日本語XYZ") {
		t.Fatalf("SelectAll missing last line: %q", m.tv.selectedText())
	}
}

func TestJumpCodePageReloadNextPrev(t *testing.T) {
	m, proj := testModel(t)
	dir := filepath.Join(proj, "np_test")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	sjisBytes, err := japanese.ShiftJIS.NewEncoder().Bytes([]byte("一行目\n二行目\n三行目\n"))
	if err != nil {
		t.Fatal(err)
	}
	f1 := filepath.Join(dir, "a_sjis.txt")
	f2 := filepath.Join(dir, "b_next.txt")
	if err := os.WriteFile(f1, sjisBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f2, []byte("second file line 1\nsecond file line 2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	openTestDirSync(t, m, m.activePane(), dir)
	m.openTextViewerFor(item{kind: itFile, machine: "local", path: normLocal(f1), name: "a_sjis.txt"})

	// ChangeCodePage 932 -> Shift_JIS デコード確認
	execViewerCmd(t, m, "ChangeCodePage 932")
	if m.tv.Enc != "Shift_JIS" || m.tv.Lines[0] != "一行目" {
		t.Fatalf("ChangeCodePage 932 failed: enc=%s line0=%q", m.tv.Enc, m.tv.Lines[0])
	}
	// コードページ一覧モーダルからも選択可能
	execViewerCmd(t, m, "ChangeCodePage")
	if m.ov.kind != ovCodePage || len(m.ov.items) < 5 {
		t.Fatalf("expected ovCodePage overlay, got %v", m.ov.kind)
	}
	m.ov = overlayState{}

	// :3 で直接行ジャンプ
	execViewerCmd(t, m, "3")
	if m.tv.CurLine != 2 {
		t.Fatalf(":3 expected CurLine=2, got %d", m.tv.CurLine)
	}

	// ファイル書き換え + ReloadFile
	newSJIS, _ := japanese.ShiftJIS.NewEncoder().Bytes([]byte("更新1\n更新2\n更新3\n更新4\n"))
	if err := os.WriteFile(f1, newSJIS, 0o644); err != nil {
		t.Fatal(err)
	}
	execViewerCmd(t, m, "ReloadFile")
	if m.tv.Lines[2] != "更新3" {
		t.Fatalf("ReloadFile failed: lines=%v", m.tv.Lines)
	}

	// NextFile / PrevFile
	execViewerCmd(t, m, "NextFile")
	if m.tv.Item.name != "b_next.txt" {
		t.Fatalf("NextFile expected b_next.txt, got %s", m.tv.Item.name)
	}
	execViewerCmd(t, m, "PrevFile")
	if m.tv.Item.name != "a_sjis.txt" {
		t.Fatalf("PrevFile expected a_sjis.txt, got %s", m.tv.Item.name)
	}
}

func TestDisplayEnhancersAndRender(t *testing.T) {
	m, proj := testModel(t)
	csvPath := filepath.Join(proj, "table.csv")
	csvBody := "name,role\r\nalpha,dev\r\nbeta,ops\r\n\tindented\tcol\r\n"
	if err := os.WriteFile(csvPath, []byte(csvBody), 0o644); err != nil {
		t.Fatal(err)
	}
	m.openTextViewerFor(item{kind: itFile, machine: "local", path: normLocal(csvPath), name: "table.csv"})

	execViewerCmd(t, m, "ShowTAB_ON")
	execViewerCmd(t, m, "ShowCR_ON")
	execViewerCmd(t, m, "SetTab 6")
	execViewerCmd(t, m, "Highlight_OFF")
	if !m.tv.ShowTAB || !m.tv.ShowCR || m.tv.TabWidth != 6 || m.tv.Highlight {
		t.Fatalf("viewer flags mismatch: TAB=%v CR=%v TW=%d HL=%v", m.tv.ShowTAB, m.tv.ShowCR, m.tv.TabWidth, m.tv.Highlight)
	}
	rendered := strings.Join(m.renderTextViewer(80, 20), "\n")
	plain := ansi.Strip(rendered)
	if !strings.Contains(plain, "»") || !strings.Contains(plain, "↵") {
		t.Fatalf("rendered viewer missing TAB/CR glyphs:\n%s", plain)
	}

	execViewerCmd(t, m, "FixedLen_ON")
	if !m.tv.FixedLen || !m.fixedLen {
		t.Fatalf("FixedLen should be enabled in viewer and model")
	}
	fixedRendered := ansi.Strip(strings.Join(m.renderTextViewer(80, 20), "\n"))
	if !strings.Contains(fixedRendered, "name") || !strings.Contains(fixedRendered, "│") {
		t.Fatalf("FixedLen rendering missing aligned columns:\n%s", fixedRendered)
	}
}

func TestViewTailAndWatchTail(t *testing.T) {
	m, proj := testModel(t)
	logPath := filepath.Join(proj, "app.log")
	var orig []string
	for i := 1; i <= 20; i++ {
		orig = append(orig, "log-entry-"+strings.Repeat("x", 2)+"-"+string(rune('A'+i-1)))
	}
	if err := os.WriteFile(logPath, []byte(strings.Join(orig, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	openTestDirSync(t, m, m.activePane(), proj)
	ap := m.activePane()
	for i, r := range ap.Rows {
		if !r.header && r.it.name == "app.log" {
			ap.setSel(i, 20)
			break
		}
	}

	// ViewTail 5 & ViewTail_R 5
	execViewerCmd(t, m, "ViewTail_R 5")
	if m.mode != ModeTextViewer || len(m.tv.Lines) != 5 || !m.tv.TailRev {
		t.Fatalf("ViewTail_R 5 failed: mode=%v lines=%d rev=%v", m.mode, len(m.tv.Lines), m.tv.TailRev)
	}
	if !strings.HasSuffix(m.tv.Lines[0], "-T") {
		t.Fatalf("reverse tail first line should be last line (T), got %q", m.tv.Lines[0])
	}
	execViewerCmd(t, m, "Close")

	// WatchTail で末尾監視し、追記分を自動取り込み
	execViewerCmd(t, m, "WatchTail")
	if m.mode != ModeTextViewer || !m.tv.WatchTail {
		t.Fatalf("WatchTail should enter ModeTextViewer with WatchTail=true")
	}
	f, err := os.OpenFile(logPath, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("appended-line-one\nappended-line-two\n")
	f.Close()

	_, _ = m.Update(watchTailTickMsg{gen: m.tv.WatchGen})
	if m.tv.Lines[len(m.tv.Lines)-1] != "appended-line-two" {
		t.Fatalf("WatchTail tick missed appended line, got last=%q", m.tv.Lines[len(m.tv.Lines)-1])
	}
}

func TestJsonAndXmlViewers(t *testing.T) {
	m, proj := testModel(t)
	jPath := filepath.Join(proj, "cfg.json")
	xPath := filepath.Join(proj, "doc.xml")
	if err := os.WriteFile(jPath, []byte(`{"users":[{"name":"alice","role":"admin"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(xPath, []byte(`<root><item id="1"><title>Hello</title></item></root>`), 0o644); err != nil {
		t.Fatal(err)
	}
	openTestDirSync(t, m, m.activePane(), proj)

	// Enter の既定 ("text") は通常テキストビューアで開く
	jItem := item{kind: itFile, machine: "local", path: normLocal(jPath), name: "cfg.json"}
	_ = m.openStandard(jItem)
	if m.mode != ModeTextViewer || m.tv.StructTree != nil {
		t.Fatalf("open_json_xml=text should open normal text viewer, struct=%v", m.tv.StructTree)
	}
	execViewerCmd(t, m, "Close")

	// open_json_xml = "tree" にすると Enter で JsonViewer / XmlViewer になる
	m.appCfg.Viewer.OpenJsonXml = "tree"
	_ = m.openStandard(jItem)
	if m.mode != ModeTextViewer || m.tv.StructTree == nil || m.tv.StructTree.Kind != "json" {
		t.Fatalf("open_json_xml=tree should open JSON tree viewer")
	}
	// 子ノード展開・JSONPath コピー確認
	for idx, n := range m.tv.StructTree.Flat {
		if n.Label == "[0]" {
			m.tv.StructTree.Cursor = idx
			break
		}
	}
	var copiedPath string
	origClip := clipboardCopyHook
	clipboardCopyHook = func(s string) error { copiedPath = s; return nil }
	defer func() { clipboardCopyHook = origClip }()
	if cmd := m.executeCommandString("ClipCopy", false); cmd != nil {
		_ = cmd()
	}
	if copiedPath != "$.users[0]" {
		t.Fatalf("JSONPath copy got %q, want $.users[0]", copiedPath)
	}
	// M (ToggleRawMD) で生テキスト切替
	execViewerCmd(t, m, "ToggleRawMD")
	if !m.tv.StructTree.RawMode {
		t.Fatal("ToggleRawMD should toggle StructTree.RawMode")
	}
	execViewerCmd(t, m, "Close")

	// XmlViewer
	xItem := item{kind: itFile, machine: "local", path: normLocal(xPath), name: "doc.xml"}
	_ = m.openStandard(xItem)
	if m.tv.StructTree == nil || m.tv.StructTree.Kind != "xml" {
		t.Fatalf("expected XML tree viewer")
	}
	if len(m.tv.StructTree.Flat) < 2 {
		t.Fatalf("XML tree too shallow: %d", len(m.tv.StructTree.Flat))
	}
}

func TestNavToolsAndIncSearch(t *testing.T) {
	m, proj := testModel(t)
	goPath := filepath.Join(proj, "sample.go")
	src := strings.Join([]string{
		"package main",
		"func first() {",
		"  // see https://example.com/docs?q=1",
		"  if true {",
		"    println(\"ok\")",
		"  }",
		"}",
		"func second() {}",
	}, "\n")
	if err := os.WriteFile(goPath, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	m.openTextViewerFor(item{kind: itFile, machine: "local", path: normLocal(goPath), name: "sample.go"})

	// 1. FunctionList
	execViewerCmd(t, m, "FunctionList")
	if m.ov.kind != ovFunctionList || len(m.ov.items) != 2 {
		t.Fatalf("FunctionList expected 2 entries, got kind=%v n=%d", m.ov.kind, len(m.ov.items))
	}
	m.ov.sel = 1
	_ = m.handleOverlayKey(keySpecial(tea.KeyEnter))
	if m.tv.CurLine != 7 {
		t.Fatalf("FunctionList jump expected line 7 ('func second'), got %d", m.tv.CurLine)
	}

	// 2. Line Marks: Mark, MarkList, FindMarkUp/Down, ClearMark
	execViewerCmd(t, m, "JumpLine 2")
	execViewerCmd(t, m, "Mark")
	execViewerCmd(t, m, "JumpLine 7")
	execViewerCmd(t, m, "Mark")
	if len(m.tv.Marks) != 2 {
		t.Fatalf("expected 2 line marks, got %d", len(m.tv.Marks))
	}
	execViewerCmd(t, m, "FindMarkDown")
	if m.tv.CurLine != 1 {
		t.Fatalf("FindMarkDown wrap expected line 1 (0-based), got %d", m.tv.CurLine)
	}
	execViewerCmd(t, m, "MarkList")
	if m.ov.kind != ovLineMarkList || len(m.ov.items) != 2 {
		t.Fatalf("MarkList expected ovLineMarkList with 2 marks")
	}
	m.ov.sel = 1
	_ = m.handleOverlayKey(keySpecial(tea.KeyEnter))
	if m.tv.CurLine != 6 {
		t.Fatalf("MarkList jump expected CurLine=6, got %d", m.tv.CurLine)
	}

	// 3. SearchPair (%) on '{'
	execViewerCmd(t, m, "JumpLine 2")
	execViewerCmd(t, m, "LineEnd")
	execViewerCmd(t, m, "CursorLeft") // '{' on line 2 (index 1)
	execViewerCmd(t, m, "SearchPair")
	if m.tv.CurLine != 6 {
		t.Fatalf("SearchPair matching '}' expected line 6 (0-based), got %d", m.tv.CurLine)
	}

	// 4. OpenURL
	var gotURL string
	origURL := urlOpenHook
	urlOpenHook = func(u string) error { gotURL = u; return nil }
	defer func() { urlOpenHook = origURL }()
	execViewerCmd(t, m, "JumpLine 3")
	execViewerCmd(t, m, "OpenURL")
	if gotURL != "https://example.com/docs?q=1" {
		t.Fatalf("OpenURL got %q", gotURL)
	}

	// 5. IncSearch live movement & Esc restore
	execViewerCmd(t, m, "JumpLine 1")
	execViewerCmd(t, m, "IncSearch")
	if m.ov.kind != ovInput || m.ov.inpPurpose != inpFindText {
		t.Fatalf("IncSearch in V expected ovInput/inpFindText, got %v/%v", m.ov.kind, m.ov.inpPurpose)
	}
	for _, r := range "second" {
		_ = m.handleOverlayKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	if m.tv.CurLine != 7 {
		t.Fatalf("live IncSearch expected jump to line 7 while typing, got %d", m.tv.CurLine)
	}
	_ = m.handleOverlayKey(keySpecial(tea.KeyEsc))
	if m.tv.CurLine != 0 {
		t.Fatalf("Esc from live IncSearch should restore start line 0, got %d", m.tv.CurLine)
	}
}
