package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeAged(t *testing.T, p string, n int, age time.Duration) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	b := append([]byte{}, pngMagic...)
	b = append(b, make([]byte, n-len(pngMagic))...)
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
	mt := time.Now().Add(-age)
	if err := os.Chtimes(p, mt, mt); err != nil {
		t.Fatal(err)
	}
}

// 上限を超えたら古いものから 8 割まで消し、直近 (keepNewer) に使ったものは超えていても消さない
func TestVideoThumbCleanupKeepsRecent(t *testing.T) {
	dir := t.TempDir()
	old1, old2, recent := filepath.Join(dir, "a.png"), filepath.Join(dir, "b.png"), filepath.Join(dir, "c.png")
	writeAged(t, old1, 600, 2*time.Hour)
	writeAged(t, old2, 600, time.Hour)
	writeAged(t, recent, 600, time.Minute)
	s := &thumbDiskStore{dir: dir, maxBytes: 1000, keepNewer: 10 * time.Minute}
	s.cleanup()
	if vtExists(old1) || vtExists(old2) {
		t.Fatalf("古いものが残った: %v %v", vtExists(old1), vtExists(old2))
	}
	if !vtExists(recent) {
		t.Fatal("直近に使ったものを消した")
	}

	// すべて直近なら、上限を超えていても消さない
	dir2 := t.TempDir()
	var ps []string
	for _, n := range []string{"x.png", "y.png", "z.png"} {
		p := filepath.Join(dir2, n)
		writeAged(t, p, 600, time.Minute)
		ps = append(ps, p)
	}
	s2 := &thumbDiskStore{dir: dir2, maxBytes: 1000, keepNewer: 10 * time.Minute}
	s2.cleanup()
	for _, p := range ps {
		if !vtExists(p) {
			t.Fatalf("直近に使ったものを消した: %s", p)
		}
	}
}

// keepNewer が 0 (画像のサムネイル) なら、新しいものも消しうる
func TestThumbDiskCleanupUnchangedWithoutKeepNewer(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "ab", "a.png"), filepath.Join(dir, "ab", "b.png")
	writeAged(t, a, 600, time.Minute*2)
	writeAged(t, b, 600, time.Minute)
	s := &thumbDiskStore{dir: dir, maxBytes: 1000}
	s.cleanup()
	if vtExists(a) || !vtExists(b) {
		t.Fatalf("古い方だけ消えるはず: a=%v b=%v", vtExists(a), vtExists(b))
	}
}

// キャッシュに当たったら使った印 (更新日時を今) を付ける。無ければ false (作り直しに進む)
func TestVideoThumbCacheHitTouches(t *testing.T) {
	root := t.TempDir()
	cfg := Config{Root: filepath.ToSlash(root), App: defaultAppConfig()}
	p := videoThumbCachePath(cfg.Root, "k", 10, time.Unix(1, 0), 1.0)
	if videoThumbCacheHit(cfg, p, 8) {
		t.Fatal("無いキャッシュに当たった")
	}
	writeAged(t, p, 100, 3*time.Hour)
	if !videoThumbCacheHit(cfg, p, 8) {
		t.Fatal("あるキャッシュに当たらない")
	}
	fi, err := os.Stat(p)
	if err != nil || time.Since(fi.ModTime()) > time.Minute {
		t.Fatalf("使った印が付いていない: %v %v", fi.ModTime(), err)
	}
	if got := filepath.Dir(p); videoThumbDisk.path("00x") == "" || filepath.Dir(filepath.Dir(videoThumbDisk.path("00x"))) != got {
		t.Fatalf("置き場所が反映されていない: %s", videoThumbDisk.path("00x"))
	}
}

// 保存したら書いた量を数える (上限の 1 割を超えたら掃除が走る)
func TestSavePNGThumbCountsWritten(t *testing.T) {
	dir := t.TempDir()
	videoThumbDisk.configure(dir, 1<<30)
	videoThumbDisk.mu.Lock()
	before := videoThumbDisk.written
	videoThumbDisk.mu.Unlock()
	p := filepath.Join(dir, "s.png")
	data := append(append([]byte{}, pngMagic...), make([]byte, 92)...)
	if err := savePNGThumbToCache(p, data); err != nil {
		t.Fatal(err)
	}
	videoThumbDisk.mu.Lock()
	after := videoThumbDisk.written
	videoThumbDisk.mu.Unlock()
	if after-before != 100 && after != 0 && after != 100 { // 0・100 は、書いたあと・書く前に裏の掃除が数え直した場合
		t.Fatalf("書いた量: %d -> %d", before, after)
	}
	if !vtExists(p) {
		t.Fatal("保存されていない")
	}
}

func vtExists(p string) bool { _, err := os.Stat(p); return err == nil }
