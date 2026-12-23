package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// mkZip は zip を作る (big は 1 MB の読みにくい中身)
func mkZip(t *testing.T, p string, files map[string]string, big bool) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for n, body := range files {
		w, _ := zw.Create(n)
		_, _ = w.Write([]byte(body))
	}
	var bigBody []byte
	if big {
		bigBody = make([]byte, 1<<20)
		_, _ = rand.Read(bigBody)
		w, _ := zw.CreateHeader(&zip.FileHeader{Name: "data/big.bin", Method: zip.Store})
		_, _ = w.Write(bigBody)
	}
	_ = zw.Close()
	if err := os.WriteFile(p, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return bigBody
}

func resetRemoteZip() {
	remoteArcMu.Lock()
	remoteZipReaders = map[string]*remoteZipReader{}
	remoteArcMu.Unlock()
}

func TestRemoteZipReadsOnlyNeededParts(t *testing.T) {
	fakeRemote(t)
	resetRemoteZip()
	t.Cleanup(resetRemoteZip)
	root := filepath.ToSlash(t.TempDir())
	setRemoteArcConfig(Config{Root: root})
	src := filepath.ToSlash(filepath.Join(t.TempDir(), "資料.zip"))
	bigBody := mkZip(t, src, map[string]string{"a.txt": "hello", "dir/b.txt": "BBB", "dir/日本語.md": "# 見出し"}, true)

	mirror, need, err := prepareRemoteArchive(context.Background(), Config{Root: root}, "fake", src, false, nil)
	if err != nil || need != 0 {
		t.Fatalf("用意できない: need=%d err=%v", need, err)
	}
	if fi, _ := os.Stat(filepath.FromSlash(mirror)); fi == nil || fi.Size() > 100 {
		t.Fatalf("印のファイルが無いか、丸ごと持ってきた: %v", fi)
	}
	r, _ := getRemoteZipReader(mirror, remoteArcMeta{})
	if r.fetchN > 2 {
		t.Errorf("一覧のために %d 回も読んだ", r.fetchN)
	}
	before := r.fetchN
	// 一覧 (手元の zip と同じ仕組み)
	items, err := listArchiveDir(defaultAppConfig(), mirror+"/dir", true, SortNameAsc)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, it := range items {
		names = append(names, it.name)
	}
	if strings.Join(names, ",") != "b.txt,日本語.md" {
		t.Errorf("一覧: %v", names)
	}
	if r.fetchN != before {
		t.Errorf("一覧で中身を読んだ (%d 回)", r.fetchN-before)
	}
	// 中のファイルを読む: 大きいファイルも 1 回で
	zr, err := openZipDisk(mirror)
	if err != nil {
		t.Fatal(err)
	}
	f, _ := findZipEntry(zr, "data/big.bin")
	rc, _ := f.Open()
	got, _ := io.ReadAll(rc)
	rc.Close()
	if !bytes.Equal(got, bigBody) {
		t.Fatal("大きいファイルの中身が違う")
	}
	if n := r.fetchN - before; n != 1 {
		t.Errorf("大きいファイルを %d 回に分けて読んだ", n)
	}
	// 中のファイルを手元へ取り出す (コピー)
	dst := filepath.ToSlash(t.TempDir())
	it := item{kind: itFile, machine: "local", name: "a.txt", path: mirror + "/a.txt", zipArchive: mirror, zipEntry: "a.txt"}
	if _, err := copyFromArchive(context.Background(), defaultAppConfig(), it, dst, "", nil, nil); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dst, "a.txt")); string(b) != "hello" {
		t.Errorf("取り出した中身: %q", b)
	}
	// 開き直しても、持ってきた範囲は読み直さない
	resetRemoteZip()
	if _, _, err := prepareRemoteArchive(context.Background(), Config{Root: root}, "fake", src, false, nil); err != nil {
		t.Fatal(err)
	}
	r2, _ := getRemoteZipReader(mirror, remoteArcMeta{})
	zr2, _ := openZipDisk(mirror)
	f2, _ := findZipEntry(zr2, "data/big.bin")
	rc2, _ := f2.Open()
	_, _ = io.Copy(io.Discard, rc2)
	rc2.Close()
	if r2.fetchN != 0 {
		t.Errorf("持ってきた範囲を読み直した (%d 回)", r2.fetchN)
	}
	// 表示名と、上へ
	if got := displayArcPath(mirror + "/dir"); got != "fake:"+src+"/dir" {
		t.Errorf("表示名: %s", got)
	}
	if mc, rdir, _, ok := remoteArcParent(mirror); !ok || mc != "fake" || rdir != baseDirSlash(src) {
		t.Errorf("上へ: %s %s %v", mc, rdir, ok)
	}
	if _, _, _, ok := remoteArcParent(mirror + "/dir"); ok {
		t.Error("中のフォルダから元のフォルダへ飛んだ")
	}
}

func TestRemoteTarGzFetchedWholeWithConfirm(t *testing.T) {
	fakeRemote(t)
	root := filepath.ToSlash(t.TempDir())
	src := filepath.ToSlash(filepath.Join(t.TempDir(), "pack.tar.gz"))
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	_ = tw.WriteHeader(&tar.Header{Name: "x/readme.txt", Mode: 0o644, Size: 2, Typeflag: tar.TypeReg})
	_, _ = tw.Write([]byte("hi"))
	_ = tw.Close()
	_ = gz.Close()
	_ = os.WriteFile(src, buf.Bytes(), 0o644)
	old := remoteArcConfirmBytes
	remoteArcConfirmBytes = 10
	t.Cleanup(func() { remoteArcConfirmBytes = old })

	_, need, err := prepareRemoteArchive(context.Background(), Config{Root: root}, "fake", src, false, nil)
	if err != nil || need != int64(buf.Len()) {
		t.Fatalf("大きいのに確認しない: need=%d err=%v", need, err)
	}
	mirror, need, err := prepareRemoteArchive(context.Background(), Config{Root: root}, "fake", src, true, nil)
	if err != nil || need != 0 {
		t.Fatal(err)
	}
	items, err := listArchiveDir(defaultAppConfig(), mirror+"/x", true, SortNameAsc)
	if err != nil || len(items) != 1 || items[0].name != "readme.txt" {
		t.Fatalf("tar.gz の中: %v %v", items, err)
	}
}

func TestParseZipCDOffsets(t *testing.T) {
	p := filepath.Join(t.TempDir(), "x.zip")
	mkZip(t, p, map[string]string{"a": "1", "b": "22"}, false)
	b, _ := os.ReadFile(p)
	zr, _ := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	var want []int64
	for _, f := range zr.File {
		off, _ := f.DataOffset()
		want = append(want, off-int64(30+len(f.Name)))
	}
	i := bytes.LastIndex(b, []byte{0x50, 0x4b, 0x05, 0x06})
	cdOff := int(b[i+16]) | int(b[i+17])<<8 | int(b[i+18])<<16 | int(b[i+19])<<24
	got := parseZipCDOffsets(b[cdOff:i])
	if len(got) != len(want) {
		t.Fatalf("got %v want %v", got, want)
	}
	for k := range got {
		if got[k] != want[k] {
			t.Errorf("項目 %d: %d want %d", k, got[k], want[k])
		}
	}
}
