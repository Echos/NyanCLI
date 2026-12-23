package main

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// testBash はテストでリモートの命令を動かす bash (Windows は Git Bash。WSL の bash は使わない)。無ければ空
func testBash() string {
	if runtime.GOOS == "windows" {
		if g, err := exec.LookPath("git"); err == nil {
			d := filepath.Dir(g)
			for _, p := range []string{filepath.Join(d, "..", "bin", "bash.exe"), filepath.Join(d, "..", "..", "bin", "bash.exe")} {
				if exists(p) {
					return filepath.Clean(p)
				}
			}
		}
		if p := filepath.Join(os.Getenv("ProgramFiles"), "Git", "bin", "bash.exe"); exists(p) {
			return p
		}
		return ""
	}
	p, _ := exec.LookPath("bash")
	return p
}

// fakeRemote は ssh の代わりに手元の bash (Git Bash) でリモートの命令を動かす。リモートのパスは手元の一時フォルダ
func fakeRemote(t *testing.T) (fail *string) {
	t.Helper()
	bash := testBash()
	if bash == "" {
		t.Skip("bash が無い")
	}
	var mu sync.Mutex
	failOn := ""
	sshExecHook = func(ctx context.Context, machine, cmdStr string, stdin io.Reader, stdout io.Writer) (string, error) {
		mu.Lock()
		f := failOn
		mu.Unlock()
		if f != "" && strings.Contains(cmdStr, f) {
			if stdin != nil {
				_, _ = io.Copy(io.Discard, stdin)
			}
			return "わざと失敗", errors.New("exit status 1")
		}
		cmd := exec.CommandContext(ctx, bash, "-c", cmdStr)
		var errb bytes.Buffer
		cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, stdout, &errb
		if stdout == nil {
			cmd.Stdout = io.Discard
		}
		err := cmd.Run()
		return strings.TrimSpace(errb.String()), err
	}
	t.Cleanup(func() { sshExecHook = nil })
	return &failOn
}

func mkTree(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, body := range files {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if strings.HasSuffix(rel, "/") {
			_ = os.MkdirAll(p, 0o755)
			continue
		}
		writeFile(t, p, body)
	}
}

func readTree(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		b, _ := os.ReadFile(p)
		out[filepath.ToSlash(rel)] = string(b)
		return nil
	})
	return out
}

func xitem(machine, p string, isDir bool) item {
	k := itFile
	if isDir {
		k = itDir
	}
	return item{kind: k, machine: machine, path: filepath.ToSlash(p), name: filepath.Base(p)}
}

func noConflict(t *testing.T) func(ConflictPrompt) ConflictChoice {
	return func(cp ConflictPrompt) ConflictChoice {
		t.Fatalf("衝突の確認を出した: %+v", cp)
		return ConflictChoice{Action: ConflictCancel}
	}
}

func runXfer(t *testing.T, items []item, dstMachine, dstDir string, move bool, ask func(ConflictPrompt) ConflictChoice) (*TaskProgress, []movedTransferItem, int, error) {
	t.Helper()
	var mu sync.Mutex
	prog := &TaskProgress{}
	upd := func(f func(*TaskProgress)) { mu.Lock(); f(prog); mu.Unlock() }
	moved, n, err := executeCopyOrMoveTracked(context.Background(), Config{}, defaultAppConfig(), items, dstMachine, filepath.ToSlash(dstDir), move, upd, ask)
	return prog, moved, n, err
}

func TestXferLocalToRemoteTreeAndMtime(t *testing.T) {
	fakeRemote(t)
	src, dst := t.TempDir(), t.TempDir()
	mkTree(t, src, map[string]string{"dir/a.txt": "A", "dir/sub/b.txt": "BB", "dir/空/": "", "日本語 ファイル.txt": "日本"})
	old := time.Date(2024, 5, 6, 7, 8, 9, 0, time.Local)
	_ = os.Chtimes(filepath.Join(src, "dir", "a.txt"), old, old)
	items := []item{xitem("local", filepath.Join(src, "dir"), true), xitem("local", filepath.Join(src, "日本語 ファイル.txt"), false)}
	prog, _, n, err := runXfer(t, items, "fake", dst, false, noConflict(t))
	if err != nil || n != 2 {
		t.Fatalf("写せない: n=%d err=%v", n, err)
	}
	got := readTree(t, dst)
	want := map[string]string{"dir/a.txt": "A", "dir/sub/b.txt": "BB", "日本語 ファイル.txt": "日本"}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q (全体 %v)", k, got[k], v, got)
		}
	}
	if _, err := os.Stat(filepath.Join(dst, "dir", "空")); err != nil {
		t.Errorf("空のフォルダを写さない")
	}
	if fi, _ := os.Stat(filepath.Join(dst, "dir", "a.txt")); fi == nil || !fi.ModTime().Equal(old) {
		t.Errorf("更新日時を保たない: %v", fi.ModTime())
	}
	if prog.TotalFiles != 3 || prog.DoneFiles != 3 || prog.DoneBytes != int64(len("A")+len("BB")+len("日本")) {
		t.Errorf("進み具合: %+v", *prog)
	}
	if _, err := os.Stat(filepath.Join(src, "dir", "a.txt")); err != nil {
		t.Error("コピーで元を消した")
	}
}

