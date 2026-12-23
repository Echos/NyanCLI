package main

// 性能の計測 (NYANCLI_PERF=1 のときだけ動く)。go test -run TestPerfMeasure -v
// カーソル移動 1 回あたりの Update・View の時間、プレビューの種類ごとの読み込みの時間、
// キーを 30 回続けて押したときの処理の量を出す。

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

func perfDir(t testing.TB) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "perf")
	os.MkdirAll(filepath.Join(dir, "sub"), 0o755)
	for i := 0; i < 2000; i++ {
		os.WriteFile(filepath.Join(dir, fmt.Sprintf("file_%04d.txt", i)), []byte(strings.Repeat("line\n", i%50+1)), 0o644)
	}
	var sb strings.Builder
	for i := 0; i < 400000; i++ {
		fmt.Fprintf(&sb, "%06d 長いテキストの行です。the quick brown fox jumps over the lazy dog\n", i)
	}
	os.WriteFile(filepath.Join(dir, "a_big.txt"), []byte(sb.String()), 0o644)
	var md strings.Builder
	for i := 0; i < 3000; i++ {
		fmt.Fprintf(&md, "## 見出し %d\n\n- 項目 **太字** `code` [link](http://x)\n\n| a | b |\n|---|---|\n| 1 | 2 |\n\n", i)
	}
	os.WriteFile(filepath.Join(dir, "a_big.md"), []byte(md.String()), 0o644)
	var b bytes.Buffer
	png.Encode(&b, testImage(4000, 3000))
	os.WriteFile(filepath.Join(dir, "a_photo.png"), b.Bytes(), 0o644)
	var zb bytes.Buffer
	zw := zip.NewWriter(&zb)
	for i := 0; i < 3000; i++ {
		w, _ := zw.Create(fmt.Sprintf("d%02d/f_%04d.txt", i%30, i))
		w.Write([]byte("x"))
	}
	zw.Close()
	os.WriteFile(filepath.Join(dir, "a_arc.zip"), zb.Bytes(), 0o644)
	os.WriteFile(filepath.Join(dir, "a_doc.xlsx"), zb.Bytes(), 0o644)
	return filepath.ToSlash(dir)
}

func perfModel(t testing.TB, dir string, images bool) *model {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "state"), 0o755)
	cfg := Config{Root: filepath.ToSlash(root), Images: images, DryRun: true,
		HistoryFile: filepath.ToSlash(filepath.Join(root, "hist.json"))}
	m := newModel(cfg)
	if images {
		m.kit = newKittyState(nil, 4401, 9, 19, true)
	}
	m.w, m.h = 240, 60
	m.rebuild()
	ap := m.activePane()
	openPaneDirSync(m, ap, ProvLocal, dir, "")
	return m
}

func dur(d time.Duration) string { return fmt.Sprintf("%.2fms", float64(d.Microseconds())/1000) }

// runAsync は bubbletea と同じく Cmd を別の goroutine で動かし、出たメッセージを ch に送る
func runAsync(c tea.Cmd, ch chan tea.Msg, wg *sync.WaitGroup, started *int64) {
	if c == nil {
		return
	}
	wg.Add(1)
	atomic.AddInt64(started, 1)
	go func() {
		defer wg.Done()
		msg := c()
		switch mm := msg.(type) {
		case nil:
		case tea.BatchMsg:
			for _, cc := range mm {
				runAsync(cc, ch, wg, started)
			}
		default:
			ch <- msg
		}
	}()
}

