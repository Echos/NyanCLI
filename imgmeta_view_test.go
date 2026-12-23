package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func metaModel(t *testing.T, w, h int) *model {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "pics")
	os.MkdirAll(dir, 0o755)
	long := strings.Repeat("a very long prompt tag, ", 120) + "END-OF-PROMPT"
	body := strings.Replace(testA1111, "masterpiece", long, 1)
	os.WriteFile(filepath.Join(dir, "a_ai.png"), pngSized(t, 900, 1200, [2]string{"tEXt", "parameters\x00" + body}, [2]string{"tEXt", "big\x00{" + strings.Repeat("\"k\":1,", 200) + "\"z\":2}"}), 0o644)
	os.WriteFile(filepath.Join(dir, "b.jpg"), jpegWith(t, seg(0xFE, []byte("二枚目のコメント"))), 0o644)
	m := newModel(Config{Root: root, Images: true})
	m.w, m.h = w, h
	m.kit = newKittyState(nil, 4401, 8, 16, true)
	ap := m.activePane()
	openPaneDirSync(m, ap, ProvLocal, dir, "local:"+normLocal(filepath.Join(dir, "a_ai.png")))
	m.rebuildPaneRows(ap, m.listHeight())
	clear(m.loading)
	pumpCmds(m, m.ensurePreview(), 30)
	if cur := m.current(); cur == nil || cur.name != "a_ai.png" {
		t.Fatalf("カーソル: %+v", cur)
	}
	return m
}

func screen(m *model) string { return ansi.Strip(m.View()) }

