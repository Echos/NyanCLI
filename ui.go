package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
)

const (
	previewTTL       = 5 * time.Second
	remotePreviewTTL = 60 * time.Second // リモートのプレビューを読み直すまでの時間 (ssh を繰り返さない)
	previewTimeout   = 10 * time.Second
	listTimeout      = 15 * time.Second
)

type model struct {
	cfg    Config
	appCfg *AppConfig
	reg    *CommandRegistry

	tabs   []TabState
	tabIdx int
	layout LayoutMode

	mode            Mode
	ov              overlayState
	countBuf        string
	pendingPrefix   string
	pendingMarkSet  bool
	pendingMarkJump bool
	lastRepeat      CmdPipeline

	lastClick     mouseClickState // マウスの 2 回クリックの判定 (mouse.go)
	light         bool            // RDP のときの軽い表示 (rdp.go)
	metaMode      string          // 画像のメタ情報の表示の切り替え (空は設定。imgmeta_view.go)
	metaReturn    bool            // メタ情報の全文を閉じたら画像のビューアに戻る
	imgPreviewOff bool            // 画像・動画のコマをプレビュー欄に出さない (軽い表示の既定。Alt+Shift+I)
	pvHold        *item           // 続けて動かしている間、プレビュー欄に出したままにする項目 (rdp.go)
	pvShown       *item           // 最後にプレビュー欄に中身を出した項目
	incInput      textinput.Model
	pathEdit      pathEditState // パス欄の編集 (InputDir。path_edit.go)
	incQuery      string
	incMigemo     bool
	incFilterMask bool
	incStartKey   string

	dirHistory    []DirHistRecord
	dirStack      []DirHistRecord
	marks         map[rune]VimMark
	bookmarks     map[string]BookmarkRecord
	tagDB         map[string]TagRecord
	workList      WorkListDoc
	workDirty     bool
	viewHistory   []ItemHistRecord
	editHistory   []ItemHistRecord
	recentHistory []ItemHistRecord
	viewLines     map[string]int
	cmdHistory    []string
	// 履歴の保存 (history_store.go)
	histPath       string
	histW          *histWriter
	histErr        string
	histPaneSaved  [2][]PaneHistRecord
	histMissing    map[string]bool // 履歴の中のこの PC のパスが無いと分かったもの
	histGen        int
	inputHist      map[string][]InputHistRecord
	cmdHistoryRecs []InputHistRecord
	viewLineRecs   []ViewLineRecord
	lastRename     *renameRecord
	pinnedSide     int
	activeTabGroup string
	lastPackFormat string

	previews       map[string]*preview
	cloudFetched   map[string]bool // ダウンロードしてプレビューすると決めたオンラインのみのファイル (cloud.go)
	loading        map[string]time.Time
	pvKey          string
	pvWaitKey      string    // カーソルが止まるのを待っている項目 (previewDebounceMsg)
	pvMoved        time.Time // 選んでいる項目が最後に替わった時刻
	pvPrevMove     time.Time // その前に替わった時刻 (続けて動かしているかを見る)
	pv             int
	pvGen          int
	pvCancel       context.CancelFunc
	vidTileKey     string
	vidTileCancel  context.CancelFunc
	ivThumbCancel  context.CancelFunc
	ivThumbCtx     context.Context
	vidTileLoading map[string]bool
	mediaDurations map[string]string
	rawMD          bool
	fixedLen       bool

	tv     textViewerState
	iv     imageViewerState
	logSel int
	opLogs []string

	tasks *TaskQueue

	status    string
	statusErr bool
	acting    bool
	w, h      int

	kit            *kittyState
	exact          []bool
	frameUploadKey string // このフレームで置く画像 (plan.key) と、そのデータの送信 (kitty.go の termOut が 1 度だけ送る)
	frameUpload    string
	frameImg       bool
	frameThumbs    map[int]thumbFrame

	// イベント連動・ExeCommands 制御文・INI 再読込
	firingEvents      map[string]bool
	eventHistory      []string
	startupEventFired bool
	pendingEventCmds  []tea.Cmd
	script            *exeScriptSession
	scriptVars        map[string]string
	scriptModalResult string
	scriptBuffer      []string
	scriptBufIdx      int
	scriptEchoLog     []string
	pendingIniReload  bool

	// DragOut: 開いたドラッグ用の窓の番号 (前の窓の終わりの知らせを見分ける)
	dragOutGen int
}

// --- Bubble Tea Messages ---

type previewMsg struct {
	key      string
	pv       *preview
	canceled bool
}

type previewDebounceMsg struct {
	gen int
	key string
	it  item
}

type videoPlayDoneMsg struct {
	name string
	vo   string
	err  error
}

type listMsg struct {
	paneID     int
	kind       ProviderKind
	machine    string
	dir        string
	pick       string
	items      []item
	err        error
	gitRoot    string
	gitBranch  string
	gitSummary string
	gitFiles   map[string]string
	freeLabel  string
}

type openMsg struct {
	key   string
	local string
	how   string
	app   string
	err   error
}

type copyMsg struct {
	text string
	err  error
}

type findDoneMsg struct {
	paneID int
	query  string
	items  []item
	err    error
}

type dirSizeMsg struct {
	paneID     int
	allSubdirs bool
	showGraph  bool
	results    map[string]int64
	total      int64
	files      int
	err        error
}

type extToolDoneMsg struct {
	label string
	out   string
	err   error
}

type editorDoneMsg struct {
	item   item
	cmdStr string
	err    error
}

type emptyTrashDoneMsg struct {
	err error
}

type renameEditorDoneMsg struct {
	tmpPath string
	items   []item
	cmdStr  string
	err     error
}

type hashDoneMsg struct {
	alg     string
	summary string
	clip    string
	err     error
}

func newModel(cfg Config) *model {
	appCfg := cfg.App
	var cfgWarn string
	if appCfg == nil {
		var warns []string
		appCfg, warns = loadAppConfig(cfg.Root, cfg.ConfigPath)
		if len(warns) > 0 {
			cfgWarn = "設定読込警告: " + strings.Join(warns, "; ")
		}
	}
	reg := buildCommandRegistry()

	leftSort := parseSortMode(appCfg.Layout.LeftSort)
	rightSort := parseSortMode(appCfg.Layout.RightSort)
	if !appCfg.Layout.IndependentSort {
		rightSort = leftSort
	}

	layout := parseLayoutMode(appCfg.Layout.Mode)
	if cfg.Single {
		layout = LayoutWidePreview
	}

	cfg.App = appCfg
	m := &model{
		cfg:            cfg,
		appCfg:         appCfg,
		reg:            reg,
		layout:         layout,
		mode:           ModeFiler,
		marks:          map[rune]VimMark{},
		viewLines:      map[string]int{},
		histMissing:    map[string]bool{},
		previews:       map[string]*preview{},
		loading:        map[string]time.Time{},
		mediaDurations: map[string]string{},
		tasks:          newTaskQueue(appCfg.General.MaxTasks),
		w:              120,
		h:              36,
	}

	m.applyLightMode()                // RDP のときの軽い表示 (rdp.go)
	applyImageSettings(m.appConfig()) // WIC・サムネイルの保存 (imgload.go・thumb_disk.go)

	// インクリメンタルサーチ入力欄初期化
	inc := newTextInput()
	inc.Prompt = "/"
	inc.Placeholder = "絞り込み (Migemo / a b=AND / a|b=OR / /regex/)..."
	inc.CharLimit = 200
	m.incInput = inc

	cacheMachines(configuredMachines(appCfg))

	// 非同期で Migemo 辞書を読む
	defaultMigemo.initAsync(appCfg.External.MigemoDict)

	// デフォルトの2画面構成
	leftPane := newPaneState(0, leftSort, appCfg.General.ShowHidden)
	rightPane := newPaneState(1, rightSort, appCfg.General.ShowHidden)
	leftPane.ShowSystem = appCfg.General.ShowSystem
	rightPane.ShowSystem = appCfg.General.ShowSystem

	if cfg.StartLeft != "" {
		applyStartSpec(&leftPane, cfg.StartLeft)
	} else {
		leftPane.Dir = startDir("")
	}
	if cfg.StartRight != "" {
		applyStartSpec(&rightPane, cfg.StartRight)
	} else {
		rightPane.Dir = startDir("Downloads")
	}

	tab := TabState{
		Title:  "作業",
		Panes:  [2]PaneState{leftPane, rightPane},
		Active: 0,
		Ratio:  m.listRatioDefault(),
	}
	if cfg.Single && cfg.StartRight != "" && cfg.StartLeft == "" {
		tab.Active = 1
	}
	m.tabs = []TabState{tab}
	m.pinnedSide = -1
	m.initWorkList()
	m.initBookmarksAndTags()
	m.initHistory()
	setRemoteArcConfig(cfg) // リモートのアーカイブを読む ssh の設定 (remote_arc.go)
	histWarn := m.histErr   // 起動時に読めなかった・壊れていた (このあとの保存で消える前に控える)

	// 初期ペインの .nyancli.toml フォルダ別設定を反映してから同期ロードする (NyanFi .nyanfi は読まない)
	_ = m.applyFolderConfigForPane(&m.tabs[0].Panes[0], false)
	_ = m.applyFolderConfigForPane(&m.tabs[0].Panes[1], false)

	// 初期ペインを同期ロード (ローカル・仮想のみ。リモートは Init で非同期取得)
	m.loadSyncInitial(&m.tabs[0].Panes[0])
	m.loadSyncInitial(&m.tabs[0].Panes[1])
	m.tabs[0].HomeLeft = m.tabs[0].Panes[0].snapshotHistEntry()
	m.tabs[0].HomeRight = m.tabs[0].Panes[1].snapshotHistEntry()
	m.restorePaneHist()
	m.recordDirHistory(&m.tabs[0].Panes[0])
	m.recordDirHistory(&m.tabs[0].Panes[1])
	m.previewSync()
	if cfgWarn != "" {
		m.setStatus(cfgWarn, true)
	} else if histWarn != "" {
		m.setStatus(histWarn, true)
	}
	return m
}

func applyStartSpec(p *PaneState, spec string) {
	s := strings.TrimSpace(spec)
	if s == "" {
		return
	}
	if strings.Contains(s, ":") && !isWinDriveColon(s) {
		parts := strings.SplitN(s, ":", 2)
		if parts[0] != "" && parts[1] != "" {
			p.Kind = ProvRemote
			p.Machine = parts[0]
			p.Dir = filepath.ToSlash(parts[1])
			return
		}
	}
	abs, err := filepath.Abs(filepath.FromSlash(s))
	if err == nil {
		s = filepath.ToSlash(abs)
	} else {
		s = normLocal(s)
	}
	p.Kind = ProvLocal
	if isArchiveContainerPath(s) {
		p.Kind = ProvZip
	}
	p.Machine = "local"
	p.Dir = s
}

func isWinDriveColon(s string) bool {
	return len(s) >= 2 && s[1] == ':' && ((s[0] >= 'A' && s[0] <= 'Z') || (s[0] >= 'a' && s[0] <= 'z'))
}

func (m *model) loadSyncInitial(p *PaneState) {
	switch p.Kind {
	case ProvLocal:
		if items, err := listLocalWithAttrs(p.Dir, p.ShowHidden, p.ShowSystem, p.Sort); err == nil {
			p.Entries = items
			p.Err = ""
			p.FreeLabel = formatDriveFree(p.Dir)
		} else {
			p.Err = err.Error()
		}
	case ProvZip:
		if items, err := listArchiveDir(m.appCfg, p.Dir, p.ShowHidden, p.Sort); err == nil {
			p.Entries = items
			p.Err = ""
			p.FreeLabel = archiveBadgeLabel(p.Dir) + "(読取専用)"
		} else {
			p.Err = err.Error()
		}
	}
	m.rebuildPaneRows(p, m.listHeight())
	if p.Kind.IsDir() {
		p.pushHistory(p.snapshotHistEntry())
	}
}

// --- Accessors & Layout Geometry ---

func (m *model) activeTab() *TabState {
	if len(m.tabs) == 0 {
		t := TabState{
			Title:  "作業",
			Panes:  [2]PaneState{newPaneState(0, SortNameNatural, true), newPaneState(1, SortNameNatural, true)},
			Active: 0,
			Ratio:  m.listRatioDefault(),
		}
		m.tabs = append(m.tabs, t)
	}
	if m.tabIdx < 0 || m.tabIdx >= len(m.tabs) {
		m.tabIdx = 0
	}
	return &m.tabs[m.tabIdx]
}

func (m *model) activePane() *PaneState {
	t := m.activeTab()
	if t.Active != 0 && t.Active != 1 {
		t.Active = 0
	}
	return &t.Panes[t.Active]
}

func (m *model) oppositePane() *PaneState {
	t := m.activeTab()
	opp := 1 - t.Active
	if opp < 0 || opp > 1 {
		opp = 1
	}
	return &t.Panes[opp]
}

func (m *model) current() *item {
	return m.activePane().currentItem()
}

func (m *model) setStatus(s string, isErr bool) {
	m.status = dropControls(s)
	m.statusErr = isErr
}

func (m *model) addOpLog(s string) {
	ts := time.Now().Format("15:04:05")
	m.opLogs = append(m.opLogs, fmt.Sprintf("[%s] %s", ts, dropControls(s)))
	if len(m.opLogs) > 300 {
		m.opLogs = m.opLogs[len(m.opLogs)-300:]
	}
}

func (m *model) cancelPreviewWork() {
	if m == nil {
		return
	}
	if m.pvCancel != nil {
		m.pvCancel()
		m.pvCancel = nil
	}
	if m.vidTileCancel != nil {
		m.vidTileCancel()
		m.vidTileCancel = nil
	}
	m.vidTileKey = ""
	if m.ivThumbCancel != nil {
		m.ivThumbCancel()
		m.ivThumbCancel = nil
	}
}

func (m *model) setMode(md Mode) {
	prev := m.mode
	m.mode = md
	m.pendingPrefix = ""
	m.pendingMarkSet = false
	m.pendingMarkJump = false
	m.countBuf = ""
	if prev != md {
		if prev == ModeImageViewer {
			viewDecoded.clear() // ビューアが持っていた画像を捨てる (imgload.go)
		}
		if md != ModeIncSearch {
			m.cancelPreviewWork()
		}
		switch prev {
		case ModeTextViewer:
			m.queueEvent("OnTvClosed")
		case ModeImageViewer:
			m.queueEvent("OnIvClosed")
		}
		switch md {
		case ModeTextViewer:
			m.queueEvent("OnTvOpened")
		case ModeImageViewer:
			m.queueEvent("OnIvOpened")
		}
	}
}

func (m *model) bodyH() int {
	// header 3行 (タブバー + パス行1 + 情報行2) + footer 2行 (ヒント + ステータス) = 5行
	if m.layout == LayoutWidePreview {
		return max(m.h-5, 4)
	}
	return max(m.h-5, 4)
}

func (m *model) isSplitHorizontal() bool {
	if m.layout == LayoutWidePreview {
		return false
	}
	return m.w >= m.appCfg.Layout.NarrowSplitCol
}

func (m *model) bottomBarH() int {
	if m.layout != LayoutStandard || m.sideColumn() {
		return 0
	}
	bh := m.bodyH()
	if bh < 14 || (!m.appCfg.Layout.ShowPreview && !m.appCfg.Layout.ShowLog) {
		return 0
	}
	h := max(6, min(14, bh/3))
	if bh-h < 6 {
		return 0
	}
	return h
}

func (m *model) listHeight() int {
	bh := m.bodyH()
	if m.layout == LayoutWidePreview {
		return max(bh-1, 3)
	}
	bb := m.bottomBarH()
	avail := bh
	if bb > 0 {
		avail = bh - bb - 1 // 区切り 1 行
	}
	if m.isSplitHorizontal() {
		// 左・右並列: 各ペイン内部に小見出し 1 行は header に含まれるため全部リストに使える
		return max(avail, 3)
	}
	// 上下分割: 上ペイン・下ペインで分け合う (間に1行区切り)
	return max((avail-1)/2, 3)
}

// --- Data Reload & Grouping ---

func (m *model) Init() tea.Cmd {
	cmds := []tea.Cmd{
		m.ensurePreview(),
		m.tasks.waitEventCmd(),
		m.triggerStartupEvents(),
	}
	t := m.activeTab()
	for i := range t.Panes {
		if t.Panes[i].Kind == ProvRemote {
			cmds = append(cmds, m.loadPaneDir(&t.Panes[i], ""))
		}
	}
	return tea.Batch(cmds...)
}

func (m *model) reloadAll() tea.Cmd {
	t := m.activeTab()
	var cmds []tea.Cmd
	for i := range t.Panes {
		p := &t.Panes[i]
		if p.Kind.IsVirtual() {
			m.rebuildPaneRows(p, m.listHeight())
		} else {
			cmds = append(cmds, m.loadPaneDir(p, ""))
		}
	}
	cmds = append(cmds, m.ensurePreview())
	m.setStatus("最新の状態に更新した", false)
	return tea.Batch(cmds...)
}

func (m *model) reloadAppConfig() tea.Cmd {
	oldCfg := m.appCfg
	appCfg, warns := loadAppConfig(m.cfg.Root, m.cfg.ConfigPath)
	m.appCfg = appCfg
	m.cfg.App = appCfg
	m.applyLightMode()
	applyImageSettings(m.appConfig()) // WIC・サムネイルの保存 (imgload.go・thumb_disk.go)
	if len(warns) > 0 {
		m.setStatus("設定再読込警告: "+strings.Join(warns, "; "), true)
	}
	var cmds []tea.Cmd
	if oldCfg == nil || oldCfg.External.MigemoDict != appCfg.External.MigemoDict {
		defaultMigemo.initAsync(appCfg.External.MigemoDict)
	}
	if oldCfg != nil && oldCfg.Layout.Mode != appCfg.Layout.Mode && !m.cfg.Single {
		m.layout = parseLayoutMode(appCfg.Layout.Mode)
	}
	needRelist := oldCfg == nil ||
		oldCfg.General.ShowHidden != appCfg.General.ShowHidden ||
		oldCfg.General.ShowSystem != appCfg.General.ShowSystem
	for ti := range m.tabs {
		for pi := range m.tabs[ti].Panes {
			p := &m.tabs[ti].Panes[pi]
			p.ShowHidden = appCfg.General.ShowHidden
			p.ShowSystem = appCfg.General.ShowSystem
			if needRelist && p.Kind.IsDir() {
				cmds = append(cmds, m.loadPaneDir(p, ""))
			}
		}
	}
	resetMediaCaches()
	clearGitRootCache()
	m.previews = map[string]*preview{}
	m.loading = map[string]time.Time{}
	m.mediaDurations = map[string]string{}
	m.pvKey = ""
	if pvCmd := m.ensurePreview(); pvCmd != nil {
		cmds = append(cmds, pvCmd)
	}
	return tea.Batch(cmds...)
}

// --- Pane Navigation & Loading ---

func (m *model) recordDirHistory(p *PaneState) {
	if p == nil || !p.Kind.IsDir() || p.Dir == "" {
		return
	}
	rec := DirHistRecord{
		Kind:    p.Kind,
		Machine: p.Machine,
		Dir:     p.Dir,
		SelKey:  p.SelKey,
		At:      time.Now(),
	}
	// 重複は末尾へ移す。保存も兼ねる (history_store.go)
	n := m.historyMax()
	m.updateHistory(func(d *filerHistoryDoc) { d.Dirs = pushDirHist(d.Dirs, rec, n) })
	delete(m.histMissing, rec.Dir)
}

func capturePaneFallback(p *PaneState) *paneFallbackState {
	if p == nil || (!p.Kind.IsDir() && !p.Kind.IsVirtual()) || p.Dir == "" || p.Err != "" {
		return nil
	}
	curKey := ""
	if cur := p.currentItem(); cur != nil {
		curKey = cur.key()
	}
	var retCopy *PaneReturnState
	if p.Return != nil {
		rc := *p.Return
		retCopy = &rc
	}
	return &paneFallbackState{
		histEntry:        p.snapshotHistEntry(),
		pickKey:          curKey,
		entries:          append([]item(nil), p.Entries...),
		gitRoot:          p.GitRoot,
		gitBranch:        p.GitBranch,
		gitSummary:       p.GitSummary,
		gitFiles:         p.GitFiles,
		freeLabel:        p.FreeLabel,
		hist:             append([]PaneHistEntry(nil), p.Hist...),
		histIdx:          p.HistIdx,
		ret:              retCopy,
		sortMode:         p.Sort,
		showHidden:       p.ShowHidden,
		showSystem:       p.ShowSystem,
		pathMask:         p.PathMask,
		markMaskOnly:     p.MarkMaskOnly,
		folderCfgApplied: p.FolderCfgApplied,
		folderCfgPath:    p.FolderCfgPath,
		folderCfgHandled: p.FolderCfgHandled,
		folderBaseSort:   p.FolderBaseSort,
		folderBaseHidden: p.FolderBaseHidden,
		folderBaseSystem: p.FolderBaseSystem,
	}
}

