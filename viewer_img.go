package main

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

// imageViewerState は I (イメージビューア / サムネイル一覧。画像を選んだ側の一覧のペインに出す) モードの状態。
type imageViewerState struct {
	Items         []item
	Index         int
	ThumbMode     bool
	ThumbScroll   int // サムネイル一覧の先頭表示グリッド行
	Tx            imageViewTransform
	VideoTileMode bool           // 動画表示時: false=代表1枚 / true=コマタイル一覧
	dir           int            // 最後に進んだ向き (先読みの順。imgload.go)
	SimRef        string         // SimilarImage 並び替えの基準ファイル名
	SimDists      map[string]int // パス -> dHash ハミング距離
}

type thumbLayout struct {
	Cols    int
	TileW   int
	InnerW  int
	ImgRows int
	TileH   int
	VisRows int
	GapX    int
}

// thumbGridGeometry は描画領域 (w × bodyH) と Kitty 対応有無からタイル格子の寸法を決める。
func thumbGridGeometry(w, bodyH int, hasKitty bool) thumbLayout {
	if w < 10 {
		w = 10
	}
	if bodyH < 3 {
		bodyH = 3
	}
	gapX := 0
	if w >= 26 {
		gapX = 1
	}
	targetTileW := 22
	cols := max(1, (w+gapX)/targetTileW)
	maxCols := max(1, (w+gapX)/14)
	if cols > maxCols {
		cols = maxCols
	}
	tileW := (w - (cols-1)*gapX) / cols
	for tileW < 10 && cols > 1 {
		cols--
		tileW = (w - (cols-1)*gapX) / cols
	}
	innerW := max(4, tileW-2)

	if !hasKitty || w < 40 || bodyH < 7 {
		tileH := 4
		if bodyH < 4 {
			tileH = bodyH
		}
		visRows := max(1, bodyH/tileH)
		return thumbLayout{Cols: cols, TileW: tileW, InnerW: innerW, ImgRows: 0, TileH: tileH, VisRows: visRows, GapX: gapX}
	}

	imgRows := 5
	switch {
	case bodyH >= 28:
		imgRows = 7
	case bodyH < 15:
		imgRows = max(2, bodyH-3)
	}
	tileH := imgRows + 3 // 上枠 + 画像本体 + ファイル名 + 下枠
	visRows := max(1, bodyH/tileH)
	return thumbLayout{
		Cols:    cols,
		TileW:   tileW,
		InnerW:  innerW,
		ImgRows: imgRows,
		TileH:   tileH,
		VisRows: visRows,
		GapX:    gapX,
	}
}

func (iv *imageViewerState) current() *item {
	if iv.Index < 0 || iv.Index >= len(iv.Items) {
		return nil
	}
	return &iv.Items[iv.Index]
}

func (iv *imageViewerState) step(delta int) bool {
	if len(iv.Items) == 0 {
		return false
	}
	iv.Index = ((iv.Index+delta)%len(iv.Items) + len(iv.Items)) % len(iv.Items)
	iv.dir = delta
	iv.Tx.resetView()
	iv.VideoTileMode = false
	return true
}

