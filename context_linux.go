//go:build linux

package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

func isLinuxWSL() bool {
	if os.Getenv("WSL_DISTRO_NAME") != "" {
		return true
	}
	b, err := os.ReadFile("/proc/version")
	if err != nil {
		return false
	}
	s := strings.ToLower(string(b))
	return strings.Contains(s, "microsoft") || strings.Contains(s, "wsl")
}

func probeLinuxMimeAndApps(p string) (mime string, apps []string) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if have("xdg-mime") {
		out, err := managedOutput(exec.CommandContext(ctx, "xdg-mime", "query", "filetype", p))
		if err == nil {
			mime = strings.TrimSpace(string(out))
		}
		if mime != "" {
			defOut, err := managedOutput(exec.CommandContext(ctx, "xdg-mime", "query", "default", mime))
			if err == nil {
				defApp := strings.TrimSpace(string(defOut))
				if defApp != "" {
					apps = append(apps, defApp)
				}
			}
		}
	}
	if have("gio") && mime != "" {
		out, err := managedOutput(exec.CommandContext(ctx, "gio", "mime", mime))
		if err == nil {
			seen := map[string]bool{}
			for _, a := range apps {
				seen[a] = true
			}
			for _, line := range strings.Split(string(out), "\n") {
				line = strings.TrimSpace(line)
				if strings.HasSuffix(line, ".desktop") && !strings.Contains(line, " ") && !seen[line] {
					seen[line] = true
					apps = append(apps, line)
					if len(apps) >= 5 {
						break
					}
				}
			}
		}
	}
	return mime, apps
}

func toWSLWinPath(p string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := managedOutput(exec.CommandContext(ctx, "wslpath", "-w", p))
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

func openNativeShellMenu(paths []string) (shellContextOutcome, error) {
	mime, apps := "", []string(nil)
	if len(paths) > 0 {
		mime, apps = probeLinuxMimeAndApps(paths[0])
	}
	actions := buildOSShellActions("linux", paths, have, isLinuxWSL(), apps, mime)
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
	case "wsl_reveal":
		wp, werr := toWSLWinPath(first)
		if werr != nil {
			return "", "", false, fmt.Errorf("wslpath 変換失敗: %w", werr)
		}
		cmd := exec.Command("explorer.exe", `/select,`+wp)
		_ = cmd.Start()
		return "Windows エクスプローラで表示: " + wp, "", false, nil

	case "wsl_open":
		wp, werr := toWSLWinPath(first)
		if werr != nil {
			return "", "", false, fmt.Errorf("wslpath 変換失敗: %w", werr)
		}
		cmd := exec.Command("explorer.exe", wp)
		_ = cmd.Start()
		return "Windows 側で開いた: " + wp, "", false, nil

	case "open":
		var cmd *exec.Cmd
		if have("xdg-open") {
			cmd = exec.Command("xdg-open", first)
		} else {
			cmd = exec.Command("gio", "open", first)
		}
		detachGUI(cmd)
		if err := cmd.Start(); err != nil {
			return "", "", false, err
		}
		return "既定アプリで開いた: " + filepath.Base(first), "", false, nil

	case "open_app":
		var cmd *exec.Cmd
		if have("gtk-launch") {
			cmd = exec.Command("gtk-launch", act.AppName, first)
		} else if have("gio") {
			cmd = exec.Command("gio", "launch", act.AppName, first)
		} else {
			return "", "", false, fmt.Errorf("gtk-launch / gio が見つかりません")
		}
		detachGUI(cmd)
		if err := cmd.Start(); err != nil {
			return "", "", false, err
		}
		return fmt.Sprintf("%s で開いた: %s", act.AppName, filepath.Base(first)), "", false, nil

	case "reveal":
		if have("dbus-send") {
			uri := "file://" + filepath.ToSlash(first)
			err := exec.Command(
				"dbus-send", "--session", "--dest=org.freedesktop.FileManager1",
				"--type=method_call", "/org/freedesktop/FileManager1",
				"org.freedesktop.FileManager1.ShowItems",
				"array:string:"+uri, "string:",
			).Run()
			if err == nil {
				return "ファイルマネージャーで選択表示: " + filepath.Base(first), "", false, nil
			}
		}
		parent := filepath.Dir(first)
		var cmd *exec.Cmd
		if have("xdg-open") {
			cmd = exec.Command("xdg-open", parent)
		} else {
			cmd = exec.Command("gio", "open", parent)
		}
		detachGUI(cmd)
		if err := cmd.Start(); err != nil {
			return "", "", false, err
		}
		return "親フォルダを開いた: " + parent, "", false, nil

	case "trash":
		if have("gio") {
			args := append([]string{"trash"}, act.Paths...)
			var errb bytes.Buffer
			c := exec.Command("gio", args...)
			c.Stderr = &errb
			if err := c.Run(); err != nil {
				return "", "", false, errorsOrStderr(err, errb.String())
			}
			return fmt.Sprintf("gio trash でゴミ箱へ移動 (%d件)", len(act.Paths)), "", true, nil
		}
		if err := moveToTrash(act.Paths); err != nil {
			return "", "", false, err
		}
		return fmt.Sprintf("ゴミ箱へ移動 (%d件)", len(act.Paths)), "", true, nil

	case "info":
		infoStr := formatLocalFileInfo(first)
		if have("xdg-mime") {
			if out, err := exec.Command("xdg-mime", "query", "filetype", first).Output(); err == nil {
				if mt := strings.TrimSpace(string(out)); mt != "" {
					infoStr += " | MIME: " + mt
				}
			}
		}
		return infoStr, infoStr, false, nil
	}
	return "", "", false, fmt.Errorf("未対応の Linux アクション: %s", act.ID)
}

func errorsOrStderr(err error, stderr string) error {
	s := strings.TrimSpace(stderr)
	if s == "" {
		return err
	}
	return fmt.Errorf("%v: %s", err, s)
}
