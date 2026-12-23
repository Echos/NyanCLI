package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// packFormatOrder は圧縮ダイアログに表示する対応形式一覧の順序。
var packFormatOrder = []string{"zip", "7z", "tar.zst", "tar", "tar.gz"}

type packFormatOption struct {
	ID        string
	Label     string
	Ext       string
	Available bool
	Reason    string
}

type archiveToolSet struct {
	SevenZipExe          string
	Has7z                bool
	SevenZipCanCreateZst bool
	TarExe               string
	TarHasZstd           bool
	ZstdExe              string
}

type archiveEntry struct {
	CleanPath string
	RawPath   string
	IsDir     bool
	IsLink    bool
	Unsafe    bool
	Size      int64
	Mtime     time.Time
	Mode      os.FileMode
}

type cachedArchiveList struct {
	stamp   string
	entries []archiveEntry
}

var (
	archiveToolHookForTest func(*AppConfig) *archiveToolSet

	archiveCacheMu sync.Mutex
	sevenZipCapMap = map[string]bool{} // exePath -> canCreateZst
	tarZstCapMap   = map[string]bool{} // exePath -> supports --zstd
	archiveListLRU = map[string]cachedArchiveList{}
	archiveListOrd []string
)

// normalizePackFormat は設定値やユーザー入力を正規の形式名へ揃える。未対応なら空文字列を返す。
func normalizePackFormat(s string) string {
	v := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(s, ".")))
	switch v {
	case "zip":
		return "zip"
	case "7z", "7zip":
		return "7z"
	case "tar.zst", "tzst", "zst", "zstd":
		return "tar.zst"
	case "tar":
		return "tar"
	case "tar.gz", "tgz", "gzip":
		return "tar.gz"
	default:
		return ""
	}
}

func packFormatExt(fmtID string) string {
	switch normalizePackFormat(fmtID) {
	case "7z":
		return ".7z"
	case "tar.zst":
		return ".tar.zst"
	case "tar":
		return ".tar"
	case "tar.gz":
		return ".tar.gz"
	default:
		return ".zip"
	}
}

func packFormatLabel(fmtID string) string {
	switch normalizePackFormat(fmtID) {
	case "7z":
		return "7z (LZMA2 高圧縮)"
	case "tar.zst":
		return "tar.zst (Zstandard)"
	case "tar":
		return "tar (無圧縮)"
	case "tar.gz":
		return "tar.gz (gzip 圧縮)"
	default:
		return "ZIP (標準・全環境対応)"
	}
}

// detectPackFormatFromFilename は出力アーカイブ名から作成形式を判定する。
func detectPackFormatFromFilename(name string) string {
	low := strings.ToLower(strings.TrimSpace(name))
	switch {
	case strings.HasSuffix(low, ".tar.zst"), strings.HasSuffix(low, ".tzst"):
		return "tar.zst"
	case strings.HasSuffix(low, ".tar.gz"), strings.HasSuffix(low, ".tgz"):
		return "tar.gz"
	case strings.HasSuffix(low, ".tar"):
		return "tar"
	case strings.HasSuffix(low, ".7z"):
		return "7z"
	case strings.HasSuffix(low, ".zip"):
		return "zip"
	default:
		return ""
	}
}

// detectArchiveKind は閲覧・解凍・検査対象のアーカイブ種別を返す。非対応拡張子なら空。
func detectArchiveKind(name string) string {
	low := strings.ToLower(strings.TrimRight(strings.TrimSpace(name), "/\\"))
	switch {
	case strings.HasSuffix(low, ".tar.zst"), strings.HasSuffix(low, ".tzst"):
		return "tar.zst"
	case strings.HasSuffix(low, ".tar.gz"), strings.HasSuffix(low, ".tgz"):
		return "tar.gz"
	case strings.HasSuffix(low, ".tar.xz"), strings.HasSuffix(low, ".txz"):
		return "tar.xz"
	case strings.HasSuffix(low, ".tar.bz2"), strings.HasSuffix(low, ".tbz2"), strings.HasSuffix(low, ".tbz"):
		return "tar.bz2"
	case strings.HasSuffix(low, ".tar"):
		return "tar"
	case strings.HasSuffix(low, ".zip"):
		return "zip"
	case strings.HasSuffix(low, ".7z"):
		return "7z"
	case strings.HasSuffix(low, ".rar"):
		return "rar"
	case strings.HasSuffix(low, ".lzh"), strings.HasSuffix(low, ".lha"):
		return "lzh"
	case strings.HasSuffix(low, ".zst"):
		return "zst"
	case strings.HasSuffix(low, ".xz"):
		return "xz"
	case strings.HasSuffix(low, ".bz2"):
		return "bz2"
	case strings.HasSuffix(low, ".gz"):
		return "gz"
	default:
		return ""
	}
}

func isArchiveFile(name string) bool {
	return detectArchiveKind(name) != ""
}

func isTarWrappedKind(kind string) bool {
	switch kind {
	case "tar", "tar.gz", "tar.zst", "tar.xz", "tar.bz2":
		return true
	default:
		return false
	}
}

func usesExternalSevenZipForRead(kind string) bool {
	switch kind {
	case "", "zip", "tar", "tar.gz":
		return false
	default:
		return true
	}
}

// archiveStem は複合拡張子 (.tar.zst / .tar.gz 等) を含めて拡張子を除いた名前を返す。
func archiveStem(name string) string {
	base := filepath.Base(strings.TrimRight(name, "/\\"))
	low := strings.ToLower(base)
	for _, suf := range []string{".tar.zst", ".tar.gz", ".tar.xz", ".tar.bz2"} {
		if strings.HasSuffix(low, suf) && len(base) > len(suf) {
			return base[:len(base)-len(suf)]
		}
	}
	ext := filepath.Ext(base)
	if ext != "" && len(base) > len(ext) {
		return base[:len(base)-len(ext)]
	}
	return base
}

func archiveBadgeLabel(pathOrName string) string {
	baseArc := pathOrName
	if host, _, ok := splitHostArchivePath(pathOrName); ok {
		baseArc = host
	}
	k := detectArchiveKind(baseArc)
	if k == "" {
		return "ZIP"
	}
	return strings.ToUpper(k)
}

func replacePackExt(name, fmtID string) string {
	ext := packFormatExt(fmtID)
	n := strings.TrimSpace(name)
	if n == "" {
		return "archive" + ext
	}
	low := strings.ToLower(n)
	for _, suf := range []string{".tar.zst", ".tar.gz", ".tzst", ".tgz", ".tar", ".zip", ".7z"} {
		if strings.HasSuffix(low, suf) && len(n) > len(suf) {
			return n[:len(n)-len(suf)] + ext
		}
	}
	if detectPackFormatFromFilename(n) == fmtID {
		return n
	}
	return n + ext
}

// resolveArchiveTools は 7-Zip / tar(--zstd) / zstd の利用可否を調べて返す。
func resolveArchiveTools(app *AppConfig) archiveToolSet {
	if archiveToolHookForTest != nil {
		if ov := archiveToolHookForTest(app); ov != nil {
			return *ov
		}
	}
	var out archiveToolSet
	configured7z := ""
	if app != nil {
		configured7z = strings.TrimSpace(app.External.SevenZipExe)
	}
	if configured7z != "" {
		out.SevenZipExe = resolveExternalExe(configured7z, "")
	} else {
		for _, cand := range []string{"7z", "7za", "7zz"} {
			if p := resolveExternalExe("", cand); p != "" {
				out.SevenZipExe = p
				break
			}
		}
	}
	if out.SevenZipExe != "" {
		out.Has7z = true
		out.SevenZipCanCreateZst = probeSevenZipZstCreate(out.SevenZipExe)
	}
	if tp := resolveExternalExe("", "tar"); tp != "" {
		out.TarExe = tp
		out.TarHasZstd = probeTarZstdSupport(tp)
	}
	if zp := resolveExternalExe("", "zstd"); zp != "" {
		out.ZstdExe = zp
	}
	return out
}

func probeSevenZipZstCreate(exe string) bool {
	archiveCacheMu.Lock()
	if v, ok := sevenZipCapMap[exe]; ok {
		archiveCacheMu.Unlock()
		return v
	}
	archiveCacheMu.Unlock()

	ctx, cancel := withBoundedCmdTimeout(context.Background(), nil, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "i")
	raw, err := managedOutput(cmd)
	can := false
	if err == nil {
		// Formats セクションの "zstd" 行に "C" (Create) があるか検査
		for _, line := range strings.Split(strings.ReplaceAll(string(raw), "\r", ""), "\n") {
			fields := strings.Fields(line)
			if len(fields) >= 3 && strings.EqualFold(fields[2], "zstd") {
				if strings.Contains(fields[1], "C") {
					can = true
				}
				break
			}
		}
	}

	archiveCacheMu.Lock()
	sevenZipCapMap[exe] = can
	archiveCacheMu.Unlock()
	return can
}

func probeTarZstdSupport(tarExe string) bool {
	archiveCacheMu.Lock()
	if v, ok := tarZstCapMap[tarExe]; ok {
		archiveCacheMu.Unlock()
		return v
	}
	archiveCacheMu.Unlock()

	ctx, cancel := withBoundedCmdTimeout(context.Background(), nil, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, tarExe, "--version")
	raw, err := managedCombinedOutput(cmd)
	ok := false
	if err == nil {
		low := strings.ToLower(string(raw))
		if strings.Contains(low, "libzstd") || strings.Contains(low, "bsdtar") {
			if strings.Contains(low, "libzstd") {
				ok = true
			}
		} else if strings.Contains(low, "gnu tar") && resolveExternalExe("", "zstd") != "" {
			ok = true
		}
	}

	archiveCacheMu.Lock()
	tarZstCapMap[tarExe] = ok
	archiveCacheMu.Unlock()
	return ok
}

// buildPackFormatOptions は現在の環境で選択可能な圧縮形式一覧と理由を返す。
func buildPackFormatOptions(app *AppConfig) []packFormatOption {
	tools := resolveArchiveTools(app)
	opts := make([]packFormatOption, 0, len(packFormatOrder))
	for _, id := range packFormatOrder {
		ok, reason := packFormatAvailabilityWithTools(tools, id)
		opts = append(opts, packFormatOption{
			ID:        id,
			Label:     packFormatLabel(id),
			Ext:       packFormatExt(id),
			Available: ok,
			Reason:    reason,
		})
	}
	return opts
}

