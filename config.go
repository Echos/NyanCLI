package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

// RegDirEntry は登録ディレクトリ (G キー / [[reg_dirs]])。
type RegDirEntry struct {
	Key    string
	Label  string
	Path   string
	Source string // "local" | "config" | "cli" | "builtin"
}

// ExtToolEntry は外部ツール ([[ext_tools]])。
type ExtToolEntry struct {
	Key   string
	Alias string
	Label string
	Cmd   string
	Args  []string
}

// PathMaskEntry はパスマスクプリセット ([[path_masks]])。
type PathMaskEntry struct {
	Key   string
	Label string
	Mask  string
}

// ContextMenuItemConfig は Shift+X コンテキストメニューの追加項目 ([[context_menu.items]])。
type ContextMenuItemConfig struct {
	Label string
	Cmd   string
	When  string // all | file | dir | image | text | zip | in_zip | local | remote
}

// ContextMenuConfig は Shift+X コンテキストメニューのカスタマイズ設定 ([context_menu])。
type ContextMenuConfig struct {
	Disable []string
	Items   []ContextMenuItemConfig
}

// AppConfig は TOML 設定ファイルから読み込むカスタマイズ可能な設定一式。
// EventsConfig は NyanFi 互換のイベント連動コマンド設定 ([events])。
type EventsConfig struct {
	OnAppStart  string
	OnAppClose  string
	OnCurChange string
	OnTabChange string
	OnFindOpend string
	OnTvOpened  string
	OnTvClosed  string
	OnIvOpened  string
	OnIvClosed  string
	OnArcOpend  string
}

type AppConfig struct {
	General        GeneralConfig
	Layout         LayoutConfig
	Preview        PreviewConfig
	Viewer         ViewerConfig
	External       ExternalConfig
	ContextMenu    ContextMenuConfig
	Events         EventsConfig
	GUI            GUIConfig    // GUI 版 (nyancli-gui.exe) の窓 ([gui])
	RDP            RDPConfig    // リモート デスクトップ (RDP) で使うときの軽い設定 ([rdp])
	Colors         ColorsConfig // 一覧の行の背景色 ([colors]。row_colors.go)
	ColorOverrides map[string]string
	RegDirs        []RegDirEntry
	Machines       []machineInfo // リモート (ssh) の接続先 ([[machines]]。machines.go)
	ExtTools       []ExtToolEntry
	Masks          []PathMaskEntry
	Keys           *KeyMap
	Sources        map[string]string // "table.key" -> "default" | "config" | "local" | "cli"
	Loaded         []string          // 読み込んだ設定ファイルのパス
}

// RDPConfig はリモート デスクトップ (RDP) で使うときに、画面の書き直しを減らす設定 ([rdp])。
// RDP では書き直した画素がすべて手元の端末へ送られるため、1 回の移動で変わる範囲を小さくする (TUI・GUI 共通)
type RDPConfig struct {
	Mode         string // "auto": RDP のとき (Windows の SESSIONNAME が RDP-) だけ軽くする / "on": いつも / "off": しない
	DebounceMs   int    // 軽くするときの、カーソルが止まるまでプレビューを替えずに待つ時間 (ミリ秒。[preview] debounce_ms の代わり)
	ImagePreview bool   // 軽くするときも画像・動画のコマをプレビューに出すか (既定 false。Alt+Shift+I でその場で切り替え)
	PageScroll   bool   // 軽くするときは、一覧の端で 1 行ずつではなく半ページずつ送る (送る回数が減る)
}

// GUIConfig は GUI 版 (nyancli-gui.exe) の窓の設定 ([gui])。TUI では使わない
type GUIConfig struct {
	FontFamily string // 窓のフォント (CSS の font-family の形。空なら UDEV Gothic 35NF などの組み込みの並び)
	FontSize   int    // 窓のフォントの大きさ (CSS の画素、8..48)
}

// ViewerConfig はテキスト・構造ビューア関連の設定 ([viewer])。
type ViewerConfig struct {
	OpenJsonXml     string // "text" | "tree"
	DefaultTabWidth int    // 既定タブ幅 (例: 4)
}

type GeneralConfig struct {
	ConfirmCopy       bool
	ConfirmMove       bool
	ConfirmUnpack     bool
	ConfirmDelete     bool
	ConfirmCompDelete bool
	ConfirmExit       bool
	UseTrash          bool
	LoopCursor        bool
	ShowInactiveCsr   bool
	ShowHidden        bool
	ShowSystem        bool
	CreateDirEnter    bool
	CreateDirCnvChar  bool
	AutoRenameFmt     string
	RestoreViewLine   bool
	CloudPreviewKB    int  // オンラインのみのファイル (Box Drive など) を確認なしにプレビューする大きさの上限 (KB。0 なら常に確認。cloud.go)
	FolderCommands    bool // フォルダ別の設定 (.nyancli.toml) の exe_commands を、フォルダに入ったときに実行する
	GitStatus         bool // Git のリポジトリの中で、ブランチと変更の印を出す (git status を裏で動かす)
	OpenLnkTarget     bool // Enter (OpenStandard) で .lnk のリンク先をファイラーの中で開く (false なら OS のアプリ)
	TUIMouse          bool // 端末版でマウス (パス欄のクリック・一覧のクリック・右クリック・ホイール) を使う。GUI 版は常に使う (mouse.go)
	HistoryMax        int  // 履歴 (フォルダ・入力・閲覧など) を種類ごとに保存する件数 (history_store.go)
	MaxTasks          int
	FindMaxResults    int
	KeyHintMs         int
	PackFormat        string
	ProtectDirs       []string
}

