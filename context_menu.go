package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

// osShellAction は非 Windows OS (macOS / Linux / WSL) で x キー押下時に表示する OS アクション項目。
type osShellAction struct {
	ID      string // open | open_app | open_app_prompt | reveal | quicklook | trash | info | wsl_reveal | wsl_open
	Label   string
	Detail  string
	AppName string   // macOS .app 名や Linux .desktop/コマンド名
	Paths   []string // 対象ローカルパス (slash 区切り)
}

// shellContextOutcome は openNativeShellMenu の結果。
// Windows でネイティブポップアップが完了した場合は Handled=true、
// macOS / Linux / WSL 等で TUI メニューを出す場合は Actions が返る。
type shellContextOutcome struct {
	Handled bool
	Status  string
	Actions []osShellAction
	Targets []string
}

type shellContextMenuMsg struct {
	outcome shellContextOutcome
	err     error
}

type osShellActionDoneMsg struct {
	label string
	info  string
	err   error
	rel   bool
}

// resolveShellMenuTargets はカーソル/選択項目から OS シェルメニュー対象となるローカル実体パス一覧を解決する。
// 実体パスが無い場合 (ZIP 内 / リモート / 存在しない記録項目 / ..) は利用者に表示する理由を返す。
func resolveShellMenuTargets(items []item) (paths []string, reason string) {
	seen := map[string]bool{}
	for _, it := range items {
		if it.kind == itUp {
			continue
		}
		if it.inZip() {
			return nil, "ZIP アーカイブ内の項目には実体パスがないため OS のメニューは出せない (C で取り出してください)"
		}
		if it.remote() {
			return nil, fmt.Sprintf("リモート項目 (%s:%s) にはローカルの実体パスがないため OS のメニューは出せない", it.machine, it.path)
		}
		if it.noEnter || it.path == "" {
			return nil, "実体パスが無いため OS のメニューは出せない"
		}
		np := normLocal(it.path)
		if _, err := os.Lstat(filepath.FromSlash(np)); err != nil {
			return nil, fmt.Sprintf("実体が見つからない (%s): %v", np, err)
		}
		k := np
		if runtime.GOOS == "windows" {
			k = strings.ToLower(np)
		}
		if !seen[k] {
			seen[k] = true
			paths = append(paths, np)
		}
	}
	if len(paths) == 0 {
		return nil, "OS のメニューを出す対象が選ばれていない"
	}
	return paths, ""
}

