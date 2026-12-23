package main

// リモート (machine:/path) とのコピー・移動を、複数のファイルとフォルダ (中身ごと) に対応させる。
//
// やり方: ssh の上に tar を流す。手元の側は Go の archive/tar で書き/読みするので、
//   - 名前の付け替え (自動改名・同じフォルダへの複製) をその場でできる
//   - 進み具合 (バイト数・ファイル数) を数えられる
//   - 更新日時を保つ (tar の見出し。リモートの tar -x も既定で保つ)
//   - 手元に書くときは、.. や絶対パスの名前を拒み、書きかけを .part にしてから名前を替える
//   scp -r は名前を替えられず進み具合も分からない。sftp は Windows の ssh で対話になり扱いにくい。
//   ssh は設定の ssh (Windows では System32 の OpenSSH。Git Bash の ssh は named pipe の agent を使えない) を使う。
//
// 向き:
//   この PC → リモート: Go で tar を作り、ssh "mkdir -p 先 && tar -xf - -C 先" に流す
//   リモート → この PC: ssh "cd 元 && tar -cf - -- 名前..." を Go で読んで書き出す
//   同じリモートの中: ssh で cp -a (移動は mv)。データは手元を通らない
//   別のリモート同士: A の tar を手元で読み、名前を替えて B の tar に流す (手元のディスクは使わない)
//
// 衝突: 先に同じ名前があれば、ほかのコピーと同じ確認 (上書き・新しければ上書き・飛ばす・自動改名・中止) を出す。
//   フォルダの上書きは中身を重ねる (同じ名前のファイルは上書き、ほかは残す)。ファイルとフォルダが入れ替わるときは先を消してから写す。
//   自動改名と同じフォルダへの複製は、設定 auto_rename_fmt (既定 \N_\SN(1)) の名前にする。
// 移動: すべて写し終えてから元を消す。途中で失敗したら元は消さない (写した分は先に残る)。
// 権限: この PC → リモートは、ファイル 0644・フォルダ 0755 (読み取り専用は 0444)。リモート → この PC は属性を付けない。
//   同じリモートの中の cp -a は保つ。シンボリックリンクはこの PC には作らない (飛ばして件数を知らせる)。

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// sshExecHook は試験用 (ssh の代わりに手元の sh で動かす)
var sshExecHook func(ctx context.Context, machine, cmd string, stdin io.Reader, stdout io.Writer) (string, error)

// sshExec はリモートで sh の1行を動かし、標準入力・標準出力を流す。標準エラーを返す
func (cfg Config) sshExec(ctx context.Context, machine, cmdStr string, stdin io.Reader, stdout io.Writer) (string, error) {
	if sshExecHook != nil {
		return sshExecHook(ctx, machine, cmdStr, stdin, stdout)
	}
	target, err := cfg.sshTargetCtx(ctx, machine)
	if err != nil {
		return "", err
	}
	cmd := exec.CommandContext(ctx, cfg.SSH, "-o", "BatchMode=yes", "-o", "ConnectTimeout="+sshConnectTimeoutArg(), target, cmdStr)
	var errb bytes.Buffer
	cmd.Stdin = stdin
	cmd.Stdout = stdout
	cmd.Stderr = &errb
	err = managedRun(cmd) // 長い転送は呼び出し側の ctx に従い、キャンセル・終了時は子ごと止める
	stderr := strings.TrimSpace(strings.ReplaceAll(toUTF8(errb.Bytes()), "\r", ""))
	if err != nil && ctx.Err() != nil {
		return stderr, ctx.Err()
	}
	return stderr, err
}

func (cfg Config) sshOutput(ctx context.Context, machine, cmdStr string) (string, error) {
	var out bytes.Buffer
	stderr, err := cfg.sshExec(ctx, machine, cmdStr, nil, &out)
	if err != nil {
		return out.String(), errors.New(errText(err, stderr))
	}
	return strings.ReplaceAll(out.String(), "\r", ""), nil
}

