package main

import (
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

type ProviderKind int

const (
	ProvLocal ProviderKind = iota
	ProvRemote
	ProvZip
	_ // 3〜5 は欠番 (履歴のファイルに数値で保存するため、番号を詰めない)
	_
	_
	ProvFind
	ProvWork
	ProvTag
	ProvGrep
	ProvGitLog
	ProvDupl
)

func (k ProviderKind) IsVirtual() bool {
	return k == ProvFind || k == ProvWork || k == ProvTag || k == ProvGrep || k == ProvGitLog || k == ProvDupl
}

func (k ProviderKind) IsDir() bool {
	return k == ProvLocal || k == ProvRemote || k == ProvZip
}

func (k ProviderKind) IsWritableDir() bool {
	return k == ProvLocal || k == ProvRemote
}

type LayoutMode int

const (
	LayoutStandard LayoutMode = iota
	LayoutFileListOnly
	LayoutWidePreview
)

func parseLayoutMode(s string) LayoutMode {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "file_list_only", "list_only", "list":
		return LayoutFileListOnly
	case "wide_preview", "wide", "single":
		return LayoutWidePreview
	default:
		return LayoutStandard
	}
}

func (l LayoutMode) String() string {
	switch l {
	case LayoutFileListOnly:
		return "リスト最大化"
	case LayoutWidePreview:
		return "1画面+大プレビュー"
	default:
		return "標準 2画面"
	}
}

// PaneHistEntry はペインごとの戻る/進む履歴。
type PaneHistEntry struct {
	Kind    ProviderKind
	Machine string
	Dir     string
	SelKey  string
	Root    string
}

// PaneReturnState は 仮想の一覧 (@find など) とフォルダを往復するための復帰先。
type PaneReturnState struct {
	Kind    ProviderKind
	Machine string
	Dir     string
	SelKey  string
	Entries []item // 仮想の一覧の中身 (検索をやり直さずに戻すため)
}

func (p *PaneState) returnState(selKey string) *PaneReturnState {
	r := &PaneReturnState{Kind: p.Kind, Machine: p.Machine, Dir: p.Dir, SelKey: selKey}
	if p.Kind.IsVirtual() {
		r.Entries = p.Entries
	}
	return r
}

// openReturn は控えておいた場所に戻る
func (m *model) openReturn(p *PaneState, ret PaneReturnState) tea.Cmd {
	cmd := m.openPaneLocation(p, ret.Kind, ret.Machine, ret.Dir, ret.SelKey)
	if ret.Kind.IsVirtual() && len(ret.Entries) > 0 {
		p.Entries = ret.Entries
		p.Pick = ret.SelKey
		m.rebuildPaneRows(p, m.listHeight())
		return m.ensurePreview()
	}
	return cmd
}

// VimMark は Vim 風のディレクトリ/項目マーク ('a'..'z')。
type VimMark struct {
	Key     rune
	Kind    ProviderKind
	Machine string
	Dir     string
	SelKey  string
	At      time.Time
}

// DirHistRecord は全体ディレクトリ履歴 (H キー) の 1 件。
type DirHistRecord struct {
	Kind    ProviderKind `json:"kind"`
	Machine string       `json:"machine"`
	Dir     string       `json:"dir"`
	SelKey  string       `json:"sel_key"`
	At      time.Time    `json:"at"`
}

// row はペイン一覧の 1 行。見出しか、選べる項目。
type row struct {
	header bool
	text   string
	it     item
}

