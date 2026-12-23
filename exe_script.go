package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

const maxExeScriptSteps = 1000

type scriptStmtKind int

const (
	stmtCmd scriptStmtKind = iota
	stmtLabel
	stmtIf
	stmtElse
	stmtEndIf
	stmtRepeat
	stmtEndRepeat
	stmtGoto
	stmtBreak
	stmtContinue
	stmtExit
	stmtSet
	stmtEcho
	stmtInput
	stmtMsgBox
	stmtWaitForTask
)

type scriptStmt struct {
	Kind   scriptStmtKind
	Raw    string
	Arg    string
	LineNo int
	JumpA  int // If -> Else or EndIf+1; Else -> EndIf+1; Repeat -> EndRepeat+1; Goto -> label idx; Break -> EndRepeat+1; Continue -> Repeat
	JumpB  int // EndRepeat -> Repeat
}

type repeatFrame struct {
	stmtIdx   int
	infinite  bool
	remaining int
}

type exeScriptSession struct {
	File      string
	Stmts     []scriptStmt
	PC        int
	Steps     int
	Loops     []repeatFrame
	InputVar  string
	WaitTasks bool
	Done      bool
	Stopped   bool
}

// resolveExeCommandFilePath は @コマンドファイル名 の実ファイルパスを解決する。
func (m *model) resolveExeCommandFilePath(spec string) string {
	p := strings.TrimSpace(spec)
	p = strings.TrimPrefix(p, "@")
	p = strings.Trim(p, `"'`)
	if p == "" {
		return ""
	}
	pNative := filepath.FromSlash(p)
	if filepath.IsAbs(pNative) {
		return pNative
	}
	var cands []string
	if ap := m.activePane(); ap != nil && ap.Kind == ProvLocal && ap.Dir != "" {
		cands = append(cands, filepath.Join(filepath.FromSlash(ap.Dir), pNative))
	}
	if m.cfg.Root != "" {
		cands = append(cands, filepath.Join(filepath.FromSlash(m.cfg.Root), "commands", pNative))
	}
	cands = append(cands, pNative)
	for _, c := range cands {
		if fileExists(c) {
			return c
		}
	}
	return cands[0]
}

// listCommandFiles は 設定のフォルダの commands と今のフォルダからコマンドファイル一覧を収集する。
func (m *model) listCommandFiles() []string {
	var dirs []string
	if m.cfg.Root != "" {
		dirs = append(dirs, filepath.Join(filepath.FromSlash(m.cfg.Root), "commands"))
	}
	if ap := m.activePane(); ap != nil && ap.Kind == ProvLocal && ap.Dir != "" {
		dirs = append(dirs, filepath.FromSlash(ap.Dir))
	}

	seen := map[string]bool{}
	var out []string
	for _, d := range dirs {
		ents, err := os.ReadDir(d)
		if err != nil {
			continue
		}
		for _, e := range ents {
			if e.IsDir() {
				continue
			}
			ext := strings.ToLower(filepath.Ext(e.Name()))
			if ext != ".nbt" && ext != ".cmd" && ext != ".txt" {
				continue
			}
			full := filepath.Join(d, e.Name())
			key := strings.ToLower(filepath.ToSlash(full))
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, filepath.ToSlash(full))
		}
	}
	return out
}

func (m *model) runExeCommands(raw, srcFile string, initialVars map[string]string) tea.Cmd {
	for k, v := range initialVars {
		m.setScriptVar(k, v)
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}

	// @file または ExeCommands=@file または ExeCommands @file の処理
	if rest, ok := extractCommandFileSpec(trimmed); ok {
		path := m.resolveExeCommandFilePath(rest)
		b, err := os.ReadFile(path)
		if err != nil {
			m.setStatus(fmt.Sprintf("コマンドファイルを読めない (%s): %v", path, err), true)
			return nil
		}
		txt, _, _ := decodeText(b, false)
		return m.runExeScriptText(txt, filepath.ToSlash(path))
	}

	return m.runExeScriptText(trimmed, srcFile)
}

func extractCommandFileSpec(trimmed string) (string, bool) {
	if strings.HasPrefix(trimmed, ":@") {
		return strings.TrimSpace(trimmed[2:]), true
	}
	if strings.HasPrefix(trimmed, "@") {
		return strings.TrimSpace(trimmed[1:]), true
	}
	if strings.HasPrefix(strings.ToLower(trimmed), "execommands=@") {
		return strings.TrimSpace(trimmed[len("execommands=@"):]), true
	}
	if strings.HasPrefix(strings.ToLower(trimmed), "execommands ") {
		arg := strings.TrimSpace(trimmed[len("execommands "):])
		if strings.HasPrefix(arg, "@") {
			return strings.TrimSpace(arg[1:]), true
		}
	}
	return "", false
}

