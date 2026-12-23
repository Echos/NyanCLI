package main

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// ---- 色 ----
// すべて true color (#RRGGBB) で指定する (theme.go)。
var (
	cSub     = cp(func(p palette) string { return p.Subtext1 })
	cErr     = cp(func(p palette) string { return p.Red })
	cNote    = cp(func(p palette) string { return p.Sky })
	cWait    = cp(func(p palette) string { return p.Yellow })
	cBand    = cp(func(p palette) string { return p.Teal })
	cBandSub = cp(func(p palette) string { return p.Sapphire })
	cSelBg   = cp(func(p palette) string { return p.Surface1 })
	cSelFg   = cp(func(p palette) string { return p.Mauve })
	cBandFg  = lipgloss.AdaptiveColor{Dark: mocha.Base, Light: "#ffffff"}

	cBlue   = cp(func(p palette) string { return p.Blue })
	cGreen  = cp(func(p palette) string { return p.Green })
	cPurple = cp(func(p palette) string { return p.Mauve })
	cAmber  = cp(func(p palette) string { return p.Peach })
	cText   = cp(func(p palette) string { return p.Text })

	statusColors = map[string]lipgloss.AdaptiveColor{
		"working": cp(func(p palette) string { return p.Peach }),
		"blocked": cp(func(p palette) string { return p.Red }),
		"done":    cp(func(p palette) string { return p.Blue }),
		"idle":    cp(func(p palette) string { return p.Green }),
		"closed":  cp(func(p palette) string { return p.Overlay2 }),
		"unknown": cp(func(p palette) string { return p.Subtext0 }),
		"?":       cp(func(p palette) string { return p.Subtext0 }),
	}

	stBold   = lipgloss.NewStyle().Bold(true)
	stSub    = lipgloss.NewStyle().Foreground(cSub)
	stErr    = lipgloss.NewStyle().Foreground(cErr).Bold(true)
	stOk     = lipgloss.NewStyle().Foreground(cGreen)
	stNote   = lipgloss.NewStyle().Foreground(cNote)
	stWait   = lipgloss.NewStyle().Foreground(cWait)
	stKey    = lipgloss.NewStyle().Foreground(cWait).Bold(true)
	stDir    = lipgloss.NewStyle().Foreground(kindColors[fkDir]).Bold(true)
	stDry    = lipgloss.NewStyle().Background(cErr).Foreground(cBandFg).Bold(true)
	stBlue   = lipgloss.NewStyle().Foreground(cBlue)
	stGreen  = lipgloss.NewStyle().Foreground(cGreen)
	stPurple = lipgloss.NewStyle().Foreground(cPurple)
	stAmber  = lipgloss.NewStyle().Foreground(cAmber)
	stMark   = lipgloss.NewStyle().Foreground(cMarkFg).Bold(true)
	stBorder = lipgloss.NewStyle().Foreground(cBorderLine)
)

// glyphs は端末の設定 (--ascii) に応じた罫線と印の組。
var g = struct {
	Pipe, Sep, Dash, Rule, Sel, InactiveSel, Up, Dir, File, Ell, Spin, Link string
	Box                                                                     lipgloss.Border
}{
	Pipe:        "│",
	Sep:         "│",
	Dash:        "─",
	Rule:        "─",
	Sel:         "▶ ",
	InactiveSel: "▸ ",
	Up:          "↑",
	Dir:         "/",
	File:        " ",
	Ell:         "…",
	Spin:        "…",
	Link:        "->",
	Box:         lipgloss.RoundedBorder(),
}

func useASCII() {
	showIcons = false
	g.Pipe = "|"
	g.Sep = "|"
	g.Dash = "-"
	g.Rule = "-"
	g.Sel = "> "
	g.InactiveSel = "* "
	g.Up = "^"
	g.Dir = "/"
	g.File = " "
	g.Ell = "~"
	g.Spin = "..."
	g.Link = "->"
	g.Box = lipgloss.Border{
		Top: "-", Bottom: "-", Left: "|", Right: "|",
		TopLeft: "+", TopRight: "+", BottomLeft: "+", BottomRight: "+",
	}
}

func bandStyle(c lipgloss.AdaptiveColor) lipgloss.Style {
	return lipgloss.NewStyle().Background(c).Foreground(cBandFg).Bold(true)
}

// fit は 1 行をちょうど幅 w にする。半角カナの濁点の幅のずれもここで直す (kana_width.go)
func fit(s string, w int) string {
	if w <= 0 {
		return ""
	}
	s = fixHalfKana(dropControls(s))
	if ansi.StringWidth(s) > w {
		s = ansi.Truncate(s, w, g.Ell)
	}
	if pad := w - ansi.StringWidth(s); pad > 0 {
		return s + strings.Repeat(" ", pad)
	}
	return s
}

func fitBg(s string, w int, bg lipgloss.TerminalColor) string {
	if w <= 0 {
		return ""
	}
	s = fixHalfKana(dropControls(s))
	if ansi.StringWidth(s) > w {
		s = ansi.Truncate(s, w, g.Ell)
	}
	if pad := w - ansi.StringWidth(s); pad > 0 {
		return s + lipgloss.NewStyle().Background(bg).Render(strings.Repeat(" ", pad))
	}
	return s
}

