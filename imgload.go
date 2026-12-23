package main

// 画像の表示を速くするための、読み込んだ画像の保持・同時に読む量の制限・ビューアの先読み。
//   - ビューアで読み込んだ画像は少しの間持っておく。拡大・移動・回転・大きさの変更で、同じファイルを読み直さない
//     (ビューアを閉じたら捨てる)
//   - ビューアは、今の 1 枚が出たら前後の画像を裏で作っておく (切り替えがすぐになる)
//   - サムネイルは何枚かを同時に作る。大きな画像が重なってメモリを使いすぎないよう、同時に読む画素の数を制限する

import (
	"context"
	"errors"
	"fmt"
	"image"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// ---- 読み込んだ画像の保持 ----

// decodedMaxBytes はビューアが持っておく画像の画素の合計の上限 (超えたら古いものから捨てる。最後の 1 枚は残す)
const decodedMaxBytes = 384 << 20

type decodedEntry struct {
	done  chan struct{} // 読み終わったら閉じる
	base  string        // パスと更新の印 (同じファイルの縮小の段を探す)
	frac  float64       // 元の大きさに対する読んだ大きさ (読み終わるまでは頼んだ段。読んだ大きさはそれ以上)
	img   image.Image
	err   error
	bytes int
}

type decodedCache struct {
	mu    sync.Mutex
	m     map[string]*decodedEntry
	order []string // 使った順 (古いものが先)
	total int
	max   int
}

var viewDecoded = &decodedCache{max: decodedMaxBytes}

// imageDecodes はビューアがファイルを読み込んで画像にした回数 (計測と試験で使う)
var imageDecodes atomic.Int64

func decodeImageFile(path string) (image.Image, error) {
	imageDecodes.Add(1)
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return decodeImageChecked(f)
}

// decodeImageChecked は、先にヘッダーの寸法だけを読み、0 か maxImagePixels を超えるならデコードせずに返す。
// Go の PNG などのデコーダはヘッダーの寸法のとおりに先に画素の領域を取るため、壊れた・悪意のある
// ファイル (100000x100000 と書いた PNG など) をそのまま読むと数十 GB を確保しようとして落ちる
func decodeImageChecked(r io.ReadSeeker) (image.Image, error) {
	c, _, err := image.DecodeConfig(r)
	if err != nil {
		return nil, errors.New("画像として読めない: " + err.Error())
	}
	if c.Width <= 0 || c.Height <= 0 {
		return nil, errors.New("大きさが 0 の画像")
	}
	if float64(c.Width)*float64(c.Height) > maxImagePixels {
		return nil, fmt.Errorf("大きすぎるので読まない (%dx%d)", c.Width, c.Height)
	}
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	img, _, err := image.Decode(r)
	if err != nil {
		return nil, errors.New("画像として読めない: " + err.Error())
	}
	return img, nil
}

// get は画像を、元の大きさの scale 倍以上で返す。持っていなければ読み込む (同じ画像を同時に頼まれたら、1 回だけ読む)。
// 小さく読んだもの (WIC) を持っていても、もっと大きく要るとき (拡大) は読み直す
func (c *decodedCache) get(src imgSrc, scale float64) (image.Image, error) {
	base := src.path + "|" + src.stamp
	level := decodeLevel(src, scale)
	c.mu.Lock()
	for i := len(c.order) - 1; i >= 0; i-- {
		k := c.order[i]
		if e := c.m[k]; e != nil && e.base == base && e.frac >= level {
			c.touch(k)
			c.mu.Unlock()
			<-e.done
			if e.err == nil {
				return e.img, nil
			}
			c.mu.Lock()
			break
		}
	}
	key := fmt.Sprintf("%s|%g", base, level)
	if c.m == nil {
		c.m = map[string]*decodedEntry{}
	}
	c.remove(key)
	e := &decodedEntry{done: make(chan struct{}), base: base, frac: level}
	c.m[key] = e
	c.order = append(c.order, key)
	c.mu.Unlock()

	e.img, e.err = decodeImage(src, scale)
	c.mu.Lock()
	if e.err == nil {
		raw := src.w
		if src.orient >= 5 && src.orient <= 8 {
			raw = src.h
		}
		e.frac = min(1, float64(e.img.Bounds().Dx())/float64(max(1, raw)))
	}
	defer c.mu.Unlock()
	defer close(e.done)
	if c.m[key] != e { // 読んでいる間に捨てられた
		return e.img, e.err
	}
	if e.err != nil {
		c.remove(key)
		return e.img, e.err
	}
	e.bytes = imageBytes(e.img)
	c.total += e.bytes
	for _, k := range slices.Clone(c.order) {
		if c.total <= c.max {
			break
		}
		if k != key && c.m[k].bytes > 0 { // 読み込み中のものは残す
			c.remove(k)
		}
	}
	return e.img, e.err
}

func (c *decodedCache) touch(key string) {
	if i := slices.Index(c.order, key); i >= 0 {
		c.order = append(slices.Delete(c.order, i, i+1), key)
	}
}

func (c *decodedCache) remove(key string) {
	if e := c.m[key]; e != nil {
		c.total -= e.bytes
		delete(c.m, key)
	}
	if i := slices.Index(c.order, key); i >= 0 {
		c.order = slices.Delete(c.order, i, i+1)
	}
}

func (c *decodedCache) clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.m, c.order, c.total = nil, nil, 0
}

