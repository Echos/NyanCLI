package main

// 画像の表示の段ごとの時間 (NYANCLI_PERF=1 のときだけ動く)。go test -run TestPerfImage -v
// 画像は試験の中で作る (写真に近い、ノイズと図形のある画像)。NYANCLI_PERF_IMAGES に画像の置き場所を指定すると、
// そこへ書き出して使い回す (WebP は ffmpeg で作ったものがあれば測る)。

import (
	"bytes"
	"fmt"
	"image"
	"image/gif"
	"image/jpeg"
	"image/png"
	"math"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"golang.org/x/image/bmp"
)

// photoImage は写真に近い画像 (なだらかな明るさ・細かいノイズ・円) を作る
func photoImage(w, h int, seed int64) *image.RGBA {
	rng := rand.New(rand.NewSource(seed))
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	type c struct {
		x, y, r float64
		col     [3]int
	}
	var cs []c
	for i := 0; i < 60; i++ {
		cs = append(cs, c{rng.Float64() * float64(w), rng.Float64() * float64(h), (0.02 + rng.Float64()*0.12) * float64(w),
			[3]int{rng.Intn(256), rng.Intn(256), rng.Intn(256)}})
	}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			r := 128 + int(100*math.Sin(float64(x)/float64(w)*7))
			g := 128 + int(100*math.Sin(float64(y)/float64(h)*5))
			b := 128 + int(100*math.Sin(float64(x+y)/float64(w+h)*9))
			n := int(rng.Int63()&15) - 8
			o := y*img.Stride + x*4
			img.Pix[o], img.Pix[o+1], img.Pix[o+2], img.Pix[o+3] = clamp8(r+n), clamp8(g+n), clamp8(b+n), 255
		}
	}
	for _, k := range cs {
		for y := max(0, int(k.y-k.r)); y < min(h, int(k.y+k.r)); y++ {
			for x := max(0, int(k.x-k.r)); x < min(w, int(k.x+k.r)); x++ {
				if (float64(x)-k.x)*(float64(x)-k.x)+(float64(y)-k.y)*(float64(y)-k.y) < k.r*k.r {
					o := y*img.Stride + x*4
					for j := 0; j < 3; j++ {
						img.Pix[o+j] = uint8((int(img.Pix[o+j]) + k.col[j]) / 2)
					}
				}
			}
		}
	}
	return img
}

func clamp8(v int) uint8 { return uint8(max(0, min(255, v))) }

type perfImg struct{ name, path string }

func perfImages(t testing.TB) []perfImg {
	dir := os.Getenv("NYANCLI_PERF_IMAGES")
	if dir == "" {
		dir = t.TempDir()
	}
	os.MkdirAll(dir, 0o755)
	var out []perfImg
	write := func(name string, enc func(*os.File) error) {
		p := filepath.Join(dir, name)
		if _, err := os.Stat(p); err != nil {
			f, err := os.Create(p)
			if err != nil {
				t.Fatal(err)
			}
			if err := enc(f); err != nil {
				t.Fatal(err)
			}
			f.Close()
		}
		out = append(out, perfImg{name, p})
	}
	for _, s := range [][2]int{{640, 480}, {1920, 1080}, {4000, 3000}, {6000, 4000}} {
		w, h := s[0], s[1]
		var src *image.RGBA
		get := func() *image.RGBA {
			if src == nil {
				src = photoImage(w, h, int64(w))
			}
			return src
		}
		base := fmt.Sprintf("%dx%d", w, h)
		write(base+".jpg", func(f *os.File) error { return jpeg.Encode(f, get(), &jpeg.Options{Quality: 90}) })
		write(base+".png", func(f *os.File) error { return png.Encode(f, get()) })
		if w == 4000 {
			write(base+".bmp", func(f *os.File) error { return bmp.Encode(f, get()) })
			write(base+".gif", func(f *os.File) error { return gif.Encode(f, get(), nil) })
			// EXIF の向き 6 (90 度回して表示する。スマートフォンの縦の写真)
			write(base+"_rot.jpg", func(f *os.File) error {
				var b bytes.Buffer
				if err := jpeg.Encode(&b, get(), &jpeg.Options{Quality: 90}); err != nil {
					return err
				}
				exif := []byte{0xFF, 0xE1, 0, 34, 'E', 'x', 'i', 'f', 0, 0, 'M', 'M', 0, 42, 0, 0, 0, 8, 0, 1, 0x01, 0x12, 0, 3, 0, 0, 0, 1, 0, 6, 0, 0, 0, 0, 0, 0}
				f.Write(b.Bytes()[:2])
				f.Write(exif)
				_, err := f.Write(b.Bytes()[2:])
				return err
			})
			if ff, err := exec.LookPath("ffmpeg"); err == nil {
				p := filepath.Join(dir, base+".webp")
				if _, err := os.Stat(p); err != nil {
					exec.Command(ff, "-v", "error", "-y", "-i", filepath.Join(dir, base+".png"), p).Run()
				}
				if _, err := os.Stat(p); err == nil {
					out = append(out, perfImg{base + ".webp", p})
				}
			}
		}
	}
	return out
}

