package main

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// viewSize は View の行数と各行の幅を確かめる
func viewSize(t *testing.T, m *model) []string {
	t.Helper()
	lines := strings.Split(m.View(), "\n")
	if len(lines) != m.h {
		t.Fatalf("%dx%d: 行数 %d", m.w, m.h, len(lines))
	}
	for i, l := range lines {
		if w := ansi.StringWidth(l); w != m.w {
			t.Fatalf("%dx%d: %d 行目の幅 %d", m.w, m.h, i, w)
		}
	}
	return lines
}

func TestSideColumnLayout(t *testing.T) {
	m, _ := testModel(t)
	m.w, m.h = 200, 40
	if !m.sideColumn() {
		t.Fatal("広い端末で 3 列にならない")
	}
	if m.bottomBarH() != 0 || m.listHeight() != m.bodyH() {
		t.Errorf("3 列なのに下段がある: bb=%d listH=%d bodyH=%d", m.bottomBarH(), m.listHeight(), m.bodyH())
	}
	sw := m.sideWidth()
	// 既定の比 1.5:1.5:1 (column_ratio): 右の列 = (200-2)/4 ≒ 50
	if sw != 50 || m.listsWidth() != 200-50-1 {
		t.Errorf("幅: side=%d lists=%d", sw, m.listsWidth())
	}
	pw, ph := m.previewSize()
	pvH, logH := m.sideSplit(m.bodyH())
	if pw != sw || ph != pvH || pvH+1+logH != m.bodyH() {
		t.Errorf("プレビューの大きさ %dx%d, 分け方 %d+1+%d (body %d)", pw, ph, pvH, logH, m.bodyH())
	}
	lines := viewSize(t, m)
	body := lines[3 : 3+m.bodyH()]
	// 右の列: 上にプレビュー、区切りのあとに「項目情報 & 操作ログ」
	sepCol := m.listsWidth()
	logHead := -1
	for i, l := range body {
		plain := ansi.Strip(l)
		if ansi.StringWidth(ansi.Truncate(plain, sepCol, "")) != sepCol {
			t.Fatalf("%d 行目: 一覧の幅がそろわない", i)
		}
		right := ansi.TruncateLeft(plain, sepCol+1, "")
		if strings.Contains(right, "項目情報 & 操作ログ") {
			logHead = i
		}
	}
	if logHead != pvH+1 {
		t.Errorf("ログの見出しの位置 %d, want %d", logHead, pvH+1)
	}

	// 上下の並びを入れ替える
	m.appCfg.Layout.SideOrder = "log_top"
	body = viewSize(t, m)[3 : 3+m.bodyH()]
	if !strings.Contains(ansi.Strip(body[0]), "項目情報 & 操作ログ") {
		t.Errorf("log_top なのに先頭がログでない: %q", ansi.Strip(body[0]))
	}
	m.appCfg.Layout.SideOrder = "preview_top"

	// ログを出さないときは、右の列をすべてプレビューに
	m.appCfg.Layout.ShowLog = false
	if _, ph := m.previewSize(); ph != m.bodyH() {
		t.Errorf("ログなしのプレビューの高さ %d", ph)
	}
	viewSize(t, m)
	m.appCfg.Layout.ShowLog = true

	// プレビューもログも出さないなら、2 列だけ
	m.appCfg.Layout.ShowLog, m.appCfg.Layout.ShowPreview = false, false
	if m.sideColumn() {
		t.Error("出すものが無いのに 3 列")
	}
	m.appCfg.Layout.ShowLog, m.appCfg.Layout.ShowPreview = true, true
}

func TestSideColumnFallback(t *testing.T) {
	m, _ := testModel(t)
	// 狭い端末: 今までの下段の配置
	m.w, m.h = 140, 40
	if m.sideColumn() || m.bottomBarH() == 0 {
		t.Fatalf("狭いのに 3 列: side=%v bb=%d", m.sideColumn(), m.bottomBarH())
	}
	viewSize(t, m)
	// 設定で下段を選ぶ
	m.w = 200
	m.appCfg.Layout.PanelPos = "bottom"
	if m.sideColumn() || m.bottomBarH() == 0 {
		t.Fatal("bottom を選んだのに 3 列")
	}
	viewSize(t, m)
	m.appCfg.Layout.PanelPos = "right"
	// 3 列にする最小の幅を上げる
	m.appCfg.Layout.SideMinCol = 250
	if m.sideColumn() {
		t.Error("side_min_col より狭いのに 3 列")
	}
	m.appCfg.Layout.SideMinCol = 150
	// 境目の幅でも 3 列 (既定の比 1.5:1.5:1 で右の列は (150-2)/4 = 37。一覧は 2 列ともサイズ・日時まで出せる 54 桁以上)
	m.w = 150
	if !m.sideColumn() || m.sideWidth() != 37 || m.listsWidth() != 112 {
		t.Errorf("150 桁: side=%v sw=%d lists=%d", m.sideColumn(), m.sideWidth(), m.listsWidth())
	}
	// ほかの配置は変えない
	for _, lm := range []LayoutMode{LayoutWidePreview, LayoutFileListOnly} {
		m.layout = lm
		if m.sideColumn() {
			t.Errorf("%v で 3 列", lm)
		}
		viewSize(t, m)
	}
	m.layout = LayoutStandard
	// 境目の幅と、いろいろな比率でも各行の幅がそろう
	for _, w := range []int{140, 150, 151, 170, 180, 260} {
		for _, r := range []int{25, 50, 75} {
			m.w = w
			m.activeTab().Ratio = r
			viewSize(t, m)
		}
	}
}

func TestSideColumnDefaults(t *testing.T) {
	c := defaultAppConfig().Layout
	if c.PanelPos != "right" || c.SideWidth != 36 || c.SidePreviewPct != 65 || c.SideOrder != "preview_top" || c.SideMinCol != 150 {
		t.Errorf("既定: %+v", c)
	}
}

// 3 列の配置で、画像が右の列のプレビューの中に収まる
func TestSideColumnImage(t *testing.T) {
	m := imageModel(t, "big.png")
	m.w, m.h = 200, 40
	drive(m, tea.WindowSizeMsg{Width: 200, Height: 40})
	if !m.sideColumn() {
		t.Fatal("3 列にならない")
	}
	v := m.View()
	if !m.frameImg {
		t.Fatalf("画像を出していない\n%s", ansi.Strip(v))
	}
	pw, ph := m.previewSize()
	pvH, _ := m.sideSplit(m.bodyH())
	if pw != m.sideWidth() || ph != pvH {
		t.Errorf("プレビューの大きさ %dx%d", pw, ph)
	}
	pl, _ := m.imagePlan(pw, ph)
	if pl.c > pw-1 || pl.c <= 0 {
		t.Errorf("画像の幅 %d / 欄 %d", pl.c, pw)
	}
	lines := strings.Split(v, "\n")
	for i, l := range lines {
		if w := cellWidth(l); w != m.w {
			t.Errorf("%d 行目の幅 %d", i, w)
		}
	}
	// 画像を置く行は、一覧の 2 列と区切りのあとから始まる
	for i, l := range lines {
		if strings.Contains(l, placePrefix(4401)) {
			pre := l[:strings.Index(l, "\x1b_G")]
			if w := cellWidth(pre); w < m.listsWidth()+1 {
				t.Errorf("%d 行目: 画像が一覧の上にかかる (列 %d)", i, w)
			}
		}
	}
}
