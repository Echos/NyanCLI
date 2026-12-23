//go:build darwin

package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

func discoverMacApps(limit int) []string {
	dirs := []string{"/Applications", "/System/Applications"}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		dirs = append(dirs, filepath.Join(home, "Applications"))
	}
	seen := map[string]bool{}
	var out []string
	for _, d := range dirs {
		ents, err := os.ReadDir(d)
		if err != nil {
			continue
		}
		for _, e := range ents {
			name := e.Name()
			if !strings.HasSuffix(name, ".app") {
				continue
			}
			app := strings.TrimSuffix(name, ".app")
			if !seen[app] {
				seen[app] = true
				out = append(out, app)
			}
		}
	}
	sort.Strings(out)
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

func openNativeShellMenu(paths []string) (shellContextOutcome, error) {
	apps := discoverMacApps(6)
	actions := buildOSShellActions("darwin", paths, have, false, apps, "")
	return shellContextOutcome{
		Handled: false,
		Actions: actions,
		Targets: paths,
	}, nil
}

func execOSShellAction(act osShellAction) (status string, info string, reload bool, err error) {
	if len(act.Paths) == 0 {
		return "", "", false, fmt.Errorf("対象パスがありません")
	}
	first := act.Paths[0]
	switch act.ID {
	case "open":
		for _, p := range act.Paths {
			cmd := exec.Command("open", p)
			detachGUI(cmd)
			if err := cmd.Start(); err != nil {
				return "", "", false, err
			}
		}
		return "open で開いた: " + filepath.Base(first), "", false, nil

	case "open_app":
		args := append([]string{"-a", act.AppName}, act.Paths...)
		cmd := exec.Command("open", args...)
		detachGUI(cmd)
		if err := cmd.Start(); err != nil {
			return "", "", false, err
		}
		return fmt.Sprintf("%s で開いた: %s", act.AppName, filepath.Base(first)), "", false, nil

	case "reveal":
		cmd := exec.Command("open", "-R", first)
		detachGUI(cmd)
		if err := cmd.Start(); err != nil {
			return "", "", false, err
		}
		return "Finder で表示: " + filepath.Base(first), "", false, nil

	case "quicklook":
		args := append([]string{"-p"}, act.Paths...)
		cmd := exec.Command("qlmanage", args...)
		detachGUI(cmd)
		if err := cmd.Start(); err != nil {
			return "", "", false, err
		}
		return "Quick Look 起動: " + filepath.Base(first), "", false, nil

	case "trash":
		if err := moveToTrash(act.Paths); err != nil {
			return "", "", false, err
		}
		return fmt.Sprintf("ゴミ箱へ移動 (%d件)", len(act.Paths)), "", true, nil

	case "info":
		// Finder の「情報を見る」を開きつつ端末にもファイル情報を返す
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		script := fmt.Sprintf(`tell application "Finder" to open information window of (POSIX file %q as alias)`, first)
		if err := exec.CommandContext(ctx, "osascript", "-e", script).Run(); err != nil {
			return formatLocalFileInfo(first), "", false, nil
		}
		return "Finder 情報ウィンドウを開いた: " + filepath.Base(first), formatLocalFileInfo(first), false, nil
	}
	return "", "", false, fmt.Errorf("未対応の macOS アクション: %s", act.ID)
}
