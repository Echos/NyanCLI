//go:build !windows

package main

import (
	"context"
	"errors"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

func winClipboardSetFiles(paths []string, cut bool) error {
	return errors.New(winOnlyFeatureMsg)
}

func winClipboardGetFiles() (paths []string, isCut bool, err error) {
	return nil, false, errors.New(winOnlyFeatureMsg)
}

func winOpenPropertyDlg(path string) error {
	return errors.New(winOnlyFeatureMsg)
}

func winCreateShortcut(targetPath, lnkPath, workDir, desc string) error {
	return errors.New(winOnlyFeatureMsg)
}

func winCreateHardLink(newLinkPath, existingFilePath string) error {
	return errors.New(winOnlyFeatureMsg)
}

func markFileHiddenIfWindows(nativePath string) {}

func readTextFromClipboard() (string, error) {
	var cmds [][]string
	if runtime.GOOS == "darwin" {
		cmds = [][]string{{"pbpaste"}}
	} else {
		cmds = [][]string{{"wl-paste", "-n"}, {"xclip", "-o", "-selection", "clipboard"}, {"xsel", "-ob"}}
	}
	for _, spec := range cmds {
		if have(spec[0]) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			out, err := managedOutput(exec.CommandContext(ctx, spec[0], spec[1:]...))
			cancel()
			if err == nil {
				return strings.TrimRight(string(out), "\r\n"), nil
			}
		}
	}
	return "", nil
}
