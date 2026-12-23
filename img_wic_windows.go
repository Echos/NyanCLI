//go:build windows

package main

// Windows の画像の機能 (WIC: Windows Imaging Component) で画像を読む。
//   - JPEG は、デコーダーの縮小しながらの復号 (IWICBitmapSourceTransform。DCT の段階で 1/2・1/4・1/8 にする) を使う。
//     出す大きさ以上になる、いちばん小さい段を選ぶ。最後の縮小は imgscale.go で行う
//   - そのほかの形式は wicFullFormats にあるものだけ WIC で読む (Go の復号より速いと計測できたもの)
//   - 向き (EXIF)・色の管理 (ICC) は Go の側で扱う (WIC の自動の回転・色変換は使わない)。CMYK などの扱えない画素の形式・
//     失敗したときは、呼ぶ側が Go の復号に戻る
// COM は呼ぶたびにそのスレッドで初期化し (MTA。すでに STA ならそのまま)、終わったら戻す。

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"os"
	"runtime"
	"syscall"
	"unsafe"
)

var (
	clsidWICImagingFactory    = winGUID{0xcacaf262, 0x9370, 0x4615, [8]byte{0xa1, 0x3b, 0x9f, 0x55, 0x39, 0xda, 0x4c, 0x0a}}
	iidIWICImagingFactory     = winGUID{0xec5ec8a9, 0xc395, 0x4314, [8]byte{0x9c, 0x77, 0x54, 0xd7, 0xa9, 0x35, 0xff, 0x70}}
	iidIWICBitmapSourceTrans  = winGUID{0x3b16811b, 0x6a43, 0x4ec9, [8]byte{0xb7, 0x13, 0x3d, 0x5a, 0x0c, 0x13, 0xb9, 0x40}}
	guidContainerJpeg         = winGUID{0x19e4a5aa, 0x5662, 0x4fc5, [8]byte{0xa0, 0xc0, 0x17, 0x58, 0x02, 0x8e, 0x10, 0x57}}
	guidContainerPng          = winGUID{0x1b7cfaf4, 0x713f, 0x473c, [8]byte{0xbb, 0xcd, 0x61, 0x37, 0x42, 0x5f, 0xae, 0xaf}}
	guidContainerBmp          = winGUID{0x0af1d87e, 0xfcfe, 0x4188, [8]byte{0xbd, 0xeb, 0xa7, 0x90, 0x64, 0x71, 0xcb, 0xe3}}
	guidContainerGif          = winGUID{0x1f8a5601, 0x7d4d, 0x4cbd, [8]byte{0x9c, 0x82, 0x1b, 0xc8, 0xd4, 0xee, 0xb9, 0xa5}}
	guidContainerWebp         = winGUID{0xe094b0e2, 0x67f2, 0x45b3, [8]byte{0xb0, 0xea, 0x11, 0x53, 0x37, 0xca, 0x7c, 0xf3}}
	guidPixelFormat24bppBGR   = winGUID{0x6fddc324, 0x4e03, 0x4bfe, [8]byte{0xb1, 0x85, 0x3d, 0x77, 0x76, 0x8d, 0xc9, 0x0c}}
	guidPixelFormat8bppGray   = winGUID{0x6fddc324, 0x4e03, 0x4bfe, [8]byte{0xb1, 0x85, 0x3d, 0x77, 0x76, 0x8d, 0xc9, 0x08}}
	guidPixelFormat32bppRGBA  = winGUID{0xf5c7ad2d, 0x6a8d, 0x43dd, [8]byte{0xa7, 0xa8, 0xa2, 0x99, 0x35, 0x26, 0x1a, 0xe9}}
	procCoCreateInstanceWIC   = modOle32.NewProc("CoCreateInstance")
	errWICUnsupportedFormat   = errors.New("WIC: 扱わない形式")
	errWICUnsupportedPixelFmt = errors.New("WIC: 扱わない画素の形式")
)

// wicFullFormats は、縮小しながらの復号ができない形式のうち、WIC で全体を読むもの (コンテナの GUID)。
// 計測で Go の復号より速かったものだけを入れる (perf_image_test.go)
var wicFullFormats = map[winGUID]bool{guidContainerPng: true}

const (
	wicGenericRead      = 0x80000000
	wicCacheOnDemand    = 0
	wicMaxDecodedPixels = 120e6 // 念のため、これを超える大きさは読まない (maxImagePixels より大きい)
)

