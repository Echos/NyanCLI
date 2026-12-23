package main

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
)

func withTrueColor(t *testing.T) {
	t.Helper()
	prev := lipgloss.ColorProfile()
	prevDark := lipgloss.HasDarkBackground()
	lipgloss.SetColorProfile(termenv.TrueColor)
	lipgloss.SetHasDarkBackground(true)
	t.Cleanup(func() {
		lipgloss.SetColorProfile(prev)
		lipgloss.SetHasDarkBackground(prevDark)
	})
}

// cellsWithoutBg は 1 行の中の、背景色 (48;2;r;g;b) が付いていない表示の文字の数を数える
func cellsWithoutBg(s string) int {
	bgOn := false
	n := 0
	for i := 0; i < len(s); {
		if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '[' {
			j := i + 2
			for j < len(s) && s[j] != 'm' {
				j++
			}
			params := s[i+2 : j]
			if params == "" || params == "0" {
				bgOn = false
			} else if strings.Contains(params, "48;") {
				bgOn = true
			}
			i = j + 1
			continue
		}
		if !bgOn {
			n++
		}
		_, size := utf8.DecodeRuneInString(s[i:])
		i += size
	}
	return n
}

func TestRowBgWholeLine(t *testing.T) {
	withTrueColor(t)
	m := perfModel(t, perfDir(t), true)
	ap := m.activePane()
	ap.Marked[ap.Rows[3].it.key()] = true
	ap.Marked[ap.Rows[4].it.key()] = true
	ap.setSel(4, m.listHeight())

	cursor := m.itemLine(ap, ap.Rows[2], 80, true, true)
	marked := m.itemLine(ap, ap.Rows[3], 80, false, true)
	markCur := m.itemLine(ap, ap.Rows[4], 80, true, true)
	inactive := m.itemLine(ap, ap.Rows[2], 80, true, false)
	inactiveMarked := m.itemLine(ap, ap.Rows[3], 80, true, false)
	plain := m.itemLine(ap, ap.Rows[5], 80, false, true)

	for name, l := range map[string]string{"cursor": cursor, "marked": marked, "markCur": markCur, "inactive": inactive, "inactiveMarked": inactiveMarked} {
		if n := cellsWithoutBg(l); n != 0 {
			t.Errorf("%s: 背景色の無い文字が %d 個ある (行の全体に付くはず): %q", name, n, l)
		}
	}
	if strings.Contains(plain, "48;2;") {
		t.Errorf("ふつうの行に背景色が付いた: %q", plain)
	}
	// それぞれ違う色
	bgOf := func(c lipgloss.AdaptiveColor) string { return c.Dark }
	seen := map[string]string{}
	for name, c := range map[string]lipgloss.AdaptiveColor{
		"cursor": defCursorBg, "inactive": defCursorInactiveBg, "mark": defMarkBg,
		"markCur": defMarkCursorBg, "markInactive": defMarkCursorInactiveBg, "visual": defVisualBg,
	} {
		if o, ok := seen[bgOf(c)]; ok {
			t.Errorf("%s と %s が同じ色", name, o)
		}
		seen[bgOf(c)] = name
	}
	if !strings.Contains(markCur, "▶") || !strings.Contains(marked, "*") {
		t.Errorf("カーソルの印・マークの印が消えた")
	}
}

func TestRowBgChoice(t *testing.T) {
	m := &model{appCfg: defaultAppConfig()}
	cases := []struct {
		sel, act, mark, vis bool
		want                lipgloss.AdaptiveColor
		ok                  bool
	}{
		{true, true, false, false, defCursorBg, true},
		{true, true, true, false, defMarkCursorBg, true},
		{true, true, true, true, defMarkCursorBg, true},
		{true, false, false, false, defCursorInactiveBg, true},
		{true, false, true, false, defMarkCursorInactiveBg, true},
		{false, true, true, false, defMarkBg, true},
		{false, true, true, true, defVisualBg, true},
		{false, true, false, false, lipgloss.AdaptiveColor{}, false},
	}
	for i, c := range cases {
		got, ok := m.rowBg(c.sel, c.act, c.mark, c.vis)
		if ok != c.ok || (ok && got != c.want) {
			t.Errorf("%d: got %v,%v want %v,%v", i, got, ok, c.want, c.ok)
		}
	}
	// 反対側のカーソルを出さない設定では、カーソルの色を付けない (マークの色は付ける)
	m.appCfg.General.ShowInactiveCsr = false
	if _, ok := m.rowBg(true, false, false, false); ok {
		t.Errorf("show_inactive_csr=false でも反対側のカーソルに色が付いた")
	}
	if got, _ := m.rowBg(true, false, true, false); got != defMarkBg {
		t.Errorf("show_inactive_csr=false のマークの行: %v", got)
	}
	// 設定で変える
	m.appCfg.Colors.MarkBg = "#102030"
	if got, _ := m.rowBg(false, true, true, false); got != (lipgloss.AdaptiveColor{Dark: "#102030", Light: "#102030"}) {
		t.Errorf("mark_bg の設定が効かない: %v", got)
	}
}

func TestParseRowColor(t *testing.T) {
	def := lipgloss.AdaptiveColor{Dark: "d", Light: "l"}
	cases := map[string]lipgloss.AdaptiveColor{
		"":                {Dark: "d", Light: "l"},
		"#abc":            {Dark: "#abc", Light: "#abc"},
		"#A0B0C0":         {Dark: "#A0B0C0", Light: "#A0B0C0"},
		"Surface1":        {Dark: mocha.Surface1, Light: latte.Surface1},
		"#111111/yellow":  {Dark: "#111111", Light: latte.Yellow},
		"blue/#eeeeee":    {Dark: mocha.Blue, Light: "#eeeeee"},
		"nocolor":         def,
		"#12345":          def,
		"#111111/nocolor": def,
	}
	for in, want := range cases {
		if got := parseRowColor(in, def); got != want {
			t.Errorf("%q: got %v want %v", in, got, want)
		}
	}
}

func TestColorsConfigLoad(t *testing.T) {
	c := defaultAppConfig()
	if err := c.mergeTOMLWithSource("[colors]\nmark_bg = \"#223344\"\ncursor_bg = \"bogus\"\n", "test"); err != nil {
		t.Fatal(err)
	}
	if c.Colors.MarkBg != "#223344" || c.Colors.CursorBg != "bogus" {
		t.Fatalf("[colors] を読めない: %+v", c.Colors)
	}
	p := c.Colors.problems()
	if len(p) != 1 || !strings.Contains(p[0], "cursor_bg") {
		t.Fatalf("読めない色の警告: %v", p)
	}
}
