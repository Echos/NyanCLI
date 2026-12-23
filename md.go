package main

// Markdown のプレビューを glamour (charmbracelet/glamour、MIT) でレンダリングする。
// 配色は Catppuccin (黒背景は Mocha、白背景は Latte) で、すべて true color。コードブロックは chroma の catppuccin テーマ

import (
	"strings"

	"github.com/charmbracelet/glamour"
	gansi "github.com/charmbracelet/glamour/ansi"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

func sptr(s string) *string { return &s }
func bptr(b bool) *bool     { return &b }
func uptr(u uint) *uint     { return &u }

// mdStyle は glamour のスタイル (余白は付けず、プレビューの幅いっぱいに使う)
func mdStyle(dark bool) gansi.StyleConfig {
	p, theme := mocha, "catppuccin-mocha"
	if !dark {
		p, theme = latte, "catppuccin-latte"
	}
	fg := func(c string) gansi.StylePrimitive { return gansi.StylePrimitive{Color: sptr(c)} }
	heading := func(prefix, c string) gansi.StyleBlock {
		return gansi.StyleBlock{StylePrimitive: gansi.StylePrimitive{Prefix: prefix, Color: sptr(c), Bold: bptr(true)}}
	}
	return gansi.StyleConfig{
		Document:   gansi.StyleBlock{StylePrimitive: gansi.StylePrimitive{Color: sptr(p.Text)}, Margin: uptr(0)},
		BlockQuote: gansi.StyleBlock{StylePrimitive: fg(p.Subtext0), Indent: uptr(1), IndentToken: sptr("│ ")},
		Paragraph:  gansi.StyleBlock{},
		List:       gansi.StyleList{LevelIndent: 2},
		Heading:    gansi.StyleBlock{StylePrimitive: gansi.StylePrimitive{BlockSuffix: "\n", Color: sptr(p.Blue), Bold: bptr(true)}},
		H1: gansi.StyleBlock{StylePrimitive: gansi.StylePrimitive{
			Prefix: " ", Suffix: " ", Color: sptr(p.Base), BackgroundColor: sptr(p.Mauve), Bold: bptr(true)}},
		H2:             heading("## ", p.Blue),
		H3:             heading("### ", p.Sapphire),
		H4:             heading("#### ", p.Teal),
		H5:             heading("##### ", p.Green),
		H6:             heading("###### ", p.Overlay2),
		Text:           gansi.StylePrimitive{},
		Strikethrough:  gansi.StylePrimitive{CrossedOut: bptr(true)},
		Emph:           gansi.StylePrimitive{Italic: bptr(true), Color: sptr(p.Pink)},
		Strong:         gansi.StylePrimitive{Bold: bptr(true), Color: sptr(p.Peach)},
		HorizontalRule: gansi.StylePrimitive{Color: sptr(p.Overlay0), Format: "\n────────\n"},
		Item:           gansi.StylePrimitive{BlockPrefix: "• "},
		Enumeration:    gansi.StylePrimitive{BlockPrefix: ". "},
		Task:           gansi.StyleTask{Ticked: "[✓] ", Unticked: "[ ] "},
		Link:           gansi.StylePrimitive{Color: sptr(p.Blue), Underline: bptr(true)},
		LinkText:       gansi.StylePrimitive{Color: sptr(p.Lavender), Bold: bptr(true)},
		Image:          gansi.StylePrimitive{Color: sptr(p.Mauve), Underline: bptr(true)},
		ImageText:      gansi.StylePrimitive{Color: sptr(p.Overlay2), Format: "画像: {{.text}} →"},
		Code: gansi.StyleBlock{StylePrimitive: gansi.StylePrimitive{
			Prefix: " ", Suffix: " ", Color: sptr(p.Peach), BackgroundColor: sptr(p.Surface0)}},
		CodeBlock: gansi.StyleCodeBlock{
			StyleBlock: gansi.StyleBlock{StylePrimitive: fg(p.Text), Margin: uptr(1)},
			Theme:      theme,
		},
		Table:                 gansi.StyleTable{StyleBlock: gansi.StyleBlock{StylePrimitive: fg(p.Text)}},
		DefinitionDescription: gansi.StylePrimitive{BlockPrefix: "\n› "},
	}
}

// renderMarkdown は Markdown を幅 w でレンダリングして行に分ける。glamour は空白の無い長い行 (日本語) を
// 折り返さないことがあるので、幅を超える行は色を保ったまま折り返し直す
func renderMarkdown(src string, w int, dark bool) ([]string, error) {
	profile := lipgloss.ColorProfile()
	opts := []glamour.TermRendererOption{
		glamour.WithStyles(mdStyle(dark)),
		glamour.WithWordWrap(max(w, 10)),
		glamour.WithColorProfile(profile),
	}
	if profile == termenv.TrueColor {
		// コードブロックの色も true color で出す (既定の 256 色は端末の配色で置き換わることがある)
		opts = append(opts, glamour.WithChromaFormatter("terminal16m"))
	}
	r, err := glamour.NewTermRenderer(opts...)
	if err != nil {
		return nil, err
	}
	out, err := r.Render(src)
	if err != nil {
		return nil, err
	}
	var lines []string
	for _, l := range strings.Split(strings.Trim(out, "\n"), "\n") {
		l = strings.TrimRight(l, " ")
		if ansi.StringWidth(l) > w {
			lines = append(lines, strings.Split(ansi.Wrap(l, w, ""), "\n")...)
			continue
		}
		lines = append(lines, l)
	}
	return lines, nil
}
