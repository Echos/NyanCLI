package main

import (
	"strings"

	"golang.org/x/text/unicode/norm"
)

// 半角カナの濁点・半濁点 (ﾞ U+FF9E・ﾟ U+FF9F) の幅のずれを直す。
//
// Unicode ではこの 2 字は前の字に結合する字 (Grapheme_Extend) なので、x/ansi・lipgloss・go-runewidth は
// 「ｼﾞ」を 1 つの字として幅 1 と数える。一方で端末 (WezTerm など) は ｼ と ﾞ を別のセルに描いて幅 2 にする。
// 数えた幅より実際の行が長くなり、行が端末の幅を超えて折り返し、画面がスクロールして古い描画が残る。
//
// 表示する文字列のうち、濁点・半濁点を含む半角カナの並びを NFKC で全角にする (ｼﾞ → ジ、ﾃｰﾌﾞﾙ → テーブル)。
// 全角なら幅を数える側と端末が同じく 2 と数える。濁点を含まない半角カナはそのまま (幅は一致している)。
// 表示だけを変える。ファイル名・パス・中身そのものは変えない

// isHalfKana は半角カタカナと半角の句読点 (U+FF61〜U+FF9F)
func isHalfKana(r rune) bool { return r >= 0xFF61 && r <= 0xFF9F }

func isHalfMark(r rune) bool { return r == 0xFF9E || r == 0xFF9F }

// hasHalfMark は s に半角の濁点・半濁点があるか (UTF-8 で EF BE 9E / EF BE 9F)
func hasHalfMark(s string) bool {
	for i := 0; i+2 < len(s); i++ {
		if s[i] == 0xEF && s[i+1] == 0xBE && (s[i+2] == 0x9E || s[i+2] == 0x9F) {
			return true
		}
	}
	return false
}

// fixHalfKana は、濁点・半濁点を含む半角カナの並びを全角にする。ANSI のエスケープはそのまま通す
// (エスケープの中に半角カナは現れない)
func fixHalfKana(s string) string {
	if !hasHalfMark(s) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + 16)
	rs := []rune(s)
	for i := 0; i < len(rs); {
		if !isHalfKana(rs[i]) {
			b.WriteRune(rs[i])
			i++
			continue
		}
		j := i
		mark := false
		for j < len(rs) && isHalfKana(rs[j]) {
			if isHalfMark(rs[j]) {
				mark = true
			}
			j++
		}
		run := string(rs[i:j])
		if mark {
			run = norm.NFKC.String(run)
			// 並びの先頭の濁点など、結合できずに残った結合用の濁点・半濁点 (U+3099・U+309A) は、
			// 前の字に結合しないよう、単独の ゛ ゜ (U+309B・U+309C、幅 2) にする
			run = strings.NewReplacer("゙", "゛", "゚", "゜").Replace(run)
		}
		b.WriteString(run)
		i = j
	}
	return b.String()
}