// PaneState は 2 画面ファイラーの片側ペインの状態一式。
type PaneState struct {
	ID         int
	Kind       ProviderKind
	Machine    string // "local" or remote label
	Dir        string // ローカルパス / リモートパス / "@find:..." など
	Root       string
	Sort       SortMode
	ShowHidden bool
	ShowSystem bool
	PathMask   string

	Entries []item
	Rows    []row
	Sel     int
	Off     int
	SelKey  string
	Pick    string

	Marked           map[string]bool
	VisualOn         bool
	VisualAnchor     int
	VisualBaseMarked map[string]bool

	Loading         bool
	Err             string
	PendingFallback *paneFallbackState

	tagCols tagCols // 行頭の札の列の幅 (描くたびに数える。tag_align.go)

	Hist    []PaneHistEntry
	HistIdx int
	Return  *PaneReturnState

	GitRoot       string
	GitBranch     string
	GitSummary    string
	GitFiles      map[string]string
	FreeLabel     string
	ShowSizeGraph bool
	MaxDirSize    int64
	MarkMaskOnly  bool
	TagQuery      string
	WorkListName  string

	// フォルダ別設定 (.nyancli.toml) の適用状態と離脱時の復元元ベースライン
	FolderCfgApplied bool
	FolderCfgPath    string
	FolderCfgHandled bool
	FolderBaseSort   SortMode
	FolderBaseHidden bool
	FolderBaseSystem bool
}

// paneFallbackState はリモート接続に失敗したとき元の画面へ戻すための退避状態。
type paneFallbackState struct {
	histEntry        PaneHistEntry
	pickKey          string
	entries          []item
	gitRoot          string
	gitBranch        string
	gitSummary       string
	gitFiles         map[string]string
	freeLabel        string
	hist             []PaneHistEntry
	histIdx          int
	ret              *PaneReturnState
	sortMode         SortMode
	showHidden       bool
	showSystem       bool
	pathMask         string
	markMaskOnly     bool
	folderCfgApplied bool
	folderCfgPath    string
	folderCfgHandled bool
	folderBaseSort   SortMode
	folderBaseHidden bool
	folderBaseSystem bool
}

// TabState は左右ペインの組を 1 タブとして保持する。
type TabState struct {
	Title     string
	Panes     [2]PaneState
	Active    int // 0=Left, 1=Right
	SyncLR    bool
	Ratio     int // 左ペイン幅の割合 (25..75, 既定 50)
	Pinned    bool
	HomeLeft  PaneHistEntry
	HomeRight PaneHistEntry
}

func newPaneState(id int, sortMode SortMode, showHidden bool) PaneState {
	return PaneState{
		ID:         id,
		Kind:       ProvLocal,
		Machine:    "local",
		Sort:       sortMode,
		ShowHidden: showHidden,
		ShowSystem: true,
		Sel:        -1,
		Marked:     map[string]bool{},
		HistIdx:    -1,
	}
}

func (p *PaneState) DisplayURI() string {
	switch p.Kind {
	case ProvFind, ProvWork, ProvTag, ProvGrep, ProvGitLog, ProvDupl:
		return p.Dir
	case ProvRemote:
		return p.Machine + ":" + p.Dir
	case ProvZip:
		return displayArcPath(p.Dir) // リモートのアーカイブは machine:/path/arc.zip/中 (remote_arc.go)
	default:
		if p.Dir == "" {
			return "."
		}
		return p.Dir
	}
}

func (p *PaneState) currentItem() *item {
	if p.Sel < 0 || p.Sel >= len(p.Rows) {
		return nil
	}
	if p.Rows[p.Sel].header {
		return nil
	}
	return &p.Rows[p.Sel].it
}

func (p *PaneState) hasSelection() bool {
	return len(p.Marked) > 0
}

func (p *PaneState) selectedItems() []item {
	if len(p.Marked) == 0 {
		return nil
	}
	var out []item
	for _, r := range p.Rows {
		if r.header || r.it.kind == itUp {
			continue
		}
		if p.Marked[r.it.key()] {
			out = append(out, r.it)
		}
	}
	return out
}

func (p *PaneState) targetItems() []item {
	if sel := p.selectedItems(); len(sel) > 0 {
		return sel
	}
	if it := p.currentItem(); it != nil && it.kind != itUp {
		return []item{*it}
	}
	return nil
}

func (p *PaneState) selectedStats() (count int, totalBytes int64) {
	for _, r := range p.Rows {
		if r.header || r.it.kind == itUp {
			continue
		}
		if p.Marked[r.it.key()] {
			count++
			if r.it.kind == itFile && r.it.hasStat {
				totalBytes += r.it.size
			}
		}
	}
	return count, totalBytes
}