// buildOSShellActions は macOS / Linux / WSL の環境に応じた OS ファイル操作メニュー項目を組み立てる。
func buildOSShellActions(goos string, paths []string, haveFn func(string) bool, isWSL bool, extraApps []string, mimeType string) []osShellAction {
	var out []osShellAction
	isSingle := len(paths) == 1
	single := ""
	if len(paths) > 0 {
		single = paths[0]
	}

	switch goos {
	case "darwin":
		out = append(out, osShellAction{
			ID:     "open",
			Label:  "既定のアプリで開く",
			Detail: "open",
			Paths:  paths,
		})
		for _, app := range extraApps {
			out = append(out, osShellAction{
				ID:      "open_app",
				Label:   "アプリで開く: " + app,
				Detail:  "open -a " + app,
				AppName: app,
				Paths:   paths,
			})
		}
		out = append(out, osShellAction{
			ID:     "open_app_prompt",
			Label:  "別のアプリ名を指定して開く...",
			Detail: "open -a <アプリ名>",
			Paths:  paths,
		})
		out = append(out, osShellAction{
			ID:     "reveal",
			Label:  "Finder で表示",
			Detail: "open -R",
			Paths:  []string{single},
		})
		out = append(out, osShellAction{
			ID:     "quicklook",
			Label:  "Quick Look でプレビュー",
			Detail: "qlmanage -p",
			Paths:  paths,
		})
		out = append(out, osShellAction{
			ID:     "trash",
			Label:  "ごみ箱へ移動 (Finder)",
			Detail: "osascript / Trash",
			Paths:  paths,
		})
		if isSingle {
			out = append(out, osShellAction{
				ID:     "info",
				Label:  "Finder で情報を見る",
				Detail: "Get Info",
				Paths:  []string{single},
			})
		}
		return out

	case "linux":
		if isWSL {
			if haveFn("explorer.exe") {
				out = append(out, osShellAction{
					ID:     "wsl_reveal",
					Label:  "Windows エクスプローラで表示",
					Detail: "explorer.exe /select",
					Paths:  []string{single},
				})
				out = append(out, osShellAction{
					ID:     "wsl_open",
					Label:  "Windows 側の既定アプリで開く",
					Detail: "explorer.exe (Windows)",
					Paths:  []string{single},
				})
			}
		}
		if haveFn("xdg-open") || haveFn("gio") {
			cmdHint := "xdg-open"
			if !haveFn("xdg-open") {
				cmdHint = "gio open"
			}
			out = append(out, osShellAction{
				ID:     "open",
				Label:  "既定のアプリで開く",
				Detail: cmdHint,
				Paths:  []string{single},
			})
		}
		for _, app := range extraApps {
			out = append(out, osShellAction{
				ID:      "open_app",
				Label:   "アプリで開く: " + app,
				Detail:  app,
				AppName: app,
				Paths:   []string{single},
			})
		}
		if haveFn("xdg-open") || haveFn("gio") || haveFn("dbus-send") {
			out = append(out, osShellAction{
				ID:     "reveal",
				Label:  "ファイルマネージャーで表示",
				Detail: "FileManager1 / 親フォルダ",
				Paths:  []string{single},
			})
		}
		trashHint := "FreeDesktop Trash"
		if haveFn("gio") {
			trashHint = "gio trash"
		}
		out = append(out, osShellAction{
			ID:     "trash",
			Label:  "ごみ箱へ移動",
			Detail: trashHint,
			Paths:  paths,
		})
		detailInfo := "stat / gio info"
		if mimeType != "" {
			detailInfo = "MIME: " + mimeType
		}
		if isSingle {
			out = append(out, osShellAction{
				ID:     "info",
				Label:  "詳細情報を表示",
				Detail: detailInfo,
				Paths:  []string{single},
			})
		}
		return out
	}

	out = append(out, osShellAction{
		ID:     "open",
		Label:  "既定のアプリで開く",
		Detail: "OS 既定コマンド",
		Paths:  []string{single},
	})
	if isSingle {
		out = append(out, osShellAction{
			ID:     "info",
			Label:  "詳細情報を表示",
			Detail: "os.Lstat",
			Paths:  []string{single},
		})
	}
	return out
}

func formatLocalFileInfo(p string) string {
	fi, err := os.Lstat(filepath.FromSlash(p))
	if err != nil {
		return p + ": " + err.Error()
	}
	kind := "ファイル"
	if fi.Mode()&os.ModeSymlink != 0 {
		kind = "リンク"
	} else if fi.IsDir() {
		kind = "フォルダ"
	}
	return fmt.Sprintf("%s | %s | %s | 更新 %s | %s",
		filepath.Base(p), kind, humanSize(fi.Size()), fmtTime(fi.ModTime()), fi.Mode().String())
}

// startShellContextMenu は x キー (ShellContextMenu) の入口。
func (m *model) startShellContextMenu() tea.Cmd {
	ap := m.activePane()
	items := ap.targetItems()
	paths, reason := resolveShellMenuTargets(items)
	if reason != "" {
		m.setStatus(reason, true)
		return nil
	}
	if m.cfg.DryRun {
		label := paths[0]
		if len(paths) > 1 {
			label = fmt.Sprintf("%s 他 %d件", filepath.Base(paths[0]), len(paths)-1)
		}
		m.setStatus(fmt.Sprintf("[dry-run] OS コンテキストメニュー (%s): %s", runtime.GOOS, label), false)
		return nil
	}
	m.setStatus("OS メニュー準備中...", false)
	return func() tea.Msg {
		out, err := openNativeShellMenu(paths)
		return shellContextMenuMsg{outcome: out, err: err}
	}
}

