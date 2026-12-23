package main

// Windows のショートカット (.lnk、Shell Link Binary File Format [MS-SHLLINK]) を自前で読む。
// COM (IShellLinkW) を使わないので、どの OS でも .lnk を読める (ZIP の中・WSL から見た .lnk も)。
//
// リンク先の決め方 (Windows の IShellLink::GetPath に近い順):
//  1. 環境変数の入ったリンク先 (EnvironmentVariableDataBlock。%USERPROFILE%\… を展開する)
//  2. LinkInfo のローカルのパス (LocalBasePath + CommonPathSuffix)
//  3. LinkInfo のネットワークのパス (割り当てたドライブ Z:\… があればそれ、無ければ \\server\share\…)
//  4. 相対パス (RELATIVE_PATH。.lnk のあるフォルダから)
//
// どれも無いもの (PC・ごみ箱・コントロールパネルなどの特殊フォルダ。IDList だけを持つ) は special にする

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode/utf16"

	"golang.org/x/text/encoding/japanese"
)

// lnkInfo は .lnk から読んだもの
type lnkInfo struct {
	Target  string // リンク先 (Windows の形のパス。展開済み)。読めなければ空
	Args    string // 引数
	WorkDir string // 作業フォルダ
	Special bool   // 特殊フォルダ (IDList だけ) でパスを持たない
}

const (
	lnkHasIDList     = 0x0001
	lnkHasLinkInfo   = 0x0002
	lnkHasName       = 0x0004
	lnkHasRelPath    = 0x0008
	lnkHasWorkingDir = 0x0010
	lnkHasArguments  = 0x0020
	lnkHasIconLoc    = 0x0040
	lnkIsUnicode     = 0x0080
	lnkHasExpString  = 0x0200

	lnkEnvBlockSig = 0xA0000001
)

var errNotLnk = errors.New("ショートカット (.lnk) の形式ではない")

// parseLnk は .lnk のバイト列を読む。lnkDir は .lnk のあるフォルダ (相対パスの解決用。空なら解決しない)
func parseLnk(b []byte, lnkDir string) (lnkInfo, error) {
	var li lnkInfo
	// 先頭の HeaderSize (0x4C) だけを確かめる (CLSID は確かめない)
	if len(b) < 76 || binary.LittleEndian.Uint32(b[0:4]) != 0x4C {
		return li, errNotLnk
	}
	flags := binary.LittleEndian.Uint32(b[20:24])
	off := 76
	hasIDList := false
	if flags&lnkHasIDList != 0 {
		if off+2 > len(b) {
			return li, errNotLnk
		}
		n := int(binary.LittleEndian.Uint16(b[off : off+2]))
		hasIDList = n > 2
		off += 2 + n
	}
	var localPath, netPath string
	if flags&lnkHasLinkInfo != 0 {
		if off+4 > len(b) {
			return li, errNotLnk
		}
		size := int(binary.LittleEndian.Uint32(b[off : off+4]))
		if size < 28 || off+size > len(b) {
			return li, errNotLnk
		}
		localPath, netPath = parseLinkInfo(b[off : off+size])
		off += size
	}
	// StringData (NAME・RELATIVE_PATH・WORKING_DIR・COMMAND_LINE_ARGUMENTS・ICON_LOCATION の順)
	unicode := flags&lnkIsUnicode != 0
	readStr := func() (string, bool) {
		if off+2 > len(b) {
			return "", false
		}
		n := int(binary.LittleEndian.Uint16(b[off : off+2]))
		off += 2
		if unicode {
			if off+n*2 > len(b) {
				return "", false
			}
			s := decodeUTF16LE(b[off : off+n*2])
			off += n * 2
			return s, true
		}
		if off+n > len(b) {
			return "", false
		}
		s := decodeANSI(b[off : off+n])
		off += n
		return s, true
	}
	var relPath string
	for _, f := range []uint32{lnkHasName, lnkHasRelPath, lnkHasWorkingDir, lnkHasArguments, lnkHasIconLoc} {
		if flags&f == 0 {
			continue
		}
		s, ok := readStr()
		if !ok {
			return li, errNotLnk
		}
		switch f {
		case lnkHasRelPath:
			relPath = s
		case lnkHasWorkingDir:
			li.WorkDir = expandWinEnv(s)
		case lnkHasArguments:
			li.Args = s
		}
	}
	// ExtraData (環境変数のリンク先だけを使う)
	var envPath string
	for off+8 <= len(b) {
		size := int(binary.LittleEndian.Uint32(b[off : off+4]))
		if size < 8 || off+size > len(b) {
			break
		}
		sig := binary.LittleEndian.Uint32(b[off+4 : off+8])
		if sig == lnkEnvBlockSig && size >= 0x314 {
			blk := b[off : off+size]
			if s := decodeUTF16LE(blk[8+260 : 8+260+520]); s != "" {
				envPath = s
			} else {
				envPath = decodeANSI(cutNUL(blk[8 : 8+260]))
			}
		}
		off += size
	}

	switch {
	case flags&lnkHasExpString != 0 && envPath != "":
		li.Target = expandWinEnv(envPath)
	case localPath != "":
		li.Target = localPath
	case netPath != "":
		li.Target = netPath
	case relPath != "" && lnkDir != "":
		li.Target = joinWinRel(lnkDir, relPath)
	default:
		li.Special = hasIDList
	}
	return li, nil
}

