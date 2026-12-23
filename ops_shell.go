package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"os/exec"
	pathpkg "path"
	"path/filepath"
	"runtime"
	"strings"
	"unicode/utf16"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
)

const winOnlyFeatureMsg = "この機能は Windows 専用です (現在の OS では利用できません)"

func isWindowsOnlyOS() bool {
	return runtime.GOOS == "windows"
}

func isWSLUNCPath(p string) bool {
	n := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(p), `\`, "/"))
	return strings.HasPrefix(n, "//wsl$/") || strings.HasPrefix(n, "//wsl.localhost/")
}

func validateWinLocalTargets(ap *PaneState, items []item, opLabel string) ([]string, string) {
	if !isWindowsOnlyOS() {
		return nil, winOnlyFeatureMsg
	}
	if ap != nil {
		switch {
		case ap.Kind == ProvZip:
			return nil, opLabel + ": アーカイブ内では実行できない"
		case ap.Kind == ProvRemote:
			return nil, opLabel + ": リモート (SSH) ペインでは実行できない"
		case ap.Kind.IsVirtual():
			return nil, opLabel + ": 仮想一覧では実行できない"
		}
	}
	var out []string
	for _, it := range items {
		if it.kind == itUp {
			continue
		}
		if isWSLUNCPath(it.path) {
			return nil, opLabel + ": WSL ネットワークパスには使えない (" + it.path + ")"
		}
		if it.remote() || it.inZip() {
			return nil, opLabel + ": リモートまたはアーカイブ内の項目には使えない"
		}
		if it.path != "" {
			out = append(out, normLocal(it.path))
		}
	}
	if len(out) == 0 {
		return nil, opLabel + ": 対象ファイルが選ばれていない"
	}
	return out, ""
}

func validateWinPasteDestDir(ap *PaneState) (string, string) {
	if !isWindowsOnlyOS() {
		return "", winOnlyFeatureMsg
	}
	if ap == nil {
		return "", "貼り付け: アクティブペインがない"
	}
	switch {
	case ap.Kind == ProvZip:
		return "", "貼り付け: アーカイブ内には貼り付けできない (読取専用)"
	case ap.Kind == ProvRemote:
		return "", "貼り付け: リモート (SSH) ペインには貼り付けできない"
	case ap.Kind != ProvLocal:
		return "", "貼り付け: ローカルフォルダを開いて実行してください"
	case isWSLUNCPath(ap.Dir):
		return "", "貼り付け: WSL ネットワークパスには貼り付けできない"
	case !isDir(ap.Dir):
		return "", "貼り付け先フォルダが存在しない: " + ap.Dir
	}
	return normLocal(ap.Dir), ""
}

// --- CF_HDROP (DROPFILES) binary codec (portable & cross-platform testable) ---

const (
	winDropEffectCopy uint32 = 1
	winDropEffectMove uint32 = 2
)

// encodeDropFilesCFHDROP は DROPFILES 構造体 (20 bytes) + UTF-16LE NULL 区切りファイルパス列 + 終端 NULL を生成する。
func encodeDropFilesCFHDROP(paths []string) []byte {
	var buf bytes.Buffer
	// DROPFILES: pFiles=20, pt=(0,0), fNC=0, fWide=1 (UTF-16)
	_ = binary.Write(&buf, binary.LittleEndian, uint32(20))
	_ = binary.Write(&buf, binary.LittleEndian, int32(0))
	_ = binary.Write(&buf, binary.LittleEndian, int32(0))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(1))
	for _, p := range paths {
		np := strings.ReplaceAll(p, "/", `\`)
		u := utf16.Encode([]rune(np))
		for _, ch := range u {
			_ = binary.Write(&buf, binary.LittleEndian, ch)
		}
		_ = binary.Write(&buf, binary.LittleEndian, uint16(0))
	}
	_ = binary.Write(&buf, binary.LittleEndian, uint16(0))
	return buf.Bytes()
}

// decodeDropFilesCFHDROP は CF_HDROP バイト列からファイルパス一覧を取り出す。
func decodeDropFilesCFHDROP(raw []byte) ([]string, error) {
	if len(raw) < 20 {
		return nil, errors.New("CF_HDROP データが短すぎる")
	}
	offset := binary.LittleEndian.Uint32(raw[0:4])
	fWide := binary.LittleEndian.Uint32(raw[16:20]) != 0
	if int(offset) > len(raw) {
		return nil, errors.New("CF_HDROP pFiles オフセットが範囲外")
	}
	payload := raw[offset:]
	var paths []string
	if fWide {
		var cur []uint16
		for i := 0; i+1 < len(payload); i += 2 {
			u := binary.LittleEndian.Uint16(payload[i : i+2])
			if u == 0 {
				if len(cur) == 0 {
					break
				}
				paths = append(paths, string(utf16.Decode(cur)))
				cur = cur[:0]
			} else {
				cur = append(cur, u)
			}
		}
		if len(cur) > 0 {
			paths = append(paths, string(utf16.Decode(cur)))
		}
		return paths, nil
	}
	// ANSI fallback
	var cur []byte
	for _, b := range payload {
		if b == 0 {
			if len(cur) == 0 {
				break
			}
			paths = append(paths, string(cur))
			cur = cur[:0]
		} else {
			cur = append(cur, b)
		}
	}
	return paths, nil
}

// --- Windows Shell Commands ---

var (
	winClipSetHook = winClipboardSetFiles
	winClipGetHook = winClipboardGetFiles
)

func (m *model) copyOrCutFilesToWinClip(cut bool) tea.Cmd {
	opLabel := "クリップボードへコピー (CopyToClip)"
	if cut {
		opLabel = "クリップボードへ切り取り (CutToClip)"
	}
	ap := m.activePane()
	paths, reason := validateWinLocalTargets(ap, ap.targetItems(), opLabel)
	if reason != "" {
		m.setStatus(reason, true)
		return nil
	}
	if m.cfg.DryRun {
		m.setStatus(fmt.Sprintf("[dry-run] %s: %d件 (%s)", opLabel, len(paths), paths[0]), false)
		return nil
	}
	if err := winClipSetHook(paths, cut); err != nil {
		m.setStatus(opLabel+" 失敗: "+err.Error(), true)
		return nil
	}
	actionWord := "コピー"
	if cut {
		actionWord = "切り取り"
	}
	m.addOpLog(fmt.Sprintf("%s (%d件): %s", actionWord, len(paths), filepath.ToSlash(paths[0])))
	m.setStatus(fmt.Sprintf("%d件をクリップボードへ%sした (CF_HDROP)", len(paths), actionWord), false)
	return nil
}

func (m *model) pasteFromWinClip() tea.Cmd {
	ap := m.activePane()
	dstDir, reason := validateWinPasteDestDir(ap)
	if reason != "" {
		m.setStatus(reason, true)
		return nil
	}
	if m.cfg.DryRun {
		m.setStatus("[dry-run] クリップボードから貼り付け -> "+dstDir, false)
		return nil
	}
	paths, isCut, err := winClipGetHook()
	if err != nil {
		m.setStatus("貼り付け失敗: "+err.Error(), true)
		return nil
	}
	if len(paths) == 0 {
		m.setStatus("クリップボードに貼り付け可能なファイルがない (CF_HDROP 空)", true)
		return nil
	}
	var srcItems []item
	for _, p := range paths {
		np := filepath.ToSlash(p)
		info, sErr := os.Lstat(filepath.FromSlash(np))
		if sErr != nil {
			continue
		}
		k := itFile
		if info.IsDir() {
			k = itDir
		}
		srcItems = append(srcItems, item{
			kind:    k,
			machine: "local",
			name:    filepath.Base(filepath.FromSlash(np)),
			path:    np,
			size:    info.Size(),
			mtime:   info.ModTime(),
		})
	}
	if len(srcItems) == 0 {
		m.setStatus("クリップボード内のファイルが存在しない", true)
		return nil
	}
	return m.startCopyOrMoveTo(isCut, srcItems, "local", dstDir, dstDir, true)
}

func (m *model) openWinPropertyDlg() tea.Cmd {
	ap := m.activePane()
	var items []item
	switch m.mode {
	case ModeTextViewer:
		if m.tv.Item.path != "" {
			items = []item{m.tv.Item}
		}
	case ModeImageViewer:
		if cur := m.iv.current(); cur != nil {
			items = []item{*cur}
		}
	default:
		if ap != nil {
			items = ap.targetItems()
		}
	}
	paths, reason := validateWinLocalTargets(ap, items, "PropertyDlg")
	if reason != "" {
		m.setStatus(reason, true)
		return nil
	}
	target := paths[0]
	if m.cfg.DryRun {
		m.setStatus("[dry-run] プロパティダイアログ: "+target, false)
		return nil
	}
	m.addOpLog("PropertyDlg: " + target)
	return func() tea.Msg {
		err := winOpenPropertyDlg(target)
		return openMsg{local: target, how: "PropertyDlg", err: err}
	}
}

func (m *model) startCreateShortcut() tea.Cmd {
	ap := m.activePane()
	paths, reason := validateWinLocalTargets(ap, ap.targetItems(), "CreateShortcut")
	if reason != "" {
		m.setStatus(reason, true)
		return nil
	}
	op := m.oppositePane()
	dstDir := ""
	if op != nil && op.Kind == ProvLocal && !isWSLUNCPath(op.Dir) {
		dstDir = op.Dir
	} else {
		dstDir = ap.Dir
	}
	src := paths[0]
	base := strings.TrimSuffix(filepath.Base(filepath.FromSlash(src)), filepath.Ext(src))
	if base == "" {
		base = "shortcut"
	}
	defLnk := filepath.ToSlash(filepath.Join(filepath.FromSlash(dstDir), base+".lnk"))
	cmd := m.openTextInput("ショートカット作成 (.lnk)", "保存先 (.lnk): ", "C:/path/to/link.lnk", defLnk, inpShortcut)
	m.ov.cnfItems = ap.targetItems()
	return cmd
}

func (m *model) execCreateShortcut(srcPath, lnkPath string) tea.Cmd {
	if !isWindowsOnlyOS() {
		m.setStatus(winOnlyFeatureMsg, true)
		return nil
	}
	if isWSLUNCPath(srcPath) || isWSLUNCPath(lnkPath) {
		m.setStatus("WSL ネットワークパスにはショートカットを作成できない", true)
		return nil
	}
	if !strings.HasSuffix(strings.ToLower(lnkPath), ".lnk") {
		lnkPath += ".lnk"
	}
	if m.cfg.DryRun {
		m.setStatus(fmt.Sprintf("[dry-run] ショートカット作成: %s -> %s", lnkPath, srcPath), false)
		return nil
	}
	workDir := filepath.Dir(filepath.FromSlash(srcPath))
	if err := winCreateShortcut(srcPath, lnkPath, workDir, ""); err != nil {
		m.setStatus("ショートカット作成失敗: "+err.Error(), true)
		return nil
	}
	m.addOpLog(fmt.Sprintf("CreateShortcut: %s -> %s", filepath.ToSlash(lnkPath), filepath.ToSlash(srcPath)))
	m.setStatus("ショートカットを作成した: "+filepath.ToSlash(lnkPath), false)
	return m.reloadVisibleLocalPanes()
}

func (m *model) startCreateHardLink() tea.Cmd {
	ap := m.activePane()
	paths, reason := validateWinLocalTargets(ap, ap.targetItems(), "CreateHardLink")
	if reason != "" {
		m.setStatus(reason, true)
		return nil
	}
	src := paths[0]
	if isDir(src) {
		m.setStatus("CreateHardLink: フォルダにはハードリンクを作成できない (ファイルのみ対象)", true)
		return nil
	}
	dstDir := ap.Dir
	if op := m.oppositePane(); op != nil && op.Kind == ProvLocal && !isWSLUNCPath(op.Dir) {
		dstDir = op.Dir
	}
	name := filepath.Base(filepath.FromSlash(src))
	defDst := filepath.ToSlash(filepath.Join(filepath.FromSlash(dstDir), name+".hardlink"))
	if dstDir != ap.Dir {
		defDst = filepath.ToSlash(filepath.Join(filepath.FromSlash(dstDir), name))
	}
	cmd := m.openTextInput("ハードリンク作成", "作成先パス: ", "同一ドライブ上のパス", defDst, inpHardLink)
	m.ov.cnfItems = ap.targetItems()
	return cmd
}

func (m *model) execCreateHardLink(srcPath, linkPath string) tea.Cmd {
	if !isWindowsOnlyOS() {
		m.setStatus(winOnlyFeatureMsg, true)
		return nil
	}
	if isWSLUNCPath(srcPath) || isWSLUNCPath(linkPath) {
		m.setStatus("WSL ネットワークパスにはハードリンクを作成できない", true)
		return nil
	}
	if m.cfg.DryRun {
		m.setStatus(fmt.Sprintf("[dry-run] ハードリンク作成: %s -> %s", linkPath, srcPath), false)
		return nil
	}
	if err := winCreateHardLink(linkPath, srcPath); err != nil {
		m.setStatus("ハードリンク作成失敗: "+err.Error(), true)
		return nil
	}
	m.addOpLog(fmt.Sprintf("CreateHardLink: %s -> %s", filepath.ToSlash(linkPath), filepath.ToSlash(srcPath)))
	m.setStatus("ハードリンクを作成した: "+filepath.ToSlash(linkPath), false)
	return m.reloadVisibleLocalPanes()
}

func (m *model) reloadVisibleLocalPanes() tea.Cmd {
	t := m.activeTab()
	var cmds []tea.Cmd
	for i := range t.Panes {
		if t.Panes[i].Kind == ProvLocal {
			if c := m.loadPaneDir(&t.Panes[i], ""); c != nil {
				cmds = append(cmds, c)
			}
		}
	}
	return batchOrNil(cmds)
}

// --- Shell CommandLine / CommandPrompt / EditIniFile ---

type shellCmdDoneMsg struct {
	cmdLine string
	out     string
	err     error
}

func (m *model) openExeCommandLine(param string) tea.Cmd {
	if strings.TrimSpace(param) != "" {
		return m.runShellCommandLine(param)
	}
	m.ov = overlayState{
		kind:       ovInput,
		title:      "コマンドライン実行 (!cmd)",
		input:      newOverlayInput("! ", "例: git status ($F=選択ファイル / $D=ディレクトリ)", ""),
		inpPurpose: inpExeCmdLine,
	}
	return textinput.Blink
}

func resolveWindowsCmdExe() string {
	if p, err := exec.LookPath("cmd.exe"); err == nil && p != "" {
		return p
	}
	for _, cand := range []string{
		os.Getenv("ComSpec"),
		os.Getenv("COMSPEC"),
	} {
		if cand != "" && fileExists(cand) {
			return cand
		}
	}
	if sr := os.Getenv("SystemRoot"); sr != "" {
		p := filepath.Join(sr, "System32", "cmd.exe")
		if fileExists(p) {
			return p
		}
	}
	if p := `C:\Windows\System32\cmd.exe`; fileExists(p) {
		return p
	}
	return "cmd.exe"
}

func (m *model) runShellCommandLine(rawCmd string) tea.Cmd {
	expanded := strings.TrimSpace(m.expandExeVars(rawCmd))
	if expanded == "" {
		return nil
	}
	ap := m.activePane()
	workDir := m.cfg.Root
	if ap != nil {
		switch ap.Kind {
		case ProvZip:
			m.setStatus("ExeCommandLine: アーカイブ内では直接シェル実行できない", true)
			return nil
		case ProvRemote:
			m.setStatus("ExeCommandLine: リモート (SSH) ペインでは実行できない", true)
			return nil
		case ProvLocal:
			if ap.Dir != "" {
				workDir = ap.Dir
			}
		}
	}
	if m.cfg.DryRun {
		m.setStatus(fmt.Sprintf("[dry-run] コマンド実行 (%s): %s", workDir, expanded), false)
		return nil
	}
	m.addOpLog("! " + expanded)
	m.setStatus("実行中: "+expanded, false)
	appCfg := m.appCfg
	return func() tea.Msg {
		ctx, cancel := withCmdTimeout(context.Background(), appCfg)
		defer cancel()
		var c *exec.Cmd
		if runtime.GOOS == "windows" {
			c = exec.CommandContext(ctx, resolveWindowsCmdExe(), "/C", expanded)
		} else {
			sh := os.Getenv("SHELL")
			if sh == "" {
				sh = "sh"
			}
			c = exec.CommandContext(ctx, sh, "-c", expanded)
		}
		if workDir != "" && isDir(workDir) {
			c.Dir = filepath.FromSlash(workDir)
		}
		out, err := managedCombinedOutput(c)
		return shellCmdDoneMsg{
			cmdLine: expanded,
			out:     strings.TrimRight(string(out), "\r\n"),
			err:     err,
		}
	}
}

type consoleTarget struct {
	Remote  bool
	Machine string
	Dir     string
	From    string
}

type commandPromptDeps struct {
	goos        string
	getenv      func(string) string
	haveFn      func(string) bool
	existsFn    func(string) bool
	sshTargetFn func(machine string) (string, error)
	launchFn    func(openSpec) (string, error)
}

func (m *model) defaultCommandPromptDeps() commandPromptDeps {
	return commandPromptDeps{
		goos:        runtime.GOOS,
		getenv:      os.Getenv,
		haveFn:      have,
		existsFn:    fileExists,
		sshTargetFn: m.cfg.sshTarget,
		launchFn:    launchDetachedEditor,
	}
}

func resolveConsoleTargetFromItem(it *item) (consoleTarget, bool) {
	if it == nil || it.noEnter || it.path == "" {
		return consoleTarget{}, false
	}
	if it.inZip() {
		arc := it.zipArchive
		if arc == "" {
			arc, _, _ = splitHostArchivePath(it.path)
		}
		if arc != "" {
			if it.remote() && it.machine != "" && it.machine != "local" && strings.HasPrefix(arc, "/") {
				d := pathpkg.Dir(strings.TrimRight(arc, "/"))
				if d == "" || d == "." {
					d = "/"
				}
				return consoleTarget{Remote: true, Machine: it.machine, Dir: d, From: "アーカイブ保存先"}, true
			}
			return consoleTarget{
				Dir:  normLocal(filepath.ToSlash(filepath.Dir(filepath.FromSlash(arc)))),
				From: "アーカイブ保存先",
			}, true
		}
		return consoleTarget{}, false
	}
	if strings.HasPrefix(it.path, "@") {
		return consoleTarget{}, false
	}
	if it.remote() && it.machine != "" && it.machine != "local" {
		dir := it.path
		if it.kind != itDir {
			dir = pathpkg.Dir(strings.TrimRight(it.path, "/"))
			if dir == "" || dir == "." {
				dir = "/"
			}
		}
		return consoleTarget{Remote: true, Machine: it.machine, Dir: dir, From: "項目先"}, true
	}
	p := it.path
	if it.kind != itDir {
		p = filepath.ToSlash(filepath.Dir(filepath.FromSlash(p)))
	}
	return consoleTarget{Dir: normLocal(p), From: "項目先"}, true
}

func resolveConsoleTargetFromReturn(ret *PaneReturnState) (consoleTarget, bool) {
	if ret == nil {
		return consoleTarget{}, false
	}
	switch ret.Kind {
	case ProvLocal:
		if ret.Dir != "" {
			return consoleTarget{Dir: normLocal(ret.Dir), From: "元のフォルダ"}, true
		}
	case ProvRemote:
		if ret.Machine != "" {
			d := ret.Dir
			if d == "" {
				d = "/"
			}
			return consoleTarget{Remote: true, Machine: ret.Machine, Dir: d, From: "元のフォルダ"}, true
		}
	case ProvZip:
		if hostArc, _, ok := splitHostArchivePath(ret.Dir); ok && hostArc != "" {
			if ret.Machine != "" && ret.Machine != "local" && strings.HasPrefix(hostArc, "/") {
				d := pathpkg.Dir(strings.TrimRight(hostArc, "/"))
				if d == "" || d == "." {
					d = "/"
				}
				return consoleTarget{Remote: true, Machine: ret.Machine, Dir: d, From: "アーカイブ保存先"}, true
			}
			return consoleTarget{
				Dir:  normLocal(filepath.ToSlash(filepath.Dir(filepath.FromSlash(hostArc)))),
				From: "アーカイブ保存先",
			}, true
		}
	}
	return consoleTarget{}, false
}

// resolveConsoleTarget はアクティブペインまたはカーソル下フォルダからコンソール起動対象を解決する。
func resolveConsoleTarget(m *model, preferCursor bool, explicitArg string) (consoleTarget, string) {
	ap := m.activePane()
	if arg := strings.TrimSpace(explicitArg); arg != "" {
		expanded := m.expandMacros(arg)
		if hostArc, _, ok := splitHostArchivePath(expanded); ok && hostArc != "" {
			return consoleTarget{
				Dir:  normLocal(filepath.ToSlash(filepath.Dir(filepath.FromSlash(hostArc)))),
				From: "引数",
			}, ""
		}
		base := m.cfg.Root
		if ap != nil && ap.Kind == ProvLocal && ap.Dir != "" {
			base = ap.Dir
		}
		if machine, dir, isLocal, err := parseDestPath(expanded, base, m.knownMachines()); err == nil {
			if !isLocal {
				if dir == "" {
					dir = "/"
				}
				return consoleTarget{Remote: true, Machine: machine, Dir: dir, From: "引数"}, ""
			}
			return consoleTarget{Dir: normLocal(dir), From: "引数"}, ""
		}
		return consoleTarget{Dir: normLocal(expanded), From: "引数"}, ""
	}

	if ap == nil {
		if m.cfg.Root != "" {
			return consoleTarget{Dir: normLocal(m.cfg.Root), From: "現在フォルダ"}, ""
		}
		return consoleTarget{}, "CommandPrompt: 開く対象フォルダを特定できない"
	}

	if preferCursor {
		if cur := ap.currentItem(); cur != nil && cur.kind == itDir && !cur.noEnter && cur.path != "" && !cur.inZip() && ap.Kind != ProvZip {
			if t, ok := resolveConsoleTargetFromItem(cur); ok {
				t.From = "カーソル下"
				return t, ""
			}
		}
	}

	switch ap.Kind {
	case ProvLocal:
		d := ap.Dir
		if d == "" {
			d = m.cfg.Root
		}
		if d == "" {
			return consoleTarget{}, "CommandPrompt: 現在のローカルフォルダが未設定"
		}
		return consoleTarget{Dir: normLocal(d), From: "現在フォルダ"}, ""
	case ProvRemote:
		if strings.TrimSpace(ap.Machine) == "" {
			return consoleTarget{}, "CommandPrompt: リモートマシン名が不明なため接続できない"
		}
		d := ap.Dir
		if d == "" {
			d = "/"
		}
		return consoleTarget{Remote: true, Machine: ap.Machine, Dir: d, From: "リモートフォルダ"}, ""
	case ProvZip:
		if hostArc, _, ok := splitHostArchivePath(ap.Dir); ok && hostArc != "" {
			if ap.Machine != "" && ap.Machine != "local" && strings.HasPrefix(hostArc, "/") {
				d := pathpkg.Dir(strings.TrimRight(hostArc, "/"))
				if d == "" || d == "." {
					d = "/"
				}
				return consoleTarget{Remote: true, Machine: ap.Machine, Dir: d, From: "アーカイブ保存先"}, ""
			}
			return consoleTarget{
				Dir:  normLocal(filepath.ToSlash(filepath.Dir(filepath.FromSlash(hostArc)))),
				From: "アーカイブ保存先",
			}, ""
		}
		if t, ok := resolveConsoleTargetFromReturn(ap.Return); ok {
			return t, ""
		}
		return consoleTarget{}, "CommandPrompt: アーカイブの保存先フォルダを解決できない"
	default: // 検索の結果などの仮想の一覧
		if t, ok := resolveConsoleTargetFromReturn(ap.Return); ok {
			return t, ""
		}
		if t, ok := resolveConsoleTargetFromItem(ap.currentItem()); ok {
			return t, ""
		}
		if ap.GitRoot != "" {
			return consoleTarget{Dir: normLocal(ap.GitRoot), From: "Git ルート"}, ""
		}
		return consoleTarget{}, "CommandPrompt: この仮想ビューには実体フォルダが無いためコンソールを開けない"
	}
}

func (m *model) hasResolvableConsoleTarget(ap *PaneState) bool {
	if ap == nil {
		return false
	}
	if !ap.Kind.IsVirtual() {
		return ap.Kind == ProvLocal || (ap.Kind == ProvRemote && ap.Machine != "") || ap.Kind == ProvZip
	}
	_, errMsg := resolveConsoleTarget(m, false, "")
	return errMsg == ""
}

func resolveConsoleShell(ext ExternalConfig, getenv func(string) string, haveFn, existsFn func(string) bool, goos string) openSpec {
	if getenv == nil {
		getenv = os.Getenv
	}
	if haveFn == nil {
		haveFn = func(string) bool { return false }
	}
	if existsFn == nil {
		existsFn = func(string) bool { return false }
	}
	if raw := strings.TrimSpace(ext.Shell); raw != "" {
		if haveFn(raw) || existsFn(raw) {
			return openSpec{name: raw}
		}
		if parts := splitCommandLine(raw); len(parts) > 0 {
			return openSpec{name: parts[0], args: parts[1:]}
		}
		return openSpec{name: raw}
	}
	if goos == "windows" {
		if haveFn("pwsh") {
			return openSpec{name: "pwsh"}
		}
		return openSpec{name: resolveWindowsCmdExeWithEnv(getenv, haveFn, existsFn)}
	}
	if sh := strings.TrimSpace(getenv("SHELL")); sh != "" {
		return openSpec{name: sh}
	}
	return openSpec{name: "sh"}
}

func resolveWindowsCmdExeWithEnv(getenv func(string) string, haveFn, existsFn func(string) bool) string {
	if haveFn != nil && haveFn("cmd.exe") {
		return "cmd.exe"
	}
	if getenv != nil && existsFn != nil {
		for _, k := range []string{"ComSpec", "COMSPEC"} {
			if cand := strings.TrimSpace(getenv(k)); cand != "" && existsFn(cand) {
				return cand
			}
		}
		if sr := strings.TrimSpace(getenv("SystemRoot")); sr != "" {
			p := filepath.Join(sr, "System32", "cmd.exe")
			if existsFn(p) {
				return p
			}
		}
	}
	p := `C:\Windows\System32\cmd.exe`
	if existsFn != nil && existsFn(p) {
		return p
	}
	return "cmd.exe"
}

func buildRemoteSSHArgs(sshExe, dest, remoteDir, customShell string) []string {
	dir := strings.TrimSpace(remoteDir)
	if dir == "" {
		dir = "."
	}
	// ローカル Windows 用に pwsh / cmd.exe 等を設定していても、SSH 先では接続先のログインシェルを使う。
	_ = customShell
	remoteCmd := "cd -- " + shQuote(dir) + ` && exec "${SHELL:-/bin/sh}" -l`
	_ = sshExe
	return []string{"-t", dest, remoteCmd}
}

func escapeAppleScriptString(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	return s
}

func joinPosixCommand(argv []string) string {
	parts := make([]string, 0, len(argv))
	for _, a := range argv {
		parts = append(parts, shQuote(a))
	}
	return strings.Join(parts, " ")
}

func resolveExternalTerminalSpec(goos string, target consoleTarget, sshExe, sshDest string, ext ExternalConfig, getenv func(string) string, haveFn, existsFn func(string) bool) (openSpec, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	if haveFn == nil {
		haveFn = func(string) bool { return false }
	}
	if existsFn == nil {
		existsFn = func(string) bool { return false }
	}
	dir := nativePath(goos, target.Dir)
	var childArgv []string
	hasExplicitCmd := false
	if target.Remote {
		exe := strings.TrimSpace(sshExe)
		if exe == "" {
			exe = "ssh"
		}
		childArgv = append([]string{exe}, buildRemoteSSHArgs(exe, sshDest, target.Dir, ext.Shell)...)
		hasExplicitCmd = true
	} else {
		sh := resolveConsoleShell(ext, getenv, haveFn, existsFn, goos)
		childArgv = append([]string{sh.name}, sh.args...)
		hasExplicitCmd = strings.TrimSpace(ext.Shell) != "" || goos == "windows"
	}

	switch goos {
	case "windows":
		for _, wt := range []string{"wt.exe", "wt"} {
			if haveFn(wt) {
				var args []string
				if !target.Remote && dir != "" {
					args = append(args, "-d", dir)
				}
				args = append(args, childArgv...)
				return openSpec{name: wt, args: args}, nil
			}
		}
		for _, wez := range []string{"wezterm-gui", "wezterm"} {
			if haveFn(wez) {
				args := []string{"start"}
				if !target.Remote && dir != "" {
					args = append(args, "--cwd", dir)
				}
				args = append(args, "--")
				args = append(args, childArgv...)
				return openSpec{name: wez, args: args}, nil
			}
		}
		cmdExe := resolveWindowsCmdExeWithEnv(getenv, haveFn, existsFn)
		args := []string{"/c", "start", ""}
		if !target.Remote && dir != "" {
			args = append(args, "/D", dir)
		}
		args = append(args, childArgv...)
		return openSpec{name: cmdExe, args: args}, nil

	case "darwin":
		if !target.Remote && strings.TrimSpace(ext.Shell) == "" && !haveFn("wezterm") {
			return openSpec{name: "open", args: []string{"-a", "Terminal", dir}}, nil
		}
		if haveFn("wezterm") {
			args := []string{"start"}
			if !target.Remote && dir != "" {
				args = append(args, "--cwd", dir)
			}
			if hasExplicitCmd {
				args = append(args, "--")
				args = append(args, childArgv...)
			}
			return openSpec{name: "wezterm", args: args}, nil
		}
		if haveFn("osascript") || !haveFn("open") {
			scriptCmd := ""
			if target.Remote {
				scriptCmd = joinPosixCommand(childArgv)
			} else {
				scriptCmd = "cd -- " + shQuote(dir) + " && exec " + joinPosixCommand(childArgv)
			}
			esc := escapeAppleScriptString(scriptCmd)
			return openSpec{
				name: "osascript",
				args: []string{
					"-e", `tell application "Terminal" to activate`,
					"-e", `tell application "Terminal" to do script "` + esc + `"`,
				},
			}, nil
		}
		return openSpec{name: "open", args: []string{"-a", "Terminal", dir}}, nil

	default: // linux / unix
		type termCand struct {
			bin   string
			style string // "xte" | "wezterm" | "kitty" | "alacritty" | "gnome" | "konsole" | "xterm"
		}
		var cands []termCand
		if envT := strings.TrimSpace(getenv("TERMINAL")); envT != "" {
			cands = append(cands, termCand{bin: envT, style: "xte"})
		}
		cands = append(cands,
			termCand{bin: "x-terminal-emulator", style: "xte"},
			termCand{bin: "wezterm", style: "wezterm"},
			termCand{bin: "kitty", style: "kitty"},
			termCand{bin: "alacritty", style: "alacritty"},
			termCand{bin: "gnome-terminal", style: "gnome"},
			termCand{bin: "konsole", style: "konsole"},
			termCand{bin: "xterm", style: "xterm"},
		)
		for _, c := range cands {
			if !haveFn(c.bin) {
				continue
			}
			specDir := ""
			if !target.Remote {
				specDir = dir
			}
			var args []string
			switch c.style {
			case "wezterm":
				args = append(args, "start")
				if !target.Remote && dir != "" {
					args = append(args, "--cwd", dir)
				}
				if hasExplicitCmd {
					args = append(args, "--")
					args = append(args, childArgv...)
				}
			case "kitty":
				if !target.Remote && dir != "" {
					args = append(args, "--directory", dir)
				}
				if hasExplicitCmd {
					args = append(args, childArgv...)
				}
			case "alacritty":
				if !target.Remote && dir != "" {
					args = append(args, "--working-directory", dir)
				}
				if hasExplicitCmd {
					args = append(args, "-e")
					args = append(args, childArgv...)
				}
			case "gnome":
				if !target.Remote && dir != "" {
					args = append(args, "--working-directory="+dir)
				}
				if hasExplicitCmd {
					args = append(args, "--")
					args = append(args, childArgv...)
				}
			case "konsole":
				if !target.Remote && dir != "" {
					args = append(args, "--workdir", dir)
				}
				if hasExplicitCmd {
					args = append(args, "-e")
					args = append(args, childArgv...)
				}
			default: // x-terminal-emulator / xterm
				if hasExplicitCmd {
					args = append(args, "-e")
					args = append(args, childArgv...)
				}
			}
			return openSpec{name: c.bin, args: args, dir: specDir}, nil
		}
		return openSpec{}, errors.New("利用可能な端末エミュレータが見つからない (x-terminal-emulator / wezterm / kitty / alacritty / gnome-terminal / konsole / xterm)")
	}
}

func (m *model) launchCommandPromptWithMode(preferCursor bool, explicitArg string) tea.Cmd {
	return m.launchCommandPromptWithDeps(m.defaultCommandPromptDeps(), preferCursor, explicitArg)
}

func (m *model) launchCommandPromptWithDeps(deps commandPromptDeps, preferCursor bool, explicitArg string) tea.Cmd {
	target, errMsg := resolveConsoleTarget(m, preferCursor, explicitArg)
	if errMsg != "" {
		m.setStatus(errMsg, true)
		return nil
	}
	if deps.goos == "" {
		deps.goos = runtime.GOOS
	}
	if deps.getenv == nil {
		deps.getenv = os.Getenv
	}
	if deps.haveFn == nil {
		deps.haveFn = have
	}
	if deps.existsFn == nil {
		deps.existsFn = fileExists
	}
	if deps.sshTargetFn == nil {
		deps.sshTargetFn = m.cfg.sshTarget
	}
	if deps.launchFn == nil {
		deps.launchFn = launchDetachedEditor
	}

	sshExe := strings.TrimSpace(m.cfg.SSH)
	if sshExe == "" {
		sshExe = "ssh"
	}
	sshDest := ""
	if target.Remote {
		resolved, err := deps.sshTargetFn(target.Machine)
		if err != nil {
			m.setStatus("CommandPrompt: SSH 接続先を解決できない: "+err.Error(), true)
			return nil
		}
		sshDest = resolved
	}

	targetDisp := target.Dir
	if target.Remote {
		targetDisp = target.Machine + ":" + target.Dir
	}
	if m.cfg.DryRun {
		m.setStatus("[dry-run] CommandPrompt: "+targetDisp, false)
		return nil
	}

	spec, err := resolveExternalTerminalSpec(deps.goos, target, sshExe, sshDest, m.appCfg.External, deps.getenv, deps.haveFn, deps.existsFn)
	if err != nil {
		m.setStatus("CommandPrompt 起動失敗: "+err.Error(), true)
		return nil
	}
	if _, err := deps.launchFn(spec); err != nil {
		m.setStatus("CommandPrompt 起動失敗: "+err.Error(), true)
		return nil
	}
	m.addOpLog("CommandPrompt (os): " + spec.String())
	m.setStatus("コンソールを開いた: "+targetDisp, false)
	return nil
}

func (m *model) editIniFileCmd(param string) tea.Cmd {
	target := ""
	switch strings.ToLower(strings.TrimSpace(param)) {
	case "config":
		if m.cfg.Root != "" {
			target = filepath.Join(filepath.FromSlash(m.cfg.Root), configFileName)
		}
	case "cli":
		target = filepath.FromSlash(m.cfg.ConfigPath)
	default:
		if m.cfg.ConfigPath != "" {
			target = filepath.FromSlash(m.cfg.ConfigPath)
		} else {
			target = localConfigPath(m.cfg.Root)
		}
	}
	if target == "" {
		m.setStatus("設定ファイルの保存先パスが解決できない", true)
		return nil
	}
	if !fileExists(target) {
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			m.setStatus("設定ディレクトリ作成失敗: "+err.Error(), true)
			return nil
		}
		content := "# NyanCLI の設定\n# 起動時に自動読み込みされます。--dump-config で全設定一覧を確認できます。\n"
		if err := writeAtomicTextFile(target, content); err != nil {
			m.setStatus("設定ファイル初期作成失敗: "+err.Error(), true)
			return nil
		}
	}
	it := item{
		kind: itFile,
		name: filepath.Base(target),
		path: filepath.ToSlash(target),
	}
	m.addOpLog("EditIniFile: " + it.path)
	if m.cfg.DryRun {
		spec, _ := resolveEditorSpec(m.appCfg.External, it.path, 0, os.Getenv, have, fileExists, goos())
		m.setStatus("[dry-run] EditIniFile: "+spec.String(), false)
		return nil
	}
	m.pendingIniReload = true
	return m.startEditItem(it, 0)
}
