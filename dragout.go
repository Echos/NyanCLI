package main

// DragOut: マークしたファイル (無ければカーソルの行) を持った小さな窓を出し、そこから別のアプリの窓へドラッグして渡す。
// 端末の窓・WebView2 の中からは OS のドラッグを始められないため、ファイラーが自分の小窓を持ち、そこで始める
// (端末版・GUI 版とも同じ)。Windows だけ。ほかの OS・リモート・アーカイブ・仮想一覧では理由を出して何もしない。
// 渡し方はコピー・移動・リンクを許し、既定はコピー (データに Preferred DropEffect = コピーを付ける。エクスプローラーへは
// そのまま落とすとコピー、Shift で移動、Alt でショートカット)。移動されたら、元のファイルが消えるのを待って一覧を読み直す。

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

const (
	dropEffectCopy uint32 = 1
	dropEffectMove uint32 = 2
	dropEffectLink uint32 = 4
)

// dragOutResult はドラッグ用の窓が閉じたときの結果
type dragOutResult struct {
	Count   int    // 窓が持っていたファイルの数
	Dropped bool   // 相手のアプリが受け取った (落とされて窓を閉じた)
	Effect  uint32 // 受け取られ方 (dropEffectCopy / Move / Link。分からなければ 0)
}

// dragOutDoneMsg はドラッグ用の窓が閉じた知らせ (gen で、置き換えられた前の窓の知らせを見分ける)
type dragOutDoneMsg struct {
	gen   int
	res   dragOutResult
	err   error
	paths []string // 渡したファイル (Windows のパス)
	dir   string   // 渡したファイルのあったフォルダ (ファイラーのパス。読み直す一覧を決める)
}

// dragOutMovedMsg は移動された元のファイルが消えた (か待ちきった) 知らせ。dir の一覧を読み直す
type dragOutMovedMsg struct {
	dir   string
	moved int // 消えた件数
	total int
}

const dragOutLabel = "別のアプリへドラッグ (DragOut)"

// dragOutRunHook は gen 番のドラッグ用の窓を出し、閉じるまで待つ (テストで差し替える)
var dragOutRunHook = runDragOutPad

// dragOutCloseHook は gen 番より前の窓を閉じる (開いている窓・まだ開いていない古い依頼とも。無ければ何もしない)
var dragOutCloseHook = closeDragOutPad

// dragOutCloseAll は終了のときにすべての窓を閉じる番号
const dragOutCloseAll = 1 << 30

// 移動のあと元のファイルが消えるのを見張る間隔と長さ (相手が裏で移動することがあるため。テストで縮める)
var (
	dragOutMoveWatchStep  = 300 * time.Millisecond
	dragOutMoveWatchQuiet = 3 * time.Second  // 消え始めてから、この間変わらなければ終わりにする
	dragOutMoveWatchMax   = 30 * time.Second // これを過ぎたら、消えきらなくても読み直す
)

func (m *model) startDragOut() tea.Cmd {
	ap := m.activePane()
	paths, reason := validateWinLocalTargets(ap, ap.targetItems(), dragOutLabel)
	if reason != "" {
		m.setStatus(reason, true)
		return nil
	}
	if m.cfg.DryRun {
		m.setStatus(fmt.Sprintf("[dry-run] %s: %d件 (%s)", dragOutLabel, len(paths), paths[0]), false)
		return nil
	}
	// 窓は 1 つだけ。開いていれば閉じて、新しい選択で開き直す
	m.dragOutGen++
	gen := m.dragOutGen
	dragOutCloseHook(gen)
	native := make([]string, len(paths))
	for i, p := range paths {
		native[i] = filepath.FromSlash(p)
	}
	dir := ap.Dir
	m.setStatus(fmt.Sprintf("ドラッグ用の窓を開いた: %d件 (窓から相手のアプリの窓へドラッグ。Shift で移動。Esc・× で閉じる)", len(paths)), false)
	return func() tea.Msg {
		res, err := dragOutRunHook(gen, native)
		return dragOutDoneMsg{gen: gen, res: res, err: err, paths: native, dir: dir}
	}
}