func ms(d time.Duration) string { return fmt.Sprintf("%7.1f", float64(d.Microseconds())/1000) }

// TestPerfImageStages はビューア (欄いっぱい)・プレビュー・サムネイルの 1 枚を作る段ごとの時間
func TestPerfImageStages(t *testing.T) {
	if os.Getenv("NYANCLI_PERF") != "1" {
		t.Skip("NYANCLI_PERF=1 のときだけ")
	}
	bg := parseHex(mocha.Base)
	type target struct {
		name       string
		cols, rows int
		kind       string
	}
	// セル 9x17 (GUI 版の既定の文字、拡大率 100%)
	targets := []target{
		{"ビューア(小の窓 1600x900: 64x45 セル)", 64, 45, "view"},
		{"ビューア(最大化 4K 150%: 140x100 セル)", 140, 100, "view"},
		{"プレビュー(45x25 セル, 512KB 上限)", 45, 25, "preview"},
		{"サムネイル(20x7 セル)", 20, 7, "thumb"},
	}
	imgs := perfImages(t)
	for _, tg := range targets {
		var b strings.Builder
		fmt.Fprintf(&b, "\n== %s ==\n%-18s %7s %7s %9s %7s %7s %7s | %7s %8s\n", tg.name,
			"画像", "probe", "decode", "向き+縮小", "符号化", "b64", "橋渡し", "合計ms", "PNG KB")
		for _, im := range imgs {
			t0 := time.Now()
			src := probeImage(im.path)
			src.stamp = "s"
			probe := time.Since(t0)
			if src.err != "" {
				fmt.Fprintf(&b, "%-18s %s\n", im.name, src.err)
				continue
			}
			f, _ := os.Open(im.path)
			t0 = time.Now()
			img, _, err := image.Decode(f)
			dec := time.Since(t0)
			f.Close()
			if err != nil {
				t.Fatal(err)
			}
			var cv *image.RGBA
			var pl imgPlan
			var scale time.Duration
			if tg.kind == "view" {
				vp, ok := planImageView(src, tg.cols, tg.rows, 9, 17, imageViewTransform{})
				if !ok {
					t.Fatal("plan")
				}
				t0 = time.Now()
				cv = viewCanvas(img, vp, bg)
				scale = time.Since(t0)
			} else {
				pl, _ = planImage(src, tg.cols, tg.rows, 9, 17)
				if tg.kind == "preview" {
					pl.maxBytes = 512 << 10
				}
				t0 = time.Now()
				cv = scaleOnto(img, pl, bg, 1)
				scale = time.Since(t0)
			}
			t0 = time.Now()
			out := encodeRGB(cv)
			if pl.maxBytes > 0 && len(out) > pl.maxBytes {
				s := 1.0
				for i := 0; i < 2 && len(out) > pl.maxBytes; i++ {
					s *= math.Sqrt(float64(pl.maxBytes)/float64(len(out))) * 0.95
					out = encodeRGB(scaleOnto(img, pl, bg, s))
				}
			}
			enc := time.Since(t0)
			t0 = time.Now()
			seq := kittyUpload(out, 4401)
			b64 := time.Since(t0)
			t0 = time.Now()
			flt := newKittyFilter(newGuiImages())
			flt.translate([]byte(seq))
			bridge := time.Since(t0)
			total := probe + dec + scale + enc + b64 + bridge
			fmt.Fprintf(&b, "%-18s %s %s %s %s %s %s | %s %8d\n", im.name,
				ms(probe), ms(dec), ms(scale), ms(enc), ms(b64), ms(bridge), ms(total), len(out)/1024)
		}
		t.Log(b.String())
	}
}

