//go:build windows

package main

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
)

func withWIC(on bool, f func()) {
	old := wicEnabled.Load()
	wicEnabled.Store(on)
	defer wicEnabled.Store(old)
	f()
}

// 壊れたファイル・画像でないファイルでも落ちない (エラーを返すか、Go の復号に戻る)
func TestWICBrokenFilesDoNotCrash(t *testing.T) {
	dir := t.TempDir()
	var jb, pb bytes.Buffer
	jpeg.Encode(&jb, photoImage(1600, 1000, 3), &jpeg.Options{Quality: 85})
	png.Encode(&pb, photoImage(1600, 1000, 4))
	cases := map[string][]byte{
		"empty.jpg":         {},
		"garbage.jpg":       bytes.Repeat([]byte{0xde, 0xad, 0xbe, 0xef}, 5000),
		"soi-only.jpg":      {0xFF, 0xD8, 0xFF},
		"truncated.jpg":     jb.Bytes()[:jb.Len()/3],
		"header-only.jpg":   jb.Bytes()[:700],
		"bad-middle.jpg":    corrupt(jb.Bytes(), 0x5a),
		"truncated.png":     pb.Bytes()[:pb.Len()/2],
		"bad-crc.png":       corrupt(pb.Bytes(), 0x33),
		"png-sig-only.png":  pb.Bytes()[:8],
		"text.png":          []byte("これは画像ではない"),
		"huge-dims.png":     hugeDimsPNG(),
		"jpeg-named.png":    jb.Bytes(),
		"png-named.jpg":     pb.Bytes(),
		"zero-dims.jpg":     zeroDimsJPEG(jb.Bytes()),
		"many-markers.jpg":  append([]byte{0xFF, 0xD8}, bytes.Repeat([]byte{0xFF, 0xE1, 0x00, 0x02}, 20000)...),
		"truncated-mid.jpg": jb.Bytes()[:jb.Len()-17],
	}
	names := make([]string, 0, len(cases))
	for n := range cases {
		names = append(names, n)
	}
	sort.Strings(names)
	var log strings.Builder
	for _, n := range names {
		p := filepath.Join(dir, n)
		if err := os.WriteFile(p, cases[n], 0o644); err != nil {
			t.Fatal(err)
		}
		for _, sc := range []float64{1, 0.3, 0.1} {
			img, err := wicDecode(p, sc) // 直接
			got := "err"
			if err == nil {
				got = fmt.Sprintf("%v", img.Bounds().Size())
			}
			fmt.Fprintf(&log, "%-18s scale %.1f: WIC %s", n, sc, got)
			withWIC(true, func() {
				src := imgSrc{path: p, w: 1600, h: 1000, format: "jpeg"}
				if strings.HasSuffix(n, ".png") {
					src.format = "png"
				}
				_, err := decodeImage(src, sc) // WIC → Go に戻る経路
				fmt.Fprintf(&log, " / decodeImage err=%v", err != nil)
			})
			_, goErr := decodeImageFile(p)
			fmt.Fprintf(&log, " / Go だけ err=%v\n", goErr != nil)
		}
	}
	// 同時に読んでも落ちない
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			n := names[i%len(names)]
			wicDecode(filepath.Join(dir, n), 0.2)
		}(i)
	}
	wg.Wait()
	t.Log("\n" + log.String())
}

func corrupt(b []byte, v byte) []byte {
	c := append([]byte(nil), b...)
	for i := len(c) / 3; i < len(c)/3+400 && i < len(c); i += 7 {
		c[i] = v
	}
	return c
}

// hugeDimsPNG は 100000x100000 と書いてある PNG の頭 (中身は無い)
func hugeDimsPNG() []byte {
	var b bytes.Buffer
	b.WriteString("\x89PNG\r\n\x1a\n")
	ihdr := []byte{0, 1, 0x86, 0xa0, 0, 1, 0x86, 0xa0, 8, 6, 0, 0, 0}
	pngChunk(&b, "IHDR", ihdr)
	pngChunk(&b, "IDAT", []byte{0x78, 0x9c, 0x03, 0x00, 0x00, 0x00, 0x00, 0x01})
	pngChunk(&b, "IEND", nil)
	return b.Bytes()
}

// zeroDimsJPEG は SOF の幅と高さを 0 にした JPEG
func zeroDimsJPEG(b []byte) []byte {
	c := append([]byte(nil), b...)
	for i := 2; i+9 < len(c); i++ {
		if c[i] == 0xFF && c[i+1] == 0xC0 {
			c[i+5], c[i+6], c[i+7], c[i+8] = 0, 0, 0, 0
			break
		}
	}
	return c
}

type pixDiff struct {
	max      int
	mean     float64
	p99      int
	over8pct float64 // 8 より大きく違う値の割合 (%)
}

func diffPix(a, b *image.RGBA) pixDiff {
	var hist [256]int
	sum := 0
	for i := range a.Pix {
		d := int(a.Pix[i]) - int(b.Pix[i])
		if d < 0 {
			d = -d
		}
		hist[d]++
		sum += d
	}
	n := len(a.Pix)
	r := pixDiff{mean: float64(sum) / float64(n)}
	acc := 0
	for v, c := range hist {
		if c > 0 {
			r.max = v
		}
		acc += c
		if r.p99 == 0 && acc >= n*99/100 {
			r.p99 = v
		}
		if v > 8 {
			r.over8pct += float64(c) * 100 / float64(n)
		}
	}
	return r
}

