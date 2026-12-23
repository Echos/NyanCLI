package main

import (
	"archive/zip"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func makeZip(t *testing.T, zipPath string, files map[string]string) {
	t.Helper()
	f, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zw := zip.NewWriter(f)
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
}

func setupLocalModel(t *testing.T, dir string, filenames []string) *model {
	t.Helper()
	for _, fn := range filenames {
		p := filepath.Join(dir, fn)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("content:"+fn), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cfg := Config{Root: t.TempDir(), DryRun: true, App: defaultAppConfig()}
	m := newModel(cfg)
	m.w, m.h = 120, 36
	ap := m.activePane()
	ap.Kind = ProvLocal
	ap.Dir = filepath.ToSlash(dir)
	ents, err := listLocalWithAttrs(ap.Dir, true, false, SortNameAsc)
	if err != nil {
		t.Fatal(err)
	}
	ap.Entries = ents
	m.rebuildPaneRows(ap, 20)
	if len(ap.Rows) > 1 && ap.Rows[0].it.kind == itUp {
		ap.Sel = 1
		ap.SelKey = ap.Rows[1].it.key()
	}
	return m
}

func TestExeCommandsControlFlowAndLoopLimit(t *testing.T) {
	dir := t.TempDir()
	m := setupLocalModel(t, dir, []string{"alpha.txt", "beta.log"})

	// 1. Set (+=), %Var%, nested If/Else/EndIf, Repeat/Continue/Break/EndRepeat, Goto, Exit, Echo
	script := `
Set count = 0
Set total = 0
Repeat 6
  Set count += 1
  If count == 2
    Continue
  EndIf
  If count == 5
    Break
  EndIf
  If isfile && !isremote
    Set total += 10
  Else
    Set total += 1
  EndIf
EndRepeat
If count == 5
  Goto :after
EndIf
Echo unreachable
:after
Echo done total=%total% cur=%NamePart%
Exit 完了:%total%
Echo after-exit
`
	_ = m.runExeCommands(script, "", nil)
	if got := m.scriptVars["total"]; got != "30" {
		t.Fatalf("expected total=30, got %q (vars=%+v status=%q)", got, m.scriptVars, m.status)
	}
	if len(m.scriptEchoLog) != 1 || !strings.Contains(m.scriptEchoLog[0], "done total=30 cur=alpha.txt") {
		t.Fatalf("unexpected echo log: %+v (status=%q)", m.scriptEchoLog, m.status)
	}
	if m.status != "完了:30" {
		t.Fatalf("expected Exit status 完了:30, got %q", m.status)
	}

	// 2. Predefined %Var% expansion checks
	m.scriptBuffer = []string{"line0", "line1"}
	m.scriptBufIdx = 1
	expanded := m.expandExeVars("%NamePart%|%BaseName%|%BufferCount%|%BufferIndex%|%BufferLine%|%TabNo%")
	if expanded != "alpha.txt|alpha|2|1|line1|1" {
		t.Fatalf("unexpected variable expansion: %q", expanded)
	}

	// 3. Syntax errors must report line numbers
	for _, tc := range []struct {
		name   string
		src    string
		wantLn string
	}{
		{"unclosed if", "Echo ok\nIf true\nEcho x", "行 2"},
		{"unmatched endif", "Echo ok\nEndIf", "行 2"},
		{"unclosed repeat", "Repeat 3\nEcho x", "行 1"},
		{"unknown label", "Echo ok\nGoto :missing", "行 2"},
	} {
		if _, err := compileExeScript(tc.src, ""); err == nil || !strings.Contains(err.Error(), tc.wantLn) {
			t.Fatalf("%s: expected error containing %q, got %v", tc.name, tc.wantLn, err)
		}
	}

	// 4. Infinite loop abort guard (maxExeScriptSteps)
	m2 := setupLocalModel(t, dir, []string{"alpha.txt"})
	m2.runExeCommands("Set n = 0\nRepeat\n  Set n += 1\nEndRepeat", "", nil)
	if !m2.statusErr || !strings.Contains(m2.status, "上限") {
		t.Fatalf("expected infinite loop abort error, got err=%v status=%q", m2.statusErr, m2.status)
	}

	// 5. Interactive Input + MsgBoxYN + resume flow
	m3 := setupLocalModel(t, dir, []string{"alpha.txt"})
	m3.runExeCommands("Input myvar, タイトル, 質問, def\nMsgBoxYN Confirm %myvar%\nIf %ModalResult% == Yes\n  Echo confirmed=%myvar%\nEndIf", "", nil)
	if m3.ov.kind != ovInput || m3.ov.inpPurpose != inpScriptVar {
		t.Fatalf("expected ovInput(inpScriptVar), got kind=%d purpose=%d", m3.ov.kind, m3.ov.inpPurpose)
	}
	m3.ov.input.SetValue("nyan_val")
	_ = m3.handleKey(tea.KeyMsg{Type: tea.KeyEnter})
	if m3.ov.kind != ovConfirm || m3.ov.cnfPurpose != cnfScriptMsg {
		t.Fatalf("expected ovConfirm(cnfScriptMsg) after Input submit, got kind=%d status=%q", m3.ov.kind, m3.status)
	}
	_ = m3.handleKey(keyRune('y'))
	if m3.scriptVars["myvar"] != "nyan_val" || m3.scriptModalResult != "Yes" {
		t.Fatalf("unexpected script resume state: myvar=%q ModalResult=%q", m3.scriptVars["myvar"], m3.scriptModalResult)
	}
	if len(m3.scriptEchoLog) == 0 || m3.scriptEchoLog[0] != "confirmed=nyan_val" {
		t.Fatalf("expected script resume echo confirmed=nyan_val, got %+v", m3.scriptEchoLog)
	}

	// 6. WaitForTask pauses while TaskRunning > 0 and resumes on completion check
	m4 := setupLocalModel(t, dir, []string{"alpha.txt"})
	m4.tasks.tasks[1] = &managedTask{progress: TaskProgress{ID: 1, State: TaskRunning}}
	m4.tasks.order = []int{1}
	m4.runExeCommands("WaitForTask\nEcho after_wait", "", nil)
	if m4.script == nil || !m4.script.WaitTasks || len(m4.scriptEchoLog) != 0 {
		t.Fatalf("expected WaitForTask to pause while task running")
	}
	m4.tasks.tasks[1].progress.State = TaskDone
	if m4.script != nil && m4.script.WaitTasks && activeTaskCount(m4.tasks) == 0 {
		m4.script.WaitTasks = false
		_ = m4.stepExeScript()
	}
	if len(m4.scriptEchoLog) != 1 || m4.scriptEchoLog[0] != "after_wait" {
		t.Fatalf("expected WaitForTask to resume when tasks finish, echoLog=%+v", m4.scriptEchoLog)
	}
}

func TestExeCommandFileAndCmdFileList(t *testing.T) {
	dir := t.TempDir()
	m := setupLocalModel(t, dir, []string{"note.txt"})
	cmdDir := filepath.Join(filepath.FromSlash(m.cfg.Root), "commands")
	if err := os.MkdirAll(cmdDir, 0o755); err != nil {
		t.Fatal(err)
	}
	goodFile := filepath.Join(cmdDir, "demo.nbt")
	badFile := filepath.Join(cmdDir, "broken.nbt")
	if err := os.WriteFile(goodFile, []byte("; comment\nSet greeting = hello\nEcho %greeting%:%ThisName%\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(badFile, []byte("Echo line1\nIf true\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Run :@demo.nbt via ExeCommands_@demo.nbt
	_ = m.executeCommandString("ExeCommands_@demo.nbt", false)
	if m.scriptVars["greeting"] != "hello" || len(m.scriptEchoLog) != 1 || !strings.Contains(m.scriptEchoLog[0], filepath.ToSlash(goodFile)) {
		t.Fatalf("expected :@demo.nbt to run and populate ThisName, vars=%+v echo=%+v status=%q", m.scriptVars, m.scriptEchoLog, m.status)
	}

	// Run :@broken.nbt reports line-numbered syntax error
	_ = m.executeCommandString("@broken.nbt", false)
	if !m.statusErr || !strings.Contains(m.status, "行 2") {
		t.Fatalf("expected broken script error with 行 2, got err=%v status=%q", m.statusErr, m.status)
	}

	// Run :CmdFileList opens overlay, selects, and executes demo.nbt on Enter
	m.scriptEchoLog = nil
	_ = m.executeCommandString("CmdFileList", false)
	if m.ov.kind != ovCmdFileList || len(m.ov.items) < 2 {
		t.Fatalf("expected ovCmdFileList with >=2 items, got kind=%d items=%d", m.ov.kind, len(m.ov.items))
	}
	for i, it := range m.ov.items {
		if strings.Contains(it.Label, "demo.nbt") {
			m.ov.sel = i
			break
		}
	}
	_ = m.handleKey(tea.KeyMsg{Type: tea.KeyEnter})
	if m.ov.kind != ovNone || len(m.scriptEchoLog) != 1 {
		t.Fatalf("expected CmdFileList Enter to close overlay and execute demo.nbt, kind=%d echo=%+v", m.ov.kind, m.scriptEchoLog)
	}
}

func TestEventsAndOptionDlgEventsTab(t *testing.T) {
	dir := t.TempDir()
	subDir := filepath.Join(dir, "sub")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	subTxt := filepath.Join(subDir, "doc.txt")
	if err := os.WriteFile(subTxt, []byte("hello line1\nhello line2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	zipPath := filepath.Join(dir, "pack.zip")
	makeZip(t, zipPath, map[string]string{"inside.txt": "zip-body"})

	m := setupLocalModel(t, dir, []string{"root.txt"})
	m.appCfg.Events = EventsConfig{
		OnAppStart:  "Echo EV:OnAppStart",
		OnAppClose:  "Echo EV:OnAppClose",
		OnCurChange: "Echo EV:OnCurChange",
		OnTabChange: "Echo EV:OnTabChange",
		OnFindOpend: "Echo EV:OnFindOpend",
		OnTvOpened:  "Echo EV:OnTvOpened",
		OnTvClosed:  "Echo EV:OnTvClosed",
		OnIvOpened:  "Echo EV:OnIvOpened",
		OnIvClosed:  "Echo EV:OnIvClosed",
		OnArcOpend:  "Echo EV:OnArcOpend",
	}

	// Startup triggers once
	_ = m.triggerStartupEvents()
	_ = m.triggerStartupEvents()
	// Directory navigation triggers OnCurChange
	_ = m.openPaneLocation(m.activePane(), ProvLocal, "", filepath.ToSlash(subDir), "")
	// Tab create/switch triggers OnTabChange
	_ = m.executeCommandString("AddTab", false)
	_ = m.switchToTab(0)
	// Find opener triggers OnFindOpend
	_, _ = m.Update(findDoneMsg{
		paneID: m.activePane().ID,
		query:  "doc.txt",
		items:  []item{{kind: itFile, name: "doc.txt", path: filepath.ToSlash(subTxt)}},
	})
	// Text viewer open & close trigger OnTvOpened / OnTvClosed
	m.openTextViewerFor(item{kind: itFile, name: "doc.txt", path: filepath.ToSlash(subTxt)})
	m.setMode(ModeFiler)
	// Image viewer open & close trigger OnIvOpened / OnIvClosed
	imgPath := filepath.Join(dir, "pic.png")
	makeTestPNG(t, imgPath, 16, 16, "quad")
	_ = m.openImageViewer(item{kind: itFile, name: "pic.png", path: filepath.ToSlash(imgPath)}, false)
	m.setMode(ModeFiler)
	// Archive enter triggers OnArcOpend
	_ = m.openPaneLocation(m.activePane(), ProvZip, "", filepath.ToSlash(zipPath), "")
	// App close triggers OnAppClose
	_ = m.quitApp()

	seen := map[string]bool{}
	for _, ev := range m.eventHistory {
		seen[ev] = true
	}
	for _, ev := range allEventNames {
		if !seen[ev] {
			t.Fatalf("event %s was never fired; history=%+v", ev, m.eventHistory)
		}
	}

	// Recursion guard: OnCurChange calling itself while active must be skipped
	m.eventHistory = nil
	m.firingEvents = map[string]bool{"OnCurChange": true}
	_ = m.fireEvent("OnCurChange")
	if len(m.eventHistory) != 0 {
		t.Fatalf("expected non-reentrant OnCurChange to be blocked while already firing, got %+v", m.eventHistory)
	}
	delete(m.firingEvents, "OnCurChange")

	// OptionDlg must show Events tab ("イベント") at index 4 and Keymap tab ("キー割り当て") at index 5
	_ = m.openOptionDlg("")
	if m.ov.kind != ovOptionDlg || len(optionCategories) < 6 {
		t.Fatalf("expected OptionDlg with >=6 tabs, got kind=%d cats=%+v", m.ov.kind, optionCategories)
	}
	if optionCategories[4] != "イベント" || optionCategories[5] != "キー割り当て" {
		t.Fatalf("unexpected tab names at 4/5: %+v", optionCategories)
	}
	_ = m.handleKey(keyRune('5')) // switch to 5:イベント
	if m.ov.opt == nil || m.ov.opt.catIdx != 4 {
		t.Fatalf("expected hotkey '5' to select Events tab (idx 4), got %+v", m.ov.opt)
	}
}

func TestFolderConfigFileAndDotNyanDlg(t *testing.T) {
	parent := t.TempDir()
	child := filepath.Join(parent, "child")
	isolated := filepath.Join(child, "isolated")
	outside := t.TempDir()
	for _, d := range []string{child, isolated, outside} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.WriteFile(filepath.Join(child, ".secret"), []byte("hidden"), 0o644)
	_ = os.WriteFile(filepath.Join(child, "visible.txt"), []byte("pub"), 0o644)
	// Conflicting NyanFi .nyanfi file that MUST be ignored completely!
	_ = os.WriteFile(filepath.Join(child, ".nyanfi"), []byte("[Filer]\nSortMode=D\nShowHideAtr=0\nHandled=0\nDescription=MUST_IGNORE\n"), 0o644)

	// Parent .nyancli.toml sets sort, show_hidden, exe_commands
	parentCfg := "sort = \"size_desc\"\nshow_hidden = true\ndescription = \"parent-desc\"\nexe_commands = \"Set from_folder = parent\"\n"
	if err := os.WriteFile(filepath.Join(parent, folderConfigFileName), []byte(parentCfg), 0o644); err != nil {
		t.Fatal(err)
	}
	// Child inherits parent's sort/show_hidden/exe_commands and overrides path_mask & handled
	childCfg := "path_mask = \"*.txt\"\nhandled = true\n"
	if err := os.WriteFile(filepath.Join(child, folderConfigFileName), []byte(childCfg), 0o644); err != nil {
		t.Fatal(err)
	}
	// Isolated sets inherit = false and different sort
	isolatedCfg := "inherit = false\nsort = \"name_desc\"\nshow_hidden = false\n"
	if err := os.WriteFile(filepath.Join(isolated, folderConfigFileName), []byte(isolatedCfg), 0o644); err != nil {
		t.Fatal(err)
	}

	m := setupLocalModel(t, parent, nil)
	m.appCfg.General.FolderCommands = true
	m.appCfg.Events.OnCurChange = "Echo OnCurFired"
	ap := m.activePane()
	baseSort := ap.Sort
	baseHidden := m.appCfg.General.ShowHidden

	// Enter child -> inherits parent sort=SizeDesc & show_hidden=true & exe_commands, suppresses OnCurChange because handled=true, ignores .nyanfi
	_ = m.openPaneLocation(ap, ProvLocal, "", filepath.ToSlash(child), "")
	if ap.Sort != SortSizeDesc || ap.PathMask != "*.txt" {
		t.Fatalf("expected inherited SortSizeDesc + PathMask *.txt, got sort=%v mask=%q", ap.Sort, ap.PathMask)
	}
	if m.scriptVars["from_folder"] != "parent" {
		t.Fatalf("expected inherited exe_commands to set from_folder=parent, got %q", m.scriptVars["from_folder"])
	}
	for _, ev := range m.eventHistory {
		if ev == "OnCurChange" {
			t.Fatalf("handled=true in .nyancli.toml must suppress OnCurChange")
		}
	}

	// Enter isolated -> inherit=false stops parent inheritance
	_ = m.openPaneLocation(ap, ProvLocal, "", filepath.ToSlash(isolated), "")
	if ap.Sort != SortNameDesc || ap.PathMask != "" {
		t.Fatalf("inherit=false should reset inherited path_mask and apply name_desc, got sort=%v mask=%q", ap.Sort, ap.PathMask)
	}

	// Leave to outside -> baseline sort & show_hidden restored + OnCurChange fires again
	_ = m.openPaneLocation(ap, ProvLocal, "", filepath.ToSlash(outside), "")
	if ap.Sort != baseSort || m.appCfg.General.ShowHidden != baseHidden || ap.PathMask != "" {
		t.Fatalf("leaving .nyancli.toml folder must restore baseline sort=%v (got %v), hidden=%v (got %v), mask=%q",
			baseSort, ap.Sort, baseHidden, m.appCfg.General.ShowHidden, ap.PathMask)
	}
	foundCurEv := false
	for _, ev := range m.eventHistory {
		if ev == "OnCurChange" {
			foundCurEv = true
		}
	}
	if !foundCurEv {
		t.Fatalf("expected OnCurChange to fire when entering outside folder without handled=true")
	}

	// DotNyanDlg creates .nyancli.toml in outside dir (never creating .nyanfi)
	_ = m.executeCommandString("DotNyanDlg", false)
	if m.ov.kind != ovDotNyan {
		t.Fatalf("expected ovDotNyan overlay, got %d", m.ov.kind)
	}
	m.ov.dotNyan.Description = "my folder note"
	m.ov.dotNyan.Handled = true
	_ = m.handleKey(keyRune('s')) // save
	savedRaw, err := os.ReadFile(filepath.Join(outside, folderConfigFileName))
	if err != nil {
		t.Fatalf("expected %s created by DotNyanDlg: %v", folderConfigFileName, err)
	}
	if !strings.Contains(string(savedRaw), `description = "my folder note"`) || !strings.Contains(string(savedRaw), "handled = true") {
		t.Fatalf("unexpected .nyancli.toml contents:\n%s", string(savedRaw))
	}
	if _, err := os.Stat(filepath.Join(outside, ".nyanfi")); !os.IsNotExist(err) {
		t.Fatalf("DotNyanDlg must never create .nyanfi")
	}
}

func TestImportNyanFiExpanded(t *testing.T) {
	srcDir := t.TempDir()
	dstRoot := t.TempDir()

	// Sibling WORKLIST.nwl and TAGDATA.TXT in srcDir (must stay read-only)
	nwlPath := filepath.Join(srcDir, "WORKLIST.nwl")
	nwlBody := "C:\\work\\one.txt\n"
	_ = os.WriteFile(nwlPath, []byte(nwlBody), 0o644)

	tagPath := filepath.Join(srcDir, "TAGDATA.TXT")
	tagBody := "C:\\work\\one.txt\twork\t重要\n"
	_ = os.WriteFile(tagPath, []byte(tagBody), 0o644)

	iniPath := filepath.Join(srcDir, "NyanFi.INI")
	iniBody := `[Option]
SureCopy=1
SureMove=1
SureDelete=0
SureCmpDel=1
SureUnPack=1
SureExit=1
ShowSystemAtr=1
LoopFilerCursor=1
RestoreViewLine=0
IndSort=1
SortMode=2
SortModeR=3
WorkListFile=WORKLIST.nwl
TagDataFile=TAGDATA.TXT

[EventCmdList]
OnAppStart=Echo started
OnTvOpened=ShowLineNo

[Color]
bgList=0x00302010
fgList=0x00FFFFFF
`
	_ = os.WriteFile(iniPath, []byte(iniBody), 0o644)

	tomlOut, isINI, err := importNyanFiAuto(iniPath, dstRoot)
	if err != nil || !isINI {
		t.Fatalf("importNyanFiAuto failed: err=%v isINI=%v", err, isINI)
	}
	for _, want := range []string{
		"confirm_copy = true",
		"confirm_move = true",
		"confirm_delete = false",
		"confirm_comp_delete = true",
		"confirm_unpack = true",
		"confirm_exit = true",
		"show_system = true",
		"loop_cursor = true",
		"restore_view_line = false",
		`left_sort = "mtime_desc"`,
		`right_sort = "size_desc"`,
		"[events]",
		`on_app_start = "Echo started"`,
		`on_tv_opened = "ShowLineNo"`,
		"[color]",
		`bg_list = "#102030"`,
		`fg_list = "#FFFFFF"`,
	} {
		if !strings.Contains(tomlOut, want) {
			t.Fatalf("imported TOML missing %q:\n%s", want, tomlOut)
		}
	}

	// Verify TOML parses back into AppConfig cleanly via applySchemaTables
	doc, err := parseTOML(tomlOut)
	if err != nil {
		t.Fatalf("generated TOML invalid: %v", err)
	}
	cfg := defaultAppConfig()
	applySchemaTables(cfg, doc, "test")
	if cfg.Events.OnAppStart != "Echo started" || cfg.ColorOverrides["bg_list"] != "#102030" {
		t.Fatalf("parsed config mismatch: events=%+v colors=%+v", cfg.Events, cfg.ColorOverrides)
	}

	// Verify sibling WORKLIST and TAGDATA were imported to dstRoot without modifying originals
	if got, _ := os.ReadFile(nwlPath); string(got) != nwlBody {
		t.Fatalf("WORKLIST.nwl was unexpectedly modified")
	}
	if got, _ := os.ReadFile(tagPath); string(got) != tagBody {
		t.Fatalf("TAGDATA.TXT was unexpectedly modified")
	}
	if _, err := os.Stat(filepath.Join(dstRoot, "state", "tags.json")); err != nil {
		t.Fatalf("expected tags.json imported under dstRoot: %v", err)
	}
	wlEntries, err := os.ReadDir(filepath.Join(dstRoot, "state", "worklists"))
	if err != nil || len(wlEntries) == 0 {
		t.Fatalf("expected worklist json imported under dstRoot, err=%v entries=%d", err, len(wlEntries))
	}
}

func TestWinOnlyGuardsAndPortableCFHDROP(t *testing.T) {
	// 1. CF_HDROP binary roundtrip works on all OSes
	paths := []string{`C:\Users\me\Documents\日本語.txt`, `D:\Work\app.exe`}
	raw := encodeDropFilesCFHDROP(paths)
	got, err := decodeDropFilesCFHDROP(raw)
	if err != nil || len(got) != len(paths) || got[0] != paths[0] || got[1] != paths[1] {
		t.Fatalf("CF_HDROP roundtrip failed: got=%+v err=%v", got, err)
	}

	// 2. WSL UNC detection
	for _, p := range []string{`\\wsl$\Ubuntu\home\u\f.txt`, `//wsl.localhost/Debian/etc/hosts`} {
		if !isWSLUNCPath(p) {
			t.Fatalf("expected %q to be detected as WSL UNC path", p)
		}
	}
	if isWSLUNCPath(`C:\Users\me\f.txt`) {
		t.Fatalf("local drive must not be marked WSL UNC")
	}

	// 3. Builtin command specs keep all 6 Windows-only command names registered on all OSes
	dir := t.TempDir()
	m := setupLocalModel(t, dir, []string{"file.txt"})
	for _, name := range []string{"CopyToClip", "CutToClip", "Paste", "PropertyDlg", "CreateShortcut", "CreateHardLink"} {
		if _, ok := m.reg.Lookup(name); !ok {
			t.Fatalf("command %s must remain registered on all OSes", name)
		}
	}

	// 4. Archive / Remote / WSL UNC guards trigger properly
	ap := m.activePane()

	if _, reason := validateWinLocalTargets(ap, []item{{kind: itFile, machine: "local", name: "file.txt", path: `\\wsl$\Ubuntu\tmp\file.txt`}}, "CopyToClip"); !strings.Contains(reason, "WSL") && isWindowsOnlyOS() {
		t.Fatalf("expected WSL guard on Windows, got reason=%q", reason)
	}
	zipPane := &PaneState{Kind: ProvZip}
	if _, reason := validateWinPasteDestDir(zipPane); reason == "" {
		t.Fatalf("expected ProvZip paste rejection")
	}
	remotePane := &PaneState{Kind: ProvRemote}
	if _, reason := validateWinLocalTargets(remotePane, []item{{kind: itFile, name: "a", path: "/a"}}, "PropertyDlg"); reason == "" {
		t.Fatalf("expected ProvRemote property rejection")
	}

	// 5. Shift+X context menu checks OS visibility
	_, items := m.buildFilerContextMenu(ap)
	hasCopyToClip := false
	for _, ci := range items {
		if ci.Payload == "CopyToClip" {
			hasCopyToClip = true
		}
	}
	if runtime.GOOS == "windows" && !hasCopyToClip {
		t.Fatalf("expected CopyToClip in Shift+X menu on local Windows pane")
	}
	if runtime.GOOS != "windows" && hasCopyToClip {
		t.Fatalf("CopyToClip must NOT appear in Shift+X menu outside Windows")
	}
	if runtime.GOOS != "windows" {
		_ = m.executeCommandString("CopyToClip", false)
		if !m.statusErr || !strings.Contains(m.status, "Windows") {
			t.Fatalf("non-Windows CopyToClip must show Windows-only reason, got err=%v status=%q", m.statusErr, m.status)
		}
	}
}

func TestWinOnlyRealWindowsOps(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows API integration tests run only on Windows")
	}

	dir := t.TempDir()
	dstDir := filepath.Join(dir, "dest")
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		t.Fatal(err)
	}
	srcFile := filepath.Join(dir, "source.txt")
	if err := os.WriteFile(srcFile, []byte("hello-win"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Real HardLink
	hlPath := filepath.Join(dir, "hardlink.txt")
	if err := winCreateHardLink(hlPath, srcFile); err != nil {
		if linkErr := os.Link(srcFile, filepath.Join(dir, "std_hardlink.txt")); linkErr != nil && (strings.Contains(err.Error(), "Access is denied") || os.IsPermission(linkErr)) {
			t.Logf("CreateHardLink blocked by sandbox/OS policy (%v / os.Link=%v); skipping hardlink SameFile assertion", err, linkErr)
		} else {
			t.Fatalf("winCreateHardLink failed (os.Link=%v): %v", linkErr, err)
		}
	} else {
		fi1, err1 := os.Stat(srcFile)
		fi2, err2 := os.Stat(hlPath)
		if err1 != nil || err2 != nil || !os.SameFile(fi1, fi2) {
			t.Fatalf("hardlink failed SameFile check: err1=%v err2=%v same=%v", err1, err2, os.SameFile(fi1, fi2))
		}
	}

	// 2. Real COM Shortcut (.lnk)
	lnkPath := filepath.Join(dir, "source.lnk")
	if err := winCreateShortcut(srcFile, lnkPath, dir, "NyanCLI test shortcut"); err != nil {
		t.Fatalf("winCreateShortcut failed: %v", err)
	}
	lnkData, err := os.ReadFile(lnkPath)
	if err != nil || len(lnkData) < 4 || lnkData[0] != 'L' || lnkData[1] != 0 || lnkData[2] != 0 || lnkData[3] != 0 {
		t.Fatalf("invalid .lnk Shell Link header: err=%v len=%d", err, len(lnkData))
	}

	// 3. PropertyDlg DryRun across F / V / I
	m := setupLocalModel(t, dir, nil)
	_ = m.executeCommandString("PropertyDlg", false)
	if m.statusErr || !strings.Contains(m.status, "[dry-run] プロパティダイアログ") {
		t.Fatalf("unexpected DryRun PropertyDlg status: err=%v status=%q", m.statusErr, m.status)
	}
	m.openTextViewerFor(item{kind: itFile, machine: "local", name: "source.txt", path: filepath.ToSlash(srcFile)})
	_ = m.executeCommandString("PropertyDlg", false)
	if m.statusErr || !strings.Contains(m.status, "[dry-run] プロパティダイアログ") {
		t.Fatalf("unexpected TV DryRun PropertyDlg status: err=%v status=%q", m.statusErr, m.status)
	}
	m.setMode(ModeFiler)

	// 4. Real Windows Clipboard roundtrip (opt-in only via NYANCLI_TEST_REAL_CLIPBOARD=1)
	t.Run("RealClipboard", func(t *testing.T) {
		if os.Getenv("NYANCLI_TEST_REAL_CLIPBOARD") != "1" {
			t.Skip("real Windows clipboard test skipped by default (set NYANCLI_TEST_REAL_CLIPBOARD=1 to enable)")
		}
		if err := winClipboardSetFiles([]string{srcFile}, false); err != nil {
			t.Fatalf("winClipboardSetFiles copy failed: %v", err)
		}
		clipPaths, isCut, err := winClipboardGetFiles()
		if err != nil {
			t.Fatalf("winClipboardGetFiles failed: %v", err)
		}
		if isCut || len(clipPaths) != 1 || !strings.EqualFold(filepath.Clean(clipPaths[0]), filepath.Clean(srcFile)) {
			t.Fatalf("unexpected CF_HDROP clipboard contents: paths=%+v isCut=%v", clipPaths, isCut)
		}

		if err := winClipboardSetFiles([]string{srcFile}, true); err != nil {
			t.Fatalf("winClipboardSetFiles cut failed: %v", err)
		}
		_, isCut2, err := winClipboardGetFiles()
		if err != nil {
			t.Fatalf("winClipboardGetFiles cut failed: %v", err)
		}
		if !isCut2 {
			t.Fatalf("expected Preferred DropEffect to report isCut=true")
		}

		mPaste := setupLocalModel(t, dstDir, nil)
		mPaste.cfg.DryRun = false
		_ = mPaste.pasteFromWinClip()
		waitTaskQueueDrain(t, mPaste)
		if !fileExists(filepath.Join(dstDir, "source.txt")) {
			t.Fatalf("expected source.txt pasted into %s, status=%q", dstDir, mPaste.status)
		}
		if fileExists(srcFile) {
			t.Fatalf("expected cut paste to move source.txt out of %s", dir)
		}
	})
}

func TestWinClipboardMockCopyCutPasteAndCFHDROP(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("CopyToClip / CutToClip / Paste commands execute only on Windows")
	}

	origSet := winClipSetHook
	origGet := winClipGetHook
	defer func() {
		winClipSetHook = origSet
		winClipGetHook = origGet
	}()

	var rawCFDrop []byte
	var dropEff uint32
	winClipSetHook = func(paths []string, cut bool) error {
		nativePaths := make([]string, 0, len(paths))
		for _, p := range paths {
			nativePaths = append(nativePaths, filepath.FromSlash(p))
		}
		rawCFDrop = encodeDropFilesCFHDROP(nativePaths)
		if cut {
			dropEff = winDropEffectMove
		} else {
			dropEff = winDropEffectCopy
		}
		return nil
	}
	winClipGetHook = func() ([]string, bool, error) {
		paths, err := decodeDropFilesCFHDROP(rawCFDrop)
		if err != nil {
			return nil, false, err
		}
		return paths, (dropEff & winDropEffectMove) != 0, nil
	}

	root := t.TempDir()
	srcDir := filepath.Join(root, "src")
	dstCopyDir := filepath.Join(root, "dst-copy")
	dstMoveDir := filepath.Join(root, "dst-move")
	for _, d := range []string{srcDir, dstCopyDir, dstMoveDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	copyFile := filepath.Join(srcDir, "copy.txt")
	moveFile := filepath.Join(srcDir, "move.txt")
	if err := os.WriteFile(copyFile, []byte("copy-body"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(moveFile, []byte("move-body"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. CopyToClip + Paste -> waits for background task completion; keeps original & writes dest
	mSrc := setupLocalModel(t, srcDir, []string{"copy.txt", "move.txt"})
	mSrc.cfg.DryRun = false
	for i, r := range mSrc.activePane().Rows {
		if !r.header && r.it.name == "copy.txt" {
			mSrc.activePane().Sel = i
			break
		}
	}
	_ = mSrc.copyOrCutFilesToWinClip(false)
	if mSrc.statusErr {
		t.Fatalf("CopyToClip failed: %q", mSrc.status)
	}

	mCopyDst := setupLocalModel(t, dstCopyDir, nil)
	mCopyDst.cfg.DryRun = false
	_ = mCopyDst.pasteFromWinClip()
	if mCopyDst.statusErr {
		t.Fatalf("Copy Paste failed before background task: status=%q", mCopyDst.status)
	}
	waitTaskQueueDrain(t, mCopyDst)
	if !fileExists(filepath.Join(dstCopyDir, "copy.txt")) || !fileExists(copyFile) {
		t.Fatalf("copy paste expected both src and dst files present (status=%q)", mCopyDst.status)
	}

	// 2. CutToClip + Paste -> waits for background move completion; removes original & creates dest
	for i, r := range mSrc.activePane().Rows {
		if !r.header && r.it.name == "move.txt" {
			mSrc.activePane().Sel = i
			break
		}
	}
	_ = mSrc.copyOrCutFilesToWinClip(true)
	if mSrc.statusErr {
		t.Fatalf("CutToClip failed: %q", mSrc.status)
	}

	mMoveDst := setupLocalModel(t, dstMoveDir, nil)
	mMoveDst.cfg.DryRun = false
	_ = mMoveDst.pasteFromWinClip()
	if mMoveDst.statusErr {
		t.Fatalf("Cut Paste failed before background task: status=%q", mMoveDst.status)
	}
	waitTaskQueueDrain(t, mMoveDst)
	if !fileExists(filepath.Join(dstMoveDir, "move.txt")) {
		t.Fatalf("expected move.txt pasted into %s, status=%q", dstMoveDir, mMoveDst.status)
	}
	if fileExists(moveFile) {
		t.Fatalf("expected cut paste to move move.txt out of %s", srcDir)
	}

	// 3. Clipboard read error propagates cleanly without panicking
	winClipGetHook = func() ([]string, bool, error) {
		return nil, false, os.ErrPermission
	}
	if cmd := mMoveDst.pasteFromWinClip(); cmd != nil || !mMoveDst.statusErr || !strings.Contains(mMoveDst.status, "貼り付け失敗") {
		t.Fatalf("expected paste error status on clipboard failure, got cmd=%v err=%v status=%q", cmd != nil, mMoveDst.statusErr, mMoveDst.status)
	}
}

func TestShellCommandPromptAndEditIniFile(t *testing.T) {
	dir := t.TempDir()
	m := setupLocalModel(t, dir, []string{"file.txt"})

	// 1. Default key '!' maps to ExeCommandLine
	if keys := m.appCfg.Keys.KeysForCommand(ModeFiler, "ExeCommandLine"); len(keys) == 0 || keys[0] != "!" {
		t.Fatalf("expected '!' bound to ExeCommandLine, got %+v", keys)
	}

	// 2. ExeCommandLine executes shell command in active pane Dir
	m.cfg.DryRun = false
	cmd := m.runShellCommandLine("echo hello_shell")
	if cmd == nil {
		t.Fatalf("expected tea.Cmd from runShellCommandLine")
	}
	msg := cmd()
	done, ok := msg.(shellCmdDoneMsg)
	if !ok || done.err != nil || !strings.Contains(done.out, "hello_shell") {
		t.Fatalf("unexpected shellCmdDoneMsg: %+v", msg)
	}
	// Rejects remote pane
	m.activePane().Kind = ProvRemote
	if c2 := m.runShellCommandLine("echo nope"); c2 != nil || !m.statusErr {
		t.Fatalf("expected remote ExeCommandLine rejection")
	}
	m.activePane().Kind = ProvLocal

	// 3. CommandPrompt opens an external terminal in the active pane Dir
	var launched openSpec
	_ = m.launchCommandPromptWithDeps(commandPromptDeps{
		goos:   "windows",
		getenv: func(string) string { return "" },
		haveFn: func(c string) bool { return c == "wt.exe" || c == "pwsh" },
		launchFn: func(sp openSpec) (string, error) {
			launched = sp
			return sp.String(), nil
		},
	}, false, "")
	if launched.name != "wt.exe" || !strings.Contains(launched.String()+launched.dir, filepath.FromSlash(dir)) {
		t.Fatalf("unexpected CommandPrompt launch: %+v", launched)
	}

	// 4. EditIniFile initializes state/nyancli.local.toml if missing and resolves editor spec in DryRun
	m.cfg.DryRun = true
	m.cfg.ConfigPath = ""
	_ = m.executeCommandString("EditIniFile", false)
	localIni := localConfigPath(m.cfg.Root)
	if !fileExists(localIni) {
		t.Fatalf("expected EditIniFile to initialize missing %s", localIni)
	}
	if m.statusErr || !strings.Contains(m.status, "[dry-run] EditIniFile:") {
		t.Fatalf("unexpected EditIniFile dry-run status: err=%v status=%q", m.statusErr, m.status)
	}
	// Reload config from edited INI updates live model appCfg
	if err := os.WriteFile(localIni, []byte("[general]\nloop_cursor = true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = m.reloadAppConfig()
	if !m.appCfg.General.LoopCursor {
		t.Fatalf("expected reloadAppConfig to apply loop_cursor = true")
	}
	_ = fmt.Sprintf("verified %s", localIni)
}

// 受け取ったフォルダの .nyancli.toml のコマンドは、設定で許すまで動かさない
func TestFolderCommandsOffByDefault(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, folderConfigFileName), []byte("exe_commands = \"Set ran = yes\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m := setupLocalModel(t, dir, []string{"a.txt"})
	m.applyFolderConfigForPane(m.activePane(), true)
	if m.scriptVars["ran"] != "" || !strings.Contains(m.status, "folder_commands") {
		t.Fatalf("既定で実行した: vars=%v status=%q", m.scriptVars, m.status)
	}
	m.appCfg.General.FolderCommands = true
	m.applyFolderConfigForPane(m.activePane(), true)
	if m.scriptVars["ran"] != "yes" {
		t.Fatalf("設定で許しても実行しない: %v", m.scriptVars)
	}
}

// ファイルの中身や名前にある端末の制御の列を、そのまま端末へ出さない
func TestPreviewDropsTerminalControls(t *testing.T) {
	dir := t.TempDir()
	m := setupLocalModel(t, dir, []string{"a.txt"})
	body := "x\x1b]52;c;ZXZpbA==\x07y\x1b[2Jz\x1b]0;evil\x07\u009b2J\n"
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	ap := m.activePane()
	ap.Rows = append(ap.Rows, row{it: item{kind: itFile, machine: "local", path: "/x/n", name: "n\x1b]0;evil\x07.txt"}})
	m.previewSync()
	v := m.View()
	for _, bad := range []string{"\x1b]52", "\x1b[2J", "\x1b]0;", "\u009b", "\x07"} {
		if strings.Contains(v, bad) {
			t.Errorf("画面に %q が出た", bad)
		}
	}
}

func TestDropControls(t *testing.T) {
	for in, want := range map[string]string{
		"資料.txt":                        "資料.txt",
		"\x1b[1;38;2;1;2;3mA\x1b[0m":    "\x1b[1;38;2;1;2;3mA\x1b[0m",
		"\x1b[5CB":                      "\x1b[5CB",
		"a\x1b]0;x\x07b":                "a?]0;x?b",
		"\x1b_Ga=T,t=f;L2V0Yw==\x1b\\c": "?_Ga=T,t=f;L2V0Yw==?\\c",
		"a\rb\u009b2J":                  "a?b?2J",
	} {
		if got := dropControls(in); got != want {
			t.Errorf("%q → %q, want %q", in, got, want)
		}
	}
}
