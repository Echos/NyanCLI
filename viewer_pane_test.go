package main

import (
	"bytes"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// 画像のビューアは、画像を選んだ側の一覧のペインの中だけに出す。もう片方の一覧と右の列は見えたまま。
// 縦横比を保ち、縦か横がペインいっぱいになるまで拡大する (小さい画像も)。プレビュー欄は縮めるだけ
func TestImageViewerStaysInSelectedPane(t *testing.T) {
	root := t.TempDir()
	pics := filepath.Join(root, "pics")
	other := filepath.Join(root, "other")
	for _, d := range []string{pics, other} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(name string, w, h int) string {
		var buf bytes.Buffer
		_ = png.Encode(&buf, testImage(w, h))
		p := filepath.Join(pics, name)
		if err := os.WriteFile(p, buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	small := write("small_120x80.png", 120, 80) // セルにして 15×5 ほど。ペインよりずっと小さい
	write("tall_100x400.png", 100, 400)
	os.WriteFile(filepath.Join(other, "反対側のファイル.txt"), []byte("x"), 0o644)

	type layoutCase struct {
		name   string
		w, h   int
		setup  func(m *model)
		active int
	}
	cases := []layoutCase{
		{"3列・左", 200, 40, nil, 0},
		{"3列・右", 200, 40, nil, 1},
		{"下段の配置・左", 120, 40, nil, 0},
		{"下段の配置・右", 120, 40, nil, 1},
		{"上下2分割・右", 70, 40, func(m *model) { m.appCfg.Layout.NarrowSplitCol = 100 }, 1},
		{"1画面+大プレビュー", 160, 40, func(m *model) { m.layout = LayoutWidePreview }, 0},
		{"一覧だけ・右", 120, 40, func(m *model) { m.layout = LayoutFileListOnly }, 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m := newModel(Config{Root: root, Images: true})
			m.w, m.h = c.w, c.h
			m.kit = newKittyState(nil, 4401, 8, 16, true)
			if c.setup != nil {
				c.setup(m)
			}
			tab := m.activeTab()
			tab.Active = c.active
			ap := m.activePane()
			op := &tab.Panes[1-c.active]
			openPaneDirSync(m, op, ProvLocal, other, "")
			m.rebuildPaneRows(op, m.listHeight())
			openPaneDirSync(m, ap, ProvLocal, pics, "local:"+normLocal(small))
			m.rebuildPaneRows(ap, m.listHeight())
			clear(m.loading) // openPaneDirSync は読み込みの Cmd を捨てるので、始めたことにだけなっている読み込みを消す
			if cur := m.current(); cur == nil || cur.name != "small_120x80.png" {
				t.Fatalf("カーソルが画像に無い: %+v", cur)
			}
			pumpCmds(m, m.executeCommandString("ImageViewer", false), 30)
			pumpCmds(m, m.ensurePreview(), 30)
			if m.mode != ModeImageViewer || m.iv.ThumbMode {
				t.Fatalf("1 枚の表示にならない: mode=%v thumb=%v", m.mode, m.iv.ThumbMode)
			}
			pw, ph := m.imageViewerRect()
			v := m.View()
			lines := strings.Split(v, "\n")
			for i, l := range lines {
				if w := cellWidth(l); w != m.w {
					t.Errorf("行 %d の幅 %d (画面 %d)", i, w, m.w)
				}
			}
			// もう片方の一覧は見えたまま
			if m.layout != LayoutWidePreview && !strings.Contains(ansi.Strip(v), "反対側のファイル.txt") {
				t.Fatalf("もう片方の一覧が隠れた:\n%s", ansi.Strip(v))
			}
			// 画像はペインの中: 置く命令の位置 (左端) がペインの左端、大きさがペイン以内
			pl, ok := m.imagePlan(m.previewSize())
			if !ok || pl.view == nil {
				it := m.iv.current()
				pv := m.previews[it.key()]
				t.Fatalf("ビューアの画像の計画が無い: it=%s pv=%+v loading=%v wait=%q mode=%v", it.key(), pv, m.loading, m.pvWaitKey, m.mode)
			}
			if pl.c > pw-1 || pl.r > ph-1 {
				t.Fatalf("画像 %dx%d セルがペイン %dx%d を超える", pl.c, pl.r, pw, ph)
			}
			wantX := 0 // 左の一覧・上下 2 分割・1 画面+大プレビューはペインの左端が画面の左端
			if c.active == 1 && (m.isSplitHorizontal() || m.sideColumn()) && m.layout != LayoutWidePreview {
				lw, _ := splitListWidths(m.listsWidth(), tab.Ratio) // 右の一覧は、左の一覧と区切りの 1 桁の右
				wantX = lw + 1
			}
			// 縦横比を保ってペインいっぱい (縦か横のどちらかが枠に一致)
			vpW, vpH := (pw-1)*8, (ph-1)*16 // 見出しの 1 行と、右端の 1 桁を除く
			if pl.tw != vpW && pl.th != vpH {
				t.Fatalf("ペインいっぱいに広げていない: %dx%d 枠 %dx%d", pl.tw, pl.th, vpW, vpH)
			}
			if r := float64(pl.tw) / float64(pl.th); math.Abs(r-1.5) > 0.02 {
				t.Fatalf("縦横比が変わった: %dx%d (%.3f)", pl.tw, pl.th, r)
			}
			if pl.tw <= 120 {
				t.Fatalf("小さい画像を拡大していない: %d", pl.tw)
			}
			// 画像のデータが出来たあとのフレームで、置く命令がペインの左端にある
			m.kit.put(pl.key, &imgEnc{seq: "x"})
			v = m.View()
			found := false
			for _, l := range strings.Split(v, "\n") {
				i := strings.Index(l, placePrefix(4401))
				if i < 0 {
					continue
				}
				found = true
				if x := cellWidth(l[:i]); x != wantX {
					t.Fatalf("画像の左端 %d 桁目 (ペインの左端 %d 桁目)", x, wantX)
				}
				if w := cellWidth(l); w != m.w {
					t.Fatalf("画像の行の幅 %d", w)
				}
			}
			if !found {
				t.Fatal("画像を置いていない")
			}
			if strings.Count(v, placePrefix(4401)) != 1 {
				t.Fatal("プレビュー欄にも同じ画像を置いた")
			}

			// サムネイル一覧も同じペインの中
			pumpCmds(m, m.handleKey(keyRune('t')), 30)
			if !m.iv.ThumbMode {
				t.Fatal("サムネイル一覧にならない")
			}
			v = m.View()
			for i, l := range strings.Split(v, "\n") {
				if w := cellWidth(l); w != m.w {
					t.Errorf("サムネイル: 行 %d の幅 %d", i, w)
				}
			}
			if m.layout != LayoutWidePreview && !strings.Contains(ansi.Strip(v), "反対側のファイル.txt") {
				t.Fatal("サムネイル一覧でもう片方の一覧が隠れた")
			}
		})
	}
}

// プレビュー欄の画像は、小さい画像を拡大しない
func TestPreviewImageDoesNotUpscale(t *testing.T) {
	src := imgSrc{path: "x.png", w: 120, h: 80, stamp: "1"}
	pl, ok := planImage(src, 40, 20, 8, 16)
	if !ok || pl.tw != 120 || pl.th != 80 {
		t.Fatalf("プレビューで小さい画像の大きさが変わった: %dx%d", pl.tw, pl.th)
	}
	// ビューアは広げる
	vp, ok := planImageView(src, 40, 20, 8, 16, imageViewTransform{})
	if !ok || vp.tw != 320 || vp.th != 213 && vp.th != 214 {
		t.Fatalf("ビューアで広げていない: %dx%d", vp.tw, vp.th)
	}
}
