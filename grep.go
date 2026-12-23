package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"
)

var grepToolHookForTest func(*AppConfig) (exe string, isRG bool, reason string)

type grepResult struct {
	PaneID    int
	Query     string
	SearchDir string
	Machine   string
	Items     []item
	Truncated bool
	Label     string
}

type grepPlan struct {
	Raw       string
	HasUpper  bool
	FirstArgs []string // rg の 1段目フィルタに渡すパターン引数 (-F/-e 等)
	NeedGo    bool     // 2段目 (AND 複数語など) の Go フィルタが必要か
}

// resolveGrepTool は設定 ([external].grep_exe) または PATH から GREP 実行ファイル (既定 rg) を解決する。
func resolveGrepTool(app *AppConfig) (exe string, isRG bool, reason string) {
	if grepToolHookForTest != nil {
		return grepToolHookForTest(app)
	}
	configured := ""
	if app != nil {
		configured = strings.TrimSpace(app.External.GrepExe)
	}
	exe = resolveExternalExe(configured, "rg")
	if exe == "" {
		if configured != "" && !strings.EqualFold(configured, "rg") {
			return "", false, fmt.Sprintf("GREP コマンド (%s) が見つかりません ([external].grep_exe または PATH を確認してください)", configured)
		}
		return "", false, "GREP には ripgrep (rg) が必要です (PATH に rg が見つかりません。[external].grep_exe でも指定可)"
	}
	low := strings.ToLower(filepath.Base(exe))
	return exe, strings.Contains(low, "rg"), ""
}

// buildGrepPlan は IncSearch と同じ書式 (空白=AND、|=OR、/regex/、SmartCase) を検証して rg 引数を組む。
func buildGrepPlan(query string) (grepPlan, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return grepPlan{}, errors.New("検索文字列が空です")
	}
	hasUpper := false
	for _, r := range q {
		if unicode.IsUpper(r) {
			hasUpper = true
			break
		}
	}
	tokens := strings.Fields(q)
	if len(tokens) == 0 {
		return grepPlan{}, errors.New("検索文字列が空です")
	}
	// 先頭トークン (OR 複数候補や /regex/) の妥当性を検証し、すべての /regex/ を事前コンパイルチェックする
	var firstAlts []string
	for ti, tok := range tokens {
		alts := strings.Split(tok, "|")
		var nonEmpty int
		for _, w := range alts {
			if w == "" {
				continue
			}
			nonEmpty++
			isRx := strings.HasPrefix(w, "/") && strings.HasSuffix(w, "/") && len(w) > 2
			if isRx {
				pat := w[1 : len(w)-1]
				if _, err := regexp.Compile(pat); err != nil {
					return grepPlan{}, fmt.Errorf("正規表現が不正です (%s): %w", w, err)
				}
				if ti == 0 {
					firstAlts = append(firstAlts, "(?:"+pat+")")
				}
			} else if ti == 0 {
				firstAlts = append(firstAlts, regexp.QuoteMeta(w))
			}
		}
		if nonEmpty == 0 {
			return grepPlan{}, errors.New("OR 演算子 '|' の前後に語がありません")
		}
	}

	plan := grepPlan{
		Raw:      q,
		HasUpper: hasUpper,
		NeedGo:   len(tokens) > 1 || strings.Contains(tokens[0], "|"),
	}
	// 単一トークンかつ OR 無し・/regex/ でなければ -F (固定文字列) で高速検索
	firstTok := tokens[0]
	isSingleLiteral := len(tokens) == 1 && !strings.Contains(firstTok, "|") && !(strings.HasPrefix(firstTok, "/") && strings.HasSuffix(firstTok, "/") && len(firstTok) > 2)
	if !hasUpper {
		plan.FirstArgs = append(plan.FirstArgs, "--ignore-case")
	} else {
		plan.FirstArgs = append(plan.FirstArgs, "--case-sensitive")
	}
	if isSingleLiteral {
		plan.FirstArgs = append(plan.FirstArgs, "--fixed-strings", "-e", firstTok)
	} else if len(firstAlts) == 1 {
		// 単一正規表現 /.../
		raw := firstTok[1 : len(firstTok)-1]
		plan.FirstArgs = append(plan.FirstArgs, "-e", raw)
		plan.NeedGo = len(tokens) > 1
	} else {
		plan.FirstArgs = append(plan.FirstArgs, "-e", strings.Join(firstAlts, "|"))
	}
	return plan, nil
}

