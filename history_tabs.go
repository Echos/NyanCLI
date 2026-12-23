package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// --- 閲覧・編集・最近のファイル履歴 ---
// 保存は history.json (history_store.go)

// ItemHistRecord は閲覧/編集/最近使った項目の履歴 1 件。
type ItemHistRecord struct {
	Kind    int       `json:"kind"` // itFile / itDir
	Machine string    `json:"machine,omitempty"`
	Path    string    `json:"path"`
	Name    string    `json:"name"`
	At      time.Time `json:"at"`
}

func pushHistItem(list []ItemHistRecord, rec ItemHistRecord, n int) []ItemHistRecord {
	if rec.Machine == "" {
		rec.Machine = "local"
	}
	if rec.Machine == "local" {
		rec.Path = normalizeWorkItemPath("local", rec.Path)
	}
	if rec.Path == "" {
		return list
	}
	if rec.Name == "" {
		rec.Name = baseName(rec.Path)
	}
	if rec.At.IsZero() {
		rec.At = time.Now()
	}
	key := makeItemRecordKey(rec.Machine, rec.Path)
	out := make([]ItemHistRecord, 0, len(list)+1)
	out = append(out, rec)
	for _, old := range list {
		if makeItemRecordKey(old.Machine, old.Path) == key {
			continue
		}
		out = append(out, old)
	}
	return headN(out, n)
}

func (m *model) recordViewHistory(it item) {
	if it.path == "" || it.kind != itFile {
		return
	}
	rec := ItemHistRecord{Kind: it.kind, Machine: it.machine, Path: it.path, Name: it.name, At: time.Now()}
	n := m.historyMax()
	m.updateHistory(func(d *filerHistoryDoc) {
		d.View = pushHistItem(d.View, rec, n)
		d.Recent = pushHistItem(d.Recent, rec, n)
	})
}

func (m *model) recordEditHistory(it item) {
	if it.path == "" || it.kind != itFile {
		return
	}
	rec := ItemHistRecord{Kind: it.kind, Machine: it.machine, Path: it.path, Name: it.name, At: time.Now()}
	n := m.historyMax()
	m.updateHistory(func(d *filerHistoryDoc) {
		d.Edit = pushHistItem(d.Edit, rec, n)
		d.Recent = pushHistItem(d.Recent, rec, n)
	})
}

func (m *model) openItemHistoryOverlay(kind string, focusFilter, clearAll, pruneBroken bool) tea.Cmd {
	m.syncHistoryFromFile() // もう 1 つのファイラーが足した履歴も出す
	switch kind {
	case "view":
		if clearAll {
			m.updateHistory(func(d *filerHistoryDoc) { d.View = nil })
			m.setStatus("閲覧履歴をすべて消去した", false)
			return nil
		}
	case "edit":
		if clearAll {
			m.updateHistory(func(d *filerHistoryDoc) { d.Edit = nil })
			m.setStatus("編集履歴をすべて消去した", false)
			return nil
		}
	case "recent":
		if clearAll {
			m.updateHistory(func(d *filerHistoryDoc) { d.Recent = nil })
			m.setStatus("最近使った項目履歴を消去した", false)
			return nil
		}
		if pruneBroken {
			// 消すものはいまのメモリの履歴で決める (変更はファイルにも当てるため、中で数えない)
			gone := map[string]bool{}
			for _, rec := range m.recentHistory {
				if (rec.Machine == "" || rec.Machine == "local") && !fileExists(rec.Path) && !isDir(rec.Path) {
					gone[makeItemRecordKey(rec.Machine, rec.Path)] = true
				}
			}
			removed := len(gone)
			m.updateHistory(func(d *filerHistoryDoc) {
				var kept []ItemHistRecord
				for _, rec := range d.Recent {
					if !gone[makeItemRecordKey(rec.Machine, rec.Path)] {
						kept = append(kept, rec)
					}
				}
				d.Recent = kept
			})
			m.setStatus(fmt.Sprintf("リンク切れの履歴を %d件 整理した", removed), false)
			return nil
		}
	}

	var title string
	switch kind {
	case "view":
		title = "閲覧履歴 ViewHistory (Enter:ビューア / Space:移動 / /:絞込 / d:削除 / C:全消去)"
	case "edit":
		title = "編集履歴 EditHistory (Enter:編集 / Space:移動 / /:絞込 / d:削除 / C:全消去)"
	default:
		title = "最近使った項目 RecentList (Enter:開く / Space:移動 / /:絞込 / d:削除 / B:リンク切れ整理)"
	}

	m.ov = overlayState{
		kind:          ovItemHist,
		title:         title,
		listKind:      kind,
		listFiltering: focusFilter,
		input:         newOverlayInput("絞込: ", "パス・ファイル名で検索", ""),
	}
	if !focusFilter {
		m.ov.input.Blur()
	}
	m.refreshOverlayItems()
	// この PC のファイルが在るかは裏で調べ、分かったら「無い」の印を付ける (history_store.go)
	var paths []string
	for _, it := range m.ov.items {
		if r, ok := it.Payload.(ItemHistRecord); ok && (r.Machine == "" || r.Machine == "local") {
			paths = append(paths, r.Path)
		}
	}
	check := m.checkHistMissingCmd(paths)
	if focusFilter {
		return tea.Batch(textinput.Blink, check)
	}
	return check
}