func restorePaneFromFallback(p *PaneState, fb *paneFallbackState) {
	if p == nil || fb == nil {
		return
	}
	p.PendingFallback = nil
	p.Kind = fb.histEntry.Kind
	p.Machine = fb.histEntry.Machine
	p.Dir = fb.histEntry.Dir
	p.Root = fb.histEntry.Root
	p.Pick = fb.pickKey
	p.Entries = fb.entries
	p.GitRoot = fb.gitRoot
	p.GitBranch = fb.gitBranch
	p.GitSummary = fb.gitSummary
	p.GitFiles = fb.gitFiles
	p.FreeLabel = fb.freeLabel
	p.Hist = fb.hist
	p.HistIdx = fb.histIdx
	p.Return = fb.ret
	p.Sort = fb.sortMode
	p.ShowHidden = fb.showHidden
	p.ShowSystem = fb.showSystem
	p.PathMask = fb.pathMask
	p.MarkMaskOnly = fb.markMaskOnly
	p.FolderCfgApplied = fb.folderCfgApplied
	p.FolderCfgPath = fb.folderCfgPath
	p.FolderCfgHandled = fb.folderCfgHandled
	p.FolderBaseSort = fb.folderBaseSort
	p.FolderBaseHidden = fb.folderBaseHidden
	p.FolderBaseSystem = fb.folderBaseSystem
	p.Err = ""
}

func (m *model) openPaneLocation(p *PaneState, kind ProviderKind, machine, dir, pickKey string) tea.Cmd {
	if p == nil {
		return nil
	}
	prevKind, prevDir := p.Kind, p.Dir
	if kind == ProvRemote {
		if !p.Loading || p.PendingFallback == nil {
			p.PendingFallback = capturePaneFallback(p)
		}
	} else {
		p.PendingFallback = nil
	}
	if p.Kind.IsDir() {
		p.pushHistory(p.snapshotHistEntry())
	}
	p.clearMarks()
	p.PathMask = ""
	p.MarkMaskOnly = false
	p.ShowSizeGraph = false
	p.MaxDirSize = 0
	p.Kind = kind
	if machine == "" {
		machine = "local"
	}
	p.Machine = machine
	if kind == ProvLocal || kind == ProvZip {
		p.Dir = normLocal(dir)
	} else {
		p.Dir = dir
	}
	p.Pick = pickKey
	p.Entries = nil
	p.Err = ""
	p.GitRoot = ""
	p.GitBranch = ""
	p.GitSummary = ""
	p.GitFiles = nil
	if kind.IsVirtual() {
		p.Root = ""
		p.Loading = false
		m.rebuildPaneRows(p, m.listHeight())
		return m.ensurePreview()
	}
	if p.Return == nil {
		p.Root = ""
	}
	p.pushHistory(p.snapshotHistEntry())
	if kind != ProvRemote {
		m.recordDirHistory(p)
	}
	folderCmd := m.applyFolderConfigForPane(p, p == m.activePane())
	loadCmd := m.loadPaneDir(p, pickKey)
	changed := prevKind != p.Kind || !sameKey(prevDir, p.Dir)
	var evCmd tea.Cmd
	if changed && p.Kind == ProvZip && prevKind != ProvZip {
		evCmd = m.fireEvent("OnArcOpend")
	} else if changed && p == m.activePane() && !p.FolderCfgHandled {
		evCmd = m.fireEvent("OnCurChange")
	}
	return tea.Batch(loadCmd, folderCmd, evCmd)
}

func (m *model) loadPaneDir(p *PaneState, pickKey string) tea.Cmd {
	if p == nil {
		return nil
	}
	if p.Kind.IsVirtual() {
		m.rebuildPaneRows(p, m.listHeight())
		return m.ensurePreview()
	}
	p.Loading = true
	p.Err = ""
	if pickKey != "" {
		p.Pick = pickKey
	}
	paneID := p.ID
	kind := p.Kind
	machine := p.Machine
	dir := p.Dir
	showHidden := p.ShowHidden
	showSystem := p.ShowSystem
	sortMode := p.Sort
	cfg := m.cfg
	appCfg := m.appCfg

	return func() tea.Msg {
		msg := listMsg{
			paneID:  paneID,
			kind:    kind,
			machine: machine,
			dir:     dir,
			pick:    pickKey,
		}
		if kind == ProvRemote {
			items, err := cfg.remoteListEx(machine, dir, showHidden, sortMode)
			msg.items = items
			msg.err = err
			return msg
		}
		if kind == ProvZip {
			items, err := listArchiveDir(appCfg, dir, showHidden, sortMode)
			msg.items = items
			msg.err = err
			msg.freeLabel = archiveBadgeLabel(dir) + "(読取専用)"
			return msg
		}
		items, err := listLocalWithAttrs(dir, showHidden, showSystem, sortMode)
		msg.items = items
		msg.err = err
		if err == nil {
			msg.freeLabel = formatDriveFree(dir)
			// クラウドの同期フォルダの中では git の状態を取らない (親フォルダを辿る Stat のたびにクラウドに問い合わせ、一覧が出るのが遅れるため)
			if !insideCloudDir(dir) {
				st := readGitPaneStatus(appCfg, dir)
				msg.gitRoot = st.Root
				msg.gitBranch = st.Branch
				msg.gitSummary = st.Summary
				msg.gitFiles = st.Files
			}
		}
		return msg
	}
}

func (m *model) goParent(p *PaneState) tea.Cmd {
	if p == nil {
		return nil
	}
	if p.Kind == ProvFind || p.Kind == ProvWork || p.Kind == ProvTag || p.Kind == ProvGrep || p.Kind == ProvGitLog || p.Kind == ProvDupl {
		if p.Return != nil {
			ret := *p.Return
			p.Return = nil
			return m.openReturn(p, ret)
		}
		return m.openPaneLocation(p, ProvLocal, "local", startDir(""), "")
	}
	if !p.Kind.IsDir() {
		return nil
	}
	if p.Kind == ProvZip {
		// リモートのアーカイブの一番上からは、元のリモートのフォルダへ戻る
		if mc, rdir, pick, ok := remoteArcParent(p.Dir); ok {
			return m.openPaneLocation(p, ProvRemote, mc, rdir, pick)
		}
		if !hasParentDir(p.Dir, p.Machine) {
			m.setStatus("ルートフォルダに達した", false)
			return nil
		}
		parent := parentDirPath(p.Dir, p.Machine)
		nextKind := ProvLocal
		if isArchiveContainerPath(parent) {
			nextKind = ProvZip
		}
		curKey := p.Machine + ":" + normLocal(p.Dir)
		return m.openPaneLocation(p, nextKind, p.Machine, parent, curKey)
	}
	if (p.Root != "" && sameKey(p.Dir, p.Root) && p.Return != nil && p.Return.Kind.IsVirtual()) || !hasParentDir(p.Dir, p.Machine) {
		if p.Return != nil {
			ret := *p.Return
			p.Return = nil
			return m.openReturn(p, ret)
		}
		m.setStatus("ルートフォルダに達した", false)
		return nil
	}
	parent := parentDirPath(p.Dir, p.Machine)
	curKey := ""
	if p.Machine == "local" {
		curKey = p.Machine + ":" + normLocal(p.Dir)
	} else {
		curKey = p.Machine + ":" + strings.TrimRight(p.Dir, "/")
	}
	return m.openPaneLocation(p, p.Kind, p.Machine, parent, curKey)
}

func (m *model) stepPaneHistory(p *PaneState, delta int) tea.Cmd {
	if p == nil || len(p.Hist) == 0 {
		m.setStatus("履歴がない", false)
		return nil
	}
	ni := p.HistIdx + delta
	if ni < 0 || ni >= len(p.Hist) {
		m.setStatus("これ以上の履歴がない", false)
		return nil
	}
	p.HistIdx = ni
	h := p.Hist[ni]
	p.clearMarks()
	p.Kind = h.Kind
	p.Machine = h.Machine
	p.Dir = h.Dir
	p.Root = h.Root
	p.Pick = h.SelKey
	if p.Kind.IsVirtual() {
		m.rebuildPaneRows(p, m.listHeight())
		return m.ensurePreview()
	}
	return m.loadPaneDir(p, h.SelKey)
}

// toggleItemFolder は、仮想の一覧 (@find など) では選んでいる項目のあるフォルダを開き、フォルダでは直前の場所に戻る
func (m *model) toggleItemFolder(p *PaneState) tea.Cmd {
	if p == nil {
		return nil
	}
	here := *p.returnState(p.SelKey)
	if p.Kind.IsVirtual() {
		it := p.currentItem()
		if it == nil || it.kind == itUp || it.path == "" {
			m.setStatus("項目が選ばれていない", false)
			return nil
		}
		dir := dirName(it.path)
		if it.kind == itDir {
			dir = it.path
		}
		if dir == "" {
			m.setStatus("この項目のフォルダが分からない", true)
			return nil
		}
		p.Return = &here
		p.Root = dir
		return m.openItemFolder(p, *it, dir, it.path)
	}
	if p.Return == nil {
		m.setStatus("戻る一覧がない (検索の結果などから開いたときに使う)", false)
		return nil
	}
	ret := *p.Return
	p.Return = &here
	return m.openReturn(p, ret)
}

// openItemDirInOpposite は選んでいる項目のフォルダ (フォルダならそれ自身) を反対側の画面に開く
func (m *model) openItemDirInOpposite() tea.Cmd {
	it := m.activePane().currentItem()
	if it == nil {
		m.setStatus("項目が選ばれていない", true)
		return nil
	}
	dir := it.path
	if it.kind != itDir {
		dir = dirName(it.path)
	}
	if dir == "" {
		m.setStatus("この項目のフォルダが分からない", true)
		return nil
	}
	op := m.oppositePane()
	op.Root = dir
	m.setStatus("反対側に開く: "+dir, false)
	return m.openItemFolder(op, *it, dir, "")
}

func (m *model) openItemFolder(p *PaneState, it item, dir, pick string) tea.Cmd {
	kind, machine := ProvLocal, "local"
	switch {
	case it.inZip():
		kind = ProvZip
	case it.remote():
		kind, machine = ProvRemote, it.machine
	}
	return m.openPaneLocation(p, kind, machine, dir, pick)
}

// --- Cursor, Selection, Search & Marks ---

func (m *model) cmdCursorMove(d int) tea.Cmd {
	if m.mode == ModeTextViewer {
		if m.tv.StructTree != nil && !m.tv.StructTree.RawMode && !m.tv.HexMode {
			step := d
			act := "down"
			if step < 0 {
				act = "up"
				step = -step
			}
			for i := 0; i < step; i++ {
				m.handleStructTreeAction(act)
			}
			return nil
		}
		m.tv.moveCaretLines(d, max(1, m.bodyH()-2), false)
		return nil
	}
	if m.mode == ModeImageViewer {
		g := m.currentThumbLayout()
		if d > 0 {
			m.iv.moveDown(d, g)
		} else if d < 0 {
			m.iv.moveUp(-d, g)
		}
		return m.ensurePreview()
	}
	p := m.activePane()
	p.moveSel(d, m.appCfg.General.LoopCursor, m.listHeight())
	m.pv = 0
	return m.ensurePreview()
}

func (m *model) cmdPageMove(pages int) tea.Cmd {
	if m.mode == ModeTextViewer {
		m.tv.pageMove(pages, max(1, m.bodyH()-2), false)
		return nil
	}
	if m.mode == ModeImageViewer {
		if m.iv.ThumbMode {
			g := m.currentThumbLayout()
			rows := max(1, g.VisRows)
			if pages > 0 {
				m.iv.moveDown(rows*pages, g)
			} else if pages < 0 {
				m.iv.moveUp(rows*(-pages), g)
			}
		} else {
			m.iv.step(pages)
		}
		return m.ensurePreview()
	}
	step := max(m.listHeight()-2, 3) * pages
	p := m.activePane()
	if len(p.Rows) == 0 {
		return nil
	}
	ni := p.Sel + step
	if ni < 0 {
		ni = 0
	}
	if ni >= len(p.Rows) {
		ni = len(p.Rows) - 1
	}
	ni = p.nearestItem(ni)
	p.setSel(ni, m.listHeight())
	m.pv = 0
	return m.ensurePreview()
}

func (m *model) moveSel(d int) {
	_ = m.cmdCursorMove(d)
}

func (m *model) selectEdge(last bool) {
	m.activePane().selectEdge(last, m.listHeight())
	m.pv = 0
}

func (m *model) rebuild() {
	m.rebuildPaneRows(m.activePane(), m.listHeight())
}

func (m *model) jumpMarked(dir int) tea.Cmd {
	p := m.activePane()
	if len(p.Marked) == 0 || len(p.Rows) == 0 {
		m.setStatus("マークされた項目がない", false)
		return nil
	}
	n := len(p.Rows)
	start := p.Sel
	if start < 0 {
		start = 0
	}
	for step := 1; step <= n; step++ {
		idx := (start + step*dir + n) % n
		r := p.Rows[idx]
		if !r.header && r.it.kind != itUp && p.Marked[r.it.key()] {
			p.setSel(idx, m.listHeight())
			return m.ensurePreview()
		}
	}
	return nil
}

func (m *model) applyMaskSelect(pattern string) {
	p := m.activePane()
	pat := strings.TrimSpace(pattern)
	if pat == "" {
		return
	}
	cnt := 0
	for _, r := range p.Rows {
		if r.header || r.it.kind == itUp {
			continue
		}
		if matchPathMask(r.it.name, pat) {
			p.Marked[r.it.key()] = true
			cnt++
		}
	}
	m.setStatus(fmt.Sprintf("マスク [%s] で %d 件選択した", pat, cnt), false)
}

func (m *model) startIncSearch(migemo, filterMask bool) tea.Cmd {
	p := m.activePane()
	m.incStartKey = p.SelKey
	m.incQuery = ""
	m.incMigemo = migemo
	m.incFilterMask = filterMask
	m.incInput.SetValue("")
	m.incInput.Focus()
	m.setMode(ModeIncSearch)
	return textinput.Blink
}

func (m *model) jumpIncMatch(dir int) {
	p := m.activePane()
	if m.incQuery == "" || len(p.Rows) == 0 {
		return
	}
	matchFn := defaultMigemo.compileMatcher(m.incQuery, m.incMigemo)
	n := len(p.Rows)
	start := p.Sel
	if start < 0 || start >= n {
		start = 0
	}
	if dir == 0 {
		// 現在行から前方検索
		for step := 0; step < n; step++ {
			idx := (start + step) % n
			r := p.Rows[idx]
			if !r.header && r.it.kind != itUp && matchFn(r.it.searchText()) {
				p.setSel(idx, m.listHeight())
				return
			}
		}
		return
	}
	for step := 1; step <= n; step++ {
		idx := (start + step*dir + n) % n
		r := p.Rows[idx]
		if !r.header && r.it.kind != itUp && matchFn(r.it.searchText()) {
			p.setSel(idx, m.listHeight())
			return
		}
	}
}

func (m *model) setVimMark(r rune) {
	p := m.activePane()
	m.marks[r] = VimMark{
		Key:     r,
		Kind:    p.Kind,
		Machine: p.Machine,
		Dir:     p.Dir,
		SelKey:  p.SelKey,
		At:      time.Now(),
	}
	m.setStatus(fmt.Sprintf("マーク '%c' に登録: %s", r, p.DisplayURI()), false)
}

func (m *model) jumpVimMark(r rune) tea.Cmd {
	mk, ok := m.marks[r]
	if !ok {
		m.setStatus(fmt.Sprintf("マーク '%c' は未登録", r), true)
		return nil
	}
	m.setStatus(fmt.Sprintf("マーク '%c' へ移動", r), false)
	return m.openPaneLocation(m.activePane(), mk.Kind, mk.Machine, mk.Dir, mk.SelKey)
}

