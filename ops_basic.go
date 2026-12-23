package main

import (
	"context"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"fmt"
	"hash"
	"hash/crc32"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// --- Path & Destination Helpers ---

func fileStemFold(name string) string {
	ext := filepath.Ext(name)
	if ext == "" || ext == name {
		return strings.ToLower(name)
	}
	return strings.ToLower(name[:len(name)-len(ext)])
}

func localRootPath(p string) string {
	s := normLocal(p)
	if len(s) >= 2 && s[1] == ':' {
		return strings.ToUpper(s[:1]) + ":/"
	}
	if strings.HasPrefix(s, "//") {
		rest := strings.TrimPrefix(s, "//")
		parts := strings.SplitN(rest, "/", 3)
		if len(parts) >= 2 && parts[0] != "" && parts[1] != "" {
			return "//" + parts[0] + "/" + parts[1]
		}
		return "/"
	}
	return "/"
}

// parseDestPath は送り先入力 ("/path", "C:/dir", "machine:/dir", "~/sub", 相対パス) を解釈する。
func parseDestPath(raw, baseLocalDir string, machines []string) (machine, dstDir string, isLocal bool, err error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", "", false, fmt.Errorf("送り先フォルダを指定してください")
	}
	if isArchiveContainerPath(s) {
		return "", "", false, fmt.Errorf("アーカイブの中は読み取り専用のため書き込みできない")
	}
	// remote "machine:/path" 判定 (Windows の "C:" と区別する)
	if idx := strings.IndexByte(s, ':'); idx > 1 {
		cand := s[:idx]
		for _, mc := range machines {
			if mc != "" && mc != "local" && strings.EqualFold(mc, cand) {
				rp := "/" + strings.TrimLeft(filepath.ToSlash(s[idx+1:]), "/")
				if rp != "/" {
					rp = path.Clean(rp)
				}
				return mc, rp, false, nil
			}
		}
	}
	if strings.HasPrefix(s, "~/") || s == "~" {
		if home, herr := os.UserHomeDir(); herr == nil {
			rest := strings.TrimPrefix(strings.TrimPrefix(s, "~"), "/")
			if rest == "" {
				s = home
			} else {
				s = filepath.Join(home, filepath.FromSlash(rest))
			}
		}
	} else if !filepath.IsAbs(s) && !strings.HasPrefix(s, "/") && !strings.HasPrefix(s, `\\`) {
		if !(len(s) >= 2 && ((s[0] >= 'a' && s[0] <= 'z') || (s[0] >= 'A' && s[0] <= 'Z')) && s[1] == ':') {
			if baseLocalDir != "" {
				s = filepath.Join(filepath.FromSlash(baseLocalDir), filepath.FromSlash(s))
			}
		}
	}
	clean := normLocal(s)
	if isArchiveContainerPath(clean) {
		return "", "", false, fmt.Errorf("アーカイブの中は読み取り専用のため書き込みできない")
	}
	return "local", clean, true, nil
}

// completeLocalDirPath は入力中のパスに対するローカルフォルダ補完を返す。
func completeLocalDirPath(raw, baseLocalDir string) (string, []string) {
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(s, "~/") || s == "~" {
		if home, err := os.UserHomeDir(); err == nil {
			rest := strings.TrimPrefix(strings.TrimPrefix(s, "~"), "/")
			if rest == "" {
				s = filepath.ToSlash(home) + "/"
			} else {
				s = filepath.ToSlash(filepath.Join(home, filepath.FromSlash(rest)))
			}
		}
	} else if s == "" {
		s = normLocal(baseLocalDir)
		if !strings.HasSuffix(s, "/") {
			s += "/"
		}
	}
	sSlash := filepath.ToSlash(s)
	var parent, prefix string
	if strings.HasSuffix(sSlash, "/") {
		parent = sSlash
		prefix = ""
	} else {
		parent = path.Dir(sSlash)
		prefix = strings.ToLower(path.Base(sSlash))
		if parent == "." && baseLocalDir != "" {
			parent = baseLocalDir
		}
	}
	ents, err := os.ReadDir(filepath.FromSlash(parent))
	if err != nil {
		return raw, nil
	}
	var cands []string
	baseParent := strings.TrimRight(parent, "/")
	if baseParent == "" && strings.HasPrefix(parent, "/") {
		baseParent = ""
	}
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		if prefix != "" && !strings.HasPrefix(strings.ToLower(name), prefix) {
			continue
		}
		full := baseParent + "/" + name
		cands = append(cands, full)
	}
	sort.Strings(cands)
	if len(cands) == 0 {
		return raw, nil
	}
	if len(cands) == 1 {
		return cands[0] + "/", cands
	}
	common := cands[0]
	for _, c := range cands[1:] {
		common = longestCommonPrefixFold(common, c)
	}
	if len(common) > len(sSlash) {
		return common, cands
	}
	return raw, cands
}