func (m *model) openOSShellMenuOverlay(out shellContextOutcome) {
	if len(out.Actions) == 0 {
		if out.Status != "" {
			m.setStatus(out.Status, false)
		} else {
			m.setStatus("この環境で利用可能な OS メニュー項目がありません", true)
		}
		return
	}
	var items []choiceItem
	for i, a := range out.Actions {
		sc := ""
		if i < 9 {
			sc = fmt.Sprintf("%d", i+1)
		}
		items = append(items, choiceItem{
			Shortcut: sc,
			Label:    a.Label,
			Sub:      a.Detail,
			Payload:  a,
		})
	}
	targetDesc := ""
	if len(out.Targets) == 1 {
		targetDesc = filepath.Base(out.Targets[0])
	} else if len(out.Targets) > 1 {
		targetDesc = fmt.Sprintf("%s 他%d件", filepath.Base(out.Targets[0]), len(out.Targets)-1)
	}
	m.ov = overlayState{
		kind:  ovOSShellMenu,
		title: fmt.Sprintf("OS メニュー (%s): %s  (1-9/Enter:実行  j/k:移動  Esc:閉じる)", runtime.GOOS, targetDesc),
		items: items,
	}
}

// --- Shift+X: ファイラー内コンテキストメニュー (ContextMenu) ---

type ctxMenuSpec struct {
	Label string
	Cmd   string
}

func isLikelyTextItem(it *item, pv *preview) bool {
	if it == nil || it.kind != itFile {
		return false
	}
	if pv != nil && pv.loaded {
		return pv.kind == "text"
	}
	if isImageFile(it.name) || isArchiveFile(it.name) {
		return false
	}
	return binaryExt[strings.ToLower(filepath.Ext(it.name))] == ""
}

func contextTargetKindLabel(ap *PaneState, items []item, cur *item, isText bool) string {
	if len(items) > 1 {
		return fmt.Sprintf("%d件選択中", len(items))
	}
	if cur == nil {
		return "項目なし"
	}
	if cur.kind == itUp {
		return "親フォルダ (..)"
	}
	if cur.inZip() {
		lbl := archiveBadgeLabel(cur.zipArchive)
		if cur.kind == itDir {
			return lbl + "内フォルダ"
		}
		return lbl + "内ファイル"
	}
	if cur.remote() {
		if cur.kind == itDir {
			return "リモートフォルダ"
		}
		return "リモートファイル"
	}
	if cur.kind == itDir {
		if ap != nil && ap.Kind.IsVirtual() {
			return "作業フォルダ"
		}
		return "フォルダ"
	}
	if isArchiveFile(cur.name) {
		return archiveBadgeLabel(cur.name) + "アーカイブ"
	}
	if isImageFile(cur.name) {
		return "画像ファイル"
	}
	if isText {
		return "テキストファイル"
	}
	return "ファイル"
}

func appendConsoleMenuSpecs(add func(string, string), cur *item, inZip bool) {
	add("このフォルダでコンソールを開く", "CommandPrompt")
	if !inZip && cur != nil && cur.kind == itDir && !cur.noEnter && cur.path != "" {
		add("カーソル下のフォルダでコンソールを開く", "CommandPrompt_CR")
	}
}

