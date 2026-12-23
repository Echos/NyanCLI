package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

func exists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && !fi.IsDir()
}

// findSSH はリモートのファイルを読む ssh を探す。順に: 環境変数 NYANCLI_SSH_DIR の ssh、
// (Windows) Win32-OpenSSH の既定の場所・Windows 標準の OpenSSH、PATH の ssh
func findSSH() string {
	name := "ssh"
	if runtime.GOOS == "windows" {
		name = "ssh.exe"
	}
	var dirs []string
	if d := os.Getenv("NYANCLI_SSH_DIR"); d != "" {
		dirs = append(dirs, d)
	}
	if runtime.GOOS == "windows" {
		for _, env := range []string{"ProgramW6432", "ProgramFiles"} {
			if b := os.Getenv(env); b != "" {
				dirs = append(dirs, filepath.Join(b, "OpenSSH-Win64"))
			}
		}
	}
	if runtime.GOOS == "windows" {
		// Windows 標準の OpenSSH。PATH の先頭に Git for Windows の ssh が来る環境では、こちらのほうが ssh-agent (Windows のサービス) を使える
		if r := os.Getenv("SystemRoot"); r != "" {
			dirs = append(dirs, filepath.Join(r, "System32", "OpenSSH"))
		}
	}
	for _, d := range dirs {
		if p := filepath.Join(d, name); exists(p) {
			return p
		}
	}
	if p, err := exec.LookPath("ssh"); err == nil {
		return p
	}
	return "ssh"
}
