package main

// マウス。GUI 版 (nyancli-gui.exe) の窓と、端末版 (nyancli) の端末から届く
// (端末版は [general] tui_mouse = true のとき。オンの間、端末の文字の選択は Shift + ドラッグ)。
//   - 一覧の行を左クリック: その画面に移り、その行を選ぶ。同じ行をすばやく 2 回で開く (Enter と同じ)
//   - 一覧の行を右クリック: その行を選んで、エクスプローラーと同じ OS のメニュー (x の ShellContextMenu) を選んだ行の下に開く。
//     ファイラーのメニューは Shift+X
//   - パス欄 (見出しの 2 行目) を左クリック: その画面のパス欄の編集に入る (InputDir。Enter で開く・Esc で取り消す)
//   - ホイール: 一覧の上ならその画面を 3 行ずつ動かす。プレビューの上ならプレビューを送る。
//     ダイアログ・ビューアでは ↑↓ キーと同じ
//   - 文字の入力中 (名前の変更・パス欄の編集・検索など) の右クリック: クリップボードの文字をその欄に貼る (input_paste.go)

import (
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

const (
	mouseHeaderLines = 3 // header() の行数 (bodyH と同じ前提)
	mouseWheelLines  = 3
	mouseDoubleClick = 450 * time.Millisecond
)

// mouseClickState は 2 回クリックの判定に使う直前のクリック
type mouseClickState struct {
	pane, row int
	at        time.Time
}

// listHit は画面の座標 (セル) が一覧のどの画面・どの行かを返す。row は p.Rows の番号 (行が無いところは -1)
func (m *model) listHit(x, y int) (pane, row int, ok bool) {
	if m.ov.kind != ovNone || m.mode != ModeFiler {
		return 0, 0, false
	}
	by := y - mouseHeaderLines
	bh := m.bodyH()
	if by < 0 || by >= bh || x < 0 || x >= m.w {
		return 0, 0, false
	}
	t := m.activeTab()
	pane = -1
	switch {
	case m.layout == LayoutWidePreview:
		lw := max(24, m.w*38/100)
		if lw >= m.w-16 {
			lw = m.w / 2
		}
		if x < lw {
			pane = t.Active
		}
	case m.sideColumn():
		lw, rw := splitListWidths(m.listsWidth(), t.Ratio)
		switch {
		case x < lw:
			pane = 0
		case x > lw && x <= lw+rw:
			pane = 1
		}
	case m.isSplitHorizontal():
		lw, rw := splitListWidths(m.w, t.Ratio)
		if by >= m.listHeight() {
			return 0, 0, false
		}
		switch {
		case x < lw:
			pane = 0
		case x > lw && x <= lw+rw:
			pane = 1
		}
	default:
		// 上下 2 分割
		listH := m.listHeight()
		remH := listH
		if m.layout == LayoutFileListOnly {
			remH = bh - listH - 1
		}
		switch {
		case by < listH:
			pane = 0
		case by > listH && by-listH-1 < remH:
			pane, by = 1, by-listH-1
		}
	}
	if pane < 0 {
		return 0, 0, false
	}
	p := &t.Panes[pane]
	row = p.Off + by
	if row >= len(p.Rows) {
		row = -1
	}
	return pane, row, true
}

// pathBarHit は画面の座標 (セル) が見出しの 2 行目のパス欄のどの画面かを返す (path_edit.go の InputDir)
func (m *model) pathBarHit(x, y int) (pane int, ok bool) {
	if m.ov.kind != ovNone || m.mode != ModeFiler || y != 1 || x < 0 || x >= m.w {
		return 0, false
	}
	t := m.activeTab()
	if m.layout != LayoutWidePreview && m.isSplitHorizontal() {
		lw, _ := splitListWidths(m.listsWidth(), t.Ratio)
		switch {
		case x < lw:
			return 0, true
		case x >= m.w-m.headerRightPathWidth(lw): // 間の関係の記号 (＝・＜・＞ など) は除く
			return 1, true
		}
		return 0, false
	}
	return t.Active, true
}

// handleMouse はマウスの操作を処理する
func (m *model) handleMouse(msg tea.MouseMsg) tea.Cmd {
	if msg.Action != tea.MouseActionPress {
		return nil
	}
	// 文字の入力中の右クリックは、その欄への貼り付け (端末の右クリックと同じ。input_paste.go)
	if msg.Button == tea.MouseButtonRight && m.activeTextInput() != nil {
		return m.pasteIntoTextInput()
	}
	// パス欄の左クリックで、その画面のパス欄の編集に入る。編集中にほかの所を押したら編集を取り消す
	if pane, ok := m.pathBarHit(msg.X, msg.Y); ok && msg.Button == tea.MouseButtonLeft {
		if m.pathEdit.on && m.pathEdit.pane == pane {
			return nil
		}
		return m.startPathEdit(pane)
	}
	if m.pathEdit.on {
		m.cancelPathEdit("パスの編集を取り消した")
	}
	switch msg.Button {
	case tea.MouseButtonWheelUp, tea.MouseButtonWheelDown:
		down := msg.Button == tea.MouseButtonWheelDown
		if pane, _, ok := m.listHit(msg.X, msg.Y); ok {
			t := m.activeTab()
			t.Active = pane
			d := mouseWheelLines
			if !down {
				d = -d
			}
			m.activePane().moveSel(d, false, m.listHeight())
			m.pv = 0
			return m.ensurePreview()
		}
		if m.ov.kind == ovNone && m.mode == ModeFiler {
			name := "PreviewUp"
			if down {
				name = "PreviewDown"
			}
			return m.executeCommandString(name, false)
		}
		// ダイアログ・ビューアは ↑↓ キーと同じ
		k := tea.KeyMsg{Type: tea.KeyUp}
		if down {
			k = tea.KeyMsg{Type: tea.KeyDown}
		}
		var cmds []tea.Cmd
		for i := 0; i < mouseWheelLines; i++ {
			cmds = append(cmds, m.handleKey(k))
		}
		return tea.Batch(cmds...)

	case tea.MouseButtonLeft, tea.MouseButtonRight:
		pane, row, ok := m.listHit(msg.X, msg.Y)
		if !ok {
			return nil
		}
		t := m.activeTab()
		t.Active = pane
		p := m.activePane()
		if row >= 0 && !p.Rows[row].header {
			p.setSel(row, m.listHeight())
			m.pv = 0
		}
		now := time.Now()
		if msg.Button == tea.MouseButtonRight {
			m.lastClick = mouseClickState{}
			if row < 0 || p.Rows[row].header {
				return m.ensurePreview()
			}
			return tea.Batch(m.ensurePreview(), m.executeCommandString("ShellContextMenu", false))
		}
		prev := m.lastClick
		m.lastClick = mouseClickState{pane: pane, row: row, at: now}
		if row >= 0 && prev.pane == pane && prev.row == row && now.Sub(prev.at) < mouseDoubleClick {
			m.lastClick = mouseClickState{}
			return m.handleKey(tea.KeyMsg{Type: tea.KeyEnter})
		}
		return m.ensurePreview()
	}
	return nil
}
