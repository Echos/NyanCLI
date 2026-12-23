package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

func useAsyncHistory(t *testing.T) {
	historySyncWrites = false
	t.Cleanup(func() { historySyncWrites = true })
}

// histEnv はこの PC のフォルダ (a, b, c) と、設定と記録のフォルダ (root) を作る
func histEnv(t *testing.T) (root string, dirs []string) {
	t.Helper()
	root = filepath.ToSlash(t.TempDir())
	base := t.TempDir()
	for _, n := range []string{"a", "b", "c"} {
		d := filepath.Join(base, n)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		dirs = append(dirs, filepath.ToSlash(d))
	}
	return root, dirs
}

func histModel(t *testing.T, root string, dirs []string, mod func(*Config)) *model {
	t.Helper()
	cfg := Config{Root: root, App: defaultAppConfig(), StartLeft: dirs[0], StartRight: dirs[1]}
	if mod != nil {
		mod(&cfg)
	}
	m := newModel(cfg)
	t.Cleanup(m.flushHistory) // 裏の書き手が書き終えてから一時フォルダを消す
	return m
}

func readHistDoc(t *testing.T, path string) filerHistoryDoc {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("履歴のファイルが無い: %v", err)
	}
	var d filerHistoryDoc
	if err := json.Unmarshal(b, &d); err != nil {
		t.Fatalf("履歴のファイルが壊れている: %v", err)
	}
	return d
}

func hasDir(list []DirHistRecord, dir string) bool {
	for _, h := range list {
		if sameKey(h.Dir, dir) {
			return true
		}
	}
	return false
}

func TestHistoryPersistsAcrossRestart(t *testing.T) {
	useAsyncHistory(t)
	root, dirs := histEnv(t)
	m := histModel(t, root, dirs, nil)
	m.openPaneLocation(m.activePane(), ProvLocal, "local", dirs[2], "first")
	m.pushDirCmd(false)
	// :コマンド
	m.openCommandLine()
	m.ov.input.SetValue("SortDlg")
	m.handleCommandKey(tea.KeyMsg{Type: tea.KeyEnter}, "enter")
	// 検索の入力 (マスク選択)
	m.openMaskOverlay(false)
	m.ov.input.SetValue("*.go;*.md")
	m.handleMaskKey(tea.KeyMsg{Type: tea.KeyEnter}, "enter")
	// 閲覧の履歴とビューアの位置
	f := dirs[2] + "/memo.txt"
	_ = os.WriteFile(filepath.FromSlash(f), []byte("x"), 0o644)
	m.recordViewHistory(item{kind: itFile, machine: "local", path: f, name: "memo.txt"})
	m.recordViewLine("local:"+f, 42)
	// リモートのフォルダ (繋がった後に記録される)
	m.updateHistory(func(d *filerHistoryDoc) {
		d.Dirs = pushDirHist(d.Dirs, DirHistRecord{Kind: ProvRemote, Machine: "srv", Dir: "/home/u/work"}, m.historyMax())
	})

	m.flushHistory() // 終了時と同じく書き終える
	path := filepath.Join(filepath.FromSlash(root), "state", "history.json")
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("state/history.json に保存されない: %v", err)
	}

	// 起動し直す
	m2 := histModel(t, root, dirs, nil)
	if !hasDir(m2.dirHistory, dirs[2]) {
		t.Errorf("フォルダの履歴が残らない: %+v", m2.dirHistory)
	}
	remote := false
	for _, h := range m2.dirHistory {
		remote = remote || (h.Kind == ProvRemote && h.Machine == "srv" && h.Dir == "/home/u/work")
	}
	if !remote {
		t.Errorf("リモートのフォルダの履歴が残らない")
	}
	if len(m2.dirStack) != 1 || !sameKey(m2.dirStack[0].Dir, dirs[2]) {
		t.Errorf("ディレクトリのスタックが残らない: %+v", m2.dirStack)
	}
	if len(m2.cmdHistory) == 0 || m2.cmdHistory[len(m2.cmdHistory)-1] != "SortDlg" {
		t.Errorf(":コマンドの履歴が残らない: %v", m2.cmdHistory)
	}
	if len(m2.viewHistory) == 0 || m2.viewHistory[0].Path != f {
		t.Errorf("閲覧の履歴が残らない: %+v", m2.viewHistory)
	}
	if m2.viewLines["local:"+f] != 42 {
		t.Errorf("ビューアの位置が残らない: %v", m2.viewLines)
	}
	// 左の画面の戻る: 前回いた c に戻れる
	lp := &m2.tabs[0].Panes[0]
	if lp.HistIdx < 1 || !hasDir([]DirHistRecord{{Dir: lp.Hist[lp.HistIdx-1].Dir}}, dirs[2]) {
		t.Errorf("左の画面の戻る/進むが残らない: idx=%d %+v", lp.HistIdx, lp.Hist)
	}
	// 検索の入力欄で ↑ を押すと前の語が出る
	m2.openMaskOverlay(false)
	m2.handleMaskKey(tea.KeyMsg{Type: tea.KeyUp}, "up")
	if got := m2.ov.input.Value(); got != "*.go;*.md" {
		t.Errorf("入力の履歴を ↑ で呼べない: %q", got)
	}
	m2.handleMaskKey(tea.KeyMsg{Type: tea.KeyDown}, "down")
	if got := m2.ov.input.Value(); got != "" {
		t.Errorf("↓ で入力中の文字に戻らない: %q", got)
	}
}

