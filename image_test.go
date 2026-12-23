package main

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"golang.org/x/image/bmp"
)

// golang.org/x/image の testdata/gopher-doc.1bpp.lossless.webp (BSD-3-Clause, The Go Authors)
const testWebP = "UklGRrIBAABXRUJQVlA4TKUBAAAvSsAYAA8w//M///MfeJAkbXvaSG7m8Q3GfYSBJekwQztm/IcZlgwnmWImn2BK7aFmBtnVir6q//8VOkFE/xm4baTIu8c48ArEo6+B3zFKYln3pqClSCKX0begFTAXFOLXHSyF8cCNcZEG4OywuA4KVVfJCiArU7GAgJI8+lJP/OKMT/fBAjevg1cYB7YVkFuWga2lyPi5I0HFy5YTpWIHg0RZpkniRVW9odHAKOwosWuOGdxIyn2OvaCDvhg/we6TwadPBPbqBV58MsLmMJ8yZnOWk8SRz4N+QoyPL+MnamzMvcE1rHNEr91F9GKZPVUcS9w7PhhH36suB9qPeYb/oLk6cuTiJ0wOK3m5h1cKjW6EVZCYMK7dxcKCBdgP9HkKr9gkAO2P8GKZGWVdIAatQa+1IDpt6qyorVwdy01xdW8Jkfk6xjEXmVQQ+HQdFr6OKhIN34dXWq0+0qr6EJSCeeVLH9+gvGTLyqM65PQ44ihzlTXxQKjKbAvshXgir7Lil9w4L2bvMycmjQcqXaMCO6BlY28i+FOLzbfI1vEqxAhotocAAA=="

func testImage(w, h int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.NRGBA{uint8(x), uint8(y), 200, 255})
		}
	}
	return img
}

// writeTestImages は png・jpg・gif・bmp・webp の画像を dir に書き、名前ごとの縦横を返す
func writeTestImages(t *testing.T, dir string) map[string][2]int {
	t.Helper()
	img := testImage(64, 32)
	enc := map[string]func(*bytes.Buffer) error{
		"a.png": func(b *bytes.Buffer) error { return png.Encode(b, img) },
		"b.jpg": func(b *bytes.Buffer) error { return jpeg.Encode(b, img, nil) },
		"c.gif": func(b *bytes.Buffer) error { return gif.Encode(b, img, nil) },
		"d.bmp": func(b *bytes.Buffer) error { return bmp.Encode(b, img) },
	}
	sizes := map[string][2]int{}
	for name, f := range enc {
		var b bytes.Buffer
		if err := f(&b); err != nil {
			t.Fatal(name, err)
		}
		os.WriteFile(filepath.Join(dir, name), b.Bytes(), 0o644)
		sizes[name] = [2]int{64, 32}
	}
	wb, _ := base64.StdEncoding.DecodeString(testWebP)
	os.WriteFile(filepath.Join(dir, "e.webp"), wb, 0o644)
	c, _, err := image.DecodeConfig(bytes.NewReader(wb))
	if err != nil {
		t.Fatal("webp", err)
	}
	sizes["e.webp"] = [2]int{c.Width, c.Height}
	return sizes
}

func TestDecodeFormats(t *testing.T) {
	dir := t.TempDir()
	for name, wh := range writeTestImages(t, dir) {
		s := probeImage(filepath.Join(dir, name))
		if s.err != "" || s.w != wh[0] || s.h != wh[1] {
			t.Errorf("%s: probe %+v", name, s)
			continue
		}
		pl, ok := planImage(s, 20, 10, 8, 16)
		if !ok {
			t.Errorf("%s: plan", name)
			continue
		}
		b, err := renderImage(pl, parseHex(mocha.Base))
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		out, err := png.Decode(bytes.NewReader(b))
		if err != nil {
			t.Errorf("%s: 出した PNG を読めない: %v", name, err)
			continue
		}
		// 下地は c×r セルの大きさ
		if out.Bounds().Dx() != pl.c*8 || out.Bounds().Dy() != pl.r*16 {
			t.Errorf("%s: %v want %dx%d", name, out.Bounds(), pl.c*8, pl.r*16)
		}
	}
	// 画像として読めないもの
	os.WriteFile(filepath.Join(dir, "x.png"), []byte("not png"), 0o644)
	if s := probeImage(filepath.Join(dir, "x.png")); s.err == "" {
		t.Error("壊れた png")
	}
}