func statusStyle(status string) lipgloss.Style {
	if c, ok := statusColors[status]; ok {
		return bandStyle(c)
	}
	return stSub
}

// cloudMark はオンラインのみのファイル (クラウドのプレースホルダー) の印
func cloudMark() string {
	if showIcons {
		return icCloud
	}
	return "~"
}

func sizeStr(it item) string {
	if it.isLink {
		return "<LNK>"
	}
	if it.kind == itDir {
		if it.hasStat && it.size > 0 {
			return humanSize(it.size)
		}
		return "<DIR>"
	}
	if !it.hasStat {
		return ""
	}
	return humanSize(it.size)
}

func paneSideLabel(side int) string {
	if side == 0 {
		return "左"
	}
	return "右"
}

func paneKindBadge(p *PaneState) string {
	switch p.Kind {
	case ProvFind:
		return "FIND"
	case ProvWork:
		return "WORK"
	case ProvTag:
		return "TAG"
	case ProvGrep:
		return "GREP"
	case ProvGitLog:
		return "GITLOG"
	case ProvDupl:
		return "DUPL"
	case ProvRemote:
		return "SSH:" + p.Machine
	case ProvZip:
		return archiveBadgeLabel(p.Dir)
	default:
		return "LOCAL"
	}
}

func (m *model) headerLine(r row, w int) string {
	return stBold.Render(fit(" "+r.text, w))
}

func listHasColumn(cfg *AppConfig, col string) bool {
	if cfg == nil {
		return false
	}
	for _, c := range cfg.Layout.ListColumns {
		if strings.EqualFold(strings.TrimSpace(c), col) {
			return true
		}
	}
	return false
}

func (m *model) lookupItemDuration(it item) string {
	k := it.key()
	if m.mediaDurations != nil {
		if d := m.mediaDurations[k]; d != "" {
			return d
		}
	}
	if pv := m.previews[k]; pv != nil && pv.media != nil && pv.media.HasDuration {
		return formatMediaDuration(pv.media.DurationSec)
	}
	return lookupCachedMediaDuration(it)
}

