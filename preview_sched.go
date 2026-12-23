package main

// プレビューの読み込みの段取り。
//
//   - 選んでいる項目が替わったら、前の読み込みを取り消し (pvCancel)、世代 (pvGen) を進める
//   - カーソルを続けて動かしているあいだは、止まるまで debounce_ms だけ待ち (previewDebounceMsg)、通り過ぎた項目は読まない
//   - 読み込みは裏の goroutine で行い、結果には項目のキーを付ける (previewMsg)。今の項目と違う結果は表示に使わない
//   - 読み込んだプレビューは、変わっていなければ読み直さない (previewFresh)
//   - 画像の PNG 作りと端末への送信は imgview.go (ensureImage) と kitty.go

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

func (m *model) ensurePreview() tea.Cmd {
	if m.mode == ModeImageViewer {
		if m.iv.ThumbMode {
			return m.ensureThumbnails()
		}
		return m.ensurePreviewFor(m.iv.current())
	}
	if m.ov.kind != ovNone && m.ov.kind != ovConfirm && m.ov.kind != ovConflict {
		return m.ensureImage()
	}
	return m.ensurePreviewFor(m.current())
}

func (m *model) ensurePreviewFor(it *item) tea.Cmd {
	if it == nil || it.kind == itUp {
		m.cancelPreviewWork()
		m.pvGen++
		m.pvKey = ""
		m.pv = 0
		return nil
	}
	key := it.key()
	if m.vidTileCancel != nil && m.vidTileKey != key {
		m.vidTileCancel()
		m.vidTileCancel = nil
		m.vidTileKey = ""
	}
	if key != m.pvKey {
		if m.pvCancel != nil {
			m.pvCancel()
			m.pvCancel = nil
		}
		m.pvGen++
		m.pv = 0
		m.pvKey = key
		m.pvWaitKey = ""
		m.pvPrevMove, m.pvMoved = m.pvMoved, time.Now()
		if c := m.holdPreview(key); c != nil {
			return c // 続けて動かしている。止まるまでプレビューを替えない (rdp.go)
		}
	}
	if m.pvHold != nil && m.mode == ModeFiler {
		return nil // 止まるのを待っている
	}
	if p := m.previews[key]; p != nil && m.previewFresh(it, p) {
		return m.ensureImage()
	}
	if t, ok := m.loading[key]; ok && time.Since(t) < previewTimeout {
		return nil
	}
	if m.pvWaitKey == key {
		return nil // カーソルが止まるのを待っている (previewDebounceMsg)
	}
	itemCopy := *it
	// 画像のビューアで見ている 1 枚と、ダウンロードしてプレビューすると決めたものは、オンラインのみでも読む
	itemCopy.cloudFetch = m.cloudFetched[key] || (m.mode == ModeImageViewer && !m.iv.ThumbMode)
	if d := m.previewDelay(it); d > 0 {
		m.pvGen++
		gen := m.pvGen
		m.pvWaitKey = key
		return tea.Tick(d, func(time.Time) tea.Msg {
			return previewDebounceMsg{gen: gen, key: key, it: itemCopy}
		})
	}
	return tea.Batch(m.startPreviewLoad(key, itemCopy), m.ensureImage())
}

// previewDelay は、プレビューの読み込みを始める前に待つ時間 (0 はすぐ読む)。
// カーソルを続けて動かしているあいだ (前の移動から debounce_ms 以内) は待ち、止まった項目だけを読む。
// 1 回だけ動かしたときは待たない。動画は ffmpeg が重いので、いつも 120ms 待つ (画像のビューアでは待たない)
func (m *model) previewDelay(it *item) time.Duration {
	if m.mode != ModeFiler {
		return 0
	}
	d := m.previewDebounce()
	if isVideoFile(it.name) {
		return max(d, 120*time.Millisecond)
	}
	if d > 0 && !m.pvPrevMove.IsZero() && m.pvMoved.Sub(m.pvPrevMove) < d {
		return d
	}
	return 0
}

// previewLoads はプレビューを読み込んだ回数 (計測と試験で使う)
var previewLoads atomic.Int64