// runGrepLocal は外部 rg (または設定された grep_exe) で再帰または単一ファイル検索を行う。
func runGrepLocal(ctx context.Context, app *AppConfig, targetPath, query string, maxResults int) ([]item, bool, error) {
	exe, isRG, reason := resolveGrepTool(app)
	if exe == "" {
		return nil, false, errors.New(reason)
	}
	if maxResults <= 0 {
		maxResults = 2000
	}
	plan, err := buildGrepPlan(query)
	if err != nil {
		return nil, false, err
	}

	nativeTarget := filepath.FromSlash(targetPath)
	isSingleFile := !isDir(nativeTarget)
	var args []string
	if isRG {
		args = []string{
			"--vimgrep",
			"--no-heading",
			"--line-number",
			"--column",
			"--color=never",
			"--max-filesize", "16M",
			"--with-filename",
		}
		args = append(args, plan.FirstArgs...)
		args = append(args, "--", nativeTarget)
	} else {
		// GNU grep 互換フォールバック (明示的に grep_exe="grep" 等に設定された場合)
		args = []string{"-n", "-H"}
		if !isSingleFile {
			args = append(args, "-r")
		}
		if !plan.HasUpper {
			args = append(args, "-i")
		}
		tokens := strings.Fields(plan.Raw)
		pat := strings.Split(tokens[0], "|")[0]
		if strings.HasPrefix(pat, "/") && strings.HasSuffix(pat, "/") && len(pat) > 2 {
			args = append(args, "-E", pat[1:len(pat)-1])
		} else {
			args = append(args, "-F", pat)
		}
		args = append(args, nativeTarget)
		plan.NeedGo = true
	}

	subCtx, cancel := withCmdTimeout(ctx, app)
	defer cancel()

	cmd := exec.CommandContext(subCtx, exe, args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false, err
	}
	var stderrBuf strings.Builder
	cmd.Stderr = &stderrBuf

	cleanup, err := startManagedCmd(cmd)
	if err != nil {
		return nil, false, fmt.Errorf("rg 起動失敗: %w", err)
	}
	defer cleanup()

	matcher := defaultMigemo.compileMatcher(plan.Raw, false)
	baseSlash := strings.TrimRight(filepath.ToSlash(nativeTarget), "/")
	if !isSingleFile {
		baseSlash = filepath.ToSlash(nativeTarget)
	}

	var items []item
	truncated := false
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		if subCtx.Err() != nil {
			break
		}
		line := sc.Text()
		it, ok := parseGrepLine(line, isRG, baseSlash)
		if !ok {
			continue
		}
		if plan.NeedGo && !matcher(it.grepText) {
			continue
		}
		items = append(items, it)
		if len(items) >= maxResults {
			truncated = true
			cancel()
			break
		}
	}
	scanErr := sc.Err()
	waitErr := cmd.Wait()

	if subCtx.Err() == context.DeadlineExceeded {
		return items, truncated, fmt.Errorf("GREP タイムアウト: %w", subCtx.Err())
	}
	if ctx.Err() != nil {
		return items, truncated, ctx.Err()
	}
	if truncated {
		return sortGrepItems(items), true, nil
	}
	if waitErr != nil {
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) && exitErr.ExitCode() == 1 && strings.TrimSpace(stderrBuf.String()) == "" {
			return sortGrepItems(items), false, nil
		}
		if errMsg := strings.TrimSpace(stderrBuf.String()); errMsg != "" {
			return nil, false, fmt.Errorf("%s", firstLine(errMsg))
		}
		return nil, false, waitErr
	}
	if scanErr != nil {
		return sortGrepItems(items), truncated, scanErr
	}
	return sortGrepItems(items), truncated, nil
}

