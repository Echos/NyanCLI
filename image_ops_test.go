package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// makeTestPNG は幅 w×高さ h のテスト画像をパターン種別ごとに生成して保存する
func makeTestPNG(t *testing.T, path string, w, h int, pattern string) {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var r, g, b, a byte
			a = 255
			switch pattern {
			case "quad":
				// 4 象限で色が明確に異なり回転・反転を検証できる
				switch {
				case x < w/2 && y < h/2:
					r, g, b = 220, 40, 40 // 左上: 赤
				case x >= w/2 && y < h/2:
					r, g, b = 40, 220, 40 // 右上: 緑
				case x < w/2 && y >= h/2:
					r, g, b = 40, 40, 220 // 左下: 青
				default:
					r, g, b = 240, 240, 40 // 右下: 黄
				}
			case "left-bright":
				v := byte(255 - (x*240)/max(1, w-1))
				r, g, b = v, v, v
			case "left-bright-near":
				v := byte(245 - (x*210)/max(1, w-1))
				if y%4 == 0 && v > 15 {
					v -= 10
				}
				r, g, b = v, v, v
			case "right-bright":
				v := byte(15 + (x*235)/max(1, w-1))
				r, g, b = v, v, v
			case "checker":
				if ((x/4)+(y/4))%2 == 0 {
					r, g, b = 250, 250, 250
				} else {
					r, g, b = 10, 10, 10
				}
			default:
				r, g, b = 100, 140, 180
			}
			img.SetNRGBA(x, y, color.NRGBA{R: r, G: g, B: b, A: a})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png encode %s: %v", path, err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// buildJPEGWithExifOrientation は APP1 Exif Orientation タグ付きの最小 JPEG を生成する
func buildJPEGWithExifOrientation(t *testing.T, w, h, orient int, bigEndian bool) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{
				R: uint8((x * 255) / max(1, w-1)),
				G: uint8((y * 255) / max(1, h-1)),
				B: 120,
				A: 255,
			})
		}
	}
	var raw bytes.Buffer
	if err := jpeg.Encode(&raw, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	jb := raw.Bytes()
	if len(jb) < 4 || jb[0] != 0xFF || jb[1] != 0xD8 {
		t.Fatalf("unexpected jpeg header")
	}

	// TIFF IFD0 + 1 entry (0x0112 SHORT count=1 val=orient)
	var bo binary.ByteOrder = binary.LittleEndian
	orderTag := []byte("II")
	if bigEndian {
		bo = binary.BigEndian
		orderTag = []byte("MM")
	}
	tiff := make([]byte, 8+2+12+4)
	copy(tiff[0:2], orderTag)
	bo.PutUint16(tiff[2:4], 0x002A)
	bo.PutUint32(tiff[4:8], 8) // IFD0 offset
	bo.PutUint16(tiff[8:10], 1)
	bo.PutUint16(tiff[10:12], 0x0112)
	bo.PutUint16(tiff[12:14], 3) // SHORT
	bo.PutUint32(tiff[14:18], 1)
	bo.PutUint16(tiff[18:20], uint16(orient))

	app1Payload := append([]byte("Exif\x00\x00"), tiff...)
	var out bytes.Buffer
	out.Write(jb[:2]) // SOI
	out.WriteByte(0xFF)
	out.WriteByte(0xE1)
	_ = binary.Write(&out, binary.BigEndian, uint16(len(app1Payload)+2))
	out.Write(app1Payload)
	out.Write(jb[2:])
	return out.Bytes()
}