func (m *model) itemLine(p *PaneState, r row, w int, selected, active bool) string {
	it := r.it
	key := it.key()
	marked := p.Marked[key]
	inVisual := p.VisualOn && marked

	curMark := "  "
	if selected {
		if active {
			curMark = g.Sel
		} else if m.appCfg.General.ShowInactiveCsr {
			curMark = g.InactiveSel
		}
	}

	if it.workSep {
		ruleW := max(4, w-ansi.StringWidth(curMark)-2)
		line := curMark + "  " + strings.Repeat(g.Rule, ruleW)
		if bg, ok := m.rowBg(selected, active, false, false); ok {
			return withRowBg(stSub.Render(line), w, bg, selected && active)
		}
		return stSub.Render(fit(line, w))
	}

	selBadge := " "
	if marked {
		selBadge = "*"
	}

	// 行頭の札は、一覧の中の最も長い札に合わせて幅をそろえる (tag_align.go)
	cols := p.tagCols
	bmTag := padTag(m.itemBookmarkTag(it), cols.bm)

	ft := fileType(it)
	gitTag, gitCode := itemGitTag(p, it)
	gitMark := padTag(gitTag, cols.git)
	nameStr := it.name
	if it.alias != "" {
		nameStr = it.alias
	}
	// ファイル名は欄に収まらなければ途中を省く (name_ellipsis.go)。GREP の行など、名前でないものは末尾を省く
	midOK := true
	switch {
	case p.Kind == ProvGrep && it.grepLine > 0:
		baseLabel := it.label
		if baseLabel == "" {
			baseLabel = it.name
		}
		nameStr = fmt.Sprintf("%s:%d  %s", baseLabel, it.grepLine, strings.TrimSpace(it.grepText))
		midOK = false
	case p.Kind == ProvGitLog && it.gitHash != "":
		if it.label != "" {
			nameStr = it.label
		}
		midOK = false
	case p.Kind == ProvDupl && it.duplGroup > 0:
		midOK = false
		if it.label != "" {
			nameStr = fmt.Sprintf("[#%d] %s", it.duplGroup, it.label)
		} else {
			nameStr = fmt.Sprintf("[#%d] %s", it.duplGroup, it.name)
		}
	}
	if it.kind == itUp {
		nameStr = ".."
	}
	// 名前の前 (アイコン) と後ろ (フォルダの /・リンク・オンラインのみの印) は、途中を省くときも残す
	namePre, namePost := "", ""
	if it.kind == itDir {
		namePost = g.Dir
	}
	if showIcons && ft.icon != "" && p.Kind != ProvGrep && p.Kind != ProvGitLog {
		namePre = ft.icon + " "
	}
	if it.isLink {
		namePost += " " + g.Link
	}
	if it.cloudOnly {
		namePost += " " + cloudMark()
	}
	// 名前の列の幅を数える前に、半角カナの濁点の幅のずれを直す (後の fit で直すと右の列が削れるため。kana_width.go)
	nameCore := fixHalfKana(dropControls(nameStr))
	nameStr = namePre + nameCore + namePost
	tagBadge := ""
	if it.kind != itUp {
		tags := it.tags
		if len(tags) == 0 {
			tags = m.itemTagNames(it.machine, it.path)
		}
		if len(tags) > 0 {
			tagBadge = " [" + strings.Join(tags, ",") + "]"
		}
	}

	col, ok := kindColors[ft.kind]
	var st lipgloss.Style
	if ok {
		st = lipgloss.NewStyle().Foreground(col)
	} else {
		st = lipgloss.NewStyle().Foreground(cText)
	}
	if it.kind == itDir {
		st = st.Bold(true)
	}
	if it.isHidden || it.missing {
		st = stSub
	}

	// 右側メタ情報
	meta := ""
	sz := sizeStr(it)
	durCol := ""
	if listHasColumn(m.appCfg, "duration") && w >= 66 && it.kind != itUp {
		d := m.lookupItemDuration(it)
		if d == "" && it.kind == itFile && isMediaFile(it.name) {
			d = "--:--"
		}
		durCol = fmt.Sprintf("%8s ", d)
	}
	bar := ""
	if p.ShowSizeGraph && p.MaxDirSize > 0 && it.kind == itDir && it.hasStat {
		bar = asciiBar(it.size, p.MaxDirSize, 8) + " "
	}
	if w >= 54 && it.kind != itUp {
		tm := ""
		if !it.mtime.IsZero() {
			tm = it.mtime.Format("01/02 15:04")
		}
		if sz != "" && tm != "" {
			meta = fmt.Sprintf(" %s%s%8s %s", durCol, bar, sz, tm)
		} else if sz != "" {
			meta = fmt.Sprintf(" %s%s%8s", durCol, bar, sz)
		}
	} else if w >= 36 && sz != "" && it.kind != itUp {
		meta = " " + durCol + sz
	}

	metaW := ansi.StringWidth(meta)
	prefixW := ansi.StringWidth(curMark) + 1 + ansi.StringWidth(bmTag) + ansi.StringWidth(gitMark)
	tagW := ansi.StringWidth(tagBadge)
	availW := max(4, w-prefixW-metaW-1)
	if tagW > availW/2 && availW >= 10 {
		tagBadge = ansi.Truncate(tagBadge, max(4, availW/3), g.Ell)
		tagW = ansi.StringWidth(tagBadge)
	} else if tagW >= availW {
		tagBadge = ""
		tagW = 0
	}
	nameW := max(4, availW-tagW)
	nameTrimmed := ansi.Truncate(nameStr, nameW, g.Ell)
	if budget := nameW - ansi.StringWidth(namePre) - ansi.StringWidth(namePost); midOK && budget >= 4 && ansi.StringWidth(nameStr) > nameW {
		nameTrimmed = namePre + midName(nameCore, budget) + namePost
	}
	gap := max(1, w-prefixW-ansi.StringWidth(nameTrimmed)-tagW-metaW)

	styledMark := selBadge
	if marked {
		styledMark = stMark.Render("*")
	}
	left := curMark + styledMark
	if bmTag != "" {
		left += stAmber.Render(bmTag)
	}
	if gitMark != "" {
		left += gitStatusStyle(gitCode).Render(gitMark)
	}
	body := left + st.Render(nameTrimmed)
	if tagBadge != "" {
		body += stNote.Render(tagBadge)
	}
	body += strings.Repeat(" ", gap) + stSub.Render(meta)

	// 背景色: カーソル・マーク・ビジュアル選択の行は行の全体に (row_colors.go)
	if bg, ok := m.rowBg(selected, active, marked, inVisual); ok {
		return withRowBg(body, w, bg, selected && active)
	}
	return fit(body, w)
}

func (m *model) renderPaneList(p *PaneState, w, h int, active bool) []string {
	if h <= 0 || w <= 0 {
		return nil
	}
	if p.Loading && len(p.Rows) == 0 {
		lines := []string{stSub.Render(fit(" 読み込み中"+g.Spin, w))}
		for len(lines) < h {
			lines = append(lines, strings.Repeat(" ", w))
		}
		return lines[:h]
	}
	if p.Err != "" && len(p.Rows) == 0 {
		lines := []string{stErr.Render(fit(" エラー: "+p.Err, w))}
		for len(lines) < h {
			lines = append(lines, strings.Repeat(" ", w))
		}
		return lines[:h]
	}
	if len(p.Rows) == 0 {
		msg := " (項目なし)"
		if p.PathMask != "" {
			msg = fmt.Sprintf(" (パスマスク [%s] に一致する項目なし)", p.PathMask)
		}
		lines := []string{stSub.Render(fit(msg, w))}
		for len(lines) < h {
			lines = append(lines, strings.Repeat(" ", w))
		}
		return lines[:h]
	}

	p.fixOff(h)
	end := min(len(p.Rows), p.Off+h)
	p.tagCols = m.paneTagCols(p, p.Off, end, w)
	lines := make([]string, 0, h)
	for i := p.Off; i < end; i++ {
		r := p.Rows[i]
		if r.header {
			lines = append(lines, m.headerLine(r, w))
		} else {
			lines = append(lines, m.itemLine(p, r, w, i == p.Sel, active))
		}
	}
	for len(lines) < h {
		lines = append(lines, strings.Repeat(" ", w))
	}
	return lines[:h]
}

// renderList は後方互換テスト用のラッパ。
func (m *model) renderList(w, h int) []string {
	return m.renderPaneList(m.activePane(), w, h, true)
}