func (p *PaneState) clearMarks() {
	p.Marked = map[string]bool{}
	p.VisualOn = false
	p.VisualBaseMarked = nil
}

func (p *PaneState) pushHistory(e PaneHistEntry) {
	if p.HistIdx >= 0 && p.HistIdx < len(p.Hist) {
		cur := p.Hist[p.HistIdx]
		if cur.Kind == e.Kind && cur.Machine == e.Machine && sameKey(cur.Dir, e.Dir) {
			p.Hist[p.HistIdx].SelKey = e.SelKey
			return
		}
		p.Hist = p.Hist[:p.HistIdx+1]
	}
	p.Hist = append(p.Hist, e)
	if len(p.Hist) > paneHistMax {
		p.Hist = p.Hist[len(p.Hist)-paneHistMax:]
	}
	p.HistIdx = len(p.Hist) - 1
}

func (p *PaneState) snapshotHistEntry() PaneHistEntry {
	return PaneHistEntry{
		Kind:    p.Kind,
		Machine: p.Machine,
		Dir:     p.Dir,
		SelKey:  p.SelKey,
		Root:    p.Root,
	}
}

func (p *PaneState) setSel(i int, listH int) {
	p.Sel = i
	if i >= 0 && i < len(p.Rows) && !p.Rows[i].header {
		p.SelKey = p.Rows[i].it.key()
	} else {
		p.Sel, p.SelKey = -1, ""
	}
	p.fixOff(listH)
	if p.VisualOn {
		p.applyVisualRange()
	}
}

func (p *PaneState) applyVisualRange() {
	if !p.VisualOn || p.Sel < 0 {
		return
	}
	next := make(map[string]bool, len(p.VisualBaseMarked))
	for k, v := range p.VisualBaseMarked {
		if v {
			next[k] = true
		}
	}
	lo, hi := p.VisualAnchor, p.Sel
	if lo > hi {
		lo, hi = hi, lo
	}
	lo = max(0, lo)
	hi = min(len(p.Rows)-1, hi)
	for i := lo; i <= hi; i++ {
		r := p.Rows[i]
		if r.header || r.it.kind == itUp {
			continue
		}
		next[r.it.key()] = true
	}
	p.Marked = next
}

func (p *PaneState) fixOff(listH int) {
	if listH < 1 {
		listH = 1
	}
	if p.Sel < 0 {
		p.Off = 0
		return
	}
	top := p.Sel
	if top > 0 && p.Rows[top-1].header {
		top--
	}
	if listPageScroll && listH >= 6 {
		// 軽い表示 (rdp.go): 端で半ページずつ送る (送るたびに一覧全体を書き直すので、回数を減らす)
		if p.Off > top {
			p.Off = max(0, top-listH/2)
		}
		if p.Sel >= p.Off+listH {
			p.Off = p.Sel - listH/2
		}
		p.Off = max(0, min(p.Off, max(0, len(p.Rows)-listH)))
		return
	}
	if p.Off > top {
		p.Off = top
	}
	if p.Sel >= p.Off+listH {
		p.Off = p.Sel - listH + 1
	}
	p.Off = max(0, min(p.Off, max(0, len(p.Rows)-1)))
}

func (p *PaneState) nearestItem(i int) int {
	i = max(i, 0)
	for j := i; j < len(p.Rows); j++ {
		if !p.Rows[j].header {
			return j
		}
	}
	for j := min(i, len(p.Rows)-1); j >= 0; j-- {
		if !p.Rows[j].header {
			return j
		}
	}
	return -1
}

// moveSel は項目を d 個ずつ上下に動かす (loopCursor が true なら上下端でループ)。
func (p *PaneState) moveSel(d int, loopCursor bool, listH int) {
	if p.Sel < 0 || len(p.Rows) == 0 {
		return
	}
	step := 1
	if d < 0 {
		step, d = -1, -d
	}
	cur := p.Sel
	for ; d > 0; d-- {
		n := cur + step
		for n >= 0 && n < len(p.Rows) && p.Rows[n].header {
			n += step
		}
		if n < 0 || n >= len(p.Rows) {
			if loopCursor && d == 1 {
				// 1 ステップ移動時は端から反対端へループする
				if step > 0 {
					cur = p.nearestItem(0)
				} else {
					for j := len(p.Rows) - 1; j >= 0; j-- {
						if !p.Rows[j].header {
							cur = j
							break
						}
					}
				}
			}
			break
		}
		cur = n
	}
	p.setSel(cur, listH)
}

