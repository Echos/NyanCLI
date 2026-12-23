package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
)

// WorkItem はワークリスト (@work) に登録された 1 エントリ。
type WorkItem struct {
	Machine   string `json:"machine,omitempty"`
	Path      string `json:"path"`
	Alias     string `json:"alias,omitempty"`
	Separator bool   `json:"separator,omitempty"`
	IsDir     bool   `json:"is_dir,omitempty"`
}

// WorkListDoc は <Root>/state/worklists/<name>.json に保存するワークリスト実体。
type WorkListDoc struct {
	Name         string     `json:"name"`
	ImportedFrom string     `json:"imported_from,omitempty"`
	UpdatedAt    time.Time  `json:"updated_at"`
	Items        []WorkItem `json:"items"`
}

func workListsDir(root string) string {
	if root == "" {
		if uc := userHomeDir(); uc != "" {
			return filepath.Join(uc, "worklists")
		}
		return filepath.Join(os.TempDir(), "nyancli-worklists")
	}
	return filepath.Join(filepath.FromSlash(root), "state", "worklists")
}

func sanitizeWorkListName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return ""
	}
	var sb strings.Builder
	for _, r := range name {
		switch {
		case r == '/' || r == '\\' || r == ':' || r == '*' || r == '?' || r == '"' || r == '<' || r == '>' || r == '|':
			sb.WriteByte('_')
		default:
			sb.WriteRune(r)
		}
	}
	s := strings.TrimSpace(sb.String())
	if s == "." || s == ".." {
		return ""
	}
	return s
}

func workListFilePath(root, name string) string {
	safe := sanitizeWorkListName(name)
	if safe == "" {
		safe = "default"
	}
	return filepath.Join(workListsDir(root), safe+".json")
}

func listSavedWorkLists(root string) []string {
	dir := workListsDir(root)
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var names []string
	for _, e := range ents {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".json") {
			continue
		}
		names = append(names, strings.TrimSuffix(e.Name(), filepath.Ext(e.Name())))
	}
	sort.Strings(names)
	return names
}

// parseNyanFiWorkList は NyanFi の .nwl (WORKLIST.nwl 等) 本文を取り込む。
// 書式:
//
//	\t-             -> セパレータ
//	path\talias     -> エイリアス付き項目
//	path            -> 通常項目
func parseNyanFiWorkList(text string) []WorkItem {
	text = strings.TrimPrefix(text, "\xef\xbb\xbf")
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	var out []WorkItem
	for _, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if tab := strings.IndexByte(line, '\t'); tab >= 0 {
			left := strings.TrimSpace(line[:tab])
			right := strings.TrimSpace(line[tab+1:])
			if left == "" && right == "-" {
				out = append(out, WorkItem{Separator: true, Alias: "-"})
				continue
			}
			if left == "" {
				continue
			}
			p := normalizeWorkItemPath("local", left)
			out = append(out, WorkItem{
				Machine: "local",
				Path:    p,
				Alias:   right,
				IsDir:   strings.HasSuffix(strings.ReplaceAll(left, "\\", "/"), "/") || isDir(p),
			})
			continue
		}
		trimmed := strings.TrimSpace(line)
		p := normalizeWorkItemPath("local", trimmed)
		out = append(out, WorkItem{
			Machine: "local",
			Path:    p,
			IsDir:   strings.HasSuffix(strings.ReplaceAll(trimmed, "\\", "/"), "/") || isDir(p),
		})
	}
	return out
}

func normalizeWorkItemPath(machine, p string) string {
	if machine == "" || machine == "local" {
		np := normLocal(p)
		if len(np) > 3 && strings.HasSuffix(np, "/") {
			np = strings.TrimRight(np, "/")
		}
		return np
	}
	return strings.TrimRight(strings.ReplaceAll(strings.TrimSpace(p), "\\", "/"), "/")
}

