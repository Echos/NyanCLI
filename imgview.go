package main

// プレビュー欄に画像を出すための状態 (Kitty graphics)。描画は view.go の renderPreview から呼ぶ

import (
	"context"
	"encoding/base64"
	"fmt"
	"image/color"
	"strings"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// kittyState は画像の表示の状態。Kitty graphics を使わないときは model.kit が nil
type kittyState struct {
	out    *termOut // 端末への書き込み (画像を消す役。試験では nil)
	id     int      // 画像 ID
	cw, ch int      // セルのピクセル数
	bg     color.RGBA

	enc   map[string]*imgEnc // 送信のシーケンス (plan.key ごと)
	order []string           // enc に入れた順 (古いものから捨てる)
	busy  map[string]bool

	thumbs      map[string]*thumbEnc // サムネイルタイル用キャッシュ (LRU)
	thumbOrder  []string
	thumbBusy   map[string]bool
	thumbLatest map[string]bool // 現在見えているサムネイル key 集合 (画面外は処理スキップ)

	mu     sync.Mutex
	latest string          // 最後に求めた plan.key (古くなった作業は捨てる)
	wanted map[string]bool // ビューアで今の 1 枚と先読みする画像の plan.key
}

type imgEnc struct {
	seq string // Kitty graphics のデータの送信 (kittyUpload。置く命令は描画の行に入れる)
	err string
}

type imgMsg struct {
	key  string
	seq  string
	err  string
	skip bool // 選び直されたので作らなかった
}

type thumbEnc struct {
	b64  string // base64 エンコード済み PNG
	c, r int    // 占有セルサイズ
	err  string
}

type thumbImgMsg struct {
	key  string
	b64  string
	c, r int
	err  string
	skip bool
}

const (
	maxImgCache   = 24
	maxThumbCache = 512
)

// 今の 1 枚のデコード・縮小は同時に 1 つだけ動かす (速く選び直したときにメモリを使いすぎないため)。
// 先読みとサムネイルは別の枠を使う (imgload.go)
var imgGate = newPixelGate(1, 64e6)

func newKittyState(out *termOut, id, cw, ch int, dark bool) *kittyState {
	bg := parseHex(latte.Base)
	if dark {
		bg = parseHex(mocha.Base)
	}
	return &kittyState{
		out:         out,
		id:          id,
		cw:          cw,
		ch:          ch,
		bg:          bg,
		enc:         map[string]*imgEnc{},
		busy:        map[string]bool{},
		thumbs:      map[string]*thumbEnc{},
		thumbBusy:   map[string]bool{},
		thumbLatest: map[string]bool{},
	}
}

func (k *kittyState) putThumb(key string, e *thumbEnc) {
	if k.thumbs == nil {
		k.thumbs = map[string]*thumbEnc{}
	}
	if _, ok := k.thumbs[key]; !ok {
		k.thumbOrder = append(k.thumbOrder, key)
	}
	k.thumbs[key] = e
	for len(k.thumbOrder) > maxThumbCache {
		delete(k.thumbs, k.thumbOrder[0])
		k.thumbOrder = k.thumbOrder[1:]
	}
}

func (k *kittyState) put(key string, e *imgEnc) {
	if _, ok := k.enc[key]; !ok {
		k.order = append(k.order, key)
	}
	k.enc[key] = e
	for len(k.order) > maxImgCache {
		delete(k.enc, k.order[0])
		k.order = k.order[1:]
	}
}

// previewSize はプレビュー欄の幅と高さ (View と同じ割り付け)
func (m *model) previewSize() (int, int) {
	if m.mode == ModeImageViewer {
		// 画像のビューアは、画像を選んだ側の一覧のペインの中 (見出しの 1 行を除く)
		w, h := m.imageViewerRect()
		return w, max(h-1, 3)
	}
	if m.layout == LayoutWidePreview {
		lw := max(24, m.w*38/100)
		if lw >= m.w-16 {
			lw = m.w / 2
		}
		return max(m.w-lw-1, 10), m.bodyH()
	}
	if m.layout == LayoutFileListOnly {
		return 0, 0
	}
	if m.sideColumn() {
		if !m.appCfg.Layout.ShowPreview {
			return 0, 0
		}
		pvH, _ := m.sideSplit(m.bodyH())
		return m.sideWidth(), pvH
	}
	bb := m.bottomBarH()
	if bb <= 0 || !m.appCfg.Layout.ShowPreview {
		return 0, 0
	}
	if m.appCfg.Layout.ShowLog && m.w >= 60 {
		lw := m.w / 2
		return max(m.w-lw-1, 10), bb
	}
	return m.w, bb
}

// activePreviewImage は現在のモード・レイアウト・動画タイル設定に応じて表示に使う imgSrc と、
// まだ未生成の別サイズタイル格子がある場合に非同期生成すべき (cols, rows, needLoad) を返す
func (m *model) activePreviewImage(it item, p *preview) (src *imgSrc, needCols, needRows int, needLoad bool) {
	if p == nil || !p.loaded {
		return nil, 0, 0, false
	}
	if !isVideoFile(it.name) {
		return p.img, 0, 0, false
	}
	inViewer := m.mode == ModeImageViewer
	wide := m.layout == LayoutWidePreview
	spec := m.appConfig().Preview.VideoTiles
	cols, rows, enabled := resolveVideoTileGrid(spec, wide, inViewer)
	wantTiles := enabled && (!inViewer || m.iv.VideoTileMode)
	if !wantTiles {
		return p.img, 0, 0, false
	}
	gkey := videoTileGridKey(cols, rows)
	if len(p.vidTiles) > 0 {
		if ts := p.vidTiles[gkey]; ts != nil {
			return ts, cols, rows, false
		}
		// 指定サイズが未生成でも、標準 3x2 等が既にあれば暫定表示しつつ裏で目的サイズを作る
		for _, alt := range p.vidTiles {
			if alt != nil {
				return alt, cols, rows, true
			}
		}
	}
	return p.img, cols, rows, p.img != nil
}

// imagePlan は選んでいる項目の画像を、プレビュー欄の見出しの下にどの大きさで出すか。
// 画像の右端は欄の最後の列にかけない (行末の消去 (EL) が最後の列のセルを消すため)
func (m *model) imagePlan(w, h int) (imgPlan, bool) {
	if m.kit == nil || w <= 4 || h <= 4 {
		return imgPlan{}, false
	}
	var it *item
	if m.mode == ModeImageViewer {
		it = m.iv.current()
	} else {
		it = m.previewItem() // 続けて動かしている間は前に出していた項目 (rdp.go)
	}
	if it == nil {
		return imgPlan{}, false
	}
	p := m.previews[it.key()]
	src, _, _, _ := m.activePreviewImage(*it, p)
	if src == nil {
		return imgPlan{}, false
	}
	top := 0
	if m.mode != ModeImageViewer {
		top = len(m.previewHead(*it, p, w)) + 1 // 見出しと区切り線
		if hasImageMeta(it, p) {
			if m.imageMetaMode() == metaOnly {
				return imgPlan{}, false
			}
			h -= m.metaReserve(it, p, h-top) // 画像の下に情報の場所を残す (imgmeta_view.go)
		}
	}
	if m.mode == ModeImageViewer {
		return m.viewPlan(*src, w, h-top, m.iv.Tx)
	}
	pl, ok := planImage(*src, w-1, h-top, m.kit.cw, m.kit.ch)
	if ok {
		if kb := m.appConfig().Preview.ImageMaxKB; kb > 0 {
			pl.maxBytes = kb << 10
			pl.key += fmt.Sprintf("|max%d", kb)
		}
	}
	return pl, ok
}

// ensureImage は選んでいる画像の、今の欄の大きさの送信のシーケンスが無ければ作り始める。メタ情報も裏で読み始める
func (m *model) ensureImage() tea.Cmd {
	if m.mode == ModeImageViewer && m.iv.ThumbMode {
		return m.ensureThumbnails()
	}
	return tea.Batch(m.ensureImageDraw(), m.ensureMeta())
}

func (m *model) ensureImageDraw() tea.Cmd {
	if m.mode == ModeImageViewer && m.iv.ThumbMode {
		return m.ensureThumbnails()
	}
	if m.ov.kind != ovNone || m.mode == ModeTextViewer || m.mode == ModeLogTask || m.w < 50 || m.h < 14 {
		return nil
	}
	if m.mode != ModeImageViewer && m.imgPreviewOff {
		return nil // 軽い表示: プレビュー欄に画像・動画のコマを出さない (Alt+Shift+I)
	}
	var curIt *item
	if m.mode == ModeImageViewer {
		curIt = m.iv.current()
	} else {
		curIt = m.previewItem()
	}
	var tileCmd tea.Cmd
	if curIt != nil {
		if p := m.previews[curIt.key()]; p != nil && p.loaded {
			_, nc, nr, needLoad := m.activePreviewImage(*curIt, p)
			if needLoad {
				tileCmd = m.startLoadVideoTileSheet(*curIt, nc, nr)
			}
		}
	}
	if m.kit == nil {
		return tileCmd
	}
	w, h := m.previewSize()
	if w <= 4 || h <= 4 {
		return tileCmd
	}
	pl, ok := m.imagePlan(w, h)
	if !ok {
		return tileCmd
	}
	k := m.kit
	k.mu.Lock()
	k.latest = pl.key
	k.mu.Unlock()
	if _, ok := k.enc[pl.key]; ok {
		return tea.Batch(tileCmd, m.prefetchViewer())
	}
	if k.busy[pl.key] {
		return tileCmd
	}
	k.busy[pl.key] = true
	return tea.Batch(tileCmd, k.renderCmd(pl, imgGate))
}

func (m *model) finishImage(msg imgMsg) {
	if m.kit == nil {
		return
	}
	delete(m.kit.busy, msg.key)
	if !msg.skip {
		m.kit.put(msg.key, &imgEnc{seq: msg.seq, err: msg.err})
	}
}

func (m *model) finishThumbImage(msg thumbImgMsg) {
	if m.kit == nil {
		return
	}
	delete(m.kit.thumbBusy, msg.key)
	if !msg.skip {
		m.kit.putThumb(msg.key, &thumbEnc{b64: msg.b64, c: msg.c, r: msg.r, err: msg.err})
	}
}

// ensureThumbnails はサムネイル一覧モードで「見えている範囲だけ」順番に読み込み・縮小 PNG 生成を進める。
// 画像が大量にあっても一度に 1 件ずつ処理し、スクロールアウトしたものはスキップする。
func (m *model) ensureThumbnails() tea.Cmd {
	if m.mode != ModeImageViewer || !m.iv.ThumbMode || m.ov.kind != ovNone || len(m.iv.Items) == 0 {
		return nil
	}
	w, h := m.previewSize()
	if w < 10 || h < 4 {
		return nil
	}
	hasKit := m.kit != nil && m.w >= 40 && m.h >= 12
	geom := thumbGridGeometry(w, h, hasKit)
	m.iv.adjustThumbScroll(geom.Cols, geom.VisRows)
	visStart := m.iv.ThumbScroll * geom.Cols
	visEnd := min(len(m.iv.Items), (m.iv.ThumbScroll+geom.VisRows)*geom.Cols)

	// 1. 見えているタイルのプレビュー (大きさなど) を読み、2. サムネイルを作る (それぞれ thumbWorkers 件まで同時に)
	cmds, loading := m.thumbPreviewLoads(visStart, visEnd, thumbWorkers, false)
	if c := m.ensureMeta(); c != nil { // プレビュー欄に出す、選んでいる画像のメタ情報
		cmds = append(cmds, c)
	}
	if !hasKit || geom.ImgRows <= 0 || geom.InnerW < 2 {
		return tea.Batch(cmds...)
	}
	k := m.kit
	plans, local, ready := m.thumbPlans(visStart, visEnd, geom)
	want := make(map[string]bool, len(plans)*2)
	for _, pl := range plans {
		want[pl.key] = true
	}
	// 3. 見えている分が出そろったら、次の画面のサムネイルを先に作る (手元のファイルだけ。少ない数で)
	var nextPlans []imgPlan
	if thumbNextPage && loading == 0 && ready && m.thumbsDone(plans) {
		pageEnd := min(len(m.iv.Items), visEnd+(visEnd-visStart))
		pc, pl := m.thumbPreviewLoads(visEnd, pageEnd, thumbPrefetchWorkers, true)
		cmds = append(cmds, pc...)
		if pl == 0 {
			var nextLocal []bool
			nextPlans, nextLocal, _ = m.thumbPlans(visEnd, pageEnd, geom)
			for i := range nextPlans {
				if nextLocal[i] {
					want[nextPlans[i].key] = true
				}
			}
			nextPlans = filterPlans(nextPlans, nextLocal)
		}
	}
	k.mu.Lock()
	k.thumbLatest = want
	k.mu.Unlock()
	if k.thumbBusy == nil {
		k.thumbBusy = map[string]bool{}
	}
	cmds = append(cmds, m.thumbRenders(plans, local, thumbWorkers, thumbGate)...)
	if len(nextPlans) > 0 && m.thumbsDone(plans) {
		cmds = append(cmds, m.thumbRenders(nextPlans, nil, thumbPrefetchWorkers, thumbPrefetchGate)...)
	}
	return tea.Batch(cmds...)
}

// thumbNextPage は次の画面のサムネイルを先に作るか (計測で切り替える)
var thumbNextPage = true

// thumbPrefetchWorkers は、次の画面のサムネイルを同時に作る数 (画面の操作を重くしないよう少なく)
const thumbPrefetchWorkers = 2

var thumbPrefetchGate = newPixelGate(thumbPrefetchWorkers, 32e6)

// thumbPreviewLoads は items[from:to] のうち、プレビュー (大きさなど) が無いものを n 件まで読み始める。
// 戻り値の数は、読んでいる途中のもの (始めたものを含む)。onlyLocal なら手元の画像だけ (次の画面の先読み)。
// リモート (ssh)・アーカイブの中 (取り出し) は、ほかの読み込みが無いときに 1 件ずつ
func (m *model) thumbPreviewLoads(from, to, n int, onlyLocal bool) ([]tea.Cmd, int) {
	var cmds []tea.Cmd
	loading := 0
	for i := from; i < to && loading < n; i++ {
		it := m.iv.Items[i]
		if onlyLocal && !canPrefetch(&it) {
			continue
		}
		key := it.key()
		if p := m.previews[key]; p != nil && m.previewFresh(&it, p) {
			continue
		}
		if t0, ok := m.loading[key]; ok && time.Since(t0) < previewTimeout {
			loading++
			continue
		}
		heavy := it.remote() || it.inZip()
		if heavy && loading > 0 {
			break
		}
		loading++
		if heavy {
			loading = n
		}
		m.loading[key] = time.Now()
		if m.ivThumbCancel == nil {
			// ビューアを閉じたとき (cancelPreviewWork) にまとめて取り消す
			m.ivThumbCtx, m.ivThumbCancel = context.WithCancel(context.Background())
		}
		ctx := m.ivThumbCtx
		itemCopy := it
		cfg := m.cfg
		cmds = append(cmds, func() tea.Msg {
			pv := loadPreviewWithContext(ctx, cfg, itemCopy)
			if ctx.Err() == context.Canceled {
				return previewMsg{key: key, canceled: true}
			}
			pv.loaded = true
			pv.at = time.Now()
			return previewMsg{key: key, pv: &pv}
		})
	}
	return cmds, loading
}

// thumbPlans は items[from:to] のサムネイルの計画。local はディスクに保存してよいもの (手元のファイル)。
// ready はどの項目もプレビューを読み終えている
func (m *model) thumbPlans(from, to int, geom thumbLayout) (plans []imgPlan, local []bool, ready bool) {
	ready = true
	for i := from; i < to; i++ {
		it := m.iv.Items[i]
		p := m.previews[it.key()]
		if p == nil || !p.loaded {
			ready = false
			continue
		}
		if p.img == nil {
			continue
		}
		if pl, ok := planImage(*p.img, geom.InnerW, geom.ImgRows, m.kit.cw, m.kit.ch); ok {
			plans = append(plans, pl)
			local = append(local, canPrefetch(&it))
		}
	}
	return plans, local, ready
}

func filterPlans(plans []imgPlan, keep []bool) []imgPlan {
	var out []imgPlan
	for i, pl := range plans {
		if keep[i] {
			out = append(out, pl)
		}
	}
	return out
}

// thumbsDone は plans のサムネイルがどれも出来ている
func (m *model) thumbsDone(plans []imgPlan) bool {
	for _, pl := range plans {
		if _, ok := m.kit.thumbs[pl.key]; !ok {
			return false
		}
	}
	return true
}

// thumbRenders は、まだ無いサムネイルを n 枚まで作り始める。local[i] (nil はすべて) のものはディスクに保存する (thumb_disk.go)
func (m *model) thumbRenders(plans []imgPlan, local []bool, n int, gate *pixelGate) []tea.Cmd {
	k := m.kit
	var cmds []tea.Cmd
	rendering := 0
	for i, pl := range plans {
		if rendering >= n {
			break
		}
		if _, ok := k.thumbs[pl.key]; ok {
			continue
		}
		rendering++
		if k.thumbBusy[pl.key] {
			continue
		}
		k.thumbBusy[pl.key] = true
		bg := k.bg
		planCopy := pl
		disk := local == nil || local[i]
		cmds = append(cmds, func() tea.Msg {
			key := planCopy.key
			var dkey string
			if disk {
				if dk, ok := thumbDiskKey(planCopy, bg); ok {
					dkey = dk
					if png, ok := thumbDisk.load(dk); ok {
						return thumbImgMsg{key: key, b64: base64.StdEncoding.EncodeToString(png), c: planCopy.c, r: planCopy.r}
					}
				}
			}
			release := gate.acquire(planCopy.src.w * planCopy.src.h)
			defer release()
			k.mu.Lock()
			stillWanted := k.thumbLatest[key]
			k.mu.Unlock()
			if !stillWanted {
				return thumbImgMsg{key: key, skip: true}
			}
			png, err := renderImage(planCopy, bg)
			if err != nil {
				return thumbImgMsg{key: key, err: err.Error()}
			}
			if dkey != "" {
				thumbDisk.save(dkey, png)
			}
			return thumbImgMsg{key: key, b64: base64.StdEncoding.EncodeToString(png), c: planCopy.c, r: planCopy.r}
		})
	}
	return cmds
}

// imageBody はプレビュー欄の見出しより下の行 (幅 w)。画像を出せたら shown が true で、画像の行は
// 「(1 行目だけ送信のシーケンス) + 画像の幅だけカーソルを進める + 残りの空白」にする。
// 画像の下のセルには文字を書かない (書くと 端末によっては画像が欠ける)。
// exact は fit を通さずにそのまま使う行 (カーソルを進める分は幅に数えられないため)
func (m *model) imageBody(pl imgPlan, w int) (lines []string, exact []bool, shown bool, note string) {
	e := m.kit.enc[pl.key]
	switch {
	case e == nil:
		return nil, nil, false, "画像を準備中…"
	case e.err != "":
		return nil, nil, false, e.err + "。Enter で OS のアプリで開く"
	}
	pad := strings.Repeat(" ", w-pl.c)
	adv := fmt.Sprintf("\x1b[%dC", pl.c)
	// データは termOut が 1 度だけ送る。行には置く命令だけを入れる (kitty.go の冒頭)
	m.frameUploadKey, m.frameUpload = pl.key, e.seq
	for i := 0; i < pl.r; i++ {
		l := adv + pad
		if i == 0 {
			l = kittyPlace(m.kit.id, pl.c, pl.r, imageZ(pl.key)) + l
		}
		lines = append(lines, l)
		exact = append(exact, true)
	}
	return lines, exact, true, ""
}
