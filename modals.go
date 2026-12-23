package main

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

type overlayKind int

const (
	ovNone overlayKind = iota
	ovCommand
	ovHelp
	ovRegDir
	ovDriveList
	ovDriveGraph
	ovDirHist
	ovSort
	ovMask
	ovInput
	ovRename
	ovConfirm
	ovConflict
	ovMarkList
	ovContextMenu
	ovOSShellMenu
	ovOptionDlg
	ovBookmarkList
	ovItemHist
	ovDirStack
	ovTabPopup
	ovWorkListLoad
	ovTabGroupLoad
	ovTagPick
	ovPack
	ovRepoList
	ovExtList
	ovCodePage
	ovFunctionList
	ovLineMarkList
	ovDotNyan
	ovCmdFileList
)

type inputPurpose int

const (
	inpCreateDir inputPurpose = iota
	inpNewFile
	inpSymLink
	inpFindFile
	inpFindDir
	inpFindFileDir
	inpMaskFind
	inpFindText
	inpMaskSelect
	inpPathMask
	inpPackZip
	inpOpenApp
	inpCopyTo
	inpMoveTo
	inpChangeOppDir
	inpDateSelect
	inpGetHash
	inpSetAlias
	inpSaveWorkList
	inpLoadWorkList
	inpBookmarkMemo
	inpSetTag
	inpAddTag
	inpDelTag
	inpFindTag
	inpTagSelect
	inpSaveTabGroup
	inpGrep
	inpGrepViewer
	inpGitGrep
	inpJumpLine
	inpSetTab
	inpShortcut
	inpHardLink
	inpExeCmdLine
	inpScriptVar
)

type confirmPurpose int

const (
	cnfDelete confirmPurpose = iota
	cnfCompleteDelete
	cnfExit
	cnfOpenExec
	cnfCopy
	cnfMove
	cnfUnpack
	cnfEmptyTrash
	cnfCreateAndCopy
	cnfCreateAndMove
	cnfScriptMsg
	cnfCloudFetch
	cnfRemoteArcFetch // リモートのアーカイブを丸ごと持ってくる (remote_arc.go)
)

type choiceItem struct {
	Shortcut string // 1 文字ショートカット (空なら無し)
	Label    string
	Sub      string
	Tag      string
	Payload  any
	IsHeader bool
}

type overlayState struct {
	kind          overlayKind
	title         string
	input         textinput.Model
	input2        textinput.Model // Rename の置換後・置換パターン第2引数用 / RegDir ラベル用
	input3        textinput.Model // RegDir パス (ローカル / machine:/path) 用
	focus2        bool            // input2 にフォーカスがあるか
	helpFiltering bool            // ? 一覧で '/' 絞り込み入力中か

	items  []choiceItem
	sel    int
	off    int
	filter string

	// Command history
	cmdHist    []string
	cmdHistIdx int
	histPos    int    // 入力欄で ↑ でたどっている履歴の位置 (0 = 入力中の文字。history_store.go)
	histDraft  string // 履歴をたどる前に入力していた文字

	// Input / Confirm / Rename
	inpPurpose    inputPurpose
	cnfPurpose    confirmPurpose
	cnfPrompt     string
	cnfItems      []item
	cnfDstMachine string
	cnfDstDir     string
	cnfDstLabel   string
	cnfUnpackCD2  bool
	cnfUnpackMode string // "cd", "cd2", ""
	cnfUnpackOW   bool
	cnfUnpackSkip int // 複数解凍で対象外として飛ばした件数
	openItem      item

	// Pack archive dialog (ovPack)
	packToCurr  bool
	packFormats []packFormatOption
	packFmtIdx  int
	packItems   []item
	packDstDir  string
	packErr     string

	// Rename
	renMode  string // "single", "replace", "regex", "serial"
	renItems []item

	// RegDir add/edit/delete
	regSub      string // "" | "add" | "edit" | "delete"
	regPath     string
	regLocalIdx int
	regTagName  string
	regFocus    int // 0=キー, 1=ラベル, 2=パス
	regErr      string

	// Conflict
	conflict *ConflictPrompt
	applyAll bool

	// OptionDlg
	opt     *optionDlgState
	dotNyan *dotNyanDlgState

	// Filterable list overlays (Bookmark / ViewHistory / EditHistory / RecentList / DirStack / TabPopup / TagPick)
	listKind      string // "", "view", "edit", "recent", "bookmark", "dirstack", "tabs", "worklist", "tabgroup", "tagfind", "tagsel"
	listFiltering bool
	allItems      []choiceItem
}

func newOverlayInput(prompt, placeholder, initial string) textinput.Model {
	ti := newTextInput()
	ti.Prompt = prompt
	ti.Placeholder = placeholder
	ti.CharLimit = 500
	ti.SetValue(initial)
	ti.CursorEnd()
	ti.Focus()
	return ti
}

func (m *model) openCommandLine() tea.Cmd {
	m.ov = overlayState{
		kind:       ovCommand,
		title:      "コマンド行 (:)",
		input:      newOverlayInput(":", "コマンド名 (例: SortDlg, Copy, ChangeDir ...)", ""),
		cmdHist:    m.cmdHistory,
		cmdHistIdx: len(m.cmdHistory),
	}
	m.refreshCommandMatches()
	return textinput.Blink
}

func (m *model) refreshCommandMatches() {
	q := strings.TrimSpace(m.ov.input.Value())
	// 先頭トークン (コマンド名) で補完候補を絞る
	cmdPart := q
	if idx := strings.IndexAny(q, " \t"); idx >= 0 {
		cmdPart = q[:idx]
	}
	defs := m.reg.Match(m.mode, cmdPart)
	var items []choiceItem
	for _, d := range defs {
		keys := m.appCfg.Keys.KeysForCommand(m.mode, d.Name)
		keyStr := strings.Join(keys, ", ")
		items = append(items, choiceItem{
			Label:   d.Name,
			Sub:     d.Desc,
			Tag:     keyStr,
			Payload: d,
		})
	}
	m.ov.items = items
	m.ov.sel = 0
	m.ov.off = 0
}

var helpCategoryOrder = []string{
	"移動",
	"履歴",
	"2画面",
	"タブ",
	"選択",
	"開く",
	"ビューア",
	"ファイル操作",
	"アーカイブ",
	"情報",
	"表示",
	"検索",
	"外部連携",
	"Vim",
	"システム",
}

func helpCategoryTitle(cat string) string {
	switch cat {
	case "Vim":
		return "Vim 拡張"
	case "":
		return "その他"
	default:
		return cat
	}
}

func helpCategoryRank(cat string) int {
	for i, c := range helpCategoryOrder {
		if c == cat {
			return i
		}
	}
	return len(helpCategoryOrder)
}

func (m *model) openHelpOverlay() {
	ti := newOverlayInput("絞込(/): ", "/ を押してキー・機能名・説明で絞り込み...", "")
	ti.Blur()
	m.ov = overlayState{
		kind:          ovHelp,
		title:         fmt.Sprintf("キー・機能一覧 [%s]  (j/k/矢印/PgUp/Dn:移動 /:絞込 Enter:実行 Esc/q/?:閉)", m.mode.Label()),
		input:         ti,
		helpFiltering: false,
	}
	m.refreshHelpItems()
}

func (m *model) refreshHelpItems() {
	q := strings.ToLower(strings.TrimSpace(m.ov.input.Value()))
	entries := m.appCfg.Keys.Entries(m.mode, m.reg)

	cmdOrder := map[string]int{}
	for i, k := range m.reg.order {
		cmdOrder[k] = i
	}

	type helpEntry struct {
		cat   string
		order int
		item  choiceItem
	}
	bound := map[string]bool{}
	byCat := map[string][]helpEntry{}
	var extraCats []string
	seenCat := map[string]bool{}

	for _, e := range entries {
		bound[strings.ToLower(e.Cmd)] = true
		cat := ""
		ord := len(cmdOrder)
		desc := e.Desc
		if pipe, err := parseCmdPipeline(e.Cmd); err == nil && len(pipe.Calls) > 0 {
			if d, ok := m.reg.Lookup(pipe.Calls[0].Name); ok {
				cat = d.Category
				if o, ok2 := cmdOrder[strings.ToLower(d.Name)]; ok2 {
					ord = o
				}
				if desc == "" {
					desc = d.Desc
				}
				if len(pipe.Calls) == 1 {
					bound[strings.ToLower(d.Name)] = true
				}
			}
		}
		catTitle := helpCategoryTitle(cat)
		if q != "" {
			hay := strings.ToLower(e.Key + " " + e.Cmd + " " + desc + " " + catTitle)
			if !strings.Contains(hay, q) {
				continue
			}
		}
		if !seenCat[cat] {
			seenCat[cat] = true
			extraCats = append(extraCats, cat)
		}
		byCat[cat] = append(byCat[cat], helpEntry{
			cat:   cat,
			order: ord,
			item: choiceItem{
				Shortcut: e.Key,
				Label:    e.Cmd,
				Sub:      desc,
				Payload:  e.Cmd,
			},
		})
	}

	sort.Slice(extraCats, func(i, j int) bool {
		ri, rj := helpCategoryRank(extraCats[i]), helpCategoryRank(extraCats[j])
		if ri != rj {
			return ri < rj
		}
		return extraCats[i] < extraCats[j]
	})

	var items []choiceItem
	for _, cat := range extraCats {
		group := byCat[cat]
		if len(group) == 0 {
			continue
		}
		sort.Slice(group, func(i, j int) bool {
			if group[i].order != group[j].order {
				return group[i].order < group[j].order
			}
			if group[i].item.Label != group[j].item.Label {
				return group[i].item.Label < group[j].item.Label
			}
			return group[i].item.Shortcut < group[j].item.Shortcut
		})
		items = append(items, choiceItem{
			IsHeader: true,
			Label:    helpCategoryTitle(cat),
		})
		for _, g := range group {
			items = append(items, g.item)
		}
	}

	// キー割り当てのない機能も末尾に「キーなし」として出す (: で実行できることを示す)
	var unkeyed []helpEntry
	for _, d := range m.reg.All() {
		if !d.SupportsMode(m.mode) || bound[strings.ToLower(d.Name)] {
			continue
		}
		catTitle := helpCategoryTitle(d.Category)
		if q != "" {
			hay := strings.ToLower("キーなし :" + d.Name + " " + d.Desc + " " + catTitle)
			if !strings.Contains(hay, q) {
				continue
			}
		}
		ord := len(cmdOrder)
		if o, ok := cmdOrder[strings.ToLower(d.Name)]; ok {
			ord = o
		}
		unkeyed = append(unkeyed, helpEntry{
			cat:   d.Category,
			order: ord,
			item: choiceItem{
				Shortcut: "キーなし",
				Label:    d.Name,
				Sub:      d.Desc,
				Payload:  d.Name,
			},
		})
	}
	if len(unkeyed) > 0 {
		sort.Slice(unkeyed, func(i, j int) bool {
			if unkeyed[i].order != unkeyed[j].order {
				return unkeyed[i].order < unkeyed[j].order
			}
			return unkeyed[i].item.Label < unkeyed[j].item.Label
		})
		items = append(items, choiceItem{
			IsHeader: true,
			Label:    "キーなし (:機能名 で実行可)",
			Tag:      "unkeyed",
		})
		for _, u := range unkeyed {
			items = append(items, u.item)
		}
	}

	m.ov.items = items
	m.ov.sel = 0
	m.ov.off = 0
	m.moveHelpSel(0)
}

