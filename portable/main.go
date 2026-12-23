// NyanCLI のポータブル版 (展開するだけで使える配布物) を作る。リポジトリの直下で動かす。
//
//	go run ./portable [-out dist] [-targets windows/amd64,linux/amd64,...]
//	go run ./portable -licenses THIRD_PARTY_LICENSES.txt   (依存のライセンスの全文だけを書き出す)
//
// 対象ごとに次を作る
//   - windows: nyancli-gui.exe (GUI 版)・nyancli.exe (端末版) を zip に
//   - linux・darwin: nyancli (端末版) を tar.gz に (実行の許可を残すため)
//
// 中身: 実行ファイル・README.md (使い方と制限)・THIRD_PARTY_LICENSES.txt (依存のライセンスの全文)・
// nyancli-data/ (exe の横に置く設定と記録の置き場所。このフォルダがあると持ち運び用として動く)
//
// 依存のライセンスは、実際にリンクするパッケージのモジュール (go list -deps) から集める。
// ライセンスのファイルが見つからないモジュールがあれば、パッケージを作らずに止まる。
package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

//go:embed README.portable.md
var readmeTemplate string

//go:embed data-README.txt
var dataReadme string

const defaultTargets = "windows/amd64,windows/arm64,linux/amd64,linux/arm64,darwin/amd64,darwin/arm64"

// binary は 1 つの実行ファイルの作り方
type binary struct {
	name    string // 出力のファイル名 (.exe は付けない)
	tags    string // go build -tags
	ldflags string // -s -w に足すもの
	gui     bool
}

func binariesFor(goos string) []binary {
	bs := []binary{{name: "nyancli"}}
	if goos == "windows" {
		bs = append([]binary{{name: "nyancli-gui", tags: "gui,desktop,production", ldflags: "-H=windowsgui", gui: true}}, bs...)
	}
	return bs
}

func main() {
	src := flag.String("src", ".", "ソースのフォルダ")
	out := flag.String("out", "dist", "出力先のフォルダ")
	targets := flag.String("targets", defaultTargets, "作る対象 (GOOS/GOARCH をカンマ区切り)")
	keep := flag.Bool("keep", false, "まとめる前のフォルダを消さずに残す (中身の確認用)")
	licenses := flag.String("licenses", "", "全対象の依存のライセンスの全文をこのファイルに書いて終わる")
	flag.Parse()
	if *licenses != "" {
		if err := writeLicenses(*src, *targets, *licenses); err != nil {
			fmt.Fprintln(os.Stderr, "portable:", err)
			os.Exit(1)
		}
		return
	}
	if err := run(*src, *out, *targets, *keep); err != nil {
		fmt.Fprintln(os.Stderr, "portable:", err)
		os.Exit(1)
	}
}

// writeLicenses は targets のどれかに入る依存をまとめて、ライセンスの全文を dst に書く
func writeLicenses(src, targets, dst string) error {
	mods := map[string]module{}
	for _, t := range strings.Split(targets, ",") {
		goos, goarch, ok := strings.Cut(strings.TrimSpace(t), "/")
		if !ok {
			return fmt.Errorf("対象は GOOS/GOARCH の形で書く: %s", t)
		}
		for _, b := range binariesFor(goos) {
			if err := collectModules(src, []string{"GOOS=" + goos, "GOARCH=" + goarch, "CGO_ENABLED=0"}, b.tags, mods); err != nil {
				return err
			}
		}
	}
	txt, err := thirdParty(src, mods, true, strings.TrimSpace(goOut(src, nil, "env", "GOVERSION")))
	if err != nil {
		return err
	}
	return os.WriteFile(dst, []byte(txt), 0o644)
}