// loadNyanFiWorkListFile は外部の .nwl ファイルを読み取り専用で取り込み、WorkListDoc を返す。
func loadNyanFiWorkListFile(nwlPath string) (WorkListDoc, error) {
	b, err := os.ReadFile(filepath.FromSlash(nwlPath))
	if err != nil {
		return WorkListDoc{}, err
	}
	text, _, ok := decodeText(b, false)
	if !ok {
		text = string(b)
	}
	base := strings.TrimSuffix(filepath.Base(nwlPath), filepath.Ext(nwlPath))
	if base == "" || strings.EqualFold(base, "WORKLIST") {
		base = "default"
	}
	return WorkListDoc{
		Name:         base,
		ImportedFrom: filepath.ToSlash(nwlPath),
		UpdatedAt:    time.Now(),
		Items:        parseNyanFiWorkList(text),
	}, nil
}

func loadWorkListDoc(root, name string) (WorkListDoc, error) {
	p := workListFilePath(root, name)
	b, err := os.ReadFile(p)
	if err != nil {
		return WorkListDoc{Name: name}, err
	}
	var doc WorkListDoc
	if err := json.Unmarshal(b, &doc); err != nil {
		return WorkListDoc{}, err
	}
	if doc.Name == "" {
		doc.Name = name
	}
	for i := range doc.Items {
		if doc.Items[i].Machine == "" {
			doc.Items[i].Machine = "local"
		}
		if !doc.Items[i].Separator {
			doc.Items[i].Path = normalizeWorkItemPath(doc.Items[i].Machine, doc.Items[i].Path)
		}
	}
	return doc, nil
}

func saveWorkListDoc(root string, doc *WorkListDoc) error {
	if doc == nil {
		return nil
	}
	if strings.TrimSpace(doc.Name) == "" {
		return fmt.Errorf("ワークリスト名が未設定")
	}
	doc.UpdatedAt = time.Now()
	b, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomicTextFile(workListFilePath(root, doc.Name), string(b)+"\n")
}

func (m *model) initWorkList() {
	doc, err := loadWorkListDoc(m.cfg.Root, "default")
	if err != nil {
		doc = WorkListDoc{Name: "default"}
	}
	m.workList = doc
	m.workDirty = false
}

func (m *model) workListHeaderTitle() string {
	name := m.workList.Name
	if name == "" {
		name = "(無名・未保存)"
	}
	dirty := ""
	if m.workDirty {
		dirty = " *"
	}
	return fmt.Sprintf("ワークリスト (@work:%s%s) [%d件]", name, dirty, len(m.workList.Items))
}

func (m *model) buildWorkListItems() []item {
	out := make([]item, 0, len(m.workList.Items))
	for i, wi := range m.workList.Items {
		if wi.Separator {
			out = append(out, item{
				kind:    itFile,
				machine: "local",
				path:    fmt.Sprintf("__sep__%d", i),
				name:    "────────────────────",
				workIdx: i,
				workSep: true,
				noEnter: true,
			})
			continue
		}
		mach := wi.Machine
		if mach == "" {
			mach = "local"
		}
		k := itFile
		if wi.IsDir {
			k = itDir
		}
		base := baseName(wi.Path)
		if base == "" {
			base = wi.Path
		}
		it := item{
			kind:    k,
			machine: mach,
			path:    wi.Path,
			name:    base,
			alias:   wi.Alias,
			workIdx: i,
			tags:    m.itemTagNames(mach, wi.Path),
		}
		if mach == "local" {
			if fi, err := os.Stat(filepath.FromSlash(wi.Path)); err != nil {
				it.missing = true
			} else {
				if fi.IsDir() {
					it.kind = itDir
				} else {
					it.kind = itFile
				}
				it.size = fi.Size()
				it.mtime = fi.ModTime()
				it.hasStat = true
			}
		}
		out = append(out, it)
	}
	return out
}