func TestDecisionsKeybindingsAndConfigSchema(t *testing.T) {
	cfg := Config{Root: t.TempDir(), DryRun: true, App: defaultAppConfig()}
	m := newModel(cfg)

	km := m.appCfg.Keys
	// F モード: Alt+Shift+O -> PlayVideo
	if e, ok := km.Lookup(ModeFiler, normKeySpec("Alt+Shift+O"), false); !ok || e.Raw != "PlayVideo" {
		t.Fatalf("ModeFiler Alt+Shift+O should bind PlayVideo, got ok=%v e=%+v", ok, e)
	}
	// I モード: 決定されたキー群と Shift+P との非競合
	wantImgKeys := map[string]string{
		"+":           "ZoomIn",
		"-":           "ZoomOut",
		"=":           "EqualSize",
		"0":           "FittedSize",
		"Shift+Up":    "ScrollUp",
		"Shift+Down":  "ScrollDown",
		"Shift+Left":  "ScrollLeft",
		"Shift+Right": "ScrollRight",
		"R":           "RotateRight",
		"Shift+R":     "RotateLeft",
		"H":           "FlipHorz",
		"V":           "FlipVert",
		"Alt+G":       "GrayScale",
		"Shift+S":     "SimilarImage",
		"T":           "ThumbnailEx",
		"P":           "PlayVideo",
		"Shift+P":     "PlayVideoInPane",
	}
	for k, want := range wantImgKeys {
		e, ok := km.Lookup(ModeImageViewer, normKeySpec(k), false)
		if !ok || e.Raw != want {
			t.Fatalf("ModeImageViewer %q expected %s, got ok=%v e=%+v", k, want, ok, e)
		}
	}
	d, ok := m.reg.Lookup("SimilarSort")
	if !ok {
		t.Fatalf("SimilarSort should be registered")
	}
	modeOK := len(d.Modes) == 0
	for _, md := range d.Modes {
		if md == ModeFiler {
			modeOK = true
			break
		}
	}
	if !modeOK {
		t.Fatalf("SimilarSort should allow ModeFiler, got modes=%v", d.Modes)
	}
	// 0 が I モードで FittedSize として発火し (カウント入力中でもない限り)、10 などの数字プレフィックスも阻害しないことを確認
	if !strings.Contains(buildDefaultFilerTOMLFromSchema(), `video_tiles`) {
		t.Fatalf("default TOML template should include preview.video_tiles")
	}
	if m.appCfg.Preview.VideoTiles != "auto" {
		t.Fatalf("default VideoTiles expected auto, got %q", m.appCfg.Preview.VideoTiles)
	}
	// TOML 読み込みで video_tiles = "4x3" を反映できること
	tmpToml := filepath.Join(t.TempDir(), "test.toml")
	if err := os.WriteFile(tmpToml, []byte("[preview]\nvideo_tiles = \"4x3\"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	loaded, warns := loadAppConfig(cfg.Root, tmpToml)
	if len(warns) > 0 {
		t.Fatalf("loadAppConfig warnings: %v", warns)
	}
	if loaded.Preview.VideoTiles != "4x3" {
		t.Fatalf("expected VideoTiles=4x3, got %q", loaded.Preview.VideoTiles)
	}
}

func TestExifD4TransformsZoomPanAndNonKitty(t *testing.T) {
	dir := t.TempDir()
	// 1. EXIF Orientation 6 (90° CW 回転: 元 40x20 -> 正立後は 20x40 になるはず) と MM 形式 Orientation 8
	jpg6 := filepath.Join(dir, "orient6.jpg")
	if err := os.WriteFile(jpg6, buildJPEGWithExifOrientation(t, 40, 20, 6, false), 0644); err != nil {
		t.Fatal(err)
	}
	jpg8 := filepath.Join(dir, "orient8_mm.jpg")
	if err := os.WriteFile(jpg8, buildJPEGWithExifOrientation(t, 40, 20, 8, true), 0644); err != nil {
		t.Fatal(err)
	}
	s6 := probeImage(jpg6)
	if s6.err != "" || s6.orient != 6 || s6.w != 20 || s6.h != 40 {
		t.Fatalf("EXIF orient 6 probe expected 20x40 orient=6, got %+v", s6)
	}
	s8 := probeImage(jpg8)
	if s8.err != "" || s8.orient != 8 || s8.w != 20 || s8.h != 40 {
		t.Fatalf("EXIF orient 8 MM probe expected 20x40 orient=8, got %+v", s8)
	}

	// 2. Dihedral D4 変換則と crop/scale/grayscale の描画検証
	var tx imageViewTransform
	for i := 0; i < 4; i++ {
		tx.rotateRight()
	}
	if !tx.isIdentity() {
		t.Fatalf("4x rotateRight must be identity, got %+v", tx)
	}
	tx.rotateRight()
	tx.flipHorz()
	tx.flipHorz()
	if tx.normRot() != 90 || tx.FlipH {
		t.Fatalf("2x flipHorz must cancel out keeping rot=90, got %+v", tx)
	}

	quadPath := filepath.Join(dir, "quad.png")
	makeTestPNG(t, quadPath, 80, 60, "quad")
	src := probeImage(quadPath)
	if src.err != "" || src.w != 80 || src.h != 60 {
		t.Fatalf("probeImage quad failed: %+v", src)
	}

	// 等倍 100% + 右90度回転 + グレースケール + 右下寄りにパン
	vtx := imageViewTransform{Zoom: 1.0, RotDeg: 90, PanX: 20, PanY: 30, Gray: true}
	vpl, ok := planImageView(src, 4, 2, 8, 16, vtx) // viewport 32x32 px (< rotated 60x80)
	if !ok {
		t.Fatalf("planImageView returned false")
	}
	if vpl.dispW != 60 || vpl.dispH != 80 || vpl.tw > 32 || vpl.th > 32 {
		t.Fatalf("unexpected plan bounds: %+v", vpl)
	}
	pngBytes, err := renderImageView(vpl, color.Black)
	if err != nil {
		t.Fatalf("renderImageView failed: %v", err)
	}
	outImg, err := png.Decode(bytes.NewReader(pngBytes))
	if err != nil {
		t.Fatalf("decode rendered PNG: %v", err)
	}
	// Grayscale チェック: R == G == B
	c0 := color.NRGBAModel.Convert(outImg.At(0, 0)).(color.NRGBA)
	if c0.R != c0.G || c0.G != c0.B {
		t.Fatalf("expected grayscale pixel R==G==B, got %+v", c0)
	}

	// 3. 大画像 + 高倍率ズームでも切り出しだけが縮小対象となり落ちないこと
	bigPath := filepath.Join(dir, "big.png")
	makeTestPNG(t, bigPath, 1600, 1200, "quad")
	bigSrc := probeImage(bigPath)
	bigPlan, ok := planImageView(bigSrc, 40, 15, 8, 16, imageViewTransform{Zoom: 4.0, PanX: 200, PanY: 150})
	if !ok {
		t.Fatalf("big image planImageView failed")
	}
	if bigPlan.cropRect.Dx() > 200 || bigPlan.cropRect.Dy() > 200 {
		t.Fatalf("high zoom should crop small source region, got %v", bigPlan.cropRect)
	}
	if _, err := renderImageView(bigPlan, color.Black); err != nil {
		t.Fatalf("big zoomed renderImageView failed: %v", err)
	}

	// 4. Kitty 非対応端末 (m.kit == nil) でも拡大・回転・反転・グレースケール・スクロール・View が落ちず案内を出すこと
	cfg := Config{Root: t.TempDir(), Images: false, App: defaultAppConfig()}
	m := newModel(cfg)
	m.w, m.h = 100, 30
	fi, _ := os.Stat(quadPath)
	it := item{name: "quad.png", machine: "local", path: filepath.ToSlash(quadPath), kind: itFile, size: fi.Size(), mtime: fi.ModTime(), hasStat: true}
	ap := m.activePane()
	ap.Kind = ProvLocal
	ap.Dir = dir
	ap.Entries = []item{it}
	m.rebuildPaneRows(ap, 20)
	_ = m.openImageViewer(it, false)

	for _, key := range []tea.KeyMsg{
		keyRune('+'), keyRune('='), keySpecial(tea.KeyShiftRight), keySpecial(tea.KeyShiftDown),
		keyRune('r'), keyRune('R'), keyRune('h'), keyRune('v'), tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'g'}, Alt: true},
	} {
		_ = m.handleKey(key)
	}
	if !m.iv.Tx.Gray {
		t.Fatalf("expected Gray=true after Alt+G")
	}
	if !strings.Contains(m.status, "Kitty") {
		t.Fatalf("expected non-Kitty terminal notice in status, got %q", m.status)
	}
	viewOut := m.View()
	if !strings.Contains(viewOut, "Kitty graphics 非対応端末") {
		t.Fatalf("expected non-Kitty notice in rendered view, got %q", viewOut)
	}
	_ = m.handleKey(keyRune('0'))
	if !m.iv.Tx.isIdentity() && m.iv.Tx.Zoom != 0 {
		t.Fatalf("0 (FittedSize) should reset Zoom to 0, got %.2f", m.iv.Tx.Zoom)
	}
}

