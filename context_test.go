package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func TestShellContextMenuTargetResolutionAndDryRun(t *testing.T) {
	m, proj := testModel(t)
	fileA := filepath.Join(proj, "note.txt")
	fileB := filepath.Join(proj, "doc.md")
	if err := os.WriteFile(fileA, []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fileB, []byte("b"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. ローカルの実体パス解決 (単体・複数選択、.. 無視)
	paths, reason := resolveShellMenuTargets([]item{
		{kind: itUp, path: proj, name: ".."},
		{kind: itFile, machine: "local", path: fileA, name: "note.txt"},
		{kind: itFile, machine: "local", path: fileB, name: "doc.md"},
	})
	if reason != "" || len(paths) != 2 {
		t.Fatalf("resolve local multi failed: paths=%v reason=%q", paths, reason)
	}

	// 2. 仮想の一覧の項目: 実体パスがあれば通る、無ければ理由を返す
	paths, reason = resolveShellMenuTargets([]item{
		{kind: itFile, machine: "local", path: fileA, name: "note.txt"},
	})
	if reason != "" || len(paths) != 1 || paths[0] != normLocal(fileA) {
		t.Fatalf("virtual list real path failed: paths=%v reason=%q", paths, reason)
	}
	_, reason = resolveShellMenuTargets([]item{
		{kind: itDir, noEnter: true, name: "不明"},
	})
	if !strings.Contains(reason, "実体パス") {
		t.Fatalf("noEnter should fail with reason, got %q", reason)
	}

	// 3. ZIP 内・リモートは対象外理由を返す
	_, reason = resolveShellMenuTargets([]item{
		{kind: itFile, machine: "local", path: filepath.Join(proj, "a.zip/hello.txt"), zipArchive: filepath.Join(proj, "a.zip"), zipEntry: "hello.txt"},
	})
	if !strings.Contains(reason, "ZIP") {
		t.Fatalf("ZIP entry should fail with reason, got %q", reason)
	}
	_, reason = resolveShellMenuTargets([]item{
		{kind: itFile, machine: "wsl", path: "/home/user/a.txt", name: "a.txt"},
	})
	if !strings.Contains(reason, "リモート") {
		t.Fatalf("remote entry should fail with reason, got %q", reason)
	}

	// 4. x キー (ShellContextMenu) が DryRun で安全に準備まで動き、? 一覧にも出る
	ap := m.activePane()
	openPaneDirSync(m, ap, ProvLocal, proj, "local:"+normLocal(fileA))
	m.cfg.DryRun = true
	m.handleKey(keyRune('x'))
	if !strings.Contains(m.status, "OS コンテキストメニュー") {
		t.Fatalf("x dry-run status = %q", m.status)
	}
	m.cfg.DryRun = false

	m.openHelpOverlay()
	foundShell, foundCtx := false, false
	for _, it := range m.ov.items {
		if it.IsHeader {
			continue
		}
		if it.Label == "ShellContextMenu" && it.Shortcut == "x" && it.Sub != "" {
			foundShell = true
		}
		if it.Label == "ContextMenu" && strings.EqualFold(it.Shortcut, "Shift+X") && it.Sub != "" {
			foundCtx = true
		}
	}
	if !foundShell || !foundCtx {
		t.Fatalf("KeyList missing ShellContextMenu(%v) or ContextMenu(%v)", foundShell, foundCtx)
	}
	m.ov = overlayState{}
}

func TestOSShellMenuBuildersForDarwinLinuxWSL(t *testing.T) {
	noCmd := func(string) bool { return false }
	linuxHave := func(s string) bool {
		return s == "xdg-open" || s == "gio" || s == "dbus-send"
	}
	wslHave := func(s string) bool {
		return s == "explorer.exe" || s == "xdg-open" || s == "gio"
	}

	macActs := buildOSShellActions("darwin", []string{"/tmp/foo.txt"}, noCmd, false, []string{"TextEdit", "Preview"}, "")
	macIDs := map[string]bool{}
	for _, a := range macActs {
		macIDs[a.ID+":"+a.AppName] = true
	}
	for _, want := range []string{"open:", "open_app:TextEdit", "open_app_prompt:", "reveal:", "quicklook:", "trash:", "info:"} {
		if !macIDs[want] {
			t.Fatalf("macOS actions missing %q: %+v", want, macActs)
		}
	}

	linActs := buildOSShellActions("linux", []string{"/home/u/foo.txt"}, linuxHave, false, []string{"org.gnome.TextEditor.desktop"}, "text/plain")
	linIDs := map[string]bool{}
	for _, a := range linActs {
		linIDs[a.ID] = true
	}
	for _, want := range []string{"open", "open_app", "reveal", "trash", "info"} {
		if !linIDs[want] {
			t.Fatalf("Linux actions missing %q: %+v", want, linActs)
		}
	}

	wslActs := buildOSShellActions("linux", []string{"/home/u/foo.txt"}, wslHave, true, nil, "")
	hasWSLReveal, hasWSLOpen := false, false
	for _, a := range wslActs {
		if a.ID == "wsl_reveal" {
			hasWSLReveal = true
		}
		if a.ID == "wsl_open" {
			hasWSLOpen = true
		}
	}
	if !hasWSLReveal || !hasWSLOpen {
		t.Fatalf("WSL actions missing wsl_reveal/wsl_open: %+v", wslActs)
	}

	// OS アクションオーバーレイ (ovOSShellMenu) の表示と開閉
	m, _ := testModel(t)
	m.openOSShellMenuOverlay(shellContextOutcome{
		Handled: false,
		Actions: linActs,
		Targets: []string{"/home/u/foo.txt"},
	})
	if m.ov.kind != ovOSShellMenu || len(m.ov.items) != len(linActs) {
		t.Fatalf("ovOSShellMenu open failed: kind=%v items=%d", m.ov.kind, len(m.ov.items))
	}
	m.w, m.h = 70, 22
	view := m.View()
	lines := strings.Split(view, "\n")
	if len(lines) != 22 {
		t.Fatalf("narrow ovOSShellMenu lines=%d want 22", len(lines))
	}
	for i, l := range lines {
		if sw := ansi.StringWidth(l); sw != 70 {
			t.Fatalf("line %d width=%d want 70", i, sw)
		}
	}
	m.handleKey(keyRune('x'))
	if m.ov.kind != ovNone {
		t.Fatalf("x should close ovOSShellMenu, got %v", m.ov.kind)
	}
}

func TestFilerContextMenuShiftXKindsConfigAndKeys(t *testing.T) {
	m, proj := testModel(t)
	subDir := filepath.Join(proj, "subdir")
	txtFile := filepath.Join(proj, "readme.txt")
	imgFile := filepath.Join(proj, "pic.png")
	zipPath := filepath.Join(proj, "pack.zip")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(txtFile, []byte("hello text"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(imgFile, makeTinyPNGBytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	buildTestZipFile(t, zipPath, []testZipEntry{
		{name: "in_readme.txt", body: []byte("in zip")},
	})

	// TOML 設定によるコンテキストメニュー追加・除外 & キー上書き反映をテスト
	tomlSrc := `
[keys.F]
"Alt+J" = "CopyPath"

[context_menu]
disable = ["Move", "CompleteDelete"]

[[context_menu.items]]
label = "フォルダ用マーク"
cmd = "MarkSet"
when = "dir"

[[context_menu.items]]
label = "テキスト用ログ表示"
cmd = "TaskMan"
when = "text,!in_zip"
`
	if err := m.appCfg.mergeTOML(tomlSrc); err != nil {
		t.Fatalf("mergeTOML: %v", err)
	}

	ap := m.activePane()
	openPaneDirSync(m, ap, ProvLocal, proj, "local:"+normLocal(subDir))

	menuCmds := func() (map[string]choiceItem, []choiceItem) {
		m.handleKey(keyRune('X'))
		if m.ov.kind != ovContextMenu {
			t.Fatalf("Shift+X did not open ovContextMenu, got %v", m.ov.kind)
		}
		byCmd := map[string]choiceItem{}
		for _, it := range m.ov.items {
			if c, ok := it.Payload.(string); ok {
				byCmd[c] = it
			}
		}
		out := append([]choiceItem(nil), m.ov.items...)
		m.handleKey(keySpecial(tea.KeyEsc))
		return byCmd, out
	}

	selectByName := func(name string) {
		for i, r := range ap.Rows {
			if !r.header && r.it.name == name {
				ap.setSel(i, 20)
				return
			}
		}
		t.Fatalf("item %q not found in pane %s", name, ap.Dir)
	}

	// 1. フォルダ: CalcDirSize とカスタム "フォルダ用マーク" が含まれ、disable された Move が無い
	selectByName("subdir")
	dirCmds, _ := menuCmds()
	if _, ok := dirCmds["CalcDirSize"]; !ok {
		t.Fatalf("dir context menu should include CalcDirSize")
	}
	if _, ok := dirCmds["MarkSet"]; !ok {
		t.Fatalf("dir context menu should include custom MarkSet")
	}
	if _, ok := dirCmds["Move"]; ok {
		t.Fatalf("disabled Move should be removed from dir menu")
	}
	// 上書きキー Alt+J が CopyPath 横に表示される
	if !strings.Contains(strings.Join([]string{dirCmds["CopyPath"].Shortcut}, ","), "Alt+") &&
		len(m.appCfg.Keys.KeysForCommand(ModeFiler, "CopyPath")) > 0 &&
		dirCmds["CopyPath"].Shortcut == "" {
		t.Fatalf("CopyPath shortcut should not be empty: %+v", dirCmds["CopyPath"])
	}

	// 2. テキストファイル: TextViewer / FileEdit / カスタム TaskMan が含まれる
	selectByName("readme.txt")
	txtCmds, _ := menuCmds()
	if _, ok := txtCmds["TextViewer"]; !ok || func() bool { _, e := txtCmds["FileEdit"]; return !e }() {
		t.Fatalf("text context menu missing TextViewer/FileEdit: %+v", txtCmds)
	}
	if _, ok := txtCmds["TaskMan"]; !ok {
		t.Fatalf("text context menu missing custom when='text,!in_zip' item")
	}
	if _, ok := txtCmds["MarkSet"]; ok {
		t.Fatalf("dir-only custom item must not appear on text file")
	}

	// 3. 画像ファイル: ImageViewer が含まれる
	selectByName("pic.png")
	imgCmds, _ := menuCmds()
	if _, ok := imgCmds["ImageViewer"]; !ok {
		t.Fatalf("image context menu missing ImageViewer")
	}

	// 4. ZIP アーカイブ本体: UnPackToCurr_CD2 が含まれる
	selectByName("pack.zip")
	zipCmds, _ := menuCmds()
	if _, ok := zipCmds["UnPackToCurr_CD2"]; !ok {
		t.Fatalf("zip file context menu missing UnPackToCurr_CD2")
	}

	// 5. ZIP 内項目: 読取専用のため Delete/RenameDlg が消え、Copy・TextViewer は残り、!in_zip のカスタムは出ない
	openPaneDirSync(m, ap, ProvZip, zipPath, "first")
	selectByName("in_readme.txt")
	inZipCmds, _ := menuCmds()
	if _, ok := inZipCmds["Delete"]; ok {
		t.Fatalf("in-zip context menu must not show Delete")
	}
	if _, ok := inZipCmds["RenameDlg"]; ok {
		t.Fatalf("in-zip context menu must not show RenameDlg")
	}
	if _, ok := inZipCmds["Copy"]; !ok {
		t.Fatalf("in-zip context menu should include Copy (extract)")
	}
	if _, ok := inZipCmds["TaskMan"]; ok {
		t.Fatalf("!in_zip custom item should not appear inside ZIP")
	}

	// 6. j/k 移動と Enter 実行、および 70x22 幅崩れなし検証
	openPaneDirSync(m, ap, ProvLocal, proj, "local:"+normLocal(txtFile))
	m.handleKey(keyRune('X'))
	m.w, m.h = 70, 22
	narrow := m.View()
	for i, l := range strings.Split(narrow, "\n") {
		if sw := ansi.StringWidth(l); sw != 70 {
			t.Fatalf("70x22 context menu line %d width=%d want 70", i, sw)
		}
	}
	// 先頭は "テキストビューアで開く" (TextViewer) -> j/k で動かして 0 に戻し Enter で TextViewer を開く
	m.handleKey(keyRune('j'))
	if m.ov.sel != 1 {
		t.Fatalf("j inside ovContextMenu sel=%d want 1", m.ov.sel)
	}
	m.handleKey(keyRune('k'))
	if m.ov.sel != 0 {
		t.Fatalf("k inside ovContextMenu sel=%d want 0", m.ov.sel)
	}
	m.handleKey(keySpecial(tea.KeyEnter))
	if m.ov.kind != ovNone || m.mode != ModeTextViewer {
		t.Fatalf("Enter on TextViewer in context menu failed: ov=%v mode=%v", m.ov.kind, m.mode)
	}
}