// xferEntry は写す 1 項目 (選んだファイル・フォルダ)
type xferEntry struct {
	it        item
	machine   string // 元のマシン (local か保存済みマシン)
	srcPath   string
	srcDir    string
	name      string // 元の名前
	dstName   string // 先の名前 (自動改名・複製で替わる)
	isDir     bool
	size      int64
	mtime     time.Time
	removeDst bool // 先にある別の種類 (ファイルとフォルダ) を消してから写す
	sameMv    bool // 同じリモートの中で mv で移す
}

type dstStat struct {
	isDir bool
	size  int64
	mtime time.Time
}

func xferLoc(machine, p string) string {
	if machine == "" || machine == "local" {
		return p
	}
	return machine + ":" + p
}

// statNames は先のフォルダにある名前の種類・大きさ・更新日時を調べる (リモートは 1 回の接続で)
func (cfg Config) statNames(ctx context.Context, machine, dir string, names []string) (map[string]dstStat, error) {
	out := map[string]dstStat{}
	if len(names) == 0 {
		return out, nil
	}
	if machine == "local" {
		for _, n := range names {
			if fi, err := os.Lstat(filepath.Join(filepath.FromSlash(dir), n)); err == nil {
				out[n] = dstStat{isDir: fi.IsDir(), size: fi.Size(), mtime: fi.ModTime()}
			}
		}
		return out, nil
	}
	var q []string
	for _, n := range names {
		q = append(q, shQuote(n))
	}
	// 先のフォルダが無ければ何も無い
	s, err := cfg.sshOutput(ctx, machine, "cd "+shQuote(dir)+" 2>/dev/null || exit 0; stat -c '%n\t%F\t%s\t%Y' -- "+strings.Join(q, " ")+" 2>/dev/null; true")
	if err != nil {
		return nil, err
	}
	for _, line := range strings.Split(s, "\n") {
		f := strings.Split(line, "\t")
		if len(f) < 4 {
			continue
		}
		size, _ := strconv.ParseInt(f[2], 10, 64)
		sec, _ := strconv.ParseInt(f[3], 10, 64)
		out[f[0]] = dstStat{isDir: f[1] == "directory", size: size, mtime: time.Unix(sec, 0)}
	}
	return out, nil
}

// listNames は先のフォルダの名前の一覧 (自動改名で空いている名前を探すため)
func (cfg Config) listNames(ctx context.Context, machine, dir string) (map[string]bool, error) {
	out := map[string]bool{}
	if machine == "local" {
		ents, _ := os.ReadDir(filepath.FromSlash(dir))
		for _, e := range ents {
			out[strings.ToLower(e.Name())] = true
		}
		return out, nil
	}
	s, err := cfg.sshOutput(ctx, machine, "ls -A1 -- "+shQuote(dir)+" 2>/dev/null; true")
	if err != nil {
		return nil, err
	}
	for _, n := range strings.Split(s, "\n") {
		if n != "" {
			out[strings.ToLower(n)] = true
		}
	}
	return out, nil
}

// scanRemote はリモートの項目のファイル数と合計の大きさ (進み具合の分母)
func (cfg Config) scanRemote(ctx context.Context, machine, dir string, names []string) (files int, bytes int64) {
	var q []string
	for _, n := range names {
		q = append(q, shQuote(n))
	}
	s, err := cfg.sshOutput(ctx, machine, "cd "+shQuote(dir)+" && find "+strings.Join(q, " ")+" -type f -printf '%s\\n' 2>/dev/null; true")
	if err != nil {
		return 0, 0
	}
	for _, l := range strings.Split(s, "\n") {
		if n, err := strconv.ParseInt(strings.TrimSpace(l), 10, 64); err == nil {
			files++
			bytes += n
		}
	}
	return files, bytes
}

func scanLocalTree(p string) (files int, bytes int64) {
	_ = filepath.WalkDir(filepath.FromSlash(p), func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if info, err := d.Info(); err == nil && info.Mode().IsRegular() {
			files++
			bytes += info.Size()
		}
		return nil
	})
	return
}

// xferProgress は進み具合を数える (バイトは書いた分、ファイルは写し終えた分)
type xferProgress struct {
	upd func(func(*TaskProgress))
}

