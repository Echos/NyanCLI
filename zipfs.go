package main

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/text/encoding/japanese"
)

const (
	maxZipReadBytes     = 32 * 1024 * 1024  // プレビュー / OS展開キャッシュ / 入れ子ZIP展開の上限 (32 MB)
	maxZipCopyFileBytes = 512 * 1024 * 1024 // コピー取り出し 1ファイル上限 (512 MB, ZIP爆弾対策)
	maxZipNestDepth     = 8                 // ZIP の入れ子展開の最大深さ
)

// isZipFile は拡張子が .zip かどうかを返す (.7z / .tar 等は対象外)。
func isZipFile(name string) bool {
	return strings.EqualFold(filepath.Ext(strings.TrimRight(name, "/\\")), ".zip")
}

// decodeZipEntryName は ZIP エントリ名を UTF-8 へ復号する。
// Shift_JIS (cp932) では 2バイト目に '\' (0x5c) を含む文字 (表・能 等) があるため、
// パス区切りの正規化より先に Shift_JIS デコードを行う。
func decodeZipEntryName(raw string, nonUTF8 bool) string {
	if raw == "" {
		return ""
	}
	if !utf8.ValidString(raw) {
		if dec, err := japanese.ShiftJIS.NewDecoder().String(raw); err == nil && utf8.ValidString(dec) {
			return dec
		}
	}
	_ = nonUTF8
	return raw
}

