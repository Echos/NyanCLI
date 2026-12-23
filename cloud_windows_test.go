//go:build windows

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// setOffline は普通のファイルに OFFLINE 属性を付けて、Box Drive のオンラインのみのファイルに見せる
// (属性だけなので、読んでもダウンロードは起きない)
func setOffline(t *testing.T, p string) {
	t.Helper()
	p16, _ := syscall.UTF16PtrFromString(p)
	a, err := syscall.GetFileAttributes(p16)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.SetFileAttributes(p16, a|fileAttrOffline); err != nil {
		t.Skipf("OFFLINE 属性を付けられない: %v", err)
	}
	t.Cleanup(func() { syscall.SetFileAttributes(p16, a) })
}

// cloudModel は、オンラインのみのファイル (OFFLINE 属性) と手元にあるファイルを置いたフォルダを開いたファイラー
func cloudModel(t *testing.T) (*model, string) {
	t.Helper()
	dir := t.TempDir()
	for n, body := range map[string]string{"online.txt": "クラウドの中身", "local.txt": "手元の中身", "資料.pdf": "%PDF-1.4"} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	setOffline(t, filepath.Join(dir, "online.txt"))
	setOffline(t, filepath.Join(dir, "資料.pdf"))
	m := setupLocalModel(t, dir, nil)
	ap := m.activePane()
	ents, err := listLocalWithAttrs(ap.Dir, true, false, SortNameAsc)
	if err != nil {
		t.Fatal(err)
	}
	ap.Entries = ents
	m.rebuildPaneRows(ap, 20)
	return m, dir
}

func TestListMarksCloudOnly(t *testing.T) {
	m, _ := cloudModel(t)
	ap := m.activePane()
	got := map[string]bool{}
	for _, r := range ap.Rows {
		got[r.it.name] = r.it.cloudOnly
	}
	if !got["online.txt"] || !got["資料.pdf"] || got["local.txt"] {
		t.Fatalf("cloudOnly = %v", got)
	}
}

func TestCloudOnlyPreviewNotRead(t *testing.T) {
	m, _ := cloudModel(t)
	ap := m.activePane()
	cfg := m.cfg
	it := selectRow(t, m, ap, "online.txt")
	p := loadPreview(cfg, it)
	if p.kind != "cloud" || len(p.lines) != 0 || !strings.Contains(p.note, "Alt+Y") {
		t.Fatalf("オンラインのみのファイルを読んだ: kind=%s lines=%v note=%s", p.kind, p.lines, p.note)
	}
	// ダウンロードすると決めたら読む
	it.cloudFetch = true
	if p := loadPreview(cfg, it); p.kind != "text" || len(p.lines) == 0 || !strings.Contains(p.lines[0].text, "クラウド") {
		t.Fatalf("取ると決めたのに読まない: %+v", p)
	}
	// 設定の大きさ以下なら確認なしに読む
	it.cloudFetch = false
	cfg.CloudPreviewKB = 1
	if p := loadPreview(cfg, it); p.kind != "text" {
		t.Fatalf("cloud_preview_kb 以下なのに読まない: %+v", p)
	}
	// 手元にあるファイルはいつもどおり
	if p := loadPreview(m.cfg, selectRow(t, m, ap, "local.txt")); p.kind != "text" {
		t.Fatalf("手元のファイル: %+v", p)
	}
	// PDF は中身を読まずにいつもの情報を出す
	if p := loadPreview(m.cfg, selectRow(t, m, ap, "資料.pdf")); p.kind != "binary" || !strings.Contains(p.info, "オンラインのみ") {
		t.Fatalf("pdf: %+v", p)
	}
}

func TestCloudFetchPreviewConfirm(t *testing.T) {
	m, _ := cloudModel(t)
	ap := m.activePane()
	it := selectRow(t, m, ap, "online.txt")
	if c := m.cloudFetchPreview(it, false); c != nil || m.ov.kind != ovConfirm || m.ov.cnfPurpose != cnfCloudFetch {
		t.Fatalf("確認を出さない: ov=%v", m.ov.kind)
	}
	// 取り消すと読まない
	m.handleConfirmKey("n")
	if m.cloudFetched[it.key()] {
		t.Fatal("取り消したのに取ると決めた")
	}
	m.cloudFetchPreview(it, false)
	runCmdsT(m, m.handleConfirmKey("y"), 0)
	if !m.cloudFetched[it.key()] {
		t.Fatal("y で取ると決めない")
	}
	if p := m.previews[it.key()]; p == nil || p.kind != "text" {
		t.Fatalf("取ったあとのプレビュー: %+v", p)
	}
	// 手元にあるファイルでは確認を出さない
	m.ov = overlayState{}
	m.cloudFetchPreview(selectRow(t, m, ap, "local.txt"), false)
	if m.ov.kind == ovConfirm {
		t.Fatal("手元のファイルで確認を出した")
	}
}

func TestCloudContextMenu(t *testing.T) {
	m, _ := cloudModel(t)
	ap := m.activePane()
	has := func(name string) bool {
		selectRow(t, m, ap, name)
		_, items := m.buildFilerContextMenu(ap)
		for _, c := range items {
			if c.Payload == "CloudFetchPreview" {
				return true
			}
		}
		return false
	}
	if !has("online.txt") || has("local.txt") {
		t.Fatal("オンラインのみのファイルにだけ「ダウンロードしてプレビュー」を出す")
	}
}

// Box Drive の ~/Box はボリュームへのジャンクションで、Go は通常のフォルダとして扱わない (ModeIrregular)。
// 一覧ではフォルダとして出して、Enter で中へ入れるようにする (同じ扱いになる普通のジャンクションで試す)
func TestListJunctionAsDir(t *testing.T) {
	root := t.TempDir()
	tgt := filepath.Join(root, "target")
	os.MkdirAll(tgt, 0o755)
	os.WriteFile(filepath.Join(tgt, "in.txt"), []byte("x"), 0o644)
	dir := filepath.Join(root, "home")
	os.MkdirAll(dir, 0o755)
	link := filepath.Join(dir, "Box")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, tgt).CombinedOutput(); err != nil {
		t.Skipf("ジャンクションを作れない: %v %s", err, out)
	}
	ents, err := listLocalWithAttrs(normLocal(dir), true, false, SortNameAsc)
	if err != nil {
		t.Fatal(err)
	}
	if len(ents) != 1 || ents[0].kind != itDir || !ents[0].isLink || ents[0].size != 0 {
		t.Fatalf("ジャンクションがフォルダにならない: %+v", ents)
	}
	if sizeStr(ents[0]) != "<LNK>" {
		t.Fatalf("size = %s", sizeStr(ents[0]))
	}
}