func (m *model) buildFilerContextSpecs(ap *PaneState, items []item, cur *item, isText bool) []ctxMenuSpec {
	var specs []ctxMenuSpec
	add := func(label, cmd string) {
		specs = append(specs, ctxMenuSpec{Label: label, Cmd: cmd})
	}

	if cur == nil {
		if ap != nil {
			if (ap.Kind == ProvLocal || ap.Kind == ProvRemote) && ap.Dir != "" {
				add("現在のフォルダを登録", "RegDirAdd")
			}
			appendConsoleMenuSpecs(add, nil, ap.Kind == ProvZip)
		}
		return specs
	}
	if cur.kind == itUp {
		add("親フォルダへ移動", "ToParent")
		add("新しいフォルダを作成", "CreateDir")
		if ap != nil && (ap.Kind == ProvLocal || ap.Kind == ProvRemote) && ap.Dir != "" {
			add("現在のフォルダを登録", "RegDirAdd")
		}
		if ap != nil && ap.Kind == ProvLocal {
			add("GREP 文字列検索 (rg / Alt+G)", "Grep")
			add("行数カウント (_LS 一覧)", "CountLines_LS")
			add("拡張子別一覧", "FileExtList")
			add("重複ファイル検索", "FindDuplDlg")
			if ap.GitRoot != "" {
				add("Git 差分を見る (Shift+Ctrl+G)", "GitDiff")
				add("Git 履歴を見る (Ctrl+G)", "GitViewer_CP")
			}
			add("ごみ箱を開く", "OpenTrash")
			add("ごみ箱を空にする", "EmptyTrash")
			if isWindowsOnlyOS() && !isWSLUNCPath(ap.Dir) && !cur.remote() && !cur.inZip() && !isWSLUNCPath(cur.path) {
				add("クリップボードへコピー (Win CF_HDROP)", "CopyToClip")
				add("別のアプリの窓へドラッグ (小窓から)", "DragOut")
				add("クリップボードへ切り取り (Win CF_HDROP)", "CutToClip")
				add("クリップボードから貼り付け (Win CF_HDROP)", "Paste")
				add("ショートカット作成 (.lnk)", "CreateShortcut")
				if cur.kind == itFile {
					add("ハードリンク作成", "CreateHardLink")
				}
				add("Windows プロパティダイアログ", "PropertyDlg")
			}
			add("フォルダ別設定 (.nyancli.toml)", "DotNyanDlg")
		}
		appendConsoleMenuSpecs(add, cur, ap != nil && ap.Kind == ProvZip)
		add("再読込", "ReloadList")
		return specs
	}

	inZip := cur.inZip() || (ap != nil && ap.Kind == ProvZip)
	remote := cur.remote()
	isMulti := len(items) > 1

	switch {
	case inZip:
		lbl := archiveBadgeLabel(cur.zipArchive)
		if cur.kind == itDir {
			add(lbl+" 内フォルダを開く", "OpenStandard")
			add("画像をサムネイル一覧で開く", "ThumbnailEx")
		} else {
			switch {
			case isArchiveFile(cur.name):
				add("入れ子アーカイブを開く", "OpenStandard")
			case isImageFile(cur.name):
				add("イメージビューアで表示", "ImageViewer")
				add("サムネイル一覧で表示", "ThumbnailEx")
			case isText:
				add("テキストビューアで開く", "TextViewer")
			default:
				add("テキスト / HEX ビューアで開く", "TextViewer")
			}
			add("OS のアプリで開く (一時展開)", "OpenByWin")
		}
		add("反対側フォルダへコピー取り出し", "Copy")
		appendConsoleMenuSpecs(add, cur, true)
		add("パスをコピー", "CopyPath")

	case remote:
		if cur.kind == itDir {
			add("フォルダを開く", "OpenStandard")
			if !cur.noEnter && cur.path != "" && cur.machine != "" && !strings.EqualFold(cur.machine, "local") {
				add("このフォルダを登録", "RegDirAdd "+formatRemoteURI(cur.machine, cur.path))
			}
		} else {
			if isImageFile(cur.name) {
				add("イメージビューアで表示", "ImageViewer")
			} else {
				add("テキスト / HEX ビューアで開く", "TextViewer")
			}
			add("OS のアプリで開く (取得後)", "OpenByWin")
			if ap != nil && ap.Kind == ProvRemote && ap.Dir != "" {
				add("現在のフォルダを登録", "RegDirAdd")
			}
		}
		appendConsoleMenuSpecs(add, cur, false)
		add("反対側へコピー", "Copy")
		add("反対側へ移動", "Move")
		add("削除", "Delete")
		add("名前の変更", "RenameDlg")
		add("パスをコピー", "CopyPath")

	case cur.kind == itDir:
		add("フォルダを開く", "OpenStandard")
		if !cur.noEnter && cur.path != "" {
			add("画像をサムネイル一覧で開く", "ThumbnailEx")
			if !cur.remote() && !cur.inZip() {
				add("このフォルダを登録", "RegDirAdd "+cur.path)
			}
		}
		add("OS のアプリ/ファイラーで開く", "OpenByWin")
		if cur.isLink && !cur.remote() && !cur.inZip() {
			add("リンク先を反対側に開く", "LinkToOpp")
		}
		add("親フォルダで表示", "OpenFolder")
		appendConsoleMenuSpecs(add, cur, false)
		if ap != nil && ap.Kind == ProvLocal {
			add("フォルダ容量を計算", "CalcDirSize")
			add("GREP 文字列検索 (rg / Alt+G)", "Grep")
			add("行数カウント (_LS 一覧)", "CountLines_LS")
			add("拡張子別一覧", "FileExtList_CP")
			add("重複ファイル検索", "FindDuplDlg")
			if ap.GitRoot != "" {
				add("Git 履歴を見る (Ctrl+G)", "GitViewer")
				add("Git 差分を見る (Shift+Ctrl+G)", "GitDiff")
			}
		}
		if !cur.noEnter && cur.path != "" {
			add("反対側へコピー", "Copy")
			add("反対側へ移動", "Move")
			add("削除 (ごみ箱/完全)", "Delete")
			add("名前の変更", "RenameDlg")
			add("アーカイブ圧縮 (反対側へ)", "Pack")
			add("パスをコピー", "CopyPath")
		}
		if ap != nil && ap.Kind == ProvLocal {
			add("ごみ箱を開く", "OpenTrash")
			add("ごみ箱を空にする", "EmptyTrash")
			if isWindowsOnlyOS() && !isWSLUNCPath(ap.Dir) && !cur.remote() && !cur.inZip() && !isWSLUNCPath(cur.path) {
				add("クリップボードへコピー (Win CF_HDROP)", "CopyToClip")
				add("別のアプリの窓へドラッグ (小窓から)", "DragOut")
				add("クリップボードへ切り取り (Win CF_HDROP)", "CutToClip")
				add("クリップボードから貼り付け (Win CF_HDROP)", "Paste")
				add("ショートカット作成 (.lnk)", "CreateShortcut")
				if cur.kind == itFile {
					add("ハードリンク作成", "CreateHardLink")
				}
				add("Windows プロパティダイアログ", "PropertyDlg")
			}
			add("フォルダ別設定 (.nyancli.toml)", "DotNyanDlg")
		}
		add("コマンドライン実行 (!cmd)", "ExeCommandLine")
		if !cur.noEnter && cur.path != "" {
			add("OS のコンテキストメニュー", "ShellContextMenu")
		}
		add("オプション設定 (Ctrl+O)", "OptionDlg")

	default: // ローカルファイル (または仮想リストのローカル記録項目)
		if cur.cloudOnly && !cur.remote() && !cur.inZip() {
			add("ダウンロードしてプレビュー (オンラインのみのファイル / Alt+Y)", "CloudFetchPreview")
		}
		switch {
		case isLnkFile(cur.name):
			add("リンク先を開く (フォルダへ移る・ファイルを開く)", "OpenStandard")
			add("リンク先を反対側に開く", "LinkToOpp")
			add("OS のアプリで開く (.lnk をそのまま)", "OpenByWin")
		case isArchiveFile(cur.name):
			lbl := archiveBadgeLabel(cur.name)
			add(lbl+" の中をフォルダのように見る", "OpenStandard")
			add(lbl+" をカレントに展開", "UnPackToCurr_CD2")
			add(lbl+" を反対側へ展開", "UnPack_CD2")
			add(lbl+" をテスト", "TestArchive")
			add(lbl+" の内容一覧", "ListArchive_LS")
			add("OS のアプリで開く", "OpenByWin")
		case isImageFile(cur.name):
			add("イメージビューアで表示", "ImageViewer")
			add("サムネイル一覧で表示", "ThumbnailEx")
			add("テキスト / HEX ビューアで開く", "TextViewer")
			add("OS のアプリで開く", "OpenByWin")
		case isVideoFile(cur.name):
			add("別窓で動画を再生 (mpv / Alt+Shift+O)", "PlayVideo")
			add("その場で動画を再生 (mpv / :PlayVideoInPane)", "PlayVideoInPane")
			add("代表フレームを拡大表示 (Alt+I)", "ImageViewer")
			add("再生時間を計測 (ListDuration)", "ListDuration")
			add("OS のアプリで開く", "OpenByWin")
		case isText:
			add("テキストビューアで開く", "TextViewer")
			add("外部エディタで編集", "FileEdit")
			add("OS のアプリで開く", "OpenByWin")
		default:
			add("OS のアプリで開く", "OpenStandard")
			add("テキスト / HEX ビューアで開く", "TextViewer")
		}
		add("親フォルダで表示", "OpenFolder")
		appendConsoleMenuSpecs(add, cur, false)
		if ap != nil && ap.Kind == ProvLocal {
			if ap.Dir != "" {
				add("現在のフォルダを登録", "RegDirAdd")
			}
			add("GREP 文字列検索 (rg / Alt+G)", "Grep")
			add("行数カウント (_LS 一覧)", "CountLines_LS")
			add("拡張子別一覧", "FileExtList")
			add("重複ファイル検索", "FindDuplDlg")
			if ap.GitRoot != "" {
				add("Git 差分を見る (Shift+Ctrl+G)", "GitDiff")
				add("Git 履歴を見る (Ctrl+G)", "GitViewer_CP")
			}
			add("ごみ箱を開く", "OpenTrash")
			add("ごみ箱を空にする", "EmptyTrash")
			if isWindowsOnlyOS() && !isWSLUNCPath(ap.Dir) && !cur.remote() && !cur.inZip() && !isWSLUNCPath(cur.path) {
				add("クリップボードへコピー (Win CF_HDROP)", "CopyToClip")
				add("別のアプリの窓へドラッグ (小窓から)", "DragOut")
				add("クリップボードへ切り取り (Win CF_HDROP)", "CutToClip")
				add("クリップボードから貼り付け (Win CF_HDROP)", "Paste")
				add("ショートカット作成 (.lnk)", "CreateShortcut")
				if cur.kind == itFile {
					add("ハードリンク作成", "CreateHardLink")
				}
				add("Windows プロパティダイアログ", "PropertyDlg")
			}
			add("フォルダ別設定 (.nyancli.toml)", "DotNyanDlg")
		}
		if !isMulti {
			add("反対側にこのファイルのフォルダを開く", "ItemDirToOpp")
		}
		add("反対側へコピー", "Copy")
		add("反対側へ移動", "Move")
		add("削除 (ごみ箱/完全)", "Delete")
		add("名前の変更", "RenameDlg")
		add("ワークリストへ送る (Shift+W)", "SendToWorkList")
		if ap != nil && ap.Kind == ProvWork {
			add("ワークリスト別名設定 (SetAlias)", "SetAlias")
			add("ワークリスト区切り挿入 (InsSeparator)", "InsSeparator")
			add("ワークリスト上へ移動 (Alt+Up)", "WorkItemUP")
			add("ワークリスト下へ移動 (Alt+Down)", "WorkItemDown")
			add("ワークリストを保存 (SaveWorkList)", "SaveWorkList")
		}
		add("栞を付ける/メモ (Mark_IM)", "Mark_IM")
		add("栞一覧を開く (MarkList)", "MarkList")
		add("タグを設定 (Alt+T)", "SetTag")
		add("タグで検索 (Shift+T)", "FindTag")
		add("アーカイブ圧縮 (反対側へ)", "Pack")
		add("パスをコピー", "CopyPath")
		if ap != nil && ap.Kind == ProvLocal {
			add("ごみ箱を開く", "OpenTrash")
			add("ごみ箱を空にする", "EmptyTrash")
			if isWindowsOnlyOS() && !isWSLUNCPath(ap.Dir) && !cur.remote() && !cur.inZip() && !isWSLUNCPath(cur.path) {
				add("クリップボードへコピー (Win CF_HDROP)", "CopyToClip")
				add("別のアプリの窓へドラッグ (小窓から)", "DragOut")
				add("クリップボードへ切り取り (Win CF_HDROP)", "CutToClip")
				add("クリップボードから貼り付け (Win CF_HDROP)", "Paste")
				add("ショートカット作成 (.lnk)", "CreateShortcut")
				if cur.kind == itFile {
					add("ハードリンク作成", "CreateHardLink")
				}
				add("Windows プロパティダイアログ", "PropertyDlg")
			}
			add("フォルダ別設定 (.nyancli.toml)", "DotNyanDlg")
		}
		add("OS のコンテキストメニュー", "ShellContextMenu")
		add("オプション設定 (Ctrl+O)", "OptionDlg")
	}
	return specs
}

