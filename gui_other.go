//go:build gui && !windows

package main

import (
	"fmt"
	"os"
)

// GUI 版 (nyancli-gui) は Windows だけ (Wails の macOS・Linux 版は cgo が要るため)
func main() {
	fmt.Fprintln(os.Stderr, "nyancli: GUI 版は Windows だけです。端末では nyancli (タグ gui なし) を使ってください")
	os.Exit(1)
}
