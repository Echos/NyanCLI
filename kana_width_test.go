package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
)

// termWidth は端末 (WezTerm など) が実際に使う幅。半角カナの濁点・半濁点 (U+FF9E・U+FF9F) は
// Unicode では前の字に結合する字 (Grapheme_Extend) なので、x/ansi・lipgloss・go-runewidth は「ｼﾞ」を幅 1 と数えるが、
// 端末は ｼ と ﾞ を別のセルに描いて幅 2 にする。その差を足す
func termWidth(s string) int {
	s = ansi.Strip(s)
	n := ansi.StringWidth(s)
	prev := rune(-1)
	for _, r := range s {
		if (r == 0xFF9E || r == 0xFF9F) && prev >= 0 && prev != ' ' {
			n++
		}
		prev = r
	}
	return n
}

// 半角カナ (濁点・半濁点つき)・BOM・罫線を含むテスト用の SQL
func kanaSQL() []byte {
	body := "-- ==========================================================\n" +
		"-- §1 ﾃﾞｰﾀ見本ﾃｰﾌﾞﾙ.ﾍﾟｰｼﾞ = ﾍﾟｰｼﾞA + ﾍﾟｰｼﾞB (ﾊﾟﾗﾒｰﾀが空の行だけ)\n" +
		"-- ==========================================================\n" +
		"UPDATE ﾃﾞｰﾀ見本ﾃｰﾌﾞﾙ\n   SET ﾍﾟｰｼﾞ = NVL(ﾍﾟｰｼﾞA,0) + NVL(ﾍﾟｰｼﾞB,0)\n WHERE 日付 BETWEEN '1900/01/01' AND '2000/12/31';\n"
	return append([]byte{0xEF, 0xBB, 0xBF}, strings.Repeat(body, 20)...)
}

// 半角カナの濁点を含むファイルをプレビューしても、どの行も端末の幅を超えない (超えると折り返して画面がスクロールし、
// 古い描画が重なって残る)
func TestPreviewHalfwidthKanaFitsTerminal(t *testing.T) {
	dir := t.TempDir()
	names := []string{"ﾃﾞｰﾀ見本_ﾊﾟｯﾁ.sql", "plain.sql"}
	m := setupLocalModel(t, dir, nil)
	for _, n := range names {
		if err := os.WriteFile(filepath.Join(dir, n), kanaSQL(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ap := m.activePane()
	ents, err := listLocalWithAttrs(ap.Dir, true, false, SortNameAsc)
	if err != nil {
		t.Fatal(err)
	}
	ap.Entries = ents
	for _, size := range [][2]int{{120, 36}, {200, 50}, {90, 30}} {
		m.w, m.h = size[0], size[1]
		m.rebuildPaneRows(ap, 20)
		for i := range ap.Rows {
			if ap.Rows[i].it.kind == itUp {
				continue
			}
			ap.Sel, ap.SelKey = i, ap.Rows[i].it.key()
			m.previewSync()
			v := m.View()
			lines := strings.Split(v, "\n")
			if len(lines) > m.h {
				t.Errorf("%dx%d %s: 行数 %d が高さ %d を超える", m.w, m.h, ap.Rows[i].it.name, len(lines), m.h)
			}
			for j, l := range lines {
				if !utf8.ValidString(l) {
					t.Errorf("%dx%d %s: %d 行目が UTF-8 でない", m.w, m.h, ap.Rows[i].it.name, j)
				}
				if w := termWidth(l); w > m.w {
					t.Errorf("%dx%d %s: %d 行目の端末上の幅 %d が %d を超える: %q", m.w, m.h, ap.Rows[i].it.name, j, w, m.w, ansi.Strip(l))
				}
			}
		}
	}
}

// 内蔵のテキストビューアでも同じ (行が端末の幅を超えない)
func TestTextViewerHalfwidthKanaFitsTerminal(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "ﾃﾞｰﾀ見本.sql")
	if err := os.WriteFile(p, kanaSQL(), 0o644); err != nil {
		t.Fatal(err)
	}
	m := setupLocalModel(t, dir, nil)
	for _, size := range [][2]int{{120, 36}, {80, 24}} {
		m.w, m.h = size[0], size[1]
		m.openTextViewerFor(item{kind: itFile, machine: "local", path: normLocal(p), name: "ﾃﾞｰﾀ見本.sql"})
		lines := strings.Split(m.View(), "\n")
		if len(lines) > m.h {
			t.Errorf("%dx%d: 行数 %d", m.w, m.h, len(lines))
		}
		for j, l := range lines {
			if w := termWidth(l); w > m.w {
				t.Errorf("%dx%d: %d 行目の端末上の幅 %d が %d を超える: %q", m.w, m.h, j, w, m.w, ansi.Strip(l))
			}
		}
	}
}

func TestFixHalfKana(t *testing.T) {
	cases := map[string]string{
		"ﾌﾞﾛｸﾞ記事ﾃｰﾌﾞﾙ":      "ブログ記事テーブル",
		"ﾃｽﾄ.sql":           "ﾃｽﾄ.sql", // 濁点の無い半角カナはそのまま
		"ﾊﾟｯﾁ ﾃｽﾄ":          "パッチ ﾃｽﾄ",
		"abc ====":          "abc ====",
		"Aﾞ":                "A゛", // 並びの先頭の濁点は単独の ゛
		"\x1b[31mｶﾞ\x1b[0m": "\x1b[31mガ\x1b[0m",
	}
	for in, want := range cases {
		got := fixHalfKana(in)
		if got != want {
			t.Errorf("fixHalfKana(%q) = %q, want %q", in, got, want)
		}
		if termWidth(got) != ansi.StringWidth(got) {
			t.Errorf("%q: 端末の幅 %d と数えた幅 %d が違う", got, termWidth(got), ansi.StringWidth(got))
		}
	}
}

// 一覧の行で、半角カナの濁点を含む名前でも右の列 (大きさ・日時) が削れない
func TestListRowHalfwidthKanaKeepsColumns(t *testing.T) {
	dir := t.TempDir()
	m := setupLocalModel(t, dir, []string{"ﾃﾞｰﾀ見本_ﾊﾟｯﾁ.sql", "plain.sql"})
	m.w, m.h = 200, 40
	v := ansi.Strip(m.View())
	for _, l := range strings.Split(v, "\n") {
		if strings.Contains(l, "データ見本_パッチ.sql") && strings.Contains(l, "B ") && strings.Contains(l, "…") {
			t.Errorf("右の列が削れている: %q", l)
		}
	}
	if !strings.Contains(v, "データ見本_パッチ.sql") {
		t.Error("名前が全角で出ていない")
	}
}