func matchesContextWhen(when string, ap *PaneState, cur *item, isText bool) bool {
	w := strings.TrimSpace(strings.ToLower(when))
	if w == "" || w == "all" || w == "*" {
		return true
	}
	if cur == nil {
		return false
	}
	inZip := cur.inZip() || (ap != nil && ap.Kind == ProvZip)
	for _, tok := range strings.Split(w, ",") {
		tok = strings.TrimSpace(tok)
		if tok == "" {
			continue
		}
		neg := strings.HasPrefix(tok, "!")
		if neg {
			tok = strings.TrimPrefix(tok, "!")
		}
		var matched bool
		switch tok {
		case "all", "*":
			matched = true
		case "file":
			matched = cur.kind == itFile
		case "dir":
			matched = cur.kind == itDir
		case "image":
			matched = cur.kind == itFile && isImageFile(cur.name)
		case "text":
			matched = isText
		case "zip", "arc", "archive":
			matched = cur.kind == itFile && isArchiveFile(cur.name)
		case "in_zip":
			matched = inZip
		case "local":
			matched = !cur.remote() && !inZip
		case "remote":
			matched = cur.remote()
		}
		if neg {
			matched = !matched
		}
		if !matched {
			return false
		}
	}
	return true
}

func shortcutForContextCmd(km *KeyMap, cmdStr string) string {
	if km == nil || cmdStr == "" {
		return ""
	}
	keys := km.KeysForCommand(ModeFiler, cmdStr)
	if len(keys) > 0 {
		return keys[0]
	}
	pipe, err := parseCmdPipeline(cmdStr)
	if err == nil && len(pipe.Calls) == 1 {
		keys = km.KeysForCommand(ModeFiler, pipe.Calls[0].Name)
		if len(keys) > 0 {
			return keys[0]
		}
	}
	return ""
}