func (m *model) stepVimMark(dir int) tea.Cmd {
	if len(m.marks) == 0 {
		m.setStatus("マークが登録されていない", false)
		return nil
	}
	var keys []rune
	for k := range m.marks {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	p := m.activePane()
	curIdx := -1
	for i, k := range keys {
		mk := m.marks[k]
		if mk.Kind == p.Kind && sameKey(mk.Dir, p.Dir) {
			curIdx = i
			break
		}
	}
	nextIdx := 0
	if curIdx >= 0 {
		nextIdx = (curIdx + dir + len(keys)) % len(keys)
	} else if dir < 0 {
		nextIdx = len(keys) - 1
	}
	return m.jumpVimMark(keys[nextIdx])
}

// --- Preview ---

func (m *model) previewSync() {
	it := m.current()
	if it == nil || it.kind == itUp {
		return
	}
	key := it.key()
	if key != m.pvKey {
		m.pv = 0
		m.pvKey = key
	}
	if p := m.previews[key]; p != nil {
		if m.cfg.Images || p.img == nil {
			return
		}
	}
	if !it.remote() {
		p := loadPreview(m.cfg, *it)
		p.loaded = true
		p.at = time.Now()
		m.previews[key] = &p
		return
	}
	m.previews[key] = &preview{loaded: true, at: time.Now(), kind: "dir", info: it.machine + ":" + it.path}
}

// --- Opening, Viewing, Editing, Sending ---

func (m *model) openStandard(it item) tea.Cmd {
	p := m.activePane()
	// 1. 親項目 (..)
	if it.kind == itUp {
		return m.goParent(p)
	}
	if it.missing {
		m.setStatus("ファイルがない (移動または削除された): "+it.name, true)
		return nil
	}
	// 1.5. @gitlog のコミット行 -> git show をテキストビューアへ
	if p.Kind == ProvGitLog && it.gitHash != "" {
		return m.openGitCommitViewer(it)
	}
	// 1.6. @grep の検索一致行 -> テキストビューアのその行へ直接ジャンプ
	if it.grepLine > 0 && it.kind == itFile {
		m.openTextViewerFor(it)
		return nil
	}
	// 2. 作業フォルダへの入口 (仮想リスト内の folder 項目)
	if !p.Kind.IsDir() && it.kind == itDir {
		if it.noEnter || it.path == "" {
			m.setStatus("フォルダの場所が分からない", true)
			return nil
		}
		p.Return = p.returnState(it.key())
		p.Root = it.path
		kind := ProvLocal
		if it.remote() {
			kind = ProvRemote
		}
		return m.openPaneLocation(p, kind, it.machine, it.path, "first")
	}
	// 3. 通常ディレクトリ / ZIP 内フォルダ -> 中へ入る
	if it.kind == itDir {
		kind := ProvLocal
		if p.Kind == ProvZip || it.inZip() {
			kind = ProvZip
		} else if it.remote() {
			kind = ProvRemote
		}
		return m.openPaneLocation(p, kind, it.machine, it.path, "first")
	}
	// 3.4. リモートのアーカイブ -> 手元に必要な所だけ持ってきて、フォルダと同じように中へ入る (remote_arc.go)
	if it.remote() && it.kind == itFile && isArchiveFile(it.name) {
		return m.openRemoteArchive(p, it, false)
	}
	// 3.5. 対応アーカイブファイル -> フォルダと同じように中へ入る (.zip / .7z / .rar / .lzh / .tar.* 等)
	if !it.remote() && it.kind == itFile && isArchiveFile(it.name) {
		if ok, reason := canReadArchiveFormat(m.appCfg, it.name); !ok {
			m.setStatus(reason, true)
			return nil
		}
		if p.Kind.IsVirtual() {
			p.Return = p.returnState(it.key())
		}
		return m.openPaneLocation(p, ProvZip, "local", it.path, "first")
	}
	// 3.55. Windows のショートカット (.lnk) -> リンク先のフォルダへ移る / リンク先のファイルを開く (lnk_open.go)
	if it.kind == itFile && isLnkFile(it.name) && m.appCfg.General.OpenLnkTarget {
		return m.openLnk(it, 0)
	}
	// 3.6. NyanFi ワークリストファイル (.nwl) -> 取り込んで @work として開く
	if !it.remote() && !it.inZip() && it.kind == itFile && strings.EqualFold(filepath.Ext(it.name), ".nwl") {
		return m.loadWorkListByArg(it.path)
	}
	// 4. 画像ファイル -> 内蔵イメージビューア (I)
	if isImageFile(it.name) {
		// 画像の準備を始めるコマンドを捨てない (捨てると準備中のまま止まる)
		return m.openImageViewer(it, false)
	}
	// 5. テキスト判定できるファイル -> 内蔵テキストビューア (V)
	if it.kind == itFile && binaryExt[strings.ToLower(filepath.Ext(it.name))] == "" {
		pv := m.previews[it.key()]
		if pv == nil {
			p := loadPreview(m.cfg, it)
			p.loaded = true
			p.at = time.Now()
			m.previews[it.key()] = &p
			pv = &p
		}
		if pv.kind == "text" {
			ext := strings.ToLower(filepath.Ext(it.name))
			if strings.EqualFold(m.appCfg.Viewer.OpenJsonXml, "tree") {
				switch ext {
				case ".json":
					m.openStructViewerForItem(it, "json")
					return nil
				case ".xml":
					m.openStructViewerForItem(it, "xml")
					return nil
				}
			}
			m.openTextViewerFor(it)
			return nil
		}
	}
	// 6. その他 -> OS アプリで開く (実行拡張子なら確認あり)
	return m.startOpenOS(it, false)
}

func (m *model) openTextViewerFor(it item) {
	m.recordViewHistory(it)
	saved := 0
	if it.grepLine > 0 {
		saved = max(0, it.grepLine-1)
	} else if m.appCfg.General.RestoreViewLine {
		saved = m.viewLines[it.key()]
	}
	m.tv = loadTextViewer(m.cfg, it, saved, m.rawMD)
	m.tv.FixedLen = m.fixedLen
	if m.appCfg.Viewer.DefaultTabWidth > 0 {
		m.tv.TabWidth = m.appCfg.Viewer.DefaultTabWidth
	}
	m.setMode(ModeTextViewer)
}

func (m *model) startOpenOS(it item, confirmed bool) tea.Cmd {
	if !confirmed && isExecutable(it.name) {
		m.ov = overlayState{
			kind:       ovConfirm,
			title:      "実行確認",
			cnfPurpose: cnfOpenExec,
			cnfPrompt:  fmt.Sprintf("実行可能ファイル [%s] を OS のアプリで開きますか？", it.name),
			openItem:   it,
		}
		return nil
	}
	cfg := m.cfg
	appCfg := m.appCfg
	if it.inZip() {
		lbl := archiveBadgeLabel(it.zipArchive)
		if it.kind != itFile {
			m.setStatus(lbl+" 内フォルダを直接 OS アプリで開くことはできない (C で取り出して開いてください)", true)
			return nil
		}
		if cfg.DryRun {
			m.setStatus(fmt.Sprintf("[dry-run] %s 内展開して OS アプリで開く: %s", lbl, it.path), false)
			return nil
		}
		m.setStatus(lbl+" から展開して開いている: "+it.name, false)
		return func() tea.Msg {
			local, _, _, err := materializeArchiveItem(appCfg, it, maxZipReadBytes)
			if err != nil {
				return openMsg{key: it.key(), err: err}
			}
			app, err := openLocal(local, false, false)
			return openMsg{key: it.key(), local: local, app: app, err: err}
		}
	}
	if it.remote() {
		m.setStatus("リモートから取得して開いている: "+it.name, false)
		return func() tea.Msg {
			local, err := cfg.fetchRemote(it)
			if err != nil {
				return openMsg{key: it.key(), err: err}
			}
			if cfg.DryRun {
				sp, _ := openSpecFor(goos(), local, false, false, have)
				return openMsg{key: it.key(), local: local, how: "[dry-run] " + sp.String()}
			}
			app, err := openLocal(local, false, false)
			return openMsg{key: it.key(), local: local, app: app, err: err}
		}
	}
	if cfg.DryRun {
		sp, _ := openSpecFor(goos(), it.path, false, it.kind == itDir, have)
		m.setStatus("[dry-run] 開く: "+sp.String(), false)
		return nil
	}
	return func() tea.Msg {
		app, err := openLocal(it.path, false, it.kind == itDir)
		return openMsg{key: it.key(), local: it.path, app: app, err: err}
	}
}

func (m *model) reveal(it item) tea.Cmd {
	if it.kind == itUp {
		return nil
	}
	if it.remote() {
		m.setStatus("リモート項目はローカルの親フォルダ表示できない", true)
		return nil
	}
	if it.inZip() {
		hostArc, _, ok := splitHostArchivePath(it.zipArchive)
		if !ok {
			m.setStatus("元のアーカイブファイルが見つからない: "+it.zipArchive, true)
			return nil
		}
		if m.cfg.DryRun {
			sp, _ := openSpecFor(goos(), hostArc, true, false, have)
			m.setStatus("[dry-run] アーカイブ本体の親フォルダを開く: "+sp.String(), false)
			return nil
		}
		return func() tea.Msg {
			app, err := openLocal(hostArc, true, false)
			return openMsg{key: it.key(), local: hostArc, app: app, err: err}
		}
	}
	if m.cfg.DryRun {
		sp, _ := openSpecFor(goos(), it.path, true, it.kind == itDir, have)
		m.setStatus("[dry-run] 親フォルダを開く: "+sp.String(), false)
		return nil
	}
	return func() tea.Msg {
		app, err := openLocal(it.path, true, it.kind == itDir)
		return openMsg{key: it.key(), local: it.path, app: app, err: err}
	}
}

func (m *model) startEdit() tea.Cmd {
	var it *item
	switch m.mode {
	case ModeTextViewer:
		if m.tv.Item.path != "" {
			cp := m.tv.Item
			it = &cp
		}
	case ModeImageViewer:
		it = m.iv.current()
	default:
		it = m.current()
	}
	if it == nil || it.kind != itFile {
		m.setStatus("編集するファイルを選んでいない", true)
		return nil
	}
	if it.remote() {
		m.setStatus("リモートファイルはローカルへコピーしてから編集してください", true)
		return nil
	}
	if it.inZip() {
		m.setStatus("ZIP 内のファイルは読み取り専用のため直接編集できない (C で通常フォルダへコピーしてください)", true)
		return nil
	}
	return m.startEditItem(*it, 0)
}

func (m *model) startEditItem(target item, line int) tea.Cmd {
	spec, isTerm := resolveEditorSpec(m.appCfg.External, target.path, line, os.Getenv, have, fileExists, runtime.GOOS)
	if m.cfg.DryRun {
		kindLabel := "GUI"
		if isTerm {
			kindLabel = "端末"
		}
		m.setStatus(fmt.Sprintf("[dry-run] エディタ起動 (%s): %s", kindLabel, spec.String()), false)
		return nil
	}
	m.recordEditHistory(target)
	if isTerm && guiMode {
		// GUI 版: 端末のエディタは新しいコンソールの窓で開き、閉じたら戻る
		cmd := exec.Command(spec.name, spec.args...)
		if dir := filepath.Dir(filepath.FromSlash(target.path)); isDir(dir) {
			cmd.Dir = dir
		}
		newConsoleWindow(cmd)
		cmdStr := spec.String()
		return func() tea.Msg {
			return editorDoneMsg{item: target, cmdStr: cmdStr, err: cmd.Run()}
		}
	}
	if isTerm {
		// 端末内でエディタ (nvim 等) を開く前に Kitty graphics の残像を消去する
		if m.kit != nil && m.kit.out != nil {
			m.kit.out.clear()
		}
		cmd := exec.Command(spec.name, spec.args...)
		if dir := filepath.Dir(filepath.FromSlash(target.path)); isDir(dir) {
			cmd.Dir = dir
		}
		cmdStr := spec.String()
		return tea.ExecProcess(cmd, func(err error) tea.Msg {
			return editorDoneMsg{item: target, cmdStr: cmdStr, err: err}
		})
	}
	return func() tea.Msg {
		cmdStr, err := launchDetachedEditor(spec)
		return openMsg{key: target.key(), local: target.path, how: cmdStr, err: err}
	}
}

func (m *model) copyPath(it item) tea.Cmd {
	if it.kind == itUp {
		return nil
	}
	p := m.activePane()
	items := p.selectedItems()
	var text string
	if len(items) > 1 {
		var lines []string
		for _, sel := range items {
			lines = append(lines, sel.path)
		}
		text = strings.Join(lines, "\n")
	} else {
		text = it.path
	}
	return func() tea.Msg {
		return copyMsg{text: text, err: copyTextEverywhere(text)}
	}
}

// --- File Operations ---

func (m *model) applyPaneSort(p *PaneState, sm SortMode) {
	if p == nil {
		return
	}
	p.Sort = sm
	if p.Kind.IsDir() {
		sortEntriesWithMode(p.Entries, p.Sort)
		m.rebuildPaneRows(p, m.listHeight())
	}
	if !m.appCfg.Layout.IndependentSort {
		t := m.activeTab()
		for i := range t.Panes {
			other := &t.Panes[i]
			if other.ID != p.ID {
				other.Sort = sm
				if other.Kind.IsDir() {
					sortEntriesWithMode(other.Entries, other.Sort)
					m.rebuildPaneRows(other, m.listHeight())
				}
			}
		}
	}
}

func (m *model) startCopyOrMove(isMove, selOnly bool) tea.Cmd {
	return m.startCopyOrMoveWithOpts(isMove, selOnly, false)
}

type transferHookResult struct {
	IsMove     bool
	Items      []item
	Moved      []movedTransferItem
	DstMachine string
	DstDir     string
}

type deleteHookResult struct {
	Items []item
}

func (m *model) startCopyOrMoveWithOpts(isMove, selOnly, skipConfirm bool) tea.Cmd {
	ap := m.activePane()
	op := m.oppositePane()
	var items []item
	if selOnly {
		items = ap.selectedItems()
	} else {
		items = ap.targetItems()
	}
	if op.Kind == ProvWork && !isMove {
		var real []item
		for _, it := range items {
			if it.kind != itUp && !it.workSep {
				real = append(real, it)
			}
		}
		if len(real) == 0 {
			m.setStatus("ワークリストへ追加する対象が選ばれていない", true)
			return nil
		}
		added := m.addItemsToWorkList(real)
		m.setStatus(fmt.Sprintf("ワークリストへ %d件 追加した (合計 %d件)", added, len(m.workList.Items)), false)
		return m.ensurePreview()
	}
	if op.Kind == ProvTag && !isMove {
		tags := normalizeTagTokens(op.TagQuery)
		if len(tags) == 0 {
			m.setStatus("反対側ペインのタグ検索条件が空のためコピー先タグを決定できない (Alt+T を使用)", true)
			return nil
		}
		var real []item
		for _, it := range items {
			if it.kind != itUp && !it.workSep {
				real = append(real, it)
			}
		}
		if len(real) == 0 {
			m.setStatus("タグを付与する対象が選ばれていない", true)
			return nil
		}
		return m.applyTagsToItems(real, tags, "add")
	}
	if op.Kind == ProvZip {
		m.setStatus("反対側ペインが ZIP アーカイブ内 (読み取り専用) のため書き込みできない", true)
		return nil
	}
	if !op.Kind.IsWritableDir() {
		m.setStatus("反対側ペインが通常フォルダまたはリモートフォルダでないとコピー/移動できない", true)
		return nil
	}
	var filtered []item
	for _, it := range items {
		if !it.workSep && it.kind != itUp {
			filtered = append(filtered, it)
		}
	}
	items = filtered
	if len(items) == 0 {
		m.setStatus("対象のファイル/フォルダが選ばれていない", true)
		return nil
	}
	if ap.Kind == op.Kind && ap.Machine == op.Machine && sameKey(ap.Dir, op.Dir) {
		// 同じフォルダへのコピーは、名前を変えて複製する。移動は何もしない
		if msg := sameDirTransferError(isMove, op.Machine); msg != "" {
			m.setStatus(msg, true)
			return nil
		}
	}
	return m.startCopyOrMoveTo(isMove, items, op.Machine, op.Dir, op.DisplayURI(), skipConfirm)
}

func (m *model) startCopyOrMoveTo(isMove bool, items []item, dstMachine, dstDir, displayDst string, skipConfirm bool) tea.Cmd {
	ap := m.activePane()
	if len(items) == 0 {
		m.setStatus("対象のファイル/フォルダが選ばれていない", true)
		return nil
	}
	fromZip := ap.Kind == ProvZip
	for _, it := range items {
		if it.inZip() {
			fromZip = true
			break
		}
	}
	if fromZip {
		if isMove {
			m.setStatus("ZIP アーカイブの中は読み取り専用のため移動できない (取り出すには C コピーを使う)", true)
			return nil
		}
	}
	if isMove {
		for _, it := range items {
			if isProtectedPath(it.path, m.appCfg.General.ProtectDirs) {
				m.setStatus("保護ディレクトリのため移動できない: "+it.path, true)
				return nil
			}
		}
	}
	needConfirm := !skipConfirm && ((isMove && m.appCfg.General.ConfirmMove) || (!isMove && m.appCfg.General.ConfirmCopy))
	if needConfirm && !m.cfg.DryRun {
		purpose := cnfCopy
		title := "コピーの確認"
		verb := "コピー"
		if isMove {
			purpose = cnfMove
			title = "移動の確認"
			verb = "移動"
		}
		names := items[0].name
		if len(items) > 1 {
			names = fmt.Sprintf("%s 他 %d件", items[0].name, len(items)-1)
		}
		prompt := fmt.Sprintf("%d 件 (%s) を %s へ%sしますか？", len(items), names, displayDst, verb)
		if !isMove {
			if dups := planDuplicates(items, dstMachine, dstDir, m.appCfg.General.AutoRenameFmt); len(dups) > 0 {
				prompt += "\n同じフォルダのものは名前を変えて複製します: " + summarizeNames(dups)
			}
		}
		m.ov = overlayState{
			kind:          ovConfirm,
			title:         title,
			cnfPurpose:    purpose,
			cnfPrompt:     prompt,
			cnfItems:      items,
			cnfDstMachine: dstMachine,
			cnfDstDir:     dstDir,
			cnfDstLabel:   displayDst,
		}
		return nil
	}
	return m.submitCopyOrMove(isMove, items, dstMachine, dstDir)
}

func (m *model) submitCopyOrMove(isMove bool, items []item, dstMachine, dstDir string) tea.Cmd {
	ap := m.activePane()
	var dups []string
	if !isMove {
		dups = planDuplicates(items, dstMachine, dstDir, m.appCfg.General.AutoRenameFmt)
	}
	if m.cfg.DryRun {
		verb := "コピー"
		if isMove {
			verb = "移動"
		}
		msg := fmt.Sprintf("[dry-run] %s %d件 → %s", verb, len(items), dstDir)
		if len(dups) > 0 {
			msg += " (同じフォルダのため複製: " + summarizeNames(dups) + ")"
		}
		m.setStatus(msg, false)
		return nil
	}
	cfg := m.cfg
	appCfg := m.appCfg
	kindName := "Copy"
	verb := "コピー"
	if isMove {
		kindName = "Move"
		verb = "移動"
	}
	label := fmt.Sprintf("%s %d件 (%s)", verb, len(items), items[0].name)

	id := m.tasks.Submit(kindName, label, ap.DisplayURI(), dstDir, true,
		func(ctx context.Context, upd func(func(*TaskProgress)), askConflict func(ConflictPrompt) ConflictChoice) (string, any, error) {
			moved, done, err := executeCopyOrMoveTracked(ctx, cfg, appCfg, items, dstMachine, dstDir, isMove, upd, askConflict)
			summary := fmt.Sprintf("%s 完了: %d件 → %s", verb, done, dstDir)
			if done == 0 && err == nil {
				// 黙って「完了 0件」にしない: 何も写さなかった理由を出す
				summary = fmt.Sprintf("%s: 何もしなかった (同じフォルダへの移動か、衝突で飛ばした) → %s", verb, dstDir)
			}
			var payload any
			if isMove && len(moved) > 0 {
				movedItems := make([]item, len(moved))
				for i, mv := range moved {
					movedItems[i] = mv.Item
				}
				payload = transferHookResult{IsMove: true, Items: movedItems, Moved: moved, DstMachine: dstMachine, DstDir: dstDir}
			}
			return summary, payload, err
		})
	msg := fmt.Sprintf("バックグラウンド #%d 開始: %s", id, label)
	if len(dups) > 0 {
		msg += " / 同じフォルダのため名前を変えて複製: " + summarizeNames(dups)
	}
	m.setStatus(msg, false)
	return nil
}

// sameDirTransferError は、送り元と送り先が同じフォルダのときに止める理由 (空なら進めてよい)。
// コピーは名前を変えて複製する。移動は動かす先が無いので何もしない
func sameDirTransferError(isMove bool, machine string) string {
	switch {
	case isMove:
		return "送り元と送り先が同じフォルダのため移動しない (複製するならコピー C)"
	}
	return ""
}

// summarizeNames は名前の一覧を短く出す (4 つ目からは件数)
func summarizeNames(names []string) string {
	if len(names) <= 3 {
		return strings.Join(names, ", ")
	}
	return fmt.Sprintf("%s ほか %d件", strings.Join(names[:3], ", "), len(names)-3)
}

func (m *model) requestDelete(permanent bool) tea.Cmd {
	ap := m.activePane()
	if ap.Kind == ProvZip {
		m.setStatus("ZIP アーカイブの中は読み取り専用のため削除できない", true)
		return nil
	}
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
	if ap.Kind == ProvWork && len(items) > 0 {
		var real []item
		sepIdx := map[int]bool{}
		for _, it := range items {
			if it.workSep && it.workIdx >= 0 {
				sepIdx[it.workIdx] = true
			} else if !it.workSep && it.kind != itUp {
				real = append(real, it)
			}
		}
		if len(sepIdx) > 0 {
			var kept []WorkItem
			for i, wi := range m.workList.Items {
				if sepIdx[i] {
					continue
				}
				kept = append(kept, wi)
			}
			m.workList.Items = kept
			m.workDirty = true
			if m.workList.Name != "" && !m.cfg.DryRun {
				_ = saveWorkListDoc(m.cfg.Root, &m.workList)
				m.workDirty = false
			}
			m.refreshWorkListPanes()
			if len(real) == 0 {
				m.setStatus(fmt.Sprintf("区切り行を %d件 削除した", len(sepIdx)), false)
				return m.ensurePreview()
			}
		}
		items = real
	}
	if len(items) == 0 {
		m.setStatus("削除する項目が選ばれていない", true)
		return nil
	}
	for _, it := range items {
		if it.inZip() {
			m.setStatus("ZIP アーカイブの中は読み取り専用のため削除できない", true)
			return nil
		}
		if isProtectedPath(it.path, m.appCfg.General.ProtectDirs) {
			m.setStatus("保護ディレクトリのため削除できない: "+it.path, true)
			return nil
		}
	}
	needConfirm := m.appCfg.General.ConfirmDelete
	if permanent {
		needConfirm = m.appCfg.General.ConfirmCompDelete || !m.appCfg.General.UseTrash
	}
	if !m.appCfg.General.UseTrash {
		permanent = true
	}
	if needConfirm {
		purpose := cnfDelete
		title := "ごみ箱へ移動の確認"
		actionWord := "ごみ箱へ移動"
		if permanent {
			purpose = cnfCompleteDelete
			title = "完全削除の確認 (復元不可!)"
			actionWord = "完全に削除"
		}
		names := items[0].name
		if len(items) > 1 {
			names = fmt.Sprintf("%s 他 %d件", items[0].name, len(items)-1)
		}
		m.ov = overlayState{
			kind:       ovConfirm,
			title:      title,
			cnfPurpose: purpose,
			cnfPrompt:  fmt.Sprintf("%d 件 (%s) を%sしますか？", len(items), names, actionWord),
			cnfItems:   items,
		}
		return nil
	}
	return m.submitDelete(items, permanent)
}

func (m *model) submitDelete(items []item, permanent bool) tea.Cmd {
	if len(items) == 0 {
		return nil
	}
	if m.cfg.DryRun {
		m.setStatus(fmt.Sprintf("[dry-run] 削除 %d件 (complete=%v)", len(items), permanent), false)
		return nil
	}
	cfg := m.cfg
	appCfg := m.appCfg
	verb := "ごみ箱"
	if permanent || !appCfg.General.UseTrash {
		verb = "完全削除"
	}
	label := fmt.Sprintf("%s %d件 (%s)", verb, len(items), items[0].name)
	id := m.tasks.Submit("Delete", label, items[0].path, verb, true,
		func(ctx context.Context, upd func(func(*TaskProgress)), _ func(ConflictPrompt) ConflictChoice) (string, any, error) {
			done, err := executeDelete(ctx, cfg, appCfg, items, permanent, upd)
			var payload any
			if done > 0 {
				payload = deleteHookResult{Items: items}
			}
			return fmt.Sprintf("%s 完了: %d件", verb, done), payload, err
		})
	m.activePane().clearMarks()
	m.setStatus(fmt.Sprintf("バックグラウンド #%d 開始: %s", id, label), false)
	return nil
}

func (m *model) executeRename(items []item, mode, pat, repl string) tea.Cmd {
	if len(items) == 0 {
		return nil
	}
	if m.activePane().Kind == ProvZip || items[0].inZip() {
		m.setStatus("ZIP アーカイブの中は読み取り専用のため名前変更できない", true)
		return nil
	}
	plan, err := buildRenamePlan(items, mode, pat, repl)
	if err != nil {
		m.setStatus("名前変更エラー: "+err.Error(), true)
		return nil
	}
	if len(plan) == 0 {
		m.setStatus("名前が変わる項目がない", false)
		return nil
	}
	return m.applyRenamePairs(plan, items[0].machine, true, "リネーム")
}

func (m *model) applyRenamePairs(plan [][2]string, machine string, recordUndo bool, label string) tea.Cmd {
	if len(plan) == 0 {
		m.setStatus("名前が変わる項目がない", false)
		return nil
	}
	if m.cfg.DryRun {
		m.setStatus(fmt.Sprintf("[dry-run] %s %d件: %s → %s", label, len(plan), baseName(plan[0][0]), baseName(plan[0][1])), false)
		return nil
	}
	if machine == "" {
		machine = "local"
	}
	var donePairs [][2]string
	for _, pair := range plan {
		oldP, newP := pair[0], pair[1]
		var rErr error
		if machine != "local" {
			rErr = m.cfg.remoteRename(context.Background(), machine, oldP, newP)
		} else {
			rErr = os.Rename(filepath.FromSlash(oldP), filepath.FromSlash(newP))
		}
		if rErr != nil {
			if recordUndo && len(donePairs) > 0 {
				rec := &renameRecord{Machine: machine, Pairs: donePairs, At: time.Now()}
				m.lastRename = rec
				_ = saveUndoRename(m.cfg.Root, rec)
			}
			m.setStatus(fmt.Sprintf("%s失敗 (%s): %v", label, baseName(oldP), rErr), true)
			return m.loadPaneDir(m.activePane(), "")
		}
		donePairs = append(donePairs, pair)
	}
	if recordUndo {
		rec := &renameRecord{Machine: machine, Pairs: donePairs, At: time.Now()}
		m.lastRename = rec
		_ = saveUndoRename(m.cfg.Root, rec)
	}
	for _, pair := range donePairs {
		dirMoved := isDir(filepath.FromSlash(pair[1]))
		if machine != "local" {
			// リモートでは元の属性から類推せず安全にパス前方一致も許可するか確認
			for _, row := range m.activePane().Rows {
				if !row.header && sameKey(row.it.path, pair[0]) {
					dirMoved = row.it.kind == itDir
					break
				}
			}
		}
		m.updateTaggedPath(machine, pair[0], pair[1], dirMoved)
		m.updateBookmarkPath(machine, pair[0], pair[1], dirMoved)
		m.updateWorkListPath(machine, pair[0], pair[1], dirMoved)
	}
	m.refreshTagAndWorkPanes()
	m.addOpLog(fmt.Sprintf("%s %d件 (例: %s → %s)", label, len(donePairs), baseName(donePairs[0][0]), baseName(donePairs[0][1])))
	m.setStatus(fmt.Sprintf("%d 件の名前を変更した", len(donePairs)), false)
	ap := m.activePane()
	ap.clearMarks()
	lastTarget := ap.Machine + ":" + donePairs[len(donePairs)-1][1]
	return m.loadPaneDir(ap, lastTarget)
}

func (m *model) executeUndoRename() tea.Cmd {
	rec := m.lastRename
	if rec == nil || len(rec.Pairs) == 0 {
		if loaded, err := loadUndoRename(m.cfg.Root); err == nil {
			rec = loaded
		}
	}
	if rec == nil || len(rec.Pairs) == 0 {
		m.setStatus("元に戻せる直前の名前変更履歴がない", true)
		return nil
	}
	if m.cfg.DryRun {
		m.setStatus(fmt.Sprintf("[dry-run] UndoRename %d件 (例: %s → %s)", len(rec.Pairs), baseName(rec.Pairs[0][1]), baseName(rec.Pairs[0][0])), false)
		return nil
	}
	machine := rec.Machine
	if machine == "" {
		machine = "local"
	}
	reverted := 0
	var failedPairs [][2]string
	var firstErr error
	var lastRestored string
	for i := len(rec.Pairs) - 1; i >= 0; i-- {
		pair := rec.Pairs[i]
		origOld, curNew := pair[0], pair[1]
		var err error
		if machine != "local" {
			err = m.cfg.remoteRename(context.Background(), machine, curNew, origOld)
		} else {
			newOS := filepath.FromSlash(curNew)
			oldOS := filepath.FromSlash(origOld)
			if _, statErr := os.Lstat(newOS); statErr != nil {
				err = statErr
			} else if !strings.EqualFold(newOS, oldOS) {
				if _, dstErr := os.Lstat(oldOS); dstErr == nil {
					err = fmt.Errorf("元の名前が既に存在: %s", baseName(origOld))
				}
			}
			if err == nil {
				err = os.Rename(newOS, oldOS)
			}
		}
		if err != nil {
			failedPairs = append([][2]string{pair}, failedPairs...)
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		reverted++
		lastRestored = origOld
	}
	if len(failedPairs) > 0 {
		m.lastRename = &renameRecord{Machine: machine, Pairs: failedPairs, At: rec.At}
		_ = saveUndoRename(m.cfg.Root, m.lastRename)
		m.setStatus(fmt.Sprintf("元に戻す: %d件成功 / %d件失敗 (%v)", reverted, len(failedPairs), firstErr), true)
	} else {
		m.lastRename = nil
		_ = saveUndoRename(m.cfg.Root, nil)
		m.addOpLog(fmt.Sprintf("UndoRename %d件", reverted))
		m.setStatus(fmt.Sprintf("%d 件の名前変更を元に戻した", reverted), false)
	}
	ap := m.activePane()
	pick := ""
	if lastRestored != "" {
		pick = machine + ":" + lastRestored
	}
	return m.loadPaneDir(ap, pick)
}

func (m *model) startRenameInEditor(items []item) tea.Cmd {
	if len(items) == 0 {
		m.setStatus("変更する項目がない", true)
		return nil
	}
	ap := m.activePane()
	if ap.Kind == ProvZip || items[0].inZip() {
		m.setStatus("ZIP アーカイブの中は読み取り専用のため名前変更できない", true)
		return nil
	}
	var lines []string
	for _, it := range items {
		lines = append(lines, it.name)
	}
	f, err := os.CreateTemp("", "nyancli-rename-*.txt")
	if err != nil {
		m.setStatus("一時ファイル作成失敗: "+err.Error(), true)
		return nil
	}
	tmpPath := f.Name()
	content := strings.Join(lines, "\n") + "\n"
	if _, err := f.WriteString(content); err != nil {
		f.Close()
		_ = os.Remove(tmpPath)
		m.setStatus("一時ファイル書込失敗: "+err.Error(), true)
		return nil
	}
	f.Close()

	spec, isTerm := resolveEditorSpec(m.appCfg.External, filepath.ToSlash(tmpPath), 0, os.Getenv, have, fileExists, runtime.GOOS)
	if m.cfg.DryRun {
		_ = os.Remove(tmpPath)
		m.setStatus(fmt.Sprintf("[dry-run] エディタ一括改名 (%d件): %s", len(items), spec.String()), false)
		return nil
	}
	cmd := exec.Command(spec.name, spec.args...)
	cmdStr := spec.String()
	copied := append([]item(nil), items...)
	if isTerm && guiMode {
		newConsoleWindow(cmd) // GUI 版: 新しいコンソールの窓で開く (下の cmd.Run で閉じるまで待つ)
	} else if isTerm {
		if m.kit != nil && m.kit.out != nil {
			m.kit.out.clear()
		}
		return tea.ExecProcess(cmd, func(err error) tea.Msg {
			return renameEditorDoneMsg{tmpPath: tmpPath, items: copied, cmdStr: cmdStr, err: err}
		})
	}
	return func() tea.Msg {
		err := cmd.Run()
		return renameEditorDoneMsg{tmpPath: tmpPath, items: copied, cmdStr: cmdStr, err: err}
	}
}

func (m *model) finishRenameFromEditor(msg renameEditorDoneMsg) tea.Cmd {
	defer os.Remove(msg.tmpPath)
	if msg.err != nil {
		m.setStatus("エディタ終了エラー ("+msg.cmdStr+"): "+msg.err.Error(), true)
		return nil
	}
	b, err := os.ReadFile(msg.tmpPath)
	if err != nil {
		m.setStatus("改名リスト読込失敗: "+err.Error(), true)
		return nil
	}
	plan, err := buildEditorRenamePlan(msg.items, string(b))
	if err != nil {
		m.setStatus("一括改名を中止した: "+err.Error(), true)
		return nil
	}
	if len(plan) == 0 {
		m.setStatus("名前が変わる項目がない (エディタ一括改名)", false)
		return nil
	}
	machine := "local"
	if len(msg.items) > 0 && msg.items[0].machine != "" {
		machine = msg.items[0].machine
	}
	return m.applyRenamePairs(plan, machine, true, "エディタ改名")
}

func (m *model) applyTextInput(purpose inputPurpose, val string) tea.Cmd {
	return m.applyTextInputWithItems(purpose, val, nil)
}

func (m *model) applyTextInputWithItems(purpose inputPurpose, val string, savedItems []item) tea.Cmd {
	val = strings.TrimSpace(val)
	ap := m.activePane()
	op := m.oppositePane()
	switch purpose {
	case inpCreateDir:
		if val == "" {
			return nil
		}
		if ap.Kind == ProvZip {
			m.setStatus("ZIP アーカイブの中は読み取り専用のためフォルダ作成できない", true)
			return nil
		}
		if !ap.Kind.IsWritableDir() {
			m.setStatus("フォルダ作成は通常フォルダ内でのみ可能", true)
			return nil
		}
		name := sanitizeDirName(val, m.appCfg.General.CreateDirCnvChar)
		if name == "" {
			m.setStatus("有効なフォルダ名を指定してください", true)
			return nil
		}
		if m.cfg.DryRun {
			m.setStatus("[dry-run] フォルダ作成: "+name, false)
			return nil
		}
		var newPath string
		if ap.Kind == ProvZip {
			m.setStatus("F3 再帰ファイル検索は ZIP 内には未対応です (通常フォルダで行ってください)", true)
			return nil
		}
		if ap.Kind == ProvRemote {
			newPath = path.Join(ap.Dir, name)
			if err := m.cfg.remoteMkdir(context.Background(), ap.Machine, newPath); err != nil {
				m.setStatus("フォルダ作成失敗: "+err.Error(), true)
				return nil
			}
		} else {
			newPath = filepath.ToSlash(filepath.Join(filepath.FromSlash(ap.Dir), name))
			if err := os.MkdirAll(filepath.FromSlash(newPath), 0o755); err != nil {
				m.setStatus("フォルダ作成失敗: "+err.Error(), true)
				return nil
			}
		}
		m.addOpLog("CreateDir: " + newPath)
		m.setStatus("フォルダを作成した: "+name, false)
		if m.appCfg.General.CreateDirEnter {
			return m.openPaneLocation(ap, ap.Kind, ap.Machine, newPath, "")
		}
		return m.loadPaneDir(ap, ap.Machine+":"+newPath)

	case inpNewFile:
		if val == "" {
			return nil
		}
		if ap.Kind == ProvZip {
			m.setStatus("ZIP アーカイブの中は読み取り専用のためファイル作成できない", true)
			return nil
		}
		if !ap.Kind.IsWritableDir() {
			m.setStatus("新規ファイル作成は通常フォルダ内でのみ可能", true)
			return nil
		}
		if m.cfg.DryRun {
			m.setStatus("[dry-run] 新規ファイル作成: "+val, false)
			return nil
		}
		if ap.Kind == ProvLocal {
			p := filepath.Join(filepath.FromSlash(ap.Dir), val)
			f, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
			if err != nil {
				m.setStatus("ファイル作成失敗: "+err.Error(), true)
				return nil
			}
			f.Close()
			pSlash := filepath.ToSlash(p)
			m.addOpLog("NewTextFile: " + pSlash)
			m.setStatus("ファイルを作成した: "+val, false)
			return m.loadPaneDir(ap, "local:"+pSlash)
		}
		m.setStatus("新規ファイル作成はローカルのみ対応", true)

	case inpSymLink:
		if ap.Kind == ProvZip || op.Kind == ProvZip {
			m.setStatus("ZIP アーカイブの中は読み取り専用のためシンボリックリンクを作成できない", true)
			return nil
		}
		it := ap.currentItem()
		if it == nil || it.kind == itUp || ap.Kind != ProvLocal || op.Kind != ProvLocal {
			m.setStatus("シンボリックリンク作成はローカルペイン間のみ対応", true)
			return nil
		}
		if val == "" {
			val = it.name
		}
		dstPath := filepath.ToSlash(filepath.Join(filepath.FromSlash(op.Dir), val))
		if m.cfg.DryRun {
			m.setStatus(fmt.Sprintf("[dry-run] リンク作成: %s → %s", dstPath, it.path), false)
			return nil
		}
		if err := createSymLinkOrJunction(it.path, dstPath); err != nil {
			m.setStatus("リンク作成失敗: "+err.Error(), true)
			return nil
		}
		m.addOpLog("SymLink: " + dstPath + " -> " + it.path)
		m.setStatus("シンボリックリンクを作成した: "+dstPath, false)
		return m.loadPaneDir(op, "local:"+dstPath)

	case inpFindFile:
		return m.startFindFiles(val)

	case inpFindText:
		if m.mode == ModeTextViewer {
			m.tv.updateSearch(val)
			m.setStatus(fmt.Sprintf("テキスト検索 [%s]: %d件一致", val, len(m.tv.MatchLines)), false)
		}

	case inpMaskSelect:
		m.applyMaskSelect(val)

	case inpPathMask:
		ap.PathMask = val
		m.rebuildPaneRows(ap, m.listHeight())
		if val == "" {
			m.setStatus("パスマスクを解除した", false)
		} else {
			m.setStatus("パスマスク適用: "+val, false)
		}

	case inpPackZip:
		if ap.Kind == ProvZip || op.Kind == ProvZip {
			m.setStatus("アーカイブ内では読み取り専用のため圧縮作成できない (通常フォルダで行ってください)", true)
			return nil
		}
		if val == "" || op.Kind != ProvLocal {
			return nil
		}
		items := ap.targetItems()
		if len(items) == 0 {
			return nil
		}
		fmtID := detectPackFormatFromFilename(val)
		if fmtID == "" {
			fmtID = "zip"
			val += ".zip"
		}
		return m.submitPackArchive(items, fmtID, val, op.Dir, false)

	case inpOpenApp:
		if val == "" {
			return nil
		}
		paths, reason := resolveShellMenuTargets(ap.targetItems())
		if reason != "" {
			m.setStatus(reason, true)
			return nil
		}
		return m.runOSShellAction(osShellAction{
			ID:      "open_app",
			Label:   "アプリで開く: " + val,
			AppName: val,
			Paths:   paths,
		})

	case inpCopyTo:
		return m.executeDestTransfer(false, val, savedItems)

	case inpMoveTo:
		return m.executeDestTransfer(true, val, savedItems)

	case inpChangeOppDir:
		if val == "" {
			return nil
		}
		return m.changePaneDirByPath(m.oppositePane(), val)

	case inpDateSelect:
		if val == "" {
			return nil
		}
		m.applyDateSelect(val, false)

	case inpFindDir:
		return m.startFindWithKind(val, findKindDirs, false)

	case inpFindFileDir:
		return m.startFindWithKind(val, findKindAll, false)

	case inpMaskFind:
		return m.startMaskFind(val)

	case inpGetHash:
		if val == "" {
			return nil
		}
		alg := normalizeHashAlg(m.ov.cnfDstLabel)
		h := computeBytesHash(alg, []byte(val))
		m.addOpLog(fmt.Sprintf("GetHash_IN (%s): %s", alg, h))
		return func() tea.Msg {
			return copyMsg{text: h, err: copyToClipboard(h)}
		}

	case inpSetAlias:
		if cur := m.activePane().currentItem(); cur != nil && cur.workIdx >= 0 {
			return m.applySetAlias(cur.workIdx, val)
		}

	case inpSaveWorkList:
		if val != "" {
			return m.commitSaveAsWorkList(val, savedItems)
		}

	case inpLoadWorkList:
		if val != "" {
			return m.loadWorkListByArg(val)
		}

	case inpBookmarkMemo:
		if len(savedItems) > 0 {
			m.setBookmarksForItems(savedItems, val)
			if val == "" {
				m.setStatus(fmt.Sprintf("栞を登録した (%d件)", len(savedItems)), false)
			} else {
				m.setStatus(fmt.Sprintf("栞を設定した (%d件: %s)", len(savedItems), val), false)
			}
			if m.ov.cnfDstLabel != "true" && m.mode == ModeFiler {
				m.activePane().moveSel(1, m.appCfg.General.LoopCursor, m.listHeight())
			}
			return m.ensurePreview()
		}

	case inpSetTag:
		return m.applyTagsToItems(savedItems, normalizeTagTokens(val), "set")

	case inpAddTag:
		return m.applyTagsToItems(savedItems, normalizeTagTokens(val), "add")

	case inpDelTag:
		return m.applyTagsToItems(savedItems, normalizeTagTokens(val), "del")

	case inpFindTag:
		return m.openTagFindPane(val, m.ov.cnfDstLabel == "op")

	case inpTagSelect:
		return m.selectByTagQuery(val)

	case inpSaveTabGroup:
		if val != "" {
			return m.saveTabGroupCmd(val, false)
		}

	case inpGrep:
		return m.startGrepCmd(val)

	case inpGrepViewer:
		return m.runTextViewerGrep(val)

	case inpGitGrep:
		return m.startGitGrepCmd(val)

	case inpJumpLine:
		if m.mode == ModeTextViewer && val != "" {
			if n, err := strconv.Atoi(strings.TrimSpace(val)); err == nil && n > 0 {
				m.tv.jumpToLine(n, max(1, m.bodyH()-2), false)
				m.setStatus(fmt.Sprintf("L%d へ移動した", m.tv.CurLine+1), false)
			} else {
				m.setStatus("行番号は正の整数で指定してください: "+val, true)
			}
		}

	case inpSetTab:
		if n, err := strconv.Atoi(strings.TrimSpace(val)); err == nil && n >= 1 && n <= 16 {
			m.tv.TabWidth = n
			m.setStatus(fmt.Sprintf("タブ幅を %d に設定した", n), false)
		} else {
			m.setStatus("タブ幅は 1..16 の整数で指定してください: "+val, true)
		}

	case inpShortcut:
		if val != "" && len(savedItems) > 0 {
			return m.execCreateShortcut(savedItems[0].path, val)
		}

	case inpHardLink:
		if val != "" && len(savedItems) > 0 {
			return m.execCreateHardLink(savedItems[0].path, val)
		}

	case inpExeCmdLine:
		return m.runShellCommandLine(val)

	case inpScriptVar:
		if m.script != nil && m.script.InputVar != "" {
			m.setScriptVar(m.script.InputVar, val)
			m.scriptModalResult = "OK"
			m.script.InputVar = ""
			return m.stepExeScript()
		}
	}
	return nil
}

func (m *model) runOSShellAction(act osShellAction) tea.Cmd {
	if act.ID == "open_app_prompt" {
		return m.openTextInput("アプリを指定して開く (open -a)", "アプリ名: ", "TextEdit, Visual Studio Code 等", "", inpOpenApp)
	}
	m.setStatus("実行中: "+act.Label, false)
	return func() tea.Msg {
		st, info, rel, err := execOSShellAction(act)
		return osShellActionDoneMsg{label: st, info: info, err: err, rel: rel}
	}
}

func (m *model) preferredPackFormat() string {
	if m.lastPackFormat != "" {
		return normalizePackFormat(m.lastPackFormat)
	}
	return normalizePackFormat(m.appCfg.General.PackFormat)
}

func (m *model) openPackOverlay(toCurr bool, directName string) tea.Cmd {
	ap := m.activePane()
	op := m.oppositePane()
	if ap.Kind == ProvZip || (!toCurr && op.Kind == ProvZip) {
		m.setStatus("アーカイブ内では読み取り専用のため圧縮作成できない (通常フォルダで行ってください)", true)
		return nil
	}
	if toCurr && ap.Kind != ProvLocal {
		m.setStatus("カレント圧縮はローカルフォルダのみ対応", true)
		return nil
	}
	if !toCurr && op.Kind != ProvLocal {
		m.setStatus("反対側ペインがローカルフォルダではないため圧縮作成できない", true)
		return nil
	}
	items := ap.targetItems()
	if len(items) == 0 {
		m.setStatus("圧縮する項目がない", true)
		return nil
	}
	for _, it := range items {
		if it.remote() || it.inZip() {
			m.setStatus("リモートまたはアーカイブ内の項目は直接圧縮できない (一度ローカルへ取り出してください)", true)
			return nil
		}
	}
	dstDir := op.Dir
	if toCurr {
		dstDir = ap.Dir
	}
	if directName = strings.TrimSpace(directName); directName != "" {
		fmtID := detectPackFormatFromFilename(directName)
		if fmtID == "" {
			fmtID = m.preferredPackFormat()
			directName += packFormatExt(fmtID)
		}
		return m.submitPackArchive(items, fmtID, directName, dstDir, toCurr)
	}

	opts := buildPackFormatOptions(m.appCfg)
	pref := m.preferredPackFormat()
	selIdx := 0
	for i, opt := range opts {
		if opt.ID == pref && opt.Available {
			selIdx = i
			break
		}
	}
	defName := replacePackExt(items[0].name, opts[selIdx].ID)
	ti := newTextInput()
	ti.Prompt = "アーカイブ名: "
	ti.SetValue(defName)
	ti.Focus()
	ti.CursorEnd()

	title := "アーカイブ圧縮 (反対側へ)"
	if toCurr {
		title = "アーカイブ圧縮 (カレントへ)"
	}
	m.ov = overlayState{
		kind:        ovPack,
		title:       title,
		input:       ti,
		packToCurr:  toCurr,
		packFormats: opts,
		packFmtIdx:  selIdx,
		packItems:   items,
		packDstDir:  dstDir,
	}
	return nil
}

func (m *model) submitPackArchive(items []item, fmtID, arcName, dstDir string, toCurr bool) tea.Cmd {
	fmtID = normalizePackFormat(fmtID)
	ok, reason := packFormatAvailability(m.appCfg, fmtID)
	if !ok {
		m.setStatus(reason, true)
		return nil
	}
	arcBase := filepath.Base(strings.TrimSpace(arcName))
	if arcBase == "" || arcBase == "." || arcBase == ".." {
		m.setStatus("有効なアーカイブ名を指定してください", true)
		return nil
	}
	if detectPackFormatFromFilename(arcBase) == "" {
		arcBase += packFormatExt(fmtID)
	}
	dstPath := filepath.ToSlash(filepath.Join(filepath.FromSlash(dstDir), arcBase))
	lbl := strings.ToUpper(fmtID)
	m.lastPackFormat = fmtID
	if m.cfg.DryRun {
		m.setStatus(fmt.Sprintf("[dry-run] %s 圧縮 → %s", lbl, dstPath), false)
		return nil
	}
	appCfg := m.appCfg
	apDir := m.activePane().DisplayURI()
	id := m.tasks.Submit("Pack", lbl+"圧縮 "+arcBase, apDir, dstPath, true,
		func(ctx context.Context, upd func(func(*TaskProgress)), _ func(ConflictPrompt) ConflictChoice) (string, any, error) {
			if err := packArchive(ctx, appCfg, items, fmtID, dstPath, upd); err != nil {
				return "", nil, err
			}
			return lbl + " 圧縮完了: " + dstPath, nil, nil
		})
	m.setStatus(fmt.Sprintf("バックグラウンド #%d: %s圧縮 %s", id, lbl, arcBase), false)
	return nil
}

func (m *model) startUnpackZip(cd2 bool) tea.Cmd {
	cdMode := ""
	if cd2 {
		cdMode = "cd2"
	}
	return m.startUnpackArchive(false, cdMode, false)
}

func (m *model) submitUnpackZip(src, name, dstDir string, cd2 bool) tea.Cmd {
	cdMode := ""
	if cd2 {
		cdMode = "cd2"
	}
	return m.submitUnpackArchive(src, name, dstDir, cdMode, true)
}

func (m *model) startUnpackArchive(toOpp bool, cdMode string, overwrite bool) tea.Cmd {
	ap := m.activePane()
	op := m.oppositePane()
	it := ap.currentItem()
	if ap.Kind == ProvZip || (it != nil && it.inZip()) {
		m.setStatus("アーカイブの中へは直接解凍できない (読み取り専用。取り出すには C を使う)", true)
		return nil
	}
	if targets := ap.targetItems(); len(targets) > 1 {
		return m.startUnpackMulti(targets, toOpp, cdMode, overwrite)
	}
	if it == nil || it.kind != itFile || !isArchiveFile(it.name) {
		m.setStatus("対応アーカイブファイルを選んでいない", true)
		return nil
	}
	if it.remote() {
		m.setStatus("リモートアーカイブの直接解凍は未対応です (先にローカルへコピーしてください)", true)
		return nil
	}
	if ok, reason := canReadArchiveFormat(m.appCfg, it.name); !ok {
		m.setStatus(reason, true)
		return nil
	}
	dstDir := ap.Dir
	if toOpp {
		if op.Kind == ProvZip {
			m.setStatus("反対側ペインがアーカイブ内のため解凍できない (読み取り専用)", true)
			return nil
		}
		if op.Kind != ProvLocal {
			m.setStatus("反対側ペインがローカルフォルダではないため解凍できない", true)
			return nil
		}
		dstDir = op.Dir
	} else if ap.Kind != ProvLocal {
		m.setStatus("カレント解凍はローカルペインのみ対応", true)
		return nil
	}
	if m.appCfg.General.ConfirmUnpack && !m.cfg.DryRun {
		lbl := archiveBadgeLabel(it.name)
		m.ov = overlayState{
			kind:          ovConfirm,
			title:         lbl + " 解凍の確認",
			cnfPurpose:    cnfUnpack,
			cnfPrompt:     fmt.Sprintf("%s を %s へ解凍しますか？", it.name, dstDir),
			openItem:      *it,
			cnfDstDir:     dstDir,
			cnfUnpackCD2:  cdMode == "cd2",
			cnfUnpackMode: cdMode,
			cnfUnpackOW:   overwrite,
		}
		return nil
	}
	return m.submitUnpackArchive(it.path, it.name, dstDir, cdMode, overwrite)
}

func (m *model) submitUnpackArchive(src, name, dstDir, cdMode string, overwrite bool) tea.Cmd {
	lbl := archiveBadgeLabel(src)
	if m.cfg.DryRun {
		m.setStatus(fmt.Sprintf("[dry-run] %s解凍 %s → %s (mode=%s ow=%v)", lbl, name, dstDir, cdMode, overwrite), false)
		return nil
	}
	appCfg := m.appCfg
	id := m.tasks.Submit("Unpack", lbl+"解凍 "+name, src, dstDir, true,
		func(ctx context.Context, upd func(func(*TaskProgress)), askConflict func(ConflictPrompt) ConflictChoice) (string, any, error) {
			outDir, err := unpackArchiveCD2(ctx, appCfg, src, dstDir, cdMode, overwrite, upd, askConflict)
			return lbl + " 解凍完了 → " + outDir, nil, err
		})
	m.setStatus(fmt.Sprintf("バックグラウンド #%d: %s解凍 %s", id, lbl, name), false)
	return nil
}

// unpackDestDir は解凍先を決める。toOpp なら反対側ペイン、そうでなければカレント。
func (m *model) unpackDestDir(toOpp bool) (string, string) {
	ap := m.activePane()
	if toOpp {
		op := m.oppositePane()
		if op.Kind == ProvZip {
			return "", "反対側ペインがアーカイブ内のため解凍できない (読み取り専用)"
		}
		if op.Kind != ProvLocal {
			return "", "反対側ペインがローカルフォルダではないため解凍できない"
		}
		return op.Dir, ""
	}
	if ap.Kind != ProvLocal {
		return "", "カレント解凍はローカルペインのみ対応"
	}
	return ap.Dir, ""
}

// splitUnpackTargets は選択項目を解凍できるものと飛ばすもの (理由つき) に分ける。
func (m *model) splitUnpackTargets(targets []item) (arcs []item, skipped []string) {
	for _, it := range targets {
		switch {
		case it.kind != itFile || !isArchiveFile(it.name):
			skipped = append(skipped, it.name+" (アーカイブではない)")
		case it.remote() || it.inZip():
			skipped = append(skipped, it.name+" (リモート/アーカイブ内は未対応)")
		default:
			if ok, reason := canReadArchiveFormat(m.appCfg, it.name); !ok {
				skipped = append(skipped, it.name+" ("+reason+")")
				continue
			}
			arcs = append(arcs, it)
		}
	}
	return arcs, skipped
}

func (m *model) startUnpackMulti(targets []item, toOpp bool, cdMode string, overwrite bool) tea.Cmd {
	dstDir, reason := m.unpackDestDir(toOpp)
	if reason != "" {
		m.setStatus(reason, true)
		return nil
	}
	arcs, skipped := m.splitUnpackTargets(targets)
	if len(arcs) == 0 {
		m.setStatus("対応アーカイブファイルを選んでいない", true)
		return nil
	}
	if len(skipped) > 0 {
		m.addOpLog(fmt.Sprintf("解凍: %d 件を飛ばした: %s", len(skipped), strings.Join(skipped, ", ")))
	}
	if m.appCfg.General.ConfirmUnpack && !m.cfg.DryRun {
		prompt := fmt.Sprintf("%d 件のアーカイブを %s へ解凍しますか？", len(arcs), dstDir)
		if len(skipped) > 0 {
			prompt += fmt.Sprintf(" (%d 件は対象外で飛ばす)", len(skipped))
		}
		m.ov = overlayState{
			kind:          ovConfirm,
			title:         "解凍の確認 (複数)",
			cnfPurpose:    cnfUnpack,
			cnfPrompt:     prompt,
			cnfItems:      arcs,
			cnfDstDir:     dstDir,
			cnfUnpackMode: cdMode,
			cnfUnpackOW:   overwrite,
			cnfUnpackSkip: len(skipped),
		}
		return nil
	}
	return m.submitUnpackMulti(arcs, len(skipped), dstDir, cdMode, overwrite)
}

// submitUnpackMulti は複数のアーカイブを順に解凍する。失敗しても残りは続け、最後に結果をまとめる。
func (m *model) submitUnpackMulti(arcs []item, skipped int, dstDir, cdMode string, overwrite bool) tea.Cmd {
	if m.cfg.DryRun {
		m.setStatus(fmt.Sprintf("[dry-run] 解凍 %d 件 → %s (mode=%s ow=%v)", len(arcs), dstDir, cdMode, overwrite), false)
		return nil
	}
	appCfg := m.appCfg
	label := fmt.Sprintf("解凍 (%d件)", len(arcs))
	id := m.tasks.Submit("Unpack", label, arcs[0].path, dstDir, true,
		func(ctx context.Context, upd func(func(*TaskProgress)), askConflict func(ConflictPrompt) ConflictChoice) (string, any, error) {
			if upd != nil {
				upd(func(p *TaskProgress) { p.TotalFiles = len(arcs) })
			}
			var okN int
			var fails []string
			for _, a := range arcs {
				if ctx.Err() != nil {
					return "", nil, ctx.Err()
				}
				if _, err := unpackArchiveCD2(ctx, appCfg, a.path, dstDir, cdMode, overwrite, nil, askConflict); err != nil {
					fails = append(fails, fmt.Sprintf("%s: %v", a.name, err))
				} else {
					okN++
				}
				if upd != nil {
					upd(func(p *TaskProgress) { p.DoneFiles++ })
				}
			}
			summary := fmt.Sprintf("解凍完了: 成功 %d 件 / 失敗 %d 件 / 飛ばした %d 件 → %s", okN, len(fails), skipped, dstDir)
			if len(fails) > 0 {
				return summary, nil, fmt.Errorf("%s (%s)", summary, strings.Join(fails, "; "))
			}
			return summary, nil, nil
		})
	m.setStatus(fmt.Sprintf("バックグラウンド #%d: %s", id, label), false)
	return nil
}

func (m *model) collectTargetArchives() ([]item, string) {
	ap := m.activePane()
	raw := ap.targetItems()
	var arcs []item
	for _, it := range raw {
		if it.kind == itFile && isArchiveFile(it.name) {
			if it.remote() || it.inZip() {
				return nil, "リモートまたはアーカイブ内のファイルは直接対象にできない: " + it.name
			}
			arcs = append(arcs, it)
		}
	}
	if len(arcs) == 0 {
		return nil, "対応アーカイブファイルを選んでいない"
	}
	return arcs, ""
}

func (m *model) startTestArchive() tea.Cmd {
	arcs, reason := m.collectTargetArchives()
	if reason != "" {
		m.setStatus(reason, true)
		return nil
	}
	if m.cfg.DryRun {
		m.setStatus(fmt.Sprintf("[dry-run] アーカイブ整合性テスト (%d件)", len(arcs)), false)
		return nil
	}
	appCfg := m.appCfg
	id := m.tasks.Submit("TestArc", fmt.Sprintf("アーカイブ検査 (%d件)", len(arcs)), arcs[0].path, "", false,
		func(ctx context.Context, upd func(func(*TaskProgress)), _ func(ConflictPrompt) ConflictChoice) (string, any, error) {
			if upd != nil {
				upd(func(p *TaskProgress) { p.TotalFiles = len(arcs) })
			}
			res := archiveTestResult{}
			var firstErr error
			for _, a := range arcs {
				if ctx.Err() != nil {
					return "", res, ctx.Err()
				}
				res.Paths = append(res.Paths, a.path)
				err := testSingleArchiveFile(ctx, appCfg, a.path)
				if err != nil {
					res.Failed++
					res.Lines = append(res.Lines, fmt.Sprintf("[FAIL] %s: %v", a.name, err))
					if firstErr == nil {
						firstErr = err
					}
				} else {
					res.Passed++
					res.Lines = append(res.Lines, fmt.Sprintf("[OK] %s", a.name))
				}
				if upd != nil {
					upd(func(p *TaskProgress) { p.DoneFiles++ })
				}
			}
			summary := fmt.Sprintf("アーカイブ検査: OK %d件 / エラー %d件", res.Passed, res.Failed)
			if res.Failed > 0 {
				return summary, res, fmt.Errorf("%s (%v)", summary, firstErr)
			}
			return summary, res, nil
		})
	m.setStatus(fmt.Sprintf("バックグラウンド #%d: アーカイブ検査 (%d件)", id, len(arcs)), false)
	return nil
}

func (m *model) finishTestArchive(res archiveTestResult) {
	for _, ln := range res.Lines {
		m.addOpLog("TestArchive " + ln)
	}
}

func (m *model) startListArchive(param string) tea.Cmd {
	arcs, reason := m.collectTargetArchives()
	if reason != "" {
		m.setStatus(reason, true)
		return nil
	}
	for _, a := range arcs {
		if ok, r := canReadArchiveFormat(m.appCfg, a.name); !ok {
			m.setStatus(r, true)
			return nil
		}
	}
	mode := "log"
	outFile := ""
	p := strings.TrimSpace(param)
	switch {
	case strings.EqualFold(p, "CC"):
		mode = "cc"
	case strings.EqualFold(p, "LS"):
		mode = "ls"
	case p != "":
		mode = "file"
		exp := m.expandMacros(p)
		if filepath.IsAbs(exp) || isWinDriveColon(exp) {
			outFile = filepath.FromSlash(normLocal(exp))
		} else {
			base := m.activePane().Dir
			if m.activePane().Kind != ProvLocal {
				base = m.cfg.Root
			}
			outFile = filepath.Join(filepath.FromSlash(base), filepath.FromSlash(exp))
		}
	}
	if m.cfg.DryRun {
		m.setStatus(fmt.Sprintf("[dry-run] アーカイブ一覧 (%d件 mode=%s)", len(arcs), mode), false)
		return nil
	}
	appCfg := m.appCfg
	id := m.tasks.Submit("ListArc", fmt.Sprintf("アーカイブ一覧 (%d件)", len(arcs)), arcs[0].path, outFile, false,
		func(ctx context.Context, _ func(func(*TaskProgress)), _ func(ConflictPrompt) ConflictChoice) (string, any, error) {
			res, err := buildArchiveListReport(appCfg, arcs)
			if err != nil {
				return "", nil, err
			}
			res.Mode = mode
			res.OutFile = outFile
			return fmt.Sprintf("アーカイブ一覧取得完了 (%d件 / %dエントリ)", res.ArcCount, res.FileCount), res, nil
		})
	m.setStatus(fmt.Sprintf("バックグラウンド #%d: アーカイブ一覧取得 (%d件)", id, len(arcs)), false)
	return nil
}

func (m *model) finishListArchive(res archiveListResult) tea.Cmd {
	switch res.Mode {
	case "cc":
		if err := copyToClipboard(res.Report); err != nil {
			m.setStatus("クリップボードコピー失敗: "+err.Error(), true)
			return nil
		}
		m.setStatus(fmt.Sprintf("アーカイブ内容一覧をクリップボードにコピー (%d件 / %dエントリ)", res.ArcCount, res.FileCount), false)
		return nil
	case "file":
		if res.OutFile == "" {
			m.setStatus("保存先ファイル名が空です", true)
			return nil
		}
		if err := writeAtomicTextFile(res.OutFile, res.Report); err != nil {
			m.setStatus("アーカイブ一覧保存失敗: "+err.Error(), true)
			return nil
		}
		m.setStatus("アーカイブ内容一覧を保存した: "+filepath.ToSlash(res.OutFile), false)
		return m.reloadAll()
	case "ls":
		lines := strings.Split(strings.TrimRight(res.Report, "\n"), "\n")
		m.tv = textViewerState{
			Item:       item{name: "ListArchive 結果", machine: "local", kind: itFile},
			Lines:      lines,
			Enc:        "UTF-8",
			ShowLineNo: true,
			WordWrap:   true,
			MatchIdx:   -1,
		}
		m.setMode(ModeTextViewer)
		m.setStatus(fmt.Sprintf("アーカイブ内容一覧 (%d件 / %dエントリ)", res.ArcCount, res.FileCount), false)
		return nil
	default:
		for _, ln := range res.LogLines {
			m.addOpLog(ln)
		}
		m.setStatus(fmt.Sprintf("アーカイブ内容一覧をログ出力 (%d件 / %dエントリ)", res.ArcCount, res.FileCount), false)
		return nil
	}
}

func (m *model) startUpdateFromArc(searchMode bool, argDir string) tea.Cmd {
	ap := m.activePane()
	op := m.oppositePane()
	appCfg := m.appCfg
	if searchMode {
		targets := ap.targetItems()
		var localTargets []item
		for _, it := range targets {
			if !it.remote() && !it.inZip() && !it.workSep && it.kind != itUp {
				localTargets = append(localTargets, it)
			}
		}
		if len(localTargets) == 0 {
			m.setStatus("アーカイブから更新するローカル項目を選んでいない", true)
			return nil
		}
		var searchDirs []string
		if d := strings.TrimSpace(argDir); d != "" {
			_, dst, isLocal, err := parseDestPath(m.expandMacros(d), ap.Dir, m.knownMachines())
			if err != nil || !isLocal {
				m.setStatus("検索対象フォルダが無効です: "+d, true)
				return nil
			}
			searchDirs = append(searchDirs, dst)
		} else {
			if op.Kind == ProvLocal && op.Dir != "" {
				searchDirs = append(searchDirs, op.Dir)
			}
			if ap.Kind == ProvLocal && ap.Dir != "" {
				searchDirs = append(searchDirs, ap.Dir)
			}
		}
		baseDir := ap.Dir
		if !ap.Kind.IsDir() || baseDir == "" {
			baseDir = dirName(localTargets[0].path)
		}
		if m.cfg.DryRun {
			m.setStatus(fmt.Sprintf("[dry-run] UpdateFromArc_UN (%d件)", len(localTargets)), false)
			return nil
		}
		id := m.tasks.Submit("UpdateArc", fmt.Sprintf("最新アーカイブ更新 (%d件)", len(localTargets)), baseDir, "", true,
			func(ctx context.Context, upd func(func(*TaskProgress)), _ func(ConflictPrompt) ConflictChoice) (string, any, error) {
				updated, matched, err := updateFilesFromNewestArchive(ctx, appCfg, baseDir, localTargets, searchDirs, upd)
				if err != nil {
					return "", nil, err
				}
				if updated == 0 {
					return fmt.Sprintf("更新対象なし (照合アーカイブ: %s)", matched), nil, nil
				}
				return fmt.Sprintf("アーカイブから更新完了: %d件 (%s)", updated, matched), nil, nil
			})
		m.setStatus(fmt.Sprintf("バックグラウンド #%d: アーカイブ検索更新 (%d件)", id, len(localTargets)), false)
		return nil
	}

	it := ap.currentItem()
	if it == nil || it.kind != itFile || !isArchiveFile(it.name) {
		m.setStatus("更新元のアーカイブファイルを選んでいない", true)
		return nil
	}
	if it.remote() || it.inZip() {
		m.setStatus("ローカルにあるアーカイブファイルを直接選んでください", true)
		return nil
	}
	if ok, reason := canReadArchiveFormat(appCfg, it.name); !ok {
		m.setStatus(reason, true)
		return nil
	}
	baseDst := ""
	if d := strings.TrimSpace(argDir); d != "" {
		_, dst, isLocal, err := parseDestPath(m.expandMacros(d), ap.Dir, m.knownMachines())
		if err != nil || !isLocal {
			m.setStatus("更新先フォルダが無効です: "+d, true)
			return nil
		}
		baseDst = dst
	} else if op.Kind == ProvLocal && op.Dir != "" {
		baseDst = op.Dir
	} else if ap.Kind == ProvLocal && ap.Dir != "" {
		baseDst = ap.Dir
	} else {
		m.setStatus("更新先のローカルフォルダが見つからない", true)
		return nil
	}
	targetDir, err := resolveUpdateFromArcTargetDir(appCfg, it.path, baseDst)
	if err != nil {
		m.setStatus("更新元アーカイブ解析失敗: "+err.Error(), true)
		return nil
	}
	if m.cfg.DryRun {
		m.setStatus(fmt.Sprintf("[dry-run] UpdateFromArc %s → %s", it.name, targetDir), false)
		return nil
	}
	id := m.tasks.Submit("UpdateArc", "アーカイブ更新 "+it.name, it.path, targetDir, true,
		func(ctx context.Context, upd func(func(*TaskProgress)), _ func(ConflictPrompt) ConflictChoice) (string, any, error) {
			updated, skipped, uerr := updateFromArchive(ctx, appCfg, it.path, targetDir, upd)
			if uerr != nil {
				return "", nil, uerr
			}
			return fmt.Sprintf("アーカイブから更新: %d件更新 (対象外/同古 %d件) → %s", updated, skipped, targetDir), nil, nil
		})
	m.setStatus(fmt.Sprintf("バックグラウンド #%d: アーカイブ更新 %s → %s", id, it.name, targetDir), false)
	return nil
}

func (m *model) requestEmptyTrash() tea.Cmd {
	m.ov = overlayState{
		kind:       ovConfirm,
		title:      "ごみ箱を空にする確認 (復元不可!)",
		cnfPurpose: cnfEmptyTrash,
		cnfPrompt:  "OS のごみ箱内のすべての項目を完全に削除しますか？",
	}
	return nil
}

func (m *model) submitEmptyTrash() tea.Cmd {
	if m.cfg.DryRun {
		m.setStatus("[dry-run] ごみ箱を空にする", false)
		return nil
	}
	m.setStatus("ごみ箱を空にしています...", false)
	return func() tea.Msg {
		return emptyTrashDoneMsg{err: emptyTrash()}
	}
}

func (m *model) startCalcDirSize(allSubdirs bool) tea.Cmd {
	return m.startCalcDirSizeWithGraph(allSubdirs, false)
}

func (m *model) startCalcDirSizeWithGraph(allSubdirs, showGraph bool) tea.Cmd {
	ap := m.activePane()
	if ap.Kind == ProvZip {
		m.setStatus("ZIP アーカイブ内のフォルダ容量一括計算は未対応", true)
		return nil
	}
	if ap.Kind != ProvLocal {
		m.setStatus("フォルダ容量計算はローカルフォルダのみ対応", true)
		return nil
	}
	paneID := ap.ID
	if allSubdirs {
		var dirs []item
		for _, r := range ap.Rows {
			if !r.header && r.it.kind == itDir {
				dirs = append(dirs, r.it)
			}
		}
		if len(dirs) == 0 {
			return nil
		}
		m.setStatus(fmt.Sprintf("%d 個のフォルダ容量を計算中...", len(dirs)), false)
		return func() tea.Msg {
			res := map[string]int64{}
			for _, d := range dirs {
				b, _, err := calcDirSizeLocal(context.Background(), d.path)
				if err == nil {
					res[d.key()] = b
				}
			}
			return dirSizeMsg{paneID: paneID, allSubdirs: true, showGraph: showGraph, results: res}
		}
	}
	it := ap.currentItem()
	if it == nil || it.kind != itDir {
		m.setStatus("容量を測るフォルダを選んでいない", true)
		return nil
	}
	target := *it
	m.setStatus("フォルダ容量を計算中: "+target.name, false)
	return func() tea.Msg {
		b, files, err := calcDirSizeLocal(context.Background(), target.path)
		return dirSizeMsg{
			paneID:  paneID,
			results: map[string]int64{target.key(): b},
			total:   b,
			files:   files,
			err:     err,
		}
	}
}

func (m *model) runDiffDir(useHash bool) tea.Cmd {
	t := m.activeTab()
	lp := &t.Panes[0]
	rp := &t.Panes[1]
	markL, markR, summary := diffPanes(lp.Entries, rp.Entries, useHash)
	lp.clearMarks()
	rp.clearMarks()
	lp.Marked = markL
	rp.Marked = markR
	m.setStatus(summary, false)
	return nil
}

func (m *model) startFindFiles(query string) tea.Cmd {
	return m.startFindWithKind(query, findKindAll, false)
}

func (m *model) startFindWithKind(query string, defaultKind findKindFilter, noSubdirs bool) tea.Cmd {
	q := strings.TrimSpace(query)
	if q == "" {
		return nil
	}
	opts, err := parseFindQuery(q, defaultKind, m.appCfg.General.FindMaxResults, true, time.Now())
	if err != nil {
		m.setStatus("検索条件エラー: "+err.Error(), true)
		return nil
	}
	opts.NoSubdirs = noSubdirs
	return m.runFindWithOptions(opts)
}

func (m *model) startMaskFind(maskRaw string) tea.Cmd {
	s := strings.TrimSpace(maskRaw)
	if s == "" {
		return nil
	}
	opts := parseMaskFindOptions(s, m.appCfg.General.FindMaxResults)
	return m.runFindWithOptions(opts)
}

func (m *model) runFindWithOptions(opts findOptions) tea.Cmd {
	ap := m.activePane()
	searchRoot := ap.Dir
	if !ap.Kind.IsDir() {
		it := ap.currentItem()
		if it == nil || it.remote() || it.inZip() || it.path == "" {
			m.setStatus("再帰検索するフォルダが分からない (フォルダを開いてから行う)", true)
			return nil
		}
		searchRoot = dirName(it.path)
		if it.kind == itDir {
			searchRoot = it.path
		}
	}
	if ap.Kind == ProvZip {
		m.setStatus("再帰検索は ZIP 内には未対応です (通常フォルダで行ってください)", true)
		return nil
	}
	if ap.Kind == ProvRemote {
		m.setStatus("再帰検索は現在ローカルフォルダのみ対応", true)
		return nil
	}
	if ap.Kind.IsDir() {
		ap.Return = ap.returnState(ap.SelKey)
	}
	paneID := ap.ID
	q := opts.RawQuery
	m.setStatus("再帰検索中: "+q, false)
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		items, err := findItemsLocal(ctx, searchRoot, opts)
		return findDoneMsg{paneID: paneID, query: q, items: items, err: err}
	}
}

func (m *model) openDestTransferOverlay(isMove bool) tea.Cmd {
	ap := m.activePane()
	items := ap.targetItems()
	if len(items) == 0 {
		m.setStatus("対象のファイル/フォルダが選ばれていない", true)
		return nil
	}
	for _, it := range items {
		if it.inZip() && isMove {
			m.setStatus("ZIP アーカイブの中は読み取り専用のため移動できない", true)
			return nil
		}
	}
	if ap.Kind == ProvZip && isMove {
		m.setStatus("ZIP アーカイブの中は読み取り専用のため移動できない", true)
		return nil
	}
	title := "指定フォルダへコピー (CopyTo)"
	prompt := "コピー先: "
	purpose := inpCopyTo
	if isMove {
		title = "指定フォルダへ移動 (MoveTo)"
		prompt = "移動先: "
		purpose = inpMoveTo
	}
	initial := ""
	if op := m.oppositePane(); op.Kind.IsWritableDir() {
		initial = op.DisplayURI()
	} else if ap.Kind.IsWritableDir() {
		initial = ap.DisplayURI()
	}
	return m.openDestInputOverlay(title, prompt, initial, purpose, items)
}

func (m *model) knownMachines() []string {
	var out []string
	seen := map[string]bool{}
	add := func(mc string) {
		mc = strings.TrimSpace(mc)
		if mc == "" {
			return
		}
		k := strings.ToLower(mc)
		if seen[k] {
			return
		}
		seen[k] = true
		out = append(out, mc)
	}
	cached, _ := cachedRemoteMachineLabels()
	for _, mc := range cached {
		add(mc)
	}
	for _, t := range m.tabs {
		for i := range t.Panes {
			p := &t.Panes[i]
			if p.Kind == ProvRemote && p.Err == "" && !p.Loading && p.Machine != "" && !strings.EqualFold(p.Machine, "local") {
				add(p.Machine)
			}
		}
	}
	return out
}

func (m *model) knownMachinesForHint() []string {
	var out []string
	for _, mc := range m.knownMachines() {
		if !strings.EqualFold(mc, "local") {
			out = append(out, mc)
		}
	}
	return out
}

func (m *model) resolveKnownMachineCached(cand string) (string, bool) {
	cand = strings.TrimSpace(cand)
	if cand == "" || strings.EqualFold(cand, "local") {
		return "", false
	}
	for _, mc := range m.knownMachines() {
		if strings.EqualFold(mc, cand) && !strings.EqualFold(mc, "local") {
			return mc, true
		}
	}
	if canon, ok := resolveRemoteMachineFromCache(cand); ok {
		return canon, true
	}
	return "", false
}

func (m *model) resolveKnownMachineForRegDir(cand string) (canon string, avail []string, ok bool, err error) {
	if c, found := m.resolveKnownMachineCached(cand); found {
		return c, m.knownMachinesForHint(), true, nil
	}
	_, err = fetchMachineList(context.Background(), m.cfg)
	if err != nil {
		return "", m.knownMachinesForHint(), false, err
	}
	avail = m.knownMachinesForHint()
	if c, found := m.resolveKnownMachineCached(cand); found {
		return c, avail, true, nil
	}
	return "", avail, false, nil
}

func (m *model) executeDestTransfer(isMove bool, rawDst string, savedItems []item) tea.Cmd {
	ap := m.activePane()
	items := savedItems
	if len(items) == 0 {
		items = ap.targetItems()
	}
	if len(items) == 0 {
		m.setStatus("対象のファイル/フォルダが選ばれていない", true)
		return nil
	}
	machine, dstDir, isLocal, err := parseDestPath(rawDst, ap.Dir, m.knownMachines())
	if err != nil {
		m.setStatus(err.Error(), true)
		return nil
	}
	if ((ap.Kind == ProvLocal && isLocal) || (ap.Kind == ProvRemote && !isLocal)) &&
		strings.EqualFold(ap.Machine, machine) && sameKey(ap.Dir, dstDir) {
		if msg := sameDirTransferError(isMove, machine); msg != "" {
			m.setStatus(msg, true)
			return nil
		}
	}
	displayDst := dstDir
	if machine != "" && machine != "local" {
		displayDst = machine + ":" + dstDir
	}
	if isLocal {
		fi, statErr := os.Stat(filepath.FromSlash(dstDir))
		if os.IsNotExist(statErr) {
			purpose := cnfCreateAndCopy
			verb := "コピー"
			if isMove {
				purpose = cnfCreateAndMove
				verb = "移動"
			}
			m.ov = overlayState{
				kind:          ovConfirm,
				title:         "送り先フォルダ作成の確認",
				cnfPurpose:    purpose,
				cnfPrompt:     fmt.Sprintf("フォルダ %s が存在しません。作成して%sしますか？", dstDir, verb),
				cnfItems:      items,
				cnfDstMachine: machine,
				cnfDstDir:     dstDir,
				cnfDstLabel:   displayDst,
			}
			return nil
		}
		if statErr == nil && !fi.IsDir() {
			m.setStatus("送り先がフォルダではありません: "+dstDir, true)
			return nil
		}
	}
	return m.startCopyOrMoveTo(isMove, items, machine, dstDir, displayDst, false)
}

func (m *model) movePaneToRoot(p *PaneState) tea.Cmd {
	if p == nil {
		return nil
	}
	switch p.Kind {
	case ProvZip:
		baseArc, inner, ok := splitHostArchivePath(p.Dir)
		if ok && inner != "" {
			return m.openPaneLocation(p, ProvZip, "local", baseArc, "")
		}
		if !ok {
			baseArc = p.Dir
		}
		return m.openPaneLocation(p, ProvLocal, "local", localRootPath(baseArc), baseArc)
	case ProvRemote:
		return m.openPaneLocation(p, ProvRemote, p.Machine, "/", "")
	case ProvLocal:
		return m.openPaneLocation(p, ProvLocal, "local", localRootPath(p.Dir), "")
	}
	return nil
}

func (m *model) changePaneDirByPath(p *PaneState, raw string) tea.Cmd {
	if p == nil {
		return nil
	}
	expanded := m.expandMacros(raw)
	base := m.activePane().Dir
	if isArchiveContainerPath(normLocal(expanded)) {
		return m.openPaneLocation(p, ProvZip, "local", normLocal(expanded), "")
	}
	machine, dir, isLocal, err := parseDestPath(expanded, base, m.knownMachines())
	if err != nil {
		target := normLocal(expanded)
		return m.openPaneLocation(p, ProvLocal, "local", target, "")
	}
	if !isLocal {
		return m.openPaneLocation(p, ProvRemote, machine, dir, "")
	}
	return m.openPaneLocation(p, ProvLocal, "local", dir, "")
}

func (m *model) csrDirToOpp(focusOpp bool) tea.Cmd {
	ap := m.activePane()
	op := m.oppositePane()
	it := ap.currentItem()
	if it == nil {
		return nil
	}
	var cmd tea.Cmd
	switch {
	case it.kind == itUp:
		cmd = m.openPaneLocation(op, ap.Kind, ap.Machine, parentDirPath(ap.Dir, ap.Machine), "")
	case it.kind == itDir && !it.noEnter && it.path != "":
		kind := ProvLocal
		if it.remote() {
			kind = ProvRemote
		} else if it.inZip() || isArchiveContainerPath(it.path) {
			kind = ProvZip
		}
		cmd = m.openPaneLocation(op, kind, it.machine, it.path, "")
	case it.kind == itFile && isArchiveFile(it.name) && !it.remote():
		cmd = m.openPaneLocation(op, ProvZip, "local", it.path, "")
	case it.path != "":
		parent := dirName(it.path)
		if parent == "" {
			return nil
		}
		kind := ProvLocal
		if it.remote() {
			kind = ProvRemote
		} else if isArchiveContainerPath(parent) {
			kind = ProvZip
		}
		cmd = m.openPaneLocation(op, kind, it.machine, parent, it.key())
	}
	if focusOpp {
		m.activeTab().Active = 1 - m.activeTab().Active
	}
	return cmd
}

func (m *model) toParentOnSide(side int, openDriveIfRoot bool) tea.Cmd {
	t := m.activeTab()
	if side < 0 || side > 1 {
		side = 0
	}
	p := &t.Panes[side]
	if openDriveIfRoot && p.Kind == ProvLocal && !hasParentDir(p.Dir, p.Machine) {
		t.Active = side
		m.openDriveListOverlay()
		return nil
	}
	return m.goParent(p)
}

func (m *model) nextSameName(count int) tea.Cmd {
	if count <= 0 {
		count = 1
	}
	if m.mode == ModeImageViewer {
		n := len(m.iv.Items)
		cur := m.iv.current()
		if cur == nil || n < 2 {
			return nil
		}
		stem := fileStemFold(cur.name)
		moved := 0
		for c := 0; c < count; c++ {
			for step := 1; step < n; step++ {
				idx := (m.iv.Index + step) % n
				if fileStemFold(m.iv.Items[idx].name) == stem {
					m.iv.Index = idx
					moved++
					break
				}
			}
		}
		if moved == 0 {
			m.setStatus("同じ名前の他の項目がない: "+cur.name, false)
			return nil
		}
		if m.iv.ThumbMode {
			g := m.currentThumbLayout()
			m.iv.adjustThumbScroll(g.Cols, g.VisRows)
		}
		return m.ensurePreview()
	}
	p := m.activePane()
	cur := p.currentItem()
	if cur == nil || cur.kind == itUp || len(p.Rows) == 0 {
		return nil
	}
	stem := fileStemFold(cur.name)
	n := len(p.Rows)
	found := false
	for c := 0; c < count; c++ {
		for step := 1; step < n; step++ {
			idx := (p.Sel + step) % n
			r := p.Rows[idx]
			if !r.header && r.it.kind != itUp && fileStemFold(r.it.name) == stem {
				p.setSel(idx, m.listHeight())
				found = true
				break
			}
		}
	}
	if !found {
		m.setStatus("同じ名前の他の項目がない: "+cur.name, false)
		return nil
	}
	m.pv = 0
	return m.ensurePreview()
}

func (m *model) selSameExt() tea.Cmd {
	p := m.activePane()
	if m.mode == ModeImageViewer {
		cur := m.iv.current()
		if cur == nil {
			return nil
		}
		ext := strings.ToLower(filepath.Ext(cur.name))
		cnt := 0
		for _, it := range m.iv.Items {
			if strings.ToLower(filepath.Ext(it.name)) == ext {
				p.Marked[it.key()] = true
				cnt++
			}
		}
		m.setStatus(fmt.Sprintf("同じ拡張子 [%s] %d件を選択した", ext, cnt), false)
		return nil
	}
	cur := p.currentItem()
	if cur == nil || cur.kind == itUp {
		return nil
	}
	ext := strings.ToLower(filepath.Ext(cur.name))
	cnt := 0
	for _, r := range p.Rows {
		if r.header || r.it.kind != itFile {
			continue
		}
		if strings.ToLower(filepath.Ext(r.it.name)) == ext {
			p.Marked[r.it.key()] = true
			cnt++
		}
	}
	label := ext
	if label == "" {
		label = "(拡張子なし)"
	}
	m.setStatus(fmt.Sprintf("同じ拡張子 [%s] %d件を選択した", label, cnt), false)
	return nil
}

func (m *model) selSameName() tea.Cmd {
	p := m.activePane()
	if m.mode == ModeImageViewer {
		cur := m.iv.current()
		if cur == nil {
			return nil
		}
		stem := fileStemFold(cur.name)
		cnt := 0
		for _, it := range m.iv.Items {
			if fileStemFold(it.name) == stem {
				p.Marked[it.key()] = true
				cnt++
			}
		}
		m.setStatus(fmt.Sprintf("同じ名前 [%s] %d件を選択した", stem, cnt), false)
		return nil
	}
	cur := p.currentItem()
	if cur == nil || cur.kind == itUp {
		return nil
	}
	stem := fileStemFold(cur.name)
	cnt := 0
	for _, r := range p.Rows {
		if r.header || r.it.kind == itUp {
			continue
		}
		if fileStemFold(r.it.name) == stem {
			p.Marked[r.it.key()] = true
			cnt++
		}
	}
	m.setStatus(fmt.Sprintf("同じ名前 [%s] %d件を選択した", stem, cnt), false)
	return nil
}

func (m *model) selEmptyDir(noFiles bool) tea.Cmd {
	p := m.activePane()
	if p.Kind != ProvLocal {
		m.setStatus("空フォルダ選択はローカルフォルダのみ対応", true)
		return nil
	}
	cnt := 0
	for _, r := range p.Rows {
		if r.header || r.it.kind != itDir {
			continue
		}
		if isDirEmpty(r.it.path, noFiles) {
			p.Marked[r.it.key()] = true
			cnt++
		}
	}
	kindDesc := "空フォルダ"
	if noFiles {
		kindDesc = "ファイルなしフォルダ(_NF)"
	}
	m.setStatus(fmt.Sprintf("%s %d件を選択した", kindDesc, cnt), false)
	return nil
}

func (m *model) applyDateSelect(spec string, cpMode bool) {
	p := m.activePane()
	var refTime *time.Time
	if cpMode {
		if cur := p.currentItem(); cur != nil && cur.hasStat && !cur.mtime.IsZero() {
			t := cur.mtime
			refTime = &t
		}
		if strings.TrimSpace(spec) == "" {
			spec = "_CP"
		}
	}
	cond, err := parseDateCond(spec, refTime, time.Now())
	if err != nil {
		m.setStatus("日付条件エラー: "+err.Error(), true)
		return
	}
	cnt := 0
	for _, r := range p.Rows {
		if r.header || r.it.kind == itUp || !r.it.hasStat {
			continue
		}
		if cond.matches(r.it.mtime) {
			p.Marked[r.it.key()] = true
			cnt++
		}
	}
	m.setStatus(fmt.Sprintf("日付条件 [%s] で %d件選択した", cond.desc, cnt), false)
}

func (m *model) rangeSelect(target string, count int, hasCount bool) tea.Cmd {
	if m.mode == ModeTextViewer {
		bodyH := max(1, m.bodyH()-2)
		n := max(1, count)
		switch target {
		case "pgup":
			m.tv.pageMove(-n, bodyH, true)
		case "pgdn":
			m.tv.pageMove(n, bodyH, true)
		case "top":
			ln := 1
			if hasCount && count > 0 {
				ln = count
			}
			m.tv.jumpToLine(ln, bodyH, true)
		case "end":
			ln := max(1, len(m.tv.Lines))
			if hasCount && count > 0 {
				ln = count
			}
			m.tv.jumpToLine(ln, bodyH, true)
		}
		return nil
	}
	p := m.activePane()
	if len(p.Rows) == 0 {
		return nil
	}
	start := p.Sel
	if start < 0 {
		start = p.nearestItem(0)
	}
	end := start
	pageStep := max(m.listHeight()-2, 3) * max(1, count)
	switch target {
	case "pgdn":
		end = min(len(p.Rows)-1, start+pageStep)
	case "pgup":
		end = max(0, start-pageStep)
	case "top":
		if hasCount {
			end = min(max(0, count-1), len(p.Rows)-1)
		} else {
			end = 0
		}
	case "end":
		if hasCount {
			end = min(max(0, count-1), len(p.Rows)-1)
		} else {
			end = len(p.Rows) - 1
		}
	}
	lo, hi := min(start, end), max(start, end)
	for i := lo; i <= hi; i++ {
		r := p.Rows[i]
		if !r.header && r.it.kind != itUp {
			p.Marked[r.it.key()] = true
		}
	}
	ni := p.nearestItem(end)
	p.setSel(ni, m.listHeight())
	m.pv = 0
	return m.ensurePreview()
}

func (m *model) startGetHash(alg string) tea.Cmd {
	alg = normalizeHashAlg(alg)
	p := m.activePane()
	items := p.targetItems()
	var targets []item
	for _, it := range items {
		if it.kind == itFile {
			targets = append(targets, it)
		}
	}
	if len(targets) == 0 {
		m.setStatus("ハッシュを計算するファイルが選ばれていない", true)
		return nil
	}
	m.setStatus(fmt.Sprintf("%s ハッシュ計算中 (%d件)...", alg, len(targets)), false)
	return func() tea.Msg {
		var lines []string
		for _, it := range targets {
			sum, err := computeItemHash(alg, it)
			if err != nil {
				return hashDoneMsg{alg: alg, err: err}
			}
			if len(targets) == 1 {
				lines = append(lines, sum)
			} else {
				lines = append(lines, sum+"  "+it.name)
			}
		}
		clip := strings.Join(lines, "\n")
		if err := copyToClipboard(clip); err != nil {
			return hashDoneMsg{alg: alg, summary: fmt.Sprintf("%s: %s (クリップボード失敗: %v)", alg, clip, err), err: nil}
		}
		summary := fmt.Sprintf("%s (コピー済み): %s", alg, lines[0])
		if len(targets) > 1 {
			summary = fmt.Sprintf("%s %d件を計算してクリップボードへコピー", alg, len(targets))
		}
		return hashDoneMsg{alg: alg, summary: summary, clip: clip}
	}
}

func (m *model) startCopyFileInfo() tea.Cmd {
	var extra []string
	var targets []item
	switch m.mode {
	case ModeTextViewer:
		if m.tv.Item.path == "" {
			return nil
		}
		targets = []item{m.tv.Item}
		extra = append(extra, fmt.Sprintf("文字コード: %s / 行数: %d", m.tv.Enc, len(m.tv.Lines)))
	case ModeImageViewer:
		cur := m.iv.current()
		if cur == nil {
			return nil
		}
		targets = []item{*cur}
	default:
		targets = m.activePane().targetItems()
	}
	if len(targets) == 0 {
		return nil
	}
	var blocks []string
	for _, it := range targets {
		if it.kind == itUp {
			continue
		}
		pv := m.previews[it.key()]
		itemExtra := append([]string(nil), extra...)
		if pv != nil && pv.media != nil {
			itemExtra = append(itemExtra, formatVideoInfoLines(pv.media, m.appCfg.Preview.VideoFields)...)
		}
		blocks = append(blocks, formatItemInfo(it, pv, itemExtra...))
	}
	if len(blocks) == 0 {
		return nil
	}
	text := strings.Join(blocks, "\n---\n")
	m.addOpLog("CopyFileInfo: " + targets[0].name)
	return func() tea.Msg {
		return copyMsg{text: text, err: copyTextEverywhere(text)}
	}
}

func (m *model) startCopyFileName(nameOnly bool, spec string) tea.Cmd {
	var targets []item
	switch m.mode {
	case ModeTextViewer:
		if m.tv.Item.path == "" {
			return nil
		}
		targets = []item{m.tv.Item}
	case ModeImageViewer:
		if cur := m.iv.current(); cur != nil {
			targets = []item{*cur}
		}
	default:
		targets = m.activePane().targetItems()
	}
	var lines []string
	for _, it := range targets {
		if it.kind == itUp {
			continue
		}
		lines = append(lines, formatFileNameSpec(it, nameOnly, spec))
	}
	if len(lines) == 0 {
		return nil
	}
	text := strings.Join(lines, "\n")
	return func() tea.Msg {
		return copyMsg{text: text, err: copyTextEverywhere(text)}
	}
}

func (m *model) runExtTool(key string) tea.Cmd {
	var found *ExtToolEntry
	for i := range m.appCfg.ExtTools {
		t := &m.appCfg.ExtTools[i]
		if strings.EqualFold(t.Key, key) || strings.EqualFold(t.Alias, key) {
			found = t
			break
		}
	}
	if found == nil {
		m.setStatus("未定義の外部ツール: "+key, true)
		return nil
	}
	cmdStr := m.expandMacros(found.Cmd)
	var args []string
	for _, a := range found.Args {
		args = append(args, m.expandMacros(a))
	}
	if m.cfg.DryRun {
		m.setStatus(fmt.Sprintf("[dry-run] 外部ツール %s: %s %s", found.Label, cmdStr, strings.Join(args, " ")), false)
		return nil
	}
	label := found.Label
	dir := m.activePane().Dir
	appCfg := m.appCfg
	return func() tea.Msg {
		ctx, cancel := withCmdTimeout(context.Background(), appCfg)
		defer cancel()
		c := exec.CommandContext(ctx, cmdStr, args...)
		if isDir(dir) {
			c.Dir = filepath.FromSlash(dir)
		}
		out, err := managedCombinedOutput(c)
		return extToolDoneMsg{label: label, out: strings.TrimSpace(string(out)), err: err}
	}
}

// --- Command Execution Engine ---

func (m *model) executeCommandString(raw string, recordRepeat bool) tea.Cmd {
	trimmed := strings.TrimSpace(raw)
	if m.mode == ModeTextViewer && trimmed != "" {
		if n, err := strconv.Atoi(trimmed); err == nil && n > 0 {
			m.tv.jumpToLine(n, max(1, m.bodyH()-2), false)
			m.setStatus(fmt.Sprintf("L%d へ移動した", m.tv.CurLine+1), false)
			return nil
		}
	}
	if strings.HasPrefix(trimmed, ":!") || strings.HasPrefix(trimmed, "!") {
		cmdLine := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(trimmed, ":"), "!"))
		return m.openExeCommandLine(cmdLine)
	}
	if _, ok := extractCommandFileSpec(trimmed); ok || looksLikeExeScript(trimmed) {
		return tea.Batch(m.runExeCommands(raw, "", nil), m.drainEventCmds())
	}
	pipe, err := parseCmdPipeline(raw)
	if err != nil {
		m.setStatus("コマンド構文エラー: "+err.Error(), true)
		return nil
	}
	cmd := m.runPipeline(pipe, 1, false, "", !recordRepeat)
	if evCmd := m.drainEventCmds(); evCmd != nil {
		return tea.Batch(cmd, evCmd)
	}
	return cmd
}

