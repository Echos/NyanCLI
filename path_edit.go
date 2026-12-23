package main

// InputDir: パス欄 (見出しの 2 行目の、画面のパス) をその場で編集し、入力したパスを開く。
//   - 入り方: Ctrl+L (設定で変えられる)、:InputDir・:ChangeDir (引数なし)、GUI 版ではパス欄の左クリック
//   - Enter: 開く。フォルダならそこへ移り、ファイルなら親のフォルダへ移ってそのファイルにカーソルを合わせる。
//     無いパスは理由を出して移らない (編集は続く。Esc で取り消す)
//   - Esc: 取り消す
//   - 解釈は :ChangeDir と同じ ($F などのマクロ・~・machine:/path・アーカイブの中・相対パスは今の画面のフォルダから)。
//     加えて %USERPROFILE% のような環境変数を展開し、前後の " を外す (エクスプローラーの「パスのコピー」をそのまま貼れる)

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"regexp"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// pathEditState はパス欄の編集の状態
type pathEditState struct {
	on    bool
	pane  int // 編集している画面 (0 左 / 1 右)
	input textinput.Model
}

// startPathEdit は pane (0 / 1。範囲外なら今の画面) のパス欄の編集に入る
func (m *model) startPathEdit(pane int) tea.Cmd {
	if m.mode != ModeFiler {
		return nil
	}
	t := m.activeTab()
	if pane < 0 || pane > 1 {
		pane = t.Active
	}
	t.Active = pane
	ti := newTextInput()
	ti.Prompt = ""
	ti.CharLimit = 2000
	ti.SetValue(t.Panes[pane].DisplayURI())
	ti.CursorEnd()
	ti.Focus()
	m.pathEdit = pathEditState{on: true, pane: pane, input: ti}
	fitPathEditInput(&m.pathEdit.input, m.pathEditInputWidth())
	m.setStatus("パスを編集 (Enter:開く  Esc:取り消す)", false)
	return textinput.Blink
}

func (m *model) cancelPathEdit(msg string) {
	m.pathEdit = pathEditState{}
	if msg != "" {
		m.setStatus(msg, false)
	}
}

// handlePathEditKey はパス欄の編集中のキー
func (m *model) handlePathEditKey(k tea.KeyMsg, key string) tea.Cmd {
	switch key {
	case "esc":
		m.cancelPathEdit("パスの編集を取り消した")
		return nil
	case "enter":
		p := &m.activeTab().Panes[m.pathEdit.pane]
		cmd, reason := m.openTypedPath(p, m.pathEdit.input.Value())
		if reason != "" {
			m.setStatus(reason, true)
			return nil
		}
		m.pathEdit = pathEditState{}
		m.setStatus("開いた: "+p.DisplayURI(), false) // 「パスを編集」の案内を残さない
		return tea.Batch(cmd, m.ensurePreview())
	}
	var cmd tea.Cmd
	fitPathEditInput(&m.pathEdit.input, m.pathEditInputWidth()) // 窓の大きさが変わっていれば合わせる
	m.pathEdit.input, cmd = m.pathEdit.input.Update(k)
	return cmd
}

// pathEditInputWidth は見出しの 2 行目で入力欄に使える桁数 (header() の幅の決め方と同じ)
func (m *model) pathEditInputWidth() int {
	t := m.activeTab()
	pane := m.pathEdit.pane
	badge := ansi.StringWidth(m.paneHeaderBadge(pane, m.layout != LayoutWidePreview && m.isSplitHorizontal()))
	if m.layout != LayoutWidePreview && m.isSplitHorizontal() {
		lw, _ := splitListWidths(m.listsWidth(), t.Ratio)
		w := lw - 1
		if pane == 1 {
			w = m.headerRightPathWidth(lw) - 1
		}
		return max(4, w-badge-1)
	}
	return max(4, m.w-badge-1)
}

// headerRightPathWidth は左右に並べるときの、見出しの 2 行目の右の画面のパス欄の桁数。
// 左の欄 (lw) と、間の「空白 + 関係の記号 + 空白」を除いた残り。記号は ＝ ＜ ＞ が 2 桁、≠ ≒ が 1 桁
func (m *model) headerRightPathWidth(lw int) int {
	w := max(10, m.w)
	t := m.activeTab()
	return w - lw - 2 - ansi.StringWidth(paneRelationSymbol(&t.Panes[0], &t.Panes[1]))
}

