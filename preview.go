package main

// ファイルのプレビュー: テキストなら先頭の一部を読みやすく整形し、それ以外はファイル名・大きさ・更新日時だけを出す

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/unicode"
)

const (
	previewBytes = 64 * 1024 // 読む先頭の大きさ
	previewLines = 1000      // 整形する行数の上限
)

// プレビューの行の種類 (Markdown の整形用)
const (
	stPlain = iota
	stH1
	stH2
	stH3
	stCode
	stQuote
	stDim
)

type pline struct {
	text  string
	style int
}

// preview は1つの項目のプレビュー (読み込み済みのもの)
type preview struct {
	at     time.Time // 読み込んだ時刻 (古くなったら読み直す)
	loaded bool
	kind   string // text / binary / dir / missing / error
	info   string // 大きさ・更新日時・文字コード・切り詰めの注記
	lines  []pline
	note   string // 本文の代わりに出す説明 (binary / missing / error)
	// Markdown のときの元の文 (glamour でレンダリングする) と、幅ごとのレンダリング結果のキャッシュ
	md    string
	mdW   int
	mdOut []string
	mdErr string
	// 画像のとき、デコードする手元のファイルと大きさ (Kitty graphics で出す。image.go)
	img *imgSrc
	// 画像のメタ情報 (imgmeta_view.go)。metaPath は読む手元のファイル。meta は裏で読み終えたもの
	metaPath    string
	meta        *imageMeta
	metaLoading bool
	metaLines   []metaViewLine // 幅 metaW に折り返した行
	metaW       int
	metaKey     string
	// 動画のとき、ffprobe で取得したメタデータとコマタイル画像キャッシュ ("3x2", "4x3" 等)
	media    *VideoInfo
	vidTiles map[string]*imgSrc
	// 手元のファイルのとき、読み込んだときの大きさと更新日時 (変わっていなければ読み直さない。ui.go の previewFresh)
	statOK   bool
	statSize int64
	statMt   time.Time
}

// 拡張子から、中身を読まずに「テキストではない」と分かるもの
var binaryExt = map[string]string{
	".pdf": "PDF", ".xlsx": "Excel ブック", ".xlsm": "Excel ブック (マクロ)", ".xls": "Excel ブック (旧形式)",
	".pptx": "PowerPoint", ".ppt": "PowerPoint (旧形式)", ".docx": "Word 文書", ".doc": "Word 文書 (旧形式)",
	".zip": "ZIP", ".7z": "7-Zip", ".gz": "gzip", ".tar": "tar", ".tgz": "tar.gz", ".rar": "RAR",
	".png": "画像 (PNG)", ".jpg": "画像 (JPEG)", ".jpeg": "画像 (JPEG)", ".gif": "画像 (GIF)", ".bmp": "画像 (BMP)",
	".webp": "画像 (WebP)", ".ico": "アイコン",
	".mp3": "音声", ".wav": "音声", ".flac": "音声", ".m4a": "音声", ".aac": "音声", ".ogg": "音声", ".opus": "音声", ".wma": "音声",
	".mp4": "動画", ".mov": "動画", ".mkv": "動画", ".webm": "動画", ".avi": "動画", ".m4v": "動画", ".ts": "動画", ".wmv": "動画", ".flv": "動画", ".mpeg": "動画", ".mpg": "動画",
	".exe": "実行ファイル", ".dll": "ライブラリ", ".bin": "バイナリ", ".msg": "Outlook メール", ".db": "データベース",
	".sqlite": "SQLite", ".parquet": "Parquet", ".pkl": "pickle", ".lnk": "ショートカット", ".drawio": "draw.io (圧縮)",
	".one": "OneNote", ".vsdx": "Visio", ".jar": "JAR", ".class": "Java クラス", ".pyc": "Python バイトコード",
}

// 開くと「実行」になりうる拡張子 (Enter / o の前に確認する)
var executableExt = map[string]bool{
	".exe": true, ".bat": true, ".cmd": true, ".com": true, ".ps1": true, ".psm1": true, ".vbs": true, ".vbe": true,
	".js": true, ".jse": true, ".wsf": true, ".wsh": true, ".msi": true, ".msp": true, ".lnk": true, ".scr": true,
	".reg": true, ".hta": true, ".jar": true, ".cpl": true, ".sh": true, ".command": true, ".appimage": true,
}

func goos() string { return runtime.GOOS }

