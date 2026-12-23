//go:build !windows && !darwin && !linux

package main

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"runtime"
)

func openNativeShellMenu(paths []string) (shellContextOutcome, error) {
	actions := buildOSShellActions(runtime.GOOS, paths, have, false, nil, "")
	return shellContextOutcome{
		Handled: false,
		Actions: actions,
		Targets: paths,
	}, nil
}

func execOSShellAction(act osShellAction) (string, string, bool, error) {
	if len(act.Paths) == 0 {
		return "", "", false, fmt.Errorf("対象パスがありません")
	}
	first := act.Paths[0]
	switch act.ID {
	case "open":
		if have("xdg-open") {
			c := exec.Command("xdg-open", first)
			if err := c.Start(); err != nil {
				return "", "", false, err
			}
			return "xdg-open で開いた: " + filepath.Base(first), "", false, nil
		}
		return "", "", false, fmt.Errorf("この OS (%s) で開くコマンドが見つかりません", runtime.GOOS)
	case "info":
		info := formatLocalFileInfo(first)
		return info, info, false, nil
	}
	return "", "", false, fmt.Errorf("未対応のアクション: %s", act.ID)
}