// paneHeaderBadge はパス欄の前に出す [種類:並び] の札 (split は左右に並べるとき)
func (m *model) paneHeaderBadge(pane int, split bool) string {
	t := m.activeTab()
	p := &t.Panes[pane]
	pin := ""
	if m.pinnedSide == pane {
		pin = "[PIN] "
	}
	if split {
		return fmt.Sprintf("%s[%s:%s] ", pin, paneKindBadge(p), p.Sort.ShortLabel())
	}
	return fmt.Sprintf(" %s %s[%s:%s] ", paneSideLabel(pane), pin, paneKindBadge(p), p.Sort.ShortLabel())
}

// pathEditLabel は編集中の画面のパス欄 (札 + 入力欄)
func (m *model) pathEditLabel(badge string) string {
	in := m.pathEdit.input
	fitPathEditInput(&in, m.pathEditInputWidth())
	return badge + in.View()
}

// fitPathEditInput は入力欄の幅を w にし、カーソルが見えるように横の送りを計算し直す
// (textinput は幅を変えただけでは送りを計算しない。長いパスが欄からはみ出す)
func fitPathEditInput(in *textinput.Model, w int) {
	if in.Width != w {
		in.Width = w
		in.SetCursor(in.Position())
	}
}

var percentEnvRe = regexp.MustCompile(`%([A-Za-z_][A-Za-z0-9_()]*)%`)

// expandPercentEnv は %NAME% を環境変数の値にする (無い変数はそのまま残す)
func expandPercentEnv(s string) string {
	return percentEnvRe.ReplaceAllStringFunc(s, func(v string) string {
		if val, ok := os.LookupEnv(v[1 : len(v)-1]); ok {
			return val
		}
		return v
	})
}

// openTypedPath は入力したパスを p で開く。開けないときは理由を返す (何もしない)
func (m *model) openTypedPath(p *PaneState, raw string) (tea.Cmd, string) {
	s := strings.TrimSpace(raw)
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		s = strings.TrimSpace(s[1 : len(s)-1])
	}
	if s == "" {
		return nil, "パスを入力してください"
	}
	s = m.expandMacros(expandPercentEnv(s))
	if strings.HasPrefix(s, "@") || isArchiveContainerPath(normLocal(s)) {
		return m.changePaneDirByPath(p, s), "" // 記録・アーカイブの中は :ChangeDir と同じ
	}
	relative := !isAbsPath(normLocal(s)) && !strings.HasPrefix(s, `\\`) && !strings.HasPrefix(s, "~")
	if p.Kind == ProvRemote && relative && !hasMachinePrefix(s, m.knownMachines()) {
		// リモートの画面での相対パスは、そのマシンの今のフォルダから
		s = p.Machine + ":" + path.Join(p.Dir, s)
	}
	base := ""
	if p.Kind == ProvLocal {
		base = p.Dir
	}
	machine, dir, isLocal, err := parseDestPath(s, base, m.knownMachines())
	if err != nil {
		return nil, "開けません: " + err.Error()
	}
	if !isLocal {
		// リモートは開いてみる (無ければ理由を出して前のフォルダに戻る。ui.go の listMsg)
		return m.openPaneLocation(p, ProvRemote, machine, dir, ""), ""
	}
	if relative && base == "" {
		return nil, "開けません: 相対パスは、この PC のフォルダを開いている画面でだけ使えます (" + raw + ")"
	}
	fi, err := os.Stat(dir)
	if err != nil {
		why := err.Error()
		if errors.Is(err, fs.ErrNotExist) {
			why = "見つかりません"
		} else if errors.Is(err, fs.ErrPermission) {
			why = "読む権限がありません"
		}
		return nil, fmt.Sprintf("開けません: %s (%s)", nativePath(goos(), dir), why)
	}
	if fi.IsDir() {
		return m.openPaneLocation(p, ProvLocal, "local", dir, ""), ""
	}
	parent := dirName(dir)
	if parent == "" {
		return nil, "開けません: " + nativePath(goos(), dir) + " (親のフォルダが分かりません)"
	}
	return m.openPaneLocation(p, ProvLocal, "local", parent, dir), ""
}

// hasMachinePrefix は s が machine:/path (知っているマシン) か
func hasMachinePrefix(s string, machines []string) bool {
	i := strings.IndexByte(s, ':')
	if i <= 1 {
		return false
	}
	for _, mc := range machines {
		if mc != "" && mc != "local" && strings.EqualFold(mc, s[:i]) {
			return true
		}
	}
	return false
}
