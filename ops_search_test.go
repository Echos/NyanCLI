package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

func execSearchCmd(t *testing.T, m *model, raw string) {
	t.Helper()
	pipe, err := parseCmdPipeline(raw)
	if err != nil {
		t.Fatalf("parseCmdPipeline(%q): %v", raw, err)
	}
	if cmd := m.runPipeline(pipe, 1, false, raw, false); cmd != nil {
		if msg := cmd(); msg != nil {
			_, _ = m.Update(msg)
		}
	}
}

func initTestModel(t *testing.T, leftDir, rightDir string, dryRun bool) *model {
	t.Helper()
	m, _ := testModel(t)
	m.cfg.DryRun = dryRun
	m.w = 140
	m.h = 40
	openTestDirSync(t, m, m.activePane(), leftDir)
	openTestDirSync(t, m, m.oppositePane(), rightDir)
	return m
}

func runGitSetup(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Tester",
		"GIT_AUTHOR_EMAIL=tester@example.com",
		"GIT_COMMITTER_NAME=Tester",
		"GIT_COMMITTER_EMAIL=tester@example.com",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, out)
	}
	return string(out)
}

func waitTaskQueueDrain(t *testing.T, m *model) {
	t.Helper()
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	for {
		select {
		case msg := <-m.tasks.events:
			switch ev := msg.(type) {
			case taskProgressMsg:
				_, _ = m.Update(ev)
			case taskFinishedMsg:
				_, _ = m.Update(ev)
				return
			}
		case <-timer.C:
			t.Fatal("timed out waiting for background task completion")
		}
	}
}

// --- 1. GREP (rg / @grep / V ビューアジャンプ / 道具無し時の理由表示) ---

func TestGrepMissingToolRefusesWithReason(t *testing.T) {
	oldHook := grepToolHookForTest
	grepToolHookForTest = func(*AppConfig) (string, bool, string) {
		return "", false, "GREP には ripgrep (rg) が必要です (PATH に rg が見つかりません。[external].grep_exe でも指定可)"
	}
	defer func() { grepToolHookForTest = oldHook }()

	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "sample.txt"), []byte("hello world\n"), 0644)

	exe, _, reason := resolveGrepTool(defaultAppConfig())
	if exe != "" || !strings.Contains(reason, "rg") {
		t.Fatalf("expected missing rg reason, got exe=%q reason=%q", exe, reason)
	}

	m := initTestModel(t, dir, dir, false)
	execSearchCmd(t, m, "Grep")
	if !strings.Contains(m.status, "rg") || !m.statusErr {
		t.Fatalf("expected clear missing-rg error in status, got status=%q err=%v", m.status, m.statusErr)
	}
	if m.ov.kind != ovNone {
		t.Fatalf("did not expect grep prompt overlay when rg is missing, got ov=%v", m.ov.kind)
	}

	_, _, err := runGrepLocal(context.Background(), m.appCfg, dir, "hello", 100)
	if err == nil || !strings.Contains(err.Error(), "rg") {
		t.Fatalf("expected runGrepLocal refusal mentioning rg, got %v", err)
	}
}

func TestGrepQueryValidation(t *testing.T) {
	if _, err := buildGrepPlan("/unclosed[/"); err == nil {
		t.Fatalf("expected invalid regex error")
	}
	if _, err := buildGrepPlan("   "); err == nil {
		t.Fatalf("expected empty query error")
	}
	plan, err := buildGrepPlan("alpha|beta Gamma")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !plan.HasUpper || !plan.NeedGo {
		t.Fatalf("expected HasUpper=true NeedGo=true, got %+v", plan)
	}
}

