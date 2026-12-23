package main

// イメージビューアの拡大/縮小・パン・回転/反転/グレースケール (EXIF Orientation 対応)、
// dHash による類似画像並び替え、Windows CF_DIB クリップボードデータ生成

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"io"
	"math"
	"math/bits"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"golang.org/x/image/draw"
)

const (
	minViewerZoom = 0.05
	maxViewerZoom = 8.0
	zoomStepRatio = 1.25
)

// imageViewTransform はイメージビューアの表示変換状態 (元ファイルは書き換えない)。
// 幾何変換の正規形: まず左右反転 (FlipH) し、次に時計回り RotDeg 度 (0/90/180/270) 回転する。
type imageViewTransform struct {
	Zoom   float64 // 0 は画面フィット (FittedSize)、1.0 は等倍 (EqualSize)
	PanX   float64 // 変換済み画像座標での表示中心 X オフセット
	PanY   float64 // 変換済み画像座標での表示中心 Y オフセット
	RotDeg int     // 0, 90, 180, 270 (時計回り)
	FlipH  bool
	Gray   bool
}

func (t imageViewTransform) isIdentity() bool {
	return t.Zoom <= 0 && t.PanX == 0 && t.PanY == 0 && t.RotDeg == 0 && !t.FlipH && !t.Gray
}

func (t imageViewTransform) normRot() int {
	r := t.RotDeg % 360
	if r < 0 {
		r += 360
	}
	return r
}

func (t *imageViewTransform) rotateRight() {
	t.RotDeg = (t.normRot() + 90) % 360
	t.PanX, t.PanY = -t.PanY, t.PanX
}

func (t *imageViewTransform) rotateLeft() {
	t.RotDeg = (t.normRot() + 270) % 360
	t.PanX, t.PanY = t.PanY, -t.PanX
}

func (t *imageViewTransform) flipHorz() {
	r := t.normRot()
	t.FlipH = !t.FlipH
	t.RotDeg = (360 - r) % 360
	t.PanX = -t.PanX
}

func (t *imageViewTransform) flipVert() {
	r := t.normRot()
	t.FlipH = !t.FlipH
	t.RotDeg = (540 - r) % 360
	t.PanY = -t.PanY
}

func (t *imageViewTransform) toggleGray() {
	t.Gray = !t.Gray
}

func (t *imageViewTransform) resetView() {
	t.Zoom = 0
	t.PanX = 0
	t.PanY = 0
	t.RotDeg = 0
	t.FlipH = false
	t.Gray = false
}

// clampViewerZoom は表示倍率を許容範囲へ丸める
func clampViewerZoom(z float64) float64 {
	if z < minViewerZoom {
		return minViewerZoom
	}
	if z > maxViewerZoom {
		return maxViewerZoom
	}
	return z
}

// transformedDims は回転後の画像寸法 (表示ピクセル基準) を返す
func transformedDims(w, h, rotDeg int) (int, int) {
	if rotDeg == 90 || rotDeg == 270 {
		return h, w
	}
	return w, h
}

// fitScaleForViewport は画像を枠内に収める倍率を返す。縦横比を保ち、縦か横が枠いっぱいになるまで広げる
// (小さい画像も拡大する)。プレビュー欄 (planImage) は縮めるだけ
func fitScaleForViewport(dispW, dispH, vpW, vpH int) float64 {
	if dispW <= 0 || dispH <= 0 || vpW <= 0 || vpH <= 0 {
		return 1.0
	}
	s := min(float64(vpW)/float64(dispW), float64(vpH)/float64(dispH))
	if s <= 0 {
		return minViewerZoom
	}
	return s
}

// viewerImgPlan は拡大・パン・回転・反転・グレースケールを含む描画計画
type viewerImgPlan struct {
	key        string
	src        imgSrc
	tx         imageViewTransform
	dispW      int             // EXIF+回転後の画像幅
	dispH      int             // EXIF+回転後の画像高さ
	scale      float64         // 適用する表示倍率
	cropRect   image.Rectangle // 変換済み画像座標で切り出す範囲
	tw, th     int             // 出力ピクセル幅・高さ
	c, r       int             // 占めるセル数
	cw, ch     int             // セルのピクセルサイズ
	panX, panY float64         // 範囲クランプ後のパン量
}

