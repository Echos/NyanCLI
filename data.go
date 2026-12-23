package main

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ---- パス ----

var (
	winDriveRe = regexp.MustCompile(`^[A-Za-z]:/`)
	msysRe     = regexp.MustCompile(`^/(?:cygdrive/)?([A-Za-z])(/.*)?$`)
)

// normLocal はこの PC のパスを、区切りが / の形にそろえる。Windows では C:\... も /c/... (Git Bash)・
// /cygdrive/c/... も C:/... にする。~ はホームに展開する。相対パスはそのまま
func normLocal(p string) string {
	p = strings.TrimSpace(p)
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if h, err := os.UserHomeDir(); err == nil {
			p = h + p[1:]
		}
	}
	if runtime.GOOS != "windows" {
		return p
	}
	p = strings.ReplaceAll(p, `\`, "/")
	if m := msysRe.FindStringSubmatch(p); m != nil && !winDriveRe.MatchString(p) {
		rest := m[2]
		if rest == "" {
			rest = "/"
		}
		p = strings.ToUpper(m[1]) + ":" + rest
	}
	return p
}

// isAbsPath は path.IsAbs の Windows (C:/...) 対応版
func isAbsPath(p string) bool {
	return strings.HasPrefix(p, "/") || winDriveRe.MatchString(p)
}

func isDir(p string) bool {
	fi, err := os.Stat(filepath.FromSlash(p))
	return err == nil && fi.IsDir()
}

// ---- 一覧の組み立て ----

const (
	itFile = iota
	itDir
	itUp
)

// item は一覧の1行 (ファイル・フォルダ・「一つ上へ」)
type item struct {
	kind       int
	machine    string // local か保存済みマシンのラベル
	path       string // local は / 区切りの絶対パス、リモートはそのマシンのパス
	name       string // 表示名
	label      string // 作業フォルダの一覧での見出し
	size       int64
	mtime      time.Time
	hasStat    bool
	missing    bool
	closed     bool
	noEnter    bool     // 作業フォルダが分からない行
	isLink     bool     // シンボリックリンク / ジャンクション
	isHidden   bool     // .始まり・隠し属性
	isSystem   bool     // Windows システム属性 (FILE_ATTRIBUTE_SYSTEM)
	cloudFetch bool     // プレビューでオンラインのみのファイルを読んでよい (ユーザーが決めたとき。cloud.go)
	cloudOnly  bool     // オンラインのみのファイル (Box Drive・OneDrive などのクラウドのプレースホルダー。読むとダウンロードが走る)
	zipArchive string   // ZIP 仮想フォルダ時の元アーカイブ表示パス
	zipEntry   string   // ZIP アーカイブ内の正規化エントリパス
	workIdx    int      // ProvWork 内のインデックス
	workSep    bool     // ProvWork のセパレータ行
	alias      string   // ProvWork のエイリアス
	tags       []string // 付与済みタグ (ProvTag 等の検索・表示用)
	grepLine   int      // @grep 仮想リスト時の 1-based 行番号
	grepCol    int      // @grep 仮想リスト時の 1-based 列番号
	grepText   string   // @grep 仮想リスト時の一致行本文 / @dupl・@gitlog の補足文字列
	gitHash    string   // @gitlog 仮想リスト時のコミットハッシュ
	duplGroup  int      // @dupl 仮想リスト時の重複グループ番号 (1..)
}

func (it item) inZip() bool { return it.zipArchive != "" }

func (it item) key() string {
	base := strings.Join([]string{it.machine, it.path, string(rune('0' + it.kind))}, "\x00")
	if it.grepLine > 0 || it.gitHash != "" {
		return base + "\x00" + strconv.Itoa(it.grepLine) + "\x00" + it.gitHash
	}
	return base
}

func (it item) remote() bool { return it.machine != "local" }

// searchText は絞り込み (/) の対象にする文字列
func (it item) searchText() string {
	return strings.ToLower(strings.Join([]string{it.machine, it.name, it.alias, it.label, it.path, it.grepText, it.gitHash, strings.Join(it.tags, " ")}, " "))
}

func baseName(p string) string {
	p = strings.TrimRight(strings.ReplaceAll(p, `\`, "/"), "/")
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		return p[i+1:]
	}
	return p
}

func dirName(p string) string {
	p = strings.TrimRight(strings.ReplaceAll(p, `\`, "/"), "/")
	if i := strings.LastIndexByte(p, '/'); i > 0 {
		return p[:i]
	}
	return ""
}

func mtime(p string) time.Time {
	if p == "" {
		return time.Time{}
	}
	fi, err := os.Stat(p)
	if err != nil {
		return time.Time{}
	}
	return fi.ModTime()
}

// ---- 作業フォルダの一覧 ----

type SortMode string

const (
	SortNameNatural SortMode = "name_natural"
	SortNameAsc     SortMode = "name_asc"
	SortNameDesc    SortMode = "name_desc"
	SortExtAsc      SortMode = "ext_asc"
	SortMtimeDesc   SortMode = "mtime_desc"
	SortMtimeAsc    SortMode = "mtime_asc"
	SortSizeDesc    SortMode = "size_desc"
	SortSizeAsc     SortMode = "size_asc"
	SortNone        SortMode = "none"
)

func parseSortMode(s string) SortMode {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "name_natural", "natural", "":
		return SortNameNatural
	case "name_asc", "name":
		return SortNameAsc
	case "name_desc":
		return SortNameDesc
	case "ext_asc", "ext":
		return SortExtAsc
	case "mtime_desc", "mtime", "date_desc":
		return SortMtimeDesc
	case "mtime_asc", "date_asc":
		return SortMtimeAsc
	case "size_desc", "size":
		return SortSizeDesc
	case "size_asc":
		return SortSizeAsc
	case "none":
		return SortNone
	default:
		return SortNameNatural
	}
}

func (s SortMode) ShortLabel() string {
	switch s {
	case SortNameNatural:
		return "自然↑"
	case SortNameAsc:
		return "名前↑"
	case SortNameDesc:
		return "名前↓"
	case SortExtAsc:
		return "拡張子↑"
	case SortMtimeDesc:
		return "日時↓"
	case SortMtimeAsc:
		return "日時↑"
	case SortSizeDesc:
		return "サイズ↓"
	case SortSizeAsc:
		return "サイズ↑"
	case SortNone:
		return "無"
	default:
		return "自然↑"
	}
}

// naturalLess は数値の連なりを数値として比較する自然順比較 (img2 < img10)。
func naturalLess(a, b string) bool {
	ia, ib := 0, 0
	for ia < len(a) && ib < len(b) {
		ca, cb := a[ia], b[ib]
		da, db := ca >= '0' && ca <= '9', cb >= '0' && cb <= '9'
		if da && db {
			sa, sb := ia, ib
			for ia < len(a) && a[ia] >= '0' && a[ia] <= '9' {
				ia++
			}
			for ib < len(b) && b[ib] >= '0' && b[ib] <= '9' {
				ib++
			}
			na := strings.TrimLeft(a[sa:ia], "0")
			nb := strings.TrimLeft(b[sb:ib], "0")
			if len(na) != len(nb) {
				return len(na) < len(nb)
			}
			if na != nb {
				return na < nb
			}
			if (ia - sa) != (ib - sb) {
				return (ia - sa) < (ib - sb)
			}
			continue
		}
		la, lb := ca, cb
		if la >= 'A' && la <= 'Z' {
			la += 'a' - 'A'
		}
		if lb >= 'A' && lb <= 'Z' {
			lb += 'a' - 'A'
		}
		if la != lb {
			return la < lb
		}
		ia++
		ib++
	}
	return len(a) < len(b)
}

func sortEntries(items []item) {
	sortEntriesWithMode(items, SortNameNatural)
}

func sortEntriesWithMode(items []item, mode SortMode) {
	if mode == SortNone {
		return
	}
	sort.SliceStable(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if (a.kind == itDir) != (b.kind == itDir) {
			return a.kind == itDir
		}
		switch mode {
		case SortNameAsc:
			la, lb := strings.ToLower(a.name), strings.ToLower(b.name)
			if la != lb {
				return la < lb
			}
		case SortNameDesc:
			la, lb := strings.ToLower(a.name), strings.ToLower(b.name)
			if la != lb {
				return la > lb
			}
		case SortExtAsc:
			ea, eb := strings.ToLower(filepath.Ext(a.name)), strings.ToLower(filepath.Ext(b.name))
			if ea != eb {
				return ea < eb
			}
		case SortMtimeDesc:
			if !a.mtime.Equal(b.mtime) {
				return a.mtime.After(b.mtime)
			}
		case SortMtimeAsc:
			if !a.mtime.Equal(b.mtime) {
				return a.mtime.Before(b.mtime)
			}
		case SortSizeDesc:
			if a.size != b.size {
				return a.size > b.size
			}
		case SortSizeAsc:
			if a.size != b.size {
				return a.size < b.size
			}
		}
		return naturalLess(a.name, b.name)
	})
}

// listLocal はこの PC のフォルダの中身 (隠しファイルは既定で除く。テスト互換維持)
func listLocal(dir string) ([]item, error) {
	return listLocalEx(dir, false, SortNameNatural)
}

// listLocalEx は隠しファイル表示・ソート順・FID 付与を指定してフォルダの中身を返す。
func listLocalEx(dir string, showHidden bool, mode SortMode) ([]item, error) {
	return listLocalWithAttrs(dir, showHidden, true, mode)
}

// listLocalWithAttrs は隠しファイル・システム属性フィルタとソート順・FID 付与を指定してフォルダの中身を返す。
func listLocalWithAttrs(dir string, showHidden, showSystem bool, mode SortMode) ([]item, error) {
	ents, err := os.ReadDir(filepath.FromSlash(dir))
	if err != nil {
		return nil, err
	}
	baseDir := strings.TrimRight(dir, "/")
	if baseDir == "" && strings.HasPrefix(dir, "/") {
		baseDir = ""
	}
	out := make([]item, 0, len(ents))
	for _, e := range ents {
		name := e.Name()
		fullPath := baseDir + "/" + name
		fullPathOS := filepath.FromSlash(fullPath)
		fi, fiErr := e.Info()
		attrHidden, attrSys := localFileAttrFlags(fullPathOS, fi)
		hidden := strings.HasPrefix(name, ".") || attrHidden
		if hidden && !showHidden {
			continue
		}
		if attrSys && !showSystem {
			continue
		}
		it := item{
			kind:     itFile,
			machine:  "local",
			path:     fullPath,
			name:     name,
			isHidden: hidden,
			isSystem: attrSys,
		}
		if e.IsDir() {
			it.kind = itDir
		}
		if fiErr == nil {
			it.size, it.mtime, it.hasStat = fi.Size(), fi.ModTime(), true
			switch {
			case fi.Mode()&os.ModeSymlink != 0:
				it.isLink = true
				if st, err := os.Stat(fullPathOS); err == nil && st.IsDir() {
					it.kind = itDir
				}
			case it.kind != itDir && localReparseDir(fullPathOS, fi):
				// ボリュームへのジャンクション (Box Drive の ~/Box など)。Go は通常のフォルダとして扱わないので、属性で見分ける
				it.isLink = true
				if st, err := os.Stat(fullPathOS); err == nil && st.IsDir() {
					it.kind = itDir
				}
			case it.kind == itFile:
				it.cloudOnly = localCloudOnly(fullPathOS, fi)
			}
			if it.kind == itDir {
				// クラウドの仮想ドライブはフォルダにも大きさ (4 KB など) を返すが、中身の合計ではないので出さない
				it.size = 0
			}
		}
		out = append(out, it)
	}
	sortEntriesWithMode(out, mode)
	return out, nil
}

// samePath は 2 つのパスが同じ場所か (末尾の区切りの有無は区別しない。Windows は大文字・小文字も区別しない)
func samePath(a, b string) bool {
	norm := func(p string) string {
		return strings.TrimRight(filepath.ToSlash(filepath.Clean(p)), "/")
	}
	if runtime.GOOS == "windows" {
		return strings.EqualFold(norm(a), norm(b))
	}
	return norm(a) == norm(b)
}