func (m *model) refreshWorkListPanes() {
	t := m.activeTab()
	for i := range t.Panes {
		if t.Panes[i].Kind == ProvWork {
			t.Panes[i].Dir = m.workListPaneURI()
			t.Panes[i].WorkListName = m.workList.Name
			m.rebuildPaneRows(&t.Panes[i], m.listHeight())
		}
	}
}

func (m *model) workListPaneURI() string {
	if m.workList.Name == "" || m.workList.Name == "default" {
		return "@work"
	}
	return "@work:" + m.workList.Name
}

// openOrToggleWorkList は WorkList コマンドを実行する (再実行・別名・OP・RL・DI 対応)。
func (m *model) openOrToggleWorkList(useOpp, reload, delInvalid bool) tea.Cmd {
	target := m.activePane()
	other := m.oppositePane()
	if useOpp {
		target = other
		other = m.activePane()
	}

	if reload {
		if m.workList.Name != "" {
			if doc, err := loadWorkListDoc(m.cfg.Root, m.workList.Name); err == nil {
				m.workList = doc
				m.workDirty = false
			}
		}
		m.setStatus("ワークリストを再読込した", false)
		m.rebuildPaneRows(target, m.listHeight())
		if target.Kind == ProvWork {
			return m.ensurePreview()
		}
	}

	if delInvalid {
		removed := m.pruneWorkListInvalid()
		m.setStatus(fmt.Sprintf("無効なワークリスト項目を %d件 削除した", removed), false)
		m.refreshWorkListPanes()
		return m.ensurePreview()
	}

	// トグル: すでに表示中なら元のフォルダへ戻る
	if target.Kind == ProvWork {
		return m.returnFromVirtualPane(target)
	}
	// 反対側がワークリストなら通常フォルダへ戻してからカレント側を開く
	if other.Kind == ProvWork {
		_ = m.returnFromVirtualPane(other)
	}

	prev := *target.returnState(target.SelKey)
	target.Return = &prev
	target.WorkListName = m.workList.Name
	return m.openPaneLocation(target, ProvWork, "local", m.workListPaneURI(), "first")
}

func (m *model) returnFromVirtualPane(p *PaneState) tea.Cmd {
	if p == nil {
		return nil
	}
	if p.Return != nil {
		ret := *p.Return
		p.Return = nil
		return m.openReturn(p, ret)
	}
	return m.openPaneLocation(p, ProvLocal, "local", startDir(""), "")
}

func (m *model) openHomeWorkList() tea.Cmd {
	doc, err := loadWorkListDoc(m.cfg.Root, "default")
	if err != nil {
		doc = WorkListDoc{Name: "default"}
	}
	m.workList = doc
	m.workDirty = false
	ap := m.activePane()
	if ap.Kind != ProvWork {
		ap.Return = ap.returnState(ap.SelKey)
	}
	if m.mode != ModeFiler {
		m.setMode(ModeFiler)
	}
	m.setStatus("ホームワークリストを開いた", false)
	return m.openPaneLocation(ap, ProvWork, "local", "@work", "first")
}

func (m *model) startNewWorkList() tea.Cmd {
	m.autoSaveNamedWorkList()
	m.workList = WorkListDoc{Name: "", Items: nil, UpdatedAt: time.Now()}
	m.workDirty = false
	ap := m.activePane()
	if ap.Kind != ProvWork {
		ap.Return = ap.returnState(ap.SelKey)
	}
	if m.mode != ModeFiler {
		m.setMode(ModeFiler)
	}
	m.setStatus("新規ワークリスト (未保存: SaveAsWorkList で名前を付けて保存)", false)
	return m.openPaneLocation(ap, ProvWork, "local", "@work", "first")
}

func (m *model) autoSaveNamedWorkList() {
	if m.workDirty && m.workList.Name != "" && !m.cfg.DryRun {
		_ = saveWorkListDoc(m.cfg.Root, &m.workList)
		m.workDirty = false
	}
}