// planImageView は現在のビューア変換状態から描画計画とクランプ後のパン量を計算する
func planImageView(src imgSrc, cols, rows, cw, ch int, tx imageViewTransform) (viewerImgPlan, bool) {
	if src.err != "" || src.w <= 0 || src.h <= 0 || cols < 2 || rows < 1 || cw <= 0 || ch <= 0 {
		return viewerImgPlan{}, false
	}
	rot := tx.normRot()
	dispW, dispH := transformedDims(src.w, src.h, rot)
	vpW, vpH := cols*cw, rows*ch
	scale := tx.Zoom
	if scale <= 0 {
		scale = fitScaleForViewport(dispW, dispH, vpW, vpH)
	} else {
		scale = clampViewerZoom(scale)
	}

	scaledW := max(1, int(math.Round(float64(dispW)*scale)))
	scaledH := max(1, int(math.Round(float64(dispH)*scale)))
	tw := min(vpW, scaledW)
	th := min(vpH, scaledH)

	// 表示領域 (tw x th) に対応する変換済み画像の切り出し幅・高さ
	sw := float64(tw) / scale
	sh := float64(th) / scale
	if sw > float64(dispW) {
		sw = float64(dispW)
	}
	if sh > float64(dispH) {
		sh = float64(dispH)
	}
	maxPanX := max(0.0, (float64(dispW)-sw)/2.0)
	maxPanY := max(0.0, (float64(dispH)-sh)/2.0)
	panX := clampFloat(tx.PanX, -maxPanX, maxPanX)
	panY := clampFloat(tx.PanY, -maxPanY, maxPanY)
	if maxPanX == 0 {
		panX = 0
	}
	if maxPanY == 0 {
		panY = 0
	}

	cx := float64(dispW)/2.0 + panX
	cy := float64(dispH)/2.0 + panY
	x0 := int(math.Floor(cx - sw/2.0))
	y0 := int(math.Floor(cy - sh/2.0))
	x1 := int(math.Ceil(cx + sw/2.0))
	y1 := int(math.Ceil(cy + sh/2.0))
	if x0 < 0 {
		x1 = min(dispW, x1-x0)
		x0 = 0
	}
	if y0 < 0 {
		y1 = min(dispH, y1-y0)
		y0 = 0
	}
	if x1 > dispW {
		x0 = max(0, x0-(x1-dispW))
		x1 = dispW
	}
	if y1 > dispH {
		y0 = max(0, y0-(y1-dispH))
		y1 = dispH
	}
	if x1 <= x0 {
		x1 = min(dispW, x0+1)
	}
	if y1 <= y0 {
		y1 = min(dispH, y0+1)
	}

	c := min((tw+cw-1)/cw, cols)
	r := min((th+ch-1)/ch, rows)
	crop := image.Rect(x0, y0, x1, y1)

	txNorm := tx
	txNorm.RotDeg = rot
	txNorm.Zoom = scale
	txNorm.PanX = panX
	txNorm.PanY = panY
	key := fmt.Sprintf("v7|%s|%s|%dx%d|rot=%d|fh=%t|g=%t|z=%.4f|crop=%d,%d-%d,%d|%dx%d|%dx%d",
		src.path, src.stamp, dispW, dispH, rot, tx.FlipH, tx.Gray, scale,
		crop.Min.X, crop.Min.Y, crop.Max.X, crop.Max.Y, c, r, cw, ch)

	return viewerImgPlan{
		key:      key,
		src:      src,
		tx:       txNorm,
		dispW:    dispW,
		dispH:    dispH,
		scale:    scale,
		cropRect: crop,
		tw:       tw,
		th:       th,
		c:        c,
		r:        r,
		cw:       cw,
		ch:       ch,
		panX:     panX,
		panY:     panY,
	}, true
}