func (p xferProgress) bytes(n int64) {
	if p.upd != nil && n > 0 {
		p.upd(func(t *TaskProgress) { t.DoneBytes += n })
	}
}

func (p xferProgress) file() {
	if p.upd != nil {
		p.upd(func(t *TaskProgress) { t.DoneFiles++ })
	}
}

type countWriter struct {
	w io.Writer
	p xferProgress
}

func (c countWriter) Write(b []byte) (int, error) {
	n, err := c.w.Write(b)
	c.p.bytes(int64(n))
	return n, err
}

// executeRemoteTransfer はリモートが関わるコピー・移動をまとめて行う。zip の中の項目は一時フォルダへ取り出してから写す
func executeRemoteTransfer(
	ctx context.Context,
	cfg Config,
	appCfg *AppConfig,
	items []item,
	dstMachine, dstDir string,
	isMove bool,
	upd func(func(*TaskProgress)),
	askConflict func(ConflictPrompt) ConflictChoice,
) ([]movedTransferItem, int, error) {
	if dstMachine == "" {
		dstMachine = "local"
	}
	dstDir = strings.TrimRight(dstDir, "/")
	if dstDir == "" {
		dstDir = "/"
	}
	prog := xferProgress{upd: upd}

	// アーカイブの中の項目は、一時フォルダに取り出して手元のファイルとして写す
	var tmpDirs []string
	defer func() {
		for _, d := range tmpDirs {
			_ = os.RemoveAll(d)
		}
	}()
	var entries []*xferEntry
	for _, it := range items {
		e := &xferEntry{it: it, machine: it.machine, srcPath: it.path, name: transferDestName(it), isDir: it.kind == itDir, size: it.size, mtime: it.mtime}
		if e.machine == "" {
			e.machine = "local"
		}
		if it.inZip() {
			if isMove {
				return nil, 0, fmt.Errorf("アーカイブの中は読み取り専用のため移動できない: %s", e.name)
			}
			tmp, err := os.MkdirTemp("", "nyancli-xfer-")
			if err != nil {
				return nil, 0, err
			}
			tmpDirs = append(tmpDirs, tmp)
			if _, err := copyFromArchive(ctx, appCfg, it, filepath.ToSlash(tmp), appCfg.General.AutoRenameFmt, nil, askConflict); err != nil {
				return nil, 0, err
			}
			e.machine, e.srcPath = "local", filepath.ToSlash(filepath.Join(tmp, e.name))
			if fi, err := os.Stat(filepath.FromSlash(e.srcPath)); err == nil {
				e.isDir, e.size, e.mtime = fi.IsDir(), fi.Size(), fi.ModTime()
			}
		}
		e.srcDir = baseDirSlash(e.srcPath)
		if e.machine == "local" {
			e.srcDir = dirName(e.srcPath)
		}
		e.dstName = e.name
		entries = append(entries, e)
	}

	// 先にある名前を調べ、同じフォルダへのコピーは複製に、衝突は確認する
	var names []string
	for _, e := range entries {
		names = append(names, e.dstName)
	}
	existing, err := cfg.statNames(ctx, dstMachine, dstDir, names)
	if err != nil {
		return nil, 0, fmt.Errorf("%s を調べられない: %w", xferLoc(dstMachine, dstDir), err)
	}
	var taken, listed map[string]bool
	freeName := func(n string) bool {
		if listed == nil {
			listed, _ = cfg.listNames(ctx, dstMachine, dstDir)
			if listed == nil {
				listed = map[string]bool{}
			}
		}
		return !listed[strings.ToLower(n)] && !taken[strings.ToLower(n)]
	}
	taken = map[string]bool{}
	var plan []*xferEntry
	for _, e := range entries {
		same := e.machine == dstMachine && sameKey(normXferDir(e.srcDir), dstDir)
		if same {
			if isMove {
				continue // 同じフォルダへの移動は何もしない
			}
			e.dstName = renameCandidate(e.name, appCfg.General.AutoRenameFmt, e.isDir, freeName)
			if e.dstName == "" {
				return nil, 0, fmt.Errorf("複製の名前が決まらない: %s", e.name)
			}
		} else if st, ok := existing[e.dstName]; ok && !taken[strings.ToLower(e.dstName)] {
			ch := askConflict(ConflictPrompt{
				SrcPath: xferLoc(e.machine, e.srcPath),
				DstPath: xferLoc(dstMachine, joinSlash(dstDir, e.dstName)),
				SrcSize: e.size, DstSize: st.size, SrcTime: e.mtime, DstTime: st.mtime,
			})
			switch ch.Action {
			case ConflictCancel:
				return nil, 0, context.Canceled
			case ConflictSkip:
				continue
			case ConflictOverwriteNewer:
				if !e.mtime.After(st.mtime) {
					continue
				}
				e.removeDst = st.isDir != e.isDir
			case ConflictAutoRename:
				e.dstName = renameCandidate(e.name, appCfg.General.AutoRenameFmt, e.isDir, freeName)
				if e.dstName == "" {
					return nil, 0, fmt.Errorf("自動改名の名前が決まらない: %s", e.name)
				}
			default: // 上書き
				e.removeDst = st.isDir != e.isDir
			}
		}
		taken[strings.ToLower(e.dstName)] = true
		plan = append(plan, e)
	}
	if len(plan) == 0 {
		return nil, 0, nil
	}

	// 進み具合の分母
	totalFiles, totalBytes := 0, int64(0)
	for _, g := range groupXfer(plan) {
		if g[0].machine == "local" {
			for _, e := range g {
				f, b := scanLocalTree(e.srcPath)
				totalFiles, totalBytes = totalFiles+f, totalBytes+b
			}
		} else {
			var ns []string
			for _, e := range g {
				ns = append(ns, e.name)
			}
			f, b := cfg.scanRemote(ctx, g[0].machine, g[0].srcDir, ns)
			totalFiles, totalBytes = totalFiles+f, totalBytes+b
		}
	}
	if upd != nil {
		upd(func(p *TaskProgress) {
			p.TotalFiles = max(totalFiles, len(plan))
			p.TotalBytes = totalBytes
		})
	}

	// 先にある別の種類のものを消す (上書きを選んだとき)
	for _, e := range plan {
		if !e.removeDst {
			continue
		}
		dp := joinSlash(dstDir, e.dstName)
		if dstMachine == "local" {
			err = os.RemoveAll(filepath.FromSlash(dp))
		} else {
			err = cfg.remoteRemove(ctx, dstMachine, dp, true)
		}
		if err != nil {
			return nil, 0, fmt.Errorf("上書きする %s を消せない: %w", xferLoc(dstMachine, dp), err)
		}
	}

	// 写す
	var skippedLinks int
	for _, g := range groupXfer(plan) {
		src := g[0].machine
		switch {
		case src == "local" && dstMachine != "local":
			err = cfg.copyLocalToRemote(ctx, g, dstMachine, dstDir, prog)
		case src != "local" && dstMachine == "local":
			var n int
			n, err = cfg.copyRemoteToLocal(ctx, g, dstDir, prog)
			skippedLinks += n
		case src != "local" && strings.EqualFold(src, dstMachine):
			err = cfg.copyWithinRemote(ctx, g, dstDir, isMove, prog)
		case src != "local":
			err = cfg.copyRemoteToRemote(ctx, g, dstMachine, dstDir, prog)
		default:
			err = errors.New("この PC の中のコピーはここでは扱わない")
		}
		if err != nil {
			if isMove {
				return nil, 0, fmt.Errorf("%w (移動は中止し、元は消していない)", err)
			}
			return nil, 0, err
		}
	}

	// 移動は、すべて写し終えてから元を消す (同じリモートの中の mv は済み)
	var moved []movedTransferItem
	if isMove {
		byMachine := map[string][]string{}
		for _, e := range plan {
			moved = append(moved, movedTransferItem{Item: e.it, DstPath: joinSlash(dstDir, e.dstName)})
			if e.sameMv {
				continue
			}
			if e.machine == "local" {
				if err := os.RemoveAll(filepath.FromSlash(e.srcPath)); err != nil {
					return moved, len(plan), fmt.Errorf("写したが元を消せない: %s: %w", e.srcPath, err)
				}
			} else {
				byMachine[e.machine] = append(byMachine[e.machine], shQuote(e.srcPath))
			}
		}
		for mc, ps := range byMachine {
			if _, err := cfg.sshOutput(ctx, mc, "rm -rf -- "+strings.Join(ps, " ")); err != nil {
				return moved, len(plan), fmt.Errorf("写したが %s の元を消せない: %w", mc, err)
			}
		}
	}
	if skippedLinks > 0 {
		return moved, len(plan), fmt.Errorf("シンボリックリンク %d 件はこの PC に作らずに飛ばした (ほかは写した)", skippedLinks)
	}
	return moved, len(plan), nil
}

