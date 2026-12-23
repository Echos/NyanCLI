//go:build windows

package main

import (
	"io"
	"os"

	"golang.org/x/sys/windows"
)

// enableVT は出力側の ENABLE_VIRTUAL_TERMINAL_PROCESSING を有効にする (入力側は term.MakeRaw が VT 入力にする)。
// Bubble Tea が始まる前の問い合わせ用 (Bubble Tea は自分で有効にする)
func enableVT() func() {
	h := windows.Handle(os.Stdout.Fd())
	var mode uint32
	if windows.GetConsoleMode(h, &mode) != nil {
		return func() {}
	}
	windows.SetConsoleMode(h, mode|windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING|windows.DISABLE_NEWLINE_AUTO_RETURN)
	return func() { windows.SetConsoleMode(h, mode) }
}

// winPixels は Windows では取れない (CSI 16 t の問い合わせに任せる)
func winPixels() (int, int) { return 0, 0 }

// probeReader は問い合わせの応答を読む。Windows のコンソールの読み込みは途中で取り消せないため、
// os.Stdin をそのまま読む (DA1 の応答が来れば読むのをやめる)
func probeReader() (io.Reader, func()) { return os.Stdin, func() {} }