func (m *model) runExeScriptText(text, srcFile string) tea.Cmd {
	stmts, err := compileExeScript(text, srcFile)
	if err != nil {
		m.setStatus(err.Error(), true)
		m.addOpLog("ExeCommands error: " + err.Error())
		return nil
	}
	if len(stmts) == 0 {
		return nil
	}
	sess := &exeScriptSession{
		File:  srcFile,
		Stmts: stmts,
	}
	m.script = sess
	return m.stepExeScript()
}

func compileExeScript(src, srcFile string) ([]scriptStmt, error) {
	fileLabel := srcFile
	if fileLabel == "" {
		fileLabel = "<ExeCommands>"
	}
	norm := strings.ReplaceAll(src, "\r\n", "\n")
	norm = strings.ReplaceAll(norm, "\r", "\n")

	type rawLine struct {
		text   string
		lineNo int
	}
	var lines []rawLine

	rawLines := strings.Split(norm, "\n")
	if len(rawLines) == 1 {
		line := strings.TrimSpace(rawLines[0])
		if strings.HasPrefix(line, "ExeCommands_") {
			rest := line[len("ExeCommands_"):]
			stages := splitPipelineStages(rest)
			startIdx := 0
			if len(stages) > 0 && strings.HasPrefix(strings.TrimSpace(stages[0]), ":") {
				startIdx = 1
			}
			for _, st := range stages[startIdx:] {
				if t := strings.TrimSpace(st); t != "" {
					lines = append(lines, rawLine{text: t, lineNo: 1})
				}
			}
		} else if !isLabelLine(line) && !strings.HasPrefix(line, ":@") {
			stages := splitPipelineStages(line)
			if len(stages) > 1 {
				for _, st := range stages {
					if t := strings.TrimSpace(st); t != "" {
						lines = append(lines, rawLine{text: t, lineNo: 1})
					}
				}
			} else if line != "" {
				lines = append(lines, rawLine{text: line, lineNo: 1})
			}
		} else if line != "" {
			lines = append(lines, rawLine{text: line, lineNo: 1})
		}
	} else {
		for idx, raw := range rawLines {
			lineNo := idx + 1
			line := strings.TrimSpace(raw)
			if line == "" || strings.HasPrefix(line, ";") || strings.HasPrefix(line, "//") || strings.HasPrefix(line, "#") {
				continue
			}
			lines = append(lines, rawLine{text: line, lineNo: lineNo})
		}
	}

	var stmts []scriptStmt
	labels := map[string]int{}
	for _, rl := range lines {
		st, err := parseScriptLine(rl.text, rl.lineNo)
		if err != nil {
			return nil, fmt.Errorf("%s 行 %d: %v", fileLabel, rl.lineNo, err)
		}
		if st.Kind == stmtLabel {
			lblKey := strings.ToLower(st.Arg)
			if _, dup := labels[lblKey]; dup {
				return nil, fmt.Errorf("%s 行 %d: ラベル :%s が重複している", fileLabel, rl.lineNo, st.Arg)
			}
			labels[lblKey] = len(stmts)
		}
		stmts = append(stmts, st)
	}

	type ifFrame struct {
		ifIdx   int
		elseIdx int
	}
	var ifStack []ifFrame
	var repStack []int

	for i := range stmts {
		st := &stmts[i]
		switch st.Kind {
		case stmtIf:
			ifStack = append(ifStack, ifFrame{ifIdx: i, elseIdx: -1})
		case stmtElse:
			if len(ifStack) == 0 {
				return nil, fmt.Errorf("%s 行 %d: 対応する If の無い Else", fileLabel, st.LineNo)
			}
			top := &ifStack[len(ifStack)-1]
			if top.elseIdx >= 0 {
				return nil, fmt.Errorf("%s 行 %d: Else が重複している", fileLabel, st.LineNo)
			}
			top.elseIdx = i
			stmts[top.ifIdx].JumpA = i + 1
		case stmtEndIf:
			if len(ifStack) == 0 {
				return nil, fmt.Errorf("%s 行 %d: 対応する If の無い EndIf", fileLabel, st.LineNo)
			}
			top := ifStack[len(ifStack)-1]
			ifStack = ifStack[:len(ifStack)-1]
			if top.elseIdx >= 0 {
				stmts[top.elseIdx].JumpA = i + 1
			} else {
				stmts[top.ifIdx].JumpA = i + 1
			}
		case stmtRepeat:
			repStack = append(repStack, i)
		case stmtEndRepeat:
			if len(repStack) == 0 {
				return nil, fmt.Errorf("%s 行 %d: 対応する Repeat の無い EndRepeat", fileLabel, st.LineNo)
			}
			openIdx := repStack[len(repStack)-1]
			repStack = repStack[:len(repStack)-1]
			stmts[openIdx].JumpA = i + 1
			st.JumpB = openIdx
		case stmtBreak, stmtContinue:
			if len(repStack) == 0 {
				return nil, fmt.Errorf("%s 行 %d: Repeat の外側では %s を使えない", fileLabel, st.LineNo, keywordName(st.Kind))
			}
			st.JumpA = repStack[len(repStack)-1]
		case stmtGoto:
			target, ok := labels[strings.ToLower(strings.TrimPrefix(strings.TrimSpace(st.Arg), ":"))]
			if !ok {
				return nil, fmt.Errorf("%s 行 %d: Goto 先のラベル %q が見つからない", fileLabel, st.LineNo, st.Arg)
			}
			st.JumpA = target
		}
	}
	if len(ifStack) > 0 {
		open := stmts[ifStack[len(ifStack)-1].ifIdx]
		return nil, fmt.Errorf("%s 行 %d: If に対応する EndIf が無い", fileLabel, open.LineNo)
	}
	if len(repStack) > 0 {
		open := stmts[repStack[len(repStack)-1]]
		return nil, fmt.Errorf("%s 行 %d: Repeat に対応する EndRepeat が無い", fileLabel, open.LineNo)
	}
	// Resolve Break target to matching EndRepeat+1 (JumpA currently holds Repeat idx).
	for i := range stmts {
		if stmts[i].Kind == stmtBreak {
			repIdx := stmts[i].JumpA
			stmts[i].JumpA = stmts[repIdx].JumpA
		}
	}
	return stmts, nil
}