// groupXfer は元のマシンとフォルダごとにまとめる (tar を 1 回で流すため)。並びは元のまま
func groupXfer(plan []*xferEntry) [][]*xferEntry {
	var out [][]*xferEntry
	idx := map[string]int{}
	for _, e := range plan {
		k := e.machine + "\x00" + strings.ToLower(e.srcDir)
		i, ok := idx[k]
		if !ok {
			i = len(out)
			idx[k] = i
			out = append(out, nil)
		}
		out[i] = append(out[i], e)
	}
	return out
}

func joinSlash(dir, name string) string {
	if dir == "/" {
		return "/" + name
	}
	return strings.TrimRight(dir, "/") + "/" + name
}

// --- この PC → リモート ---

func (cfg Config) copyLocalToRemote(ctx context.Context, g []*xferEntry, machine, dstDir string, prog xferProgress) error {
	pr, pw := io.Pipe()
	var wg sync.WaitGroup
	var sshErr error
	var stderr string
	wg.Add(1)
	go func() {
		defer wg.Done()
		stderr, sshErr = cfg.sshExec(ctx, machine, "mkdir -p "+shQuote(dstDir)+" && tar -xf - -C "+shQuote(dstDir), pr, io.Discard)
		pr.CloseWithError(errors.New("リモートの tar が終わった"))
	}()
	tw := tar.NewWriter(pw)
	var werr error
	for _, e := range g {
		if werr = writeLocalTree(ctx, tw, e.srcPath, e.dstName, prog); werr != nil {
			break
		}
	}
	if werr == nil {
		werr = tw.Close()
	}
	pw.CloseWithError(werr)
	wg.Wait()
	if sshErr != nil {
		return fmt.Errorf("%s へ写せない: %s", machine, errText(sshErr, stderr))
	}
	return werr
}

