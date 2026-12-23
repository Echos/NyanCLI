package main

// 画像のメタ情報をプレビュー欄に出す・全文をビューアで読む (imgmeta.go で読んだもの)。
//   - プレビュー欄 (画像にカーソルがあるとき): 画像の下に、欄の高さの image_meta_pct % を情報の場所にする。
//     画像の大きさは情報を読み終える前から決まる (読み終えても画像を作り直さない)。欄が低いときは画像だけ
//   - 画像のビューア (一覧のペインに画像を出しているとき): プレビュー欄は全部を情報にする
//   - Ctrl+D / Ctrl+U (PreviewDown / PreviewUp) でスクロール。長い値は畳み、全文は ImageMetaView
//   - ToggleImageMeta で「画像と情報」→「情報だけ」→「出さない」を切り替える ([preview] image_meta が初めの状態)
//   - 読むのは裏の仕事 (画像の表示を待たせない)。手元のファイルと、リモートのプレビューのために写した画像
//     (リモートに追加の転送はしない)

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

const (
	metaOn   = "on"   // 画像と情報
	metaOnly = "only" // 情報だけ
	metaOff  = "off"  // 出さない
)

type imageMetaMsg struct {
	key  string
	p    *preview // 読み始めたときのプレビュー (読み直されていたら使わない)
	meta *imageMeta
}

// imageMetaMode は今の表示の切り替え (実行中の切り替えが無ければ設定)
func (m *model) imageMetaMode() string {
	if m.metaMode != "" {
		return m.metaMode
	}
	switch v := m.appConfig().Preview.ImageMeta; v {
	case metaOnly, metaOff:
		return v
	}
	return metaOn
}

// hasImageMeta はメタ情報を出す項目か
func hasImageMeta(it *item, p *preview) bool {
	return it != nil && p != nil && p.loaded && p.metaPath != "" && isImageFile(it.name)
}

// ensureMeta は、出している画像のメタ情報がまだ無ければ裏で読み始める
func (m *model) ensureMeta() tea.Cmd {
	if m.imageMetaMode() == metaOff {
		return nil
	}
	var it *item
	switch m.mode {
	case ModeImageViewer:
		it = m.iv.current()
	case ModeFiler, ModeIncSearch:
		it = m.previewItem()
	default:
		return nil
	}
	if it == nil {
		return nil
	}
	key := it.key()
	p := m.previews[key]
	if !hasImageMeta(it, p) || p.meta != nil || p.metaLoading {
		return nil
	}
	p.metaLoading = true
	path := p.metaPath
	return func() tea.Msg {
		return imageMetaMsg{key: key, p: p, meta: readImageMeta(path)}
	}
}

func (m *model) onImageMeta(msg imageMetaMsg) {
	if m.previews[msg.key] != msg.p || msg.p == nil {
		return
	}
	msg.p.meta, msg.p.metaLoading = msg.meta, false
}

// metaReserve はプレビュー欄の見出しより下の avail 行のうち、画像の下に情報の場所として残す行数
func (m *model) metaReserve(it *item, p *preview, avail int) int {
	if m.imageMetaMode() != metaOn || !hasImageMeta(it, p) || avail < 12 {
		return 0
	}
	pct := m.appConfig().Preview.ImageMetaPct
	if pct <= 0 {
		pct = 40
	}
	return min(max(4, avail*pct/100), avail-8) // 画像には 8 行以上を残す
}

// metaKeyHint は機能に割り当てたキー (無ければ機能名)
func (m *model) metaKeyHint(cmd string) string {
	mode := ModeFiler
	if m.mode == ModeImageViewer {
		mode = ModeImageViewer
	}
	if m.appCfg != nil && m.appCfg.Keys != nil {
		if k := m.appCfg.Keys.KeysForCommand(mode, cmd); len(k) > 0 {
			return slices.MinFunc(k, func(a, b string) int { return cmp.Or(len(a)-len(b), strings.Compare(a, b)) })
		}
	}
	return ":" + cmd
}

type metaViewLine struct {
	text  string
	title bool // 区分の見出し
	dim   bool // 畳んだ印など
}

// wrapMetaValue は「見出し: 値」を幅 w の行にする。max > 0 ならその行数まで (残りの有無を返す)
func wrapMetaValue(label, value string, w, limit int) (lines []string, more bool) {
	first := label + ": "
	for i, l := range strings.Split(value, "\n") {
		prefix := "  "
		if i == 0 {
			prefix = ""
			l = first + l
		}
		// 長い値は、要る行の分だけを折り返す
		if limit > 0 {
			if r := []rune(l); len(r) > (limit+1)*w {
				l, more = string(r[:(limit+1)*w]), true
			}
		}
		for j, seg := range hardWrap(l, max(8, w-2)) {
			if j > 0 {
				seg = "  " + strings.TrimLeft(seg, " ")
				if len([]rune(seg)) > w {
					seg = string([]rune(seg)[:w])
				}
			} else {
				seg = prefix + seg
			}
			lines = append(lines, seg)
			if limit > 0 && len(lines) >= limit {
				return lines, true
			}
		}
	}
	return lines, more
}