func TestGrepRipgrepIntegrationAndJumpToViewer(t *testing.T) {
	rgPath, err := exec.LookPath("rg")
	if err != nil {
		t.Skip("PATH に rg が無いためスキップ")
	}
	t.Logf("using rg at %s", rgPath)

	dir := t.TempDir()
	content := strings.Join([]string{
		"line 1: intro",
		"line 2: alpha only",
		"line 3: alpha beta matched line",
		"line 4: BETA uppercase only",
		"line 5: gamma OR branch",
	}, "\n")
	targetFile := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(targetFile, []byte(content+"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	subDir := filepath.Join(dir, "sub")
	_ = os.MkdirAll(subDir, 0755)
	_ = os.WriteFile(filepath.Join(subDir, "other.go"), []byte("package sub\n// alpha beta\n"), 0644)

	m := initTestModel(t, dir, dir, false)

	// AND 検索: "alpha beta" -> notes.txt L3 と other.go L2 のみ
	execSearchCmd(t, m, "Grep alpha beta")
	waitTaskQueueDrain(t, m)

	ap := m.activePane()
	if ap.Kind != ProvGrep {
		t.Fatalf("expected ProvGrep pane, got %v (status=%s)", ap.Kind, m.status)
	}
	if len(ap.Entries) != 2 {
		t.Fatalf("expected 2 AND matches, got %d: %+v", len(ap.Entries), ap.Entries)
	}

	// @grep から notes.txt のヒット行を探して Enter で TextViewer の該当行へジャンプする
	notesRow := -1
	for i, r := range ap.Rows {
		if !r.header && r.it.name == "notes.txt" && r.it.grepLine > 0 {
			notesRow = i
			break
		}
	}
	if notesRow < 0 {
		t.Fatalf("expected notes.txt grep hit in rows, got %+v", ap.Entries)
	}
	ap.setSel(notesRow, m.listHeight())
	chosen := ap.currentItem()
	if chosen == nil || chosen.grepLine <= 0 {
		t.Fatalf("expected valid grep hit item at row %d, got %+v", notesRow, chosen)
	}
	expectedLine := chosen.grepLine
	_ = m.openStandard(*chosen)
	if m.mode != ModeTextViewer {
		t.Fatalf("expected ModeTextViewer, got %v", m.mode)
	}
	if m.tv.Scroll != expectedLine-1 {
		t.Fatalf("expected viewer scroll=%d (line %d), got %d", expectedLine-1, expectedLine, m.tv.Scroll)
	}

	// TextViewer モード内の Alt+G (Grep /BETA/) で該当行へ移る
	execSearchCmd(t, m, "Grep /BETA/")
	if len(m.tv.MatchLines) == 0 {
		t.Fatalf("expected regex /BETA/ match inside TextViewer")
	}
	if m.tv.Lines[m.tv.Scroll] != "line 4: BETA uppercase only" {
		t.Fatalf("expected jump to line 4 in TextViewer, got %q", m.tv.Lines[m.tv.Scroll])
	}
	execSearchCmd(t, m, "Close")
	if m.mode != ModeFiler {
		t.Fatalf("expected back in ModeFiler, got %v", m.mode)
	}

	// BkSp (ToParent) で元フォルダに戻る
	execSearchCmd(t, m, "ToParent")
	if m.activePane().Kind != ProvLocal {
		t.Fatalf("expected return to ProvLocal on ToParent, got %v", m.activePane().Kind)
	}

	// OR 検索
	itemsOR, _, err := runGrepLocal(context.Background(), m.appCfg, dir, "gamma|other", 100)
	if err != nil || len(itemsOR) == 0 {
		t.Fatalf("expected OR grep hits, got len=%d err=%v", len(itemsOR), err)
	}
}

func TestGrepCancelableAndMaxResultsCap(t *testing.T) {
	if _, err := exec.LookPath("rg"); err != nil {
		t.Skip("PATH に rg が無いためスキップ")
	}
	dir := t.TempDir()
	var lines []string
	for i := 0; i < 300; i++ {
		lines = append(lines, "needle repeating match row")
	}
	_ = os.WriteFile(filepath.Join(dir, "many.txt"), []byte(strings.Join(lines, "\n")+"\n"), 0644)

	// 件数上限で確実に打ち切る
	items, trunc, err := runGrepLocal(context.Background(), defaultAppConfig(), dir, "needle", 25)
	if err != nil {
		t.Fatalf("runGrepLocal failed: %v", err)
	}
	if !trunc || len(items) != 25 {
		t.Fatalf("expected truncated=true len=25, got trunc=%v len=%d", trunc, len(items))
	}

	// 事前キャンセル時は即終了
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _, cerr := runGrepLocal(ctx, defaultAppConfig(), dir, "needle", 100)
	if cerr == nil {
		t.Fatalf("expected context canceled error")
	}
}

// --- 2. Git (リポジトリ外では git を一切呼ばないこと + リポジトリ内のコマンド一式) ---

func TestGitNeverInvokesOutsideRepoAndHandlesMissingExe(t *testing.T) {
	clearGitRootCache()
	nonGitDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(nonGitDir, "plain.txt"), []byte("hello"), 0644)

	gitExecCounter.Store(0)
	if root, ok := findGitRepoRoot(nonGitDir); ok || root != "" {
		t.Skip("作業 TempDir の親階層に既存の .git があるためスキップ")
	}

	// 非 Git フォルダをパンして表示しても git は 0 回
	st := readGitPaneStatus(defaultAppConfig(), nonGitDir)
	if st.Root != "" || st.Branch != "" {
		t.Fatalf("expected empty gitPaneStatus outside repo, got %+v", st)
	}
	b, s := readGitBrief(nonGitDir)
	if b != "" || s != "" {
		t.Fatalf("expected empty readGitBrief outside repo, got %q %q", b, s)
	}

	m := initTestModel(t, nonGitDir, nonGitDir, true)
	for _, cmd := range []string{"GitViewer", "GitDiff", "GitGrep", "SelGitChanged", "OpenGitURL"} {
		execSearchCmd(t, m, cmd)
		if !m.statusErr {
			t.Fatalf("expected non-repo error for %s, got status=%q", cmd, m.status)
		}
	}
	if n := gitExecCounter.Load(); n != 0 {
		t.Fatalf("expected 0 git executions outside repo, got %d", n)
	}

	// [external].git_exe / PATH に git が無い場合の振る舞い (.git があっても落ちない・理由を出す)
	fakeRepo := t.TempDir()
	_ = os.MkdirAll(filepath.Join(fakeRepo, ".git"), 0755)
	oldGitHook := gitToolHookForTest
	gitToolHookForTest = func(*AppConfig) (string, string) {
		return "", "Git 機能には git コマンドが必要です (テスト: 無効)"
	}
	defer func() { gitToolHookForTest = oldGitHook }()

	clearGitRootCache()
	noGitSt := readGitPaneStatus(defaultAppConfig(), fakeRepo)
	if noGitSt.Root == "" {
		t.Fatalf("expected Root detected by .git dir even without git binary")
	}
	if noGitSt.Branch != "" || gitExecCounter.Load() != 0 {
		t.Fatalf("expected no git execution when git exe is unavailable, branch=%q count=%d", noGitSt.Branch, gitExecCounter.Load())
	}
	mFake := initTestModel(t, fakeRepo, fakeRepo, true)
	execSearchCmd(t, mFake, "GitViewer")
	if !strings.Contains(mFake.status, "git コマンド") {
		t.Fatalf("expected clear missing-git reason in status, got %q", mFake.status)
	}
}

func TestGitRemoteToHTTPS(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"git@github.com:example/hello-world.git", "https://github.com/example/hello-world"},
		{"ssh://git@gitlab.com/team/proj.git", "https://gitlab.com/team/proj"},
		{"https://token@github.com/org/repo.git", "https://github.com/org/repo"},
		{"https://github.com/org/repo", "https://github.com/org/repo"},
	}
	for _, tc := range cases {
		got, err := gitRemoteToHTTPS(tc.in)
		if err != nil {
			t.Fatalf("gitRemoteToHTTPS(%q) failed: %v", tc.in, err)
		}
		if got != tc.want {
			t.Fatalf("gitRemoteToHTTPS(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestGitCommandsIntegration(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("PATH に git が無いためスキップ")
	}
	clearGitRootCache()

	repo := t.TempDir()
	t.Cleanup(func() {
		// Windows では .git/objects 配下が読み取り専用になるため TempDir 削除前に権限を戻す
		_ = filepath.WalkDir(repo, func(p string, d os.DirEntry, err error) error {
			if err == nil {
				_ = os.Chmod(p, 0700)
			}
			return nil
		})
	})
	runGitSetup(t, repo, "init")
	_ = os.WriteFile(filepath.Join(repo, "a.txt"), []byte("one\ntwo\n"), 0644)
	_ = os.WriteFile(filepath.Join(repo, "clean.txt"), []byte("unchanged\n"), 0644)
	runGitSetup(t, repo, "add", "a.txt", "clean.txt")
	runGitSetup(t, repo, "commit", "-m", "initial commit")
	runGitSetup(t, repo, "remote", "add", "origin", "git@github.com:example/nyancli-test.git")

	// 変更と未追跡ファイルを作る
	_ = os.WriteFile(filepath.Join(repo, "a.txt"), []byte("one\nmodified two\n"), 0644)
	_ = os.WriteFile(filepath.Join(repo, "untracked.txt"), []byte("new file\n"), 0644)

	m := initTestModel(t, repo, repo, true)
	ap := m.activePane()
	if ap.GitBranch == "" || ap.GitSummary != "~2" {
		t.Fatalf("expected git branch and ~2 summary, got branch=%q summary=%q", ap.GitBranch, ap.GitSummary)
	}

	// SelGitChanged は変更された a.txt と untracked.txt のみ選択し clean.txt は選ばない
	execSearchCmd(t, m, "SelGitChanged")
	var markedNames []string
	for _, r := range ap.Rows {
		if !r.header && ap.Marked[r.it.key()] {
			markedNames = append(markedNames, r.it.name)
		}
	}
	if len(markedNames) != 2 {
		t.Fatalf("expected 2 changed items marked, got %v (status=%s)", markedNames, m.status)
	}

	// GitDiff (作業ツリー差分) をテキストビューアへ開く
	for i, r := range ap.Rows {
		if !r.header && r.it.name == "a.txt" {
			ap.setSel(i, m.listHeight())
			break
		}
	}
	execSearchCmd(t, m, "GitDiff")
	if m.mode != ModeTextViewer || !strings.Contains(strings.Join(m.tv.Lines, "\n"), "modified two") {
		t.Fatalf("expected GitDiff viewer showing modified line, mode=%v status=%s", m.mode, m.status)
	}
	execSearchCmd(t, m, "Close")

	// GitViewer (Ctrl+G) でコミット履歴 @gitlog を開き、Enter で commit diff を開く
	execSearchCmd(t, m, "GitViewer_N30")
	if ap.Kind != ProvGitLog || len(ap.Entries) == 0 {
		t.Fatalf("expected ProvGitLog entries, got kind=%v len=%d status=%s", ap.Kind, len(ap.Entries), m.status)
	}
	ap.setSel(1, m.listHeight())
	if cur := ap.currentItem(); cur != nil {
		_ = m.openStandard(*cur)
		if m.mode != ModeTextViewer || !strings.Contains(strings.Join(m.tv.Lines, "\n"), "initial commit") {
			t.Fatalf("expected commit show in TextViewer, mode=%v", m.mode)
		}
		execSearchCmd(t, m, "Close")
	}
	execSearchCmd(t, m, "ToParent")

	// GitGrep -> @grep:git:
	execSearchCmd(t, m, "GitGrep unchanged")
	waitTaskQueueDrain(t, m)
	if ap.Kind != ProvGrep || len(ap.Entries) != 1 || ap.Entries[0].name != "clean.txt" {
		t.Fatalf("expected GitGrep hit in clean.txt, got kind=%v entries=%+v", ap.Kind, ap.Entries)
	}
	execSearchCmd(t, m, "ToParent")

	// RepositoryList & OpenGitURL (dry-run)
	execSearchCmd(t, m, "RepositoryList")
	if m.ov.kind != ovRepoList || len(m.ov.items) == 0 {
		t.Fatalf("expected ovRepoList populated, got kind=%v len=%d", m.ov.kind, len(m.ov.items))
	}
	m.ov = overlayState{}

	execSearchCmd(t, m, "OpenGitURL")
	if !strings.Contains(m.status, "https://github.com/example/nyancli-test") {
		t.Fatalf("expected dry-run HTTPS URL in status, got %q", m.status)
	}
}

// --- 3. 重複ファイル / 行数カウント / 拡張子一覧 ---

func TestDuplicateFilesSizePruneAndHash(t *testing.T) {
	dirL := t.TempDir()
	dirR := t.TempDir()

	// 同サイズ別中身 (8バイト)・同サイズ同中身 (9バイト)・一意サイズ (15バイト)
	_ = os.WriteFile(filepath.Join(dirL, "u1.txt"), []byte("unique size 123"), 0644)
	_ = os.WriteFile(filepath.Join(dirL, "sameA.bin"), []byte("12345678"), 0644)
	_ = os.WriteFile(filepath.Join(dirL, "diffB.bin"), []byte("abcdefgh"), 0644)
	_ = os.WriteFile(filepath.Join(dirL, "dup1.txt"), []byte("duplicate"), 0644)
	_ = os.WriteFile(filepath.Join(dirR, "dup2.txt"), []byte("duplicate"), 0644)
	_ = os.WriteFile(filepath.Join(dirL, "empty1.txt"), nil, 0644)
	_ = os.WriteFile(filepath.Join(dirL, "empty2.txt"), nil, 0644)

	if runtime.GOOS != "windows" {
		_ = os.Symlink(filepath.Join(dirL, "u1.txt"), filepath.Join(dirL, "sym_u1.txt"))
	}

	items, groups, scanned, hashed, err := findDuplicateFiles(context.Background(), []string{dirL, dirR}, 100)
	if err != nil {
		t.Fatalf("findDuplicateFiles failed: %v", err)
	}
	if groups != 1 || len(items) != 2 {
		t.Fatalf("expected 1 duplicate group (2 items), got groups=%d items=%d", groups, len(items))
	}
	if scanned != 7 || hashed != 4 {
		t.Fatalf("expected scanned=7 hashed=4 (unique & empty excluded from hash), got scanned=%d hashed=%d", scanned, hashed)
	}

	// _LR で左右ペイン横断実行 -> @dupl 仮想リスト
	m := initTestModel(t, dirL, dirR, false)
	execSearchCmd(t, m, "FindDuplDlg_LR")
	waitTaskQueueDrain(t, m)
	ap := m.activePane()
	if ap.Kind != ProvDupl || len(ap.Entries) != 2 {
		t.Fatalf("expected ProvDupl with 2 items, got kind=%v len=%d", ap.Kind, len(ap.Entries))
	}
}

func TestCountLinesAndFileExtList(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "a.go"), []byte("package p\n\nfunc f() {}\n"), 0644)
	_ = os.WriteFile(filepath.Join(dir, "b.md"), []byte("# title\nbody"), 0644)
	_ = os.WriteFile(filepath.Join(dir, "img.bin"), []byte{0x89, 0x50, 0x00, 0x0a}, 0644)
	sub := filepath.Join(dir, "sub")
	_ = os.MkdirAll(sub, 0755)
	_ = os.WriteFile(filepath.Join(sub, "c.go"), []byte("package sub\n"), 0644)

	m := initTestModel(t, dir, dir, false)

	// CountLines_LS で TextViewer を開く
	execSearchCmd(t, m, "SelAllItem")
	execSearchCmd(t, m, "CountLines_LS")
	waitTaskQueueDrain(t, m)
	if m.mode != ModeTextViewer {
		t.Fatalf("expected CountLines_LS to open TextViewer, mode=%v status=%s", m.mode, m.status)
	}
	joined := strings.Join(m.tv.Lines, "\n")
	if !strings.Contains(joined, "総行数: 6 行") {
		t.Fatalf("expected 6 total lines in CountLines report, got:\n%s", joined)
	}
	execSearchCmd(t, m, "Close")

	// CountLines_lines.txt でファイル出力
	execSearchCmd(t, m, "CountLines_lines.txt")
	waitTaskQueueDrain(t, m)
	outBytes, err := os.ReadFile(filepath.Join(dir, "lines.txt"))
	if err != nil || !strings.Contains(string(outBytes), "バイナリ除外: 1") {
		t.Fatalf("expected saved lines.txt report with binary skipped=1, err=%v content=%q", err, string(outBytes))
	}

	// FileExtList と Enter によるパスマスク適用
	execSearchCmd(t, m, "FileExtList")
	if m.ov.kind != ovExtList || len(m.ov.items) < 2 {
		t.Fatalf("expected ovExtList overlay, got kind=%v items=%d status=%s", m.ov.kind, len(m.ov.items), m.status)
	}
	_, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.ov.kind != ovNone || m.activePane().PathMask == "" {
		t.Fatalf("expected FileExtList Enter to apply PathMask, mask=%q", m.activePane().PathMask)
	}
}
