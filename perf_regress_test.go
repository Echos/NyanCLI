package main

// 性能と「カーソル移動と決定のずれ」の試験

import (
	"bytes"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// smallDir はテキスト 60 件と Markdown 1 件のフォルダ
func smallDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "d")
	os.MkdirAll(dir, 0o755)
	for i := 0; i < 60; i++ {
		os.WriteFile(filepath.Join(dir, fmt.Sprintf("file_%02d.txt", i)), []byte(fmt.Sprintf("中身 %02d\n", i)), 0o644)
	}
	var md strings.Builder
	for i := 0; i < 200; i++ {
		fmt.Fprintf(&md, "## 見出し %d\n\n- 項目 **太字**\n\n", i)
	}
	os.WriteFile(filepath.Join(dir, "a_doc.md"), []byte(md.String()), 0o644)
	return filepath.ToSlash(dir)
}

// cursorLine は描画の結果から、操作している一覧のカーソルの行 (▶) を返す
func cursorLine(v string) string {
	for _, l := range strings.Split(ansi.Strip(v), "\n") {
		if strings.Contains(l, g.Sel) || strings.Contains(l, "▶") {
			return l
		}
	}
	return ""
}

// キーを速く押し、プレビューの結果が順不同で遅れて届いても、Enter は最後に描いた画面のカーソルの項目を開く。
// プレビューも、今の項目と違う結果を出さない
func TestRapidKeysThenEnterOpensVisibleItem(t *testing.T) {
	dir := smallDir(t)
	m := perfModel(t, dir, false)
	var pending []tea.Cmd
	var last string
	for i := 0; i < 30; i++ {
		_, c := m.Update(keyRune('j'))
		pending = append(pending, c)
		last = m.View()
	}
	cur := m.current()
	if cur == nil || !strings.Contains(cursorLine(last), cur.name) {
		t.Fatalf("画面のカーソル %q と項目 %v が違う", cursorLine(last), cur)
	}
	// 遅れた結果を逆の順に届ける (古い項目の結果が後から来る)
	var msgs []tea.Msg
	for _, c := range pending {
		msgs = append(msgs, runCmds(c)...)
	}
	for i := len(msgs) - 1; i >= 0; i-- {
		_, c := m.Update(msgs[i])
		for _, mm := range runCmds(c) {
			m.Update(mm)
		}
		v := m.View()
		if p := m.previews[cur.key()]; p != nil && p.loaded {
			if !strings.Contains(ansi.Strip(v), cur.name) {
				t.Fatalf("プレビューが今の項目 %s でない", cur.name)
			}
		}
		if !strings.Contains(cursorLine(v), cur.name) {
			t.Fatalf("遅れた結果でカーソルが動いた: %q", cursorLine(v))
		}
	}
	shown := m.current().name
	m.Update(keySpecial(tea.KeyEnter))
	if m.mode != ModeTextViewer || m.tv.Item.name != shown {
		t.Fatalf("Enter で開いたのが %q (画面のカーソルは %q)", m.tv.Item.name, shown)
	}
}

// 続けて動かしているあいだは読まず、止まった項目だけを読む。1 回だけ動かしたときは待たずに読む
func TestPreviewDebounceBurst(t *testing.T) {
	dir := smallDir(t)
	m := perfModel(t, dir, false)
	m.appCfg.Preview.DebounceMs = 80
	m.pvMoved = time.Now().Add(-time.Second) // しばらく止まっていた

	// 1 回だけ: すぐ読む (待たない)
	m.Update(keyRune('j'))
	if m.pvWaitKey != "" || len(m.loading) != 1 {
		t.Fatalf("1 回だけ動かしたのに待った: wait=%q loading=%d", m.pvWaitKey, len(m.loading))
	}
	time.Sleep(150 * time.Millisecond)
	m.pvMoved = time.Now().Add(-time.Second)

	// 20 回続けて: 読み込むのは止まった 1 件 (と 1 回目) だけ
	before := previewLoads.Load()
	var cmds []tea.Cmd
	for i := 0; i < 20; i++ {
		_, c := m.Update(keyRune('j'))
		cmds = append(cmds, c)
	}
	final := m.current().key()
	for _, c := range cmds {
		for _, msg := range runCmds(c) { // Tick も待って届ける
			_, c2 := m.Update(msg)
			for _, msg2 := range runCmds(c2) {
				m.Update(msg2)
			}
		}
	}
	if n := previewLoads.Load() - before; n > 2 {
		t.Errorf("20 回続けて動かして %d 件読んだ (止まった 1 件と最初の 1 件のはず)", n)
	}
	if p := m.previews[final]; p == nil || !p.loaded {
		t.Error("止まった項目のプレビューが無い")
	}

	// debounce_ms = 0 なら待たない
	m.appCfg.Preview.DebounceMs = 0
	m.Update(keyRune('k'))
	m.Update(keyRune('k'))
	if m.pvWaitKey != "" {
		t.Error("debounce_ms = 0 なのに待った")
	}
}