func TestHistoryMaxTrimsOldest(t *testing.T) {
	useAsyncHistory(t)
	root, dirs := histEnv(t)
	m := histModel(t, root, dirs, nil)
	m.appCfg.General.HistoryMax = 10
	for i := 0; i < 25; i++ {
		d := fmt.Sprintf("C:/no/such/dir%02d", i)
		m.updateHistory(func(doc *filerHistoryDoc) {
			doc.Dirs = pushDirHist(doc.Dirs, DirHistRecord{Kind: ProvLocal, Machine: "local", Dir: d}, m.historyMax())
			doc.Commands = pushInputHist(doc.Commands, d, m.historyMax())
		})
	}
	if len(m.dirHistory) != 10 || m.dirHistory[9].Dir != "C:/no/such/dir24" || m.dirHistory[0].Dir != "C:/no/such/dir15" {
		t.Fatalf("古いものから捨てない: %d件 %+v", len(m.dirHistory), m.dirHistory)
	}
	m.flushHistory()
	doc := readHistDoc(t, m.histPath)
	if len(doc.Dirs) != 10 || len(doc.Commands) != 10 {
		t.Fatalf("ファイルが上限で切られない: dirs=%d commands=%d", len(doc.Dirs), len(doc.Commands))
	}
	if paneHistMax != 10 {
		t.Fatalf("戻る/進むの上限に写らない: %d", paneHistMax)
	}
	paneHistMax = defaultHistoryMax
	if defaultAppConfig().General.HistoryMax != 1000 {
		t.Fatalf("既定が 1000 でない")
	}
}

// 2 つのファイラーが同じファイルに書いても、互いの履歴を消さない
func TestHistoryTwoFilersKeepEachOther(t *testing.T) {
	useAsyncHistory(t)
	root, dirs := histEnv(t)
	m1 := histModel(t, root, dirs, nil)
	m2 := histModel(t, root, dirs, nil)
	m1.openPaneLocation(m1.activePane(), ProvLocal, "local", dirs[2], "first")
	m2.updateHistory(func(d *filerHistoryDoc) {
		d.Dirs = pushDirHist(d.Dirs, DirHistRecord{Kind: ProvLocal, Machine: "local", Dir: "C:/other"}, m2.historyMax())
	})
	m1.flushHistory()
	m2.flushHistory()
	doc := readHistDoc(t, m1.histPath)
	if !hasDir(doc.Dirs, dirs[2]) || !hasDir(doc.Dirs, "C:/other") {
		t.Fatalf("もう 1 つのファイラーの履歴が消えた: %+v", doc.Dirs)
	}
	// 履歴の一覧を開くと、もう 1 つのファイラーの履歴も出る
	m2.openDirHistOverlay()
	if !hasDir(m2.dirHistory, dirs[2]) {
		t.Fatalf("一覧を開いたときに、もう 1 つのファイラーの履歴を取り込まない")
	}

	// 同時にたくさん書いても壊れず、すべて残る
	var wg sync.WaitGroup
	for w, mm := range []*model{m1, m2} {
		wg.Add(1)
		go func(w int, mm *model) {
			defer wg.Done()
			for i := 0; i < 40; i++ {
				txt := fmt.Sprintf("w%d-%d", w, i)
				mm.updateHistory(func(d *filerHistoryDoc) { d.Inputs["find"] = pushInputHist(d.Inputs["find"], txt, 1000) })
			}
		}(w, mm)
	}
	wg.Wait()
	m1.flushHistory()
	m2.flushHistory()
	doc = readHistDoc(t, m1.histPath)
	if n := len(doc.Inputs["find"]); n != 80 {
		t.Fatalf("同時に書いた履歴が欠けた: %d件", n)
	}
	if _, err := os.Stat(m1.histPath + ".lock"); err == nil {
		t.Fatalf("ロックが残っている")
	}
}

func TestHistoryLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "h.json")
	unlock, ok := lockHistory(path)
	if !ok {
		t.Fatal("ロックが取れない")
	}
	// 落ちたファイラーのロック (古いもの) は取り直せる
	old := path + ".lock"
	past := mustPast(t)
	_ = os.Chtimes(old, past, past)
	unlock2, ok2 := lockHistory(path)
	if !ok2 {
		t.Fatal("古いロックを取り直せない")
	}
	unlock2()
	unlock()
}

func TestHistoryCorruptFileIsKeptAside(t *testing.T) {
	useAsyncHistory(t)
	root, dirs := histEnv(t)
	path := filepath.Join(filepath.FromSlash(root), "state", "history.json")
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	_ = os.WriteFile(path, []byte("{壊れた"), 0o644)
	m := histModel(t, root, dirs, nil)
	if !strings.Contains(m.status, "退避") {
		t.Errorf("壊れていたことを知らせない: %q", m.status)
	}
	bad, _ := filepath.Glob(path + ".bad-*")
	if len(bad) != 1 {
		t.Fatalf("壊れたファイルを残さない: %v", bad)
	}
	m.flushHistory()
	if !hasDir(readHistDoc(t, path).Dirs, dirs[0]) {
		t.Fatalf("壊れたあとに書き直さない")
	}
}

