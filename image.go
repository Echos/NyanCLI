package main

// 画像のプレビュー: デコード (Go の標準の png・jpeg・gif と golang.org/x/image の bmp・webp)、
// プレビュー欄の大きさに合わせた縮小、PNG への書き出し

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	_ "image/gif" // gif は先頭の 1 枚
	_ "image/jpeg"
	_ "image/png"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"

	_ "golang.org/x/image/bmp"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

// 画像として出す拡張子
var imageExt = map[string]bool{".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".bmp": true, ".webp": true}

func isImageFile(name string) bool { return imageExt[strings.ToLower(filepath.Ext(name))] }

const (
	maxImageBytes  = 64 << 20 // これより大きいファイルは画像として読まない
	maxImagePixels = 50e6     // 縦×横がこれより大きい画像は読まない (デコードでメモリを使いすぎないため)
)

// imgSrc は画像のプレビューの元 (手元のファイル。リモートは state/view-cache/ に写したもの)
type imgSrc struct {
	path   string // 手元のパス (OS の区切り)
	w, h   int
	format string
	orient int    // EXIF Orientation (1..8, 0/1 = 向き補正なし)
	stamp  string // 大きさ・更新時刻 (ファイルが変わったら作り直すためのキャッシュのキー)
	err    string // 画像として出せない理由 (出せるときは空)
}

// probeImage は画像の大きさと形式だけを読む (中身はデコードしない)
func probeImage(path string) imgSrc {
	s := imgSrc{path: path}
	f, err := os.Open(path)
	if err != nil {
		s.err = "開けない: " + err.Error()
		return s
	}
	defer f.Close()
	c, format, err := image.DecodeConfig(f)
	if err != nil {
		s.err = "画像として読めない: " + err.Error()
		return s
	}
	s.w, s.h, s.format = c.Width, c.Height, format
	if format == "jpeg" {
		if _, seekErr := f.Seek(0, io.SeekStart); seekErr == nil {
			s.orient = readJPEGExifOrientation(f)
			if s.orient >= 5 && s.orient <= 8 {
				s.w, s.h = s.h, s.w
			}
		}
	}
	switch {
	case s.w <= 0 || s.h <= 0:
		s.err = "大きさが 0 の画像"
	case float64(s.w)*float64(s.h) > maxImagePixels:
		s.err = fmt.Sprintf("大きすぎるので出さない (%dx%d)", s.w, s.h)
	}
	return s
}

// imgPlan は画像をプレビュー欄のどこに・どの大きさで出すか
type imgPlan struct {
	key      string // キャッシュのキー (項目・大きさ)
	src      imgSrc
	tw, th   int            // 縮小後のピクセル数
	c, r     int            // 占めるセルの数
	cw, ch   int            // セルのピクセル数
	view     *viewerImgPlan // nil でないときは I モードの回転/反転/ズーム/切り出し描画
	maxBytes int            // PNG の上限 (0 は上限なし)。超えたら画素を減らして作り直す (端末が c×r セルに拡大する)
}

// planImage は cols×rows セル (1 セル cw×ch ピクセル) の欄に、縦横比を保って収まる大きさを決める。
// 元より大きくはしない
func planImage(src imgSrc, cols, rows, cw, ch int) (imgPlan, bool) {
	if src.err != "" || src.w <= 0 || src.h <= 0 || cols < 2 || rows < 1 || cw <= 0 || ch <= 0 {
		return imgPlan{}, false
	}
	bw, bh := float64(cols*cw), float64(rows*ch)
	s := min(bw/float64(src.w), bh/float64(src.h), 1)
	tw := max(1, min(int(float64(src.w)*s+0.5), cols*cw))
	th := max(1, min(int(float64(src.h)*s+0.5), rows*ch))
	p := imgPlan{src: src, tw: tw, th: th, cw: cw, ch: ch}
	p.c = min((tw+cw-1)/cw, cols)
	p.r = min((th+ch-1)/ch, rows)
	p.key = fmt.Sprintf("%s|%s|%dx%d|%dx%d|%dx%d", src.path, src.stamp, tw, th, p.c, p.r, cw, ch)
	return p, true
}

// renderImageCalls は画像を作った回数 (計測と試験で使う)
var renderImageCalls atomic.Int64

// renderImage はファイルをデコードして縮小し、c×r セル分の背景色の下地 (透明な部分・余白を埋める) に
// 左上を合わせて置いた PNG を返す。下地を不透明にするのは、画像の下に残っている文字が透けて見えないようにするため
func renderImage(p imgPlan, bg color.Color) ([]byte, error) {
	renderImageCalls.Add(1)
	img, err := decodeImage(p.src, max(float64(p.tw)/float64(p.src.w), float64(p.th)/float64(p.src.h)))
	if err != nil {
		return nil, err
	}
	out := encodeRGB(scaleOnto(img, p, bg, 1))
	if p.maxBytes > 0 && len(out) > p.maxBytes {
		// 端末へ送る量を減らす: 画素を減らして作り直す (PNG の大きさは画素の数にほぼ比例する)。1 回で足りなければもう 1 回
		s := 1.0
		for i := 0; i < 2 && len(out) > p.maxBytes; i++ {
			s *= math.Sqrt(float64(p.maxBytes)/float64(len(out))) * 0.95
			out = encodeRGB(scaleOnto(img, p, bg, s))
		}
	}
	return out, nil
}

// scaleOnto は c×r セル分 (の s 倍) の下地に、向き (EXIF) を直して縮小した画像を左上に合わせて置く
func scaleOnto(img image.Image, p imgPlan, bg color.Color, s float64) *image.RGBA {
	sc := func(v int) int { return max(1, int(float64(v)*s+0.5)) }
	cv := image.NewRGBA(image.Rect(0, 0, sc(p.c*p.cw), sc(p.r*p.ch)))
	draw.Draw(cv, cv.Bounds(), image.NewUniform(bg), image.Point{}, draw.Src)
	dst := image.Rect(0, 0, sc(p.tw), sc(p.th))
	drawScaled(cv, dst, img, exifOrientation(p.src.orient), image.Rect(0, 0, p.src.w, p.src.h), p.src.w, p.src.h)
	return cv
}

// encodeRGB は不透明な画像を 8bit RGB の PNG にする。標準の image/png は行ごとに 5 種類のフィルタを試して重いため、
// フィルタを Sub に固定し、zlib は BestSpeed にする
func encodeRGB(img *image.RGBA) []byte {
	w, h := img.Rect.Dx(), img.Rect.Dy()
	stride := w * 3
	raw := make([]byte, h*(stride+1))
	for y := 0; y < h; y++ {
		src := img.Pix[y*img.Stride : y*img.Stride+w*4]
		dst := raw[y*(stride+1) : (y+1)*(stride+1)]
		dst[0] = 1 // Sub
		var pr, pg, pb byte
		for x := 0; x < w; x++ {
			r, g, b := src[x*4], src[x*4+1], src[x*4+2]
			dst[1+x*3], dst[2+x*3], dst[3+x*3] = r-pr, g-pg, b-pb
			pr, pg, pb = r, g, b
		}
	}
	var z bytes.Buffer
	zw, _ := zlib.NewWriterLevel(&z, zlib.BestSpeed)
	zw.Write(raw)
	zw.Close()

	var out bytes.Buffer
	out.Grow(z.Len() + 64)
	out.WriteString("\x89PNG\r\n\x1a\n")
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:], uint32(w))
	binary.BigEndian.PutUint32(ihdr[4:], uint32(h))
	ihdr[8], ihdr[9] = 8, 2 // 8bit RGB
	pngChunk(&out, "IHDR", ihdr)
	pngChunk(&out, "IDAT", z.Bytes())
	pngChunk(&out, "IEND", nil)
	return out.Bytes()
}

func pngChunk(b *bytes.Buffer, tag string, data []byte) {
	var n [4]byte
	binary.BigEndian.PutUint32(n[:], uint32(len(data)))
	b.Write(n[:])
	c := crc32.NewIEEE()
	c.Write([]byte(tag))
	c.Write(data)
	b.WriteString(tag)
	b.Write(data)
	binary.BigEndian.PutUint32(n[:], c.Sum32())
	b.Write(n[:])
}

// parseHex は "#rrggbb" を色にする
func parseHex(s string) color.RGBA {
	var r, g, b uint8
	fmt.Sscanf(strings.TrimPrefix(s, "#"), "%02x%02x%02x", &r, &g, &b)
	return color.RGBA{r, g, b, 255}
}