// 自前の PNG (RGB・Sub) は標準のデコーダで元の色に戻る
func TestEncodeRGB(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 7, 5))
	for i := range src.Pix {
		src.Pix[i] = uint8(i * 37)
	}
	for i := 3; i < len(src.Pix); i += 4 {
		src.Pix[i] = 255
	}
	out, err := png.Decode(bytes.NewReader(encodeRGB(src)))
	if err != nil {
		t.Fatal(err)
	}
	for y := 0; y < 5; y++ {
		for x := 0; x < 7; x++ {
			r1, g1, b1, _ := src.At(x, y).RGBA()
			r2, g2, b2, _ := out.At(x, y).RGBA()
			if r1 != r2 || g1 != g2 || b1 != b2 {
				t.Fatalf("(%d,%d) %v != %v", x, y, src.At(x, y), out.At(x, y))
			}
		}
	}
}

// 透明な部分は下地の色になる
func TestRenderImageBackground(t *testing.T) {
	dir := t.TempDir()
	img := image.NewNRGBA(image.Rect(0, 0, 8, 8)) // 全部透明
	var b bytes.Buffer
	png.Encode(&b, img)
	p := filepath.Join(dir, "t.png")
	os.WriteFile(p, b.Bytes(), 0o644)
	pl, _ := planImage(probeImage(p), 10, 10, 8, 16)
	data, err := renderImage(pl, parseHex(mocha.Base))
	if err != nil {
		t.Fatal(err)
	}
	out, _ := png.Decode(bytes.NewReader(data))
	if r, g, bl, _ := out.At(3, 3).RGBA(); r>>8 != 0x1e || g>>8 != 0x1e || bl>>8 != 0x2e {
		t.Errorf("下地の色でない: %v", out.At(3, 3))
	}
}

func TestPlanImage(t *testing.T) {
	src := imgSrc{path: "x", w: 1600, h: 900}
	pl, ok := planImage(src, 50, 20, 8, 16) // 400x320 ピクセルの欄
	if !ok {
		t.Fatal("plan")
	}
	if pl.tw != 400 || pl.th != 225 || pl.c != 50 || pl.r != 15 {
		t.Errorf("横長: %+v", pl)
	}
	pl, _ = planImage(imgSrc{path: "x", w: 300, h: 1200}, 50, 20, 8, 16)
	if pl.th != 320 || pl.tw != 80 || pl.c != 10 || pl.r != 20 {
		t.Errorf("縦長: %+v", pl)
	}
	// 元より大きくしない
	pl, _ = planImage(imgSrc{path: "x", w: 30, h: 20}, 50, 20, 8, 16)
	if pl.tw != 30 || pl.th != 20 || pl.c != 4 || pl.r != 2 {
		t.Errorf("小さい: %+v", pl)
	}
	if _, ok := planImage(imgSrc{path: "x", w: 30, h: 20, err: "x"}, 50, 20, 8, 16); ok {
		t.Error("err")
	}
	if _, ok := planImage(src, 1, 20, 8, 16); ok {
		t.Error("狭い")
	}
	// ファイルが変われば別のキー
	a, _ := planImage(imgSrc{path: "x", w: 30, h: 20, stamp: "1"}, 50, 20, 8, 16)
	b, _ := planImage(imgSrc{path: "x", w: 30, h: 20, stamp: "2"}, 50, 20, 8, 16)
	if a.key == b.key {
		t.Error("stamp がキーに入っていない")
	}
}

func TestKittySeq(t *testing.T) {
	data := bytes.Repeat([]byte{1, 2, 3, 4, 5}, 5000)
	s := kittyTransmit(data, 4401, 10, 5)
	if !strings.HasPrefix(s, "\x1b_Ga=T,f=100,t=d,i=4401,p=1,c=10,r=5,C=1,q=2,m=1;") {
		t.Errorf("先頭: %q", s[:60])
	}
	var all strings.Builder
	parts := strings.Split(strings.TrimSuffix(s, "\x1b\\"), "\x1b\\")
	for i, p := range parts {
		_, payload, _ := strings.Cut(p, ";")
		if len(payload) > kittyChunk {
			t.Errorf("チャンク %d が %d 文字", i, len(payload))
		}
		more := strings.Contains(p, "m=1;")
		if more != (i < len(parts)-1) {
			t.Errorf("チャンク %d の m", i)
		}
		all.WriteString(payload)
	}
	got, err := base64.StdEncoding.DecodeString(all.String())
	if err != nil || !bytes.Equal(got, data) {
		t.Errorf("データが戻らない: %v", err)
	}
	// 画面の幅の計算と、Bubble Tea の行の切り詰めでは、送信のシーケンスは幅 0 で、壊れない
	line := s + "\x1b[10C" + "abc"
	if ansi.StringWidth(line) != 3 || ansi.Truncate(line, 80, "") != line {
		t.Error("ansi が送信のシーケンスを文字として数える")
	}
	if kittyDelete(4401) != "\x1b_Ga=d,d=I,i=4401,q=2\x1b\\" {
		t.Error("delete")
	}
}