func hrErr(what string, hr uintptr) error {
	return fmt.Errorf("WIC: %s 0x%08X", what, uint32(hr))
}

// wicDecode は画像を、元の大きさに scale (0 < scale <= 1) を掛けた大きさ以上で読む (向きは元のまま)。
// 読めない・扱わない形式のときはエラー (呼ぶ側は Go の復号に戻る)
func wicDecode(path string, scale float64) (img image.Image, err error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	hr, _, _ := procCoInitializeEx.Call(0, 0) // COINIT_MULTITHREADED
	switch uint32(hr) {
	case 0, 1: // S_OK・S_FALSE: 戻す
		defer procCoUninitialize.Call()
	case 0x80010106: // RPC_E_CHANGED_MODE: このスレッドはすでに STA。そのまま使う
	default:
		return nil, hrErr("CoInitializeEx", hr)
	}

	var factory *comObject
	hr, _, _ = procCoCreateInstanceWIC.Call(uintptr(unsafe.Pointer(&clsidWICImagingFactory)), 0, 1, /* CLSCTX_INPROC_SERVER */
		uintptr(unsafe.Pointer(&iidIWICImagingFactory)), uintptr(unsafe.Pointer(&factory)))
	if int32(hr) < 0 || factory == nil {
		return nil, hrErr("CoCreateInstance", hr)
	}
	defer comRelease(factory)

	wpath, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	var decoder *comObject
	hr = vtblCall(factory, 3, uintptr(unsafe.Pointer(wpath)), 0, wicGenericRead, wicCacheOnDemand, uintptr(unsafe.Pointer(&decoder)))
	runtime.KeepAlive(wpath)
	if int32(hr) < 0 || decoder == nil {
		return nil, hrErr("CreateDecoderFromFilename", hr)
	}
	defer comRelease(decoder)
	var container winGUID
	if hr = vtblCall(decoder, 5, uintptr(unsafe.Pointer(&container))); int32(hr) < 0 {
		return nil, hrErr("GetContainerFormat", hr)
	}
	isJPEG := container == guidContainerJpeg
	if (isJPEG && !fileTailHas(path, []byte{0xFF, 0xD9})) || (container == guidContainerPng && !fileTailHas(path, []byte("IEND"))) {
		// 途中で切れた画像は、WIC は読めた所まで (残りは灰色・透明) を返すが、Go の復号は読めないと返す。Go の側にそろえる
		return nil, errors.New("WIC: 画像の終わりが無い")
	}
	if !isJPEG && !wicFullFormats[container] {
		return nil, errWICUnsupportedFormat
	}
	var frame *comObject
	if hr = vtblCall(decoder, 13, 0, uintptr(unsafe.Pointer(&frame))); int32(hr) < 0 || frame == nil {
		return nil, hrErr("GetFrame", hr)
	}
	defer comRelease(frame)
	var w, h uint32
	if hr = vtblCall(frame, 3, uintptr(unsafe.Pointer(&w)), uintptr(unsafe.Pointer(&h))); int32(hr) < 0 {
		return nil, hrErr("GetSize", hr)
	}
	if w == 0 || h == 0 || float64(w)*float64(h) > wicMaxDecodedPixels {
		return nil, fmt.Errorf("WIC: 大きさが扱えない (%dx%d)", w, h)
	}
	if isJPEG {
		return wicDecodeScaled(frame, int(w), int(h), scale)
	}
	return wicDecodeFull(factory, frame, int(w), int(h))
}

// fileTailHas はファイルの最後の 4 KB に mark があるか (JPEG の FF D9・PNG の IEND)
func fileTailHas(path string, mark []byte) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || fi.Size() < 4 {
		return false
	}
	n := min(fi.Size(), 4096)
	buf := make([]byte, n)
	if _, err := f.ReadAt(buf, fi.Size()-n); err != nil {
		return false
	}
	return bytes.Contains(buf, mark)
}

// wicScaleDims は元の大きさ w×h を、scale 以上を保って 1/2・1/4・1/8 に縮めた大きさ (JPEG の縮小の段)
func wicScaleDims(w, h int, scale float64) (int, int) {
	for _, k := range []int{8, 4, 2} {
		dw, dh := (w+k-1)/k, (h+k-1)/k
		if float64(dw) >= float64(w)*scale && float64(dh) >= float64(h)*scale {
			return dw, dh
		}
	}
	return w, h
}

