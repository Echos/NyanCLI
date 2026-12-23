package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// PreviewConfig は動画・プレビュー関連の設定を保持する。
type PreviewConfig struct {
	VideoFields     []string
	VideoFrameAt    string
	VideoTiles      string
	VideoTimeoutSec int
	ImageMaxKB      int    // プレビューの画像の PNG の上限 (KB)。超えたら画素を減らして作り直す (端末がセルの大きさまで拡大する)。0 は上限なし
	DebounceMs      int    // カーソルを続けて動かしているとき、止まるまでプレビューの読み込みを待つ時間 (ミリ秒)。0 は待たない
	KeepWhileMoving bool   // カーソルを続けて動かしている間は、前のプレビューを出したままにし、止まってから 1 回だけ替える (rdp.go)
	UseWIC          bool   // Windows の画像の機能 (WIC) で JPEG・PNG を読む (JPEG は縮小しながら)。false で Go の復号だけ (imgload.go)
	ThumbDiskCache  bool   // サムネイルをディスク (この PC のキャッシュのフォルダ) に保存する (thumb_disk.go)
	ThumbDiskMB     int    // ディスクのサムネイルの容量の上限 (MB)。超えたら古いものから消す
	VideoThumbMB    int    // 動画のサムネイル・タイルのキャッシュ (state/video-thumb-cache) の容量の上限 (MB)。超えたら古いものから消す (media.go)
	ImageMeta       string // 画像のメタ情報の表示 (on / only / off。imgmeta_view.go)
	ImageMetaPct    int    // 画像の下に情報の場所として残す、プレビュー欄の高さの割合 (%)
}

type optionKind int

const (
	optBool optionKind = iota
	optInt
	optStr
	optEnum
	optStrList
	optMultiSet
	optDuration
	optTriBool
)

type optChoice struct {
	Value string
	Label string
}

type optionSpec struct {
	Table    string
	Key      string
	Category string // "一般" | "表示・列" | "動画・プレビュー" | "外部ツール"
	Label    string
	Desc     string
	Kind     optionKind
	Choices  []optChoice
	MinInt   int
	MaxInt   int
	Comment  string // --dump-config 用説明行
	DumpNote string // --dump-config 値横コメント

	getBool    func(*AppConfig) *bool
	getInt     func(*AppConfig) *int
	getStr     func(*AppConfig) *string
	getSlice   func(*AppConfig) *[]string
	getTriBool func(*AppConfig) **bool
}

func (s optionSpec) ID() string {
	return s.Table + "." + s.Key
}

var optionCategories = []string{"一般", "表示・列", "動画・プレビュー", "外部ツール", "イベント", "キー割り当て"}

var videoFieldChoices = []optChoice{
	{Value: "duration", Label: "再生時間 (duration)"},
	{Value: "resolution", Label: "解像度 (resolution)"},
	{Value: "vcodec", Label: "映像コーデック (vcodec)"},
	{Value: "acodec", Label: "音声コーデック (acodec)"},
	{Value: "bitrate", Label: "ビットレート (bitrate)"},
	{Value: "fps", Label: "フレームレート (fps)"},
	{Value: "size", Label: "ファイルサイズ (size)"},
}

var listColumnChoices = []optChoice{
	{Value: "duration", Label: "動画/音声の再生時間 (キャッシュ済み・要 ffprobe)"},
}

var sortModeChoices = []optChoice{
	{Value: "name_natural", Label: "名前自然順"},
	{Value: "name_asc", Label: "名前昇順"},
	{Value: "name_desc", Label: "名前降順"},
	{Value: "ext_asc", Label: "拡張子昇順"},
	{Value: "mtime_desc", Label: "更新日時新しい順"},
	{Value: "mtime_asc", Label: "更新日時古い順"},
	{Value: "size_desc", Label: "サイズ大きい順"},
	{Value: "size_asc", Label: "サイズ小さい順"},
	{Value: "none", Label: "ソートなし"},
}