func longestCommonPrefixFold(a, b string) string {
	ra, rb := []rune(a), []rune(b)
	n := min(len(ra), len(rb))
	i := 0
	for i < n && strings.EqualFold(string(ra[i]), string(rb[i])) {
		i++
	}
	return string(ra[:i])
}

// isDirEmpty はローカルディレクトリが空 (filesOnly=true のときはファイルが 0 件) かを返す。
func isDirEmpty(dir string, filesOnly bool) bool {
	rootOS := filepath.FromSlash(dir)
	ents, err := os.ReadDir(rootOS)
	if err != nil {
		return false
	}
	if !filesOnly {
		return len(ents) == 0
	}
	hasFile := false
	_ = filepath.WalkDir(rootOS, func(p string, d os.DirEntry, werr error) error {
		if werr != nil || p == rootOS {
			return nil
		}
		if !d.IsDir() {
			hasFile = true
			return filepath.SkipAll
		}
		return nil
	})
	return !hasFile
}

// --- Date & Size Conditions (DateSelect / FindFileDlg) ---

type dateCond struct {
	op   string // "<", "<=", ">", ">=", "=" (equals same local calendar day)
	ref  time.Time
	day  bool // ref が日単位かどうか
	desc string
}

func parseDateCond(spec string, refItemTime *time.Time, now time.Time) (dateCond, error) {
	s := strings.TrimSpace(spec)
	if s == "" {
		return dateCond{}, fmt.Errorf("日付条件が空です (例: <-7D, >2026/01/01, _TD)")
	}
	if strings.EqualFold(s, "_TD") || strings.EqualFold(s, "TD") || strings.EqualFold(s, "today") {
		y, mo, d := now.Date()
		dayStart := time.Date(y, mo, d, 0, 0, 0, 0, now.Location())
		return dateCond{op: "=", ref: dayStart, day: true, desc: "今日付"}, nil
	}
	if strings.EqualFold(s, "_CP") || strings.EqualFold(s, "CP") {
		if refItemTime == nil || refItemTime.IsZero() {
			return dateCond{}, fmt.Errorf("カーソル項目の更新日時が不明です")
		}
		y, mo, d := refItemTime.Date()
		dayStart := time.Date(y, mo, d, 0, 0, 0, 0, refItemTime.Location())
		return dateCond{op: "=", ref: dayStart, day: true, desc: dayStart.Format("2006/01/02")}, nil
	}

	op := "="
	rest := s
	for _, pref := range []string{"<=", ">=", "<", ">", "="} {
		if strings.HasPrefix(rest, pref) {
			op = pref
			rest = strings.TrimSpace(rest[len(pref):])
			break
		}
	}
	if rest == "" {
		return dateCond{}, fmt.Errorf("日付値がありません: %s", spec)
	}

	// 相対指定: -7D, -24H, -2W, -1M, -1Y (先頭 '-' は任意)
	relStr := rest
	last := relStr[len(relStr)-1]
	if (last >= 'a' && last <= 'z') || (last >= 'A' && last <= 'Z') {
		numPart := strings.TrimPrefix(relStr[:len(relStr)-1], "-")
		if n, err := strconv.Atoi(numPart); err == nil && n >= 0 {
			var t time.Time
			switch unicodeUpper(rune(last)) {
			case 'H':
				t = now.Add(-time.Duration(n) * time.Hour)
			case 'D':
				t = now.AddDate(0, 0, -n)
			case 'W':
				t = now.AddDate(0, 0, -7*n)
			case 'M':
				t = now.AddDate(0, -n, 0)
			case 'Y':
				t = now.AddDate(-n, 0, 0)
			default:
				return dateCond{}, fmt.Errorf("未対応の日付単位: %s", spec)
			}
			// 演算子なしで -7D と書いたときは「7日以内 (>=)」として扱う
			if op == "=" && strings.HasPrefix(rest, "-") {
				op = ">="
			}
			return dateCond{op: op, ref: t, day: false, desc: s}, nil
		}
	}

	// 絶対日時 / 日付
	layouts := []struct {
		layout string
		isDay  bool
	}{
		{"2006/01/02 15:04:05", false},
		{"2006-01-02 15:04:05", false},
		{"2006/01/02 15:04", false},
		{"2006-01-02 15:04", false},
		{"2006/01/02", true},
		{"2006-01-02", true},
		{"20060102", true},
	}
	for _, l := range layouts {
		if t, err := time.ParseInLocation(l.layout, rest, now.Location()); err == nil {
			return dateCond{op: op, ref: t, day: l.isDay, desc: s}, nil
		}
	}
	return dateCond{}, fmt.Errorf("日付書式を解釈できません: %s", spec)
}