func TestParseProbe(t *testing.T) {
	r := parseProbe("\x1b[6;16;8t\x1b[4;800;1600t\x1b_Gi=4400;OK\x1b\\\x1b[?62;22c", 4400, 200, 50)
	if !r.kitty || r.cw != 8 || r.ch != 16 || r.src != "CSI 16 t" {
		t.Errorf("%+v", r)
	}
	r = parseProbe("\x1b[4;800;1600t\x1b_Gi=4400;ENOTSUPPORTED\x1b\\\x1b[?62c", 4400, 200, 50)
	if r.kitty || r.cw != 8 || r.ch != 16 {
		t.Errorf("14t: %+v", r)
	}
	r = parseProbe("\x1b[?1;2c", 4400, 200, 50)
	if r.kitty || r.cw != 0 {
		t.Errorf("応答なし: %+v", r)
	}
	if w, h := cellSize(r, ""); w != 9 || h != 19 {
		t.Error("既定のセル")
	}
	if w, h := cellSize(r, "10x20"); w != 10 || h != 20 {
		t.Error("--cell")
	}
	for v, want := range map[string]string{"auto": "auto", "": "auto", "0": "off", "off": "off", "1": "on", "ON": "on"} {
		if got, err := imageMode(v, false); err != nil || got != want {
			t.Errorf("imageMode(%q) = %s", v, got)
		}
	}
	if got, _ := imageMode("on", true); got != "off" {
		t.Error("--no-images")
	}
	if _, err := imageMode("x", false); err == nil {
		t.Error("不正な値")
	}
}

// 画像を出さないフレームになったら、同じ書き込みの末尾で画像を消す
func TestTermOut(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "out")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	o := newTermOut(f, 4401)
	read := func() string {
		b, _ := os.ReadFile(f.Name())
		f.Truncate(0)
		f.Seek(0, 0)
		return string(b)
	}
	del := kittyDelete(4401)
	o.setWant(true)
	o.Write([]byte("a" + kittyTransmit([]byte{1}, 4401, 1, 1)))
	if strings.Contains(read(), del) {
		t.Error("画像を出すフレームで消した")
	}
	o.setWant(false)
	o.Write([]byte("b"))
	if got := read(); got != "b"+del {
		t.Errorf("画像を出さないフレームで消さない: %q", got)
	}
	o.Write([]byte("c"))
	if got := read(); got != "c" {
		t.Errorf("消した後も消す: %q", got)
	}
	// 古いフレーム (画像あり) が、画像を出さないと決まった後に書かれても、同じ書き込みの中で消す
	s := "d" + kittyTransmit([]byte{1}, 4401, 1, 1)
	o.Write([]byte(s))
	if got := read(); got != s+del {
		t.Errorf("古いフレーム: %q", got)
	}
	// 別の画像 ID の送信には反応しない
	o.Write([]byte(kittyTransmit([]byte{1}, 4300, 1, 1)))
	if got := read(); strings.Contains(got, del) {
		t.Error("ほかの画像 ID")
	}
}