func isExecutable(name string) bool { return executableExt[strings.ToLower(filepath.Ext(name))] }

func humanSize(n int64) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.1f KB", float64(n)/1024)
	case n < 1024*1024*1024:
		return fmt.Sprintf("%.1f MB", float64(n)/1024/1024)
	}
	return fmt.Sprintf("%.2f GB", float64(n)/1024/1024/1024)
}

func fmtTime(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return t.Format("2006-01-02 15:04")
}

// decodeText は先頭のバイト列をテキストとして読めるか調べて UTF-8 にする。
// UTF-8 (BOM 付きも)・UTF-16 (BOM 付き。Windows のログ等)・cp932 (Shift_JIS) を扱う。読めなければ ok=false。
// truncated のときは、末尾で切れた文字を捨てて判定する
func decodeText(b []byte, truncated bool) (text, enc string, ok bool) {
	switch {
	case bytes.HasPrefix(b, []byte{0xff, 0xfe}), bytes.HasPrefix(b, []byte{0xfe, 0xff}):
		d := unicode.UTF16(unicode.LittleEndian, unicode.UseBOM).NewDecoder()
		if s, err := d.Bytes(b); err == nil {
			return string(s), "UTF-16", true
		}
		return "", "", false
	case bytes.HasPrefix(b, []byte("\xef\xbb\xbf")):
		b, enc = b[3:], "UTF-8 (BOM)"
	}
	if bytes.IndexByte(b[:min(len(b), 8192)], 0) >= 0 {
		return "", "", false
	}
	if enc == "" {
		enc = "UTF-8"
	}
	u := b
	if truncated {
		for k := 0; k < 3 && len(u) > 0 && !utf8.Valid(u); k++ {
			u = u[:len(u)-1]
		}
	}
	if utf8.Valid(u) {
		return string(u), enc, true
	}
	// 多くが正しい UTF-8 で、不正なバイトが少し混ざるだけなら、UTF-8 として読む (cp932 と誤判定して文字化けさせない)
	if multi, bad := utf8Stats(u); multi >= 3 && multi >= 3*bad {
		return strings.ToValidUTF8(string(u), "?"), enc + " (一部不正)", true
	}
	// UTF-8 でなければ cp932 とみなす。変換できない文字が混ざるものはバイナリ扱い
	s, err := japanese.ShiftJIS.NewDecoder().Bytes(b)
	if err != nil || bytes.ContainsRune(s, utf8.RuneError) {
		return "", "", false
	}
	return string(s), "cp932", true
}

// utf8Stats は 2 バイト以上の正しい文字の数と、不正なバイトの数
func utf8Stats(b []byte) (multi, bad int) {
	for len(b) > 0 {
		r, n := utf8.DecodeRune(b)
		switch {
		case r == utf8.RuneError && n == 1:
			bad++
		case n > 1:
			multi++
		}
		b = b[n:]
	}
	return
}

// cleanLine は制御文字・ANSI のエスケープを除き、タブを空白にする (端末を壊さないため)
func cleanLine(s string) string {
	s = fixHalfKana(ansi.Strip(s))
	s = strings.ReplaceAll(s, "\t", "    ")
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) {
			return -1
		}
		return r
	}, s)
}

func isMarkdown(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".md", ".markdown", ".mdx":
		return true
	}
	return false
}

// markdownStyles は Markdown の各行の種類を決める (見出し・コードブロック・引用・区切り線)。
// 凝った整形はせず、見出しを強調する程度にとどめる
func markdownStyles(lines []string) []int {
	st := make([]int, len(lines))
	fence := false
	for i, l := range lines {
		t := strings.TrimSpace(l)
		switch {
		case strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~"):
			fence = !fence
			st[i] = stDim
		case fence:
			st[i] = stCode
		case strings.HasPrefix(t, "# "):
			st[i] = stH1
		case strings.HasPrefix(t, "## "):
			st[i] = stH2
		case strings.HasPrefix(t, "### "), strings.HasPrefix(t, "#### "), strings.HasPrefix(t, "##### "), strings.HasPrefix(t, "###### "):
			st[i] = stH3
		case strings.HasPrefix(t, ">"):
			st[i] = stQuote
		case t == "---" || t == "***" || t == "___" || (strings.HasPrefix(t, "|") && strings.Trim(t, "|-: ") == ""):
			st[i] = stDim
		}
	}
	return st
}