func TestPerfMeasure(t *testing.T) {
	if os.Getenv("NYANCLI_PERF") == "" {
		t.Skip("NYANCLI_PERF=1 のときだけ計測する")
	}
	dir := perfDir(t)

	// 1. プレビューの種類ごとの読み込み (loadPreviewWithContext) と画像の PNG 作り
	m := perfModel(t, dir, true)
	for _, name := range []string{"file_0001.txt", "a_big.txt", "a_big.md", "a_photo.png", "a_arc.zip", "a_doc.xlsx", "sub"} {
		ap := m.activePane()
		var it *item
		for i := range ap.Rows {
			if ap.Rows[i].it.name == name {
				ap.Sel = i
				it = &ap.Rows[i].it
			}
		}
		if it == nil {
			t.Fatalf("%s が無い", name)
		}
		t0 := time.Now()
		pm := m.startPreviewLoad(it.key(), *it)().(previewMsg)
		dLoad := time.Since(t0)
		m.Update(pm)
		t1 := time.Now()
		m.View()
		dView := time.Since(t1)
		extra := ""
		if c := m.ensureImage(); c != nil {
			t2 := time.Now()
			msg := c()
			extra = " 画像の PNG と送信の用意 " + dur(time.Since(t2))
			if im, ok := msg.(imgMsg); ok {
				m.finishImage(im)
				extra += fmt.Sprintf(" (%d KB)", len(im.seq)/1024)
			}
		}
		t3 := time.Now()
		m.View()
		t.Logf("プレビュー %-14s 読み込み %s / 描画 (初回) %s / 描画 (2 回目) %s%s", name, dur(dLoad), dur(dView), dur(time.Since(t3)), extra)
	}

	// 2. カーソル移動 1 回の Update と View (プレビューは読み込み済み・未読みの両方)
	for _, warm := range []bool{false, true} {
		m := perfModel(t, dir, true)
		if warm {
			ap := m.activePane()
			for i := range ap.Rows {
				it := ap.Rows[i].it
				p := loadPreviewWithContext(context.Background(), m.cfg, it)
				p.loaded, p.at = true, time.Now()
				m.previews[it.key()] = &p
			}
		}
		var upd, view time.Duration
		n := 200
		for i := 0; i < n; i++ {
			t0 := time.Now()
			m.Update(keyRune('j'))
			upd += time.Since(t0)
			t1 := time.Now()
			m.View()
			view += time.Since(t1)
		}
		t.Logf("カーソル移動 (プレビュー %s): Update 平均 %s / View 平均 %s", map[bool]string{false: "未読み", true: "読み込み済み"}[warm], dur(upd/time.Duration(n)), dur(view/time.Duration(n)))
	}

	// 3. 30 回続けて j を押す: bubbletea と同じく、Update のたびに View。Cmd は裏で動かし、結果も Update に戻す
	for _, start := range []string{"a_arc.zip", "file_0000.txt"} {
		m := perfModel(t, dir, true)
		ap := m.activePane()
		for i := range ap.Rows {
			if ap.Rows[i].it.name == start {
				ap.Sel = i
			}
		}
		ap.Sel = max(0, ap.Sel-3) // 重いもの (big.md・big.txt・photo・zip) を通る
		ch := make(chan tea.Msg, 1024)
		var wg sync.WaitGroup
		var started int64
		var msTot runtime.MemStats
		runtime.ReadMemStats(&msTot)
		allocBefore := msTot.TotalAlloc
		loads0 := previewLoads.Load()
		t0 := time.Now()
		views := 0
		for i := 0; i < 30; i++ {
			_, c := m.Update(keyRune('j'))
			m.View()
			views++
			runAsync(c, ch, &wg, &started)
		}
		dKeys := time.Since(t0)
		results := 0
		var lastMsg time.Duration
	loop:
		for {
			select {
			case msg := <-ch:
				results++
				_, c := m.Update(msg)
				m.View()
				views++
				lastMsg = time.Since(t0)
				runAsync(c, ch, &wg, &started)
			case <-time.After(300 * time.Millisecond): // 300ms 何も届かなければ終わり
				break loop
			}
		}
		runtime.ReadMemStats(&msTot)
		kinds := map[string]int{}
		for k := range m.previews {
			kinds[filepath.Ext(k)]++
		}
		var ks []string
		for k, v := range kinds {
			ks = append(ks, fmt.Sprintf("%s:%d", k, v))
		}
		sort.Strings(ks)
		t.Logf("30 回連打 (%s から): キーの処理 %s / 全部終わるまで %s / Cmd %d 個・戻ったメッセージ %d 個・描画 %d 回 / 確保 %d MB / プレビューを読んだ回数 %d / 残ったプレビュー %v",
			start, dur(dKeys), dur(lastMsg), started, results, views, (msTot.TotalAlloc-allocBefore)>>20, previewLoads.Load()-loads0, ks)
	}
}

// lineDiffBytes は Bubble Tea の標準の描画 (前のフレームと同じ行は書かない) を真似て、書く量を数える
type lineDiffBytes struct {
	prev     []string
	bytes    int
	imgTx    int // 画像のデータ (a=T / a=t) を送った回数
	m        *model
	uploaded string // termOut と同じく、端末に送ってある画像
}