func TestHistoryDryRun(t *testing.T) {
	useAsyncHistory(t)
	root, dirs := histEnv(t)
	m := histModel(t, root, dirs, func(c *Config) { c.DryRun = true })
	m.openPaneLocation(m.activePane(), ProvLocal, "local", dirs[2], "first")
	if _, err := os.Stat(filepath.Join(filepath.FromSlash(root), "state", "history.json")); err == nil {
		t.Fatal("dry-run で state/ に書いた")
	}
	if !hasDir(m.dirHistory, dirs[2]) {
		t.Fatal("dry-run でメモリの履歴が動かない")
	}
	// --history-file を指定すれば dry-run でもそこに書く
	hf := filepath.Join(t.TempDir(), "h.json")
	m = histModel(t, root, dirs, func(c *Config) { c.DryRun = true; c.HistoryFile = hf })
	m.openPaneLocation(m.activePane(), ProvLocal, "local", dirs[2], "first")
	m.flushHistory()
	if !hasDir(readHistDoc(t, hf).Dirs, dirs[2]) {
		t.Fatal("--history-file に書かない")
	}
}

func TestDirHistMissingMarkAndPrune(t *testing.T) {
	useAsyncHistory(t)
	root, dirs := histEnv(t)
	m := histModel(t, root, dirs, nil)
	m.openPaneLocation(m.activePane(), ProvLocal, "local", dirs[2], "first")
	m.openPaneLocation(m.activePane(), ProvLocal, "local", dirs[0], "first")
	m.updateHistory(func(d *filerHistoryDoc) {
		d.Dirs = pushDirHist(d.Dirs, DirHistRecord{Kind: ProvRemote, Machine: "srv", Dir: "/gone"}, 1000)
	})
	if err := os.RemoveAll(filepath.FromSlash(dirs[2])); err != nil {
		t.Fatal(err)
	}
	m.openDirHistOverlay()
	var paths []string
	for _, h := range m.dirHistory {
		if h.Kind == ProvLocal {
			paths = append(paths, h.Dir)
		}
	}
	msg := m.checkHistMissingCmd(paths)()
	m.Update(msg)
	tags := map[string]string{}
	for _, it := range m.ov.items {
		tags[it.Label] = it.Tag
	}
	if tags[dirs[2]] != "無い" || tags[dirs[0]] != "" || tags["srv:/gone"] != "" {
		t.Fatalf("無いフォルダの印が違う: %v", tags)
	}
	m.handleDirHistKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'b'}, Alt: true}, "alt+b")
	if hasDir(m.dirHistory, dirs[2]) || !hasDir(m.dirHistory, dirs[0]) || !hasDir(m.dirHistory, "/gone") {
		t.Fatalf("整理で消すものが違う: %+v", m.dirHistory)
	}
	// 1 件を消す
	m.ov.sel = 0
	first := m.ov.items[0].Payload.(DirHistRecord)
	m.handleDirHistKey(tea.KeyMsg{Type: tea.KeyCtrlD}, "ctrl+d")
	if hasDir(m.dirHistory, first.Dir) {
		t.Fatalf("Ctrl+D で消えない: %s", first.Dir)
	}
	m.flushHistory()
	if hasDir(readHistDoc(t, m.histPath).Dirs, first.Dir) {
		t.Fatalf("消したことが保存されない")
	}
}

func TestDirStackPersistsPop(t *testing.T) {
	useAsyncHistory(t)
	root, dirs := histEnv(t)
	m := histModel(t, root, dirs, nil)
	m.pushDirCmd(false)
	m.openPaneLocation(m.activePane(), ProvLocal, "local", dirs[2], "first")
	m.pushDirCmd(false)
	m.popDirCmd(false)
	m.flushHistory()
	m2 := histModel(t, root, dirs, nil)
	if len(m2.dirStack) != 1 || !sameKey(m2.dirStack[0].Dir, dirs[0]) {
		t.Fatalf("取り出したことが保存されない: %+v", m2.dirStack)
	}
}

func mustPast(t *testing.T) time.Time {
	t.Helper()
	return time.Now().Add(-time.Minute)
}

// 今の版に無い種類の一覧を指す履歴は、読むときに外す
func TestHistoryDropsUnknownKinds(t *testing.T) {
	path := filepath.Join(t.TempDir(), "h.json")
	body := `{"version":1,"dirs":[{"kind":0,"machine":"local","dir":"C:/a"},{"kind":4,"machine":"local","dir":"@x"},{"kind":99,"machine":"local","dir":"@y"}]}`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	d, err := loadHistoryDoc(path)
	if err != nil || len(d.Dirs) != 1 || d.Dirs[0].Dir != "C:/a" {
		t.Fatalf("dirs = %+v err=%v", d.Dirs, err)
	}
}