func looksLikeExeScript(s string) bool {
	if s == "" {
		return false
	}
	if strings.Contains(s, "\n") {
		return true
	}
	low := strings.ToLower(strings.TrimSpace(s))
	if strings.HasPrefix(low, "execommands") {
		return true
	}
	head, _ := splitFirstToken(low)
	switch head {
	case "if", "repeat", "set", "echo", "input", "msgbox", "msgboxyn", "waitfortask":
		return true
	}
	stages := splitPipelineStages(s)
	if len(stages) > 1 {
		for _, st := range stages {
			h, _ := splitFirstToken(strings.ToLower(strings.TrimSpace(st)))
			switch h {
			case "if", "else", "endif", "repeat", "endrepeat", "goto", "break", "continue", "set", "echo", "input", "msgbox", "msgboxyn", "waitfortask":
				return true
			}
		}
	}
	return false
}

func (m *model) runPipeline(pipe CmdPipeline, count int, hasCount bool, fromKey string, fromRepeat bool) tea.Cmd {
	if len(pipe.Calls) == 0 {
		return nil
	}
	// Vim 繰り返し (.) の対象にすべき実用コマンドなら記録
	if !fromRepeat && len(pipe.Calls) > 0 {
		firstCmd, hasFirst := m.reg.Lookup(pipe.Calls[0].Name)
		recName := pipe.Calls[0].Name
		if hasFirst {
			recName = firstCmd.Name
		}
		switch recName {
		case "RepeatLastCmd", "RepeatLast", "InputCommands", "KeyList",
			"CursorUp", "CursorDown", "CursorTop", "CursorEnd", "PageUp", "PageDown",
			"ToLeft", "ToRight", "ToOpposite", "Exit", "Quit":
		default:
			m.lastRepeat = pipe
		}
	}

	var cmds []tea.Cmd
	for _, call := range pipe.Calls {
		c, ok := m.reg.Lookup(call.Name)
		if !ok {
			m.setStatus("未定義のコマンド: "+call.Name, true)
			break
		}
		// モード適合確認 (空なら全モード許可)
		if len(c.Modes) > 0 {
			modeOK := false
			for _, md := range c.Modes {
				if md == m.mode {
					modeOK = true
					break
				}
			}
			if !modeOK {
				m.setStatus(fmt.Sprintf("%s は現在のモード [%s] では使えない", c.Name, m.mode.Label()), true)
				break
			}
		}
		effCount := count
		if effCount <= 0 {
			effCount = 1
		}
		ctx := CmdContext{
			Params:   call.Params,
			Arg:      m.expandMacros(call.Arg),
			Count:    effCount,
			HasCount: hasCount,
			FromKey:  fromKey,
			Mode:     m.mode,
		}
		if cmd := c.Run(m, ctx); cmd != nil {
			cmds = append(cmds, cmd)
		}
		// Break / Esc 相当ならループ中断
		if m.statusErr {
			break
		}
	}
	if len(cmds) == 0 {
		return nil
	}
	return tea.Batch(cmds...)
}

