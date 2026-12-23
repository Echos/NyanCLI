package main

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
)

// TestPerfMeasureRowBg は一覧の行の背景色の前後で、1 回の移動で書き出す量と書き直す行数を測る (NYANCLI_PERF=1 のとき)。
// 本物の端末と同じく true color で描く。RDP の軽い表示 (on) と、ふつう (off)、マークなし・3 行に 1 行マークの 4 通り
func TestPerfMeasureRowBg(t *testing.T) {
	if os.Getenv("NYANCLI_PERF") == "" {
		t.Skip("NYANCLI_PERF=1 のときだけ計測する")
	}
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	lipgloss.SetHasDarkBackground(true)
	defer lipgloss.SetColorProfile(prev)
	dir := perfDir(t)
	for _, mode := range []string{"on", "off"} {
		for _, marks := range []bool{false, true} {
			for _, settle := range []bool{true, false} {
				m := perfModel(t, dir, true)
				m.appCfg.RDP.Mode = mode
				m.applyLightMode()
				ap := m.activePane()
				if marks {
					for i := range ap.Rows {
						if i%3 == 0 && ap.Rows[i].it.kind == itFile {
							ap.Marked[ap.Rows[i].it.key()] = true
						}
					}
				}
				ap.setSel(1, m.listHeight())
				r := lineDiffBytes{m: m}
				drive(m, nil)
				r.frame(m.View())
				b0, changed, n := r.bytes, 0, 30
				for i := 0; i < n; i++ {
					if settle {
						m.pvPrevMove = time.Time{}
						drive(m, keyRune('j'))
						if m.pvHold != nil {
							drive(m, previewSettleMsg{gen: m.pvGen})
						}
					} else {
						m.Update(keyRune('j'))
					}
					pv := r.prev
					v := m.View()
					for k, l := range strings.Split(v, "\n") {
						if k >= len(pv) || pv[k] != l {
							changed++
						}
					}
					r.frame(v)
				}
				how := "1 回ずつ"
				if !settle {
					how = "連続"
				}
				mk := "マークなし"
				if marks {
					mk = "3 行に 1 行マーク"
				}
				t.Logf("rdp=%-3s %-16s %-8s: 1 回の移動で 平均 %5.2f KB・%4.1f 行", mode, mk, how, float64(r.bytes-b0)/float64(n)/1024, float64(changed)/float64(n))
			}
		}
	}
}