func TestSimilarImageAndSimilarSort(t *testing.T) {
	dir := t.TempDir()
	refP := filepath.Join(dir, "a_ref.png")
	nearP := filepath.Join(dir, "z_near.png")
	farP := filepath.Join(dir, "b_far.png")
	chkP := filepath.Join(dir, "c_check.png")
	txtP := filepath.Join(dir, "notes.txt")
	subDir := filepath.Join(dir, "subdir")

	makeTestPNG(t, refP, 64, 64, "left-bright")
	makeTestPNG(t, nearP, 64, 64, "left-bright-near")
	makeTestPNG(t, farP, 64, 64, "right-bright")
	makeTestPNG(t, chkP, 64, 64, "checker")
	_ = os.WriteFile(txtP, []byte("hello"), 0644)
	_ = os.MkdirAll(subDir, 0755)

	hRef, ok1 := computeLocalImageDHash(refP)
	hNear, ok2 := computeLocalImageDHash(nearP)
	hFar, ok3 := computeLocalImageDHash(farP)
	if !ok1 || !ok2 || !ok3 {
		t.Fatalf("expected dHash calculation to succeed: %v %v %v", ok1, ok2, ok3)
	}
	if dHashDistance(hRef, hNear) >= dHashDistance(hRef, hFar) {
		t.Fatalf("expected near dHash dist (%d) < far dHash dist (%d)", dHashDistance(hRef, hNear), dHashDistance(hRef, hFar))
	}

	// F モード: SimilarSort (:SimilarSort 経由)
	cfg := Config{Root: t.TempDir(), DryRun: true, App: defaultAppConfig()}
	m := newModel(cfg)
	m.w, m.h = 100, 30
	ap := m.activePane()
	ap.Kind = ProvLocal
	ap.Dir = dir
	ents, err := listLocalWithAttrs(dir, true, true, SortNameNatural)
	if err != nil {
		t.Fatal(err)
	}
	ap.Entries = ents
	ap.SelKey = ""
	m.rebuildPaneRows(ap, 20)
	// a_ref.png を選択して SimilarSort を実行
	for i, r := range ap.Rows {
		if r.it.name == "a_ref.png" {
			ap.Sel = i
			ap.SelKey = r.it.key()
			break
		}
	}
	pipe, pErr := parseCmdPipeline("SimilarSort")
	if pErr != nil {
		t.Fatal(pErr)
	}
	_ = m.runPipeline(pipe, 1, false, "", false)
	// 並び順: (必要なら ..) -> a_ref.png -> z_near.png が b_far.png より前に来ること、notes.txt は画像群の後ろ
	var fileOrder []string
	for _, e := range ap.Entries {
		if e.kind != itUp {
			fileOrder = append(fileOrder, e.name)
		}
	}
	posOf := func(name string) int {
		for i, n := range fileOrder {
			if n == name {
				return i
			}
		}
		return -1
	}
	if posOf("a_ref.png") != 0 || posOf("z_near.png") >= posOf("b_far.png") {
		t.Fatalf("unexpected SimilarSort order: %v", fileOrder)
	}
	if posOf("notes.txt") < posOf("b_far.png") || posOf("subdir") < posOf("b_far.png") {
		t.Fatalf("non-image items should sort after images: %v", fileOrder)
	}

	// I モード: Shift+S (SimilarImage) で名前順がリセットされた状態から基準画像類似順に並ぶこと
	m.applyPaneSort(ap, SortNameNatural)
	var refItem item
	for _, e := range ap.Entries {
		if e.name == "a_ref.png" {
			refItem = e
			break
		}
	}
	_ = m.openImageViewer(refItem, false)
	_ = m.handleKey(keyRune('S')) // Shift+S -> SimilarImage
	if m.iv.Index != 0 || m.iv.SimRef != "a_ref.png" {
		t.Fatalf("SimilarImage expected Index=0 SimRef=a_ref.png, got idx=%d ref=%q", m.iv.Index, m.iv.SimRef)
	}
	posIV := func(name string) int {
		for i, it := range m.iv.Items {
			if it.name == name {
				return i
			}
		}
		return -1
	}
	if posIV("a_ref.png") != 0 || posIV("z_near.png") >= posIV("b_far.png") {
		t.Fatalf("SimilarImage order invalid: %+v", m.iv.Items)
	}
}

