package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// --- FindDuplDlg (重複ファイル検索: サイズ事前絞り込み → SHA-256) ---

type duplCandidate struct {
	Path  string
	Root  string
	Size  int64
	Mtime time.Time
}

type findDuplResult struct {
	PaneID      int
	Label       string
	Items       []item
	GroupCount  int
	Scanned     int
	HashedFiles int
}

// findDuplicateFiles はルート群からサイズで事前絞り込みした上で SHA-256 一致ファイルをグループ化する。
func findDuplicateFiles(ctx context.Context, roots []string, maxResults int) ([]item, int, int, int, error) {
	if maxResults <= 0 {
		maxResults = 4000
	}
	bySize := map[int64][]duplCandidate{}
	seenPath := map[string]bool{}
	scanned := 0

	for _, root := range roots {
		nativeRoot := filepath.Clean(filepath.FromSlash(root))
		if nativeRoot == "" || !isDir(nativeRoot) {
			continue
		}
		err := filepath.WalkDir(nativeRoot, func(p string, d fs.DirEntry, werr error) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if werr != nil || d == nil {
				return nil
			}
			if d.Type()&os.ModeSymlink != 0 {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if d.IsDir() {
				if d.Name() == ".git" {
					return filepath.SkipDir
				}
				return nil
			}
			info, err := d.Info()
			if err != nil || !info.Mode().IsRegular() {
				return nil
			}
			sz := info.Size()
			scanned++
			if sz <= 0 {
				return nil
			}
			clean := filepath.Clean(p)
			key := clean
			if filepath.Separator == '\\' {
				key = strings.ToLower(clean)
			}
			if seenPath[key] {
				return nil
			}
			seenPath[key] = true
			bySize[sz] = append(bySize[sz], duplCandidate{
				Path:  clean,
				Root:  nativeRoot,
				Size:  sz,
				Mtime: info.ModTime(),
			})
			return nil
		})
		if err != nil {
			return nil, 0, scanned, 0, err
		}
	}

	// サイズが一意なファイルは一切開かず、サイズ衝突したバケットだけをサイズ降順で処理
	var dupSizes []int64
	for sz, list := range bySize {
		if len(list) >= 2 {
			dupSizes = append(dupSizes, sz)
		}
	}
	sort.Slice(dupSizes, func(i, j int) bool { return dupSizes[i] > dupSizes[j] })

	var out []item
	groupNum := 0
	hashed := 0
	for _, sz := range dupSizes {
		if ctx.Err() != nil {
			return out, groupNum, scanned, hashed, ctx.Err()
		}
		buckets := map[string][]duplCandidate{}
		for _, cand := range bySize[sz] {
			sum, err := sha256FileContext(ctx, cand.Path)
			if err != nil {
				if ctx.Err() != nil {
					return out, groupNum, scanned, hashed, ctx.Err()
				}
				continue
			}
			hashed++
			buckets[sum] = append(buckets[sum], cand)
		}
		var sums []string
		for h, list := range buckets {
			if len(list) >= 2 {
				sums = append(sums, h)
			}
		}
		sort.Strings(sums)
		for _, h := range sums {
			groupNum++
			list := buckets[h]
			sort.Slice(list, func(i, j int) bool { return list[i].Path < list[j].Path })
			for _, cand := range list {
				slash := filepath.ToSlash(cand.Path)
				rel := slash
				if r, err := filepath.Rel(cand.Root, cand.Path); err == nil && r != "" && !strings.HasPrefix(r, "..") {
					rel = filepath.ToSlash(r)
				}
				out = append(out, item{
					kind:      itFile,
					machine:   "local",
					path:      slash,
					name:      baseName(slash),
					label:     fmt.Sprintf("%s  (%s)", rel, humanSize(cand.Size)),
					size:      cand.Size,
					mtime:     cand.Mtime,
					hasStat:   true,
					duplGroup: groupNum,
					grepText:  h[:12],
				})
				if len(out) >= maxResults {
					return out, groupNum, scanned, hashed, nil
				}
			}
		}
	}
	return out, groupNum, scanned, hashed, nil
}

