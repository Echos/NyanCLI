package main

import (
	"bytes"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// サムネイル一覧: 一度送った画像は、内容・位置・大きさが変わらない限り送り直さない。
// 端末版 (termOut の Kitty graphics) と GUI 版 (OSC 5379 の版) の両方で確かめる
func TestThumbnailGridDoesNotResendUnchangedImages(t *testing.T) {
	root := t.TempDir()
	album := filepath.Join(root, "album")
	if err := os.MkdirAll(album, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 12; i++ {
		var buf bytes.Buffer
		_ = png.Encode(&buf, testImage(240, 180))
		if err := os.WriteFile(filepath.Join(album, fmt.Sprintf("img%02d.png", i)), buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	for _, gui := range []bool{false, true} {
		name := "端末"
		if gui {
			name = "GUI"
		}
		t.Run(name, func(t *testing.T) {
			var written bytes.Buffer
			var out *termOut
			var gimg *guiImages
			if gui {
				gimg = newGuiImages()
				scr := &guiScreen{filter: newKittyFilter(gimg), send: func(s string) { written.WriteString(s) }}
				out = newTermOutWriter(scr, 4401)
			} else {
				out = newTermOutWriter(&written, 4401)
			}
			m := newModel(Config{Root: root, Images: true})
			m.w, m.h = 200, 22 // 一覧のペイン (74 桁) に 3 列 × 2 段 = 6 枚が見える
			m.kit = newKittyState(out, 4401, 8, 16, true)
			ap := m.activePane()
			openPaneDirSync(m, ap, ProvLocal, root, "local:"+normLocal(album))
			m.rebuildPaneRows(ap, m.listHeight())
			pumpCmds(m, m.executeCommandString("ImageViewer", false), 40)
			if !m.iv.ThumbMode || len(m.kit.thumbs) < 6 { // 見える 6 枚 (と、先に作った次の画面)
				t.Fatalf("サムネイル一覧になっていない: thumb=%v cached=%d", m.iv.ThumbMode, len(m.kit.thumbs))
			}

			// Bubble Tea と同じく、前のフレームと同じ行は書かない
			var last []string
			frame := func() string {
				lines := strings.Split(m.View(), "\n")
				var b strings.Builder
				for i, l := range lines {
					if i < len(last) && last[i] == l {
						continue
					}
					b.WriteString(l)
				}
				last = lines
				written.Reset()
				out.Write([]byte(b.String()))
				return written.String()
			}
			placeVers := regexp.MustCompile(`\x1b\]5379;place;(\d+);(\d+);`)
			vers := func(s string) map[string]string {
				r := map[string]string{}
				for _, mm := range placeVers.FindAllStringSubmatch(s, -1) {
					r[mm[1]] = mm[2]
				}
				return r
			}

			first := frame()
			if out.thumbUps != 6 {
				t.Fatalf("最初のフレームで 6 枚のデータを送るはず: %d", out.thumbUps)
			}
			v0 := vers(first)
			if gui && len(v0) != 6 {
				t.Fatalf("GUI: 6 枚を置くはず: %v", v0)
			}

			// 1. カーソルを動かす (枠の色が変わり、画像のある行も書き直される)
			m.handleKey(keyRune('l'))
			got := frame()
			if out.thumbUps != 6 || strings.Contains(got, "a=t,") || strings.Contains(got, "a=T,") {
				t.Fatalf("カーソルの移動で画像のデータを送り直した (送った回数 %d)", out.thumbUps)
			}
			if gui {
				for id, v := range vers(got) {
					if v0[id] != v {
						t.Fatalf("GUI: カーソルの移動で画像 %s の版が変わった (%s → %s)。窓が画像を読み直してちらつく", id, v0[id], v)
					}
				}
			}

			// 2. プレビューの読み直しの時間 (5 秒) が過ぎ、見えている画像を読み直す
			for _, p := range m.previews {
				p.at = p.at.Add(-2 * previewTTL)
			}
			pumpCmds(m, m.ensurePreview(), 40)
			got = frame()
			if out.thumbUps != 6 || strings.Contains(got, "a=t,") {
				t.Fatalf("読み直しで画像のデータを送り直した (送った回数 %d)", out.thumbUps)
			}

			// 3. 大きさが変わったら (セル数が変わる) 送り直す
			m.h = 40 // タイルの画像の行数が 5 → 7 に変わる
			last = nil
			pumpCmds(m, m.ensurePreview(), 40)
			frame()
			if out.thumbUps <= 6 {
				t.Fatalf("大きさが変わったのに送り直していない (送った回数 %d)", out.thumbUps)
			}
			n := out.thumbUps

			// 4. 同じ大きさで全体を書き直しても (Bubble Tea の repaint)、送り直さない
			last = nil
			frame()
			if out.thumbUps != n {
				t.Fatalf("書き直しで画像のデータを送り直した (%d → %d)", n, out.thumbUps)
			}
		})
	}
}