// WIC で読んだときと Go の復号のときで、出来上がるビューア・サムネイルの画素の差を数値で出す (向き・色・透過)
func TestWICPixelDifference(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, enc func(*os.File) error) string {
		p := filepath.Join(dir, name)
		f, err := os.Create(p)
		if err != nil {
			t.Fatal(err)
		}
		if err := enc(f); err != nil {
			t.Fatal(err)
		}
		f.Close()
		return p
	}
	photo := photoImage(4000, 3000, 11)
	files := []string{
		write("photo.jpg", func(f *os.File) error { return jpeg.Encode(f, photo, &jpeg.Options{Quality: 90}) }),
		write("photo_q60.jpg", func(f *os.File) error { return jpeg.Encode(f, photo, &jpeg.Options{Quality: 60}) }),
		write("small_1200x900.jpg", func(f *os.File) error {
			return jpeg.Encode(f, photoImage(1200, 900, 12), &jpeg.Options{Quality: 90})
		}),
		write("gray.jpg", func(f *os.File) error {
			g := image.NewGray(photo.Bounds())
			for i := range g.Pix {
				g.Pix[i] = photo.Pix[i*4+1]
			}
			return jpeg.Encode(f, g, &jpeg.Options{Quality: 90})
		}),
		write("rot6.jpg", func(f *os.File) error {
			var b bytes.Buffer
			jpeg.Encode(&b, photo, &jpeg.Options{Quality: 90})
			exif := []byte{0xFF, 0xE1, 0, 34, 'E', 'x', 'i', 'f', 0, 0, 'M', 'M', 0, 42, 0, 0, 0, 8, 0, 1, 0x01, 0x12, 0, 3, 0, 0, 0, 1, 0, 6, 0, 0, 0, 0, 0, 0}
			f.Write(b.Bytes()[:2])
			f.Write(exif)
			_, err := f.Write(b.Bytes()[2:])
			return err
		}),
		write("photo.png", func(f *os.File) error { return png.Encode(f, photo) }),
		write("alpha.png", func(f *os.File) error {
			a := image.NewNRGBA(image.Rect(0, 0, 2000, 1500))
			for y := 0; y < 1500; y++ {
				for x := 0; x < 2000; x++ {
					c := photo.RGBAAt(x, y)
					a.SetNRGBA(x, y, color.NRGBA{c.R, c.G, c.B, uint8((x + y) * 255 / 3500)})
				}
			}
			return png.Encode(f, a)
		}),
		write("rgb16.png", func(f *os.File) error {
			a := image.NewRGBA64(image.Rect(0, 0, 1600, 1200))
			for y := 0; y < 1200; y++ {
				for x := 0; x < 1600; x++ {
					c := photo.RGBAAt(x, y)
					a.SetRGBA64(x, y, color.RGBA64{uint16(c.R) * 257, uint16(c.G)*257 + uint16(x%200), uint16(c.B) * 257, 0xffff})
				}
			}
			return png.Encode(f, a)
		}),
	}
	bg := parseHex(mocha.Base)
	targets := []struct {
		name       string
		cols, rows int
		thumb      bool
	}{{"ビューア 140x100 セル", 140, 100, false}, {"ビューア 64x45 セル", 64, 45, false}, {"サムネイル 20x7 セル", 20, 7, true}}
	var b strings.Builder
	fmt.Fprintf(&b, "\n%-20s %-22s %6s %6s %6s %8s %s\n", "画像", "表示先", "最大", "平均", "99%", ">8 の%", "WIC")
	for _, p := range files {
		src := probeImage(p)
		src.stamp = "s"
		for _, tg := range targets {
			render := func(on bool) (*image.RGBA, int64) {
				var cv *image.RGBA
				before := wicDecodes.Load()
				withWIC(on, func() {
					viewDecoded.clear()
					if tg.thumb {
						pl, _ := planImage(src, tg.cols, tg.rows, 9, 17)
						img, err := decodeImage(src, max(float64(pl.tw)/float64(src.w), float64(pl.th)/float64(src.h)))
						if err != nil {
							t.Fatal(err)
						}
						cv = scaleOnto(img, pl, bg, 1)
						return
					}
					vp, _ := planImageView(src, tg.cols, tg.rows, 9, 17, imageViewTransform{})
					img, err := viewDecoded.get(vp.src, viewNeedScale(vp))
					if err != nil {
						t.Fatal(err)
					}
					cv = viewCanvas(img, vp, bg)
				})
				return cv, wicDecodes.Load() - before
			}
			goImg, _ := render(false)
			wicImg, used := render(true)
			if goImg.Bounds() != wicImg.Bounds() {
				t.Fatalf("%s %s: 大きさが違う %v %v", filepath.Base(p), tg.name, goImg.Bounds(), wicImg.Bounds())
			}
			d := diffPix(goImg, wicImg)
			fmt.Fprintf(&b, "%-20s %-22s %6d %6.2f %6d %8.3f %v\n", filepath.Base(p), tg.name, d.max, d.mean, d.p99, d.over8pct, used > 0)
			// 向き・色・透過を取り違えると平均の差が数十になる。JPEG の復号の違い (丸め・縮小しながらの復号) は平均 2 未満
			if d.mean > 2 || d.p99 > 12 {
				t.Errorf("%s %s: 差が大きい %+v", filepath.Base(p), tg.name, d)
			}
		}
	}
	t.Log(b.String())
	_ = math.Abs
}