func TestImageMetaPreviewLayoutToggleAndViewer(t *testing.T) {
	m := metaModel(t, 200, 50)
	p := m.previews[m.current().key()]
	if p.meta == nil || !p.meta.AI {
		t.Fatalf("メタ情報を読んでいない: %+v", p)
	}
	w, h := m.previewSize()
	pl, ok := m.imagePlan(w, h)
	if !ok {
		t.Fatal("画像の計画が無い")
	}
	// 画像の大きさは情報を読む前から決まる (読み終えても作り直さない)
	saved := p.meta
	p.meta = nil
	pl2, _ := m.imagePlan(w, h)
	p.meta = saved
	if pl2.key != pl.key {
		t.Fatalf("情報の有無で画像の大きさが変わった: %s / %s", pl.key, pl2.key)
	}
	head := len(m.previewHead(*m.current(), p, w)) + 1
	if res := m.metaReserve(m.current(), p, h-head); res < 4 || pl.r > h-head-res || pl.r < h-head-res-1 {
		t.Fatalf("配置がおかしい: 予約 %d 画像 %dx%d 欄 %dx%d", res, pl.c, pl.r, w, h)
	}
	v := screen(m)
	for _, want := range []string{"画像生成 AI", "AUTOMATIC1111", "プロンプト:", "あと"} {
		if !strings.Contains(v, want) {
			t.Fatalf("プレビュー欄に %q が無い:\n%s", want, v)
		}
	}
	if !m.frameImg {
		t.Fatal("画像を出していない")
	}
	for i, l := range strings.Split(m.View(), "\n") {
		if cw := cellWidth(l); cw != m.w {
			t.Fatalf("行 %d の幅 %d", i, cw)
		}
	}
	// スクロール: 下の端まで進めば、畳んだ印と末尾の区分が見える。行き過ぎた分は戻る
	for i := 0; i < 200; i++ {
		m.executeCommandString("PreviewDown", false)
		screen(m)
	}
	v = screen(m)
	if !strings.Contains(v, m.metaKeyHint("ImageMetaView")) || m.metaKeyHint("ImageMetaView") != "Shift+Alt+E" {
		t.Fatalf("畳んだ印 (全文のキー) が無い:\n%s", v)
	}
	if m.pv > 400 {
		t.Fatalf("スクロールが下の端を超えて進んだ: %d", m.pv)
	}

	// 切り替え: 情報だけ → 出さない → 画像と情報
	pumpCmds(m, m.executeCommandString("ToggleImageMeta", false), 20)
	v = screen(m)
	if m.frameImg || !strings.Contains(v, "画像生成 AI") {
		t.Fatalf("情報だけの表示でない (frameImg=%v):\n%s", m.frameImg, v)
	}
	pumpCmds(m, m.executeCommandString("ToggleImageMeta", false), 20)
	v = screen(m)
	if !m.frameImg || strings.Contains(v, "画像生成 AI") {
		t.Fatalf("出さない表示でない:\n%s", v)
	}
	full, _ := m.imagePlan(w, h)
	if full.r < pl.r {
		t.Fatalf("出さないときは画像が欄いっぱいのはず: %d < %d", full.r, pl.r)
	}
	pumpCmds(m, m.executeCommandString("ToggleImageMeta", false), 20)
	if m.imageMetaMode() != metaOn {
		t.Fatal("元に戻らない")
	}

	// 全文のビューア (長い値も畳まない)
	m.executeCommandString("ImageMetaView", false)
	if m.mode != ModeTextViewer {
		t.Fatalf("全文を開かない: %v", m.mode)
	}
	all := strings.Join(m.tv.Lines, "\n")
	for _, want := range []string{"END-OF-PROMPT", "1234567890", `"z": 2`} {
		if !strings.Contains(all, want) {
			t.Fatalf("全文に %q が無い", want)
		}
	}
	screen(m)
	pumpCmds(m, m.executeCommandString("Close", false), 20)
	if m.mode != ModeFiler {
		t.Fatalf("閉じてファイラーに戻らない: %v", m.mode)
	}

	// 画像のビューア: プレビュー欄は情報。全文を閉じるとビューアに戻る
	pumpCmds(m, m.executeCommandString("ImageViewer", false), 40)
	pumpCmds(m, m.ensurePreview(), 40)
	v = screen(m)
	if m.mode != ModeImageViewer || !strings.Contains(v, "画像生成 AI") {
		t.Fatalf("ビューアのプレビュー欄に情報が無い:\n%s", v)
	}
	pumpCmds(m, m.handleKey(keyRune('m')), 20)
	if m.mode != ModeTextViewer {
		t.Fatalf("M で全文を開かない: %v", m.mode)
	}
	pumpCmds(m, m.handleKey(keyRune('q')), 20)
	if m.mode != ModeImageViewer {
		t.Fatalf("閉じてビューアに戻らない: %v", m.mode)
	}
	// 次の画像に切り替えると、その画像の情報になる (スクロールは先頭)
	m.pv = 5
	pumpCmds(m, m.handleKey(keySpecial(tea.KeyRight)), 30)
	v = screen(m)
	if !strings.Contains(v, "二枚目のコメント") || m.pv != 0 {
		t.Fatalf("次の画像の情報でない (pv=%d):\n%s", m.pv, v)
	}
	pumpCmds(m, m.handleKey(keyRune('i')), 20)
	if v = screen(m); strings.Contains(v, "二枚目のコメント") {
		t.Fatal("I で情報が消えない")
	}
	pumpCmds(m, m.handleKey(keyRune('i')), 20)
	// サムネイル一覧でも、選んでいる画像の情報
	pumpCmds(m, m.handleKey(keyRune('t')), 40)
	if v = screen(m); !m.iv.ThumbMode || !strings.Contains(v, "二枚目のコメント") {
		t.Fatalf("サムネイル一覧で情報が無い:\n%s", v)
	}
}

// 低いプレビュー欄 (下段の配置) では画像だけ。リモートで写していない画像・画像でない項目は情報を出さない
func TestImageMetaSmallPanelAndNonImages(t *testing.T) {
	m := metaModel(t, 100, 24)
	p := m.previews[m.current().key()]
	w, h := m.previewSize()
	head := len(m.previewHead(*m.current(), p, w)) + 1
	if h-head >= 12 {
		t.Skipf("欄が低くない: %dx%d", w, h)
	}
	if v := screen(m); strings.Contains(v, "画像生成 AI") || !m.frameImg {
		t.Fatalf("低い欄では画像だけのはず:\n%s", v)
	}
	pumpCmds(m, m.executeCommandString("ToggleImageMeta ONLY", false), 20)
	if v := screen(m); !strings.Contains(v, "画像生成 AI") {
		t.Fatalf("情報だけにすれば低い欄でも出る:\n%s", v)
	}
	if hasImageMeta(&item{name: "a.txt"}, &preview{loaded: true, metaPath: "x"}) || hasImageMeta(&item{name: "a.png"}, &preview{loaded: true}) {
		t.Fatal("画像でない・手元に無いものに情報を出す")
	}
}