// 読み込んだプレビューは、ファイルが変わっていなければ読み直さない。変わったら読み直す
func TestPreviewFreshByStat(t *testing.T) {
	dir := smallDir(t)
	m := perfModel(t, dir, false)
	_, c := m.Update(keyRune('j'))
	pumpCmds(m, c, 20)
	cur := m.current()
	p := m.previews[cur.key()]
	if p == nil || !p.statOK {
		t.Fatalf("プレビューに大きさ・日時が無い: %+v", p)
	}
	p.at = time.Now().Add(-time.Minute)
	if c := m.ensurePreview(); len(m.loading) != 0 {
		_ = c
		t.Fatal("変わっていないのに読み直した")
	}
	if time.Since(p.at) > time.Second {
		t.Error("確かめた時刻を進めていない")
	}
	p.at = time.Now().Add(-time.Minute)
	os.WriteFile(filepath.FromSlash(cur.path), []byte("書き換えた中身です\n"), 0o644)
	m.ensurePreview()
	if len(m.loading) != 1 {
		t.Error("変わったのに読み直さない")
	}
}

// Markdown は裏の読み込みの中で、プレビュー欄の幅で組み立てまで済ませる (描画で組み立て直さない)
func TestMarkdownRenderedInLoader(t *testing.T) {
	dir := smallDir(t)
	m := perfModel(t, dir, false)
	ap := m.activePane()
	for i := range ap.Rows {
		if ap.Rows[i].it.name == "a_doc.md" {
			ap.Sel = i
		}
	}
	pumpCmds(m, m.ensurePreview(), 20)
	p := m.previews[m.current().key()]
	if p == nil || p.mdOut == nil {
		t.Fatal("Markdown を組み立てていない")
	}
	first := &p.mdOut[0]
	m.View()
	if &p.mdOut[0] != first {
		t.Error("描画で Markdown を組み立て直した (幅が合っていない)")
	}
}

// 画像を出したまま一覧の行が変わっても、画像のデータを送り直さない。画像を替えたときだけ送る
func TestImageUploadOnce(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "out")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	out := newTermOut(f, 4401)
	dir := filepath.Join(t.TempDir(), "imgs")
	os.MkdirAll(dir, 0o755)
	var b bytes.Buffer
	png.Encode(&b, testImage(400, 300))
	for _, n := range []string{"a.png", "b.png"} {
		os.WriteFile(filepath.Join(dir, n), b.Bytes(), 0o644)
	}
	m := perfModel(t, filepath.ToSlash(dir), true)
	m.kit = newKittyState(out, 4401, 9, 19, true)
	ap := m.activePane()
	for i := range ap.Rows {
		if ap.Rows[i].it.name == "a.png" {
			ap.Sel = i
		}
	}
	write := func() string {
		out.Write([]byte(m.View()))
		got, _ := os.ReadFile(f.Name())
		f.Truncate(0)
		f.Seek(0, 0)
		return string(got)
	}
	pumpCmds(m, m.ensurePreview(), 50)
	if got := write(); strings.Count(got, "\x1b_Ga=t") != 1 {
		t.Fatalf("初めの画像のデータを送っていない")
	}
	// 反対側の一覧を動かす (画像の行と同じ行が変わる)
	other := &m.activeTab().Panes[1-m.activeTab().Active]
	openPaneDirSync(m, other, ProvLocal, filepath.ToSlash(dir), "")
	for i := 0; i < 5; i++ {
		other.Sel = (other.Sel + 1) % len(other.Rows)
		if got := write(); strings.Contains(got, "\x1b_Ga=t") || strings.Contains(got, "\x1b_Ga=T") {
			t.Fatalf("一覧が変わっただけで画像を送り直した")
		}
	}
	// 次の画像へ: 送る
	_, c := m.Update(keyRune('j'))
	pumpCmds(m, c, 50)
	if got := write(); strings.Count(got, "\x1b_Ga=t") != 1 {
		t.Fatalf("画像を替えたのに送らない")
	}
	if out.uploads != 2 {
		t.Errorf("送った回数 %d (2 のはず)", out.uploads)
	}
}

// 画像の PNG は image_max_kb を超えないよう、画素を減らして作り直す (置くセルの数は変えない)
func TestImageMaxBytes(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "noise.png")
	img := testImage(1200, 800)
	for i := range img.Pix { // 圧縮しにくい中身
		img.Pix[i] = byte((i*7919 + i/3*104729) % 251)
	}
	var b bytes.Buffer
	png.Encode(&b, img)
	os.WriteFile(p, b.Bytes(), 0o644)
	src := probeImage(p)
	pl, ok := planImage(src, 100, 40, 9, 19)
	if !ok {
		t.Fatal("plan")
	}
	full, err := renderImage(pl, parseHex(mocha.Base))
	if err != nil {
		t.Fatal(err)
	}
	pl.maxBytes = len(full) / 4
	small, err := renderImage(pl, parseHex(mocha.Base))
	if err != nil {
		t.Fatal(err)
	}
	if len(small) > pl.maxBytes {
		t.Errorf("上限 %d KB を超えた: %d KB (元 %d KB)", pl.maxBytes>>10, len(small)>>10, len(full)>>10)
	}
}