// decodeImage は画像を、元の大きさの scale 倍以上で読む。Windows で WIC を使える形式なら縮小しながら読み (img_wic_windows.go)、
// それ以外・失敗したときは Go の復号で元の大きさに読む
func decodeImage(src imgSrc, scale float64) (image.Image, error) {
	if wicEnabled.Load() && float64(src.w)*float64(src.h) >= wicMinPixels && wicFormat(src.format) {
		if img, err := wicDecode(src.path, min(1, scale)); err == nil {
			wicDecodes.Add(1)
			return img, nil
		}
	}
	return decodeImageFile(src.path)
}

var (
	wicEnabled atomic.Bool  // [preview] use_wic (applyImageSettings)
	wicDecodes atomic.Int64 // WIC で読んだ回数 (計測と試験で使う)
)

// wicMinPixels より小さい画像は Go の復号で読む (WIC は呼ぶたびに数ミリ秒の準備がかかり、小さい画像では遅い)
const wicMinPixels = 1e6

// wicFormat は WIC で読む形式 (probeImage の形式の名前)。計測で Go の復号より速かったもの (JPEG・PNG)
func wicFormat(f string) bool { return f == "jpeg" || f == "png" }

// decodeLevel は scale を受けて読む大きさの段 (WIC の JPEG の縮小は 1/8・1/4・1/2。それ以外は元の大きさ)
func decodeLevel(src imgSrc, scale float64) float64 {
	if !wicEnabled.Load() || src.format != "jpeg" || float64(src.w)*float64(src.h) < wicMinPixels {
		return 1
	}
	for _, l := range []float64{0.125, 0.25, 0.5} {
		if l >= scale {
			return l
		}
	}
	return 1
}

// viewNeedScale はビューアの描画に要る、元の画像に対する大きさの割合 (切り出した範囲を出す大きさから)
func viewNeedScale(p viewerImgPlan) float64 {
	cw, ch := p.cropRect.Dx(), p.cropRect.Dy()
	if cw <= 0 || ch <= 0 {
		return 1
	}
	return min(1, max(float64(p.tw)/float64(cw), float64(p.th)/float64(ch)))
}

// imageBytes は画像の画素が使うおおよそのバイト数
func imageBytes(img image.Image) int {
	switch s := img.(type) {
	case *image.YCbCr:
		return len(s.Y) + len(s.Cb) + len(s.Cr)
	case *image.Paletted:
		return len(s.Pix)
	case *image.Gray:
		return len(s.Pix)
	case *image.RGBA64:
		return len(s.Pix)
	case *image.NRGBA64:
		return len(s.Pix)
	}
	b := img.Bounds()
	return b.Dx() * b.Dy() * 4
}

// ---- 同時に読む量の制限 ----

// pixelGate は同時に処理する画像の画素の合計を制限する (1 枚は大きくてもいつでも通す)
type pixelGate struct {
	mu    sync.Mutex
	cond  *sync.Cond
	used  int
	count int
	max   int // 画素の合計の上限
	n     int // 枚数の上限
}

func newPixelGate(n, maxPixels int) *pixelGate {
	g := &pixelGate{n: n, max: maxPixels}
	g.cond = sync.NewCond(&g.mu)
	return g
}

func (g *pixelGate) acquire(px int) (release func()) {
	g.mu.Lock()
	for g.count > 0 && (g.count >= g.n || g.used+px > g.max) {
		g.cond.Wait()
	}
	g.used += px
	g.count++
	g.mu.Unlock()
	return func() {
		g.mu.Lock()
		g.used -= px
		g.count--
		g.mu.Unlock()
		g.cond.Broadcast()
	}
}

// thumbWorkers は同時に作るサムネイルの数
var thumbWorkers = max(2, min(6, runtime.NumCPU()/2))

var (
	thumbGate    = newPixelGate(thumbWorkers, 64e6)
	prefetchGate = newPixelGate(2, 64e6)
)

// ---- ビューアの先読み ----