// --- Preview Rendering ---

func styleOf(s int) lipgloss.Style {
	switch s {
	case stH1:
		return stBold.Foreground(cBlue)
	case stH2:
		return stBold.Foreground(cPurple)
	case stH3:
		return stBold
	case stCode:
		return stAmber
	case stQuote:
		return stSub.Italic(true)
	case stDim:
		return stSub
	default:
		return lipgloss.NewStyle().Foreground(cText)
	}
}

func (m *model) mdLines(p *preview, w int) []string {
	if p.md == "" {
		return nil
	}
	if p.mdW != w || p.mdOut == nil {
		p.mdW = w
		var err error
		p.mdOut, err = renderMarkdown(p.md, w, lipgloss.HasDarkBackground())
		if err != nil {
			p.mdErr = err.Error()
		} else {
			p.mdErr = ""
		}
	}
	return p.mdOut
}

func (m *model) previewHead(it item, p *preview, w int) []string {
	var head []string
	title := it.name
	if it.alias != "" {
		title = it.alias + " (" + it.name + ")"
	}
	head = append(head, stBold.Render(fit(" "+midName(title, w-1), w))) // 途中を省く (name_ellipsis.go)
	if p != nil && p.info != "" {
		head = append(head, stSub.Render(fit(" "+p.info, w)))
	}
	if bm, ok := m.lookupBookmark(it); ok {
		memo := bm.Memo
		if memo == "" {
			memo = "(メモなし)"
		}
		head = append(head, stAmber.Render(fit(" [栞] "+memo, w)))
	}
	if tags := m.itemTagNames(it.machine, it.path); len(tags) > 0 {
		head = append(head, stNote.Render(fit(" タグ: "+strings.Join(tags, ", "), w)))
	}
	return head
}

func (m *model) renderPreview(w, h int) (lines []string, exact []bool) {
	if w <= 0 || h <= 0 {
		return nil, nil
	}
	it := m.previewItem()
	cur := m.current()
	inViewer := m.mode == ModeImageViewer
	if inViewer {
		// 画像のビューアは一覧のペインに出ている。プレビュー欄はビューアの画像の情報だけを出す (画像は出さない)
		it = m.iv.current()
		cur = it
	}
	holding := it != nil && cur != nil && it.key() != cur.key() // 前の項目のプレビューを出したまま (rdp.go)
	if it == nil || it.kind == itUp {
		out := []string{stSub.Render(fit(" (項目を選択してください)", w))}
		for len(out) < h {
			out = append(out, strings.Repeat(" ", w))
		}
		return out[:h], make([]bool, h)
	}
	p := m.previews[it.key()]
	if p == nil || !p.loaded {
		out := []string{
			stBold.Render(fit(" "+it.name, w)),
			stSub.Render(fit(" 読み込み中"+g.Spin, w)),
		}
		for len(out) < h {
			out = append(out, strings.Repeat(" ", w))
		}
		return out[:h], make([]bool, h)
	}

	out := m.previewHead(*it, p, w)
	if holding {
		// 続けて動かしている間・読み込んでいる間は前のプレビューのまま。1 行目だけ今の項目を出す (書き直す範囲を小さくする)
		if len(out) > 0 {
			out[0] = stSub.Render(fit(" "+g.Link+" "+cur.name+"  "+g.Spin, w))
		}
	} else if !inViewer {
		shown := *it
		m.pvShown = &shown
	}
	out = append(out, stSub.Render(strings.Repeat(g.Rule, w)))
	ex := make([]bool, len(out))

	// 画像のメタ情報 (imgmeta_view.go)。ビューアではプレビュー欄の全部、一覧では画像の下 (または情報だけ)
	metaMode := m.imageMetaMode()
	showMeta := metaMode != metaOff && hasImageMeta(it, p)
	if showMeta && (inViewer || metaMode == metaOnly) {
		for _, l := range m.metaBody(p, w, h-len(out)) {
			out = append(out, l)
			ex = append(ex, false)
		}
		for len(out) < h {
			out = append(out, strings.Repeat(" ", w))
			ex = append(ex, false)
		}
		return out[:h], ex[:h]
	}

	// 画像・動画コマ (Kitty graphics)。軽い表示では出さない (Alt+Shift+I)
	if inViewer {
		out = append(out, stSub.Render(fit(" (画像は一覧のペインのビューアに表示中)", w)))
		ex = append(ex, false)
	} else if m.kit != nil && !m.imgPreviewOff {
		if src, _, _, _ := m.activePreviewImage(*it, p); src != nil {
			if pl, ok := m.imagePlan(w, h); ok {
				imgLines, imgExact, shown, note := m.imageBody(pl, w)
				if shown {
					for i, l := range imgLines {
						if len(out) >= h {
							break
						}
						out = append(out, l)
						ex = append(ex, imgExact[i])
					}
					m.frameImg = true
					if showMeta && len(out)+2 <= h {
						out = append(out, stSub.Render(strings.Repeat(g.Rule, w)))
						ex = append(ex, false)
						for _, l := range m.metaBody(p, w, h-len(out)) {
							out = append(out, l)
							ex = append(ex, false)
						}
					}
					for len(out) < h {
						out = append(out, strings.Repeat(" ", w))
						ex = append(ex, false)
					}
					return out[:h], ex[:h]
				}
				if note != "" {
					out = append(out, stSub.Render(fit(" "+note, w)))
					ex = append(ex, false)
					if showMeta {
						// 画像を作っている間も、情報は同じ位置に出す
						for res := m.metaReserve(it, p, h-len(out)+1); res > 0 && len(out) < h-res; {
							out = append(out, strings.Repeat(" ", w))
							ex = append(ex, false)
						}
					}
				}
			}
		}
	}
	if showMeta {
		// 画像を出せない (出さない設定・大きすぎる・作っている途中): 理由と情報
		if p.note != "" && (m.kit == nil || m.imgPreviewOff || p.img == nil) {
			for _, nl := range hardWrap(p.note, max(8, w-2)) {
				out = append(out, stSub.Render(fit(" "+nl, w)))
				ex = append(ex, false)
			}
		}
		for _, l := range m.metaBody(p, w, h-len(out)) {
			out = append(out, l)
			ex = append(ex, false)
		}
		for len(out) < h {
			out = append(out, strings.Repeat(" ", w))
			ex = append(ex, false)
		}
		return out[:h], ex[:h]
	}

	// テキスト / Markdown
	var body []string
	if p.kind == "text" {
		if !m.rawMD && p.md != "" {
			for _, ml := range m.mdLines(p, max(20, w-2)) {
				body = append(body, fit(" "+ml, w))
			}
		} else {
			for _, pl := range p.lines {
				body = append(body, styleOf(pl.style).Render(fit(" "+pl.text, w)))
			}
		}
	} else {
		pTexts := make([]string, len(p.lines))
		for i, pl := range p.lines {
			pTexts[i] = pl.text
		}
		if m.fixedLen {
			if formatted, ok := formatFixedLenLines(pTexts); ok {
				for i, fl := range formatted {
					st := stPlain
					if i < len(p.lines) {
						st = p.lines[i].style
					}
					body = append(body, styleOf(st).Render(fit(" "+fl, w)))
				}
				pTexts = nil
			}
		}
		for i, txt := range pTexts {
			body = append(body, styleOf(p.lines[i].style).Render(fit(" "+txt, w)))
		}
		if p.note != "" {
			for _, nl := range strings.Split(p.note, "\n") {
				body = append(body, stSub.Render(fit(" "+nl, w)))
			}
		}
	}

	start := m.pv
	if start >= len(body) {
		start = max(0, len(body)-1)
	}
	for i := start; i < len(body) && len(out) < h; i++ {
		out = append(out, body[i])
		ex = append(ex, false)
	}
	for len(out) < h {
		out = append(out, strings.Repeat(" ", w))
		ex = append(ex, false)
	}
	return out[:h], ex[:h]
}

