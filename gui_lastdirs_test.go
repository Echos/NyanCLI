package main

import (
	"os"
	"path/filepath"
	"testing"
)

// GUI 版: 前回終わったときの左右のフォルダを覚え、次に開いたときにそこで開く (gui_lastdirs.go)
func TestGUILastDirsSaveAndRestore(t *testing.T) {
	base := t.TempDir()
	left := filepath.Join(base, "左のフォルダ")
	right := filepath.Join(base, "right dir")
	for _, d := range []string{left, right} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	state := filepath.Join(base, "home", guiLastDirsFile)

	m := newModel(Config{Root: base, StartLeft: filepath.ToSlash(left), StartRight: filepath.ToSlash(right)})
	if err := saveGUILastDirs(state, m); err != nil {
		t.Fatal(err)
	}

	// 1. 引数なし: 左右とも前回のフォルダ
	cfg := Config{Root: base}
	applyGUILastDirs(&cfg, state)
	if cfg.StartLeft != filepath.ToSlash(left) || cfg.StartRight != filepath.ToSlash(right) {
		t.Fatalf("前回のフォルダで開かない: L=%q R=%q", cfg.StartLeft, cfg.StartRight)
	}
	m2 := newModel(cfg)
	if got := m2.activeTab().Panes[0].Dir; got != filepath.ToSlash(left) {
		t.Fatalf("左の画面: %q", got)
	}
	if got := m2.activeTab().Panes[1].Dir; got != filepath.ToSlash(right) {
		t.Fatalf("右の画面: %q", got)
	}

	// 2. 引数で左を指定: 左は指定、右は前回
	other := filepath.ToSlash(base)
	cfg = Config{Root: base, StartLeft: other}
	applyGUILastDirs(&cfg, state)
	if cfg.StartLeft != other || cfg.StartRight != filepath.ToSlash(right) {
		t.Fatalf("引数の指定を優先しない: L=%q R=%q", cfg.StartLeft, cfg.StartRight)
	}

	// 3. 前回のフォルダが無くなった: その画面だけ既定の表示
	if err := os.RemoveAll(right); err != nil {
		t.Fatal(err)
	}
	cfg = Config{Root: base}
	applyGUILastDirs(&cfg, state)
	if cfg.StartLeft != filepath.ToSlash(left) || cfg.StartRight != "" {
		t.Fatalf("無くなったフォルダを使った: L=%q R=%q", cfg.StartLeft, cfg.StartRight)
	}
	m3 := newModel(cfg)
	if got := m3.activeTab().Panes[1].Dir; got != startDir("Downloads") {
		t.Fatalf("無くなった右の画面が既定の表示でない: %q", got)
	}

	// 4. フォルダでなくファイル・記録が壊れている・記録が無い: 既定の表示
	f := filepath.Join(base, "a.txt")
	os.WriteFile(f, []byte("x"), 0o644)
	for _, body := range []string{`{"left":"` + filepath.ToSlash(f) + `"}`, `{壊れている`, ``} {
		os.WriteFile(state, []byte(body), 0o644)
		cfg = Config{Root: base}
		applyGUILastDirs(&cfg, state)
		if cfg.StartLeft != "" || cfg.StartRight != "" {
			t.Fatalf("使えない記録 %q で場所を入れた: L=%q R=%q", body, cfg.StartLeft, cfg.StartRight)
		}
	}
	os.Remove(state)
	cfg = Config{Root: base}
	applyGUILastDirs(&cfg, state)
	if cfg.StartLeft != "" || cfg.StartRight != "" {
		t.Fatal("記録が無いのに場所を入れた")
	}

	// 5. 仮想の一覧・リモートは覚えない・使わない
	os.WriteFile(state, []byte(`{"left":"@find:x","right":"wsl:/home/x"}`), 0o644)
	cfg = Config{Root: base}
	applyGUILastDirs(&cfg, state)
	if cfg.StartLeft != "" || cfg.StartRight != "" {
		t.Fatalf("仮想の一覧・リモートを使った: L=%q R=%q", cfg.StartLeft, cfg.StartRight)
	}
	if got := lastDirSpec(&PaneState{Kind: ProvRemote, Machine: "wsl", Dir: "/home/x"}); got != "" {
		t.Fatalf("リモートを覚えた: %q", got)
	}
	if got := lastDirSpec(&PaneState{Kind: ProvGrep, Dir: "@grep"}); got != "" {
		t.Fatalf("検索の結果を覚えた: %q", got)
	}
	// アーカイブの中は、アーカイブのあるフォルダ
	zip := filepath.Join(left, "a.zip")
	os.WriteFile(zip, []byte("PK"), 0o644)
	if got := lastDirSpec(&PaneState{Kind: ProvZip, Dir: filepath.ToSlash(zip) + "/sub/dir"}); got != filepath.ToSlash(left) {
		t.Fatalf("アーカイブの中: %q", got)
	}
}
