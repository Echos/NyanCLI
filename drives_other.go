//go:build !windows

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
)

type DriveInfo struct {
	Root  string
	Label string
	Free  uint64
	Total uint64
	IsWSL bool
}

func getDiskFreeSpace(path string) (free, total uint64, ok bool) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil || st.Blocks == 0 {
		return 0, 0, false
	}
	bsize := uint64(st.Bsize)
	return st.Bavail * bsize, st.Blocks * bsize, true
}

func listDrives() []DriveInfo {
	cands := []struct {
		path, label string
	}{
		{"/", "Root"},
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		cands = append(cands, struct{ path, label string }{home, "Home"})
	}
	if runtime.GOOS == "darwin" {
		if ents, err := os.ReadDir("/Volumes"); err == nil {
			for _, e := range ents {
				if e.IsDir() {
					cands = append(cands, struct{ path, label string }{filepath.Join("/Volumes", e.Name()), e.Name()})
				}
			}
		}
	} else {
		for _, base := range []string{"/mnt", "/media"} {
			if ents, err := os.ReadDir(base); err == nil {
				for _, e := range ents {
					if e.IsDir() {
						cands = append(cands, struct{ path, label string }{filepath.Join(base, e.Name()), e.Name()})
					}
				}
			}
		}
	}
	var out []DriveInfo
	for _, c := range cands {
		free, total, _ := getDiskFreeSpace(c.path)
		out = append(out, DriveInfo{Root: c.path, Label: c.label, Free: free, Total: total})
	}
	return out
}

func formatDriveFree(path string) string {
	free, total, ok := getDiskFreeSpace(path)
	if !ok {
		return ""
	}
	pct := int(free * 100 / total)
	return fmt.Sprintf("%s Free (%d%%)", humanSize(int64(free)), pct)
}