// buildPreview は先頭のバイト列 (size は全体の大きさ) からプレビューを作る。ファイルの読み方に依らない部分
func buildPreview(name string, size int64, mt time.Time, head []byte) preview {
	p := preview{loaded: true}
	info := []string{humanSize(size), "更新 " + fmtTime(mt)}
	ext := strings.ToLower(filepath.Ext(name))
	if label, ok := binaryExt[ext]; ok {
		p.kind = "binary"
		p.info = strings.Join(append([]string{label}, info...), " · ")
		p.note = "テキストではないため、中身は出さない (Enter で OS のアプリで開く)"
		return p
	}
	truncated := int64(len(head)) < size
	text, enc, ok := decodeText(head, truncated)
	if !ok {
		p.kind = "binary"
		p.info = strings.Join(info, " · ")
		p.note = "テキストとして読めない (バイナリか、未対応の文字コード)。Enter で OS のアプリで開く"
		return p
	}
	p.kind = "text"
	info = append(info, enc)
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	if ext == ".json" && !truncated && strings.Count(strings.TrimRight(text, "\n"), "\n") < 4 {
		var buf bytes.Buffer
		if json.Indent(&buf, []byte(strings.TrimSpace(text)), "", "  ") == nil {
			text = buf.String()
		}
	}
	raw := strings.Split(strings.TrimRight(text, "\n"), "\n")
	cut := false
	if len(raw) > previewLines {
		raw, cut = raw[:previewLines], true
	}
	for i := range raw {
		raw[i] = cleanLine(raw[i])
	}
	var styles []int
	if isMarkdown(name) {
		styles = markdownStyles(raw)
		p.md = strings.Join(raw, "\n")
	}
	for i, l := range raw {
		s := stPlain
		if styles != nil {
			s = styles[i]
		}
		p.lines = append(p.lines, pline{l, s})
	}
	switch {
	case truncated:
		info = append(info, "先頭 "+humanSize(int64(len(head)))+" のみ")
	case cut:
		info = append(info, fmt.Sprintf("先頭 %d 行のみ", previewLines))
	}
	p.info = strings.Join(info, " · ")
	return p
}

// loadPreview は項目のプレビューを読む (この PC は直接、リモートは ssh)。時間のかかりうる処理なので、画面とは別に動かす
func loadPreview(cfg Config, it item) preview {
	return loadPreviewWithContext(context.Background(), cfg, it)
}