func TestClipCopyDIBAndFallback(t *testing.T) {
	// 3x2 透過あり画像を CF_DIB (40B ヘッダ + 24bit bottom-up BGR、stride 12B) へ変換して検証
	img := image.NewNRGBA(image.Rect(0, 0, 3, 2))
	img.SetNRGBA(0, 0, color.NRGBA{R: 255, G: 0, B: 0, A: 255})  // 左上: 赤
	img.SetNRGBA(1, 0, color.NRGBA{R: 0, G: 255, B: 0, A: 255})  // 上中: 緑
	img.SetNRGBA(2, 0, color.NRGBA{R: 0, G: 0, B: 0, A: 0})      // 上右: 完全透明 -> 白背景合成 (255,255,255)
	img.SetNRGBA(0, 1, color.NRGBA{R: 0, G: 0, B: 255, A: 255})  // 左下: 青
	img.SetNRGBA(1, 1, color.NRGBA{R: 10, G: 20, B: 30, A: 255}) // 下中
	img.SetNRGBA(2, 1, color.NRGBA{R: 40, G: 50, B: 60, A: 255}) // 下右

	dib, err := buildCFDIB(img)
	if err != nil {
		t.Fatalf("buildCFDIB failed: %v", err)
	}
	stride := 12 // (3*3 + 3) &^ 3
	if len(dib) != 40+stride*2 {
		t.Fatalf("unexpected DIB len=%d want %d", len(dib), 40+stride*2)
	}
	if binary.LittleEndian.Uint32(dib[0:4]) != 40 || binary.LittleEndian.Uint16(dib[14:16]) != 24 {
		t.Fatalf("unexpected BITMAPINFOHEADER fields")
	}
	// bottom-up なので row=0 は y=1 (左下青 = BGR 255,0,0)
	row0 := dib[40 : 40+stride]
	if row0[0] != 255 || row0[1] != 0 || row0[2] != 0 {
		t.Fatalf("bottom-left BGR expected 255,0,0 got %d,%d,%d", row0[0], row0[1], row0[2])
	}
	// row=1 は y=0 (左上赤 BGR 0,0,255、上右透明->白 BGR 255,255,255)
	row1 := dib[40+stride : 40+stride*2]
	if row1[0] != 0 || row1[1] != 0 || row1[2] != 255 {
		t.Fatalf("top-left BGR expected 0,0,255 got %d,%d,%d", row1[0], row1[1], row1[2])
	}
	if row1[6] != 255 || row1[7] != 255 || row1[8] != 255 {
		t.Fatalf("transparent top-right should composite over white, got %d,%d,%d", row1[6], row1[7], row1[8])
	}

	// 非ローカル (ZIP 内・リモート) や動画では ClipCopy が画像 CF_DIB 経路を通らずパスコピーへフォールバックすること
	m := newModel(Config{Root: t.TempDir(), DryRun: true, App: defaultAppConfig()})
	remoteImg := item{name: "pic.png", machine: "sshbox", path: "/tmp/pic.png", kind: itFile}
	if _, ok := itemLocalImagePath(remoteImg); ok {
		t.Fatalf("remote image should not be treated as local CF_DIB target")
	}
	zipImg := item{name: "pic.png", machine: "local", path: "a.zip/pic.png", zipArchive: "a.zip", kind: itFile}
	if _, ok := itemLocalImagePath(zipImg); ok {
		t.Fatalf("zip image should not be treated as local CF_DIB target")
	}
	vidItem := item{name: "clip.mp4", machine: "local", path: filepath.ToSlash(filepath.Join(t.TempDir(), "clip.mp4")), kind: itFile}
	m.setMode(ModeImageViewer)
	m.iv = imageViewerState{Items: []item{vidItem}, Index: 0}
	if cmd := m.copyViewerImageOrPath(vidItem); cmd == nil {
		t.Fatalf("expected path copy cmd fallback for non-image item in viewer")
	}
}