// imageModel は画像のファイル name と、テキストのファイルを記録したモデル (画像の表示あり。端末への書き込みは無し)
func imageModel(t *testing.T, name string) *model {
	t.Helper()
	root := t.TempDir()
	proj := filepath.Join(root, "proj")
	os.MkdirAll(proj, 0o755)
	writeTestImages(t, proj)
	var b bytes.Buffer
	png.Encode(&b, testImage(800, 600))
	os.WriteFile(filepath.Join(proj, "big.png"), b.Bytes(), 0o644)
	os.WriteFile(filepath.Join(proj, "t.txt"), []byte("hello"), 0o644)
	os.MkdirAll(filepath.Join(root, "state"), 0o755)
	m := newModel(Config{Root: filepath.ToSlash(root), Images: true, StartLeft: filepath.ToSlash(proj), StartRight: filepath.ToSlash(proj)})
	showFound(m, &m.tabs[0].Panes[0], filepath.Join(proj, name), filepath.Join(proj, "t.txt"))
	m.kit = newKittyState(nil, 4401, 8, 16, true)
	m.w, m.h = 120, 30
	m.rebuild()
	return m
}

var reAdv = regexp.MustCompile(`\x1b\[(\d+)C`)

// cellWidth は 1 行の画面上の幅 (カーソルを進める分も数える)
func cellWidth(l string) int {
	n := ansi.StringWidth(l)
	for _, m := range reAdv.FindAllStringSubmatch(l, -1) {
		k, _ := strconv.Atoi(m[1])
		n += k
	}
	return n
}

// runCmds はコマンドを実行してメッセージを集める (tea.Batch は中を展開する)
func runCmds(c tea.Cmd) []tea.Msg {
	if c == nil {
		return nil
	}
	switch msg := c().(type) {
	case nil:
		return nil
	case tea.BatchMsg:
		var out []tea.Msg
		for _, cc := range msg {
			out = append(out, runCmds(cc)...)
		}
		return out
	default:
		return []tea.Msg{msg}
	}
}

// drive は Update を回して、プレビュー・画像の読み込みを終わらせる
func drive(m *model, first tea.Msg) {
	_, cmd := m.Update(first)
	for i := 0; i < 8 && cmd != nil; i++ {
		var next []tea.Cmd
		for _, msg := range runCmds(cmd) {
			_, c := m.Update(msg)
			next = append(next, c)
		}
		cmd = tea.Batch(next...)
	}
}

func TestImagePreviewView(t *testing.T) {
	for _, name := range []string{"big.png", "a.png", "b.jpg", "c.gif", "d.bmp", "e.webp"} {
		m := imageModel(t, name)
		drive(m, nil)
		v := m.View()
		if !m.frameImg {
			t.Errorf("%s: 画像を出していない\n%s", name, ansi.Strip(v))
			continue
		}
		lines := strings.Split(v, "\n")
		if len(lines) != m.h {
			t.Errorf("%s: 行数 %d", name, len(lines))
		}
		n := 0
		for i, l := range lines {
			if w := cellWidth(l); w != m.w {
				t.Errorf("%s: %d 行目の幅 %d", name, i, w)
			}
			n += strings.Count(l, placePrefix(4401))
			if strings.Contains(l, "\x1b_Ga=T") || strings.Contains(l, "\x1b_Ga=t") {
				t.Errorf("%s: 行に画像のデータが入っている", name)
			}
		}
		if n != 1 {
			t.Errorf("%s: 置く命令は 1 回のはず: %d", name, n)
		}
		if !strings.HasPrefix(m.frameUpload, "\x1b_Ga=t,f=100,t=d,i=4401,") {
			t.Errorf("%s: データの送信が用意されていない", name)
		}
		pw, _ := m.previewSize()
		if pl, _ := m.imagePlan(m.previewSize()); pl.c > pw-1 {
			t.Errorf("%s: 画像が欄の最後の列にかかる %d / %d", name, pl.c, pw)
		}

		// ヘルプを開くと画像を出さない。閉じると戻る
		drive(m, keyRune('?'))
		if m.View(); m.frameImg {
			t.Errorf("%s: ヘルプで画像が残る", name)
		}
		drive(m, tea.KeyMsg{Type: tea.KeyEsc})
		if m.View(); !m.frameImg {
			t.Errorf("%s: ヘルプを閉じても画像が戻らない", name)
		}
		// テキストを選ぶと画像を出さない
		drive(m, tea.KeyMsg{Type: tea.KeyDown})
		if v := m.View(); m.frameImg || !strings.Contains(v, "hello") {
			t.Errorf("%s: テキストで画像が残る", name)
		}
		// 戻ると画像 (作り直さずキャッシュから)。続けて動かしたときはプレビューを替えないので (rdp.go)、間を空けたことにする
		m.pvMoved = time.Time{}
		_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyUp})
		if m.View(); !m.frameImg {
			t.Errorf("%s: 戻っても画像が出ない", name)
		}
		for _, msg := range runCmds(cmd) {
			if _, ok := msg.(imgMsg); ok {
				t.Errorf("%s: キャッシュがあるのに作り直した", name)
			}
		}
	}
}