func sortGrepItems(items []item) []item {
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].label != items[j].label {
			return items[i].label < items[j].label
		}
		if items[i].grepLine != items[j].grepLine {
			return items[i].grepLine < items[j].grepLine
		}
		return items[i].grepCol < items[j].grepCol
	})
	return items
}

func parseGrepLine(raw string, hasCol bool, baseSlash string) (item, bool) {
	// vimgrep: path:line:col:text (Windows ドライブレター C:\ や C:/ を考慮)
	prefixLen := 0
	if len(raw) >= 2 && raw[1] == ':' && ((raw[0] >= 'A' && raw[0] <= 'Z') || (raw[0] >= 'a' && raw[0] <= 'z')) {
		prefixLen = 2
	}
	idx1 := strings.IndexByte(raw[prefixLen:], ':')
	if idx1 < 0 {
		return item{}, false
	}
	c1 := prefixLen + idx1
	fileRaw := raw[:c1]
	rest := raw[c1+1:]

	idx2 := strings.IndexByte(rest, ':')
	if idx2 < 0 {
		return item{}, false
	}
	ln, err := strconv.Atoi(rest[:idx2])
	if err != nil || ln <= 0 {
		return item{}, false
	}
	rest = rest[idx2+1:]

	col := 1
	if hasCol {
		if idx3 := strings.IndexByte(rest, ':'); idx3 >= 0 {
			if c, cerr := strconv.Atoi(rest[:idx3]); cerr == nil && c > 0 {
				col = c
				rest = rest[idx3+1:]
			}
		}
	}

	slashPath := filepath.ToSlash(filepath.Clean(fileRaw))
	rel := slashPath
	if baseSlash != "" && strings.HasPrefix(strings.ToLower(slashPath), strings.ToLower(baseSlash)+"/") {
		rel = slashPath[len(baseSlash)+1:]
	} else {
		rel = baseName(slashPath)
	}
	return item{
		kind:     itFile,
		machine:  "local",
		path:     slashPath,
		name:     baseName(slashPath),
		label:    rel,
		grepLine: ln,
		grepCol:  col,
		grepText: cleanLine(rest),
		hasStat:  false,
	}, true
}

func runGrepRemote(ctx context.Context, cfg Config, machine, dir, query string, maxResults int) ([]item, bool, error) {
	if cfg.DryRun {
		return nil, false, errors.New("[dry-run] リモート GREP は実行しない")
	}
	plan, err := buildGrepPlan(query)
	if err != nil {
		return nil, false, err
	}
	if maxResults <= 0 {
		maxResults = 2000
	}
	// リモート側に rg があるか確認して実行
	var qArgs []string
	qArgs = append(qArgs, "rg", "--vimgrep", "--no-heading", "--line-number", "--column", "--color=never", "--max-filesize", "16M", "--with-filename")
	for _, a := range plan.FirstArgs {
		qArgs = append(qArgs, shQuote(a))
	}
	qArgs = append(qArgs, "--", shQuote(dir))
	script := "command -v rg >/dev/null 2>&1 || { echo '__NO_RG__'; exit 127; }; " + strings.Join(qArgs, " ")

	var outBuf bytes.Buffer
	stderr, runErr := cfg.sshRaw(ctx, machine, script, &outBuf)
	out := outBuf.String()
	if strings.Contains(out, "__NO_RG__") {
		return nil, false, fmt.Errorf("リモートホスト (%s) に rg が見つかりません", machine)
	}
	if runErr != nil {
		var exitErr *exec.ExitError
		if !(errors.As(runErr, &exitErr) && exitErr.ExitCode() == 1 && strings.TrimSpace(stderr) == "") {
			msg := strings.TrimSpace(stderr)
			if msg == "" {
				msg = runErr.Error()
			}
			return nil, false, errors.New(firstLine(msg))
		}
	}
	matcher := defaultMigemo.compileMatcher(plan.Raw, false)
	baseSlash := strings.TrimRight(dir, "/")
	var items []item
	truncated := false
	for _, line := range strings.Split(strings.ReplaceAll(out, "\r\n", "\n"), "\n") {
		if line == "" {
			continue
		}
		it, ok := parseGrepLine(line, true, baseSlash)
		if !ok {
			continue
		}
		it.machine = machine
		if plan.NeedGo && !matcher(it.grepText) {
			continue
		}
		items = append(items, it)
		if len(items) >= maxResults {
			truncated = true
			break
		}
	}
	return sortGrepItems(items), truncated, nil
}

