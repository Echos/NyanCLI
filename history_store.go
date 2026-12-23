package main

// ファイラーの履歴を保存し、終了・再起動のあとも残す。
//
// 保存するもの: フォルダの履歴 (Shift+H)・ディレクトリのスタック・左右の画面の戻る/進む・
// :コマンドと検索などの入力の履歴・閲覧/編集/最近使った項目・テキストのビューアの位置。
// 保存先は <設定のフォルダ>/state/history.json (--history-file / NYANCLI_HISTORY で変えられる)。
// 種類ごとに設定 [general] history_max 件 (既定 1000) まで持ち、超えたら古いものから捨てる。
//
// 同時に 2 つのファイラーが動いていても壊さない・消し合わないよう、変更のたびに
// ロック (history.json.lock) を取り、ファイルを読み直して変更を当ててから、一時ファイルに書いて置き換える。
// 左右の画面の戻る/進むだけは、最後に書いたファイラーのものが残る。

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

const (
	defaultHistoryMax = 1000
	historyLockWait   = 2 * time.Second  // ロックを待つ長さ
	historyLockStale  = 15 * time.Second // これより古いロックは、落ちたファイラーの残りとみなす
)

// InputHistRecord は入力の履歴 (:コマンド・検索の語など) の 1 件
type InputHistRecord struct {
	Text string    `json:"text"`
	At   time.Time `json:"at"`
}

// ViewLineRecord はテキストのビューアで最後に見ていた位置 (設定 restore_view_line)
type ViewLineRecord struct {
	Key  string    `json:"key"`
	Line int       `json:"line"`
	At   time.Time `json:"at"`
}

// PaneHistRecord は画面の戻る/進むの 1 件 (保存用)
type PaneHistRecord struct {
	Kind    ProviderKind `json:"kind"`
	Machine string       `json:"machine"`
	Dir     string       `json:"dir"`
	SelKey  string       `json:"sel_key,omitempty"`
	Root    string       `json:"root,omitempty"`
}

// filerHistoryDoc は history.json の中身。並びは各欄のコメントのとおり
type filerHistoryDoc struct {
	Version   int                          `json:"version"`
	Dirs      []DirHistRecord              `json:"dirs"`       // フォルダの履歴 (古い順)
	DirStack  []DirHistRecord              `json:"dir_stack"`  // ディレクトリのスタック (底から)
	PaneHist  [2][]PaneHistRecord          `json:"pane_hist"`  // 左・右の画面の戻る/進む (古い順)
	View      []ItemHistRecord             `json:"view"`       // 閲覧履歴 (新しい順)
	Edit      []ItemHistRecord             `json:"edit"`       // 編集履歴 (新しい順)
	Recent    []ItemHistRecord             `json:"recent"`     // 最近使った項目 (新しい順)
	Commands  []InputHistRecord            `json:"commands"`   // :コマンド (古い順)
	Inputs    map[string][]InputHistRecord `json:"inputs"`     // 検索などの入力 (種類ごと、古い順)
	ViewLines []ViewLineRecord             `json:"view_lines"` // ビューアの位置 (新しい順)
}

// historyFilePath は履歴の保存先。override (--history-file / NYANCLI_HISTORY) が最優先
func historyFilePath(root, override string) string {
	if override != "" {
		return filepath.Clean(override)
	}
	if root == "" {
		if uc := userHomeDir(); uc != "" {
			return filepath.Join(uc, "history.json")
		}
		return filepath.Join(os.TempDir(), "nyancli-history.json")
	}
	return filepath.Join(filepath.FromSlash(root), "state", "history.json")
}

// paneHistMax は画面の戻る/進むの上限 (設定 history_max を写す)
var paneHistMax = defaultHistoryMax

// historyMax は設定の保存数 (0 以下なら既定)
func (m *model) historyMax() int {
	if m.appCfg != nil && m.appCfg.General.HistoryMax > 0 {
		return m.appCfg.General.HistoryMax
	}
	return defaultHistoryMax
}

// historyPersist は履歴をファイルに書くか。dry-run では --history-file を指定したときだけ書く
func (m *model) historyPersist() bool {
	return m.histPath != "" && (!m.cfg.DryRun || m.cfg.HistoryFile != "")
}

// --- ファイルの読み書き ---

var historyMu sync.Mutex // 同じプロセスの中の書き込みを 1 つずつにする

// historySyncWrites なら裏に回さずその場で書く (テスト用。後片付けの前に書き終えるため)
var historySyncWrites = false