// --- Bubble Tea Update & Key Dispatch ---

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
		if m.kit != nil && m.kit.out != nil {
			m.kit.out.resetUpload() // 大きさが変わると端末が画像を消すことがあるので、次に置くときに送り直す
		}
		if m.ov.kind != ovNone {
			m.activePane().fixOff(m.listHeight())
		} else {
			t := m.activeTab()
			t.Panes[0].fixOff(m.listHeight())
			t.Panes[1].fixOff(m.listHeight())
		}
		return m, m.ensureImage()

	case histMissingMsg:
		// 履歴の中のこの PC のパスが在るか調べた結果。開いている履歴の一覧に「無い」の印を付け直す
		for k, v := range msg.missing {
			m.histMissing[k] = v
		}
		switch m.ov.kind {
		case ovDirHist:
			sel := m.ov.sel
			m.refreshDirHistItems()
			m.ov.sel = min(sel, max(0, len(m.ov.items)-1))
		case ovItemHist:
			sel := m.ov.sel
			m.refreshOverlayItems()
			m.ov.sel = min(sel, max(0, len(m.ov.items)-1))
		}
		return m, nil
	case remoteArcMsg:
		return m, m.handleRemoteArcMsg(msg)
	case listMsg:
		matchedActive := false
		for ti := range m.tabs {
			t := &m.tabs[ti]
			for i := range t.Panes {
				p := &t.Panes[i]
				if p.ID != msg.paneID || p.Kind != msg.kind || p.Machine != msg.machine || !sameKey(p.Dir, msg.dir) {
					continue
				}
				p.Loading = false
				if msg.err != nil {
					if msg.kind == ProvRemote {
						reason := "リモート接続失敗 (" + formatRemoteURI(msg.machine, msg.dir) + "): " + msg.err.Error()
						if fb := p.PendingFallback; fb != nil {
							restorePaneFromFallback(p, fb)
							m.rebuildPaneRows(p, m.listHeight())
							m.setStatus(reason, true)
							if ti == m.tabIdx {
								matchedActive = true
							}
							continue
						}
						p.Err = msg.err.Error()
						p.Entries = nil
						m.setStatus(reason, true)
					} else {
						p.Err = msg.err.Error()
						p.Entries = nil
					}
				} else {
					p.PendingFallback = nil
					p.Err = ""
					p.Entries = msg.items
					p.GitRoot = msg.gitRoot
					p.GitBranch = msg.gitBranch
					p.GitSummary = msg.gitSummary
					p.GitFiles = msg.gitFiles
					if msg.freeLabel != "" {
						p.FreeLabel = msg.freeLabel
					}
					if msg.kind == ProvRemote {
						m.recordDirHistory(p)
					}
				}
				m.rebuildPaneRows(p, m.listHeight())
				if ti == m.tabIdx {
					matchedActive = true
					if m.mode == ModeImageViewer && p.ID == m.activePane().ID {
						m.syncImageViewerFromPane(p)
					}
				}
			}
		}
		if matchedActive {
			return m, m.ensurePreview()
		}
		return m, nil

	case findDoneMsg:
		t := m.activeTab()
		for i := range t.Panes {
			p := &t.Panes[i]
			if p.ID != msg.paneID {
				continue
			}
			p.Loading = false
			if msg.err != nil {
				m.setStatus("検索失敗: "+msg.err.Error(), true)
				return m, nil
			}
			p.Kind = ProvFind
			p.Dir = "@find:" + msg.query
			p.Entries = msg.items
			m.rebuildPaneRows(p, m.listHeight())
			m.setStatus(fmt.Sprintf("検索 [%s]: %d 件見つかった", msg.query, len(msg.items)), false)
			evCmd := m.fireEvent("OnFindOpend")
			return m, tea.Batch(m.ensurePreview(), evCmd, m.drainEventCmds())
		}
		return m, m.ensurePreview()

	case dirSizeMsg:
		if msg.err != nil {
			m.setStatus("容量計測失敗: "+msg.err.Error(), true)
			return m, nil
		}
		t := m.activeTab()
		var maxSz int64
		for _, sz := range msg.results {
			if sz > maxSz {
				maxSz = sz
			}
		}
		for i := range t.Panes {
			p := &t.Panes[i]
			if p.ID != msg.paneID {
				continue
			}
			for j := range p.Entries {
				if sz, ok := msg.results[p.Entries[j].key()]; ok {
					p.Entries[j].size = sz
					p.Entries[j].hasStat = true
				}
			}
			p.ShowSizeGraph = msg.showGraph
			p.MaxDirSize = maxSz
			m.rebuildPaneRows(p, m.listHeight())
		}
		if msg.allSubdirs {
			if msg.showGraph {
				m.setStatus(fmt.Sprintf("%d 個のフォルダ容量を計測・グラフ表示した", len(msg.results)), false)
			} else {
				m.setStatus(fmt.Sprintf("%d 個のフォルダ容量を計測した", len(msg.results)), false)
			}
		} else {
			m.setStatus(fmt.Sprintf("容量: %s (%d ファイル)", humanSize(msg.total), msg.files), false)
		}
		return m, nil

	case previewDebounceMsg:
		return m, m.onPreviewDebounce(msg)

	case previewMsg:
		return m, m.onPreviewLoaded(msg)

	case videoTileMsg:
		if m.vidTileLoading != nil {
			delete(m.vidTileLoading, msg.key+"|"+msg.gridKey)
		}
		if msg.err != "" || msg.img == nil {
			return m, nil
		}
		if pv := m.previews[msg.key]; pv != nil {
			if pv.vidTiles == nil {
				pv.vidTiles = make(map[string]*imgSrc)
			}
			pv.vidTiles[msg.gridKey] = msg.img
		}
		cur := m.current()
		if m.mode == ModeImageViewer {
			cur = m.iv.current()
		}
		if cur != nil && cur.key() == msg.key {
			return m, m.ensureImage()
		}
		return m, nil

	case videoPlayDoneMsg:
		if m.kit != nil && m.kit.out != nil {
			m.kit.out.clear()
		}
		if msg.err != nil {
			m.setStatus(fmt.Sprintf("動画再生終了 (%s / %s): %v", msg.name, msg.vo, msg.err), true)
		} else {
			m.setStatus(fmt.Sprintf("動画再生終了 (%s / %s)", msg.name, msg.vo), false)
		}
		return m, tea.Batch(tea.ClearScreen, m.ensurePreview())

	case playVideoWindowMsg:
		if msg.err != nil {
			m.setStatus(msg.err.Error(), true)
			return m, nil
		}
		m.setStatus("mpv で別窓再生中: "+msg.name, false)
		return m, nil

	case imageMetaMsg:
		m.onImageMeta(msg)
		return m, nil

	case imgMsg:
		m.finishImage(msg)
		if msg.skip {
			return m, nil
		}
		return m, m.prefetchViewer()

	case thumbImgMsg:
		m.finishThumbImage(msg)
		return m, m.ensureThumbnails()

	case openMsg:
		if msg.err != nil {
			m.setStatus("開けない: "+msg.err.Error(), true)
			return m, nil
		}
		if msg.how != "" {
			m.setStatus(msg.how, false)
			return m, nil
		}
		m.addOpLog("Open: " + msg.local)
		if msg.app != "" {
			m.setStatus(fmt.Sprintf("開いた (%s): %s", msg.app, msg.local), false)
		} else {
			m.setStatus("開いた: "+msg.local, false)
		}
		return m, nil

	case editorDoneMsg:
		if msg.err != nil {
			m.setStatus("エディタ終了エラー ("+msg.cmdStr+"): "+msg.err.Error(), true)
		} else {
			m.addOpLog("Edit: " + msg.item.path)
			m.setStatus("編集を終了して再読込した: "+msg.item.name, false)
		}
		delete(m.previews, msg.item.key())
		if m.mode == ModeTextViewer && sameKey(m.tv.Item.key(), msg.item.key()) {
			m.reloadTextViewer()
		}
		var cmds []tea.Cmd
		if m.pendingIniReload {
			m.pendingIniReload = false
			if rCmd := m.reloadAppConfig(); rCmd != nil {
				cmds = append(cmds, rCmd)
			}
		}
		t := m.activeTab()
		for i := range t.Panes {
			p := &t.Panes[i]
			if p.Kind == ProvLocal {
				cmds = append(cmds, m.loadPaneDir(p, ""))
			}
		}
		cmds = append(cmds, m.ensurePreview(), m.ensureImage())
		return m, tea.Batch(cmds...)

	case shellCmdDoneMsg:
		if msg.out != "" {
			m.scriptBuffer = strings.Split(strings.ReplaceAll(msg.out, "\r\n", "\n"), "\n")
			m.scriptBufIdx = 0
		}
		if msg.err != nil {
			errMsg := msg.err.Error()
			if msg.out != "" {
				errMsg += " (" + firstLine(msg.out) + ")"
			}
			m.addOpLog("! error: " + errMsg)
			m.setStatus("コマンド失敗: "+errMsg, true)
			return m, nil
		}
		if msg.out != "" {
			m.addOpLog("! out: " + firstLine(msg.out))
			m.setStatus("! "+msg.cmdLine+": "+firstLine(msg.out), false)
		} else {
			m.setStatus("実行完了: "+msg.cmdLine, false)
		}
		return m, m.reloadVisibleLocalPanes()

	case copyMsg:
		if msg.err != nil {
			m.setStatus("コピー失敗: "+msg.err.Error(), true)
			return m, nil
		}
		m.setStatus("クリップボードへコピー: "+strings.ReplaceAll(msg.text, "\n", ", "), false)
		return m, nil

	case watchTailTickMsg:
		if m.mode == ModeTextViewer && m.tv.WatchTail && msg.gen == m.tv.WatchGen {
			if n, err := m.tv.pollWatchTailAppend(max(1, m.bodyH()-2)); err == nil && n > 0 {
				m.setStatus(fmt.Sprintf("Tail 監視: +%d行追記", n), false)
			}
			return m, scheduleWatchTailTick(m.tv.WatchGen)
		}
		return m, nil

	case emptyTrashDoneMsg:
		if msg.err != nil {
			m.setStatus("ごみ箱を空にできない: "+msg.err.Error(), true)
			return m, nil
		}
		m.addOpLog("EmptyTrash")
		m.setStatus("ごみ箱を空にした", false)
		return m, nil

	case renameEditorDoneMsg:
		return m, m.finishRenameFromEditor(msg)

	case hashDoneMsg:
		if msg.err != nil {
			m.setStatus("ハッシュ取得エラー: "+msg.err.Error(), true)
			return m, nil
		}
		m.addOpLog(msg.summary)
		m.setStatus(msg.summary, false)
		return m, nil

	case dragOutDoneMsg:
		return m, m.handleDragOutDone(msg)

	case dragOutMovedMsg:
		return m, m.handleDragOutMoved(msg)

	case shellContextMenuMsg:
		if msg.err != nil {
			m.setStatus("OS メニュー失敗: "+msg.err.Error(), true)
			return m, nil
		}
		if msg.outcome.Handled {
			if msg.outcome.Status != "" {
				m.setStatus(msg.outcome.Status, false)
			}
			ap := m.activePane()
			if ap.Kind == ProvLocal {
				return m, m.loadPaneDir(ap, "")
			}
			return m, nil
		}
		m.openOSShellMenuOverlay(msg.outcome)
		return m, nil

	case osShellActionDoneMsg:
		if msg.err != nil {
			m.setStatus("OS 操作失敗: "+msg.err.Error(), true)
			return m, nil
		}
		if msg.label != "" {
			m.setStatus(msg.label, false)
		}
		if msg.info != "" {
			m.addOpLog(msg.info)
		}
		if msg.rel {
			ap := m.activePane()
			if ap.Kind == ProvLocal {
				return m, m.loadPaneDir(ap, "")
			}
		}
		return m, nil

	case extToolDoneMsg:
		if msg.err != nil {
			m.setStatus(fmt.Sprintf("ツール [%s] 失敗: %v (%s)", msg.label, msg.err, msg.out), true)
			return m, nil
		}
		m.addOpLog(fmt.Sprintf("Tool [%s]: %s", msg.label, msg.out))
		if msg.out != "" {
			m.setStatus(fmt.Sprintf("[%s] %s", msg.label, firstLine(msg.out)), false)
		} else {
			m.setStatus(fmt.Sprintf("[%s] 完了", msg.label), false)
		}
		return m, m.loadPaneDir(m.activePane(), "")

	case taskProgressMsg:
		return m, m.tasks.waitEventCmd()

	case taskConflictMsg:
		pr := ConflictPrompt(msg)
		m.ov = overlayState{
			kind:     ovConflict,
			title:    "同名ファイルの衝突",
			conflict: &pr,
		}
		return m, m.tasks.waitEventCmd()

	case taskFinishedMsg:
		if msg.OpLog != "" {
			m.addOpLog(msg.OpLog)
		}
		if msg.Err != "" {
			m.setStatus("作業エラー: "+msg.Err, true)
		} else if msg.OpLog != "" {
			m.setStatus(msg.OpLog, false)
		}
		var cmds []tea.Cmd
		cmds = append(cmds, m.tasks.waitEventCmd())
		if res, ok := msg.Payload.(listDurationResult); ok {
			if dCmd := m.finishListDuration(res); dCmd != nil {
				cmds = append(cmds, dCmd)
			}
		}
		if res, ok := msg.Payload.(archiveTestResult); ok {
			m.finishTestArchive(res)
		}
		if res, ok := msg.Payload.(archiveListResult); ok {
			if lCmd := m.finishListArchive(res); lCmd != nil {
				cmds = append(cmds, lCmd)
			}
		}
		if res, ok := msg.Payload.(grepResult); ok {
			if gCmd := m.finishGrepResult(res); gCmd != nil {
				cmds = append(cmds, gCmd)
			}
		}
		if res, ok := msg.Payload.(findDuplResult); ok {
			if dCmd := m.finishFindDuplResult(res); dCmd != nil {
				cmds = append(cmds, dCmd)
			}
		}
		if res, ok := msg.Payload.(countLinesResult); ok {
			if cCmd := m.finishCountLinesResult(res); cCmd != nil {
				cmds = append(cmds, cCmd)
			}
		}
		if res, ok := msg.Payload.(transferHookResult); ok && res.IsMove {
			moved := res.Moved
			if len(moved) == 0 && len(res.Items) > 0 {
				moved = make([]movedTransferItem, 0, len(res.Items))
				for _, it := range res.Items {
					moved = append(moved, movedTransferItem{
						Item:    it,
						DstPath: path.Join(res.DstDir, transferDestName(it)),
					})
				}
			}
			movedItems := make([]item, 0, len(moved))
			for _, mv := range moved {
				it := mv.Item
				movedItems = append(movedItems, it)
				srcMach := it.machine
				if srcMach == "" {
					srcMach = "local"
				}
				dstMach := res.DstMachine
				if dstMach == "" {
					dstMach = "local"
				}
				newPath := mv.DstPath
				if newPath == "" {
					newPath = path.Join(res.DstDir, transferDestName(it))
				}
				isD := it.kind == itDir
				if srcMach == dstMach {
					m.updateTaggedPath(srcMach, it.path, newPath, isD)
					m.updateBookmarkPath(srcMach, it.path, newPath, isD)
					m.updateWorkListPath(srcMach, it.path, newPath, isD)
				} else {
					m.removeTaggedAndBookmarkedPaths([]item{it})
				}
			}
			m.pruneVirtualPaneItems(movedItems)
			m.refreshTagAndWorkPanes()
		}
		if res, ok := msg.Payload.(deleteHookResult); ok {
			m.removeTaggedAndBookmarkedPaths(res.Items)
			m.pruneWorkListInvalid()
			m.pruneVirtualPaneItems(res.Items)
			m.refreshTagAndWorkPanes()
		}
		if msg.Reload {
			t := m.activeTab()
			for i := range t.Panes {
				if t.Panes[i].Kind.IsDir() {
					cmds = append(cmds, m.loadPaneDir(&t.Panes[i], ""))
				}
			}
		}
		if m.script != nil && m.script.WaitTasks && activeTaskCount(m.tasks) == 0 {
			m.script.WaitTasks = false
			if sCmd := m.stepExeScript(); sCmd != nil {
				cmds = append(cmds, sCmd)
			}
		}
		return m, tea.Batch(cmds...)

	case tea.KeyMsg:
		cmd := m.handleKey(msg)
		return m, tea.Batch(cmd, m.ensurePreview(), m.drainEventCmds())

	case tea.MouseMsg:
		// GUI 版の窓のマウス (mouse.go)
		cmd := m.handleMouse(msg)
		return m, tea.Batch(cmd, m.ensurePreview(), m.drainEventCmds())

	case guiKeyMsg:
		// GUI 版の窓から届いた、KeyMsg で表せないキー (Ctrl+Enter など。gui_keys.go)
		guiKeyCanon = msg.canon
		cmd := m.handleKey(tea.KeyMsg{Type: keyTypeGUI})
		return m, tea.Batch(cmd, m.ensurePreview(), m.drainEventCmds())

	case previewSettleMsg:
		return m, m.onPreviewSettle(msg)

	case guiCellMsg:
		// GUI 版の窓のセルの画素数が変わった (フォント・画面の拡大率)。画像を作り直す
		if m.kit != nil && msg.w > 0 && msg.h > 0 && (m.kit.cw != msg.w || m.kit.ch != msg.h) {
			m.kit.cw, m.kit.ch = msg.w, msg.h // 画像のキーに画素数が入るので、作り直しになる
			if m.kit.out != nil {
				m.kit.out.resetUpload()
			}
			return m, m.ensureImage()
		}
		return m, nil
	}
	return m, m.ensurePreview()
}

