package main

import (
	"fmt"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

func applyToggleParam(cur bool, ctx CmdContext) bool {
	if ctx.HasParam("ON") {
		return true
	}
	if ctx.HasParam("OFF") {
		return false
	}
	return !cur
}

func buildCommandRegistry() *CommandRegistry {
	reg := newCommandRegistry()
	add := func(d CmdDef) { reg.Register(d) }

	// ---- カーソル・ペイン・移動 (F, S, V, I, L) ----
	add(CmdDef{
		Name: "CursorUp", Category: "移動", Desc: "上へ移動 / スクロール",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.cmdCursorMove(-ctx.Count)
		},
	})
	add(CmdDef{
		Name: "CursorDown", Category: "移動", Desc: "下へ移動 / スクロール",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.cmdCursorMove(ctx.Count)
		},
	})
	add(CmdDef{
		Name: "PageUp", Category: "移動", Desc: "1ページ上へ",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.cmdPageMove(-ctx.Count)
		},
	})
	add(CmdDef{
		Name: "PageDown", Category: "移動", Desc: "1ページ下へ",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.cmdPageMove(ctx.Count)
		},
	})
	add(CmdDef{
		Name: "HalfPageUp", Modes: []Mode{ModeTextViewer, ModeFiler}, Category: "移動", Desc: "半ページ上へ",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			if m.mode == ModeTextViewer {
				step := max(1, m.bodyH()/2) * ctx.Count
				m.tv.Scroll = max(0, m.tv.Scroll-step)
				m.tv.CurLine = max(0, m.tv.CurLine-step)
				return nil
			}
			m.pv = max(0, m.pv-max(1, m.bodyH()/4)*ctx.Count)
			return nil
		},
	})
	add(CmdDef{
		Name: "HalfPageDown", Modes: []Mode{ModeTextViewer, ModeFiler}, Category: "移動", Desc: "半ページ下へ",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			if m.mode == ModeTextViewer {
				step := max(1, m.bodyH()/2) * ctx.Count
				m.tv.Scroll = min(max(0, len(m.tv.Lines)-1), m.tv.Scroll+step)
				m.tv.CurLine = min(max(0, len(m.tv.Lines)-1), m.tv.CurLine+step)
				return nil
			}
			m.pv += max(1, m.bodyH()/4) * ctx.Count
			return nil
		},
	})
	add(CmdDef{
		Name: "CursorTop", Category: "移動", Desc: "先頭項目へ移動 (数指定時は行番号)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			if m.mode == ModeLogTask {
				m.logSel = 0
				return nil
			}
			if m.mode == ModeImageViewer {
				if len(m.iv.Items) > 0 {
					if ctx.HasCount {
						m.iv.Index = min(max(0, ctx.Count-1), len(m.iv.Items)-1)
					} else {
						m.iv.Index = 0
					}
					if m.iv.ThumbMode {
						g := m.currentThumbLayout()
						m.iv.adjustThumbScroll(g.Cols, g.VisRows)
					}
				}
				return m.ensurePreview()
			}
			p := m.activePane()
			if ctx.HasCount {
				idx := min(max(0, ctx.Count-1), max(0, len(p.Rows)-1))
				p.setSel(p.nearestItem(idx), m.listHeight())
				return nil
			}
			p.selectEdge(false, m.listHeight())
			return nil
		},
	})
	add(CmdDef{
		Name: "CursorEnd", Category: "移動", Desc: "末尾項目へ移動 (数指定時は行番号)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			if m.mode == ModeLogTask {
				tasks := m.tasks.Snapshot()
				if len(tasks) > 0 {
					m.logSel = len(tasks) - 1
				}
				return nil
			}
			if m.mode == ModeImageViewer {
				if len(m.iv.Items) > 0 {
					if ctx.HasCount {
						m.iv.Index = min(max(0, ctx.Count-1), len(m.iv.Items)-1)
					} else {
						m.iv.Index = len(m.iv.Items) - 1
					}
					if m.iv.ThumbMode {
						g := m.currentThumbLayout()
						m.iv.adjustThumbScroll(g.Cols, g.VisRows)
					}
				}
				return m.ensurePreview()
			}
			p := m.activePane()
			if ctx.HasCount {
				idx := min(max(0, ctx.Count-1), max(0, len(p.Rows)-1))
				p.setSel(p.nearestItem(idx), m.listHeight())
				return nil
			}
			p.selectEdge(true, m.listHeight())
			return nil
		},
	})
	add(CmdDef{
		Name: "ToLeft", Modes: []Mode{ModeFiler}, Category: "2画面", Desc: "左ペインへフォーカス移動",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			m.activeTab().Active = 0
			return m.ensurePreview()
		},
	})
	add(CmdDef{
		Name: "ToRight", Modes: []Mode{ModeFiler}, Category: "2画面", Desc: "右ペインへフォーカス移動",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			m.activeTab().Active = 1
			return m.ensurePreview()
		},
	})
	add(CmdDef{
		Name: "ToOpposite", Modes: []Mode{ModeFiler}, Category: "2画面", Desc: "反対側ペインへフォーカス切替",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			t := m.activeTab()
			t.Active = 1 - t.Active
			return m.ensurePreview()
		},
	})
	add(CmdDef{
		Name: "ToParent", Aliases: []string{"up"}, Modes: []Mode{ModeFiler}, Category: "移動", Desc: "親ディレクトリへ移動",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			var cmd tea.Cmd
			for i := 0; i < ctx.Count; i++ {
				if c := m.goParent(m.activePane()); c != nil {
					cmd = c
				}
			}
			return cmd
		},
	})
	add(CmdDef{
		Name: "ToRoot", Modes: []Mode{ModeFiler}, Category: "移動", Desc: "現在のドライブまたはアーカイブのルートへ移動",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.movePaneToRoot(m.activePane())
		},
	})
	add(CmdDef{
		Name: "ToParentOnLeft", Modes: []Mode{ModeFiler}, Category: "移動", Desc: "左ペインを親ディレクトリへ移動 (_DL/_DP: ルート時はドライブ一覧)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.toParentOnSide(0, ctx.HasParam("DL") || ctx.HasParam("DP"))
		},
	})
	add(CmdDef{
		Name: "ToParentOnRight", Modes: []Mode{ModeFiler}, Category: "移動", Desc: "右ペインを親ディレクトリへ移動 (_DL/_DP: ルート時はドライブ一覧)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.toParentOnSide(1, ctx.HasParam("DL") || ctx.HasParam("DP"))
		},
	})
	add(CmdDef{
		Name: "ChangeOppDir", Modes: []Mode{ModeFiler}, Category: "2画面", Desc: "反対側ペインを指定ディレクトリへ移動",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			if ctx.Arg != "" {
				return m.changePaneDirByPath(m.oppositePane(), ctx.Arg)
			}
			return m.openDestInputOverlay("反対側ペインのフォルダ変更 (ChangeOppDir)", "変更先: ", m.oppositePane().DisplayURI(), inpChangeOppDir, nil)
		},
	})
	add(CmdDef{
		Name: "CsrDirToOpp", Modes: []Mode{ModeFiler}, Category: "2画面", Desc: "カーソル位置のフォルダを反対側ペインに開く (_TO で反対側へフォーカス移動)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.csrDirToOpp(ctx.HasParam("TO"))
		},
	})
	add(CmdDef{
		Name: "NextSameName", Modes: []Mode{ModeFiler, ModeImageViewer}, Category: "移動", Desc: "拡張子を除いた同じ名前の次の項目へ移動", Repeatable: true,
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.nextSameName(ctx.Count)
		},
	})
	add(CmdDef{
		Name: "ChangeDir", Aliases: []string{"cd"}, Modes: []Mode{ModeFiler}, Category: "移動", Desc: "指定パス/URIへ移動",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			if ctx.Arg == "" {
				// 引数なしはパス欄の編集 (InputDir)
				return m.startPathEdit(-1)
			}
			arg := m.expandMacros(ctx.Arg)
			switch arg {
			case "@work":
				return m.openOrToggleWorkList(false, false, false)
			}
			if strings.HasPrefix(arg, "@work:") {
				return m.loadWorkListByArg(strings.TrimPrefix(arg, "@work:"))
			}
			if arg == "@tag" || strings.HasPrefix(arg, "@tag:") {
				q := strings.TrimPrefix(strings.TrimPrefix(arg, "@tag"), ":")
				return m.openTagFindPane(q, false)
			}
			// machine:/path (リモート)・アーカイブ・この PC のパスを見分けて開く
			return m.changePaneDirByPath(m.activePane(), arg)
		},
	})
	add(CmdDef{
		Name: "InputDir", Aliases: []string{"pathedit", "editpath"}, Modes: []Mode{ModeFiler}, Category: "移動",
		Desc: "パス欄を編集して入力したパスを開く (フォルダは移動、ファイルは親へ移動してカーソル。Enter:開く Esc:取り消す。_L / _R で左右の画面)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			pane := -1
			switch {
			case ctx.HasParam("L"):
				pane = 0
			case ctx.HasParam("R"):
				pane = 1
			}
			return m.startPathEdit(pane)
		},
	})
	add(CmdDef{
		Name: "ReloadList", Aliases: []string{"reload"}, Modes: []Mode{ModeFiler}, Category: "移動", Desc: "両ペインを最新に再読込",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.reloadAll()
		},
	})
	add(CmdDef{
		Name: "BackDirHist", Modes: []Mode{ModeFiler}, Category: "履歴", Desc: "前のディレクトリへ戻る",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.stepPaneHistory(m.activePane(), -ctx.Count)
		},
	})
	add(CmdDef{
		Name: "ForwardDirHist", Modes: []Mode{ModeFiler}, Category: "履歴", Desc: "次のディレクトリへ進む",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.stepPaneHistory(m.activePane(), ctx.Count)
		},
	})
	add(CmdDef{
		Name: "DirHistory", Modes: []Mode{ModeFiler}, Category: "履歴", Desc: "ディレクトリ訪問履歴一覧を開く",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.openDirHistOverlay()
		},
	})
	add(CmdDef{
		Name: "RegDirDlg", Aliases: []string{"bookmark"}, Modes: []Mode{ModeFiler}, Category: "移動", Desc: "登録ディレクトリの一覧 (ローカル・リモート machine:/path 対応。a:追加 / r:編集 / d:削除 / K,J:並替)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			m.openRegDirOverlay()
			return nil
		},
	})
	add(CmdDef{
		Name: "RegDirAdd", Aliases: []string{"addbookmark", "regdir"}, Modes: []Mode{ModeFiler}, Category: "移動", Desc: "現在のフォルダ (または選択フォルダ、リモート machine:/path 可) を登録ディレクトリ (state/nyancli.local.toml) に追加",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.openRegDirAddFlow(ctx.Arg)
		},
	})
	add(CmdDef{
		Name: "DriveList", Aliases: []string{"drives"}, Modes: []Mode{ModeFiler}, Category: "移動", Desc: "ドライブ・WSL・リモート・仮想リスト一覧",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			m.openDriveListOverlay()
			return nil
		},
	})
	add(CmdDef{
		Name: "DriveGraph", Modes: []Mode{ModeFiler}, Category: "情報", Desc: "ドライブ使用量グラフと日別推移ログ (state/drive-log.tsv) を表示",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			arg := ctx.Arg
			if arg == "" && len(ctx.Params) > 0 {
				arg = ctx.Params[0]
			}
			m.openDriveGraphOverlay(arg)
			return nil
		},
	})

	// ---- 2画面・タブ・レイアウト ----
	add(CmdDef{
		Name: "SwapLR", Aliases: []string{"swap"}, Modes: []Mode{ModeFiler}, Category: "2画面", Desc: "左右ペインの内容を入れ替える",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			t := m.activeTab()
			t.Panes[0], t.Panes[1] = t.Panes[1], t.Panes[0]
			t.Panes[0].ID, t.Panes[1].ID = 0, 1
			t.Active = 1 - t.Active
			m.setStatus("左右ペインを入れ替えた", false)
			return m.ensurePreview()
		},
	})
	add(CmdDef{
		Name: "CurrFromOpp", Modes: []Mode{ModeFiler}, Category: "2画面", Desc: "反対側ペインと同じ場所をカレントに開く",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			ap, op := m.activePane(), m.oppositePane()
			return m.openPaneLocation(ap, op.Kind, op.Machine, op.Dir, op.SelKey)
		},
	})
	add(CmdDef{
		Name: "CurrToOpp", Modes: []Mode{ModeFiler}, Category: "2画面", Desc: "カレントと同じ場所を反対側ペインに開く",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			ap, op := m.activePane(), m.oppositePane()
			return m.openPaneLocation(op, ap.Kind, ap.Machine, ap.Dir, ap.SelKey)
		},
	})
	add(CmdDef{
		Name: "SyncLR", Aliases: []string{"sync"}, Modes: []Mode{ModeFiler}, Category: "2画面", Desc: "左右ディレクトリ同期移動を切替",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			t := m.activeTab()
			t.SyncLR = !t.SyncLR
			if t.SyncLR {
				m.setStatus("左右同期移動 (SyncLR): ON", false)
			} else {
				m.setStatus("左右同期移動 (SyncLR): OFF", false)
			}
			return nil
		},
	})
	add(CmdDef{
		Name: "ToOppSameItem", Modes: []Mode{ModeFiler}, Category: "2画面", Desc: "反対側の同名項目へカーソルを移動",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			it := m.activePane().currentItem()
			op := m.oppositePane()
			if it == nil {
				return nil
			}
			for i, r := range op.Rows {
				if !r.header && strings.EqualFold(r.it.name, it.name) {
					op.setSel(i, m.listHeight())
					m.setStatus("反対側の同名項目を選択: "+r.it.name, false)
					return nil
				}
			}
			m.setStatus("反対側に同名項目がない: "+it.name, true)
			return nil
		},
	})
	add(CmdDef{
		Name: "AddTab", Modes: []Mode{ModeFiler}, Category: "タブ", Desc: "新しいタブを追加",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			cur := *m.activeTab()
			cur.Panes[0].Marked = map[string]bool{}
			cur.Panes[1].Marked = map[string]bool{}
			cur.HomeLeft = cur.Panes[0].snapshotHistEntry()
			cur.HomeRight = cur.Panes[1].snapshotHistEntry()
			m.tabs = append(m.tabs, cur)
			cmd := m.switchToTab(len(m.tabs) - 1)
			m.setStatus(fmt.Sprintf("タブ %d を追加した", m.tabIdx+1), false)
			return cmd
		},
	})
	add(CmdDef{
		Name: "DelTab", Modes: []Mode{ModeFiler}, Category: "タブ", Desc: "現在のタブを閉じる",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			if len(m.tabs) <= 1 {
				m.setStatus("最後のタブは閉じられない", true)
				return nil
			}
			m.cancelPreviewWork()
			m.tabs = append(m.tabs[:m.tabIdx], m.tabs[m.tabIdx+1:]...)
			if m.tabIdx >= len(m.tabs) {
				m.tabIdx = len(m.tabs) - 1
			}
			return m.ensurePreview()
		},
	})
	add(CmdDef{
		Name: "NextTab", Modes: []Mode{ModeFiler}, Category: "タブ", Desc: "次のタブへ切替",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			if len(m.tabs) > 1 {
				return m.switchToTab((m.tabIdx + ctx.Count) % len(m.tabs))
			}
			return m.ensurePreview()
		},
	})
	add(CmdDef{
		Name: "PrevTab", Modes: []Mode{ModeFiler}, Category: "タブ", Desc: "前のタブへ切替",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			if len(m.tabs) > 1 {
				return m.switchToTab((m.tabIdx - ctx.Count%len(m.tabs) + len(m.tabs)) % len(m.tabs))
			}
			return m.ensurePreview()
		},
	})
	add(CmdDef{
		Name: "ToTab", Modes: []Mode{ModeFiler}, Category: "タブ", Desc: "指定番号 (1..9) のタブへ切替",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			n := ctx.Count
			if len(ctx.Params) > 0 {
				fmt.Sscanf(ctx.Params[0], "%d", &n)
			}
			if n >= 1 && n <= len(m.tabs) {
				return m.switchToTab(n - 1)
			}
			return m.ensurePreview()
		},
	})
	add(CmdDef{
		Name: "SoloTab", Modes: []Mode{ModeFiler}, Category: "タブ", Desc: "現在のタブ以外をすべて閉じる",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.soloTabCmd()
		},
	})
	add(CmdDef{
		Name: "MoveTab", Modes: []Mode{ModeFiler}, Category: "タブ", Desc: "タブ位置を移動 (_PR:前 / _TP:先頭 / _ED:末尾)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			mode := ""
			if len(ctx.Params) > 0 {
				mode = ctx.Params[0]
			}
			return m.moveTabCmd(mode)
		},
	})
	add(CmdDef{
		Name: "TabHome", Modes: []Mode{ModeFiler}, Category: "タブ", Desc: "タブを開いた時のホーム位置へ戻す (_AL:全タブ / _CO:現在のタブ)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.tabHomeCmd(ctx.HasParam("AL"))
		},
	})
	add(CmdDef{
		Name: "FixTabPath", Modes: []Mode{ModeFiler}, Category: "タブ", Desc: "タブ切替時に現在のペインのディレクトリを維持 (_ON / _OFF)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			arg := ctx.Arg
			if arg == "" && len(ctx.Params) > 0 {
				arg = ctx.Params[0]
			}
			return m.fixTabPathCmd(arg)
		},
	})
	add(CmdDef{
		Name: "PopupTab", Modes: []Mode{ModeFiler}, Category: "タブ", Desc: "タブ一覧をポップアップ表示して切替・削除",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.openPopupTabOverlay()
		},
	})
	add(CmdDef{
		Name: "SaveTabGroup", Modes: []Mode{ModeFiler}, Category: "タブ", Desc: "全タブの構成をグループファイル (state/tabgroups/*.json) に保存",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.saveTabGroupCmd(ctx.Arg, false)
		},
	})
	add(CmdDef{
		Name: "SaveAsTabGroup", Modes: []Mode{ModeFiler}, Category: "タブ", Desc: "タブグループに名前を付けて保存",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.saveTabGroupCmd(ctx.Arg, ctx.Arg == "")
		},
	})
	add(CmdDef{
		Name: "LoadTabGroup", Modes: []Mode{ModeFiler}, Category: "タブ", Desc: "保存したタブグループを読み込んで復元",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.loadTabGroupCmd(ctx.Arg)
		},
	})
	add(CmdDef{
		Name: "BorderLeft", Modes: []Mode{ModeFiler}, Category: "2画面", Desc: "左右境界を左へ移動",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			t := m.activeTab()
			t.Ratio = max(25, t.Ratio-5*ctx.Count)
			return nil
		},
	})
	add(CmdDef{
		Name: "BorderRight", Modes: []Mode{ModeFiler}, Category: "2画面", Desc: "左右境界を右へ移動",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			t := m.activeTab()
			t.Ratio = min(75, t.Ratio+5*ctx.Count)
			return nil
		},
	})
	add(CmdDef{
		Name: "EqualListWidth", Modes: []Mode{ModeFiler}, Category: "2画面", Desc: "左右ペインの幅を既定の比 ([layout] column_ratio の左:右。既定 50:50) に戻す",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			m.activeTab().Ratio = m.listRatioDefault()
			return nil
		},
	})
	add(CmdDef{
		Name: "ToggleLayout", Modes: []Mode{ModeFiler}, Category: "表示", Desc: "レイアウト切替 (標準 2画面 → 1画面+大プレビュー → リスト最大化)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			switch m.layout {
			case LayoutStandard:
				m.layout = LayoutWidePreview
			case LayoutWidePreview:
				m.layout = LayoutFileListOnly
			default:
				m.layout = LayoutStandard
			}
			m.setStatus("レイアウト: "+m.layout.String(), false)
			return m.ensurePreview()
		},
	})
	add(CmdDef{
		Name: "FileListOnly", Modes: []Mode{ModeFiler}, Category: "表示", Desc: "リスト最大化レイアウトのオン/オフ",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			if m.layout == LayoutFileListOnly {
				m.layout = LayoutStandard
			} else {
				m.layout = LayoutFileListOnly
			}
			return m.ensurePreview()
		},
	})
	add(CmdDef{
		Name: "WidePreview", Modes: []Mode{ModeFiler}, Category: "表示", Desc: "1画面+大プレビューレイアウトに切替",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			if m.layout == LayoutWidePreview {
				m.layout = LayoutStandard
			} else {
				m.layout = LayoutWidePreview
			}
			return m.ensurePreview()
		},
	})
	add(CmdDef{
		Name: "PreviewUp", Modes: []Mode{ModeFiler, ModeImageViewer}, Category: "表示", Desc: "プレビュー欄を上へスクロール",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			m.pv = max(0, m.pv-3*ctx.Count)
			return nil
		},
	})
	add(CmdDef{
		Name: "PreviewDown", Modes: []Mode{ModeFiler, ModeImageViewer}, Category: "表示", Desc: "プレビュー欄を下へスクロール",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			m.pv += 3 * ctx.Count
			return nil
		},
	})
	add(CmdDef{
		Name: "ToggleHidden", Modes: []Mode{ModeFiler}, Category: "表示", Desc: "隠しファイル (.始まり) の表示切替",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			p := m.activePane()
			p.ShowHidden = !p.ShowHidden
			m.setStatus(fmt.Sprintf("隠しファイル表示: %v", p.ShowHidden), false)
			return m.loadPaneDir(p, "")
		},
	})
	add(CmdDef{
		Name: "ShowSystemAtr", Modes: []Mode{ModeFiler}, Category: "表示", Desc: "システム属性ファイルの表示切替 (_ON/_OFF 指定可)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			p := m.activePane()
			if ctx.HasParam("ON") {
				p.ShowSystem = true
			} else if ctx.HasParam("OFF") {
				p.ShowSystem = false
			} else {
				p.ShowSystem = !p.ShowSystem
			}
			m.appCfg.General.ShowSystem = p.ShowSystem
			m.setStatus(fmt.Sprintf("システム属性表示: %v", p.ShowSystem), false)
			return m.loadPaneDir(p, "")
		},
	})
	add(CmdDef{
		Name: "ToggleImagePreview", Modes: []Mode{ModeFiler}, Category: "表示", Desc: "プレビュー欄に画像・動画のコマを出すかを切り替える (RDP のときの軽い表示では既定で出さない)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			m.imgPreviewOff = !m.imgPreviewOff
			if m.imgPreviewOff {
				m.setStatus("プレビュー欄に画像を出さない (Alt+Shift+I で戻す)", false)
				return nil
			}
			m.setStatus("プレビュー欄に画像を出す", false)
			return m.ensureImage()
		},
	})
	add(CmdDef{
		Name: "ToggleImageMeta", Modes: []Mode{ModeFiler, ModeImageViewer}, Category: "表示", Desc: "画像のメタ情報の表示を切り替える (画像と情報 → 情報だけ → 出さない)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			next := map[string]string{metaOn: metaOnly, metaOnly: metaOff, metaOff: metaOn}[m.imageMetaMode()]
			if m.mode == ModeImageViewer && next == metaOnly {
				next = metaOff // ビューアでは画像は一覧のペインにあるので、情報を出すか出さないか
			}
			switch {
			case ctx.HasParam("ON"):
				next = metaOn
			case ctx.HasParam("ONLY"):
				next = metaOnly
			case ctx.HasParam("OFF"):
				next = metaOff
			}
			m.metaMode, m.pv = next, 0
			label := map[string]string{metaOn: "画像とメタ情報", metaOnly: "メタ情報だけ", metaOff: "メタ情報を出さない"}[next]
			m.setStatus("画像の表示: "+label, false)
			return m.ensureImage()
		},
	})
	add(CmdDef{
		Name: "ImageMetaView", Modes: []Mode{ModeFiler, ModeImageViewer}, Category: "ビューア", Desc: "画像のメタ情報の全文 (EXIF・テキスト・生成 AI の情報) をビューアで読む",
		Run: func(m *model, ctx CmdContext) tea.Cmd { return m.openImageMetaView() },
	})
	add(CmdDef{
		Name: "ToggleRawMD", Modes: []Mode{ModeFiler, ModeTextViewer}, Category: "表示", Desc: "Markdown レンダリング⇔生テキスト / 構造木⇔生切替",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			if m.mode == ModeTextViewer && m.tv.StructTree != nil {
				m.tv.StructTree.RawMode = !m.tv.StructTree.RawMode
				m.setStatus(fmt.Sprintf("構造ツリー 生テキスト表示: %v", m.tv.StructTree.RawMode), false)
				return nil
			}
			m.rawMD = !m.rawMD
			if m.mode == ModeTextViewer {
				m.tv.RawMD = m.rawMD
				m.tv.mdW = 0
			}
			m.setStatus(fmt.Sprintf("Markdown 生表示: %v", m.rawMD), false)
			return nil
		},
	})

	// ---- 選択・ビジュアル・ソート ----
	add(CmdDef{
		Name: "Select", Modes: []Mode{ModeFiler, ModeImageViewer}, Category: "選択", Desc: "項目を選択/解除して次へ進む", Repeatable: true,
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			p := m.activePane()
			if m.mode == ModeImageViewer {
				if it := m.iv.current(); it != nil {
					k := it.key()
					if p.Marked[k] {
						delete(p.Marked, k)
					} else {
						p.Marked[k] = true
					}
					m.iv.step(1)
					if m.iv.ThumbMode {
						g := m.currentThumbLayout()
						m.iv.adjustThumbScroll(g.Cols, g.VisRows)
					}
				}
				return m.ensurePreview()
			}
			for i := 0; i < ctx.Count; i++ {
				if it := p.currentItem(); it != nil && it.kind != itUp {
					k := it.key()
					if p.Marked[k] {
						delete(p.Marked, k)
					} else {
						p.Marked[k] = true
					}
				}
				p.moveSel(1, m.appCfg.General.LoopCursor, m.listHeight())
			}
			return nil
		},
	})
	add(CmdDef{
		Name: "CursorUpSel", Modes: []Mode{ModeFiler, ModeTextViewer}, Category: "選択", Desc: "選択を切り替えながら上へ移動", Repeatable: true,
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			if m.mode == ModeTextViewer {
				m.tv.moveCaretLines(-ctx.Count, max(1, m.bodyH()-2), true)
				return nil
			}
			p := m.activePane()
			for i := 0; i < ctx.Count; i++ {
				if it := p.currentItem(); it != nil && it.kind != itUp {
					k := it.key()
					if p.Marked[k] {
						delete(p.Marked, k)
					} else {
						p.Marked[k] = true
					}
				}
				p.moveSel(-1, m.appCfg.General.LoopCursor, m.listHeight())
			}
			return nil
		},
	})
	add(CmdDef{
		Name: "CursorDownSel", Modes: []Mode{ModeFiler, ModeTextViewer}, Category: "選択", Desc: "選択を切り替えながら下へ移動", Repeatable: true,
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			if m.mode == ModeTextViewer {
				m.tv.moveCaretLines(ctx.Count, max(1, m.bodyH()-2), true)
				return nil
			}
			p := m.activePane()
			for i := 0; i < ctx.Count; i++ {
				if it := p.currentItem(); it != nil && it.kind != itUp {
					k := it.key()
					if p.Marked[k] {
						delete(p.Marked, k)
					} else {
						p.Marked[k] = true
					}
				}
				p.moveSel(1, m.appCfg.General.LoopCursor, m.listHeight())
			}
			return nil
		},
	})
	add(CmdDef{
		Name: "SelAllFile", Modes: []Mode{ModeFiler}, Category: "選択", Desc: "すべてのファイルを選択/全解除",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			p := m.activePane()
			all := true
			fileCount := 0
			for _, r := range p.Rows {
				if r.header || r.it.kind != itFile {
					continue
				}
				fileCount++
				if !p.Marked[r.it.key()] {
					all = false
				}
			}
			if fileCount > 0 && all {
				p.clearMarks()
			} else {
				for _, r := range p.Rows {
					if !r.header && r.it.kind == itFile {
						p.Marked[r.it.key()] = true
					}
				}
			}
			return nil
		},
	})
	add(CmdDef{
		Name: "SelAllItem", Modes: []Mode{ModeFiler}, Category: "選択", Desc: "フォルダを含む全項目を選択/全解除",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			p := m.activePane()
			all := true
			cnt := 0
			for _, r := range p.Rows {
				if r.header || r.it.kind == itUp {
					continue
				}
				cnt++
				if !p.Marked[r.it.key()] {
					all = false
				}
			}
			if cnt > 0 && all {
				p.clearMarks()
			} else {
				for _, r := range p.Rows {
					if !r.header && r.it.kind != itUp {
						p.Marked[r.it.key()] = true
					}
				}
			}
			return nil
		},
	})
	add(CmdDef{
		Name: "SelReverse", Modes: []Mode{ModeFiler}, Category: "選択", Desc: "選択状態を反転", Repeatable: true,
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			p := m.activePane()
			for _, r := range p.Rows {
				if r.header || r.it.kind == itUp {
					continue
				}
				k := r.it.key()
				if p.Marked[k] {
					delete(p.Marked, k)
				} else {
					p.Marked[k] = true
				}
			}
			return nil
		},
	})
	add(CmdDef{
		Name: "ClearAll", Modes: []Mode{ModeFiler}, Category: "選択", Desc: "選択をすべて解除",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			m.activePane().clearMarks()
			if ctx.HasParam("AL") {
				m.oppositePane().clearMarks()
			}
			return nil
		},
	})
	add(CmdDef{
		Name: "VisualMode", Aliases: []string{"visual"}, Modes: []Mode{ModeFiler}, Category: "Vim", Desc: "範囲選択 (ビジュアル選択モード) を開始/終了",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			p := m.activePane()
			if p.VisualOn {
				p.VisualOn = false
				p.VisualBaseMarked = nil
				m.setStatus("ビジュアル選択確定", false)
				return nil
			}
			if p.Sel < 0 {
				return nil
			}
			p.VisualBaseMarked = make(map[string]bool, len(p.Marked))
			for k, v := range p.Marked {
				p.VisualBaseMarked[k] = v
			}
			p.VisualAnchor = p.Sel
			p.VisualOn = true
			p.applyVisualRange()
			m.setStatus("-- VISUAL 選択中 (矢印で範囲伸縮 / Shift+V または Esc で確定) --", false)
			return nil
		},
	})
	add(CmdDef{
		Name: "MaskSelect", Modes: []Mode{ModeFiler}, Category: "選択", Desc: "ワイルドカード・正規表現マスクで一括選択", Repeatable: true,
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			if ctx.Arg != "" {
				m.applyMaskSelect(ctx.Arg)
				return nil
			}
			return m.openMaskOverlay(false)
		},
	})
	add(CmdDef{
		Name: "SelectUp", Modes: []Mode{ModeFiler}, Category: "選択", Desc: "選択を切り替えながら1つ上へ移動", Repeatable: true,
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			p := m.activePane()
			for i := 0; i < ctx.Count; i++ {
				if it := p.currentItem(); it != nil && it.kind != itUp {
					k := it.key()
					if p.Marked[k] {
						delete(p.Marked, k)
					} else {
						p.Marked[k] = true
					}
				}
				p.moveSel(-1, m.appCfg.General.LoopCursor, m.listHeight())
			}
			return nil
		},
	})
	add(CmdDef{
		Name: "PageDownSel", Modes: []Mode{ModeFiler, ModeTextViewer}, Category: "選択", Desc: "1ページ下まで範囲選択して移動", Repeatable: true,
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.rangeSelect("pgdn", ctx.Count, ctx.HasCount)
		},
	})
	add(CmdDef{
		Name: "PageUpSel", Modes: []Mode{ModeFiler, ModeTextViewer}, Category: "選択", Desc: "1ページ上まで範囲選択して移動", Repeatable: true,
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.rangeSelect("pgup", ctx.Count, ctx.HasCount)
		},
	})
	add(CmdDef{
		Name: "CursorEndSel", Modes: []Mode{ModeFiler}, Category: "選択", Desc: "末尾項目まで範囲選択して移動",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.rangeSelect("end", ctx.Count, ctx.HasCount)
		},
	})
	add(CmdDef{
		Name: "CursorTopSel", Modes: []Mode{ModeFiler}, Category: "選択", Desc: "先頭項目まで範囲選択して移動",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.rangeSelect("top", ctx.Count, ctx.HasCount)
		},
	})
	add(CmdDef{
		Name: "SelSameExt", Modes: []Mode{ModeFiler, ModeImageViewer}, Category: "選択", Desc: "カーソル位置と同じ拡張子のファイルをすべて選択",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.selSameExt()
		},
	})
	add(CmdDef{
		Name: "SelSameName", Modes: []Mode{ModeFiler, ModeImageViewer}, Category: "選択", Desc: "カーソル位置と拡張子以外が同じ名前の項目をすべて選択",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.selSameName()
		},
	})
	add(CmdDef{
		Name: "SelEmptyDir", Modes: []Mode{ModeFiler}, Category: "選択", Desc: "空のディレクトリを一括選択 (_NF: ファイルが無ければ選択)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.selEmptyDir(ctx.HasParam("NF"))
		},
	})
	add(CmdDef{
		Name: "DateSelect", Modes: []Mode{ModeFiler}, Category: "選択", Desc: "日付条件 (<-7D / >2026/01/01 / _TD / _CP) で項目を選択",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			if ctx.HasParam("TD") {
				m.applyDateSelect("_TD", false)
				return nil
			}
			if ctx.HasParam("CP") {
				m.applyDateSelect(ctx.Arg, true)
				return nil
			}
			if ctx.Arg != "" {
				m.applyDateSelect(ctx.Arg, false)
				return nil
			}
			if len(ctx.Params) > 0 {
				m.applyDateSelect(ctx.Params[0], false)
				return nil
			}
			return m.openTextInput("日付条件で選択 (DateSelect)", "日付条件: ", "<-7D / >-7D / >2026/01/01 / _TD / _CP", "<-7D", inpDateSelect)
		},
	})
	add(CmdDef{
		Name: "PathMaskDlg", Modes: []Mode{ModeFiler}, Category: "表示", Desc: "パスマスク (表示対象絞り込み) を設定",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			if ctx.Arg != "" {
				m.activePane().PathMask = ctx.Arg
				return nil
			}
			return m.openMaskOverlay(true)
		},
	})
	add(CmdDef{
		Name: "SortDlg", Aliases: []string{"sort"}, Modes: []Mode{ModeFiler, ModeImageViewer}, Category: "表示", Desc: "ソート順を選択", Repeatable: true,
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			if ctx.Arg != "" {
				sm := parseSortMode(ctx.Arg)
				m.applyPaneSort(m.activePane(), sm)
				m.setStatus("ソート変更: "+sm.ShortLabel(), false)
				return nil
			}
			m.openSortOverlay()
			return nil
		},
	})
	add(CmdDef{
		Name: "NextSelItem", Modes: []Mode{ModeFiler}, Category: "選択", Desc: "次の選択済み項目へジャンプ",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.jumpMarked(1)
		},
	})
	add(CmdDef{
		Name: "PrevSelItem", Modes: []Mode{ModeFiler}, Category: "選択", Desc: "前の選択済み項目へジャンプ",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.jumpMarked(-1)
		},
	})

	// ---- インクリメンタルサーチ・検索 ----
	add(CmdDef{
		Name: "IncSearch", Modes: []Mode{ModeFiler, ModeTextViewer}, Category: "検索", Desc: "インクリメンタルサーチを開始 (_MM:Migemo, _FM:フィルタ)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			if m.mode == ModeTextViewer {
				m.tv.SearchStartLine = m.tv.CurLine
				m.tv.SearchStartCol = m.tv.CurCol
				m.tv.SearchStartScroll = m.tv.Scroll
				m.tv.SearchSaved = true
				return m.openTextInput("テキストインクリメンタル検索", "検索: ", "入力と同時に先頭一致へ移動 / Enter確定 / Esc復帰", m.tv.Search, inpFindText)
			}
			return m.startIncSearch(ctx.HasParam("MM"), ctx.HasParam("FM"))
		},
	})
	add(CmdDef{
		Name: "IncSearchExit", Modes: []Mode{ModeIncSearch}, Category: "検索", Desc: "インクリメンタルサーチを確定して戻る",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			m.setMode(ModeFiler)
			m.incInput.Blur()
			return nil
		},
	})
	add(CmdDef{
		Name: "NormalMode", Modes: []Mode{ModeIncSearch}, Category: "検索", Desc: "インクリメンタルサーチを取り消して戻る",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			m.setMode(ModeFiler)
			m.incInput.Blur()
			m.incQuery = ""
			m.incInput.SetValue("")
			if m.incStartKey != "" {
				m.activePane().Pick = m.incStartKey
			}
			return nil
		},
	})
	add(CmdDef{
		Name: "IncMatchSelect", Modes: []Mode{ModeIncSearch}, Category: "検索", Desc: "検索にヒットしている全項目を一括選択",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			p := m.activePane()
			match := defaultMigemo.compileMatcher(m.incQuery, m.incMigemo)
			cnt := 0
			for _, r := range p.Rows {
				if r.header || r.it.kind == itUp {
					continue
				}
				if match(r.it.searchText()) {
					p.Marked[r.it.key()] = true
					cnt++
				}
			}
			m.setMode(ModeFiler)
			m.incInput.Blur()
			m.incQuery = ""
			m.incInput.SetValue("")
			m.setStatus(fmt.Sprintf("検索一致 %d 件を選択した", cnt), false)
			return nil
		},
	})
	add(CmdDef{
		Name: "ToggleMigemo", Modes: []Mode{ModeIncSearch}, Category: "検索", Desc: "Migemo ローマ字検索の ON/OFF 切替",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			m.incMigemo = !m.incMigemo
			m.jumpIncMatch(0)
			return nil
		},
	})
	add(CmdDef{
		Name: "ToggleFilterMask", Modes: []Mode{ModeIncSearch}, Category: "検索", Desc: "フィルタ絞り込み表示の ON/OFF 切替",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			m.incFilterMask = !m.incFilterMask
			return nil
		},
	})
	add(CmdDef{
		Name: "IncSearchUp", Modes: []Mode{ModeIncSearch}, Category: "検索", Desc: "前の検索一致項目へ",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			m.jumpIncMatch(-1)
			return nil
		},
	})
	add(CmdDef{
		Name: "IncSearchDown", Modes: []Mode{ModeIncSearch}, Category: "検索", Desc: "次の検索一致項目へ",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			m.jumpIncMatch(1)
			return nil
		},
	})
	add(CmdDef{
		Name: "FindFileDlg", Aliases: []string{"find"}, Modes: []Mode{ModeFiler}, Category: "検索", Desc: "再帰ファイル検索 (size:>10M date:<-7D type:f Migemo 対応 @find:)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			noSub := ctx.HasParam("R0")
			if ctx.Arg != "" {
				return m.startFindWithKind(ctx.Arg, findKindAll, noSub)
			}
			return m.openTextInput("再帰ファイル検索 (F3)", "条件/語: ", "キーワード | size:>10M | date:<-7D | type:f", "", inpFindFile)
		},
	})
	add(CmdDef{
		Name: "FindDirDlg", Modes: []Mode{ModeFiler}, Category: "検索", Desc: "再帰フォルダ検索 (@find:)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			noSub := ctx.HasParam("R0")
			if ctx.Arg != "" {
				return m.startFindWithKind(ctx.Arg, findKindDirs, noSub)
			}
			return m.openTextInput("再帰フォルダ検索 (FindDirDlg)", "フォルダ名: ", "キーワード / /正規表現/ / date:<-7D", "", inpFindDir)
		},
	})
	add(CmdDef{
		Name: "FindFileDirDlg", Modes: []Mode{ModeFiler}, Category: "検索", Desc: "再帰ファイル・フォルダ検索 (_R0: サブディレクトリ除く / @find:)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			noSub := ctx.HasParam("R0")
			if ctx.Arg != "" {
				return m.startFindWithKind(ctx.Arg, findKindAll, noSub)
			}
			return m.openTextInput("再帰ファイル・フォルダ検索", "条件/語: ", "キーワード | size:>10M | date:<-7D | *.go", "", inpFindFileDir)
		},
	})
	add(CmdDef{
		Name: "MaskFind", Modes: []Mode{ModeFiler}, Category: "検索", Desc: "ワイルドカードマスクで再帰検索 (末尾 \\ でフォルダ検索)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			pat := ctx.Arg
			if pat == "" && len(ctx.Params) > 0 {
				pat = strings.Join(ctx.Params, "_")
			}
			if pat != "" {
				return m.startMaskFind(pat)
			}
			return m.openTextInput("マスク検索 (MaskFind)", "マスク: ", "例: *.go;*.md (末尾 \\ でフォルダ対象)", "", inpMaskFind)
		},
	})

	// ---- ファイル操作 ----
	add(CmdDef{
		Name: "Copy", Aliases: []string{"copy"}, Modes: []Mode{ModeFiler}, Category: "ファイル操作", Desc: "反対側ペインへコピー (@find 等の仮想一覧のファイルはフラット配置)", Repeatable: true,
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.startCopyOrMove(false, ctx.HasParam("SO"))
		},
	})
	add(CmdDef{
		Name: "CopyTo", Modes: []Mode{ModeFiler}, Category: "ファイル操作", Desc: "指定したディレクトリへコピー (履歴・登録フォルダ候補/補完付き、仮想一覧はフラット配置)", Repeatable: true,
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			if ctx.Arg != "" {
				return m.executeDestTransfer(false, ctx.Arg, nil)
			}
			if len(ctx.Params) > 0 {
				return m.executeDestTransfer(false, strings.Join(ctx.Params, " "), nil)
			}
			return m.openDestTransferOverlay(false)
		},
	})
	add(CmdDef{
		Name: "Move", Aliases: []string{"move"}, Modes: []Mode{ModeFiler}, Category: "ファイル操作", Desc: "反対側ペインへ移動 (@find 等の仮想一覧のファイルはフラット配置し一覧を更新)", Repeatable: true,
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.startCopyOrMove(true, ctx.HasParam("SO"))
		},
	})
	add(CmdDef{
		Name: "MoveTo", Modes: []Mode{ModeFiler}, Category: "ファイル操作", Desc: "指定したディレクトリへ移動 (履歴・登録フォルダ候補/補完付き、仮想一覧はフラット配置し一覧を更新)", Repeatable: true,
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			if ctx.Arg != "" {
				return m.executeDestTransfer(true, ctx.Arg, nil)
			}
			if len(ctx.Params) > 0 {
				return m.executeDestTransfer(true, strings.Join(ctx.Params, " "), nil)
			}
			return m.openDestTransferOverlay(true)
		},
	})
	add(CmdDef{
		Name: "Delete", Aliases: []string{"del", "rm"}, Modes: []Mode{ModeFiler, ModeImageViewer}, Category: "ファイル操作", Desc: "削除 (ごみ箱または完全削除)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.requestDelete(false)
		},
	})
	add(CmdDef{
		Name: "CompleteDelete", Modes: []Mode{ModeFiler}, Category: "ファイル操作", Desc: "ごみ箱を経由せず完全削除",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.requestDelete(true)
		},
	})
	add(CmdDef{
		Name: "CreateDir", Aliases: []string{"mkdir"}, Modes: []Mode{ModeFiler}, Category: "ファイル操作", Desc: "新規フォルダ作成 (禁止文字自動変換+即移動)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			if m.activePane().Kind == ProvZip {
				m.setStatus("ZIP アーカイブの中は読み取り専用のためフォルダ作成できない", true)
				return nil
			}
			if ctx.Arg != "" {
				return m.applyTextInput(inpCreateDir, ctx.Arg)
			}
			return m.openTextInput("フォルダ作成 (Alt+K)", "名前: ", "新しいフォルダ名", "", inpCreateDir)
		},
	})
	add(CmdDef{
		Name: "NewFile", Aliases: []string{"touch"}, Modes: []Mode{ModeFiler}, Category: "ファイル操作", Desc: "新規空ファイル作成",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			if m.activePane().Kind == ProvZip {
				m.setStatus("ZIP アーカイブの中は読み取り専用のためファイル作成できない", true)
				return nil
			}
			if ctx.Arg != "" {
				return m.applyTextInput(inpNewFile, ctx.Arg)
			}
			return m.openTextInput("新規ファイル作成", "名前: ", "新しいファイル名", "", inpNewFile)
		},
	})
	add(CmdDef{
		Name: "RenameDlg", Aliases: []string{"rename", "ren"}, Modes: []Mode{ModeFiler}, Category: "ファイル操作", Desc: "名前変更 (単一・置換・正規表現・連番・F5小文字・F6大文字・F7エディタ/_ED、@workではエイリアス設定)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			if m.activePane().Kind == ProvWork {
				return m.startSetAlias(ctx.Arg)
			}
			if m.activePane().Kind == ProvZip {
				m.setStatus("ZIP アーカイブの中は読み取り専用のため名前変更できない", true)
				return nil
			}
			items := m.activePane().targetItems()
			if len(items) == 0 {
				m.setStatus("変更する項目がない", true)
				return nil
			}
			if ctx.HasParam("ED") {
				return m.startRenameInEditor(items)
			}
			return m.openRenameOverlay(items)
		},
	})
	add(CmdDef{
		Name: "NameToLower", Modes: []Mode{ModeFiler}, Category: "ファイル操作", Desc: "選択項目のファイル名を小文字に変換", Repeatable: true,
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			items := m.activePane().targetItems()
			return m.executeRename(items, "lower", "", "")
		},
	})
	add(CmdDef{
		Name: "NameToUpper", Modes: []Mode{ModeFiler}, Category: "ファイル操作", Desc: "選択項目のファイル名を大文字に変換", Repeatable: true,
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			items := m.activePane().targetItems()
			return m.executeRename(items, "upper", "", "")
		},
	})
	add(CmdDef{
		Name: "UndoRename", Modes: []Mode{ModeFiler}, Category: "ファイル操作", Desc: "直前の名前変更を元に戻す",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.executeUndoRename()
		},
	})
	add(CmdDef{
		Name: "CreateSymLink", Aliases: []string{"symlink"}, Modes: []Mode{ModeFiler}, Category: "ファイル操作", Desc: "反対側ペインにシンボリックリンク/ジャンクション作成",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			if m.activePane().Kind == ProvZip || m.oppositePane().Kind == ProvZip {
				m.setStatus("ZIP アーカイブの中は読み取り専用のためシンボリックリンクを作成できない", true)
				return nil
			}
			it := m.activePane().currentItem()
			if it == nil || it.kind == itUp {
				m.setStatus("対象が選ばれていない", true)
				return nil
			}
			return m.openTextInput("シンボリックリンク作成 (反対側へ)", "リンク名: ", it.name, it.name, inpSymLink)
		},
	})
	add(CmdDef{
		Name: "Pack", Modes: []Mode{ModeFiler}, Category: "アーカイブ", Desc: "選択項目を反対側ペインにアーカイブ圧縮 (ZIP/7z/tar.zst/tar/tar.gz、_アーカイブ名 で直接作成)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			arg := ctx.Arg
			if arg == "" && len(ctx.Params) > 0 {
				arg = ctx.Params[0]
			}
			return m.openPackOverlay(false, arg)
		},
	})
	add(CmdDef{
		Name: "PackToCurr", Modes: []Mode{ModeFiler}, Category: "アーカイブ", Desc: "選択項目をカレントにアーカイブ圧縮 (ZIP/7z/tar.zst/tar/tar.gz、_アーカイブ名 で直接作成)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			arg := ctx.Arg
			if arg == "" && len(ctx.Params) > 0 {
				arg = ctx.Params[0]
			}
			return m.openPackOverlay(true, arg)
		},
	})
	add(CmdDef{
		Name: "UnPackToCurr", Modes: []Mode{ModeFiler}, Category: "アーカイブ", Desc: "アーカイブをカレントに展開 (_CD: フォルダ作成 / _CD2: 複数時作成 / _OW: 上書き)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			cdMode := ""
			switch {
			case ctx.HasParam("CD2"):
				cdMode = "cd2"
			case ctx.HasParam("CD"):
				cdMode = "cd"
			case !ctx.HasParam("NOCD"):
				cdMode = "cd2"
			}
			return m.startUnpackArchive(false, cdMode, ctx.HasParam("OW"))
		},
	})
	add(CmdDef{
		Name: "UnPack", Modes: []Mode{ModeFiler}, Category: "アーカイブ", Desc: "アーカイブを反対側ペインに展開 (_CD: フォルダ作成 / _CD2: 複数時作成 / _OW: 上書き)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			cdMode := ""
			switch {
			case ctx.HasParam("CD2"):
				cdMode = "cd2"
			case ctx.HasParam("CD"):
				cdMode = "cd"
			}
			return m.startUnpackArchive(true, cdMode, ctx.HasParam("OW"))
		},
	})
	add(CmdDef{
		Name: "TestArchive", Modes: []Mode{ModeFiler}, Category: "アーカイブ", Desc: "選択アーカイブファイルの整合性を検査 (CRC・ヘッダ確認)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.startTestArchive()
		},
	})
	add(CmdDef{
		Name: "ListArchive", Modes: []Mode{ModeFiler}, Category: "アーカイブ", Desc: "アーカイブの内容一覧を出力 (_CC: クリップボード / _LS: ビューア表示 / _ファイル名: 保存)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			param := ctx.Arg
			if len(ctx.Params) > 0 {
				param = ctx.Params[0]
			}
			return m.startListArchive(param)
		},
	})
	add(CmdDef{
		Name: "UpdateFromArc", Modes: []Mode{ModeFiler}, Category: "アーカイブ", Desc: "アーカイブ内の新しいファイルで既存ファイルを上書き更新 (_UN: 選択ファイルの最新アーカイブを検索)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			arg := ctx.Arg
			if arg == "" {
				for _, p := range ctx.Params {
					if !strings.EqualFold(p, "UN") {
						arg = p
						break
					}
				}
			}
			return m.startUpdateFromArc(ctx.HasParam("UN"), arg)
		},
	})
	add(CmdDef{
		Name: "CalcDirSize", Modes: []Mode{ModeFiler}, Category: "情報", Desc: "カーソル位置のフォルダ容量を計算",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.startCalcDirSize(false)
		},
	})
	add(CmdDef{
		Name: "CalcDirSizeAll", Modes: []Mode{ModeFiler}, Category: "情報", Desc: "全サブフォルダの容量を一括計算 (_SG: 比率バーグラフ表示)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.startCalcDirSizeWithGraph(true, ctx.HasParam("SG"))
		},
	})
	add(CmdDef{
		Name: "ListDuration", Aliases: []string{"durations"}, Modes: []Mode{ModeFiler}, Category: "情報", Desc: "動画・音声の再生時間を ffprobe で計測し一覧/コピー/保存 (_CC / _LS / _ファイル名)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			param := ""
			if len(ctx.Params) > 0 {
				param = ctx.Params[0]
			}
			return m.startListDuration(param, ctx.Arg)
		},
	})
	add(CmdDef{
		Name: "GetHash", Modes: []Mode{ModeFiler}, Category: "情報", Desc: "ファイルのハッシュ値を計算してコピー (SHA256/MD5/SHA1/SHA384/SHA512/CRC32/_IN)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			alg := "SHA256"
			for _, a := range []string{"MD5", "SHA1", "SHA256", "SHA384", "SHA512", "CRC32"} {
				if ctx.HasParam(a) {
					alg = a
					break
				}
			}
			if ctx.Arg != "" && !ctx.HasParam("IN") {
				for _, f := range strings.Fields(ctx.Arg) {
					n := normalizeHashAlg(f)
					if strings.EqualFold(f, n) || strings.HasPrefix(strings.ToUpper(f), "SHA") || strings.EqualFold(f, "CRC32") || strings.EqualFold(f, "MD5") {
						alg = n
					}
				}
			}
			if ctx.HasParam("IN") {
				if ctx.Arg != "" {
					h := computeBytesHash(alg, []byte(ctx.Arg))
					m.addOpLog(fmt.Sprintf("GetHash_IN (%s): %s", alg, h))
					return func() tea.Msg {
						return copyMsg{text: h, err: copyToClipboard(h)}
					}
				}
				cmd := m.openTextInput("文字列ハッシュ計算 ("+alg+")", "文字列: ", "ハッシュを計算する文字列", "", inpGetHash)
				m.ov.cnfDstLabel = alg
				return cmd
			}
			return m.startGetHash(alg)
		},
	})
	add(CmdDef{
		Name: "DiffDir", Aliases: []string{"diff", "CompareDlg"}, Modes: []Mode{ModeFiler}, Category: "2画面", Desc: "左右ディレクトリを比較し差分項目を選択",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.runDiffDir(ctx.HasParam("HASH"))
		},
	})
	add(CmdDef{
		Name: "CompareHash", Modes: []Mode{ModeFiler}, Category: "2画面", Desc: "左右ディレクトリの SHA256 ハッシュ比較",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.runDiffDir(true)
		},
	})
	add(CmdDef{
		Name: "OpenTrash", Modes: []Mode{ModeFiler}, Category: "システム", Desc: "OS のごみ箱を開く",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			if m.cfg.DryRun {
				m.setStatus("[dry-run] ごみ箱を開く", false)
				return nil
			}
			if err := openTrashFolder(); err != nil {
				m.setStatus("ごみ箱を開けない: "+err.Error(), true)
			}
			return nil
		},
	})
	add(CmdDef{
		Name: "EmptyTrash", Modes: []Mode{ModeFiler}, Category: "ファイル操作", Desc: "OS のごみ箱を空にする (確認ダイアログあり)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.requestEmptyTrash()
		},
	})
	add(CmdDef{
		Name: "ExeExtTool", Modes: []Mode{ModeFiler}, Category: "外部連携", Desc: "登録済み外部ツールを実行 (_Key)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			key := ctx.Arg
			if len(ctx.Params) > 0 {
				key = ctx.Params[0]
			}
			return m.runExtTool(key)
		},
	})

	// ---- 開く・ビューア・クリップボード ----
	add(CmdDef{
		Name: "OpenStandard", Modes: []Mode{ModeFiler, ModeImageViewer}, Category: "開く", Desc: "標準実行 (フォルダ・ZIPは中へ / 画像・テキストは内蔵ビューア / サムネイル時は1枚表示へ)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			if m.mode == ModeImageViewer {
				if m.iv.ThumbMode {
					m.iv.ThumbMode = false
				} else {
					m.iv.ThumbMode = true
					m.iv.ThumbScroll = 0
				}
				m.iv.Tx.resetView()
				m.iv.VideoTileMode = false
				return m.ensurePreview()
			}
			it := m.activePane().currentItem()
			if it == nil {
				return nil
			}
			return m.openStandard(*it)
		},
	})
	add(CmdDef{
		Name: "OpenByWin", Aliases: []string{"open"}, Modes: []Mode{ModeFiler, ModeImageViewer}, Category: "開く", Desc: "OS が決めるアプリで開く",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			var it *item
			if m.mode == ModeImageViewer {
				it = m.iv.current()
			} else {
				it = m.activePane().currentItem()
			}
			if it == nil {
				return nil
			}
			return m.startOpenOS(*it, false)
		},
	})
	add(CmdDef{
		Name: "OpenFolder", Modes: []Mode{ModeFiler}, Category: "開く", Desc: "フォルダをエクスプローラ等で開く",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			if it := m.activePane().currentItem(); it != nil {
				return m.reveal(*it)
			}
			return nil
		},
	})
	add(CmdDef{
		Name: "ShellContextMenu", Aliases: []string{"shellmenu", "winmenu"}, Modes: []Mode{ModeFiler}, Category: "開く", Desc: "OS のシェル/ファイルメニューを開く (Windows:右クリックメニュー / macOS・Linux・WSL:OS操作メニュー)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.startShellContextMenu()
		},
	})
	add(CmdDef{
		Name: "ContextMenu", Aliases: []string{"menu"}, Modes: []Mode{ModeFiler}, Category: "開く", Desc: "対象項目に応じたファイラー内コンテキストメニューを開く",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			m.openContextMenuOverlay()
			return nil
		},
	})
	add(CmdDef{
		Name: "FileEdit", Aliases: []string{"edit", "e"}, Modes: []Mode{ModeFiler, ModeTextViewer, ModeImageViewer}, Category: "外部連携", Desc: "設定されたテキストエディタで開く",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.startEdit()
		},
	})
	add(CmdDef{
		Name: "TextViewer", Aliases: []string{"view"}, Modes: []Mode{ModeFiler}, Category: "ビューア", Desc: "内蔵テキストビューアで開く",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			it := m.activePane().currentItem()
			if it == nil || it.kind != itFile {
				return nil
			}
			m.openTextViewerFor(*it)
			return nil
		},
	})
	add(CmdDef{
		Name: "ImageViewer", Modes: []Mode{ModeFiler}, Category: "ビューア", Desc: "内蔵イメージビューアで開く (動画なら代表フレーム拡大 / フォルダ・ZIP上ならサムネイル一覧)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			it := m.activePane().currentItem()
			if it == nil {
				return nil
			}
			return m.openImageViewer(*it, false)
		},
	})
	add(CmdDef{
		Name: "PlayVideo", Aliases: []string{"mpvwin"}, Modes: []Mode{ModeFiler, ModeImageViewer}, Category: "ビューア", Desc: "別窓で動画を再生 (mpv 音付き。未検出時は OS 既定アプリ)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.startPlayVideoWindow()
		},
	})
	add(CmdDef{
		Name: "PlayVideoInPane", Aliases: []string{"mpv", "play"}, Modes: []Mode{ModeFiler, ModeImageViewer}, Category: "ビューア", Desc: "同じ端末ペイン/ビューア内のその場に動画を再生 (mpv _kitty / _tct / _sixel)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			vo := ctx.Arg
			if vo == "" && len(ctx.Params) > 0 {
				vo = ctx.Params[0]
			}
			return m.startPlayVideoInPane(vo)
		},
	})
	add(CmdDef{
		Name: "ThumbnailEx", Aliases: []string{"Thumbnail", "thumb"}, Modes: []Mode{ModeFiler, ModeImageViewer}, Category: "ビューア", Desc: "画像の1枚⇔サムネイル格子一覧、または動画の代表1枚⇔コマタイル表示を切替",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			if m.mode == ModeImageViewer {
				if !m.iv.ThumbMode {
					if cur := m.iv.current(); cur != nil && isVideoFile(cur.name) {
						m.iv.VideoTileMode = !m.iv.VideoTileMode
						m.iv.Tx.resetView()
						if m.iv.VideoTileMode {
							cols, rows, enabled := resolveVideoTileGrid(m.appConfig().Preview.VideoTiles, false, true)
							if !enabled {
								m.iv.VideoTileMode = false
								m.setStatus("[preview].video_tiles が off のため代表1枚のみ表示します", false)
								return m.ensureImage()
							}
							m.setStatus(fmt.Sprintf("動画コマタイル表示 (%dx%d)", cols, rows), false)
						} else {
							m.setStatus("動画代表フレーム表示 (1枚)", false)
						}
						return m.ensureImage()
					}
				}
				m.iv.ThumbMode = !m.iv.ThumbMode
				if m.iv.ThumbMode {
					g := m.currentThumbLayout()
					m.iv.adjustThumbScroll(g.Cols, g.VisRows)
				}
				return m.ensurePreview()
			}
			var cur item
			if it := m.activePane().currentItem(); it != nil {
				cur = *it
			}
			return m.openImageViewer(cur, true)
		},
	})
	add(CmdDef{
		Name: "CopyPath", Aliases: []string{"ClipCopy", "yank"}, Category: "外部連携", Desc: "選択テキスト/画像 (WindowsローカルCF_DIB) またはパスをクリップボードへコピー",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			if m.mode == ModeTextViewer {
				if m.tv.StructTree != nil && !m.tv.StructTree.RawMode && !m.tv.HexMode {
					if node := m.tv.StructTree.currentNode(); node != nil {
						p := node.Path
						return func() tea.Msg {
							return copyMsg{text: p, err: copyTextEverywhere(p)}
						}
					}
				}
				if m.tv.hasSelection() {
					sel := m.tv.selectedText()
					return func() tea.Msg {
						return copyMsg{text: sel, err: copyTextEverywhere(sel)}
					}
				}
			}
			if m.mode == ModeImageViewer {
				if it := m.iv.current(); it != nil {
					return m.copyViewerImageOrPath(*it)
				}
				return nil
			}
			var it *item
			switch m.mode {
			case ModeTextViewer:
				it = &m.tv.Item
			default:
				it = m.activePane().currentItem()
			}
			if it == nil {
				return nil
			}
			return m.copyPath(*it)
		},
	})
	add(CmdDef{
		Name: "CopyFileName", Modes: []Mode{ModeFiler, ModeTextViewer, ModeImageViewer}, Category: "外部連携", Desc: "ファイル名・書式をクリップボードにコピー (_FN で名前のみ)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.startCopyFileName(ctx.HasParam("FN"), ctx.Arg)
		},
	})
	add(CmdDef{
		Name: "CopyFileInfo", Modes: []Mode{ModeFiler, ModeTextViewer, ModeImageViewer}, Category: "情報", Desc: "選択項目の詳細ファイル情報をクリップボードにコピー",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.startCopyFileInfo()
		},
	})
	add(CmdDef{
		Name: "ChangeViewMode", Modes: []Mode{ModeTextViewer}, Category: "ビューア", Desc: "テキスト ⇔ 16進ダンプ (HEX) 切替",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			m.tv.HexMode = !m.tv.HexMode
			m.tv.Scroll = 0
			return nil
		},
	})
	add(CmdDef{
		Name: "ShowLineNo", Modes: []Mode{ModeTextViewer}, Category: "ビューア", Desc: "行番号表示の切替",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			m.tv.ShowLineNo = !m.tv.ShowLineNo
			return nil
		},
	})
	add(CmdDef{
		Name: "WordWrap", Modes: []Mode{ModeTextViewer}, Category: "ビューア", Desc: "行折り返しの切替",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			m.tv.WordWrap = !m.tv.WordWrap
			return nil
		},
	})
	add(CmdDef{
		Name: "FindText", Modes: []Mode{ModeTextViewer}, Category: "ビューア", Desc: "テキストビューア内インクリメンタル検索",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			if ctx.Arg != "" {
				m.tv.updateSearch(ctx.Arg)
				return nil
			}
			m.tv.SearchStartLine = m.tv.CurLine
			m.tv.SearchStartCol = m.tv.CurCol
			m.tv.SearchStartScroll = m.tv.Scroll
			m.tv.SearchSaved = true
			return m.openTextInput("テキスト検索 (インクリメンタル)", "検索: ", "文字列 / /正規表現/ (入力中リアルタイム移動)", m.tv.Search, inpFindText)
		},
	})
	add(CmdDef{
		Name: "FindDown", Modes: []Mode{ModeTextViewer}, Category: "ビューア", Desc: "次の一致行へ",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			m.tv.jumpMatch(1)
			return nil
		},
	})
	add(CmdDef{
		Name: "FindUp", Modes: []Mode{ModeTextViewer}, Category: "ビューア", Desc: "前の一致行へ",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			m.tv.jumpMatch(-1)
			return nil
		},
	})
	add(CmdDef{
		Name: "TextTop", Modes: []Mode{ModeTextViewer}, Category: "ビューア", Desc: "テキストの先頭へ (数指定時は行番号)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			if m.handleStructTreeAction("top") {
				return nil
			}
			if ctx.HasCount {
				m.tv.jumpToLine(ctx.Count, max(1, m.bodyH()-2), false)
			} else {
				m.tv.jumpToLine(1, max(1, m.bodyH()-2), false)
			}
			return nil
		},
	})
	add(CmdDef{
		Name: "TextEnd", Modes: []Mode{ModeTextViewer}, Category: "ビューア", Desc: "テキストの末尾へ (数指定時は行番号)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			if m.handleStructTreeAction("end") {
				return nil
			}
			if ctx.HasCount {
				m.tv.jumpToLine(ctx.Count, max(1, m.bodyH()-2), false)
			} else {
				m.tv.jumpToLine(max(1, len(m.tv.Lines)), max(1, m.bodyH()-2), false)
			}
			return nil
		},
	})

	// ---- テキストビューア強化 (キャレット・選択・コードページ・構造ビューア・ナビ) ----
	add(CmdDef{
		Name: "CursorLeft", Modes: []Mode{ModeTextViewer}, Category: "ビューア", Desc: "キャレット左移動 (構造ツリーでは親/折畳)", Repeatable: true,
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			if m.handleStructTreeAction("collapse") {
				return nil
			}
			m.tv.moveCaretHoriz(-ctx.Count, max(1, m.bodyH()-2), false)
			return nil
		},
	})
	add(CmdDef{
		Name: "CursorRight", Modes: []Mode{ModeTextViewer}, Category: "ビューア", Desc: "キャレット右移動 (構造ツリーでは展開)", Repeatable: true,
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			if m.handleStructTreeAction("expand") {
				return nil
			}
			m.tv.moveCaretHoriz(ctx.Count, max(1, m.bodyH()-2), false)
			return nil
		},
	})
	add(CmdDef{
		Name: "WordLeft", Modes: []Mode{ModeTextViewer}, Category: "ビューア", Desc: "前の単語先頭へ", Repeatable: true,
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			m.tv.moveWord(-ctx.Count, max(1, m.bodyH()-2), false)
			return nil
		},
	})
	add(CmdDef{
		Name: "WordRight", Modes: []Mode{ModeTextViewer}, Category: "ビューア", Desc: "次の単語先頭へ", Repeatable: true,
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			m.tv.moveWord(ctx.Count, max(1, m.bodyH()-2), false)
			return nil
		},
	})
	add(CmdDef{
		Name: "LineTop", Modes: []Mode{ModeTextViewer}, Category: "ビューア", Desc: "行頭へ移動",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			m.tv.moveCaretLineEdge(false, max(1, m.bodyH()-2), false)
			return nil
		},
	})
	add(CmdDef{
		Name: "LineEnd", Modes: []Mode{ModeTextViewer}, Category: "ビューア", Desc: "行末へ移動",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			m.tv.moveCaretLineEdge(true, max(1, m.bodyH()-2), false)
			return nil
		},
	})
	add(CmdDef{
		Name: "SelectMode", Modes: []Mode{ModeTextViewer}, Category: "選択", Desc: "文字選択モードの切替",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			m.tv.startOrToggleSelection(tvSelChar)
			return nil
		},
	})
	add(CmdDef{
		Name: "SelLine", Modes: []Mode{ModeTextViewer}, Category: "選択", Desc: "行選択モードの切替",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			m.tv.startOrToggleSelection(tvSelLine)
			return nil
		},
	})
	add(CmdDef{
		Name: "BoxSelMode", Modes: []Mode{ModeTextViewer}, Category: "選択", Desc: "箱型 (矩形) 選択モードの切替",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			m.tv.startOrToggleSelection(tvSelBox)
			return nil
		},
	})
	add(CmdDef{
		Name: "SelCurWord", Modes: []Mode{ModeTextViewer}, Category: "選択", Desc: "カーソル位置の単語を選択",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			m.tv.selectCurWord()
			return nil
		},
	})
	add(CmdDef{
		Name: "SelectAll", Modes: []Mode{ModeTextViewer}, Category: "選択", Desc: "テキスト全体を選択",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			m.tv.selectAll()
			return nil
		},
	})
	add(CmdDef{
		Name: "CursorLeftSel", Modes: []Mode{ModeTextViewer}, Category: "選択", Desc: "左へ拡張選択", Repeatable: true,
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			m.tv.moveCaretHoriz(-ctx.Count, max(1, m.bodyH()-2), true)
			return nil
		},
	})
	add(CmdDef{
		Name: "CursorRightSel", Modes: []Mode{ModeTextViewer}, Category: "選択", Desc: "右へ拡張選択", Repeatable: true,
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			m.tv.moveCaretHoriz(ctx.Count, max(1, m.bodyH()-2), true)
			return nil
		},
	})
	add(CmdDef{
		Name: "LineTopSel", Modes: []Mode{ModeTextViewer}, Category: "選択", Desc: "行頭まで拡張選択",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			m.tv.moveCaretLineEdge(false, max(1, m.bodyH()-2), true)
			return nil
		},
	})
	add(CmdDef{
		Name: "LineEndSel", Modes: []Mode{ModeTextViewer}, Category: "選択", Desc: "行末まで拡張選択",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			m.tv.moveCaretLineEdge(true, max(1, m.bodyH()-2), true)
			return nil
		},
	})
	add(CmdDef{
		Name: "TextTopSel", Modes: []Mode{ModeTextViewer}, Category: "選択", Desc: "テキスト先頭まで拡張選択",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			ln := 1
			if ctx.HasCount && ctx.Count > 0 {
				ln = ctx.Count
			}
			m.tv.jumpToLine(ln, max(1, m.bodyH()-2), true)
			return nil
		},
	})
	add(CmdDef{
		Name: "TextEndSel", Modes: []Mode{ModeTextViewer}, Category: "選択", Desc: "テキスト末尾まで拡張選択",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			ln := max(1, len(m.tv.Lines))
			if ctx.HasCount && ctx.Count > 0 {
				ln = ctx.Count
			}
			m.tv.jumpToLine(ln, max(1, m.bodyH()-2), true)
			return nil
		},
	})
	add(CmdDef{
		Name: "JumpLine", Modes: []Mode{ModeTextViewer}, Category: "ビューア", Desc: "指定行番号へジャンプ (:120 または引数/入力)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			if ctx.HasCount && ctx.Count > 0 {
				m.tv.jumpToLine(ctx.Count, max(1, m.bodyH()-2), false)
				return nil
			}
			if ctx.Arg != "" {
				if n, err := strconv.Atoi(strings.TrimSpace(ctx.Arg)); err == nil && n > 0 {
					m.tv.jumpToLine(n, max(1, m.bodyH()-2), false)
					return nil
				}
			}
			return m.openTextInput("行ジャンプ (JumpLine)", "行番号: ", fmt.Sprintf("1..%d", max(1, len(m.tv.Lines))), strconv.Itoa(m.tv.CurLine+1), inpJumpLine)
		},
	})
	add(CmdDef{
		Name: "ChangeCodePage", Modes: []Mode{ModeTextViewer}, Category: "ビューア", Desc: "文字コード切替 (UTF-8 / Shift_JIS / EUC-JP / JIS / UTF-16 / Latin-1)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			arg := ctx.Arg
			if arg == "" && len(ctx.Params) > 0 {
				arg = ctx.Params[0]
			}
			if arg != "" {
				if m.tv.applyCodePage(arg) {
					m.setStatus("文字コードを切替えた: "+m.tv.Enc, false)
				} else {
					m.setStatus("指定の文字コードでは読めない: "+arg, true)
				}
				return nil
			}
			m.openCodePageOverlay()
			return nil
		},
	})
	add(CmdDef{
		Name: "ReloadFile", Modes: []Mode{ModeTextViewer}, Category: "ビューア", Desc: "表示中ファイルをディスクから再読込",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			m.reloadTextViewer()
			return nil
		},
	})
	add(CmdDef{
		Name: "Highlight", Modes: []Mode{ModeTextViewer}, Category: "ビューア", Desc: "検索一致箇所の強調表示 ON/OFF",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			m.tv.Highlight = applyToggleParam(m.tv.Highlight, ctx)
			m.setStatus(fmt.Sprintf("検索ハイライト: %v", m.tv.Highlight), false)
			return nil
		},
	})
	add(CmdDef{
		Name: "FixedLen", Modes: []Mode{ModeFiler, ModeTextViewer}, Category: "ビューア", Desc: "CSV / TSV を固定長列に揃えて表示",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			next := applyToggleParam(m.fixedLen, ctx)
			if m.mode == ModeTextViewer {
				next = applyToggleParam(m.tv.FixedLen, ctx)
				m.tv.FixedLen = next
			}
			m.fixedLen = next
			m.setStatus(fmt.Sprintf("固定長列整列 (FixedLen): %v", next), false)
			return nil
		},
	})
	add(CmdDef{
		Name: "ShowTAB", Modes: []Mode{ModeTextViewer}, Category: "ビューア", Desc: "タブ文字 (\\t) の可視化 ON/OFF",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			m.tv.ShowTAB = applyToggleParam(m.tv.ShowTAB, ctx)
			m.setStatus(fmt.Sprintf("TAB 可視表示: %v", m.tv.ShowTAB), false)
			return nil
		},
	})
	add(CmdDef{
		Name: "ShowCR", Modes: []Mode{ModeTextViewer}, Category: "ビューア", Desc: "改行記号 (CRLF/LF/CR) の可視化 ON/OFF",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			m.tv.ShowCR = applyToggleParam(m.tv.ShowCR, ctx)
			m.setStatus(fmt.Sprintf("改行記号可視表示: %v", m.tv.ShowCR), false)
			return nil
		},
	})
	add(CmdDef{
		Name: "SetTab", Modes: []Mode{ModeTextViewer}, Category: "ビューア", Desc: "タブストップ幅を設定 (1..16、既定4)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			arg := ctx.Arg
			if arg == "" && ctx.HasCount {
				arg = strconv.Itoa(ctx.Count)
			}
			if arg != "" {
				if n, err := strconv.Atoi(strings.TrimSpace(arg)); err == nil && n >= 1 && n <= 16 {
					m.tv.TabWidth = n
					m.setStatus(fmt.Sprintf("タブ幅を %d に設定した", n), false)
				} else {
					m.setStatus("タブ幅は 1..16 の整数を指定してください: "+arg, true)
				}
				return nil
			}
			return m.openTextInput("タブ幅設定 (SetTab)", "タブ幅: ", "1..16 (例: 4)", strconv.Itoa(m.tv.effectiveTabWidth()), inpSetTab)
		},
	})
	add(CmdDef{
		Name: "ViewTail", Modes: []Mode{ModeFiler}, Category: "ビューア", Desc: "ファイルの末尾を表示 (_R:逆順, 数値引数で行数)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			cur := m.current()
			if cur == nil || cur.kind != itFile {
				m.setStatus("ファイルを選択してください", true)
				return nil
			}
			nLines := 200
			if ctx.HasCount && ctx.Count > 0 {
				nLines = ctx.Count
			} else if ctx.Arg != "" {
				if n, err := strconv.Atoi(strings.TrimSpace(ctx.Arg)); err == nil && n > 0 {
					nLines = n
				}
			}
			m.recordViewHistory(*cur)
			m.tv = loadTextViewerTail(m.cfg, *cur, nLines, ctx.HasParam("R"))
			m.tv.FixedLen = m.fixedLen
			m.setMode(ModeTextViewer)
			return nil
		},
	})
	add(CmdDef{
		Name: "WatchTail", Modes: []Mode{ModeFiler, ModeTextViewer}, Category: "ビューア", Desc: "ファイル末尾の追記を自動監視 (tail -f 相当)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			if m.mode == ModeFiler {
				cur := m.current()
				if cur == nil || cur.kind != itFile {
					m.setStatus("監視するファイルを選択してください", true)
					return nil
				}
				m.recordViewHistory(*cur)
				m.tv = loadTextViewerTail(m.cfg, *cur, 200, false)
				m.tv.FixedLen = m.fixedLen
				m.tv.WatchTail = true
				m.tv.WatchGen++
				m.setMode(ModeTextViewer)
				m.setStatus("Tail 追記監視を開始: "+cur.name, false)
				return scheduleWatchTailTick(m.tv.WatchGen)
			}
			m.tv.WatchTail = applyToggleParam(m.tv.WatchTail, ctx)
			m.tv.WatchGen++
			if m.tv.WatchTail {
				m.setStatus("Tail 追記監視を開始した", false)
				return scheduleWatchTailTick(m.tv.WatchGen)
			}
			m.setStatus("Tail 追記監視を停止した", false)
			return nil
		},
	})
	add(CmdDef{
		Name: "JsonViewer", Modes: []Mode{ModeFiler, ModeTextViewer}, Category: "ビューア", Desc: "JSON を展開/折畳可能な構造ツリーで表示",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.openOrToggleStructViewer("json")
		},
	})
	add(CmdDef{
		Name: "XmlViewer", Modes: []Mode{ModeFiler, ModeTextViewer}, Category: "ビューア", Desc: "XML を展開/折畳可能な構造ツリーで表示",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.openOrToggleStructViewer("xml")
		},
	})
	add(CmdDef{
		Name: "FunctionList", Modes: []Mode{ModeTextViewer}, Category: "ビューア", Desc: "現在ファイルの関数・見出し一覧からジャンプ",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			m.openFunctionListOverlay()
			return nil
		},
	})
	add(CmdDef{
		Name: "FindMarkDown", Modes: []Mode{ModeTextViewer}, Category: "ビューア", Desc: "次の行マークへジャンプ", Repeatable: true,
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			m.jumpViewerLineMark(1)
			return nil
		},
	})
	add(CmdDef{
		Name: "FindMarkUp", Modes: []Mode{ModeTextViewer}, Category: "ビューア", Desc: "前の行マークへジャンプ", Repeatable: true,
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			m.jumpViewerLineMark(-1)
			return nil
		},
	})
	add(CmdDef{
		Name: "SearchPair", Modes: []Mode{ModeTextViewer}, Category: "ビューア", Desc: "対応する括弧 () [] {} <> へジャンプ",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			if _, _, ok := m.tv.findMatchingPair(max(1, m.bodyH()-2)); !ok {
				m.setStatus("対応する括弧が見つからない", false)
			}
			return nil
		},
	})
	add(CmdDef{
		Name: "OpenURL", Modes: []Mode{ModeTextViewer}, Category: "外部連携", Desc: "カーソル付近の URL をブラウザで開く",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.openURLInViewerCmd()
		},
	})
	add(CmdDef{
		Name: "Grep", Aliases: []string{"grep", "rg"}, Modes: []Mode{ModeFiler, ModeTextViewer}, Category: "検索", Desc: "rg で文字列検索し仮想リスト @grep に表示 (Enter で該当行へ)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			if ctx.Arg != "" {
				return m.startGrepCmd(ctx.Arg)
			}
			if len(ctx.Params) > 0 {
				return m.startGrepCmd(strings.Join(ctx.Params, "_"))
			}
			return m.openGrepPrompt("")
		},
	})
	add(CmdDef{
		Name: "Grep2", Modes: []Mode{ModeFiler, ModeTextViewer}, Category: "検索", Desc: "GREP 検索を実行 (rg フロントエンド)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			if ctx.Arg != "" {
				return m.startGrepCmd(ctx.Arg)
			}
			if len(ctx.Params) > 0 {
				return m.startGrepCmd(strings.Join(ctx.Params, "_"))
			}
			return m.openGrepPrompt("")
		},
	})
	add(CmdDef{
		Name: "GitViewer", Modes: []Mode{ModeFiler}, Category: "Git", Desc: "Git コミット履歴を仮想リスト @gitlog に表示 (_N履歴制限数, _CP:カーソル項目)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.startGitViewer(ctx)
		},
	})
	add(CmdDef{
		Name: "GitDiff", Modes: []Mode{ModeFiler}, Category: "Git", Desc: "カーソル位置の Git 差分を表示 (_HD:HEADから, _XT:外部diffツール)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.startGitDiff(ctx)
		},
	})
	add(CmdDef{
		Name: "GitGrep", Modes: []Mode{ModeFiler}, Category: "Git", Desc: "Git リポジトリ内を git grep で検索し @grep に表示",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			if ctx.Arg != "" {
				return m.startGitGrepCmd(ctx.Arg)
			}
			if len(ctx.Params) > 0 {
				return m.startGitGrepCmd(strings.Join(ctx.Params, "_"))
			}
			return m.openGitGrepPrompt()
		},
	})
	add(CmdDef{
		Name: "SelGitChanged", Modes: []Mode{ModeFiler}, Category: "Git", Desc: "Git 作業ツリーで変更された項目を一括選択",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.selGitChangedCmd()
		},
	})
	add(CmdDef{
		Name: "RepositoryList", Modes: []Mode{ModeFiler}, Category: "Git", Desc: "履歴・登録・開いている場所の Git リポジトリ一覧を開いて移動",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.openRepositoryListCmd()
		},
	})
	add(CmdDef{
		Name: "OpenGitURL", Modes: []Mode{ModeFiler}, Category: "Git", Desc: "現在のリポジトリのリモート URL をブラウザで開く",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.openGitURLCmd()
		},
	})
	add(CmdDef{
		Name: "FindDuplDlg", Modes: []Mode{ModeFiler}, Category: "検索", Desc: "サイズ絞込+SHA-256 で重複ファイルを検索 (_LR:左右ペイン)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.startFindDuplCmd(ctx.HasParam("LR"))
		},
	})
	add(CmdDef{
		Name: "CountLines", Modes: []Mode{ModeFiler}, Category: "情報", Desc: "対象ファイルのテキスト行数をカウント (_CC:クリップボード / _LS:一覧表示 / _ファイル名)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.startCountLinesCmd(ctx)
		},
	})
	add(CmdDef{
		Name: "FileExtList", Modes: []Mode{ModeFiler}, Category: "一覧", Desc: "拡張子別の件数・合計サイズ一覧を表示して絞込 (_CP:カーソルフォルダ)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.openFileExtListCmd(ctx.HasParam("CP"))
		},
	})
	add(CmdDef{
		Name: "NextFile", Modes: []Mode{ModeImageViewer, ModeTextViewer}, Category: "ビューア", Desc: "次の画像/ファイルへ移動",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			if m.mode == ModeTextViewer {
				m.stepTextViewerFile(ctx.Count)
				return m.ensurePreview()
			}
			m.iv.step(ctx.Count)
			if m.iv.ThumbMode {
				g := m.currentThumbLayout()
				m.iv.adjustThumbScroll(g.Cols, g.VisRows)
			}
			return m.ensurePreview()
		},
	})
	add(CmdDef{
		Name: "PrevFile", Modes: []Mode{ModeImageViewer, ModeTextViewer}, Category: "ビューア", Desc: "前の画像/ファイルへ移動",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			if m.mode == ModeTextViewer {
				m.stepTextViewerFile(-ctx.Count)
				return m.ensurePreview()
			}
			m.iv.step(-ctx.Count)
			if m.iv.ThumbMode {
				g := m.currentThumbLayout()
				m.iv.adjustThumbScroll(g.Cols, g.VisRows)
			}
			return m.ensurePreview()
		},
	})
	add(CmdDef{
		Name: "Close", Modes: []Mode{ModeTextViewer, ModeImageViewer, ModeLogTask}, Category: "ビューア", Desc: "ビューア/タスク画面を閉じてファイラーに戻る",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			if m.mode == ModeTextViewer && m.appCfg.General.RestoreViewLine && m.tv.Item.path != "" && m.tv.Item.gitHash == "" {
				base := m.tv.Item
				base.grepLine = 0
				m.recordViewLine(base.key(), m.tv.Scroll)
			}
			if m.mode == ModeImageViewer {
				if cur := m.iv.current(); cur != nil {
					ap := m.activePane()
					for i, r := range ap.Rows {
						if !r.header && sameKey(r.it.key(), cur.key()) {
							ap.setSel(i, m.listHeight())
							break
						}
					}
				}
			}
			if m.mode == ModeTextViewer && m.metaReturn {
				m.metaReturn = false
				m.setMode(ModeImageViewer)
				return m.ensurePreview()
			}
			m.metaReturn = false
			m.setMode(ModeFiler)
			return m.ensurePreview()
		},
	})

	// ---- 仮想の一覧とフォルダの往復 ----
	add(CmdDef{
		Name: "ToggleItemFolder", Modes: []Mode{ModeFiler}, Category: "移動", Desc: "検索の結果などの一覧 ⇔ 選んだ項目のあるフォルダを往復",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.toggleItemFolder(m.activePane())
		},
	})
	add(CmdDef{
		Name: "ItemDirToOpp", Modes: []Mode{ModeFiler}, Category: "2画面", Desc: "選んだ項目のあるフォルダ (フォルダならその中) を反対側に開く",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.openItemDirInOpposite()
		},
	})

	// ---- Vim 拡張 & システム ----
	add(CmdDef{
		Name: "InputCommands", Aliases: []string{"cmd"}, Category: "Vim", Desc: "コマンド行 (:) を開いて機能名で検索・実行",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.openCommandLine()
		},
	})
	add(CmdDef{
		Name: "KeyList", Aliases: []string{"help"}, Category: "システム", Desc: "現在モードのキー・機能名・説明一覧 (?) を表示",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			m.openHelpOverlay()
			return nil
		},
	})
	add(CmdDef{
		Name: "OptionDlg", Aliases: []string{"options", "opt"}, Category: "設定", Desc: "オプション設定画面を開き、state/nyancli.local.toml へ保存して即時反映",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			param := ctx.Arg
			if param == "" && len(ctx.Params) > 0 {
				param = ctx.Params[0]
			}
			return m.openOptionDlg(param)
		},
	})
	add(CmdDef{
		Name: "RepeatLastCmd", Aliases: []string{"repeat"}, Modes: []Mode{ModeFiler}, Category: "Vim", Desc: "直前の操作を繰り返す (.)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			if m.lastRepeat.Raw == "" || len(m.lastRepeat.Calls) == 0 || strings.EqualFold(m.lastRepeat.Calls[0].Name, "RepeatLastCmd") {
				m.setStatus("繰り返せる直前操作がない", false)
				return nil
			}
			return m.runPipeline(m.lastRepeat, ctx.Count, ctx.HasCount, ".", true)
		},
	})
	add(CmdDef{
		Name: "VimMarkSet", Aliases: []string{"MarkSet", "mark"}, Modes: []Mode{ModeFiler}, Category: "Vim", Desc: "現在位置を Vim マーク (a-z) に記憶",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			if ctx.Arg != "" {
				r := []rune(strings.TrimSpace(ctx.Arg))[0]
				m.setVimMark(r)
				return nil
			}
			m.pendingMarkSet = true
			m.setStatus("Vim マーク登録 [a-z]: キーを押してください (Esc で取消)", false)
			return nil
		},
	})
	add(CmdDef{
		Name: "JumpVimMark", Aliases: []string{"JumpMark"}, Modes: []Mode{ModeFiler}, Category: "Vim", Desc: "登録した Vim マーク ('a'-'z' / ''で一覧) へジャンプ",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			if ctx.Arg != "" {
				r := []rune(strings.TrimSpace(ctx.Arg))[0]
				return m.jumpVimMark(r)
			}
			m.pendingMarkJump = true
			m.setStatus("Vim マーク移動 [a-z / ' で一覧]: キーを押してください (Esc で取消)", false)
			return nil
		},
	})
	add(CmdDef{
		Name: "VimMarkList", Aliases: []string{"marks"}, Modes: []Mode{ModeFiler}, Category: "Vim", Desc: "Vim マーク一覧を開く",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			m.openMarkListOverlay()
			return nil
		},
	})
	add(CmdDef{
		Name: "NextVimMark", Modes: []Mode{ModeFiler}, Category: "Vim", Desc: "次の Vim マーク位置へ移動",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.stepVimMark(1)
		},
	})
	add(CmdDef{
		Name: "PrevVimMark", Modes: []Mode{ModeFiler}, Category: "Vim", Desc: "前の Vim マーク位置へ移動",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.stepVimMark(-1)
		},
	})

	// ---- ワークリスト (@work / NyanFi .nwl 取込対応) ----
	add(CmdDef{
		Name: "WorkList", Modes: []Mode{ModeFiler, ModeImageViewer}, Category: "ワークリスト", Desc: "ワークリスト (@work) の表示切替 (_OP:反対側 / _RL:再読込 / _DI:無効項目削除 / ファイル指定読込)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			if m.mode == ModeImageViewer {
				m.setMode(ModeFiler)
			}
			if ctx.Arg != "" {
				return m.loadWorkListByArg(ctx.Arg)
			}
			return m.openOrToggleWorkList(ctx.HasParam("OP"), ctx.HasParam("RL"), ctx.HasParam("DI"))
		},
	})
	add(CmdDef{
		Name: "HomeWorkList", Modes: []Mode{ModeFiler, ModeImageViewer}, Category: "ワークリスト", Desc: "既定のワークリストを開き直す",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			if m.mode == ModeImageViewer {
				m.setMode(ModeFiler)
			}
			return m.openHomeWorkList()
		},
	})
	add(CmdDef{
		Name: "NewWorkList", Modes: []Mode{ModeFiler, ModeImageViewer}, Category: "ワークリスト", Desc: "空の新規ワークリストを作成して開く",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			if m.mode == ModeImageViewer {
				m.setMode(ModeFiler)
			}
			return m.startNewWorkList()
		},
	})
	add(CmdDef{
		Name: "LoadWorkList", Modes: []Mode{ModeFiler, ModeImageViewer}, Category: "ワークリスト", Desc: "保存済みワークリスト / NyanFi .nwl を選択して読込",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			if m.mode == ModeImageViewer {
				m.setMode(ModeFiler)
			}
			return m.loadWorkListByArg(ctx.Arg)
		},
	})
	add(CmdDef{
		Name: "SaveWorkList", Modes: []Mode{ModeFiler, ModeImageViewer}, Category: "ワークリスト", Desc: "現在のワークリストを上書き保存 (state/worklists/*.json)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.saveCurrentWorkList(ctx.Arg)
		},
	})
	add(CmdDef{
		Name: "SaveAsWorkList", Modes: []Mode{ModeFiler, ModeImageViewer}, Category: "ワークリスト", Desc: "ワークリストに名前を付けて保存 (_FL:現在のファイル一覧をそのまま保存)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			if ctx.Arg != "" && !ctx.HasParam("FL") {
				return m.commitSaveAsWorkList(ctx.Arg, nil)
			}
			return m.openSaveAsWorkListOverlay(ctx.HasParam("FL"))
		},
	})
	add(CmdDef{
		Name: "SendToWorkList", Modes: []Mode{ModeFiler, ModeImageViewer}, Category: "ワークリスト", Desc: "選択/カーソル位置の項目をワークリストへ送る",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.sendToWorkListCmd()
		},
	})
	add(CmdDef{
		Name: "SelWorkItem", Modes: []Mode{ModeFiler, ModeImageViewer}, Category: "ワークリスト", Desc: "ワークリストに含まれる項目を現在ペインで選択状態にする",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.selWorkItem()
		},
	})
	add(CmdDef{
		Name: "SetAlias", Modes: []Mode{ModeFiler}, Category: "ワークリスト", Desc: "ワークリスト項目のエイリアス(別名)を設定・解除",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.startSetAlias(ctx.Arg)
		},
	})
	add(CmdDef{
		Name: "InsSeparator", Modes: []Mode{ModeFiler}, Category: "ワークリスト", Desc: "ワークリスト内のカーソル位置に区切り行 (-----) を挿入",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.insWorkSeparator()
		},
	})
	add(CmdDef{
		Name: "WorkItemUP", Modes: []Mode{ModeFiler}, Category: "ワークリスト", Desc: "ワークリスト内でカーソル位置項目を1つ上へ移動", Repeatable: true,
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.moveWorkItemStep(-ctx.Count)
		},
	})
	add(CmdDef{
		Name: "WorkItemDown", Modes: []Mode{ModeFiler}, Category: "ワークリスト", Desc: "ワークリスト内でカーソル位置項目を1つ下へ移動", Repeatable: true,
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.moveWorkItemStep(ctx.Count)
		},
	})
	add(CmdDef{
		Name: "WorkItemMove", Modes: []Mode{ModeFiler}, Category: "ワークリスト", Desc: "ワークリスト内で選択した項目群をカーソル位置へ移動",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.moveSelectedWorkItemsToCursor()
		},
	})

	// ---- 栞 (メモ付き項目ブックマーク) ----
	add(CmdDef{
		Name: "Mark", Modes: []Mode{ModeFiler, ModeImageViewer, ModeTextViewer}, Category: "栞", Desc: "項目に栞 / V内は現在行に行マークを登録・解除 (_FILE:ファイル栞)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			if m.mode == ModeTextViewer && !ctx.HasParam("FILE") && !ctx.HasParam("IM") {
				m.toggleViewerLineMark()
				return nil
			}
			return m.execBookmarkCmd(ctx)
		},
	})
	add(CmdDef{
		Name: "ClearMark", Modes: []Mode{ModeFiler, ModeImageViewer, ModeTextViewer}, Category: "栞", Desc: "現在フォルダ以下の栞 / V内は行マークを解除 (_AL:全消去)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			if m.mode == ModeTextViewer && !ctx.HasParam("FILE") {
				m.tv.Marks = map[int]string{}
				m.setStatus("行マークをすべて解除した", false)
				return nil
			}
			return m.clearBookmarksCmd(ctx)
		},
	})
	add(CmdDef{
		Name: "MarkList", Modes: []Mode{ModeFiler, ModeImageViewer, ModeTextViewer}, Category: "栞", Desc: "栞一覧 / V内は行マーク一覧を開いて検索・ジャンプ",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			if m.mode == ModeTextViewer && !ctx.HasParam("FILE") {
				m.openViewerLineMarkList()
				return nil
			}
			return m.openBookmarkListOverlay()
		},
	})
	add(CmdDef{
		Name: "FindMark", Modes: []Mode{ModeFiler}, Category: "栞", Desc: "登録された栞項目を検索し、その場所へジャンプ (_OP:反対側)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.findMarksCmd(ctx)
		},
	})
	add(CmdDef{
		Name: "SelMark", Modes: []Mode{ModeFiler, ModeImageViewer}, Category: "栞", Desc: "現在の一覧で栞が付いている項目をすべて選択",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.selBookmarkedItems()
		},
	})
	add(CmdDef{
		Name: "MarkMask", Modes: []Mode{ModeFiler}, Category: "栞", Desc: "栞が付いた項目のみを表示する絞り込みを切替 (_CA:解除)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.toggleMarkMask(ctx.HasParam("CA"))
		},
	})
	add(CmdDef{
		Name: "NextMark", Modes: []Mode{ModeFiler, ModeImageViewer}, Category: "栞", Desc: "次の栞が付いた項目へカーソル移動", Repeatable: true,
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.stepBookmark(1)
		},
	})
	add(CmdDef{
		Name: "PrevMark", Modes: []Mode{ModeFiler, ModeImageViewer}, Category: "栞", Desc: "前の栞が付いた項目へカーソル移動", Repeatable: true,
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.stepBookmark(-1)
		},
	})

	// ---- タグ管理 (state/tags.json / TAGDATA.TXT 取込対応) ----
	add(CmdDef{
		Name: "SetTag", Modes: []Mode{ModeFiler, ModeImageViewer}, Category: "タグ", Desc: "項目にタグを上書き設定 (複数指定は ; または , 区切り)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.startTagCommand("set", ctx.Arg)
		},
	})
	add(CmdDef{
		Name: "AddTag", Modes: []Mode{ModeFiler, ModeImageViewer}, Category: "タグ", Desc: "項目の既存タグを維持したまま新しいタグを追加",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.startTagCommand("add", ctx.Arg)
		},
	})
	add(CmdDef{
		Name: "DelTag", Modes: []Mode{ModeFiler, ModeImageViewer}, Category: "タグ", Desc: "項目から指定タグを削除 (空欄ですべて削除)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.startTagCommand("del", ctx.Arg)
		},
	})
	add(CmdDef{
		Name: "FindTag", Modes: []Mode{ModeFiler}, Category: "タグ", Desc: "タグを指定して対象項目の一覧 (@tag:...) を表示 (_OP:反対側)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.startFindTagCmd(ctx.Arg, ctx.HasParam("OP"))
		},
	})
	add(CmdDef{
		Name: "TagSelect", Modes: []Mode{ModeFiler, ModeImageViewer}, Category: "タグ", Desc: "指定タグが付いた項目を現在ペインで一括選択 (* で全タグ付き)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.startTagSelectCmd(ctx.Arg)
		},
	})
	add(CmdDef{
		Name: "TrimTagData", Modes: []Mode{ModeFiler}, Category: "タグ", Desc: "存在しないパスの古いタグ記録を掃除して保存",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.trimTagDataCmd()
		},
	})

	// ---- 履歴・ディレクトリスタック ----
	add(CmdDef{
		Name: "ViewHistory", Modes: []Mode{ModeFiler, ModeTextViewer, ModeImageViewer}, Category: "履歴", Desc: "閲覧したファイルの履歴一覧を開く (_FF:絞込フォーカス / _CA:全消去)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.openItemHistoryOverlay("view", ctx.HasParam("FF"), ctx.HasParam("CA") || ctx.HasParam("CL"), false)
		},
	})
	add(CmdDef{
		Name: "EditHistory", Modes: []Mode{ModeFiler, ModeTextViewer}, Category: "履歴", Desc: "外部エディタで編集したファイルの履歴一覧を開く (_FF:絞込フォーカス / _CA:全消去)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.openItemHistoryOverlay("edit", ctx.HasParam("FF"), ctx.HasParam("CA") || ctx.HasParam("CL"), false)
		},
	})
	add(CmdDef{
		Name: "RecentList", Modes: []Mode{ModeFiler}, Category: "履歴", Desc: "最近使ったファイル・フォルダ一覧 (履歴 + OS Recent .lnk) を開く",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.openItemHistoryOverlay("recent", ctx.HasParam("FF"), ctx.HasParam("CA") || ctx.HasParam("CL"), ctx.HasParam("DL") || ctx.HasParam("BL"))
		},
	})
	add(CmdDef{
		Name: "PushDir", Aliases: []string{"pushd"}, Modes: []Mode{ModeFiler}, Category: "履歴", Desc: "現在のディレクトリをスタックに積む (_OP:反対側ペイン)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.pushDirCmd(ctx.HasParam("OP"))
		},
	})
	add(CmdDef{
		Name: "PopDir", Aliases: []string{"popd"}, Modes: []Mode{ModeFiler}, Category: "履歴", Desc: "スタック末尾のディレクトリを取り出して移動 (_OP:反対側ペイン)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.popDirCmd(ctx.HasParam("OP"))
		},
	})
	add(CmdDef{
		Name: "DirStack", Aliases: []string{"dirs"}, Modes: []Mode{ModeFiler}, Category: "履歴", Desc: "ディレクトリスタック一覧を開いて選択位置へ戻る",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.openDirStackOverlay()
		},
	})
	add(CmdDef{
		Name: "TaskMan", Aliases: []string{"ToLog", "tasks"}, Modes: []Mode{ModeFiler}, Category: "システム", Desc: "タスク管理・操作ログ画面を開く",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			m.setMode(ModeLogTask)
			return nil
		},
	})
	add(CmdDef{
		Name: "TogglePauseTask", Modes: []Mode{ModeLogTask}, Category: "システム", Desc: "選択タスクの一時停止/再開",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			tasks := m.tasks.Snapshot()
			if m.logSel >= 0 && m.logSel < len(tasks) {
				m.tasks.TogglePause(tasks[m.logSel].ID)
			}
			return nil
		},
	})
	add(CmdDef{
		Name: "CancelTask", Modes: []Mode{ModeLogTask}, Category: "システム", Desc: "選択タスクをキャンセル",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			tasks := m.tasks.Snapshot()
			if m.logSel >= 0 && m.logSel < len(tasks) {
				m.tasks.Cancel(tasks[m.logSel].ID)
			}
			return nil
		},
	})
	add(CmdDef{
		Name: "ClearFinishedTasks", Modes: []Mode{ModeLogTask}, Category: "システム", Desc: "完了済みタスクを一覧から消去",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			m.tasks.ClearFinished()
			m.logSel = 0
			return nil
		},
	})
	// ---- イメージビューアの拡大・パン・回転・反転・グレースケール・類似画像 ----
	add(CmdDef{
		Name: "ZoomIn", Modes: []Mode{ModeImageViewer}, Category: "ビューア", Desc: "画像を拡大 (+)", Repeatable: true,
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.ivApplyZoomDelta(true)
		},
	})
	add(CmdDef{
		Name: "ZoomOut", Modes: []Mode{ModeImageViewer}, Category: "ビューア", Desc: "画像を縮小 (-)", Repeatable: true,
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.ivApplyZoomDelta(false)
		},
	})
	add(CmdDef{
		Name: "EqualSize", Modes: []Mode{ModeImageViewer}, Category: "ビューア", Desc: "画像を等倍 (100%) で表示 (=)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.ivSetEqualSize()
		},
	})
	add(CmdDef{
		Name: "FittedSize", Modes: []Mode{ModeImageViewer}, Category: "ビューア", Desc: "画像を画面枠にフィット (0)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.ivSetFittedSize()
		},
	})
	add(CmdDef{
		Name: "ScrollUp", Modes: []Mode{ModeImageViewer}, Category: "ビューア", Desc: "拡大画像を上へスクロール (Shift+Up)", Repeatable: true,
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.ivScroll(0, -1, ctx.Count)
		},
	})
	add(CmdDef{
		Name: "ScrollDown", Modes: []Mode{ModeImageViewer}, Category: "ビューア", Desc: "拡大画像を下へスクロール (Shift+Down)", Repeatable: true,
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.ivScroll(0, 1, ctx.Count)
		},
	})
	add(CmdDef{
		Name: "ScrollLeft", Modes: []Mode{ModeImageViewer}, Category: "ビューア", Desc: "拡大画像を左へスクロール (Shift+Left)", Repeatable: true,
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.ivScroll(-1, 0, ctx.Count)
		},
	})
	add(CmdDef{
		Name: "ScrollRight", Modes: []Mode{ModeImageViewer}, Category: "ビューア", Desc: "拡大画像を右へスクロール (Shift+Right)", Repeatable: true,
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.ivScroll(1, 0, ctx.Count)
		},
	})
	add(CmdDef{
		Name: "RotateRight", Modes: []Mode{ModeImageViewer}, Category: "ビューア", Desc: "表示画像を時計回りに90°回転 (R)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.ivApplyTransform("rotR")
		},
	})
	add(CmdDef{
		Name: "RotateLeft", Modes: []Mode{ModeImageViewer}, Category: "ビューア", Desc: "表示画像を反時計回りに90°回転 (Shift+R)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.ivApplyTransform("rotL")
		},
	})
	add(CmdDef{
		Name: "FlipHorz", Modes: []Mode{ModeImageViewer}, Category: "ビューア", Desc: "表示画像を左右反転 (H)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.ivApplyTransform("flipH")
		},
	})
	add(CmdDef{
		Name: "FlipVert", Modes: []Mode{ModeImageViewer}, Category: "ビューア", Desc: "表示画像を上下反転 (V)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.ivApplyTransform("flipV")
		},
	})
	add(CmdDef{
		Name: "GrayScale", Modes: []Mode{ModeImageViewer}, Category: "ビューア", Desc: "表示画像のグレースケール切替 (Alt+G)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.ivApplyTransform("gray")
		},
	})
	add(CmdDef{
		Name: "SimilarImage", Modes: []Mode{ModeImageViewer}, Category: "ビューア", Desc: "表示中の画像に似た順 (dHash) に並び替え (Shift+S)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.ivSortSimilarImage()
		},
	})
	add(CmdDef{
		Name: "SimilarSort", Modes: []Mode{ModeFiler}, Category: "表示", Desc: "選択中の画像に似た順 (dHash) にペインをソート",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.filerSortSimilar()
		},
	})

	// ---- 自動化・フォルダ別設定・Windows連携・外部シェル ----
	add(CmdDef{
		Name: "ExeCommands", Aliases: []string{"exe"}, Modes: []Mode{ModeFiler, ModeTextViewer, ModeImageViewer}, Category: "システム", Desc: "制御文(If/Repeat/Goto/Set/Echo/Input/MsgBox)対応コマンド群または :@コマンドファイル を実行",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			arg := strings.TrimSpace(ctx.Arg)
			if arg == "" && len(ctx.Params) > 0 {
				arg = strings.Join(ctx.Params, ":")
			}
			if arg == "" {
				return m.openCommandLine()
			}
			return m.runExeCommands(arg, "", nil)
		},
	})
	add(CmdDef{
		Name: "CmdFileList", Modes: []Mode{ModeFiler, ModeTextViewer, ModeImageViewer}, Category: "システム", Desc: "コマンドファイル一覧 (.nbt / .cmd) を表示して実行 (:@ファイル名 と同等)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			m.openCmdFileListOverlay()
			return nil
		},
	})
	add(CmdDef{
		Name: "DotNyanDlg", Modes: []Mode{ModeFiler}, Category: "設定", Desc: "現在フォルダのフォルダ別設定 (.nyancli.toml) を作成・編集 (inherit で親継承、NyanFi .nyanfi は非参照)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.openDotNyanDlg()
		},
	})
	add(CmdDef{
		Name: "EditIniFile", Modes: []Mode{ModeFiler}, Category: "設定", Desc: "設定ファイル (state/nyancli.local.toml または nyancli.toml) をエディタで編集し終了時に再読込",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			p := ctx.Arg
			if p == "" && len(ctx.Params) > 0 {
				p = ctx.Params[0]
			}
			return m.editIniFileCmd(p)
		},
	})
	add(CmdDef{
		Name: "ExeCommandLine", Aliases: []string{"shellcmd"}, Modes: []Mode{ModeFiler}, Category: "外部連携", Desc: "現在ディレクトリで外部コマンドを実行 (!cmd)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.openExeCommandLine(ctx.Arg)
		},
	})
	add(CmdDef{
		Name: "CommandPrompt", Aliases: []string{"shell"}, Modes: []Mode{ModeFiler}, Category: "外部連携", Desc: "開いているフォルダでコンソール/シェルを開く (_CR: カーソル下。[external].shell・各OS端末/SSH対応)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.launchCommandPromptWithMode(ctx.HasParam("CR") || ctx.HasParam("CS"), ctx.Arg)
		},
	})
	add(CmdDef{
		Name: "CopyToClip", Modes: []Mode{ModeFiler}, Category: "ファイル操作", Desc: "[Windows専用] 選択ファイルを CF_HDROP として Windows クリップボードへコピー",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.copyOrCutFilesToWinClip(false)
		},
	})
	add(CmdDef{
		Name: "DragOut", Aliases: []string{"dragout", "drag"}, Modes: []Mode{ModeFiler}, Category: "ファイル操作", Desc: "[Windows専用] 選択ファイルを持った小窓を出し、そこから別のアプリの窓へドラッグして渡す (既定はコピー、Shift で移動)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.startDragOut()
		},
	})
	add(CmdDef{
		Name: "CutToClip", Modes: []Mode{ModeFiler}, Category: "ファイル操作", Desc: "[Windows専用] 選択ファイルを移動用 CF_HDROP として Windows クリップボードへ切り取り",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.copyOrCutFilesToWinClip(true)
		},
	})
	add(CmdDef{
		Name: "Paste", Modes: []Mode{ModeFiler}, Category: "ファイル操作", Desc: "[Windows専用] Windows クリップボードのファイル群 (CF_HDROP) を現在フォルダへ貼り付け",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.pasteFromWinClip()
		},
	})
	add(CmdDef{
		Name: "PropertyDlg", Modes: []Mode{ModeFiler, ModeTextViewer, ModeImageViewer}, Category: "ファイル操作", Desc: "[Windows専用] 選択項目のエクスプローラープロパティダイアログを開く",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.openWinPropertyDlg()
		},
	})
	add(CmdDef{
		Name: "CreateShortcut", Modes: []Mode{ModeFiler}, Category: "ファイル操作", Desc: "[Windows専用] 選択項目の Windows ショートカット (.lnk) を COM IShellLinkW で作成",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.startCreateShortcut()
		},
	})
	add(CmdDef{
		Name: "LinkToOpp", Modes: []Mode{ModeFiler}, Category: "ディレクトリ", Desc: "リンク先を反対側に開く (.lnk・シンボリックリンク。フォルダはそのフォルダ、ファイルはそのフォルダでカーソルを合わせる。パラメータ TO で反対側へ移る)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.linkToOpp(ctx.HasParam("TO"))
		},
	})
	add(CmdDef{
		Name: "CloudFetchPreview", Modes: []Mode{ModeFiler}, Category: "表示", Desc: "オンラインのみのファイル (Box Drive・OneDrive など) をダウンロードしてプレビューに出す (確認あり。大きいものは取らない)",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			cur := m.current()
			if cur == nil {
				return nil
			}
			return m.cloudFetchPreview(*cur, false)
		},
	})
	add(CmdDef{
		Name: "CreateHardLink", Modes: []Mode{ModeFiler}, Category: "ファイル操作", Desc: "[Windows専用] 選択ファイルのハードリンクを CreateHardLinkW で作成",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			return m.startCreateHardLink()
		},
	})

	add(CmdDef{
		Name: "Exit", Aliases: []string{"q", "quit"}, Category: "システム", Desc: "ファイラーを終了",
		Run: func(m *model, ctx CmdContext) tea.Cmd {
			if m.appCfg.General.ConfirmExit && !ctx.HasParam("NC") {
				m.ov = overlayState{
					kind:       ovConfirm,
					title:      "終了の確認",
					cnfPurpose: cnfExit,
					cnfPrompt:  "2画面ファイラーを終了しますか?",
				}
				return nil
			}
			return m.quitApp()
		},
	})

	return reg
}