// viewPlan はビューアの欄 (w×h) に画像を出すときの計画
func (m *model) viewPlan(src imgSrc, w, h int, tx imageViewTransform) (imgPlan, bool) {
	v, ok := planImageView(src, w-1, h, m.kit.cw, m.kit.ch, tx)
	if !ok {
		return imgPlan{}, false
	}
	return imgPlan{key: v.key, src: v.src, tw: v.tw, th: v.th, c: v.c, r: v.r, cw: v.cw, ch: v.ch, view: &v}, true
}

// prefetchOffsets は先に作る画像の、今の画像からの位置 (進んでいる向きを先に)
func prefetchOffsets(dir int) []int {
	if dir < 0 {
		return []int{-1, 1, -2}
	}
	return []int{1, -1, 2}
}

// canPrefetch は先読みしてよい項目か。手元の画像だけ (リモート・アーカイブの中は取り出しに時間がかかり、
// オンラインのみのファイルは読むとダウンロードが走るので、見るときに読む。動画も重いので読まない)
func canPrefetch(it *item) bool {
	return it.kind != itUp && it.kind != itDir && !it.remote() && !it.inZip() && !it.cloudOnly && isImageFile(it.name)
}

// prefetchViewer は、ビューアの今の 1 枚が出ていれば、前後の画像の読み込み (プレビュー) と描画を裏で始める
func (m *model) prefetchViewer() tea.Cmd {
	if m.kit == nil || m.light || m.mode != ModeImageViewer || m.iv.ThumbMode || m.ov.kind != ovNone || m.w < 50 || m.h < 14 {
		return nil
	}
	cur := m.iv.current()
	if cur == nil {
		return nil
	}
	w, h := m.previewSize()
	curPlan, ok := m.imagePlan(w, h)
	if !ok || m.kit.enc[curPlan.key] == nil {
		return nil // 今の 1 枚を先に出す
	}
	k := m.kit
	tx := m.iv.Tx
	tx.resetView()
	n := len(m.iv.Items)
	var cmds []tea.Cmd
	var plans []imgPlan
	seen := map[int]bool{m.iv.Index: true}
	for _, off := range prefetchOffsets(m.iv.dir) {
		i := ((m.iv.Index+off)%n + n) % n
		if seen[i] {
			continue
		}
		seen[i] = true
		it := m.iv.Items[i]
		if !canPrefetch(&it) {
			continue
		}
		key := it.key()
		p := m.previews[key]
		if p == nil || !p.loaded {
			if t, busy := m.loading[key]; !busy || time.Since(t) >= previewTimeout {
				cmds = append(cmds, m.prefetchPreview(key, it))
			}
			continue
		}
		if p.img == nil {
			continue
		}
		if pl, ok := m.viewPlan(*p.img, w, h, tx); ok {
			plans = append(plans, pl)
		}
	}
	k.mu.Lock()
	k.wanted = map[string]bool{curPlan.key: true}
	for _, pl := range plans {
		k.wanted[pl.key] = true
	}
	k.mu.Unlock()
	for _, pl := range plans {
		if _, ok := k.enc[pl.key]; ok || k.busy[pl.key] {
			continue
		}
		k.busy[pl.key] = true
		cmds = append(cmds, k.renderCmd(pl, prefetchGate))
	}
	return tea.Batch(cmds...)
}

// prefetchPreview は先読みする画像のプレビュー (大きさなど) を裏で読む。今の項目の読み込みは取り消さない
func (m *model) prefetchPreview(key string, it item) tea.Cmd {
	m.loading[key] = time.Now()
	cfg := m.cfg
	return func() tea.Msg {
		if localCloudOnly(filepath.FromSlash(it.path), nil) {
			return previewMsg{key: key, canceled: true}
		}
		pv := loadPreviewWithContext(context.Background(), cfg, it)
		pv.loaded = true
		pv.at = time.Now()
		return previewMsg{key: key, pv: &pv}
	}
}

// renderCmd は画像を作って送信のシーケンスにする。作る前に求められなくなっていたら作らない
func (k *kittyState) renderCmd(pl imgPlan, gate *pixelGate) tea.Cmd {
	id, bg := k.id, k.bg
	return func() tea.Msg {
		release := gate.acquire(pl.src.w * pl.src.h)
		defer release()
		k.mu.Lock()
		stale := k.latest != pl.key && !k.wanted[pl.key]
		k.mu.Unlock()
		if stale {
			return imgMsg{key: pl.key, skip: true}
		}
		var (
			png []byte
			err error
		)
		if pl.view != nil {
			png, err = renderImageView(*pl.view, bg)
		} else {
			png, err = renderImage(pl, bg)
		}
		if err != nil {
			return imgMsg{key: pl.key, err: err.Error()}
		}
		return imgMsg{key: pl.key, seq: kittyUpload(png, id)}
	}
}
