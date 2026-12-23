package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func resetRemoteTestState() {
	sshMu.Lock()
	sshTargets = map[string]string{}
	cachedMachines = nil
	machinesLoaded = false
	sshMu.Unlock()
}

func TestRemoteRegDirAddEditContextAndOpen(t *testing.T) {
	resetRemoteTestState()
	defer resetRemoteTestState()

	prevMachinesHook := machinesHook
	prevListHook := remoteListHook
	defer func() {
		machinesHook = prevMachinesHook
		remoteListHook = prevListHook
	}()

	hookCalls := 0
	machinesHook = func(ctx context.Context, cfg Config) ([]machineInfo, error) {
		hookCalls++
		return []machineInfo{
			{Label: "wsl", Target: "wsl", Enabled: true},
			{Label: "cloud", Target: "ocihome", Enabled: true},
			{Label: "pi", Target: "pi.example", Enabled: true},
		}, nil
	}
	remoteListHook = func(ctx context.Context, cfg Config, machine, dir string, showHidden bool, mode SortMode) ([]item, error) {
		return []item{
			{kind: itDir, machine: machine, name: "sub", path: pathCleanRemote(dir, "sub")},
			{kind: itFile, machine: machine, name: "readme.md", path: pathCleanRemote(dir, "readme.md")},
		}, nil
	}

	m, proj := testModel(t)
	root := filepath.FromSlash(m.cfg.Root)
	localPath := filepath.Join(root, "state", "nyancli.local.toml")
	// 既存のローカル登録と他セクションがそのまま保持・読込できる前提
	initialLocal := "# keep header\n[general]\nuse_trash = false\n\n[[reg_dirs]]\nkey = \"L\"\nlabel = \"LocalProj\"\npath = " + tomlQuote(proj) + "\n"
	if err := os.WriteFile(localPath, []byte(initialLocal), 0o644); err != nil {
		t.Fatal(err)
	}
	loadedCfg, warns := loadAppConfig(m.cfg.Root, "")
	if len(warns) > 0 {
		t.Fatalf("loadAppConfig warnings: %v", warns)
	}
	m.appCfg = loadedCfg

	// 1. リモートフォルダ (wsl:/home/user/work) を開いた状態で G -> a 登録
	if cmd := m.openPaneLocation(m.activePane(), ProvRemote, "wsl", "/home/user/work", "first"); cmd != nil {
		m.Update(cmd())
	}
	ap := m.activePane()
	if ap.Kind != ProvRemote || ap.DisplayURI() != "wsl:/home/user/work" {
		t.Fatalf("failed to open mock remote dir: Kind=%v URI=%q err=%q", ap.Kind, ap.DisplayURI(), ap.Err)
	}

	m.handleKey(keyRune('g'))
	if m.ov.kind != ovRegDir {
		t.Fatalf("expected ovRegDir, got %v", m.ov.kind)
	}
	m.handleKey(keyRune('a'))
	if m.ov.regSub != "add" || m.ov.input3.Value() != "wsl:/home/user/work" {
		t.Fatalf("expected remote prefill wsl:/home/user/work, sub=%q input3=%q", m.ov.regSub, m.ov.input3.Value())
	}
	m.ov.input.SetValue("v")
	m.ov.input2.SetValue("WSLDev")
	// Enter で キー -> ラベル -> パス -> 保存確定
	m.handleKey(keySpecial(tea.KeyEnter))
	m.handleKey(keySpecial(tea.KeyEnter))
	m.handleKey(keySpecial(tea.KeyEnter))
	if m.ov.regSub != "" {
		t.Fatalf("expected remote add to commit, regSub=%q err=%q", m.ov.regSub, m.ov.regErr)
	}

	// G の一覧でリモート項目にマシン名が分かる印が付いていること
	foundWSLItem := false
	for _, it := range m.ov.items {
		if rc, ok := it.Payload.(regDirChoice); ok && rc.entry.Path == "wsl:/home/user/work" {
			foundWSLItem = true
			if !strings.Contains(it.Tag, "SSH:wsl") {
				t.Fatalf("expected SSH:wsl machine badge on regDir item, got Tag=%q", it.Tag)
			}
		}
	}
	if !foundWSLItem {
		t.Fatalf("wsl:/home/user/work not found in G overlay items")
	}

	// 狭い・広い画面でも幅崩れしない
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

	// 2. r (編集) で machine:/path を手入力して別マシンへ変更できる (大文字 CLOUD:/ -> cloud:/ へ正規化)
	for i, it := range m.ov.items {
		if rc, ok := it.Payload.(regDirChoice); ok && rc.entry.Path == "wsl:/home/user/work" {
			m.ov.sel = i
			break
		}
	}
	m.handleKey(keyRune('r'))
	if m.ov.regSub != "edit" {
		t.Fatalf("expected edit sub-mode, got %q", m.ov.regSub)
	}
	m.ov.input3.SetValue("CLOUD:/srv/app/")
	m.ov.input2.SetValue("OCIApp")
	m.handleRegDirKey(tea.KeyMsg{}, "ctrl+enter")
	if m.ov.regSub != "" {
		t.Fatalf("expected edit commit, sub=%q err=%q", m.ov.regSub, m.ov.regErr)
	}
	if hookCalls == 0 {
		t.Fatalf("expected machinesHook called to resolve oci")
	}

	// 未登録マシン・空パスは拒否してフォームを維持する
	for i, it := range m.ov.items {
		if rc, ok := it.Payload.(regDirChoice); ok && rc.entry.Path == "cloud:/srv/app" {
			m.ov.sel = i
			break
		}
	}
	m.handleKey(keyRune('r'))
	m.ov.input3.SetValue("unknownbox:/tmp")
	m.handleRegDirKey(tea.KeyMsg{}, "ctrl+enter")
	if m.ov.regSub != "edit" || m.ov.regErr == "" {
		t.Fatalf("expected unknown machine rejected and form kept open, sub=%q err=%q", m.ov.regSub, m.ov.regErr)
	}
	m.handleKey(keySpecial(tea.KeyEsc))

	// state/nyancli.local.toml へ保存・再読込後もローカル項目とリモート項目が共存する
	reloaded, warns2 := loadAppConfig(m.cfg.Root, "")
	if len(warns2) > 0 || reloaded.General.UseTrash {
		t.Fatalf("reloaded local config broken: warns=%v trash=%v", warns2, reloaded.General.UseTrash)
	}
	var hasLocal, hasRemote bool
	for _, rd := range reloaded.localRegDirs() {
		if rd.Path == proj {
			hasLocal = true
		}
		if rd.Path == "cloud:/srv/app" && strings.EqualFold(rd.Key, "V") {
			hasRemote = true
		}
	}
	if !hasLocal || !hasRemote {
		t.Fatalf("expected both local and remote reg_dirs persisted, got: %+v", reloaded.localRegDirs())
	}

	// 3. G の一覧でショートカットキー (v) を押すとそのリモートフォルダが開き、Shift+Enter で反対側ペインも開く
	if cmd := m.openPaneLocation(m.activePane(), ProvLocal, "local", proj, ""); cmd != nil {
		m.Update(cmd())
	}
	jumpCmd := m.handleKey(keyRune('v'))
	if jumpCmd != nil {
		m.Update(jumpCmd())
	}
	if m.activePane().Kind != ProvRemote || m.activePane().DisplayURI() != "cloud:/srv/app" {
		t.Fatalf("shortcut v should open cloud:/srv/app, got Kind=%v URI=%q", m.activePane().Kind, m.activePane().DisplayURI())
	}

	// 4. @find などの非ディレクトリ上から G -> a で手入力追加 (pi:/home/pi)
	if cmd := m.openPaneLocation(m.activePane(), ProvFind, "local", "@find:test", ""); cmd != nil {
		m.Update(cmd())
	}
	m.handleKey(keyRune('g'))
	m.handleKey(keyRune('a'))
	if m.ov.regSub != "add" || m.ov.regFocus != 2 {
		t.Fatalf("expected add form focused on path field from @find, sub=%q focus=%d", m.ov.regSub, m.ov.regFocus)
	}
	m.ov.input3.SetValue("pi:/home/pi")
	m.ov.input.SetValue("u")
	m.handleKey(keySpecial(tea.KeyEnter))
	if m.ov.regSub != "" {
		t.Fatalf("manual add from @find failed: sub=%q err=%q", m.ov.regSub, m.ov.regErr)
	}
	// Shift+Enter で反対側ペインに pi:/home/pi を開く
	for i, it := range m.ov.items {
		if rc, ok := it.Payload.(regDirChoice); ok && rc.entry.Path == "pi:/home/pi" {
			m.ov.sel = i
			break
		}
	}
	oppCmd := m.handleRegDirKey(tea.KeyMsg{}, "shift+enter")
	if oppCmd != nil {
		m.Update(oppCmd())
	}
	if m.oppositePane().Kind != ProvRemote || m.oppositePane().DisplayURI() != "pi:/home/pi" {
		t.Fatalf("Shift+Enter should open pi:/home/pi in opposite pane, got Kind=%v URI=%q", m.oppositePane().Kind, m.oppositePane().DisplayURI())
	}

	// 5. Shift+X メニューからリモートフォルダ登録 (カーソルがフォルダ上 -> このフォルダを登録 / ファイル上 -> 現在のフォルダを登録)
	if cmd := m.openPaneLocation(m.activePane(), ProvRemote, "wsl", "/home/user/work", "first"); cmd != nil {
		m.Update(cmd())
	}
	// sub フォルダ上
	for i, r := range m.activePane().Rows {
		if !r.header && r.it.name == "sub" {
			m.activePane().Sel = i
			break
		}
	}
	m.handleKey(keyRune('X'))
	if m.ov.kind != ovContextMenu {
		t.Fatalf("Shift+X did not open context menu")
	}
	foundSubReg := false
	for i, it := range m.ov.items {
		if cmdStr, ok := it.Payload.(string); ok && cmdStr == "RegDirAdd wsl:/home/user/work/sub" {
			foundSubReg = true
			m.ov.sel = i
			break
		}
	}
	if !foundSubReg {
		t.Fatalf("expected RegDirAdd wsl:/home/user/work/sub in Shift+X menu, items=%+v", m.ov.items)
	}
	m.handleKey(keySpecial(tea.KeyEnter))
	if m.ov.kind != ovRegDir || m.ov.regSub != "add" || m.ov.input3.Value() != "wsl:/home/user/work/sub" {
		t.Fatalf("Shift+X RegDirAdd did not prefill remote subdir: kind=%v sub=%q path=%q", m.ov.kind, m.ov.regSub, m.ov.input3.Value())
	}
	m.handleKey(keySpecial(tea.KeyEsc))
	m.handleKey(keySpecial(tea.KeyEsc))

	// readme.md (リモートファイル) 上の Shift+X でも現在のフォルダを登録が出る
	for i, r := range m.activePane().Rows {
		if !r.header && r.it.name == "readme.md" {
			m.activePane().Sel = i
			break
		}
	}
	m.handleKey(keyRune('X'))
	foundCurrReg := false
	for _, it := range m.ov.items {
		if cmdStr, ok := it.Payload.(string); ok && cmdStr == "RegDirAdd" {
			foundCurrReg = true
			break
		}
	}
	if !foundCurrReg {
		t.Fatalf("expected RegDirAdd on remote file context menu")
	}
	m.handleKey(keySpecial(tea.KeyEsc))

	// ? ヘルプにもリモート登録の説明が出ていること
	m.openHelpOverlay()
	foundHelp := false
	for _, it := range m.ov.items {
		if it.Label == "RegDirDlg" && strings.Contains(it.Sub, "machine:/path") {
			foundHelp = true
			break
		}
	}
	if !foundHelp {
		t.Fatalf("? help missing updated remote RegDirDlg description")
	}
}