func firstLine(s string) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\r", ""))
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > 100 {
		return s[:97] + "..."
	}
	return s
}

// ctrlCBound は Ctrl+C をキーの割り当て (ファイラーの CopyToClip など) として扱うか。
// オーバーレイ・インクリメンタルサーチ・入力待ちの間と、そのモードに Ctrl+C の割り当てが無いときは、終了する
// (設定で "Ctrl+C" = "-" にすると、ファイラーでも終了に戻る)
func (m *model) ctrlCBound() bool {
	if m.ov.kind != ovNone || m.mode == ModeIncSearch || m.pendingMarkSet || m.pendingMarkJump || m.pendingPrefix != "" {
		return false
	}
	if m.appCfg == nil || m.appCfg.Keys == nil {
		return false
	}
	hasSel := m.mode == ModeFiler && m.activePane().hasSelection()
	_, ok := m.appCfg.Keys.Lookup(m.mode, "ctrl+c", hasSel)
	return ok
}

func (m *model) handleKey(k tea.KeyMsg) tea.Cmd {
	key := keyMsgToCanon(k)
	if key == "ctrl+c" && !m.ctrlCBound() {
		return m.quitApp()
	}

	// 0. 文字の入力欄への貼り付け (どの欄も同じ。input_paste.go)
	if m.activeTextInput() != nil {
		if isPasteKey(key) {
			return m.pasteIntoTextInput()
		}
		if k.Paste && k.Type == tea.KeyRunes {
			line, multi := pasteLine(string(k.Runes))
			if line == "" {
				if multi {
					m.setStatus("貼り付ける文字がありません (空の行だけ)", true)
				}
				return nil
			}
			if multi {
				defer m.setStatus("複数行のため 1 行目だけ貼り付けた", false)
			}
			k.Runes = []rune(line)
		}
	}

	// 1. オーバーレイが開いているとき
	if m.ov.kind != ovNone {
		cmd := m.handleOverlayKey(k)
		if m.ov.kind == ovNone {
			return tea.Batch(cmd, m.ensurePreview())
		}
		return cmd
	}

	// 1b. パス欄の編集中 (InputDir。path_edit.go)
	if m.pathEdit.on {
		if m.mode != ModeFiler {
			m.cancelPathEdit("")
		} else {
			return m.handlePathEditKey(k, key)
		}
	}

	// 2. インクリメンタルサーチ入力中 (ModeIncSearch)
	if m.mode == ModeIncSearch {
		return m.handleIncSearchKey(k, key)
	}

	// 3. マーク入力待ち (Shift+M -> [a-z] / ' -> [a-z])
	if m.pendingMarkSet {
		m.pendingMarkSet = false
		if key == "esc" {
			m.setStatus("マーク登録を取り消した", false)
			return nil
		}
		if r, ok := singleAlphaNumRune(key); ok {
			m.setVimMark(r)
			return nil
		}
		m.setStatus("マークは英数字 1 文字で指定してください", true)
		return nil
	}
	if m.pendingMarkJump {
		m.pendingMarkJump = false
		if key == "esc" {
			m.setStatus("マーク移動を取り消した", false)
			return nil
		}
		if key == "'" {
			m.openMarkListOverlay()
			return nil
		}
		if r, ok := singleAlphaNumRune(key); ok {
			return m.jumpVimMark(r)
		}
		m.setStatus("マークは英数字 1 文字で指定してください", true)
		return nil
	}

	// 4. 2 ストロークプレフィックス入力待ち
	if m.pendingPrefix != "" {
		pref := m.pendingPrefix
		m.pendingPrefix = ""
		if key == "esc" {
			m.countBuf = ""
			m.setStatus("取消", false)
			return nil
		}
		if kb, ok := m.appCfg.Keys.LookupSecond(m.mode, pref, key); ok {
			cnt, hasCount := m.consumeCount()
			return m.runPipeline(kb.Pipeline, cnt, hasCount, pref+"~"+key, false)
		}
		m.countBuf = ""
		m.setStatus(fmt.Sprintf("未定義の 2 ストローク: %s ~ %s", displayKey(pref), displayKey(key)), true)
		return nil
	}

	// 5. Esc の扱い (数値前置・Visual 選択・パス/表示状態の解除)
	if key == "esc" {
		if m.countBuf != "" {
			m.countBuf = ""
			m.setStatus("", false)
			return nil
		}
		if m.mode == ModeTextViewer && m.tv.hasSelection() {
			m.tv.clearSelection()
			m.setStatus("テキスト選択を解除した", false)
			return nil
		}
		if m.mode == ModeFiler && m.activePane().VisualOn {
			p := m.activePane()
			p.VisualOn = false
			p.VisualBaseMarked = nil
			m.setStatus("ビジュアル選択を確定した", false)
			return nil
		}
	}

	if m.mode == ModeTextViewer && m.tv.StructTree != nil && !m.tv.StructTree.RawMode && !m.tv.HexMode && key == "enter" {
		if m.handleStructTreeAction("toggle") {
			return nil
		}
	}

	// 6. Vim 数値プレフィックス ('1'..'9'、または既に蓄積中は '0'..'9')
	//    ※そのモードのキーマップにその数字キーが直接割り当てられていない場合のみ前置数として使う
	hasSel := m.mode == ModeFiler && m.activePane().hasSelection()
	if len(key) == 1 && key[0] >= '0' && key[0] <= '9' {
		if m.countBuf != "" {
			if len(m.countBuf) < 4 {
				m.countBuf += key
			}
			m.setStatus(fmt.Sprintf("前置回数: %s", m.countBuf), false)
			return nil
		}
		_, bound := m.appCfg.Keys.Lookup(m.mode, key, hasSel)
		if !bound && key[0] != '0' {
			if len(m.countBuf) < 4 {
				m.countBuf += key
			}
			m.setStatus(fmt.Sprintf("前置回数: %s", m.countBuf), false)
			return nil
		}
	}

	// 7. 2 ストロークプレフィックスの開始判定
	//    ※そのモードの通常単キー割り当てが存在しない場合、または単キーではなく prefix 専用登録のとき
	if m.appCfg.Keys.HasPrefix(m.mode, key) {
		m.pendingPrefix = key
		return nil
	}

	// 8. 通常のキーマップ検索 → コマンドパイプライン実行
	if kb, ok := m.appCfg.Keys.Lookup(m.mode, key, hasSel); ok {
		cnt, hasCount := m.consumeCount()
		return m.runPipeline(kb.Pipeline, cnt, hasCount, key, false)
	}

	m.countBuf = ""
	if m.mode == ModeFiler && key != "esc" {
		m.setStatus(fmt.Sprintf("[%s] に未割り当てのキー: %s (? でヘルプ / : でコマンド)", m.mode.Label(), displayKey(key)), false)
	}
	return nil
}