func run(src, out, targets string, keep bool) error {
	src, err := filepath.Abs(src)
	if err != nil {
		return err
	}
	out, err = filepath.Abs(out)
	if err != nil {
		return err
	}
	ver, err := readVersion(filepath.Join(src, "main.go"))
	if err != nil {
		return err
	}
	rev := gitRev(src)
	goVer := strings.TrimSpace(goOut(src, nil, "env", "GOVERSION"))
	if err := os.MkdirAll(out, 0o755); err != nil {
		return err
	}
	var made []string
	for _, t := range strings.Split(targets, ",") {
		t = strings.TrimSpace(t)
		if t == "" {
			continue
		}
		goos, goarch, ok := strings.Cut(t, "/")
		if !ok {
			return fmt.Errorf("対象は GOOS/GOARCH の形で書く: %s", t)
		}
		p, err := buildTarget(src, out, ver, rev, goVer, goos, goarch, keep)
		if err != nil {
			return fmt.Errorf("%s: %w", t, err)
		}
		made = append(made, p)
	}
	return writeSums(out, made)
}

func buildTarget(src, out, ver, rev, goVer, goos, goarch string, keep bool) (string, error) {
	name := fmt.Sprintf("nyancli-portable-%s-%s-%s", ver, goos, goarch)
	stage := filepath.Join(out, name)
	if err := os.RemoveAll(stage); err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Join(stage, "nyancli-data"), 0o755); err != nil {
		return "", err
	}
	env := []string{"GOOS=" + goos, "GOARCH=" + goarch, "CGO_ENABLED=0"}
	ext := ""
	if goos == "windows" {
		ext = ".exe"
	}
	mods := map[string]module{}
	var files []string
	gui := false
	for _, b := range binariesFor(goos) {
		exe := b.name + ext
		fmt.Fprintf(os.Stderr, "portable: %s/%s %s をビルドしています...\n", goos, goarch, exe)
		args := []string{"build", "-trimpath", "-ldflags", strings.TrimSpace("-s -w " + b.ldflags), "-o", filepath.Join(stage, exe)}
		if b.tags != "" {
			args = append(args, "-tags", b.tags)
		}
		args = append(args, ".")
		if err := goRun(src, env, args...); err != nil {
			return "", fmt.Errorf("%s のビルドに失敗: %w", exe, err)
		}
		if err := collectModules(src, env, b.tags, mods); err != nil {
			return "", err
		}
		files = append(files, exe)
		gui = gui || b.gui
	}
	lic, err := thirdParty(src, mods, gui, goVer)
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(stage, "THIRD_PARTY_LICENSES.txt"), []byte(lic), 0o644); err != nil {
		return "", err
	}
	readme := fillReadme(ver, rev, goVer, goos, goarch, files)
	if err := os.WriteFile(filepath.Join(stage, "README.md"), []byte(readme), 0o644); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(stage, "nyancli-data", "README.txt"), []byte(crlf(dataReadme, goos)), 0o644); err != nil {
		return "", err
	}
	var archive string
	if goos == "windows" {
		archive = filepath.Join(out, name+".zip")
		err = writeZip(archive, stage, name)
	} else {
		archive = filepath.Join(out, name+".tar.gz")
		err = writeTarGz(archive, stage, name)
	}
	if err != nil {
		return "", err
	}
	if !keep {
		_ = os.RemoveAll(stage)
	}
	fmt.Fprintf(os.Stderr, "portable: 作った: %s\n", archive)
	return archive, nil
}

// readVersion は main.go の const version を読む
func readVersion(mainGo string) (string, error) {
	b, err := os.ReadFile(mainGo)
	if err != nil {
		return "", err
	}
	m := regexp.MustCompile(`(?m)^const version = "([^"]+)"`).FindSubmatch(b)
	if m == nil {
		return "", fmt.Errorf("版が分からない (%s に const version が無い)", mainGo)
	}
	return string(m[1]), nil
}

// gitRev はソースのコミット (変更が残っていれば +dirty)。git が無ければ空
func gitRev(src string) string {
	rev := strings.TrimSpace(cmdOut(src, "git", "rev-parse", "--short", "HEAD"))
	if rev == "" {
		return ""
	}
	if strings.TrimSpace(cmdOut(src, "git", "status", "--porcelain", "--", ".")) != "" {
		rev += "+dirty"
	}
	return rev
}

