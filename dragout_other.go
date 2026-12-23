//go:build !windows

package main

import "errors"

// ほかの OS では DragOut は使えない (startDragOut が先に winOnlyFeatureMsg を出すので、ふつうはここに来ない)
func runDragOutPad(gen int, paths []string) (dragOutResult, error) {
	return dragOutResult{}, errors.New(winOnlyFeatureMsg)
}

func closeDragOutPad(gen int) {}