func loadPreviewWithContext(ctx context.Context, cfg Config, it item) preview {
	if it.gitHash != "" {
		return previewGitCommit(ctx, cfg, it)
	}
	switch it.kind {
	case itUp:
		return preview{loaded: true, kind: "dir", note: "一つ上のフォルダへ戻る"}
	case itDir:
		if it.inZip() {
			p := preview{loaded: true, kind: "dir", note: archiveBadgeLabel(it.zipArchive) + " 内フォルダ (Enter で中へ、C で反対側へ取り出し)"}
			if it.hasStat {
				p.info = "更新 " + fmtTime(it.mtime)
			}
			return p
		}
		p := preview{loaded: true, kind: "dir", note: "フォルダ (Enter で中へ、o でエクスプローラ等で開く)"}
		if it.hasStat {
			p.info = "更新 " + fmtTime(it.mtime)
		}
		return p
	}
	if it.inZip() {
		app := appFromConfig(cfg)
		head, size, mt, err := readArchiveEntryBytes(app, it, previewBytes)
		if err != nil {
			return preview{loaded: true, kind: "error", note: archiveBadgeLabel(it.zipArchive) + " 内ファイルを読めない: " + err.Error()}
		}
		p := buildPreview(it.name, size, mt, head)
		if isImageFile(it.name) {
			if size > maxImageBytes {
				p.note = "画像が大きすぎるので出さない (" + humanSize(maxImageBytes) + " まで)"
			} else {
				lp, _, _, merr := materializeArchiveItem(app, it, maxImageBytes)
				if merr != nil {
					p.note = archiveBadgeLabel(it.zipArchive) + " 内画像を展開できない: " + merr.Error()
				} else {
					attachImage(&p, lp, size, mt, cfg.Images)
				}
			}
		}
		return p
	}
	if it.remote() {
		head, size, mt, err := cfg.remoteHead(it.machine, it.path, previewBytes)
		if err != nil {
			return preview{loaded: true, kind: "error", note: "取得できない: " + err.Error()}
		}
		p := buildPreview(it.name, size, mt, head)
		// リモートの画像は、開くときと同じく state/view-cache/ に写してから出す
		if cfg.Images && isImageFile(it.name) {
			switch {
			case cfg.DryRun:
				p.note = "[dry-run] リモートの画像は手元に写さないので出さない (Enter で開く操作も dry-run)"
			case size > maxImageBytes:
				p.note = "画像が大きすぎるので出さない (" + humanSize(maxImageBytes) + " まで)。Enter で手元に写して開く"
			default:
				lp, err := cfg.fetchRemoteCached(it, size, mt)
				if err != nil {
					p.note = "画像を手元に写せない: " + err.Error()
				} else {
					attachImage(&p, lp, size, mt, true)
				}
			}
		} else if isMediaFile(it.name) {
			attachMediaToPreview(ctx, &p, cfg, it, size, mt, true)
		}
		return p
	}
	fp := filepath.FromSlash(it.path)
	fi, err := os.Stat(fp)
	if err != nil {
		return preview{loaded: true, kind: "missing", note: "ファイルがない (移動・削除された可能性がある)"}
	}
	if fi.IsDir() {
		return preview{loaded: true, kind: "dir", note: "フォルダ"}
	}
	if !it.cloudFetch && localCloudOnly(fp, fi) && !cloudAutoPreview(cfg, it.name, fi.Size()) {
		// オンラインのみのファイル: 中身を読むとダウンロードが走るので読まない (cloud.go)
		return cloudOnlyPreview(it.name, fi.Size(), fi.ModTime())
	}
	f, err := os.Open(fp)
	if err != nil {
		return preview{loaded: true, kind: "error", note: "開けない: " + err.Error()}
	}
	defer f.Close()
	head := make([]byte, previewBytes)
	n, err := io.ReadFull(f, head)
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return preview{loaded: true, kind: "error", note: "読めない: " + err.Error()}
	}
	p := buildPreview(it.name, fi.Size(), fi.ModTime(), head[:n])
	if it.grepLine > 0 && it.grepText != "" {
		p.note = fmt.Sprintf("GREP L%d: %s", it.grepLine, it.grepText)
	}
	if isImageFile(it.name) {
		attachImage(&p, fp, fi.Size(), fi.ModTime(), cfg.Images)
	} else if isMediaFile(it.name) {
		attachMediaToPreview(ctx, &p, cfg, it, fi.Size(), fi.ModTime(), false)
	} else if isLnkFile(it.name) {
		attachLnkToPreview(&p, head[:n], filepath.Dir(fp))
	}
	p.statOK, p.statSize, p.statMt = true, fi.Size(), fi.ModTime()
	return p
}

// attachImage は画像の大きさ (縦横のピクセル数) を読んで、プレビューに画像として付ける。
// show が false (Kitty graphics を使えない端末・--no-images) のときは、縦横の大きさを情報に足すだけ
func attachImage(p *preview, path string, size int64, mt time.Time, show bool) {
	p.metaPath = path // 大きすぎて出さない画像も、メタ情報は区切りだけを読むので出せる
	if size > maxImageBytes {
		p.note = "画像が大きすぎるので出さない (" + humanSize(maxImageBytes) + " まで)。Enter で OS のアプリで開く"
		return
	}
	s := probeImage(path)
	s.stamp = fmt.Sprintf("%d-%d", size, mt.UnixNano())
	if s.w > 0 && s.h > 0 {
		p.info = strings.Replace(p.info, " · ", fmt.Sprintf(" · %dx%d · ", s.w, s.h), 1)
	}
	switch {
	case s.err != "":
		p.note = s.err + "。Enter で OS のアプリで開く"
	case !show:
		p.note = "画像 (Kitty graphics を使えない端末か --no-images のため、中身は出さない。Enter で OS のアプリで開く)"
	default:
		p.img = &s
	}
}

// hardWrap は文字列を表示幅 w で折り返す (空白は詰めない。全角は幅 2)
func hardWrap(s string, w int) []string {
	if w < 2 {
		w = 2
	}
	s = fixHalfKana(s)
	if ansi.StringWidth(s) <= w {
		return []string{s}
	}
	var out []string
	for ansi.StringWidth(s) > w {
		head := ansi.Truncate(s, w, "")
		if head == "" { // 1 文字が幅より広い
			head = s[:1]
		}
		out = append(out, head)
		s = s[len(head):]
	}
	return append(out, s)
}