func (m *model) moveHelpSel(delta int) {
	n := len(m.ov.items)
	if n == 0 {
		m.ov.sel = 0
		m.ov.off = 0
		return
	}
	if delta == 0 {
		for i, it := range m.ov.items {
			if !it.IsHeader {
				m.ov.sel = i
				return
			}
		}
		return
	}
	cur := m.ov.sel
	if cur < 0 {
		cur = 0
	}
	if cur >= n {
		cur = n - 1
	}
	if delta > 0 {
		steps := delta
		for i := cur + 1; i < n && steps > 0; i++ {
			if !m.ov.items[i].IsHeader {
				cur = i
				steps--
			}
		}
	} else {
		steps := -delta
		for i := cur - 1; i >= 0 && steps > 0; i-- {
			if !m.ov.items[i].IsHeader {
				cur = i
				steps--
			}
		}
	}
	if m.ov.items[cur].IsHeader {
		for i, it := range m.ov.items {
			if !it.IsHeader {
				cur = i
				break
			}
		}
	}
	m.ov.sel = cur
}

type regDirChoice struct {
	entry    RegDirEntry
	localIdx int // "local" ソース内の 0-based 位置 (-1 なら変更・削除不可の他ソース)
}

func regDirSourceTag(src string) string {
	switch src {
	case "local":
		return "保存:local"
	case "config":
		return "設定:toml"
	case "cli":
		return "設定:cli"
	case "builtin", "":
		return "規定"
	default:
		return "設定:" + src
	}
}

func (m *model) openRegDirOverlay() {
	var items []choiceItem
	// 登録ディレクトリ ([[reg_dirs]]: local / toml / 規定をソース付きで一覧)
	localIdx := 0
	for _, rd := range m.appCfg.RegDirs {
		idx := -1
		if rd.Source == "local" {
			idx = localIdx
			localIdx++
		}
		tag := regDirSourceTag(rd.Source)
		if machine, _, isRemote := splitRemoteRegDirPath(rd.Path); isRemote {
			tag = fmt.Sprintf("SSH:%s %s", machine, tag)
		}
		items = append(items, choiceItem{
			Shortcut: strings.ToUpper(rd.Key),
			Label:    rd.Label,
			Sub:      rd.Path,
			Tag:      tag,
			Payload:  regDirChoice{entry: rd, localIdx: idx},
		})
	}
	m.ov = overlayState{
		kind:  ovRegDir,
		title: "登録ディレクトリ (a:登録 r:編集 d:削除 K/J:並替)",
		items: items,
	}
}

func (m *model) suggestRegDirKey(label string) string {
	used := map[string]bool{
		"A": true, "D": true, "R": true, "J": true, "K": true, "Q": true,
	}
	for d := '1'; d <= '9'; d++ {
		used[string(d)] = true
	}
	for _, rd := range m.appCfg.RegDirs {
		if rd.Key != "" {
			used[strings.ToUpper(rd.Key)] = true
		}
	}
	for _, r := range strings.ToUpper(label) {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			k := string(r)
			if !used[k] {
				return k
			}
		}
	}
	for _, ch := range "PBNMEFSLXYZGTUVIOH" {
		k := string(ch)
		if !used[k] {
			return k
		}
	}
	return ""
}

func (m *model) normalizeAndValidateRegDirInput(raw string) (string, bool, string) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", false, "パス (ローカルパスまたは machine:/path) を入力してください"
	}
	if !isWinDriveColon(s) {
		if idx := strings.IndexByte(s, ':'); idx > 1 {
			cand := strings.TrimSpace(s[:idx])
			rest := strings.TrimSpace(s[idx+1:])
			if cand != "" && !strings.EqualFold(cand, "local") && !strings.ContainsAny(cand, `/\ 	`) && rest == "" {
				return "", false, fmt.Sprintf("リモートのパスを指定してください (例: %s:/home/...)", cand)
			}
		}
	}
	if machine, dir, isRemote := splitRemoteRegDirPath(s); isRemote {
		if isArchiveContainerPath(dir) {
			return "", false, "アーカイブ内部パスは登録できません"
		}
		canon, avail, ok, err := m.resolveKnownMachineForRegDir(machine)
		if !ok {
			if err != nil {
				return "", false, fmt.Sprintf("リモートマシン %q を確認できません (%v)", machine, err)
			}
			if len(avail) > 0 {
				return "", false, fmt.Sprintf("未登録のリモートマシンです: %s (利用可能: %s)", machine, strings.Join(avail, ", "))
			}
			return "", false, "未登録のリモートマシンです: " + machine
		}
		return formatRemoteURI(canon, dir), true, ""
	}
	p := normLocal(s)
	if isArchiveContainerPath(p) {
		return "", false, "アーカイブ内部パスは登録できません"
	}
	if !isDir(p) {
		return "", false, "フォルダが見つかりません: " + s
	}
	return p, true, ""
}

func (m *model) currentPaneRegDirTarget(explicitArg string) (string, bool, string) {
	if a := strings.TrimSpace(explicitArg); a != "" {
		return m.normalizeAndValidateRegDirInput(a)
	}
	ap := m.activePane()
	if ap != nil && ap.Kind == ProvLocal && ap.Dir != "" {
		return normLocal(ap.Dir), true, ""
	}
	if ap != nil && ap.Kind == ProvRemote && ap.Machine != "" && !strings.EqualFold(ap.Machine, "local") && ap.Dir != "" {
		return formatRemoteURI(ap.Machine, ap.Dir), true, ""
	}
	return "", false, "ローカルまたはリモートの通常フォルダを開いた状態で実行してください"
}

func (m *model) openRegDirAddFlow(explicitArg string) tea.Cmd {
	dirPath, ok, reason := m.currentPaneRegDirTarget(explicitArg)
	if !ok {
		m.setStatus(reason, true)
		return nil
	}
	m.openRegDirOverlay()
	m.startRegDirAdd(dirPath)
	return textinput.Blink
}

