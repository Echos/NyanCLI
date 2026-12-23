package main

// 画像の拡大・縮小と向き直し。golang.org/x/image の draw.BiLinear (三角の重み。縮小では元の画素をすべて使う) と
// 同じ計算を、CPU のコアに分けて行う。結果は同じ (丸めの差 1 まで。imgscale_test.go)。
//
// 向き (EXIF の向き・ビューアの回転と反転) は、拡大・縮小したあとの小さい画像に掛ける (三角の重みは左右・上下で
// 対称なので、先に向きを直してから拡大・縮小した場合と同じになる)。

import (
	"image"
	"image/draw"
	"math"
	"runtime"
	"sync"
)

// orientation は「左右反転してから時計回りに rot 度回す」向きの変換 (cropAndTransformImage と同じ順)
type orientation struct {
	flip bool
	rot  int // 0 / 90 / 180 / 270
}

func newOrientation(rot int, flip bool) orientation {
	return orientation{flip: flip, rot: ((rot % 360) + 360) % 360}
}

// exifOrientation は EXIF Orientation (1..8) の向き
func exifOrientation(v int) orientation {
	if v <= 1 || v > 8 {
		return orientation{}
	}
	rot, flip := exifOrientationToTransform(v)
	return newOrientation(rot, flip)
}

// then は o を掛けたあとに b を掛ける向き
func (o orientation) then(b orientation) orientation {
	r := o.rot
	if b.flip {
		r = -r
	}
	return newOrientation(b.rot+r, o.flip != b.flip)
}

func (o orientation) swapped() bool { return o.rot == 90 || o.rot == 270 }

// source は変換後の画素 (x, y) の元の画素。sw・sh は元の大きさ
func (o orientation) source(x, y, sw, sh int) (int, int) {
	var fx, fy int
	switch o.rot {
	case 90:
		fx, fy = y, sh-1-x
	case 180:
		fx, fy = sw-1-x, sh-1-y
	case 270:
		fx, fy = sw-1-y, x
	default:
		fx, fy = x, y
	}
	if o.flip {
		fx = sw - 1 - fx
	}
	return fx, fy
}

// sourceRect は変換後の座標の矩形に当たる、元の座標の矩形
func (o orientation) sourceRect(r image.Rectangle, sw, sh int) image.Rectangle {
	x0, y0 := o.source(r.Min.X, r.Min.Y, sw, sh)
	x1, y1 := o.source(r.Max.X-1, r.Max.Y-1, sw, sh)
	return image.Rect(min(x0, x1), min(y0, y1), max(x0, x1)+1, max(y0, y1)+1)
}

// apply は画像に向きを掛ける (向きが無ければそのまま返す)
func (o orientation) apply(src *image.RGBA) *image.RGBA {
	if o == (orientation{}) {
		return src
	}
	sw, sh := src.Rect.Dx(), src.Rect.Dy()
	dw, dh := sw, sh
	if o.swapped() {
		dw, dh = sh, sw
	}
	out := image.NewRGBA(image.Rect(0, 0, dw, dh))
	parallelRows(dh, func(from, to int) {
		for y := from; y < to; y++ {
			for x := 0; x < dw; x++ {
				fx, fy := o.source(x, y, sw, sh)
				copy(out.Pix[y*out.Stride+x*4:y*out.Stride+x*4+4], src.Pix[fy*src.Stride+fx*4:fy*src.Stride+fx*4+4])
			}
		}
	})
	return out
}

// scaleOriented は src に向き o を掛けた画像の矩形 crop (左上を 0,0 とした座標) を tw×th にした、
// 乗算済みアルファの画像を返す
func scaleOriented(src image.Image, o orientation, crop image.Rectangle, tw, th int) *image.RGBA {
	b := src.Bounds()
	sr := o.sourceRect(crop, b.Dx(), b.Dy()).Add(b.Min).Intersect(b)
	pw, ph := tw, th
	if o.swapped() {
		pw, ph = th, tw
	}
	return o.apply(resample(src, sr, pw, ph))
}

// parallelRows は 0..n の行を CPU の数に分けて並列に処理する。画面の描画とキーの処理が待たされないよう、2 つは残す
func parallelRows(n int, f func(from, to int)) {
	w := min(runtime.GOMAXPROCS(0)-2, n/16+1)
	if w <= 1 {
		f(0, n)
		return
	}
	var wg sync.WaitGroup
	for i := 0; i < w; i++ {
		from, to := n*i/w, n*(i+1)/w
		wg.Add(1)
		go func() {
			defer wg.Done()
			f(from, to)
		}()
	}
	wg.Wait()
}