func (p *PaneState) selectEdge(last bool, listH int) {
	if last {
		for i := len(p.Rows) - 1; i >= 0; i-- {
			if !p.Rows[i].header {
				p.setSel(i, listH)
				return
			}
		}
		return
	}
	p.setSel(p.nearestItem(0), listH)
}

// rebuildPaneRows はペインの Rows を組み立て直し、カーソル位置を維持する。
func (m *model) rebuildPaneRows(p *PaneState, listH int) {
	var rows []row
	filterActive := m.mode == ModeIncSearch && m.activePane() == p && m.incFilterMask && m.incQuery != ""
	var matchFn func(string) bool
	if filterActive {
		matchFn = defaultMigemo.compileMatcher(m.incQuery, m.incMigemo)
	}
	itemMatches := func(it item) bool {
		if p.Kind.IsDir() && it.kind != itUp && p.PathMask != "" && p.PathMask != "*" {
			if it.kind == itFile && !matchPathMask(it.name, p.PathMask) {
				return false
			}
		}
		if p.MarkMaskOnly && it.kind != itUp && !it.workSep {
			if _, ok := m.lookupBookmark(it); !ok {
				return false
			}
		}
		if filterActive && it.kind != itUp {
			return matchFn(it.searchText())
		}
		return true
	}

	switch p.Kind {
	case ProvFind, ProvGrep, ProvGitLog, ProvDupl:
		rows = append(rows, headerRow(p.Dir))
		if p.Loading {
			rows = append(rows, headerRow("  検索中…"))
		} else if p.Err != "" {
			rows = append(rows, headerRow("  エラー: "+p.Err))
		} else if len(p.Entries) == 0 {
			rows = append(rows, headerRow("  (一致する項目なし)"))
		}
		for _, it := range p.Entries {
			if itemMatches(it) {
				rows = append(rows, row{it: it})
			}
		}
	case ProvWork:
		rows = append(rows, headerRow(m.workListHeaderTitle()))
		entries := m.buildWorkListItems()
		p.Entries = entries
		if len(entries) == 0 {
			rows = append(rows, headerRow("  (ワークリストは空。Shift+W で登録 / :LoadWorkList で読込)"))
		}
		for _, it := range entries {
			if itemMatches(it) {
				rows = append(rows, row{it: it})
			}
		}
	case ProvTag:
		rows = append(rows, headerRow(p.Dir))
		entries := m.buildTagFindItems(p.TagQuery)
		p.Entries = entries
		if len(entries) == 0 {
			rows = append(rows, headerRow("  (一致するタグ付き項目なし)"))
		}
		for _, it := range entries {
			if itemMatches(it) {
				rows = append(rows, row{it: it})
			}
		}
	default: // ProvLocal / ProvRemote
		if hasParentDir(p.Dir, p.Machine) {
			upPath := parentDirPath(p.Dir, p.Machine)
			up := item{kind: itUp, machine: p.Machine, path: upPath, name: ".."}
			rows = append(rows, row{it: up})
		}
		switch {
		case p.Loading:
			rows = append(rows, headerRow("  読み込み中…"))
		case p.Err != "":
			rows = append(rows, headerRow("  読めない: "+p.Err))
		}
		for _, it := range p.Entries {
			if itemMatches(it) {
				rows = append(rows, row{it: it})
			}
		}
	}

	p.Rows = rows

	sel := -1
	if p.Pick == "first" {
		if !p.Loading {
			for i, r := range rows {
				if !r.header && r.it.kind != itUp {
					sel = i
					break
				}
			}
			p.Pick = ""
		}
	} else {
		key := p.SelKey
		if p.Pick != "" {
			key = p.Pick
		}
		for i, r := range rows {
			if r.header {
				continue
			}
			if sameKey(r.it.key(), key) || sameKey(r.it.path, key) || sameKey(r.it.machine+":"+r.it.path, key) {
				sel = i
				break
			}
		}
		if p.Pick != "" && !p.Loading {
			p.Pick = ""
		}
	}
	if sel < 0 {
		sel = p.nearestItem(p.Sel)
	}
	p.Sel = sel
	if sel >= 0 && sel < len(rows) && !rows[sel].header {
		p.SelKey = rows[sel].it.key()
	} else {
		p.Sel, p.SelKey = -1, ""
	}
	p.fixOff(listH)
}