// parseLinkInfo は LinkInfo からローカルのパスと、ネットワークのパスを読む
func parseLinkInfo(l []byte) (local, network string) {
	hdr := int(binary.LittleEndian.Uint32(l[4:8]))
	fl := binary.LittleEndian.Uint32(l[8:12])
	u32 := func(at int) int {
		if at+4 > len(l) {
			return 0
		}
		return int(binary.LittleEndian.Uint32(l[at : at+4]))
	}
	ansiAt := func(o int) string {
		if o <= 0 || o >= len(l) {
			return ""
		}
		return decodeANSI(cutNUL(l[o:]))
	}
	uniAt := func(o int) string {
		if o <= 0 || o >= len(l) {
			return ""
		}
		return decodeUTF16LE(l[o:])
	}
	suffix := ansiAt(u32(24))
	if hdr >= 0x24 {
		if s := uniAt(u32(32)); s != "" {
			suffix = s
		}
	}
	if fl&0x01 != 0 { // VolumeIDAndLocalBasePath
		base := ansiAt(u32(16))
		if hdr >= 0x24 {
			if s := uniAt(u32(28)); s != "" {
				base = s
			}
		}
		if base != "" {
			local = joinWinSuffix(base, suffix)
		}
	}
	if fl&0x02 != 0 { // CommonNetworkRelativeLinkAndPathSuffix
		o := u32(20)
		if o > 0 && o+20 <= len(l) {
			c := l[o:]
			cfl := binary.LittleEndian.Uint32(c[4:8])
			netOff := int(binary.LittleEndian.Uint32(c[8:12]))
			devOff := int(binary.LittleEndian.Uint32(c[12:16]))
			str := func(at int) string {
				if at <= 0 || at >= len(c) {
					return ""
				}
				return decodeANSI(cutNUL(c[at:]))
			}
			ustr := func(at int) string {
				if at <= 0 || at >= len(c) {
					return ""
				}
				return decodeUTF16LE(c[at:])
			}
			netName := str(netOff)
			devName := ""
			if cfl&0x01 != 0 {
				devName = str(devOff)
			}
			if netOff > 0x14 && len(c) >= 28 {
				if s := ustr(int(binary.LittleEndian.Uint32(c[20:24]))); s != "" {
					netName = s
				}
				if cfl&0x01 != 0 {
					if s := ustr(int(binary.LittleEndian.Uint32(c[24:28]))); s != "" {
						devName = s
					}
				}
			}
			// 割り当てたドライブ (Z:) がこの PC にあればそれ、無ければ UNC
			if devName != "" && driveExists(devName) {
				network = joinWinSuffix(devName+`\`, suffix)
			} else if netName != "" {
				network = joinWinSuffix(netName, suffix)
			}
		}
	}
	return local, network
}

// driveExists はドライブ (例 "Z:") がこの PC にあるか (Windows のときだけ確かめる)
var driveExists = func(dev string) bool {
	if runtime.GOOS != "windows" {
		return false
	}
	_, err := os.Stat(strings.TrimRight(dev, `\`) + `\`)
	return err == nil
}

func joinWinSuffix(base, suffix string) string {
	if suffix == "" {
		return base
	}
	if strings.HasSuffix(base, `\`) {
		return base + suffix
	}
	return base + `\` + suffix
}

// joinWinRel は .lnk のフォルダと相対パス (.\x・..\x) をつなぐ
func joinWinRel(dir, rel string) string {
	rel = strings.ReplaceAll(rel, `\`, "/")
	p := filepath.ToSlash(filepath.Join(filepath.FromSlash(strings.ReplaceAll(dir, `\`, "/")), filepath.FromSlash(rel)))
	return strings.ReplaceAll(p, "/", `\`)
}

func cutNUL(b []byte) []byte {
	if i := bytes.IndexByte(b, 0); i >= 0 {
		return b[:i]
	}
	return b
}

// decodeUTF16LE は NUL で終わる (または末尾までの) UTF-16LE を読む
func decodeUTF16LE(b []byte) string {
	var u []uint16
	for i := 0; i+1 < len(b); i += 2 {
		v := binary.LittleEndian.Uint16(b[i : i+2])
		if v == 0 {
			break
		}
		u = append(u, v)
	}
	return string(utf16.Decode(u))
}

// decodeANSI は ANSI (日本語の Windows では cp932) の文字列を読む
func decodeANSI(b []byte) string {
	s, err := japanese.ShiftJIS.NewDecoder().Bytes(b)
	if err != nil {
		return string(b)
	}
	return string(s)
}

// expandWinEnv は %VAR% を環境変数で展開する (無い変数はそのまま残す)
func expandWinEnv(s string) string {
	if !strings.Contains(s, "%") {
		return s
	}
	var b strings.Builder
	for {
		i := strings.IndexByte(s, '%')
		if i < 0 {
			break
		}
		j := strings.IndexByte(s[i+1:], '%')
		if j < 0 {
			break
		}
		name := s[i+1 : i+1+j]
		b.WriteString(s[:i])
		if v, ok := lookupEnvFold(name); ok && name != "" {
			b.WriteString(v)
		} else {
			b.WriteString(s[i : i+2+j])
		}
		s = s[i+2+j:]
	}
	b.WriteString(s)
	return b.String()
}

// lookupEnvFold は環境変数を大文字小文字を区別せずに引く (Windows の %VAR% と同じ)
func lookupEnvFold(name string) (string, bool) {
	if v, ok := os.LookupEnv(name); ok {
		return v, true
	}
	for _, kv := range os.Environ() {
		if k, v, ok := strings.Cut(kv, "="); ok && strings.EqualFold(k, name) {
			return v, true
		}
	}
	return "", false
}

// parseWinShellLnkTarget は .lnk のリンク先のパスだけを返す (最近使ったファイルの一覧用)。読めなければ空
func parseWinShellLnkTarget(b []byte) string {
	li, err := parseLnk(b, "")
	if err != nil {
		return ""
	}
	return li.Target
}

// isLnkFile は Windows のショートカット (.lnk) か
func isLnkFile(name string) bool { return strings.EqualFold(filepath.Ext(name), ".lnk") }

// lnkTargetLocal は .lnk のリンク先 (Windows の形) を、このファイラーで開けるローカルのパスにする。
// Windows ではそのまま、WSL では C:\… を /mnt/c/… に読み替える。ほかの OS では開けない (ok=false と理由)
func lnkTargetLocal(target string) (string, bool, string) {
	if target == "" {
		return "", false, "リンク先を読めない"
	}
	switch {
	case runtime.GOOS == "windows":
		return normalizeWorkItemPath("local", target), true, ""
	case isWSLRuntime():
		if len(target) >= 2 && target[1] == ':' {
			d := strings.ToLower(target[:1])
			rest := strings.ReplaceAll(strings.TrimLeft(target[2:], `\/`), `\`, "/")
			return strings.TrimRight("/mnt/"+d+"/"+rest, "/"), true, ""
		}
		return "", false, "WSL ではネットワークのリンク先を辿れない: " + target
	}
	return "", false, "Windows のショートカットのリンク先は、この OS では開けない: " + target
}

// isWSLRuntime は WSL の Linux の中で動いているか
func isWSLRuntime() bool {
	if runtime.GOOS != "linux" {
		return false
	}
	if os.Getenv("WSL_DISTRO_NAME") != "" {
		return true
	}
	_, err := os.Stat("/proc/sys/fs/binfmt_misc/WSLInterop")
	return err == nil
}