// sanitizeZipEntryPath は ZIP 内のパスを安全に正規化する (Zip Slip 対策)。
// "..", 先頭 "/", Windows ドライブ指定 ("C:") 等を含む危険なパスは ok=false を返す。
func sanitizeZipEntryPath(decoded string) (clean string, isDir bool, ok bool) {
	if decoded == "" {
		return "", false, false
	}
	if strings.HasSuffix(decoded, "/") || strings.HasSuffix(decoded, `\`) {
		isDir = true
	}
	s := strings.ReplaceAll(decoded, `\`, "/")
	if strings.HasPrefix(s, "/") || isWinDriveColon(s) {
		return "", false, false
	}
	parts := strings.Split(s, "/")
	out := make([]string, 0, len(parts))
	for _, seg := range parts {
		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." || strings.ContainsRune(seg, 0) || isWinDriveColon(seg) {
			return "", false, false
		}
		out = append(out, seg)
	}
	if len(out) == 0 {
		return "", false, false
	}
	return strings.Join(out, "/"), isDir, true
}

// splitHostZipPath は仮想パス ("C:/a/foo.zip/sub") から、OS ディスク上の最初の .zip ファイルと
// ZIP 内の残り相対パス ("sub") を切り分ける。
// 同名の .zip ディレクトリが存在する場合は通常のディレクトリとして通過し、実ファイルの .zip で止める。
func splitHostZipPath(virtualPath string) (hostZip string, rest string, ok bool) {
	p := normLocal(virtualPath)
	p = strings.TrimRight(p, "/")
	if p == "" {
		return "", "", false
	}
	// Unix 絶対パス先頭 '/' や UNC '//host/share' を壊さないよう '/' 境界で順に結合して確認
	for i := 0; i < len(p); i++ {
		atEnd := i == len(p)-1
		if !atEnd && p[i+1] != '/' {
			continue
		}
		end := i + 1
		cand := p[:end]
		if !isZipFile(cand) {
			continue
		}
		fi, err := os.Stat(filepath.FromSlash(cand))
		if err != nil || fi.IsDir() {
			continue
		}
		rem := ""
		if end < len(p) {
			rem = strings.Trim(p[end+1:], "/")
		}
		return cand, rem, true
	}
	return "", "", false
}

// isZipContainerPath は p が既存の .zip ファイル自身、またはその中を指す仮想パスか判定する。
func isZipContainerPath(p string) bool {
	_, _, ok := splitHostZipPath(p)
	return ok
}

// openResolvedZip は仮想アーカイブパス (例: "C:/a/outer.zip" や "C:/a/outer.zip/sub/inner.zip")
// に対応する zip.ReadCloser と残り内部パスを返す。wantInnerDirAsZip=true のときは、
// 末尾の .zip エントリもさらにネストされた ZIP として開いて返す。
func openResolvedZip(virtualPath string, wantInnerDirAsZip bool) (rc *zipRC, arcDisplay string, innerDir string, err error) {
	hostZip, rest, ok := splitHostZipPath(virtualPath)
	if !ok {
		return nil, "", "", fmt.Errorf("ZIP ファイルが見つかりません: %s", virtualPath)
	}

	curDiskZip := hostZip
	curArchiveDisplay := hostZip
	rem := rest

	for depth := 0; depth < maxZipNestDepth; depth++ {
		zr, oerr := openZipDisk(curDiskZip)
		if oerr != nil {
			return nil, "", "", oerr
		}
		if rem == "" {
			return zr, curArchiveDisplay, "", nil
		}

		// rem の途中にネストされた ".zip/" があるか、または wantInnerDirAsZip && rem が ".zip" エントリか探す
		nestedEntry, nextRem, foundNested := findNestedZipSegment(zr, rem, wantInnerDirAsZip)
		if !foundNested {
			cleanRem, _, cleanOK := sanitizeZipEntryPath(rem)
			if !cleanOK {
				zr.Close()
				return nil, "", "", fmt.Errorf("不正な ZIP 内部パスです: %s", rem)
			}
			return zr, curArchiveDisplay, cleanRem, nil
		}

		// 入れ子 ZIP をキャッシュへ展開して次の深さへ進む
		cacheKey := fmt.Sprintf("%s|%s|%s", curArchiveDisplay, zipFileStamp(curDiskZip), nestedEntry)
		cachedZip, cerr := materializeZipEntryByName(zr, nestedEntry, cacheKey, maxZipReadBytes)
		zr.Close()
		if cerr != nil {
			return nil, "", "", cerr
		}
		curDiskZip = cachedZip
		curArchiveDisplay = curArchiveDisplay + "/" + nestedEntry
		rem = nextRem
	}
	return nil, "", "", fmt.Errorf("ZIP の入れ子が深すぎます (最大 %d 階層)", maxZipNestDepth)
}

func zipFileStamp(diskPath string) string {
	fi, err := os.Stat(filepath.FromSlash(diskPath))
	if err != nil {
		return "0"
	}
	return fmt.Sprintf("%d-%d", fi.Size(), fi.ModTime().UnixNano())
}

// findNestedZipSegment は rem の中で現在開いている zr に実在する入れ子 .zip ファイルエントリを特定する。
func findNestedZipSegment(zr *zipRC, rem string, includeExactEnd bool) (entry string, after string, ok bool) {
	parts := strings.Split(rem, "/")
	acc := ""
	for i, seg := range parts {
		if seg == "" || seg == "." || seg == ".." {
			return "", "", false
		}
		if acc == "" {
			acc = seg
		} else {
			acc += "/" + seg
		}
		isLast := i == len(parts)-1
		if !isZipFile(seg) {
			continue
		}
		if isLast && !includeExactEnd {
			continue
		}
		if hasZipFileEntry(zr, acc) {
			remAfter := ""
			if !isLast {
				remAfter = strings.Join(parts[i+1:], "/")
			}
			return acc, remAfter, true
		}
	}
	return "", "", false
}

func hasZipFileEntry(zr *zipRC, target string) bool {
	for _, f := range zr.File {
		dec := decodeZipEntryName(f.Name, f.NonUTF8)
		clean, isDir, ok := sanitizeZipEntryPath(dec)
		if !ok || isDir || f.FileInfo().IsDir() {
			continue
		}
		if clean == target {
			return true
		}
	}
	return false
}

func findZipEntry(zr *zipRC, target string) (*zip.File, bool) {
	for _, f := range zr.File {
		dec := decodeZipEntryName(f.Name, f.NonUTF8)
		clean, isDir, ok := sanitizeZipEntryPath(dec)
		if !ok || isDir || f.FileInfo().IsDir() {
			continue
		}
		if clean == target {
			return f, true
		}
	}
	return nil, false
}

// listZipDir は ZIP アーカイブ内 (入れ子 ZIP 含む) の指定フォルダ直下の項目一覧を返す。
func listZipDir(virtualDir string, showHidden bool, mode SortMode) ([]item, error) {
	zr, arcDisplay, innerDir, err := openResolvedZip(virtualDir, true)
	if err != nil {
		return nil, err
	}
	defer zr.Close()

	type dirAccum struct {
		mtime time.Time
		link  bool
	}
	dirs := map[string]*dirAccum{}
	files := map[string]item{}
	prefix := ""
	foundInner := innerDir == ""
	if innerDir != "" {
		prefix = innerDir + "/"
	}

	curVirtualDir := arcDisplay
	if innerDir != "" {
		curVirtualDir = arcDisplay + "/" + innerDir
	}

	for _, f := range zr.File {
		decoded := decodeZipEntryName(f.Name, f.NonUTF8)
		clean, explicitDir, ok := sanitizeZipEntryPath(decoded)
		if !ok {
			continue
		}
		if f.FileInfo().IsDir() {
			explicitDir = true
		}
		if innerDir != "" && clean == innerDir && explicitDir {
			foundInner = true
			continue
		}
		rel := clean
		if prefix != "" {
			if !strings.HasPrefix(clean, prefix) {
				continue
			}
			foundInner = true
			rel = strings.TrimPrefix(clean, prefix)
		}
		if rel == "" {
			continue
		}
		if slash := strings.IndexByte(rel, '/'); slash >= 0 {
			child := rel[:slash]
			if child == "" || (!showHidden && strings.HasPrefix(child, ".")) {
				continue
			}
			acc := dirs[child]
			if acc == nil {
				acc = &dirAccum{}
				dirs[child] = acc
			}
			if f.Modified.After(acc.mtime) {
				acc.mtime = f.Modified
			}
			continue
		}

		// 直下エントリ
		if !showHidden && strings.HasPrefix(rel, ".") {
			continue
		}
		if explicitDir {
			acc := dirs[rel]
			if acc == nil {
				acc = &dirAccum{}
				dirs[rel] = acc
			}
			if f.Modified.After(acc.mtime) {
				acc.mtime = f.Modified
			}
			if f.Mode()&os.ModeSymlink != 0 {
				acc.link = true
			}
			continue
		}
		zipEntryPath := rel
		if innerDir != "" {
			zipEntryPath = innerDir + "/" + rel
		}
		files[rel] = item{
			kind:       itFile,
			machine:    "local",
			path:       curVirtualDir + "/" + rel,
			name:       rel,
			size:       int64(f.UncompressedSize64),
			mtime:      f.Modified,
			hasStat:    true,
			isLink:     f.Mode()&os.ModeSymlink != 0,
			isHidden:   strings.HasPrefix(rel, "."),
			zipArchive: arcDisplay,
			zipEntry:   zipEntryPath,
		}
	}

	if !foundInner {
		return nil, fmt.Errorf("ZIP 内にフォルダが見つかりません: %s", innerDir)
	}

	out := make([]item, 0, len(dirs)+len(files))
	for name, acc := range dirs {
		// 万一ファイルと同名のフォルダがあれば重複させない
		if _, dupFile := files[name]; dupFile {
			continue
		}
		zipEntryPath := name
		if innerDir != "" {
			zipEntryPath = innerDir + "/" + name
		}
		out = append(out, item{
			kind:       itDir,
			machine:    "local",
			path:       curVirtualDir + "/" + name,
			name:       name,
			mtime:      acc.mtime,
			hasStat:    !acc.mtime.IsZero(),
			isLink:     acc.link,
			isHidden:   strings.HasPrefix(name, "."),
			zipArchive: arcDisplay,
			zipEntry:   zipEntryPath,
		})
	}
	for _, fi := range files {
		out = append(out, fi)
	}
	sortEntriesWithMode(out, mode)
	return out, nil
}

// readZipEntryBytes は ZIP 内のファイル先頭最大 maxBytes バイトを読む (プレビュー / V 用)。
func readZipEntryBytes(it item, maxBytes int64) (head []byte, totalSize int64, mtime time.Time, err error) {
	if !it.inZip() || it.kind != itFile {
		return nil, 0, time.Time{}, errors.New("ZIP 内ファイルではありません")
	}
	zr, _, _, err := openResolvedZip(it.zipArchive, true)
	if err != nil {
		return nil, 0, time.Time{}, err
	}
	defer zr.Close()

	f, ok := findZipEntry(zr, it.zipEntry)
	if !ok {
		return nil, 0, time.Time{}, fmt.Errorf("ZIP 内にエントリが見つかりません: %s", it.zipEntry)
	}
	totalSize = int64(f.UncompressedSize64)
	mtime = f.Modified

	rc, err := f.Open()
	if err != nil {
		return nil, totalSize, mtime, err
	}
	defer rc.Close()

	data, err := io.ReadAll(io.LimitReader(rc, maxBytes))
	if err != nil {
		return nil, totalSize, mtime, err
	}
	return data, totalSize, mtime, nil
}

func zipCacheDir() string {
	return filepath.Join(os.TempDir(), "nyancli-zip-cache")
}

func materializeZipEntryByName(zr *zipRC, entry string, cacheKey string, maxBytes int64) (string, error) {
	f, ok := findZipEntry(zr, entry)
	if !ok {
		return "", fmt.Errorf("ZIP 内にエントリが見つかりません: %s", entry)
	}
	if int64(f.UncompressedSize64) > maxBytes {
		return "", fmt.Errorf("ZIP 内ファイルが大きすぎます (%s > 上限 %s)", humanSize(int64(f.UncompressedSize64)), humanSize(maxBytes))
	}

	h := sha256.Sum256([]byte(cacheKey + "|" + fmt.Sprintf("%d-%d", f.UncompressedSize64, f.Modified.UnixNano())))
	ext := filepath.Ext(filepath.Base(entry))
	dir := zipCacheDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	target := filepath.Join(dir, hex.EncodeToString(h[:16])+ext)
	if fi, err := os.Stat(target); err == nil && !fi.IsDir() {
		return filepath.ToSlash(target), nil
	}

	rc, err := f.Open()
	if err != nil {
		return "", err
	}
	defer rc.Close()

	tmp := target + ".tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return "", err
	}
	n, copyErr := io.Copy(out, io.LimitReader(rc, maxBytes+1))
	closeErr := out.Close()
	if copyErr != nil {
		_ = os.Remove(tmp)
		return "", copyErr
	}
	if closeErr != nil {
		_ = os.Remove(tmp)
		return "", closeErr
	}
	if n > maxBytes {
		_ = os.Remove(tmp)
		return "", fmt.Errorf("ZIP 内ファイルの展開サイズが上限 (%s) を超えました", humanSize(maxBytes))
	}
	if err := os.Rename(tmp, target); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	return filepath.ToSlash(target), nil
}

// materializeZipItem は ZIP 内ファイル (画像・OSアプリで開く等) を一時キャッシュへ安全に展開してローカルパスを返す。
func materializeZipItem(it item, maxBytes int64) (localPath string, size int64, mtime time.Time, err error) {
	if !it.inZip() || it.kind != itFile {
		return "", 0, time.Time{}, errors.New("ZIP 内ファイルではありません")
	}
	zr, _, _, err := openResolvedZip(it.zipArchive, true)
	if err != nil {
		return "", 0, time.Time{}, err
	}
	defer zr.Close()

	f, ok := findZipEntry(zr, it.zipEntry)
	if !ok {
		return "", 0, time.Time{}, fmt.Errorf("ZIP 内にエントリが見つかりません: %s", it.zipEntry)
	}
	cacheKey := it.zipArchive + "|" + it.zipEntry
	lp, err := materializeZipEntryByName(zr, it.zipEntry, cacheKey, maxBytes)
	if err != nil {
		return "", int64(f.UncompressedSize64), f.Modified, err
	}
	return lp, int64(f.UncompressedSize64), f.Modified, nil
}

// safeJoinUnder は relSlash ("a/b/c") が baseOS ディレクトリ配下から脱出しないことを検証し、結合先パスを返す。
func safeJoinUnder(baseOS, relSlash string) (string, error) {
	clean, _, ok := sanitizeZipEntryPath(relSlash)
	if !ok {
		return "", fmt.Errorf("安全でないパスを拒否しました: %s", relSlash)
	}
	target := filepath.Join(baseOS, filepath.FromSlash(clean))
	relBack, err := filepath.Rel(baseOS, target)
	if err != nil || relBack == ".." || strings.HasPrefix(relBack, ".."+string(filepath.Separator)) || filepath.IsAbs(relBack) {
		return "", fmt.Errorf("出力先フォルダ外へのパスを拒否しました: %s", relSlash)
	}
	return target, nil
}

// copyFromZip は ZIP 内のファイルまたは仮想フォルダ配下を dstDir へ安全にコピーして取り出す。
func copyFromZip(
	ctx context.Context,
	it item,
	dstDir string,
	autoFmt string,
	upd func(func(*TaskProgress)),
	askConflict func(ConflictPrompt) ConflictChoice,
) (bool, error) {
	zr, _, _, err := openResolvedZip(it.zipArchive, true)
	if err != nil {
		return false, err
	}
	defer zr.Close()

	if it.kind == itFile {
		f, ok := findZipEntry(zr, it.zipEntry)
		if !ok {
			return false, fmt.Errorf("ZIP 内にエントリが見つかりません: %s", it.zipEntry)
		}
		dstPath := strings.TrimRight(dstDir, "/") + "/" + it.name
		return extractOneZipFile(ctx, f, it.path, dstPath, autoFmt, upd, askConflict)
	}

	// it.kind == itDir: it.zipEntry 配下の全エントリを再帰的に取り出す
	prefix := strings.TrimRight(it.zipEntry, "/") + "/"
	baseDstDir := strings.TrimRight(dstDir, "/") + "/" + it.name
	baseDstOS := filepath.FromSlash(baseDstDir)
	if err := os.MkdirAll(baseDstOS, 0o755); err != nil {
		return false, err
	}
	copiedAny := false
	for _, f := range zr.File {
		if ctx.Err() != nil {
			return copiedAny, ctx.Err()
		}
		decoded := decodeZipEntryName(f.Name, f.NonUTF8)
		clean, isExplicitDir, ok := sanitizeZipEntryPath(decoded)
		if !ok {
			continue
		}
		if f.FileInfo().IsDir() {
			isExplicitDir = true
		}
		if clean == it.zipEntry && isExplicitDir {
			copiedAny = true
			continue
		}
		if !strings.HasPrefix(clean, prefix) {
			continue
		}
		rel := strings.TrimPrefix(clean, prefix)
		if rel == "" {
			continue
		}
		targetOS, jerr := safeJoinUnder(baseDstOS, rel)
		if jerr != nil {
			return copiedAny, jerr
		}
		if isExplicitDir {
			if err := os.MkdirAll(targetOS, 0o755); err != nil {
				return copiedAny, err
			}
			copiedAny = true
			continue
		}
		srcVirtual := strings.TrimRight(it.zipArchive, "/") + "/" + clean
		done, err := extractOneZipFile(ctx, f, srcVirtual, filepath.ToSlash(targetOS), autoFmt, upd, askConflict)
		if err != nil {
			return copiedAny, err
		}
		if done {
			copiedAny = true
		}
	}
	if !copiedAny {
		return false, fmt.Errorf("ZIP 内フォルダに展開できる項目がありません: %s", it.name)
	}
	return true, nil
}

func extractOneZipFile(
	ctx context.Context,
	f *zip.File,
	srcDisplay, dstPath string,
	autoFmt string,
	upd func(func(*TaskProgress)),
	askConflict func(ConflictPrompt) ConflictChoice,
) (bool, error) {
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if int64(f.UncompressedSize64) > maxZipCopyFileBytes {
		return false, fmt.Errorf("ZIP 内ファイルが上限 (%s) を超えています: %s", humanSize(maxZipCopyFileBytes), srcDisplay)
	}
	dstOS := filepath.FromSlash(dstPath)
	if dfi, err := os.Lstat(dstOS); err == nil && !dfi.IsDir() {
		ch := askConflict(ConflictPrompt{
			SrcPath: srcDisplay,
			DstPath: dstPath,
			SrcSize: int64(f.UncompressedSize64),
			DstSize: dfi.Size(),
			SrcTime: f.Modified,
			DstTime: dfi.ModTime(),
		})
		switch ch.Action {
		case ConflictCancel:
			return false, context.Canceled
		case ConflictSkip:
			return false, nil
		case ConflictOverwriteNewer:
			if !f.Modified.After(dfi.ModTime()) {
				return false, nil
			}
		case ConflictAutoRename:
			dstPath = autoRenamePath(dstPath, autoFmt)
			dstOS = filepath.FromSlash(dstPath)
		}
	}
	if err := os.MkdirAll(filepath.Dir(dstOS), 0o755); err != nil {
		return false, err
	}
	rc, err := f.Open()
	if err != nil {
		return false, err
	}
	defer rc.Close()

	mode := f.Mode().Perm()
	if mode == 0 {
		mode = 0o644
	}
	out, err := os.OpenFile(dstOS, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return false, err
	}
	n, copyErr := io.Copy(out, io.LimitReader(rc, maxZipCopyFileBytes+1))
	closeErr := out.Close()
	if copyErr != nil {
		_ = os.Remove(dstOS)
		return false, copyErr
	}
	if closeErr != nil {
		_ = os.Remove(dstOS)
		return false, closeErr
	}
	if n > maxZipCopyFileBytes {
		_ = os.Remove(dstOS)
		return false, fmt.Errorf("ZIP 内ファイルの展開サイズが上限 (%s) を超えました: %s", humanSize(maxZipCopyFileBytes), srcDisplay)
	}
	if !f.Modified.IsZero() {
		_ = os.Chtimes(dstOS, f.Modified, f.Modified)
	}
	if upd != nil {
		upd(func(p *TaskProgress) {
			p.DoneFiles++
			p.DoneBytes += n
		})
	}
	return true, nil
}

func openZipReaderClean(zipPath string) (*zipRC, error) {
	return openZipDisk(zipPath)
}

func findZipFileByCleanPath(zr *zipRC, target string) (*zip.File, bool) {
	return findZipEntry(zr, target)
}

// zipRC は開いた zip (手元のファイル、またはリモートの zip を必要な所だけ読むもの。remote_arc.go)
type zipRC struct {
	*zip.Reader
	closer io.Closer
}

func (z *zipRC) Close() error {
	if z == nil || z.closer == nil {
		return nil
	}
	return z.closer.Close()
}

// openZipDisk は手元の zip を開く。リモートの zip の代わりの印のファイルなら、リモートを必要な所だけ読む
func openZipDisk(p string) (*zipRC, error) {
	if rz, ok, err := openRemoteZipMirror(p); ok {
		return rz, err
	}
	rc, err := zip.OpenReader(filepath.FromSlash(p))
	if err != nil {
		return nil, err
	}
	return &zipRC{Reader: &rc.Reader, closer: rc}, nil
}