func clampFloat(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// renderImageView は画像をデコードし、EXIF 補正・幾何変換・切り出し・縮小・グレースケール化して PNG を返す
func renderImageView(p viewerImgPlan, bg color.Color) ([]byte, error) {
	img, err := viewDecoded.get(p.src, viewNeedScale(p))
	if err != nil {
		return nil, err
	}
	return encodeRGB(viewCanvas(img, p, bg)), nil
}

// viewCanvas は読み込んだ画像から、ビューアの欄の画素 (EXIF の向き・切り出し・回転と反転・拡大縮小・白黒) を作る
func viewCanvas(img image.Image, p viewerImgPlan, bg color.Color) *image.RGBA {
	cv := image.NewRGBA(image.Rect(0, 0, p.c*p.cw, p.r*p.ch))
	draw.Draw(cv, cv.Bounds(), image.NewUniform(bg), image.Point{}, draw.Src)
	dst := image.Rect(0, 0, p.tw, p.th)
	o := exifOrientation(p.src.orient).then(newOrientation(p.tx.RotDeg, p.tx.FlipH))
	drawScaled(cv, dst, img, o, p.cropRect, p.dispW, p.dispH)
	if p.tx.Gray {
		applyGrayscaleRect(cv, dst)
	}
	return cv
}

// cropAndTransformImage は変換後座標の矩形 crop に該当する画素だけを直接取り出す。
// 高倍率ズーム時でも変換済み全体画像分の巨大な一時メモリを確保せずに済む
func cropAndTransformImage(src image.Image, rotDeg int, flipH bool, crop image.Rectangle) *image.NRGBA {
	b := src.Bounds()
	sw, sh := b.Dx(), b.Dy()
	rot := rotDeg % 360
	if rot < 0 {
		rot += 360
	}
	cw, ch := crop.Dx(), crop.Dy()
	out := image.NewNRGBA(image.Rect(0, 0, cw, ch))
	if sw <= 0 || sh <= 0 || cw <= 0 || ch <= 0 {
		return out
	}

	// 高速経路: NRGBA / RGBA / YCbCr / Paletted でも image.Image.At / NRGBA 直接読みを分岐
	nrgbaSrc, isNRGBA := src.(*image.NRGBA)
	rgbaSrc, isRGBA := src.(*image.RGBA)

	for dy := 0; dy < ch; dy++ {
		ty := crop.Min.Y + dy
		for dx := 0; dx < cw; dx++ {
			tx := crop.Min.X + dx
			var fx, fy int
			switch rot {
			case 90:
				fx = ty
				fy = sh - 1 - tx
			case 180:
				fx = sw - 1 - tx
				fy = sh - 1 - ty
			case 270:
				fx = sw - 1 - ty
				fy = tx
			default: // 0
				fx = tx
				fy = ty
			}
			if flipH {
				fx = sw - 1 - fx
			}
			if fx < 0 || fx >= sw || fy < 0 || fy >= sh {
				continue
			}
			sx, sy := b.Min.X+fx, b.Min.Y+fy
			dstOff := dy*out.Stride + dx*4
			switch {
			case isNRGBA:
				sOff := (sy-nrgbaSrc.Rect.Min.Y)*nrgbaSrc.Stride + (sx-nrgbaSrc.Rect.Min.X)*4
				copy(out.Pix[dstOff:dstOff+4], nrgbaSrc.Pix[sOff:sOff+4])
			case isRGBA:
				sOff := (sy-rgbaSrc.Rect.Min.Y)*rgbaSrc.Stride + (sx-rgbaSrc.Rect.Min.X)*4
				c := color.NRGBAModel.Convert(rgbaSrc.RGBAAt(sx, sy)).(color.NRGBA)
				out.Pix[dstOff+0] = c.R
				out.Pix[dstOff+1] = c.G
				out.Pix[dstOff+2] = c.B
				out.Pix[dstOff+3] = c.A
				_ = sOff
			default:
				c := color.NRGBAModel.Convert(src.At(sx, sy)).(color.NRGBA)
				out.Pix[dstOff+0] = c.R
				out.Pix[dstOff+1] = c.G
				out.Pix[dstOff+2] = c.B
				out.Pix[dstOff+3] = c.A
			}
		}
	}
	return out
}

// applyGrayscaleRect は指定範囲のピクセルを輝度ベースのグレースケールに変換する
func applyGrayscaleRect(img *image.RGBA, r image.Rectangle) {
	r = r.Intersect(img.Bounds())
	for y := r.Min.Y; y < r.Max.Y; y++ {
		off := (y-img.Rect.Min.Y)*img.Stride + (r.Min.X-img.Rect.Min.X)*4
		for x := r.Min.X; x < r.Max.X; x++ {
			rr := uint32(img.Pix[off+0])
			gg := uint32(img.Pix[off+1])
			bb := uint32(img.Pix[off+2])
			lum := uint8((19595*rr + 38470*gg + 7471*bb + (1 << 15)) >> 16)
			img.Pix[off+0] = lum
			img.Pix[off+1] = lum
			img.Pix[off+2] = lum
			off += 4
		}
	}
}

// exifOrientationToTransform は EXIF Orientation (1..8) を (rotDeg, flipH) へ変換する
func exifOrientationToTransform(orient int) (int, bool) {
	switch orient {
	case 2:
		return 0, true
	case 3:
		return 180, false
	case 4:
		return 180, true
	case 5:
		return 270, true
	case 6:
		return 90, false
	case 7:
		return 90, true
	case 8:
		return 270, false
	default:
		return 0, false
	}
}

// applyExifOrientation は EXIF Orientation (1..8) に従って画像を正立させる
func applyExifOrientation(img image.Image, orient int) image.Image {
	if orient <= 1 || orient > 8 {
		return img
	}
	rot, flipH := exifOrientationToTransform(orient)
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	dw, dh := transformedDims(w, h, rot)
	return cropAndTransformImage(img, rot, flipH, image.Rect(0, 0, dw, dh))
}

// readJPEGExifOrientation は JPEG の APP1 Exif セグメントから Orientation タグ (1..8) を読む
func readJPEGExifOrientation(r io.Reader) int {
	var hdr [2]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil || hdr[0] != 0xFF || hdr[1] != 0xD8 {
		return 1
	}
	for {
		var marker [2]byte
		if _, err := io.ReadFull(r, marker[:]); err != nil {
			return 1
		}
		for marker[0] != 0xFF {
			marker[0] = marker[1]
			if _, err := io.ReadFull(r, marker[1:2]); err != nil {
				return 1
			}
		}
		for marker[1] == 0xFF {
			if _, err := io.ReadFull(r, marker[1:2]); err != nil {
				return 1
			}
		}
		tag := marker[1]
		if tag == 0xDA || tag == 0xD9 { // SOS / EOI
			return 1
		}
		if tag == 0x00 || tag == 0x01 || (tag >= 0xD0 && tag <= 0xD7) {
			continue
		}
		var lenBuf [2]byte
		if _, err := io.ReadFull(r, lenBuf[:]); err != nil {
			return 1
		}
		segLen := int(binary.BigEndian.Uint16(lenBuf[:]))
		if segLen < 2 {
			return 1
		}
		payloadLen := segLen - 2
		if tag == 0xE1 { // APP1
			readLen := payloadLen
			if readLen > 64*1024 {
				readLen = 64 * 1024
			}
			buf := make([]byte, readLen)
			if _, err := io.ReadFull(r, buf); err != nil {
				return 1
			}
			if bytes.HasPrefix(buf, []byte("Exif\x00\x00")) {
				if o := parseTIFFExifOrientation(buf[6:]); o >= 1 && o <= 8 {
					return o
				}
			}
			if payloadLen > readLen {
				if _, err := io.CopyN(io.Discard, r, int64(payloadLen-readLen)); err != nil {
					return 1
				}
			}
			continue
		}
		if _, err := io.CopyN(io.Discard, r, int64(payloadLen)); err != nil {
			return 1
		}
	}
}

func parseTIFFExifOrientation(tiff []byte) int {
	if len(tiff) < 8 {
		return 1
	}
	var bo binary.ByteOrder
	switch string(tiff[:2]) {
	case "II":
		bo = binary.LittleEndian
	case "MM":
		bo = binary.BigEndian
	default:
		return 1
	}
	if bo.Uint16(tiff[2:4]) != 0x002A {
		return 1
	}
	ifdOff := int(bo.Uint32(tiff[4:8]))
	if ifdOff < 8 || ifdOff+2 > len(tiff) {
		return 1
	}
	entries := int(bo.Uint16(tiff[ifdOff : ifdOff+2]))
	pos := ifdOff + 2
	for i := 0; i < entries; i++ {
		if pos+12 > len(tiff) {
			break
		}
		tag := bo.Uint16(tiff[pos : pos+2])
		typ := bo.Uint16(tiff[pos+2 : pos+4])
		cnt := bo.Uint32(tiff[pos+4 : pos+8])
		if tag == 0x0112 && typ == 3 && cnt == 1 {
			val := int(bo.Uint16(tiff[pos+8 : pos+10]))
			if val >= 1 && val <= 8 {
				return val
			}
			return 1
		}
		pos += 12
	}
	return 1
}

// --- dHash による類似画像並び替え ---

type dHashCacheEntry struct {
	stamp string
	hash  uint64
}

var (
	dHashMu    sync.Mutex
	dHashCache = make(map[string]dHashCacheEntry)
)

// computeImageDHashFromImage は 9x8 グレースケール差分ハッシュ (dHash 64bit) を計算する
func computeImageDHashFromImage(img image.Image) uint64 {
	small := image.NewRGBA(image.Rect(0, 0, 9, 8))
	draw.BiLinear.Scale(small, small.Bounds(), img, img.Bounds(), draw.Src, nil)
	var lum [8][9]uint32
	for y := 0; y < 8; y++ {
		for x := 0; x < 9; x++ {
			off := y*small.Stride + x*4
			r := uint32(small.Pix[off+0])
			g := uint32(small.Pix[off+1])
			b := uint32(small.Pix[off+2])
			lum[y][x] = 19595*r + 38470*g + 7471*b
		}
	}
	var h uint64
	var bit uint
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			if lum[y][x] > lum[y][x+1] {
				h |= 1 << bit
			}
			bit++
		}
	}
	return h
}

