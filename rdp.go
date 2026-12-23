package main

// リモート デスクトップ (RDP) で使うときの軽い表示 ([rdp]。TUI・GUI 共通)。
// RDP では書き直した画素がすべて手元の端末へ送られる。1 回の移動で変わる範囲を小さくするため:
//   - カーソルを続けて動かしている間はプレビューを替えず、止まってから 1 回だけ描き直す (いつも。待ちは RDP のとき長くする)
//   - 画像・動画のコマをプレビュー欄に出さない (Alt+Shift+I でその場で切り替え。画像のビューアはいつも出す)
//   - 一覧の端で半ページずつ送る (送るたびに一覧全体を書き直すので、回数を減らす)

import (
	"os"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// isRDPSession はリモート デスクトップのセッションで動いているか (Windows の SESSIONNAME が RDP-Tcp#0 など)
func isRDPSession() bool {
	return strings.HasPrefix(strings.ToUpper(os.Getenv("SESSIONNAME")), "RDP-")
}

// lightActive は軽い表示にするか ([rdp] mode)
func (c RDPConfig) lightActive() bool {
	switch strings.ToLower(c.Mode) {
	case "on":
		return true
	case "off":
		return false
	}
	return isRDPSession()
}

// listPageScroll は一覧の端で半ページずつ送るか (PaneState.fixOff が見る。applyLightMode が決める)
var listPageScroll bool

// applyLightMode は設定から軽い表示の状態を決める (起動時・設定の読み直し)
func (m *model) applyLightMode() {
	r := m.appCfg.RDP
	m.light = r.lightActive()
	listPageScroll = m.light && r.PageScroll
	m.imgPreviewOff = m.light && !r.ImagePreview
}

// previewDebounce はカーソルが止まるのを待つ時間 (軽い表示では [rdp] debounce_ms)
func (m *model) previewDebounce() time.Duration {
	ms := m.appConfig().Preview.DebounceMs
	if m.light {
		ms = m.appConfig().RDP.DebounceMs
	}
	return time.Duration(max(0, ms)) * time.Millisecond
}

// previewSettleMsg は、続けて動かしていたカーソルが止まった (待ちの時間がたった)
type previewSettleMsg struct{ gen int }

// previewItem はプレビュー欄に出す項目。続けて動かしている間と、今の項目のプレビューを読み込んでいる間は、
// 前に出していた項目のまま (「読み込み中」で欄を空けてから中身を出すと、欄を 2 回書き直すため)
func (m *model) previewItem() *item {
	cur := m.current()
	if m.mode != ModeFiler {
		return cur
	}
	if m.pvHold != nil {
		return m.pvHold
	}
	if cur == nil || cur.kind == itUp || !m.appConfig().Preview.KeepWhileMoving || m.pvShown == nil || m.pvShown.key() == cur.key() {
		return cur
	}
	if p := m.previews[cur.key()]; p != nil && p.loaded {
		return cur
	}
	if sp := m.previews[m.pvShown.key()]; sp != nil && sp.loaded {
		return m.pvShown
	}
	return cur
}

// holdPreview は、続けて動かしているとき (前の移動から待ちの時間以内) に、プレビューを替えずに止まるのを待つ。
// 待つときは止まったときの知らせ (previewSettleMsg) の Cmd を返す
func (m *model) holdPreview(key string) tea.Cmd {
	d := m.previewDebounce()
	if m.mode != ModeFiler || d <= 0 || !m.appConfig().Preview.KeepWhileMoving || m.pvPrevMove.IsZero() || m.pvMoved.Sub(m.pvPrevMove) >= d {
		return nil
	}
	if m.pvHold == nil {
		if m.pvShown == nil || m.pvShown.key() == key {
			return nil
		}
		if p := m.previews[m.pvShown.key()]; p == nil || !p.loaded {
			return nil
		}
		h := *m.pvShown
		m.pvHold = &h
	}
	gen := m.pvGen
	return tea.Tick(d, func(time.Time) tea.Msg { return previewSettleMsg{gen: gen} })
}

// onPreviewSettle はカーソルが止まったとき。選び直していなければ、今の項目のプレビューに替える
func (m *model) onPreviewSettle(msg previewSettleMsg) tea.Cmd {
	if msg.gen != m.pvGen || m.pvHold == nil {
		return nil
	}
	m.pvHold = nil
	m.pvPrevMove = time.Time{} // 止まったので、もう待たない
	return m.ensurePreview()
}
