package main

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// sanitizeDirName はフォルダ作成時の禁止文字 (\/:*?"<>|) を全角へ変換する (CreDirCnvChar)。
func sanitizeDirName(name string, convert bool) string {
	if !convert {
		return name
	}
	rep := strings.NewReplacer(
		`\`, "￥",
		`/`, "／",
		`:`, "：",
		`*`, "＊",
		`?`, "？",
		`"`, "”",
		`<`, "＜",
		`>`, "＞",
		`|`, "｜",
	)
	return rep.Replace(name)
}

// isProtectedPath は削除保護されたルートディレクトリ等に一致するか判定する (ProtectDirList)。
func isProtectedPath(p string, protectDirs []string) bool {
	norm := func(s string) string {
		s = strings.ReplaceAll(strings.TrimSpace(s), `\`, "/")
		if s == "/" {
			return "/"
		}
		s = strings.TrimRight(s, "/")
		if len(s) == 2 && s[1] == ':' {
			s += "/"
		}
		if runtime.GOOS == "windows" {
			return strings.ToLower(s)
		}
		return s
	}
	np := norm(p)
	for _, pd := range protectDirs {
		if pd == "" {
			continue
		}
		if np == norm(pd) {
			return true
		}
	}
	return false
}

// autoRenamePath は衝突時の自動リネーム (\N_\SN(1) 互換) を行う。
func autoRenamePath(dst string, fmtStr string) string {
	return renameWithFormat(dst, fmtStr, false, nil)
}

// duplicatePath は、コピー先がコピー元と同じフォルダのときに作る複製の名前。
// 自動改名と同じ書式 (設定 auto_rename_fmt、既定 \N_\SN(1) → memo_1.txt) で、既にある名前は番号を進める。
// フォルダは拡張子を分けない (v1.2 → v1.2_1)。taken は、まだ作っていないが使うと決めた名前 (確認・dry-run の見込み用)
func duplicatePath(dst, fmtStr string, isDir bool, taken map[string]bool) string {
	return renameWithFormat(dst, fmtStr, isDir, taken)
}

// renameWithFormat は書式 (\N = 元の名前、\SN(1) / \SN(01) = 番号) で、まだ無い名前を探す。
// 書式に番号が無い (例: "\N - コピー") ときは、2 つめから " (2)"・" (3)" … を付ける (エクスプローラーと同じ)
func renameWithFormat(dst, fmtStr string, noExt bool, taken map[string]bool) string {
	dir := filepath.Dir(filepath.FromSlash(dst))
	base := filepath.Base(filepath.FromSlash(dst))
	name := renameCandidate(base, fmtStr, noExt, func(n string) bool {
		cand := filepath.Join(dir, n)
		if taken[strings.ToLower(filepath.ToSlash(cand))] {
			return false
		}
		_, err := os.Lstat(cand)
		return os.IsNotExist(err)
	})
	if name == "" {
		return dst
	}
	return filepath.ToSlash(filepath.Join(dir, name))
}

// renameCandidate は書式で元の名前 base から新しい名前を作り、free(名前) が true になる最初のものを返す (無ければ "")。
// リモートのフォルダでも使えるよう、名前が空いているかは呼び出し側が決める
func renameCandidate(base, fmtStr string, noExt bool, free func(name string) bool) string {
	ext := filepath.Ext(base)
	if noExt || ext == base {
		ext = "" // フォルダや .gitignore のような名前は、全体を名前として扱う
	}
	stem := strings.TrimSuffix(base, ext)
	if fmtStr == "" {
		fmtStr = `\N_\SN(1)`
	}
	numbered := strings.Contains(fmtStr, `\SN(`)
	for i := 1; i < 10000; i++ {
		name := strings.ReplaceAll(fmtStr, `\N`, stem)
		name = strings.ReplaceAll(name, `\SN(1)`, strconv.Itoa(i))
		name = strings.ReplaceAll(name, `\SN(01)`, fmt.Sprintf("%02d", i))
		if !numbered && i > 1 {
			name += fmt.Sprintf(" (%d)", i)
		}
		name += ext
		if sameKey(name, base) {
			continue
		}
		if free(name) {
			return name
		}
	}
	return ""
}

// sameDirCopy は、コピー先のフォルダが項目のあるフォルダと同じか (コピーすると複製になるか)
func sameDirCopy(it item, dstMachine, dstDir string) bool {
	if it.inZip() || it.machine != dstMachine {
		return false
	}
	return sameKey(it.path, strings.TrimRight(dstDir, "/")+"/"+transferDestName(it))
}

// planDuplicates は、同じフォルダへのコピーで作る複製の名前の見込み (確認と dry-run の表示用)
func planDuplicates(items []item, dstMachine, dstDir, fmtStr string) []string {
	taken := map[string]bool{}
	var out []string
	for _, it := range items {
		if !sameDirCopy(it, dstMachine, dstDir) {
			continue
		}
		if it.machine != "local" {
			out = append(out, transferDestName(it)+" の複製") // リモートの名前は写すときにリモートで決める
			continue
		}
		p := duplicatePath(it.path, fmtStr, it.kind == itDir, taken)
		taken[strings.ToLower(p)] = true
		out = append(out, baseName(p))
	}
	return out
}

type copyStats struct {
	totalFiles int
	totalBytes int64
}

func scanCopyItems(items []item) copyStats {
	var st copyStats
	for _, it := range items {
		if it.remote() || it.inZip() {
			st.totalFiles++
			st.totalBytes += max64(it.size, 0)
			continue
		}
		fp := filepath.FromSlash(it.path)
		fi, err := os.Lstat(fp)
		if err != nil {
			continue
		}
		if !fi.IsDir() {
			st.totalFiles++
			st.totalBytes += fi.Size()
			continue
		}
		_ = filepath.WalkDir(fp, func(p string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			st.totalFiles++
			if info, err := d.Info(); err == nil {
				st.totalBytes += info.Size()
			}
			return nil
		})
	}
	return st
}

func max64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

// movedTransferItem は移動タスクで実際に移動が完了した元項目と最終移動先パスを表す。
type movedTransferItem struct {
	Item    item
	DstPath string
}

// transferDestName はコピー・移動先のファイル/フォルダ名を返す。
// @find 等の仮想一覧由来の相対パス ("sub/dir/file.txt") は途中の階層を作らず末尾名だけを返す。
func transferDestName(it item) string {
	if it.inZip() {
		return it.name
	}
	if strings.ContainsAny(it.name, `/\`) {
		if b := baseName(it.name); b != "" {
			return b
		}
	}
	if it.name != "" {
		return it.name
	}
	if b := baseName(it.path); b != "" {
		return b
	}
	return it.name
}

func dedupeTransferItems(items []item) []item {
	if len(items) <= 1 {
		return items
	}
	seen := make(map[string]struct{}, len(items))
	out := make([]item, 0, len(items))
	for _, it := range items {
		mach := it.machine
		if mach == "" {
			mach = "local"
		}
		k := strings.Join([]string{
			mach,
			canonComparePath(it.path),
			strconv.Itoa(int(it.kind)),
			canonComparePath(it.zipArchive),
			it.zipEntry,
		}, "\x00")
		if _, ok := seen[k]; ok {
			continue
		}
		seen[k] = struct{}{}
		out = append(out, it)
	}
	return out
}

// executeCopyOrMove はバックグラウンドタスク内で複数項目のコピーまたは移動を実行する。
func executeCopyOrMove(
	ctx context.Context,
	cfg Config,
	appCfg *AppConfig,
	items []item,
	dstMachine, dstDir string,
	isMove bool,
	upd func(func(*TaskProgress)),
	askConflict func(ConflictPrompt) ConflictChoice,
) (int, error) {
	_, doneCount, err := executeCopyOrMoveTracked(ctx, cfg, appCfg, items, dstMachine, dstDir, isMove, upd, askConflict)
	return doneCount, err
}

// executeCopyOrMoveTracked はコピー・移動を実行し、実際に移動が完了した項目一覧と件数を返す。
// リモートが関わる項目 (元か先がリモート) は executeRemoteTransfer (remote_xfer.go) でまとめて写す
func executeCopyOrMoveTracked(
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
	items = dedupeTransferItems(items)
	var localItems, remoteItems []item
	for _, it := range items {
		if dstMachine != "local" || (it.machine != "" && it.machine != "local") {
			remoteItems = append(remoteItems, it)
		} else {
			localItems = append(localItems, it)
		}
	}
	if len(localItems) == 0 {
		return executeRemoteTransfer(ctx, cfg, appCfg, remoteItems, dstMachine, dstDir, isMove, upd, askConflict)
	}
	moved, done, err := executeLocalTransferTracked(ctx, cfg, appCfg, localItems, dstMachine, dstDir, isMove, upd, askConflict)
	if err != nil || len(remoteItems) == 0 {
		return moved, done, err
	}
	m2, d2, err := executeRemoteTransfer(ctx, cfg, appCfg, remoteItems, dstMachine, dstDir, isMove, upd, askConflict)
	return append(moved, m2...), done + d2, err
}

// executeLocalTransferTracked はこの PC の中のコピー・移動 (アーカイブの中からの取り出しを含む)
func executeLocalTransferTracked(
	ctx context.Context,
	cfg Config,
	appCfg *AppConfig,
	items []item,
	dstMachine, dstDir string,
	isMove bool,
	upd func(func(*TaskProgress)),
	askConflict func(ConflictPrompt) ConflictChoice,
) ([]movedTransferItem, int, error) {
	items = dedupeTransferItems(items)
	stats := scanCopyItems(items)
	if upd != nil {
		upd(func(p *TaskProgress) {
			p.TotalFiles = max(stats.totalFiles, len(items))
			p.TotalBytes = stats.totalBytes
		})
	}

	var moved []movedTransferItem
	doneCount := 0
	for _, it := range items {
		if ctx.Err() != nil {
			return moved, doneCount, ctx.Err()
		}
		dstName := transferDestName(it)
		dstPath := strings.TrimRight(dstDir, "/") + "/" + dstName
		if it.machine == dstMachine && sameKey(it.path, dstPath) {
			// 同じフォルダへのコピーは、名前を変えて複製する (移動は何もしない)
			if isMove {
				continue
			}
			if dstMachine != "local" {
				return moved, doneCount, fmt.Errorf("リモートの同じフォルダでの複製は未対応です (%s)", dstName)
			}
			dstPath = duplicatePath(dstPath, appCfg.General.AutoRenameFmt, it.kind == itDir, nil)
		}
		switch {
		case it.inZip() && dstMachine == "local":
			if isMove {
				return moved, doneCount, fmt.Errorf("アーカイブの中は読み取り専用のため移動できない: %s", dstName)
			}
			ok, err := copyFromArchive(ctx, appCfg, it, dstDir, appCfg.General.AutoRenameFmt, upd, askConflict)
			if err != nil {
				return moved, doneCount, err
			}
			if ok {
				doneCount++
			}
		default: // この PC の中
			ok, finalDst, err := copyOrMoveLocalFinal(ctx, it.path, dstPath, isMove, appCfg.General.AutoRenameFmt, upd, askConflict)
			if err != nil {
				return moved, doneCount, err
			}
			if ok {
				doneCount++
				if isMove {
					moved = append(moved, movedTransferItem{Item: it, DstPath: finalDst})
				}
			}
		}
	}
	return moved, doneCount, nil
}

func copyOrMoveLocal(
	ctx context.Context,
	src, dst string,
	isMove bool,
	autoFmt string,
	upd func(func(*TaskProgress)),
	askConflict func(ConflictPrompt) ConflictChoice,
) (bool, error) {
	ok, _, err := copyOrMoveLocalFinal(ctx, src, dst, isMove, autoFmt, upd, askConflict)
	return ok, err
}

func copyOrMoveLocalFinal(
	ctx context.Context,
	src, dst string,
	isMove bool,
	autoFmt string,
	upd func(func(*TaskProgress)),
	askConflict func(ConflictPrompt) ConflictChoice,
) (bool, string, error) {
	srcOS := filepath.FromSlash(src)
	dstOS := filepath.FromSlash(dst)
	fi, err := os.Lstat(srcOS)
	if err != nil {
		return false, dst, err
	}

	report := func(fn func(*TaskProgress)) {
		if upd != nil {
			upd(fn)
		}
	}

	// 同ボリューム内での移動は os.Rename で即時完了 (宛先衝突時のみ確認)
	overwriteConfirmed := false
	if isMove && !fi.IsDir() {
		if dfi, derr := os.Lstat(dstOS); derr == nil && !dfi.IsDir() {
			ch := askConflict(ConflictPrompt{
				SrcPath: src,
				DstPath: dst,
				SrcSize: fi.Size(),
				DstSize: dfi.Size(),
				SrcTime: fi.ModTime(),
				DstTime: dfi.ModTime(),
			})
			switch ch.Action {
			case ConflictCancel:
				return false, dst, context.Canceled
			case ConflictSkip:
				return false, dst, nil
			case ConflictOverwriteNewer:
				if !fi.ModTime().After(dfi.ModTime()) {
					return false, dst, nil
				}
				overwriteConfirmed = true
			case ConflictOverwrite:
				overwriteConfirmed = true
			case ConflictAutoRename:
				dst = autoRenamePath(dst, autoFmt)
				dstOS = filepath.FromSlash(dst)
			}
		}
		if err := os.MkdirAll(filepath.Dir(dstOS), 0o755); err != nil {
			return false, dst, err
		}
		if _, err := os.Lstat(dstOS); os.IsNotExist(err) {
			if err := os.Rename(srcOS, dstOS); err == nil {
				report(func(p *TaskProgress) {
					p.DoneFiles++
					p.DoneBytes += fi.Size()
				})
				return true, dst, nil
			}
		}
	} else if isMove && fi.IsDir() {
		if err := os.MkdirAll(filepath.Dir(dstOS), 0o755); err != nil {
			return false, dst, err
		}
		if _, err := os.Lstat(dstOS); os.IsNotExist(err) {
			if err := os.Rename(srcOS, dstOS); err == nil {
				report(func(p *TaskProgress) {
					p.DoneFiles++
				})
				return true, dst, nil
			}
		}
	}

	if fi.IsDir() {
		if err := copyDirLocal(ctx, src, dst, autoFmt, upd, askConflict); err != nil {
			return false, dst, err
		}
		if isMove {
			if err := os.RemoveAll(srcOS); err != nil {
				return false, dst, err
			}
		}
		return true, dst, nil
	}

	finalDst, err := copyFileLocalResolved(ctx, src, dst, autoFmt, overwriteConfirmed, upd, askConflict)
	if err != nil {
		if err == errSkipped {
			return false, finalDst, nil
		}
		return false, finalDst, err
	}
	if isMove {
		if err := os.Remove(srcOS); err != nil {
			return false, finalDst, err
		}
	}
	return true, finalDst, nil
}

var errSkipped = fmt.Errorf("skipped")

func copyDirLocal(
	ctx context.Context,
	srcDir, dstDir string,
	autoFmt string,
	upd func(func(*TaskProgress)),
	askConflict func(ConflictPrompt) ConflictChoice,
) error {
	srcOS := filepath.FromSlash(srcDir)
	dstOS := filepath.FromSlash(dstDir)
	if err := os.MkdirAll(dstOS, 0o755); err != nil {
		return err
	}
	ents, err := os.ReadDir(srcOS)
	if err != nil {
		return err
	}
	for _, e := range ents {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		s := strings.TrimRight(srcDir, "/") + "/" + e.Name()
		d := strings.TrimRight(dstDir, "/") + "/" + e.Name()
		if e.IsDir() {
			if err := copyDirLocal(ctx, s, d, autoFmt, upd, askConflict); err != nil {
				return err
			}
		} else {
			if err := copyFileLocal(ctx, s, d, autoFmt, upd, askConflict); err != nil && err != errSkipped {
				return err
			}
		}
	}
	return nil
}

func copyFileLocal(
	ctx context.Context,
	src, dst string,
	autoFmt string,
	upd func(func(*TaskProgress)),
	askConflict func(ConflictPrompt) ConflictChoice,
) error {
	_, err := copyFileLocalResolved(ctx, src, dst, autoFmt, false, upd, askConflict)
	return err
}

func copyFileLocalResolved(
	ctx context.Context,
	src, dst string,
	autoFmt string,
	skipConflict bool,
	upd func(func(*TaskProgress)),
	askConflict func(ConflictPrompt) ConflictChoice,
) (string, error) {
	srcOS := filepath.FromSlash(src)
	dstOS := filepath.FromSlash(dst)
	sfi, err := os.Stat(srcOS)
	if err != nil {
		return dst, err
	}
	report := func(fn func(*TaskProgress)) {
		if upd != nil {
			upd(fn)
		}
	}
	if !skipConflict {
		if dfi, derr := os.Stat(dstOS); derr == nil {
			ch := askConflict(ConflictPrompt{
				SrcPath: src,
				DstPath: dst,
				SrcSize: sfi.Size(),
				DstSize: dfi.Size(),
				SrcTime: sfi.ModTime(),
				DstTime: dfi.ModTime(),
			})
			switch ch.Action {
			case ConflictCancel:
				return dst, context.Canceled
			case ConflictSkip:
				report(func(p *TaskProgress) { p.DoneFiles++ })
				return dst, errSkipped
			case ConflictOverwriteNewer:
				if !sfi.ModTime().After(dfi.ModTime()) {
					report(func(p *TaskProgress) { p.DoneFiles++ })
					return dst, errSkipped
				}
			case ConflictAutoRename:
				dst = autoRenamePath(dst, autoFmt)
				dstOS = filepath.FromSlash(dst)
			}
		}
	}
	if err := os.MkdirAll(filepath.Dir(dstOS), 0o755); err != nil {
		return dst, err
	}
	in, err := os.Open(srcOS)
	if err != nil {
		return dst, err
	}
	defer in.Close()

	out, err := os.OpenFile(dstOS, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, sfi.Mode().Perm())
	if err != nil {
		return dst, err
	}
	buf := make([]byte, 256*1024)
	var copiedSinceTick int64
	for {
		if ctx.Err() != nil {
			out.Close()
			_ = os.Remove(dstOS)
			return dst, ctx.Err()
		}
		n, rerr := in.Read(buf)
		if n > 0 {
			if _, werr := out.Write(buf[:n]); werr != nil {
				out.Close()
				return dst, werr
			}
			copiedSinceTick += int64(n)
			if copiedSinceTick >= 1024*1024 {
				delta := copiedSinceTick
				copiedSinceTick = 0
				report(func(p *TaskProgress) { p.DoneBytes += delta })
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			out.Close()
			return dst, rerr
		}
	}
	if err := out.Close(); err != nil {
		return dst, err
	}
	_ = os.Chtimes(dstOS, time.Now(), sfi.ModTime())
	rem := copiedSinceTick
	report(func(p *TaskProgress) {
		p.DoneFiles++
		p.DoneBytes += rem
	})
	return dst, nil
}

// executeDelete は削除 (ごみ箱または完全削除) を実行する。保護ディレクトリの誤削除を防止する。
func executeDelete(ctx context.Context, cfg Config, appCfg *AppConfig, items []item, forcePermanent bool, upd func(func(*TaskProgress))) (int, error) {
	useTrash := appCfg.General.UseTrash && !forcePermanent
	for _, it := range items {
		if it.inZip() {
			return 0, fmt.Errorf("アーカイブの中は読み取り専用のため削除できない: %s", it.name)
		}
		if it.machine == "local" && isProtectedPath(it.path, appCfg.General.ProtectDirs) {
			return 0, fmt.Errorf("保護されたディレクトリは削除できない: %s", it.path)
		}
	}
	upd(func(p *TaskProgress) { p.TotalFiles = len(items) })

	var localTrash []string
	done := 0
	for _, it := range items {
		if ctx.Err() != nil {
			return done, ctx.Err()
		}
		if it.machine != "local" {
			if err := cfg.remoteRemove(ctx, it.machine, it.path, it.kind == itDir); err != nil {
				return done, err
			}
			done++
			upd(func(p *TaskProgress) { p.DoneFiles++ })
			continue
		}
		if useTrash {
			localTrash = append(localTrash, it.path)
		} else {
			if err := os.RemoveAll(filepath.FromSlash(it.path)); err != nil {
				return done, err
			}
			done++
			upd(func(p *TaskProgress) { p.DoneFiles++ })
		}
	}
	if len(localTrash) > 0 {
		if err := moveToTrash(localTrash); err != nil {
			return done, err
		}
		done += len(localTrash)
		upd(func(p *TaskProgress) { p.DoneFiles = done })
	}
	return done, nil
}

// createSymLinkOrJunction はシンボリックリンク (Windows の権限エラー時ディレクトリならジャンクション) を作成する。
// ジャンクションは cmd の mklink で作るので、cmd が記号として読む字を含む名前では作らない
func createSymLinkOrJunction(target, linkPath string) error {
	tOS := filepath.FromSlash(target)
	lOS := filepath.FromSlash(linkPath)
	err := os.Symlink(tOS, lOS)
	if err == nil {
		return nil
	}
	if runtime.GOOS == "windows" {
		if fi, serr := os.Stat(tOS); serr == nil && fi.IsDir() && !strings.ContainsAny(lOS+tOS, "&|<>^%\"") {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, "cmd", "/c", "mklink", "/J", lOS, tOS)
			if jerr := managedRun(cmd); jerr == nil {
				return nil
			}
		}
	}
	return err
}

// batchRenamePreview はリネーム結果のペア (oldPath -> newName) をプレビュー生成する。
// mode: "single" (newName), "replace" (from->to), "regex" (pattern->repl), "serial" (fmtStr), "lower", "upper"
func buildRenamePlan(items []item, mode, pat, repl string) ([][2]string, error) {
	var plan [][2]string
	var re *regexp.Regexp
	if mode == "regex" {
		var err error
		re, err = regexp.Compile(pat)
		if err != nil {
			return nil, fmt.Errorf("正規表現エラー: %w", err)
		}
	}
	for i, it := range items {
		ext := filepath.Ext(it.name)
		stem := strings.TrimSuffix(it.name, ext)
		var next string
		switch mode {
		case "single":
			next = pat
		case "replace":
			next = strings.ReplaceAll(it.name, pat, repl)
		case "regex":
			next = re.ReplaceAllString(it.name, repl)
		case "lower":
			next = strings.ToLower(it.name)
		case "upper":
			next = strings.ToUpper(it.name)
		case "serial":
			template := pat
			if template == "" {
				template = `\N_\SN(01)`
			}
			n := strings.ReplaceAll(template, `\N`, stem)
			n = strings.ReplaceAll(n, `\SN(1)`, strconv.Itoa(i+1))
			n = strings.ReplaceAll(n, `\SN(01)`, fmt.Sprintf("%02d", i+1))
			n = strings.ReplaceAll(n, `\SN(001)`, fmt.Sprintf("%03d", i+1))
			if strings.Contains(n, `\E`) {
				next = strings.ReplaceAll(n, `\E`, ext)
			} else {
				next = n + ext
			}
		default:
			next = it.name
		}
		if next != "" && next != it.name {
			dir := dirName(it.path)
			dst := next
			if dir != "" {
				dst = strings.TrimRight(dir, "/") + "/" + next
			}
			plan = append(plan, [2]string{it.path, dst})
		}
	}
	return plan, nil
}

// renameRecord は直前の名前変更バッチの記録 (UndoRename 用)。
type renameRecord struct {
	Machine string      `json:"machine"`
	Pairs   [][2]string `json:"pairs"` // [oldPath, newPath]
	At      time.Time   `json:"at"`
}

func undoRenameStatePath(root string) string {
	return filepath.Join(filepath.FromSlash(root), "state", "undo-rename.json")
}

func saveUndoRename(root string, rec *renameRecord) error {
	p := undoRenameStatePath(root)
	if rec == nil || len(rec.Pairs) == 0 {
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(p, data, 0o644)
}

func loadUndoRename(root string) (*renameRecord, error) {
	b, err := os.ReadFile(undoRenameStatePath(root))
	if err != nil {
		return nil, err
	}
	var rec renameRecord
	if err := json.Unmarshal(b, &rec); err != nil {
		return nil, err
	}
	if len(rec.Pairs) == 0 {
		return nil, os.ErrNotExist
	}
	return &rec, nil
}

func buildEditorRenamePlan(items []item, rawText string) ([][2]string, error) {
	norm := strings.ReplaceAll(rawText, "\r\n", "\n")
	norm = strings.ReplaceAll(norm, "\r", "\n")
	norm = strings.TrimSuffix(norm, "\n")
	var lines []string
	if norm == "" && len(items) == 0 {
		lines = nil
	} else {
		lines = strings.Split(norm, "\n")
	}
	if len(lines) != len(items) {
		return nil, fmt.Errorf("行数が一致しないため中止した (%d件 → %d行)", len(items), len(lines))
	}
	seenDst := map[string]bool{}
	var plan [][2]string
	for i, it := range items {
		next := strings.TrimSpace(lines[i])
		if next == "" {
			return nil, fmt.Errorf("%d 行目が空のため中止した", i+1)
		}
		if strings.ContainsAny(next, `/\`) {
			return nil, fmt.Errorf("%d 行目にパス区切りを含めることはできない: %s", i+1, next)
		}
		dir := dirName(it.path)
		dst := next
		if dir != "" {
			dst = strings.TrimRight(dir, "/") + "/" + next
		}
		key := strings.ToLower(dst)
		if seenDst[key] {
			return nil, fmt.Errorf("変更後の名前が重複している: %s", next)
		}
		seenDst[key] = true
		if next != it.name {
			plan = append(plan, [2]string{it.path, dst})
		}
	}
	return plan, nil
}

// packZip は選択項目を dstZip に ZIP 圧縮する。
func packZip(ctx context.Context, items []item, dstZip string, upd func(func(*TaskProgress))) error {
	f, err := os.Create(filepath.FromSlash(dstZip))
	if err != nil {
		return err
	}
	defer f.Close()
	zw := zip.NewWriter(f)
	defer zw.Close()

	if upd != nil {
		upd(func(p *TaskProgress) { p.TotalFiles = len(items) })
	}
	for _, it := range items {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if it.remote() {
			return fmt.Errorf("リモートファイルの ZIP 圧縮は未対応: %s", it.name)
		}
		srcOS := filepath.FromSlash(it.path)
		base := filepath.Base(srcOS)
		fi, err := os.Stat(srcOS)
		if err != nil {
			return err
		}
		if !fi.IsDir() {
			if err := addFileToZip(zw, srcOS, base); err != nil {
				return err
			}
			if upd != nil {
				upd(func(p *TaskProgress) { p.DoneFiles++ })
			}
			continue
		}
		err = filepath.WalkDir(srcOS, func(p string, d os.DirEntry, werr error) error {
			if werr != nil || ctx.Err() != nil {
				return werr
			}
			rel, _ := filepath.Rel(filepath.Dir(srcOS), p)
			rel = filepath.ToSlash(rel)
			if d.IsDir() {
				_, err := zw.Create(rel + "/")
				return err
			}
			return addFileToZip(zw, p, rel)
		})
		if err != nil {
			return err
		}
		if upd != nil {
			upd(func(p *TaskProgress) { p.DoneFiles++ })
		}
	}
	return nil
}

func addFileToZip(zw *zip.Writer, srcPath, zipName string) error {
	fi, err := os.Stat(srcPath)
	if err != nil {
		return err
	}
	hdr, err := zip.FileInfoHeader(fi)
	if err != nil {
		return err
	}
	hdr.Name = filepath.ToSlash(zipName)
	hdr.Method = zip.Deflate
	w, err := zw.CreateHeader(hdr)
	if err != nil {
		return err
	}
	in, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer in.Close()
	_, err = io.Copy(w, in)
	return err
}

// unpackZipCD2 は NyanFi の UnPackToCurr_CD2 互換:
// アーカイブ直下に複数項目があるときだけアーカイブ名サブフォルダを作成して展開する。
func unpackZipCD2(ctx context.Context, zipPath, dstDir string, cd2 bool, upd func(func(*TaskProgress))) (string, error) {
	zr, err := openZipDisk(zipPath)
	if err != nil {
		return "", err
	}
	defer zr.Close()

	roots := map[string]bool{}
	for _, f := range zr.File {
		dec := decodeZipEntryName(f.Name, f.NonUTF8)
		name, _, ok := sanitizeZipEntryPath(dec)
		if !ok {
			continue
		}
		top, _, _ := strings.Cut(name, "/")
		roots[top] = true
	}

	outDir := dstDir
	if cd2 && len(roots) > 1 {
		stem := strings.TrimSuffix(filepath.Base(zipPath), filepath.Ext(zipPath))
		outDir = strings.TrimRight(dstDir, "/") + "/" + stem
	}
	outOS := filepath.FromSlash(outDir)
	if err := os.MkdirAll(outOS, 0o755); err != nil {
		return "", err
	}
	report := func(fn func(*TaskProgress)) {
		if upd != nil {
			upd(fn)
		}
	}
	report(func(p *TaskProgress) { p.TotalFiles = len(zr.File) })
	for _, f := range zr.File {
		if ctx.Err() != nil {
			return outDir, ctx.Err()
		}
		// Shift_JIS 復号 + Zip Slip 防止
		decoded := decodeZipEntryName(f.Name, f.NonUTF8)
		cleanRel, isExplicitDir, ok := sanitizeZipEntryPath(decoded)
		if !ok {
			continue
		}
		target, jerr := safeJoinUnder(outOS, cleanRel)
		if jerr != nil {
			continue
		}
		if isExplicitDir || f.FileInfo().IsDir() {
			_ = os.MkdirAll(target, 0o755)
			report(func(p *TaskProgress) { p.DoneFiles++ })
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return outDir, err
		}
		rc, err := f.Open()
		if err != nil {
			return outDir, err
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, f.Mode())
		if err != nil {
			rc.Close()
			return outDir, err
		}
		_, err = io.Copy(out, rc)
		out.Close()
		rc.Close()
		if err != nil {
			return outDir, err
		}
		report(func(p *TaskProgress) { p.DoneFiles++ })
	}
	return outDir, nil
}

// calcDirSizeLocal はディレクトリの合計サイズとファイル数を計算する。
func calcDirSizeLocal(ctx context.Context, dir string) (bytes int64, files int, err error) {
	err = filepath.WalkDir(filepath.FromSlash(dir), func(p string, d os.DirEntry, werr error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if werr != nil || d.IsDir() {
			return nil
		}
		files++
		if fi, err := d.Info(); err == nil {
			bytes += fi.Size()
		}
		return nil
	})
	return bytes, files, err
}

// diffPanes は左右ペインの一覧を比較し、片側にのみ存在する項目・新しい項目・サイズ/ハッシュ不一致項目を選択する。
func diffPanes(leftEntries, rightEntries []item, useHash bool) (markLeft, markRight map[string]bool, summary string) {
	markLeft = map[string]bool{}
	markRight = map[string]bool{}

	lmap := map[string]item{}
	rmap := map[string]item{}
	keyOf := func(name string) string {
		if runtime.GOOS == "windows" {
			return strings.ToLower(name)
		}
		return name
	}
	for _, it := range leftEntries {
		lmap[keyOf(it.name)] = it
	}
	for _, it := range rightEntries {
		rmap[keyOf(it.name)] = it
	}

	onlyL, onlyR, newerL, newerR, diffCount := 0, 0, 0, 0, 0
	for k, lit := range lmap {
		rit, ok := rmap[k]
		if !ok {
			markLeft[lit.key()] = true
			onlyL++
			continue
		}
		if lit.kind == itDir || rit.kind == itDir {
			continue
		}
		if lit.size != rit.size {
			if lit.mtime.After(rit.mtime) {
				markLeft[lit.key()] = true
				newerL++
			} else if rit.mtime.After(lit.mtime) {
				markRight[rit.key()] = true
				newerR++
			} else {
				markLeft[lit.key()] = true
				markRight[rit.key()] = true
				diffCount++
			}
			continue
		}
		if useHash && !lit.remote() && !rit.remote() {
			h1, e1 := fileSHA256(lit.path)
			h2, e2 := fileSHA256(rit.path)
			if e1 == nil && e2 == nil && h1 != h2 {
				markLeft[lit.key()] = true
				markRight[rit.key()] = true
				diffCount++
			}
			continue
		}
		if lit.mtime.Sub(rit.mtime) > 2*time.Second {
			markLeft[lit.key()] = true
			newerL++
		} else if rit.mtime.Sub(lit.mtime) > 2*time.Second {
			markRight[rit.key()] = true
			newerR++
		}
	}
	for k, rit := range rmap {
		if _, ok := lmap[k]; !ok {
			markRight[rit.key()] = true
			onlyR++
		}
	}
	summary = fmt.Sprintf("比較結果: 左のみ %d / 右のみ %d / 左が新しい %d / 右が新しい %d / 内容差 %d", onlyL, onlyR, newerL, newerR, diffCount)
	return markLeft, markRight, summary
}

func fileSHA256(p string) (string, error) {
	f, err := os.Open(filepath.FromSlash(p))
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// findFilesLocal は dir 配下を再帰検索して一致項目一覧 (@find:) を返す。
func findFilesLocal(ctx context.Context, dir, query string, useMigemo bool) ([]item, error) {
	match := defaultMigemo.compileMatcher(query, useMigemo)
	var out []item
	rootOS := filepath.FromSlash(dir)
	err := filepath.WalkDir(rootOS, func(p string, d os.DirEntry, werr error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if werr != nil || p == rootOS {
			return nil
		}
		rel, _ := filepath.Rel(rootOS, p)
		relSlash := filepath.ToSlash(rel)
		if !match(relSlash) {
			return nil
		}
		slashP := filepath.ToSlash(p)
		kind := itFile
		if d.IsDir() {
			kind = itDir
		}
		it := item{
			kind:    kind,
			machine: "local",
			path:    slashP,
			name:    relSlash,
		}
		if fi, err := d.Info(); err == nil {
			it.size, it.mtime, it.hasStat = fi.Size(), fi.ModTime(), true
		}
		out = append(out, it)
		if len(out) >= 2000 {
			return filepath.SkipAll
		}
		return nil
	})
	return out, err
}
