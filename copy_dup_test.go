package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFile(t *testing.T, p, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDuplicatePathNames(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "memo.txt"), "a")
	writeFile(t, filepath.Join(dir, ".gitignore"), "a")
	_ = os.MkdirAll(filepath.Join(dir, "v1.2"), 0o755)
	d := filepath.ToSlash(dir)
	base := func(p string) string { return baseName(p) }

	if got := base(duplicatePath(d+"/memo.txt", "", false, nil)); got != "memo_1.txt" {
		t.Errorf("既定の書式: %s", got)
	}
	writeFile(t, filepath.Join(dir, "memo_1.txt"), "a")
	if got := base(duplicatePath(d+"/memo.txt", `\N_\SN(1)`, false, nil)); got != "memo_2.txt" {
		t.Errorf("既にある名前で番号を進めない: %s", got)
	}
	if got := base(duplicatePath(d+"/v1.2", "", true, nil)); got != "v1.2_1" {
		t.Errorf("フォルダは拡張子を分けない: %s", got)
	}
	if got := base(duplicatePath(d+"/.gitignore", "", false, nil)); got != ".gitignore_1" {
		t.Errorf("ドットで始まる名前: %s", got)
	}
	// エクスプローラー風の書式 (番号なし)
	if got := base(duplicatePath(d+"/memo.txt", `\N - コピー`, false, nil)); got != "memo - コピー.txt" {
		t.Errorf("番号の無い書式: %s", got)
	}
	writeFile(t, filepath.Join(dir, "memo - コピー.txt"), "a")
	if got := base(duplicatePath(d+"/memo.txt", `\N - コピー`, false, nil)); got != "memo - コピー (2).txt" {
		t.Errorf("番号の無い書式で 2 つめ: %s", got)
	}
	// 使うと決めた名前は避ける (確認・dry-run の見込み)
	taken := map[string]bool{strings.ToLower(d + "/memo_2.txt"): true}
	if got := base(duplicatePath(d+"/memo.txt", "", false, taken)); got != "memo_3.txt" {
		t.Errorf("予約した名前を避けない: %s", got)
	}
}

func dupItems(t *testing.T, dir string) []item {
	t.Helper()
	d := filepath.ToSlash(dir)
	writeFile(t, filepath.Join(dir, "memo.txt"), "hello")
	writeFile(t, filepath.Join(dir, "sub", "in.txt"), "inner")
	return []item{
		{kind: itFile, machine: "local", path: d + "/memo.txt", name: "memo.txt", size: 5},
		{kind: itDir, machine: "local", path: d + "/sub", name: "sub"},
	}
}

func TestCopySameDirMakesDuplicates(t *testing.T) {
	dir := t.TempDir()
	items := dupItems(t, dir)
	app := defaultAppConfig()
	noAsk := func(ConflictPrompt) ConflictChoice {
		t.Fatal("複製で上書きの確認を出した")
		return ConflictChoice{Action: ConflictCancel}
	}
	for round := 1; round <= 2; round++ {
		_, n, err := executeCopyOrMoveTracked(context.Background(), Config{}, app, items, "local", filepath.ToSlash(dir), false, nil, noAsk)
		if err != nil || n != 2 {
			t.Fatalf("%d 回目: 複製できない n=%d err=%v", round, n, err)
		}
	}
	for _, c := range []struct{ path, want string }{
		{"memo.txt", "hello"}, {"memo_1.txt", "hello"}, {"memo_2.txt", "hello"},
		{"sub/in.txt", "inner"}, {"sub_1/in.txt", "inner"}, {"sub_2/in.txt", "inner"},
	} {
		b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(c.path)))
		if err != nil || string(b) != c.want {
			t.Errorf("%s: %q %v", c.path, b, err)
		}
	}
}

func TestMoveSameDirDoesNothing(t *testing.T) {
	dir := t.TempDir()
	items := dupItems(t, dir)
	_, n, err := executeCopyOrMoveTracked(context.Background(), Config{}, defaultAppConfig(), items, "local", filepath.ToSlash(dir), true, nil, nil)
	if err != nil || n != 0 {
		t.Fatalf("同じフォルダへの移動で何かした: n=%d err=%v", n, err)
	}
	ents, _ := os.ReadDir(dir)
	if len(ents) != 2 {
		t.Fatalf("ファイルが増減した: %d", len(ents))
	}
}

func TestPlanDuplicatesSkipsOtherFolders(t *testing.T) {
	dir := t.TempDir()
	items := dupItems(t, dir)
	other := filepath.ToSlash(t.TempDir())
	items = append(items, item{kind: itFile, machine: "local", path: other + "/x.txt", name: "x.txt"})
	got := planDuplicates(items, "local", filepath.ToSlash(dir), "")
	if strings.Join(got, ",") != "memo_1.txt,sub_1" {
		t.Fatalf("複製の見込み: %v", got)
	}
	// 同じ名前が 2 つあっても、見込みで重ならない (仮想一覧の別フォルダの同名は複製ではない)
	if sameDirCopy(items[2], "local", filepath.ToSlash(dir)) {
		t.Fatal("別のフォルダの項目を複製とみなした")
	}
}

// 左右の画面が同じフォルダでも、コピーはエラーにせず複製に進む (移動はしない)
func TestCopyToOppositeSameDir(t *testing.T) {
	dir := t.TempDir()
	m := setupLocalModel(t, dir, []string{"memo.txt"})
	ap := m.activePane()
	op := m.oppositePane()
	op.Kind, op.Machine, op.Dir = ProvLocal, "local", ap.Dir
	ap.Sel = 1
	ap.SelKey = ap.Rows[1].it.key()

	m.startCopyOrMoveWithOpts(false, false, true)
	if m.statusErr || !strings.Contains(m.status, "複製: memo_1.txt") {
		t.Fatalf("コピーで複製に進まない: %q (err=%v)", m.status, m.statusErr)
	}
	m.startCopyOrMoveWithOpts(true, false, true)
	if !m.statusErr || !strings.Contains(m.status, "移動しない") {
		t.Fatalf("移動で止めない: %q", m.status)
	}
	// 送り先の指定 (CopyTo) でも同じ
	m.executeDestTransfer(false, ap.Dir, nil)
	if m.ov.kind == ovConfirm {
		m.ov = overlayState{}
	}
	if m.statusErr {
		t.Fatalf("CopyTo で同じフォルダをエラーにした: %q", m.status)
	}
	m.executeDestTransfer(true, ap.Dir, nil)
	if !m.statusErr {
		t.Fatalf("MoveTo で同じフォルダを止めない: %q", m.status)
	}
	// リモートの同じフォルダも複製できる (remote_xfer.go)。移動だけ止める
	if msg := sameDirTransferError(false, "srv"); msg != "" {
		t.Fatalf("リモートの同じフォルダのコピーを止めた: %s", msg)
	}
	if msg := sameDirTransferError(true, "srv"); msg == "" {
		t.Fatal("リモートの同じフォルダへの移動を止めない")
	}
}
