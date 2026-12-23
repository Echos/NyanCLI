package main

import (
	"bytes"
	"fmt"
	"image/png"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 一時フォルダをサムネイルの置き場所にして、ファイル数を数える
func useThumbDir(t *testing.T, on bool, mb int) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "thumbs")
	old := thumbDiskDirOverride
	thumbDiskDirOverride = dir
	t.Cleanup(func() {
		thumbDiskDirOverride = old
		applyImageSettings(appFromConfig(Config{}))
	})
	app := appFromConfig(Config{})
	app.Preview.ThumbDiskCache, app.Preview.ThumbDiskMB = on, mb
	applyImageSettings(app)
	return dir
}

func countPNG(dir string) (n int, total int64) {
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(p, ".png") {
			fi, _ := d.Info()
			n++
			total += fi.Size()
		}
		return nil
	})
	return
}

func thumbModel(t *testing.T, album string, disk bool) *model {
	t.Helper()
	m := newModel(Config{Root: filepath.Dir(album), Images: true})
	m.appCfg.Preview.ThumbDiskCache = disk
	applyImageSettings(m.appCfg)
	m.w, m.h = 200, 22
	m.kit = newKittyState(nil, 4401, 8, 16, true)
	ap := m.activePane()
	openPaneDirSync(m, ap, ProvLocal, filepath.Dir(album), "local:"+normLocal(album))
	m.rebuildPaneRows(ap, m.listHeight())
	clear(m.loading)
	pumpCmds(m, m.executeCommandString("ImageViewer", false), 60)
	if !m.iv.ThumbMode {
		t.Fatal("サムネイル一覧にならない")
	}
	return m
}

func TestThumbDiskCacheReuseInvalidateAndLimit(t *testing.T) {
	dir := useThumbDir(t, true, 256)
	album := filepath.Join(t.TempDir(), "album")
	os.MkdirAll(album, 0o755)
	for i := 0; i < 6; i++ {
		var b bytes.Buffer
		png.Encode(&b, testImage(300+i, 200))
		os.WriteFile(filepath.Join(album, fmt.Sprintf("a%02d.png", i)), b.Bytes(), 0o644)
	}

	// 1. 初めて開く: 作って保存する
	before := renderImageCalls.Load()
	m := thumbModel(t, album, true)
	made := renderImageCalls.Load() - before
	n, _ := countPNG(dir)
	if made != 6 || n != 6 {
		t.Fatalf("初回: 作った %d 枚・保存 %d 枚 (期待 6・6)", made, n)
	}
	want := m.kit.thumbs

	// 2. 開き直す (新しいファイラー): ディスクから読み、作らない。中身も同じ
	before = renderImageCalls.Load()
	hits := thumbDisk.hits.Load()
	m2 := thumbModel(t, album, true)
	if got := renderImageCalls.Load() - before; got != 0 {
		t.Fatalf("開き直しで作り直した: %d", got)
	}
	if thumbDisk.hits.Load()-hits != 6 {
		t.Fatalf("ディスクから読んだ数 %d", thumbDisk.hits.Load()-hits)
	}
	for k, e := range want {
		if m2.kit.thumbs[k] == nil || m2.kit.thumbs[k].b64 != e.b64 {
			t.Fatalf("ディスクから読んだサムネイルが違う: %s", k)
		}
	}

	// 3. 元のファイルが変わったら (更新日時・大きさ) 作り直す
	p := filepath.Join(album, "a03.png")
	var b bytes.Buffer
	png.Encode(&b, testImage(303, 200))
	os.WriteFile(p, append(b.Bytes(), 0), 0o644)
	future := time.Now().Add(time.Minute)
	os.Chtimes(p, future, future)
	before = renderImageCalls.Load()
	thumbModel(t, album, true)
	if got := renderImageCalls.Load() - before; got != 1 {
		t.Fatalf("変わったファイルだけ作り直すはず: %d", got)
	}

	// 4. 上限を超えたら、古いものから上限の 8 割まで消す
	_, total := countPNG(dir)
	old := time.Now().Add(-time.Hour)
	i := 0
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && i < 3 {
			os.Chtimes(p, old, old)
			i++
		}
		return nil
	})
	thumbDisk.configure(dir, total/2)
	thumbDisk.cleanup()
	n2, total2 := countPNG(dir)
	if total2 > total/2*8/10 || n2 == 0 {
		t.Fatalf("掃除: %d バイト → %d バイト (%d 枚)、上限 %d", total, total2, n2, total/2)
	}
}

func TestThumbDiskCacheOffAndRemoteNotSaved(t *testing.T) {
	dir := useThumbDir(t, false, 256)
	album := filepath.Join(t.TempDir(), "album")
	os.MkdirAll(album, 0o755)
	for i := 0; i < 3; i++ {
		var b bytes.Buffer
		png.Encode(&b, testImage(200+i, 150))
		os.WriteFile(filepath.Join(album, fmt.Sprintf("b%02d.png", i)), b.Bytes(), 0o644)
	}
	thumbModel(t, album, false)
	if n, _ := countPNG(dir); n != 0 {
		t.Fatalf("thumb_disk_cache = false なのに保存した: %d", n)
	}
	// リモート・アーカイブの中・オンラインのみは保存しない (手元のファイルだけ)
	for _, it := range []item{
		{kind: itFile, name: "a.png", machine: "wsl", path: "/home/a.png"},
		{kind: itFile, name: "a.png", machine: "local", path: "C:/x.zip/a.png", zipArchive: "C:/x.zip"},
		{kind: itFile, name: "a.png", machine: "local", path: "C:/a.png", cloudOnly: true},
	} {
		if canPrefetch(&it) {
			t.Fatalf("保存・先読みの対象になった: %+v", it)
		}
	}
}
