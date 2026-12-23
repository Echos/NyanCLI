package main

// 一覧の行の背景色。
// カーソル (青み)・マーク (琥珀) ・ビジュアル選択 (紫み) をはっきり違う色相にし、カーソルがマークした行に重なったときは
// 琥珀を明るくする。反対側 (フォーカスの無い) の一覧のカーソルは控えめな色にする。色は [colors] で変えられる。

import (
	"regexp"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// ColorsConfig は一覧の行の背景色 ([colors])。空なら組み込みの色 (Catppuccin Mocha / 白背景は Latte を基にした色)
type ColorsConfig struct {
	CursorBg             string // カーソルのある行
	CursorInactiveBg     string // 反対側 (フォーカスの無い) の一覧のカーソルの行
	MarkBg               string // マーク (選択) した行
	MarkCursorBg         string // マークした行にカーソルがあるとき
	MarkCursorInactiveBg string // マークした行に反対側の一覧のカーソルがあるとき
	VisualBg             string // ビジュアル選択の範囲
}

var (
	defCursorBg             = lipgloss.AdaptiveColor{Dark: "#3a4a6e", Light: "#c6d5f5"}
	defCursorInactiveBg     = cp(func(p palette) string { return p.Surface0 })
	defMarkBg               = lipgloss.AdaptiveColor{Dark: "#463d26", Light: "#f6e6b8"}
	defMarkCursorBg         = lipgloss.AdaptiveColor{Dark: "#7a6532", Light: "#dcb65a"}
	defMarkCursorInactiveBg = lipgloss.AdaptiveColor{Dark: "#5e5232", Light: "#ead18a"}
	defVisualBg             = lipgloss.AdaptiveColor{Dark: "#4a3d63", Light: "#e3d4f7"}
)

var reHexColor = regexp.MustCompile(`^#([0-9a-fA-F]{3}|[0-9a-fA-F]{6})$`)

// paletteColor は Catppuccin の色の名前 (surface1・yellow など。大文字小文字・_ は問わない) を AdaptiveColor にする
func paletteColor(name string) (lipgloss.AdaptiveColor, bool) {
	n := strings.ToLower(strings.ReplaceAll(strings.ReplaceAll(name, "_", ""), "-", ""))
	pick := map[string]func(palette) string{
		"rosewater": func(p palette) string { return p.Rosewater }, "flamingo": func(p palette) string { return p.Flamingo },
		"pink": func(p palette) string { return p.Pink }, "mauve": func(p palette) string { return p.Mauve },
		"red": func(p palette) string { return p.Red }, "maroon": func(p palette) string { return p.Maroon },
		"peach": func(p palette) string { return p.Peach }, "yellow": func(p palette) string { return p.Yellow },
		"green": func(p palette) string { return p.Green }, "teal": func(p palette) string { return p.Teal },
		"sky": func(p palette) string { return p.Sky }, "sapphire": func(p palette) string { return p.Sapphire },
		"blue": func(p palette) string { return p.Blue }, "lavender": func(p palette) string { return p.Lavender },
		"text": func(p palette) string { return p.Text }, "subtext1": func(p palette) string { return p.Subtext1 },
		"subtext0": func(p palette) string { return p.Subtext0 }, "overlay2": func(p palette) string { return p.Overlay2 },
		"overlay1": func(p palette) string { return p.Overlay1 }, "overlay0": func(p palette) string { return p.Overlay0 },
		"surface2": func(p palette) string { return p.Surface2 }, "surface1": func(p palette) string { return p.Surface1 },
		"surface0": func(p palette) string { return p.Surface0 }, "base": func(p palette) string { return p.Base },
		"mantle": func(p palette) string { return p.Mantle }, "crust": func(p palette) string { return p.Crust },
	}[n]
	if pick == nil {
		return lipgloss.AdaptiveColor{}, false
	}
	return cp(pick), true
}

// parseRowColor は設定の色を読む。"#RRGGBB" (#RGB) は暗い背景・白背景のどちらでもその色、
// Catppuccin の色の名前はテーマに合わせた色。"暗い背景の色/白背景の色" と 2 つ書くこともできる。読めなければ def
func parseRowColor(s string, def lipgloss.AdaptiveColor) lipgloss.AdaptiveColor {
	s = strings.TrimSpace(s)
	if s == "" {
		return def
	}
	one := func(v string) (lipgloss.AdaptiveColor, bool) {
		v = strings.TrimSpace(v)
		if reHexColor.MatchString(v) {
			return lipgloss.AdaptiveColor{Dark: v, Light: v}, true
		}
		return paletteColor(v)
	}
	if d, l, ok := strings.Cut(s, "/"); ok {
		dc, ok1 := one(d)
		lc, ok2 := one(l)
		if ok1 && ok2 {
			return lipgloss.AdaptiveColor{Dark: dc.Dark, Light: lc.Light}
		}
		return def
	}
	if c, ok := one(s); ok {
		return c
	}
	return def
}

// validRowColor は設定の値が色として読めるか (空は組み込みの色なので可)
func validRowColor(s string) bool {
	sentinel := lipgloss.AdaptiveColor{Dark: "x"}
	return strings.TrimSpace(s) == "" || parseRowColor(s, sentinel) != sentinel
}

// rowBg は一覧の行の背景色を、カーソル (selected・active) とマーク (marked)・ビジュアル選択 (inVisual) から決める。
// 背景を付けない行は ok=false
func (m *model) rowBg(selected, active, marked, inVisual bool) (lipgloss.TerminalColor, bool) {
	var c ColorsConfig
	if m != nil && m.appCfg != nil {
		c = m.appCfg.Colors
	}
	showInactive := m == nil || m.appCfg == nil || m.appCfg.General.ShowInactiveCsr
	switch {
	case selected && active && marked:
		return parseRowColor(c.MarkCursorBg, defMarkCursorBg), true
	case selected && active:
		return parseRowColor(c.CursorBg, defCursorBg), true
	case selected && marked && showInactive:
		return parseRowColor(c.MarkCursorInactiveBg, defMarkCursorInactiveBg), true
	case selected && !marked && showInactive:
		return parseRowColor(c.CursorInactiveBg, defCursorInactiveBg), true
	case inVisual:
		return parseRowColor(c.VisualBg, defVisualBg), true
	case marked:
		return parseRowColor(c.MarkBg, defMarkBg), true
	}
	return nil, false
}

// withRowBg は色の付いた 1 行の全体に背景色を付けて幅 w にする。行の中の色の区切り (SGR の 0) で背景が消えないよう、
// 区切りのたびに背景を付け直す (付け直さないと、名前のあとの空白・サイズ・日時に背景が付かない)
func withRowBg(s string, w int, bg lipgloss.TerminalColor, bold bool) string {
	st := lipgloss.NewStyle().Background(bg).Bold(bold)
	probe := st.Render("x")
	seq, _, ok := strings.Cut(probe, "x")
	if !ok || seq == "" {
		return fitBg(s, w, bg) // 色を出さない端末
	}
	s = strings.ReplaceAll(s, "\x1b[0m", "\x1b[0m"+seq)
	s = strings.ReplaceAll(s, "\x1b[m", "\x1b[m"+seq)
	if t, ok := strings.CutSuffix(s, "\x1b[0m"+seq); ok {
		s = t + "\x1b[0m" // 末尾の付け直しは要らない (書き出す量を減らす)
	} else {
		s += "\x1b[0m"
	}
	return fitBg(seq+s, w, bg)
}

// problems は読めない色の設定を警告の文にする (読めない色は組み込みの色を使う)
func (c ColorsConfig) problems() []string {
	var out []string
	for _, kv := range []struct{ key, val string }{
		{"cursor_bg", c.CursorBg}, {"cursor_inactive_bg", c.CursorInactiveBg}, {"mark_bg", c.MarkBg},
		{"mark_cursor_bg", c.MarkCursorBg}, {"mark_cursor_inactive_bg", c.MarkCursorInactiveBg}, {"visual_bg", c.VisualBg},
	} {
		if !validRowColor(kv.val) {
			out = append(out, "[colors] "+kv.key+" = \""+kv.val+"\" は色として読めない (#RRGGBB・Catppuccin の色の名前・\"暗い背景の色/白背景の色\")。組み込みの色を使う")
		}
	}
	return out
}

const rowColorDesc = `一覧の行の背景色。"#RRGGBB"、Catppuccin の色の名前 (surface1・yellow など。テーマに合わせて暗い背景・白背景で変わる)、"暗い背景の色/白背景の色" のどれか。空なら組み込みの色。`
