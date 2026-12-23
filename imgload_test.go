package main

import (
	"bytes"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

func speedAlbum(t *testing.T, n int) (*model, string) {
	t.Helper()
	root := t.TempDir()
	album := filepath.Join(root, "album")
	if err := os.MkdirAll(album, 0o755); err != nil {
		t.Fatal(err)
	}
	first := ""
	for i := 0; i < n; i++ {
		var buf bytes.Buffer
		_ = png.Encode(&buf, testImage(240+i, 180))
		p := filepath.Join(album, fmt.Sprintf("img%02d.png", i))
		if err := os.WriteFile(p, buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		if first == "" {
			first = p
		}
	}
	m := newModel(Config{Root: root, Images: true})
	m.w, m.h = 200, 40
	m.kit = newKittyState(nil, 4401, 8, 16, true)
	ap := m.activePane()
	openPaneDirSync(m, ap, ProvLocal, album, "local:"+normLocal(first))
	m.rebuildPaneRows(ap, m.listHeight())
	clear(m.loading)
	return m, album
}

// ビューアは前後の画像を先に作っておき、切り替え・拡大・回転でファイルを読み直さない。閉じたら持っていた画像を捨てる
func TestViewerPrefetchAndDecodeCache(t *testing.T) {
	viewDecoded.clear()
	m, _ := speedAlbum(t, 6)
	pumpCmds(m, m.executeCommandString("ImageViewer", false), 40)
	pumpCmds(m, m.ensurePreview(), 40)
	if m.mode != ModeImageViewer || m.iv.ThumbMode {
		t.Fatalf("1 枚の表示でない: %v", m.mode)
	}
	cached := func(i int) bool {
		p := m.previews[m.iv.Items[i].key()]
		if p == nil || p.img == nil {
			return false
		}
		w, h := m.previewSize()
		tx := m.iv.Tx
		tx.resetView()
		pl, ok := m.viewPlan(*p.img, w, h, tx)
		return ok && m.kit.enc[pl.key] != nil && m.kit.enc[pl.key].err == ""
	}
	for _, i := range []int{0, 1, 5, 2} { // 今の 1 枚と、次・前・次の次
		if !cached(i) {
			t.Fatalf("画像 %d を先に作っていない (enc=%d)", i, len(m.kit.enc))
		}
	}
	if cached(3) {
		t.Fatal("離れた画像まで作った")
	}

	before := imageDecodes.Load()
	// 次へ: 作ってある画像をすぐ出し、その先だけを読む
	cmd := m.handleKey(keySpecial(tea.KeyRight))
	v := m.View()
	if !m.frameImg || v == "" {
		t.Fatal("次の画像が、読み込みを待たずに出ていない")
	}
	pumpCmds(m, cmd, 40)
	if !cached(3) {
		t.Fatal("進んだ先の画像を作っていない")
	}
	if got := imageDecodes.Load() - before; got != 1 {
		t.Fatalf("次へ進んで読んだファイルは 1 つのはず: %d", got)
	}

	// 拡大・回転・戻すでは読み直さない
	before = imageDecodes.Load()
	for _, r := range []rune{'+', 'r', '0'} {
		pumpCmds(m, m.handleKey(keyRune(r)), 40)
	}
	if got := imageDecodes.Load() - before; got != 0 {
		t.Fatalf("拡大・回転でファイルを読み直した: %d", got)
	}
	pumpCmds(m, m.handleKey(keyRune('q')), 20)
	if m.mode == ModeImageViewer {
		t.Fatal("閉じていない")
	}
	viewDecoded.mu.Lock()
	defer viewDecoded.mu.Unlock()
	if len(viewDecoded.m) != 0 {
		t.Fatalf("閉じても画像を持ったまま: %d", len(viewDecoded.m))
	}
}

func TestPrefetchSkipsRemoteZipCloud(t *testing.T) {
	ok := item{kind: itFile, name: "a.jpg", machine: "local", path: "C:/a.jpg"}
	if !canPrefetch(&ok) {
		t.Fatal("手元の画像は先読みする")
	}
	for name, f := range map[string]func(*item){
		"リモート":    func(it *item) { it.machine = "wsl" },
		"オンラインのみ": func(it *item) { it.cloudOnly = true },
		"動画":      func(it *item) { it.name = "a.mp4" },
		"アーカイブの中": func(it *item) { it.zipArchive = "C:/a.zip" },
	} {
		it := ok
		f(&it)
		if canPrefetch(&it) {
			t.Fatalf("%s を先読みする", name)
		}
	}
}

// サムネイルは何枚かを同時に読む
func TestThumbnailsLoadInParallel(t *testing.T) {
	m, _ := speedAlbum(t, 12)
	m.mode = ModeImageViewer
	m.iv = imageViewerState{ThumbMode: true}
	for _, r := range m.activePane().Rows {
		if !r.header && isImageFile(r.it.name) {
			m.iv.Items = append(m.iv.Items, r.it)
		}
	}
	clear(m.previews)
	clear(m.loading)
	if cmd := m.ensureThumbnails(); cmd == nil {
		t.Fatal("読み込みが始まらない")
	}
	if len(m.loading) != thumbWorkers {
		t.Fatalf("同時に読む数 %d (期待 %d)", len(m.loading), thumbWorkers)
	}
	m.ensureThumbnails() // 読み込み中は増やさない
	if len(m.loading) != thumbWorkers {
		t.Fatalf("読み込み中に増えた: %d", len(m.loading))
	}
}

func TestDecodedCacheEvictsAndPixelGateLimits(t *testing.T) {
	m, album := speedAlbum(t, 3)
	_ = m
	c := &decodedCache{max: 240 * 180 * 4 * 2}
	var last imgSrc
	for i := 0; i < 3; i++ {
		last = probeImage(filepath.Join(album, fmt.Sprintf("img%02d.png", i)))
		if _, err := c.get(last, 1); err != nil {
			t.Fatal(err)
		}
	}
	if len(c.m) != 1 && len(c.m) != 2 || c.total > c.max {
		t.Fatalf("上限を超えて持っている: %d 枚 %d バイト", len(c.m), c.total)
	}
	before := imageDecodes.Load()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); c.get(last, 1) }()
	}
	wg.Wait()
	if imageDecodes.Load() != before {
		t.Fatal("持っている画像を読み直した")
	}
	if _, err := c.get(imgSrc{path: filepath.Join(album, "none.png")}, 1); err == nil {
		t.Fatal("無いファイル")
	}

	g := newPixelGate(2, 100)
	r1 := g.acquire(500) // 大きい 1 枚はいつでも通る
	got := make(chan struct{})
	go func() { r := g.acquire(10); close(got); r() }()
	select {
	case <-got:
		t.Fatal("画素の上限を超えて通した")
	case <-time.After(50 * time.Millisecond):
	}
	r1()
	select {
	case <-got:
	case <-time.After(2 * time.Second):
		t.Fatal("空いても通らない")
	}
}

