package main

import (
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// ファイル名は途中を省き、頭と末尾 (拡張子・版の印) を残す。幅は全角 2 桁で数え、はみ出さない
func TestMidName(t *testing.T) {
	cases := []struct {
		name string
		w    int
		want string
	}{
		{"会議の記録_四半期報告_最終の確認_r4.xlsx", 24, "会議の記録_四…認_r4.xlsx"},
		{"20261119-release-no-ABC-2026-114938-appendix.md", 30, "20261119-release-n…appendix.md"},
		{"short.txt", 20, "short.txt"},
		{"abcdefghij.verylongextension", 12, "abcdefg…sion"},
		{"あいうえおかきくけこ", 7, "あい…こ"},
		{"abcdefgh.txt", 4, "abc…"},
		{"abcdefgh.txt", 1, "…"},
		{"abcdefgh.txt", 0, ""},
	}
	for _, c := range cases {
		got := midName(c.name, c.w)
		if ansi.StringWidth(got) > c.w {
			t.Errorf("%q w=%d: 幅 %d がはみ出す: %q", c.name, c.w, ansi.StringWidth(got), got)
		}
		if got != c.want {
			t.Errorf("%q w=%d: %q, want %q", c.name, c.w, got, c.want)
		}
	}
	// どの幅でもはみ出さず、拡張子が残る (幅が十分あれば)
	n := "会議の記録_四半期報告_最終の確認_付録_r3.xlsx"
	for w := 1; w <= ansi.StringWidth(n)+2; w++ {
		got := midName(n, w)
		if gw := ansi.StringWidth(got); gw > w {
			t.Fatalf("w=%d: 幅 %d: %q", w, gw, got)
		}
		if w >= 16 && got[len(got)-len(".xlsx"):] != ".xlsx" {
			t.Errorf("w=%d: 拡張子が残らない: %q", w, got)
		}
	}
}

// パスは途中のフォルダを省き、ファイル名も入らなければファイル名の途中を省く。見出しの札は残す
func TestElidePathNameAndHeader(t *testing.T) {
	p := "C:/Users/sample/dev/Doc/資料/Doc製品紹介インターネット公開版_資料（AB3分）_r2.xlsx"
	for _, w := range []int{20, 30, 40, 60} {
		got := elidePathName(p, w)
		if gw := ansi.StringWidth(got); gw > w {
			t.Fatalf("w=%d: 幅 %d: %q", w, gw, got)
		}
		if got[len(got)-len(".xlsx"):] != ".xlsx" {
			t.Errorf("w=%d: 拡張子が残らない: %q", w, got)
		}
	}
	h := headerPathLabel("[LOCAL:日時↓] ", "C:/Users/sample/AppData/Local/Temp/sample/0123456789abcdef/scratchpad/gui0", 50)
	if ansi.StringWidth(h) > 50 || h[:len("[LOCAL:日時↓] ")] != "[LOCAL:日時↓] " || h[len(h)-len("gui0"):] != "gui0" {
		t.Fatalf("見出し: %q", h)
	}
}

// 3 列の幅の比 (既定 1.5:1.5:1)。狭い画面では最小の幅を優先する
func TestColumnRatioWidths(t *testing.T) {
	m := &model{appCfg: defaultAppConfig(), layout: LayoutStandard}
	m.h = 50
	for _, w := range []int{150, 186, 240, 300} {
		m.w = w
		sw := m.sideWidth()
		lw, rw := splitListWidths(m.listsWidth(), m.listRatioDefault())
		t.Logf("幅 %d: 左 %d・右 %d・右の列 %d (3 列=%v)", w, lw, rw, sw, m.sideColumn())
		if w >= 240 && (sw > w*27/100 || sw < w*23/100) {
			t.Errorf("幅 %d: 右の列 %d が 1/4 くらいでない", w, sw)
		}
		if sw < sideMinW {
			t.Errorf("幅 %d: 右の列が最小の幅より狭い: %d", w, sw)
		}
	}
	m.appCfg.Layout.ColumnRatio = ""
	m.w = 240
	if sw := m.sideWidth(); sw != 240*36/100 {
		t.Errorf("column_ratio が空なら side_width (36%%): %d", sw)
	}
	for _, s := range []string{"1:1", "a:b:c", "0:1:1", "1.5:1.5:1:1"} {
		if _, _, _, ok := parseColumnRatio(s); ok {
			t.Errorf("%q は比として受け付けない", s)
		}
	}
}