func (m *model) collectRecentRecords() []ItemHistRecord {
	merged := make([]ItemHistRecord, 0, len(m.recentHistory)+32)
	seen := map[string]bool{}
	add := func(r ItemHistRecord) {
		if r.Path == "" {
			return
		}
		if r.Machine == "" {
			r.Machine = "local"
		}
		k := makeItemRecordKey(r.Machine, r.Path)
		if seen[k] {
			return
		}
		seen[k] = true
		merged = append(merged, r)
	}
	for _, r := range m.recentHistory {
		add(r)
	}
	if runtime.GOOS == "windows" {
		if appData := os.Getenv("APPDATA"); appData != "" {
			recentDir := filepath.Join(appData, "Microsoft", "Windows", "Recent")
			for _, r := range scanWindowsRecentLnk(recentDir, 50) {
				add(r)
			}
		}
	}
	return merged
}

func scanWindowsRecentLnk(dir string, limit int) []ItemHistRecord {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	type lnkInfo struct {
		path string
		mod  time.Time
	}
	var lnks []lnkInfo
	for _, e := range ents {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".lnk") {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			continue
		}
		lnks = append(lnks, lnkInfo{path: filepath.Join(dir, e.Name()), mod: fi.ModTime()})
	}
	sort.Slice(lnks, func(i, j int) bool { return lnks[i].mod.After(lnks[j].mod) })
	var out []ItemHistRecord
	for _, l := range lnks {
		if len(out) >= limit {
			break
		}
		b, err := os.ReadFile(l.path)
		if err != nil {
			continue
		}
		target := parseWinShellLnkTarget(b)
		if target == "" {
			continue
		}
		target = normalizeWorkItemPath("local", target)
		k := itFile
		if fi, err := os.Stat(filepath.FromSlash(target)); err != nil {
			continue
		} else if fi.IsDir() {
			k = itDir
		}
		out = append(out, ItemHistRecord{
			Kind:    k,
			Machine: "local",
			Path:    target,
			Name:    baseName(target),
			At:      l.mod,
		})
	}
	return out
}

// --- ディレクトリスタック (PushDir / PopDir / DirStack) ---

func (m *model) pushDirCmd(useOpp bool) tea.Cmd {
	p := m.activePane()
	if useOpp {
		p = m.oppositePane()
	}
	if p.Kind.IsVirtual() {
		m.setStatus("仮想リストはディレクトリスタックに積めない", true)
		return nil
	}
	rec := DirHistRecord{
		Kind:    p.Kind,
		Machine: p.Machine,
		Dir:     p.Dir,
		SelKey:  p.SelKey,
		At:      time.Now(),
	}
	m.updateHistory(func(d *filerHistoryDoc) { d.DirStack = append(d.DirStack, rec) })
	m.setStatus(fmt.Sprintf("スタックへ積んだ (#%d): %s", len(m.dirStack), p.DisplayURI()), false)
	return nil
}

func (m *model) popDirCmd(useOpp bool) tea.Cmd {
	m.syncHistoryFromFile()
	if len(m.dirStack) == 0 {
		m.setStatus("ディレクトリスタックが空", true)
		return nil
	}
	top := m.dirStack[len(m.dirStack)-1]
	m.updateHistory(func(d *filerHistoryDoc) {
		// もう 1 つのファイラーが積んだ分があっても、取り出したものだけを外す
		for i := len(d.DirStack) - 1; i >= 0; i-- {
			if d.DirStack[i].Machine == top.Machine && sameKey(d.DirStack[i].Dir, top.Dir) && d.DirStack[i].At.Equal(top.At) {
				d.DirStack = append(d.DirStack[:i:i], d.DirStack[i+1:]...)
				break
			}
		}
	})
	target := m.activePane()
	if useOpp {
		target = m.oppositePane()
	}
	m.setStatus(fmt.Sprintf("スタックから戻った (残り %d件): %s", len(m.dirStack), top.Dir), false)
	return m.openPaneLocation(target, top.Kind, top.Machine, top.Dir, top.SelKey)
}

func (m *model) openDirStackOverlay() tea.Cmd {
	m.syncHistoryFromFile()
	m.ov = overlayState{
		kind:     ovDirStack,
		title:    fmt.Sprintf("ディレクトリスタック (%d件 / Enter:移動 / d:削除 / Esc:閉)", len(m.dirStack)),
		listKind: "dirstack",
		input:    newOverlayInput("絞込: ", "パスで絞り込み", ""),
	}
	m.ov.input.Blur()
	m.refreshOverlayItems()
	return nil
}

// --- タブ追加操作 & タブグループ ---

// TabGroupDoc はタブ構成を <Root>/state/tabgroups/<name>.json へ保存・復元する形式。
type TabGroupDoc struct {
	Name      string          `json:"name"`
	UpdatedAt time.Time       `json:"updated_at"`
	ActiveIdx int             `json:"active_idx"`
	Tabs      []TabGroupEntry `json:"tabs"`
}

// TabGroupEntry は保存された 1 タブ分の左右状態。
type TabGroupEntry struct {
	Title     string            `json:"title"`
	Active    int               `json:"active"`
	Ratio     int               `json:"ratio"`
	SyncLR    bool              `json:"sync_lr"`
	Pinned    bool              `json:"pinned,omitempty"`
	Left      TabGroupPaneEntry `json:"left"`
	Right     TabGroupPaneEntry `json:"right"`
	HomeLeft  PaneHistEntry     `json:"home_left,omitempty"`
	HomeRight PaneHistEntry     `json:"home_right,omitempty"`
}