func unicodeUpper(r rune) rune {
	if r >= 'a' && r <= 'z' {
		return r - 'a' + 'A'
	}
	return r
}

func (c dateCond) matches(t time.Time) bool {
	if t.IsZero() {
		return false
	}
	if c.day {
		dayEnd := c.ref.AddDate(0, 0, 1)
		switch c.op {
		case "<":
			return t.Before(c.ref)
		case "<=":
			return t.Before(dayEnd)
		case ">":
			return !t.Before(dayEnd)
		case ">=":
			return !t.Before(c.ref)
		default: // "=" 同日
			return !t.Before(c.ref) && t.Before(dayEnd)
		}
	}
	switch c.op {
	case "<":
		return t.Before(c.ref)
	case "<=":
		return !t.After(c.ref)
	case ">":
		return t.After(c.ref)
	case ">=":
		return !t.Before(c.ref)
	default:
		// 時刻比較で "=" は同日
		y1, m1, d1 := t.In(c.ref.Location()).Date()
		y2, m2, d2 := c.ref.Date()
		return y1 == y2 && m1 == m2 && d1 == d2
	}
}

type sizeCond struct {
	op    string
	bytes int64
}

func parseSizeCond(spec string) (sizeCond, error) {
	s := strings.TrimSpace(spec)
	if s == "" {
		return sizeCond{}, fmt.Errorf("サイズ条件が空です")
	}
	op := ">="
	rest := s
	for _, pref := range []string{"<=", ">=", "<", ">", "="} {
		if strings.HasPrefix(rest, pref) {
			op = pref
			rest = strings.TrimSpace(rest[len(pref):])
			break
		}
	}
	upper := strings.ToUpper(rest)
	mult := int64(1)
	for _, u := range []struct {
		suf string
		mul int64
	}{
		{"TB", 1 << 40}, {"T", 1 << 40},
		{"GB", 1 << 30}, {"G", 1 << 30},
		{"MB", 1 << 20}, {"M", 1 << 20},
		{"KB", 1 << 10}, {"K", 1 << 10},
		{"B", 1},
	} {
		if strings.HasSuffix(upper, u.suf) {
			mult = u.mul
			upper = strings.TrimSpace(strings.TrimSuffix(upper, u.suf))
			break
		}
	}
	v, err := strconv.ParseFloat(upper, 64)
	if err != nil || v < 0 {
		return sizeCond{}, fmt.Errorf("サイズ書式を解釈できません: %s", spec)
	}
	return sizeCond{op: op, bytes: int64(v * float64(mult))}, nil
}