// wicDecodeScaled は JPEG を縮小しながら読む (24bpp BGR か 8bpp の灰色。それ以外の画素の形式は扱わない)
func wicDecodeScaled(frame *comObject, w, h int, scale float64) (image.Image, error) {
	st := comQueryInterface(frame, &iidIWICBitmapSourceTrans)
	if st == nil {
		return nil, errors.New("WIC: 縮小しながらの復号に対応していない")
	}
	defer comRelease(st)
	dw, dh := wicScaleDims(w, h, scale)
	cw, ch := uint32(dw), uint32(dh)
	if hr := vtblCall(st, 4, uintptr(unsafe.Pointer(&cw)), uintptr(unsafe.Pointer(&ch))); int32(hr) < 0 {
		return nil, hrErr("GetClosestSize", hr)
	}
	if cw == 0 || ch == 0 || float64(cw) < float64(w)*scale || float64(ch) < float64(h)*scale || int(cw) > w || int(ch) > h {
		cw, ch = uint32(w), uint32(h) // 求めた段にできなければ元の大きさ
	}
	pf := guidPixelFormat24bppBGR
	if hr := vtblCall(st, 5, uintptr(unsafe.Pointer(&pf))); int32(hr) < 0 {
		return nil, hrErr("GetClosestPixelFormat", hr)
	}
	switch pf {
	case guidPixelFormat24bppBGR:
		stride := int(cw) * 3
		buf := make([]byte, stride*int(ch))
		if hr := vtblCall(st, 3, 0, uintptr(cw), uintptr(ch), uintptr(unsafe.Pointer(&pf)), 0 /* 回さない */, uintptr(stride), uintptr(len(buf)), uintptr(unsafe.Pointer(&buf[0]))); int32(hr) < 0 {
			return nil, hrErr("CopyPixels", hr)
		}
		out := image.NewRGBA(image.Rect(0, 0, int(cw), int(ch)))
		parallelRows(int(ch), func(from, to int) {
			for y := from; y < to; y++ {
				s := buf[y*stride : (y+1)*stride]
				d := out.Pix[y*out.Stride : y*out.Stride+int(cw)*4]
				for x := 0; x < int(cw); x++ {
					d[x*4], d[x*4+1], d[x*4+2], d[x*4+3] = s[x*3+2], s[x*3+1], s[x*3], 255
				}
			}
		})
		return out, nil
	case guidPixelFormat8bppGray:
		out := image.NewGray(image.Rect(0, 0, int(cw), int(ch)))
		if hr := vtblCall(st, 3, 0, uintptr(cw), uintptr(ch), uintptr(unsafe.Pointer(&pf)), 0, uintptr(out.Stride), uintptr(len(out.Pix)), uintptr(unsafe.Pointer(&out.Pix[0]))); int32(hr) < 0 {
			return nil, hrErr("CopyPixels", hr)
		}
		return out, nil
	}
	return nil, errWICUnsupportedPixelFmt // CMYK など
}

// wicDecodeFull は画像の全体を、透過を保った 32bpp RGBA (乗算していない) で読む
func wicDecodeFull(factory, frame *comObject, w, h int) (image.Image, error) {
	var conv *comObject
	if hr := vtblCall(factory, 10, uintptr(unsafe.Pointer(&conv))); int32(hr) < 0 || conv == nil {
		return nil, hrErr("CreateFormatConverter", hr)
	}
	defer comRelease(conv)
	// Initialize(source, 形式, ディザなし, パレットなし, 透過のしきい値 0.0, パレットの種類 Custom)
	if hr := vtblCall(conv, 8, uintptr(unsafe.Pointer(frame)), uintptr(unsafe.Pointer(&guidPixelFormat32bppRGBA)), 0, 0, 0, 0); int32(hr) < 0 {
		return nil, hrErr("FormatConverter.Initialize", hr)
	}
	out := image.NewNRGBA(image.Rect(0, 0, w, h))
	if hr := vtblCall(conv, 7, 0, uintptr(out.Stride), uintptr(len(out.Pix)), uintptr(unsafe.Pointer(&out.Pix[0]))); int32(hr) < 0 {
		return nil, hrErr("CopyPixels", hr)
	}
	return out, nil
}