var optionSchemas = []optionSpec{
	// --- 一般 ([general]) ---
	{
		Table: "general", Key: "confirm_copy", Category: "一般",
		Label: "コピー時に確認する", Desc: "C/Copy 実行前に確認ダイアログを出す", Kind: optBool,
		getBool: func(c *AppConfig) *bool { return &c.General.ConfirmCopy },
	},
	{
		Table: "general", Key: "confirm_move", Category: "一般",
		Label: "移動時に確認する", Desc: "M/Move 実行前に確認ダイアログを出す", Kind: optBool,
		getBool: func(c *AppConfig) *bool { return &c.General.ConfirmMove },
	},
	{
		Table: "general", Key: "confirm_unpack", Category: "一般",
		Label: "展開時に確認する", Desc: "U/UnPackToCurr 実行前に確認ダイアログを出す", Kind: optBool,
		getBool: func(c *AppConfig) *bool { return &c.General.ConfirmUnpack },
	},
	{
		Table: "general", Key: "confirm_delete", Category: "一般",
		Label: "削除時に確認する", Desc: "D/Delete 実行前に確認ダイアログを出す", Kind: optBool,
		getBool: func(c *AppConfig) *bool { return &c.General.ConfirmDelete },
	},
	{
		Table: "general", Key: "confirm_comp_delete", Category: "一般",
		Label: "完全削除時に確認する", Desc: "Shift+D/CompleteDelete 実行前に確認ダイアログを出す", Kind: optBool,
		getBool: func(c *AppConfig) *bool { return &c.General.ConfirmCompDelete },
	},
	{
		Table: "general", Key: "confirm_exit", Category: "一般",
		Label: "終了時に確認する", Desc: "Q/Exit で終了する前に確認ダイアログを出す", Kind: optBool,
		getBool: func(c *AppConfig) *bool { return &c.General.ConfirmExit },
	},
	{
		Table: "general", Key: "use_trash", Category: "一般",
		Label: "削除をごみ箱優先にする", Desc: "オンなら D でごみ箱へ移動 (オフ時は直接削除)", Kind: optBool,
		getBool: func(c *AppConfig) *bool { return &c.General.UseTrash },
	},
	{
		Table: "general", Key: "loop_cursor", Category: "一般",
		Label: "カーソル上下ループ", Desc: "先頭・末尾を超えて逆端へ循環移動する", Kind: optBool,
		getBool: func(c *AppConfig) *bool { return &c.General.LoopCursor },
	},
	{
		Table: "general", Key: "show_inactive_csr", Category: "一般",
		Label: "非アクティブ側カーソル表示", Desc: "反対ペインの選択中カーソル位置を視覚表示する", Kind: optBool,
		getBool: func(c *AppConfig) *bool { return &c.General.ShowInactiveCsr },
	},
	{
		Table: "general", Key: "show_hidden", Category: "一般",
		Label: "隠しファイルを表示", Desc: "ドットファイルや隠し属性の項目を一覧に出す", Kind: optBool,
		getBool: func(c *AppConfig) *bool { return &c.General.ShowHidden },
	},
	{
		Table: "general", Key: "show_system", Category: "一般",
		Label: "システム属性ファイルを表示", Desc: "OS のシステム属性を持つ項目を一覧に出す", Kind: optBool,
		getBool: func(c *AppConfig) *bool { return &c.General.ShowSystem },
	},
	{
		Table: "general", Key: "create_dir_enter", Category: "一般",
		Label: "フォルダ作成後に中へ入る", Desc: "CreateDir で新しいフォルダを作った直後に移動する", Kind: optBool,
		getBool: func(c *AppConfig) *bool { return &c.General.CreateDirEnter },
	},
	{
		Table: "general", Key: "create_dir_cnv_char", Category: "一般",
		Label: "フォルダ名の禁止文字を自動置換", Desc: "OS で使えない文字を安全な文字へ自動変換する", Kind: optBool,
		getBool: func(c *AppConfig) *bool { return &c.General.CreateDirCnvChar },
	},
	{
		Table: "general", Key: "auto_rename_fmt", Category: "一般",
		Label: "自動リネーム書式", Desc: `同名衝突時に自動改名するときと、同じフォルダへコピーして複製するときの名前の書式。\N = 元の名前、\SN(1) / \SN(01) = 番号 (例: \N_\SN(1) → memo_1.txt。番号の無い \N - コピー なら memo - コピー.txt・memo - コピー (2).txt)`, Kind: optStr,
		getStr: func(c *AppConfig) *string { return &c.General.AutoRenameFmt },
	},
	{
		Table: "general", Key: "restore_view_line", Category: "一般",
		Label: "テキストビューア位置復元", Desc: "前回閉じた行位置を覚えて次回同じ場所から開く", Kind: optBool,
		getBool: func(c *AppConfig) *bool { return &c.General.RestoreViewLine },
	},
	{
		Table: "general", Key: "folder_commands", Category: "一般",
		Label: "フォルダ別の設定のコマンドを実行する", Desc: "フォルダに入ったとき、.nyancli.toml の exe_commands を実行する。人から受け取ったフォルダを開いただけでコマンドが動くことになるので、既定はオフ", Kind: optBool,
		getBool: func(c *AppConfig) *bool { return &c.General.FolderCommands },
	},
	{
		Table: "general", Key: "git_status", Category: "一般",
		Label: "Git の状態を出す", Desc: "Git のリポジトリの中で、ブランチと変更の印を出す。開いたフォルダで git status を自動で動かすので、信頼できないリポジトリを開くときはオフにする", Kind: optBool,
		getBool: func(c *AppConfig) *bool { return &c.General.GitStatus },
	},
	{
		Table: "general", Key: "open_lnk_target", Category: "一般",
		Label: "ショートカットのリンク先を開く", Desc: "Enter で .lnk を開いたとき、リンク先のフォルダへ移る・リンク先のファイルを開く (オフなら OS のアプリ (Explorer) で開く)", Kind: optBool,
		getBool: func(c *AppConfig) *bool { return &c.General.OpenLnkTarget },
	},
	{
		Table: "general", Key: "tui_mouse", Category: "一般",
		Label: "端末版でマウスを使う", Desc: "端末版 (nyancli) で、パス欄のクリックで編集・一覧の行のクリック・右クリックの OS のメニュー・入力中の右クリックで貼り付け・ホイールを使う。オンの間、端末の文字の選択は Shift を押しながらドラッグする。オフにすると端末の右クリック・選択に戻る (次の起動から)。GUI 版は常にマウスを使う", Kind: optBool,
		getBool: func(c *AppConfig) *bool { return &c.General.TUIMouse },
	},
	{
		Table: "general", Key: "cloud_preview_kb", Category: "一般",
		Label: "オンラインのみのファイルの自動プレビュー (KB)", Desc: "Box Drive・OneDrive などのオンラインのみのファイルは、中身を読むとダウンロードが走るため、既定ではプレビューしない (Alt+Y で確認してから取る)。この大きさ (KB) 以下のテキストは確認なしにプレビューする。0 なら常に確認 (0..10240)", Kind: optInt, MinInt: 0, MaxInt: 10240,
		getInt: func(c *AppConfig) *int { return &c.General.CloudPreviewKB },
	},
	{
		Table: "general", Key: "history_max", Category: "一般",
		Label: "履歴の保存数", Desc: "フォルダの履歴 (Shift+H)・ディレクトリのスタック・戻る/進む・:コマンドと検索の入力・閲覧/編集/最近使った項目・ビューアの位置を、種類ごとにこの件数まで state/history.json に保存し、再起動のあとも残す。超えたら古いものから捨てる (10..100000)", Kind: optInt, MinInt: 10, MaxInt: 100000,
		getInt: func(c *AppConfig) *int { return &c.General.HistoryMax },
	},
	{
		Table: "general", Key: "max_tasks", Category: "一般",
		Label: "最大同時バックグラウンドタスク数", Desc: "コピー等のバックグラウンド処理を同時に動かす上限 (1..32)", Kind: optInt, MinInt: 1, MaxInt: 32,
		getInt: func(c *AppConfig) *int { return &c.General.MaxTasks },
	},
	{
		Table: "general", Key: "find_max_results", Category: "一般",
		Label: "ファイル検索の最大件数", Desc: "FindFileDlg 等で収集する最大結果数 (1..100000)", Kind: optInt, MinInt: 1, MaxInt: 100000,
		getInt: func(c *AppConfig) *int { return &c.General.FindMaxResults },
	},
	{
		Table: "general", Key: "key_hint_ms", Category: "一般",
		Label: "2打鍵ヒント表示待ち(ms)", Desc: "g や Ctrl+W 等を押してから候補一覧が出るまでの待機(ms)", Kind: optInt, MinInt: 50, MaxInt: 10000,
		getInt: func(c *AppConfig) *int { return &c.General.KeyHintMs },
	},
	{
		Table: "general", Key: "pack_format", Category: "一般",
		Label: "既定の圧縮形式", Desc: "Pack / PackToCurr ダイアログの初期圧縮形式 (7z・tar.zst は外部ツール連携)", Kind: optEnum,
		DumpNote: `"zip" | "7z" | "tar.zst" | "tar" | "tar.gz"`,
		Choices: []optChoice{
			{Value: "zip", Label: "zip (標準・全環境対応)"},
			{Value: "7z", Label: "7z (LZMA2 高圧縮・要 7-Zip)"},
			{Value: "tar.zst", Label: "tar.zst (Zstandard 高速・高圧縮)"},
			{Value: "tar", Label: "tar (無圧縮アーカイブ)"},
			{Value: "tar.gz", Label: "tar.gz (gzip 圧縮)"},
		},
		getStr: func(c *AppConfig) *string { return &c.General.PackFormat },
	},
	{
		Table: "general", Key: "protect_dirs", Category: "一般",
		Label: "保護ディレクトリ一覧", Desc: "削除や上書き移動を禁止するフォルダのパス一覧 (カンマ区切り)", Kind: optStrList,
		getSlice: func(c *AppConfig) *[]string { return &c.General.ProtectDirs },
	},

	// --- リモート デスクトップ ([rdp]) ---
	{
		Table: "rdp", Key: "mode", Category: "動画・プレビュー",
		Label: "RDP のときの軽い表示", Desc: "リモート デスクトップ (RDP) では書き直した画面がすべて手元へ送られるため、1 回の移動で変わる範囲を小さくする。auto: RDP のとき (Windows の SESSIONNAME が RDP-) だけ / on: いつも / off: しない。次の起動から効く", Kind: optEnum,
		DumpNote: `"auto" | "on" | "off"`,
		Choices: []optChoice{
			{Value: "auto", Label: "auto (RDP のときだけ)"},
			{Value: "on", Label: "on (いつも)"},
			{Value: "off", Label: "off (しない)"},
		},
		getStr: func(c *AppConfig) *string { return &c.RDP.Mode },
	},
	{
		Table: "rdp", Key: "debounce_ms", Category: "動画・プレビュー",
		Label: "RDP のときのプレビューの待ち (ms)", Desc: "軽い表示のとき、カーソルを続けて動かしている間はプレビューを替えず、止まってからこの時間たって 1 回だけ描き直す ([preview] debounce_ms の代わり。0..2000)", Kind: optInt, MinInt: 0, MaxInt: 2000,
		getInt: func(c *AppConfig) *int { return &c.RDP.DebounceMs },
	},
	{
		Table: "rdp", Key: "image_preview", Category: "動画・プレビュー",
		Label: "RDP のときも画像をプレビュー", Desc: "軽い表示のときも、画像・動画のコマをプレビュー欄に出すか (既定 false。出さないときは情報だけ。Alt+Shift+I (ToggleImagePreview) でその場で切り替えられる。画像のビューアはいつも出す)", Kind: optBool,
		getBool: func(c *AppConfig) *bool { return &c.RDP.ImagePreview },
	},
	{
		Table: "rdp", Key: "page_scroll", Category: "動画・プレビュー",
		Label: "RDP のときは半ページずつ送る", Desc: "軽い表示のとき、一覧の端で 1 行ずつ送らず半ページずつ送る (送るたびに一覧全体を書き直すので、回数を減らす)", Kind: optBool,
		getBool: func(c *AppConfig) *bool { return &c.RDP.PageScroll },
	},
	// --- GUI 版 ([gui]。端末版では使わない) ---
	{
		Table: "gui", Key: "font_family", Category: "表示・列",
		Label: "GUI 版のフォント", Desc: "GUI 版 (nyancli-gui.exe) の窓のフォント。CSS の font-family の形でカンマ区切りに並べる (例: \"UDEV Gothic 35NF\", monospace)。空なら UDEV Gothic 35NF・HackGen Console NF・Cascadia Mono などの組み込みの並び。次の起動から効く", Kind: optStr,
		getStr: func(c *AppConfig) *string { return &c.GUI.FontFamily },
	},
	{
		Table: "gui", Key: "font_size", Category: "表示・列",
		Label: "GUI 版の文字の大きさ", Desc: "GUI 版 (nyancli-gui.exe) の窓の文字の大きさ (画素、8..48)。窓の中で Ctrl+= (Ctrl+;)・Ctrl+-・Ctrl+0・Ctrl+ホイールでも変えられる (その回だけ)。ここの値は次の起動から効く", Kind: optInt, MinInt: 8, MaxInt: 48,
		getInt: func(c *AppConfig) *int { return &c.GUI.FontSize },
	},
	// --- 表示・列 ([layout]) ---
	{
		Table: "layout", Key: "mode", Category: "表示・列",
		Label: "レイアウト構成", Desc: "画面全体の分割レイアウト (Z/ToggleLayout でも切替可能)", Kind: optEnum,
		DumpNote: `"standard" | "file_list_only" | "wide_preview"`,
		Choices: []optChoice{
			{Value: "standard", Label: "標準 (2ペイン+プレビュー・ログの列)"},
			{Value: "file_list_only", Label: "ファイル一覧のみ"},
			{Value: "wide_preview", Label: "ワイドプレビュー"},
		},
		getStr: func(c *AppConfig) *string { return &c.Layout.Mode },
	},
	{
		Table: "layout", Key: "independent_sort", Category: "表示・列",
		Label: "左右ペインを独立ソート", Desc: "オンなら左ペインと右ペインで別々のソート順を持つ", Kind: optBool,
		getBool: func(c *AppConfig) *bool { return &c.Layout.IndependentSort },
	},
	{
		Table: "layout", Key: "left_sort", Category: "表示・列",
		Label: "左ペインの既定ソート", Desc: "起動時の左ペインの並び順", Kind: optEnum, Choices: sortModeChoices,
		getStr: func(c *AppConfig) *string { return &c.Layout.LeftSort },
	},
	{
		Table: "layout", Key: "right_sort", Category: "表示・列",
		Label: "右ペインの既定ソート", Desc: "起動時の右ペインの並び順", Kind: optEnum, Choices: sortModeChoices,
		getStr: func(c *AppConfig) *string { return &c.Layout.RightSort },
	},
	{
		Table: "layout", Key: "show_preview", Category: "表示・列",
		Label: "プレビュー欄を表示", Desc: "テキスト・画像・動画のプレビューペインを表示する", Kind: optBool,
		getBool: func(c *AppConfig) *bool { return &c.Layout.ShowPreview },
	},
	{
		Table: "layout", Key: "show_log", Category: "表示・列",
		Label: "操作ログ欄を表示", Desc: "項目情報と操作ログの欄を表示する", Kind: optBool,
		getBool: func(c *AppConfig) *bool { return &c.Layout.ShowLog },
	},
	{
		Table: "layout", Key: "narrow_split_col", Category: "表示・列",
		Label: "上下分割へ切り替える端末幅", Desc: "この列数より狭い端末では左右ではなく上下分割に切り替える (20..400)", Kind: optInt, MinInt: 20, MaxInt: 400,
		getInt: func(c *AppConfig) *int { return &c.Layout.NarrowSplitCol },
	},
	{
		Table: "layout", Key: "panel_position", Category: "表示・列",
		Label: "プレビュー・ログの位置", Desc: "標準の配置で、プレビューと操作ログを置く場所 (right: 2 列の一覧の右に縦 1 列、bottom: 一覧の下)", Kind: optEnum,
		DumpNote: `"right" | "bottom"`,
		Choices: []optChoice{
			{Value: "right", Label: "一覧の右 (3 列)"},
			{Value: "bottom", Label: "一覧の下"},
		},
		getStr: func(c *AppConfig) *string { return &c.Layout.PanelPos },
	},
	{
		Table: "layout", Key: "column_ratio", Category: "表示・列",
		Label: "3 列の幅の比", Desc: "標準の配置 (3 列) の幅の比「左の一覧:右の一覧:プレビュー・ログの列」(例 1.5:1.5:1、1:1:1、2:2:1)。小数も可。左右の一覧の比は新しく開くタブと Ctrl+W = (EqualListWidth) で使う。空にすると side_width (%) を使う。狭い画面では、一覧がサイズ・日時まで出せる幅と右の列の最小の幅 (36 桁) を優先する (既定: 1.5:1.5:1)", Kind: optStr,
		getStr: func(c *AppConfig) *string { return &c.Layout.ColumnRatio },
	},
	{
		Table: "colors", Key: "cursor_bg", Category: "表示・列",
		Label: "カーソルの行の背景色", Desc: rowColorDesc + "(既定: 青み #3a4a6e / 白背景 #c6d5f5)", Kind: optStr,
		getStr: func(c *AppConfig) *string { return &c.Colors.CursorBg },
	},
	{
		Table: "colors", Key: "cursor_inactive_bg", Category: "表示・列",
		Label: "反対側の一覧のカーソルの行の背景色", Desc: rowColorDesc + "show_inactive_csr が false なら付けない (既定: surface0)", Kind: optStr,
		getStr: func(c *AppConfig) *string { return &c.Colors.CursorInactiveBg },
	},
	{
		Table: "colors", Key: "mark_bg", Category: "表示・列",
		Label: "マークした行の背景色", Desc: rowColorDesc + "行頭の * に加えて付ける (既定: 琥珀 #463d26 / 白背景 #f6e6b8)", Kind: optStr,
		getStr: func(c *AppConfig) *string { return &c.Colors.MarkBg },
	},
	{
		Table: "colors", Key: "mark_cursor_bg", Category: "表示・列",
		Label: "マークした行にカーソルがあるときの背景色", Desc: rowColorDesc + "(既定: 明るい琥珀 #7a6532 / 白背景 #dcb65a)", Kind: optStr,
		getStr: func(c *AppConfig) *string { return &c.Colors.MarkCursorBg },
	},
	{
		Table: "colors", Key: "mark_cursor_inactive_bg", Category: "表示・列",
		Label: "マークした行に反対側のカーソルがあるときの背景色", Desc: rowColorDesc + "(既定: #5e5232 / 白背景 #ead18a)", Kind: optStr,
		getStr: func(c *AppConfig) *string { return &c.Colors.MarkCursorInactiveBg },
	},
	{
		Table: "colors", Key: "visual_bg", Category: "表示・列",
		Label: "ビジュアル選択の範囲の背景色", Desc: rowColorDesc + "(既定: 紫み #4a3d63 / 白背景 #e3d4f7)", Kind: optStr,
		getStr: func(c *AppConfig) *string { return &c.Colors.VisualBg },
	},
	{
		Table: "layout", Key: "side_width", Category: "表示・列",
		Label: "右の列の幅 (%)", Desc: "プレビュー・ログの列の幅。端末の幅に対する割合 (20..60)。column_ratio が空のときだけ使う", Kind: optInt, MinInt: 20, MaxInt: 60,
		getInt: func(c *AppConfig) *int { return &c.Layout.SideWidth },
	},
	{
		Table: "layout", Key: "side_preview_pct", Category: "表示・列",
		Label: "右の列のプレビューの高さ (%)", Desc: "右の列のうちプレビューに使う高さの割合。残りが操作ログ (20..85)", Kind: optInt, MinInt: 20, MaxInt: 85,
		getInt: func(c *AppConfig) *int { return &c.Layout.SidePreviewPct },
	},
	{
		Table: "layout", Key: "side_order", Category: "表示・列",
		Label: "右の列の上下の並び", Desc: "右の列で上に置くもの", Kind: optEnum,
		DumpNote: `"preview_top" | "log_top"`,
		Choices: []optChoice{
			{Value: "preview_top", Label: "上にプレビュー・下にログ"},
			{Value: "log_top", Label: "上にログ・下にプレビュー"},
		},
		getStr: func(c *AppConfig) *string { return &c.Layout.SideOrder },
	},
	{
		Table: "layout", Key: "side_min_col", Category: "表示・列",
		Label: "3 列にする最小の端末の幅", Desc: "この列数より狭い端末では、プレビュー・ログを一覧の下に置く (60..400)", Kind: optInt, MinInt: 60, MaxInt: 400,
		getInt: func(c *AppConfig) *int { return &c.Layout.SideMinCol },
	},
	{
		Table: "layout", Key: "list_columns", Category: "表示・列",
		Label: "ファイル一覧の追加列", Desc: "標準の名前・サイズ・日時に追加する列 (既定オフ)", Kind: optMultiSet,
		Choices:  listColumnChoices,
		DumpNote: `例: ["duration"] (既定はオフ)`,
		getSlice: func(c *AppConfig) *[]string { return &c.Layout.ListColumns },
	},

	// --- 動画・プレビュー ([preview]) ---
	{
		Table: "preview", Key: "video_fields", Category: "動画・プレビュー",
		Label: "動画プレビューの表示属性", Desc: "ffprobe が取得した動画情報のうちプレビュー見出しと詳細に表示する項目", Kind: optMultiSet,
		Choices:  videoFieldChoices,
		DumpNote: `選択可: duration, resolution, vcodec, acodec, bitrate, fps, size`,
		getSlice: func(c *AppConfig) *[]string { return &c.Preview.VideoFields },
	},
	{
		Table: "preview", Key: "video_frame_at", Category: "動画・プレビュー",
		Label: "代表フレーム取得時刻", Desc: "動画から代表フレームを切り出す位置 (例: 5s, 2500ms。動画が短ければ長さの半分)", Kind: optDuration,
		DumpNote: `例: "5s", "10s", "1500ms"`,
		getStr:   func(c *AppConfig) *string { return &c.Preview.VideoFrameAt },
	},
	{
		Table: "preview", Key: "video_tiles", Category: "動画・プレビュー",
		Label: "動画コマのタイル表示", Desc: "動画プレビュー・ビューアで複数コマを格子表示する既定配置 (auto=通常3x2/広め4x3)", Kind: optEnum,
		Choices: []optChoice{
			{Value: "auto", Label: "auto (標準 3x2 / 広いプレビュー・ビューア 4x3)"},
			{Value: "3x2", Label: "3x2 (6コマ)"},
			{Value: "4x3", Label: "4x3 (12コマ)"},
			{Value: "2x2", Label: "2x2 (4コマ)"},
			{Value: "off", Label: "off (代表1枚のみ)"},
		},
		DumpNote: `選択可: auto (標準3x2 / 広いプレビュー4x3), 3x2, 4x3, 2x2, off (代表1枚のみ)`,
		getStr:   func(c *AppConfig) *string { return &c.Preview.VideoTiles },
	},
	{
		Table: "preview", Key: "video_timeout_sec", Category: "動画・プレビュー",
		Label: "動画解析・サムネイルのタイムアウト (秒)", Desc: "ffprobe / ffmpeg の起動に許す最大時間 (秒、1..300、既定: 15)", Kind: optInt, MinInt: 1, MaxInt: 300,
		getInt: func(c *AppConfig) *int { return &c.Preview.VideoTimeoutSec },
	},
	{
		Table: "preview", Key: "image_max_kb", Category: "動画・プレビュー",
		Label: "プレビューの画像の上限 (KB)", Desc: "プレビュー欄に出す画像のデータ (PNG) の上限。超えたら画素を減らして作り直し、端末が欄の大きさに拡大する。端末へ送る量が減り、写真の上でも動きが軽くなる (0 で上限なし、0..65536、既定: 512)。画像のビューア (Alt+I) には効かない", Kind: optInt, MinInt: 0, MaxInt: 65536,
		getInt: func(c *AppConfig) *int { return &c.Preview.ImageMaxKB },
	},
	{
		Table: "preview", Key: "debounce_ms", Category: "動画・プレビュー",
		Label: "連打のときにプレビューを待つ時間 (ミリ秒)", Desc: "カーソルを続けて動かしているあいだは、止まるまでこの時間だけプレビューの読み込みを待ち、通り過ぎた項目は読まない。1 回だけ動かしたときは待たない (0 で待たない、0..1000、既定: 80)", Kind: optInt, MinInt: 0, MaxInt: 1000,
		getInt: func(c *AppConfig) *int { return &c.Preview.DebounceMs },
	},
	{
		Table: "preview", Key: "keep_while_moving", Category: "動画・プレビュー",
		Label: "動かしている間はプレビューを替えない", Desc: "カーソルを続けて動かしている間 (前の移動から debounce_ms 以内) は前のプレビューを出したままにし (1 行目だけ今の項目を出す)、止まってから 1 回だけ描き直す。画面を書き直す量が減る (RDP で特に効く)。false で動かすたびに替える (既定: true)", Kind: optBool,
		getBool: func(c *AppConfig) *bool { return &c.Preview.KeepWhileMoving },
	},
	{
		Table: "preview", Key: "use_wic", Category: "動画・プレビュー",
		Label: "Windows の画像の機能 (WIC) で読む", Desc: "Windows で、大きな JPEG・PNG の画像を WIC で読む。JPEG は表示に要る大きさまで縮小しながら読むので、写真の表示・サムネイルが速くなる。読めない画像はGo の復号で読む。false で Go の復号だけ (Windows 以外では効かない。既定: true)", Kind: optBool,
		getBool: func(c *AppConfig) *bool { return &c.Preview.UseWIC },
	},
	{
		Table: "preview", Key: "thumb_disk_cache", Category: "動画・プレビュー",
		Label: "サムネイルをディスクに保存する", Desc: "作ったサムネイルを、この PC のキャッシュのフォルダ (Windows は %LOCALAPPDATA%/nyancli/thumbs) に保存し、同じフォルダを開き直したときにすぐ出す。元のファイルの更新日時・大きさが変わったら作り直す。手元のファイルだけで、リモート・アーカイブの中は保存しない (既定: true)", Kind: optBool,
		getBool: func(c *AppConfig) *bool { return &c.Preview.ThumbDiskCache },
	},
	{
		Table: "preview", Key: "thumb_disk_mb", Category: "動画・プレビュー",
		Label: "保存するサムネイルの上限 (MB)", Desc: "ディスクに保存するサムネイルの合計の上限。超えたら、使っていない古いものから消す (16..16384、既定: 256)", Kind: optInt, MinInt: 16, MaxInt: 16384,
		getInt: func(c *AppConfig) *int { return &c.Preview.ThumbDiskMB },
	},
	{
		Table: "preview", Key: "video_thumb_mb", Category: "動画・プレビュー",
		Label: "動画のサムネイルのキャッシュの上限 (MB)", Desc: "動画のサムネイル・タイル (state/video-thumb-cache) の合計の上限。超えたら、使っていない古いもの (直近 10 分に使ったものは除く) から 8 割まで消す。消したものは次に開いたときに作り直す (16..16384、既定: 256)", Kind: optInt, MinInt: 16, MaxInt: 16384,
		getInt: func(c *AppConfig) *int { return &c.Preview.VideoThumbMB },
	},
	{
		Table: "preview", Key: "image_meta", Category: "動画・プレビュー",
		Label: "画像のメタ情報", Desc: "画像をプレビューするときの情報 (形式・EXIF・テキスト・生成 AI の情報) の表示。on: 画像の下に出す、only: 情報だけ、off: 出さない。ToggleImageMeta (Alt+Shift+M) でその場で切り替え (既定: on)", Kind: optEnum,
		Choices: []optChoice{{Value: "on", Label: "on (画像と情報)"}, {Value: "only", Label: "only (情報だけ)"}, {Value: "off", Label: "off (出さない)"}},
		getStr:  func(c *AppConfig) *string { return &c.Preview.ImageMeta },
	},
	{
		Table: "preview", Key: "image_meta_pct", Category: "動画・プレビュー",
		Label: "メタ情報の場所の割合 (%)", Desc: "プレビュー欄のうち、画像の下に情報の場所として残す高さの割合。画像には 8 行以上を残し、欄が低い (12 行未満) ときは画像だけ (20..70、既定: 40)", Kind: optInt, MinInt: 20, MaxInt: 70,
		getInt: func(c *AppConfig) *int { return &c.Preview.ImageMetaPct },
	},

	// --- 外部ツール ([external]) ---
	{
		Table: "external", Key: "text_editor", Category: "外部ツール",
		Label: "テキストエディタ", Desc: "空なら NYANCLI_EDITOR -> VISUAL -> EDITOR -> nvim -> OS既定 の順で自動解決", Kind: optStr,
		Comment: "text_editor の解決順: NYANCLI_EDITOR -> text_editor -> VISUAL -> EDITOR -> nvim -> OS既定",
		getStr:  func(c *AppConfig) *string { return &c.External.TextEditor },
	},
	{
		Table: "external", Key: "text_editor_args", Category: "外部ツール",
		Label: "エディタ引数テンプレート", Desc: "エディタへ渡す引数一覧 ($F=ファイルパス, $L=行番号)", Kind: optStrList,
		getSlice: func(c *AppConfig) *[]string { return &c.External.TextEditorArgs },
	},
	{
		Table: "external", Key: "text_editor_terminal", Category: "外部ツール",
		Label: "端末エディタとして開くか", Desc: "未指定(自動判定) / true(同じ端末で開く) / false(GUI別プロセス)", Kind: optTriBool,
		DumpNote:   "true: 端末エディタ, false: GUI 別プロセス (省略時=自動)",
		getTriBool: func(c *AppConfig) **bool { return &c.External.TextEditorTerminal },
	},
	{
		Table: "external", Key: "git_exe", Category: "外部ツール",
		Label: "Git コマンド", Desc: "ブランチ・状態取得に使う git のコマンド名またはフルパス", Kind: optStr,
		getStr: func(c *AppConfig) *string { return &c.External.GitExe },
	},
	{
		Table: "external", Key: "grep_exe", Category: "外部ツール",
		Label: "高速検索 (rg) コマンド", Desc: "テキスト検索に使う ripgrep (rg) のコマンド名またはフルパス", Kind: optStr,
		getStr: func(c *AppConfig) *string { return &c.External.GrepExe },
	},
	{
		Table: "external", Key: "migemo_dict", Category: "外部ツール",
		Label: "C/Migemo 辞書パス", Desc: "ローマ字日本語検索用の migemo-dict ファイルパス", Kind: optStr,
		getStr: func(c *AppConfig) *string { return &c.External.MigemoDict },
	},
	{
		Table: "external", Key: "ffprobe_exe", Category: "外部ツール",
		Label: "ffprobe 実行ファイル", Desc: "動画情報・再生時間取得に使う ffprobe のパス (空なら PATH から自動検索)", Kind: optStr,
		getStr: func(c *AppConfig) *string { return &c.External.FfprobeExe },
	},
	{
		Table: "external", Key: "ffmpeg_exe", Category: "外部ツール",
		Label: "ffmpeg 実行ファイル", Desc: "動画の代表フレーム切り出しに使う ffmpeg のパス (空なら PATH から自動検索)", Kind: optStr,
		getStr: func(c *AppConfig) *string { return &c.External.FfmpegExe },
	},
	{
		Table: "external", Key: "mpv_exe", Category: "外部ツール",
		Label: "mpv 実行ファイル", Desc: "その場再生に使う mpv のパス (空なら PATH から自動検索)", Kind: optStr,
		getStr: func(c *AppConfig) *string { return &c.External.MpvExe },
	},
	{
		Table: "external", Key: "mpv_vo", Category: "外部ツール",
		Label: "mpv 映像出力方式 (vo)", Desc: "その場動画再生で mpv に渡す映像バックエンド", Kind: optEnum,
		DumpNote: `"kitty" | "tct" | "sixel"`,
		Choices: []optChoice{
			{Value: "kitty", Label: "kitty (Kitty graphics 高精細・推奨)"},
			{Value: "tct", Label: "tct (端末カラー文字フォールバック)"},
			{Value: "sixel", Label: "sixel (Sixel graphics)"},
		},
		getStr: func(c *AppConfig) *string { return &c.External.MpvVO },
	},
	{
		Table: "external", Key: "sevenzip_exe", Category: "外部ツール",
		Label: "7-Zip (7z) 実行ファイル", Desc: "7z / rar / lzh / tar.zst 等に使う 7z のパス (空なら PATH から自動検索)", Kind: optStr,
		getStr: func(c *AppConfig) *string { return &c.External.SevenZipExe },
	},
	{
		Table: "external", Key: "shell", Category: "外部ツール",
		Label: "コンソール用シェル", Desc: "コンソール起動時に使うシェル (空なら自動: Windows=pwsh->cmd.exe / Unix=$SHELL->sh)", Kind: optStr,
		DumpNote: `例: "pwsh", "powershell", "cmd.exe", "bash", "zsh"`,
		getStr:   func(c *AppConfig) *string { return &c.External.Shell },
	},
	{
		Table: "external", Key: "cmd_timeout_sec", Category: "外部ツール",
		Label: "外部コマンドのタイムアウト (秒)", Desc: "7z / rg / ssh / git / 外部ツール等の既定タイムアウト (秒、1..3600、既定: 60)", Kind: optInt, MinInt: 1, MaxInt: 3600,
		getInt: func(c *AppConfig) *int { return &c.External.CmdTimeoutSec },
	},
	{
		Table: "viewer", Key: "open_json_xml", Category: "表示・列",
		Label: "JSON / XML を開く既定表示", Desc: "Enter (OpenStandard) で .json / .xml を開くときの既定形式", Kind: optEnum,
		DumpNote: `"text" | "tree"`,
		Choices: []optChoice{
			{Value: "text", Label: "text (通常のテキストビューアで開く・既定)"},
			{Value: "tree", Label: "tree (JsonViewer / XmlViewer の構造ツリーで開く)"},
		},
		getStr: func(c *AppConfig) *string { return &c.Viewer.OpenJsonXml },
	},
	{
		Table: "viewer", Key: "default_tab_width", Category: "表示・列",
		Label: "ビューア既定タブ幅", Desc: "テキストビューアでタブ (\\t) を展開する既定の幅 (1..16)", Kind: optInt, MinInt: 1, MaxInt: 16,
		getInt: func(c *AppConfig) *int { return &c.Viewer.DefaultTabWidth },
	},

	// --- イベント ([events]) ---
	{
		Table: "events", Key: "on_app_start", Category: "イベント",
		Label: "起動時 (OnAppStart)", Desc: "ファイラー起動直後に実行する ExeCommands / :@ファイル名", Kind: optStr,
		getStr: func(c *AppConfig) *string { return &c.Events.OnAppStart },
	},
	{
		Table: "events", Key: "on_app_close", Category: "イベント",
		Label: "終了時 (OnAppClose)", Desc: "ファイラー終了直前に実行する ExeCommands / :@ファイル名", Kind: optStr,
		getStr: func(c *AppConfig) *string { return &c.Events.OnAppClose },
	},
	{
		Table: "events", Key: "on_cur_change", Category: "イベント",
		Label: "フォルダ変更 (OnCurChange)", Desc: "カレントディレクトリ変更後に実行する ExeCommands", Kind: optStr,
		getStr: func(c *AppConfig) *string { return &c.Events.OnCurChange },
	},
	{
		Table: "events", Key: "on_tab_change", Category: "イベント",
		Label: "タブ切替 (OnTabChange)", Desc: "別のタブへ切り替えた直後に実行する ExeCommands", Kind: optStr,
		getStr: func(c *AppConfig) *string { return &c.Events.OnTabChange },
	},
	{
		Table: "events", Key: "on_find_opend", Category: "イベント",
		Label: "検索結果表示 (OnFindOpend)", Desc: "検索結果リストを表示した直後に実行する ExeCommands", Kind: optStr,
		getStr: func(c *AppConfig) *string { return &c.Events.OnFindOpend },
	},
	{
		Table: "events", Key: "on_tv_opened", Category: "イベント",
		Label: "テキストビューア開始 (OnTvOpened)", Desc: "テキストビューアを開いた直後に実行する ExeCommands", Kind: optStr,
		getStr: func(c *AppConfig) *string { return &c.Events.OnTvOpened },
	},
	{
		Table: "events", Key: "on_tv_closed", Category: "イベント",
		Label: "テキストビューア終了 (OnTvClosed)", Desc: "テキストビューアを閉じた直後に実行する ExeCommands", Kind: optStr,
		getStr: func(c *AppConfig) *string { return &c.Events.OnTvClosed },
	},
	{
		Table: "events", Key: "on_iv_opened", Category: "イベント",
		Label: "イメージビューア開始 (OnIvOpened)", Desc: "イメージビューアを開いた直後に実行する ExeCommands", Kind: optStr,
		getStr: func(c *AppConfig) *string { return &c.Events.OnIvOpened },
	},
	{
		Table: "events", Key: "on_iv_closed", Category: "イベント",
		Label: "イメージビューア終了 (OnIvClosed)", Desc: "イメージビューアを閉じた直後に実行する ExeCommands", Kind: optStr,
		getStr: func(c *AppConfig) *string { return &c.Events.OnIvClosed },
	},
	{
		Table: "events", Key: "on_arc_opend", Category: "イベント",
		Label: "アーカイブ閲覧開始 (OnArcOpend)", Desc: "アーカイブ仮想フォルダを開いた直後に実行する ExeCommands", Kind: optStr,
		getStr: func(c *AppConfig) *string { return &c.Events.OnArcOpend },
	},
}

