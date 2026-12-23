package main

import (
	"image"
	"image/color"
	stdpal "image/color/palette"
	"testing"

	"golang.org/x/image/draw"
)

// 並列の拡大・縮小 (imgscale.go) は、素朴な方法 (向きを 1 画素ずつ直してから draw.BiLinear) と同じ結果になる (丸めの差 1 まで)
func TestScaleMatchesBiLinear(t *testing.T) {
	const w, h = 317, 211
	base := photoImage(w, h, 7)
	kinds := map[string]image.Image{"RGBA": base}
	nrgba := image.NewNRGBA(image.Rect(0, 0, w, h))
	gray := image.NewGray(image.Rect(0, 0, w, h))
	pal := image.NewPaletted(image.Rect(0, 0, w, h), stdpal.Plan9)
	rgba64 := image.NewRGBA64(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := base.RGBAAt(x, y)
			nrgba.SetNRGBA(x, y, color.NRGBA{c.R, c.G, c.B, uint8(x * 255 / w)}) // 半透明
			gray.Set(x, y, c)
			pal.Set(x, y, c)
			rgba64.Set(x, y, c)
		}
	}
	kinds["NRGBA(半透明)"], kinds["Gray"], kinds["Paletted"], kinds["RGBA64"] = nrgba, gray, pal, rgba64
	for name, ratio := range map[string]image.YCbCrSubsampleRatio{"YCbCr420": image.YCbCrSubsampleRatio420, "YCbCr444": image.YCbCrSubsampleRatio444} {
		yc := image.NewYCbCr(image.Rect(0, 0, w, h), ratio)
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				c := base.RGBAAt(x, y)
				yy, cb, cr := color.RGBToYCbCr(c.R, c.G, c.B)
				yc.Y[yc.YOffset(x, y)] = yy
				yc.Cb[yc.COffset(x, y)], yc.Cr[yc.COffset(x, y)] = cb, cr
			}
		}
		kinds[name] = yc
	}
	// 切り出した画像 (原点が 0 でない)
	kinds["SubImage"] = base.SubImage(image.Rect(13, 9, 301, 190))

	bg := color.RGBA{30, 30, 46, 255}
	sizes := [][2]int{{80, 53}, {101, 190}, {317, 211}, {900, 600}, {1, 1}}
	users := []orientation{{}, newOrientation(90, false), newOrientation(180, true), newOrientation(270, true)}
	for name, img := range kinds {
		for v := 1; v <= 8; v++ { // EXIF の向き
			for _, user := range users {
				if name != "RGBA" && v > 1 && user != (orientation{}) {
					continue
				}
				old := applyExifOrientation(img, v)
				ob := old.Bounds()
				dw, dh := transformedDims(ob.Dx(), ob.Dy(), user.rot)
				o := exifOrientation(v).then(user)
				for _, crop := range []image.Rectangle{image.Rect(0, 0, dw, dh), image.Rect(dw/5, dh/7, dw-dw/3, dh-dh/9)} {
					cropped := cropAndTransformImage(old, user.rot, user.flip, crop)
					for _, s := range sizes {
						dst := image.Rect(0, 0, s[0], s[1])
						want := image.NewRGBA(dst)
						draw.Draw(want, dst, image.NewUniform(bg), image.Point{}, draw.Src)
						got := image.NewRGBA(dst)
						copy(got.Pix, want.Pix)
						if cb := cropped.Bounds(); cb.Dx() == s[0] && cb.Dy() == s[1] {
							draw.Draw(want, dst, cropped, cb.Min, draw.Over)
						} else {
							draw.BiLinear.Scale(want, dst, cropped, cb, draw.Over, nil)
						}
						drawScaled(got, dst, img, o, crop, dw, dh)
						worst := 0
						for i := range want.Pix {
							d := int(want.Pix[i]) - int(got.Pix[i])
							worst = max(worst, d, -d)
						}
						// 比べる側の向き直しは NRGBA を経るので、半透明の画像は色の丸めが重なる
						limit := 1
						if name == "NRGBA(半透明)" {
							limit = 2
						}
						if worst > limit {
							t.Fatalf("%s 向き %d+%+v crop %v → %v: 差 %d", name, v, user, crop, s, worst)
						}
					}
				}
			}
		}
	}
}