func packFormatAvailability(app *AppConfig, fmtID string) (bool, string) {
	return packFormatAvailabilityWithTools(resolveArchiveTools(app), fmtID)
}

func packFormatAvailabilityWithTools(tools archiveToolSet, fmtID string) (bool, string) {
	switch normalizePackFormat(fmtID) {
	case "zip", "tar", "tar.gz":
		return true, ""
	case "7z":
		if !tools.Has7z {
			return false, "7-Zip (7z) が見つからないため 7z 形式は選択できません ([external].sevenzip_exe または PATH を確認)"
		}
		return true, ""
	case "tar.zst":
		if !tools.Has7z {
			return false, "7-Zip (7z) が見つからないため tar.zst は選択できません ([external].sevenzip_exe または PATH を確認)"
		}
		if tools.SevenZipCanCreateZst || tools.TarHasZstd || tools.ZstdExe != "" {
			return true, ""
		}
		return false, "使用中の 7-Zip が zstd 作成に未対応で、外部 tar(--zstd) / zstd も見つかりません"
	default:
		return false, "未対応のアーカイブ形式です: " + fmtID
	}
}

func canReadArchiveFormat(app *AppConfig, name string) (bool, string) {
	kind := detectArchiveKind(name)
	if kind == "" {
		return false, "アーカイブファイルではありません"
	}
	if !usesExternalSevenZipForRead(kind) {
		return true, ""
	}
	tools := resolveArchiveTools(app)
	if !tools.Has7z {
		return false, fmt.Sprintf("7-Zip (7z) が見つからないため %s を扱えません ([external].sevenzip_exe または PATH を確認)", strings.ToUpper(kind))
	}
	return true, ""
}

