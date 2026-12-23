package main

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
)

func TestElidePath(t *testing.T) {
	p := "C:/Users/sample/dev/SOME-DIR/doc/設計"
	if got := elidePath(p, 80); got != p {
		t.Errorf("入るのに省いた: %s", got)
	}
	for _, c := range []struct {
		w    int
		want string
	}{
		{30, "C:/…/dev/SOME-DIR/doc/設計"}, // 末尾 (見分ける所) を先に残す
		{24, "C:/…/SOME-DIR/doc/設計"},
		{16, "C:/…/doc/設計"},
		{10, "C:/…/設計"},
		{5, "…設計"},
	} {
		got := elidePath(p, c.w)
		if got != c.want {
			t.Errorf("w=%d: %q, want %q", c.w, got, c.want)
		}
		if ansi.StringWidth(got) > c.w {
			t.Errorf("w=%d: 幅 %d を超えた: %q", c.w, ansi.StringWidth(got), got)
		}
	}
	// 末尾の次が長くて入らないときは、残りの幅で先頭を足す
	if got := elidePath("C:/Users/x/very-long-segment-name-here/doc", 30); got != "C:/Users/x/…/doc" {
		t.Errorf("先頭を足さない: %q", got)
	}
	// 同じ親の長いパスが並んでも、末尾で見分けられる
	a := elidePath("wsl:/home/alice/dev/sample-web-app-01/src/components/alpha", 30)
	b := elidePath("wsl:/home/alice/dev/sample-web-app-01/src/components/beta", 30)
	if a == b || !strings.HasSuffix(a, "alpha") || !strings.HasSuffix(b, "beta") {
		t.Errorf("末尾で見分けられない: %q %q", a, b)
	}
	// 区切りの無い長い名前は頭を省いて末尾を残す。半角カナも表示の幅で数える
	if got := elidePath("ﾃｽﾄﾌｧｲﾙﾒｲﾅｶﾞｲ.txt", 10); ansi.StringWidth(got) > 10 || !strings.HasSuffix(got, ".txt") {
		t.Errorf("末尾を残さない: %q", got)
	}
	if got := elidePath(`C:\Users\sample\dev\SOME-DIR\doc`, 20); got != `C:\…\SOME-DIR\doc` && ansi.StringWidth(got) > 20 {
		t.Errorf("\\ 区切り: %q", got)
	}
}

func TestOverlayBoxW(t *testing.T) {
	for _, c := range []struct {
		w    int
		k    overlayKind
		want int
	}{
		{160, ovDirHist, 156}, // 画面の幅に合わせて広げる
		{300, ovDirHist, 200},
		{160, ovHelp, 144},      // 機能の一覧・設定の画面は 9 割
		{300, ovOptionDlg, 220}, // 220 桁まで
		{120, ovOptionDlg, 116}, // 116 桁より狭くしない (画面に収まる範囲で)
		{300, ovConfirm, 180},   // 確認は 8 割 (180 桁まで)
		{160, ovSort, 116},      // ほかは広げない
		{100, ovItemHist, 96},
		{40, ovDirHist, 38}, // 狭い画面では画面に収める
		{40, ovHelp, 38},
	} {
		if got := overlayBoxW(c.w, c.k); got != c.want {
			t.Errorf("overlayBoxW(%d, %v) = %d, want %d", c.w, c.k, got, c.want)
		}
	}
}

// ディレクトリ履歴の一覧で、パスがダイアログの幅いっぱいに出て、日時が右にそろうこと
func TestDirHistUsesFullWidth(t *testing.T) {
	root, dirs := histEnv(t)
	m := histModel(t, root, dirs, func(c *Config) { c.DryRun = true })
	at := time.Date(2026, 11, 17, 11, 29, 0, 0, time.Local)
	long := "C:/Users/sample/Downloads/2026-01-17_受け取った資料の一式/議事録と添付ファイル"
	m.dirHistory = nil
	for i, d := range []string{long, "C:/Users/sample/Downloads", "C:/"} {
		m.dirHistory = append(m.dirHistory, DirHistRecord{Kind: ProvLocal, Machine: "local", Dir: d, At: at.Add(time.Duration(i) * time.Minute)})
	}
	m.dirHistory = append(m.dirHistory, DirHistRecord{Kind: ProvRemote, Machine: "wsl", Dir: "/home/alice/dev/sample-web-app-01/src/components/alpha", At: at})
	m.ov = overlayState{kind: ovDirHist, title: dirHistTitle(len(m.dirHistory)), input: newOverlayInput("絞込: ", "", "")}
	m.refreshDirHistItems()
	m.ov.sel = 3 // long

	for _, w := range []int{160, 100, 60} {
		lines := m.renderOverlay(w, 30)
		all := ansi.Strip(strings.Join(lines, "\n"))
		for _, l := range lines {
			if lw := ansi.StringWidth(l); lw > w {
				t.Fatalf("w=%d: 行が画面からはみ出す (%d): %q", w, lw, ansi.Strip(l))
			}
		}
		// 日時の位置が行ごとにそろう
		col := -1
		for _, l := range strings.Split(all, "\n") {
			i := strings.Index(l, "11/17 11:")
			if i < 0 {
				continue
			}
			c := ansi.StringWidth(l[:i])
			if col >= 0 && c != col {
				t.Errorf("w=%d: 日時がそろわない (%d と %d)\n%s", w, col, c, all)
				break
			}
			col = c
		}
		if w == 160 {
			if !strings.Contains(all, long+" ") {
				t.Errorf("w=160: 入る長さのパスを省いた:\n%s", all)
			}
		} else if !strings.Contains(all, "議事録と添付ファイル  ") && !strings.Contains(all, "議事録と添付ファイル 11/17") && !strings.Contains(all, "議事録と添付ファイル") {
			t.Errorf("w=%d: 末尾のフォルダ名が見えない:\n%s", w, all)
		}
		if !strings.Contains(all, "components/alpha") {
			t.Errorf("w=%d: リモートの末尾が見えない:\n%s", w, all)
		}
	}
	// 選んでいる行のパスの全体を下に出す (狭くて省いたとき)
	all := ansi.Strip(strings.Join(m.renderOverlay(60, 30), "\n"))
	if !strings.Contains(all, "パス: C:/Users/sample/Downloads/2026-01-17_受け取") || !strings.Contains(all, "資料の一式/議事録と添付ファイル") {
		t.Errorf("選んでいる行のパスの全体が出ない:\n%s", all)
	}
}
