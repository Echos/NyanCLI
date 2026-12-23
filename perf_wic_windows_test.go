//go:build windows

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestPerfWICDecode は Go の復号と WIC の復号の時間を形式・縮小の段ごとに比べる (NYANCLI_PERF=1 のときだけ)
func TestPerfWICDecode(t *testing.T) {
	if os.Getenv("NYANCLI_PERF") != "1" {
		t.Skip("NYANCLI_PERF=1 のときだけ")
	}
	saved := wicFullFormats
	defer func() { wicFullFormats = saved }()
	wicFullFormats = map[winGUID]bool{guidContainerPng: true, guidContainerBmp: true, guidContainerGif: true, guidContainerWebp: true}
	best := func(f func() error) (time.Duration, error) {
		var b time.Duration
		for i := 0; i < 3; i++ {
			t0 := time.Now()
			if err := f(); err != nil {
				return 0, err
			}
			if d := time.Since(t0); i == 0 || d < b {
				b = d
			}
		}
		return b, nil
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "\n%-18s %8s %8s %8s %8s %8s\n", "画像", "Go", "WIC全体", "WIC 1/2", "WIC 1/4", "WIC 1/8")
	for _, im := range perfImages(t) {
		g, err := best(func() error { _, err := decodeImageFile(im.path); return err })
		row := fmt.Sprintf("%-18s %s", im.name, ms(g))
		if err != nil {
			row += " Go: " + err.Error()
		}
		for _, sc := range []float64{1, 0.5, 0.25, 0.125} {
			d, err := best(func() error { _, err := wicDecode(im.path, sc); return err })
			if err != nil {
				row += fmt.Sprintf(" %8s", "-")
				continue
			}
			row += " " + ms(d)
			_ = filepath.Base
		}
		sb.WriteString(row + "\n")
	}
	t.Log(sb.String())
}