// computeLocalImageDHash はローカル画像ファイルの dHash を返す (キャッシュ付き)
func computeLocalImageDHash(path string) (uint64, bool) {
	st, err := os.Stat(path)
	if err != nil || st.IsDir() || st.Size() <= 0 || st.Size() > maxImageBytes {
		return 0, false
	}
	stamp := fmt.Sprintf("%d|%d", st.Size(), st.ModTime().UnixNano())
	dHashMu.Lock()
	if ent, ok := dHashCache[path]; ok && ent.stamp == stamp {
		dHashMu.Unlock()
		return ent.hash, true
	}
	dHashMu.Unlock()

	src := probeImage(path)
	if src.err != "" {
		return 0, false
	}
	f, err := os.Open(path)
	if err != nil {
		return 0, false
	}
	defer f.Close()
	img, err := decodeImageChecked(f) // 寸法が大きすぎる画像は読まない
	if err != nil {
		return 0, false
	}
	img = applyExifOrientation(img, src.orient)
	h := computeImageDHashFromImage(img)

	dHashMu.Lock()
	if len(dHashCache) >= 4096 {
		dHashCache = make(map[string]dHashCacheEntry)
	}
	dHashCache[path] = dHashCacheEntry{stamp: stamp, hash: h}
	dHashMu.Unlock()
	return h, true
}