func TestRemoteRegDirTimeoutAndErrorRollback(t *testing.T) {
	resetRemoteTestState()
	defer resetRemoteTestState()

	prevListHook := remoteListHook
	prevMachinesHook := machinesHook
	prevTimeout := remoteListTimeout
	defer func() {
		remoteListHook = prevListHook
		machinesHook = prevMachinesHook
		remoteListTimeout = prevTimeout
	}()

	machinesHook = func(ctx context.Context, cfg Config) ([]machineInfo, error) {
		return []machineInfo{
			{Label: "cloud", Target: "ocihome", Enabled: true},
		}, nil
	}

	m, proj := testModel(t)
	ap := m.activePane()
	if cmd := m.openPaneLocation(ap, ProvLocal, "local", proj, "first"); cmd != nil {
		m.Update(cmd())
	}
	origEntryCount := len(ap.Entries)
	origPick := ""
	if cur := ap.currentItem(); cur != nil {
		origPick = cur.key()
	}

	// リモートの登録ディレクトリを追加しておく (実接続なし)
	m.appCfg.replaceRegDirsBySource("local", []RegDirEntry{
		{Key: "O", Label: "CloudDown", Path: "cloud:/home/ubuntu/down", Source: "local"},
	})

	// Case 1: タイムアウト時は固まらず、理由をステータスに出して元の画面へ戻る
	remoteListTimeout = 40 * time.Millisecond
	remoteListHook = func(ctx context.Context, cfg Config, machine, dir string, showHidden bool, mode SortMode) ([]item, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}

	m.handleKey(keyRune('g'))
	start := time.Now()
	jumpCmd := m.handleKey(keyRune('o'))
	if jumpCmd == nil {
		t.Fatal("expected async load cmd for remote reg_dir")
	}
	msg := jumpCmd()
	elapsed := time.Since(start)
	if elapsed > 2*time.Second {
		t.Fatalf("remote timeout took too long: %s", elapsed)
	}
	m.Update(msg)

	if ap.Kind != ProvLocal || !sameKey(ap.Dir, proj) || len(ap.Entries) != origEntryCount || ap.Err != "" || ap.Loading {
		t.Fatalf("expected clean rollback to %s (%d entries), got Kind=%v Dir=%q entries=%d Err=%q Loading=%v",
			proj, origEntryCount, ap.Kind, ap.Dir, len(ap.Entries), ap.Err, ap.Loading)
	}
	if cur := ap.currentItem(); origPick != "" && (cur == nil || cur.key() != origPick) {
		t.Fatalf("expected cursor restored to %q, got %+v", origPick, cur)
	}
	if !m.statusErr || !strings.Contains(m.status, "タイムアウト") || !strings.Contains(m.status, "cloud:/home/ubuntu/down") {
		t.Fatalf("expected timeout reason in status, statusErr=%v status=%q", m.statusErr, m.status)
	}

	// Case 2: 接続エラー時も固まらず、理由を出して元の画面に戻る
	remoteListTimeout = time.Second
	remoteListHook = func(ctx context.Context, cfg Config, machine, dir string, showHidden bool, mode SortMode) ([]item, error) {
		return nil, errors.New("ssh: connect to host ocihome port 22: Connection refused")
	}
	m.handleKey(keyRune('g'))
	jumpCmd2 := m.handleKey(keyRune('o'))
	m.Update(jumpCmd2())

	if ap.Kind != ProvLocal || !sameKey(ap.Dir, proj) || ap.Err != "" {
		t.Fatalf("expected rollback on ssh error, got Kind=%v Dir=%q Err=%q", ap.Kind, ap.Dir, ap.Err)
	}
	if !m.statusErr || !strings.Contains(m.status, "Connection refused") {
		t.Fatalf("expected connection error reason in status, status=%q", m.status)
	}
}

func pathCleanRemote(dir, elem string) string {
	return strings.TrimRight(dir, "/") + "/" + elem
}
