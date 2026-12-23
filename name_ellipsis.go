package main

// ファイル名を欄の幅に収めるとき、末尾ではなく途中を省く。
// 例: 「会議の記録_四半期報告_最終の確認_r4.xlsx」→「会議の記録_四…認_r4.xlsx」。
// 頭と末尾 (拡張子と、その前の版の印 _r4・-v2・(1) など) を残す。全角文字は 2 桁で数え、桁の途中で切らない。

import (
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
)

// nameTailWidth は末尾に残す幅の目安: 拡張子 (10 文字まで) とその前の版の印 (_r4 など) を含み、全体の 4 割まで
func nameTailWidth(name string, avail int) int {
	want := 0
	ext := filepath.Ext(name)
	if ext != "" && utf8.RuneCountInString(ext) <= 10 && ext != name {
		want = ansi.StringWidth(ext)
		stem := strings.TrimSuffix(name, ext)
		// 版の印など、拡張子の前の短い区切り (_r4・-v2・ (1)・_付録 など。区切りから末尾まで 8 文字以内)
		if i := strings.LastIndexAny(stem, "_- ("); i >= 0 && utf8.RuneCountInString(stem[i:]) <= 8 {
			want += ansi.StringWidth(stem[i:])
		}
	}
	want += 2 // 区切りの前の文字も少し残す
	return min(max(want, avail*2/5), avail*3/5)
}

// midName はファイル名を幅 w に収める。収まらなければ途中を … で省き、頭と末尾 (拡張子・版の印) を残す
func midName(name string, w int) string {
	if w <= 0 {
		return ""
	}
	if ansi.StringWidth(name) <= w {
		return name
	}
	ew := ansi.StringWidth(g.Ell)
	avail := w - ew
	if avail < 4 {
		// 狭すぎるときは末尾を省く (頭が分かる方がよい)
		return ansi.Truncate(name, w, g.Ell)
	}
	tailW := nameTailWidth(name, avail)
	rs := []rune(name)
	// 末尾から tailW まで
	tail, tw := len(rs), 0
	for tail > 0 {
		cw := ansi.StringWidth(string(rs[tail-1]))
		if tw+cw > tailW {
			break
		}
		tw += cw
		tail--
	}
	// 頭は残りの幅いっぱい (全角の途中で切れて 1 桁余れば、末尾に 1 文字足せるか試す)
	headW := avail - tw
	head, hw := 0, 0
	for head < tail {
		cw := ansi.StringWidth(string(rs[head]))
		if hw+cw > headW {
			break
		}
		hw += cw
		head++
	}
	for tail > head {
		cw := ansi.StringWidth(string(rs[tail-1]))
		if hw+tw+cw > avail {
			break
		}
		tw += cw
		tail--
	}
	return string(rs[:head]) + g.Ell + string(rs[tail:])
}

// elidePathName はパスを幅 w に収める。途中のフォルダを省き (elidePath)、ファイル名だけでも入らなければ
// ファイル名の途中を省く (末尾のファイル名と拡張子が見えるように)
func elidePathName(p string, w int) string {
	if w <= 0 || ansi.StringWidth(p) <= w {
		return p
	}
	s := elidePath(p, w)
	if !strings.HasPrefix(s, g.Ell) {
		return s // フォルダを省いて収まった
	}
	// ファイル名も入らない: 「…/」に続けてファイル名の途中を省く
	sep := "/"
	if !strings.Contains(p, "/") && strings.Contains(p, `\`) {
		sep = `\`
	}
	base := p[strings.LastIndex(p, sep)+1:]
	pre := g.Ell + sep
	if rest := w - ansi.StringWidth(pre); rest >= 4 {
		return pre + midName(base, rest)
	}
	return midName(base, w)
}

// headerPathLabel は見出しの「[LOCAL:日時↓] パス」を幅 w に収める。札は残し、パスは途中を省く (今いるフォルダの名前を残す)
func headerPathLabel(badge, uri string, w int) string {
	if ansi.StringWidth(badge+uri) <= w {
		return badge + uri
	}
	rest := w - ansi.StringWidth(badge)
	if rest < 8 {
		return ansi.Truncate(badge+uri, w, g.Ell)
	}
	if looksLikePath(uri) {
		return badge + elidePathName(uri, rest)
	}
	return badge + midName(uri, rest)
}