// loadWorkListByArg はファイル (.nwl/.json) または保存済みリスト名・ディレクトリを指定して読み込む。
func (m *model) loadWorkListByArg(arg string) tea.Cmd {
	arg = strings.TrimSpace(arg)
	if arg == "" {
		return m.openWorkListPickerOverlay()
	}
	p := normLocal(arg)
	// 保存済み名で探す
	if !strings.ContainsAny(p, `/\`) && !strings.HasSuffix(strings.ToLower(p), ".nwl") && !strings.HasSuffix(strings.ToLower(p), ".json") {
		if doc, err := loadWorkListDoc(m.cfg.Root, p); err == nil {
			m.autoSaveNamedWorkList()
			m.workList = doc
			m.workDirty = false
			return m.showLoadedWorkList("ワークリスト読込: " + doc.Name)
		}
	}
	if isDir(p) {
		return m.openWorkListFromDirPicker(p)
	}
	ext := strings.ToLower(filepath.Ext(p))
	if ext == ".nwl" {
		doc, err := loadNyanFiWorkListFile(p)
		if err != nil {
			m.setStatus("NyanFi ワークリスト取込失敗: "+err.Error(), true)
			return nil
		}
		m.autoSaveNamedWorkList()
		// 既定名 conflict を避けて取り込んだ名前で独自形式として保存可能にする (元 .nwl は変更しない)
		if !m.cfg.DryRun {
			_ = saveWorkListDoc(m.cfg.Root, &doc)
		}
		m.workList = doc
		m.workDirty = false
		return m.showLoadedWorkList(fmt.Sprintf(".nwl から %d件 取り込んだ (独自形式 %s.json として保持)", len(doc.Items), doc.Name))
	}
	b, err := os.ReadFile(filepath.FromSlash(p))
	if err != nil {
		m.setStatus("ワークリスト読込失敗: "+err.Error(), true)
		return nil
	}
	var doc WorkListDoc
	if err := json.Unmarshal(b, &doc); err != nil {
		// プレーンテキスト・.nwl 書式フォールバック
		doc = WorkListDoc{
			Name:         strings.TrimSuffix(filepath.Base(p), filepath.Ext(p)),
			ImportedFrom: p,
			Items:        parseNyanFiWorkList(string(b)),
		}
	}
	if doc.Name == "" {
		doc.Name = "default"
	}
	m.autoSaveNamedWorkList()
	m.workList = doc
	m.workDirty = false
	return m.showLoadedWorkList(fmt.Sprintf("ワークリスト読込 (%s: %d件)", doc.Name, len(doc.Items)))
}

func (m *model) showLoadedWorkList(msg string) tea.Cmd {
	ap := m.activePane()
	if ap.Kind != ProvWork {
		ap.Return = ap.returnState(ap.SelKey)
	}
	if m.mode != ModeFiler {
		m.setMode(ModeFiler)
	}
	m.setStatus(msg, false)
	return m.openPaneLocation(ap, ProvWork, "local", m.workListPaneURI(), "first")
}

func (m *model) openWorkListPickerOverlay() tea.Cmd {
	names := listSavedWorkLists(m.cfg.Root)
	items := make([]choiceItem, 0, len(names))
	for _, n := range names {
		doc, err := loadWorkListDoc(m.cfg.Root, n)
		sub := ""
		if err == nil {
			sub = fmt.Sprintf("%d件 (%s)", len(doc.Items), doc.UpdatedAt.Format("01/02 15:04"))
		}
		items = append(items, choiceItem{Label: n, Sub: sub, Payload: n})
	}
	m.ov = overlayState{
		kind:     ovWorkListLoad,
		title:    "ワークリストを開く (Enter:読込 / n:.nwlパス入力 / d:削除)",
		items:    items,
		allItems: items,
		listKind: "worklist",
		input:    newOverlayInput("絞込: ", "名前で絞り込み", ""),
	}
	return nil
}

func (m *model) openWorkListFromDirPicker(dir string) tea.Cmd {
	ents, err := os.ReadDir(filepath.FromSlash(dir))
	if err != nil {
		m.setStatus("フォルダを読めない: "+err.Error(), true)
		return nil
	}
	var items []choiceItem
	for _, e := range ents {
		if e.IsDir() {
			continue
		}
		ext := strings.ToLower(filepath.Ext(e.Name()))
		if ext == ".nwl" || ext == ".json" {
			full := filepath.ToSlash(filepath.Join(filepath.FromSlash(dir), e.Name()))
			items = append(items, choiceItem{Label: e.Name(), Sub: full, Payload: full})
		}
	}
	m.ov = overlayState{
		kind:     ovWorkListLoad,
		title:    "ワークリスト選択 (" + dir + ")",
		items:    items,
		allItems: items,
		listKind: "worklist",
		input:    newOverlayInput("絞込: ", "ファイル名", ""),
	}
	return nil
}

func (m *model) saveCurrentWorkList(argName string) tea.Cmd {
	name := strings.TrimSpace(argName)
	if name != "" {
		m.workList.Name = name
	}
	if strings.TrimSpace(m.workList.Name) == "" {
		return m.openSaveAsWorkListOverlay(false)
	}
	if m.cfg.DryRun {
		m.setStatus("[dry-run] ワークリスト保存: "+m.workList.Name, false)
		return nil
	}
	if err := saveWorkListDoc(m.cfg.Root, &m.workList); err != nil {
		m.setStatus("ワークリスト保存失敗: "+err.Error(), true)
		return nil
	}
	m.workDirty = false
	m.refreshWorkListPanes()
	m.setStatus(fmt.Sprintf("ワークリストを保存した (%s.json, %d件)", m.workList.Name, len(m.workList.Items)), false)
	return nil
}

func (m *model) openSaveAsWorkListOverlay(fromCurrentList bool) tea.Cmd {
	purpose := inpSaveWorkList
	title := "ワークリストに名前を付けて保存"
	if fromCurrentList {
		// 現在のペイン項目 (仮想リスト除く、または @find / @work 以外のファイル一覧) を取り込む
		ap := m.activePane()
		if ap.Kind == ProvWork {
			m.setStatus("この仮想リストからは _FL 保存できない", true)
			return nil
		}
		var captured []item
		for _, r := range ap.Rows {
			if !r.header && r.it.kind != itUp {
				captured = append(captured, r.it)
			}
		}
		m.ov = overlayState{
			kind:       ovInput,
			title:      title + " (現在の一覧から)",
			input:      newOverlayInput("名前: ", "例: projenyancli", ""),
			inpPurpose: purpose,
			cnfItems:   captured,
		}
		return textinput.Blink
	}
	def := m.workList.Name
	if def == "" {
		def = "work"
	}
	return m.openTextInput(title, "名前: ", "例: work", def, purpose)
}

func (m *model) commitSaveAsWorkList(name string, fromItems []item) tea.Cmd {
	name = sanitizeWorkListName(name)
	if name == "" {
		m.setStatus("有効なワークリスト名を指定してください", true)
		return nil
	}
	if len(fromItems) > 0 {
		var witems []WorkItem
		for _, it := range fromItems {
			witems = append(witems, WorkItem{
				Machine: it.machine,
				Path:    normalizeWorkItemPath(it.machine, it.path),
				IsDir:   it.kind == itDir,
			})
		}
		m.workList = WorkListDoc{Name: name, Items: witems}
	} else {
		m.workList.Name = name
	}
	return m.saveCurrentWorkList(name)
}

// addItemsToWorkList は項目群をアクティブなワークリストへ追記する (重複はスキップ)。
func (m *model) addItemsToWorkList(items []item) int {
	if len(items) == 0 {
		return 0
	}
	if m.workList.Name == "" && len(m.workList.Items) == 0 {
		m.workList.Name = "default"
	}
	seen := make(map[string]bool, len(m.workList.Items))
	for _, wi := range m.workList.Items {
		if wi.Separator {
			continue
		}
		seen[wi.Machine+"\x00"+canonComparePath(wi.Path)] = true
	}
	added := 0
	for _, it := range items {
		if it.kind == itUp || it.workSep || it.inZip() {
			continue
		}
		mach := it.machine
		if mach == "" {
			mach = "local"
		}
		np := normalizeWorkItemPath(mach, it.path)
		k := mach + "\x00" + canonComparePath(np)
		if seen[k] {
			continue
		}
		seen[k] = true
		m.workList.Items = append(m.workList.Items, WorkItem{
			Machine: mach,
			Path:    np,
			IsDir:   it.kind == itDir,
		})
		added++
	}
	if added > 0 {
		m.workDirty = true
		if m.workList.Name != "" && !m.cfg.DryRun {
			_ = saveWorkListDoc(m.cfg.Root, &m.workList)
			m.workDirty = false
		}
		m.refreshWorkListPanes()
	}
	return added
}

func (m *model) sendToWorkListCmd() tea.Cmd {
	ap := m.activePane()
	var items []item
	if m.mode == ModeImageViewer {
		for _, it := range m.iv.Items {
			if ap.Marked[it.key()] {
				items = append(items, it)
			}
		}
		if len(items) == 0 {
			if cur := m.iv.current(); cur != nil {
				items = []item{*cur}
			}
		}
	} else {
		items = ap.targetItems()
	}
	if len(items) == 0 {
		m.setStatus("ワークリストへ送る項目が選ばれていない", true)
		return nil
	}
	if m.cfg.DryRun {
		m.setStatus(fmt.Sprintf("[dry-run] ワークリストへ登録 %d件", len(items)), false)
		return nil
	}
	added := m.addItemsToWorkList(items)
	if added == 0 {
		m.setStatus("すでにすべてワークリストに登録済み", false)
		return nil
	}
	ap.clearMarks()
	m.addOpLog(fmt.Sprintf("SendToWorkList %d件", added))
	m.setStatus(fmt.Sprintf("ワークリスト (%s) に %d件 登録した", m.workList.Name, added), false)
	return nil
}

// selWorkItem は現在のファイル一覧 (またはイメージビューア) からワークリスト登録済み項目を選択する。
func (m *model) selWorkItem() tea.Cmd {
	reg := make(map[string]bool, len(m.workList.Items))
	for _, wi := range m.workList.Items {
		if wi.Separator {
			continue
		}
		mach := wi.Machine
		if mach == "" {
			mach = "local"
		}
		reg[mach+"\x00"+canonComparePath(wi.Path)] = true
	}
	ap := m.activePane()
	cnt := 0
	if m.mode == ModeImageViewer {
		for _, it := range m.iv.Items {
			if reg[it.machine+"\x00"+canonComparePath(it.path)] {
				ap.Marked[it.key()] = true
				cnt++
			}
		}
	} else {
		for _, r := range ap.Rows {
			if r.header || r.it.kind == itUp || r.it.workSep {
				continue
			}
			if reg[r.it.machine+"\x00"+canonComparePath(r.it.path)] {
				ap.Marked[r.it.key()] = true
				cnt++
			}
		}
	}
	m.setStatus(fmt.Sprintf("ワークリスト登録項目を %d件 選択した", cnt), false)
	return nil
}

func (m *model) requireWorkListPane(action string) (*PaneState, *item, bool) {
	ap := m.activePane()
	if ap.Kind != ProvWork {
		m.setStatus(action+" はワークリスト (@work) の中で使います", true)
		return nil, nil, false
	}
	it := ap.currentItem()
	if it == nil || it.workIdx < 0 || it.workIdx >= len(m.workList.Items) {
		m.setStatus("対象のワークリスト項目がない", true)
		return nil, nil, false
	}
	return ap, it, true
}

func (m *model) startSetAlias(arg string) tea.Cmd {
	_, it, ok := m.requireWorkListPane("SetAlias")
	if !ok {
		return nil
	}
	if arg != "" {
		return m.applySetAlias(it.workIdx, arg)
	}
	wi := m.workList.Items[it.workIdx]
	return m.openTextInput("エイリアス設定 (空欄で解除)", "別名: ", wi.Path, wi.Alias, inpSetAlias)
}

func (m *model) applySetAlias(idx int, alias string) tea.Cmd {
	if idx < 0 || idx >= len(m.workList.Items) {
		return nil
	}
	m.workList.Items[idx].Alias = strings.TrimSpace(alias)
	m.workDirty = true
	if m.workList.Name != "" && !m.cfg.DryRun {
		_ = saveWorkListDoc(m.cfg.Root, &m.workList)
		m.workDirty = false
	}
	m.refreshWorkListPanes()
	if m.workList.Items[idx].Alias == "" {
		m.setStatus("エイリアスを解除した", false)
	} else {
		m.setStatus("エイリアスを設定した: "+m.workList.Items[idx].Alias, false)
	}
	return nil
}

func (m *model) insWorkSeparator() tea.Cmd {
	ap := m.activePane()
	if ap.Kind != ProvWork {
		m.setStatus("InsSeparator はワークリスト (@work) の中で使います", true)
		return nil
	}
	idx := len(m.workList.Items)
	if it := ap.currentItem(); it != nil && it.workIdx >= 0 && it.workIdx <= len(m.workList.Items) {
		idx = it.workIdx
	}
	sep := WorkItem{Separator: true, Alias: "-"}
	items := m.workList.Items
	items = append(items, WorkItem{})
	copy(items[idx+1:], items[idx:])
	items[idx] = sep
	m.workList.Items = items
	m.workDirty = true
	if m.workList.Name != "" && !m.cfg.DryRun {
		_ = saveWorkListDoc(m.cfg.Root, &m.workList)
		m.workDirty = false
	}
	ap.Sort = SortNone
	m.rebuildPaneRows(ap, m.listHeight())
	m.setStatus("セパレータを挿入した", false)
	return nil
}

func (m *model) moveWorkItemStep(delta int) tea.Cmd {
	ap, it, ok := m.requireWorkListPane("WorkItemUP/Down")
	if !ok {
		return nil
	}
	// 複数選択があれば選択順を維持して 1 ステップ移動、なければカーソル項目を移動
	selSet := map[int]bool{}
	for _, r := range ap.Rows {
		if !r.header && r.it.kind != itUp && ap.Marked[r.it.key()] && r.it.workIdx >= 0 && r.it.workIdx < len(m.workList.Items) {
			selSet[r.it.workIdx] = true
		}
	}
	hadMultiSel := len(selSet) > 1
	if len(selSet) == 0 {
		selSet[it.workIdx] = true
	}
	n := len(m.workList.Items)
	moved := false
	focusIdx := it.workIdx
	if delta < 0 {
		for i := 1; i < n; i++ {
			if selSet[i] && !selSet[i-1] {
				m.workList.Items[i-1], m.workList.Items[i] = m.workList.Items[i], m.workList.Items[i-1]
				delete(selSet, i)
				selSet[i-1] = true
				if i == focusIdx {
					focusIdx = i - 1
				}
				moved = true
			}
		}
	} else if delta > 0 {
		for i := n - 2; i >= 0; i-- {
			if selSet[i] && !selSet[i+1] {
				m.workList.Items[i+1], m.workList.Items[i] = m.workList.Items[i], m.workList.Items[i+1]
				delete(selSet, i)
				selSet[i+1] = true
				if i == focusIdx {
					focusIdx = i + 1
				}
				moved = true
			}
		}
	}
	if !moved {
		return nil
	}
	ap.Sort = SortNone
	m.workDirty = true
	if m.workList.Name != "" && !m.cfg.DryRun {
		_ = saveWorkListDoc(m.cfg.Root, &m.workList)
		m.workDirty = false
	}
	ap.clearMarks()
	m.rebuildPaneRows(ap, m.listHeight())
	// 移動先へカーソル＆選択を追従
	for ri, r := range ap.Rows {
		if !r.header && r.it.workIdx == focusIdx {
			ap.setSel(ri, m.listHeight())
		}
		if !r.header && hadMultiSel && selSet[r.it.workIdx] {
			ap.Marked[r.it.key()] = true
		}
	}
	return m.ensurePreview()
}

func (m *model) moveSelectedWorkItemsToCursor() tea.Cmd {
	ap, it, ok := m.requireWorkListPane("WorkItemMove")
	if !ok {
		return nil
	}
	selSet := map[int]bool{}
	for _, r := range ap.Rows {
		if !r.header && r.it.kind != itUp && ap.Marked[r.it.key()] && r.it.workIdx >= 0 && r.it.workIdx < len(m.workList.Items) {
			selSet[r.it.workIdx] = true
		}
	}
	if len(selSet) == 0 {
		m.setStatus("移動する項目を選択 (Space) してから実行してください", false)
		return nil
	}
	cursorWi := m.workList.Items[it.workIdx]
	var selected, remaining []WorkItem
	for i, wi := range m.workList.Items {
		if selSet[i] {
			selected = append(selected, wi)
		} else {
			remaining = append(remaining, wi)
		}
	}
	insertAt := len(remaining)
	if !selSet[it.workIdx] {
		for idx, wi := range remaining {
			if wi == cursorWi {
				insertAt = idx
				break
			}
		}
	}
	out := make([]WorkItem, 0, len(m.workList.Items))
	out = append(out, remaining[:insertAt]...)
	out = append(out, selected...)
	out = append(out, remaining[insertAt:]...)
	m.workList.Items = out
	ap.Sort = SortNone
	m.workDirty = true
	if m.workList.Name != "" && !m.cfg.DryRun {
		_ = saveWorkListDoc(m.cfg.Root, &m.workList)
		m.workDirty = false
	}
	ap.clearMarks()
	m.rebuildPaneRows(ap, m.listHeight())
	m.setStatus(fmt.Sprintf("%d件 をカーソル位置へ移動した", len(selected)), false)
	return m.ensurePreview()
}

func (m *model) pruneWorkListInvalid() int {
	var kept []WorkItem
	removed := 0
	for _, wi := range m.workList.Items {
		if wi.Separator {
			kept = append(kept, wi)
			continue
		}
		if (wi.Machine == "" || wi.Machine == "local") && !fileExists(wi.Path) && !isDir(wi.Path) {
			removed++
			continue
		}
		kept = append(kept, wi)
	}
	if removed > 0 {
		m.workList.Items = kept
		m.workDirty = true
		if m.workList.Name != "" && !m.cfg.DryRun {
			_ = saveWorkListDoc(m.cfg.Root, &m.workList)
			m.workDirty = false
		}
	}
	return removed
}

func (m *model) updateWorkListPath(machine, oldPath, newPath string, isDirMoved bool) {
	if machine == "" {
		machine = "local"
	}
	changed := false
	for i := range m.workList.Items {
		wi := &m.workList.Items[i]
		if wi.Separator || (wi.Machine != "" && wi.Machine != machine) {
			continue
		}
		if updated, ok := rewriteMovedPath(wi.Path, oldPath, newPath, isDirMoved); ok {
			wi.Path = updated
			changed = true
		}
	}
	if changed && m.workList.Name != "" && !m.cfg.DryRun {
		_ = saveWorkListDoc(m.cfg.Root, &m.workList)
	}
}
