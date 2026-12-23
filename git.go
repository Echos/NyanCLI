package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

type gitPaneStatus struct {
	Root    string
	Branch  string
	Summary string
	Files   map[string]string
}

var (
	gitToolHookForTest func(*AppConfig) (exe string, reason string)
	gitExecCounter     atomic.Int64

	gitRootMu    sync.Mutex
	gitRootCache = map[string]string{} // normalized dir -> repoRoot (空文字列 = 非Git)
)

// clearGitRootCache はディレクトリ毎の .git 判定キャッシュを初期化する。
func clearGitRootCache() {
	gitRootMu.Lock()
	gitRootCache = map[string]string{}
	gitRootMu.Unlock()
}

// findGitRepoRoot は dir から親へ .git (ディレクトリまたはファイル) をたどり、Git リポジトリのルートを返す。
// 外部 git コマンドは一切起動せず、結果をディレクトリ単位でキャッシュする。
func findGitRepoRoot(dir string) (string, bool) {
	p := strings.TrimSpace(dir)
	if p == "" {
		return "", false
	}
	clean := filepath.Clean(filepath.FromSlash(p))
	cacheKey := filepath.ToSlash(clean)

	gitRootMu.Lock()
	cached, seen := gitRootCache[cacheKey]
	gitRootMu.Unlock()
	if seen {
		if cached == "" {
			return "", false
		}
		if _, err := os.Stat(filepath.Join(filepath.FromSlash(cached), ".git")); err == nil {
			return cached, true
		}
	}

	cur := clean
	found := ""
	for {
		if _, err := os.Stat(filepath.Join(cur, ".git")); err == nil {
			found = filepath.ToSlash(cur)
			break
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}

	gitRootMu.Lock()
	if len(gitRootCache) > 1024 {
		gitRootCache = map[string]string{}
	}
	gitRootCache[cacheKey] = found
	gitRootMu.Unlock()

	if found == "" {
		return "", false
	}
	return found, true
}

// resolveGitExe は設定 ([external].git_exe) または PATH から git 実行ファイルを解決する。
func resolveGitExe(app *AppConfig) (string, string) {
	if gitToolHookForTest != nil {
		return gitToolHookForTest(app)
	}
	configured := ""
	if app != nil {
		configured = strings.TrimSpace(app.External.GitExe)
	}
	exe := resolveExternalExe(configured, "git")
	if exe == "" {
		if configured != "" && !strings.EqualFold(configured, "git") {
			return "", fmt.Sprintf("git コマンド (%s) が見つかりません ([external].git_exe または PATH を確認してください)", configured)
		}
		return "", "Git 機能には git コマンドが必要です (PATH に git が見つかりません。[external].git_exe でも指定可)"
	}
	return exe, ""
}

// runGitCommand は git を動かす。リポジトリの設定に書かれた外部のコマンド (fsmonitor・外部 diff・textconv) は動かさない
func runGitCommand(ctx context.Context, exe, dir string, args ...string) (string, string, error) {
	gitExecCounter.Add(1)
	if len(args) > 0 && (args[0] == "diff" || args[0] == "show" || args[0] == "log") {
		args = append([]string{args[0], "--no-ext-diff", "--no-textconv"}, args[1:]...)
	}
	fullArgs := append([]string{"-c", "core.fsmonitor=false", "-C", filepath.FromSlash(dir)}, args...)
	return runCmd(ctx, exe, fullArgs...)
}

// requireLocalGitRepo はアクティブペインまたは指定パスがローカル Git リポジトリ内か確認し、git 実行パスも解決する。
func requireLocalGitRepo(app *AppConfig, dir string) (repoRoot, gitExe, reason string) {
	root, ok := findGitRepoRoot(dir)
	if !ok {
		return "", "", "このフォルダは Git リポジトリ内ではありません"
	}
	exe, r := resolveGitExe(app)
	if exe == "" {
		return root, "", r
	}
	return root, exe, ""
}

// readGitBrief は既存呼び出し互換用: Git リポジトリ内だけブランチと概要を返す。
func readGitBrief(dir string) (branch, summary string) {
	st := readGitPaneStatus(nil, dir)
	return st.Branch, st.Summary
}

// readGitPaneStatus は Git リポジトリに入ったときだけ git status --porcelain を裏で取得する。
// リポジトリの外では git コマンドを一切呼ばない。
func readGitPaneStatus(app *AppConfig, dir string) gitPaneStatus {
	if app != nil && !app.General.GitStatus {
		return gitPaneStatus{}
	}
	root, ok := findGitRepoRoot(dir)
	if !ok {
		return gitPaneStatus{}
	}
	exe, _ := resolveGitExe(app)
	if exe == "" {
		return gitPaneStatus{Root: root}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
	defer cancel()

	out, _, err := runGitCommand(ctx, exe, dir, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return gitPaneStatus{Root: root}
	}
	branch := strings.TrimSpace(out)
	out2, _, err2 := runGitCommand(ctx, exe, root, "status", "--porcelain", "--untracked-files=normal")
	if err2 != nil {
		return gitPaneStatus{Root: root, Branch: branch}
	}
	files, count := parseGitPorcelainStatus(root, out2)
	summary := "clean"
	if count > 0 {
		summary = fmt.Sprintf("~%d", count)
	}
	return gitPaneStatus{
		Root:    root,
		Branch:  branch,
		Summary: summary,
		Files:   files,
	}
}

func parseGitPorcelainStatus(repoRoot, raw string) (map[string]string, int) {
	files := map[string]string{}
	count := 0
	rootClean := strings.TrimRight(filepath.ToSlash(repoRoot), "/")
	for _, line := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		if len(line) < 4 {
			continue
		}
		xy := line[:2]
		rel := strings.TrimSpace(line[3:])
		if idx := strings.Index(rel, " -> "); idx >= 0 {
			rel = rel[idx+4:]
		}
		rel = unquoteGitPath(rel)
		rel = strings.Trim(filepath.ToSlash(strings.TrimSpace(rel)), "/")
		if rel == "" {
			continue
		}
		count++
		code := shortGitCode(xy)
		full := rootClean + "/" + rel
		files[full] = code
	}
	return files, count
}

func unquoteGitPath(p string) string {
	if len(p) >= 2 && p[0] == '"' && p[len(p)-1] == '"' {
		if u, err := strconv.Unquote(p); err == nil {
			return u
		}
	}
	return p
}

func shortGitCode(xy string) string {
	switch {
	case xy == "??":
		return "?"
	case xy == "!!":
		return "!"
	}
	x, y := xy[0], xy[1]
	switch {
	case x == 'U' || y == 'U' || (x == 'A' && y == 'A') || (x == 'D' && y == 'D'):
		return "U"
	case y == 'M' || x == 'M':
		return "M"
	case x == 'A' || y == 'A':
		return "A"
	case x == 'D' || y == 'D':
		return "D"
	case x == 'R' || y == 'R':
		return "R"
	default:
		return strings.TrimSpace(xy)
	}
}

func lookupGitStatus(files map[string]string, itemPath string) string {
	if len(files) == 0 || itemPath == "" {
		return ""
	}
	clean := strings.TrimRight(filepath.ToSlash(itemPath), "/")
	if st, ok := files[clean]; ok {
		return st
	}
	if runtime.GOOS == "windows" {
		for k, v := range files {
			if strings.EqualFold(k, clean) {
				return v
			}
			if len(k) > len(clean) && k[len(clean)] == '/' && strings.EqualFold(k[:len(clean)], clean) {
				return v
			}
		}
		return ""
	}
	prefix := clean + "/"
	for k, v := range files {
		if strings.HasPrefix(k, prefix) {
			return v
		}
	}
	return ""
}

func gitStatusStyle(code string) lipgloss.Style {
	switch strings.TrimSpace(code) {
	case "A":
		return stGreen
	case "D", "U":
		return stErr
	case "?":
		return stSub
	default:
		return stAmber
	}
}

func (m *model) activeGitDir() (string, bool) {
	ap := m.activePane()
	if ap == nil {
		return "", false
	}
	if ap.Kind == ProvLocal {
		return ap.Dir, true
	}
	if ap.Kind.IsVirtual() {
		if it := ap.currentItem(); it != nil && !it.remote() && !it.inZip() && it.path != "" {
			if it.kind == itDir {
				return it.path, true
			}
			return dirName(it.path), true
		}
	}
	return "", false
}

// --- GitViewer (Ctrl+G) ---

func (m *model) startGitViewer(ctx CmdContext) tea.Cmd {
	dir, ok := m.activeGitDir()
	if !ok {
		m.setStatus("Git ビューアはローカルのファイル一覧でのみ使える", true)
		return nil
	}
	repoRoot, exe, reason := requireLocalGitRepo(m.appCfg, dir)
	if reason != "" {
		m.setStatus(reason, true)
		return nil
	}

	limit := 100
	for _, prm := range ctx.Params {
		up := strings.ToUpper(strings.TrimSpace(prm))
		if strings.HasPrefix(up, "N") && len(up) > 1 {
			if n, err := strconv.Atoi(up[1:]); err == nil {
				if n == 0 {
					limit = 5000
				} else if n > 0 {
					limit = n
				}
			}
		}
	}

	targetFile := ""
	labelSuffix := baseName(repoRoot)
	if ctx.HasParam("CP") {
		if cur := m.activePane().currentItem(); cur != nil && cur.kind != itUp && !cur.remote() && cur.path != "" {
			targetFile = cur.path
			labelSuffix = cur.name
		}
	}

	args := []string{"log", "-n", strconv.Itoa(limit), "--date=short", "--format=%H\x1f%h\x1f%ad\x1f%an\x1f%s"}
	if targetFile != "" {
		args = append(args, "--follow", "--", filepath.FromSlash(targetFile))
	}
	gctx, cancel := withBoundedCmdTimeout(context.Background(), m.appCfg, 5*time.Second)
	defer cancel()
	out, errOut, err := runGitCommand(gctx, exe, repoRoot, args...)
	if err != nil {
		msg := strings.TrimSpace(errOut)
		if msg == "" {
			msg = err.Error()
		}
		m.setStatus("git log 失敗: "+firstLine(msg), true)
		return nil
	}

	var entries []item
	for _, raw := range strings.Split(strings.ReplaceAll(out, "\r\n", "\n"), "\n") {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		parts := strings.SplitN(raw, "\x1f", 5)
		if len(parts) < 5 {
			continue
		}
		fullHash, shortHash, dateStr, author, subject := parts[0], parts[1], parts[2], parts[3], parts[4]
		mt, _ := time.Parse("2006-01-02", dateStr)
		entries = append(entries, item{
			kind:     itFile,
			machine:  "local",
			path:     repoRoot,
			name:     shortHash,
			label:    fmt.Sprintf("%s  %s  %-10s %s", shortHash, dateStr, author, subject),
			gitHash:  fullHash,
			grepText: subject,
			mtime:    mt,
			hasStat:  false,
		})
	}

	ap := m.activePane()
	if ap.Kind.IsDir() {
		ap.Return = ap.returnState(ap.SelKey)
	}
	ap.clearMarks()
	ap.Kind = ProvGitLog
	ap.Machine = "local"
	ap.Dir = "@gitlog:" + labelSuffix
	ap.Entries = entries
	ap.Err = ""
	ap.Loading = false
	m.rebuildPaneRows(ap, m.listHeight())
	m.setStatus(fmt.Sprintf("Git ログ (%s): %d 件  (Enter: コミット差分表示 / BkSp: 戻る)", labelSuffix, len(entries)), false)
	return m.ensurePreview()
}

func (m *model) openGitCommitViewer(it item) tea.Cmd {
	exe, reason := resolveGitExe(m.appCfg)
	if exe == "" {
		m.setStatus(reason, true)
		return nil
	}
	gctx, cancel := withBoundedCmdTimeout(context.Background(), m.appCfg, 5*time.Second)
	defer cancel()
	out, errOut, err := runGitCommand(gctx, exe, it.path, "show", "--stat", "--patch", it.gitHash)
	if err != nil {
		msg := strings.TrimSpace(errOut)
		if msg == "" {
			msg = err.Error()
		}
		m.setStatus("git show 失敗: "+firstLine(msg), true)
		return nil
	}
	lines := strings.Split(strings.ReplaceAll(out, "\r\n", "\n"), "\n")
	m.tv = loadTextViewerLines("git:"+it.name+" "+it.grepText, "UTF-8", lines)
	m.setMode(ModeTextViewer)
	return nil
}

func previewGitCommit(ctx context.Context, cfg Config, it item) preview {
	app := appFromConfig(cfg)
	exe, reason := resolveGitExe(app)
	if exe == "" {
		return preview{loaded: true, kind: "note", note: reason}
	}
	out, errOut, err := runGitCommand(ctx, exe, it.path, "show", "--stat", "--no-color", it.gitHash)
	if err != nil {
		msg := strings.TrimSpace(errOut)
		if msg == "" {
			msg = err.Error()
		}
		return preview{loaded: true, kind: "error", note: firstLine(msg)}
	}
	lines := strings.Split(strings.ReplaceAll(out, "\r\n", "\n"), "\n")
	if len(lines) > 80 {
		lines = lines[:80]
	}
	plines := make([]pline, len(lines))
	for i, l := range lines {
		plines[i] = pline{text: l}
	}
	return preview{
		loaded: true,
		kind:   "text",
		info:   "commit " + it.gitHash,
		lines:  plines,
		note:   "Enter でパッチ全文をテキストビューアに開く",
	}
}

// --- GitDiff (Shift+Ctrl+G) ---

func (m *model) startGitDiff(ctx CmdContext) tea.Cmd {
	dir, ok := m.activeGitDir()
	if !ok {
		m.setStatus("Git Diff はローカルのファイル一覧でのみ使える", true)
		return nil
	}
	repoRoot, exe, reason := requireLocalGitRepo(m.appCfg, dir)
	if reason != "" {
		m.setStatus(reason, true)
		return nil
	}

	targetPath := repoRoot
	targetLabel := baseName(repoRoot)
	if cur := m.activePane().currentItem(); cur != nil && cur.kind != itUp && cur.path != "" && !cur.remote() && !cur.inZip() {
		targetPath = cur.path
		targetLabel = cur.name
	}

	fromHEAD := ctx.HasParam("HD")
	extTool := ctx.HasParam("XT")
	if extTool {
		if m.cfg.DryRun {
			m.setStatus("[dry-run] 外部 diff ツール起動: git difftool "+targetLabel, false)
			return nil
		}
		args := []string{"-C", filepath.FromSlash(repoRoot), "difftool", "-y"}
		if fromHEAD {
			args = append(args, "HEAD")
		}
		args = append(args, "--", filepath.FromSlash(targetPath))
		cmd := exec.Command(exe, args...)
		detachGUI(cmd)
		if err := cmd.Start(); err != nil {
			m.setStatus("外部 diff 起動失敗: "+err.Error(), true)
			return nil
		}
		m.setStatus("外部 diff ツールを起動した: "+targetLabel, false)
		return nil
	}

	gctx, cancel := withBoundedCmdTimeout(context.Background(), m.appCfg, 5*time.Second)
	defer cancel()
	args := []string{"diff", "--no-color"}
	if fromHEAD {
		args = append(args, "HEAD")
	}
	args = append(args, "--", filepath.FromSlash(targetPath))
	out, errOut, err := runGitCommand(gctx, exe, repoRoot, args...)
	if err != nil {
		msg := strings.TrimSpace(errOut)
		if msg == "" {
			msg = err.Error()
		}
		m.setStatus("git diff 失敗: "+firstLine(msg), true)
		return nil
	}
	modeNote := "作業ツリー"
	if fromHEAD {
		modeNote = "HEAD"
	} else if strings.TrimSpace(out) == "" {
		// ステージ済み差分も確認する
		cached, _, err2 := runGitCommand(gctx, exe, repoRoot, "diff", "--cached", "--no-color", "--", filepath.FromSlash(targetPath))
		if err2 == nil && strings.TrimSpace(cached) != "" {
			out = cached
			modeNote = "staged"
		}
	}
	if strings.TrimSpace(out) == "" {
		m.setStatus(fmt.Sprintf("Git Diff (%s / %s): 差分はありません", targetLabel, modeNote), false)
		return nil
	}
	lines := strings.Split(strings.ReplaceAll(out, "\r\n", "\n"), "\n")
	m.tv = loadTextViewerLines(fmt.Sprintf("diff:%s (%s)", targetLabel, modeNote), "UTF-8", lines)
	m.setMode(ModeTextViewer)
	m.setStatus(fmt.Sprintf("Git Diff (%s / %s): %d 行", targetLabel, modeNote, len(lines)), false)
	return nil
}

// --- GitGrep ---

func (m *model) openGitGrepPrompt() tea.Cmd {
	dir, ok := m.activeGitDir()
	if !ok {
		m.setStatus("Git GREP はローカルのファイル一覧でのみ使える", true)
		return nil
	}
	_, _, reason := requireLocalGitRepo(m.appCfg, dir)
	if reason != "" {
		m.setStatus(reason, true)
		return nil
	}
	return m.openTextInput("Git GREP (git grep)", "検索: ", "キーワード / /regex/", "", inpGitGrep)
}

func (m *model) startGitGrepCmd(query string) tea.Cmd {
	q := strings.TrimSpace(query)
	if q == "" {
		return nil
	}
	dir, ok := m.activeGitDir()
	if !ok {
		m.setStatus("Git GREP はローカルのファイル一覧でのみ使える", true)
		return nil
	}
	repoRoot, exe, reason := requireLocalGitRepo(m.appCfg, dir)
	if reason != "" {
		m.setStatus(reason, true)
		return nil
	}
	plan, err := buildGrepPlan(q)
	if err != nil {
		m.setStatus("Git GREP 条件エラー: "+err.Error(), true)
		return nil
	}

	ap := m.activePane()
	if ap.Kind.IsDir() {
		ap.Return = ap.returnState(ap.SelKey)
	}
	paneID := ap.ID
	maxRes := 2000
	if m.appCfg != nil && m.appCfg.General.FindMaxResults > 0 {
		maxRes = m.appCfg.General.FindMaxResults
	}

	m.setStatus("Git GREP 検索中: "+q, false)
	appCfg := m.appCfg
	m.tasks.Submit("gitgrep", "GitGREP: "+q, repoRoot, "", false, func(ctx context.Context, upd func(func(*TaskProgress)), _ func(ConflictPrompt) ConflictChoice) (string, any, error) {
		gctx, cancel := withCmdTimeout(ctx, appCfg)
		defer cancel()
		args := []string{"grep", "-n", "--column", "-I"}
		if !plan.HasUpper {
			args = append(args, "-i")
		}
		tok := strings.Fields(plan.Raw)[0]
		if strings.HasPrefix(tok, "/") && strings.HasSuffix(tok, "/") && len(tok) > 2 {
			args = append(args, "-E", "-e", tok[1:len(tok)-1])
		} else if !strings.Contains(tok, "|") && len(strings.Fields(plan.Raw)) == 1 {
			args = append(args, "-F", "-e", tok)
		} else {
			args = append(args, "-E", "-e", strings.ReplaceAll(tok, "|", "|"))
		}
		out, errOut, runErr := runGitCommand(gctx, exe, repoRoot, args...)
		if gctx.Err() != nil {
			return "", nil, gctx.Err()
		}
		if runErr != nil {
			var exitErr *exec.ExitError
			if !(errors.As(runErr, &exitErr) && exitErr.ExitCode() == 1 && strings.TrimSpace(errOut) == "") {
				msg := strings.TrimSpace(errOut)
				if msg == "" {
					msg = runErr.Error()
				}
				return "", nil, errors.New(firstLine(msg))
			}
		}
		matcher := defaultMigemo.compileMatcher(plan.Raw, false)
		rootClean := strings.TrimRight(filepath.ToSlash(repoRoot), "/")
		var items []item
		trunc := false
		for _, line := range strings.Split(strings.ReplaceAll(out, "\r\n", "\n"), "\n") {
			if line == "" {
				continue
			}
			it, ok := parseGrepLine(rootClean+"/"+line, true, rootClean)
			if !ok {
				continue
			}
			if plan.NeedGo && !matcher(it.grepText) {
				continue
			}
			items = append(items, it)
			if len(items) >= maxRes {
				trunc = true
				break
			}
		}
		return fmt.Sprintf("Git GREP [%s]: %d 件", q, len(items)), grepResult{
			PaneID:    paneID,
			Query:     q,
			SearchDir: repoRoot,
			Machine:   "local",
			Items:     items,
			Truncated: trunc,
			Label:     "@grep:git:" + q,
		}, nil
	})
	return nil
}

// --- SelGitChanged ---

func (m *model) selGitChangedCmd() tea.Cmd {
	ap := m.activePane()
	if ap.Kind != ProvLocal {
		m.setStatus("SelGitChanged はローカルのファイル一覧でのみ使える", true)
		return nil
	}
	repoRoot, exe, reason := requireLocalGitRepo(m.appCfg, ap.Dir)
	if reason != "" {
		m.setStatus(reason, true)
		return nil
	}
	st := readGitPaneStatus(m.appCfg, ap.Dir)
	_ = exe
	_ = repoRoot
	ap.GitRoot = st.Root
	ap.GitBranch = st.Branch
	ap.GitSummary = st.Summary
	ap.GitFiles = st.Files

	cnt := 0
	for _, r := range ap.Rows {
		if r.header || r.it.kind == itUp {
			continue
		}
		if lookupGitStatus(st.Files, r.it.path) != "" {
			ap.Marked[r.it.key()] = true
			cnt++
		}
	}
	if cnt == 0 {
		m.setStatus("Git の変更ファイルはこの一覧にありません", false)
		return nil
	}
	m.setStatus(fmt.Sprintf("Git 変更項目 %d 件を選択した", cnt), false)
	return nil
}

// --- RepositoryList ---

type gitRepoChoice struct {
	Root   string
	Branch string
}

func (m *model) openRepositoryListCmd() tea.Cmd {
	var candidates []string
	t := m.activeTab()
	for i := range t.Panes {
		if t.Panes[i].Kind == ProvLocal && t.Panes[i].Dir != "" {
			candidates = append(candidates, t.Panes[i].Dir)
		}
	}
	if cwd, err := os.Getwd(); err == nil {
		candidates = append(candidates, cwd)
	}
	if m.cfg.Root != "" {
		candidates = append(candidates, m.cfg.Root)
	}
	if m.appCfg != nil {
		for _, r := range m.appCfg.RegDirs {
			if r.Path != "" && !isRemoteRegDirPath(r.Path) {
				candidates = append(candidates, r.Path)
			}
		}
	}
	for _, d := range m.dirHistory {
		if (d.Machine == "" || d.Machine == "local") && d.Dir != "" {
			candidates = append(candidates, d.Dir)
		}
	}

	seen := map[string]bool{}
	var items []choiceItem
	exe, _ := resolveGitExe(m.appCfg)
	for _, c := range candidates {
		root, ok := findGitRepoRoot(c)
		if !ok {
			continue
		}
		key := root
		if runtime.GOOS == "windows" {
			key = strings.ToLower(root)
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		branch := ""
		if exe != "" {
			gctx, cancel := context.WithTimeout(context.Background(), 600*time.Millisecond)
			out, _, err := runGitCommand(gctx, exe, root, "rev-parse", "--abbrev-ref", "HEAD")
			cancel()
			if err == nil {
				branch = strings.TrimSpace(out)
			}
		}
		tag := "Git"
		if branch != "" {
			tag = branch
		}
		items = append(items, choiceItem{
			Label:   baseName(root),
			Sub:     root,
			Tag:     tag,
			Payload: root,
		})
	}
	if len(items) == 0 {
		m.setStatus("履歴・登録・開いている場所から Git リポジトリが見つかりません", true)
		return nil
	}
	m.ov = overlayState{
		kind:     ovRepoList,
		listKind: "repolist",
		title:    fmt.Sprintf("Git リポジトリ一覧 (%d件)  [Enter:開く /:絞込 Esc:閉じる]", len(items)),
		input:    newOverlayInput("絞込: ", "リポジトリ名・パス", ""),
		allItems: items,
		items:    items,
	}
	return nil
}

// --- OpenGitURL ---

// gitRemoteToHTTPS は SSH / git:// / HTTPS のリモート URL をブラウザで開ける HTTPS URL へ変換する。
func gitRemoteToHTTPS(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", errors.New("リモート URL が空です")
	}
	// git@github.com:user/repo.git
	if !strings.Contains(s, "://") && strings.Contains(s, ":") {
		if at := strings.IndexByte(s, '@'); at >= 0 {
			rest := s[at+1:]
			if colon := strings.IndexByte(rest, ':'); colon > 0 {
				host := rest[:colon]
				repoPath := strings.TrimPrefix(strings.TrimSuffix(rest[colon+1:], ".git"), "/")
				return "https://" + host + "/" + repoPath, nil
			}
		}
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("リモート URL を解釈できません: %s", raw)
	}
	switch u.Scheme {
	case "http", "https":
		u.User = nil
		u.Path = strings.TrimSuffix(u.Path, ".git")
		return u.String(), nil
	case "ssh", "git":
		u.Scheme = "https"
		u.User = nil
		u.Path = strings.TrimSuffix(u.Path, ".git")
		return u.String(), nil
	default:
		return "", fmt.Errorf("未対応の URL スキームです (%s): %s", u.Scheme, raw)
	}
}

func openURLInBrowser(rawURL string) (string, error) {
	switch runtime.GOOS {
	case "windows":
		cmd := exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", rawURL)
		detachGUI(cmd)
		return "rundll32.exe url.dll,FileProtocolHandler " + rawURL, cmd.Start()
	case "darwin":
		cmd := exec.Command("open", rawURL)
		detachGUI(cmd)
		return "open " + rawURL, cmd.Start()
	default:
		return openLocal(rawURL, false, false)
	}
}

func (m *model) openGitURLCmd() tea.Cmd {
	dir, ok := m.activeGitDir()
	if !ok {
		m.setStatus("OpenGitURL はローカルのファイル一覧でのみ使える", true)
		return nil
	}
	repoRoot, exe, reason := requireLocalGitRepo(m.appCfg, dir)
	if reason != "" {
		m.setStatus(reason, true)
		return nil
	}
	gctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, _, err := runGitCommand(gctx, exe, repoRoot, "remote", "get-url", "origin")
	if err != nil || strings.TrimSpace(out) == "" {
		remotes, _, rerr := runGitCommand(gctx, exe, repoRoot, "remote")
		if rerr != nil {
			m.setStatus("Git リモートが設定されていません", true)
			return nil
		}
		firstRemote := strings.TrimSpace(strings.Split(strings.ReplaceAll(remotes, "\r\n", "\n"), "\n")[0])
		if firstRemote == "" {
			m.setStatus("Git リモートが設定されていません", true)
			return nil
		}
		out, _, err = runGitCommand(gctx, exe, repoRoot, "remote", "get-url", firstRemote)
		if err != nil {
			m.setStatus("Git リモート URL を取得できません", true)
			return nil
		}
	}
	webURL, err := gitRemoteToHTTPS(out)
	if err != nil {
		m.setStatus(err.Error(), true)
		return nil
	}
	if m.cfg.DryRun {
		m.setStatus("[dry-run] リモートリポジトリ URL を開く: "+webURL, false)
		return nil
	}
	if _, err := openURLInBrowser(webURL); err != nil {
		m.setStatus("ブラウザ起動失敗: "+err.Error(), true)
		return nil
	}
	m.addOpLog("OpenGitURL: " + webURL)
	m.setStatus("Git URL を開いた: "+webURL, false)
	return nil
}