// 大きさが変わったら、新しい大きさで作り直す
func TestImageResize(t *testing.T) {
	m := imageModel(t, "big.png")
	drive(m, nil)
	pl1, _ := m.imagePlan(m.previewSize())
	_, cmd := m.Update(tea.WindowSizeMsg{Width: 90, Height: 40})
	if m.View(); m.frameImg {
		t.Error("作り直す前に古い大きさの画像を出した")
	}
	for _, msg := range runCmds(cmd) {
		m.Update(msg)
	}
	pl2, _ := m.imagePlan(m.previewSize())
	if m.View(); pl1.key == pl2.key || !m.frameImg {
		t.Errorf("大きさが変わっても作り直さない: %s / %s", pl1.key, pl2.key)
	}
	// z で広げても作り直す
	drive(m, keyRune('z'))
	pl3, _ := m.imagePlan(m.previewSize())
	v := m.View()
	if pl3.key == pl2.key || !m.frameImg {
		t.Error("z")
	}
	for i, l := range strings.Split(v, "\n") {
		if w := cellWidth(l); w != m.w {
			t.Errorf("z: %d 行目の幅 %d", i, w)
		}
	}
}

// 画面が狭すぎるときは画像を出さない
func TestImageTooSmall(t *testing.T) {
	m := imageModel(t, "big.png")
	drive(m, nil)
	drive(m, tea.WindowSizeMsg{Width: 40, Height: 10})
	if m.View(); m.frameImg {
		t.Error("狭い画面で画像")
	}
}

// Kitty graphics を使わないときは、縦横の大きさを情報に出し、中身は出さない
func TestImageInfoOnly(t *testing.T) {
	m := imageModel(t, "big.png")
	m.kit = nil
	m.cfg.Images = false
	m.previewSync()
	p := m.previews[m.current().key()]
	if p.img != nil || !strings.Contains(p.info, "800x600") || !strings.Contains(p.note, "Kitty graphics") {
		t.Errorf("%+v", p)
	}
	if v := m.View(); m.frameImg || strings.Contains(v, "\x1b_G") {
		t.Error("画像を出した")
	}
}

// View() が m.kit.out.setWant(m.frameImg) を正しく設定し、画像表示フレームで即削除されないこと、
// および Alt+I / j / Esc でイメージビューアが画像を出し非表示時に削除することを確かめる
func TestImageTermOutWantAndViewer(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "out")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	out := newTermOut(f, 4401)
	readWritten := func() string {
		b, _ := os.ReadFile(f.Name())
		f.Truncate(0)
		f.Seek(0, 0)
		return string(b)
	}

	m := imageModel(t, "big.png")
	m.kit = newKittyState(out, 4401, 8, 16, true)
	drive(m, nil)

	// 1. 一覧プレビュー欄での描画 -> want=true になり Write() が kittyDelete を付けない
	v := m.View()
	if !m.frameImg || !strings.Contains(v, placePrefix(4401)) {
		t.Fatalf("プレビュー欄で画像シーケンスが出ていない (frameImg=%v)", m.frameImg)
	}
	out.Write([]byte(v))
	got := readWritten()
	if strings.Contains(got, kittyDelete(4401)) {
		t.Fatalf("画像出力フレームなのに termOut が即削除シーケンスを付けた")
	}
	// データは同じ書き込みの先頭に 1 度だけ付く。同じ画像のまま行が変わっても送り直さない
	if !strings.HasPrefix(got, "\x1b_Ga=t,f=100,t=d,i=4401,") || !strings.Contains(got, placePrefix(4401)) {
		t.Fatalf("置く前にデータを送っていない: %.80q", got)
	}
	out.Write([]byte(v + " "))
	if got := readWritten(); strings.Contains(got, "\x1b_Ga=t") {
		t.Fatalf("同じ画像のデータを送り直した")
	}

	// 2. Alt+I (ImageViewer) を開く -> フルスクリーンサイズで画像再生成 & 表示
	cmd := m.executeCommandString("ImageViewer", false)
	for _, msg := range runCmds(cmd) {
		m.Update(msg)
	}
	// previewMsg / imgMsg を最後まで処理
	for i := 0; i < 6 && cmd != nil; i++ {
		var next []tea.Cmd
		for _, msg := range runCmds(cmd) {
			_, c := m.Update(msg)
			next = append(next, c)
		}
		cmd = tea.Batch(next...)
	}
	v2 := m.View()
	if m.mode != ModeImageViewer || !m.frameImg || !strings.Contains(v2, placePrefix(4401)) {
		t.Fatalf("ImageViewer で画像が出ていない (mode=%v frameImg=%v)", m.mode, m.frameImg)
	}
	out.Write([]byte(v2))
	if got := readWritten(); strings.Contains(got, kittyDelete(4401)) {
		t.Fatalf("ImageViewer フレームで termOut が即削除シーケンスを付けた")
	}
	for i, l := range strings.Split(v2, "\n") {
		if w := cellWidth(l); w != m.w {
			t.Errorf("ImageViewer line %d width=%d want %d", i, w, m.w)
		}
	}

	// 3. ? でヘルプオーバーレイを開くと frameImg=false -> termOut.Write が kittyDelete を付ける
	drive(m, keyRune('?'))
	vHelp := m.View()
	if m.frameImg {
		t.Fatal("ヘルプ表示中に frameImg が true")
	}
	out.Write([]byte(vHelp))
	if got := readWritten(); !strings.Contains(got, kittyDelete(4401)) {
		t.Fatal("画像非表示フレームで termOut が削除シーケンスを付けていない")
	}
}

