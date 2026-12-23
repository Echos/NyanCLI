package main

// 一覧の行頭の札 (栞・git の状態) の幅を、一覧の中でそろえる。
// 札の長さが行ごとに違うと、後ろのアイコンと名前の始まりがずれるため、
// 一覧の中で最も長い札に合わせて右に空白を詰める。札の無い行も同じ位置から名前が始まる。
// 見えている行だけで数える (調べるのが重いため)。

import (
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// tagCols は一覧の札の列の幅 (表示幅。後ろの空白 1 つは含まない)。0 ならその列は無い
type tagCols struct {
	bm, git int
}

func (m *model) itemBookmarkTag(it item) string {
	if it.kind == itUp {
		return ""
	}
	if _, ok := m.lookupBookmark(it); ok {
		return "[栞]"
	}
	return ""
}

func itemGitTag(p *PaneState, it item) (tag, code string) {
	if it.kind == itUp || p.Kind != ProvLocal || len(p.GitFiles) == 0 {
		return "", ""
	}
	if st := lookupGitStatus(p.GitFiles, it.path); st != "" {
		return "[" + strings.TrimSpace(st) + "]", st
	}
	return "", ""
}

// paneTagCols は一覧の札の列の幅を数える。from..to は見えている行
func (m *model) paneTagCols(p *PaneState, from, to, w int) tagCols {
	var c tagCols
	for i := from; i < to && i < len(p.Rows); i++ {
		r := p.Rows[i]
		if r.header {
			continue
		}
		c.bm = max(c.bm, ansi.StringWidth(m.itemBookmarkTag(r.it)))
		tag, _ := itemGitTag(p, r.it)
		c.git = max(c.git, ansi.StringWidth(tag))
	}
	return c
}

// padTag は札を幅 w にそろえ、後ろに空白を 1 つ付ける。w を超える札は … で省く。
// w が 0 (一覧にその札が無い・列の幅を数えていない) なら札の幅のまま
func padTag(tag string, w int) string {
	tw := ansi.StringWidth(tag)
	switch {
	case w <= 0 && tag == "":
		return ""
	case w <= 0:
		return tag + " "
	case tw > w:
		// 閉じ括弧を残して省く: [W12345678…]
		inner := strings.TrimSuffix(tag, "]")
		tag = ansi.Truncate(inner, w-1, g.Ell) + "]"
		tw = ansi.StringWidth(tag)
	}
	return tag + strings.Repeat(" ", max(0, w-tw)+1)
}