func (iv *imageViewerState) statusBadge(it item, p *preview, app *AppConfig) string {
	var parts []string
	if isVideoFile(it.name) {
		if iv.VideoTileMode {
			c, r, enabled := resolveVideoTileGrid(app.Preview.VideoTiles, false, true)
			if enabled {
				parts = append(parts, fmt.Sprintf("[コマタイル:%dx%d]", c, r))
			}
		} else {
			parts = append(parts, "[代表1枚]")
		}
	}
	if iv.Tx.Zoom > 0 {
		parts = append(parts, fmt.Sprintf("%.0f%%", iv.Tx.Zoom*100))
	} else if !iv.Tx.isIdentity() {
		parts = append(parts, "Fit")
	}
	if r := iv.Tx.normRot(); r != 0 {
		parts = append(parts, fmt.Sprintf("回転%d°", r))
	}
	if iv.Tx.FlipH {
		parts = append(parts, "反転")
	}
	if iv.Tx.Gray {
		parts = append(parts, "白黒")
	}
	if iv.SimRef != "" {
		if d, ok := iv.SimDists[it.path]; ok {
			parts = append(parts, fmt.Sprintf("類似:%d", d))
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return " [" + strings.Join(parts, " ") + "]"
}

func (iv *imageViewerState) stepGridRow(deltaRows, cols int) bool {
	if len(iv.Items) == 0 || cols <= 0 {
		return false
	}
	next := iv.Index + deltaRows*cols
	if next < 0 {
		if iv.Index < cols {
			return false
		}
		iv.Index %= cols
		return true
	}
	if next >= len(iv.Items) {
		curRow := iv.Index / cols
		lastRow := (len(iv.Items) - 1) / cols
		if curRow >= lastRow {
			return false
		}
		iv.Index = len(iv.Items) - 1
		return true
	}
	iv.Index = next
	return true
}

func (iv *imageViewerState) adjustThumbScroll(cols, visRows int) {
	if cols <= 0 || visRows <= 0 || len(iv.Items) == 0 {
		iv.ThumbScroll = 0
		return
	}
	totalRows := (len(iv.Items) + cols - 1) / cols
	curRow := iv.Index / cols
	if curRow < iv.ThumbScroll {
		iv.ThumbScroll = curRow
	}
	if curRow >= iv.ThumbScroll+visRows {
		iv.ThumbScroll = curRow - visRows + 1
	}
	maxScroll := max(0, totalRows-visRows)
	if iv.ThumbScroll > maxScroll {
		iv.ThumbScroll = maxScroll
	}
	if iv.ThumbScroll < 0 {
		iv.ThumbScroll = 0
	}
}

func (iv *imageViewerState) moveDown(count int, geom thumbLayout) {
	if iv.ThumbMode {
		iv.stepGridRow(count, geom.Cols)
		iv.adjustThumbScroll(geom.Cols, geom.VisRows)
		return
	}
	iv.step(count)
}

func (iv *imageViewerState) moveUp(count int, geom thumbLayout) {
	if iv.ThumbMode {
		iv.stepGridRow(-count, geom.Cols)
		iv.adjustThumbScroll(geom.Cols, geom.VisRows)
		return
	}
	iv.step(-count)
}

func collectImageItems(rows []row, curKey string, includeVideo bool) ([]item, int) {
	var imgs []item
	idx := 0
	for _, r := range rows {
		if r.header || r.it.kind != itFile {
			continue
		}
		if isImageFile(r.it.name) || (includeVideo && isVideoFile(r.it.name)) {
			if curKey != "" && sameKey(r.it.key(), curKey) {
				idx = len(imgs)
			}
			imgs = append(imgs, r.it)
		}
	}
	return imgs, idx
}

// currentThumbLayout は現在の画面寸法・Kitty 対応状態に合わせたサムネイル格子寸法を返す。
func (m *model) currentThumbLayout() thumbLayout {
	w, h := m.previewSize()
	hasKit := m.kit != nil && m.w >= 40 && m.h >= 12
	return thumbGridGeometry(w, h, hasKit)
}

func (m *model) openImageViewerAt(cur item) {
	_ = m.openImageViewer(cur, false)
}

// openImageViewer は画像ファイル・フォルダ・ZIP・カレント一覧からイメージビューアを開く。
// フォルダや ZIP を直接指定したときは自動的にサムネイル格子モードで開く。
func (m *model) openImageViewer(cur item, thumbMode bool) tea.Cmd {
	ap := m.activePane()

	// フォルダ / アーカイブ本体を開いた場合は中身を走査してサムネイル一覧で開く
	if (cur.kind == itDir && !cur.noEnter && cur.path != "") || (cur.kind == itFile && isArchiveFile(cur.name) && !cur.remote()) {
		if cur.remote() {
			m.setStatus("リモートフォルダのサムネイル一覧には未対応です (先に Enter でフォルダへ移動してください)", true)
			return nil
		}
		var (
			items     []item
			err       error
			kind      ProviderKind
			freeLabel string
		)
		if cur.inZip() || (cur.kind == itFile && isArchiveFile(cur.name)) {
			kind = ProvZip
			freeLabel = archiveBadgeLabel(cur.path) + "(読取専用)"
			items, err = listArchiveDir(m.appCfg, cur.path, ap.ShowHidden, ap.Sort)
		} else {
			kind = ProvLocal
			freeLabel = formatDriveFree(cur.path)
			items, err = listLocalWithAttrs(cur.path, ap.ShowHidden, ap.ShowSystem, ap.Sort)
		}
		if err != nil {
			m.setStatus("フォルダを開けない: "+err.Error(), true)
			return nil
		}
		var imgs []item
		for _, e := range items {
			if e.kind == itFile && isImageFile(e.name) {
				imgs = append(imgs, e)
			}
		}
		if len(imgs) == 0 {
			for _, e := range items {
				if e.kind == itFile && isVideoFile(e.name) {
					imgs = append(imgs, e)
				}
			}
		}
		if len(imgs) == 0 {
			m.setStatus("画像/動画ファイルがありません: "+cur.name, true)
			return nil
		}
		// ペインも該当フォルダへ移して、Space 選択や Delete・Q 復帰を一致させる
		if cur.kind == itDir && !ap.Kind.IsDir() {
			ap.Return = ap.returnState(cur.key())
			ap.Root = cur.path
		}
		ap.Kind = kind
		ap.Machine = "local"
		ap.Dir = cur.path
		ap.Entries = items
		ap.Err = ""
		ap.FreeLabel = freeLabel
		ap.SelKey = imgs[0].key()
		ap.clearMarks()
		ap.pushHistory(ap.snapshotHistEntry())
		m.rebuildPaneRows(ap, m.listHeight())

		m.iv = imageViewerState{Items: imgs, Index: 0, ThumbMode: true}
		m.setMode(ModeImageViewer)
		return m.ensurePreview()
	}

	includeVideo := cur.kind == itFile && isVideoFile(cur.name)
	curKey := ""
	if cur.kind == itFile && (isImageFile(cur.name) || isVideoFile(cur.name)) {
		curKey = cur.key()
	}
	imgs, idx := collectImageItems(ap.Rows, curKey, includeVideo)
	if len(imgs) == 0 {
		if cur.kind == itFile && (isImageFile(cur.name) || isVideoFile(cur.name)) {
			imgs = []item{cur}
		} else {
			m.setStatus("表示できる画像/動画ファイルがありません", true)
			return nil
		}
	}
	m.iv = imageViewerState{Items: imgs, Index: idx, ThumbMode: thumbMode}
	m.setMode(ModeImageViewer)
	return m.ensurePreview()
}

// syncImageViewerFromPane はソート変更・削除再読込後にイメージビューアの項目リストを同期する。
func (m *model) syncImageViewerFromPane(p *PaneState) {
	if m.mode != ModeImageViewer || p == nil {
		return
	}
	curKey := ""
	if cur := m.iv.current(); cur != nil {
		curKey = cur.key()
	}
	prevIdx := m.iv.Index
	includeVideo := false
	for _, ivIt := range m.iv.Items {
		if isVideoFile(ivIt.name) {
			includeVideo = true
			break
		}
	}
	imgs, idx := collectImageItems(p.Rows, curKey, includeVideo)
	if len(imgs) == 0 {
		m.setMode(ModeFiler)
		m.setStatus("フォルダ内の画像が無くなったためファイラーに戻りました", false)
		return
	}
	if curKey != "" {
		found := false
		for _, it := range imgs {
			if sameKey(it.key(), curKey) {
				found = true
				break
			}
		}
		if !found && prevIdx < len(imgs) {
			idx = prevIdx
		} else if !found {
			idx = len(imgs) - 1
		}
	}
	m.iv.Items = imgs
	m.iv.Index = idx
}

// 画像のビューア (1 枚の表示・サムネイル一覧) は、画像を選んだ側の一覧のペインの中だけに出す。もう片方の一覧と
// 右の列 (プレビュー・ログ) はそのまま見える (サムネイル一覧・下段の配置・1 画面+大プレビューでも同じ)

// paneLines は一覧のペインの h 行。画像のビューアのときは、今の (画像を選んだ側の) 一覧のペインにビューアを描く。
// ex は fit を通さずにそのまま使う行 (画像を置く行)
func (m *model) paneLines(p *PaneState, w, h int, active bool) ([]string, []bool) {
	if m.mode == ModeImageViewer && p == m.activePane() {
		m.exact = nil
		lines := m.renderImageViewer(w, h)
		ex := make([]bool, len(lines))
		for i := 0; i < len(m.exact) && i < len(ex); i++ {
			ex[i] = m.exact[i]
		}
		return lines, ex
	}
	lines := m.renderPaneList(p, w, h, active)
	for len(lines) < h {
		lines = append(lines, "")
	}
	return lines, make([]bool, len(lines))
}

// paneSeg は行 i を幅 w の欄にする (画像を置く行はそのまま。renderImageViewer が幅 w ちょうどに作っている)
func paneSeg(lines []string, ex []bool, i, w int) string {
	if i >= len(lines) {
		return strings.Repeat(" ", w)
	}
	if ex[i] {
		return lines[i]
	}
	return fit(lines[i], w)
}

// imageViewerRect は画像のビューアを出す一覧のペインの幅と高さ (renderBody の割り付けと同じ)
func (m *model) imageViewerRect() (int, int) {
	t := m.activeTab()
	bh := m.bodyH()
	if m.layout == LayoutWidePreview {
		lw := max(24, m.w*38/100)
		if lw >= m.w-16 {
			lw = m.w / 2
		}
		return lw, bh
	}
	if m.sideColumn() {
		lw, rw := splitListWidths(m.listsWidth(), t.Ratio)
		if t.Active == 1 {
			return rw, bh
		}
		return lw, bh
	}
	listH := m.listHeight()
	if m.isSplitHorizontal() {
		lw, rw := splitListWidths(m.w, t.Ratio)
		if t.Active == 1 {
			return rw, listH
		}
		return lw, listH
	}
	// 上下 2 分割
	if t.Active == 0 {
		return m.w, listH
	}
	if m.layout == LayoutFileListOnly {
		top := listH
		if top < bh {
			top++ // 区切りの行
		}
		return m.w, max(0, bh-top)
	}
	return m.w, listH
}

func (m *model) renderImageViewer(w, h int) []string {
	if m.iv.ThumbMode {
		return m.renderThumbnailGrid(w, h)
	}
	it := m.iv.current()
	if it == nil {
		lines := []string{bandStyle(cBand).Render(fit(" イメージビューア (画像なし)", w))}
		for len(lines) < h {
			lines = append(lines, strings.Repeat(" ", w))
		}
		return lines[:h]
	}
	ap := m.activePane()
	marked := ""
	if ap.Marked[it.key()] {
		marked = " *選択中"
	}
	p := m.previews[it.key()]
	info := ""
	if p != nil && p.info != "" {
		info = "  " + p.info
	}
	badge := m.iv.statusBadge(*it, p, m.appConfig())
	header := fmt.Sprintf(" [I] (%d/%d)%s%s  %s%s", m.iv.Index+1, len(m.iv.Items), marked, badge, it.name, info)
	out := []string{bandStyle(cBand).Render(fit(header, w))}

	imgNote := ""
	bodyH := max(1, h-1)
	if m.kit != nil && p != nil && p.loaded {
		if pl, ok := m.imagePlan(w, bodyH); ok {
			lines, exact, shown, note := m.imageBody(pl, w)
			if shown {
				out = append(out, lines...)
				m.exact = append([]bool{false}, exact...)
				for len(out) < h {
					out = append(out, strings.Repeat(" ", w))
				}
				m.frameImg = true
				return out[:h]
			}
			imgNote = note
		}
	}
	// Kitty graphics 未使用時・ロード中時のメタ情報表示
	note := "読み込み中…"
	switch {
	case imgNote != "":
		note = imgNote
	case m.kit == nil && !m.iv.Tx.isIdentity():
		note = "Kitty graphics 非対応端末のため拡大/加工画像は画面に描画できません (o / Ctrl+Enter で OS のアプリで開く)"
	case p != nil && p.loaded:
		if p.note != "" {
			note = p.note
		} else {
			note = "画像表示は Kitty graphics 対応端末で利用できます (o / Ctrl+Enter で OS のアプリで開く)"
		}
	}
	out = append(out, stSub.Render(fit(" "+note, w)))
	out = append(out, stSub.Render(fit(" パス: "+nativePath(goos(), it.path), w)))
	out = append(out, stSub.Render(fit(" 操作: ←/→ 前後  +/-/=/0 拡大  R/H/V/Alt+G 回転・反転・白黒  T サムネ/動画タイル  P 別窓再生  Shift+P その場再生  Shift+S 類似順  q 戻る", w)))
	for len(out) < h {
		out = append(out, strings.Repeat(" ", w))
	}
	return out[:h]
}

func (m *model) renderThumbnailGrid(w, h int) []string {
	ap := m.activePane()
	n := len(m.iv.Items)
	markCnt := len(ap.Marked)
	markBadge := ""
	if markCnt > 0 {
		markBadge = fmt.Sprintf("  *選択:%d", markCnt)
	}
	curName := ""
	if cur := m.iv.current(); cur != nil {
		curName = cur.name
	}
	header := fmt.Sprintf(" [I:サムネイル] (%d/%d)%s  %s  (%s)", min(m.iv.Index+1, n), n, markBadge, curName, ap.Dir)
	out := []string{bandStyle(cBand).Render(fit(header, w))}
	m.exact = []bool{false}
	if h <= 1 {
		return out[:h]
	}

	bodyH := max(1, h-1)
	if n == 0 {
		out = append(out, stSub.Render(fit(" (画像ファイルがありません。q / Esc で戻る)", w)))
		for len(out) < h {
			out = append(out, strings.Repeat(" ", w))
			m.exact = append(m.exact, false)
		}
		return out[:h]
	}

	hasKit := m.kit != nil && m.w >= 40 && m.h >= 12
	geom := thumbGridGeometry(w, bodyH, hasKit)
	m.iv.adjustThumbScroll(geom.Cols, geom.VisRows)
	startRow := m.iv.ThumbScroll
	gap := strings.Repeat(" ", geom.GapX)
	usedW := geom.Cols*geom.TileW + (geom.Cols-1)*geom.GapX
	tailPad := strings.Repeat(" ", max(0, w-usedW))

	for gr := 0; gr < geom.VisRows && len(out) < h; gr++ {
		gridRow := startRow + gr
		if gridRow*geom.Cols >= n {
			break
		}
		for tr := 0; tr < geom.TileH && len(out) < h; tr++ {
			var line strings.Builder
			lineHasExact := false
			for col := 0; col < geom.Cols; col++ {
				if col > 0 && geom.GapX > 0 {
					line.WriteString(gap)
				}
				idx := gridRow*geom.Cols + col
				if idx >= n {
					line.WriteString(strings.Repeat(" ", geom.TileW))
					continue
				}
				slot := idx - startRow*geom.Cols
				seg, isEx := m.renderThumbnailTileLine(idx, slot, tr, geom, hasKit)
				if isEx {
					lineHasExact = true
				}
				line.WriteString(seg)
			}
			line.WriteString(tailPad)
			out = append(out, line.String())
			m.exact = append(m.exact, lineHasExact)
		}
	}

	for len(out) < h {
		out = append(out, strings.Repeat(" ", w))
		m.exact = append(m.exact, false)
	}
	return out[:h]
}

func (m *model) renderThumbnailTileLine(idx, slot, tr int, geom thumbLayout, hasKit bool) (string, bool) {
	ap := m.activePane()
	it := m.iv.Items[idx]
	focused := idx == m.iv.Index
	marked := ap.Marked[it.key()]

	tl, tH, tR, vBar, bl, br := "┌", "─", "┐", "│", "└", "┘"
	borderSt := stBorder
	if focused {
		tl, tH, tR, vBar, bl, br = "┏", "━", "┓", "┃", "┗", "┛"
		borderSt = stBlue
	} else if marked {
		borderSt = stMark
	}

	// 上枠 / 下枠
	if tr == 0 {
		label := strings.Repeat(tH, geom.InnerW)
		if marked && geom.InnerW >= 3 {
			label = "*" + strings.Repeat(tH, geom.InnerW-1)
		}
		return borderSt.Render(tl + label + tR), false
	}
	if tr == geom.TileH-1 {
		return borderSt.Render(bl + strings.Repeat(tH, geom.InnerW) + br), false
	}

	lBorder := borderSt.Render(vBar)
	rBorder := borderSt.Render(vBar)
	p := m.previews[it.key()]

	// 画像表示部 (Kitty graphics 使用時)
	if geom.ImgRows > 0 && tr >= 1 && tr <= geom.ImgRows {
		imgRow := tr - 1
		if hasKit && p != nil && p.loaded && p.img != nil {
			if pl, ok := planImage(*p.img, geom.InnerW, geom.ImgRows, m.kit.cw, m.kit.ch); ok {
				te := m.kit.thumbs[pl.key]
				if te != nil && te.err == "" && te.b64 != "" {
					if imgRow < te.r {
						thumbID := m.kit.id + 10 + slot
						if m.frameThumbs == nil {
							m.frameThumbs = map[int]thumbFrame{}
						}
						m.frameThumbs[thumbID] = thumbFrame{key: pl.key, b64: te.b64}
						leftPad := (geom.InnerW - te.c) / 2
						rightPad := geom.InnerW - leftPad - te.c
						var sb strings.Builder
						sb.WriteString(lBorder)
						if leftPad > 0 {
							sb.WriteString(strings.Repeat(" ", leftPad))
						}
						if imgRow == 0 {
							// データは termOut が画像の替わったときだけ送る。行には置く命令だけを入れる (kitty.go の冒頭)
							sb.WriteString(kittyPlace(thumbID, te.c, te.r, imageZ(pl.key)))
						}
						fmt.Fprintf(&sb, "\x1b[%dC", te.c)
						if rightPad > 0 {
							sb.WriteString(strings.Repeat(" ", rightPad))
						}
						sb.WriteString(rBorder)
						return sb.String(), true
					}
					return lBorder + strings.Repeat(" ", geom.InnerW) + rBorder, false
				}
				if te != nil && te.err != "" && imgRow == geom.ImgRows/2 {
					return lBorder + stSub.Render(fit(" 読込失敗", geom.InnerW)) + rBorder, false
				}
			}
		}
		if imgRow == geom.ImgRows/2 {
			msg := " 読込中…"
			if p != nil && p.loaded && p.note != "" {
				msg = " " + p.note
			}
			return lBorder + stSub.Render(fit(msg, geom.InnerW)) + rBorder, false
		}
		return lBorder + strings.Repeat(" ", geom.InnerW) + rBorder, false
	}

	// テキスト格子時の情報行 (2行目)
	if geom.ImgRows == 0 && geom.TileH >= 4 && tr == 2 {
		meta := ""
		if p != nil && p.loaded && p.img != nil {
			meta = fmt.Sprintf("%dx%d", p.img.w, p.img.h)
		} else if p != nil && p.info != "" {
			meta = p.info
		} else if it.hasStat {
			meta = humanSize(it.size)
		}
		if it.inZip() {
			tag := "[" + archiveBadgeLabel(it.zipArchive) + "]"
			if meta != "" {
				meta = tag + " " + meta
			} else {
				meta = tag
			}
		}
		return lBorder + stSub.Render(fit(" "+meta, geom.InnerW)) + rBorder, false
	}

	// ファイル名キャプション行
	prefix := " "
	if focused && marked {
		prefix = ">*"
	} else if focused {
		prefix = ">"
	} else if marked {
		prefix = "*"
	}
	nameSt := stNote
	if focused {
		nameSt = stBold
	} else if marked {
		nameSt = stMark
	}
	return lBorder + nameSt.Render(fit(prefix+it.name, geom.InnerW)) + rBorder, false
}

// --- I モードの拡大/縮小・パン・回転・反転・グレースケール・類似画像・クリップボード画像コピー ---

func (m *model) appConfig() *AppConfig {
	if m.appCfg != nil {
		return m.appCfg
	}
	return appFromConfig(m.cfg)
}

func (m *model) ivViewport() (cols, rows, cw, ch int) {
	w, h := m.previewSize()
	if w < 10 {
		w = 80
	}
	if h < 4 {
		h = 20
	}
	cw, ch = 8, 16
	if m.kit != nil && m.kit.cw > 0 && m.kit.ch > 0 {
		cw, ch = m.kit.cw, m.kit.ch
	}
	return max(2, w-1), max(1, h), cw, ch
}

func (m *model) currentViewerImageSrc() *imgSrc {
	it := m.iv.current()
	if it == nil {
		return nil
	}
	if p := m.previews[it.key()]; p != nil && p.loaded {
		if src, _, _, _ := m.activePreviewImage(*it, p); src != nil {
			return src
		}
	}
	if lp, ok := itemLocalImagePath(*it); ok {
		st := probeImage(lp)
		if st.err == "" {
			return &st
		}
	}
	return nil
}

func (m *model) ivClampPan(src *imgSrc) {
	if src == nil || m.iv.Tx.Zoom <= 0 {
		m.iv.Tx.PanX = 0
		m.iv.Tx.PanY = 0
		return
	}
	cols, rows, cw, ch := m.ivViewport()
	if pl, ok := planImageView(*src, cols, rows, cw, ch, m.iv.Tx); ok {
		m.iv.Tx.PanX = pl.panX
		m.iv.Tx.PanY = pl.panY
	}
}

func (m *model) ivKittyNote() string {
	if m.kit == nil {
		return " (Kitty graphics 非対応端末のため描画は省略)"
	}
	return ""
}

func (m *model) ivApplyZoomDelta(zoomIn bool) tea.Cmd {
	if m.iv.ThumbMode {
		m.setStatus("サムネイル一覧では拡大できません (Enter で1枚表示へ)", true)
		return nil
	}
	src := m.currentViewerImageSrc()
	curZoom := m.iv.Tx.Zoom
	if curZoom <= 0 {
		if src != nil {
			cols, rows, cw, ch := m.ivViewport()
			dw, dh := transformedDims(src.w, src.h, m.iv.Tx.normRot())
			curZoom = fitScaleForViewport(dw, dh, cols*cw, rows*ch)
		} else {
			curZoom = 1.0
		}
	}
	nextZoom := curZoom * zoomStepRatio
	if !zoomIn {
		nextZoom = curZoom / zoomStepRatio
	}
	m.iv.Tx.Zoom = clampViewerZoom(nextZoom)
	m.ivClampPan(src)
	m.setStatus(fmt.Sprintf("表示倍率: %.0f%%%s", m.iv.Tx.Zoom*100, m.ivKittyNote()), false)
	return m.ensureImage()
}

func (m *model) ivSetEqualSize() tea.Cmd {
	if m.iv.ThumbMode {
		m.setStatus("サムネイル一覧では等倍切替できません", true)
		return nil
	}
	m.iv.Tx.Zoom = 1.0
	m.ivClampPan(m.currentViewerImageSrc())
	m.setStatus("表示倍率: 等倍 (100%)"+m.ivKittyNote(), false)
	return m.ensureImage()
}

func (m *model) ivSetFittedSize() tea.Cmd {
	m.iv.Tx.Zoom = 0
	m.iv.Tx.PanX = 0
	m.iv.Tx.PanY = 0
	m.setStatus("表示倍率: 画面に合わせる (Fit)"+m.ivKittyNote(), false)
	return m.ensureImage()
}

func (m *model) ivScroll(dxSign, dySign, count int) tea.Cmd {
	if count <= 0 {
		count = 1
	}
	if m.iv.ThumbMode {
		g := m.currentThumbLayout()
		m.iv.step(dxSign*count + dySign*g.Cols*count)
		m.iv.adjustThumbScroll(g.Cols, g.VisRows)
		return m.ensurePreview()
	}
	src := m.currentViewerImageSrc()
	if src == nil {
		m.setStatus("スクロール対象の画像がありません"+m.ivKittyNote(), false)
		return nil
	}
	cols, rows, cw, ch := m.ivViewport()
	if m.iv.Tx.Zoom <= 0 {
		m.setStatus("拡大 (+ / =) すると Shift+矢印でスクロールできます"+m.ivKittyNote(), false)
		return nil
	}
	scale := m.iv.Tx.Zoom
	stepX := max(16.0, float64(cols*cw)/8.0/scale) * float64(count)
	stepY := max(16.0, float64(rows*ch)/8.0/scale) * float64(count)
	m.iv.Tx.PanX += float64(dxSign) * stepX
	m.iv.Tx.PanY += float64(dySign) * stepY
	m.ivClampPan(src)
	m.setStatus(fmt.Sprintf("スクロール位置: (%.0f, %.0f)%s", m.iv.Tx.PanX, m.iv.Tx.PanY, m.ivKittyNote()), false)
	return m.ensureImage()
}

func (m *model) ivApplyTransform(kind string) tea.Cmd {
	if m.iv.ThumbMode {
		m.setStatus("1枚表示で実行してください (Enter で1枚表示へ)", true)
		return nil
	}
	var label string
	switch kind {
	case "rotR":
		m.iv.Tx.rotateRight()
		label = fmt.Sprintf("右へ90°回転 (合計 %d°)", m.iv.Tx.normRot())
	case "rotL":
		m.iv.Tx.rotateLeft()
		label = fmt.Sprintf("左へ90°回転 (合計 %d°)", m.iv.Tx.normRot())
	case "flipH":
		m.iv.Tx.flipHorz()
		label = "左右反転を切替"
	case "flipV":
		m.iv.Tx.flipVert()
		label = "上下反転を切替"
	case "gray":
		m.iv.Tx.toggleGray()
		if m.iv.Tx.Gray {
			label = "グレースケール表示: ON"
		} else {
			label = "グレースケール表示: OFF"
		}
	}
	m.ivClampPan(m.currentViewerImageSrc())
	m.setStatus(label+m.ivKittyNote(), false)
	return m.ensureImage()
}

func (m *model) ivSortSimilarImage() tea.Cmd {
	ref := m.iv.current()
	if ref == nil {
		m.setStatus("比較する画像がありません", true)
		return nil
	}
	sorted, dists, cnt, err := sortItemsBySimilarity(m.iv.Items, *ref)
	if err != nil {
		m.setStatus("類似画像ソート不可: "+err.Error(), true)
		return nil
	}
	m.iv.Items = sorted
	m.iv.Index = 0
	m.iv.ThumbScroll = 0
	m.iv.SimRef = ref.name
	m.iv.SimDists = dists
	m.iv.Tx.resetView()
	m.iv.VideoTileMode = false
	m.setStatus(fmt.Sprintf("類似画像順に並び替え: %s 基準 (%d件)", ref.name, cnt), false)
	return m.ensurePreview()
}

func (m *model) filerSortSimilar() tea.Cmd {
	p := m.activePane()
	cur := p.currentItem()
	if cur == nil {
		m.setStatus("基準にするファイルを選択してください", true)
		return nil
	}
	var head []item
	var rest []item
	for _, it := range p.Entries {
		if it.kind == itUp {
			head = append(head, it)
		} else {
			rest = append(rest, it)
		}
	}
	sorted, _, cnt, err := sortItemsBySimilarity(rest, *cur)
	if err != nil {
		m.setStatus("類似順ソート不可: "+err.Error(), true)
		return nil
	}
	p.Entries = append(head, sorted...)
	p.SelKey = cur.key()
	m.rebuildPaneRows(p, m.listHeight())
	m.setStatus(fmt.Sprintf("類似順ソート: %s 基準 (画像 %d件)", cur.name, cnt), false)
	return m.ensurePreview()
}

func (m *model) copyViewerImageOrPath(it item) tea.Cmd {
	if lp, ok := itemLocalImagePath(it); ok {
		name := it.name
		p := it.path
		return func() tea.Msg {
			if err := copyLocalImageToClipboard(lp); err == nil {
				return copyMsg{text: name + " (画像 CF_DIB)"}
			} else if !errors.Is(err, errImageClipboardUnsupported) {
				return copyMsg{err: err}
			}
			return copyMsg{text: p, err: copyTextEverywhere(filepath.ToSlash(p))}
		}
	}
	return m.copyPath(it)
}