// TabGroupPaneEntry は保存された片側ペインの場所。
type TabGroupPaneEntry struct {
	Kind         ProviderKind `json:"kind"`
	Machine      string       `json:"machine,omitempty"`
	Dir          string       `json:"dir"`
	SelKey       string       `json:"sel_key,omitempty"`
	WorkListName string       `json:"worklist_name,omitempty"`
	TagQuery     string       `json:"tag_query,omitempty"`
}

func tabGroupsDir(root string) string {
	if root == "" {
		if uc := userHomeDir(); uc != "" {
			return filepath.Join(uc, "tabgroups")
		}
		return filepath.Join(os.TempDir(), "nyancli-tabgroups")
	}
	return filepath.Join(filepath.FromSlash(root), "state", "tabgroups")
}

func tabGroupFilePath(root, name string) string {
	safe := sanitizeWorkListName(name)
	if safe == "" {
		safe = "default"
	}
	return filepath.Join(tabGroupsDir(root), safe+".json")
}

func listSavedTabGroups(root string) []string {
	ents, err := os.ReadDir(tabGroupsDir(root))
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

func paneSnapshotForTabGroup(p *PaneState) TabGroupPaneEntry {
	return TabGroupPaneEntry{
		Kind:         p.Kind,
		Machine:      p.Machine,
		Dir:          p.Dir,
		SelKey:       p.SelKey,
		WorkListName: p.WorkListName,
		TagQuery:     p.TagQuery,
	}
}

func (m *model) buildTabGroupDoc(name string) TabGroupDoc {
	entries := make([]TabGroupEntry, 0, len(m.tabs))
	for i := range m.tabs {
		tb := &m.tabs[i]
		entries = append(entries, TabGroupEntry{
			Title:     tb.Title,
			Active:    tb.Active,
			Ratio:     tb.Ratio,
			SyncLR:    tb.SyncLR,
			Pinned:    tb.Pinned,
			Left:      paneSnapshotForTabGroup(&tb.Panes[0]),
			Right:     paneSnapshotForTabGroup(&tb.Panes[1]),
			HomeLeft:  tb.HomeLeft,
			HomeRight: tb.HomeRight,
		})
	}
	return TabGroupDoc{
		Name:      name,
		UpdatedAt: time.Now(),
		ActiveIdx: m.tabIdx,
		Tabs:      entries,
	}
}

func (m *model) switchToTab(idx int) tea.Cmd {
	if len(m.tabs) == 0 || idx < 0 || idx >= len(m.tabs) {
		return nil
	}
	if idx == m.tabIdx {
		return m.ensurePreview()
	}
	var pinnedSnap PaneHistEntry
	var hasPinned bool
	if m.pinnedSide == 0 || m.pinnedSide == 1 {
		pinnedSnap = m.activeTab().Panes[m.pinnedSide].snapshotHistEntry()
		hasPinned = true
	}
	m.tabIdx = idx
	var cmds []tea.Cmd
	if hasPinned {
		dstPane := &m.activeTab().Panes[m.pinnedSide]
		if !samePaneLocation(dstPane, pinnedSnap) {
			if cmd := m.openPaneLocation(dstPane, pinnedSnap.Kind, pinnedSnap.Machine, pinnedSnap.Dir, pinnedSnap.SelKey); cmd != nil {
				cmds = append(cmds, cmd)
			}
		}
	}
	if pv := m.ensurePreview(); pv != nil {
		cmds = append(cmds, pv)
	}
	if ev := m.fireEvent("OnTabChange"); ev != nil {
		cmds = append(cmds, ev)
	}
	return tea.Batch(cmds...)
}

func samePaneLocation(p *PaneState, h PaneHistEntry) bool {
	return p.Kind == h.Kind && p.Machine == h.Machine && sameKey(p.Dir, h.Dir)
}

func (m *model) soloTabCmd() tea.Cmd {
	if len(m.tabs) <= 1 {
		m.setStatus("タブはすでに 1 つだけ", false)
		return nil
	}
	closed := len(m.tabs) - 1
	m.tabs = []TabState{m.tabs[m.tabIdx]}
	m.tabIdx = 0
	m.setStatus(fmt.Sprintf("他 %d タブを閉じた", closed), false)
	return m.ensurePreview()
}

func (m *model) moveTabCmd(mode string) tea.Cmd {
	if len(m.tabs) <= 1 {
		return nil
	}
	cur := m.tabIdx
	dst := cur + 1
	switch strings.ToUpper(strings.TrimSpace(mode)) {
	case "PR":
		dst = cur - 1
	case "TP":
		dst = 0
	case "ED":
		dst = len(m.tabs) - 1
	default:
		if dst >= len(m.tabs) {
			dst = 0
		}
	}
	if dst < 0 {
		dst = len(m.tabs) - 1
	}
	if dst >= len(m.tabs) {
		dst = 0
	}
	if dst == cur {
		return nil
	}
	tb := m.tabs[cur]
	without := append(append([]TabState(nil), m.tabs[:cur]...), m.tabs[cur+1:]...)
	res := make([]TabState, 0, len(m.tabs))
	res = append(res, without[:dst]...)
	res = append(res, tb)
	res = append(res, without[dst:]...)
	m.tabs = res
	m.tabIdx = dst
	m.setStatus(fmt.Sprintf("タブを %d → %d に移動した", cur+1, dst+1), false)
	return nil
}

func (m *model) tabHomeCmd(allTabs bool) tea.Cmd {
	resetOne := func(tb *TabState) []tea.Cmd {
		var out []tea.Cmd
		if tb.HomeLeft.Dir != "" {
			if c := m.openPaneLocation(&tb.Panes[0], tb.HomeLeft.Kind, tb.HomeLeft.Machine, tb.HomeLeft.Dir, tb.HomeLeft.SelKey); c != nil {
				out = append(out, c)
			}
		}
		if tb.HomeRight.Dir != "" {
			if c := m.openPaneLocation(&tb.Panes[1], tb.HomeRight.Kind, tb.HomeRight.Machine, tb.HomeRight.Dir, tb.HomeRight.SelKey); c != nil {
				out = append(out, c)
			}
		}
		return out
	}
	var cmds []tea.Cmd
	if allTabs {
		for i := range m.tabs {
			cmds = append(cmds, resetOne(&m.tabs[i])...)
		}
		m.setStatus(fmt.Sprintf("全 %d タブをホームへ戻した", len(m.tabs)), false)
	} else {
		cmds = append(cmds, resetOne(m.activeTab())...)
		m.setStatus("現在のタブをホームへ戻した", false)
	}
	if pv := m.ensurePreview(); pv != nil {
		cmds = append(cmds, pv)
	}
	if ev := m.fireEvent("OnTabChange"); ev != nil {
		cmds = append(cmds, ev)
	}
	return tea.Batch(cmds...)
}

func (m *model) fixTabPathCmd(arg string) tea.Cmd {
	side := m.activeTab().Active
	switch strings.ToUpper(strings.TrimSpace(arg)) {
	case "ON":
		m.pinnedSide = side
	case "OFF":
		m.pinnedSide = -1
	default:
		if m.pinnedSide == side {
			m.pinnedSide = -1
		} else {
			m.pinnedSide = side
		}
	}
	if m.pinnedSide < 0 {
		m.setStatus("タブ固定ピンを解除した", false)
	} else {
		m.setStatus(fmt.Sprintf("%s側ペインのパスをタブ切替で固定", paneSideLabel(m.pinnedSide)), false)
	}
	return nil
}

func (m *model) openPopupTabOverlay() tea.Cmd {
	m.ov = overlayState{
		kind:     ovTabPopup,
		title:    "タブ一覧 PopupTab (Enter:切替 / 1..9:即切替 / d:閉じる / Esc:閉)",
		listKind: "tabs",
		input:    newOverlayInput("絞込: ", "タブ名・パスで検索", ""),
	}
	m.ov.input.Blur()
	m.refreshOverlayItems()
	return nil
}

func (m *model) saveTabGroupCmd(name string, forcePrompt bool) tea.Cmd {
	targetName := strings.TrimSpace(name)
	if targetName == "" && !forcePrompt {
		targetName = m.activeTabGroup
	}
	if targetName == "" {
		def := m.activeTabGroup
		if def == "" {
			def = "default"
		}
		return m.openTextInput("タブグループ保存", "グループ名: ", "例: work-tabs", def, inpSaveTabGroup)
	}
	doc := m.buildTabGroupDoc(targetName)
	if m.cfg.DryRun {
		m.setStatus("[dry-run] タブグループ保存: "+targetName, false)
		return nil
	}
	b, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		m.setStatus("タブグループ保存失敗: "+err.Error(), true)
		return nil
	}
	if err := writeAtomicTextFile(tabGroupFilePath(m.cfg.Root, targetName), string(b)+"\n"); err != nil {
		m.setStatus("タブグループ保存失敗: "+err.Error(), true)
		return nil
	}
	m.activeTabGroup = targetName
	m.setStatus(fmt.Sprintf("タブグループを保存した (%s, %dタブ)", targetName, len(doc.Tabs)), false)
	return nil
}