// --- Header, Body & Footer Composition ---

func (m *model) header() []string {
	w := m.w
	if w < 10 {
		w = 10
	}
	t := m.activeTab()
	lp := &t.Panes[0]
	rp := &t.Panes[1]
	ap := m.activePane()

	// Line 1: タイトル + タブ + モード/状態バッジ
	leftHdr := bandStyle(cBand).Render(" NyanCLI ") + " "
	for i, tb := range m.tabs {
		title := fmt.Sprintf(" %d:%s ", i+1, tb.Title)
		if i == m.tabIdx {
			leftHdr += lipgloss.NewStyle().Background(cTabActiveBg).Foreground(cBandFg).Bold(true).Render(title) + " "
		} else {
			leftHdr += lipgloss.NewStyle().Background(cTabInactiveBg).Foreground(cText).Render(title) + " "
		}
	}

	var badges []string
	if t.SyncLR {
		badges = append(badges, lipgloss.NewStyle().Background(cSyncBadge).Foreground(cBandFg).Bold(true).Render(" SYNC "))
	}
	if ap.VisualOn {
		badges = append(badges, stAmber.Render("[VISUAL]"))
	}
	if m.pendingPrefix != "" {
		badges = append(badges, stAmber.Render("["+displayKey(m.pendingPrefix)+"~?]"))
	} else if m.pendingMarkSet {
		badges = append(badges, stAmber.Render("[Mark登録?]"))
	} else if m.pendingMarkJump {
		badges = append(badges, stAmber.Render("[Mark移動?]"))
	} else if m.countBuf != "" {
		badges = append(badges, stAmber.Render("["+m.countBuf+"x]"))
	}
	if tb := m.tasks.ActiveBadge(); tb != "" {
		badges = append(badges, stBlue.Render("["+tb+"]"))
	}
	badges = append(badges, stSub.Render("["+m.mode.Label()+"|"+m.layoutLabel()+"]"))
	rightHdr := strings.Join(badges, " ")
	l1 := joinLeftRight(leftHdr, rightHdr, w)

	// Line 2: ペインパス + 左右関係記号
	rel := paneRelationSymbol(lp, rp)
	var l2 string
	if m.layout != LayoutWidePreview && m.isSplitHorizontal() {
		lw, _ := splitListWidths(m.listsWidth(), t.Ratio)
		rw := m.headerRightPathWidth(lw) // 3 列の配置でも、右の一覧の見出しは右の列の上まで使う (長いパスが切れにくい)
		lStyle := stSub
		rStyle := stSub
		if t.Active == 0 {
			lStyle = stBold.Foreground(cBlue)
		} else {
			rStyle = stBold.Foreground(cBlue)
		}
		lPin, rPin := "", ""
		if m.pinnedSide == 0 {
			lPin = "[PIN] "
		} else if m.pinnedSide == 1 {
			rPin = "[PIN] "
		}
		lLabel := headerPathLabel(fmt.Sprintf("%s[%s:%s] ", lPin, paneKindBadge(lp), lp.Sort.ShortLabel()), lp.DisplayURI(), max(4, lw-1))
		rLabel := headerPathLabel(fmt.Sprintf("%s[%s:%s] ", rPin, paneKindBadge(rp), rp.Sort.ShortLabel()), rp.DisplayURI(), max(4, rw-1))
		if m.pathEdit.on && m.pathEdit.pane == 0 {
			lLabel = m.pathEditLabel(m.paneHeaderBadge(0, true))
		} else if m.pathEdit.on && m.pathEdit.pane == 1 {
			rLabel = m.pathEditLabel(m.paneHeaderBadge(1, true))
		}
		lFit := lStyle.Render(fit(" "+lLabel, lw))
		rFit := rStyle.Render(fit(" "+rLabel, rw))
		l2 = lFit + " " + stPurple.Bold(true).Render(rel) + " " + rFit
	} else {
		pin := ""
		if m.pinnedSide == t.Active {
			pin = "[PIN] "
		}
		pLabel := headerPathLabel(fmt.Sprintf(" %s %s[%s:%s] ", paneSideLabel(t.Active), pin, paneKindBadge(ap), ap.Sort.ShortLabel()), ap.DisplayURI(), w)
		if m.pathEdit.on {
			pLabel = m.pathEditLabel(m.paneHeaderBadge(m.pathEdit.pane, false))
		}
		l2 = stBold.Foreground(cBlue).Render(fit(pLabel, w))
	}

	// Line 3: 選択統計 / パスマスク / Git / ディスク空き / または IncSearch バー
	var l3 string
	if m.mode == ModeIncSearch {
		migBadge := stSub.Render("[Migemo:OFF]")
		if m.incMigemo {
			migBadge = stGreen.Render("[Migemo:ON]")
		}
		filBadge := stSub.Render("[絞込:OFF]")
		if m.incFilterMask {
			filBadge = stAmber.Render("[絞込:ON]")
		}
		bar := " " + m.incInput.View() + "  " + migBadge + " " + filBadge + stSub.Render("  (Ctrl+M:Migemo Ctrl+F:絞込 ↑↓:前後 Enter:確定 Esc:解除)")
		l3 = bandStyle(cBandSub).Render(fit(bar, w))
	} else {
		var parts []string
		selCnt, selBytes := ap.selectedStats()
		if selCnt > 0 {
			parts = append(parts, stMark.Render(fmt.Sprintf("選択:%d件 (%s)", selCnt, humanSize(selBytes))))
		}
		if ap.PathMask != "" {
			parts = append(parts, stAmber.Render("Mask:"+ap.PathMask))
		}
		if ap.MarkMaskOnly {
			parts = append(parts, stAmber.Render("[栞のみ]"))
		}
		if ap.GitBranch != "" {
			gs := ap.GitBranch
			if ap.GitSummary != "" {
				gs += " " + ap.GitSummary
			}
			parts = append(parts, stGreen.Render("git:"+gs))
		}
		if ap.FreeLabel != "" {
			parts = append(parts, stSub.Render(ap.FreeLabel))
		}
		if len(parts) == 0 {
			parts = append(parts, stSub.Render(fmt.Sprintf(" 左:%s  右:%s  (Tab:一覧とフォルダの往復  左右矢印/h/l:ペイン切替)", filepath.Base(lp.DisplayURI()), filepath.Base(rp.DisplayURI()))))
		}
		l3 = fit(" "+strings.Join(parts, "  "+g.Pipe+" "), w)
	}

	return []string{fit(l1, w), fit(l2, w), fit(l3, w)}
}