type LayoutConfig struct {
	Mode            string // "standard", "file_list_only", "wide_preview"
	IndependentSort bool
	LeftSort        string
	RightSort       string
	ShowPreview     bool
	ShowLog         bool
	NarrowSplitCol  int
	PanelPos        string   // "right" (既定。一覧の右に 1 列) | "bottom" (一覧の下)
	SideWidth       int      // 右の列の幅 (端末の幅に対する %)。ColumnRatio が空のときだけ使う
	ColumnRatio     string   // 3 列の幅の比 "左の一覧:右の一覧:右の列" (既定 "1.5:1.5:1"。空なら SideWidth)
	SidePreviewPct  int      // 右の列のうちプレビューの高さ (%)
	SideOrder       string   // "preview_top" (既定) | "log_top"
	SideMinCol      int      // 3 列にする最小の端末の幅。狭いときは下段の配置に戻す
	ListColumns     []string // 例: ["duration"] (既定オフ)
}

type ExternalConfig struct {
	TextEditor         string
	TextEditorArgs     []string
	TextEditorTerminal *bool // nil: コマンド名から自動判定, true: 端末エディタ (tea.ExecProcess), false: GUI 別プロセス
	GitExe             string
	GrepExe            string
	MigemoDict         string
	FfprobeExe         string
	FfmpegExe          string
	MpvExe             string
	MpvVO              string
	SevenZipExe        string
	Shell              string
	CmdTimeoutSec      int
}

func defaultAppConfig() *AppConfig {
	cfg := &AppConfig{
		General: GeneralConfig{
			ConfirmCopy:       false,
			ConfirmMove:       false,
			ConfirmUnpack:     false,
			ConfirmDelete:     true,
			ConfirmCompDelete: true,
			ConfirmExit:       true,
			UseTrash:          true,
			LoopCursor:        true,
			ShowInactiveCsr:   true,
			ShowHidden:        true,
			ShowSystem:        true,
			CreateDirEnter:    true,
			CreateDirCnvChar:  true,
			AutoRenameFmt:     `\N_\SN(1)`,
			RestoreViewLine:   true,
			GitStatus:         true,
			OpenLnkTarget:     true,
			TUIMouse:          true,
			HistoryMax:        defaultHistoryMax,
			MaxTasks:          4,
			FindMaxResults:    2000,
			KeyHintMs:         1000,
			PackFormat:        "zip",
			ProtectDirs:       defaultProtectDirs(),
		},
		Layout: LayoutConfig{
			Mode:            "standard",
			IndependentSort: true,
			LeftSort:        "name_natural",
			RightSort:       "mtime_desc",
			ShowPreview:     true,
			ShowLog:         true,
			NarrowSplitCol:  80,
			PanelPos:        "right",
			SideWidth:       36,
			ColumnRatio:     "1.5:1.5:1",
			SidePreviewPct:  65,
			SideOrder:       "preview_top",
			SideMinCol:      150,
		},
		Preview: PreviewConfig{
			VideoFields:     []string{"duration", "resolution", "vcodec", "acodec", "bitrate", "fps"},
			VideoFrameAt:    "5s",
			VideoTiles:      "auto",
			VideoTimeoutSec: 15,
			ImageMaxKB:      512,
			DebounceMs:      80,
			KeepWhileMoving: true,
			UseWIC:          true,
			ThumbDiskCache:  true,
			ThumbDiskMB:     256,
			VideoThumbMB:    256,
			ImageMeta:       "on",
			ImageMetaPct:    40,
		},
		Viewer: ViewerConfig{
			OpenJsonXml:     "text",
			DefaultTabWidth: 4,
		},
		External: ExternalConfig{
			TextEditorArgs: []string{"$F"},
			GitExe:         "git",
			GrepExe:        "rg",
			MigemoDict:     defaultMigemoDict(),
			MpvVO:          "kitty",
			CmdTimeoutSec:  60,
		},
		Masks: []PathMaskEntry{
			{Key: "A", Label: "マスク解除", Mask: "*"},
			{Key: "M", Label: "Markdown", Mask: "*.md;*.markdown"},
			{Key: "I", Label: "画像", Mask: "*.png;*.jpg;*.jpeg;*.gif;*.webp;*.bmp"},
			{Key: "X", Label: "実行ファイル", Mask: "*.exe;*.com;*.bat;*.cmd;*.ps1;*.sh"},
		},
		Keys:    defaultKeyMap(),
		Sources: initDefaultSources(),
		GUI:     GUIConfig{FontSize: 15},
		RDP:     RDPConfig{Mode: "auto", DebounceMs: 200, PageScroll: true},
	}
	if home, err := osHomeDir(); err == nil && home != "" {
		h := filepath.ToSlash(home)
		cfg.RegDirs = append(cfg.RegDirs,
			RegDirEntry{Key: "H", Label: "ホーム", Path: h, Source: "builtin"},
			RegDirEntry{Key: "D", Label: "Desktop", Path: h + "/Desktop", Source: "builtin"},
			RegDirEntry{Key: "W", Label: "Downloads", Path: h + "/Downloads", Source: "builtin"},
		)
		// クラウドの同期フォルダ (Box Drive・OneDrive など。cloud.go)
		cfg.RegDirs = append(cfg.RegDirs, cloudRegDirs(cachedCloudDirs())...)
	}
	return cfg
}