func (m *model) handleIncSearchKey(k tea.KeyMsg, key string) tea.Cmd {
	switch key {
	case "esc":
		p := m.activePane()
		wasMask := m.incFilterMask
		m.incFilterMask = false
		m.incQuery = ""
		m.setMode(ModeFiler)
		if wasMask {
			m.rebuildPaneRows(p, m.listHeight())
		}
		if m.incStartKey != "" {
			for i, r := range p.Rows {
				if !r.header && r.it.key() == m.incStartKey {
					p.setSel(i, m.listHeight())
					break
				}
			}
		}
		m.setStatus("検索を閉じた", false)
		return m.ensurePreview()
	case "enter":
		p := m.activePane()
		m.incFilterMask = false
		m.incQuery = ""
		m.setMode(ModeFiler)
		m.rebuildPaneRows(p, m.listHeight())
		m.setStatus("", false)
		return m.ensurePreview()
	case "up", "ctrl+p", "ctrl+k":
		m.jumpIncMatch(-1)
		return m.ensurePreview()
	case "down", "ctrl+n", "ctrl+j":
		m.jumpIncMatch(1)
		return m.ensurePreview()
	}

	// カスタムバインド (Ctrl+M で Migemo 切替など) を先に評価
	if kb, ok := m.appCfg.Keys.Lookup(ModeIncSearch, key, false); ok {
		return m.runPipeline(kb.Pipeline, 1, false, key, false)
	}

	var cmd tea.Cmd
	m.incInput, cmd = m.incInput.Update(k)
	m.incQuery = m.incInput.Value()
	if m.incFilterMask {
		m.rebuildPaneRows(m.activePane(), m.listHeight())
	} else {
		m.jumpIncMatch(0)
	}
	return tea.Batch(cmd, m.ensurePreview())
}

