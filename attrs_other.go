//go:build !windows && !darwin

package main

import "os"

func localFileAttrFlags(_ string, _ os.FileInfo) (hidden, system bool) {
	return false, false
}

// localCloudOnly: Linux などでは、オンラインのみのファイルを見分ける共通の印が無い
func localCloudOnly(_ string, _ os.FileInfo) bool { return false }

func localReparseDir(_ string, _ os.FileInfo) bool { return false }
