package main

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// fakeFS は detectCloudDirs に渡す、決まったフォルダだけがある見せかけのファイルシステム
func fakeFS(dirs ...string) (func(string) []string, func(string) bool) {
	set := map[string]bool{}
	for _, d := range dirs {
		set[filepath.Clean(d)] = true
	}
	readDir := func(dir string) []string {
		var out []string
		dir = filepath.Clean(dir)
		for d := range set {
			if filepath.Dir(d) == dir {
				out = append(out, filepath.Base(d))
			}
		}
		return out
	}
	isDir := func(p string) bool { return set[filepath.Clean(p)] }
	return readDir, isDir
}

func labelsOf(ds []cloudDir) []string {
	var out []string
	for _, d := range ds {
		out = append(out, d.Label)
	}
	return out
}

func TestDetectCloudDirs(t *testing.T) {
	home := filepath.Join(string(filepath.Separator)+"home", "u")
	j := func(e ...string) string { return filepath.Join(append([]string{home}, e...)...) }

	t.Run("windows", func(t *testing.T) {
		biz := j("OneDrive - 会社")
		env := map[string]string{"OneDriveCommercial": biz, "OneDrive": biz}
		readDir, isDir := fakeFS(j("Box"), biz, j("OneDrive"), j("Dropbox"), j("Documents"))
		got := detectCloudDirs("windows", home, func(k string) string { return env[k] }, readDir, isDir)
		want := []string{"Box Drive", "OneDrive - 会社", "OneDrive", "Dropbox"}
		if !reflect.DeepEqual(labelsOf(got), want) {
			t.Fatalf("labels = %v, want %v", labelsOf(got), want)
		}
		if got[0].Path != filepath.ToSlash(j("Box")) {
			t.Fatalf("Box の場所 = %s", got[0].Path)
		}
	})
	t.Run("windows で何も無い", func(t *testing.T) {
		readDir, isDir := fakeFS(j("Documents"))
		// 環境変数があってもフォルダが無ければ出さない
		got := detectCloudDirs("windows", home, func(k string) string { return j("OneDrive") }, readDir, isDir)
		if len(got) != 0 {
			t.Fatalf("無いのに出した: %v", got)
		}
	})
	t.Run("darwin", func(t *testing.T) {
		cs := j("Library", "CloudStorage")
		readDir, isDir := fakeFS(cs, filepath.Join(cs, "Box-Box"), filepath.Join(cs, "OneDrive-Personal"),
			j("Library", "Mobile Documents", "com~apple~CloudDocs"))
		got := detectCloudDirs("darwin", home, func(string) string { return "" }, readDir, isDir)
		want := []string{"Box Drive", "OneDrive (Personal)", "iCloud Drive"}
		if !reflect.DeepEqual(labelsOf(got), want) {
			t.Fatalf("labels = %v, want %v", labelsOf(got), want)
		}
	})
	t.Run("linux", func(t *testing.T) {
		readDir, isDir := fakeFS(j("Dropbox"))
		got := detectCloudDirs("linux", home, func(string) string { return "" }, readDir, isDir)
		if !reflect.DeepEqual(labelsOf(got), []string{"Dropbox"}) {
			t.Fatalf("labels = %v", labelsOf(got))
		}
	})
}

func TestCloudRegDirsAreBuiltin(t *testing.T) {
	rs := cloudRegDirs([]cloudDir{{Label: "Box Drive", Path: "C:/Users/u/Box"}})
	if len(rs) != 1 || rs[0].Source != "builtin" || rs[0].Path != "C:/Users/u/Box" || !strings.Contains(rs[0].Label, "Box Drive") {
		t.Fatalf("reg dirs = %+v", rs)
	}
}

func TestCloudOnlyPreviewDoesNotNeedContent(t *testing.T) {
	mt := time.Date(2026, 11, 16, 12, 0, 0, 0, time.Local)
	p := cloudOnlyPreview("メモ.txt", 1200, mt)
	if p.kind != "cloud" || !strings.Contains(p.note, "Alt+Y") || !strings.Contains(p.info, "オンラインのみ") {
		t.Fatalf("text: %+v", p)
	}
	p = cloudOnlyPreview("資料.pdf", 1200, mt)
	if p.kind != "binary" || !strings.Contains(p.info, "PDF") || !strings.Contains(p.info, "オンラインのみ") {
		t.Fatalf("pdf: %+v", p)
	}
	p = cloudOnlyPreview("大きい.log", cloudFetchMaxBytes+1, mt)
	if strings.Contains(p.note, "Alt+Y でダウンロード") {
		t.Fatalf("大きいものに Alt+Y を勧めた: %s", p.note)
	}
	p = cloudOnlyPreview("写真.png", 1200, mt)
	if p.kind != "cloud" || p.img != nil {
		t.Fatalf("png: %+v", p)
	}
}

func TestCloudAutoPreview(t *testing.T) {
	cfg := Config{}
	if cloudAutoPreview(cfg, "a.txt", 10) {
		t.Fatal("既定 (0) で確認なしに読んだ")
	}
	cfg.CloudPreviewKB = 4
	switch {
	case !cloudAutoPreview(cfg, "a.txt", 4096):
		t.Fatal("上限ちょうどのテキストを読まない")
	case cloudAutoPreview(cfg, "a.txt", 4097):
		t.Fatal("上限を超えたのに読んだ")
	case cloudAutoPreview(cfg, "a.png", 10):
		t.Fatal("画像は確認なしに読まない")
	case cloudAutoPreview(cfg, "a.xlsx", 10):
		t.Fatal("テキストでないものは読まない")
	}
}

func TestInsideCloudDir(t *testing.T) {
	dirs := []cloudDir{{Label: "Box Drive", Path: "C:/Users/u/Box"}}
	for p, want := range map[string]bool{
		"C:/Users/u/Box":          true,
		"C:/Users/u/Box/組織フォルダ/a": true,
		"c:/users/u/box/x":        true,
		"C:/Users/u/Boxes":        false,
		"C:/Users/u":              false,
	} {
		if got := insideCloudDirOf(p, dirs, "windows"); got != want {
			t.Errorf("%s: %v, want %v", p, got, want)
		}
	}
	if insideCloudDirOf("/home/u/box/x", []cloudDir{{Path: "/home/u/Box"}}, "linux") {
		t.Error("Linux は大文字と小文字を区別する")
	}
}