// ヘッダーの寸法が大きすぎる画像は、画素の領域を取る前にはじく (100000x100000 の PNG では 40GB の確保になる)
func TestDecodeImageRejectsHugeDims(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, w, h uint32) string {
		var b bytes.Buffer
		b.WriteString("\x89PNG\r\n\x1a\n")
		ihdr := []byte{byte(w >> 24), byte(w >> 16), byte(w >> 8), byte(w), byte(h >> 24), byte(h >> 16), byte(h >> 8), byte(h), 8, 6, 0, 0, 0}
		pngChunk(&b, "IHDR", ihdr)
		pngChunk(&b, "IDAT", []byte{0x78, 0x9c, 0x03, 0x00, 0x00, 0x00, 0x00, 0x01})
		pngChunk(&b, "IEND", nil)
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, b.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	for _, c := range []struct {
		name string
		w, h uint32
	}{{"huge.png", 100000, 100000}, {"wide.png", 1 << 30, 1}, {"over.png", 8000, 6300}} {
		p := write(c.name, c.w, c.h)
		if _, err := decodeImageFile(p); err == nil {
			t.Fatalf("%s (%dx%d): はじかない", c.name, c.w, c.h)
		}
		if _, err := loadOrientedLocalImage(p); err == nil {
			t.Fatalf("%s: loadOrientedLocalImage がはじかない", c.name)
		}
	}
	// 上限より小さい普通の画像は読める
	var b bytes.Buffer
	if err := png.Encode(&b, photoImage(64, 48, 1)); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "ok.png")
	if err := os.WriteFile(p, b.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	img, err := decodeImageFile(p)
	if err != nil || img.Bounds().Dx() != 64 || img.Bounds().Dy() != 48 {
		t.Fatalf("普通の画像: err=%v", err)
	}
}