// scaleDist は拡大・縮小の先の画素 1 つが使う、元の画素の範囲と重み
type scaleDist struct {
	first   []int32 // 先の画素ごとの、元の最初の画素
	weights [][]float32
	widest  int
}

// newScaleDist は x/image の newDistrib (三角の重み) と同じ配分を作る
func newScaleDist(dn, sn int) scaleDist {
	scale := float64(sn) / float64(dn)
	half, argScale := 1.0, 1.0
	if scale > 1 { // 縮小では、元の画素をすべて使うように重みの幅を広げる
		half, argScale = scale, 1/scale
	}
	d := scaleDist{first: make([]int32, dn), weights: make([][]float32, dn)}
	all := make([]float32, 0, dn*(int(2*half)+2))
	for x := 0; x < dn; x++ {
		center := (float64(x)+0.5)*scale - 0.5
		i := max(int(math.Floor(center-half)), 0)
		j := max(min(int(math.Ceil(center+half)), sn), i)
		// 両端の重みが 0 の画素は外す
		for i < j && math.Abs((center-float64(i))*argScale) >= 1 {
			i++
		}
		for j > i && math.Abs((center-float64(j-1))*argScale) >= 1 {
			j--
		}
		total := 0.0
		for c := i; c < j; c++ {
			total += 1 - math.Abs((center-float64(c))*argScale)
		}
		start := len(all)
		for c := i; c < j; c++ {
			all = append(all, float32((1-math.Abs((center-float64(c))*argScale))/total))
		}
		d.first[x] = int32(i)
		d.weights[x] = all[start:len(all):len(all)]
		d.widest = max(d.widest, j-i)
	}
	return d
}

// resample は src の矩形 sr を dw×dh にする。横の拡大・縮小をした行を、縦の重みで足し合わせる。
// 先の行を CPU の数に分け、それぞれが横の処理をした行を使う分だけ持つ (大きな中間の画像を作らない)
func resample(src image.Image, sr image.Rectangle, dw, dh int) *image.RGBA {
	out := image.NewRGBA(image.Rect(0, 0, dw, dh))
	sw, sh := sr.Dx(), sr.Dy()
	if dw <= 0 || dh <= 0 || sw <= 0 || sh <= 0 {
		return out
	}
	hd, vd := newScaleDist(dw, sw), newScaleDist(dh, sh)
	parallelRows(dh, func(from, to int) {
		read := newRowReader(src, sr.Min.X, sw)
		line := make([]float32, sw*4)
		ring := make([][]float32, vd.widest+1) // 横の処理をした行
		have := make([]int, len(ring))
		for i := range ring {
			ring[i], have[i] = make([]float32, dw*4), -1
		}
		acc := make([]float32, dw*4)
		for y := from; y < to; y++ {
			clear(acc)
			first := int(vd.first[y])
			for k, vw := range vd.weights[y] {
				sy := first + k
				slot := sy % len(ring)
				if have[slot] != sy {
					read(sr.Min.Y+sy, line)
					scaleRow(ring[slot], line, hd)
					have[slot] = sy
				}
				for i, v := range ring[slot] {
					acc[i] += v * vw
				}
			}
			dst := out.Pix[y*out.Stride : y*out.Stride+dw*4]
			for i, v := range acc {
				// 16 bit の値を四捨五入してから上位 8 bit にする (x/image と同じ)
				dst[i] = uint8(uint32(min(max(v+0.5, 0), 65535)) >> 8)
			}
		}
	})
	return out
}

func scaleRow(dst, src []float32, d scaleDist) {
	for x, ws := range d.weights {
		var r, g, b, a float32
		o := int(d.first[x]) * 4
		for _, w := range ws {
			p := src[o : o+4 : o+4]
			r += p[0] * w
			g += p[1] * w
			b += p[2] * w
			a += p[3] * w
			o += 4
		}
		q := dst[x*4 : x*4+4 : x*4+4]
		q[0], q[1], q[2], q[3] = r, g, b, a
	}
}

