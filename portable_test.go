package main

import (
	"os"
	"path/filepath"
	"testing"
)

// 持ち運び用 (ポータブル版) の置き場所: exe の横の nyancli-data と NYANCLI_HOME
func TestPortableHome(t *testing.T) {
	dir := t.TempDir()
	if got := portableHomeIn(dir); got != "" {
		t.Fatalf("nyancli-data が無いのに %q", got)
	}
	// 同じ名前のファイルはフォルダとみなさない
	if err := os.WriteFile(filepath.Join(dir, portableDataDir), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if got := portableHomeIn(dir); got != "" {
		t.Fatalf("ファイルなのに %q", got)
	}
	dir2 := t.TempDir()
	want := filepath.Join(dir2, portableDataDir)
	if err := os.Mkdir(want, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := portableHomeIn(dir2); got != want {
		t.Fatalf("portableHomeIn = %q, want %q", got, want)
	}

	// NYANCLI_HOME があれば、設定・記録・この PC だけの置き場所がすべてそこになる
	t.Setenv("NYANCLI_HOME", want)
	if got := userHomeDir(); got != want {
		t.Fatalf("userHomeDir = %q, want %q", got, want)
	}
	if got := dataRoot(); got != filepath.ToSlash(want) {
		t.Fatalf("dataRoot = %q", got)
	}
	if st, err := os.Stat(filepath.Join(want, "state")); err != nil || !st.IsDir() {
		t.Fatalf("state/ を作らない: %v", err)
	}
	if got := localConfigPath(""); got != filepath.Join(want, "state", "nyancli.local.toml") {
		t.Fatalf("localConfigPath = %q", got)
	}
	if got := thumbDiskDir(); got != filepath.Join(want, "thumbs") {
		t.Fatalf("thumbDiskDir = %q", got)
	}
	// ユーザーの設定 (nyancli.toml) も NYANCLI_HOME から読む
	if err := os.WriteFile(filepath.Join(want, "nyancli.toml"), []byte("[general]\nmax_tasks = 7\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if c, _ := loadAppConfig("", ""); c.General.MaxTasks != 7 {
		t.Fatalf("NYANCLI_HOME/nyancli.toml を読まない: max_tasks=%d", c.General.MaxTasks)
	}
	// 既に NYANCLI_HOME があれば applyPortableHome は何もしない
	if got := applyPortableHome(); got != "" || os.Getenv("NYANCLI_HOME") != want {
		t.Fatalf("applyPortableHome = %q, NYANCLI_HOME=%q", got, os.Getenv("NYANCLI_HOME"))
	}
}

// 起動したときの最初の画面: 左は引数のフォルダ、右はダウンロード (無ければホーム)
func TestPrepareStartDirs(t *testing.T) {
	home := t.TempDir()
	t.Setenv("NYANCLI_HOME", home)
	plain := t.TempDir()

	cfg := Config{}
	cfg.prepare(plain)
	if cfg.Root != filepath.ToSlash(home) || cfg.StartLeft != filepath.ToSlash(plain) || cfg.SSH == "" {
		t.Fatalf("Root=%q StartLeft=%q SSH=%q", cfg.Root, cfg.StartLeft, cfg.SSH)
	}
	cfg = Config{StartLeft: "C:/given"}
	cfg.prepare(plain)
	if cfg.StartLeft != "C:/given" {
		t.Fatalf("-L より引数のフォルダを優先した: %q", cfg.StartLeft)
	}

	m := newModel(Config{Root: cfg.Root, StartLeft: filepath.ToSlash(plain), DryRun: true, HistoryFile: filepath.Join(home, "h.json")})
	tab := m.activeTab()
	if tab.Panes[0].Kind != ProvLocal || tab.Panes[0].Dir != filepath.ToSlash(plain) {
		t.Fatalf("左: %v %q", tab.Panes[0].Kind, tab.Panes[0].Dir)
	}
	if tab.Panes[1].Kind != ProvLocal || tab.Panes[1].Dir != startDir("Downloads") {
		t.Fatalf("右: %v %q", tab.Panes[1].Kind, tab.Panes[1].Dir)
	}
}