func (m *model) openGrepPrompt(initial string) tea.Cmd {
	if m.mode == ModeTextViewer {
		if m.tv.Item.path == "" {
			m.setStatus("この仮想テキストには元ファイルがないため / で検索してください", true)
			return nil
		}
		if exe, _, reason := resolveGrepTool(m.appCfg); exe == "" {
			m.setStatus(reason, true)
			return nil
		}
		return m.openTextInput("テキスト内 GREP (Alt+G)", "検索: ", "文字列 / a b (AND) / a|b (OR) / /regex/", initial, inpGrepViewer)
	}
	ap := m.activePane()
	if ap.Kind == ProvZip {
		m.setStatus("アーカイブ内 GREP は未対応です (通常フォルダで行ってください)", true)
		return nil
	}
	if ap.Kind != ProvRemote {
		if exe, _, reason := resolveGrepTool(m.appCfg); exe == "" {
			m.setStatus(reason, true)
			return nil
		}
	}
	return m.openTextInput("GREP 文字列検索 (Alt+G / rg)", "検索: ", "文字列 / a b (AND) / a|b (OR) / /regex/", initial, inpGrep)
}

func (m *model) startGrepCmd(query string) tea.Cmd {
	q := strings.TrimSpace(query)
	if q == "" {
		return nil
	}
	if m.mode == ModeTextViewer {
		return m.runTextViewerGrep(q)
	}
	ap := m.activePane()
	if ap.Kind == ProvZip {
		m.setStatus("アーカイブ内 GREP は未対応です (通常フォルダで行ってください)", true)
		return nil
	}
	searchDir := ap.Dir
	machine := ap.Machine
	if !ap.Kind.IsDir() {
		if it := ap.currentItem(); it != nil && it.path != "" {
			if it.kind == itDir {
				searchDir = it.path
			} else {
				searchDir = dirName(it.path)
			}
			machine = it.machine
		}
		if searchDir == "" {
			searchDir = m.cfg.Root
			machine = "local"
		}
	}
	if machine == "" {
		machine = "local"
	}
	if machine == "local" {
		if exe, _, reason := resolveGrepTool(m.appCfg); exe == "" {
			m.setStatus(reason, true)
			return nil
		}
	}
	if _, err := buildGrepPlan(q); err != nil {
		m.setStatus("GREP 条件エラー: "+err.Error(), true)
		return nil
	}
	if ap.Kind.IsDir() {
		ap.Return = ap.returnState(ap.SelKey)
	}

	paneID := ap.ID
	appCfg := m.appCfg
	cfg := m.cfg
	maxRes := 2000
	if appCfg != nil && appCfg.General.FindMaxResults > 0 {
		maxRes = appCfg.General.FindMaxResults
	}
	m.setStatus("GREP 検索開始 (Esc で停止可): "+q, false)
	m.tasks.Submit("grep", "GREP: "+q, searchDir, "", false, func(ctx context.Context, upd func(func(*TaskProgress)), _ func(ConflictPrompt) ConflictChoice) (string, any, error) {
		runCtx, cancel := withCmdTimeout(ctx, appCfg)
		defer cancel()
		_ = upd
		var items []item
		var trunc bool
		var err error
		if machine != "local" {
			items, trunc, err = runGrepRemote(runCtx, cfg, machine, searchDir, q, maxRes)
		} else {
			items, trunc, err = runGrepLocal(runCtx, appCfg, searchDir, q, maxRes)
		}
		if err != nil {
			return "", nil, err
		}
		logMsg := fmt.Sprintf("GREP [%s]: %d 件", q, len(items))
		if trunc {
			logMsg += " (上限到達)"
		}
		return logMsg, grepResult{
			PaneID:    paneID,
			Query:     q,
			SearchDir: searchDir,
			Machine:   machine,
			Items:     items,
			Truncated: trunc,
			Label:     "@grep:" + q,
		}, nil
	})
	return nil
}