// newRowReader は src の行 y の x0 から w 画素を、乗算済みアルファの 16 bit の値 (RGBA() と同じ) で dst に読む関数
func newRowReader(src image.Image, x0, w int) func(y int, dst []float32) {
	switch s := src.(type) {
	case *image.YCbCr:
		return func(y int, dst []float32) {
			yi := s.YOffset(x0, y)
			for x := 0; x < w; x++ {
				ci := s.COffset(x0+x, y)
				// color.YCbCr.RGBA() と同じ式 (x/image の縮小と同じ精度)
				yy := int32(s.Y[yi+x]) * 0x10101
				cb := int32(s.Cb[ci]) - 128
				cr := int32(s.Cr[ci]) - 128
				r := min(max((yy+91881*cr)>>8, 0), 0xffff)
				g := min(max((yy-22554*cb-46802*cr)>>8, 0), 0xffff)
				b := min(max((yy+116130*cb)>>8, 0), 0xffff)
				p := dst[x*4 : x*4+4 : x*4+4]
				p[0], p[1], p[2], p[3] = float32(r), float32(g), float32(b), 0xffff
			}
		}
	case *image.RGBA:
		return func(y int, dst []float32) {
			o := s.PixOffset(x0, y)
			for i, v := range s.Pix[o : o+w*4] {
				dst[i] = float32(uint32(v) * 0x101)
			}
		}
	case *image.NRGBA:
		return func(y int, dst []float32) {
			o := s.PixOffset(x0, y)
			for x := 0; x < w; x++ {
				p := s.Pix[o+x*4 : o+x*4+4 : o+x*4+4]
				a := uint32(p[3]) * 0x101
				q := dst[x*4 : x*4+4 : x*4+4]
				q[0] = float32(uint32(p[0]) * a / 0xff)
				q[1] = float32(uint32(p[1]) * a / 0xff)
				q[2] = float32(uint32(p[2]) * a / 0xff)
				q[3] = float32(a)
			}
		}
	case *image.Paletted:
		var lut [256][4]float32
		for i, c := range s.Palette {
			if i < len(lut) {
				r, g, b, a := c.RGBA()
				lut[i] = [4]float32{float32(r), float32(g), float32(b), float32(a)}
			}
		}
		return func(y int, dst []float32) {
			o := s.PixOffset(x0, y)
			for x, v := range s.Pix[o : o+w] {
				copy(dst[x*4:x*4+4], lut[v][:])
			}
		}
	case *image.Gray:
		return func(y int, dst []float32) {
			o := s.PixOffset(x0, y)
			for x, v := range s.Pix[o : o+w] {
				g := float32(uint32(v) * 0x101)
				p := dst[x*4 : x*4+4 : x*4+4]
				p[0], p[1], p[2], p[3] = g, g, g, 0xffff
			}
		}
	}
	return func(y int, dst []float32) {
		for x := 0; x < w; x++ {
			r, g, b, a := src.At(x0+x, y).RGBA()
			p := dst[x*4 : x*4+4 : x*4+4]
			p[0], p[1], p[2], p[3] = float32(r), float32(g), float32(b), float32(a)
		}
	}
}

// drawScaled は下地 cv の dst の範囲に、向き o を掛けた img の矩形 crop を拡大・縮小して重ねる。
// crop は向きを掛けた元の大きさ fullW×fullH の座標。img が縮小して読んだもの (WIC) なら、crop をその大きさに合わせる
func drawScaled(cv *image.RGBA, dst image.Rectangle, img image.Image, o orientation, crop image.Rectangle, fullW, fullH int) {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if o.swapped() {
		w, h = h, w
	}
	if fullW > 0 && fullH > 0 && (w != fullW || h != fullH) {
		sx, sy := float64(w)/float64(fullW), float64(h)/float64(fullH)
		crop = image.Rect(int(math.Floor(float64(crop.Min.X)*sx)), int(math.Floor(float64(crop.Min.Y)*sy)),
			int(math.Ceil(float64(crop.Max.X)*sx)), int(math.Ceil(float64(crop.Max.Y)*sy))).Intersect(image.Rect(0, 0, w, h))
		if crop.Empty() {
			return
		}
	}
	if o == (orientation{}) && crop == image.Rect(0, 0, w, h) && w == dst.Dx() && h == dst.Dy() {
		draw.Draw(cv, dst, img, b.Min, draw.Over) // 同じ大きさならそのまま重ねる
		return
	}
	s := scaleOriented(img, o, crop, dst.Dx(), dst.Dy())
	draw.Draw(cv, dst, s, image.Point{}, draw.Over)
}
