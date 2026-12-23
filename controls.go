package main

import (
	"regexp"
	"strings"
)

// 画面に出してよいエスケープ: 色・太字 (SGR) と、カーソルを右へ進める CUF だけ
var reAllowedEsc = regexp.MustCompile(`^\x1b\[(?:[0-9;:]*m|[0-9]*C)`)

func hasControl(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f || (s[i] == 0xc2 && i+1 < len(s) && s[i+1] >= 0x80 && s[i+1] < 0xa0) {
			return true
		}
	}
	return false
}

// dropControls は、ファイル名などに混ざった端末の制御文字を ? に替える (窓の題やクリップボードを書き換えられないように)
func dropControls(s string) string {
	if !hasControl(s) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == 0x1b:
			if e := reAllowedEsc.FindString(s[i:min(len(s), i+64)]); e != "" {
				b.WriteString(e)
				i += len(e)
				continue
			}
			b.WriteByte('?')
			i++
		case c == '\n' || c == '\t':
			b.WriteByte(c)
			i++
		case c < 0x20 || c == 0x7f:
			b.WriteByte('?')
			i++
		case c == 0xc2 && i+1 < len(s) && s[i+1] >= 0x80 && s[i+1] < 0xa0:
			b.WriteByte('?')
			i += 2
		default:
			b.WriteByte(c)
			i++
		}
	}
	return b.String()
}