func regDirDefaultLabel(dirPath string) string {
	if machine, dir, isRemote := splitRemoteRegDirPath(dirPath); isRemote {
		if dir == "/" {
			return machine + ":/"
		}
		b := path.Base(dir)
		if b == "" || b == "." || b == "/" {
			return formatRemoteURI(machine, dir)
		}
		return b
	}
	b := filepath.Base(filepath.FromSlash(dirPath))
	if b == "" || b == "." || b == "/" || b == `\` {
		return dirPath
	}
	return b
}

func normalizeRegDirKeyInput(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	for _, r := range raw {
		return strings.ToUpper(string(r))
	}
	return ""
}

func (m *model) setRegDirFormFocus(idx int) {
	if idx < 0 {
		idx = 0
	} else if idx > 2 {
		idx = 2
	}
	m.ov.regFocus = idx
	m.ov.focus2 = idx == 1
	m.ov.input.Blur()
	m.ov.input2.Blur()
	m.ov.input3.Blur()
	switch idx {
	case 0:
		m.ov.input.Focus()
	case 1:
		m.ov.input2.Focus()
	case 2:
		m.ov.input3.Focus()
	}
}

func (m *model) startRegDirAdd(dirPath string) {
	lbl := ""
	sk := ""
	focus := 2
	if strings.TrimSpace(dirPath) != "" {
		lbl = regDirDefaultLabel(dirPath)
		sk = m.suggestRegDirKey(lbl)
		focus = 0
	}
	m.ov.regSub = "add"
	m.ov.regPath = dirPath
	m.ov.regLocalIdx = -1
	m.ov.regErr = ""
	m.ov.input = newOverlayInput("キー (1文字・空可): ", "例: P (Enter でラベル欄へ)", sk)
	m.ov.input2 = newOverlayInput("ラベル: ", "表示名 (空なら自動設定)", lbl)
	m.ov.input3 = newOverlayInput("パス: ", "ローカルパス または machine:/path (例: wsl:/home/...)", dirPath)
	m.setRegDirFormFocus(focus)
}

func (m *model) startRegDirEdit() tea.Cmd {
	if m.ov.sel < 0 || m.ov.sel >= len(m.ov.items) {
		return nil
	}
	rc, ok := m.ov.items[m.ov.sel].Payload.(regDirChoice)
	if !ok {
		m.setStatus("設定ファイル以外の項目は変更できません", true)
		return nil
	}
	if rc.entry.Source != "local" || rc.localIdx < 0 {
		m.setStatus("規定・nyancli.toml の項目は直接変更できません (a で local に登録できます)", true)
		return nil
	}
	m.ov.regSub = "edit"
	m.ov.regPath = rc.entry.Path
	m.ov.regLocalIdx = rc.localIdx
	m.ov.regErr = ""
	m.ov.input = newOverlayInput("キー (1文字・空可): ", "1文字キーまたは空", rc.entry.Key)
	m.ov.input2 = newOverlayInput("ラベル: ", "表示名", rc.entry.Label)
	m.ov.input3 = newOverlayInput("パス: ", "ローカルパス または machine:/path (例: wsl:/home/...)", rc.entry.Path)
	m.setRegDirFormFocus(0)
	return textinput.Blink
}

func (m *model) startRegDirDelete() {
	if m.ov.sel < 0 || m.ov.sel >= len(m.ov.items) {
		return
	}
	rc, ok := m.ov.items[m.ov.sel].Payload.(regDirChoice)
	if !ok {
		m.setStatus("設定ファイル以外の項目は削除できません", true)
		return
	}
	if rc.entry.Source != "local" || rc.localIdx < 0 {
		m.setStatus("規定・nyancli.toml の項目はこの画面から削除できません", true)
		return
	}
	m.ov.regSub = "delete"
	m.ov.regLocalIdx = rc.localIdx
	m.ov.regTagName = rc.entry.Label
	m.ov.regPath = rc.entry.Path
}

func (m *model) commitRegDirLocal(nextLocal []RegDirEntry, selectLocalIdx int, okMsg string) {
	if err := saveLocalRegDirs(localConfigPath(m.cfg.Root), nextLocal); err != nil {
		m.setStatus("登録ディレクトリの保存失敗: "+err.Error(), true)
		return
	}
	m.appCfg.replaceRegDirsBySource("local", nextLocal)
	prevSel := m.ov.sel
	m.openRegDirOverlay()
	if selectLocalIdx >= 0 {
		for i, it := range m.ov.items {
			if rc, ok := it.Payload.(regDirChoice); ok && rc.localIdx == selectLocalIdx {
				m.ov.sel = i
				break
			}
		}
	} else if len(m.ov.items) > 0 {
		m.ov.sel = min(max(0, prevSel), len(m.ov.items)-1)
	}
	m.setStatus(okMsg, false)
}

func (m *model) openDriveListOverlay() {
	var items []choiceItem
	for _, d := range listDrives() {
		sc := ""
		if len(d.Root) >= 2 && d.Root[1] == ':' {
			sc = strings.ToUpper(d.Root[:1])
		}
		sub := d.Label
		if d.Total > 0 {
			sub = fmt.Sprintf("%s  空き %s / %s", d.Label, humanSize(int64(d.Free)), humanSize(int64(d.Total)))
		}
		tag := "ドライブ"
		if d.IsWSL {
			tag = "WSL"
		}
		items = append(items, choiceItem{
			Shortcut: sc,
			Label:    d.Root,
			Sub:      strings.TrimSpace(sub),
			Tag:      tag,
			Payload:  d,
		})
	}
	for _, cd := range cachedCloudDirs() {
		items = append(items, choiceItem{
			Label:   cd.Path,
			Sub:     cd.Label,
			Tag:     "クラウド",
			Payload: DriveInfo{Root: cd.Path, Label: cd.Label},
		})
	}
	for _, mc := range m.knownMachinesForHint() {
		items = append(items, choiceItem{
			Label:   mc + ":/",
			Sub:     "リモートのマシン (SSH)",
			Tag:     "SSH",
			Payload: mc,
		})
	}
	m.ov = overlayState{
		kind:  ovDriveList,
		title: "ドライブ・WSL・リモートの切替 (文字キー / Enter / g:使用量グラフ)",
		items: items,
	}
}

func (m *model) openDriveGraphOverlay(filterDrive string) {
	drives := listDrives()
	_ = recordDriveUsage(m.cfg.Root, drives, time.Now())
	logEntries := loadDriveLog(m.cfg.Root)
	items := buildDriveGraphData(drives, logEntries, filterDrive)
	title := "ドライブ使用量グラフ (g/Esc:閉  Enter:開く  state/drive-log.tsv に1日1行記録)"
	if filterDrive != "" {
		title = fmt.Sprintf("ドライブ使用量グラフ [%s]", filterDrive)
	}
	m.ov = overlayState{
		kind:  ovDriveGraph,
		title: title,
		items: items,
	}
}

func (m *model) openDestInputOverlay(title, prompt, initial string, purpose inputPurpose, targets []item) tea.Cmd {
	var items []choiceItem
	seen := map[string]bool{}
	addCand := func(loc, sub, tag string) {
		loc = strings.TrimSpace(loc)
		if loc == "" || strings.HasPrefix(loc, "@") {
			return
		}
		k := strings.ToLower(loc)
		if seen[k] {
			return
		}
		seen[k] = true
		items = append(items, choiceItem{Label: loc, Sub: sub, Tag: tag, Payload: loc})
	}
	op := m.oppositePane()
	if op.Kind.IsWritableDir() {
		addCand(op.DisplayURI(), "反対側ペイン", "反対")
	}
	for _, r := range m.appCfg.RegDirs {
		if r.Path != "" {
			if mc, rdir, ok := splitRemoteRegDirPath(r.Path); ok {
				addCand(formatRemoteURI(mc, rdir), r.Label, "登録")
			} else {
				addCand(normLocal(r.Path), r.Label, "登録")
			}
		}
	}
	for i := len(m.dirHistory) - 1; i >= 0 && len(items) < 16; i-- {
		h := m.dirHistory[i]
		if !h.Kind.IsWritableDir() {
			continue
		}
		loc := h.Dir
		if h.Machine != "" && h.Machine != "local" {
			loc = h.Machine + ":" + h.Dir
		}
		addCand(loc, "履歴 "+h.At.Format("01/02 15:04"), "履歴")
	}
	m.ov = overlayState{
		kind:       ovInput,
		title:      title,
		input:      newOverlayInput(prompt, "C:/path/to/dir または Tab補完 / ↑↓で候補", initial),
		inpPurpose: purpose,
		cnfItems:   targets,
		items:      items,
		sel:        -1,
	}
	return textinput.Blink
}

func (m *model) openDirHistOverlay() tea.Cmd {
	m.syncHistoryFromFile() // もう 1 つのファイラーが足した履歴も出す
	m.ov = overlayState{
		kind:  ovDirHist,
		title: dirHistTitle(len(m.dirHistory)),
		input: newOverlayInput("絞込: ", "パスやマシン名で検索...", ""),
	}
	m.refreshDirHistItems()
	// この PC のフォルダが在るかは裏で調べ、無いものに印を付ける (消さない。Alt+B でまとめて整理)
	var paths []string
	for _, h := range m.dirHistory {
		if h.Kind == ProvLocal {
			paths = append(paths, h.Dir)
		}
	}
	return tea.Batch(textinput.Blink, m.checkHistMissingCmd(paths))
}

func dirHistTitle(n int) string {
	return fmt.Sprintf("ディレクトリ履歴 (%d件 / 絞り込み可 / Enter:開く / Ctrl+D:削除 / Alt+B:無いフォルダを整理 / Esc:閉じる)", n)
}

// deleteDirHist はフォルダの履歴から消す。missingOnly なら、この PC の無いと分かったフォルダをすべて消す
func (m *model) deleteDirHist(one *DirHistRecord, missingOnly bool) int {
	// 消すものはいまのメモリの履歴で決める (変更はファイルにも当てるため、中で model を読まない・数えない)
	key := dirHistKey
	gone := map[string]bool{}
	for _, h := range m.dirHistory {
		if (one != nil && key(h) == key(*one)) || (one == nil && missingOnly && h.Kind == ProvLocal && m.histMissing[h.Dir]) {
			gone[key(h)] = true
		}
	}
	removed := len(gone)
	m.updateHistory(func(d *filerHistoryDoc) {
		kept := d.Dirs[:0:0]
		for _, h := range d.Dirs {
			if !gone[key(h)] {
				kept = append(kept, h)
			}
		}
		d.Dirs = kept
	})
	m.ov.title = dirHistTitle(len(m.dirHistory))
	sel := m.ov.sel
	m.refreshDirHistItems()
	m.ov.sel = min(sel, max(0, len(m.ov.items)-1))
	return removed
}

func (m *model) refreshDirHistItems() {
	q := strings.ToLower(strings.TrimSpace(m.ov.input.Value()))
	var items []choiceItem
	for i := len(m.dirHistory) - 1; i >= 0; i-- {
		h := m.dirHistory[i]
		loc := h.Dir
		if h.Machine != "" && h.Machine != "local" {
			loc = h.Machine + ":" + h.Dir
		}
		if q != "" && !strings.Contains(strings.ToLower(loc), q) {
			continue
		}
		tag := ""
		if h.Kind == ProvLocal {
			tag = m.histMissingTag("local", h.Dir)
		}
		items = append(items, choiceItem{
			Label:   loc,
			Sub:     h.At.Format("01/02 15:04"),
			Tag:     tag,
			Payload: h,
		})
	}
	m.ov.items = items
	m.ov.sel = 0
	m.ov.off = 0
}

func (m *model) openSortOverlay() {
	items := []choiceItem{
		{Shortcut: "N", Label: "名前 (自然順 ↑)", Sub: "img2 < img10 の自然順", Payload: SortNameNatural},
		{Shortcut: "A", Label: "名前 (辞書順 ↑)", Sub: "A→Z", Payload: SortNameAsc},
		{Shortcut: "Z", Label: "名前 (辞書順 ↓)", Sub: "Z→A", Payload: SortNameDesc},
		{Shortcut: "E", Label: "拡張子順 (↑)", Sub: "拡張子別・自然順", Payload: SortExtAsc},
		{Shortcut: "D", Label: "更新日時 (新しい順 ↓)", Sub: "最新ファイルを先頭に", Payload: SortMtimeDesc},
		{Shortcut: "U", Label: "更新日時 (古い順 ↑)", Sub: "古いファイルを先頭に", Payload: SortMtimeAsc},
		{Shortcut: "S", Label: "サイズ (大きい順 ↓)", Sub: "容量の大きい順", Payload: SortSizeDesc},
		{Shortcut: "T", Label: "サイズ (小さい順 ↑)", Sub: "容量の小さい順", Payload: SortSizeAsc},
		{Shortcut: "X", Label: "ソートなし", Sub: "読込順", Payload: SortNone},
	}
	cur := m.activePane().Sort
	sel := 0
	for i, it := range items {
		if it.Payload == cur {
			sel = i
			break
		}
	}
	m.ov = overlayState{
		kind:  ovSort,
		title: fmt.Sprintf("ソート順 [%sペイン] (キーまたは Enter)", paneSideLabel(m.activeTab().Active)),
		items: items,
		sel:   sel,
	}
}

func (m *model) openMaskOverlay(isPathMask bool) tea.Cmd {
	title := "マスク選択 (ワイルドカード 例: *.png;*.jpg / !*.tmp / /正規表現/)"
	purpose := inpMaskSelect
	initial := ""
	if isPathMask {
		title = "パスマスク設定 (表示の絞り込み 例: *.md;!README.md)"
		purpose = inpPathMask
		initial = m.activePane().PathMask
	}
	var items []choiceItem
	for _, pm := range m.appCfg.Masks {
		items = append(items, choiceItem{
			Shortcut: strings.ToUpper(pm.Key),
			Label:    pm.Label,
			Sub:      pm.Mask,
			Payload:  pm.Mask,
		})
	}
	m.ov = overlayState{
		kind:       ovMask,
		title:      title,
		input:      newOverlayInput("マスク: ", "*.go;*.md", initial),
		inpPurpose: purpose,
		items:      items,
	}
	return textinput.Blink
}

func (m *model) openTextInput(title, prompt, placeholder, initial string, purpose inputPurpose) tea.Cmd {
	m.ov = overlayState{
		kind:       ovInput,
		title:      title,
		input:      newOverlayInput(prompt, placeholder, initial),
		inpPurpose: purpose,
	}
	return textinput.Blink
}

func (m *model) openRenameOverlay(items []item) tea.Cmd {
	mode := "single"
	initPat := ""
	if len(items) == 1 {
		initPat = items[0].name
	} else {
		mode = "replace"
	}
	m.ov = overlayState{
		kind:     ovRename,
		title:    fmt.Sprintf("名前の変更 (%d件)  [Tab:欄切替 / F1:単一 F2:置換 F3:正規表現 F4:連番 F5:小文字 F6:大文字 F7:エディタ]", len(items)),
		renMode:  mode,
		renItems: items,
		input:    newOverlayInput("名前/検索: ", "新しい名前 / 検索文字列 / 連番書式(\\N_\\SN(01))", initPat),
		input2:   newOverlayInput("置換後: ", "置換後の文字列", ""),
	}
	m.ov.input2.Blur()
	return textinput.Blink
}

func (m *model) openMarkListOverlay() {
	var items []choiceItem
	var keys []rune
	for k := range m.marks {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	for _, k := range keys {
		mk := m.marks[k]
		loc := mk.Dir
		if mk.Machine != "" && mk.Machine != "local" {
			loc = mk.Machine + ":" + mk.Dir
		}
		items = append(items, choiceItem{
			Shortcut: string(k),
			Label:    loc,
			Sub:      mk.At.Format("15:04:05"),
			Payload:  mk,
		})
	}
	m.ov = overlayState{
		kind:  ovMarkList,
		title: "マーク一覧 (' + キー で移動 / Enter:ジャンプ / d:削除)",
		items: items,
	}
}

func (m *model) handleOverlayKey(k tea.KeyMsg) tea.Cmd {
	key := keyMsgToCanon(k)
	if key == "ctrl+c" {
		return m.quitApp()
	}
	switch m.ov.kind {
	case ovConfirm:
		return m.handleConfirmKey(key)
	case ovConflict:
		return m.handleConflictKey(key)
	case ovCommand:
		return m.handleCommandKey(k, key)
	case ovHelp:
		return m.handleHelpKey(k, key)
	case ovDirHist:
		return m.handleDirHistKey(k, key)
	case ovRegDir:
		return m.handleRegDirKey(k, key)
	case ovDriveList, ovDriveGraph, ovSort, ovMarkList:
		return m.handleListOverlayKey(k, key)
	case ovBookmarkList, ovItemHist, ovDirStack, ovTabPopup, ovWorkListLoad, ovTabGroupLoad, ovRepoList, ovExtList, ovCodePage, ovFunctionList, ovLineMarkList, ovCmdFileList:
		return m.handleChooserKey(k, key)
	case ovContextMenu, ovOSShellMenu:
		return m.handleContextMenuKey(key)
	case ovMask:
		return m.handleMaskKey(k, key)
	case ovInput:
		return m.handleInputOverlayKey(k, key)
	case ovRename:
		return m.handleRenameKey(k, key)
	case ovOptionDlg:
		return m.handleOptionDlgKey(k, key)
	case ovDotNyan:
		return m.handleDotNyanKey(k, key)
	case ovPack:
		return m.handlePackKey(k, key)
	}
	m.ov = overlayState{}
	return nil
}

func (m *model) handleConfirmKey(key string) tea.Cmd {
	ov := m.ov
	m.ov = overlayState{}
	yes := key == "y" || key == "enter"
	switch ov.cnfPurpose {
	case cnfExit:
		if yes {
			return m.quitApp()
		}
		m.setStatus("終了を取り消した", false)
	case cnfScriptMsg:
		if yes {
			m.scriptModalResult = "Yes"
		} else {
			m.scriptModalResult = "No"
		}
		return m.stepExeScript()
	case cnfRemoteArcFetch:
		if yes {
			return m.openRemoteArchive(m.activePane(), ov.openItem, true)
		}
		m.setStatus("取り消した", false)
	case cnfCloudFetch:
		if yes {
			return m.cloudFetchPreview(ov.openItem, true)
		}
		m.setStatus("ダウンロードを取り消した", false)
	case cnfOpenExec:
		if yes {
			return m.startOpenOS(ov.openItem, true)
		}
		m.setStatus("起動を取り消した", false)
	case cnfDelete, cnfCompleteDelete:
		if yes {
			return m.submitDelete(ov.cnfItems, ov.cnfPurpose == cnfCompleteDelete)
		}
		m.setStatus("削除を取り消した", false)
	case cnfCopy:
		if yes {
			return m.submitCopyOrMove(false, ov.cnfItems, ov.cnfDstMachine, ov.cnfDstDir)
		}
		m.setStatus("コピーを取り消した", false)
	case cnfMove:
		if yes {
			return m.submitCopyOrMove(true, ov.cnfItems, ov.cnfDstMachine, ov.cnfDstDir)
		}
		m.setStatus("移動を取り消した", false)
	case cnfUnpack:
		if yes {
			mode := ov.cnfUnpackMode
			if mode == "" && ov.cnfUnpackCD2 {
				mode = "cd2"
			}
			if len(ov.cnfItems) > 0 {
				return m.submitUnpackMulti(ov.cnfItems, ov.cnfUnpackSkip, ov.cnfDstDir, mode, ov.cnfUnpackOW)
			}
			return m.submitUnpackArchive(ov.openItem.path, ov.openItem.name, ov.cnfDstDir, mode, ov.cnfUnpackOW)
		}
		m.setStatus("解凍を取り消した", false)
	case cnfEmptyTrash:
		if yes {
			return m.submitEmptyTrash()
		}
		m.setStatus("ごみ箱を空にするのを中止した", false)
	case cnfCreateAndCopy, cnfCreateAndMove:
		isMove := ov.cnfPurpose == cnfCreateAndMove
		if yes {
			if !m.cfg.DryRun && ov.cnfDstDir != "" {
				if err := os.MkdirAll(filepath.FromSlash(ov.cnfDstDir), 0o755); err != nil {
					m.setStatus("フォルダ作成失敗: "+err.Error(), true)
					return nil
				}
			}
			return m.startCopyOrMoveTo(isMove, ov.cnfItems, ov.cnfDstMachine, ov.cnfDstDir, ov.cnfDstLabel, false)
		}
		m.setStatus("操作を取り消した", false)
	}
	return nil
}

func (m *model) handleConflictKey(key string) tea.Cmd {
	cp := m.ov.conflict
	if cp == nil {
		m.ov = overlayState{}
		return nil
	}
	var act *ConflictAction
	switch key {
	case "o":
		a := ConflictOverwrite
		act = &a
	case "n":
		a := ConflictOverwriteNewer
		act = &a
	case "s":
		a := ConflictSkip
		act = &a
	case "r":
		a := ConflictAutoRename
		act = &a
	case "a":
		m.ov.applyAll = !m.ov.applyAll
		return nil
	case "esc", "c":
		a := ConflictCancel
		act = &a
	}
	if act == nil {
		return nil
	}
	cp.Reply <- ConflictChoice{Action: *act, ApplyAll: m.ov.applyAll}
	m.ov = overlayState{}
	return nil
}

func (m *model) handleCommandKey(k tea.KeyMsg, key string) tea.Cmd {
	switch key {
	case "esc":
		m.ov = overlayState{}
		return nil
	case "enter":
		raw := strings.TrimSpace(m.ov.input.Value())
		if raw == "" && len(m.ov.items) > 0 && m.ov.sel >= 0 && m.ov.sel < len(m.ov.items) {
			raw = m.ov.items[m.ov.sel].Label
		}
		m.ov = overlayState{}
		if raw == "" {
			return nil
		}
		n := m.historyMax()
		m.updateHistory(func(d *filerHistoryDoc) { d.Commands = pushInputHist(d.Commands, raw, n) })
		return m.executeCommandString(raw, false)
	case "tab":
		if len(m.ov.items) > 0 && m.ov.sel >= 0 && m.ov.sel < len(m.ov.items) {
			m.ov.input.SetValue(m.ov.items[m.ov.sel].Label + " ")
			m.ov.input.CursorEnd()
		}
		return nil
	case "up", "ctrl+p":
		if len(m.ov.items) > 0 && m.ov.sel > 0 {
			m.ov.sel--
		} else if m.ov.cmdHistIdx > 0 {
			m.ov.cmdHistIdx--
			m.ov.input.SetValue(m.ov.cmdHist[m.ov.cmdHistIdx])
			m.ov.input.CursorEnd()
			m.refreshCommandMatches()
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
	m.refreshCommandMatches()
	return c
}

func (m *model) handleHelpKey(k tea.KeyMsg, key string) tea.Cmd {
	if m.ov.helpFiltering {
		switch key {
		case "esc":
			m.ov.helpFiltering = false
			m.ov.input.Blur()
			if m.ov.input.Value() != "" {
				m.ov.input.SetValue("")
				m.refreshHelpItems()
			}
			return nil
		case "enter":
			m.ov.helpFiltering = false
			m.ov.input.Blur()
			return nil
		case "up", "ctrl+p":
			m.moveHelpSel(-1)
			return nil
		case "down", "ctrl+n":
			m.moveHelpSel(1)
			return nil
		case "pgup", "ctrl+u":
			m.moveHelpSel(-10)
			return nil
		case "pgdn", "ctrl+d":
			m.moveHelpSel(10)
			return nil
		}
		var c tea.Cmd
		m.ov.input, c = m.ov.input.Update(k)
		m.refreshHelpItems()
		return c
	}

	switch key {
	case "esc", "q", "?":
		m.ov = overlayState{}
		return nil
	case "/":
		m.ov.helpFiltering = true
		m.ov.input.Focus()
		return textinput.Blink
	case "enter":
		if len(m.ov.items) > 0 && m.ov.sel >= 0 && m.ov.sel < len(m.ov.items) && !m.ov.items[m.ov.sel].IsHeader {
			cmdStr, _ := m.ov.items[m.ov.sel].Payload.(string)
			m.ov = overlayState{}
			return m.executeCommandString(cmdStr, false)
		}
		m.ov = overlayState{}
		return nil
	case "up", "k", "ctrl+p":
		m.moveHelpSel(-1)
		return nil
	case "down", "j", "ctrl+n":
		m.moveHelpSel(1)
		return nil
	case "pgup", "ctrl+u":
		m.moveHelpSel(-10)
		return nil
	case "pgdn", "ctrl+d":
		m.moveHelpSel(10)
		return nil
	case "home":
		m.moveHelpSel(-len(m.ov.items))
		return nil
	case "end", "shift+g":
		m.moveHelpSel(len(m.ov.items))
		return nil
	}
	return nil
}

func (m *model) handleDirHistKey(k tea.KeyMsg, key string) tea.Cmd {
	switch key {
	case "esc":
		m.ov = overlayState{}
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
	case "enter":
		if m.ov.sel >= 0 && m.ov.sel < len(m.ov.items) {
			h := m.ov.items[m.ov.sel].Payload.(DirHistRecord)
			m.ov = overlayState{}
			return m.openPaneLocation(m.activePane(), h.Kind, h.Machine, h.Dir, h.SelKey)
		}
		m.ov = overlayState{}
		return nil
	case "ctrl+d", "delete":
		if m.ov.sel >= 0 && m.ov.sel < len(m.ov.items) {
			h := m.ov.items[m.ov.sel].Payload.(DirHistRecord)
			m.deleteDirHist(&h, false)
			m.setStatus("履歴から消した: "+h.Dir, false)
		}
		return nil
	case "alt+b":
		n := m.deleteDirHist(nil, true)
		m.setStatus(fmt.Sprintf("無いフォルダの履歴を %d件 整理した (調べ終わっていないもの・リモートは残す)", n), false)
		return nil
	}
	var c tea.Cmd
	m.ov.input, c = m.ov.input.Update(k)
	m.refreshDirHistItems()
	return c
}

func (m *model) handleRegDirKey(k tea.KeyMsg, key string) tea.Cmd {
	switch m.ov.regSub {
	case "delete":
		switch key {
		case "y", "enter":
			local := m.appCfg.localRegDirs()
			idx := m.ov.regLocalIdx
			m.ov.regSub = ""
			if idx >= 0 && idx < len(local) {
				removed := local[idx]
				next := append([]RegDirEntry(nil), local[:idx]...)
				next = append(next, local[idx+1:]...)
				m.commitRegDirLocal(next, -1, "登録ディレクトリを削除した: "+removed.Label)
			}
			return nil
		case "n", "esc", "q":
			m.ov.regSub = ""
			m.setStatus("削除を取り消した", false)
			return nil
		}
		return nil

	case "add", "edit":
		switch key {
		case "esc":
			m.ov.regSub = ""
			m.ov.regErr = ""
			return nil
		case "tab", "down":
			m.setRegDirFormFocus((m.ov.regFocus + 1) % 3)
			return textinput.Blink
		case "shift+tab", "up":
			m.setRegDirFormFocus((m.ov.regFocus + 2) % 3)
			return textinput.Blink
		case "enter", "ctrl+enter":
			if key == "enter" && m.ov.regFocus < 2 {
				m.setRegDirFormFocus(m.ov.regFocus + 1)
				return textinput.Blink
			}
			dirPath, ok, reason := m.normalizeAndValidateRegDirInput(m.ov.input3.Value())
			if !ok {
				m.ov.regErr = reason
				m.setRegDirFormFocus(2)
				m.setStatus(reason, true)
				return textinput.Blink
			}
			m.ov.regErr = ""
			m.ov.regPath = dirPath
			kStr := normalizeRegDirKeyInput(m.ov.input.Value())
			lbl := strings.TrimSpace(m.ov.input2.Value())
			if lbl == "" {
				lbl = regDirDefaultLabel(dirPath)
			}
			local := m.appCfg.localRegDirs()
			next := append([]RegDirEntry(nil), local...)
			sub := m.ov.regSub
			idx := m.ov.regLocalIdx
			m.ov.regSub = ""
			if sub == "add" {
				next = append(next, RegDirEntry{Key: kStr, Label: lbl, Path: dirPath, Source: "local"})
				msg := fmt.Sprintf("登録追加・保存した: %s (%s)", lbl, dirPath)
				if kStr != "" {
					msg = fmt.Sprintf("登録追加・保存した [%s]: %s (%s)", kStr, lbl, dirPath)
				}
				m.commitRegDirLocal(next, len(next)-1, msg)
			} else if idx >= 0 && idx < len(next) {
				next[idx].Key = kStr
				next[idx].Label = lbl
				next[idx].Path = dirPath
				m.commitRegDirLocal(next, idx, "登録を更新・保存した: "+lbl)
			}
			return nil
		}
		var c tea.Cmd
		m.ov.regErr = ""
		switch m.ov.regFocus {
		case 1:
			m.ov.input2, c = m.ov.input2.Update(k)
		case 2:
			m.ov.input3, c = m.ov.input3.Update(k)
		default:
			m.ov.input, c = m.ov.input.Update(k)
		}
		return c
	}

	switch key {
	case "esc", "q":
		m.ov = overlayState{}
		return nil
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
	case "home":
		m.ov.sel = 0
		return nil
	case "end":
		if len(m.ov.items) > 0 {
			m.ov.sel = len(m.ov.items) - 1
		}
		return nil
	case "enter", "shift+enter":
		if m.ov.sel >= 0 && m.ov.sel < len(m.ov.items) {
			it := m.ov.items[m.ov.sel]
			opp := key == "shift+enter"
			m.ov = overlayState{}
			return m.applyListOverlayChoice(it, opp)
		}
		m.ov = overlayState{}
		return nil
	case "a":
		dirPath, ok, _ := m.currentPaneRegDirTarget("")
		if !ok {
			dirPath = ""
		}
		m.startRegDirAdd(dirPath)
		return textinput.Blink
	case "r":
		return m.startRegDirEdit()
	case "d", "delete":
		m.startRegDirDelete()
		return nil
	case "shift+k", "shift+up", "<":
		if m.ov.sel >= 0 && m.ov.sel < len(m.ov.items) {
			rc, ok := m.ov.items[m.ov.sel].Payload.(regDirChoice)
			if !ok || rc.entry.Source != "local" || rc.localIdx < 0 {
				m.setStatus("並べ替えできるのは state/nyancli.local.toml 保存項目のみです", true)
				return nil
			}
			local := m.appCfg.localRegDirs()
			if rc.localIdx > 0 && rc.localIdx < len(local) {
				next := append([]RegDirEntry(nil), local...)
				next[rc.localIdx-1], next[rc.localIdx] = next[rc.localIdx], next[rc.localIdx-1]
				m.commitRegDirLocal(next, rc.localIdx-1, "登録ディレクトリの順序を保存した")
			}
		}
		return nil
	case "shift+j", "shift+down", ">":
		if m.ov.sel >= 0 && m.ov.sel < len(m.ov.items) {
			rc, ok := m.ov.items[m.ov.sel].Payload.(regDirChoice)
			if !ok || rc.entry.Source != "local" || rc.localIdx < 0 {
				m.setStatus("並べ替えできるのは state/nyancli.local.toml 保存項目のみです", true)
				return nil
			}
			local := m.appCfg.localRegDirs()
			if rc.localIdx >= 0 && rc.localIdx+1 < len(local) {
				next := append([]RegDirEntry(nil), local...)
				next[rc.localIdx+1], next[rc.localIdx] = next[rc.localIdx], next[rc.localIdx+1]
				m.commitRegDirLocal(next, rc.localIdx+1, "登録ディレクトリの順序を保存した")
			}
		}
		return nil
	}

	// 1文字キー または Shift+文字キー で即ジャンプ
	jumpKey := ""
	if len([]rune(key)) == 1 {
		jumpKey = key
	} else if strings.HasPrefix(key, "shift+") {
		tail := strings.TrimPrefix(key, "shift+")
		if len([]rune(tail)) == 1 {
			jumpKey = tail
		}
	}
	if jumpKey != "" {
		for _, it := range m.ov.items {
			if it.Shortcut != "" && strings.EqualFold(it.Shortcut, jumpKey) {
				m.ov = overlayState{}
				return m.applyListOverlayChoice(it, false)
			}
		}
	}
	return nil
}

func (m *model) handleListOverlayKey(k tea.KeyMsg, key string) tea.Cmd {
	switch key {
	case "esc", "q":
		m.ov = overlayState{}
		return nil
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
	case "enter", "shift+enter":
		if m.ov.sel >= 0 && m.ov.sel < len(m.ov.items) {
			it := m.ov.items[m.ov.sel]
			opp := key == "shift+enter"
			m.ov = overlayState{}
			return m.applyListOverlayChoice(it, opp)
		}
		m.ov = overlayState{}
		return nil
	}
	if m.ov.kind == ovDriveList && key == "g" {
		m.ov = overlayState{}
		m.openDriveGraphOverlay("")
		return nil
	}
	if m.ov.kind == ovDriveGraph && key == "g" {
		m.ov = overlayState{}
		return nil
	}
	if m.ov.kind == ovMarkList && key == "d" && m.ov.sel >= 0 && m.ov.sel < len(m.ov.items) {
		mk := m.ov.items[m.ov.sel].Payload.(VimMark)
		delete(m.marks, mk.Key)
		m.openMarkListOverlay()
		return nil
	}
	// 1文字ショートカットキーでの即ジャンプ (G, L, S, ')
	if len([]rune(key)) == 1 {
		upper := strings.ToUpper(key)
		for _, it := range m.ov.items {
			if strings.EqualFold(it.Shortcut, upper) {
				kind := m.ov.kind
				m.ov = overlayState{}
				_ = kind
				return m.applyListOverlayChoice(it, false)
			}
		}
	}
	return nil
}

func (m *model) openRegDirEntry(pane *PaneState, rd RegDirEntry) tea.Cmd {
	if machine, dir, isRemote := splitRemoteRegDirPath(rd.Path); isRemote {
		if canon, ok := m.resolveKnownMachineCached(machine); ok {
			machine = canon
		}
		return m.openPaneLocation(pane, ProvRemote, machine, dir, "")
	}
	p := normLocal(rd.Path)
	return m.openPaneLocation(pane, ProvLocal, "local", p, "")
}

func (m *model) applyListOverlayChoice(it choiceItem, opposite bool) tea.Cmd {
	pane := m.activePane()
	if opposite {
		pane = m.oppositePane()
	}
	switch v := it.Payload.(type) {
	case SortMode:
		m.applyPaneSort(pane, v)
		m.setStatus("ソート変更: "+v.ShortLabel(), false)
		return nil
	case regDirChoice:
		return m.openRegDirEntry(pane, v.entry)
	case RegDirEntry:
		return m.openRegDirEntry(pane, v)
	case DriveInfo:
		return m.openPaneLocation(pane, ProvLocal, "local", v.Root, "")
	case VimMark:
		return m.openPaneLocation(pane, v.Kind, v.Machine, v.Dir, v.SelKey)
	case string:
		if strings.HasSuffix(it.Label, ":/") {
			return m.openPaneLocation(pane, ProvRemote, v, "/", "")
		}
		return m.openPaneLocation(pane, ProvLocal, "local", v, "")
	}
	return nil
}

func (m *model) handleContextMenuKey(key string) tea.Cmd {
	kind := m.ov.kind
	switch key {
	case "esc", "q":
		m.ov = overlayState{}
		return nil
	case "shift+x":
		if kind == ovContextMenu {
			m.ov = overlayState{}
			return nil
		}
	case "x":
		if kind == ovOSShellMenu {
			m.ov = overlayState{}
			return nil
		}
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
	case "home":
		m.ov.sel = 0
		return nil
	case "end", "shift+g":
		if len(m.ov.items) > 0 {
			m.ov.sel = len(m.ov.items) - 1
		}
		return nil
	case "enter":
		if m.ov.sel >= 0 && m.ov.sel < len(m.ov.items) {
			it := m.ov.items[m.ov.sel]
			m.ov = overlayState{}
			if kind == ovContextMenu {
				if cmdStr, ok := it.Payload.(string); ok {
					return m.executeCommandString(cmdStr, false)
				}
			} else if kind == ovOSShellMenu {
				if act, ok := it.Payload.(osShellAction); ok {
					return m.runOSShellAction(act)
				}
			}
		}
		m.ov = overlayState{}
		return nil
	}
	if kind == ovOSShellMenu && len(key) == 1 && key[0] >= '1' && key[0] <= '9' {
		for _, it := range m.ov.items {
			if it.Shortcut == key {
				m.ov = overlayState{}
				if act, ok := it.Payload.(osShellAction); ok {
					return m.runOSShellAction(act)
				}
			}
		}
	}
	return nil
}

func (m *model) handleMaskKey(k tea.KeyMsg, key string) tea.Cmd {
	switch key {
	case "esc":
		m.ov = overlayState{}
		return nil
	case "enter":
		val := strings.TrimSpace(m.ov.input.Value())
		purpose := m.ov.inpPurpose
		m.ov = overlayState{}
		m.recordInputHistory(purpose, val)
		if purpose == inpPathMask {
			m.activePane().PathMask = val
			m.setStatus("パスマスク: "+val, false)
		} else {
			m.applyMaskSelect(val)
		}
		return nil
	}
	// Ctrl+キーまたは入力空時ショートカットでプリセット選択
	if strings.HasPrefix(key, "alt+") {
		sc := strings.TrimPrefix(key, "alt+")
		for _, it := range m.ov.items {
			if strings.EqualFold(it.Shortcut, sc) {
				mask := it.Payload.(string)
				purpose := m.ov.inpPurpose
				m.ov = overlayState{}
				if purpose == inpPathMask {
					m.activePane().PathMask = mask
				} else {
					m.applyMaskSelect(mask)
				}
				return nil
			}
		}
	}
	switch key {
	case "up", "ctrl+p":
		m.recallInputHistory(-1)
		return nil
	case "down", "ctrl+n":
		m.recallInputHistory(1)
		return nil
	}
	var c tea.Cmd
	m.ov.input, c = m.ov.input.Update(k)
	return c
}

func (m *model) handleInputOverlayKey(k tea.KeyMsg, key string) tea.Cmd {
	recalled := false
	switch key {
	case "esc":
		if m.ov.inpPurpose == inpFindText && m.mode == ModeTextViewer && m.tv.SearchSaved {
			m.tv.CurLine = m.tv.SearchStartLine
			m.tv.CurCol = m.tv.SearchStartCol
			m.tv.Scroll = m.tv.SearchStartScroll
			m.tv.SearchSaved = false
		}
		wasScript := m.ov.inpPurpose == inpScriptVar && m.script != nil
		m.ov = overlayState{}
		if wasScript {
			m.scriptModalResult = "Cancel"
			m.script.InputVar = ""
			return m.stepExeScript()
		}
		return nil
	case "enter":
		if m.ov.inpPurpose == inpFindText && m.mode == ModeTextViewer {
			m.tv.SearchSaved = false
		}
		val := strings.TrimSpace(m.ov.input.Value())
		purpose := m.ov.inpPurpose
		savedItems := m.ov.cnfItems
		savedTag := m.ov.cnfDstLabel
		m.ov = overlayState{}
		m.recordInputHistory(purpose, val)
		if purpose == inpGetHash || purpose == inpBookmarkMemo || purpose == inpFindTag {
			m.ov.cnfDstLabel = savedTag
		}
		cmd := m.applyTextInputWithItems(purpose, val, savedItems)
		if purpose == inpGetHash || purpose == inpBookmarkMemo || purpose == inpFindTag {
			m.ov.cnfDstLabel = ""
		}
		return cmd
	case "tab":
		if m.ov.inpPurpose == inpCopyTo || m.ov.inpPurpose == inpMoveTo || m.ov.inpPurpose == inpChangeOppDir {
			comp, cands := completeLocalDirPath(m.ov.input.Value(), m.activePane().Dir)
			if comp != m.ov.input.Value() {
				m.ov.input.SetValue(comp)
				m.ov.input.CursorEnd()
			}
			if len(cands) > 1 {
				m.setStatus(fmt.Sprintf("補完候補 (%d): %s", len(cands), strings.Join(cands[:min(5, len(cands))], ", ")), false)
			}
			return nil
		}
	case "up", "ctrl+p":
		if len(m.ov.items) > 0 {
			if m.ov.sel <= 0 {
				m.ov.sel = len(m.ov.items) - 1
			} else {
				m.ov.sel--
			}
			m.ov.input.SetValue(m.ov.items[m.ov.sel].Label)
			m.ov.input.CursorEnd()
			return nil
		}
		// 候補の無い入力欄 (検索など) では、↑↓ で前に入れた語をたどる (history_store.go)
		if !m.recallInputHistory(-1) {
			return nil
		}
		recalled = true
	case "down", "ctrl+n":
		if len(m.ov.items) > 0 {
			if m.ov.sel+1 >= len(m.ov.items) {
				m.ov.sel = 0
			} else {
				m.ov.sel++
			}
			m.ov.input.SetValue(m.ov.items[m.ov.sel].Label)
			m.ov.input.CursorEnd()
			return nil
		}
		if !m.recallInputHistory(1) {
			return nil
		}
		recalled = true
	}
	var c tea.Cmd
	if !recalled {
		m.ov.input, c = m.ov.input.Update(k)
	}
	if m.ov.inpPurpose == inpFindText && m.mode == ModeTextViewer {
		m.tv.updateSearch(m.ov.input.Value())
		m.tv.ensureCaretVisible(max(1, m.bodyH()-2))
	}
	return c
}

func (m *model) handlePackKey(k tea.KeyMsg, key string) tea.Cmd {
	switch key {
	case "esc":
		m.ov = overlayState{}
		return nil
	case "up", "ctrl+p", "shift+tab":
		if n := len(m.ov.packFormats); n > 0 {
			m.ov.packFmtIdx = (m.ov.packFmtIdx - 1 + n) % n
			m.ov.packErr = ""
			opt := m.ov.packFormats[m.ov.packFmtIdx]
			m.ov.input.SetValue(replacePackExt(m.ov.input.Value(), opt.ID))
			m.ov.input.CursorEnd()
		}
		return nil
	case "down", "ctrl+n", "tab":
		if n := len(m.ov.packFormats); n > 0 {
			m.ov.packFmtIdx = (m.ov.packFmtIdx + 1) % n
			m.ov.packErr = ""
			opt := m.ov.packFormats[m.ov.packFmtIdx]
			m.ov.input.SetValue(replacePackExt(m.ov.input.Value(), opt.ID))
			m.ov.input.CursorEnd()
		}
		return nil
	case "enter":
		if m.ov.packFmtIdx < 0 || m.ov.packFmtIdx >= len(m.ov.packFormats) {
			return nil
		}
		opt := m.ov.packFormats[m.ov.packFmtIdx]
		if !opt.Available {
			msg := opt.Reason
			if msg == "" {
				msg = opt.Label + " は利用できません"
			}
			m.ov.packErr = msg
			m.setStatus(msg, true)
			return nil
		}
		name := strings.TrimSpace(m.ov.input.Value())
		if name == "" {
			m.ov.packErr = "アーカイブ名を入力してください"
			return nil
		}
		if detectPackFormatFromFilename(name) == "" {
			name += opt.Ext
		}
		items := m.ov.packItems
		dstDir := m.ov.packDstDir
		toCurr := m.ov.packToCurr
		m.ov = overlayState{}
		m.lastPackFormat = opt.ID
		return m.submitPackArchive(items, opt.ID, name, dstDir, toCurr)
	}
	if strings.HasPrefix(key, "alt+") && len(key) == 5 && key[4] >= '1' && key[4] <= '9' {
		idx := int(key[4] - '1')
		if idx >= 0 && idx < len(m.ov.packFormats) {
			m.ov.packFmtIdx = idx
			m.ov.packErr = ""
			opt := m.ov.packFormats[idx]
			m.ov.input.SetValue(replacePackExt(m.ov.input.Value(), opt.ID))
			m.ov.input.CursorEnd()
			return nil
		}
	}
	var c tea.Cmd
	m.ov.input, c = m.ov.input.Update(k)
	m.ov.packErr = ""
	return c
}

func (m *model) handleRenameKey(k tea.KeyMsg, key string) tea.Cmd {
	switch key {
	case "esc":
		m.ov = overlayState{}
		return nil
	case "tab":
		if m.ov.renMode == "replace" || m.ov.renMode == "regex" {
			m.ov.focus2 = !m.ov.focus2
			if m.ov.focus2 {
				m.ov.input.Blur()
				m.ov.input2.Focus()
			} else {
				m.ov.input2.Blur()
				m.ov.input.Focus()
			}
		}
		return nil
	case "f1":
		m.ov.renMode = "single"
		m.ov.focus2 = false
		m.ov.input2.Blur()
		m.ov.input.Focus()
		return nil
	case "f2":
		m.ov.renMode = "replace"
		return nil
	case "f3":
		m.ov.renMode = "regex"
		return nil
	case "f4":
		m.ov.renMode = "serial"
		m.ov.focus2 = false
		m.ov.input2.Blur()
		m.ov.input.Focus()
		if m.ov.input.Value() == "" {
			m.ov.input.SetValue(`\N_\SN(01)`)
			m.ov.input.CursorEnd()
		}
		return nil
	case "f5":
		m.ov.renMode = "lower"
		m.ov.focus2 = false
		m.ov.input2.Blur()
		return nil
	case "f6":
		m.ov.renMode = "upper"
		m.ov.focus2 = false
		m.ov.input2.Blur()
		return nil
	case "f7":
		items := m.ov.renItems
		m.ov = overlayState{}
		return m.startRenameInEditor(items)
	case "enter":
		pat := m.ov.input.Value()
		repl := m.ov.input2.Value()
		mode := m.ov.renMode
		items := m.ov.renItems
		m.ov = overlayState{}
		return m.executeRename(items, mode, pat, repl)
	}
	var c tea.Cmd
	if m.ov.focus2 {
		m.ov.input2, c = m.ov.input2.Update(k)
	} else {
		m.ov.input, c = m.ov.input.Update(k)
	}
	return c
}

// renderOverlay は現在のモーダル/オーバーレイを描画する。
func (m *model) renderOverlay(w, h int) []string {
	boxW := overlayBoxW(w, m.ov.kind) // パスの一覧は画面の幅に合わせて広げる (path_fit.go)
	innerW := boxW - 4
	var lines []string

	m.ov.input.Width = max(12, innerW-ansi.StringWidth(m.ov.input.Prompt)-4)

	switch m.ov.kind {
	case ovCommand:
		lines = append(lines, m.ov.input.View())
		lines = append(lines, stSub.Render(strings.Repeat(g.Rule, innerW)))
		maxShow := min(max(h-8, 4), 14)
		lines = append(lines, m.renderChoiceRows(innerW, maxShow)...)
	case ovHelp:
		lines = append(lines, m.ov.input.View())
		lines = append(lines, stSub.Render(strings.Repeat(g.Rule, innerW)))
		maxShow := max(h-7, 6)
		if len(m.ov.items) == 0 {
			lines = append(lines, stSub.Render(fit(" (一致する機能がありません)", innerW)))
		} else {
			lines = append(lines, m.renderChoiceRows(innerW, maxShow)...)
		}
	case ovDirHist:
		lines = append(lines, m.ov.input.View())
		lines = append(lines, stSub.Render(strings.Repeat(g.Rule, innerW)))
		maxShow := max(h-9, 6)
		lines = append(lines, m.renderChoiceRows(innerW, maxShow)...)
		lines = append(lines, m.selectedPathLines(innerW)...)
	case ovRegDir:
		reserved := 0
		if m.ov.regSub == "add" || m.ov.regSub == "edit" {
			modeLbl := "現在のフォルダを登録"
			if m.ov.regSub == "add" && strings.TrimSpace(m.ov.regPath) == "" {
				modeLbl = "フォルダを登録 (ローカル / machine:/path)"
			} else if m.ov.regSub == "edit" {
				modeLbl = "登録のキー・ラベル・パスを変更"
			}
			headerSub := m.ov.regPath
			if headerSub == "" {
				if machines := m.knownMachinesForHint(); len(machines) > 0 {
					headerSub = "SSH: " + strings.Join(machines, ", ")
				}
			}
			lines = append(lines, stBold.Render(" ["+modeLbl+"] ")+stSub.Render(fit(headerSub, max(12, innerW-ansi.StringWidth(modeLbl)-5))))
			m.ov.input.Width = max(8, innerW-ansi.StringWidth(m.ov.input.Prompt)-4)
			m.ov.input2.Width = max(10, innerW-ansi.StringWidth(m.ov.input2.Prompt)-4)
			m.ov.input3.Width = max(10, innerW-ansi.StringWidth(m.ov.input3.Prompt)-4)
			lines = append(lines, m.ov.input.View())
			lines = append(lines, m.ov.input2.View())
			lines = append(lines, m.ov.input3.View())
			if m.ov.regErr != "" {
				lines = append(lines, stErr.Render(" "+fit(m.ov.regErr, max(12, innerW-2))))
				reserved++
			}
			hint := " Enter:次欄/保存  Tab/↑↓:欄移動  Ctrl+Enter:即保存  Esc:戻る"
			if machines := m.knownMachinesForHint(); len(machines) > 0 && innerW >= 60 {
				hint += "  (SSH: " + strings.Join(machines, ",") + ")"
			}
			lines = append(lines, stSub.Render(fit(hint, innerW)))
			lines = append(lines, stSub.Render(strings.Repeat(g.Rule, innerW)))
			reserved += 6
		} else if m.ov.regSub == "delete" {
			lines = append(lines, stWait.Bold(true).Render(fmt.Sprintf(" 削除確認: %s (%s) を state/nyancli.local.toml から削除しますか？", m.ov.regTagName, m.ov.regPath)))
			lines = append(lines, " "+stKey.Render("[y / Enter]")+" 削除   "+stKey.Render("[n / Esc]")+" 戻る")
			lines = append(lines, stSub.Render(strings.Repeat(g.Rule, innerW)))
			reserved = 3
		}
		maxShow := min(max(h-8-reserved, 4), 18)
		lines = append(lines, m.renderChoiceRows(innerW, maxShow)...)
		if len(m.ov.items) == 0 {
			lines = append(lines, stSub.Render(" (項目なし)"))
		}
		lines = append(lines, stSub.Render(strings.Repeat(g.Rule, innerW)))
		lines = append(lines, stSub.Render(" Enter:開く  Shift+Enter:反対側  a:現在フォルダ登録  r:編集  d:削除  K/J(< >):並替  Esc:閉"))
	case ovDriveList, ovSort, ovMarkList, ovContextMenu, ovOSShellMenu:
		maxShow := min(max(h-6, 6), 20)
		lines = append(lines, m.renderChoiceRows(innerW, maxShow)...)
		if len(m.ov.items) == 0 {
			lines = append(lines, stSub.Render(" (項目なし)"))
		}
	case ovBookmarkList, ovItemHist, ovDirStack, ovTabPopup, ovWorkListLoad, ovTabGroupLoad, ovRepoList, ovExtList, ovCodePage, ovFunctionList, ovLineMarkList, ovCmdFileList:
		lines = append(lines, m.renderListOverlay(innerW, max(h-6, 12))...)
	case ovOptionDlg:
		// 高さは画面の 9 割にそろえる (タブを切り替えても枠の大きさが変わらない)。枠・見出しの 4 行を除く
		lines = append(lines, m.renderOptionDlg(innerW, max(min(h-6, h*9/10-4), 12))...)
	case ovDotNyan:
		lines = append(lines, m.renderDotNyanOverlay(innerW)...)
	case ovDriveGraph:
		maxShow := min(max(h-10, 5), 14)
		lines = append(lines, m.renderChoiceRows(innerW, maxShow)...)
		if len(m.ov.items) == 0 {
			lines = append(lines, stSub.Render(" (ドライブなし)"))
		} else if m.ov.sel >= 0 && m.ov.sel < len(m.ov.items) {
			if d, ok := m.ov.items[m.ov.sel].Payload.(DriveInfo); ok {
				lines = append(lines, stSub.Render(strings.Repeat(g.Rule, innerW)))
				lines = append(lines, stNote.Render(" 日別推移ログ ("+d.Root+"):"))
				logs := loadDriveLog(m.cfg.Root)
				var hist []driveLogEntry
				for _, e := range logs {
					if strings.EqualFold(e.Root, d.Root) {
						hist = append(hist, e)
					}
				}
				start := max(0, len(hist)-5)
				for i := len(hist) - 1; i >= start; i-- {
					e := hist[i]
					pct := 0.0
					if e.Total > 0 {
						pct = float64(e.Used) * 100 / float64(e.Total)
					}
					lines = append(lines, fmt.Sprintf("  %s  %s  使用 %s / %s (%.1f%%)",
						e.Date, asciiBar(int64(e.Used/1024), int64(e.Total/1024), 14),
						humanSize(int64(e.Used)), humanSize(int64(e.Total)), pct))
				}
			}
		}
	case ovMask:
		lines = append(lines, m.ov.input.View())
		lines = append(lines, stSub.Render("プリセット (Alt+キー):"))
		for _, it := range m.ov.items {
			lines = append(lines, fmt.Sprintf("  %s  %-14s %s", stKey.Render("Alt+"+it.Shortcut), it.Label, stSub.Render(it.Sub)))
		}
	case ovInput:
		lines = append(lines, m.ov.input.View())
		if len(m.ov.items) > 0 {
			lines = append(lines, stSub.Render(" Tab:パス補完   ↑/↓:候補選択   Enter:決定   Esc:取消"))
			lines = append(lines, stSub.Render(strings.Repeat(g.Rule, innerW)))
			maxShow := min(max(h-9, 4), 10)
			lines = append(lines, m.renderChoiceRows(innerW, maxShow)...)
		} else {
			lines = append(lines, stSub.Render(" Enter: 確定   Esc: 取消"))
		}
	case ovPack:
		dstLabel := "反対側"
		if m.ov.packToCurr {
			dstLabel = "カレント"
		}
		lines = append(lines, stNote.Render(fmt.Sprintf(" 作成先 (%s): %s  (対象 %d 件)", dstLabel, m.ov.packDstDir, len(m.ov.packItems))))
		lines = append(lines, stSub.Render(" 形式 (↑/↓/Tab で切替, Alt+1..5 で直接選択):"))
		for i, opt := range m.ov.packFormats {
			selected := i == m.ov.packFmtIdx
			marker := "( )"
			if selected && opt.Available {
				marker = "(●)"
			} else if selected && !opt.Available {
				marker = "(×)"
			} else if !opt.Available {
				marker = "[不可]"
			}
			prefix := "  "
			if selected {
				prefix = g.Sel
			}
			idxTag := fmt.Sprintf("Alt+%d ", i+1)
			rowText := fmt.Sprintf("%s%s %-18s", idxTag, marker, opt.Label)
			if !opt.Available && opt.Reason != "" {
				rowText += " — " + opt.Reason
			}
			switch {
			case selected && opt.Available:
				lines = append(lines, fitBg(lipgloss.NewStyle().Background(cSelBg).Bold(true).Render(prefix+rowText), innerW, cSelBg))
			case selected && !opt.Available:
				lines = append(lines, fitBg(lipgloss.NewStyle().Background(cSelBg).Foreground(cErr).Bold(true).Render(prefix+rowText), innerW, cSelBg))
			case !opt.Available:
				lines = append(lines, prefix+stSub.Render(rowText))
			default:
				lines = append(lines, prefix+rowText)
			}
		}
		lines = append(lines, stSub.Render(strings.Repeat(g.Rule, innerW)))
		lines = append(lines, m.ov.input.View())
		if m.ov.packErr != "" {
			lines = append(lines, stErr.Render(" "+m.ov.packErr))
		}
		lines = append(lines, stSub.Render(" Enter: 作成実行   ↑/↓/Tab: 形式切替   Esc: 取消"))
	case ovRename:
		modeLabel := map[string]string{
			"single":  "単一改名",
			"replace": "文字列置換",
			"regex":   "正規表現置換",
			"serial":  "連番付与",
			"lower":   "小文字化 (NameToLower)",
			"upper":   "大文字化 (NameToUpper)",
		}[m.ov.renMode]
		lines = append(lines, stNote.Render("モード: "+modeLabel)+"  "+stSub.Render("(F1:単一 F2:置換 F3:正規 F4:連番 F5:小文字 F6:大文字 F7:エディタ)"))
		if m.ov.renMode != "lower" && m.ov.renMode != "upper" {
			lines = append(lines, m.ov.input.View())
		}
		if m.ov.renMode == "replace" || m.ov.renMode == "regex" {
			lines = append(lines, m.ov.input2.View())
		}
		lines = append(lines, stSub.Render(strings.Repeat(g.Rule, innerW)))
		plan, err := buildRenamePlan(m.ov.renItems, m.ov.renMode, m.ov.input.Value(), m.ov.input2.Value())
		if err != nil {
			lines = append(lines, stErr.Render(err.Error()))
		} else {
			for i, p := range plan {
				if i >= 8 {
					lines = append(lines, stSub.Render(fmt.Sprintf(" …ほか %d 件", len(plan)-8)))
					break
				}
				lines = append(lines, fmt.Sprintf("  %s → %s", filepath.Base(p[0]), stKey.Render(p[1])))
			}
			if len(plan) == 0 {
				lines = append(lines, stSub.Render("  (変更なし)"))
			}
		}
	case ovConfirm:
		for _, pl := range strings.Split(m.ov.cnfPrompt, "\n") {
			lines = append(lines, stWait.Bold(true).Render(pl))
		}
		for i, it := range m.ov.cnfItems {
			if i >= 6 {
				lines = append(lines, stSub.Render(fmt.Sprintf("  …ほか %d 件", len(m.ov.cnfItems)-6)))
				break
			}
			lines = append(lines, "  - "+it.name)
		}
		lines = append(lines, "")
		lines = append(lines, " "+stKey.Render("[y / Enter]")+" 実行   "+stKey.Render("[n / Esc]")+" 取消")
	case ovConflict:
		cp := m.ov.conflict
		if cp != nil {
			lines = append(lines, stWait.Bold(true).Render("同名ファイルが存在します:"))
			lines = append(lines, fmt.Sprintf("  コピー元: %s (%s, %s)", cp.SrcPath, humanSize(cp.SrcSize), fmtTime(cp.SrcTime)))
			lines = append(lines, fmt.Sprintf("  コピー先: %s (%s, %s)", cp.DstPath, humanSize(cp.DstSize), fmtTime(cp.DstTime)))
			allMark := "[ ]"
			if m.ov.applyAll {
				allMark = "[x]"
			}
			lines = append(lines, "")
			lines = append(lines, fmt.Sprintf("  %s 上書き  %s 新しければ上書き  %s スキップ  %s 自動リネーム  %s 以降すべてに適用 %s  %s 中止",
				stKey.Render("[o]"), stKey.Render("[n]"), stKey.Render("[s]"), stKey.Render("[r]"), stKey.Render("[a]"), allMark, stKey.Render("[Esc]")))
		}
	}

	var wrapped []string
	wrapped = append(wrapped, bandStyle(cBand).Render(fit(" "+m.ov.title, innerW)))
	wrapped = append(wrapped, "")
	for _, l := range lines {
		if ansi.StringWidth(l) <= innerW {
			wrapped = append(wrapped, fit(l, innerW))
		} else {
			for _, seg := range hardWrap(l, innerW) {
				wrapped = append(wrapped, fit(seg, innerW))
			}
		}
	}
	box := lipgloss.NewStyle().Border(g.Box).BorderForeground(cBand).Padding(0, 1).Render(strings.Join(wrapped, "\n"))
	boxLines := strings.Split(box, "\n")

	// 画面中央に配置
	out := make([]string, 0, h)
	topPad := max(0, (h-len(boxLines))/2)
	for i := 0; i < topPad && len(out) < h; i++ {
		out = append(out, strings.Repeat(" ", w))
	}
	leftPad := max(0, (w-boxW)/2)
	padStr := strings.Repeat(" ", leftPad)
	for _, l := range boxLines {
		if len(out) >= h {
			break
		}
		out = append(out, fit(padStr+l, w))
	}
	for len(out) < h {
		out = append(out, strings.Repeat(" ", w))
	}
	return out[:h]
}

func (m *model) renderChoiceRows(w, maxRows int) []string {
	n := len(m.ov.items)
	if n == 0 {
		return nil
	}
	end := m.choiceWindow(maxRows)
	if m.ov.kind == ovOptionDlg {
		return m.renderOptionRows(w, m.ov.off, end)
	}
	// 右に寄せる欄 (日時・印) の幅は、見えている行の中で最も長いものにそろえ、残りをラベル (パス) に使う
	rightW := 0
	for i := m.ov.off; i < end; i++ {
		rightW = max(rightW, ansi.StringWidth(choiceRight(m.ov.items[i])))
	}
	var out []string
	for i := m.ov.off; i < end; i++ {
		it := m.ov.items[i]
		if it.IsHeader {
			out = append(out, choiceHeader(it, w))
			continue
		}
		selected := i == m.ov.sel
		prefix := "  "
		if selected {
			prefix = g.Sel
		}
		if m.ov.kind == ovHelp {
			keyW, nameW := 10, 18
			if w >= 140 {
				keyW, nameW = 16, 30
			} else if w >= 96 {
				keyW, nameW = 14, 22
			}
			descW := max(8, w-2-keyW-1-nameW-1)
			keyCell := fit(it.Shortcut, keyW)
			nameCell := fit(it.Label, nameW)
			descCell := fit(it.Sub, descW)
			if selected {
				line := prefix + keyCell + " " + nameCell + " " + descCell
				out = append(out, fitBg(lipgloss.NewStyle().Background(cSelBg).Bold(true).Render(line), w, cSelBg))
			} else {
				keySt := stKey
				if it.Shortcut == "キーなし" {
					keySt = stAmber
				}
				line := prefix + keySt.Render(keyCell) + " " + nameCell + " " + stSub.Render(descCell)
				out = append(out, fit(line, w))
			}
			continue
		}
		if m.ov.kind == ovContextMenu || m.ov.kind == ovOSShellMenu {
			keyW := 12
			labelW := max(14, min(32, w-2-keyW-1-12))
			subW := max(8, w-2-keyW-1-labelW-1)
			scCell := fit(it.Shortcut, keyW)
			lblCell := fit(it.Label, labelW)
			subText := it.Sub
			if it.Tag != "" {
				subText += " [" + it.Tag + "]"
			}
			subCell := fit(subText, subW)
			if selected {
				line := prefix + scCell + " " + lblCell + " " + subCell
				out = append(out, fitBg(lipgloss.NewStyle().Background(cSelBg).Bold(true).Render(line), w, cSelBg))
			} else {
				line := prefix + stKey.Render(scCell) + " " + lblCell + " " + stSub.Render(subCell)
				out = append(out, fit(line, w))
			}
			continue
		}
		if m.ov.kind == ovRegDir {
			scCell := fit(it.Shortcut, 3)
			tagStr := ""
			if it.Tag != "" {
				tagStr = " [" + it.Tag + "]"
			}
			tagW := ansi.StringWidth(tagStr)
			lblW := max(12, min(22, (w-2-3-tagW)/2))
			subW := max(6, w-2-3-1-lblW-1-tagW)
			lblCell := fit(it.Label, lblW)
			subCell := fit(fitLabel(fixHalfKana(it.Sub), subW), subW) // パスは中ほどを省く
			if selected {
				line := prefix + scCell + " " + lblCell + " " + subCell + tagStr
				out = append(out, fitBg(lipgloss.NewStyle().Background(cSelBg).Bold(true).Render(line), w, cSelBg))
			} else {
				tagRendered := stSub.Render(tagStr)
				if strings.HasPrefix(it.Tag, "SSH:") {
					tagRendered = stBlue.Render(tagStr)
				} else if it.Tag == "保存:local" {
					tagRendered = stGreen.Render(tagStr)
				} else if it.Tag == "設定:toml" || strings.HasPrefix(it.Tag, "設定:") {
					tagRendered = stAmber.Render(tagStr)
				}
				line := prefix + stKey.Render(scCell) + " " + lblCell + " " + stSub.Render(subCell) + tagRendered
				out = append(out, fit(line, w))
			}
			continue
		}
		sc := ""
		if it.Shortcut != "" {
			sc = fit(it.Shortcut, 12) + " "
		}
		// ラベル (パス) は右の欄を除いた幅いっぱいに出す。入らないパスは中ほどを省く (path_fit.go)
		right := choiceRight(it)
		lblW := max(8, w-ansi.StringWidth(prefix)-ansi.StringWidth(sc)-rightW-2)
		line := prefix + sc + fit(fitLabel(fixHalfKana(it.Label), lblW), lblW)
		if rightW > 0 {
			line += "  " + fit(right, rightW)
		}
		if selected {
			out = append(out, fitBg(lipgloss.NewStyle().Background(cSelBg).Bold(true).Render(line), w, cSelBg))
		} else {
			out = append(out, fit(line, w))
		}
	}
	return out
}

// choiceHeader は一覧の中の見出しの行
func choiceHeader(it choiceItem, w int) string {
	hdr := strings.Repeat(g.Rule, 2) + " " + it.Label + " "
	if rw := w - ansi.StringWidth(hdr); rw > 0 {
		hdr += strings.Repeat(g.Rule, rw)
	}
	st := stBold.Foreground(cBlue)
	if it.Tag == "unkeyed" {
		st = stAmber.Bold(true)
	}
	return st.Render(fit(hdr, w))
}

// choiceWindow は選んでいる行が見えるように一覧の表示の先頭 (m.ov.off) を直し、表示の終わりを返す
func (m *model) choiceWindow(maxRows int) int {
	n := len(m.ov.items)
	if m.ov.sel < 0 {
		m.ov.sel = 0
	}
	if m.ov.sel >= n {
		m.ov.sel = n - 1
	}
	if m.ov.sel < m.ov.off {
		m.ov.off = m.ov.sel
	}
	if m.ov.sel > 0 && m.ov.off == m.ov.sel && m.ov.items[m.ov.sel-1].IsHeader {
		m.ov.off--
	}
	if m.ov.sel >= m.ov.off+maxRows {
		m.ov.off = m.ov.sel - maxRows + 1
	}
	return min(m.ov.off+maxRows, n)
}

func (m *model) renderLogTaskView(w, h int) []string {
	out := []string{
		bandStyle(cBand).Render(fit(" [L] タスク管理 & 操作ログ  (p:一時停止/再開  x:キャンセル  c:完了消去  j/k:移動  q/Esc:戻る)", w)),
	}
	tasks := m.tasks.Snapshot()
	out = append(out, stBold.Render(fit(fmt.Sprintf(" 実行中・履歴タスク (%d件)", len(tasks)), w)))
	if len(tasks) == 0 {
		out = append(out, stSub.Render(fit("  (バックグラウンドタスクなし)", w)))
	}
	for i, t := range tasks {
		if len(out) >= h/2 {
			break
		}
		mark := "  "
		if i == m.logSel {
			mark = g.Sel
		}
		line := fmt.Sprintf("%s#%-2d [%s] %-10s %d/%d (%d%%) %s",
			mark, t.ID, t.Kind, t.State, t.DoneFiles, t.TotalFiles, t.Percent(), t.Label)
		if t.SpeedBPS > 0 {
			line += " " + humanSize(t.SpeedBPS) + "/s"
		}
		if t.Err != "" {
			line += "  ERR: " + t.Err
		}
		if i == m.logSel {
			out = append(out, fitBg(lipgloss.NewStyle().Background(cSelBg).Bold(true).Render(line), w, cSelBg))
		} else {
			out = append(out, fit(line, w))
		}
	}

	out = append(out, stSub.Render(strings.Repeat(g.Rule, w)))
	out = append(out, stBold.Render(fit(fmt.Sprintf(" 操作ログ (%d件)", len(m.opLogs)), w)))
	rem := h - len(out)
	start := max(0, len(m.opLogs)-rem)
	for i := start; i < len(m.opLogs) && len(out) < h; i++ {
		out = append(out, stSub.Render(fit("  "+m.opLogs[i], w)))
	}
	for len(out) < h {
		out = append(out, strings.Repeat(" ", w))
	}
	return out[:h]
}