// frame は View の結果を書く量を数える。r.m があれば、termOut が置く命令の前に付けるデータの送信も数える
func (r *lineDiffBytes) frame(v string) {
	lines := strings.Split(v, "\n")
	placed := false
	for i, l := range lines {
		if i < len(r.prev) && r.prev[i] == l {
			continue
		}
		r.bytes += len(l)
		if strings.Contains(l, "\x1b_Ga=T") {
			r.imgTx++
		}
		if strings.Contains(l, "\x1b_Ga=p,") {
			placed = true
		}
	}
	if r.m != nil {
		if !r.m.frameImg {
			r.uploaded = ""
		} else if placed && r.m.frameUploadKey != r.uploaded {
			r.bytes += len(r.m.frameUpload)
			r.imgTx++
			r.uploaded = r.m.frameUploadKey
		}
	}
	r.prev = lines
}

func TestPerfMeasure2(t *testing.T) {
	if os.Getenv("NYANCLI_PERF") == "" {
		t.Skip("NYANCLI_PERF=1 のときだけ計測する")
	}
	dir := perfDir(t)
	m := perfModel(t, dir, true)
	// 小さいテキストのプレビューを 20 回 (1 回目は初期化を含む)
	ap := m.activePane()
	var small item
	for _, r := range ap.Rows {
		if r.it.name == "file_0005.txt" {
			small = r.it
		}
	}
	var ds []string
	for i := 0; i < 5; i++ {
		t0 := time.Now()
		loadPreviewWithContext(context.Background(), m.cfg, small)
		ds = append(ds, dur(time.Since(t0)))
	}
	t.Logf("小さいテキストの読み込み 5 回: %v", ds)

	// 画像を出したまま、一覧の行が変わるとき (左の一覧のカーソルを動かす・右に画像) に書く量
	for i := range ap.Rows {
		if ap.Rows[i].it.name == "a_photo.png" {
			ap.Sel = i
		}
	}
	drive(m, nil)
	pumpCmds(m, m.ensurePreview(), 50)
	r := lineDiffBytes{m: m}
	r.frame(m.View())
	if !m.frameImg {
		t.Fatal("画像が出ていない")
	}
	before := r.bytes
	tx0 := r.imgTx
	// 反対側の一覧を動かす代わりに、操作ログに 1 行足す・選択を付ける・Tick など、画像はそのままで行が変わる操作
	other := &m.activeTab().Panes[1-m.activeTab().Active]
	openPaneDirSync(m, other, ProvLocal, dir, "")
	for i := 0; i < 10; i++ {
		other.Sel = (other.Sel + 1) % len(other.Rows)
		r.frame(m.View())
	}
	t.Logf("画像を出したまま反対側の一覧を 10 回動かす: 書いた量 %d KB / 画像を送り直した回数 %d (1 回の画像 %d KB)", (r.bytes-before)>>10, r.imgTx-tx0, len(m.kit.enc[func() string { pl, _ := m.imagePlan(m.previewSize()); return pl.key }()].seq)>>10)
}