func (c sizeCond) matches(sz int64) bool {
	switch c.op {
	case "<":
		return sz < c.bytes
	case "<=":
		return sz <= c.bytes
	case ">":
		return sz > c.bytes
	case ">=":
		return sz >= c.bytes
	default:
		return sz == c.bytes
	}
}

// --- Advanced Recursive Search (FindFileDlg / FindDirDlg / FindFileDirDlg / MaskFind) ---

type findKindFilter int

const (
	findKindAll findKindFilter = iota
	findKindFiles
	findKindDirs
)

type findOptions struct {
	RawQuery   string
	NameQuery  string
	Mask       string
	KindFilter findKindFilter
	SizeConds  []sizeCond
	DateConds  []dateCond
	UseMigemo  bool
	MaxResults int
	NoSubdirs  bool
	MaskMode   bool
}

func parseFindQuery(raw string, defaultKind findKindFilter, maxResults int, useMigemo bool, now time.Time) (findOptions, error) {
	if maxResults <= 0 {
		maxResults = 2000
	}
	opts := findOptions{
		RawQuery:   strings.TrimSpace(raw),
		KindFilter: defaultKind,
		UseMigemo:  useMigemo,
		MaxResults: maxResults,
	}
	var nameToks []string
	var maskToks []string
	for _, tok := range strings.Fields(opts.RawQuery) {
		low := strings.ToLower(tok)
		switch {
		case strings.HasPrefix(low, "size:"):
			sc, err := parseSizeCond(tok[5:])
			if err != nil {
				return opts, err
			}
			opts.SizeConds = append(opts.SizeConds, sc)
		case strings.HasPrefix(low, "date:"):
			dc, err := parseDateCond(tok[5:], nil, now)
			if err != nil {
				return opts, err
			}
			opts.DateConds = append(opts.DateConds, dc)
		case strings.HasPrefix(low, "type:"):
			val := strings.ToLower(strings.TrimSpace(tok[5:]))
			switch val {
			case "f", "file", "files":
				opts.KindFilter = findKindFiles
			case "d", "dir", "dirs", "folder":
				opts.KindFilter = findKindDirs
			case "all", "*":
				opts.KindFilter = findKindAll
			default:
				return opts, fmt.Errorf("未対応の type: 条件 (%s)", val)
			}
		case !strings.HasPrefix(tok, "/") && (strings.ContainsAny(tok, "*?") || strings.HasPrefix(tok, "!")):
			maskToks = append(maskToks, tok)
		default:
			nameToks = append(nameToks, tok)
		}
	}
	opts.NameQuery = strings.Join(nameToks, " ")
	opts.Mask = strings.Join(maskToks, ";")
	return opts, nil
}