// writeLocalTree はこの PC のファイル・フォルダを tar に書く (名前は tarName から)
func writeLocalTree(ctx context.Context, tw *tar.Writer, src, tarName string, prog xferProgress) error {
	root := filepath.FromSlash(src)
	return filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		rel, _ := filepath.Rel(root, p)
		name := tarName
		if rel != "." {
			name = tarName + "/" + filepath.ToSlash(rel)
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		switch {
		case d.Type()&fs.ModeSymlink != 0, !info.Mode().IsRegular() && !info.IsDir():
			return nil // リンク・特殊なファイルは写さない
		case info.IsDir():
			return tw.WriteHeader(&tar.Header{Typeflag: tar.TypeDir, Name: name + "/", Mode: 0o755, ModTime: info.ModTime()})
		}
		mode := int64(0o644)
		if info.Mode().Perm()&0o200 == 0 {
			mode = 0o444
		}
		if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: name, Mode: mode, Size: info.Size(), ModTime: info.ModTime()}); err != nil {
			return err
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		_, err = io.Copy(countWriter{w: tw, p: prog}, f)
		f.Close()
		if err == nil {
			prog.file()
		}
		return err
	})
}

// --- リモート → この PC ---

func (cfg Config) copyRemoteToLocal(ctx context.Context, g []*xferEntry, dstDir string, prog xferProgress) (int, error) {
	rename := map[string]string{}
	var q []string
	for _, e := range g {
		rename[e.name] = e.dstName
		q = append(q, shQuote(e.name))
	}
	pr, pw := io.Pipe()
	var wg sync.WaitGroup
	var sshErr error
	var stderr string
	wg.Add(1)
	go func() {
		defer wg.Done()
		stderr, sshErr = cfg.sshExec(ctx, g[0].machine, "cd "+shQuote(g[0].srcDir)+" && tar -cf - -- "+strings.Join(q, " "), nil, pw)
		pw.Close()
	}()
	skipped, xerr := extractTarToLocal(ctx, tar.NewReader(pr), dstDir, rename, prog)
	if xerr == nil {
		_, _ = io.Copy(io.Discard, pr) // tar の終わりの詰め物まで読む (読まずに閉じると相手の書き込みが失敗する)
	}
	pr.CloseWithError(errors.New("読むのをやめた"))
	wg.Wait()
	if sshErr != nil {
		return skipped, fmt.Errorf("%s から読めない: %s", g[0].machine, errText(sshErr, stderr))
	}
	return skipped, xerr
}