func TestXferRemoteToLocalWithConflict(t *testing.T) {
	fakeRemote(t)
	src, dst := t.TempDir(), t.TempDir()
	mkTree(t, src, map[string]string{"a.txt": "new", "d/x.txt": "X", ".gitignore": "g"})
	mkTree(t, dst, map[string]string{"a.txt": "old", "d/keep.txt": "K"})
	asked := map[string]bool{}
	ask := func(cp ConflictPrompt) ConflictChoice {
		asked[filepath.Base(cp.DstPath)] = true
		if strings.HasSuffix(cp.DstPath, "a.txt") {
			return ConflictChoice{Action: ConflictAutoRename}
		}
		return ConflictChoice{Action: ConflictOverwrite} // フォルダは中身を重ねる
	}
	items := []item{xitem("fake", filepath.Join(src, "a.txt"), false), xitem("fake", filepath.Join(src, "d"), true), xitem("fake", filepath.Join(src, ".gitignore"), false)}
	_, _, n, err := runXfer(t, items, "local", dst, false, ask)
	if err != nil || n != 3 {
		t.Fatalf("写せない: n=%d err=%v", n, err)
	}
	got := readTree(t, dst)
	for k, v := range map[string]string{"a.txt": "old", "a_1.txt": "new", "d/x.txt": "X", "d/keep.txt": "K", ".gitignore": "g"} {
		if got[k] != v {
			t.Errorf("%s = %q, want %q (全体 %v)", k, got[k], v, got)
		}
	}
	if !asked["a.txt"] || !asked["d"] || asked[".gitignore"] {
		t.Errorf("確認の出し方: %v", asked)
	}
	for k := range got {
		if strings.HasSuffix(k, ".part") {
			t.Errorf("書きかけが残った: %s", k)
		}
	}
}

func TestXferMoveDeletesOnlyAfterAllCopied(t *testing.T) {
	fail := fakeRemote(t)
	src, dst := t.TempDir(), t.TempDir()
	mkTree(t, src, map[string]string{"m/a.txt": "A", "b.txt": "B"})
	items := []item{xitem("local", filepath.Join(src, "m"), true), xitem("local", filepath.Join(src, "b.txt"), false)}
	// 先の tar が失敗したら、元は消さない
	*fail = "tar -xf"
	_, _, _, err := runXfer(t, items, "fake", dst, true, noConflict(t))
	if err == nil || !strings.Contains(err.Error(), "元は消していない") {
		t.Fatalf("失敗を知らせない: %v", err)
	}
	if _, err := os.Stat(filepath.Join(src, "m", "a.txt")); err != nil {
		t.Fatal("失敗したのに元を消した")
	}
	*fail = ""
	_, moved, n, err := runXfer(t, items, "fake", dst, true, noConflict(t))
	if err != nil || n != 2 || len(moved) != 2 {
		t.Fatalf("移せない: n=%d moved=%d err=%v", n, len(moved), err)
	}
	if _, err := os.Stat(filepath.Join(src, "m")); !os.IsNotExist(err) {
		t.Error("移したのに元が残る")
	}
	if got := readTree(t, dst); got["m/a.txt"] != "A" || got["b.txt"] != "B" {
		t.Errorf("先: %v", got)
	}
}