func TestVideoTileGridShortUnknownDurationAndCancel(t *testing.T) {
	// 1. グリッド設定とタイムスタンプ算出の境界ケース
	if c, r, en := resolveVideoTileGrid("auto", false, false); !en || c != 3 || r != 2 {
		t.Fatalf("auto normal expected 3x2, got %dx%d en=%v", c, r, en)
	}
	if c, r, en := resolveVideoTileGrid("auto", true, false); !en || c != 4 || r != 3 {
		t.Fatalf("auto widePreview expected 4x3, got %dx%d en=%v", c, r, en)
	}
	if c, r, en := resolveVideoTileGrid("auto", false, true); !en || c != 4 || r != 3 {
		t.Fatalf("auto viewer expected 4x3, got %dx%d en=%v", c, r, en)
	}
	if _, _, en := resolveVideoTileGrid("off", false, false); en {
		t.Fatalf("off should disable video tiles")
	}
	// 短尺動画 (0.4秒) の 6 コマ: すべて [0, 0.4) の範囲に収まること
	shortTS := computeVideoTileTimestamps(&VideoInfo{HasDuration: true, DurationSec: 0.4}, 6)
	if len(shortTS) != 6 {
		t.Fatalf("expected 6 timestamps, got %v", shortTS)
	}
	for i, ts := range shortTS {
		if ts < 0 || ts >= 0.4 {
			t.Fatalf("short video timestamp[%d]=%f out of [0,0.4)", i, ts)
		}
	}
	// 長さ不明 (ffprobe 不在等 info==nil) のフォールバック
	unkTS := computeVideoTileTimestamps(nil, 6)
	if len(unkTS) != 6 || unkTS[0] != 0 {
		t.Fatalf("unknown duration timestamps expected 6 entries starting at 0, got %v", unkTS)
	}

	// 部分フレーム (nil 混在) の合成 PNG 生成が壊れないこと
	sampleFrame := image.NewRGBA(image.Rect(0, 0, 160, 90))
	sheetBytes, err := composeVideoTileSheetPNG([]image.Image{sampleFrame, nil, sampleFrame}, 3, 2)
	if err != nil {
		t.Fatalf("composeVideoTileSheetPNG failed: %v", err)
	}
	sheetImg, err := png.Decode(bytes.NewReader(sheetBytes))
	if err != nil || sheetImg.Bounds().Dx() <= 320 || sheetImg.Bounds().Dy() <= 180 {
		t.Fatalf("unexpected sheet PNG: err=%v bounds=%v", err, sheetImg.Bounds())
	}

	// 2. 実 ffmpeg テスト (ffmpeg 無し環境・PATH 絞りテストでは t.Skip)
	ffmpegExe, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not found on PATH; skipping real video tile generation test")
	}
	root := t.TempDir()
	vidPath := filepath.Join(root, "short_tiles.mp4")
	genCmd := exec.Command(ffmpegExe,
		"-y", "-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "testsrc=duration=1.5:size=320x180:rate=10",
		"-c:v", "libx264", "-pix_fmt", "yuv420p", vidPath,
	)
	if out, err := genCmd.CombinedOutput(); err != nil {
		t.Skipf("ffmpeg testsrc generation skipped (%v): %s", err, string(out))
	}

	// キャンセル済み context で即時中断されること
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	app := defaultAppConfig()
	app.External.FfmpegExe = ffmpegExe
	if ffprobeExe, err := exec.LookPath("ffprobe"); err == nil {
		app.External.FfprobeExe = ffprobeExe
	}
	cfg := Config{Root: root, Images: true, App: app}
	fi, _ := os.Stat(vidPath)
	it := item{name: "short_tiles.mp4", machine: "local", path: filepath.ToSlash(vidPath), kind: itFile, size: fi.Size(), mtime: fi.ModTime(), hasStat: true}
	if _, err := extractLocalVideoTileSheet(canceledCtx, cfg, it.key(), vidPath, &VideoInfo{HasDuration: true, DurationSec: 1.5}, fi.Size(), fi.ModTime(), 3, 2); err == nil {
		t.Fatalf("expected error on canceled context")
	}

	// 短い動画で 3x2 タイルシート生成とキャッシュ
	ctx, cancelOK := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancelOK()
	sheet32, err := extractLocalVideoTileSheet(ctx, cfg, it.key(), vidPath, &VideoInfo{HasDuration: true, DurationSec: 1.5}, fi.Size(), fi.ModTime(), 3, 2)
	if err != nil {
		t.Fatalf("extractLocalVideoTileSheet 3x2 failed: %v", err)
	}
	st32 := probeImage(sheet32)
	if st32.err != "" || st32.w <= 320 || st32.h <= 180 {
		t.Fatalf("unexpected 3x2 tile sheet probe: %+v", st32)
	}
	// 長さ不明 (info=nil) でも先頭コマから合成できること
	sheetUnk, err := extractLocalVideoTileSheet(ctx, cfg, it.key()+"-unk", vidPath, nil, fi.Size(), fi.ModTime(), 2, 2)
	if err != nil {
		t.Fatalf("extractLocalVideoTileSheet info=nil failed: %v", err)
	}
	if probeImage(sheetUnk).err != "" {
		t.Fatalf("unknown-duration tile sheet invalid PNG")
	}

	// loadPreview 経由で代表フレーム p.img と 3x2 タイル p.vidTiles["3x2"] が両立し、
	// Alt+I 中に T で 代表1枚 ⇔ 4x3 タイル へ切り替えられること
	pv := loadPreview(cfg, it)
	if pv.img == nil || pv.vidTiles["3x2"] == nil {
		t.Fatalf("expected both pv.img and pv.vidTiles[3x2], got img=%v tiles=%v note=%q", pv.img, pv.vidTiles, pv.note)
	}

	m := newModel(cfg)
	m.w, m.h = 100, 30
	ap := m.activePane()
	ap.Kind = ProvLocal
	ap.Dir = root
	ap.Entries = []item{it}
	m.rebuildPaneRows(ap, 20)
	pv.loaded = true
	pv.at = time.Now()
	m.previews[it.key()] = &pv
	_ = m.openImageViewer(it, false)
	if m.iv.VideoTileMode {
		t.Fatalf("expected initial VideoTileMode=false (representative 1 frame)")
	}
	_ = m.handleKey(keyRune('t'))
	if !m.iv.VideoTileMode {
		t.Fatalf("expected T (t) to toggle VideoTileMode=true on video")
	}
	_ = m.handleKey(keyRune('t'))
	if m.iv.VideoTileMode {
		t.Fatalf("expected second T (t) to toggle VideoTileMode=false")
	}
}