// splitHostArchivePath は仮想パス ("C:/a/foo.7z/sub" 等) から実ディスク上のアーカイブと内部パスを分離する。
func splitHostArchivePath(virtualPath string) (hostArc string, rest string, ok bool) {
	p := normLocal(virtualPath)
	p = strings.TrimRight(p, "/")
	if p == "" {
		return "", "", false
	}
	for i := 0; i < len(p); i++ {
		atEnd := i == len(p)-1
		if !atEnd && p[i+1] != '/' {
			continue
		}
		end := i + 1
		cand := p[:end]
		if !isArchiveFile(cand) {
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

func isArchiveContainerPath(p string) bool {
	_, _, ok := splitHostArchivePath(p)
	return ok
}

// --- エントリ一覧取得 & キャッシュ ---

func listArchiveAllEntries(app *AppConfig, hostArc string) ([]archiveEntry, string, error) {
	kind := detectArchiveKind(hostArc)
	if kind == "" {
		return nil, "", fmt.Errorf("未対応のアーカイブ形式です: %s", filepath.Base(hostArc))
	}
	if ok, reason := canReadArchiveFormat(app, hostArc); !ok {
		return nil, "", errors.New(reason)
	}

	stamp := hostArc + "|" + zipFileStamp(hostArc)
	archiveCacheMu.Lock()
	if hit, ok := archiveListLRU[stamp]; ok {
		out := make([]archiveEntry, len(hit.entries))
		copy(out, hit.entries)
		archiveCacheMu.Unlock()
		return out, kind, nil
	}
	archiveCacheMu.Unlock()

	var (
		entries []archiveEntry
		err     error
	)
	switch {
	case kind == "zip":
		entries, err = readZipEntryHeaders(hostArc)
	case kind == "tar":
		f, oerr := os.Open(filepath.FromSlash(hostArc))
		if oerr != nil {
			return nil, kind, oerr
		}
		entries, err = readTarEntryHeaders(f)
		_ = f.Close()
	case kind == "tar.gz":
		f, oerr := os.Open(filepath.FromSlash(hostArc))
		if oerr != nil {
			return nil, kind, oerr
		}
		gz, gerr := gzip.NewReader(f)
		if gerr != nil {
			_ = f.Close()
			return nil, kind, gerr
		}
		entries, err = readTarEntryHeaders(gz)
		_ = gz.Close()
		_ = f.Close()
	case isTarWrappedKind(kind):
		tools := resolveArchiveTools(app)
		entries, err = readCompressedTarHeadersVia7z(app, tools.SevenZipExe, hostArc)
	default:
		tools := resolveArchiveTools(app)
		entries, err = readSevenZipSLTEntries(app, tools.SevenZipExe, hostArc, kind)
	}
	if err != nil {
		return nil, kind, err
	}

	archiveCacheMu.Lock()
	if len(archiveListOrd) >= 16 {
		evict := archiveListOrd[0]
		archiveListOrd = archiveListOrd[1:]
		delete(archiveListLRU, evict)
	}
	copied := make([]archiveEntry, len(entries))
	copy(copied, entries)
	archiveListLRU[stamp] = cachedArchiveList{stamp: stamp, entries: copied}
	archiveListOrd = append(archiveListOrd, stamp)
	archiveCacheMu.Unlock()

	return entries, kind, nil
}

func readZipEntryHeaders(hostArc string) ([]archiveEntry, error) {
	zr, err := openZipReaderClean(hostArc)
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	out := make([]archiveEntry, 0, len(zr.File))
	for _, f := range zr.File {
		decoded := decodeZipEntryName(f.Name, f.NonUTF8)
		clean, explicitDir, ok := sanitizeZipEntryPath(decoded)
		isDir := explicitDir || f.FileInfo().IsDir()
		isLink := f.Mode()&os.ModeSymlink != 0
		out = append(out, archiveEntry{
			CleanPath: clean,
			RawPath:   decoded,
			IsDir:     isDir,
			IsLink:    isLink,
			Unsafe:    !ok,
			Size:      int64(f.UncompressedSize64),
			Mtime:     f.Modified,
			Mode:      f.Mode(),
		})
	}
	return out, nil
}

func readTarEntryHeaders(r io.Reader) ([]archiveEntry, error) {
	tr := tar.NewReader(r)
	var out []archiveEntry
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("tar 読み取り失敗: %w", err)
		}
		raw := hdr.Name
		dec := decodeZipEntryName(raw, true)
		clean, isDir, ok := sanitizeZipEntryPath(dec)
		isLink := hdr.Typeflag == tar.TypeSymlink || hdr.Typeflag == tar.TypeLink
		if hdr.Typeflag == tar.TypeDir {
			isDir = true
		}
		trimmed := strings.Trim(strings.ReplaceAll(dec, `\`, "/"), "/")
		if !ok {
			if trimmed == "" || trimmed == "." {
				continue
			}
			out = append(out, archiveEntry{
				RawPath: raw,
				Unsafe:  true,
				Size:    hdr.Size,
				Mtime:   hdr.ModTime,
			})
			continue
		}
		if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeDir && !isLink {
			// tar PaxHeader 等のメタヘッダはスキップ
			if hdr.Typeflag == tar.TypeXHeader || hdr.Typeflag == tar.TypeXGlobalHeader || hdr.Typeflag == tar.TypeGNULongName || hdr.Typeflag == tar.TypeGNULongLink {
				continue
			}
		}
		out = append(out, archiveEntry{
			CleanPath: clean,
			RawPath:   raw,
			IsDir:     isDir,
			IsLink:    isLink,
			Size:      hdr.Size,
			Mtime:     hdr.ModTime,
			Mode:      os.FileMode(hdr.Mode),
		})
	}
	return out, nil
}

func readCompressedTarHeadersVia7z(app *AppConfig, sevenZipExe, hostArc string) ([]archiveEntry, error) {
	ctx, cancel := withCmdTimeout(context.Background(), app)
	defer cancel()
	cmd := exec.CommandContext(ctx, sevenZipExe, "x", "-y", "-p-", "-so", filepath.FromSlash(hostArc))
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	var errBuf bytes.Buffer
	cmd.Stderr = &errBuf
	cleanup, err := startManagedCmd(cmd)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	entries, tarErr := readTarEntryHeaders(stdout)
	if tarErr != nil {
		cancel()
	}
	_, _ = io.Copy(io.Discard, stdout)
	waitErr := cmd.Wait()
	if tarErr != nil {
		if msg := strings.TrimSpace(errBuf.String()); msg != "" {
			return nil, fmt.Errorf("%w (%s)", tarErr, firstLine(msg))
		}
		return nil, tarErr
	}
	if waitErr != nil {
		msg := strings.TrimSpace(errBuf.String())
		if msg == "" {
			msg = waitErr.Error()
		}
		return nil, fmt.Errorf("7z 展開エラー: %s", firstLine(msg))
	}
	return entries, nil
}

func readSevenZipSLTEntries(app *AppConfig, sevenZipExe, hostArc, kind string) ([]archiveEntry, error) {
	ctx, cancel := withCmdTimeout(context.Background(), app)
	defer cancel()
	cmd := exec.CommandContext(ctx, sevenZipExe, "l", "-y", "-p-", "-sccUTF-8", "-slt", filepath.FromSlash(hostArc))
	raw, err := managedCombinedOutput(cmd)
	if err != nil {
		return nil, fmt.Errorf("7z 一覧取得失敗 (%s): %s", filepath.Base(hostArc), firstLine(string(raw)))
	}
	return parseSevenZipSLTOutput(string(raw), hostArc, kind), nil
}

func parseSevenZipSLTOutput(outText, hostArc, kind string) []archiveEntry {
	lines := strings.Split(strings.ReplaceAll(outText, "\r\n", "\n"), "\n")
	inEntries := false
	cur := map[string]string{}
	var entries []archiveEntry

	flush := func() {
		if len(cur) == 0 {
			return
		}
		defer func() { cur = map[string]string{} }()
		rawPath := cur["Path"]
		if rawPath == "" {
			if kind == "zst" || kind == "xz" || kind == "bz2" || kind == "gz" {
				rawPath = archiveStem(filepath.Base(hostArc))
			} else {
				return
			}
		}
		dec := decodeZipEntryName(rawPath, true)
		isDir := cur["Folder"] == "+"
		if attrs := strings.ToUpper(cur["Attributes"]); strings.ContainsRune(attrs, 'D') {
			isDir = true
		}
		if modeStr := cur["Mode"]; strings.HasPrefix(modeStr, "d") {
			isDir = true
		}
		isLink := cur["Symbolic Link"] != "" || cur["Hard Link"] != "" || strings.HasPrefix(cur["Mode"], "l")
		if strings.ContainsRune(strings.ToUpper(cur["Attributes"]), 'L') {
			isLink = true
		}

		clean, cleanDir, ok := sanitizeZipEntryPath(dec)
		if cleanDir {
			isDir = true
		}
		var sz int64
		if cur["Size"] != "" {
			sz, _ = strconv.ParseInt(strings.TrimSpace(cur["Size"]), 10, 64)
		}
		mt := parseSevenZipTime(cur["Modified"])

		trimmed := strings.Trim(strings.ReplaceAll(dec, `\`, "/"), "/")
		if !ok {
			if trimmed == "" || trimmed == "." {
				return
			}
			entries = append(entries, archiveEntry{
				RawPath: rawPath,
				Unsafe:  true,
				Size:    sz,
				Mtime:   mt,
			})
			return
		}
		entries = append(entries, archiveEntry{
			CleanPath: clean,
			RawPath:   rawPath,
			IsDir:     isDir,
			IsLink:    isLink,
			Size:      sz,
			Mtime:     mt,
			Mode:      0o644,
		})
	}

	for _, line := range lines {
		if !inEntries {
			if strings.TrimSpace(line) == "----------" {
				inEntries = true
			}
			continue
		}
		if strings.TrimSpace(line) == "" {
			flush()
			continue
		}
		if eq := strings.Index(line, " = "); eq >= 0 {
			k := strings.TrimSpace(line[:eq])
			v := line[eq+3:]
			cur[k] = v
		}
	}
	flush()
	return entries
}

func parseSevenZipTime(s string) time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}
	}
	for _, layout := range []string{
		"2006-01-02 15:04:05.999999999",
		"2006-01-02 15:04:05",
		"2006-01-02 15:04",
	} {
		if t, err := time.ParseInLocation(layout, s, time.Local); err == nil {
			return t
		}
	}
	return time.Time{}
}

// --- 統一アーカイブ仮想フォルダ閲覧 & 読み取り ---

// listArchiveDir は .zip / .7z / .rar / .lzh / .tar / .tar.gz / .tar.zst 等の指定ディレクトリ直下を一覧化する。
func listArchiveDir(app *AppConfig, virtualDir string, showHidden bool, mode SortMode) ([]item, error) {
	hostArc, innerDir, ok := splitHostArchivePath(virtualDir)
	if !ok {
		return nil, fmt.Errorf("アーカイブが見つかりません: %s", virtualDir)
	}
	if isZipFile(hostArc) {
		return listZipDir(virtualDir, showHidden, mode)
	}
	allEntries, _, err := listArchiveAllEntries(app, hostArc)
	if err != nil {
		return nil, err
	}
	if innerDir != "" {
		cleanRem, _, cleanOK := sanitizeZipEntryPath(innerDir)
		if !cleanOK {
			return nil, fmt.Errorf("不正なアーカイブ内部パスです: %s", innerDir)
		}
		innerDir = cleanRem
	}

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
	curVirtualDir := hostArc
	if innerDir != "" {
		curVirtualDir = hostArc + "/" + innerDir
	}

	for _, ent := range allEntries {
		if ent.Unsafe || ent.IsLink || ent.CleanPath == "" {
			continue
		}
		if innerDir != "" && ent.CleanPath == innerDir && ent.IsDir {
			foundInner = true
			continue
		}
		rel := ent.CleanPath
		if prefix != "" {
			if !strings.HasPrefix(ent.CleanPath, prefix) {
				continue
			}
			foundInner = true
			rel = strings.TrimPrefix(ent.CleanPath, prefix)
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
			if ent.Mtime.After(acc.mtime) {
				acc.mtime = ent.Mtime
			}
			continue
		}
		if !showHidden && strings.HasPrefix(rel, ".") {
			continue
		}
		if ent.IsDir {
			acc := dirs[rel]
			if acc == nil {
				acc = &dirAccum{}
				dirs[rel] = acc
			}
			if ent.Mtime.After(acc.mtime) {
				acc.mtime = ent.Mtime
			}
			continue
		}
		entryPath := rel
		if innerDir != "" {
			entryPath = innerDir + "/" + rel
		}
		files[rel] = item{
			kind:       itFile,
			machine:    "local",
			path:       curVirtualDir + "/" + rel,
			name:       rel,
			size:       ent.Size,
			mtime:      ent.Mtime,
			hasStat:    true,
			isHidden:   strings.HasPrefix(rel, "."),
			zipArchive: hostArc,
			zipEntry:   entryPath,
		}
	}

	if !foundInner {
		return nil, fmt.Errorf("アーカイブ内にフォルダが見つかりません: %s", innerDir)
	}

	out := make([]item, 0, len(dirs)+len(files))
	for name, acc := range dirs {
		if _, dup := files[name]; dup {
			continue
		}
		entryPath := name
		if innerDir != "" {
			entryPath = innerDir + "/" + name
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
			zipArchive: hostArc,
			zipEntry:   entryPath,
		})
	}
	for _, fi := range files {
		out = append(out, fi)
	}
	sortEntriesWithMode(out, mode)
	return out, nil
}

// readArchiveEntryBytes は任意の対応アーカイブ内ファイルの先頭最大 maxBytes バイトを読む。
func readArchiveEntryBytes(app *AppConfig, it item, maxBytes int64) ([]byte, int64, time.Time, error) {
	if !it.inZip() || it.kind != itFile {
		return nil, 0, time.Time{}, errors.New("アーカイブ内ファイルではありません")
	}
	if isZipFile(it.zipArchive) {
		return readZipEntryBytes(it, maxBytes)
	}
	entries, kind, err := listArchiveAllEntries(app, it.zipArchive)
	if err != nil {
		return nil, 0, time.Time{}, err
	}
	var target *archiveEntry
	for i := range entries {
		e := &entries[i]
		if !e.Unsafe && !e.IsLink && !e.IsDir && e.CleanPath == it.zipEntry {
			target = e
			break
		}
	}
	if target == nil {
		return nil, 0, time.Time{}, fmt.Errorf("アーカイブ内にエントリが見つかりません: %s", it.zipEntry)
	}

	var data []byte
	if isTarWrappedKind(kind) {
		data, err = readTarSingleEntryBytes(app, it.zipArchive, kind, it.zipEntry, maxBytes)
	} else {
		data, err = readSevenZipSingleEntryBytes(app, it.zipArchive, kind, target.RawPath, maxBytes)
	}
	if err != nil {
		return nil, target.Size, target.Mtime, err
	}
	return data, target.Size, target.Mtime, nil
}

func readTarSingleEntryBytes(app *AppConfig, hostArc, kind, cleanTarget string, maxBytes int64) ([]byte, error) {
	var data []byte
	found := false
	err := walkTarStream(app, hostArc, kind, func(ent archiveEntry, tr io.Reader) error {
		if found {
			return nil
		}
		if ent.Unsafe || ent.IsLink || ent.IsDir || ent.CleanPath != cleanTarget {
			return nil
		}
		found = true
		var rErr error
		data, rErr = io.ReadAll(io.LimitReader(tr, maxBytes))
		return rErr
	})
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, fmt.Errorf("tar 内にエントリが見つかりません: %s", cleanTarget)
	}
	return data, nil
}

func readSevenZipSingleEntryBytes(app *AppConfig, hostArc, kind, rawEntry string, maxBytes int64) ([]byte, error) {
	tools := resolveArchiveTools(app)
	if !tools.Has7z {
		return nil, fmt.Errorf("7-Zip (7z) が見つからないため %s を読めません", filepath.Base(hostArc))
	}
	ctx, cancel := withCmdTimeout(context.Background(), app)
	defer cancel()
	args := []string{"e", "-y", "-p-", "-sccUTF-8", "-so", filepath.FromSlash(hostArc)}
	if rawEntry != "" && kind != "zst" && kind != "xz" && kind != "bz2" && kind != "gz" {
		args = append(args, "--", rawEntry)
	}
	cmd := exec.CommandContext(ctx, tools.SevenZipExe, args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	var errBuf bytes.Buffer
	cmd.Stderr = &errBuf
	cleanup, err := startManagedCmd(cmd)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	buf, rErr := io.ReadAll(io.LimitReader(stdout, maxBytes))
	earlyCanceled := false
	if rErr != nil || int64(len(buf)) >= maxBytes {
		earlyCanceled = rErr == nil && int64(len(buf)) >= maxBytes
		cancel()
	}
	_, _ = io.Copy(io.Discard, stdout)
	wErr := cmd.Wait()
	if rErr != nil {
		return nil, rErr
	}
	if wErr != nil && !earlyCanceled {
		return nil, fmt.Errorf("7z 読み込みエラー: %s", firstLine(errBuf.String()))
	}
	return buf, nil
}

// materializeArchiveItem はアーカイブ内ファイルをサイズ上限付きで一時キャッシュへ展開してローカルパスを返す。
func materializeArchiveItem(app *AppConfig, it item, maxBytes int64) (string, int64, time.Time, error) {
	if !it.inZip() || it.kind != itFile {
		return "", 0, time.Time{}, errors.New("アーカイブ内ファイルではありません")
	}
	if isZipFile(it.zipArchive) {
		return materializeZipItem(it, maxBytes)
	}
	entries, _, err := listArchiveAllEntries(app, it.zipArchive)
	if err != nil {
		return "", 0, time.Time{}, err
	}
	var target *archiveEntry
	for i := range entries {
		e := &entries[i]
		if !e.Unsafe && !e.IsLink && !e.IsDir && e.CleanPath == it.zipEntry {
			target = e
			break
		}
	}
	if target == nil {
		return "", 0, time.Time{}, fmt.Errorf("アーカイブ内にエントリが見つかりません: %s", it.zipEntry)
	}
	if target.Size > maxBytes {
		return "", target.Size, target.Mtime, fmt.Errorf("アーカイブ内ファイルが大きすぎます (%s > 上限 %s)", humanSize(target.Size), humanSize(maxBytes))
	}

	h := sha256.Sum256([]byte(it.zipArchive + "|" + zipFileStamp(it.zipArchive) + "|" + it.zipEntry))
	dir := zipCacheDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", target.Size, target.Mtime, err
	}
	targetFile := filepath.Join(dir, hex.EncodeToString(h[:16])+filepath.Ext(it.name))
	if fi, serr := os.Stat(targetFile); serr == nil && !fi.IsDir() {
		return filepath.ToSlash(targetFile), target.Size, target.Mtime, nil
	}

	data, _, _, rerr := readArchiveEntryBytes(app, it, maxBytes+1)
	if rerr != nil {
		return "", target.Size, target.Mtime, rerr
	}
	if int64(len(data)) > maxBytes {
		return "", target.Size, target.Mtime, fmt.Errorf("アーカイブ内ファイルの展開サイズが上限 (%s) を超えました", humanSize(maxBytes))
	}
	tmp := targetFile + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return "", target.Size, target.Mtime, err
	}
	if err := os.Rename(tmp, targetFile); err != nil {
		_ = os.Remove(tmp)
		return "", target.Size, target.Mtime, err
	}
	return filepath.ToSlash(targetFile), target.Size, target.Mtime, nil
}

// copyFromArchive はアーカイブ内のファイルまたは仮想フォルダを dstDir へ安全にコピー取り出しする。
func copyFromArchive(
	ctx context.Context,
	app *AppConfig,
	it item,
	dstDir string,
	autoFmt string,
	upd func(func(*TaskProgress)),
	askConflict func(ConflictPrompt) ConflictChoice,
) (bool, error) {
	if isZipFile(it.zipArchive) {
		return copyFromZip(ctx, it, dstDir, autoFmt, upd, askConflict)
	}
	entries, kind, err := listArchiveAllEntries(app, it.zipArchive)
	if err != nil {
		return false, err
	}

	if isTarWrappedKind(kind) {
		return copyFromTarArchive(ctx, app, it, kind, dstDir, autoFmt, upd, askConflict)
	}

	// 7z / rar / lzh / single compressed
	if it.kind == itFile {
		var target *archiveEntry
		for i := range entries {
			e := &entries[i]
			if !e.Unsafe && !e.IsLink && !e.IsDir && e.CleanPath == it.zipEntry {
				target = e
				break
			}
		}
		if target == nil {
			return false, fmt.Errorf("アーカイブ内にエントリが見つかりません: %s", it.zipEntry)
		}
		dstPath := strings.TrimRight(dstDir, "/") + "/" + it.name
		return extractOneSevenZipEntry(ctx, app, it.zipArchive, kind, *target, it.path, dstPath, autoFmt, upd, askConflict)
	}

	// ディレクトリ一括取り出し
	prefix := strings.TrimRight(it.zipEntry, "/") + "/"
	baseDstDir := strings.TrimRight(dstDir, "/") + "/" + it.name
	baseDstOS := filepath.FromSlash(baseDstDir)
	if err := os.MkdirAll(baseDstOS, 0o755); err != nil {
		return false, err
	}
	copiedAny := false
	for _, ent := range entries {
		if ctx.Err() != nil {
			return copiedAny, ctx.Err()
		}
		if ent.Unsafe || ent.IsLink {
			continue
		}
		if ent.CleanPath == it.zipEntry && ent.IsDir {
			copiedAny = true
			continue
		}
		if !strings.HasPrefix(ent.CleanPath, prefix) {
			continue
		}
		rel := strings.TrimPrefix(ent.CleanPath, prefix)
		if rel == "" {
			continue
		}
		targetOS, jerr := safeJoinUnder(baseDstOS, rel)
		if jerr != nil {
			return copiedAny, jerr
		}
		if ent.IsDir {
			if err := os.MkdirAll(targetOS, 0o755); err != nil {
				return copiedAny, err
			}
			copiedAny = true
			continue
		}
		srcVirtual := strings.TrimRight(it.zipArchive, "/") + "/" + ent.CleanPath
		ok, eerr := extractOneSevenZipEntry(ctx, app, it.zipArchive, kind, ent, srcVirtual, filepath.ToSlash(targetOS), autoFmt, upd, askConflict)
		if eerr != nil {
			return copiedAny, eerr
		}
		if ok {
			copiedAny = true
		}
	}
	if !copiedAny {
		return false, fmt.Errorf("アーカイブ内フォルダに展開できる項目がありません: %s", it.name)
	}
	return true, nil
}

func extractOneSevenZipEntry(
	ctx context.Context,
	app *AppConfig,
	hostArc, kind string,
	ent archiveEntry,
	srcDisplay, dstPath, autoFmt string,
	upd func(func(*TaskProgress)),
	askConflict func(ConflictPrompt) ConflictChoice,
) (bool, error) {
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if ent.Size > maxZipCopyFileBytes {
		return false, fmt.Errorf("アーカイブ内ファイルが上限 (%s) を超えています: %s", humanSize(maxZipCopyFileBytes), srcDisplay)
	}
	tools := resolveArchiveTools(app)
	if !tools.Has7z {
		return false, fmt.Errorf("7-Zip (7z) が見つからないため取り出せません")
	}

	args := []string{"e", "-y", "-p-", "-sccUTF-8", "-so", filepath.FromSlash(hostArc)}
	if ent.RawPath != "" && kind != "zst" && kind != "xz" && kind != "bz2" && kind != "gz" {
		args = append(args, "--", ent.RawPath)
	}
	subCtx, tcancel := withCmdTimeout(ctx, app)
	defer tcancel()
	cmd := exec.CommandContext(subCtx, tools.SevenZipExe, args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return false, err
	}
	var errBuf bytes.Buffer
	cmd.Stderr = &errBuf
	cleanup, err := startManagedCmd(cmd)
	if err != nil {
		return false, err
	}
	defer cleanup()
	done, werr := writeExtractedStreamFile(subCtx, stdout, srcDisplay, dstPath, ent.Size, ent.Mtime, 0o644, autoFmt, upd, askConflict)
	if werr != nil || !done {
		tcancel()
	}
	_, _ = io.Copy(io.Discard, stdout)
	waitErr := cmd.Wait()
	if werr != nil {
		return false, werr
	}
	if waitErr != nil {
		return false, fmt.Errorf("7z 取り出し失敗: %s", firstLine(errBuf.String()))
	}
	return done, nil
}

func writeExtractedStreamFile(
	ctx context.Context,
	r io.Reader,
	srcDisplay, dstPath string,
	declaredSize int64,
	mtime time.Time,
	mode os.FileMode,
	autoFmt string,
	upd func(func(*TaskProgress)),
	askConflict func(ConflictPrompt) ConflictChoice,
) (bool, error) {
	if declaredSize > maxZipCopyFileBytes {
		return false, fmt.Errorf("アーカイブ内ファイルが上限 (%s) を超えています: %s", humanSize(maxZipCopyFileBytes), srcDisplay)
	}
	dstOS := filepath.FromSlash(dstPath)
	if dfi, err := os.Lstat(dstOS); err == nil && !dfi.IsDir() && askConflict != nil {
		ch := askConflict(ConflictPrompt{
			SrcPath: srcDisplay,
			DstPath: dstPath,
			SrcSize: declaredSize,
			DstSize: dfi.Size(),
			SrcTime: mtime,
			DstTime: dfi.ModTime(),
		})
		switch ch.Action {
		case ConflictCancel:
			return false, context.Canceled
		case ConflictSkip:
			return false, nil
		case ConflictOverwriteNewer:
			if !mtime.After(dfi.ModTime()) {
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
	if mode.Perm() == 0 {
		mode = 0o644
	}
	out, err := os.OpenFile(dstOS, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode.Perm())
	if err != nil {
		return false, err
	}
	n, copyErr := io.Copy(out, io.LimitReader(r, maxZipCopyFileBytes+1))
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
		return false, fmt.Errorf("アーカイブ内ファイルの展開サイズが上限 (%s) を超えました: %s", humanSize(maxZipCopyFileBytes), srcDisplay)
	}
	if ctx.Err() != nil {
		_ = os.Remove(dstOS)
		return false, ctx.Err()
	}
	if !mtime.IsZero() {
		_ = os.Chtimes(dstOS, mtime, mtime)
	}
	if upd != nil {
		upd(func(p *TaskProgress) {
			p.DoneFiles++
			p.DoneBytes += n
		})
	}
	return true, nil
}

func walkTarStream(app *AppConfig, hostArc, kind string, fn func(ent archiveEntry, r io.Reader) error) error {
	var (
		tr  *tar.Reader
		cls []func()
	)
	defer func() {
		for i := len(cls) - 1; i >= 0; i-- {
			cls[i]()
		}
	}()

	if kind == "tar" || kind == "tar.gz" {
		f, err := os.Open(filepath.FromSlash(hostArc))
		if err != nil {
			return err
		}
		cls = append(cls, func() { _ = f.Close() })
		var r io.Reader = f
		if kind == "tar.gz" {
			gz, gerr := gzip.NewReader(f)
			if gerr != nil {
				return gerr
			}
			cls = append(cls, func() { _ = gz.Close() })
			r = gz
		}
		tr = tar.NewReader(r)
	} else {
		tools := resolveArchiveTools(app)
		if !tools.Has7z {
			return fmt.Errorf("7-Zip (7z) が見つからないため %s を読めません", filepath.Base(hostArc))
		}
		ctx, cancel := withCmdTimeout(context.Background(), app)
		defer cancel()
		cmd := exec.CommandContext(ctx, tools.SevenZipExe, "x", "-y", "-p-", "-so", filepath.FromSlash(hostArc))
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			return err
		}
		var errBuf bytes.Buffer
		cmd.Stderr = &errBuf
		cleanup, err := startManagedCmd(cmd)
		if err != nil {
			return err
		}
		defer cleanup()
		tr = tar.NewReader(stdout)
		var walkErr error
		for {
			if ctx.Err() != nil {
				walkErr = ctx.Err()
				break
			}
			hdr, err := tr.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				walkErr = fmt.Errorf("tar ストリームエラー: %w", err)
				break
			}
			ent, skip := tarHeaderToArchiveEntry(hdr)
			if skip {
				continue
			}
			if err := fn(ent, tr); err != nil {
				walkErr = err
				break
			}
		}
		if walkErr != nil {
			cancel()
		}
		_, _ = io.Copy(io.Discard, stdout)
		waitErr := cmd.Wait()
		if walkErr != nil {
			return walkErr
		}
		if waitErr != nil {
			return fmt.Errorf("7z 展開失敗: %s", firstLine(errBuf.String()))
		}
		return nil
	}

	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("tar 読み取りエラー: %w", err)
		}
		ent, skip := tarHeaderToArchiveEntry(hdr)
		if skip {
			continue
		}
		if err := fn(ent, tr); err != nil {
			return err
		}
	}
}

func tarHeaderToArchiveEntry(hdr *tar.Header) (archiveEntry, bool) {
	if hdr.Typeflag == tar.TypeXHeader || hdr.Typeflag == tar.TypeXGlobalHeader || hdr.Typeflag == tar.TypeGNULongName || hdr.Typeflag == tar.TypeGNULongLink {
		return archiveEntry{}, true
	}
	raw := hdr.Name
	dec := decodeZipEntryName(raw, true)
	clean, isDir, ok := sanitizeZipEntryPath(dec)
	isLink := hdr.Typeflag == tar.TypeSymlink || hdr.Typeflag == tar.TypeLink
	if hdr.Typeflag == tar.TypeDir {
		isDir = true
	}
	if !ok {
		trimmed := strings.Trim(strings.ReplaceAll(dec, `\`, "/"), "/")
		if trimmed == "" || trimmed == "." {
			return archiveEntry{}, true
		}
		return archiveEntry{RawPath: raw, Unsafe: true, Size: hdr.Size, Mtime: hdr.ModTime}, false
	}
	return archiveEntry{
		CleanPath: clean,
		RawPath:   raw,
		IsDir:     isDir,
		IsLink:    isLink,
		Size:      hdr.Size,
		Mtime:     hdr.ModTime,
		Mode:      os.FileMode(hdr.Mode),
	}, false
}

func copyFromTarArchive(
	ctx context.Context,
	app *AppConfig,
	it item,
	kind, dstDir, autoFmt string,
	upd func(func(*TaskProgress)),
	askConflict func(ConflictPrompt) ConflictChoice,
) (bool, error) {
	if it.kind == itFile {
		copied := false
		err := walkTarStream(app, it.zipArchive, kind, func(ent archiveEntry, r io.Reader) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if ent.Unsafe || ent.IsLink || ent.IsDir || ent.CleanPath != it.zipEntry {
				return nil
			}
			dstPath := strings.TrimRight(dstDir, "/") + "/" + it.name
			ok, werr := writeExtractedStreamFile(ctx, r, it.path, dstPath, ent.Size, ent.Mtime, ent.Mode, autoFmt, upd, askConflict)
			if werr != nil {
				return werr
			}
			copied = ok
			return nil
		})
		if err != nil {
			return copied, err
		}
		if !copied {
			return false, fmt.Errorf("アーカイブ内にエントリが見つかりません: %s", it.zipEntry)
		}
		return true, nil
	}

	prefix := strings.TrimRight(it.zipEntry, "/") + "/"
	baseDstDir := strings.TrimRight(dstDir, "/") + "/" + it.name
	baseDstOS := filepath.FromSlash(baseDstDir)
	if err := os.MkdirAll(baseDstOS, 0o755); err != nil {
		return false, err
	}
	copiedAny := false
	err := walkTarStream(app, it.zipArchive, kind, func(ent archiveEntry, r io.Reader) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if ent.Unsafe || ent.IsLink {
			return nil
		}
		if ent.CleanPath == it.zipEntry && ent.IsDir {
			copiedAny = true
			return nil
		}
		if !strings.HasPrefix(ent.CleanPath, prefix) {
			return nil
		}
		rel := strings.TrimPrefix(ent.CleanPath, prefix)
		if rel == "" {
			return nil
		}
		targetOS, jerr := safeJoinUnder(baseDstOS, rel)
		if jerr != nil {
			return jerr
		}
		if ent.IsDir {
			if err := os.MkdirAll(targetOS, 0o755); err != nil {
				return err
			}
			copiedAny = true
			return nil
		}
		srcVirtual := strings.TrimRight(it.zipArchive, "/") + "/" + ent.CleanPath
		ok, werr := writeExtractedStreamFile(ctx, r, srcVirtual, filepath.ToSlash(targetOS), ent.Size, ent.Mtime, ent.Mode, autoFmt, upd, askConflict)
		if werr != nil {
			return werr
		}
		if ok {
			copiedAny = true
		}
		return nil
	})
	if err != nil {
		return copiedAny, err
	}
	if !copiedAny {
		return false, fmt.Errorf("アーカイブ内フォルダに展開できる項目がありません: %s", it.name)
	}
	return true, nil
}

// --- 圧縮 (Pack / PackToCurr) ---

func packArchive(ctx context.Context, app *AppConfig, items []item, format, dstPath string, upd func(func(*TaskProgress))) error {
	norm := normalizePackFormat(format)
	if norm == "" {
		return fmt.Errorf("未対応の圧縮形式です: %s", format)
	}
	if len(items) == 0 {
		return errors.New("圧縮する項目がありません")
	}
	for _, it := range items {
		if it.remote() {
			return fmt.Errorf("リモートファイルの圧縮は未対応: %s", it.name)
		}
		if it.inZip() {
			return fmt.Errorf("アーカイブ内項目の再圧縮は未対応: %s", it.name)
		}
	}
	if isArchiveContainerPath(dstPath) {
		return errors.New("アーカイブ内には圧縮作成できません")
	}
	if ok, reason := packFormatAvailability(app, norm); !ok {
		return errors.New(reason)
	}

	switch norm {
	case "zip":
		return packZip(ctx, items, dstPath, upd)
	case "tar":
		return packTar(ctx, items, dstPath, false, upd)
	case "tar.gz":
		return packTar(ctx, items, dstPath, true, upd)
	case "7z":
		return packExternal7z(ctx, app, items, dstPath, upd)
	case "tar.zst":
		return packExternalTarZst(ctx, app, items, dstPath, upd)
	default:
		return fmt.Errorf("未対応の圧縮形式: %s", norm)
	}
}

func packTar(ctx context.Context, items []item, dstPath string, useGzip bool, upd func(func(*TaskProgress))) error {
	dstOS := filepath.FromSlash(dstPath)
	if err := os.MkdirAll(filepath.Dir(dstOS), 0o755); err != nil {
		return err
	}
	tmpOS := dstOS + ".tmp"
	f, err := os.Create(tmpOS)
	if err != nil {
		return err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpOS)
		}
	}()

	var (
		gw *gzip.Writer
		tw *tar.Writer
	)
	if useGzip {
		gw = gzip.NewWriter(f)
		tw = tar.NewWriter(gw)
	} else {
		tw = tar.NewWriter(f)
	}
	if upd != nil {
		upd(func(p *TaskProgress) { p.TotalFiles = len(items) })
	}

	for _, it := range items {
		if ctx.Err() != nil {
			_ = tw.Close()
			if gw != nil {
				_ = gw.Close()
			}
			_ = f.Close()
			return ctx.Err()
		}
		srcOS := filepath.FromSlash(it.path)
		fi, err := os.Lstat(srcOS)
		if err != nil {
			_ = tw.Close()
			if gw != nil {
				_ = gw.Close()
			}
			_ = f.Close()
			return err
		}
		if !fi.IsDir() {
			if err := addFileToTar(tw, srcOS, filepath.Base(srcOS), fi); err != nil {
				_ = tw.Close()
				if gw != nil {
					_ = gw.Close()
				}
				_ = f.Close()
				return err
			}
			if upd != nil {
				upd(func(p *TaskProgress) { p.DoneFiles++ })
			}
			continue
		}
		baseParent := filepath.Dir(srcOS)
		werr := filepath.WalkDir(srcOS, func(p string, d os.DirEntry, err error) error {
			if err != nil || ctx.Err() != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				return err
			}
			info, ierr := d.Info()
			if ierr != nil {
				return ierr
			}
			if info.Mode()&os.ModeSymlink != 0 {
				return nil
			}
			rel, rerr := filepath.Rel(baseParent, p)
			if rerr != nil {
				return rerr
			}
			rel = filepath.ToSlash(rel)
			if d.IsDir() {
				hdr, herr := tar.FileInfoHeader(info, "")
				if herr != nil {
					return herr
				}
				hdr.Name = strings.TrimSuffix(rel, "/") + "/"
				return tw.WriteHeader(hdr)
			}
			return addFileToTar(tw, p, rel, info)
		})
		if werr != nil {
			_ = tw.Close()
			if gw != nil {
				_ = gw.Close()
			}
			_ = f.Close()
			return werr
		}
		if upd != nil {
			upd(func(p *TaskProgress) { p.DoneFiles++ })
		}
	}

	if err := tw.Close(); err != nil {
		_ = f.Close()
		return err
	}
	if gw != nil {
		if err := gw.Close(); err != nil {
			_ = f.Close()
			return err
		}
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpOS, dstOS); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func addFileToTar(tw *tar.Writer, srcOS, tarName string, fi os.FileInfo) error {
	hdr, err := tar.FileInfoHeader(fi, "")
	if err != nil {
		return err
	}
	hdr.Name = filepath.ToSlash(tarName)
	if err := tw.WriteHeader(hdr); err != nil {
		return err
	}
	in, err := os.Open(srcOS)
	if err != nil {
		return err
	}
	defer in.Close()
	_, err = io.Copy(tw, in)
	return err
}

// preparePackWorkDir はすべての対象が同じ親フォルダにあればそのフォルダを返し、混在時は一時ディレクトリへ整理する。
func preparePackWorkDir(items []item) (workDir string, relNames []string, cleanup func(), err error) {
	if len(items) == 0 {
		return "", nil, func() {}, errors.New("対象項目がありません")
	}
	firstParent := filepath.Dir(filepath.FromSlash(items[0].path))
	sameParent := true
	seen := map[string]bool{}
	for _, it := range items {
		p := filepath.FromSlash(it.path)
		if !strings.EqualFold(filepath.Dir(p), firstParent) {
			sameParent = false
		}
		base := filepath.Base(p)
		if seen[strings.ToLower(base)] {
			return "", nil, func() {}, fmt.Errorf("同名項目が重複しています: %s", base)
		}
		seen[strings.ToLower(base)] = true
		relNames = append(relNames, base)
	}
	if sameParent {
		return firstParent, relNames, func() {}, nil
	}
	stage, err := os.MkdirTemp("", "nyancli-pack-*")
	if err != nil {
		return "", nil, func() {}, err
	}
	cleanFn := func() { _ = os.RemoveAll(stage) }
	for i, it := range items {
		src := filepath.FromSlash(it.path)
		dst := filepath.Join(stage, relNames[i])
		if copyErr := copyLocalTreeForPack(src, dst); copyErr != nil {
			cleanFn()
			return "", nil, func() {}, copyErr
		}
	}
	return stage, relNames, cleanFn, nil
}

func copyLocalTreeForPack(src, dst string) error {
	fi, err := os.Stat(src)
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		if lerr := os.Link(src, dst); lerr == nil {
			return nil
		}
		in, err := os.Open(src)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, fi.Mode().Perm())
		if err != nil {
			return err
		}
		_, cerr := io.Copy(out, in)
		_ = out.Close()
		if cerr == nil {
			_ = os.Chtimes(dst, fi.ModTime(), fi.ModTime())
		}
		return cerr
	}
	return filepath.WalkDir(src, func(p string, d os.DirEntry, werr error) error {
		if werr != nil {
			return werr
		}
		rel, _ := filepath.Rel(src, p)
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		return copyLocalTreeForPack(p, target)
	})
}

func packExternal7z(ctx context.Context, app *AppConfig, items []item, dstPath string, upd func(func(*TaskProgress))) error {
	tools := resolveArchiveTools(app)
	if !tools.Has7z {
		return errors.New("7-Zip (7z) が見つからないため 7z 圧縮できません")
	}
	workDir, names, cleanFn, err := preparePackWorkDir(items)
	if err != nil {
		return err
	}
	defer cleanFn()

	dstOS := filepath.FromSlash(dstPath)
	if err := os.MkdirAll(filepath.Dir(dstOS), 0o755); err != nil {
		return err
	}
	tmpOS := dstOS + ".tmp.7z"
	_ = os.Remove(tmpOS)
	if upd != nil {
		upd(func(p *TaskProgress) { p.TotalFiles = len(names) })
	}

	args := []string{"a", "-y", "-sccUTF-8", "-t7z", "-m0=lzma2", tmpOS, "--"}
	args = append(args, names...)
	tctx, tcancel := withCmdTimeout(ctx, app)
	defer tcancel()
	cmd := exec.CommandContext(tctx, tools.SevenZipExe, args...)
	cmd.Dir = workDir
	raw, err := managedCombinedOutput(cmd)
	if err != nil {
		_ = os.Remove(tmpOS)
		return fmt.Errorf("7z 圧縮失敗: %s", firstLine(string(raw)))
	}
	_ = os.Remove(dstOS)
	if err := os.Rename(tmpOS, dstOS); err != nil {
		_ = os.Remove(tmpOS)
		return err
	}
	if upd != nil {
		upd(func(p *TaskProgress) { p.DoneFiles = len(names) })
	}
	return nil
}

func packExternalTarZst(ctx context.Context, app *AppConfig, items []item, dstPath string, upd func(func(*TaskProgress))) error {
	tools := resolveArchiveTools(app)
	if !tools.Has7z {
		return errors.New("7-Zip (7z) が見つからないため tar.zst 圧縮できません")
	}
	dstOS := filepath.FromSlash(dstPath)
	if err := os.MkdirAll(filepath.Dir(dstOS), 0o755); err != nil {
		return err
	}
	tmpOut := dstOS + ".tmp.tar.zst"
	_ = os.Remove(tmpOut)
	if upd != nil {
		upd(func(p *TaskProgress) { p.TotalFiles = len(items) })
	}

	switch {
	case tools.SevenZipCanCreateZst:
		tmpTar := dstOS + ".tmp.tar"
		_ = os.Remove(tmpTar)
		defer os.Remove(tmpTar)
		if err := packTar(ctx, items, filepath.ToSlash(tmpTar), false, nil); err != nil {
			return err
		}
		tctx, tcancel := withCmdTimeout(ctx, app)
		defer tcancel()
		cmd := exec.CommandContext(tctx, tools.SevenZipExe, "a", "-y", "-tzstd", tmpOut, tmpTar)
		if raw, err := managedCombinedOutput(cmd); err != nil {
			_ = os.Remove(tmpOut)
			return fmt.Errorf("7z zstd 圧縮失敗: %s", firstLine(string(raw)))
		}
	case tools.TarExe != "" && tools.TarHasZstd:
		workDir, names, cleanFn, err := preparePackWorkDir(items)
		if err != nil {
			return err
		}
		defer cleanFn()
		args := []string{"-C", workDir, "--zstd", "-cf", tmpOut, "--"}
		args = append(args, names...)
		tctx, tcancel := withCmdTimeout(ctx, app)
		defer tcancel()
		cmd := exec.CommandContext(tctx, tools.TarExe, args...)
		if raw, err := managedCombinedOutput(cmd); err != nil {
			_ = os.Remove(tmpOut)
			return fmt.Errorf("tar.zst 圧縮失敗: %s", firstLine(string(raw)))
		}
	case tools.ZstdExe != "":
		tmpTar := dstOS + ".tmp.tar"
		_ = os.Remove(tmpTar)
		defer os.Remove(tmpTar)
		if err := packTar(ctx, items, filepath.ToSlash(tmpTar), false, nil); err != nil {
			return err
		}
		tctx, tcancel := withCmdTimeout(ctx, app)
		defer tcancel()
		cmd := exec.CommandContext(tctx, tools.ZstdExe, "-f", "-q", "-o", tmpOut, tmpTar)
		if raw, err := managedCombinedOutput(cmd); err != nil {
			_ = os.Remove(tmpOut)
			return fmt.Errorf("zstd 圧縮失敗: %s", firstLine(string(raw)))
		}
	default:
		return errors.New("tar.zst 作成ツール (zstd作成対応7-Zip / tar --zstd / zstd) が見つかりません")
	}

	_ = os.Remove(dstOS)
	if err := os.Rename(tmpOut, dstOS); err != nil {
		_ = os.Remove(tmpOut)
		return err
	}
	if upd != nil {
		upd(func(p *TaskProgress) { p.DoneFiles = len(items) })
	}
	return nil
}

// --- 解凍 (UnPack / UnPackToCurr) ---

// unpackArchiveCD2 は任意対応形式のアーカイブを dstDir へ解凍する。
// cdMode: "cd" (常にサブフォルダ作成), "cd2" (ルート複数項目時のみサブフォルダ作成), "" / "flat" (直下展開)。
func unpackArchiveCD2(
	ctx context.Context,
	app *AppConfig,
	arcPath, dstDir, cdMode string,
	overwrite bool,
	upd func(func(*TaskProgress)),
	askConflict func(ConflictPrompt) ConflictChoice,
) (string, error) {
	kind := detectArchiveKind(arcPath)
	if kind == "" {
		return "", fmt.Errorf("未対応のアーカイブ形式です: %s", filepath.Base(arcPath))
	}
	if kind == "zip" && (cdMode == "cd2" || cdMode == "") && overwrite {
		return unpackZipCD2(ctx, arcPath, dstDir, cdMode == "cd2", upd)
	}
	if ok, reason := canReadArchiveFormat(app, arcPath); !ok {
		return "", errors.New(reason)
	}

	entries, _, err := listArchiveAllEntries(app, arcPath)
	if err != nil {
		return "", err
	}

	roots := map[string]bool{}
	var safeCount int
	for _, ent := range entries {
		if ent.Unsafe || ent.IsLink || ent.CleanPath == "" {
			continue
		}
		top, _, _ := strings.Cut(ent.CleanPath, "/")
		if top != "" {
			roots[top] = true
		}
		safeCount++
	}

	outDir := strings.TrimRight(dstDir, "/")
	switch cdMode {
	case "cd":
		outDir = outDir + "/" + archiveStem(arcPath)
	case "cd2":
		if len(roots) > 1 {
			outDir = outDir + "/" + archiveStem(arcPath)
		}
	}
	outOS := filepath.FromSlash(outDir)
	if err := os.MkdirAll(outOS, 0o755); err != nil {
		return "", err
	}

	var effConflict func(ConflictPrompt) ConflictChoice
	if !overwrite {
		effConflict = askConflict
	}
	if upd != nil {
		upd(func(p *TaskProgress) { p.TotalFiles = safeCount })
	}

	if kind == "zip" {
		// _CD や _OW なしの衝突解決付き ZIP 展開
		return outDir, extractZipAllSafe(ctx, arcPath, outOS, effConflict, upd)
	}
	if isTarWrappedKind(kind) {
		err = walkTarStream(app, arcPath, kind, func(ent archiveEntry, r io.Reader) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if ent.Unsafe || ent.IsLink || ent.CleanPath == "" {
				return nil
			}
			targetOS, jerr := safeJoinUnder(outOS, ent.CleanPath)
			if jerr != nil {
				return nil
			}
			if ent.IsDir {
				if merr := os.MkdirAll(targetOS, 0o755); merr != nil {
					return merr
				}
				if upd != nil {
					upd(func(p *TaskProgress) { p.DoneFiles++ })
				}
				return nil
			}
			_, werr := writeExtractedStreamFile(ctx, r, arcPath+"/"+ent.CleanPath, filepath.ToSlash(targetOS), ent.Size, ent.Mtime, ent.Mode, `\N_\SN(1)`, upd, effConflict)
			return werr
		})
		return outDir, err
	}

	// 7z / rar / lzh / single compressed
	if err := extractSevenZipAllSafe(ctx, app, arcPath, kind, entries, outOS, upd, effConflict); err != nil {
		return outDir, err
	}
	return outDir, nil
}

func extractZipAllSafe(
	ctx context.Context,
	zipPath, outOS string,
	askConflict func(ConflictPrompt) ConflictChoice,
	upd func(func(*TaskProgress)),
) error {
	zr, err := openZipReaderClean(zipPath)
	if err != nil {
		return err
	}
	defer zr.Close()
	for _, f := range zr.File {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		decoded := decodeZipEntryName(f.Name, f.NonUTF8)
		cleanRel, isExplicitDir, ok := sanitizeZipEntryPath(decoded)
		if !ok {
			continue
		}
		targetOS, jerr := safeJoinUnder(outOS, cleanRel)
		if jerr != nil {
			continue
		}
		if isExplicitDir || f.FileInfo().IsDir() {
			_ = os.MkdirAll(targetOS, 0o755)
			if upd != nil {
				upd(func(p *TaskProgress) { p.DoneFiles++ })
			}
			continue
		}
		_, err := extractOneZipFile(ctx, f, zipPath+"/"+cleanRel, filepath.ToSlash(targetOS), `\N_\SN(1)`, upd, askConflict)
		if err != nil {
			return err
		}
	}
	return nil
}

func extractSevenZipAllSafe(
	ctx context.Context,
	app *AppConfig,
	hostArc, kind string,
	entries []archiveEntry,
	outOS string,
	upd func(func(*TaskProgress)),
	askConflict func(ConflictPrompt) ConflictChoice,
) error {
	if kind == "zst" || kind == "xz" || kind == "bz2" || kind == "gz" {
		for _, ent := range entries {
			if ent.Unsafe || ent.IsLink || ent.IsDir || ent.CleanPath == "" {
				continue
			}
			targetOS, jerr := safeJoinUnder(outOS, ent.CleanPath)
			if jerr != nil {
				continue
			}
			if _, err := extractOneSevenZipEntry(ctx, app, hostArc, kind, ent, hostArc+"/"+ent.CleanPath, filepath.ToSlash(targetOS), `\N_\SN(1)`, upd, askConflict); err != nil {
				return err
			}
		}
		return nil
	}

	// 全ファイルが安全かつワイルドカード文字無しなら 7z x + listfile で高速一括展開し、それ以外は安全なファイル単位で抽出
	hasUnsafeOrWild := false
	var safeRawNames []string
	for _, ent := range entries {
		if ent.Unsafe || ent.IsLink {
			hasUnsafeOrWild = true
			continue
		}
		if ent.Size > maxZipCopyFileBytes {
			return fmt.Errorf("アーカイブ内ファイルが上限 (%s) を超えています: %s", humanSize(maxZipCopyFileBytes), ent.CleanPath)
		}
		if strings.ContainsAny(ent.RawPath, "*?") {
			hasUnsafeOrWild = true
		}
		if ent.RawPath != "" {
			safeRawNames = append(safeRawNames, ent.RawPath)
		}
	}
	if len(safeRawNames) == 0 {
		return nil
	}

	if !hasUnsafeOrWild {
		tools := resolveArchiveTools(app)
		if !tools.Has7z {
			return errors.New("7-Zip (7z) が見つからないため解凍できません")
		}
		stage, err := os.MkdirTemp("", "nyancli-unpack-*")
		if err != nil {
			return err
		}
		defer os.RemoveAll(stage)

		tctx, tcancel := withCmdTimeout(ctx, app)
		defer tcancel()
		cmd := exec.CommandContext(tctx, tools.SevenZipExe, "x", "-y", "-p-", "-sccUTF-8", "-o"+stage, filepath.FromSlash(hostArc))
		rawOut, xErr := managedCombinedOutput(cmd)
		if xErr != nil {
			return fmt.Errorf("7z 解凍失敗: %s", firstLine(string(rawOut)))
		}
		return transferVerifiedStagingDir(ctx, stage, outOS, askConflict, upd)
	}

	// 安全な項目だけを1つずつストリーム展開 (Zip Slip・symlink 混在アーカイブ対策)
	for _, ent := range entries {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if ent.Unsafe || ent.IsLink || ent.CleanPath == "" {
			continue
		}
		targetOS, jerr := safeJoinUnder(outOS, ent.CleanPath)
		if jerr != nil {
			continue
		}
		if ent.IsDir {
			if err := os.MkdirAll(targetOS, 0o755); err != nil {
				return err
			}
			if upd != nil {
				upd(func(p *TaskProgress) { p.DoneFiles++ })
			}
			continue
		}
		if _, err := extractOneSevenZipEntry(ctx, app, hostArc, kind, ent, hostArc+"/"+ent.CleanPath, filepath.ToSlash(targetOS), `\N_\SN(1)`, upd, askConflict); err != nil {
			return err
		}
	}
	return nil
}

func transferVerifiedStagingDir(
	ctx context.Context,
	stage, outOS string,
	askConflict func(ConflictPrompt) ConflictChoice,
	upd func(func(*TaskProgress)),
) error {
	return filepath.WalkDir(stage, func(p string, d os.DirEntry, werr error) error {
		if werr != nil || ctx.Err() != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return werr
		}
		if p == stage {
			return nil
		}
		info, ierr := os.Lstat(p)
		if ierr != nil {
			return nil
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil
		}
		rel, rerr := filepath.Rel(stage, p)
		if rerr != nil {
			return nil
		}
		targetOS, jerr := safeJoinUnder(outOS, filepath.ToSlash(rel))
		if jerr != nil {
			return nil
		}
		if info.IsDir() {
			return os.MkdirAll(targetOS, 0o755)
		}
		if info.Size() > maxZipCopyFileBytes {
			return fmt.Errorf("展開ファイルが上限 (%s) を超えました: %s", humanSize(maxZipCopyFileBytes), filepath.ToSlash(rel))
		}
		in, err := os.Open(p)
		if err != nil {
			return err
		}
		defer in.Close()
		_, wErr := writeExtractedStreamFile(ctx, in, filepath.ToSlash(rel), filepath.ToSlash(targetOS), info.Size(), info.ModTime(), info.Mode(), `\N_\SN(1)`, upd, askConflict)
		return wErr
	})
}

// --- TestArchive / ListArchive / UpdateFromArc ---

type archiveTestResult struct {
	Paths  []string
	Lines  []string
	Passed int
	Failed int
}

type archiveListResult struct {
	Mode      string // "log", "cc", "ls", "file"
	OutFile   string
	Report    string
	LogLines  []string
	FileCount int
	ArcCount  int
}

func testSingleArchiveFile(ctx context.Context, app *AppConfig, arcPath string) error {
	kind := detectArchiveKind(arcPath)
	if kind == "" {
		return fmt.Errorf("未対応のアーカイブ形式です: %s", filepath.Base(arcPath))
	}
	if ok, reason := canReadArchiveFormat(app, arcPath); !ok {
		return errors.New(reason)
	}
	switch kind {
	case "zip":
		zr, err := openZipReaderClean(arcPath)
		if err != nil {
			return err
		}
		defer zr.Close()
		for _, f := range zr.File {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			rc, err := f.Open()
			if err != nil {
				return fmt.Errorf("%s: %w", f.Name, err)
			}
			_, cerr := io.Copy(io.Discard, io.LimitReader(rc, maxZipCopyFileBytes+1))
			closeErr := rc.Close()
			if cerr != nil {
				return fmt.Errorf("%s: %w", f.Name, cerr)
			}
			if closeErr != nil {
				return fmt.Errorf("%s: %w", f.Name, closeErr)
			}
		}
		return nil
	case "tar", "tar.gz":
		return walkTarStream(app, arcPath, kind, func(ent archiveEntry, r io.Reader) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			_, err := io.Copy(io.Discard, io.LimitReader(r, maxZipCopyFileBytes+1))
			return err
		})
	default:
		tools := resolveArchiveTools(app)
		tctx, tcancel := withCmdTimeout(ctx, app)
		defer tcancel()
		cmd := exec.CommandContext(tctx, tools.SevenZipExe, "t", "-y", "-p-", "-sccUTF-8", filepath.FromSlash(arcPath))
		if raw, err := managedCombinedOutput(cmd); err != nil {
			return fmt.Errorf("7z 検査失敗: %s", firstLine(string(raw)))
		}
		if isTarWrappedKind(kind) {
			return walkTarStream(app, arcPath, kind, func(ent archiveEntry, r io.Reader) error {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				_, err := io.Copy(io.Discard, io.LimitReader(r, maxZipCopyFileBytes+1))
				return err
			})
		}
		return nil
	}
}

func buildArchiveListReport(app *AppConfig, arcs []item) (archiveListResult, error) {
	var (
		sections []string
		logLines []string
		totalEnt int
	)
	for _, a := range arcs {
		entries, kind, err := listArchiveAllEntries(app, a.path)
		if err != nil {
			return archiveListResult{}, err
		}
		var totalSize int64
		var fileCnt, dirCnt, unsafeCnt int
		var body []string
		for _, e := range entries {
			if e.Unsafe {
				unsafeCnt++
				body = append(body, fmt.Sprintf("  [UNSAFE!] %10s  %s", "-", e.RawPath))
				continue
			}
			if e.IsLink {
				unsafeCnt++
				body = append(body, fmt.Sprintf("  [SYMLINK] %10s  %s", "-", e.CleanPath))
				continue
			}
			tmStr := "                   "
			if !e.Mtime.IsZero() {
				tmStr = e.Mtime.Format("2006-01-02 15:04:05")
			}
			if e.IsDir {
				dirCnt++
				body = append(body, fmt.Sprintf("  <DIR>     %10s  %s  %s/", "-", tmStr, e.CleanPath))
			} else {
				fileCnt++
				totalSize += e.Size
				body = append(body, fmt.Sprintf("  %9s %s  %s", humanSize(e.Size), tmStr, e.CleanPath))
			}
		}
		sort.Strings(body)
		head := fmt.Sprintf("# %s (%s) — ファイル %d / フォルダ %d / 合計 %s",
			a.path, strings.ToUpper(kind), fileCnt, dirCnt, humanSize(totalSize))
		if unsafeCnt > 0 {
			head += fmt.Sprintf(" (危険/リンク除外 %d件)", unsafeCnt)
		}
		sec := head + "\n" + strings.Repeat("-", 64)
		if len(body) > 0 {
			sec += "\n" + strings.Join(body, "\n")
		}
		sections = append(sections, sec)

		logLines = append(logLines, head)
		for i, ln := range body {
			if i >= 100 {
				logLines = append(logLines, fmt.Sprintf("  …ほか %d 行", len(body)-100))
				break
			}
			logLines = append(logLines, ln)
		}
		totalEnt += fileCnt + dirCnt
	}
	report := strings.Join(sections, "\n\n") + "\n"
	return archiveListResult{
		Report:    report,
		LogLines:  logLines,
		FileCount: totalEnt,
		ArcCount:  len(arcs),
	}, nil
}

// resolveUpdateFromArcTargetDir はアーカイブ名に沿った既存展開先フォルダ (dstDir/stem または dstDir) を解決する。
func resolveUpdateFromArcTargetDir(app *AppConfig, arcPath, dstDir string) (string, error) {
	entries, _, err := listArchiveAllEntries(app, arcPath)
	if err != nil {
		return dstDir, err
	}
	sub := filepath.ToSlash(filepath.Join(filepath.FromSlash(dstDir), archiveStem(arcPath)))
	fi, sErr := os.Stat(filepath.FromSlash(sub))
	if sErr != nil || !fi.IsDir() {
		return dstDir, nil
	}
	directHits, subHits := 0, 0
	for _, e := range entries {
		if e.Unsafe || e.IsLink || e.IsDir || e.CleanPath == "" {
			continue
		}
		if dfi, err := os.Stat(filepath.Join(filepath.FromSlash(dstDir), filepath.FromSlash(e.CleanPath))); err == nil && !dfi.IsDir() {
			directHits++
		}
		if sfi, err := os.Stat(filepath.Join(filepath.FromSlash(sub), filepath.FromSlash(e.CleanPath))); err == nil && !sfi.IsDir() {
			subHits++
		}
	}
	if subHits > directHits {
		return sub, nil
	}
	return dstDir, nil
}

// updateFromArchive は dstDir 配下に既に存在するファイルのうちアーカイブ側が新しいものだけを上書き更新する。
func updateFromArchive(
	ctx context.Context,
	app *AppConfig,
	arcPath, dstDir string,
	upd func(func(*TaskProgress)),
) (updated int, skipped int, err error) {
	entries, kind, err := listArchiveAllEntries(app, arcPath)
	if err != nil {
		return 0, 0, err
	}
	dstOS := filepath.FromSlash(dstDir)

	// 既存かつ新しいファイルだけを絞り込む
	toUpdate := map[string]archiveEntry{}
	for _, e := range entries {
		if ctx.Err() != nil {
			return 0, skipped, ctx.Err()
		}
		if e.Unsafe || e.IsLink || e.IsDir || e.CleanPath == "" {
			continue
		}
		targetOS, jerr := safeJoinUnder(dstOS, e.CleanPath)
		if jerr != nil {
			continue
		}
		dfi, lerr := os.Lstat(targetOS)
		if lerr != nil || dfi.IsDir() || dfi.Mode()&os.ModeSymlink != 0 {
			continue
		}
		if e.Mtime.After(dfi.ModTime()) {
			toUpdate[e.CleanPath] = e
		} else {
			skipped++
		}
	}
	if len(toUpdate) == 0 {
		return 0, skipped, nil
	}
	if upd != nil {
		upd(func(p *TaskProgress) { p.TotalFiles = len(toUpdate) })
	}

	if kind == "zip" {
		zr, err := openZipReaderClean(arcPath)
		if err != nil {
			return 0, skipped, err
		}
		defer zr.Close()
		for _, f := range zr.File {
			dec := decodeZipEntryName(f.Name, f.NonUTF8)
			clean, isDir, ok := sanitizeZipEntryPath(dec)
			if !ok || isDir || f.FileInfo().IsDir() {
				continue
			}
			if _, want := toUpdate[clean]; !want {
				continue
			}
			targetOS, _ := safeJoinUnder(dstOS, clean)
			done, werr := extractOneZipFile(ctx, f, arcPath+"/"+clean, filepath.ToSlash(targetOS), `\N_\SN(1)`, upd, nil)
			if werr != nil {
				return updated, skipped, werr
			}
			if done {
				updated++
			}
		}
		return updated, skipped, nil
	}

	if isTarWrappedKind(kind) {
		err = walkTarStream(app, arcPath, kind, func(ent archiveEntry, r io.Reader) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if ent.Unsafe || ent.IsLink || ent.IsDir {
				return nil
			}
			if _, want := toUpdate[ent.CleanPath]; !want {
				return nil
			}
			targetOS, _ := safeJoinUnder(dstOS, ent.CleanPath)
			done, werr := writeExtractedStreamFile(ctx, r, arcPath+"/"+ent.CleanPath, filepath.ToSlash(targetOS), ent.Size, ent.Mtime, ent.Mode, `\N_\SN(1)`, upd, nil)
			if werr != nil {
				return werr
			}
			if done {
				updated++
			}
			return nil
		})
		return updated, skipped, err
	}

	for clean, ent := range toUpdate {
		if ctx.Err() != nil {
			return updated, skipped, ctx.Err()
		}
		targetOS, _ := safeJoinUnder(dstOS, clean)
		done, werr := extractOneSevenZipEntry(ctx, app, arcPath, kind, ent, arcPath+"/"+clean, filepath.ToSlash(targetOS), `\N_\SN(1)`, upd, nil)
		if werr != nil {
			return updated, skipped, werr
		}
		if done {
			updated++
		}
	}
	return updated, skipped, nil
}

// updateFilesFromNewestArchive は UpdateFromArc_UN 用: searchDirs 内の最新アーカイブから既存ファイル群を更新する。
func updateFilesFromNewestArchive(
	ctx context.Context,
	app *AppConfig,
	baseDir string,
	targets []item,
	searchDirs []string,
	upd func(func(*TaskProgress)),
) (updated int, matchedArc string, err error) {
	type arcCand struct {
		path  string
		mtime time.Time
	}
	var arcs []arcCand
	seenArc := map[string]bool{}
	for _, sd := range searchDirs {
		if sd == "" {
			continue
		}
		ents, rerr := os.ReadDir(filepath.FromSlash(sd))
		if rerr != nil {
			continue
		}
		for _, de := range ents {
			if de.IsDir() || !isArchiveFile(de.Name()) {
				continue
			}
			ap := filepath.ToSlash(filepath.Join(filepath.FromSlash(sd), de.Name()))
			low := strings.ToLower(ap)
			if seenArc[low] {
				continue
			}
			seenArc[low] = true
			if fi, serr := de.Info(); serr == nil {
				arcs = append(arcs, arcCand{path: ap, mtime: fi.ModTime()})
			}
		}
	}
	sort.Slice(arcs, func(i, j int) bool { return arcs[i].mtime.After(arcs[j].mtime) })
	if len(arcs) == 0 {
		return 0, "", errors.New("参照フォルダにアーカイブが見つかりません")
	}

	wantFiles := map[string]bool{}
	for _, t := range targets {
		if t.kind == itFile {
			wantFiles[t.name] = true
		}
	}
	if len(wantFiles) == 0 {
		return 0, "", errors.New("更新対象のファイルが選ばれていません")
	}

	for _, ac := range arcs {
		if ok, _ := canReadArchiveFormat(app, ac.path); !ok {
			continue
		}
		entries, kind, lerr := listArchiveAllEntries(app, ac.path)
		if lerr != nil {
			continue
		}
		type matchInfo struct {
			ent     archiveEntry
			target  string
			diskMod time.Time
		}
		var matches []matchInfo
		for _, e := range entries {
			if e.Unsafe || e.IsLink || e.IsDir || e.CleanPath == "" {
				continue
			}
			base := filepath.Base(filepath.FromSlash(e.CleanPath))
			// 直下名またはターゲット一覧で名前が一致する既存ファイルのみ対象
			if !wantFiles[base] && !wantFiles[e.CleanPath] {
				continue
			}
			diskOS := filepath.Join(filepath.FromSlash(baseDir), base)
			dfi, serr := os.Stat(diskOS)
			if serr != nil || dfi.IsDir() {
				continue
			}
			if e.Mtime.After(dfi.ModTime()) {
				matches = append(matches, matchInfo{ent: e, target: filepath.ToSlash(diskOS), diskMod: dfi.ModTime()})
			}
		}
		if len(matches) == 0 {
			continue
		}
		matchedArc = ac.path
		if upd != nil {
			upd(func(p *TaskProgress) { p.TotalFiles = len(matches) })
		}
		if kind == "zip" {
			zr, zerr := openZipReaderClean(ac.path)
			if zerr != nil {
				return 0, matchedArc, zerr
			}
			for _, m := range matches {
				if f, ok := findZipFileByCleanPath(zr, m.ent.CleanPath); ok {
					done, werr := extractOneZipFile(ctx, f, ac.path+"/"+m.ent.CleanPath, m.target, `\N_\SN(1)`, upd, nil)
					if werr != nil {
						_ = zr.Close()
						return updated, matchedArc, werr
					}
					if done {
						updated++
					}
				}
			}
			_ = zr.Close()
			return updated, matchedArc, nil
		}
		if isTarWrappedKind(kind) {
			wantSet := map[string]string{}
			for _, m := range matches {
				wantSet[m.ent.CleanPath] = m.target
			}
			werr := walkTarStream(app, ac.path, kind, func(ent archiveEntry, r io.Reader) error {
				tgt, ok := wantSet[ent.CleanPath]
				if !ok {
					return nil
				}
				done, eerr := writeExtractedStreamFile(ctx, r, ac.path+"/"+ent.CleanPath, tgt, ent.Size, ent.Mtime, ent.Mode, `\N_\SN(1)`, upd, nil)
				if eerr != nil {
					return eerr
				}
				if done {
					updated++
				}
				return nil
			})
			return updated, matchedArc, werr
		}
		for _, m := range matches {
			done, eerr := extractOneSevenZipEntry(ctx, app, ac.path, kind, m.ent, ac.path+"/"+m.ent.CleanPath, m.target, `\N_\SN(1)`, upd, nil)
			if eerr != nil {
				return updated, matchedArc, eerr
			}
			if done {
				updated++
			}
		}
		return updated, matchedArc, nil
	}
	return 0, "", nil
}