func joinLeftRight(left, right string, w int) string {
	lw := ansi.StringWidth(left)
	rw := ansi.StringWidth(right)
	if lw+rw+1 <= w {
		return left + strings.Repeat(" ", w-lw-rw) + right
	}
	return fit(left+" "+right, w)
}

func (m *model) renderInfoLogSubpane(w, h int) []string {
	var out []string
	ap := m.activePane()
	it := ap.currentItem()
	out = append(out, bandStyle(cBandSub).Render(fit(" 項目情報 & 操作ログ", w)))
	if it != nil {
		loc := it.path
		if it.remote() {
			loc = it.machine + ":" + it.path
		}
		out = append(out, fit(" パス: "+elidePathName(loc, w-ansi.StringWidth(" パス: ")), w))
		if it.kind != itUp {
			mt := "-"
			if !it.mtime.IsZero() {
				mt = fmtTime(it.mtime)
			}
			out = append(out, stSub.Render(fit(fmt.Sprintf(" サイズ: %s  更新: %s", sizeStr(*it), mt), w)))
		}
	}
	out = append(out, stSub.Render(strings.Repeat(g.Rule, w)))
	rem := h - len(out)
	start := max(0, len(m.opLogs)-rem)
	for i := start; i < len(m.opLogs) && len(out) < h; i++ {
		out = append(out, stSub.Render(fit(" "+m.opLogs[i], w)))
	}
	for len(out) < h {
		out = append(out, strings.Repeat(" ", w))
	}
	return out[:h]
}