// TestPerfMakeAlbum は GUI 版の計測に使う画像のフォルダを NYANCLI_PERF_ALBUM に作る
func TestPerfMakeAlbum(t *testing.T) {
	dir := os.Getenv("NYANCLI_PERF_ALBUM")
	if dir == "" {
		t.Skip("NYANCLI_PERF_ALBUM を指定したときだけ")
	}
	os.MkdirAll(dir, 0o755)
	for i := 0; i < 36; i++ {
		w, h := 4000, 3000 // 12MP の写真
		switch i % 6 {
		case 3:
			w, h = 3000, 4000
		case 4:
			w, h = 6000, 4000
		case 5:
			w, h = 1920, 1080
		}
		img := photoImage(w, h, int64(1000+i))
		ext := ".jpg"
		if i%6 == 5 {
			ext = ".png" // 画面の写し
		}
		f, err := os.Create(filepath.Join(dir, fmt.Sprintf("p%02d_%dx%d%s", i, w, h, ext)))
		if err != nil {
			t.Fatal(err)
		}
		if ext == ".png" {
			png.Encode(f, img)
		} else {
			jpeg.Encode(f, img, &jpeg.Options{Quality: 90})
		}
		f.Close()
	}
}

// pumper は本物の Bubble Tea と同じく、Cmd を並列に動かし、結果のメッセージを 1 つずつ Update に渡す。
// until が終わっても動いている Cmd は捨てず、次の until で受ける (本物と同じく、裏の仕事は続く)
type pumper struct {
	m       *model
	msgs    chan tea.Msg
	pending int
}

func newPumper(m *model) *pumper { return &pumper{m: m, msgs: make(chan tea.Msg, 1024)} }

func (p *pumper) run(c tea.Cmd) {
	if c == nil {
		return
	}
	p.pending++
	go func() { p.msgs <- c() }()
}

// until は done が true になるか、動いている Cmd が無くなるか、limit が過ぎるまで受ける
func (p *pumper) until(done func() bool, limit time.Duration) { p.untilTick(done, limit, nil) }

// untilTick は until と同じ。tick があれば 50ms ごとに (同じ goroutine で) 呼ぶ (操作の重さを測る)。tick があるときは limit まで待つ
func (p *pumper) untilTick(done func() bool, limit time.Duration, tick func()) {
	deadline := time.After(limit)
	var tc <-chan time.Time
	if tick != nil {
		tk := time.NewTicker(50 * time.Millisecond)
		defer tk.Stop()
		tc = tk.C
	}
	for (p.pending > 0 || tick != nil) && !done() {
		select {
		case <-tc:
			tick()
			continue
		case msg := <-p.msgs:
			p.pending--
			if b, ok := msg.(tea.BatchMsg); ok {
				for _, c := range b {
					p.run(c)
				}
				continue
			}
			if msg == nil {
				continue
			}
			_, c := p.m.Update(msg)
			p.run(c)
		case <-deadline:
			return
		}
	}
}

func pumpParallel(m *model, cmd tea.Cmd, done func() bool, limit time.Duration) {
	p := newPumper(m)
	p.run(cmd)
	p.until(done, limit)
}

