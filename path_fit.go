package main

// 一覧のダイアログ (履歴・スタック・栞など) でパスを幅いっぱいに出し、入らない長いパスは中ほどを省く。
// 同じ親の行が並んだときに見分けられるよう、末尾 (フォルダ名) を優先して残し、残りの幅で先頭 (ドライブ・マシン) を残す:
//   C:/Users/taro/work/SOME-DIR/doc/設計 → C:/Users/…/SOME-DIR/doc/設計
// 幅は表示の幅で数える (全角・半角カナ。kana_width.go)。

import (
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// pathListOverlay は、パスを主な欄にする一覧のダイアログか (画面の幅に合わせて広げる)
func pathListOverlay(k overlayKind) bool {
	switch k {
	case ovDirHist, ovItemHist, ovDirStack, ovBookmarkList, ovRepoList, ovWorkListLoad, ovTabGroupLoad,
		ovTabPopup, ovMarkList, ovRegDir, ovDriveList:
		return true
	}
	return false
}

// wideOverlay は、項目と説明を並べる大きな一覧のダイアログか (設定の画面・機能の一覧)。
// 画面の幅の 9 割まで広げる
func wideOverlay(k overlayKind) bool {
	return k == ovOptionDlg || k == ovHelp
}

// pathMsgOverlay は、パスを含む確認のダイアログか (確認・同名の確認・名前の変更・圧縮)。画面の幅の 8 割まで広げる
func pathMsgOverlay(k overlayKind) bool {
	switch k {
	case ovConfirm, ovConflict, ovRename, ovPack:
		return true
	}
	return false
}

// overlayBoxW はダイアログの外枠の幅。パスの一覧は画面の幅に合わせて広げ (200 桁まで)、
// 設定の画面と機能の一覧は画面の 9 割 (220 桁まで)、確認のダイアログは 8 割 (180 桁まで)、
// ほかは 116 桁まで。どれも 116 桁より狭くはしない。狭い画面では画面からはみ出さない
func overlayBoxW(w int, k overlayKind) int {
	hi := 116
	switch {
	case pathListOverlay(k):
		hi = 200
	case wideOverlay(k):
		hi = max(116, min(220, w*9/10))
	case pathMsgOverlay(k):
		hi = max(116, min(180, w*8/10))
	}
	lo := min(48, max(w-2, 10))
	return max(lo, min(w-4, hi))
}

// choiceRight は一覧の行の右に寄せる欄 (日時などと [印])
func choiceRight(it choiceItem) string {
	if it.IsHeader {
		return ""
	}
	s := it.Sub
	if it.Tag != "" {
		if s != "" {
			s += " "
		}
		s += "[" + it.Tag + "]"
	}
	return s
}

// selectedPathLines は、選んでいる行のパスの全体を一覧の下に出す (省いたときに見えるように)。2 行まで
func (m *model) selectedPathLines(w int) []string {
	if m.ov.sel < 0 || m.ov.sel >= len(m.ov.items) {
		return []string{""}
	}
	it := m.ov.items[m.ov.sel]
	full := it.Label
	if m.ov.kind == ovRegDir {
		full = it.Sub
	}
	if it.IsHeader || !looksLikePath(full) {
		return []string{""}
	}
	full = fixHalfKana(dropControls(full))
	head := " パス: "
	hw := ansi.StringWidth(head)
	room := max(4, w-hw)
	p := elidePath(full, 2*room) // 2 行まで。入らなければ中ほどを省く
	first := ansi.Truncate(p, room, "")
	out := []string{stSub.Render(head + first)}
	if rest := p[len(first):]; rest != "" {
		out = append(out, stSub.Render(strings.Repeat(" ", hw)+rest)) // 2 行目はパスの頭にそろえる
	}
	return out
}

// looksLikePath は、ラベルがパス (/ か \ で区切る) か
func looksLikePath(s string) bool {
	return strings.Count(s, "/")+strings.Count(s, `\`) >= 1 && !strings.Contains(s, " | ")
}

// fitLabel はラベルを幅 w に収める。パスなら中ほどを省き、それ以外は末尾を省く
func fitLabel(s string, w int) string {
	if looksLikePath(s) {
		return elidePath(s, w)
	}
	return ansi.Truncate(s, w, g.Ell)
}

// elidePath はパスを幅 w に収める。末尾のフォルダ名をできるだけ多く残し、残りの幅で先頭も残して、間を … にする。
// 最後の 1 つも入らなければ、末尾の文字を残して頭を省く
func elidePath(s string, w int) string {
	if w <= 0 {
		return ""
	}
	if ansi.StringWidth(s) <= w {
		return s
	}
	sep := "/"
	if !strings.Contains(s, "/") && strings.Contains(s, `\`) {
		sep = `\`
	}
	parts := strings.Split(s, sep)
	if len(parts) >= 3 {
		build := func(head, tail int) string {
			return strings.Join(parts[:head], sep) + sep + g.Ell + sep + strings.Join(parts[tail:], sep)
		}
		// 末尾をできるだけ多く (先頭は 1 つ: C: や machine: や /)
		tail := -1
		for i := 1; i < len(parts); i++ {
			if ansi.StringWidth(build(1, i)) <= w {
				tail = i
				break
			}
		}
		if tail > 1 {
			// 残りの幅で先頭を足す (C:/Users/…)
			head := 1
			for head+1 < tail && ansi.StringWidth(build(head+1, tail)) <= w {
				head++
			}
			return build(head, tail)
		}
	}
	return tailTruncate(s, w)
}

// tailTruncate は末尾を残して頭を … で省く (表示の幅で w に収める)
func tailTruncate(s string, w int) string {
	if ansi.StringWidth(s) <= w {
		return s
	}
	ew := ansi.StringWidth(g.Ell)
	if w <= ew {
		return ansi.Truncate(s, w, "")
	}
	rs := []rune(s)
	cut := len(rs)
	width := 0
	for cut > 0 {
		cw := ansi.StringWidth(string(rs[cut-1]))
		if width+cw > w-ew {
			break
		}
		width += cw
		cut--
	}
	return g.Ell + string(rs[cut:])
}