func dHashDistance(a, b uint64) int {
	return bits.OnesCount64(a ^ b)
}

// itemLocalImagePath はアイテムをローカル実体ファイルとしてハッシュ計算できる場合にパスを返す
func itemLocalImagePath(it item) (string, bool) {
	if it.kind != itFile || it.name == ".." || it.remote() || it.inZip() || !isImageFile(it.name) {
		return "", false
	}
	return filepath.FromSlash(it.path), true
}

// sortItemsBySimilarity は refPath を基準に items を dHash ハミング距離昇順へ安定ソートする。
// 各項目の距離マップと画像件数を返す
func sortItemsBySimilarity(items []item, ref item) (sorted []item, dists map[string]int, scoredCount int, err error) {
	refPath, ok := itemLocalImagePath(ref)
	if !ok {
		return nil, nil, 0, errors.New("基準項目がローカル画像ではありません")
	}
	refHash, ok := computeLocalImageDHash(refPath)
	if !ok {
		return nil, nil, 0, errors.New("基準画像をデコードできません")
	}
	type scoredItem struct {
		it      item
		origIdx int
		isRef   bool
		hasHash bool
		dist    int
	}
	list := make([]scoredItem, len(items))
	dists = make(map[string]int)
	for i, it := range items {
		s := scoredItem{it: it, origIdx: i, isRef: it.path == ref.path}
		if lp, ok := itemLocalImagePath(it); ok {
			if h, hok := computeLocalImageDHash(lp); hok {
				s.hasHash = true
				s.dist = dHashDistance(refHash, h)
				dists[it.path] = s.dist
				scoredCount++
			}
		}
		list[i] = s
	}
	sort.SliceStable(list, func(i, j int) bool {
		a, b := list[i], list[j]
		if a.isRef != b.isRef {
			return a.isRef
		}
		if a.hasHash != b.hasHash {
			return a.hasHash
		}
		if !a.hasHash {
			return a.origIdx < b.origIdx
		}
		if a.dist != b.dist {
			return a.dist < b.dist
		}
		return naturalLess(a.it.name, b.it.name)
	})
	sorted = make([]item, len(list))
	for i, s := range list {
		sorted[i] = s.it
	}
	return sorted, dists, scoredCount, nil
}