func cmdOut(dir, name string, args ...string) string {
	c := exec.Command(name, args...)
	c.Dir = dir
	b, err := c.Output()
	if err != nil {
		return ""
	}
	return string(b)
}

func goOut(dir string, env []string, args ...string) string {
	c := exec.Command("go", args...)
	c.Dir = dir
	c.Env = append(os.Environ(), env...)
	b, _ := c.Output()
	return string(b)
}

func goRun(dir string, env []string, args ...string) error {
	c := exec.Command("go", args...)
	c.Dir = dir
	c.Env = append(os.Environ(), env...)
	c.Stdout, c.Stderr = os.Stderr, os.Stderr
	return c.Run()
}

// module は go list -json の Module
type module struct {
	Path    string
	Version string
	Dir     string
	Main    bool
	Replace *module
}

// collectModules は実際にリンクするパッケージのモジュールを mods に足す
func collectModules(src string, env []string, tags string, mods map[string]module) error {
	args := []string{"list", "-deps", "-json"}
	if tags != "" {
		args = append(args, "-tags", tags)
	}
	args = append(args, ".")
	c := exec.Command("go", args...)
	c.Dir = src
	c.Env = append(os.Environ(), env...)
	var errBuf bytes.Buffer
	c.Stderr = &errBuf
	b, err := c.Output()
	if err != nil {
		return fmt.Errorf("go list に失敗: %v: %s", err, errBuf.String())
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	for {
		var p struct{ Module *module }
		if err := dec.Decode(&p); err == io.EOF {
			break
		} else if err != nil {
			return err
		}
		if p.Module == nil || p.Module.Main {
			continue
		}
		m := *p.Module
		if m.Replace != nil {
			m = module{Path: m.Path, Version: m.Replace.Version, Dir: m.Replace.Dir}
		}
		mods[m.Path] = m
	}
	return nil
}

var licenseName = regexp.MustCompile(`(?i)^(licen[cs]e|copying|notice|unlicense|patents)([-._].*)?$`)

// licenseFiles はフォルダの直下のライセンスのファイル (LICENSE・COPYING・NOTICE など)
func licenseFiles(dir string) []string {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range ents {
		if !e.IsDir() && licenseName.MatchString(e.Name()) {
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}
	sort.Strings(out)
	return out
}

// guessLicense はライセンスの文から種類を推し量る (一覧の目安。正本は全文)
func guessLicense(text string) string {
	t := strings.Join(strings.Fields(text), " ")
	switch {
	case strings.Contains(t, "Apache License") && strings.Contains(t, "Version 2.0"):
		return "Apache-2.0"
	case strings.Contains(t, "Mozilla Public License") && strings.Contains(t, "2.0"):
		return "MPL-2.0"
	case strings.Contains(t, "Permission is hereby granted, free of charge"):
		return "MIT"
	case strings.Contains(t, "Permission to use, copy, modify, and/or distribute this software"), strings.Contains(t, "Permission to use, copy, modify, and distribute this software for any purpose with or without fee"):
		return "ISC"
	case strings.Contains(t, "Neither the name") || strings.Contains(t, "names of its contributors may be used"):
		return "BSD-3-Clause"
	case strings.Contains(t, "Redistribution and use in source and binary forms"):
		return "BSD-2-Clause"
	case strings.Contains(t, "This is free and unencumbered software released into the public domain"):
		return "Unlicense"
	}
	return "不明 (全文を参照)"
}

//go:embed licenses-go-localereader.txt
var localereaderLicense string

//go:embed licenses-catppuccin.txt
var catppuccinLicense string

// noFileLicenses は、モジュールの中に LICENSE のファイルが無いもの。全文は配布元のリポジトリから写す。
// ここに無いモジュールでライセンスが見つからなければエラーにする
var noFileLicenses = map[string]struct{ kind, text string }{
	"github.com/mattn/go-localereader": {"MIT", localereaderLicense},
}

// thirdParty は THIRD_PARTY_LICENSES.txt の中身を作る。ライセンスが見つからないモジュールがあればエラー
func thirdParty(src string, mods map[string]module, gui bool, goVer string) (string, error) {
	type entry struct {
		name, ver, kind string
		texts           []string // "ファイル名\n本文"
	}
	var entries []entry
	var missing []string
	add := func(name, ver string, files []string) {
		e := entry{name: name, ver: ver}
		for _, f := range files {
			b, err := os.ReadFile(f)
			if err != nil {
				continue
			}
			txt := strings.ReplaceAll(string(b), "\r\n", "\n")
			if e.kind == "" && !strings.HasPrefix(strings.ToUpper(filepath.Base(f)), "NOTICE") && !strings.HasPrefix(strings.ToUpper(filepath.Base(f)), "PATENTS") {
				e.kind = guessLicense(txt)
			}
			e.texts = append(e.texts, filepath.Base(f)+"\n"+strings.TrimRight(txt, "\n"))
		}
		if len(e.texts) == 0 {
			if x, ok := noFileLicenses[name]; ok {
				e.kind = x.kind
				e.texts = append(e.texts, "LICENSE (https://github.com/mattn/go-localereader)\n"+strings.TrimSpace(x.text))
			} else {
				missing = append(missing, name+" "+ver)
				return
			}
		}
		entries = append(entries, e)
	}

	// Go の実行時ライブラリ・標準ライブラリ (実行ファイルに入る)
	goroot := strings.TrimSpace(goOut(src, nil, "env", "GOROOT"))
	add("Go (標準ライブラリ・実行時ライブラリ)", goVer, licenseFiles(goroot))

	paths := make([]string, 0, len(mods))
	for p := range mods {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		m := mods[p]
		add(m.Path, m.Version, licenseFiles(m.Dir))
	}
	// GUI 版の窓の中で使う xterm.js 一式 (gui/frontend/vendor に版を固定して同梱し、exe に埋め込む)
	if gui {
		vend := filepath.Join(src, "gui", "frontend", "vendor")
		for _, v := range []struct{ dir, name, ver string }{
			{"xterm", "@xterm/xterm (xterm.js)", "6.0.0"},
			{"addon-fit", "@xterm/addon-fit", "0.11.0"},
			{"addon-unicode11", "@xterm/addon-unicode11", "0.9.0"},
		} {
			add(v.name, v.ver, licenseFiles(filepath.Join(vend, v.dir)))
		}
	}
	entries = append(entries, entry{name: "Catppuccin (配色の値)", kind: "MIT", texts: []string{"LICENSE (https://github.com/catppuccin/catppuccin)\n" + strings.TrimSpace(catppuccinLicense)}})
	if len(missing) > 0 {
		return "", fmt.Errorf("ライセンスのファイルが見つからない: %s", strings.Join(missing, ", "))
	}

	var b strings.Builder
	b.WriteString("THIRD-PARTY SOFTWARE NOTICES AND LICENSES\n")
	b.WriteString("このパッケージの実行ファイルに組み込んでいる第三者のソフトウェアと、そのライセンスの全文です。\n")
	b.WriteString("(This package includes the following third-party software. Full license texts follow.)\n\n")
	b.WriteString("一覧 (種類は本文から推し量った目安。正しくは各全文を参照)\n")
	b.WriteString(strings.Repeat("-", 78) + "\n")
	for _, e := range entries {
		fmt.Fprintf(&b, "%-58s %-12s %s\n", e.name, e.ver, e.kind)
	}
	b.WriteString("\n")
	for _, e := range entries {
		b.WriteString(strings.Repeat("=", 78) + "\n")
		fmt.Fprintf(&b, "%s %s\n", e.name, e.ver)
		b.WriteString(strings.Repeat("=", 78) + "\n")
		for _, t := range e.texts {
			name, body, _ := strings.Cut(t, "\n")
			fmt.Fprintf(&b, "--- %s ---\n%s\n\n", name, body)
		}
	}
	return b.String(), nil
}

func fillReadme(ver, rev, goVer, goos, goarch string, files []string) string {
	built := time.Now().Format("2006-01-02")
	if rev == "" {
		rev = "不明"
	}
	r := strings.NewReplacer(
		"{{VERSION}}", ver,
		"{{REV}}", rev,
		"{{GOVERSION}}", goVer,
		"{{TARGET}}", goos+"/"+goarch,
		"{{BUILT}}", built,
		"{{FILES}}", "`"+strings.Join(files, "`・`")+"`",
	)
	return r.Replace(readmeTemplate)
}

// crlf は Windows 向けの .txt の改行を CRLF にする (メモ帳でそのまま読めるように)
func crlf(s, goos string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	if goos == "windows" {
		s = strings.ReplaceAll(s, "\n", "\r\n")
	}
	return s
}

// walkStage は stage の中のファイル・フォルダを、名前順に (フォルダを先に) 返す
func walkStage(stage string, fn func(rel string, d fs.DirEntry, full string) error) error {
	return filepath.WalkDir(stage, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(stage, p)
		if err != nil || rel == "." {
			return err
		}
		return fn(filepath.ToSlash(rel), d, p)
	})
}

func isExecutable(rel string) bool {
	base := filepath.Base(rel)
	return base == "nyancli" || strings.HasSuffix(base, ".exe")
}

func writeZip(dst, stage, top string) error {
	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	zw := zip.NewWriter(f)
	now := time.Now()
	err = walkStage(stage, func(rel string, d fs.DirEntry, full string) error {
		h := &zip.FileHeader{Name: top + "/" + rel, Modified: now}
		if d.IsDir() {
			h.Name += "/"
			h.SetMode(fs.ModeDir | 0o755)
			_, err := zw.CreateHeader(h)
			return err
		}
		h.Method = zip.Deflate
		h.SetMode(0o644)
		if isExecutable(rel) {
			h.SetMode(0o755)
		}
		w, err := zw.CreateHeader(h)
		if err != nil {
			return err
		}
		return copyFile(w, full)
	})
	if cerr := zw.Close(); err == nil {
		err = cerr
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

func writeTarGz(dst, stage, top string) error {
	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	now := time.Now()
	err = walkStage(stage, func(rel string, d fs.DirEntry, full string) error {
		h := &tar.Header{Name: top + "/" + rel, ModTime: now, Mode: 0o644, Typeflag: tar.TypeReg, Format: tar.FormatPAX}
		if d.IsDir() {
			h.Name += "/"
			h.Typeflag = tar.TypeDir
			h.Mode = 0o755
			return tw.WriteHeader(h)
		}
		if isExecutable(rel) {
			h.Mode = 0o755
		}
		st, err := os.Stat(full)
		if err != nil {
			return err
		}
		h.Size = st.Size()
		if err := tw.WriteHeader(h); err != nil {
			return err
		}
		return copyFile(tw, full)
	})
	for _, c := range []io.Closer{tw, gz, f} {
		if cerr := c.Close(); err == nil {
			err = cerr
		}
	}
	return err
}

func copyFile(w io.Writer, path string) error {
	r, err := os.Open(path)
	if err != nil {
		return err
	}
	defer r.Close()
	_, err = io.Copy(w, r)
	return err
}

// writeSums は作ったファイルの SHA-256 を SHA256SUMS.txt に書く (sha256sum -c で確かめられる形)
func writeSums(out string, files []string) error {
	if len(files) == 0 {
		return errors.New("作る対象が無い")
	}
	var b strings.Builder
	for _, p := range files {
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		h := sha256.New()
		_, err = io.Copy(h, f)
		f.Close()
		if err != nil {
			return err
		}
		fmt.Fprintf(&b, "%s  %s\n", hex.EncodeToString(h.Sum(nil)), filepath.Base(p))
	}
	return os.WriteFile(filepath.Join(out, "SHA256SUMS.txt"), []byte(b.String()), 0o644)
}