// startPreviewLoad はプレビューの読み込みを裏で始める。結果には項目のキーを付け (previewMsg)、
// 選び直したら取り消す (pvCancel)。Markdown は、いまのプレビュー欄の幅で組み立てまで済ませる (描画で止まらないように)
func (m *model) startPreviewLoad(key string, it item) tea.Cmd {
	if m.pvCancel != nil {
		m.pvCancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.pvCancel = cancel
	m.loading[key] = time.Now()
	cfg := m.cfg
	cfg.CloudPreviewKB = m.appCfg.General.CloudPreviewKB
	mdW := 0
	if w, _ := m.previewSize(); w > 0 {
		mdW = max(20, w-2) // renderPreview と同じ幅
	}
	dark := lipgloss.HasDarkBackground()
	return func() tea.Msg {
		previewLoads.Add(1)
		p := loadPreviewWithContext(ctx, cfg, it)
		if ctx.Err() == context.Canceled {
			return previewMsg{key: key, canceled: true}
		}
		if p.md != "" && mdW > 0 && ctx.Err() == nil {
			p.mdW = mdW
			var err error
			if p.mdOut, err = renderMarkdown(p.md, mdW, dark); err != nil {
				p.mdErr = err.Error()
			}
		}
		p.loaded = true
		p.at = time.Now()
		return previewMsg{key: key, pv: &p}
	}
}

// previewFresh は読み込んであるプレビューをそのまま使えるか。読み込んでから previewTTL の間はそのまま使う。
// 過ぎたら、手元のファイルは更新日時と大きさだけを確かめ、変わっていなければ読み直さない (大きい Markdown・画像の作り直しを避ける)。
// リモートは ssh を繰り返さないよう remotePreviewTTL まで使う
func (m *model) previewFresh(it *item, p *preview) bool {
	if !p.loaded || time.Since(p.at) < previewTTL {
		return true
	}
	if it.remote() {
		return time.Since(p.at) < remotePreviewTTL
	}
	if !p.statOK {
		return false
	}
	fi, err := os.Stat(filepath.FromSlash(it.path))
	if err != nil || fi.Size() != p.statSize || !fi.ModTime().Equal(p.statMt) {
		return false
	}
	p.at = time.Now()
	return true
}

// onPreviewDebounce はカーソルが止まるのを待ったあと (previewDebounceMsg)。待っているあいだに選び直していなければ読み込む
func (m *model) onPreviewDebounce(msg previewDebounceMsg) tea.Cmd {
	// カーソルが止まった: 待っているあいだに選び直していなければ読み込む
	if msg.gen != m.pvGen {
		return nil
	}
	m.pvWaitKey = ""
	cur := m.current()
	if cur == nil || cur.key() != msg.key {
		return nil
	}
	if p := m.previews[msg.key]; p != nil && m.previewFresh(cur, p) {
		return m.ensureImage()
	}
	if t, ok := m.loading[msg.key]; ok && time.Since(t) < previewTimeout {
		return nil
	}
	return tea.Batch(m.startPreviewLoad(msg.key, msg.it), m.ensureImage())
}

// onPreviewLoaded は裏の読み込みの結果 (previewMsg)。結果は項目のキーごとにしまい、今の項目のものなら画像の用意に進む
func (m *model) onPreviewLoaded(msg previewMsg) tea.Cmd {
	delete(m.loading, msg.key)
	if msg.canceled || msg.pv == nil {
		return nil
	}
	m.previews[msg.key] = msg.pv
	if msg.pv.media != nil && msg.pv.media.HasDuration {
		if m.mediaDurations == nil {
			m.mediaDurations = map[string]string{}
		}
		m.mediaDurations[msg.key] = formatMediaDuration(msg.pv.media.DurationSec)
	}
	if m.mode == ModeImageViewer && m.iv.ThumbMode {
		return m.ensureThumbnails()
	}
	cur := m.current()
	if m.mode == ModeImageViewer {
		cur = m.iv.current()
	}
	if cur != nil && cur.key() == msg.key {
		return m.ensureImage()
	}
	return m.prefetchViewer() // 先読みの読み込みが終わった (ビューアでなければ何もしない)
}