func (m *model) consumeCount() (int, bool) {
	if m.countBuf == "" {
		return 1, false
	}
	n, err := strconv.Atoi(m.countBuf)
	m.countBuf = ""
	if err != nil || n <= 0 {
		return 1, false
	}
	return n, true
}

func singleAlphaNumRune(key string) (rune, bool) {
	s := strings.TrimPrefix(key, "shift+")
	if len(s) != 1 {
		return 0, false
	}
	c := s[0]
	if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') {
		if strings.HasPrefix(key, "shift+") && c >= 'a' && c <= 'z' {
			return rune(c - 'a' + 'A'), true
		}
		return rune(c), true
	}
	return 0, false
}

// --- Compatibility / Test Helpers ---

func headerRow(text string) row { return row{header: true, text: text} }

func sameKey(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func under(p, dir string) bool {
	if dir == "" {
		return false
	}
	d := strings.TrimRight(dir, "/")
	if d == "" && strings.HasPrefix(dir, "/") {
		return strings.HasPrefix(p, "/")
	}
	pp := strings.TrimRight(p, "/")
	if pp == "" && strings.HasPrefix(p, "/") {
		pp = "/"
	}
	if sameKey(pp, d) {
		return true
	}
	prefix := d + "/"
	if len(pp) <= len(prefix) {
		return false
	}
	return sameKey(pp[:len(prefix)], prefix)
}

func sameMachine(a, b string) bool {
	if a == "" {
		a = "local"
	}
	if b == "" {
		b = "local"
	}
	return strings.EqualFold(a, b)
}

func (m *model) goUp() tea.Cmd {
	return m.goParent(m.activePane())
}

func (m *model) activate(it item) tea.Cmd {
	return m.openStandard(it)
}