func keywordName(k scriptStmtKind) string {
	switch k {
	case stmtBreak:
		return "Break"
	case stmtContinue:
		return "Continue"
	default:
		return ""
	}
}

func isLabelLine(line string) bool {
	if !strings.HasPrefix(line, ":") || strings.HasPrefix(line, ":@") {
		return false
	}
	rest := line[1:]
	if rest == "" || strings.ContainsAny(rest, " \t:") {
		return false
	}
	for i, r := range rest {
		if !(r == '_' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (i > 0 && r >= '0' && r <= '9')) {
			return false
		}
	}
	return true
}

func splitFirstToken(s string) (head, rest string) {
	s = strings.TrimSpace(s)
	idx := strings.IndexAny(s, " \t(")
	if idx < 0 {
		return s, ""
	}
	if s[idx] == '(' && strings.HasSuffix(s, ")") {
		return strings.TrimSpace(s[:idx]), strings.TrimSpace(s[idx+1 : len(s)-1])
	}
	return strings.TrimSpace(s[:idx]), strings.TrimSpace(s[idx+1:])
}

func parseScriptLine(line string, lineNo int) (scriptStmt, error) {
	if isLabelLine(line) {
		return scriptStmt{Kind: stmtLabel, Raw: line, Arg: line[1:], LineNo: lineNo}, nil
	}
	head, arg := splitFirstToken(line)
	low := strings.ToLower(head)
	if strings.Contains(head, "=") && !strings.Contains(low, "execommands") {
		// Permit shorthand `Set` without keyword only if explicit Set is used; keep unknown commands as stmtCmd.
	}
	switch low {
	case "if":
		if strings.TrimSpace(arg) == "" {
			return scriptStmt{}, fmt.Errorf("If に条件式が無い")
		}
		return scriptStmt{Kind: stmtIf, Raw: line, Arg: arg, LineNo: lineNo}, nil
	case "else":
		return scriptStmt{Kind: stmtElse, Raw: line, LineNo: lineNo}, nil
	case "endif":
		return scriptStmt{Kind: stmtEndIf, Raw: line, LineNo: lineNo}, nil
	case "repeat":
		return scriptStmt{Kind: stmtRepeat, Raw: line, Arg: arg, LineNo: lineNo}, nil
	case "endrepeat":
		return scriptStmt{Kind: stmtEndRepeat, Raw: line, LineNo: lineNo}, nil
	case "goto":
		if strings.TrimSpace(arg) == "" {
			return scriptStmt{}, fmt.Errorf("Goto にラベル名が無い")
		}
		return scriptStmt{Kind: stmtGoto, Raw: line, Arg: arg, LineNo: lineNo}, nil
	case "break":
		return scriptStmt{Kind: stmtBreak, Raw: line, LineNo: lineNo}, nil
	case "continue":
		return scriptStmt{Kind: stmtContinue, Raw: line, LineNo: lineNo}, nil
	case "exit":
		return scriptStmt{Kind: stmtExit, Raw: line, Arg: arg, LineNo: lineNo}, nil
	case "set":
		if strings.TrimSpace(arg) == "" {
			return scriptStmt{}, fmt.Errorf("Set の書式が不正 (例: Set count=1)")
		}
		return scriptStmt{Kind: stmtSet, Raw: line, Arg: arg, LineNo: lineNo}, nil
	case "echo":
		return scriptStmt{Kind: stmtEcho, Raw: line, Arg: arg, LineNo: lineNo}, nil
	case "input":
		if strings.TrimSpace(arg) == "" {
			return scriptStmt{}, fmt.Errorf("Input に変数名が無い")
		}
		return scriptStmt{Kind: stmtInput, Raw: line, Arg: arg, LineNo: lineNo}, nil
	case "msgbox", "msgboxyn":
		return scriptStmt{Kind: stmtMsgBox, Raw: line, Arg: line, LineNo: lineNo}, nil
	case "waitfortask":
		return scriptStmt{Kind: stmtWaitForTask, Raw: line, Arg: arg, LineNo: lineNo}, nil
	default:
		return scriptStmt{Kind: stmtCmd, Raw: line, LineNo: lineNo}, nil
	}
}

