package main

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// 設定の画面は画面の幅の 9 割まで広げ、値と項目名を別の列に、説明は詳細の欄に折り返して出す
func TestOptionDlgSize(t *testing.T) {
	m, _ := testModel(t)
	m.executeCommandString("OptionDlg", false)
	if m.ov.kind != ovOptionDlg {
		t.Fatal("設定の画面が開かない")
	}
	for _, sz := range [][2]int{{300, 80}, {200, 50}, {120, 30}, {80, 24}, {60, 20}} {
		m.w, m.h = sz[0], sz[1]
		lines := viewSize(t, m)
		plain := ansi.Strip(strings.Join(lines, "\n"))
		boxW := overlayBoxW(m.w, ovOptionDlg)
		if sz[0] == 300 && boxW != 220 {
			t.Errorf("300 桁で外枠 %d", boxW)
		}
		// 選んでいる行に、キーと値が並ぶ
		sel := optionSchemas[m.ov.items[m.ov.sel].Payload.(int)]
		found := false
		for _, l := range strings.Split(plain, "\n") {
			if strings.Contains(l, sel.Key) && strings.Contains(l, sel.formatValue(m.ov.opt.draft)) {
				found = true
			}
		}
		if !found {
			t.Errorf("%dx%d: %s の行に値が無い", sz[0], sz[1], sel.Key)
		}
		// 詳細の欄に選んでいる項目の ID が出る
		sp := optionSchemas[m.ov.items[m.ov.sel].Payload.(int)]
		if !strings.Contains(plain, sp.ID()) {
			t.Errorf("%dx%d: 詳細に %s が無い", sz[0], sz[1], sp.ID())
		}
		if sz[0] >= 120 && !strings.Contains(plain, sp.Label) {
			t.Errorf("%dx%d: 項目名 %s が無い", sz[0], sz[1], sp.Label)
		}
	}
	// 広い画面では、説明の全体が (折り返して) 見える
	m.w, m.h = 300, 80
	for i, it := range m.ov.items {
		if idx, ok := it.Payload.(int); ok && optionSchemas[idx].Key == "max_tasks" {
			m.ov.sel = i
		}
	}
	plain := ansi.Strip(strings.Join(viewSize(t, m), "\n"))
	desc := optionSchemas[m.ov.items[m.ov.sel].Payload.(int)].Desc
	if !strings.Contains(strings.ReplaceAll(plain, "\n", ""), strings.ReplaceAll(desc, " ", "")[:6]) {
		t.Errorf("説明が見えない: %s", desc)
	}
}

func TestOptionColWidths(t *testing.T) {
	for _, w := range []int{50, 69, 70, 90, 140, 216} {
		k, v, tg, n := optionColWidths(w)
		used := 2 + k + 1 + v + 1 + tg
		if n > 0 {
			used += 1 + n
		}
		if used > max(w, 2+k+1+8+1+tg) {
			t.Errorf("w=%d: 列の合計 %d がはみ出す (%d %d %d %d)", w, used, k, v, tg, n)
		}
		if w >= 70 && n == 0 {
			t.Errorf("w=%d: 項目名の列が無い", w)
		}
	}
}

// 設定の画面の高さは、項目の数によらず画面の 9 割にそろう
func TestOptionDlgHeight(t *testing.T) {
	m, _ := testModel(t)
	m.executeCommandString("OptionDlg", false)
	m.w, m.h = 200, 60
	boxH := func() int {
		n := 0
		for _, l := range strings.Split(ansi.Strip(m.View()), "\n") {
			if strings.Contains(l, "│") || strings.Contains(l, "╭") || strings.Contains(l, "╰") {
				n++
			}
		}
		return n
	}
	h1 := boxH()
	m.ov.opt.catIdx = len(optionCategories) - 1 // キー割り当て (項目が多い)
	m.refreshOptionDlgItems()
	h2 := boxH()
	for _, w := range []int{200, 120, 80} {
		m.w = w
		if v := ansi.Strip(m.View()); !strings.Contains(v, "[既定/共通]") {
			t.Errorf("%d 桁: 出所の印が切れる", w)
		}
	}
	m.w = 200
	bh := m.bodyH()
	if h1 != h2 || h1 < bh*8/10 || h1 > bh {
		t.Errorf("枠の高さ %d / %d (本体 %d)", h1, h2, bh)
	}
}