func (m *model) runTextViewerGrep(query string) tea.Cmd {
	if m.tv.Item.path == "" {
		return nil
	}
	if m.tv.Item.inZip() || m.tv.Item.remote() {
		// 書庫・リモートファイルの一時ビューでは既存のテキスト内検索へ案内する
		m.tv.updateSearch(query)
		m.setStatus(fmt.Sprintf("テキスト検索 [%s]: %d 件一致", query, len(m.tv.MatchLines)), false)
		return nil
	}
	ctx, cancel := withBoundedCmdTimeout(context.Background(), m.appCfg, 10*time.Second)
	defer cancel()
	maxRes := 2000
	if m.appCfg != nil && m.appCfg.General.FindMaxResults > 0 {
		maxRes = m.appCfg.General.FindMaxResults
	}
	items, _, err := runGrepLocal(ctx, m.appCfg, m.tv.Item.path, query, maxRes)
	if err != nil {
		m.setStatus("GREP 失敗: "+err.Error(), true)
		return nil
	}
	m.tv.Search = query
	m.tv.MatchLines = nil
	m.tv.MatchIdx = -1
	seen := map[int]bool{}
	for _, it := range items {
		idx := it.grepLine - 1
		if idx >= 0 && idx < len(m.tv.Lines) && !seen[idx] {
			seen[idx] = true
			m.tv.MatchLines = append(m.tv.MatchLines, idx)
		}
	}
	if len(m.tv.MatchLines) > 0 {
		curScroll := m.tv.Scroll
		m.tv.MatchIdx = 0
		m.tv.Scroll = m.tv.MatchLines[0]
		m.tv.CurLine = m.tv.MatchLines[0]
		for i, ln := range m.tv.MatchLines {
			if ln >= curScroll {
				m.tv.MatchIdx = i
				m.tv.Scroll = ln
				m.tv.CurLine = ln
				break
			}
		}
	}
	m.setStatus(fmt.Sprintf("GREP (rg) [%s]: %d 行一致", query, len(m.tv.MatchLines)), false)
	return nil
}

func (m *model) finishGrepResult(res grepResult) tea.Cmd {
	t := m.activeTab()
	for i := range t.Panes {
		p := &t.Panes[i]
		if p.ID != res.PaneID {
			continue
		}
		p.Loading = false
		p.Err = ""
		p.clearMarks()
		p.Kind = ProvGrep
		p.Machine = res.Machine
		p.Dir = res.Label
		if p.Dir == "" {
			p.Dir = "@grep:" + res.Query
		}
		p.Entries = res.Items
		m.rebuildPaneRows(p, m.listHeight())
		msg := fmt.Sprintf("GREP [%s]: %d 件見つかった", res.Query, len(res.Items))
		if res.Truncated {
			msg += " (上限で打ち切り)"
		}
		m.setStatus(msg, false)
	}
	return m.ensurePreview()
}
