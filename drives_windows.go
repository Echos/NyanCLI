//go:build windows

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

type DriveInfo struct {
	Root  string // 例: "C:/"
	Label string // ボリュームラベル
	Free  uint64
	Total uint64
	IsWSL bool
}

var (
	kernel32DLL         = syscall.NewLazyDLL("kernel32.dll")
	procGetLogicalDrive = kernel32DLL.NewProc("GetLogicalDrives")
	procGetDiskFreeEx   = kernel32DLL.NewProc("GetDiskFreeSpaceExW")
	procGetVolumeInfoW  = kernel32DLL.NewProc("GetVolumeInformationW")
)

func getDiskFreeSpace(path string) (free, total uint64, ok bool) {
	np := nativePath("windows", path)
	if len(np) >= 2 && np[1] == ':' {
		np = np[:2] + `\`
	}
	p, err := syscall.UTF16PtrFromString(np)
	if err != nil {
		return 0, 0, false
	}
	var avail, tot, totFree uint64
	r, _, _ := procGetDiskFreeEx.Call(
		uintptr(unsafe.Pointer(p)),
		uintptr(unsafe.Pointer(&avail)),
		uintptr(unsafe.Pointer(&tot)),
		uintptr(unsafe.Pointer(&totFree)),
	)
	if r == 0 || tot == 0 {
		return 0, 0, false
	}
	return avail, tot, true
}

func listDrives() []DriveInfo {
	var out []DriveInfo
	mask, _, _ := procGetLogicalDrive.Call()
	for i := 0; i < 26; i++ {
		if mask&(1<<uint(i)) == 0 {
			continue
		}
		letter := string(rune('A' + i))
		rootWin := letter + `:\`
		rootSlash := letter + ":/"
		var label string
		volBuf := make([]uint16, 260)
		pRoot, _ := syscall.UTF16PtrFromString(rootWin)
		r, _, _ := procGetVolumeInfoW.Call(
			uintptr(unsafe.Pointer(pRoot)),
			uintptr(unsafe.Pointer(&volBuf[0])),
			uintptr(len(volBuf)),
			0, 0, 0, 0, 0,
		)
		if r != 0 {
			label = syscall.UTF16ToString(volBuf)
		}
		free, total, _ := getDiskFreeSpace(rootSlash)
		out = append(out, DriveInfo{
			Root:  rootSlash,
			Label: label,
			Free:  free,
			Total: total,
		})
	}
	// WSL ディストリビューション (\\wsl.localhost\*) があれば列挙
	if ents, err := os.ReadDir(`\\wsl.localhost`); err == nil {
		for _, e := range ents {
			if e.IsDir() {
				out = append(out, DriveInfo{
					Root:  "//wsl.localhost/" + e.Name() + "/",
					Label: "WSL: " + e.Name(),
					IsWSL: true,
				})
			}
		}
	} else {
		// ReadDir が UNC ルートに対応しない場合でも環境変数から推測せず、既知のホームパスがあれば案内
		if _, err := os.Stat(filepath.Clean(`\\wsl.localhost\Ubuntu`)); err == nil {
			out = append(out, DriveInfo{Root: "//wsl.localhost/Ubuntu/", Label: "WSL: Ubuntu", IsWSL: true})
		}
	}
	return out
}

func formatDriveFree(path string) string {
	free, total, ok := getDiskFreeSpace(path)
	if !ok {
		return ""
	}
	pct := int(free * 100 / total)
	drive := ""
	if len(path) >= 2 && path[1] == ':' {
		drive = strings.ToUpper(path[:2]) + " "
	}
	return fmt.Sprintf("%s%s Free (%d%%)", drive, humanSize(int64(free)), pct)
}