// lockHistory はファイルのロックを取る。取れなかったら (待っても空かない) false を返し、ロックなしで進める
func lockHistory(path string) (unlock func(), ok bool) {
	lock := path + ".lock"
	_ = os.MkdirAll(filepath.Dir(lock), 0o755)
	deadline := time.Now().Add(historyLockWait)
	for {
		f, err := os.OpenFile(lock, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err == nil {
			fmt.Fprintf(f, "%d\n", os.Getpid())
			f.Close()
			return func() { _ = os.Remove(lock) }, true
		}
		if fi, serr := os.Stat(lock); serr == nil && time.Since(fi.ModTime()) > historyLockStale {
			_ = os.Remove(lock)
			continue
		}
		if time.Now().After(deadline) {
			return func() {}, false
		}
		time.Sleep(15 * time.Millisecond)
	}
}

// readHistoryFile はファイルを読む。無ければ ok=false。壊れていれば別名に退避して ok=false
func readHistoryFile(path string) (doc filerHistoryDoc, ok bool, err error) {
	b, rerr := os.ReadFile(path)
	if rerr != nil {
		if errors.Is(rerr, os.ErrNotExist) {
			return doc, false, nil
		}
		return doc, false, rerr
	}
	if uerr := json.Unmarshal(b, &doc); uerr != nil {
		bad := path + ".bad-" + time.Now().Format("20060102-150405")
		_ = os.Rename(path, bad)
		return filerHistoryDoc{}, false, fmt.Errorf("履歴のファイルが壊れていたので %s に退避した: %v", filepath.Base(bad), uerr)
	}
	return doc, true, nil
}

func writeHistoryFile(path string, doc filerHistoryDoc) error {
	doc.Version = 1
	b, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	// Windows では読んでいる途中のファイルを置き換えられないことがあるので、少し待って試し直す
	for i := 0; ; i++ {
		err = writeAtomicTextFile(path, string(b)+"\n")
		if err == nil || i >= 4 {
			return err
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// loadHistoryDoc は起動時に履歴を読む
func loadHistoryDoc(path string) (filerHistoryDoc, error) {
	historyMu.Lock()
	defer historyMu.Unlock()
	unlock, _ := lockHistory(path)
	doc, _, err := readHistoryFile(path)
	unlock()
	doc.dropUnknownKinds()
	return doc, err
}

// known は今の版にある種類か
func (k ProviderKind) known() bool { return k.IsDir() || k.IsVirtual() }

// dropUnknownKinds は、今の版に無い種類の一覧を指すフォルダの履歴を外す
func (d *filerHistoryDoc) dropUnknownKinds() {
	keep := func(list []DirHistRecord) []DirHistRecord {
		var out []DirHistRecord
		for _, r := range list {
			if r.Kind.known() {
				out = append(out, r)
			}
		}
		return out
	}
	d.Dirs, d.DirStack = keep(d.Dirs), keep(d.DirStack)
}

// --- 上限で切る ---

func tailN[T any](s []T, n int) []T {
	if n > 0 && len(s) > n {
		return append([]T(nil), s[len(s)-n:]...)
	}
	return s
}

func headN[T any](s []T, n int) []T {
	if n > 0 && len(s) > n {
		return append([]T(nil), s[:n]...)
	}
	return s
}

func (d *filerHistoryDoc) trim(n int) {
	d.Dirs = tailN(d.Dirs, n)
	d.DirStack = tailN(d.DirStack, n)
	for i := range d.PaneHist {
		d.PaneHist[i] = tailN(d.PaneHist[i], n)
	}
	d.View, d.Edit, d.Recent = headN(d.View, n), headN(d.Edit, n), headN(d.Recent, n)
	d.Commands = tailN(d.Commands, n)
	for k, v := range d.Inputs {
		d.Inputs[k] = tailN(v, n)
	}
	d.ViewLines = headN(d.ViewLines, n)
}

// --- 変更の当て方 (どれも上限 n で切る) ---

func pushDirHist(list []DirHistRecord, rec DirHistRecord, n int) []DirHistRecord {
	out := make([]DirHistRecord, 0, len(list)+1)
	for _, h := range list {
		if h.Kind == rec.Kind && h.Machine == rec.Machine && sameKey(h.Dir, rec.Dir) {
			continue
		}
		out = append(out, h)
	}
	return tailN(append(out, rec), n)
}

// dirHistKey はフォルダの履歴の同じものを見分けるキー (sameKey と同じく Windows では大文字小文字を区別しない)
func dirHistKey(h DirHistRecord) string {
	d := h.Dir
	if runtime.GOOS == "windows" {
		d = strings.ToLower(d)
	}
	return fmt.Sprintf("%d|%s|%s", h.Kind, h.Machine, d)
}

func pushInputHist(list []InputHistRecord, text string, n int) []InputHistRecord {
	text = strings.TrimSpace(text)
	if text == "" {
		return list
	}
	out := make([]InputHistRecord, 0, len(list)+1)
	for _, h := range list {
		if h.Text != text {
			out = append(out, h)
		}
	}
	return tailN(append(out, InputHistRecord{Text: text, At: time.Now()}), n)
}

func pushViewLine(list []ViewLineRecord, key string, line, n int) []ViewLineRecord {
	out := []ViewLineRecord{{Key: key, Line: line, At: time.Now()}}
	for _, r := range list {
		if r.Key != key {
			out = append(out, r)
		}
	}
	return headN(out, n)
}

// --- model との受け渡し ---

// historyDocFromModel はいまのメモリの履歴を doc にする (ファイルが読めないときの元)
func (m *model) historyDocFromModel() filerHistoryDoc {
	d := filerHistoryDoc{
		Dirs:      m.dirHistory,
		DirStack:  m.dirStack,
		View:      m.viewHistory,
		Edit:      m.editHistory,
		Recent:    m.recentHistory,
		Commands:  m.cmdHistoryRecs,
		Inputs:    m.inputHist,
		ViewLines: m.viewLineRecs,
	}
	d.PaneHist = m.paneHistForSave()
	return d
}

// applyHistoryDoc は doc をメモリの履歴に写す
func (m *model) applyHistoryDoc(d filerHistoryDoc) {
	m.dirHistory = d.Dirs
	m.dirStack = d.DirStack
	m.viewHistory, m.editHistory, m.recentHistory = d.View, d.Edit, d.Recent
	m.cmdHistoryRecs = d.Commands
	m.cmdHistory = make([]string, 0, len(d.Commands))
	for _, r := range d.Commands {
		m.cmdHistory = append(m.cmdHistory, r.Text)
	}
	m.inputHist = d.Inputs
	if m.inputHist == nil {
		m.inputHist = map[string][]InputHistRecord{}
	}
	m.viewLineRecs = d.ViewLines
	m.viewLines = make(map[string]int, len(d.ViewLines))
	for i := len(d.ViewLines) - 1; i >= 0; i-- {
		m.viewLines[d.ViewLines[i].Key] = d.ViewLines[i].Line
	}
}

// paneHistForSave は最初のタブの左右の画面の戻る/進む (フォルダだけ)
func (m *model) paneHistForSave() [2][]PaneHistRecord {
	var out [2][]PaneHistRecord
	if len(m.tabs) == 0 {
		return out
	}
	for side := range out {
		for _, e := range m.tabs[0].Panes[side].Hist {
			if !e.Kind.IsDir() || e.Dir == "" {
				continue
			}
			out[side] = append(out[side], PaneHistRecord{Kind: e.Kind, Machine: e.Machine, Dir: e.Dir, SelKey: e.SelKey, Root: e.Root})
		}
	}
	return out
}

// initHistory は起動時に保存した履歴を読む
func (m *model) initHistory() {
	m.histPath = historyFilePath(m.cfg.Root, m.cfg.HistoryFile)
	paneHistMax = m.historyMax()
	m.inputHist = map[string][]InputHistRecord{}
	doc, err := loadHistoryDoc(m.histPath)
	if err != nil {
		m.histErr = err.Error()
	}
	doc.trim(m.historyMax())
	m.applyHistoryDoc(doc)
	m.histPaneSaved = doc.PaneHist
}

// restorePaneHist は起動した画面の戻る/進むの前に、保存した分を足す (Alt+← で前回のフォルダに戻れる)
func (m *model) restorePaneHist() {
	if len(m.tabs) == 0 {
		return
	}
	for side := range m.histPaneSaved {
		p := &m.tabs[0].Panes[side]
		var hist []PaneHistEntry
		for _, r := range m.histPaneSaved[side] {
			hist = append(hist, PaneHistEntry{Kind: r.Kind, Machine: r.Machine, Dir: r.Dir, SelKey: r.SelKey, Root: r.Root})
		}
		if len(hist) == 0 {
			continue
		}
		cur := p.Hist
		if len(cur) > 0 && len(hist) > 0 {
			last := hist[len(hist)-1]
			if last.Kind == cur[0].Kind && last.Machine == cur[0].Machine && sameKey(last.Dir, cur[0].Dir) {
				hist = hist[:len(hist)-1]
			}
		}
		p.Hist = tailN(append(hist, cur...), m.historyMax())
		p.HistIdx = len(p.Hist) - 1
	}
	m.histPaneSaved = [2][]PaneHistRecord{}
}

// updateHistory は履歴を 1 つ変える。メモリにはすぐ当て、ファイルへは裏の書き手 (histWriter) が書く。
// 書き手はロックを取ってファイルを読み直し、変更を当ててから書くので、もう 1 つのファイラーが足した履歴を消さない。
// fn はメモリとファイルの両方に当てるので、model を読まず、引数の doc だけを変えること
func (m *model) updateHistory(fn func(d *filerHistoryDoc)) {
	n := m.historyMax()
	paneHistMax = n
	d := m.historyDocFromModel()
	if d.Inputs == nil {
		d.Inputs = map[string][]InputHistRecord{}
	}
	fn(&d)
	d.trim(n)
	m.applyHistoryDoc(d)
	if !m.historyPersist() {
		return
	}
	if m.histW == nil {
		m.histW = newHistWriter(m.histPath)
	}
	if e := m.histW.lastErr(); e != "" && e != m.histErr {
		m.setStatus(e, true)
	}
	m.histErr = m.histW.lastErr()
	op := histOp{fn: fn, n: n, pane: m.paneHistForSave(), mem: d.clone()}
	if historySyncWrites {
		m.histW.apply([]histOp{op})
		return
	}
	m.histW.send(op)
}

// syncHistoryFromFile は書き残しを書き終えてからファイルを読み直し、もう 1 つのファイラーが足した履歴も取り込む (履歴の一覧を開くとき)
func (m *model) syncHistoryFromFile() {
	if !m.historyPersist() {
		return
	}
	m.flushHistory()
	historyMu.Lock()
	unlock, _ := lockHistory(m.histPath)
	d, ok, err := readHistoryFile(m.histPath)
	unlock()
	historyMu.Unlock()
	if err != nil {
		m.setStatus(err.Error(), true)
	}
	if ok {
		d.trim(m.historyMax())
		m.applyHistoryDoc(d)
	}
}

// flushHistory は裏の書き手が書き終えるのを待つ (終了時・読み直す前)
func (m *model) flushHistory() {
	if m.histW != nil {
		m.histW.flush()
	}
}

func (d filerHistoryDoc) clone() filerHistoryDoc {
	c := d
	c.Inputs = make(map[string][]InputHistRecord, len(d.Inputs))
	for k, v := range d.Inputs {
		c.Inputs[k] = v
	}
	return c
}

// histOp は裏の書き手に渡す変更 1 つ
type histOp struct {
	fn   func(d *filerHistoryDoc)
	n    int
	pane [2][]PaneHistRecord
	mem  filerHistoryDoc // ファイルが無い・壊れていたときの元 (この変更を当てた後のメモリの履歴)
	done chan struct{}   // flush の合図 (fn は nil)
}

// histWriter は履歴のファイルを裏で書く。続けて来た変更は 1 回の読み書きにまとめる
type histWriter struct {
	path string
	ch   chan histOp
	mu   sync.Mutex
	err  string
}

func newHistWriter(path string) *histWriter {
	w := &histWriter{path: path, ch: make(chan histOp, 256)}
	go w.loop()
	return w
}

func (w *histWriter) send(op histOp) { w.ch <- op }

func (w *histWriter) flush() {
	done := make(chan struct{})
	w.ch <- histOp{done: done}
	<-done
}

func (w *histWriter) lastErr() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.err
}

func (w *histWriter) loop() {
	for op := range w.ch {
		batch := []histOp{op}
	drain:
		for {
			select {
			case o := <-w.ch:
				batch = append(batch, o)
			default:
				break drain
			}
		}
		w.apply(batch)
	}
}

func (w *histWriter) apply(batch []histOp) {
	var ops []histOp
	for _, op := range batch {
		if op.fn != nil {
			ops = append(ops, op)
		}
	}
	if len(ops) > 0 {
		historyMu.Lock()
		unlock, _ := lockHistory(w.path)
		d, ok, err := readHistoryFile(w.path)
		msg := ""
		if err != nil {
			msg = err.Error()
		}
		last := ops[len(ops)-1]
		if !ok {
			d = last.mem.clone() // 変更はすべて当たっている
		} else {
			if d.Inputs == nil {
				d.Inputs = map[string][]InputHistRecord{}
			}
			for _, op := range ops {
				op.fn(&d)
			}
		}
		d.PaneHist = last.pane
		d.trim(last.n)
		if werr := writeHistoryFile(w.path, d); werr != nil {
			msg = "履歴を保存できない: " + werr.Error()
		}
		unlock()
		historyMu.Unlock()
		w.mu.Lock()
		w.err = msg
		w.mu.Unlock()
	}
	for _, op := range batch {
		if op.done != nil {
			close(op.done)
		}
	}
}

// recordViewLine はテキストのビューアで見ていた位置を覚える
func (m *model) recordViewLine(key string, line int) {
	n := m.historyMax()
	m.updateHistory(func(d *filerHistoryDoc) { d.ViewLines = pushViewLine(d.ViewLines, key, line, n) })
}

// --- 入力の履歴 (検索の語など) ---

// inputHistCategory は入力欄の種類から履歴の分け方を決める。"" なら履歴を持たない
func inputHistCategory(p inputPurpose) string {
	switch p {
	case inpFindFile, inpFindDir, inpFindFileDir:
		return "find"
	case inpMaskFind, inpMaskSelect, inpPathMask:
		return "mask"
	case inpGrep, inpGrepViewer, inpGitGrep:
		return "grep"
	case inpFindText:
		return "text"
	case inpFindTag, inpTagSelect:
		return "tag"
	case inpExeCmdLine:
		return "shell"
	}
	return ""
}

func (m *model) recordInputHistory(p inputPurpose, text string) {
	cat := inputHistCategory(p)
	if cat == "" || strings.TrimSpace(text) == "" {
		return
	}
	n := m.historyMax()
	m.updateHistory(func(d *filerHistoryDoc) {
		d.Inputs[cat] = pushInputHist(d.Inputs[cat], text, n)
	})
}

// recallInputHistory は入力欄で ↑/↓ を押したとき、その種類の履歴を新しい順にたどる (delta: -1 で古い方へ)。たどれたら true
func (m *model) recallInputHistory(delta int) bool {
	list := m.inputHist[inputHistCategory(m.ov.inpPurpose)]
	if len(list) == 0 {
		return false
	}
	// histPos: 0 = 入力中の文字 (履歴を出していない)、i = 新しい方から i 番目
	pos := m.ov.histPos
	if delta < 0 {
		pos++
	} else {
		pos--
	}
	if pos < 0 || pos > len(list) {
		return true
	}
	if m.ov.histPos == 0 {
		m.ov.histDraft = m.ov.input.Value()
	}
	m.ov.histPos = pos
	if pos == 0 {
		m.ov.input.SetValue(m.ov.histDraft)
	} else {
		m.ov.input.SetValue(list[len(list)-pos].Text)
	}
	m.ov.input.CursorEnd()
	return true
}

// --- 無くなったフォルダ・ファイルの印 ---

// histMissingMsg は履歴の中のこの PC のパスが在るかを裏で調べた結果
type histMissingMsg struct {
	gen     int
	missing map[string]bool
}

// checkHistMissingCmd は、この PC のパスが在るかを裏で調べる (クラウドの同期フォルダや切れたネットワークドライブで待たされても画面を止めない)
func (m *model) checkHistMissingCmd(paths []string) tea.Cmd {
	m.histGen++
	gen := m.histGen
	var todo []string
	seen := map[string]bool{}
	for _, p := range paths {
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		if _, ok := m.histMissing[p]; !ok {
			todo = append(todo, p)
		}
	}
	if len(todo) == 0 {
		return nil
	}
	return func() tea.Msg {
		res := make(map[string]bool, len(todo))
		var mu sync.Mutex
		var wg sync.WaitGroup
		sem := make(chan struct{}, 8)
		for _, p := range todo {
			wg.Add(1)
			sem <- struct{}{}
			go func(p string) {
				defer wg.Done()
				defer func() { <-sem }()
				_, err := os.Stat(filepath.FromSlash(p))
				mu.Lock()
				res[p] = err != nil && errors.Is(err, os.ErrNotExist)
				mu.Unlock()
			}(p)
		}
		done := make(chan struct{})
		go func() { wg.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			// 返ってこないもの (切れたネットワークドライブ) は分からないままにする
		}
		mu.Lock()
		defer mu.Unlock()
		out := make(map[string]bool, len(res))
		for k, v := range res {
			out[k] = v
		}
		return histMissingMsg{gen: gen, missing: out}
	}
}

// histMissingTag は一覧に付ける印。この PC のパスで、無いと分かったものだけ
func (m *model) histMissingTag(machine, path string) string {
	if machine != "" && machine != "local" {
		return ""
	}
	if m.histMissing[path] {
		return "無い"
	}
	return ""
}