func (m *model) loadTabGroupCmd(arg string) tea.Cmd {
	arg = strings.TrimSpace(arg)
	if arg == "" {
		return m.openTabGroupPickerOverlay()
	}
	path := tabGroupFilePath(m.cfg.Root, arg)
	if strings.ContainsAny(arg, `/\`) || strings.HasSuffix(strings.ToLower(arg), ".json") {
		p := normLocal(arg)
		if isDir(p) {
			return m.openTabGroupPickerOverlay()
		}
		path = filepath.FromSlash(p)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		m.setStatus("タブグループ読込失敗: "+err.Error(), true)
		return nil
	}
	var doc TabGroupDoc
	if err := json.Unmarshal(b, &doc); err != nil || len(doc.Tabs) == 0 {
		m.setStatus("タブグループ形式が不正", true)
		return nil
	}
	return m.applyTabGroupDoc(doc)
}

func (m *model) openTabGroupPickerOverlay() tea.Cmd {
	names := listSavedTabGroups(m.cfg.Root)
	var items []choiceItem
	for _, n := range names {
		items = append(items, choiceItem{Label: n, Payload: n})
	}
	m.ov = overlayState{
		kind:     ovTabGroupLoad,
		title:    "タブグループを開く (Enter:復元 / d:削除 / Esc:閉)",
		listKind: "tabgroup",
		items:    items,
		allItems: items,
		input:    newOverlayInput("絞込: ", "名前で絞り込み", ""),
	}
	m.ov.input.Blur()
	return nil
}

func (m *model) applyTabGroupDoc(doc TabGroupDoc) tea.Cmd {
	if len(doc.Tabs) == 0 {
		return nil
	}
	sortL := parseSortMode(m.appCfg.Layout.LeftSort)
	sortR := parseSortMode(m.appCfg.Layout.RightSort)
	nextTabs := make([]TabState, 0, len(doc.Tabs))
	var cmds []tea.Cmd

	restorePane := func(id int, s sortModeAlias, spec TabGroupPaneEntry) PaneState {
		ps := newPaneState(id, s, m.appCfg.General.ShowHidden)
		ps.ShowSystem = m.appCfg.General.ShowSystem
		ps.Kind = spec.Kind
		ps.Machine = spec.Machine
		if ps.Machine == "" {
			ps.Machine = "local"
		}
		ps.Dir = spec.Dir
		ps.WorkListName = spec.WorkListName
		ps.TagQuery = spec.TagQuery
		ps.Pick = spec.SelKey
		return ps
	}
	_ = restorePane

	for _, te := range doc.Tabs {
		lp := newPaneState(0, sortL, m.appCfg.General.ShowHidden)
		lp.ShowSystem = m.appCfg.General.ShowSystem
		rp := newPaneState(1, sortR, m.appCfg.General.ShowHidden)
		rp.ShowSystem = m.appCfg.General.ShowSystem

		ratio := te.Ratio
		if ratio < 25 || ratio > 75 {
			ratio = 50
		}
		tb := TabState{
			Title:     te.Title,
			Panes:     [2]PaneState{lp, rp},
			Active:    te.Active,
			Ratio:     ratio,
			SyncLR:    te.SyncLR,
			Pinned:    te.Pinned,
			HomeLeft:  te.HomeLeft,
			HomeRight: te.HomeRight,
		}
		if tb.Active != 0 && tb.Active != 1 {
			tb.Active = 0
		}
		for side, pe := range []TabGroupPaneEntry{te.Left, te.Right} {
			p := &tb.Panes[side]
			p.WorkListName = pe.WorkListName
			p.TagQuery = pe.TagQuery
			if cmd := m.openPaneLocation(p, pe.Kind, pe.Machine, pe.Dir, pe.SelKey); cmd != nil {
				cmds = append(cmds, cmd)
			}
		}
		nextTabs = append(nextTabs, tb)
	}
	m.tabs = nextTabs
	if doc.ActiveIdx >= 0 && doc.ActiveIdx < len(m.tabs) {
		m.tabIdx = doc.ActiveIdx
	} else {
		m.tabIdx = 0
	}
	m.activeTabGroup = doc.Name
	m.setStatus(fmt.Sprintf("タブグループを復元した (%s, %dタブ)", doc.Name, len(m.tabs)), false)
	if pv := m.ensurePreview(); pv != nil {
		cmds = append(cmds, pv)
	}
	if ev := m.fireEvent("OnTabChange"); ev != nil {
		cmds = append(cmds, ev)
	}
	return tea.Batch(cmds...)
}

type sortModeAlias = SortMode

// --- 共通リストオーバーレイ (BookmarkList / ItemHist / DirStack / PopupTab / WorkList / TabGroup) ---

func (m *model) refreshOverlayItems() {
	q := strings.ToLower(strings.TrimSpace(m.ov.input.Value()))
	var items []choiceItem
	switch m.ov.listKind {
	case "bookmark":
		items = m.buildBookmarkChoiceItems(q)
	case "view", "edit", "recent":
		var src []ItemHistRecord
		switch m.ov.listKind {
		case "view":
			src = m.viewHistory
		case "edit":
			src = m.editHistory
		default:
			src = m.collectRecentRecords()
		}
		for _, r := range src {
			loc := r.Path
			if r.Machine != "" && r.Machine != "local" {
				loc = r.Machine + ":" + r.Path
			}
			if q != "" && !strings.Contains(strings.ToLower(loc), q) {
				continue
			}
			tag := m.histMissingTag(r.Machine, r.Path)
			items = append(items, choiceItem{
				Label:   loc,
				Sub:     r.At.Format("01/02 15:04"),
				Tag:     tag,
				Payload: r,
			})
		}
	case "dirstack":
		for i := len(m.dirStack) - 1; i >= 0; i-- {
			d := m.dirStack[i]
			loc := d.Dir
			if d.Machine != "" && d.Machine != "local" {
				loc = d.Machine + ":" + d.Dir
			}
			if q != "" && !strings.Contains(strings.ToLower(loc), q) {
				continue
			}
			sc := ""
			pos := len(m.dirStack) - i
			if pos <= 9 {
				sc = fmt.Sprintf("%d", pos)
			}
			items = append(items, choiceItem{
				Shortcut: sc,
				Label:    loc,
				Sub:      d.At.Format("15:04:05"),
				Payload:  i,
			})
		}
	case "tabs":
		for i, tb := range m.tabs {
			lp := tb.Panes[0].DisplayURI()
			rp := tb.Panes[1].DisplayURI()
			lbl := fmt.Sprintf("タブ %d: %s  (%s | %s)", i+1, tb.Title, baseName(lp), baseName(rp))
			sub := lp + "  <->  " + rp
			if q != "" && !strings.Contains(strings.ToLower(lbl+" "+sub), q) {
				continue
			}
			sc := ""
			if i < 9 {
				sc = fmt.Sprintf("%d", i+1)
			}
			tag := ""
			if i == m.tabIdx {
				tag = "現在"
			}
			items = append(items, choiceItem{
				Shortcut: sc,
				Label:    lbl,
				Sub:      sub,
				Tag:      tag,
				Payload:  i,
			})
		}
	case "worklist", "tabgroup", "repolist", "extlist":
		for _, it := range m.ov.allItems {
			if q == "" || strings.Contains(strings.ToLower(it.Label+" "+it.Sub+" "+it.Tag), q) {
				items = append(items, it)
			}
		}
	}
	m.ov.items = items
	if m.ov.sel >= len(items) {
		m.ov.sel = max(0, len(items)-1)
	}
}

func (m *model) handleChooserKey(k tea.KeyMsg, key string) tea.Cmd {
	if m.ov.listFiltering {
		switch key {
		case "esc":
			m.ov.listFiltering = false
			m.ov.input.Blur()
			if m.ov.input.Value() != "" {
				m.ov.input.SetValue("")
				m.refreshOverlayItems()
			}
			return nil
		case "enter":
			m.ov.listFiltering = false
			m.ov.input.Blur()
			return nil
		case "up", "ctrl+p":
			if m.ov.sel > 0 {
				m.ov.sel--
			}
			return nil
		case "down", "ctrl+n":
			if m.ov.sel+1 < len(m.ov.items) {
				m.ov.sel++
			}
			return nil
		}
		var c tea.Cmd
		m.ov.input, c = m.ov.input.Update(k)
		m.refreshOverlayItems()
		return c
	}

	switch key {
	case "esc", "q":
		m.ov = overlayState{}
		return nil
	case "/":
		m.ov.listFiltering = true
		m.ov.input.Focus()
		return textinput.Blink
	case "up", "k", "ctrl+p":
		if m.ov.sel > 0 {
			m.ov.sel--
		}
		return nil
	case "down", "j", "ctrl+n":
		if m.ov.sel+1 < len(m.ov.items) {
			m.ov.sel++
		}
		return nil
	case "pgup":
		m.ov.sel = max(0, m.ov.sel-8)
		return nil
	case "pgdn":
		if len(m.ov.items) > 0 {
			m.ov.sel = min(len(m.ov.items)-1, m.ov.sel+8)
		}
		return nil
	case "enter", "space":
		return m.commitListOverlaySelection(key == "space")
	case "e":
		if m.ov.kind == ovBookmarkList && m.ov.sel >= 0 && m.ov.sel < len(m.ov.items) {
			rec := m.ov.items[m.ov.sel].Payload.(BookmarkRecord)
			it := item{kind: itFile, machine: rec.Machine, path: rec.Path, name: rec.Name}
			if rec.IsDir {
				it.kind = itDir
			}
			m.ov = overlayState{
				kind:        ovInput,
				title:       "栞メモ編集: " + rec.Name,
				input:       newOverlayInput("メモ: ", "覚え書き", rec.Memo),
				inpPurpose:  inpBookmarkMemo,
				cnfItems:    []item{it},
				cnfDstLabel: "true",
			}
			return textinput.Blink
		}
	case "n":
		if m.ov.kind == ovWorkListLoad {
			return m.openTextInput("NyanFi .nwl またはワークリスト読込", "パス: ", "C:/path/to/WORKLIST.nwl", "", inpLoadWorkList)
		}
	case "d", "delete":
		return m.deleteOverlaySelection()
	case "shift+c":
		if m.ov.kind == ovItemHist && (m.ov.listKind == "view" || m.ov.listKind == "edit" || m.ov.listKind == "recent") {
			lk := m.ov.listKind
			m.ov = overlayState{}
			return m.openItemHistoryOverlay(lk, false, true, false)
		}
	case "shift+b":
		if m.ov.kind == ovItemHist && m.ov.listKind == "recent" {
			m.ov = overlayState{}
			return m.openItemHistoryOverlay("recent", false, false, true)
		}
	}

	// 1..9 数字ショートカット (タブ一覧・スタック)
	if len(key) == 1 && key[0] >= '1' && key[0] <= '9' {
		for idx, it := range m.ov.items {
			if it.Shortcut == key {
				m.ov.sel = idx
				return m.commitListOverlaySelection(false)
			}
		}
	}
	return nil
}

func (m *model) commitListOverlaySelection(jumpDirOnly bool) tea.Cmd {
	if m.ov.sel < 0 || m.ov.sel >= len(m.ov.items) {
		m.ov = overlayState{}
		return nil
	}
	chosen := m.ov.items[m.ov.sel]
	kind := m.ov.kind
	lk := m.ov.listKind
	m.ov = overlayState{}

	switch kind {
	case ovBookmarkList:
		rec := chosen.Payload.(BookmarkRecord)
		return m.jumpToFileOrDir(rec.KindAsItem(), rec.IsDir)
	case ovItemHist:
		rec := chosen.Payload.(ItemHistRecord)
		it := item{kind: rec.Kind, machine: rec.Machine, path: rec.Path, name: rec.Name}
		if it.machine == "" {
			it.machine = "local"
		}
		if jumpDirOnly || rec.Kind == itDir {
			return m.jumpToFileOrDir(it, rec.Kind == itDir)
		}
		if lk == "view" {
			m.openTextViewerFor(it)
			return nil
		}
		if lk == "edit" {
			p := m.activePane()
			_ = m.openPaneLocation(p, paneKindForItem(it), it.machine, dirName(it.path), it.key())
			// エディタを直接開く
			m.tv = textViewerState{Item: it}
			prevMode := m.mode
			m.mode = ModeTextViewer
			cmd := m.startEdit()
			if cmd == nil {
				m.mode = prevMode
			}
			return cmd
		}
		// recent
		return m.openStandard(it)
	case ovDirStack:
		idx := chosen.Payload.(int)
		if idx >= 0 && idx < len(m.dirStack) {
			rec := m.dirStack[idx]
			return m.openPaneLocation(m.activePane(), rec.Kind, rec.Machine, rec.Dir, rec.SelKey)
		}
	case ovTabPopup:
		idx := chosen.Payload.(int)
		return m.switchToTab(idx)
	case ovWorkListLoad:
		nameOrPath := chosen.Payload.(string)
		return m.loadWorkListByArg(nameOrPath)
	case ovTabGroupLoad:
		name := chosen.Payload.(string)
		return m.loadTabGroupCmd(name)
	case ovRepoList:
		root := chosen.Payload.(string)
		return m.openPaneLocation(m.activePane(), ProvLocal, "local", root, "first")
	case ovExtList:
		st := chosen.Payload.(extStat)
		ap := m.activePane()
		if st.Ext != "" {
			ap.PathMask = "*" + st.Ext
			m.rebuildPaneRows(ap, m.listHeight())
			m.setStatus("拡張子で絞込: "+ap.PathMask, false)
		} else {
			ap.PathMask = ""
			m.rebuildPaneRows(ap, m.listHeight())
			m.setStatus("パスマスクを解除した", false)
		}
		return m.ensurePreview()
	case ovCodePage:
		cp := chosen.Payload.(string)
		if m.tv.applyCodePage(cp) {
			m.setStatus("文字コードを切替えた: "+m.tv.Enc, false)
		} else {
			m.setStatus("この文字コードでは変換できない: "+cp, true)
		}
	case ovFunctionList:
		ln := chosen.Payload.(int)
		m.tv.jumpToLine(ln+1, max(1, m.bodyH()-2), false)
		m.setStatus(fmt.Sprintf("関数・見出しへ移動: L%d", ln+1), false)
	case ovLineMarkList:
		ln := chosen.Payload.(int)
		m.tv.jumpToLine(ln+1, max(1, m.bodyH()-2), false)
		m.setStatus(fmt.Sprintf("行マークへ移動: L%d", ln+1), false)
	case ovCmdFileList:
		p := chosen.Payload.(string)
		return m.runExeCommands("@"+p, "", nil)
	}
	return nil
}

func (m *model) openCmdFileListOverlay() {
	files := m.listCommandFiles()
	if len(files) == 0 {
		m.setStatus("コマンドファイル (.nbt / .cmd / .txt) が見つからない (config/commands 等に配置できます)", true)
		return
	}
	var items []choiceItem
	for _, p := range files {
		items = append(items, choiceItem{
			Label:   filepath.Base(filepath.FromSlash(p)),
			Sub:     p,
			Tag:     "スクリプト",
			Payload: p,
		})
	}
	m.ov = overlayState{
		kind:     ovCmdFileList,
		title:    "コマンドファイル一覧 (CmdFileList)",
		input:    newOverlayInput("絞込: ", "ファイル名・パスで絞込...", ""),
		allItems: items,
		items:    items,
	}
}

func (r BookmarkRecord) KindAsItem() item {
	k := itFile
	if r.IsDir {
		k = itDir
	}
	mach := r.Machine
	if mach == "" {
		mach = "local"
	}
	return item{kind: k, machine: mach, path: r.Path, name: r.Name}
}

func paneKindForItem(it item) ProviderKind {
	if it.remote() {
		return ProvRemote
	}
	if it.inZip() {
		return ProvZip
	}
	return ProvLocal
}

func (m *model) jumpToFileOrDir(it item, isDirItem bool) tea.Cmd {
	ap := m.activePane()
	if m.mode != ModeFiler {
		m.setMode(ModeFiler)
	}
	mach := it.machine
	if mach == "" {
		mach = "local"
	}
	if isDirItem {
		return m.openPaneLocation(ap, paneKindForItem(it), mach, it.path, "first")
	}
	parent := dirName(it.path)
	if parent == "" {
		parent = it.path
	}
	return m.openPaneLocation(ap, paneKindForItem(it), mach, parent, it.path)
}

func (m *model) deleteOverlaySelection() tea.Cmd {
	if m.ov.sel < 0 || m.ov.sel >= len(m.ov.items) {
		return nil
	}
	chosen := m.ov.items[m.ov.sel]
	switch m.ov.kind {
	case ovBookmarkList:
		rec := chosen.Payload.(BookmarkRecord)
		delete(m.bookmarks, makeItemRecordKey(rec.Machine, rec.Path))
		if !m.cfg.DryRun {
			_ = saveBookmarkStore(m.cfg.Root, m.bookmarks)
		}
		m.refreshOverlayItems()
	case ovItemHist:
		rec := chosen.Payload.(ItemHistRecord)
		k := makeItemRecordKey(rec.Machine, rec.Path)
		drop := func(src []ItemHistRecord) []ItemHistRecord {
			var out []ItemHistRecord
			for _, x := range src {
				if makeItemRecordKey(x.Machine, x.Path) != k {
					out = append(out, x)
				}
			}
			return out
		}
		listKind := m.ov.listKind
		m.updateHistory(func(d *filerHistoryDoc) {
			switch listKind {
			case "view":
				d.View = drop(d.View)
			case "edit":
				d.Edit = drop(d.Edit)
			default:
				d.Recent = drop(d.Recent)
			}
		})
		m.refreshOverlayItems()
	case ovDirStack:
		idx := chosen.Payload.(int)
		if idx >= 0 && idx < len(m.dirStack) {
			rec := m.dirStack[idx]
			m.updateHistory(func(d *filerHistoryDoc) {
				for i := range d.DirStack {
					if d.DirStack[i].Machine == rec.Machine && sameKey(d.DirStack[i].Dir, rec.Dir) && d.DirStack[i].At.Equal(rec.At) {
						d.DirStack = append(d.DirStack[:i:i], d.DirStack[i+1:]...)
						break
					}
				}
			})
			m.refreshOverlayItems()
		}
	case ovTabPopup:
		idx := chosen.Payload.(int)
		if len(m.tabs) <= 1 {
			m.setStatus("最後のタブは閉じられない", true)
			return nil
		}
		if idx >= 0 && idx < len(m.tabs) {
			m.tabs = append(m.tabs[:idx], m.tabs[idx+1:]...)
			if m.tabIdx >= len(m.tabs) {
				m.tabIdx = len(m.tabs) - 1
			}
			m.refreshOverlayItems()
		}
	case ovWorkListLoad:
		name := chosen.Payload.(string)
		if !strings.ContainsAny(name, `/\`) {
			_ = os.Remove(workListFilePath(m.cfg.Root, name))
			var kept []choiceItem
			for _, it := range m.ov.allItems {
				if it.Payload != name {
					kept = append(kept, it)
				}
			}
			m.ov.allItems = kept
			m.refreshOverlayItems()
		}
	case ovTabGroupLoad:
		name := chosen.Payload.(string)
		_ = os.Remove(tabGroupFilePath(m.cfg.Root, name))
		var kept []choiceItem
		for _, it := range m.ov.allItems {
			if it.Payload != name {
				kept = append(kept, it)
			}
		}
		m.ov.allItems = kept
		m.refreshOverlayItems()
	}
	return nil
}

func (m *model) renderListOverlay(innerW, maxH int) []string {
	var out []string
	if m.ov.listFiltering {
		out = append(out, m.ov.input.View())
	} else {
		q := strings.TrimSpace(m.ov.input.Value())
		if q != "" {
			out = append(out, stAmber.Render(" 絞込: "+q+"  (/ で編集)"))
		}
	}
	maxShow := min(max(maxH-len(out)-5, 4), 18)
	out = append(out, m.renderChoiceRows(innerW, maxShow)...)
	if len(m.ov.items) == 0 {
		out = append(out, stSub.Render(" (項目なし)"))
	} else if m.ov.kind == ovItemHist || m.ov.kind == ovDirStack || m.ov.kind == ovBookmarkList || m.ov.kind == ovRepoList {
		out = append(out, m.selectedPathLines(innerW)...) // 選んでいる行のパスの全体 (path_fit.go)
	}
	out = append(out, stSub.Render(strings.Repeat(g.Rule, innerW)))
	hint := " Enter:決定  /:絞込  d:削除  Esc:戻る"
	switch m.ov.kind {
	case ovBookmarkList:
		hint = " Enter:移動  e:メモ編集  /:絞込  d:削除  Esc:戻る"
	case ovTabPopup:
		hint = " Enter/1..9:切替  /:絞込  d:タブを閉じる  Esc:戻る"
	case ovWorkListLoad:
		hint = " Enter:読込  n:.nwl取込  /:絞込  d:削除  Esc:戻る"
	case ovRepoList:
		hint = " Enter:このリポジトリを開く  /:絞込  Esc:戻る"
	case ovExtList:
		hint = " Enter:拡張子で絞込  /:検索  Esc:戻る"
	case ovCodePage:
		hint = " Enter/1..7:文字コード切替  /:絞込  Esc:戻る"
	case ovFunctionList:
		hint = " Enter:該当行へ移動  /:絞込  Esc:戻る"
	case ovLineMarkList:
		hint = " Enter:該当行へ移動  /:絞込  Esc:戻る"
	case ovCmdFileList:
		hint = " Enter:コマンドファイル実行  /:絞込  Esc:戻る"
	case ovItemHist:
		if m.ov.listKind == "recent" {
			hint = " Enter:開く  Space:フォルダへ  B:リンク切れ整理  /:絞込  Esc:戻る"
		} else {
			hint = " Enter:開く  Space:フォルダへ  C:全消去  /:絞込  d:削除  Esc:戻る"
		}
	}
	out = append(out, stSub.Render(ansi.Truncate(hint, innerW, g.Ell)))
	return out
}