// TestPerfABC は A (WIC)・B (サムネイルのディスク保存)・C (次の画面の先読み) の効果を別々に測る (NYANCLI_PERF=1)
func TestPerfABC(t *testing.T) {
	if os.Getenv("NYANCLI_PERF") != "1" {
		t.Skip("NYANCLI_PERF=1 のときだけ")
	}
	album := os.Getenv("NYANCLI_PERF_ALBUM")
	if album == "" {
		t.Skip("NYANCLI_PERF_ALBUM (TestPerfMakeAlbum で作った 36 枚) を指定したときだけ")
	}
	bg := parseHex(mocha.Base)
	var sb strings.Builder

	// A: 1 枚を作る時間 (読み込み + 縮小 + 符号化)。WIC なし / あり
	fmt.Fprintf(&sb, "\n== A: 1 枚を作る時間 (ms、3 回の最小) ==\n%-18s %-12s %8s %8s\n", "画像", "表示先", "WICなし", "WICあり")
	for _, im := range perfImages(t) {
		src := probeImage(im.path)
		src.stamp = "s"
		for _, tg := range []struct {
			name       string
			cols, rows int
			view       bool
		}{{"ビューア小", 64, 45, true}, {"ビューア4K", 140, 100, true}, {"プレビュー", 45, 25, false}, {"サムネイル", 20, 7, false}} {
			var res [2]time.Duration
			for i, on := range []bool{false, true} {
				wicEnabled.Store(on)
				for r := 0; r < 3; r++ {
					viewDecoded.clear()
					t0 := time.Now()
					if tg.view {
						vp, _ := planImageView(src, tg.cols, tg.rows, 9, 17, imageViewTransform{})
						if _, err := renderImageView(vp, bg); err != nil {
							t.Fatal(err)
						}
					} else {
						pl, _ := planImage(src, tg.cols, tg.rows, 9, 17)
						if _, err := renderImage(pl, bg); err != nil {
							t.Fatal(err)
						}
					}
					if d := time.Since(t0); r == 0 || d < res[i] {
						res[i] = d
					}
				}
			}
			fmt.Fprintf(&sb, "%-18s %-12s %s %s\n", im.name, tg.name, ms(res[0]), ms(res[1]))
		}
	}

	// サムネイル一覧 (210x60 セル相当の窓の左の一覧: 3 列 x 4 段 = 12 枚) が出そろうまで
	gridModel := func(disk, wic bool) *model {
		m := newModel(Config{Root: filepath.Dir(album), Images: true})
		m.w, m.h = 210, 60
		m.kit = newKittyState(nil, 4401, 9, 17, true)
		m.appCfg.Preview.ThumbDiskCache = disk
		m.appCfg.Preview.UseWIC = wic
		applyImageSettings(m.appCfg)
		ap := m.activePane()
		openPaneDirSync(m, ap, ProvLocal, filepath.Dir(album), "local:"+normLocal(album))
		m.rebuildPaneRows(ap, m.listHeight())
		clear(m.loading)
		return m
	}
	visibleDone := func(m *model) func() bool {
		return func() bool {
			w, h := m.previewSize()
			geom := thumbGridGeometry(w, h, true)
			from := m.iv.ThumbScroll * geom.Cols
			to := min(len(m.iv.Items), from+geom.VisRows*geom.Cols)
			plans, _, ready := m.thumbPlans(from, to, geom)
			return ready && len(plans) == to-from && m.thumbsDone(plans)
		}
	}
	open := func(m *model, pm *pumper) time.Duration {
		r0, h0 := renderImageCalls.Load(), thumbDisk.hits.Load()
		defer func() {
			fmt.Fprintf(&sb, "   (作った %d 枚・ディスクから %d 枚)\n", renderImageCalls.Load()-r0, thumbDisk.hits.Load()-h0)
		}()
		t0 := time.Now()
		pm.run(m.executeCommandString("ImageViewer", false))
		pm.until(visibleDone(m), 60*time.Second)
		return time.Since(t0)
	}
	thumbDir := t.TempDir()
	thumbDiskDirOverride = thumbDir

	fmt.Fprintf(&sb, "\n== サムネイル一覧 (見える 15 枚が出そろうまで、ms) ==\n")
	for _, on := range []bool{false, true} {
		wicEnabled.Store(on)
		thumbNextPage = false
		m := gridModel(false, on)
		d1 := open(m, newPumper(m))
		fmt.Fprintf(&sb, "A: WIC=%v 初めて開く %s\n", on, ms(d1))
	}
	wicEnabled.Store(true)

	// B: ディスクに保存したサムネイルで開き直す
	os.RemoveAll(thumbDir)
	for _, label := range []string{"保存なし (初回)", "保存あり (開き直し)"} {
		m := gridModel(true, true)
		d := open(m, newPumper(m))
		fmt.Fprintf(&sb, "B: %s %s\n", label, ms(d))
	}

	// C: 出そろって 2 秒見たあと、次の画面 (PageDown) が出そろうまで
	for _, next := range []bool{false, true} {
		thumbNextPage = next
		m := gridModel(false, true)
		pm := newPumper(m)
		open(m, pm)
		// 2 秒見る (C があれば、ここで次の画面を作る)。その間、50ms ごとにカーソルを動かして描く時間を測る
		var keyMs []float64
		pm.untilTick(func() bool { return false }, 2*time.Second, func() {
			t0 := time.Now()
			k := 'l' // 右・左を交互に (同じ画面の中で動かす)
			if len(keyMs)%2 == 1 {
				k = 'h'
			}
			pm.run(m.handleKey(keyRune(k)))
			m.View()
			keyMs = append(keyMs, float64(time.Since(t0).Microseconds())/1000)
		})
		sort.Float64s(keyMs)
		fmt.Fprintf(&sb, "   見ている間の操作 (カーソル移動 + 描画) %d 回: 中央値 %.2f ms・最大 %.2f ms\n", len(keyMs), keyMs[len(keyMs)/2], keyMs[len(keyMs)-1])
		made := len(m.kit.thumbs)
		t0 := time.Now()
		pm.run(m.handleKey(keySpecial(tea.KeyPgDown)))
		pm.until(visibleDone(m), 60*time.Second)
		fmt.Fprintf(&sb, "C: 先読み=%v 次の画面 %s (先に出来ていた %d 枚)\n", next, ms(time.Since(t0)), made)
	}
	thumbNextPage = true
	t.Log(sb.String())
}
