package main

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestPadTag(t *testing.T) {
	for _, c := range []struct {
		tag  string
		w    int
		want string
	}{
		{"", 0, ""},
		{"", 7, "        "},
		{"[W5]", 0, "[W5] "},
		{"[W5]", 7, "[W5]    "},
		{"[W5f32]", 7, "[W5f32] "},
		{"[栞]", 4, "[栞] "},
		{"[W123456789abc]", 8, "[W1234…] "},
	} {
		if got := padTag(c.tag, c.w); got != c.want {
			t.Errorf("padTag(%q, %d) = %q, want %q", c.tag, c.w, got, c.want)
		}
		if c.w > 0 && ansi.StringWidth(padTag(c.tag, c.w)) != c.w+1 {
			t.Errorf("padTag(%q, %d) の幅 = %d", c.tag, c.w, ansi.StringWidth(padTag(c.tag, c.w)))
		}
	}
}

// tagPane は全角・半角カナの名前を含む行を並べたこの PC の一覧
func tagPane(t *testing.T, kind ProviderKind) (*model, *PaneState) {
	t.Helper()
	m := setupLocalModel(t, t.TempDir(), nil)
	p := m.activePane()
	p.Kind = kind
	p.Rows = nil
	p.Rows = append(p.Rows, row{it: item{kind: itUp, name: ".."}})
	for _, name := range []string{"old", "次期計画.md", "ｼﾞｮﾌﾞ一覧.txt", "AB_審査.xlsx", "メモ.txt"} {
		it := item{kind: itFile, machine: "local", path: "C:/w/" + name, name: name, size: 10, hasStat: true}
		if name == "old" {
			it.kind = itDir
		}
		p.Rows = append(p.Rows, row{it: it})
	}
	return m, p
}

// nameCol は行の中で名前が始まる表示幅の位置
func nameCol(t *testing.T, line, name string) int {
	t.Helper()
	plain := ansi.Strip(line)
	name = fixHalfKana(name) // 一覧では半角カナの濁点を全角に直して出す (kana_width.go)
	i := strings.Index(plain, name)
	if i < 0 {
		t.Fatalf("行に %q が無い: %q", name, plain)
	}
	return ansi.StringWidth(fixHalfKana(plain[:i]))
}

func TestNoTagsNoPadding(t *testing.T) {
	m, p := tagPane(t, ProvLocal)
	m.renderPaneList(p, 80, 10, true)
	if p.tagCols != (tagCols{}) {
		t.Fatalf("札が無いのに列を作った: %+v", p.tagCols)
	}
}

func TestGitTagsAligned(t *testing.T) {
	for _, icons := range []bool{true, false} {
		showIcons = icons
		m, p := tagPane(t, ProvLocal)
		p.GitFiles = map[string]string{"C:/w/メモ.txt": "M ", "C:/w/AB_審査.xlsx": "??"}
		lines := m.renderPaneList(p, 80, 10, true)
		if p.tagCols.git != len("[??]") {
			t.Fatalf("git の列の幅 = %d", p.tagCols.git)
		}
		a := nameCol(t, lines[4], "AB_審査.xlsx")
		for i := 1; i < len(p.Rows); i++ {
			if c := nameCol(t, lines[i], p.Rows[i].it.name); c != a {
				t.Errorf("icons=%v: %s の名前の位置 %d、[??] の行は %d", icons, p.Rows[i].it.name, c, a)
			}
			if w := ansi.StringWidth(fixHalfKana(ansi.Strip(lines[i]))); w != 80 {
				t.Errorf("icons=%v: %s の行の幅 %d", icons, p.Rows[i].it.name, w)
			}
		}
	}
	showIcons = true
}