func hasParentDir(dir, machine string) bool {
	if dir == "" {
		return false
	}
	if machine == "local" && runtime.GOOS == "windows" {
		clean := strings.TrimRight(dir, "/")
		if len(clean) == 2 && clean[1] == ':' {
			return false
		}
		if strings.HasPrefix(clean, "//wsl.localhost/") {
			parts := strings.Split(strings.TrimPrefix(clean, "//wsl.localhost/"), "/")
			return len(parts) > 1
		}
		return dirName(dir) != ""
	}
	return strings.TrimRight(dir, "/") != "" && strings.TrimRight(dir, "/") != "/"
}

func parentDirPath(dir, machine string) string {
	if machine == "local" && runtime.GOOS == "windows" {
		d := dirName(dir)
		if len(d) == 2 && d[1] == ':' {
			return d + "/"
		}
		if d == "" && len(dir) >= 2 && dir[1] == ':' {
			return dir[:2] + "/"
		}
		return d
	}
	p := path.Dir(strings.TrimRight(dir, "/"))
	if p == "." || p == "" {
		return "/"
	}
	return p
}

// paneRelationSymbol は左右ペインのパス関係記号 (＝ / ＞ / ＜ / ≒ / ≠) を返す。
func paneRelationSymbol(left, right *PaneState) string {
	if left.Kind != right.Kind || left.Machine != right.Machine {
		return "≠"
	}
	if left.Kind.IsVirtual() {
		if left.Dir == right.Dir {
			return "＝"
		}
		return "≠"
	}
	la := strings.TrimRight(left.Dir, "/")
	ra := strings.TrimRight(right.Dir, "/")
	if runtime.GOOS == "windows" && left.Machine == "local" {
		if strings.EqualFold(la, ra) {
			return "＝"
		}
		if under(ra, la) {
			return "＞"
		}
		if under(la, ra) {
			return "＜"
		}
		if strings.EqualFold(baseName(la), baseName(ra)) && baseName(la) != "" {
			return "≒"
		}
		return "≠"
	}
	if la == ra {
		return "＝"
	}
	if strings.HasPrefix(ra, la+"/") {
		return "＞"
	}
	if strings.HasPrefix(la, ra+"/") {
		return "＜"
	}
	if baseName(la) == baseName(ra) && baseName(la) != "" {
		return "≒"
	}
	return "≠"
}

// matchPathMask はセミコロン区切りグロブと '!' 除外 (例: "*.md;!README.md") に一致するか判定する。
func matchPathMask(name, mask string) bool {
	mask = strings.TrimSpace(mask)
	if mask == "" || mask == "*" {
		return true
	}
	lowName := strings.ToLower(name)
	var includes, excludes []string
	for _, tok := range strings.Split(mask, ";") {
		tok = strings.TrimSpace(tok)
		if tok == "" {
			continue
		}
		if strings.HasPrefix(tok, "!") {
			excludes = append(excludes, strings.ToLower(tok[1:]))
		} else {
			includes = append(includes, strings.ToLower(tok))
		}
	}
	for _, ex := range excludes {
		if ok, _ := filepath.Match(ex, lowName); ok {
			return false
		}
	}
	if len(includes) == 0 {
		return true
	}
	for _, inc := range includes {
		if ok, _ := filepath.Match(inc, lowName); ok {
			return true
		}
	}
	return false
}