// 画像が並ぶフォルダでカーソルを続けて動かす
func TestPerfMeasureImages(t *testing.T) {
	if os.Getenv("NYANCLI_PERF") == "" {
		t.Skip("NYANCLI_PERF=1 のときだけ計測する")
	}
	dir := filepath.Join(t.TempDir(), "imgs")
	os.MkdirAll(dir, 0o755)
	var b bytes.Buffer
	png.Encode(&b, testImage(3000, 2000))
	for i := 0; i < 30; i++ {
		os.WriteFile(filepath.Join(dir, fmt.Sprintf("p%02d.png", i)), b.Bytes(), 0o644)
	}
	m := perfModel(t, filepath.ToSlash(dir), true)
	ch := make(chan tea.Msg, 1024)
	var wg sync.WaitGroup
	var started int64
	rd := lineDiffBytes{m: m}
	renders0 := renderImageCalls.Load()
	t0 := time.Now()
	for i := 0; i < 30; i++ {
		_, c := m.Update(keyRune('j'))
		rd.frame(m.View())
		runAsync(c, ch, &wg, &started)
		// キーリピート (約 30 回/秒) に近い間隔
		deadline := time.Now().Add(33 * time.Millisecond)
		for time.Now().Before(deadline) {
			select {
			case msg := <-ch:
				_, c := m.Update(msg)
				rd.frame(m.View())
				runAsync(c, ch, &wg, &started)
			case <-time.After(time.Until(deadline)):
			}
		}
	}
	keysDone := time.Since(t0)
	var lastImg time.Duration
	for {
		select {
		case msg := <-ch:
			_, c := m.Update(msg)
			rd.frame(m.View())
			if m.frameImg {
				lastImg = time.Since(t0)
			}
			runAsync(c, ch, &wg, &started)
			continue
		case <-time.After(3 * time.Second):
		}
		break
	}
	t.Logf("画像 30 枚を 33ms ごとに j: キーの間 %s / 最後の画像が出るまで %s (キーのあと %s) / 画像を作った回数 %d / Cmd %d / 書いた量 %d KB / 画像の送信 %d 回",
		dur(keysDone), dur(lastImg), dur(lastImg-keysDone), renderImageCalls.Load()-renders0, started, rd.bytes>>10, rd.imgTx)
}

// カーソル移動 1 回で端末に書く量 (3 列と、下段の配置)
func TestPerfMeasureFrameBytes(t *testing.T) {
	if os.Getenv("NYANCLI_PERF") == "" {
		t.Skip("NYANCLI_PERF=1 のときだけ計測する")
	}
	dir := perfDir(t)
	for _, pos := range []string{"right", "bottom"} {
		m := perfModel(t, dir, true)
		m.appCfg.Layout.PanelPos = pos
		ap := m.activePane()
		for i := range ap.Rows {
			if ap.Rows[i].it.name == "file_0100.txt" {
				ap.Sel = i
			}
		}
		for i := range ap.Rows {
			it := ap.Rows[i].it
			p := loadPreviewWithContext(context.Background(), m.cfg, it)
			p.loaded, p.at = true, time.Now()
			m.previews[it.key()] = &p
		}
		var r lineDiffBytes
		r.frame(m.View())
		b0 := r.bytes
		changed := 0
		for i := 0; i < 30; i++ {
			m.Update(keyRune('j'))
			prev := r.prev
			v := m.View()
			for k, l := range strings.Split(v, "\n") {
				if k >= len(prev) || prev[k] != l {
					changed++
				}
			}
			r.frame(v)
		}
		t.Logf("配置 %s: カーソル移動 1 回で書く量 平均 %d KB・書き直す行 平均 %d 行 (全 %d 行)", pos, (r.bytes-b0)/30>>10, changed/30, m.h)
	}
}

// 写真 (NYANCLI_PERF_PHOTOS のフォルダ) の上を動いたときに端末へ書く量 (310×98)
func TestPerfMeasurePhotoBytes(t *testing.T) {
	dir := os.Getenv("NYANCLI_PERF_PHOTOS")
	if os.Getenv("NYANCLI_PERF") == "" || dir == "" {
		t.Skip("NYANCLI_PERF=1 と NYANCLI_PERF_PHOTOS のときだけ計測する")
	}
	m := perfModel(t, filepath.ToSlash(dir), true)
	m.w, m.h = 310, 98
	ap := m.activePane()
	for i := range ap.Rows {
		if strings.HasPrefix(ap.Rows[i].it.name, "photo_0") {
			ap.Sel = i
		}
	}
	pumpCmds(m, m.ensurePreview(), 50)
	r := lineDiffBytes{m: m}
	r.frame(m.View())
	t0 := time.Now()
	for i := 0; i < 5; i++ {
		_, c := m.Update(keyRune('j'))
		r.frame(m.View())
		pumpCmds(m, c, 50)
		r.frame(m.View())
	}
	pl, _ := m.imagePlan(m.previewSize())
	e := m.kit.enc[pl.key]
	sz := 0
	if e != nil {
		sz = len(e.seq)
	}
	t.Logf("写真 5 枚を順に表示 (待ってから次へ): 書いた量 %d KB / 画像の送信 %d 回 / 1 枚の送信 %d KB (%dx%d セル) / 時間 %s", r.bytes>>10, r.imgTx, sz>>10, pl.c, pl.r, dur(time.Since(t0)))
}