// renameTop は tar の中の名前の先頭 (選んだ項目の名前) を、先の名前に替える。.. や絶対パスは拒む
func renameTop(name string, rename map[string]string) (string, bool) {
	n := strings.ReplaceAll(name, `\`, "/")
	for strings.HasPrefix(n, "./") {
		n = n[2:]
	}
	clean := path.Clean(n)
	if clean == "." || clean == "" || strings.HasPrefix(name, "/") || clean == ".." || strings.HasPrefix(clean, "../") || strings.Contains(clean, "/../") {
		return "", false
	}
	top, rest, _ := strings.Cut(clean, "/")
	if nn, ok := rename[top]; ok {
		top = nn
	}
	if rest == "" {
		return top, true
	}
	return top + "/" + rest, true
}

// extractTarToLocal は tar を dstDir に書き出す。書きかけは .part にしてから名前を替え、更新日時を保つ。
// シンボリックリンクなどは作らずに数を返す
func extractTarToLocal(ctx context.Context, tr *tar.Reader, dstDir string, rename map[string]string, prog xferProgress) (int, error) {
	base := filepath.FromSlash(dstDir)
	if err := os.MkdirAll(base, 0o755); err != nil {
		return 0, err
	}
	skipped := 0
	type dirTime struct {
		p string
		t time.Time
	}
	var dirTimes []dirTime
	for {
		if ctx.Err() != nil {
			return skipped, ctx.Err()
		}
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return skipped, err
		}
		rel, ok := renameTop(hdr.Name, rename)
		if !ok {
			return skipped, fmt.Errorf("危ない名前を含むので止めた: %s", hdr.Name)
		}
		target := filepath.Join(base, filepath.FromSlash(rel))
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return skipped, err
			}
			dirTimes = append(dirTimes, dirTime{target, hdr.ModTime})
		case tar.TypeReg, tar.TypeRegA:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return skipped, err
			}
			tmp := target + ".part"
			f, err := os.Create(tmp)
			if err != nil {
				return skipped, err
			}
			_, err = io.Copy(countWriter{w: f, p: prog}, tr)
			if cerr := f.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				_ = os.Remove(tmp)
				return skipped, err
			}
			_ = os.Remove(target)
			if err := os.Rename(tmp, target); err != nil {
				_ = os.Remove(tmp)
				return skipped, err
			}
			_ = os.Chtimes(target, hdr.ModTime, hdr.ModTime)
			prog.file()
		default:
			skipped++ // シンボリックリンク・ハードリンク・特殊なファイル
		}
	}
	// フォルダの更新日時は、中を書き終えてから深い順に戻す
	sort.Slice(dirTimes, func(i, j int) bool { return len(dirTimes[i].p) > len(dirTimes[j].p) })
	for _, d := range dirTimes {
		_ = os.Chtimes(d.p, d.t, d.t)
	}
	return skipped, nil
}

// --- 同じリモートの中 ---

func (cfg Config) copyWithinRemote(ctx context.Context, g []*xferEntry, dstDir string, isMove bool, prog xferProgress) error {
	machine := g[0].machine
	existing, _ := cfg.statNames(ctx, machine, dstDir, func() []string {
		var ns []string
		for _, e := range g {
			ns = append(ns, e.dstName)
		}
		return ns
	}())
	for _, e := range g {
		src := shQuote(e.srcPath)
		dst := shQuote(joinSlash(dstDir, e.dstName))
		var c string
		_, exists := existing[e.dstName]
		switch {
		case isMove && !exists:
			c = "mv -- " + src + " " + dst
			e.sameMv = true
		case e.isDir:
			// 先にフォルダがあれば中身を重ねる (cp -a は先が在ると中に入れてしまうため /. で写す)
			c = "mkdir -p " + dst + " && cp -a -- " + src + "/. " + dst + "/"
		default:
			c = "cp -a -- " + src + " " + dst
		}
		if _, err := cfg.sshOutput(ctx, machine, "mkdir -p "+shQuote(dstDir)+" && "+c); err != nil {
			return fmt.Errorf("%s で写せない: %s: %w", machine, e.name, err)
		}
		prog.bytes(e.size)
		prog.file()
	}
	return nil
}

// --- 別のリモート同士 (手元で中継する) ---

func (cfg Config) copyRemoteToRemote(ctx context.Context, g []*xferEntry, dstMachine, dstDir string, prog xferProgress) error {
	rename := map[string]string{}
	var q []string
	for _, e := range g {
		rename[e.name] = e.dstName
		q = append(q, shQuote(e.name))
	}
	ar, aw := io.Pipe()
	br, bw := io.Pipe()
	var wg sync.WaitGroup
	var errA, errB error
	var stderrA, stderrB string
	wg.Add(2)
	go func() {
		defer wg.Done()
		stderrA, errA = cfg.sshExec(ctx, g[0].machine, "cd "+shQuote(g[0].srcDir)+" && tar -cf - -- "+strings.Join(q, " "), nil, aw)
		aw.Close()
	}()
	go func() {
		defer wg.Done()
		stderrB, errB = cfg.sshExec(ctx, dstMachine, "mkdir -p "+shQuote(dstDir)+" && tar -xf - -C "+shQuote(dstDir), br, io.Discard)
		br.CloseWithError(errors.New("先の tar が終わった"))
	}()
	tr := tar.NewReader(ar)
	tw := tar.NewWriter(bw)
	var rerr error
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			rerr = err
			break
		}
		rel, ok := renameTop(hdr.Name, rename)
		if !ok {
			rerr = fmt.Errorf("危ない名前を含むので止めた: %s", hdr.Name)
			break
		}
		if hdr.Typeflag == tar.TypeDir {
			rel += "/"
		}
		hdr.Name = rel
		if err := tw.WriteHeader(hdr); err != nil {
			rerr = err
			break
		}
		if hdr.Typeflag == tar.TypeReg || hdr.Typeflag == tar.TypeRegA {
			if _, err := io.Copy(countWriter{w: tw, p: prog}, tr); err != nil {
				rerr = err
				break
			}
			prog.file()
		}
	}
	if rerr == nil {
		rerr = tw.Close()
	}
	bw.CloseWithError(rerr)
	if rerr == nil {
		_, _ = io.Copy(io.Discard, ar) // 元の tar の終わりの詰め物まで読む
	}
	ar.CloseWithError(errors.New("読むのをやめた"))
	wg.Wait()
	switch {
	case errA != nil:
		return fmt.Errorf("%s から読めない: %s", g[0].machine, errText(errA, stderrA))
	case errB != nil:
		return fmt.Errorf("%s へ写せない: %s", dstMachine, errText(errB, stderrB))
	}
	return rerr
}

// normXferDir はフォルダのパスの末尾の / を除く (ルートは /)
func normXferDir(d string) string {
	d = strings.TrimRight(d, "/")
	if d == "" {
		return "/"
	}
	return d
}
