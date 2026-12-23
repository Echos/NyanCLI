//go:build !windows

package main

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"
)

func runTrashTool(name string, args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return managedRun(exec.CommandContext(ctx, name, args...))
}

func moveToTrash(paths []string) error {
	for _, p := range paths {
		if err := moveOneToTrash(p); err != nil {
			return err
		}
	}
	return nil
}

func moveOneToTrash(p string) error {
	if runtime.GOOS == "darwin" {
		if _, err := exec.LookPath("trash"); err == nil {
			return runTrashTool("trash", p)
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		dstDir := filepath.Join(home, ".Trash")
		_ = os.MkdirAll(dstDir, 0o755)
		dst := uniqueTrashName(dstDir, filepath.Base(p))
		return os.Rename(p, dst)
	}
	if _, err := exec.LookPath("gio"); err == nil {
		if err := runTrashTool("gio", "trash", p); err == nil {
			return nil
		}
	}
	if _, err := exec.LookPath("trash-put"); err == nil {
		if err := runTrashTool("trash-put", p); err == nil {
			return nil
		}
	}
	// FreeDesktop.org Trash 仕様フォールバック (~/.local/share/Trash)
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	trashDir := filepath.Join(home, ".local", "share", "Trash")
	filesDir := filepath.Join(trashDir, "files")
	infoDir := filepath.Join(trashDir, "info")
	if err := os.MkdirAll(filesDir, 0o755); err != nil {
		return err
	}
	if err := os.MkdirAll(infoDir, 0o755); err != nil {
		return err
	}
	dst := uniqueTrashName(filesDir, filepath.Base(p))
	base := filepath.Base(dst)
	if err := os.Rename(p, dst); err != nil {
		return err
	}
	abs, _ := filepath.Abs(p)
	info := fmt.Sprintf("[Trash Info]\nPath=%s\nDeletionDate=%s\n", url.PathEscape(abs), time.Now().Format("2006-01-02T15:04:05"))
	_ = os.WriteFile(filepath.Join(infoDir, base+".trashinfo"), []byte(info), 0o644)
	return nil
}

func uniqueTrashName(dir, base string) string {
	dst := filepath.Join(dir, base)
	if _, err := os.Lstat(dst); os.IsNotExist(err) {
		return dst
	}
	ext := filepath.Ext(base)
	stem := base[:len(base)-len(ext)]
	for i := 1; i < 10000; i++ {
		cand := filepath.Join(dir, fmt.Sprintf("%s_%d%s", stem, i, ext))
		if _, err := os.Lstat(cand); os.IsNotExist(err) {
			return cand
		}
	}
	return dst
}

func openTrashFolder() error {
	if runtime.GOOS == "darwin" {
		home, _ := os.UserHomeDir()
		return exec.Command("open", filepath.Join(home, ".Trash")).Start()
	}
	home, _ := os.UserHomeDir()
	p := filepath.Join(home, ".local", "share", "Trash", "files")
	if _, err := exec.LookPath("xdg-open"); err == nil {
		return exec.Command("xdg-open", p).Start()
	}
	return fmt.Errorf("xdg-open が見つからない")
}

func emptyTrash() error {
	if runtime.GOOS == "darwin" {
		if err := runTrashTool("osascript", "-e", `tell application "Finder" to empty trash`); err == nil {
			return nil
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		return clearDirContents(filepath.Join(home, ".Trash"))
	}
	if _, err := exec.LookPath("gio"); err == nil {
		_ = runTrashTool("gio", "trash", "--empty")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	trashDir := filepath.Join(home, ".local", "share", "Trash")
	for _, sub := range []string{"files", "info", "expunged"} {
		if err := clearDirContents(filepath.Join(trashDir, sub)); err != nil {
			return err
		}
	}
	return nil
}

func clearDirContents(dir string) error {
	ents, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, e := range ents {
		if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
			return err
		}
	}
	return nil
}