func sha256FileContext(ctx context.Context, path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	buf := make([]byte, 64*1024)
	for {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		n, err := f.Read(buf)
		if n > 0 {
			_, _ = h.Write(buf[:n])
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func (m *model) startFindDuplCmd(lr bool) tea.Cmd {
	ap, op := m.activePane(), m.oppositePane()
	if ap.Kind != ProvLocal {
		m.setStatus("重複ファイル検索はローカルのフォルダ一覧でのみ使える", true)
		return nil
	}
	roots := []string{ap.Dir}
	label := "@dupl:" + baseName(ap.Dir)
	if lr {
		if op == nil || op.Kind != ProvLocal {
			m.setStatus("左右検索 (_LR) は両方のペインがローカルフォルダである必要がある", true)
			return nil
		}
		roots = append(roots, op.Dir)
		label = fmt.Sprintf("@dupl:%s+%s", baseName(ap.Dir), baseName(op.Dir))
	}
	ap.Return = ap.returnState(ap.SelKey)
	paneID := ap.ID
	maxRes := 4000
	if m.appCfg != nil && m.appCfg.General.FindMaxResults > 0 {
		maxRes = max(m.appCfg.General.FindMaxResults, 2000)
	}
	m.setStatus("重複ファイルを検索中 (サイズ絞込 → SHA-256)...", false)
	m.tasks.Submit("dupl", "重複ファイル検索", ap.Dir, "", false, func(ctx context.Context, upd func(func(*TaskProgress)), _ func(ConflictPrompt) ConflictChoice) (string, any, error) {
		_ = upd
		items, groups, scanned, hashed, err := findDuplicateFiles(ctx, roots, maxRes)
		if err != nil {
			return "", nil, err
		}
		msg := fmt.Sprintf("重複検索: %d グループ (%d件) / 走査 %d・ハッシュ %d", groups, len(items), scanned, hashed)
		return msg, findDuplResult{
			PaneID:      paneID,
			Label:       label,
			Items:       items,
			GroupCount:  groups,
			Scanned:     scanned,
			HashedFiles: hashed,
		}, nil
	})
	return nil
}

func (m *model) finishFindDuplResult(res findDuplResult) tea.Cmd {
	t := m.activeTab()
	for i := range t.Panes {
		p := &t.Panes[i]
		if p.ID != res.PaneID {
			continue
		}
		p.Loading = false
		p.Err = ""
		p.clearMarks()
		p.Kind = ProvDupl
		p.Machine = "local"
		p.Dir = res.Label
		p.Entries = res.Items
		m.rebuildPaneRows(p, m.listHeight())
		if res.GroupCount == 0 {
			m.setStatus(fmt.Sprintf("重複ファイルはありませんでした (走査 %d ファイル / ハッシュ計算 %d 件)", res.Scanned, res.HashedFiles), false)
		} else {
			m.setStatus(fmt.Sprintf("重複ファイル: %d グループ (%d 件)  [走査 %d / ハッシュ %d]", res.GroupCount, len(res.Items), res.Scanned, res.HashedFiles), false)
		}
	}
	return m.ensurePreview()
}

// --- CountLines (_CC / _LS / _ファイル名) ---

type lineCountEntry struct {
	RelPath  string
	Lines    int
	NonEmpty int
	Skipped  bool
}

type countLinesResult struct {
	TotalFiles   int
	TextFiles    int
	BinaryFiles  int
	TotalLines   int
	NonEmpty     int
	ReportLines  []string
	CopyClip     bool
	ShowViewer   bool
	SaveFilePath string
}

func countFileLines(path string) (lines, nonEmpty int, binary bool, err error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, 0, false, err
	}
	defer f.Close()

	head := make([]byte, 8192)
	hn, herr := f.Read(head)
	if herr != nil && herr != io.EOF {
		return 0, 0, false, herr
	}
	if bytes.IndexByte(head[:hn], 0) >= 0 {
		return 0, 0, true, nil
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return 0, 0, false, err
	}

	r := bufio.NewReaderSize(f, 64*1024)
	for {
		line, rerr := r.ReadString('\n')
		if len(line) > 0 {
			lines++
			if strings.TrimSpace(line) != "" {
				nonEmpty++
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return lines, nonEmpty, false, rerr
		}
	}
	return lines, nonEmpty, false, nil
}

func collectCountLinesReport(ctx context.Context, baseDir string, targets []item) (countLinesResult, error) {
	var files []lineCountEntry
	baseNative := filepath.Clean(filepath.FromSlash(baseDir))
	seen := map[string]bool{}

	addFile := func(nativePath string) error {
		clean := filepath.Clean(nativePath)
		k := clean
		if filepath.Separator == '\\' {
			k = strings.ToLower(clean)
		}
		if seen[k] {
			return nil
		}
		seen[k] = true
		ln, ne, bin, err := countFileLines(clean)
		if err != nil {
			return nil
		}
		rel := filepath.ToSlash(clean)
		if baseNative != "" {
			if r, rerr := filepath.Rel(baseNative, clean); rerr == nil && r != "" && !strings.HasPrefix(r, "..") {
				rel = filepath.ToSlash(r)
			}
		}
		files = append(files, lineCountEntry{
			RelPath:  rel,
			Lines:    ln,
			NonEmpty: ne,
			Skipped:  bin,
		})
		return nil
	}

	for _, it := range targets {
		if ctx.Err() != nil {
			return countLinesResult{}, ctx.Err()
		}
		if it.remote() || it.inZip() {
			continue
		}
		np := filepath.FromSlash(it.path)
		if it.kind == itDir {
			err := filepath.WalkDir(np, func(p string, d fs.DirEntry, werr error) error {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if werr != nil || d == nil {
					return nil
				}
				if d.Type()&os.ModeSymlink != 0 {
					if d.IsDir() {
						return filepath.SkipDir
					}
					return nil
				}
				if d.IsDir() {
					if d.Name() == ".git" {
						return filepath.SkipDir
					}
					return nil
				}
				return addFile(p)
			})
			if err != nil {
				return countLinesResult{}, err
			}
		} else if it.kind == itFile {
			if err := addFile(np); err != nil {
				return countLinesResult{}, err
			}
		}
	}

	res := countLinesResult{TotalFiles: len(files)}
	sort.Slice(files, func(i, j int) bool { return files[i].Lines > files[j].Lines })
	for _, f := range files {
		if f.Skipped {
			res.BinaryFiles++
			continue
		}
		res.TextFiles++
		res.TotalLines += f.Lines
		res.NonEmpty += f.NonEmpty
	}

	var report []string
	report = append(report, fmt.Sprintf("行数カウント集計 (%s)", baseDir))
	report = append(report, fmt.Sprintf("テキスト: %d ファイル / 総行数: %d 行 (非空行: %d 行) / バイナリ除外: %d ファイル",
		res.TextFiles, res.TotalLines, res.NonEmpty, res.BinaryFiles))
	report = append(report, strings.Repeat("-", 64))
	for _, f := range files {
		if f.Skipped {
			report = append(report, fmt.Sprintf("%9s  %-8s  %s", "-", "(binary)", f.RelPath))
		} else {
			report = append(report, fmt.Sprintf("%9d  (空除く:%7d)  %s", f.Lines, f.NonEmpty, f.RelPath))
		}
	}
	res.ReportLines = report
	return res, nil
}

func (m *model) startCountLinesCmd(ctx CmdContext) tea.Cmd {
	ap := m.activePane()
	targets := ap.targetItems()
	if len(targets) == 0 && ap.Kind == ProvLocal && ap.Dir != "" {
		targets = []item{{kind: itDir, machine: "local", path: ap.Dir, name: baseName(ap.Dir)}}
	}
	if len(targets) == 0 {
		m.setStatus("行数を数える対象がない", true)
		return nil
	}
	for _, it := range targets {
		if it.remote() || it.inZip() {
			m.setStatus("行数カウントはローカルのファイル/フォルダのみ対応", true)
			return nil
		}
	}

	copyClip := ctx.HasParam("CC")
	showViewer := ctx.HasParam("LS")
	saveName := ""
	for _, prm := range ctx.Params {
		up := strings.ToUpper(strings.TrimSpace(prm))
		if up == "CC" || up == "LS" || up == "" {
			continue
		}
		saveName = prm
		break
	}
	if saveName == "" && strings.TrimSpace(ctx.Arg) != "" {
		saveName = strings.TrimSpace(ctx.Arg)
	}
	if saveName != "" && !filepath.IsAbs(filepath.FromSlash(saveName)) {
		base := ap.Dir
		if base == "" {
			base = m.cfg.Root
		}
		saveName = filepath.Join(filepath.FromSlash(base), saveName)
	}

	baseDir := ap.Dir
	m.setStatus("行数を集計中...", false)
	m.tasks.Submit("countlines", "行数カウント", baseDir, "", false, func(tctx context.Context, _ func(func(*TaskProgress)), _ func(ConflictPrompt) ConflictChoice) (string, any, error) {
		res, err := collectCountLinesReport(tctx, baseDir, targets)
		if err != nil {
			return "", nil, err
		}
		res.CopyClip = copyClip
		res.ShowViewer = showViewer
		res.SaveFilePath = saveName
		summary := fmt.Sprintf("行数カウント: %d ファイル / 合計 %d 行 (非空 %d 行, バイナリ %d 除外)",
			res.TextFiles, res.TotalLines, res.NonEmpty, res.BinaryFiles)
		return summary, res, nil
	})
	return nil
}

func (m *model) finishCountLinesResult(res countLinesResult) tea.Cmd {
	reportText := strings.Join(res.ReportLines, "\n") + "\n"
	summary := fmt.Sprintf("行数カウント: %d ファイル / 合計 %d 行 (非空 %d)", res.TextFiles, res.TotalLines, res.NonEmpty)

	if res.SaveFilePath != "" {
		if m.cfg.DryRun {
			m.setStatus("[dry-run] 行数カウント保存先: "+res.SaveFilePath, false)
			return nil
		}
		if err := os.WriteFile(res.SaveFilePath, []byte(reportText), 0644); err != nil {
			m.setStatus("行数結果の保存失敗: "+err.Error(), true)
			return nil
		}
		m.addOpLog(summary + " -> " + res.SaveFilePath)
		m.setStatus(summary+" (保存: "+res.SaveFilePath+")", false)
		return nil
	}
	if res.CopyClip {
		if err := copyToClipboard(reportText); err != nil {
			m.setStatus("クリップボードコピー失敗: "+err.Error(), true)
			return nil
		}
		m.setStatus(summary+" (クリップボードへコピー)", false)
		return nil
	}
	if res.ShowViewer {
		m.tv = loadTextViewerLines("行数カウント結果", "UTF-8", res.ReportLines)
		m.setMode(ModeTextViewer)
		m.setStatus(summary, false)
		return nil
	}
	m.setStatus(summary, false)
	return nil
}

// --- FileExtList (_CP) ---

type extStat struct {
	Ext   string
	Count int
	Bytes int64
}

func summarizeExtensions(dir string) ([]extStat, int, int64, error) {
	nativeDir := filepath.Clean(filepath.FromSlash(dir))
	if !isDir(nativeDir) {
		return nil, 0, 0, fmt.Errorf("フォルダが見つかりません: %s", dir)
	}
	byExt := map[string]*extStat{}
	totalFiles := 0
	var totalBytes int64
	err := filepath.WalkDir(nativeDir, func(p string, d fs.DirEntry, werr error) error {
		if werr != nil || d == nil {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := d.Info()
		if err != nil || !info.Mode().IsRegular() {
			return nil
		}
		ext := strings.ToLower(filepath.Ext(d.Name()))
		st := byExt[ext]
		if st == nil {
			st = &extStat{Ext: ext}
			byExt[ext] = st
		}
		st.Count++
		st.Bytes += info.Size()
		totalFiles++
		totalBytes += info.Size()
		return nil
	})
	if err != nil {
		return nil, 0, 0, err
	}
	out := make([]extStat, 0, len(byExt))
	for _, st := range byExt {
		out = append(out, *st)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Bytes != out[j].Bytes {
			return out[i].Bytes > out[j].Bytes
		}
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Ext < out[j].Ext
	})
	return out, totalFiles, totalBytes, nil
}

func (m *model) openFileExtListCmd(cp bool) tea.Cmd {
	ap := m.activePane()
	if ap.Kind != ProvLocal {
		m.setStatus("拡張子別一覧はローカルフォルダでのみ使える", true)
		return nil
	}
	targetDir := ap.Dir
	if cp {
		if cur := ap.currentItem(); cur != nil && cur.kind == itDir && !cur.remote() && !cur.inZip() && cur.path != "" {
			targetDir = cur.path
		}
	}
	stats, totalFiles, totalBytes, err := summarizeExtensions(targetDir)
	if err != nil {
		m.setStatus("拡張子集計エラー: "+err.Error(), true)
		return nil
	}
	if len(stats) == 0 {
		m.setStatus("集計対象のファイルがありません: "+targetDir, false)
		return nil
	}

	items := make([]choiceItem, 0, len(stats))
	for _, st := range stats {
		name := st.Ext
		if name == "" {
			name = "(拡張子なし)"
		}
		pct := 0.0
		if totalBytes > 0 {
			pct = float64(st.Bytes) * 100 / float64(totalBytes)
		}
		items = append(items, choiceItem{
			Label:   fmt.Sprintf("%-12s %6d ファイル", name, st.Count),
			Sub:     fmt.Sprintf("%9s (%.1f%%)", humanSize(st.Bytes), pct),
			Tag:     fmt.Sprintf("*%s", st.Ext),
			Payload: st,
		})
	}
	m.ov = overlayState{
		kind:     ovExtList,
		listKind: "extlist",
		title:    fmt.Sprintf("拡張子別一覧 (%s: %d件 / %s)  [Enter:絞込 /:検索 Esc:閉じる]", baseName(targetDir), totalFiles, humanSize(totalBytes)),
		input:    newOverlayInput("絞込: ", "拡張子", ""),
		allItems: items,
		items:    items,
	}
	return nil
}