func initDefaultSources() map[string]string {
	m := make(map[string]string, len(optionSchemas))
	for _, sp := range optionSchemas {
		m[sp.ID()] = "default"
	}
	return m
}

func findOptionSpec(table, key string) (optionSpec, bool) {
	for _, sp := range optionSchemas {
		if sp.Table == table && sp.Key == key {
			return sp, true
		}
	}
	return optionSpec{}, false
}

func parsePositiveDuration(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, fmt.Errorf("空の時間は指定できません (例: 5s)")
	}
	// 純粋な数値は秒として扱うと親切だが、出力は正規化 "Xs" にする
	if f, err := strconv.ParseFloat(s, 64); err == nil {
		if f < 0 {
			return 0, fmt.Errorf("負の時間は指定できません: %s", s)
		}
		return time.Duration(f * float64(time.Second)), nil
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, fmt.Errorf("時間書式が不正 (%q): 例 5s, 1500ms, 0s", s)
	}
	if d < 0 {
		return 0, fmt.Errorf("負の時間は指定できません: %s", s)
	}
	return d, nil
}

func normalizeMultiSet(choices []optChoice, vals []string) ([]string, error) {
	allowed := make(map[string]bool, len(choices))
	order := make(map[string]int, len(choices))
	for i, ch := range choices {
		allowed[ch.Value] = true
		order[ch.Value] = i
	}
	seen := map[string]bool{}
	var out []string
	for _, v := range vals {
		k := strings.ToLower(strings.TrimSpace(v))
		if k == "" {
			continue
		}
		if !allowed[k] {
			var valid []string
			for _, ch := range choices {
				valid = append(valid, ch.Value)
			}
			return nil, fmt.Errorf("未定義の選択値 %q (有効: %s)", v, strings.Join(valid, ", "))
		}
		if !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	// 定義順・または指定順を保つため、重複だけ除いた指定順にする (並びはそのまま保持)
	_ = order
	return out, nil
}

func (s optionSpec) applyTOMLValue(c *AppConfig, raw any) bool {
	if c == nil {
		return false
	}
	switch s.Kind {
	case optBool:
		b, ok := raw.(bool)
		if !ok {
			return false
		}
		*s.getBool(c) = b
		return true
	case optInt:
		n, ok := raw.(int)
		if !ok {
			return false
		}
		if s.MinInt > 0 && n < s.MinInt {
			return false
		}
		if s.MaxInt > 0 && n > s.MaxInt {
			return false
		}
		*s.getInt(c) = n
		return true
	case optStr:
		switch v := raw.(type) {
		case string:
			*s.getStr(c) = v
			return true
		default:
			return false
		}
	case optEnum:
		str, ok := raw.(string)
		if !ok {
			return false
		}
		norm, err := s.validateEnum(str)
		if err != nil {
			return false
		}
		*s.getStr(c) = norm
		return true
	case optDuration:
		str, ok := raw.(string)
		if !ok {
			return false
		}
		if _, err := parsePositiveDuration(str); err != nil {
			return false
		}
		*s.getStr(c) = strings.TrimSpace(str)
		return true
	case optStrList:
		ss, ok := raw.([]string)
		if !ok {
			return false
		}
		*s.getSlice(c) = append([]string(nil), ss...)
		return true
	case optMultiSet:
		ss, ok := raw.([]string)
		if !ok {
			return false
		}
		norm, err := normalizeMultiSet(s.Choices, ss)
		if err != nil {
			return false
		}
		*s.getSlice(c) = norm
		return true
	case optTriBool:
		b, ok := raw.(bool)
		if !ok {
			return false
		}
		bv := b
		*s.getTriBool(c) = &bv
		return true
	}
	return false
}

func (s optionSpec) validateEnum(val string) (string, error) {
	v := strings.TrimSpace(val)
	for _, ch := range s.Choices {
		if strings.EqualFold(v, ch.Value) {
			return ch.Value, nil
		}
	}
	// left_sort / right_sort 用の別名互換
	if s.Table == "layout" && (s.Key == "left_sort" || s.Key == "right_sort") {
		switch strings.ToLower(v) {
		case "natural", "name", "ext", "mtime", "date_desc", "date_asc", "size":
			return parseSortCanonName(v), nil
		}
	}
	var valid []string
	for _, ch := range s.Choices {
		valid = append(valid, ch.Value)
	}
	return "", fmt.Errorf("未定義の選択値 %q (有効: %s)", val, strings.Join(valid, ", "))
}

func parseSortCanonName(s string) string {
	switch parseSortMode(s) {
	case SortNameNatural:
		return "name_natural"
	case SortNameAsc:
		return "name_asc"
	case SortNameDesc:
		return "name_desc"
	case SortExtAsc:
		return "ext_asc"
	case SortMtimeDesc:
		return "mtime_desc"
	case SortMtimeAsc:
		return "mtime_asc"
	case SortSizeDesc:
		return "size_desc"
	case SortSizeAsc:
		return "size_asc"
	case SortNone:
		return "none"
	default:
		return "name_natural"
	}
}

// applySchemaTables は optionSchemas に従って TOML テーブルから値を読み込み、出典 (Sources) を記録する。
func applySchemaTables(c *AppConfig, doc *tomlDoc, source string) {
	if c == nil || doc == nil {
		return
	}
	if c.Sources == nil {
		c.Sources = initDefaultSources()
	}
	for _, sp := range optionSchemas {
		tbl := doc.Tables[sp.Table]
		if tbl == nil {
			continue
		}
		raw, ok := tbl[sp.Key]
		if !ok {
			continue
		}
		if sp.applyTOMLValue(c, raw) {
			c.Sources[sp.ID()] = source
		}
	}
	if colTbl := doc.Tables["color"]; colTbl != nil {
		if c.ColorOverrides == nil {
			c.ColorOverrides = map[string]string{}
		}
		for k, v := range colTbl {
			if s, ok := v.(string); ok && s != "" {
				c.ColorOverrides[k] = s
			}
		}
	}
}

func (s optionSpec) formatValue(c *AppConfig) string {
	switch s.Kind {
	case optBool:
		if *s.getBool(c) {
			return "true"
		}
		return "false"
	case optInt:
		return strconv.Itoa(*s.getInt(c))
	case optStr, optEnum, optDuration:
		return *s.getStr(c)
	case optStrList, optMultiSet:
		ss := *s.getSlice(c)
		if len(ss) == 0 {
			return "(なし)"
		}
		return strings.Join(ss, ", ")
	case optTriBool:
		pb := *s.getTriBool(c)
		if pb == nil {
			return "(自動)"
		}
		if *pb {
			return "true (端末)"
		}
		return "false (GUI)"
	}
	return ""
}

func (s optionSpec) editInitialValue(c *AppConfig) string {
	switch s.Kind {
	case optStrList, optMultiSet:
		return strings.Join(*s.getSlice(c), ", ")
	case optTriBool:
		pb := *s.getTriBool(c)
		if pb == nil {
			return ""
		}
		if *pb {
			return "true"
		}
		return "false"
	default:
		return s.formatValue(c)
	}
}

func (s optionSpec) parseAndSetInput(c *AppConfig, raw string) (tomlVal string, isClearLocal bool, err error) {
	raw = strings.TrimSpace(raw)
	switch s.Kind {
	case optBool:
		switch strings.ToLower(raw) {
		case "true", "on", "yes", "1":
			*s.getBool(c) = true
			return "true", false, nil
		case "false", "off", "no", "0":
			*s.getBool(c) = false
			return "false", false, nil
		default:
			return "", false, fmt.Errorf("true / false を指定してください: %q", raw)
		}
	case optInt:
		n, convErr := strconv.Atoi(raw)
		if convErr != nil {
			return "", false, fmt.Errorf("整数を入力してください: %q", raw)
		}
		if s.MinInt > 0 && n < s.MinInt {
			return "", false, fmt.Errorf("%d 以上を指定してください", s.MinInt)
		}
		if s.MaxInt > 0 && n > s.MaxInt {
			return "", false, fmt.Errorf("%d 以下を指定してください", s.MaxInt)
		}
		*s.getInt(c) = n
		return strconv.Itoa(n), false, nil
	case optStr:
		*s.getStr(c) = raw
		return tomlQuote(raw), false, nil
	case optEnum:
		norm, enumErr := s.validateEnum(raw)
		if enumErr != nil {
			return "", false, enumErr
		}
		*s.getStr(c) = norm
		return tomlQuote(norm), false, nil
	case optDuration:
		d, durErr := parsePositiveDuration(raw)
		if durErr != nil {
			return "", false, durErr
		}
		// ユーザー表記 ("5s", "1500ms") を保ちつつ、純数値なら "Xs" へ
		norm := raw
		if _, fErr := strconv.ParseFloat(raw, 64); fErr == nil {
			norm = d.String()
		}
		*s.getStr(c) = norm
		return tomlQuote(norm), false, nil
	case optStrList:
		parts := splitCommaList(raw)
		*s.getSlice(c) = parts
		return formatTOMLStrArray(parts), false, nil
	case optMultiSet:
		parts := splitCommaList(raw)
		norm, setErr := normalizeMultiSet(s.Choices, parts)
		if setErr != nil {
			return "", false, setErr
		}
		*s.getSlice(c) = norm
		return formatTOMLStrArray(norm), false, nil
	case optTriBool:
		switch strings.ToLower(raw) {
		case "", "auto", "nil":
			*s.getTriBool(c) = nil
			return "", true, nil
		case "true", "on", "yes", "1":
			bv := true
			*s.getTriBool(c) = &bv
			return "true", false, nil
		case "false", "off", "no", "0":
			bv := false
			*s.getTriBool(c) = &bv
			return "false", false, nil
		default:
			return "", false, fmt.Errorf("auto(空) / true / false を指定してください: %q", raw)
		}
	}
	return "", false, fmt.Errorf("未対応の型")
}

func (s optionSpec) formatTOMLValueFromConfig(c *AppConfig) (string, bool) {
	switch s.Kind {
	case optBool:
		if *s.getBool(c) {
			return "true", false
		}
		return "false", false
	case optInt:
		return strconv.Itoa(*s.getInt(c)), false
	case optStr, optEnum, optDuration:
		return tomlQuote(*s.getStr(c)), false
	case optStrList, optMultiSet:
		return formatTOMLStrArray(*s.getSlice(c)), false
	case optTriBool:
		pb := *s.getTriBool(c)
		if pb == nil {
			return "", true
		}
		if *pb {
			return "true", false
		}
		return "false", false
	}
	return "", true
}

func splitCommaList(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	var out []string
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func formatTOMLStrArray(vals []string) string {
	if len(vals) == 0 {
		return "[]"
	}
	quoted := make([]string, len(vals))
	for i, v := range vals {
		quoted[i] = tomlQuote(v)
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}

func sourceBadge(src string) string {
	switch src {
	case "local":
		return "local"
	case "config":
		return "config"
	case "cli":
		return "cli"
	default:
		return "既定"
	}
}

// buildDefaultFilerTOMLFromSchema は optionSchemas を単一のソースとして --dump-config 用 TOML を組み立てる。
func buildDefaultFilerTOMLFromSchema() string {
	cfg := defaultAppConfig()
	var sb strings.Builder
	sb.WriteString("# NyanCLI の設定ファイル (nyancli.toml)\n")
	sb.WriteString("# 置き場所: 設定のフォルダ (nyancli --env の home。Windows は %APPDATA%\\nyancli、Linux は ~/.config/nyancli、macOS は ~/Library/Application Support/nyancli)\n\n")

	tableOrder := []string{"general", "layout", "colors", "preview", "viewer", "external", "events", "rdp", "gui"}
	for _, tbl := range tableOrder {
		sb.WriteString("[" + tbl + "]\n")
		var specs []optionSpec
		maxLen := 0
		for _, sp := range optionSchemas {
			if sp.Table == tbl {
				specs = append(specs, sp)
				if len(sp.Key) > maxLen {
					maxLen = len(sp.Key)
				}
			}
		}
		for _, sp := range specs {
			if sp.Comment != "" {
				sb.WriteString("# " + sp.Comment + "\n")
			}
			pad := strings.Repeat(" ", maxLen-len(sp.Key))
			val, isCommented := sp.formatTOMLValueFromConfig(cfg)
			if isCommented && sp.Key == "text_editor_terminal" {
				sb.WriteString(fmt.Sprintf("# %s%s = true # %s\n", sp.Key, pad, sp.DumpNote))
				continue
			}
			note := ""
			if sp.DumpNote != "" {
				note = " # " + sp.DumpNote
			}
			sb.WriteString(fmt.Sprintf("%s%s = %s%s\n", sp.Key, pad, val, note))
		}
		sb.WriteString("\n")
	}

	sb.WriteString("[[reg_dirs]]\nkey = \"H\"\nlabel = \"ホーム\"\npath = \"~\"\n\n")
	sb.WriteString("[[path_masks]]\nkey = \"A\"\nlabel = \"マスク解除\"\nmask = \"*\"\n\n")
	sb.WriteString("[context_menu]\n# disable = [\"Move\", \"CompleteDelete\"]\n# [[context_menu.items]]\n# label = \"マーク登録\"\n# cmd = \"VimMarkSet\"\n# when = \"all\" # all | file | dir | image | text | zip | in_zip | local | remote\n\n")

	for _, m := range []Mode{ModeFiler, ModeIncSearch, ModeTextViewer, ModeImageViewer, ModeLogTask} {
		sb.WriteString(fmt.Sprintf("[keys.%s]\n", m.String()))
		entries := cfg.Keys.Entries(m, nil)
		for _, e := range entries {
			sb.WriteString(fmt.Sprintf("%s = %s\n", tomlQuote(e.Canon), tomlQuote(e.Cmd)))
		}
		sb.WriteString("\n")
	}
	return sb.String()
}

// localConfigPatch は state/nyancli.local.toml への差分適用を表す。
type localConfigPatch struct {
	SetScalars map[string]string          // "table.key" -> formatted TOML literal
	DelScalars map[string]bool            // "table.key" -> true
	SetKeys    map[Mode]map[string]string // mode -> keySpec -> rawCmd
	DelKeys    map[Mode]map[string]bool   // mode -> keySpec -> true
}

func (p localConfigPatch) sectionActions(section string) (sets map[string]string, dels map[string]bool) {
	if strings.HasPrefix(section, "keys.") {
		mName := strings.TrimPrefix(section, "keys.")
		if m, ok := parseModeStr(mName); ok {
			if sm := p.SetKeys[m]; len(sm) > 0 {
				sets = make(map[string]string, len(sm))
				for k, v := range sm {
					sets[k] = tomlQuote(v)
				}
			}
			if dm := p.DelKeys[m]; len(dm) > 0 {
				dels = dm
			}
		}
		return sets, dels
	}
	for id, v := range p.SetScalars {
		if tbl, key, ok := strings.Cut(id, "."); ok && tbl == section {
			if sets == nil {
				sets = map[string]string{}
			}
			sets[key] = v
		}
	}
	for id := range p.DelScalars {
		if tbl, key, ok := strings.Cut(id, "."); ok && tbl == section {
			if dels == nil {
				dels = map[string]bool{}
			}
			dels[key] = true
		}
	}
	return sets, dels
}

func (p localConfigPatch) touchedSections() []string {
	seen := map[string]bool{}
	var sections []string
	add := func(sec string) {
		if !seen[sec] {
			seen[sec] = true
			sections = append(sections, sec)
		}
	}
	for id := range p.SetScalars {
		if tbl, _, ok := strings.Cut(id, "."); ok {
			add(tbl)
		}
	}
	for m, km := range p.SetKeys {
		if len(km) > 0 {
			add("keys." + m.String())
		}
	}
	sort.SliceStable(sections, func(i, j int) bool {
		return sectionSortRank(sections[i]) < sectionSortRank(sections[j])
	})
	return sections
}

func sectionSortRank(sec string) int {
	switch sec {
	case "general":
		return 0
	case "layout":
		return 1
	case "preview":
		return 2
	case "viewer":
		return 3
	case "external":
		return 4
	default:
		return 5
	}
}

func formatTOMLKeyIdent(sec, key string) string {
	if strings.HasPrefix(sec, "keys.") {
		return tomlQuote(key)
	}
	return key
}

// patchTOML は既存の TOML 本文のコメント・空行・他セクションを保ったまま指定された設定値と [keys.*] を更新・削除する。
func patchTOML(src string, patch localConfigPatch) string {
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

	// 各セクションに対する set/del 状態と処理済みキー追跡
	type secWork struct {
		sets    map[string]string
		dels    map[string]bool
		handled map[string]bool
		seen    bool
	}
	workMap := map[string]*secWork{}
	getWork := func(sec string) *secWork {
		if w, ok := workMap[sec]; ok {
			return w
		}
		sets, dels := patch.sectionActions(sec)
		w := &secWork{sets: sets, dels: dels, handled: map[string]bool{}}
		workMap[sec] = w
		return w
	}

	var out []string
	curSec := ""
	inArrayTable := false
	skippingMulti := false
	multiBuf := ""

	flushRemainingSets := func(sec string) {
		if sec == "" {
			return
		}
		w := getWork(sec)
		if len(w.sets) == 0 {
			return
		}
		keys := make([]string, 0, len(w.sets))
		for k := range w.sets {
			if !w.handled[k] {
				keys = append(keys, k)
			}
		}
		sort.Strings(keys)
		if len(keys) == 0 {
			return
		}
		// 末尾の空行を一時的に抜いて、キー追加後に戻す
		var trailingBlank []string
		for len(out) > 0 && strings.TrimSpace(out[len(out)-1]) == "" {
			trailingBlank = append(trailingBlank, out[len(out)-1])
			out = out[:len(out)-1]
		}
		for _, k := range keys {
			out = append(out, fmt.Sprintf("%s = %s", formatTOMLKeyIdent(sec, k), w.sets[k]))
			w.handled[k] = true
		}
		out = append(out, trailingBlank...)
	}

	for _, raw := range rawLines {
		clean := strings.TrimSpace(stripTOMLComment(raw))
		if skippingMulti {
			multiBuf += " " + clean
			if tomlArrayClosed(multiBuf) {
				skippingMulti = false
				multiBuf = ""
			}
			continue
		}
		if multiBuf != "" {
			multiBuf += " " + clean
			if tomlArrayClosed(multiBuf) {
				multiBuf = ""
			}
			out = append(out, raw)
			continue
		}

		if strings.HasPrefix(clean, "[[") && strings.HasSuffix(clean, "]]") {
			flushRemainingSets(curSec)
			curSec = ""
			inArrayTable = true
			out = append(out, raw)
			continue
		}
		if strings.HasPrefix(clean, "[") && strings.HasSuffix(clean, "]") {
			flushRemainingSets(curSec)
			inArrayTable = false
			curSec = strings.TrimSpace(clean[1 : len(clean)-1])
			getWork(curSec).seen = true
			out = append(out, raw)
			continue
		}

		if !inArrayTable && curSec != "" {
			if rawKey, valPart, ok := splitTOMLKeyVal(clean); ok {
				if key, kErr := parseTOMLKey(rawKey); kErr == nil {
					w := getWork(curSec)
					isMultiOpen := strings.HasPrefix(strings.TrimSpace(valPart), "[") && !tomlArrayClosed(valPart)
					if newVal, hasSet := w.sets[key]; hasSet {
						w.handled[key] = true
						if isMultiOpen {
							skippingMulti = true
							multiBuf = valPart
						}
						// 行末コメントがあれば保つ
						commentSuffix := extractLineComment(raw)
						out = append(out, fmt.Sprintf("%s = %s%s", formatTOMLKeyIdent(curSec, key), newVal, commentSuffix))
						continue
					}
					if w.dels[key] {
						if isMultiOpen {
							skippingMulti = true
							multiBuf = valPart
						}
						continue
					}
					if isMultiOpen {
						multiBuf = valPart
					}
				}
			}
		} else if _, valPart, ok := splitTOMLKeyVal(clean); ok {
			rv := strings.TrimSpace(valPart)
			if strings.HasPrefix(rv, "[") && !tomlArrayClosed(rv) {
				multiBuf = rv
			}
		}

		out = append(out, raw)
	}
	flushRemainingSets(curSec)

	// ファイル内に存在しなかったセクションを末尾に追記
	for _, sec := range patch.touchedSections() {
		w := getWork(sec)
		if w.seen {
			continue
		}
		var keys []string
		for k := range w.sets {
			if !w.handled[k] {
				keys = append(keys, k)
			}
		}
		if len(keys) == 0 {
			continue
		}
		sort.Strings(keys)
		for len(out) > 0 && strings.TrimSpace(out[len(out)-1]) == "" {
			out = out[:len(out)-1]
		}
		if len(out) > 0 {
			out = append(out, "")
		}
		out = append(out, "["+sec+"]")
		for _, k := range keys {
			out = append(out, fmt.Sprintf("%s = %s", formatTOMLKeyIdent(sec, k), w.sets[k]))
		}
	}

	res := strings.Join(out, eol)
	if res != "" && !strings.HasSuffix(res, eol) {
		res += eol
	}
	if hasBOM {
		return "\xef\xbb\xbf" + res
	}
	return res
}

func extractLineComment(raw string) string {
	stripped := stripTOMLComment(raw)
	if len(stripped) < len(raw) {
		comment := strings.TrimSpace(raw[len(stripped):])
		if comment != "" {
			return " " + comment
		}
	}
	return ""
}

func saveLocalTOMLPatch(localPath string, patch localConfigPatch) error {
	if localPath == "" {
		return fmt.Errorf("保存先パスを特定できない")
	}
	var existing string
	if b, err := os.ReadFile(localPath); err == nil {
		existing = string(b)
	} else if !os.IsNotExist(err) {
		return err
	}
	next := patchTOML(existing, patch)
	if existing == "" && strings.TrimSpace(next) != "" {
		next = "# NyanCLI の上書き設定 (オプション画面・登録ディレクトリの保存先)\n\n" + next
	}
	if _, err := parseTOML(strings.TrimPrefix(next, "\xef\xbb\xbf")); err != nil {
		return fmt.Errorf("保存用 TOML 検証エラー: %w", err)
	}
	return writeAtomicTextFile(localPath, next)
}

func writeAtomicTextFile(dstPath, content string) error {
	dir := filepath.Dir(dstPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "filer.local.*.tmp")
	if err != nil {
		return os.WriteFile(dstPath, []byte(content), 0o644)
	}
	tmpPath := tmp.Name()
	if _, err := tmp.WriteString(content); err != nil {
		tmp.Close()
		os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpPath)
		return err
	}
	return os.Rename(tmpPath, dstPath)
}

// loadLocalKeyTable は state/nyancli.local.toml 内の [keys.<mode>] エントリを読む。
func loadLocalKeyTable(localPath string) map[Mode]map[string]string {
	res := map[Mode]map[string]string{}
	if localPath == "" {
		return res
	}
	b, err := os.ReadFile(localPath)
	if err != nil {
		return res
	}
	doc, err := parseTOML(strings.TrimPrefix(string(b), "\xef\xbb\xbf"))
	if err != nil {
		return res
	}
	for _, modeName := range []string{"F", "S", "V", "I", "L"} {
		tbl := doc.Tables["keys."+modeName]
		if tbl == nil {
			continue
		}
		m, ok := parseModeStr(modeName)
		if !ok {
			continue
		}
		mp := map[string]string{}
		for k, v := range tbl {
			mp[k] = fmt.Sprint(v)
		}
		res[m] = mp
	}
	return res
}

// resolveKeySpecCanon は設定キー表記を正規化する (SELECT+ / ~ 2ストローク対応)。
func normalizeConfigKeySpec(spec string) (string, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return "", fmt.Errorf("キー表記が空です")
	}
	prefix := ""
	if strings.HasPrefix(strings.ToUpper(spec), "SELECT+") {
		prefix = "SELECT+"
		spec = strings.TrimSpace(spec[len("SELECT+"):])
	}
	if k1, k2, ok := splitTwoStroke(spec); ok {
		c1, c2 := normKeySpec(k1), normKeySpec(k2)
		if c1 == "" || c2 == "" {
			return "", fmt.Errorf("2ストロークキー表記が不正: %s", spec)
		}
		return prefix + c1 + "~" + c2, nil
	}
	c := normKeySpec(spec)
	if c == "" {
		return "", fmt.Errorf("キー表記が不正: %s", spec)
	}
	return prefix + c, nil
}