func (m *model) renderBody(w, h int) (lines []string, exact []bool) {
	if h <= 0 || w <= 0 {
		return nil, nil
	}
	if m.ov.kind != ovNone {
		lines = m.renderOverlay(w, h)
		return lines, make([]bool, len(lines))
	}
	switch m.mode {
	case ModeTextViewer:
		lines = m.renderTextViewer(w, h)
		return lines, make([]bool, len(lines))
	case ModeLogTask:
		lines = m.renderLogTaskView(w, h)
		return lines, make([]bool, len(lines))
	}

	t := m.activeTab()
	lp := &t.Panes[0]
	rp := &t.Panes[1]
	ap := m.activePane()

	// 1画面+大プレビュー
	if m.layout == LayoutWidePreview {
		lw := max(24, w*38/100)
		if lw >= w-16 {
			lw = w / 2
		}
		rw := max(10, w-lw-1)
		lLines, lEx := m.paneLines(ap, lw, h, true)
		pLines, pExact := m.renderPreview(rw, h)
		out := make([]string, h)
		ex := make([]bool, h)
		sep := stBorder.Render(g.Pipe)
		for i := 0; i < h; i++ {
			ll := paneSeg(lLines, lEx, i, lw)
			ex[i] = lEx[i]
			if pExact[i] {
				out[i] = ll + sep + pLines[i]
				ex[i] = true
			} else {
				out[i] = ll + sep + fit(pLines[i], rw)
			}
		}
		return out, ex
	}

	listH := m.listHeight()
	var topLines []string
	var topEx []bool
	if m.sideColumn() {
		// 3 列: 一覧の左・右と、プレビュー・ログの列
		lsW := m.listsWidth()
		sw := w - lsW - 1
		lw, rw := splitListWidths(lsW, t.Ratio)
		lLines, lEx := m.paneLines(lp, lw, h, t.Active == 0)
		rLines, rEx := m.paneLines(rp, rw, h, t.Active == 1)
		sLines, sEx := m.renderSideColumn(sw, h)
		sep := stBorder.Render(g.Pipe)
		if t.Active == 0 {
			sep = stBlue.Render(g.Pipe)
		}
		sep2 := stBorder.Render(g.Pipe)
		out := make([]string, h)
		ex := make([]bool, h)
		for i := 0; i < h; i++ {
			out[i] = paneSeg(lLines, lEx, i, lw) + sep + paneSeg(rLines, rEx, i, rw) + sep2
			ex[i] = lEx[i] || rEx[i]
			if sEx[i] {
				out[i] += sLines[i]
				ex[i] = true
			} else {
				out[i] += fit(sLines[i], sw)
			}
		}
		return out, ex
	}
	if m.isSplitHorizontal() {
		lw, rw := splitListWidths(w, t.Ratio)
		lLines, lEx := m.paneLines(lp, lw, listH, t.Active == 0)
		rLines, rEx := m.paneLines(rp, rw, listH, t.Active == 1)
		sep := stBorder.Render(g.Pipe)
		if t.Active == 0 {
			sep = stBlue.Render(g.Pipe)
		}
		for i := 0; i < listH; i++ {
			topLines = append(topLines, paneSeg(lLines, lEx, i, lw)+sep+paneSeg(rLines, rEx, i, rw))
			topEx = append(topEx, lEx[i] || rEx[i])
		}
	} else {
		// 狭い画面は上下 2 分割
		lLines, lEx := m.paneLines(lp, w, listH, t.Active == 0)
		topLines = append(topLines, lLines...)
		topEx = append(topEx, lEx...)
		if len(topLines) < h {
			topLines = append(topLines, stBorder.Render(strings.Repeat(g.Rule, w)))
			topEx = append(topEx, false)
		}
		remH := max(0, listH)
		if m.layout == LayoutFileListOnly {
			remH = max(0, h-len(topLines))
		}
		if remH > 0 {
			rLines, rEx := m.paneLines(rp, w, remH, t.Active == 1)
			topLines = append(topLines, rLines...)
			topEx = append(topEx, rEx...)
		}
	}

	bb := m.bottomBarH()
	if bb <= 0 {
		for len(topLines) < h {
			topLines = append(topLines, strings.Repeat(" ", w))
			topEx = append(topEx, false)
		}
		return topLines[:h], topEx[:h]
	}

	out := make([]string, 0, h)
	ex := make([]bool, 0, h)
	for i, l := range topLines {
		out = append(out, l)
		ex = append(ex, topEx[i])
	}
	out = append(out, stBorder.Render(strings.Repeat(g.Rule, w)))
	ex = append(ex, false)

	// 下段サブペイン
	if m.appCfg.Layout.ShowPreview && m.appCfg.Layout.ShowLog && w >= 60 {
		lw := w / 2
		rw := max(10, w-lw-1)
		infoLines := m.renderInfoLogSubpane(lw, bb)
		pvLines, pvEx := m.renderPreview(rw, bb)
		sep := stBorder.Render(g.Pipe)
		for i := 0; i < bb && len(out) < h; i++ {
			if pvEx[i] {
				out = append(out, fit(infoLines[i], lw)+sep+pvLines[i])
				ex = append(ex, true)
			} else {
				out = append(out, fit(infoLines[i], lw)+sep+fit(pvLines[i], rw))
				ex = append(ex, false)
			}
		}
	} else if m.appCfg.Layout.ShowPreview {
		pvLines, pvEx := m.renderPreview(w, bb)
		for i := 0; i < len(pvLines) && len(out) < h; i++ {
			out = append(out, pvLines[i])
			ex = append(ex, pvEx[i])
		}
	} else {
		infoLines := m.renderInfoLogSubpane(w, bb)
		for _, l := range infoLines {
			if len(out) >= h {
				break
			}
			out = append(out, l)
			ex = append(ex, false)
		}
	}

	for len(out) < h {
		out = append(out, strings.Repeat(" ", w))
		ex = append(ex, false)
	}
	return out[:h], ex[:h]
}

