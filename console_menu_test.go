package main

import (
	"archive/zip"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestContextMenuConsoleEntries(t *testing.T) {
	root := filepath.ToSlash(t.TempDir())
	proj := filepath.Join(filepath.FromSlash(root), "proj")
	sub := filepath.Join(proj, "subdir")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	txtFile := filepath.Join(proj, "readme.txt")
	if err := os.WriteFile(txtFile, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	zipPath := filepath.Join(proj, "pack.zip")
	if zf, err := os.Create(zipPath); err != nil {
		t.Fatal(err)
	} else {
		zw := zip.NewWriter(zf)
		w, _ := zw.Create("nested/inside.txt")
		_, _ = w.Write([]byte("zip body"))
		_ = zw.Close()
		_ = zf.Close()
	}

	m := newModel(Config{Root: root})
	ap := m.activePane()
	openPaneDirSync(m, ap, ProvLocal, filepath.ToSlash(proj), "first")

	findItemByName := func(name string) {
		for i, r := range ap.Rows {
			if !r.header && r.it.name == name {
				ap.Sel = i
				return
			}
		}
		t.Fatalf("item %q not found", name)
	}
	menuCmds := func() (map[string]choiceItem, []choiceItem) {
		_, items := m.buildFilerContextMenu(ap)
		byCmd := map[string]choiceItem{}
		for _, ci := range items {
			if p, ok := ci.Payload.(string); ok {
				byCmd[p] = ci
			}
		}
		return byCmd, items
	}

	// 1. 通常ファイル上: 「このフォルダでコンソールを開く」があり、CommandPrompt_CR は出ない。先頭も壊さない
	findItemByName("readme.txt")
	fileCmds, fileItems := menuCmds()
	if len(fileItems) == 0 || fileItems[0].Payload != "TextViewer" {
		t.Fatalf("expected TextViewer first, got %+v", fileItems)
	}
	if _, ok := fileCmds["CommandPrompt"]; !ok {
		t.Fatalf("expected CommandPrompt in Shift+X menu for local file")
	}
	if _, ok := fileCmds["CommandPrompt_CR"]; ok {
		t.Fatalf("did not expect CommandPrompt_CR when cursor is on a regular file")
	}

	// 2. フォルダ上: 両方 (現在のペイン + カーソル下のフォルダ) が出る
	findItemByName("subdir")
	dirCmds, _ := menuCmds()
	if _, ok := dirCmds["CommandPrompt"]; !ok {
		t.Fatalf("expected CommandPrompt in Shift+X menu for directory")
	}
	if _, ok := dirCmds["CommandPrompt_CR"]; !ok {
		t.Fatalf("expected CommandPrompt_CR in Shift+X menu when cursor is on directory")
	}

	// 3. 空の一覧 (cur == nil) でもアクティブフォルダ用のコンソール項目が出る
	ap.Rows = nil
	ap.Entries = nil
	ap.Sel = 0
	emptyCmds, _ := menuCmds()
	if _, ok := emptyCmds["CommandPrompt"]; !ok {
		t.Fatalf("expected CommandPrompt even when pane has no items")
	}

	// 4. ZIP 内サブフォルダ上: アーカイブ保存先用の CommandPrompt のみ (アーカイブ内仮想フォルダには _CR を出さない)
	openPaneDirSync(m, ap, ProvZip, filepath.ToSlash(zipPath), "first")
	zipCmds, _ := menuCmds()
	if _, ok := zipCmds["CommandPrompt"]; !ok {
		t.Fatalf("expected CommandPrompt inside archive")
	}
	if _, ok := zipCmds["CommandPrompt_CR"]; ok {
		t.Fatalf("did not expect CommandPrompt_CR inside archive")
	}

	// 5. リモートペインのディレクトリ上: CommandPrompt と CommandPrompt_CR の両方
	ap.Kind = ProvRemote
	ap.Machine = "devbox"
	ap.Dir = "/home/user"
	ap.Rows = []row{{it: item{kind: itDir, machine: "devbox", name: "work", path: "/home/user/work"}}}
	ap.Sel = 0
	remCmds, _ := menuCmds()
	if _, ok := remCmds["CommandPrompt"]; !ok || func() bool { _, e := remCmds["CommandPrompt_CR"]; return !e }() {
		t.Fatalf("expected both CommandPrompt and CommandPrompt_CR on remote directory, got %+v", remCmds)
	}

	// 6. context_menu.disable が機能する
	m.appCfg.ContextMenu.Disable = []string{"CommandPrompt_CR"}
	remDisabledCmds, _ := menuCmds()
	if _, ok := remDisabledCmds["CommandPrompt_CR"]; ok {
		t.Fatalf("expected CommandPrompt_CR disabled via context_menu.disable")
	}
	if _, ok := remDisabledCmds["CommandPrompt"]; !ok {
		t.Fatalf("CommandPrompt should still remain enabled")
	}
}

func TestTargetResolution(t *testing.T) {
	root := filepath.ToSlash(t.TempDir())
	proj := filepath.Join(filepath.FromSlash(root), "proj")
	sub := filepath.Join(proj, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	fPath := filepath.Join(proj, "a.txt")
	if err := os.WriteFile(fPath, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	arcPath := filepath.Join(proj, "arc.zip")
	_ = os.WriteFile(arcPath, []byte{}, 0o644)

	m := newModel(Config{Root: root})
	ap := m.activePane()

	// 1. ProvLocal: normal vs preferCursor
	ap.Kind = ProvLocal
	ap.Machine = "local"
	ap.Dir = filepath.ToSlash(proj)
	ap.Rows = []row{
		{it: item{kind: itDir, machine: "local", name: "sub", path: filepath.ToSlash(sub)}},
		{it: item{kind: itFile, machine: "local", name: "a.txt", path: filepath.ToSlash(fPath)}},
	}
	ap.Sel = 0
	tgt, errMsg := resolveConsoleTarget(m, false, "")
	if errMsg != "" || tgt.Remote || tgt.Dir != normLocal(proj) {
		t.Fatalf("local active dir = (%+v, %q), want %q", tgt, errMsg, normLocal(proj))
	}
	tgtCur, errMsg := resolveConsoleTarget(m, true, "")
	if errMsg != "" || tgtCur.Remote || tgtCur.Dir != normLocal(sub) {
		t.Fatalf("local cursor dir = (%+v, %q), want %q", tgtCur, errMsg, normLocal(sub))
	}
	ap.Sel = 1 // on file -> preferCursor falls back to active pane dir
	tgtFile, errMsg := resolveConsoleTarget(m, true, "")
	if errMsg != "" || tgtFile.Dir != normLocal(proj) {
		t.Fatalf("local preferCursor on file = (%+v, %q), want %q", tgtFile, errMsg, normLocal(proj))
	}

	// 2. ProvZip: resolves parent folder containing archive
	ap.Kind = ProvZip
	ap.Dir = filepath.ToSlash(arcPath) + "/inner/dir"
	tgtZip, errMsg := resolveConsoleTarget(m, false, "")
	if errMsg != "" || tgtZip.Remote || tgtZip.Dir != normLocal(proj) {
		t.Fatalf("zip target = (%+v, %q), want %q", tgtZip, errMsg, normLocal(proj))
	}

	// 3. ProvRemote: preserves machine and dir
	ap.Kind = ProvRemote
	ap.Machine = "worker1"
	ap.Dir = "/var/log"
	ap.Rows = []row{{it: item{kind: itDir, machine: "worker1", name: "nginx", path: "/var/log/nginx"}}}
	ap.Sel = 0
	tgtRem, errMsg := resolveConsoleTarget(m, false, "")
	if errMsg != "" || !tgtRem.Remote || tgtRem.Machine != "worker1" || tgtRem.Dir != "/var/log" {
		t.Fatalf("remote target = (%+v, %q)", tgtRem, errMsg)
	}
	tgtRemCur, errMsg := resolveConsoleTarget(m, true, "")
	if errMsg != "" || !tgtRemCur.Remote || tgtRemCur.Dir != "/var/log/nginx" {
		t.Fatalf("remote cursor dir = (%+v, %q)", tgtRemCur, errMsg)
	}

	// 4. ProvFind (virtual): Return > item > error when none
	ap.Kind = ProvFind
	ap.Machine = "local"
	ap.Dir = "@find:test"
	ap.Return = &PaneReturnState{Kind: ProvLocal, Machine: "local", Dir: filepath.ToSlash(proj)}
	tgtRet, errMsg := resolveConsoleTarget(m, false, "")
	if errMsg != "" || tgtRet.Dir != normLocal(proj) {
		t.Fatalf("virtual Return target = (%+v, %q)", tgtRet, errMsg)
	}

	// No Return, item has real local file -> resolves file's directory
	ap.Return = nil
	ap.Rows = []row{{it: item{kind: itFile, machine: "local", name: "a.txt", path: filepath.ToSlash(fPath)}}}
	ap.Sel = 0
	tgtRecItem, errMsg := resolveConsoleTarget(m, false, "")
	if errMsg != "" || tgtRecItem.Dir != normLocal(proj) {
		t.Fatalf("virtual item fallback = (%+v, %q)", tgtRecItem, errMsg)
	}

	// No Return and virtual item with no real path -> explanatory error, no fallback to Root
	ap.Rows = []row{{it: item{kind: itFile, name: "note", noEnter: true}}}
	ap.GitRoot = ""
	if tgtBad, errMsg := resolveConsoleTarget(m, false, ""); errMsg == "" {
		t.Fatalf("expected error for virtual pane without real folder, got %+v", tgtBad)
	}
}

func TestShellAndTerminalResolution(t *testing.T) {
	noEnv := func(string) string { return "" }
	noHave := func(string) bool { return false }
	noExists := func(string) bool { return false }

	// 1. Shell resolution
	shPwsh := resolveConsoleShell(ExternalConfig{}, noEnv, func(c string) bool { return c == "pwsh" }, noExists, "windows")
	if shPwsh.name != "pwsh" {
		t.Fatalf("expected pwsh preferred on Windows, got %+v", shPwsh)
	}
	shCmd := resolveConsoleShell(ExternalConfig{}, func(k string) string {
		if k == "ComSpec" {
			return `C:\Windows\System32\cmd.exe`
		}
		return ""
	}, noHave, func(p string) bool { return p == `C:\Windows\System32\cmd.exe` }, "windows")
	if !strings.EqualFold(shCmd.name, `C:\Windows\System32\cmd.exe`) {
		t.Fatalf("expected COMSPEC cmd.exe fallback, got %+v", shCmd)
	}
	shCustom := resolveConsoleShell(ExternalConfig{Shell: `"C:/Program Files/PowerShell/7/pwsh.exe" -NoLogo`}, noEnv, noHave, noExists, "windows")
	if shCustom.name != "C:/Program Files/PowerShell/7/pwsh.exe" || !slices.Equal(shCustom.args, []string{"-NoLogo"}) {
		t.Fatalf("unexpected custom shell spec: %+v", shCustom)
	}
	shUnix := resolveConsoleShell(ExternalConfig{}, func(k string) string {
		if k == "SHELL" {
			return "/bin/zsh"
		}
		return ""
	}, noHave, noExists, "linux")
	if shUnix.name != "/bin/zsh" {
		t.Fatalf("expected $SHELL /bin/zsh, got %+v", shUnix)
	}

	localTarget := consoleTarget{Dir: "C:/work/my proj"}
	remoteTarget := consoleTarget{Remote: true, Machine: "srv", Dir: "/srv/app dir"}

	// 2. Windows external terminals: wt.exe > wezterm-gui > cmd.exe /c start
	spWT, err := resolveExternalTerminalSpec("windows", localTarget, "ssh.exe", "", ExternalConfig{}, noEnv, func(c string) bool { return c == "wt.exe" || c == "pwsh" }, noExists)
	if err != nil || spWT.name != "wt.exe" || !slices.Equal(spWT.args, []string{"-d", `C:\work\my proj`, "pwsh"}) {
		t.Fatalf("unexpected wt local spec: %+v err=%v", spWT, err)
	}
	spWez, err := resolveExternalTerminalSpec("windows", remoteTarget, "ssh.exe", "alice@srv", ExternalConfig{}, noEnv, func(c string) bool { return c == "wezterm" }, noExists)
	if err != nil || spWez.name != "wezterm" || len(spWez.args) < 6 || spWez.args[0] != "start" || spWez.args[1] != "--" || spWez.args[2] != "ssh.exe" || spWez.args[3] != "-t" {
		t.Fatalf("unexpected wezterm remote spec: %+v err=%v", spWez, err)
	}
	if !strings.Contains(spWez.args[5], `cd -- '/srv/app dir'`) {
		t.Fatalf("expected quoted remote dir cd in ssh command, got %q", spWez.args[5])
	}
	spCmd, err := resolveExternalTerminalSpec("windows", localTarget, "ssh.exe", "", ExternalConfig{}, noEnv, noHave, noExists)
	if err != nil || !strings.HasSuffix(strings.ToLower(spCmd.name), "cmd.exe") || !slices.Equal(spCmd.args[:5], []string{"/c", "start", "", "/D", `C:\work\my proj`}) {
		t.Fatalf("unexpected windows cmd fallback spec: %+v err=%v", spCmd, err)
	}

	// 3. macOS: open -a Terminal for default local; osascript / wezterm for remote or custom shell
	spMac, err := resolveExternalTerminalSpec("darwin", consoleTarget{Dir: "/Users/alice/dev"}, "ssh", "", ExternalConfig{}, noEnv, noHave, noExists)
	if err != nil || spMac.name != "open" || !slices.Equal(spMac.args, []string{"-a", "Terminal", "/Users/alice/dev"}) {
		t.Fatalf("unexpected macOS Terminal spec: %+v err=%v", spMac, err)
	}
	spMacSSH, err := resolveExternalTerminalSpec("darwin", remoteTarget, "ssh", "alice@srv", ExternalConfig{}, noEnv, func(c string) bool { return c == "osascript" }, noExists)
	if err != nil || spMacSSH.name != "osascript" || !strings.Contains(strings.Join(spMacSSH.args, " "), "ssh") {
		t.Fatalf("unexpected macOS SSH osascript spec: %+v err=%v", spMacSSH, err)
	}

	// 4. Linux: x-terminal-emulator -> wezterm -> kitty -> alacritty -> error if none
	spLin, err := resolveExternalTerminalSpec("linux", consoleTarget{Dir: "/home/alice/dev"}, "ssh", "", ExternalConfig{}, noEnv, func(c string) bool { return c == "x-terminal-emulator" }, noExists)
	if err != nil || spLin.name != "x-terminal-emulator" || spLin.dir != "/home/alice/dev" || len(spLin.args) != 0 {
		t.Fatalf("unexpected linux x-terminal-emulator spec: %+v err=%v", spLin, err)
	}
	spLinSSH, err := resolveExternalTerminalSpec("linux", remoteTarget, "ssh", "alice@srv", ExternalConfig{}, noEnv, func(c string) bool { return c == "kitty" }, noExists)
	if err != nil || spLinSSH.name != "kitty" || spLinSSH.args[0] != "ssh" || spLinSSH.args[1] != "-t" {
		t.Fatalf("unexpected linux kitty SSH spec: %+v err=%v", spLinSSH, err)
	}
	if _, err := resolveExternalTerminalSpec("linux", consoleTarget{Dir: "/tmp"}, "ssh", "", ExternalConfig{}, noEnv, noHave, noExists); err == nil {
		t.Fatalf("expected error when no Linux terminal emulator exists")
	}
}

func TestCommandPromptAndConfigSchema(t *testing.T) {
	dir := filepath.ToSlash(t.TempDir())
	m := setupLocalModel(t, dir, []string{"a.txt"})
	m.cfg.DryRun = false
	var launched openSpec
	deps := commandPromptDeps{
		goos:   "windows",
		getenv: func(string) string { return "" },
		haveFn: func(c string) bool { return c == "wt.exe" || c == "pwsh" },
		launchFn: func(sp openSpec) (string, error) {
			launched = sp
			return sp.String(), nil
		},
		sshTargetFn: func(machine string) (string, error) {
			if machine != "dev" {
				return "", errors.New("unexpected machine")
			}
			return "alice@10.0.0.5", nil
		},
	}

	// 1. Local folder
	_ = m.launchCommandPromptWithDeps(deps, false, "")
	if launched.name != "wt.exe" || m.statusErr {
		t.Fatalf("expected wt.exe launch, got launched=%+v err=%v status=%q", launched, m.statusErr, m.status)
	}

	// 2. Remote folder starts ssh in the external terminal
	ap := m.activePane()
	ap.Kind, ap.Machine, ap.Dir = ProvRemote, "dev", "/opt/src"
	_ = m.launchCommandPromptWithDeps(deps, false, "")
	if joined := strings.Join(launched.args, " "); launched.name != "wt.exe" || !strings.Contains(joined, "alice@10.0.0.5") || !strings.Contains(joined, "/opt/src") {
		t.Fatalf("unexpected remote launch: %+v", launched)
	}

	// 3. An unresolved machine is reported without launching
	launched = openSpec{}
	ap.Machine = "none"
	_ = m.launchCommandPromptWithDeps(deps, false, "")
	if launched.name != "" || !m.statusErr {
		t.Fatalf("expected error for unknown machine, got launched=%+v status=%q", launched, m.status)
	}

	// 4. Schema / TOML; keys that are not in the schema are ignored
	if dump := defaultFilerTOML(); !strings.Contains(dump, "\nshell ") {
		t.Fatalf("defaultFilerTOML missing [external].shell")
	}
	cfg := defaultAppConfig()
	if err := cfg.mergeTOML("[external]\nshell = \"pwsh\"\nshell_direction = \"down\"\nshell_ratio = 0.35\nshell_focus = false\n"); err != nil {
		t.Fatalf("mergeTOML failed: %v", err)
	}
	if cfg.External.Shell != "pwsh" {
		t.Fatalf("unexpected parsed external config: %+v", cfg.External)
	}
}