func pumpCmds(m *model, cmd tea.Cmd, limit int) {
	for i := 0; i < limit && cmd != nil; i++ {
		var next []tea.Cmd
		for _, msg := range runCmds(cmd) {
			_, c := m.Update(msg)
			if c != nil {
				next = append(next, c)
			}
		}
		cmd = tea.Batch(next...)
	}
}

func TestImageThumbnailGridKittyNavigationSelectionDeleteAndCache(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "out-thumb")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	out := newTermOut(f, 4401)
	readWritten := func() string {
		b, _ := os.ReadFile(f.Name())
		f.Truncate(0)
		f.Seek(0, 0)
		return string(b)
	}

	root := t.TempDir()
	album := filepath.Join(root, "album")
	if err := os.MkdirAll(album, 0o755); err != nil {
		t.Fatal(err)
	}
	// 8 枚の画像を用意し、1 画面に収まりきらないスクロール＋可視領域のみキャッシュを検証する
	for i := 1; i <= 8; i++ {
		p := filepath.Join(album, fmt.Sprintf("img%02d.png", i))
		var buf bytes.Buffer
		_ = png.Encode(&buf, testImage(240, 180))
		if err := os.WriteFile(p, buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	m := newModel(Config{Root: root, Images: true})
	m.w, m.h = 200, 22 // 3 列の配置で一覧のペインは 74 桁・ビューアの本体 17 行 -> 3列 x 2行 = 6タイル可視 (7..8枚目は画面外)
	m.kit = newKittyState(out, 4401, 8, 16, true)
	ap := m.activePane()
	openPaneDirSync(m, ap, ProvLocal, root, "local:"+normLocal(album))
	m.rebuildPaneRows(ap, m.listHeight())

	// 1. ファイラーでフォルダにカーソルを合わせて ImageViewer (Alt+I) -> 自動でサムネイル格子で開く
	cmd := m.executeCommandString("ImageViewer", false)
	pumpCmds(m, cmd, 30)

	if m.mode != ModeImageViewer || !m.iv.ThumbMode {
		t.Fatalf("opening dir via ImageViewer should enter ThumbMode: mode=%v thumb=%v", m.mode, m.iv.ThumbMode)
	}
	if len(m.iv.Items) != 8 {
		t.Fatalf("expected 8 images in album, got %d", len(m.iv.Items))
	}

	// 可視領域 (6タイル) を作り終えてから、次の画面 (7・8 枚目) を先に作る
	if len(m.kit.thumbs) != 8 {
		t.Fatalf("expected visible 6 + next page 2 thumbnails cached, got %d", len(m.kit.thumbs))
	}
	if m.previews[m.iv.Items[6].key()] == nil || m.previews[m.iv.Items[7].key()] == nil {
		t.Fatalf("next-page items 7/8 should be prefetched")
	}

	// 2. Kitty 描画確認・cellWidth == m.w (ビューアは一覧のペインの中、ほかの列はそのまま)
	vThumb := m.View()
	if !strings.Contains(vThumb, placePrefix(4411)) || strings.Contains(vThumb, "a=T,") || strings.Contains(vThumb, "a=t,") {
		t.Fatalf("thumbnail grid lines should carry only Kitty place commands (4411+), not image data")
	}
	out.Write([]byte(vThumb))
	if got := readWritten(); !strings.Contains(got, "_Ga=t,f=100,t=d,i=4411,") {
		t.Fatalf("termOut should upload thumbnail data for 4411 with the first placing frame")
	}
	for i, l := range strings.Split(vThumb, "\n") {
		if w := cellWidth(l); w != m.w {
			t.Errorf("200x22 thumb line %d width=%d want %d", i, w, m.w)
		}
	}

	// 3. hjkl / 矢印移動 (j で 1 行下へ -> index 0 から +3 = index 3、l で +1 = index 4、さらに j で行7へスクロール)
	m.handleKey(keyRune('j'))
	if m.iv.Index != 3 {
		t.Fatalf("j in 3-col grid should move index 0 -> 3, got %d", m.iv.Index)
	}
	m.handleKey(keySpecial(tea.KeyRight))
	if m.iv.Index != 4 {
		t.Fatalf("Right in grid should move index 3 -> 4, got %d", m.iv.Index)
	}
	m.handleKey(keySpecial(tea.KeyLeft))
	if m.iv.Index != 3 {
		t.Fatalf("Left in grid should move index 4 -> 3, got %d", m.iv.Index)
	}
	cmd = m.handleKey(keyRune('j'))
	pumpCmds(m, cmd, 20)
	if m.iv.Index != 6 || m.iv.ThumbScroll < 1 {
		t.Fatalf("j to bottom row failed: idx=%d scroll=%d", m.iv.Index, m.iv.ThumbScroll)
	}
	m.handleKey(keySpecial(tea.KeyUp))
	if m.iv.Index != 3 {
		t.Fatalf("Up in grid should move index 6 -> 3, got %d", m.iv.Index)
	}

	// 4. Space (Select) で選択、T (ThumbnailEx) / Enter で 1 枚表示に戻る・termOut が余分なサムネイル ID を消す
	m.handleKey(keyRune(' '))
	if !ap.Marked[m.iv.Items[3].key()] || m.iv.Index != 4 {
		t.Fatalf("Space should mark idx 3 and step to 4: marked=%v idx=%d", ap.Marked[m.iv.Items[3].key()], m.iv.Index)
	}
	cmd = m.handleKey(keySpecial(tea.KeyEnter))
	pumpCmds(m, cmd, 10)
	if m.iv.ThumbMode || m.iv.Index != 4 {
		t.Fatalf("Enter should switch back to single-image view at index 4, got thumb=%v idx=%d", m.iv.ThumbMode, m.iv.Index)
	}
	vSingle := m.View()
	out.Write([]byte(vSingle))
	if got := readWritten(); !strings.Contains(got, kittyDelete(4411)) {
		t.Fatalf("switching from thumbnail grid to single view should delete old thumbnail IDs")
	}
	// T で再びサムネイル一覧へ切替できる
	cmd = m.handleKey(keyRune('t'))
	pumpCmds(m, cmd, 10)
	if !m.iv.ThumbMode {
		t.Fatalf("t should toggle back to thumbnail grid")
	}

	// 5. D (Delete) が現在フォーカス中のタイル画像に効き、確認後削除＋サムネイル一覧も同期されること
	m.appCfg.General.UseTrash = false
	ap.clearMarks()
	m.iv.Index = 2
	targetPath := filepath.FromSlash(m.iv.Items[2].path)
	m.handleKey(keyRune('d'))
	if m.ov.kind != ovConfirm || len(m.ov.cnfItems) != 1 || m.ov.cnfItems[0].path != m.iv.Items[2].path {
		t.Fatalf("D in ModeImageViewer did not prompt confirm for focused image: ov=%v items=%v", m.ov.kind, m.ov.cnfItems)
	}
	_ = m.handleKey(keyRune('y'))
	waitTaskQueueDrain(t, m)
	if _, statErr := os.Stat(targetPath); !os.IsNotExist(statErr) {
		t.Fatalf("Delete inside ModeImageViewer did not delete focused image %s", targetPath)
	}
	// reload (dirLoadedMsg) → syncImageViewerFromPane を流して 7 件へ同期
	reloadCmd := m.loadPaneDir(ap, "")
	for _, msg := range runCmds(reloadCmd) {
		m.Update(msg)
	}
	if len(m.iv.Items) != 7 {
		t.Fatalf("expected ModeImageViewer items synced to 7 after delete, got %d", len(m.iv.Items))
	}
}

func TestImageThumbnailGridNonKittyAndZipImages(t *testing.T) {
	// 1. Kitty 非対応時はファイル名格子になりエスケープシーケンスを出さない
	root := t.TempDir()
	for i := 1; i <= 5; i++ {
		var buf bytes.Buffer
		_ = png.Encode(&buf, testImage(120, 90))
		if err := os.WriteFile(filepath.Join(root, fmt.Sprintf("pic%d.png", i)), buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	m := newModel(Config{Root: root, Images: false})
	m.w, m.h = 90, 26
	ap := m.activePane()
	openPaneDirSync(m, ap, ProvLocal, root, "first")

	m.handleKey(keyRune(' ')) // pic1.png マーク (次カーソルは pic2.png)
	_ = m.executeCommandString("ThumbnailEx", false)
	if m.mode != ModeImageViewer || !m.iv.ThumbMode {
		t.Fatalf("ThumbnailEx from filer failed: mode=%v thumb=%v", m.mode, m.iv.ThumbMode)
	}
	v := m.View()
	if strings.Contains(v, "\x1b_G") {
		t.Fatalf("non-Kitty thumbnail grid must not emit Kitty escape sequences")
	}
	plain := ansi.Strip(v)
	for i := 1; i <= 5; i++ {
		if !strings.Contains(plain, fmt.Sprintf("pic%d.png", i)) {
			t.Fatalf("filename grid missing pic%d.png:\n%s", i, plain)
		}
	}
	for i, l := range strings.Split(v, "\n") {
		if cw := cellWidth(l); cw != m.w {
			t.Errorf("non-Kitty thumb line %d width=%d want %d", i, cw, m.w)
		}
	}

	// 2. ZIP の中の画像でもサムネイル格子が動くこと (Kitty 有効でも有効)
	zipPath := filepath.Join(root, "gallery.zip")
	zf, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(zf)
	for i := 1; i <= 3; i++ {
		var buf bytes.Buffer
		_ = png.Encode(&buf, testImage(100, 80))
		w, _ := zw.Create(fmt.Sprintf("z%d.png", i))
		_, _ = w.Write(buf.Bytes())
	}
	zw.Close()
	zf.Close()

	mZip := newModel(Config{Root: root, Images: true})
	mZip.w, mZip.h = 200, 28
	mZip.kit = newKittyState(nil, 4401, 8, 16, true)
	openPaneDirSync(mZip, mZip.activePane(), ProvLocal, root, "local:"+normLocal(zipPath))
	cmd := mZip.executeCommandString("ImageViewer", false)
	pumpCmds(mZip, cmd, 20)

	if mZip.mode != ModeImageViewer || !mZip.iv.ThumbMode || len(mZip.iv.Items) != 3 {
		t.Fatalf("zip gallery ImageViewer failed: mode=%v thumb=%v len=%d", mZip.mode, mZip.iv.ThumbMode, len(mZip.iv.Items))
	}
	if len(mZip.kit.thumbs) != 3 {
		t.Fatalf("zip gallery should cache 3 Kitty thumbnails, got %d", len(mZip.kit.thumbs))
	}
	vZip := mZip.View()
	if !strings.Contains(vZip, placePrefix(4411)) {
		t.Fatalf("zip gallery missing Kitty place sequence")
	}
	// l で次、Enter で 1 枚表示
	mZip.handleKey(keyRune('l'))
	if mZip.iv.Index != 1 {
		t.Fatalf("zip gallery l idx=%d want 1", mZip.iv.Index)
	}
	mZip.handleKey(keySpecial(tea.KeyEnter))
	if mZip.iv.ThumbMode || mZip.iv.Index != 1 {
		t.Fatalf("zip gallery Enter -> single view failed: thumb=%v idx=%d", mZip.iv.ThumbMode, mZip.iv.Index)
	}
}
