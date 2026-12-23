//go:build windows

package main

import (
	"os"
	"syscall"
)

const (
	fileAttrSystem    = 0x00000004
	fileAttrDirectory = 0x00000010
	fileAttrReparse   = 0x00000400
	// クラウドの同期フォルダ (Box Drive・OneDrive など) のオンラインのみのファイルに付く属性。
	// 中身を読むとダウンロードが走る (Box Drive は OFFLINE、Cloud Files API の同期ソフトは RECALL_ON_*)
	fileAttrOffline            = 0x00001000
	fileAttrRecallOnOpen       = 0x00040000
	fileAttrRecallOnDataAccess = 0x00400000
)

// localFileAttrs は Windows のファイル属性を返す。fi (ReadDir・Stat の結果) にあればそれを使い、無ければ問い合わせる
// (GetFileAttributes はファイルの中身を読まないので、オンラインのみのファイルでもダウンロードは起きない)
func localFileAttrs(fullPathOS string, fi os.FileInfo) (uint32, bool) {
	if fi != nil {
		if data, ok := fi.Sys().(*syscall.Win32FileAttributeData); ok && data != nil {
			return data.FileAttributes, true
		}
	}
	p16, err := syscall.UTF16PtrFromString(fullPathOS)
	if err != nil {
		return 0, false
	}
	a, err := syscall.GetFileAttributes(p16)
	if err != nil || a == syscall.INVALID_FILE_ATTRIBUTES {
		return 0, false
	}
	return a, true
}

// localFileAttrFlags は Windows ファイル属性の Hidden / System ビットを返す。
func localFileAttrFlags(fullPathOS string, fi os.FileInfo) (hidden, system bool) {
	a, ok := localFileAttrs(fullPathOS, fi)
	if !ok {
		return false, false
	}
	return a&syscall.FILE_ATTRIBUTE_HIDDEN != 0, a&fileAttrSystem != 0
}

// attrsCloudOnly は、中身が手元に無い (読むとダウンロードが走る) ファイルの属性か
func attrsCloudOnly(a uint32) bool {
	return a&fileAttrDirectory == 0 && a&(fileAttrOffline|fileAttrRecallOnOpen|fileAttrRecallOnDataAccess) != 0
}

// localCloudOnly はファイルがオンラインのみ (クラウドのプレースホルダー) かを、中身を読まずに調べる
func localCloudOnly(fullPathOS string, fi os.FileInfo) bool {
	a, ok := localFileAttrs(fullPathOS, fi)
	return ok && attrsCloudOnly(a)
}

// localReparseDir は、Go が通常のフォルダとして扱わないフォルダ (ボリュームへのジャンクション。
// Box Drive の ~/Box など。Go では ModeIrregular になる) を、属性のディレクトリのビットで見分ける
func localReparseDir(fullPathOS string, fi os.FileInfo) bool {
	a, ok := localFileAttrs(fullPathOS, fi)
	return ok && a&fileAttrDirectory != 0 && a&fileAttrReparse != 0
}