func defaultProtectDirs() []string {
	if runtime.GOOS == "windows" {
		return []string{`C:\`, `D:\`}
	}
	return []string{"/"}
}

func defaultEditor() string {
	ed, _ := resolveEditorCommand(ExternalConfig{}, os.Getenv, have, fileExists, runtime.GOOS)
	return ed
}

// defaultMigemoDict は cmigemo の辞書 (UTF-8 の migemo-dict) を探す。順に:
// 設定と記録の置き場所 (userHomeDir。持ち運び用の nyancli-data も) の migemo-dict・dict/utf-8/migemo-dict。無ければ空 (組み込みの表で動く)
func defaultMigemoDict() string {
	var cands []string
	if d := userHomeDir(); d != "" {
		cands = append(cands, filepath.Join(d, "migemo-dict"), filepath.Join(d, "dict", "utf-8", "migemo-dict"))
	}
	for _, p := range cands {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return ""
}

// defaultKeyMap は既定のキーの割り当てを返す。
func defaultKeyMap() *KeyMap {
	km := newKeyMap()
	bindAll := func(m Mode, pairs [][2]string) {
		for _, p := range pairs {
			_ = km.Bind(m, p[0], p[1])
		}
	}

	// F: ファイラーモード (NyanFi 1文字操作優先 + 矢印移動 + Vim拡張)
	bindAll(ModeFiler, [][2]string{
		// カーソル移動 (Vim hjkl + 矢印 + Ctrl+N/P + Vim G / [~g)
		{"Up", "CursorUp"},
		{"Down", "CursorDown"},
		{"k", "CursorUp"},
		{"j", "CursorDown"},
		{"Ctrl+P", "CursorUp"},
		{"Ctrl+N", "CursorDown"},
		{"PgUp", "PageUp"},
		{"PgDn", "PageDown"},
		{"Home", "CursorTop"},
		{"End", "CursorEnd"},
		{"Shift+G", "CursorEnd"},
		{"[~g", "CursorTop"},
		{"Left", "ToLeft"},
		{"Right", "ToRight"},
		{"h", "ToLeft"},
		{"l", "ToRight"},
		{"Ctrl+W~w", "ToOpposite"},
		{"Ctrl+W~h", "ToLeft"},
		{"Ctrl+W~l", "ToRight"},
		{"Ctrl+W~x", "SwapLR"},
		{"Ctrl+W~=", "EqualListWidth"},
		{"Ctrl+W~>", "BorderRight"},
		{"Ctrl+W~<", "BorderLeft"},
		{"Ctrl+W~z", "ToggleLayout"},
		{"Ctrl+W~n", "AddTab"},
		{"Ctrl+W~c", "DelTab"},
		{"Ctrl+W~o", "SoloTab"},
		{"Ctrl+W~t", "PopupTab"},
		{"BkSp", "ToParent"},
		{"\\", "ToRoot"},

		// 選択 (NyanFi + Vim Visual)
		{"Space", "Select"},
		{"Shift+Up", "CursorUpSel"},
		{"Shift+Down", "CursorDownSel"},
		{"Shift+PgDn", "PageDownSel"},
		{"Shift+PgUp", "PageUpSel"},
		{"Shift+End", "CursorEndSel"},
		{"Shift+Home", "CursorTopSel"},
		{"A", "SelAllFile"},
		{"Ctrl+A", "SelAllItem"},
		{"Shift+A", "SelReverse"},
		{"Ctrl+F", "MaskSelect"},
		{"Alt+E", "SelSameExt"},
		{"Alt+N", "SelSameName"},
		{"Shift+V", "VisualMode"},

		// 開く・ビューア (Enter=OpenStandard, Ctrl+Enter/Shift+Enter/Alt+O=OpenByWin, V=TextViewer)
		{"Enter", "OpenStandard"},
		{"Ctrl+Enter", "OpenByWin"},
		{"Shift+Enter", "OpenByWin"},
		{"Alt+O", "OpenByWin"},
		{"Alt+Shift+O", "PlayVideo"},
		{"V", "TextViewer"},
		{"Alt+I", "ImageViewer"},
		{"Alt+Shift+I", "ToggleImagePreview"},
		{"Alt+Shift+M", "ToggleImageMeta"},
		{"Alt+Shift+E", "ImageMetaView"},
		{"Alt+Y", "CloudFetchPreview"},
		{"E", "FileEdit"},
		{"Alt+F", "OpenFolder"},
		{"Y", "CopyPath"},
		{"Ctrl+C", "CopyToClip"}, // Windows のファイルのクリップボード (CF_HDROP)。割り当てが無いモードの Ctrl+C は終了
		{"Ctrl+V", "Paste"},
		{"Ctrl+E", "DragOut"},
		{"Shift+Y", "CopyFileName_FN"},
		{"x", "ShellContextMenu"},
		{"Ctrl+L", "InputDir"}, // パス欄の編集 (エクスプローラー・ブラウザのアドレス欄と同じキー)
		{"Shift+X", "ContextMenu"},

		// ファイル操作 (NyanFi)
		{"C", "Copy"},
		{"Shift+C", "CopyTo"},
		{"M", "Move"},
		{"Alt+M", "MoveTo"},
		{"D", "Delete"},
		{"Shift+D", "CompleteDelete"},
		{"Alt+K", "CreateDir"},
		{"Shift+K", "NewFile"},
		{"R", "RenameDlg"},
		{"Shift+U", "UndoRename"},
		{"Shift+L", "CreateSymLink"},
		{"P", "Pack"},
		{"Shift+P", "PackToCurr"},
		{"U", "UnPackToCurr_CD2"},
		{"Alt+U", "UnPack"},
		{"I", "CalcDirSize"},
		{"Shift+Ctrl+S", "CalcDirSizeAll_SG"},
		{"Shift+Ctrl+D", "OpenTrash"},
		{"Shift+Ctrl+Alt+D", "EmptyTrash"},
		{"Shift+Ctrl+M", "ExeExtTool_M"},

		// 検索・ソート・マスク・履歴・登録フォルダ (NyanFi)
		{"F", "IncSearch_MM"},
		{"/", "IncSearch"},
		{"F3", "FindFileDlg"},
		{"Alt+G", "Grep"},
		{"Ctrl+G", "GitViewer"},
		{"Shift+Ctrl+G", "GitDiff"},
		{"S", "SortDlg"}, // ソート
		{"Alt+P", "PathMaskDlg"},
		{"G", "RegDirDlg"}, // 登録ディレクトリ
		{"Shift+H", "DirHistory"},
		{"B", "BackDirHist"},
		{"Shift+B", "ForwardDirHist"},
		{"Alt+L", "DriveList"},
		{"Alt+W", "WorkList"},
		{"Shift+W", "SendToWorkList"},
		{"Alt+Up", "WorkItemUP"},
		{"Alt+Down", "WorkItemDown"},
		{"Alt+B", "Mark"},
		{"Alt+T", "SetTag"},
		{"Shift+T", "FindTag"},
		{"Alt+V", "ViewHistory"},
		{"F5", "ReloadList"},
		{"Ctrl+R", "ReloadList"},

		// 2画面連携・同期・比較
		{"O", "CurrFromOpp"},
		{"Shift+O", "CurrToOpp"},
		{"Alt+X", "SwapLR"},
		{"Alt+S", "SyncLR"},
		{"Alt+D", "DiffDir"},
		{"Alt+H", "ToggleHidden"},
		{"Alt+R", "ToggleRawMD"},
		{"Z", "ToggleLayout"},

		// タブ & プレビュースクロール
		{"Ctrl+T", "AddTab"},
		{"[~t", "PrevTab"},
		{"]~t", "NextTab"},
		{"[~d", "BackDirHist"},
		{"]~d", "ForwardDirHist"},
		{"[~s", "PrevSelItem"},
		{"]~s", "NextSelItem"},
		{"[~m", "PrevVimMark"},
		{"]~m", "NextVimMark"},
		{"[~b", "PrevMark"},
		{"]~b", "NextMark"},
		{"Ctrl+D", "PreviewDown"},
		{"Ctrl+U", "PreviewUp"},
		{"Alt+1", "ToTab_1"},
		{"Alt+2", "ToTab_2"},
		{"Alt+3", "ToTab_3"},
		{"Alt+4", "ToTab_4"},
		{"Alt+5", "ToTab_5"},

		// 検索の結果などの一覧とフォルダの往復
		{"Tab", "ToggleItemFolder"},
		{"Shift+Tab", "ItemDirToOpp"},

		// Vim 拡張・コマンド行・ヘルプ・設定・タスク管理
		{":", "InputCommands"},
		{"!", "ExeCommandLine"},
		{".", "RepeatLastCmd"},
		{"Shift+M", "VimMarkSet"},
		{"'", "JumpVimMark"},
		{"?", "KeyList"},
		{"Ctrl+O", "OptionDlg"},
		{"Esc", "TaskMan"},
		{"Q", "Exit"},
	})

	// S: インクリメンタルサーチモード
	bindAll(ModeIncSearch, [][2]string{
		{"Enter", "IncSearchExit"},
		{"Esc", "NormalMode"},
		{"Ctrl+A", "IncMatchSelect"},
		{"Ctrl+M", "ToggleMigemo"},
		{"Ctrl+F", "ToggleFilterMask"},
		{"Ctrl+O", "OptionDlg"},
		{"Up", "IncSearchUp"},
		{"Down", "IncSearchDown"},
		{"Ctrl+P", "IncSearchUp"},
		{"Ctrl+N", "IncSearchDown"},
	})

	// V: テキストビューアモード (j/k + キャレット左右 h/l、行番号 Shift+L、箱選択 Ctrl+V)
	bindAll(ModeTextViewer, [][2]string{
		{"J", "CursorDown"},
		{"Down", "CursorDown"},
		{"Ctrl+N", "CursorDown"},
		{"K", "CursorUp"},
		{"Up", "CursorUp"},
		{"Ctrl+P", "CursorUp"},
		{"H", "CursorLeft"},
		{"Left", "CursorLeft"},
		{"L", "CursorRight"},
		{"Right", "CursorRight"},
		{"Ctrl+Left", "WordLeft"},
		{"Ctrl+Right", "WordRight"},
		{"0", "LineTop"},
		{"$", "LineEnd"},
		{"V", "SelectMode"},
		{"Shift+V", "SelLine"},
		{"Ctrl+V", "BoxSelMode"},
		{"Shift+Down", "CursorDownSel"},
		{"Shift+Up", "CursorUpSel"},
		{"Shift+Left", "CursorLeftSel"},
		{"Shift+Right", "CursorRightSel"},
		{"Shift+Home", "LineTopSel"},
		{"Shift+End", "LineEndSel"},
		{"PgDn", "PageDown"},
		{"Ctrl+F", "PageDown"},
		{"Space", "PageDown"},
		{"PgUp", "PageUp"},
		{"Ctrl+B", "PageUp"},
		{"Shift+PgDn", "PageDownSel"},
		{"Shift+PgUp", "PageUpSel"},
		{"Ctrl+D", "HalfPageDown"},
		{"Ctrl+U", "HalfPageUp"},
		{"G~G", "TextTop"},
		{"Home", "TextTop"},
		{"Shift+G", "TextEnd"},
		{"End", "TextEnd"},
		{"B", "ChangeViewMode"},
		{"M", "ToggleRawMD"},
		{"Shift+L", "ShowLineNo"},
		{"W", "WordWrap"},
		{"F", "FindText"},
		{"/", "FindText"},
		{"Alt+G", "Grep"},
		{"N", "FindDown"},
		{"Shift+N", "FindUp"},
		{"Alt+H", "Highlight"},
		{"C", "ChangeCodePage"},
		{"R", "ReloadFile"},
		{"]~f", "NextFile"},
		{"[~f", "PrevFile"},
		{"Shift+F", "WatchTail"},
		{"Alt+F", "FunctionList"},
		{"Shift+M", "Mark"},
		{"'", "MarkList"},
		{"]~m", "FindMarkDown"},
		{"[~m", "FindMarkUp"},
		{"%", "SearchPair"},
		{"G~X", "OpenURL"},
		{"E", "FileEdit"},
		{"Y", "ClipCopy"},
		{"Shift+Y", "CopyFileName_FN"},
		{"Ctrl+C", "ClipCopy"},
		{"Alt+B", "Mark_FILE"},
		{"Alt+V", "ViewHistory"},
		{":", "InputCommands"},
		{"?", "KeyList"},
		{"Ctrl+O", "OptionDlg"},
		{"Q", "Close"},
		{"Esc", "Close"},
	})

	// I: イメージビューアモード (NyanFi 互換 + hjkl/矢印 + 動画再生 P/Shift+P)
	bindAll(ModeImageViewer, [][2]string{
		{"Left", "PrevFile"},
		{"Right", "NextFile"},
		{"L", "NextFile"},
		{"Up", "CursorUp"},
		{"K", "CursorUp"},
		{"Down", "CursorDown"},
		{"J", "CursorDown"},
		{"PgUp", "PageUp"},
		{"Ctrl+B", "PageUp"},
		{"PgDn", "PageDown"},
		{"Ctrl+F", "PageDown"},
		{"Home", "CursorTop"},
		{"G~G", "CursorTop"},
		{"End", "CursorEnd"},
		{"Shift+G", "CursorEnd"},
		{"+", "ZoomIn"},
		{"-", "ZoomOut"},
		{"=", "EqualSize"},
		{"0", "FittedSize"},
		{"Shift+Up", "ScrollUp"},
		{"Shift+Down", "ScrollDown"},
		{"Shift+Left", "ScrollLeft"},
		{"Shift+Right", "ScrollRight"},
		{"R", "RotateRight"},
		{"Shift+R", "RotateLeft"},
		{"H", "FlipHorz"},
		{"V", "FlipVert"},
		{"Alt+G", "GrayScale"},
		{"Shift+S", "SimilarImage"},
		{"T", "ThumbnailEx"},
		{"I", "ToggleImageMeta"},
		{"Alt+Shift+M", "ToggleImageMeta"},
		{"M", "ImageMetaView"},
		{"Alt+Shift+E", "ImageMetaView"},
		{"Ctrl+D", "PreviewDown"},
		{"Ctrl+U", "PreviewUp"},
		{"P", "PlayVideo"},
		{"Shift+P", "PlayVideoInPane"},
		{"Enter", "OpenStandard"},
		{"Space", "Select"},
		{"D", "Delete"},
		{"C", "ClipCopy"},
		{"Y", "ClipCopy"},
		{"Shift+Y", "CopyFileName_FN"},
		{"Alt+E", "SelSameExt"},
		{"Alt+N", "SelSameName"},
		{"S", "SortDlg"},
		{"E", "FileEdit"},
		{"O", "OpenByWin"},
		{"Ctrl+Enter", "OpenByWin"},
		{"W", "SendToWorkList"},
		{"Alt+W", "WorkList"},
		{"Alt+B", "Mark"},
		{"[~b", "PrevMark"},
		{"]~b", "NextMark"},
		{"Alt+T", "SetTag"},
		{"Alt+V", "ViewHistory"},
		{":", "InputCommands"},
		{"?", "KeyList"},
		{"Ctrl+O", "OptionDlg"},
		{"Q", "Close"},
		{"Esc", "Close"},
	})

	// L: タスク管理・ログモード
	bindAll(ModeLogTask, [][2]string{
		{"J", "CursorDown"},
		{"Down", "CursorDown"},
		{"K", "CursorUp"},
		{"Up", "CursorUp"},
		{"G~G", "CursorTop"},
		{"Home", "CursorTop"},
		{"Shift+G", "CursorEnd"},
		{"End", "CursorEnd"},
		{"P", "TogglePauseTask"},
		{"X", "CancelTask"},
		{"C", "ClearFinishedTasks"},
		{":", "InputCommands"},
		{"?", "KeyList"},
		{"Ctrl+O", "OptionDlg"},
		{"Q", "Close"},
		{"Esc", "Close"},
	})

	return km
}

// localConfigPath はオプション画面・登録ディレクトリの保存先 (<設定のフォルダ>/state/nyancli.local.toml)
func localConfigPath(root string) string {
	if root == "" {
		root = userHomeDir()
	}
	if root == "" {
		return ""
	}
	return filepath.Join(filepath.FromSlash(root), "state", localConfigName)
}

// loadAppConfig は既定値に、設定のフォルダの nyancli.toml・state/nyancli.local.toml・--config のファイルを順に重ねる。
func loadAppConfig(root, explicitPath string) (*AppConfig, []string) {
	return loadAppConfigWithSkipLocal(root, explicitPath, false)
}

func loadAppConfigWithSkipLocal(root, explicitPath string, skipLocal bool) (*AppConfig, []string) {
	cfg := defaultAppConfig()
	var warnings []string

	type cfgSource struct {
		path      string
		regSource string
	}
	var sources []cfgSource
	if root == "" {
		root = userHomeDir()
	}
	if root != "" {
		sources = append(sources, cfgSource{path: filepath.Join(filepath.FromSlash(root), configFileName), regSource: "config"})
		if !skipLocal {
			sources = append(sources, cfgSource{path: localConfigPath(root), regSource: "local"})
		}
	}
	if explicitPath != "" {
		sources = append(sources, cfgSource{path: explicitPath, regSource: "cli"})
	}

	for _, s := range sources {
		b, err := os.ReadFile(s.path)
		if err != nil {
			if explicitPath != "" && s.path == explicitPath {
				warnings = append(warnings, fmt.Sprintf("設定ファイルを読めない (%s): %v", s.path, err))
			}
			continue
		}
		if err := cfg.mergeTOMLWithSource(string(b), s.regSource); err != nil {
			warnings = append(warnings, fmt.Sprintf("設定ファイル構文エラー (%s): %v", s.path, err))
			continue
		}
		cfg.Loaded = append(cfg.Loaded, filepath.ToSlash(s.path))
	}
	warnings = append(warnings, cfg.Colors.problems()...)
	return cfg, warnings
}

func (c *AppConfig) mergeTOML(src string) error {
	return c.mergeTOMLWithSource(src, "config")
}

func (c *AppConfig) mergeTOMLWithSource(src, regSource string) error {
	doc, err := parseTOML(src)
	if err != nil {
		return err
	}
	if regSource == "" {
		regSource = "config"
	}
	applySchemaTables(c, doc, regSource)

	if arr := doc.Arrays["reg_dirs"]; len(arr) > 0 {
		var dirs []RegDirEntry
		for _, item := range arr {
			var r RegDirEntry
			setStr(item, "key", &r.Key)
			setStr(item, "label", &r.Label)
			setStr(item, "path", &r.Path)
			r.Source = regSource
			if r.Path != "" {
				dirs = append(dirs, r)
			}
		}
		if len(dirs) > 0 {
			c.replaceRegDirsBySource(regSource, dirs)
		}
	}
	for _, item := range doc.Arrays["machines"] {
		mc := machineInfo{Enabled: true}
		setStr(item, "label", &mc.Label)
		setStr(item, "target", &mc.Target)
		setBool(item, "enabled", &mc.Enabled)
		c.addMachine(mc)
	}
	if arr := doc.Arrays["ext_tools"]; len(arr) > 0 {
		var tools []ExtToolEntry
		for _, item := range arr {
			var t ExtToolEntry
			setStr(item, "key", &t.Key)
			setStr(item, "alias", &t.Alias)
			setStr(item, "label", &t.Label)
			setStr(item, "cmd", &t.Cmd)
			setStrSlice(item, "args", &t.Args)
			if t.Cmd != "" {
				tools = append(tools, t)
			}
		}
		if len(tools) > 0 {
			c.ExtTools = tools
		}
	}
	if arr := doc.Arrays["path_masks"]; len(arr) > 0 {
		var masks []PathMaskEntry
		for _, item := range arr {
			var pm PathMaskEntry
			setStr(item, "key", &pm.Key)
			setStr(item, "label", &pm.Label)
			setStr(item, "mask", &pm.Mask)
			if pm.Mask != "" {
				masks = append(masks, pm)
			}
		}
		if len(masks) > 0 {
			c.Masks = masks
		}
	}
	if cm := doc.Tables["context_menu"]; cm != nil {
		setStrSlice(cm, "disable", &c.ContextMenu.Disable)
	}
	if arr := doc.Arrays["context_menu.items"]; len(arr) > 0 {
		for _, item := range arr {
			var ci ContextMenuItemConfig
			setStr(item, "label", &ci.Label)
			setStr(item, "cmd", &ci.Cmd)
			setStr(item, "when", &ci.When)
			if ci.Cmd != "" {
				c.ContextMenu.Items = append(c.ContextMenu.Items, ci)
			}
		}
	}

	for _, modeName := range []string{"F", "S", "V", "I", "L"} {
		tbl := doc.Tables["keys."+modeName]
		if tbl == nil {
			continue
		}
		m, _ := parseModeStr(modeName)
		for k, v := range tbl {
			if err := c.Keys.Bind(m, k, fmt.Sprint(v)); err != nil {
				return err
			}
		}
	}
	return nil
}

func setBool(m map[string]any, k string, dst *bool) {
	if v, ok := m[k]; ok {
		if b, ok := v.(bool); ok {
			*dst = b
		}
	}
}

func setInt(m map[string]any, k string, dst *int) {
	if v, ok := m[k]; ok {
		if n, ok := v.(int); ok && n > 0 {
			*dst = n
		}
	}
}

func setStr(m map[string]any, k string, dst *string) {
	if v, ok := m[k]; ok {
		if s, ok := v.(string); ok {
			*dst = s
		}
	}
}

func setStrSlice(m map[string]any, k string, dst *[]string) {
	if v, ok := m[k]; ok {
		if ss, ok := v.([]string); ok {
			*dst = ss
		}
	}
}

// defaultFilerTOML は --dump-config 用の設定ファイル雛形を返す。
func defaultFilerTOML() string {
	return buildDefaultFilerTOMLFromSchema()
}

func regDirSourceRank(src string) int {
	switch src {
	case "local":
		return 0
	case "cli":
		return 1
	case "config":
		return 2
	default: // "builtin"
		return 3
	}
}

// replaceRegDirsBySource は同一ソースの登録ディレクトリを差し替えつつ、既定・nyancli.toml・nyancli.local.toml を統合保持する。
func (c *AppConfig) replaceRegDirsBySource(src string, dirs []RegDirEntry) {
	kept := make([]RegDirEntry, 0, len(c.RegDirs)+len(dirs))
	for _, r := range c.RegDirs {
		if r.Source != src {
			kept = append(kept, r)
		}
	}
	for i := range dirs {
		dirs[i].Source = src
	}
	kept = append(kept, dirs...)
	sort.SliceStable(kept, func(i, j int) bool {
		return regDirSourceRank(kept[i].Source) < regDirSourceRank(kept[j].Source)
	})
	c.RegDirs = kept
}

func (c *AppConfig) localRegDirs() []RegDirEntry {
	var out []RegDirEntry
	for _, r := range c.RegDirs {
		if r.Source == "local" {
			out = append(out, r)
		}
	}
	return out
}

func formatTOMLRegDirs(dirs []RegDirEntry) []string {
	if len(dirs) == 0 {
		return nil
	}
	var out []string
	for _, d := range dirs {
		out = append(out,
			"[[reg_dirs]]",
			fmt.Sprintf("key = %s", tomlQuote(d.Key)),
			fmt.Sprintf("label = %s", tomlQuote(d.Label)),
			fmt.Sprintf("path = %s", tomlQuote(d.Path)),
			"",
		)
	}
	return out
}

// replaceTOMLRegDirs は既存の TOML 本文のほかの節・コメントを保ったまま [[reg_dirs]] のみを差し替える。
func replaceTOMLRegDirs(src string, dirs []RegDirEntry) string {
	hasBOM := strings.HasPrefix(src, "\xef\xbb\xbf")
	body := strings.TrimPrefix(src, "\xef\xbb\xbf")
	eol := "\n"
	if strings.Contains(body, "\r\n") {
		eol = "\r\n"
	}
	body = strings.ReplaceAll(body, "\r\n", "\n")
	rawLines := strings.Split(body, "\n")
	if len(rawLines) > 0 && rawLines[len(rawLines)-1] == "" {
		rawLines = rawLines[:len(rawLines)-1]
	}

	var kept []string
	var pending []string // inRegDirs 中に見つけたコメント・空行 (次節ヘッダの直前にあるコメントは救済)
	inRegDirs := false
	seenRegDirs := false
	insertAt := -1
	multiBuf := ""

	for _, raw := range rawLines {
		clean := strings.TrimSpace(stripTOMLComment(raw))
		if multiBuf != "" {
			multiBuf += " " + clean
			if tomlArrayClosed(multiBuf) {
				multiBuf = ""
			}
			kept = append(kept, raw)
			continue
		}

		if strings.HasPrefix(clean, "[[") && strings.HasSuffix(clean, "]]") {
			name := strings.TrimSpace(clean[2 : len(clean)-2])
			if name == "reg_dirs" {
				if !seenRegDirs {
					seenRegDirs = true
					insertAt = len(kept)
				}
				pending = nil
				inRegDirs = true
				continue
			}
			if inRegDirs && len(pending) > 0 {
				kept = append(kept, pending...)
				pending = nil
			}
			inRegDirs = false
			kept = append(kept, raw)
			continue
		}
		if strings.HasPrefix(clean, "[") && strings.HasSuffix(clean, "]") {
			if inRegDirs && len(pending) > 0 {
				kept = append(kept, pending...)
				pending = nil
			}
			inRegDirs = false
			kept = append(kept, raw)
			continue
		}

		if inRegDirs {
			if clean == "" {
				pending = append(pending, raw)
				continue
			}
			// key = ... 行ならこの [[reg_dirs]] 要素の中身なので捨てる (直前のコメントも要素内扱い)
			pending = nil
			continue
		}

		if _, valPart, ok := splitTOMLKeyVal(clean); ok {
			rv := strings.TrimSpace(valPart)
			if strings.HasPrefix(rv, "[") && !tomlArrayClosed(rv) {
				multiBuf = rv
			}
		}
		kept = append(kept, raw)
	}
	if inRegDirs && len(pending) > 0 {
		// 末尾にだけ残ったコメント行は残す (末尾余白は除く)
		for len(pending) > 0 && strings.TrimSpace(pending[len(pending)-1]) == "" {
			pending = pending[:len(pending)-1]
		}
		kept = append(kept, pending...)
	}

	block := formatTOMLRegDirs(dirs)
	var finalLines []string
	if insertAt >= 0 && insertAt <= len(kept) {
		finalLines = append(finalLines, kept[:insertAt]...)
		finalLines = append(finalLines, block...)
		finalLines = append(finalLines, kept[insertAt:]...)
	} else {
		finalLines = append(finalLines, kept...)
		if len(block) > 0 {
			for len(finalLines) > 0 && strings.TrimSpace(finalLines[len(finalLines)-1]) == "" {
				finalLines = finalLines[:len(finalLines)-1]
			}
			if len(finalLines) > 0 {
				finalLines = append(finalLines, "")
			}
			finalLines = append(finalLines, block...)
		}
	}

	out := strings.Join(finalLines, eol)
	if out != "" && !strings.HasSuffix(out, eol) {
		out += eol
	}
	if hasBOM {
		return "\xef\xbb\xbf" + out
	}
	return out
}

// saveLocalRegDirs は state/nyancli.local.toml のほかの設定やコメントを保ったまま [[reg_dirs]] を保存する。
func saveLocalRegDirs(localPath string, dirs []RegDirEntry) error {
	if localPath == "" {
		return fmt.Errorf("保存先パスを特定できない")
	}
	var existing string
	if b, err := os.ReadFile(localPath); err == nil {
		existing = string(b)
	} else if !os.IsNotExist(err) {
		return err
	}
	next := replaceTOMLRegDirs(existing, dirs)
	if existing == "" && strings.TrimSpace(next) != "" {
		next = "# NyanCLI の上書き設定 (オプション画面・登録ディレクトリの保存先)\n\n" + next
	}
	if _, err := parseTOML(strings.TrimPrefix(next, "\xef\xbb\xbf")); err != nil {
		return fmt.Errorf("保存用 TOML 検証エラー: %w", err)
	}
	return writeAtomicTextFile(localPath, next)
}
