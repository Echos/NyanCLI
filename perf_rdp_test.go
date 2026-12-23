package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestPerfMeasureRDP は RDP の軽い表示の前後で、1 回の移動で書き出す量と書き直す行数を比べる (NYANCLI_PERF=1 のとき)
//   - 連続: 止まらずに 30 回動かす (キーを押したまま)
//   - 1 回ずつ: 1 回動かすたびに止まる (待ちの時間がたったことにする)
//   - 画像: 画像の多いフォルダを 1 回ずつ
//   - 送り: 一覧の端を越えて 60 回動かす (1 回ずつ)
func TestPerfMeasureRDP(t *testing.T) {
	if os.Getenv("NYANCLI_PERF") == "" {
		t.Skip("NYANCLI_PERF=1 のときだけ計測する")
	}
	dir := perfDir(t)
	imgDir := filepath.Join(t.TempDir(), "imgs")
	writeTestImagesN(t, imgDir, 40)
	// 中身の違うテキスト (プレビューが毎回替わる)
	txtDir := filepath.Join(t.TempDir(), "docs")
	os.MkdirAll(txtDir, 0o755)
	for i := 0; i < 60; i++ {
		var sb strings.Builder
		for j := 0; j < 80; j++ {
			sb.WriteString(strings.Repeat(string(rune('a'+(i+j)%26)), 10+(i*7+j*3)%60) + "\n")
		}
		os.WriteFile(filepath.Join(txtDir, "doc_"+string(rune('0'+i/10))+string(rune('0'+i%10))+".txt"), []byte(sb.String()), 0o644)
	}
	for _, mode := range []string{"before", "off", "on"} {
		run := func(name, d, start string, n int, settle bool) {
			m := perfModel(t, d, true)
			m.appCfg.RDP.Mode = mode
			if mode == "before" {
				// 今回の変更の前と同じ: 動かすたびにプレビューを替え、1 行ずつ送る
				m.appCfg.RDP.Mode = "off"
				m.appCfg.Preview.KeepWhileMoving = false
			}
			m.applyLightMode()
			ap := m.activePane()
			for i := range ap.Rows {
				if ap.Rows[i].it.name == start {
					ap.setSel(i, m.listHeight())
					if name != "送り" {
						ap.Off = max(0, i-2) // カーソルを一覧の上の方に (送りが起きないように)
					}
				}
			}
			for i := range ap.Rows {
				it := ap.Rows[i].it
				if it.kind != itFile {
					continue
				}
				p := loadPreviewWithContext(context.Background(), m.cfg, it)
				p.loaded, p.at = true, time.Now()
				m.previews[it.key()] = &p
			}
			r := lineDiffBytes{m: m}
			drive(m, nil)
			r.frame(m.View())
			b0 := r.bytes
			changed := 0
			for i := 0; i < n; i++ {
				if settle {
					m.pvPrevMove = time.Time{} // 前の移動から十分たった
					drive(m, keyRune('j'))
					if m.pvHold != nil {
						drive(m, previewSettleMsg{gen: m.pvGen})
					}
				} else {
					m.Update(keyRune('j')) // 止まらずに続けて押す (待ちの時間はたたない)
				}
				prev := r.prev
				v := m.View()
				for k, l := range strings.Split(v, "\n") {
					if k >= len(prev) || prev[k] != l {
						changed++
					}
				}
				r.frame(v)
			}
			t.Logf("%-6s %-8s: 1 回の移動で 平均 %5.1f KB・%4.1f 行 (全 %d 行)", mode, name, float64(r.bytes-b0)/float64(n)/1024, float64(changed)/float64(n), m.h)
		}
		run("連続", txtDir, "doc_05.txt", 30, false)
		run("1 回ずつ", txtDir, "doc_05.txt", 30, true)
		run("画像", imgDir, "img_000.png", 20, true)
		run("送り", dir, "file_0000.txt", 60, true)
	}
}

func writeTestImagesN(t *testing.T, dir string, n int) {
	t.Helper()
	os.MkdirAll(dir, 0o755)
	src, err := os.ReadFile(filepath.Join(perfDirOnce(t), "a_photo.png"))
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < n; i++ {
		os.WriteFile(filepath.Join(dir, "img_"+string(rune('0'+i/100))+string(rune('0'+i/10%10))+string(rune('0'+i%10))+".png"), src, 0o644)
	}
}

var perfDirCache string

func perfDirOnce(t *testing.T) string {
	if perfDirCache == "" {
		perfDirCache = perfDir(t)
	}
	return perfDirCache
}
