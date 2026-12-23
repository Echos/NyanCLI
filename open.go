package main

// OS が決めるアプリでファイルを開く・フォルダを開く・パスをクリップボードにコピーする。
// Windows は explorer、macOS は open、Linux は xdg-open (WSL では wslview や explorer.exe)

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"runtime"
	"strings"
	"time"
	"unicode/utf16"
)

// openSpec は起動するコマンド。raw は Windows でコマンドラインを自分で組むとき (空なら name と args から作る)
type openSpec struct {
	name string
	args []string
	raw  string
	dir  string
}

func (s openSpec) String() string {
	if s.raw != "" {
		return s.raw
	}
	return strings.Join(append([]string{s.name}, s.args...), " ")
}

func nativePath(goos, p string) string {
	if goos == "windows" {
		return strings.ReplaceAll(p, "/", `\`)
	}
	return p
}

// openSpecFor は、path を OS の既定のアプリで開く (reveal ならフォルダを開いてそのファイルを選ぶ) コマンドを決める。
// have は PATH にコマンドがあるかの判定 (テストで差し替える)
func openSpecFor(goos, p string, reveal, isDir bool, have func(string) bool) (openSpec, error) {
	np := nativePath(goos, p)
	switch goos {
	case "windows":
		// cmd の start ではなく explorer を使う (パスの & や ^ を cmd に解釈されない)。
		// explorer は成功しても終了コード 1 を返すことがあるので、終了コードは見ない (openLocal 参照)
		if reveal && !isDir {
			return openSpec{name: "explorer.exe", raw: `explorer.exe /select,"` + np + `"`}, nil
		}
		return openSpec{name: "explorer.exe", args: []string{np}}, nil
	case "darwin":
		if reveal && !isDir {
			return openSpec{name: "open", args: []string{"-R", np}}, nil
		}
		return openSpec{name: "open", args: []string{np}}, nil
	}
	target := np
	if reveal && !isDir {
		target = path.Dir(np)
	}
	for _, c := range [][]string{{"xdg-open"}, {"gio", "open"}, {"wslview"}} {
		if have(c[0]) {
			return openSpec{name: c[0], args: append(c[1:], target)}, nil
		}
	}
	return openSpec{}, errors.New("開くコマンドが無い (xdg-open・gio・wslview のどれかを入れる)")
}

func have(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}

// openLocal はこの PC のファイル・フォルダを OS のアプリで開く。アプリの終了は待たない。
// 起動に失敗してすぐ終わったときだけエラーにする (explorer は成功しても終了コード 1 のことがあるので除く)
func openLocal(p string, reveal, isDir bool) (string, error) {
	spec, err := openSpecFor(runtime.GOOS, p, reveal, isDir, have)
	if err != nil {
		return "", err
	}
	cmd := exec.Command(spec.name, spec.args...)
	detachGUI(cmd)
	if spec.raw != "" {
		rawCmdLine(cmd, spec.raw)
	}
	var errb bytes.Buffer
	cmd.Stderr = &errb
	if err := cmd.Start(); err != nil {
		return spec.String(), err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil && spec.name != "explorer.exe" {
			return spec.String(), errors.New(errText(err, strings.TrimSpace(errb.String())))
		}
	case <-time.After(1500 * time.Millisecond):
		// まだ動いている (アプリが立ち上がった)。待たずに戻す
	}
	return spec.String(), nil
}

// clipSpec はパスをクリップボードに入れるコマンドと、渡す入力 (標準入力)
func clipSpec(goos, text string, have func(string) bool, wsl bool) (openSpec, []byte, error) {
	switch {
	case goos == "windows" || (goos == "linux" && wsl && have("clip.exe")):
		// clip.exe は BOM 付きの UTF-16 なら日本語も正しく入る
		u := utf16.Encode([]rune(text))
		b := []byte{0xff, 0xfe}
		for _, c := range u {
			b = append(b, byte(c), byte(c>>8))
		}
		return openSpec{name: "clip.exe"}, b, nil
	case goos == "darwin":
		return openSpec{name: "pbcopy"}, []byte(text), nil
	}
	for _, c := range [][]string{{"wl-copy"}, {"xclip", "-selection", "clipboard"}, {"xsel", "--clipboard", "--input"}} {
		if have(c[0]) {
			return openSpec{name: c[0], args: c[1:]}, []byte(text), nil
		}
	}
	return openSpec{}, nil, errors.New("クリップボードのコマンドが無い (wl-copy・xclip・xsel のどれかを入れる)")
}

func copyToClipboard(text string) error {
	spec, input, err := clipSpec(runtime.GOOS, text, have, os.Getenv("WSL_DISTRO_NAME") != "")
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, spec.name, spec.args...)
	cmd.Stdin = bytes.NewReader(input)
	cmd.Env = append(os.Environ(), "LC_CTYPE=UTF-8")
	var errb bytes.Buffer
	cmd.Stderr = &errb
	if err := managedRun(cmd); err != nil {
		return errors.New(errText(err, strings.TrimSpace(errb.String())))
	}
	return nil
}

func fileExists(p string) bool {
	if p == "" {
		return false
	}
	_, err := os.Stat(p)
	return err == nil
}

// splitCommandLine はエディタ指定文字列 (例: "emacs -nw" や `"C:/Program Files/ed.exe" --wait`) を実行名と引数に分ける。
func splitCommandLine(s string) []string {
	var out []string
	var cur strings.Builder
	inToken := false
	var quote rune
	runes := []rune(s)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		if quote != 0 {
			if r == quote {
				quote = 0
				continue
			}
			if r == '\\' && quote == '"' && i+1 < len(runes) && (runes[i+1] == '"' || runes[i+1] == '\\') {
				i++
				cur.WriteRune(runes[i])
				continue
			}
			cur.WriteRune(r)
			continue
		}
		switch r {
		case '"', '\'':
			quote = r
			inToken = true
		case ' ', '\t', '\r', '\n':
			if inToken {
				out = append(out, cur.String())
				cur.Reset()
				inToken = false
			}
		default:
			cur.WriteRune(r)
			inToken = true
		}
	}
	if inToken || cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

// resolveEditorCommand は NYANCLI_EDITOR -> text_editor -> VISUAL -> EDITOR -> nvim -> OS既定 の順でエディタを決める。
func resolveEditorCommand(ext ExternalConfig, getenv func(string) string, haveFn, existsFn func(string) bool, goos string) (string, string) {
	if getenv != nil {
		if v := strings.TrimSpace(getenv("NYANCLI_EDITOR")); v != "" {
			return v, "NYANCLI_EDITOR"
		}
	}
	if v := strings.TrimSpace(ext.TextEditor); v != "" {
		return v, "text_editor"
	}
	if getenv != nil {
		if v := strings.TrimSpace(getenv("VISUAL")); v != "" {
			return v, "VISUAL"
		}
		if v := strings.TrimSpace(getenv("EDITOR")); v != "" {
			return v, "EDITOR"
		}
	}
	if haveFn != nil && haveFn("nvim") {
		return "nvim", "nvim"
	}
	if goos == "windows" {
		for _, cand := range []string{
			`C:\Program Files\Neovim\bin\nvim.exe`,
			`C:\Program Files\Neovim\bin\nvim-qt.exe`,
		} {
			if existsFn != nil && existsFn(cand) {
				return cand, "os"
			}
		}
		return "notepad.exe", "os"
	}
	for _, cand := range []string{"vim", "vi", "nano"} {
		if haveFn != nil && haveFn(cand) {
			return cand, "os"
		}
	}
	return "vim", "os"
}

// isTerminalEditor はエディタが端末内で動く (tea.ExecProcess を使う) かを判定する。
func isTerminalEditor(prog string, args []string, explicit *bool) bool {
	if explicit != nil {
		return *explicit
	}
	base := strings.ToLower(filepathBase(prog))
	for _, ext := range []string{".exe", ".cmd", ".bat", ".com"} {
		base = strings.TrimSuffix(base, ext)
	}
	switch base {
	case "nvim-qt", "gvim", "vim-gtk", "vimx", "evim",
		"code", "code-insiders", "codium",
		"notepad", "notepad++", "sublime_text", "subl", "atom",
		"gedit", "kate", "mousepad", "xed", "kwrite", "textedit",
		"sakura", "hidemaru", "xyzzy", "open":
		return false
	case "emacs", "emacsclient":
		for _, a := range args {
			switch a {
			case "-nw", "--no-window-system", "-t", "--tty":
				return true
			}
		}
		return false
	case "nvim", "vim", "vi", "nano", "micro", "hx", "helix",
		"pico", "joe", "ne", "jed", "kak", "kakoune",
		"ed", "ex", "mcedit", "tilde", "mg":
		return true
	}
	return false
}

// resolveEditorSpec はエディタ起動仕様 (コマンド・引数・端末エディタかどうか) を組み立てる。
func resolveEditorSpec(ext ExternalConfig, p string, line int, getenv func(string) string, haveFn, existsFn func(string) bool, goos string) (openSpec, bool) {
	ed, _ := resolveEditorCommand(ext, getenv, haveFn, existsFn, goos)
	prog := ed
	var args []string
	if !(haveFn != nil && haveFn(ed)) && !(existsFn != nil && existsFn(ed)) {
		if parts := splitCommandLine(ed); len(parts) > 0 {
			prog = parts[0]
			args = append(args, parts[1:]...)
		}
	}

	np := nativePath(goos, p)
	base := strings.ToLower(filepathBase(prog))
	for _, suf := range []string{".exe", ".cmd", ".bat"} {
		base = strings.TrimSuffix(base, suf)
	}
	if line > 0 {
		switch base {
		case "vim", "nvim", "vi", "gvim", "nano", "micro", "less", "emacs", "emacsclient", "joe", "ne", "jed":
			args = append(args, fmt.Sprintf("+%d", line))
		}
	}
	if len(ext.TextEditorArgs) > 0 {
		for _, a := range ext.TextEditorArgs {
			if a == "$F" {
				args = append(args, np)
			} else {
				args = append(args, strings.ReplaceAll(a, "$F", np))
			}
		}
	} else {
		args = append(args, np)
	}
	spec := openSpec{name: prog, args: args}
	return spec, isTerminalEditor(prog, args, ext.TextEditorTerminal)
}

// openInEditor は設定された GUI テキストエディタを切り離して起動する。
func openInEditor(ext ExternalConfig, p string, line int) (string, error) {
	spec, _ := resolveEditorSpec(ext, p, line, os.Getenv, have, fileExists, runtime.GOOS)
	return launchDetachedEditor(spec)
}

func launchDetachedEditor(spec openSpec) (string, error) {
	cmd := exec.Command(spec.name, spec.args...)
	if spec.dir != "" {
		cmd.Dir = spec.dir
	}
	detachGUI(cmd)
	var errb bytes.Buffer
	cmd.Stderr = &errb
	if err := cmd.Start(); err != nil {
		return spec.String(), err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			return spec.name, errors.New(errText(err, strings.TrimSpace(errb.String())))
		}
	case <-time.After(800 * time.Millisecond):
	}
	return spec.String(), nil
}

func filepathBase(p string) string {
	p = strings.ReplaceAll(p, `\`, "/")
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		return p[i+1:]
	}
	return p
}