func (m *model) setScriptVar(name, val string) {
	if m.scriptVars == nil {
		m.scriptVars = map[string]string{}
	}
	key := strings.Trim(strings.TrimSpace(name), "%")
	if key == "" {
		return
	}
	m.scriptVars[strings.ToLower(key)] = val
}

func (m *model) getScriptVar(name string) (string, bool) {
	key := strings.ToLower(strings.Trim(strings.TrimSpace(name), "%"))
	if key == "" {
		return "", false
	}
	if m.scriptVars != nil {
		if v, ok := m.scriptVars[key]; ok {
			return v, true
		}
	}
	return m.lookupPredefinedVar(key)
}

func (m *model) lookupPredefinedVar(key string) (string, bool) {
	ap := m.activePane()
	op := m.oppositePane()
	cur := m.current()
	now := time.Now()

	switch key {
	case "username":
		if u := os.Getenv("USERNAME"); u != "" {
			return u, true
		}
		return os.Getenv("USER"), true
	case "exepath":
		if exe, err := os.Executable(); err == nil {
			return nativePath(goos(), dirName(filepath.ToSlash(exe))) + string(os.PathSeparator), true
		}
		return "", true
	case "tmppath":
		return nativePath(goos(), filepath.ToSlash(os.TempDir())) + string(os.PathSeparator), true
	case "thisname":
		if m.script != nil {
			return m.script.File, true
		}
		return "", true
	case "curpath":
		if ap != nil {
			p := nativePath(goos(), ap.DisplayURI())
			if p != "" && !strings.HasSuffix(p, `\`) && !strings.HasSuffix(p, `/`) {
				p += string(os.PathSeparator)
			}
			return p, true
		}
		return "", true
	case "opppath":
		if op != nil {
			p := nativePath(goos(), op.DisplayURI())
			if p != "" && !strings.HasSuffix(p, `\`) && !strings.HasSuffix(p, `/`) {
				p += string(os.PathSeparator)
			}
			return p, true
		}
		return "", true
	case "filename":
		if m.mode == ModeTextViewer && m.tv.Item.path != "" {
			return nativePath(goos(), m.tv.Item.path), true
		}
		if cur != nil {
			return nativePath(goos(), cur.path), true
		}
		return "", true
	case "namepart":
		if m.mode == ModeTextViewer && m.tv.Item.name != "" {
			return m.tv.Item.name, true
		}
		if cur != nil {
			return cur.name, true
		}
		return "", true
	case "basename":
		name := ""
		if cur != nil {
			name = cur.name
		}
		if name == "" && m.mode == ModeTextViewer {
			name = m.tv.Item.name
		}
		ext := filepath.Ext(name)
		return strings.TrimSuffix(name, ext), true
	case "dirname":
		if cur != nil && cur.path != "" {
			return nativePath(goos(), dirName(cur.path)), true
		}
		return "", true
	case "extpart":
		if cur != nil {
			return filepath.Ext(cur.name), true
		}
		return "", true
	case "filesize":
		if cur != nil && cur.kind == itFile {
			return strconv.FormatInt(cur.size, 10), true
		}
		return "-1", true
	case "filesizef":
		if cur != nil && cur.kind == itFile {
			return humanSize(cur.size), true
		}
		return "", true
	case "filetime":
		if cur != nil && !cur.mtime.IsZero() {
			return cur.mtime.Format("2006/01/02 15:04:05"), true
		}
		return "", true
	case "filetimef":
		if cur != nil && !cur.mtime.IsZero() {
			return cur.mtime.Format("01/02 15:04"), true
		}
		return "", true
	case "date":
		return now.Format("2006/01/02"), true
	case "time":
		return now.Format("15:04:05"), true
	case "tabgroup":
		return m.activeTabGroup, true
	case "tabno":
		return strconv.Itoa(m.tabIdx + 1), true
	case "sortmode":
		if ap != nil {
			return sortModeToConfigValue(ap.Sort), true
		}
		return "", true
	case "filecount":
		cnt := 0
		if ap != nil {
			for _, e := range ap.Entries {
				if e.kind == itFile {
					cnt++
				}
			}
		}
		return strconv.Itoa(cnt), true
	case "dircount":
		cnt := 0
		if ap != nil {
			for _, e := range ap.Entries {
				if e.kind == itDir {
					cnt++
				}
			}
		}
		return strconv.Itoa(cnt), true
	case "curfiles":
		if ap != nil {
			var lines []string
			for _, e := range ap.Entries {
				if e.kind == itUp {
					continue
				}
				p := nativePath(goos(), e.path)
				if e.kind == itDir {
					p += string(os.PathSeparator)
				}
				lines = append(lines, p)
			}
			return strings.Join(lines, "\n"), true
		}
		return "", true
	case "selcount", "selfiles.count":
		if ap != nil {
			return strconv.Itoa(len(ap.Marked)), true
		}
		return "0", true
	case "selfiles":
		if ap != nil {
			var lines []string
			for _, e := range ap.selectedItems() {
				lines = append(lines, nativePath(goos(), e.path))
			}
			return strings.Join(lines, "\n"), true
		}
		return "", true
	case "clipboard":
		if s, err := readTextFromClipboard(); err == nil {
			return s, true
		}
		return "", true
	case "seltext":
		if m.mode == ModeTextViewer && m.tv.hasSelection() {
			return m.tv.selectedText(), true
		}
		return "", true
	case "lineno":
		if m.mode == ModeTextViewer {
			return strconv.Itoa(m.tv.CurLine + 1), true
		}
		return "0", true
	case "taskcount":
		return strconv.Itoa(activeTaskCount(m.tasks)), true
	case "modalresult":
		return m.scriptModalResult, true
	case "buffer":
		return strings.Join(m.scriptBuffer, "\n"), true
	case "buffercount", "buffer.count":
		return strconv.Itoa(len(m.scriptBuffer)), true
	case "bufferindex":
		return strconv.Itoa(m.scriptBufIdx), true
	case "bufferline":
		if m.scriptBufIdx >= 0 && m.scriptBufIdx < len(m.scriptBuffer) {
			return m.scriptBuffer[m.scriptBufIdx], true
		}
		return "", true
	}
	return "", false
}

// expandExeVars は %VarName% 形式の ExeCommands 変数と $F/$D 等マクロを展開する。
func (m *model) expandExeVars(s string) string {
	var out strings.Builder
	i := 0
	for i < len(s) {
		if s[i] == '%' {
			end := strings.IndexByte(s[i+1:], '%')
			if end > 0 {
				name := s[i+1 : i+1+end]
				if val, ok := m.getScriptVar(name); ok {
					out.WriteString(val)
					i += end + 2
					continue
				}
			}
		}
		out.WriteByte(s[i])
		i++
	}
	return m.expandMacros(out.String())
}

func (m *model) stepExeScript() tea.Cmd {
	sess := m.script
	if sess == nil || sess.Done || sess.Stopped {
		return nil
	}
	var cmds []tea.Cmd
	for sess.PC < len(sess.Stmts) {
		sess.Steps++
		if sess.Steps > maxExeScriptSteps {
			sess.Stopped = true
			msg := fmt.Sprintf("ExeCommands 実行上限 (%d ステップ) に達したため中断した (無限ループ防止)", maxExeScriptSteps)
			m.setStatus(msg, true)
			m.addOpLog("ExeCommands aborted: " + msg)
			m.script = nil
			return batchOrNil(cmds)
		}
		st := sess.Stmts[sess.PC]
		switch st.Kind {
		case stmtLabel:
			sess.PC++

		case stmtIf:
			ok, err := m.evalExeCond(st.Arg)
			if err != nil {
				sess.Stopped = true
				m.setStatus(fmt.Sprintf("If 条件エラー (行 %d): %v", st.LineNo, err), true)
				m.script = nil
				return batchOrNil(cmds)
			}
			if ok {
				sess.PC++
			} else {
				sess.PC = st.JumpA
			}

		case stmtElse:
			sess.PC = st.JumpA

		case stmtEndIf:
			sess.PC++

		case stmtRepeat:
			arg := strings.TrimSpace(m.expandExeVars(st.Arg))
			frame := repeatFrame{stmtIdx: sess.PC}
			if arg == "" {
				frame.infinite = true
			} else {
				n, err := strconv.Atoi(arg)
				if err != nil {
					sess.Stopped = true
					m.setStatus(fmt.Sprintf("Repeat 回数エラー (行 %d): %q は整数ではない", st.LineNo, arg), true)
					m.script = nil
					return batchOrNil(cmds)
				}
				if n <= 0 {
					sess.PC = st.JumpA
					continue
				}
				frame.remaining = n
			}
			sess.Loops = append(sess.Loops, frame)
			sess.PC++

		case stmtEndRepeat:
			if len(sess.Loops) == 0 {
				sess.PC++
				continue
			}
			top := &sess.Loops[len(sess.Loops)-1]
			if top.infinite {
				sess.PC = top.stmtIdx + 1
				continue
			}
			top.remaining--
			if top.remaining > 0 {
				sess.PC = top.stmtIdx + 1
				continue
			}
			sess.Loops = sess.Loops[:len(sess.Loops)-1]
			sess.PC++

		case stmtContinue:
			if len(sess.Loops) > 0 {
				top := &sess.Loops[len(sess.Loops)-1]
				if top.infinite {
					sess.PC = top.stmtIdx + 1
					continue
				}
				top.remaining--
				if top.remaining > 0 {
					sess.PC = top.stmtIdx + 1
					continue
				}
				sess.Loops = sess.Loops[:len(sess.Loops)-1]
				sess.PC = stmtsAfterRepeat(sess.Stmts, top.stmtIdx)
				continue
			}
			sess.PC++

		case stmtBreak:
			if len(sess.Loops) > 0 {
				sess.Loops = sess.Loops[:len(sess.Loops)-1]
			}
			sess.PC = st.JumpA

		case stmtGoto:
			// Unwind loop frames whose Repeat block does not enclose the Goto target.
			target := st.JumpA
			for len(sess.Loops) > 0 {
				repIdx := sess.Loops[len(sess.Loops)-1].stmtIdx
				endIdx := sess.Stmts[repIdx].JumpA
				if target >= repIdx && target < endIdx {
					break
				}
				sess.Loops = sess.Loops[:len(sess.Loops)-1]
			}
			sess.PC = target

		case stmtExit:
			sess.Done = true
			if msg := strings.TrimSpace(m.expandExeVars(st.Arg)); msg != "" {
				m.setStatus(msg, false)
			}
			m.script = nil
			return batchOrNil(cmds)

		case stmtSet:
			if err := m.execSetStmt(st.Arg); err != nil {
				sess.Stopped = true
				m.setStatus(fmt.Sprintf("Set エラー (行 %d): %v", st.LineNo, err), true)
				m.script = nil
				return batchOrNil(cmds)
			}
			sess.PC++

		case stmtEcho:
			msg := m.expandExeVars(st.Arg)
			msg = strings.Trim(msg, `"'`)
			m.scriptEchoLog = append(m.scriptEchoLog, msg)
			m.addOpLog("Echo: " + msg)
			m.setStatus(msg, false)
			sess.PC++

		case stmtInput:
			varName, title, prompt, defVal := parseInputArgs(st.Arg)
			sess.InputVar = varName
			sess.PC++
			m.ov = overlayState{
				kind:       ovInput,
				title:      m.expandExeVars(title),
				input:      newOverlayInput(m.expandExeVars(prompt), "", m.expandExeVars(defVal)),
				inpPurpose: inpScriptVar,
			}
			return batchOrNil(cmds)

		case stmtMsgBox:
			head, body := splitFirstToken(st.Arg)
			isYN := strings.EqualFold(head, "MsgBoxYN")
			prompt := strings.Trim(m.expandExeVars(body), `"'`)
			sess.PC++
			title := "確認 (MsgBox)"
			if !isYN {
				title = "メッセージ (MsgBox)"
			}
			m.ov = overlayState{
				kind:       ovConfirm,
				title:      title,
				cnfPurpose: cnfScriptMsg,
				cnfPrompt:  prompt,
			}
			return batchOrNil(cmds)

		case stmtWaitForTask:
			sess.PC++
			if activeTaskCount(m.tasks) > 0 {
				sess.WaitTasks = true
				m.setStatus("バックグラウンド作業の完了を待っている...", false)
				return batchOrNil(cmds)
			}

		case stmtCmd:
			expanded := m.expandExeVars(st.Raw)
			if _, isFile := extractCommandFileSpec(strings.TrimSpace(expanded)); isFile {
				// Nested command file runs to completion or sets status.
				sess.PC++
				saved := m.script
				m.script = nil
				if c := m.runExeCommands(expanded, "", nil); c != nil {
					cmds = append(cmds, c)
				}
				m.script = saved
				continue
			}
			pipe, err := parseCmdPipeline(expanded)
			if err != nil {
				sess.Stopped = true
				m.setStatus(fmt.Sprintf("コマンド構文エラー (行 %d): %v", st.LineNo, err), true)
				m.script = nil
				return batchOrNil(cmds)
			}
			sess.PC++
			if c := m.runPipeline(pipe, 1, false, "", true); c != nil {
				cmds = append(cmds, c)
			}
		}
	}
	sess.Done = true
	m.script = nil
	return batchOrNil(cmds)
}

func stmtsAfterRepeat(stmts []scriptStmt, repIdx int) int {
	if repIdx >= 0 && repIdx < len(stmts) {
		return stmts[repIdx].JumpA
	}
	return len(stmts)
}

func batchOrNil(cmds []tea.Cmd) tea.Cmd {
	if len(cmds) == 0 {
		return nil
	}
	if len(cmds) == 1 {
		return cmds[0]
	}
	return tea.Batch(cmds...)
}

func (m *model) execSetStmt(arg string) error {
	s := strings.TrimSpace(arg)
	if idx := strings.Index(s, "+="); idx > 0 {
		name := strings.TrimSpace(s[:idx])
		rhs := strings.Trim(strings.TrimSpace(m.expandExeVars(s[idx+2:])), `"'`)
		curStr, _ := m.getScriptVar(name)
		curVal, err1 := strconv.ParseFloat(strings.TrimSpace(curStr), 64)
		addVal, err2 := strconv.ParseFloat(rhs, 64)
		if curStr == "" {
			curVal = 0
			err1 = nil
		}
		if err1 != nil || err2 != nil {
			m.setScriptVar(name, curStr+rhs)
			return nil
		}
		if curVal == float64(int64(curVal)) && addVal == float64(int64(addVal)) {
			m.setScriptVar(name, strconv.FormatInt(int64(curVal)+int64(addVal), 10))
		} else {
			m.setScriptVar(name, strconv.FormatFloat(curVal+addVal, 'f', -1, 64))
		}
		return nil
	}
	if idx := strings.IndexByte(s, '='); idx > 0 {
		name := strings.TrimSpace(s[:idx])
		val := strings.TrimSpace(s[idx+1:])
		val = m.expandExeVars(val)
		val = strings.Trim(val, `"'`)
		m.setScriptVar(name, val)
		return nil
	}
	parts := strings.Fields(s)
	if len(parts) >= 1 {
		name := parts[0]
		val := strings.TrimSpace(strings.TrimPrefix(s, name))
		val = strings.Trim(m.expandExeVars(val), `"'`)
		m.setScriptVar(name, val)
		return nil
	}
	return fmt.Errorf("Set 引数を解釈できない: %s", arg)
}

func parseInputArgs(arg string) (varName, title, prompt, defVal string) {
	parts := strings.Split(arg, ",")
	varName = strings.Trim(strings.TrimSpace(parts[0]), "%")
	title = "入力 (" + varName + ")"
	prompt = varName + ": "
	if len(parts) >= 2 && strings.TrimSpace(parts[1]) != "" {
		title = strings.Trim(strings.TrimSpace(parts[1]), `"'`)
	}
	if len(parts) >= 3 && strings.TrimSpace(parts[2]) != "" {
		prompt = strings.Trim(strings.TrimSpace(parts[2]), `"'`) + ": "
	}
	if len(parts) >= 4 {
		defVal = strings.Trim(strings.TrimSpace(parts[3]), `"'`)
	}
	return varName, title, prompt, defVal
}

func (m *model) evalExeCond(expr string) (bool, error) {
	e := strings.TrimSpace(expr)
	if e == "" {
		return false, fmt.Errorf("空の条件式")
	}
	// Or / || split (lowest precedence)
	if parts := splitCondOp(e, "||", " or "); len(parts) > 1 {
		for _, p := range parts {
			ok, err := m.evalExeCond(p)
			if err != nil {
				return false, err
			}
			if ok {
				return true, nil
			}
		}
		return false, nil
	}
	// And / && split
	if parts := splitCondOp(e, "&&", " and "); len(parts) > 1 {
		for _, p := range parts {
			ok, err := m.evalExeCond(p)
			if err != nil {
				return false, err
			}
			if !ok {
				return false, nil
			}
		}
		return true, nil
	}
	// Unary negation
	if strings.HasPrefix(e, "!") {
		ok, err := m.evalExeCond(strings.TrimSpace(e[1:]))
		return !ok, err
	}
	if strings.HasPrefix(strings.ToLower(e), "not ") {
		ok, err := m.evalExeCond(strings.TrimSpace(e[4:]))
		return !ok, err
	}

	// Comparison operators
	resolveCondSide := func(raw string) string {
		tr := strings.TrimSpace(raw)
		if !strings.Contains(tr, "%") && !strings.HasPrefix(tr, `"`) && !strings.HasPrefix(tr, `'`) {
			if val, ok := m.getScriptVar(tr); ok {
				return val
			}
		}
		return strings.Trim(strings.TrimSpace(m.expandExeVars(tr)), `"'`)
	}
	for _, op := range []string{"!=", "==", ">=", "<=", "=", ">", "<"} {
		if l, r, ok := splitComparisonOp(e, op); ok {
			lv := resolveCondSide(l)
			rv := resolveCondSide(r)
			ln, err1 := strconv.ParseFloat(lv, 64)
			rn, err2 := strconv.ParseFloat(rv, 64)
			bothNum := err1 == nil && err2 == nil
			switch op {
			case "=", "==":
				if bothNum {
					return ln == rn, nil
				}
				return strings.EqualFold(lv, rv), nil
			case "!=":
				if bothNum {
					return ln != rn, nil
				}
				return !strings.EqualFold(lv, rv), nil
			case ">":
				if bothNum {
					return ln > rn, nil
				}
				return strings.ToLower(lv) > strings.ToLower(rv), nil
			case "<":
				if bothNum {
					return ln < rn, nil
				}
				return strings.ToLower(lv) < strings.ToLower(rv), nil
			case ">=":
				if bothNum {
					return ln >= rn, nil
				}
				return strings.ToLower(lv) >= strings.ToLower(rv), nil
			case "<=":
				if bothNum {
					return ln <= rn, nil
				}
				return strings.ToLower(lv) <= strings.ToLower(rv), nil
			}
		}
	}

	// Named predicates & NyanFi conditions
	head, rest := splitFirstToken(e)
	ap := m.activePane()
	cur := m.current()
	switch strings.ToLower(head) {
	case "selected":
		return ap != nil && len(ap.Marked) > 0, nil
	case "isdir":
		return cur != nil && cur.kind == itDir, nil
	case "isfile":
		return cur != nil && cur.kind == itFile, nil
	case "isempty":
		return ap == nil || len(ap.Entries) == 0, nil
	case "isarchive":
		return (ap != nil && ap.Kind == ProvZip) || (cur != nil && cur.kind == itFile && isArchiveFile(cur.name)), nil
	case "isimage":
		return cur != nil && cur.kind == itFile && isImageFile(cur.name), nil
	case "isvideo":
		return cur != nil && cur.kind == itFile && isVideoFile(cur.name), nil
	case "istext":
		var pv *preview
		if cur != nil {
			pv = m.previews[cur.key()]
		}
		return isLikelyTextItem(cur, pv), nil
	case "isremote":
		return ap != nil && ap.Kind == ProvRemote, nil
	case "islocal":
		return ap != nil && ap.Kind == ProvLocal, nil
	case "isgit":
		return ap != nil && ap.GitRoot != "", nil
	case "exist", "exists":
		p := strings.Trim(strings.TrimSpace(m.expandExeVars(rest)), `"'`)
		if p == "" {
			return false, nil
		}
		_, err := os.Stat(filepath.FromSlash(p))
		return err == nil, nil
	case "true", "yes":
		return true, nil
	case "false", "no":
		return false, nil
	}

	val := strings.Trim(strings.TrimSpace(m.expandExeVars(e)), `"'`)
	if val == "" || val == "0" || strings.EqualFold(val, "false") || strings.EqualFold(val, "no") {
		return false, nil
	}
	return true, nil
}

func splitCondOp(expr, symOp, wordOp string) []string {
	var out []string
	inSingle, inDouble := false, false
	last := 0
	low := strings.ToLower(expr)
	for i := 0; i < len(expr); i++ {
		switch expr[i] {
		case '\'':
			if !inDouble {
				inSingle = !inSingle
			}
		case '"':
			if !inSingle {
				inDouble = !inDouble
			}
		}
		if inSingle || inDouble {
			continue
		}
		if strings.HasPrefix(expr[i:], symOp) {
			out = append(out, expr[last:i])
			i += len(symOp) - 1
			last = i + 1
			continue
		}
		if strings.HasPrefix(low[i:], wordOp) {
			out = append(out, expr[last:i])
			i += len(wordOp) - 1
			last = i + 1
			continue
		}
	}
	if last == 0 {
		return nil
	}
	out = append(out, expr[last:])
	return out
}

func sortModeToConfigValue(sm SortMode) string {
	switch sm {
	case SortNameAsc:
		return "name_asc"
	case SortNameDesc:
		return "name_desc"
	case SortExtAsc:
		return "ext_asc"
	case SortMtimeDesc:
		return "mtime_desc"
	case SortMtimeAsc:
		return "mtime_asc"
	case SortSizeDesc:
		return "size_desc"
	case SortSizeAsc:
		return "size_asc"
	case SortNone:
		return "none"
	default:
		return "name_natural"
	}
}

func activeTaskCount(q *TaskQueue) int {
	if q == nil {
		return 0
	}
	cnt := 0
	for _, t := range q.Snapshot() {
		switch t.State {
		case TaskQueued, TaskRunning, TaskPaused, TaskConflict:
			cnt++
		}
	}
	return cnt
}

func splitComparisonOp(expr, op string) (string, string, bool) {
	inSingle, inDouble := false, false
	for i := 0; i < len(expr); i++ {
		switch expr[i] {
		case '\'':
			if !inDouble {
				inSingle = !inSingle
			}
		case '"':
			if !inSingle {
				inDouble = !inDouble
			}
		}
		if inSingle || inDouble {
			continue
		}
		if strings.HasPrefix(expr[i:], op) {
			return expr[:i], expr[i+len(op):], true
		}
	}
	return "", "", false
}