func (m *model) footer() []string {
	w := m.w
	if w < 10 {
		w = 10
	}

	var hint string
	if m.pendingPrefix != "" {
		hints := m.appCfg.Keys.WhichKeyHints(m.mode, m.pendingPrefix, m.reg)
		var parts []string
		for i, kh := range hints {
			if i >= 7 {
				parts = append(parts, fmt.Sprintf("...他%d件", len(hints)-i))
				break
			}
			parts = append(parts, kh.Key+":"+kh.Desc)
		}
		hint = " [" + displayKey(m.pendingPrefix) + "~] " + strings.Join(parts, "  ")
	} else {
		switch m.mode {
		case ModeTextViewer:
			hint = " hjkl/矢印:移動 0/$:行頭末 v/V/Ctrl+V:選択 Y:コピー /:検索 C:CP Shift+L:行番号 B:16進 Shift+F:監視 Alt+F:関数 q:戻る"
		case ModeImageViewer:
			if m.iv.ThumbMode {
				hint = " hjkl/矢印:移動  Enter:1枚表示  T:1枚切替  Shift+S:類似順  Space:選択  D:削除  S:ソート  C:コピー  O:OS  q/Esc:戻る"
			} else {
				hint = " ←/→:前後  +/-/=/0:拡大  R/H/V/Alt+G:回転反転白黒  T:タイル  P:別窓再生  Shift+P:その場再生  Shift+S:類似  C:コピー  q:戻る"
			}
		case ModeLogTask:
			hint = " j/k:移動  p:一時停止/再開  x:キャンセル  c:完了消去  Ctrl+O:設定  q/Esc:戻る"
		case ModeIncSearch:
			hint = " 入力:検索  Ctrl+M:Migemo切替  Ctrl+F:絞込切替  ↑/↓:前後一致  Ctrl+O:設定  Enter:確定  Esc:解除"
		default:
			hint = " hjkl:移動 Enter:開く V:テキスト Alt+I:画像 O:OS x:OSメニュ Shift+X:メニュ C:コピー M:移動 D:削除 Alt+K:新DIR R:名変 Alt+L:ドライブ Shift+H:履歴 G:登録 /:検索 Ctrl+O:設定 ::コマンド ?:一覧"
		}
	}
	l1 := stSub.Render(fit(hint, w))

	ap := m.activePane()
	pos := ""
	if len(ap.Rows) > 0 && ap.Sel >= 0 {
		pos = fmt.Sprintf(" %d/%d", ap.Sel+1, len(ap.Rows))
	}
	st := m.status
	stStyle := stOk
	if m.statusErr {
		stStyle = stErr
	}
	leftSt := stStyle.Render(" " + st)
	rightSt := stSub.Render(pos + " ")
	l2 := joinLeftRight(leftSt, rightSt, w)

	return []string{fit(l1, w), fit(l2, w)}
}

func (m *model) View() string {
	m.frameImg = false
	m.frameUploadKey, m.frameUpload = "", ""
	m.frameThumbs = nil
	m.exact = nil
	defer func() {
		// このフレームで画像を出さないなら、端末への書き込みで画像を消す (kitty.go の termOut)
		if m.kit != nil && m.kit.out != nil {
			m.kit.out.setWant(m.frameImg)
			if m.frameImg {
				m.kit.out.setUpload(m.frameUploadKey, m.frameUpload)
			} else {
				m.kit.out.setUpload("", "")
			}
			m.kit.out.setWantThumbs(m.frameThumbs)
		}
	}()
	if m.w <= 0 || m.h <= 0 {
		return "初期化中..."
	}

	head := m.header()
	body, bodyEx := m.renderBody(m.w, m.bodyH())
	foot := m.footer()

	lines := make([]string, 0, m.h)
	exact := make([]bool, 0, m.h)
	for _, l := range head {
		lines = append(lines, l)
		exact = append(exact, false)
	}
	for i, l := range body {
		lines = append(lines, l)
		exact = append(exact, bodyEx[i])
	}
	for _, l := range foot {
		lines = append(lines, l)
		exact = append(exact, false)
	}

	m.exact = exact
	var b strings.Builder
	for i, l := range lines {
		if i > 0 {
			b.WriteByte('\n')
		}
		if exact[i] {
			b.WriteString(l)
		} else {
			b.WriteString(fit(l, m.w))
		}
	}
	return b.String()
}