// --- Windows CF_DIB (DIB クリップボード) 生成 ---

// buildCFDIB は image.Image から Windows CF_DIB 形式 (BITMAPINFOHEADER 40byte + 24bit BGR bottom-up) を構築する。
// 透過ピクセルは白背景へ合成する
func buildCFDIB(img image.Image) ([]byte, error) {
	if img == nil {
		return nil, errors.New("画像が空です")
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return nil, errors.New("画像サイズが 0 です")
	}
	if float64(w)*float64(h) > maxImagePixels {
		return nil, fmt.Errorf("画像が大きすぎます (%dx%d)", w, h)
	}
	const hdrSize = 40
	stride := (w*3 + 3) &^ 3
	imgBytes := stride * h
	buf := make([]byte, hdrSize+imgBytes)

	binary.LittleEndian.PutUint32(buf[0:4], hdrSize)
	binary.LittleEndian.PutUint32(buf[4:8], uint32(int32(w)))
	binary.LittleEndian.PutUint32(buf[8:12], uint32(int32(h))) // 正の高さ = bottom-up DIB
	binary.LittleEndian.PutUint16(buf[12:14], 1)               // biPlanes
	binary.LittleEndian.PutUint16(buf[14:16], 24)              // biBitCount
	binary.LittleEndian.PutUint32(buf[16:20], 0)               // BI_RGB
	binary.LittleEndian.PutUint32(buf[20:24], uint32(imgBytes))

	for row := 0; row < h; row++ {
		srcY := b.Min.Y + (h - 1 - row)
		dstOff := hdrSize + row*stride
		for col := 0; col < w; col++ {
			c := color.NRGBAModel.Convert(img.At(b.Min.X+col, srcY)).(color.NRGBA)
			r, g, bl := c.R, c.G, c.B
			if c.A < 255 {
				a := uint16(c.A)
				inv := 255 - a
				r = uint8((uint16(r)*a + 255*inv + 127) / 255)
				g = uint8((uint16(g)*a + 255*inv + 127) / 255)
				bl = uint8((uint16(bl)*a + 255*inv + 127) / 255)
			}
			buf[dstOff+col*3+0] = bl
			buf[dstOff+col*3+1] = g
			buf[dstOff+col*3+2] = r
		}
	}
	return buf, nil
}

// loadOrientedLocalImage はローカル画像ファイルを読み込み EXIF Orientation 補正を適用する
func loadOrientedLocalImage(path string) (image.Image, error) {
	src := probeImage(path)
	if src.err != "" {
		return nil, errors.New(src.err)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	img, err := decodeImageChecked(f) // 寸法が大きすぎる画像は読まない
	if err != nil {
		return nil, err
	}
	return applyExifOrientation(img, src.orient), nil
}

// copyLocalImageToClipboard はローカル画像をクリップボードにコピーする (Windows のみ CF_DIB、他 OS は ErrUnsupported)
var errImageClipboardUnsupported = errors.New("この環境では画像データのクリップボードコピーに対応していません")

func copyLocalImageToClipboard(path string) error {
	if !clipboardImageSupported() {
		return errImageClipboardUnsupported
	}
	img, err := loadOrientedLocalImage(path)
	if err != nil {
		return err
	}
	dib, err := buildCFDIB(img)
	if err != nil {
		return err
	}
	return writeCFDIBToClipboard(dib)
}

var _ = time.Second