func TestXferWithinRemoteAndDuplicate(t *testing.T) {
	fakeRemote(t)
	root := t.TempDir()
	src, dst := filepath.Join(root, "src"), filepath.Join(root, "dst")
	mkTree(t, src, map[string]string{"d/x.txt": "X", "f.txt": "F"})
	mkTree(t, dst, map[string]string{"d/keep.txt": "K"})
	ask := func(ConflictPrompt) ConflictChoice { return ConflictChoice{Action: ConflictOverwrite} }
	// 同じリモートの中のコピー (フォルダは中身を重ねる)
	items := []item{xitem("fake", filepath.Join(src, "d"), true), xitem("fake", filepath.Join(src, "f.txt"), false)}
	if _, _, _, err := runXfer(t, items, "fake", dst, false, ask); err != nil {
		t.Fatal(err)
	}
	if got := readTree(t, dst); got["d/x.txt"] != "X" || got["d/keep.txt"] != "K" || got["f.txt"] != "F" {
		t.Fatalf("同じリモートの中のコピー: %v", got)
	}
	if _, err := os.Stat(filepath.Join(dst, "d", "d")); err == nil {
		t.Fatal("フォルダの中にフォルダを入れた")
	}
	// 同じフォルダへのコピーは複製
	if _, _, _, err := runXfer(t, []item{xitem("fake", filepath.Join(src, "f.txt"), false), xitem("fake", filepath.Join(src, "d"), true)}, "fake", src, false, noConflict(t)); err != nil {
		t.Fatal(err)
	}
	if got := readTree(t, src); got["f_1.txt"] != "F" || got["d_1/x.txt"] != "X" {
		t.Fatalf("リモートの同じフォルダの複製: %v", got)
	}
	// 同じリモートの中の移動は mv
	other := filepath.Join(root, "other")
	_, moved, _, err := runXfer(t, []item{xitem("fake", filepath.Join(src, "f_1.txt"), false)}, "fake", other, true, noConflict(t))
	if err != nil || len(moved) != 1 {
		t.Fatalf("移せない: %v", err)
	}
	if _, err := os.Stat(filepath.Join(src, "f_1.txt")); !os.IsNotExist(err) {
		t.Error("移したのに元が残る")
	}
	if b, _ := os.ReadFile(filepath.Join(other, "f_1.txt")); string(b) != "F" {
		t.Error("移した先に無い")
	}
}

func TestXferRemoteToRemoteRelay(t *testing.T) {
	fakeRemote(t)
	src, dst := t.TempDir(), t.TempDir()
	mkTree(t, src, map[string]string{"d/a.txt": "A", "d/s/b.txt": "B"})
	mkTree(t, dst, map[string]string{"d/": ""})
	ask := func(ConflictPrompt) ConflictChoice { return ConflictChoice{Action: ConflictAutoRename} }
	prog, _, n, err := runXfer(t, []item{xitem("fakeA", filepath.Join(src, "d"), true)}, "fakeB", dst, false, ask)
	if err != nil || n != 1 {
		t.Fatalf("別のリモートへ写せない: %v", err)
	}
	if got := readTree(t, dst); got["d_1/a.txt"] != "A" || got["d_1/s/b.txt"] != "B" {
		t.Fatalf("中継: %v", got)
	}
	if prog.DoneFiles != 2 {
		t.Errorf("進み具合: %+v", *prog)
	}
}

func TestRenameTopRejectsUnsafe(t *testing.T) {
	ren := map[string]string{"d": "d_1"}
	for in, want := range map[string]string{"d/a.txt": "d_1/a.txt", "./d/x": "d_1/x", ".gitignore": ".gitignore", "d": "d_1"} {
		if got, ok := renameTop(in, ren); !ok || got != want {
			t.Errorf("renameTop(%q) = %q %v, want %q", in, got, ok, want)
		}
	}
	for _, bad := range []string{"../x", "/etc/passwd", "d/../../x", ".."} {
		if _, ok := renameTop(bad, ren); ok {
			t.Errorf("危ない名前を通した: %q", bad)
		}
	}
}

func TestExtractSkipsSymlinks(t *testing.T) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	_ = tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: "a.txt", Size: 1, Mode: 0o644})
	_, _ = tw.Write([]byte("a"))
	_ = tw.WriteHeader(&tar.Header{Typeflag: tar.TypeSymlink, Name: "ln", Linkname: "a.txt"})
	_ = tw.Close()
	dst := t.TempDir()
	n, err := extractTarToLocal(context.Background(), tar.NewReader(&buf), filepath.ToSlash(dst), nil, xferProgress{})
	if err != nil || n != 1 {
		t.Fatalf("リンクを飛ばさない: n=%d err=%v", n, err)
	}
	if b, _ := os.ReadFile(filepath.Join(dst, "a.txt")); string(b) != "a" {
		t.Error("ファイルを書かない")
	}
}
