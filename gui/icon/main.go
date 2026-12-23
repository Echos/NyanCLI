// nyancli-gui.exe (GUI 版) の窓のアイコンを作る。画像はこのプログラムが図形から描く (外の素材・生成サービスは使わない)。
//
//	cd gui/icon && go run .
//
// 作るもの:
//   - nyancli-256.png・nyancli-48.png・nyancli-32.png・nyancli-16.png (確認用・ほかで使う用)
//   - nyancli.ico (16〜256 の 10 の大きさ)
//   - ../../rsrc_windows_amd64.syso・../../rsrc_windows_arm64.syso (exe に埋め込むアイコンのリソース。
//     ID 3 (Wails が窓の小さいアイコンに使う。エクスプローラーも出す) と ID 32512 (窓のクラスのアイコン。タスクバー))
//
// 図柄: 濃い角丸の土台に、左右 2 枚のパネル (左が青、右が水色)。中にファイルの行、左の 1 行だけ黄色 (カーソル)。
// 16・20・24 では縁と細い行を省いて潰れないようにする。
// このフォルダは別のモジュール (go.mod) なので、本体の依存には入らない。
package main

import (
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"

	"github.com/tc-hib/winres"
)

var (
	cBase   = rgb(0x1e, 0x1e, 0x2e) // Mocha base
	cBorder = rgb(0x58, 0x5b, 0x70) // surface2
	cBlue   = rgb(0x89, 0xb4, 0xfa)
	cTeal   = rgb(0x94, 0xe2, 0xd5)
	cYellow = rgb(0xf9, 0xe2, 0xaf)
	cRow    = color.NRGBA{0x1e, 0x1e, 0x2e, 0x99}
)

func rgb(r, g, b uint8) color.NRGBA { return color.NRGBA{r, g, b, 0xff} }

// shape は 256x256 の座標で、点が中にあるか
type shape func(x, y float64) bool

func roundRect(x0, y0, x1, y1, r float64) shape {
	return func(x, y float64) bool {
		if x < x0 || x > x1 || y < y0 || y > y1 {
			return false
		}
		cx := math.Max(x0+r, math.Min(x, x1-r))
		cy := math.Max(y0+r, math.Min(y, y1-r))
		return (x-cx)*(x-cx)+(y-cy)*(y-cy) <= r*r
	}
}

func minus(a, b shape) shape { return func(x, y float64) bool { return a(x, y) && !b(x, y) } }

type layer struct {
	s shape
	c color.NRGBA
}

func layers(size int) []layer {
	if size <= 24 {
		// 小さいときは 16 画素の格子 (1 画素 = 16) にそろえ、行と縁を省いて、パネルの間を 2 画素空ける
		return []layer{
			{roundRect(0, 0, 256, 256, 48), cBase},
			{roundRect(32, 48, 112, 208, 16), cBlue},
			{roundRect(144, 48, 224, 208, 16), cTeal},
			{roundRect(48, 80, 96, 112, 0), cYellow},
		}
	}
	ls := []layer{
		{roundRect(8, 8, 248, 248, 52), cBase},
		{minus(roundRect(8, 8, 248, 248, 52), roundRect(15, 15, 241, 241, 45)), cBorder},
	}
	// 左右 2 枚のパネルと、中のファイルの行
	left := [4]float64{32, 46, 123, 210}
	right := [4]float64{133, 46, 224, 210}
	ls = append(ls,
		layer{roundRect(left[0], left[1], left[2], left[3], 14), cBlue},
		layer{roundRect(right[0], right[1], right[2], right[3], 14), cTeal},
	)
	for i, p := range [][4]float64{left, right} {
		for n := 0; n < 5; n++ {
			y, c := p[1]+20+float64(n)*28, cRow
			if i == 0 && n == 1 {
				c = cYellow
			}
			ls = append(ls, layer{roundRect(p[0]+14, y, p[2]-14, y+12, 6), c})
		}
	}
	return ls
}

// render は size x size に描く (1 画素を n x n に分けて覆う割合で塗る)
func render(size int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	n := 8
	scale := 256.0 / float64(size)
	ls := layers(size)
	for py := 0; py < size; py++ {
		for px := 0; px < size; px++ {
			var r, g, b, a float64 // 前乗算
			for sy := 0; sy < n; sy++ {
				for sx := 0; sx < n; sx++ {
					x := (float64(px) + (float64(sx)+0.5)/float64(n)) * scale
					y := (float64(py) + (float64(sy)+0.5)/float64(n)) * scale
					var cr, cg, cb, ca float64
					for _, l := range ls {
						if !l.s(x, y) {
							continue
						}
						la := float64(l.c.A) / 255
						cr = float64(l.c.R)*la + cr*(1-la)
						cg = float64(l.c.G)*la + cg*(1-la)
						cb = float64(l.c.B)*la + cb*(1-la)
						ca = la + ca*(1-la)
					}
					r, g, b, a = r+cr, g+cg, b+cb, a+ca
				}
			}
			k := float64(n * n)
			r, g, b, a = r/k, g/k, b/k, a/k
			if a > 0 {
				img.SetNRGBA(px, py, color.NRGBA{uint8(r/a + 0.5), uint8(g/a + 0.5), uint8(b/a + 0.5), uint8(a*255 + 0.5)})
			}
		}
	}
	return img
}

func writePNG(path string, img image.Image) {
	f, err := os.Create(path)
	check(err)
	defer f.Close()
	check(png.Encode(f, img))
}

func check(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func main() {
	sizes := []int{16, 20, 24, 32, 40, 48, 64, 96, 128, 256}
	var imgs []image.Image
	for _, s := range sizes {
		img := render(s)
		imgs = append(imgs, img)
		switch s {
		case 16, 32, 48, 256:
			writePNG(fmt.Sprintf("nyancli-%d.png", s), img)
		}
	}
	icon, err := winres.NewIconFromImages(imgs)
	check(err)
	f, err := os.Create("nyancli.ico")
	check(err)
	check(icon.SaveICO(f))
	f.Close()

	rs := &winres.ResourceSet{}
	check(rs.SetIcon(winres.ID(3), icon))     // Wails の AppIconID (窓の小さいアイコン)。エクスプローラーもこれ (いちばん若い ID)
	check(rs.SetIcon(winres.ID(32512), icon)) // IDI_APPLICATION。Wails が窓のクラスのアイコンに読む (タスクバー・Alt+Tab の大きいアイコン)
	for arch, name := range map[winres.Arch]string{winres.ArchAMD64: "amd64", winres.ArchARM64: "arm64"} {
		out, err := os.Create(filepath.Join("..", "..", "rsrc_windows_"+name+".syso"))
		check(err)
		check(rs.WriteObject(out, arch))
		out.Close()
	}
	fmt.Println("ok")
}