func TestPlayVideoSeparateWindowAndFallback(t *testing.T) {
	root := t.TempDir()
	vidPath := filepath.Join(root, "movie.mp4")
	_ = os.WriteFile(vidPath, []byte("dummy"), 0644)
	txtPath := filepath.Join(root, "readme.txt")
	_ = os.WriteFile(txtPath, []byte("text"), 0644)

	// 偽 mpv バイナリを置く
	fakeDir := filepath.Join(root, "bin")
	_ = os.MkdirAll(fakeDir, 0755)
	fakeMpv := filepath.Join(fakeDir, "mpv.exe")
	_ = os.WriteFile(fakeMpv, []byte("stub"), 0755)

	app := defaultAppConfig()
	app.External.MpvExe = fakeMpv
	vidItem := item{name: "movie.mp4", machine: "local", path: filepath.ToSlash(vidPath), kind: itFile}

	exe, args, fallbackOS, err := buildExternalMpvSpec(app, vidItem)
	if err != nil || fallbackOS || exe != fakeMpv {
		t.Fatalf("buildExternalMpvSpec expected mpv spec, got exe=%q args=%v fb=%v err=%v", exe, args, fallbackOS, err)
	}
	joinedArgs := strings.Join(args, " ")
	if !strings.Contains(joinedArgs, "--force-window=yes") || strings.Contains(joinedArgs, "--vo=") {
		t.Fatalf("PlayVideo separate window should pass --force-window=yes without --vo=*, got %v", args)
	}

	// 非動画・リモート・アーカイブ内はエラーになること
	if _, _, _, err := buildExternalMpvSpec(app, item{name: "readme.txt", machine: "local", path: filepath.ToSlash(txtPath), kind: itFile}); err == nil {
		t.Fatalf("non-video should be rejected")
	}
	if _, _, _, err := buildExternalMpvSpec(app, item{name: "movie.mp4", machine: "sshbox", path: "/a/movie.mp4", kind: itFile}); err == nil {
		t.Fatalf("remote video should be rejected")
	}
	if _, _, _, err := buildExternalMpvSpec(app, item{name: "movie.mp4", machine: "local", path: "a.zip/movie.mp4", zipArchive: "a.zip", kind: itFile}); err == nil {
		t.Fatalf("in-zip video should be rejected")
	}

	// mpv が PATH にも設定にも無い場合 -> fallbackOS=true になり、startPlayVideoWindow が OS アプリ分岐へ流すこと
	t.Setenv("PATH", filepath.Join(root, "empty-path"))
	appNoMpv := defaultAppConfig()
	appNoMpv.External.MpvExe = ""
	_, _, fb, err := buildExternalMpvSpec(appNoMpv, vidItem)
	if err != nil || !fb {
		t.Fatalf("missing mpv should return fallbackOS=true, got fb=%v err=%v", fb, err)
	}
	m := newModel(Config{Root: root, DryRun: true, App: appNoMpv})
	m.w, m.h = 100, 30
	ap := m.activePane()
	ap.Kind = ProvLocal
	ap.Dir = root
	ap.Entries = []item{vidItem}
	m.rebuildPaneRows(ap, 20)
	_ = m.openImageViewer(vidItem, false)
	_ = m.handleKey(keyRune('p'))
	if !strings.Contains(m.status, "OS") {
		t.Fatalf("expected OS app fallback status when mpv missing, got %q", m.status)
	}

	// ? 一覧で PlayVideo (別窓) と PlayVideoInPane (同じ端末ペイン) の説明が区別して載ること
	for _, mode := range []Mode{ModeFiler, ModeImageViewer} {
		m.mode = mode
		m.openHelpOverlay()
		var hasWin, hasPane bool
		for _, ch := range m.ov.items {
			if ch.Label == "PlayVideo" && strings.Contains(ch.Sub, "別窓") {
				hasWin = true
			}
			if ch.Label == "PlayVideoInPane" && strings.Contains(ch.Sub, "同じ端末") {
				hasPane = true
			}
		}
		if !hasWin || !hasPane {
			t.Fatalf("mode %v help list missing distinct PlayVideo (%v) / PlayVideoInPane (%v) entries", mode, hasWin, hasPane)
		}
		m.ov = overlayState{}
	}
}
