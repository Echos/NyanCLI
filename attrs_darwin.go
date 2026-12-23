//go:build darwin

package main

import (
	"os"
	"syscall"
)

// sfDataless は macOS の st_flags の SF_DATALESS (iCloud Drive・File Provider のオンラインのみのファイル)
const sfDataless = 0x40000000

func localFileAttrFlags(_ string, _ os.FileInfo) (hidden, system bool) {
	return false, false
}

// localCloudOnly はファイルがオンラインのみ (中身を読むとダウンロードが走る) かを、st_flags で調べる
func localCloudOnly(fullPathOS string, fi os.FileInfo) bool {
	if fi == nil {
		var err error
		if fi, err = os.Lstat(fullPathOS); err != nil {
			return false
		}
	}
	if fi.IsDir() {
		return false
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && st.Flags&sfDataless != 0
}

func localReparseDir(_ string, _ os.FileInfo) bool { return false }