// dragEffectWord は受け取られ方の言葉
func dragEffectWord(effect uint32) string {
	switch {
	case effect&dropEffectMove != 0:
		return "移動"
	case effect&dropEffectCopy != 0:
		return "コピー"
	case effect&dropEffectLink != 0:
		return "リンク"
	}
	return "受け取られ方は不明"
}

// finalDropEffect は実際の受け取られ方を決める。エクスプローラーなどは移動を自分で済ませると
// DoDragDrop の戻りを 0 にし、データの Logical Performed DropEffect / Performed DropEffect に移動と書く
func finalDropEffect(returned, performed, logical uint32) uint32 {
	switch {
	case logical != 0:
		return logical
	case performed != 0:
		return performed
	}
	return returned
}

func (m *model) handleDragOutDone(msg dragOutDoneMsg) tea.Cmd {
	// 移動 (か受け取られ方が分からない) なら、置き換えた前の窓の知らせでも一覧は読み直す
	var watch tea.Cmd
	if msg.err == nil && msg.res.Dropped && (msg.res.Effect&dropEffectMove != 0 || msg.res.Effect == 0) {
		watch = watchMovedSources(msg.dir, msg.paths)
	}
	if msg.gen != m.dragOutGen {
		return watch // 状態の行は新しい窓のもの
	}
	switch {
	case msg.err != nil:
		m.setStatus(dragOutLabel+" 失敗: "+msg.err.Error(), true)
	case msg.res.Dropped:
		how := dragEffectWord(msg.res.Effect)
		m.addOpLog(fmt.Sprintf("ドラッグで渡した (%d件, %s)", msg.res.Count, how))
		m.setStatus(fmt.Sprintf("%d件をドラッグで渡した (%s)", msg.res.Count, how), false)
	default:
		m.setStatus("ドラッグ用の窓を閉じた", false)
	}
	return watch
}

// watchMovedSources は元のファイルが消えるのを待ち (相手が裏で移動していることがある)、dir の一覧の読み直しを頼む
func watchMovedSources(dir string, paths []string) tea.Cmd {
	return func() tea.Msg {
		start := time.Now()
		left, lastChange := countExisting(paths), time.Time{}
		for left > 0 && time.Since(start) < dragOutMoveWatchMax {
			if !lastChange.IsZero() && time.Since(lastChange) >= dragOutMoveWatchQuiet {
				break // 一部だけ移動された (残りは相手が断った・同じ場所だった など)
			}
			time.Sleep(dragOutMoveWatchStep)
			if n := countExisting(paths); n != left {
				left, lastChange = n, time.Now()
			}
		}
		return dragOutMovedMsg{dir: dir, moved: len(paths) - left, total: len(paths)}
	}
}

func countExisting(paths []string) int {
	n := 0
	for _, p := range paths {
		if _, err := os.Lstat(p); err == nil {
			n++
		}
	}
	return n
}

// handleDragOutMoved は移動された元のフォルダを表示している一覧 (すべてのタブ) を読み直す
func (m *model) handleDragOutMoved(msg dragOutMovedMsg) tea.Cmd {
	var cmds []tea.Cmd
	for ti := range m.tabs {
		for pi := range m.tabs[ti].Panes {
			p := &m.tabs[ti].Panes[pi]
			if p.Kind == ProvLocal && msg.dir != "" && samePath(p.Dir, msg.dir) {
				cmds = append(cmds, m.loadPaneDir(p, ""))
			}
		}
	}
	if msg.moved > 0 {
		m.addOpLog(fmt.Sprintf("ドラッグで移動された (%d/%d件): %s", msg.moved, msg.total, msg.dir))
	}
	return tea.Batch(cmds...)
}
