//go:build !windows

package main

import (
	"io"
	"os"

	"github.com/muesli/cancelreader"
	"golang.org/x/sys/unix"
)

func enableVT() func() { return func() {} }

// winPixels は TIOCGWINSZ のピクセル数からセルの大きさを求める (0 なら不明)
func winPixels() (int, int) {
	ws, err := unix.IoctlGetWinsize(int(os.Stdout.Fd()), unix.TIOCGWINSZ)
	if err != nil || ws.Col == 0 || ws.Row == 0 || ws.Xpixel == 0 || ws.Ypixel == 0 {
		return 0, 0
	}
	return int(ws.Xpixel) / int(ws.Col), int(ws.Ypixel) / int(ws.Row)
}

// probeReader は問い合わせの応答を読む。応答が来ないときに読み込みを取り消せるよう cancelreader を使う
// (取り消さないと、読み残しの goroutine が Bubble Tea のキー入力を横取りする)
func probeReader() (io.Reader, func()) {
	r, err := cancelreader.NewReader(os.Stdin)
	if err != nil {
		return os.Stdin, func() {}
	}
	return r, func() { r.Cancel(); r.Close() }
}