func (m *model) buildFilerContextMenu(ap *PaneState) (title string, items []choiceItem) {
	if ap == nil {
		return "コンテキストメニュー", nil
	}
	targets := ap.targetItems()
	cur := ap.currentItem()
	if cur == nil && len(targets) > 0 {
		cur = &targets[0]
	}
	var pv *preview
	if cur != nil {
		pv = m.previews[cur.key()]
	}
	isText := isLikelyTextItem(cur, pv)
	specs := m.buildFilerContextSpecs(ap, targets, cur, isText)

	disabled := map[string]bool{}
	for _, d := range m.appCfg.ContextMenu.Disable {
		d = strings.ToLower(strings.TrimSpace(d))
		if d != "" {
			disabled[d] = true
		}
	}
	isDisabled := func(s ctxMenuSpec) bool {
		if disabled[strings.ToLower(s.Cmd)] || disabled[strings.ToLower(s.Label)] {
			return true
		}
		if pipe, err := parseCmdPipeline(s.Cmd); err == nil && len(pipe.Calls) == 1 {
			if disabled[strings.ToLower(pipe.Calls[0].Name)] {
				return true
			}
		}
		return false
	}

	existingCmd := map[string]bool{}
	for _, s := range specs {
		if isDisabled(s) {
			continue
		}
		existingCmd[strings.ToLower(s.Cmd)] = true
		sc := shortcutForContextCmd(m.appCfg.Keys, s.Cmd)
		items = append(items, choiceItem{
			Shortcut: sc,
			Label:    s.Label,
			Sub:      s.Cmd,
			Payload:  s.Cmd,
		})
	}

	for _, ci := range m.appCfg.ContextMenu.Items {
		if !matchesContextWhen(ci.When, ap, cur, isText) {
			continue
		}
		if disabled[strings.ToLower(ci.Cmd)] || existingCmd[strings.ToLower(ci.Cmd)] {
			continue
		}
		label := ci.Label
		if label == "" {
			if pipe, err := parseCmdPipeline(ci.Cmd); err == nil {
				label = m.reg.DescribePipeline(pipe)
			}
			if label == "" {
				label = ci.Cmd
			}
		}
		sc := shortcutForContextCmd(m.appCfg.Keys, ci.Cmd)
		items = append(items, choiceItem{
			Shortcut: sc,
			Label:    label,
			Sub:      ci.Cmd,
			Tag:      "カスタム",
			Payload:  ci.Cmd,
		})
	}

	kindLabel := contextTargetKindLabel(ap, targets, cur, isText)
	nameDesc := "(なし)"
	if len(targets) > 1 {
		nameDesc = fmt.Sprintf("%s 他 %d件", targets[0].name, len(targets)-1)
	} else if cur != nil {
		nameDesc = cur.name
	}
	title = fmt.Sprintf("操作メニュー [%s]: %s  (j/k:移動  Enter:実行  Esc:閉じる)", kindLabel, nameDesc)
	return title, items
}

func (m *model) openContextMenuOverlay() {
	ap := m.activePane()
	title, items := m.buildFilerContextMenu(ap)
	if len(items) == 0 {
		m.setStatus("この項目に実行できる操作がありません", true)
		return
	}
	m.ov = overlayState{
		kind:  ovContextMenu,
		title: title,
		items: items,
	}
}