// metaPreviewLines はプレビュー欄に出す情報の行 (長い値は畳む)
func metaPreviewLines(meta *imageMeta, w int, fullKey string) []metaViewLine {
	var out []metaViewLine
	for _, s := range meta.Sections {
		out = append(out, metaViewLine{text: "■ " + s.Title, title: true})
		for _, f := range s.Fields {
			if f.Raw {
				lines, _ := wrapMetaValue(f.Label, fmt.Sprintf("(%s。全文は %s)", humanSize(int64(len(f.Value))), fullKey), w, 0)
				for _, l := range lines {
					out = append(out, metaViewLine{text: l, dim: true})
				}
				continue
			}
			limit := 6
			if s.Title == secAI {
				limit = 16
			}
			lines, more := wrapMetaValue(f.Label, f.Value, w, limit)
			for _, l := range lines {
				out = append(out, metaViewLine{text: l})
			}
			if more {
				out = append(out, metaViewLine{text: "  … 続きは " + fullKey, dim: true})
			}
		}
	}
	for _, wn := range meta.Warnings {
		out = append(out, metaViewLine{text: "! " + wn, dim: true})
	}
	return out
}

// metaBody はプレビュー欄の情報の部分 (rows 行まで。m.pv でスクロール)
func (m *model) metaBody(p *preview, w, rows int) []string {
	if rows <= 0 {
		return nil
	}
	if p.meta == nil {
		return []string{stSub.Render(fit(" メタ情報を読み込み中"+g.Spin, w))}
	}
	key := m.metaKeyHint("ImageMetaView")
	if p.metaLines == nil || p.metaW != w || p.metaKey != key {
		p.metaLines, p.metaW, p.metaKey = metaPreviewLines(p.meta, max(10, w-2), key), w, key
	}
	all := p.metaLines
	if len(all) == 0 {
		return []string{stSub.Render(fit(" (メタ情報は無い)", w))}
	}
	start := max(0, min(m.pv, len(all)-rows))
	if m.pv > start {
		m.pv = start // 下の端より先には進めない (戻すときにすぐ動くように)
	}
	var out []string
	for i := start; i < len(all) && len(out) < rows; i++ {
		l := all[i]
		st := lipgloss.NewStyle()
		switch {
		case l.title:
			st = stBold
		case l.dim:
			st = stSub
		}
		out = append(out, st.Render(fit(" "+l.text, w)))
	}
	if rest := len(all) - start - len(out); rest > 0 && len(out) > 1 {
		out[len(out)-1] = stSub.Render(fit(fmt.Sprintf(" ↓ あと %d 行 (%s)", rest+1, m.metaKeyHint("PreviewDown")), w))
	}
	return out
}

// metaFullText はビューアで読む全文の行
func metaFullText(name string, meta *imageMeta) []string {
	lines := []string{name + " のメタ情報"}
	add := func(s string) {
		for _, l := range strings.Split(s, "\n") {
			r := []rune(l)
			for len(r) > 2000 { // 改行の無い長い値は分ける (ビューアが重くならないように)
				lines = append(lines, string(r[:2000]))
				r = r[2000:]
			}
			lines = append(lines, string(r))
		}
	}
	for _, s := range meta.Sections {
		add("")
		add("■ " + s.Title)
		for _, f := range s.Fields {
			v := f.Value
			if f.Raw {
				var buf bytes.Buffer
				if json.Indent(&buf, []byte(v), "", "  ") == nil && buf.Len() < 4*metaMaxValue {
					v = buf.String()
				}
			}
			if f.Raw || strings.Contains(v, "\n") {
				add(f.Label + ":")
				add("  " + strings.ReplaceAll(v, "\n", "\n  "))
			} else {
				add(f.Label + ": " + v)
			}
		}
	}
	if len(meta.Sections) == 0 {
		add("(メタ情報は無い)")
	}
	for _, w := range meta.Warnings {
		add("! " + w)
	}
	return lines
}

// openImageMetaView は今の画像のメタ情報の全文をテキストのビューアで開く
func (m *model) openImageMetaView() tea.Cmd {
	var it *item
	switch m.mode {
	case ModeImageViewer:
		it = m.iv.current()
	default:
		it = m.current()
	}
	if it == nil || !isImageFile(it.name) {
		m.setStatus("画像ではない", true)
		return nil
	}
	p := m.previews[it.key()]
	if !hasImageMeta(it, p) {
		m.setStatus("メタ情報を読めない (プレビューの読み込み前、または手元に写していない画像)", true)
		return nil
	}
	if p.meta == nil {
		p.meta = readImageMeta(p.metaPath) // 区切りだけを読むのですぐ終わる
	}
	from := m.mode
	label := it.name + " のメタ情報"
	tv := loadTextViewerLines(label, "UTF-8", metaFullText(it.name, p.meta))
	tv.Item = item{name: label, kind: itFile, machine: "local"}
	tv.ShowLineNo = false
	tv.Highlight = false
	m.tv = tv
	m.setMode(ModeTextViewer)
	m.metaReturn = from == ModeImageViewer
	return nil
}