func parseMaskFindOptions(raw string, maxResults int) findOptions {
	if maxResults <= 0 {
		maxResults = 2000
	}
	s := strings.TrimSpace(raw)
	kind := findKindFiles
	if strings.HasSuffix(s, `\`) || strings.HasSuffix(s, "/") {
		kind = findKindDirs
		s = strings.TrimRight(s, `\/`)
	}
	// ワイルドカード記号も '!' も無ければ部分一致グロブにする
	var parts []string
	for _, tok := range strings.FieldsFunc(s, func(r rune) bool { return r == ';' || r == ' ' }) {
		tok = strings.TrimSpace(tok)
		if tok == "" {
			continue
		}
		if !strings.ContainsAny(tok, "*?") {
			neg := ""
			body := tok
			if strings.HasPrefix(body, "!") {
				neg = "!"
				body = body[1:]
			}
			tok = neg + "*" + body + "*"
		}
		parts = append(parts, tok)
	}
	return findOptions{
		RawQuery:   strings.TrimSpace(raw),
		Mask:       strings.Join(parts, ";"),
		KindFilter: kind,
		MaxResults: maxResults,
		MaskMode:   true,
	}
}

func findItemsLocal(ctx context.Context, dir string, opts findOptions) ([]item, error) {
	if opts.MaxResults <= 0 {
		opts.MaxResults = 2000
	}
	var nameMatch func(string) bool
	if opts.NameQuery != "" {
		nameMatch = defaultMigemo.compileMatcher(opts.NameQuery, opts.UseMigemo)
	}
	var out []item
	rootOS := filepath.FromSlash(dir)
	err := filepath.WalkDir(rootOS, func(p string, d os.DirEntry, werr error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if werr != nil || p == rootOS {
			return nil
		}
		isDir := d.IsDir()
		rel, _ := filepath.Rel(rootOS, p)
		relSlash := filepath.ToSlash(rel)
		// 種類フィルタ
		skipKind := (opts.KindFilter == findKindDirs && !isDir) || (opts.KindFilter == findKindFiles && isDir)
		if !skipKind {
			matched := true
			if opts.Mask != "" && !matchPathMask(filepath.Base(p), opts.Mask) {
				matched = false
			}
			if matched && nameMatch != nil && !nameMatch(relSlash) {
				matched = false
			}
			var fi os.FileInfo
			var fiErr error
			if matched && (len(opts.SizeConds) > 0 || len(opts.DateConds) > 0) {
				fi, fiErr = d.Info()
				if fiErr != nil {
					matched = false
				} else {
					for _, sc := range opts.SizeConds {
						if isDir || !sc.matches(fi.Size()) {
							matched = false
							break
						}
					}
					if matched {
						for _, dc := range opts.DateConds {
							if !dc.matches(fi.ModTime()) {
								matched = false
								break
							}
						}
					}
				}
			}
			if matched {
				slashP := filepath.ToSlash(p)
				kind := itFile
				if isDir {
					kind = itDir
				}
				it := item{
					kind:    kind,
					machine: "local",
					path:    slashP,
					name:    relSlash,
				}
				if fi == nil && fiErr == nil {
					fi, fiErr = d.Info()
				}
				if fiErr == nil {
					it.size, it.mtime, it.hasStat = fi.Size(), fi.ModTime(), true
				}
				out = append(out, it)
				if len(out) >= opts.MaxResults {
					return filepath.SkipAll
				}
			}
		}
		if opts.NoSubdirs && isDir {
			return filepath.SkipDir
		}
		return nil
	})
	return out, err
}

// --- Hash Calculation (GetHash) ---

func normalizeHashAlg(raw string) string {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case "MD5":
		return "MD5"
	case "SHA1", "SHA-1":
		return "SHA1"
	case "SHA384", "SHA-384":
		return "SHA384"
	case "SHA512", "SHA-512":
		return "SHA512"
	case "CRC32", "CRC-32":
		return "CRC32"
	default:
		return "SHA256"
	}
}

func newHasher(alg string) hash.Hash {
	switch normalizeHashAlg(alg) {
	case "MD5":
		return md5.New()
	case "SHA1":
		return sha1.New()
	case "SHA384":
		return sha512.New384()
	case "SHA512":
		return sha512.New()
	case "CRC32":
		return crc32.NewIEEE()
	default:
		return sha256.New()
	}
}

func computeBytesHash(alg string, b []byte) string {
	h := newHasher(alg)
	_, _ = h.Write(b)
	return hex.EncodeToString(h.Sum(nil))
}

func computeItemHash(alg string, it item) (string, error) {
	if it.kind != itFile {
		return "", fmt.Errorf("フォルダのハッシュは計算できない: %s", it.name)
	}
	if it.remote() {
		return "", fmt.Errorf("リモートファイルのハッシュ取得は未対応: %s", it.name)
	}
	if it.inZip() {
		raw, totalSize, _, err := readArchiveEntryBytes(nil, it, maxZipReadBytes)
		if err != nil {
			return "", err
		}
		if totalSize > maxZipReadBytes {
			return "", fmt.Errorf("%s 内ファイルが大きすぎます (> %s)", archiveBadgeLabel(it.zipArchive), humanSize(maxZipReadBytes))
		}
		return computeBytesHash(alg, raw), nil
	}
	f, err := os.Open(filepath.FromSlash(it.path))
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := newHasher(alg)
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// --- CopyFileInfo & CopyFileName Formatting ---

func formatFileNameSpec(it item, nameOnly bool, spec string) string {
	if spec != "" {
		ext := filepath.Ext(it.name)
		stem := strings.TrimSuffix(it.name, ext)
		dir := dirName(it.path)
		rep := strings.NewReplacer(
			"$F", it.path, `\F`, it.path,
			"$N", it.name, `\N`, it.name,
			"$B", stem, `\B`, stem,
			"$E", ext, `\E`, ext,
			"$D", dir, `\D`, dir,
		)
		return rep.Replace(spec)
	}
	if nameOnly {
		return it.name
	}
	return it.path
}

func formatItemInfo(it item, pv *preview, extraLines ...string) string {
	var b strings.Builder
	b.WriteString("名前: " + it.name + "\n")
	b.WriteString("パス: " + it.path + "\n")
	kindLabel := "ファイル"
	if it.kind == itDir {
		kindLabel = "フォルダ"
	} else if it.kind == itUp {
		kindLabel = "親ディレクトリ"
	}
	if it.isLink {
		kindLabel += " (リンク)"
	}
	if it.inZip() {
		kindLabel += " (" + archiveBadgeLabel(it.zipArchive) + "内)"
	}
	b.WriteString("種類: " + kindLabel + "\n")
	if it.hasStat {
		b.WriteString(fmt.Sprintf("サイズ: %s (%d B)\n", humanSize(it.size), it.size))
		if !it.mtime.IsZero() {
			b.WriteString("更新日時: " + it.mtime.Format("2006-01-02 15:04:05") + "\n")
		}
	}
	if pv != nil && pv.img != nil && pv.img.w > 0 && pv.img.h > 0 {
		b.WriteString(fmt.Sprintf("画像サイズ: %dx%d (%s)\n", pv.img.w, pv.img.h, pv.img.format))
	}
	if pv != nil && pv.info != "" {
		b.WriteString("プレビュー情報: " + pv.info + "\n")
	}
	for _, ex := range extraLines {
		if ex != "" {
			b.WriteString(ex + "\n")
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

// --- Size Bar & DriveGraph ---

func asciiBar(val, maxVal int64, width int) string {
	if width <= 2 {
		return ""
	}
	inner := width - 2
	filled := 0
	if maxVal > 0 && val > 0 {
		filled = int((val*int64(inner) + maxVal/2) / maxVal)
		if filled == 0 {
			filled = 1
		}
		if filled > inner {
			filled = inner
		}
	}
	return "[" + strings.Repeat("#", filled) + strings.Repeat("-", inner-filled) + "]"
}

type driveLogEntry struct {
	Date  string
	Root  string
	Total uint64
	Free  uint64
	Used  uint64
}

func driveLogStatePath(root string) string {
	return filepath.Join(filepath.FromSlash(root), "state", "drive-log.tsv")
}

func loadDriveLog(root string) []driveLogEntry {
	b, err := os.ReadFile(driveLogStatePath(root))
	if err != nil {
		return nil
	}
	var out []driveLogEntry
	for _, line := range strings.Split(strings.ReplaceAll(string(b), "\r", ""), "\n") {
		f := strings.Split(line, "\t")
		if len(f) < 5 || f[0] == "date" {
			continue
		}
		tot, _ := strconv.ParseUint(f[2], 10, 64)
		free, _ := strconv.ParseUint(f[3], 10, 64)
		used, _ := strconv.ParseUint(f[4], 10, 64)
		out = append(out, driveLogEntry{Date: f[0], Root: f[1], Total: tot, Free: free, Used: used})
	}
	return out
}

// recordDriveUsage はドライブ使用量の 1 日 1 行記録を state/drive-log.tsv に保存/更新する。
func recordDriveUsage(root string, drives []DriveInfo, now time.Time) error {
	if len(drives) == 0 {
		return nil
	}
	today := now.Format("2006-01-02")
	existing := loadDriveLog(root)
	indexByKey := map[string]int{}
	for i, e := range existing {
		indexByKey[e.Date+"\x00"+strings.ToLower(e.Root)] = i
	}
	for _, d := range drives {
		if d.Total == 0 {
			continue
		}
		used := uint64(0)
		if d.Total >= d.Free {
			used = d.Total - d.Free
		}
		rec := driveLogEntry{Date: today, Root: d.Root, Total: d.Total, Free: d.Free, Used: used}
		k := today + "\x00" + strings.ToLower(d.Root)
		if idx, ok := indexByKey[k]; ok {
			existing[idx] = rec
		} else {
			indexByKey[k] = len(existing)
			existing = append(existing, rec)
		}
	}
	p := driveLogStatePath(root)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	var sb strings.Builder
	sb.WriteString("date\troot\ttotal\tfree\tused\n")
	for _, e := range existing {
		sb.WriteString(fmt.Sprintf("%s\t%s\t%d\t%d\t%d\n", e.Date, e.Root, e.Total, e.Free, e.Used))
	}
	return os.WriteFile(p, []byte(sb.String()), 0o644)
}

func buildDriveGraphData(drives []DriveInfo, logEntries []driveLogEntry, filterDrive string) []choiceItem {
	prevUsed := map[string]driveLogEntry{}
	today := time.Now().Format("2006-01-02")
	for _, e := range logEntries {
		if e.Date == today {
			continue
		}
		k := strings.ToLower(e.Root)
		if cur, ok := prevUsed[k]; !ok || e.Date > cur.Date {
			prevUsed[k] = e
		}
	}
	flt := strings.TrimSpace(strings.TrimSuffix(strings.TrimSuffix(filterDrive, "/"), `\`))
	var items []choiceItem
	for _, d := range drives {
		if flt != "" && !strings.EqualFold(strings.TrimSuffix(d.Root, "/"), flt) && !strings.EqualFold(strings.TrimSuffix(d.Root, ":/"), flt) {
			continue
		}
		if d.Total == 0 {
			items = append(items, choiceItem{
				Shortcut: driveShortcutKey(d.Root),
				Label:    fmt.Sprintf("%-8s (容量未取得) %s", d.Root, d.Label),
				Sub:      "",
				Payload:  d,
			})
			continue
		}
		used := uint64(0)
		if d.Total >= d.Free {
			used = d.Total - d.Free
		}
		pct := float64(used) * 100 / float64(d.Total)
		barUsed, barTotal := int64(used), int64(d.Total)
		if d.Total >= 1<<40 {
			barUsed, barTotal = int64(used>>20), int64(d.Total>>20)
		}
		bar := asciiBar(barUsed, barTotal, 22)
		delta := ""
		if prev, ok := prevUsed[strings.ToLower(d.Root)]; ok {
			diff := int64(used) - int64(prev.Used)
			sign := "+"
			absDiff := diff
			if diff < 0 {
				sign = "-"
				absDiff = -diff
			}
			delta = fmt.Sprintf(" (%s 前日比 %s%s)", prev.Date, sign, humanSize(absDiff))
		}
		tag := d.Label
		if d.IsWSL {
			tag = "WSL"
		}
		items = append(items, choiceItem{
			Shortcut: driveShortcutKey(d.Root),
			Label:    fmt.Sprintf("%-7s %s %5.1f%%", d.Root, bar, pct),
			Sub:      fmt.Sprintf("使用 %s / %s (空き %s)%s", humanSize(int64(used)), humanSize(int64(d.Total)), humanSize(int64(d.Free)), delta),
			Tag:      tag,
			Payload:  d,
		})
	}
	return items
}

func driveShortcutKey(root string) string {
	r := strings.TrimSpace(root)
	if len(r) >= 2 && r[1] == ':' {
		return strings.ToUpper(r[:1])
	}
	if r == "/" {
		return "/"
	}
	return ""
}
