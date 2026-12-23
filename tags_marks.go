package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
)

// --- 共通パス正規化・移動追従ヘルパ ---

func canonComparePath(p string) string {
	p = strings.ReplaceAll(strings.TrimSpace(p), `\`, `/`)
	if len(p) > 3 {
		p = strings.TrimRight(p, `/`)
	}
	if runtime.GOOS == "windows" {
		return strings.ToLower(p)
	}
	return p
}

func makeItemRecordKey(machine, p string) string {
	if machine == "" {
		machine = "local"
	}
	np := p
	if machine == "local" {
		np = normalizeWorkItemPath("local", p)
	} else {
		np = strings.TrimRight(strings.ReplaceAll(strings.TrimSpace(p), `\`, `/`), `/`)
	}
	return machine + "\x00" + canonComparePath(np)
}

func rewriteMovedPath(curPath, oldPath, newPath string, isDirMoved bool) (string, bool) {
	cCur := canonComparePath(curPath)
	cOld := canonComparePath(oldPath)
	if cOld == "" {
		return curPath, false
	}
	if cCur == cOld {
		return newPath, true
	}
	if isDirMoved && strings.HasPrefix(cCur, cOld+"/") {
		rel := curPath[len(strings.TrimRight(strings.ReplaceAll(oldPath, `\`, `/`), `/`)):]
		return strings.TrimRight(strings.ReplaceAll(newPath, `\`, `/`), `/`) + rel, true
	}
	return curPath, false
}

// --- メモ付き栞 (NyanFi Mark 系) ---

// BookmarkRecord は 1 ファイル/ディレクトリに付けたメモ付き栞。
type BookmarkRecord struct {
	Machine   string    `json:"machine,omitempty"`
	Path      string    `json:"path"`
	Name      string    `json:"name"`
	IsDir     bool      `json:"is_dir,omitempty"`
	Memo      string    `json:"memo,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

type bookmarkFileDoc struct {
	Items []BookmarkRecord `json:"items"`
}

func bookmarksFilePath(root string) string {
	if root == "" {
		if uc := userHomeDir(); uc != "" {
			return filepath.Join(uc, "bookmarks.json")
		}
		return filepath.Join(os.TempDir(), "nyancli-bookmarks.json")
	}
	return filepath.Join(filepath.FromSlash(root), "state", "bookmarks.json")
}

func loadBookmarkStore(root string) map[string]BookmarkRecord {
	out := map[string]BookmarkRecord{}
	b, err := os.ReadFile(bookmarksFilePath(root))
	if err != nil {
		return out
	}
	var doc bookmarkFileDoc
	if err := json.Unmarshal(b, &doc); err != nil {
		return out
	}
	for _, rec := range doc.Items {
		if rec.Machine == "" {
			rec.Machine = "local"
		}
		if rec.Machine == "local" {
			rec.Path = normalizeWorkItemPath("local", rec.Path)
		}
		if rec.Path == "" {
			continue
		}
		out[makeItemRecordKey(rec.Machine, rec.Path)] = rec
	}
	return out
}

func saveBookmarkStore(root string, store map[string]BookmarkRecord) error {
	items := make([]BookmarkRecord, 0, len(store))
	for _, r := range store {
		items = append(items, r)
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].UpdatedAt.Equal(items[j].UpdatedAt) {
			return items[i].Path < items[j].Path
		}
		return items[i].UpdatedAt.After(items[j].UpdatedAt)
	})
	b, err := json.MarshalIndent(bookmarkFileDoc{Items: items}, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomicTextFile(bookmarksFilePath(root), string(b)+"\n")
}

func (m *model) initBookmarksAndTags() {
	m.bookmarks = loadBookmarkStore(m.cfg.Root)
	m.tagDB = loadTagStore(m.cfg.Root)
}

func (m *model) lookupBookmark(it item) (BookmarkRecord, bool) {
	if len(m.bookmarks) == 0 || it.kind == itUp || it.workSep {
		return BookmarkRecord{}, false
	}
	rec, ok := m.bookmarks[makeItemRecordKey(it.machine, it.path)]
	return rec, ok
}

func (m *model) bookmarkTargets(selAll bool) []item {
	switch m.mode {
	case ModeTextViewer:
		if m.tv.Item.path != "" {
			return []item{m.tv.Item}
		}
		return nil
	case ModeImageViewer:
		ap := m.activePane()
		if selAll {
			var out []item
			for _, it := range m.iv.Items {
				if ap.Marked[it.key()] {
					out = append(out, it)
				}
			}
			if len(out) > 0 {
				return out
			}
		}
		if cur := m.iv.current(); cur != nil {
			return []item{*cur}
		}
		return nil
	default:
		ap := m.activePane()
		if selAll {
			return ap.targetItems()
		}
		if it := ap.currentItem(); it != nil && it.kind != itUp && !it.workSep {
			return []item{*it}
		}
		return nil
	}
}

func (m *model) setBookmarksForItems(items []item, memo string) {
	if len(items) == 0 {
		return
	}
	if m.bookmarks == nil {
		m.bookmarks = map[string]BookmarkRecord{}
	}
	now := time.Now()
	for _, it := range items {
		mach := it.machine
		if mach == "" {
			mach = "local"
		}
		np := it.path
		if mach == "local" {
			np = normalizeWorkItemPath("local", np)
		}
		k := makeItemRecordKey(mach, np)
		m.bookmarks[k] = BookmarkRecord{
			Machine:   mach,
			Path:      np,
			Name:      it.name,
			IsDir:     it.kind == itDir,
			Memo:      memo,
			UpdatedAt: now,
		}
	}
	if !m.cfg.DryRun {
		_ = saveBookmarkStore(m.cfg.Root, m.bookmarks)
	}
}

func (m *model) execBookmarkCmd(ctx CmdContext) tea.Cmd {
	if m.bookmarks == nil {
		m.bookmarks = map[string]BookmarkRecord{}
	}
	selMode := ctx.HasParam("SL")
	noDown := ctx.HasParam("ND")
	wantInput := ctx.HasParam("IM")

	items := m.bookmarkTargets(selMode)
	if len(items) == 0 {
		m.setStatus("栞を付ける項目がない", true)
		return nil
	}

	// _IM 以外はパラメータまたは Arg からメモ内容を取り出す (SL/IM/ND を除く)
	memoParts := make([]string, 0, len(ctx.Params)+1)
	for _, p := range ctx.Params {
		up := strings.ToUpper(strings.TrimSpace(p))
		if up == "IM" || up == "SL" || up == "ND" {
			continue
		}
		memoParts = append(memoParts, p)
	}
	if strings.TrimSpace(ctx.Arg) != "" {
		memoParts = append(memoParts, strings.TrimSpace(ctx.Arg))
	}
	memoArg := strings.TrimSpace(strings.Join(memoParts, " "))

	if wantInput {
		curMemo := ""
		if cur, ok := m.lookupBookmark(items[0]); ok {
			curMemo = cur.Memo
		}
		m.ov = overlayState{
			kind:        ovInput,
			title:       fmt.Sprintf("栞メモ設定 (%d件)", len(items)),
			input:       newOverlayInput("メモ: ", "覚え書きを入力 (空でメモなし栞)", curMemo),
			inpPurpose:  inpBookmarkMemo,
			cnfItems:    items,
			cnfDstLabel: fmt.Sprint(noDown),
		}
		return textinput.Blink
	}

	if memoArg != "" {
		m.setBookmarksForItems(items, memoArg)
		m.setStatus(fmt.Sprintf("栞を設定した (%d件: %s)", len(items), memoArg), false)
		if !noDown && m.mode == ModeFiler {
			m.activePane().moveSel(1, m.appCfg.General.LoopCursor, m.listHeight())
		}
		return m.ensurePreview()
	}

	// 引数なしはトグル動作
	if len(items) == 1 {
		k := makeItemRecordKey(items[0].machine, items[0].path)
		if _, exists := m.bookmarks[k]; exists {
			delete(m.bookmarks, k)
			if !m.cfg.DryRun {
				_ = saveBookmarkStore(m.cfg.Root, m.bookmarks)
			}
			m.setStatus("栞を解除した: "+items[0].name, false)
			if !noDown && m.mode == ModeFiler {
				m.activePane().moveSel(1, m.appCfg.General.LoopCursor, m.listHeight())
			}
			return m.ensurePreview()
		}
	}
	m.setBookmarksForItems(items, "")
	m.setStatus(fmt.Sprintf("栞を登録した (%d件)", len(items)), false)
	if !noDown && m.mode == ModeFiler {
		m.activePane().moveSel(1, m.appCfg.General.LoopCursor, m.listHeight())
	}
	return m.ensurePreview()
}

func (m *model) clearBookmarksCmd(ctx CmdContext) tea.Cmd {
	if ctx.HasParam("AC") || m.mode == ModeTextViewer {
		if len(m.bookmarks) == 0 {
			m.setStatus("登録済みの栞がない", false)
			return nil
		}
		if ctx.HasParam("AC") {
			cnt := len(m.bookmarks)
			m.bookmarks = map[string]BookmarkRecord{}
			if !m.cfg.DryRun {
				_ = saveBookmarkStore(m.cfg.Root, m.bookmarks)
			}
			ap := m.activePane()
			if ap.MarkMaskOnly {
				ap.MarkMaskOnly = false
				m.rebuildPaneRows(ap, m.listHeight())
			}
			m.setStatus(fmt.Sprintf("すべての栞 (%d件) を消去した", cnt), false)
			return m.ensurePreview()
		}
	}
	// デフォルト: 選択中または全栞を消去 (対象項目に栞があればそれを消す、選択なしなら全消去確認不要で現在ディレクトリ/全体クリア)
	targets := m.bookmarkTargets(true)
	removed := 0
	for _, it := range targets {
		k := makeItemRecordKey(it.machine, it.path)
		if _, ok := m.bookmarks[k]; ok {
			delete(m.bookmarks, k)
			removed++
		}
	}
	if removed == 0 && len(m.bookmarks) > 0 && !ctx.HasParam("SEL") {
		removed = len(m.bookmarks)
		m.bookmarks = map[string]BookmarkRecord{}
	}
	if removed > 0 && !m.cfg.DryRun {
		_ = saveBookmarkStore(m.cfg.Root, m.bookmarks)
	}
	m.setStatus(fmt.Sprintf("栞を %d件 解除した", removed), false)
	return m.ensurePreview()
}

func (m *model) openBookmarkListOverlay() tea.Cmd {
	items := m.buildBookmarkChoiceItems("")
	m.ov = overlayState{
		kind:     ovBookmarkList,
		title:    "栞マーク一覧 (Enter:移動 / /:絞込 / e:メモ編集 / d:削除 / Esc:閉)",
		items:    items,
		allItems: items,
		listKind: "bookmark",
		input:    newOverlayInput("絞込: ", "パス・メモで検索", ""),
	}
	return nil
}

func (m *model) buildBookmarkChoiceItems(filter string) []choiceItem {
	recs := make([]BookmarkRecord, 0, len(m.bookmarks))
	for _, r := range m.bookmarks {
		recs = append(recs, r)
	}
	sort.Slice(recs, func(i, j int) bool {
		if recs[i].UpdatedAt.Equal(recs[j].UpdatedAt) {
			return recs[i].Path < recs[j].Path
		}
		return recs[i].UpdatedAt.After(recs[j].UpdatedAt)
	})
	fq := strings.ToLower(strings.TrimSpace(filter))
	var out []choiceItem
	for _, r := range recs {
		loc := r.Path
		if r.Machine != "" && r.Machine != "local" {
			loc = r.Machine + ":" + r.Path
		}
		hay := strings.ToLower(loc + " " + r.Memo)
		if fq != "" && !strings.Contains(hay, fq) {
			continue
		}
		sub := r.UpdatedAt.Format("01/02 15:04")
		if r.Memo != "" {
			sub = "[メモ] " + r.Memo + " (" + sub + ")"
		}
		tag := "栞"
		if r.Machine == "local" && !fileExists(r.Path) && !isDir(r.Path) {
			tag = "不在"
		}
		out = append(out, choiceItem{
			Label:   loc,
			Sub:     sub,
			Tag:     tag,
			Payload: r,
		})
	}
	return out
}

func (m *model) findMarksCmd(ctx CmdContext) tea.Cmd {
	incAll := ctx.HasParam("AL")
	target := m.activePane()
	if ctx.HasParam("OP") {
		target = m.oppositePane()
	}
	recs := make([]BookmarkRecord, 0, len(m.bookmarks))
	for _, r := range m.bookmarks {
		recs = append(recs, r)
	}
	sort.Slice(recs, func(i, j int) bool {
		return recs[i].UpdatedAt.After(recs[j].UpdatedAt)
	})
	var found []item
	for _, r := range recs {
		mach := r.Machine
		if mach == "" {
			mach = "local"
		}
		it := item{
			kind:    itFile,
			machine: mach,
			path:    r.Path,
			name:    baseName(r.Path),
			alias:   r.Memo,
			tags:    m.itemTagNames(mach, r.Path),
		}
		if r.IsDir {
			it.kind = itDir
		}
		if mach == "local" {
			fi, err := os.Stat(filepath.FromSlash(r.Path))
			if err != nil {
				if !incAll {
					continue
				}
				it.missing = true
			} else {
				if fi.IsDir() {
					it.kind = itDir
				} else {
					it.kind = itFile
				}
				it.size = fi.Size()
				it.mtime = fi.ModTime()
				it.hasStat = true
			}
		}
		found = append(found, it)
	}
	if !target.Kind.IsVirtual() {
		target.Return = target.returnState(target.SelKey)
	}
	target.Kind = ProvFind
	target.Machine = "local"
	target.Dir = fmt.Sprintf("@find:栞 (%d件)", len(found))
	target.Loading = false
	target.Err = ""
	target.Entries = found
	m.rebuildPaneRows(target, m.listHeight())
	m.setStatus(fmt.Sprintf("栞検索: %d件", len(found)), false)
	return m.ensurePreview()
}

func (m *model) selBookmarkedItems() tea.Cmd {
	ap := m.activePane()
	cnt := 0
	if m.mode == ModeImageViewer {
		for _, it := range m.iv.Items {
			if _, ok := m.lookupBookmark(it); ok {
				ap.Marked[it.key()] = true
				cnt++
			}
		}
	} else {
		for _, r := range ap.Rows {
			if r.header || r.it.kind == itUp || r.it.workSep {
				continue
			}
			if _, ok := m.lookupBookmark(r.it); ok {
				ap.Marked[r.it.key()] = true
				cnt++
			}
		}
	}
	m.setStatus(fmt.Sprintf("栞のある項目を %d件 選択した", cnt), false)
	return nil
}

func (m *model) toggleMarkMask(cancelAll bool) tea.Cmd {
	ap := m.activePane()
	if cancelAll || ap.MarkMaskOnly {
		ap.MarkMaskOnly = false
		m.rebuildPaneRows(ap, m.listHeight())
		m.setStatus("栞マスクを解除した", false)
		return m.ensurePreview()
	}
	// 現在のペイン内に栞項目が 1 件以上ある場合のみ絞り込む
	hasMark := false
	for _, r := range ap.Rows {
		if !r.header && r.it.kind != itUp {
			if _, ok := m.lookupBookmark(r.it); ok {
				hasMark = true
				break
			}
		}
	}
	if !hasMark {
		m.setStatus("現在の一覧に栞が付いた項目がない", false)
		return nil
	}
	ap.MarkMaskOnly = true
	m.rebuildPaneRows(ap, m.listHeight())
	m.setStatus("栞のある項目だけに絞り込んだ", false)
	return m.ensurePreview()
}

func (m *model) stepBookmark(dir int) tea.Cmd {
	if m.mode == ModeImageViewer {
		n := len(m.iv.Items)
		if n == 0 {
			return nil
		}
		for step := 1; step <= n; step++ {
			idx := (m.iv.Index + dir*step%n + n) % n
			if _, ok := m.lookupBookmark(m.iv.Items[idx]); ok {
				m.iv.Index = idx
				return m.ensureImage()
			}
		}
		m.setStatus("画像一覧に栞が付いた項目がない", false)
		return nil
	}
	ap := m.activePane()
	n := len(ap.Rows)
	if n == 0 {
		return nil
	}
	start := ap.Sel
	if start < 0 {
		start = 0
	}
	for step := 1; step <= n; step++ {
		idx := (start + dir*step%n + n) % n
		r := ap.Rows[idx]
		if !r.header && r.it.kind != itUp {
			if _, ok := m.lookupBookmark(r.it); ok {
				ap.setSel(idx, m.listHeight())
				return m.ensurePreview()
			}
		}
	}
	m.setStatus("現在の一覧に栞が付いた項目がない", false)
	return nil
}

func (m *model) updateBookmarkPath(machine, oldPath, newPath string, isDirMoved bool) {
	if len(m.bookmarks) == 0 {
		return
	}
	if machine == "" {
		machine = "local"
	}
	changed := false
	next := make(map[string]BookmarkRecord, len(m.bookmarks))
	for k, rec := range m.bookmarks {
		rm := rec.Machine
		if rm == "" {
			rm = "local"
		}
		if rm == machine {
			if np, ok := rewriteMovedPath(rec.Path, oldPath, newPath, isDirMoved); ok {
				rec.Path = np
				rec.Name = baseName(np)
				next[makeItemRecordKey(rm, np)] = rec
				changed = true
				continue
			}
		}
		next[k] = rec
	}
	if changed {
		m.bookmarks = next
		if !m.cfg.DryRun {
			_ = saveBookmarkStore(m.cfg.Root, m.bookmarks)
		}
	}
}

// --- タグ管理 (TAGDATA.TXT 取込 + 独自 state/tags.json) ---

// TagRecord は 1 ファイル/ディレクトリに付与されたタグ一覧。
type TagRecord struct {
	Machine   string    `json:"machine,omitempty"`
	Path      string    `json:"path"`
	Tags      []string  `json:"tags"`
	UpdatedAt time.Time `json:"updated_at"`
}

type tagFileDoc struct {
	Items []TagRecord `json:"items"`
}

func tagsFilePath(root string) string {
	if root == "" {
		if uc := userHomeDir(); uc != "" {
			return filepath.Join(uc, "tags.json")
		}
		return filepath.Join(os.TempDir(), "nyancli-tags.json")
	}
	return filepath.Join(filepath.FromSlash(root), "state", "tags.json")
}

func normalizeTagTokens(parts ...string) []string {
	seen := map[string]bool{}
	var out []string
	for _, raw := range parts {
		for _, tok := range strings.FieldsFunc(raw, func(r rune) bool {
			return r == ';' || r == ',' || r == '\t' || r == ' '
		}) {
			t := strings.TrimSpace(tok)
			if t == "" {
				continue
			}
			low := strings.ToLower(t)
			if !seen[low] {
				seen[low] = true
				out = append(out, t)
			}
		}
	}
	return out
}

func loadTagStore(root string) map[string]TagRecord {
	out := map[string]TagRecord{}
	b, err := os.ReadFile(tagsFilePath(root))
	if err != nil {
		return out
	}
	var doc tagFileDoc
	if err := json.Unmarshal(b, &doc); err != nil {
		return out
	}
	for _, rec := range doc.Items {
		if rec.Machine == "" {
			rec.Machine = "local"
		}
		if rec.Machine == "local" {
			rec.Path = normalizeWorkItemPath("local", rec.Path)
		}
		rec.Tags = normalizeTagTokens(rec.Tags...)
		if rec.Path == "" || len(rec.Tags) == 0 {
			continue
		}
		out[makeItemRecordKey(rec.Machine, rec.Path)] = rec
	}
	return out
}

func saveTagStore(root string, store map[string]TagRecord) error {
	items := make([]TagRecord, 0, len(store))
	for _, rec := range store {
		if len(rec.Tags) == 0 {
			continue
		}
		items = append(items, rec)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Path < items[j].Path })
	b, err := json.MarshalIndent(tagFileDoc{Items: items}, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomicTextFile(tagsFilePath(root), string(b)+"\n")
}

// parseNyanFiTagData は NyanFi の TAGDATA.TXT ("パス\tタグ...") 本文を解析する。
func parseNyanFiTagData(text string) []TagRecord {
	text = strings.TrimPrefix(text, "\xef\xbb\xbf")
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	now := time.Now()
	var out []TagRecord
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, ";") || strings.HasPrefix(line, "#") {
			continue
		}
		tab := strings.IndexByte(line, '\t')
		if tab <= 0 {
			continue
		}
		rawPath := strings.TrimSpace(line[:tab])
		rawTags := strings.TrimSpace(line[tab+1:])
		tags := normalizeTagTokens(rawTags)
		if rawPath == "" || len(tags) == 0 {
			continue
		}
		out = append(out, TagRecord{
			Machine:   "local",
			Path:      normalizeWorkItemPath("local", rawPath),
			Tags:      tags,
			UpdatedAt: now,
		})
	}
	return out
}

// importNyanFiTagDataFile は NyanFi の TAGDATA.TXT を読み取り専用で読み込み、<Root>/state/tags.json にマージ保存する。
func importNyanFiTagDataFile(tagTxtPath, root string) (int, string, error) {
	b, err := os.ReadFile(filepath.FromSlash(tagTxtPath))
	if err != nil {
		return 0, "", err
	}
	text, _, ok := decodeText(b, false)
	if !ok {
		text = string(b)
	}
	recs := parseNyanFiTagData(text)
	store := loadTagStore(root)
	for _, rec := range recs {
		k := makeItemRecordKey(rec.Machine, rec.Path)
		if prev, exists := store[k]; exists {
			merged := normalizeTagTokens(append(prev.Tags, rec.Tags...)...)
			rec.Tags = merged
		}
		store[k] = rec
	}
	if err := saveTagStore(root, store); err != nil {
		return 0, "", err
	}
	return len(recs), tagsFilePath(root), nil
}

func (m *model) itemTagNames(machine, p string) []string {
	if len(m.tagDB) == 0 {
		return nil
	}
	rec, ok := m.tagDB[makeItemRecordKey(machine, p)]
	if !ok {
		return nil
	}
	return rec.Tags
}

func (m *model) knownTagNames() []string {
	counts := map[string]int{}
	canon := map[string]string{}
	for _, rec := range m.tagDB {
		for _, t := range rec.Tags {
			low := strings.ToLower(t)
			counts[low]++
			if canon[low] == "" {
				canon[low] = t
			}
		}
	}
	names := make([]string, 0, len(canon))
	for low, label := range canon {
		_ = counts[low]
		names = append(names, label)
	}
	sort.Slice(names, func(i, j int) bool { return strings.ToLower(names[i]) < strings.ToLower(names[j]) })
	return names
}

func (m *model) tagTargetItems() []item {
	switch m.mode {
	case ModeImageViewer:
		ap := m.activePane()
		var out []item
		for _, it := range m.iv.Items {
			if ap.Marked[it.key()] {
				out = append(out, it)
			}
		}
		if len(out) > 0 {
			return out
		}
		if cur := m.iv.current(); cur != nil {
			return []item{*cur}
		}
		return nil
	case ModeTextViewer:
		if m.tv.Item.path != "" {
			return []item{m.tv.Item}
		}
		return nil
	default:
		return m.activePane().targetItems()
	}
}

func (m *model) startTagCommand(mode, arg string) tea.Cmd {
	items := m.tagTargetItems()
	if len(items) == 0 {
		m.setStatus("タグを操作する項目が選ばれていない", true)
		return nil
	}
	arg = strings.TrimSpace(arg)
	if arg == ";" {
		arg = ""
	}
	if arg != "" {
		return m.applyTagsToItems(items, normalizeTagTokens(arg), mode)
	}

	var curTags string
	if len(items) == 1 {
		curTags = strings.Join(m.itemTagNames(items[0].machine, items[0].path), ";")
	}
	var purpose inputPurpose
	var title, initial string
	switch mode {
	case "set":
		purpose = inpSetTag
		title = fmt.Sprintf("タグを設定 (%d件 / ; または , 区切り / 空で削除)", len(items))
		initial = curTags
	case "add":
		purpose = inpAddTag
		title = fmt.Sprintf("タグを追加 (%d件 / ; または , 区切り)", len(items))
	case "del":
		if m.activePane().Kind == ProvTag && m.activePane().TagQuery != "" {
			return m.applyTagsToItems(items, normalizeTagTokens(m.activePane().TagQuery), "del")
		}
		purpose = inpDelTag
		title = fmt.Sprintf("タグを削除 (%d件 / 空欄ですべて削除)", len(items))
		initial = curTags
	}

	known := m.knownTagNames()
	cands := make([]choiceItem, 0, len(known))
	for _, t := range known {
		cands = append(cands, choiceItem{Label: t})
	}
	m.ov = overlayState{
		kind:       ovInput,
		title:      title,
		input:      newOverlayInput("タグ: ", "例: work;important", initial),
		inpPurpose: purpose,
		cnfItems:   items,
		items:      cands,
	}
	return textinput.Blink
}

func (m *model) applyTagsToItems(items []item, tags []string, mode string) tea.Cmd {
	if len(items) == 0 {
		return nil
	}
	if m.tagDB == nil {
		m.tagDB = map[string]TagRecord{}
	}
	if m.cfg.DryRun {
		m.setStatus(fmt.Sprintf("[dry-run] タグ%s %d件: %v", mode, len(items), tags), false)
		return nil
	}
	now := time.Now()
	changed := 0
	for _, it := range items {
		if it.kind == itUp || it.workSep || it.inZip() {
			continue
		}
		mach := it.machine
		if mach == "" {
			mach = "local"
		}
		np := it.path
		if mach == "local" {
			np = normalizeWorkItemPath("local", np)
		}
		k := makeItemRecordKey(mach, np)
		prev := m.tagDB[k].Tags
		var next []string
		switch mode {
		case "set":
			next = tags
		case "add":
			next = normalizeTagTokens(append(append([]string(nil), prev...), tags...)...)
		case "del":
			if len(tags) == 0 {
				next = nil
			} else {
				delSet := map[string]bool{}
				for _, t := range tags {
					delSet[strings.ToLower(t)] = true
				}
				for _, pt := range prev {
					if !delSet[strings.ToLower(pt)] {
						next = append(next, pt)
					}
				}
			}
		}
		if len(next) == 0 {
			if _, ok := m.tagDB[k]; ok {
				delete(m.tagDB, k)
				changed++
			}
		} else {
			m.tagDB[k] = TagRecord{Machine: mach, Path: np, Tags: next, UpdatedAt: now}
			changed++
		}
	}
	_ = saveTagStore(m.cfg.Root, m.tagDB)
	m.refreshTagAndWorkPanes()
	switch mode {
	case "set":
		m.setStatus(fmt.Sprintf("タグを設定した (%d件)", changed), false)
	case "add":
		m.setStatus(fmt.Sprintf("タグを追加した (%d件)", changed), false)
	case "del":
		m.setStatus(fmt.Sprintf("タグを削除した (%d件)", changed), false)
	}
	return m.ensurePreview()
}

func (m *model) refreshTagAndWorkPanes() {
	t := m.activeTab()
	for i := range t.Panes {
		if t.Panes[i].Kind == ProvTag || t.Panes[i].Kind == ProvWork {
			m.rebuildPaneRows(&t.Panes[i], m.listHeight())
		}
	}
}

// pruneVirtualPaneItems は移動/削除で元パスから無くなった項目を @find/@grep/@dupl の一覧から取り除く。
func (m *model) pruneVirtualPaneItems(removed []item) {
	if len(removed) == 0 {
		return
	}
	listH := m.listHeight()
	isRemoved := func(entry item) bool {
		eMach := entry.machine
		if eMach == "" {
			eMach = "local"
		}
		for _, r := range removed {
			rMach := r.machine
			if rMach == "" {
				rMach = "local"
			}
			if !strings.EqualFold(eMach, rMach) {
				continue
			}
			if _, hit := rewriteMovedPath(entry.path, r.path, "", r.kind == itDir); hit {
				return true
			}
		}
		return false
	}
	for ti := range m.tabs {
		t := &m.tabs[ti]
		for pi := range t.Panes {
			p := &t.Panes[pi]
			if p.Kind != ProvFind && p.Kind != ProvGrep && p.Kind != ProvDupl {
				continue
			}
			filtered := make([]item, 0, len(p.Entries))
			changed := false
			for _, entry := range p.Entries {
				if isRemoved(entry) {
					delete(p.Marked, entry.key())
					changed = true
					continue
				}
				filtered = append(filtered, entry)
			}
			if changed {
				p.Entries = filtered
				m.rebuildPaneRows(p, listH)
			}
		}
	}
}

func (m *model) startFindTagCmd(arg string, useOpp bool) tea.Cmd {
	arg = strings.TrimSpace(arg)
	if arg == ";" {
		arg = ""
	}
	if arg != "" {
		return m.openTagFindPane(arg, useOpp)
	}
	known := m.knownTagNames()
	cands := make([]choiceItem, 0, len(known))
	for _, t := range known {
		cands = append(cands, choiceItem{Label: t})
	}
	flagOpp := ""
	if useOpp {
		flagOpp = "op"
	}
	m.ov = overlayState{
		kind:        ovInput,
		title:       "タグ検索 (; 区切りで複数 OR 検索)",
		input:       newOverlayInput("タグ: ", "例: work;todo (空ですべてのタグ付き)", ""),
		inpPurpose:  inpFindTag,
		cnfDstLabel: flagOpp,
		items:       cands,
	}
	return textinput.Blink
}

func (m *model) openTagFindPane(query string, useOpp bool) tea.Cmd {
	target := m.activePane()
	if useOpp {
		target = m.oppositePane()
	}
	if !target.Kind.IsVirtual() {
		target.Return = target.returnState(target.SelKey)
	}
	q := strings.TrimSpace(query)
	target.Kind = ProvTag
	target.Machine = "local"
	target.TagQuery = q
	if q == "" {
		target.Dir = "@tag:*"
	} else {
		target.Dir = "@tag:" + q
	}
	target.Loading = false
	target.Err = ""
	m.rebuildPaneRows(target, m.listHeight())
	m.setStatus(fmt.Sprintf("タグ検索 (%s): %d件", target.Dir, len(target.Entries)), false)
	return m.ensurePreview()
}

func (m *model) buildTagFindItems(query string) []item {
	want := normalizeTagTokens(query)
	wantSet := map[string]bool{}
	for _, w := range want {
		wantSet[strings.ToLower(w)] = true
	}
	recs := make([]TagRecord, 0, len(m.tagDB))
	for _, rec := range m.tagDB {
		if len(wantSet) > 0 {
			matched := false
			for _, t := range rec.Tags {
				if wantSet[strings.ToLower(t)] {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
		}
		recs = append(recs, rec)
	}
	sort.Slice(recs, func(i, j int) bool { return recs[i].Path < recs[j].Path })

	out := make([]item, 0, len(recs))
	for _, rec := range recs {
		mach := rec.Machine
		if mach == "" {
			mach = "local"
		}
		it := item{
			kind:    itFile,
			machine: mach,
			path:    rec.Path,
			name:    baseName(rec.Path),
			tags:    append([]string(nil), rec.Tags...),
		}
		if mach == "local" {
			if fi, err := os.Stat(filepath.FromSlash(rec.Path)); err != nil {
				it.missing = true
			} else {
				if fi.IsDir() {
					it.kind = itDir
				}
				it.size = fi.Size()
				it.mtime = fi.ModTime()
				it.hasStat = true
			}
		}
		out = append(out, it)
	}
	return out
}

func (m *model) startTagSelectCmd(arg string) tea.Cmd {
	arg = strings.TrimSpace(arg)
	if arg == ";" {
		arg = ""
	}
	if arg != "" {
		return m.selectByTagQuery(arg)
	}
	known := m.knownTagNames()
	cands := make([]choiceItem, 0, len(known))
	for _, t := range known {
		cands = append(cands, choiceItem{Label: t})
	}
	m.ov = overlayState{
		kind:       ovInput,
		title:      "タグで項目を選択 (* で全タグ付き)",
		input:      newOverlayInput("タグ: ", "例: work (* でタグ付きのすべて)", ""),
		inpPurpose: inpTagSelect,
		items:      cands,
	}
	return textinput.Blink
}

func (m *model) selectByTagQuery(query string) tea.Cmd {
	q := strings.TrimSpace(query)
	selectAll := q == "*" || q == ""
	want := normalizeTagTokens(q)
	wantSet := map[string]bool{}
	for _, w := range want {
		wantSet[strings.ToLower(w)] = true
	}
	matches := func(it item) bool {
		if it.kind == itUp || it.workSep {
			return false
		}
		tags := m.itemTagNames(it.machine, it.path)
		if len(tags) == 0 {
			return false
		}
		if selectAll {
			return true
		}
		for _, t := range tags {
			if wantSet[strings.ToLower(t)] {
				return true
			}
		}
		return false
	}

	ap := m.activePane()
	cnt := 0
	if m.mode == ModeImageViewer {
		for _, it := range m.iv.Items {
			if matches(it) {
				ap.Marked[it.key()] = true
				cnt++
			}
		}
	} else {
		for _, r := range ap.Rows {
			if !r.header && matches(r.it) {
				ap.Marked[r.it.key()] = true
				cnt++
			}
		}
	}
	m.setStatus(fmt.Sprintf("タグ一致項目を %d件 選択した", cnt), false)
	return nil
}

func (m *model) trimTagDataCmd() tea.Cmd {
	if len(m.tagDB) == 0 {
		m.setStatus("タグデータが空", false)
		return nil
	}
	removed := 0
	for k, rec := range m.tagDB {
		if rec.Machine == "" || rec.Machine == "local" {
			if !fileExists(rec.Path) && !isDir(rec.Path) {
				delete(m.tagDB, k)
				removed++
			}
		}
	}
	if removed > 0 && !m.cfg.DryRun {
		_ = saveTagStore(m.cfg.Root, m.tagDB)
		m.refreshTagAndWorkPanes()
	}
	m.setStatus(fmt.Sprintf("存在しない項目のタグデータを %d件 整理した", removed), false)
	return m.ensurePreview()
}

func (m *model) updateTaggedPath(machine, oldPath, newPath string, isDirMoved bool) {
	if len(m.tagDB) == 0 {
		return
	}
	if machine == "" {
		machine = "local"
	}
	changed := false
	next := make(map[string]TagRecord, len(m.tagDB))
	for k, rec := range m.tagDB {
		rm := rec.Machine
		if rm == "" {
			rm = "local"
		}
		if rm == machine {
			if np, ok := rewriteMovedPath(rec.Path, oldPath, newPath, isDirMoved); ok {
				rec.Path = np
				next[makeItemRecordKey(rm, np)] = rec
				changed = true
				continue
			}
		}
		next[k] = rec
	}
	if changed {
		m.tagDB = next
		if !m.cfg.DryRun {
			_ = saveTagStore(m.cfg.Root, m.tagDB)
		}
	}
}

func (m *model) removeTaggedAndBookmarkedPaths(items []item) {
	tagChanged := false
	bmChanged := false
	for _, it := range items {
		if it.inZip() || it.workSep || it.kind == itUp {
			continue
		}
		mach := it.machine
		if mach == "" {
			mach = "local"
		}
		cTarget := canonComparePath(it.path)
		isD := it.kind == itDir
		for k, rec := range m.tagDB {
			rm := rec.Machine
			if rm == "" {
				rm = "local"
			}
			if rm != mach {
				continue
			}
			cRec := canonComparePath(rec.Path)
			if cRec == cTarget || (isD && strings.HasPrefix(cRec, cTarget+"/")) {
				delete(m.tagDB, k)
				tagChanged = true
			}
		}
		for k, rec := range m.bookmarks {
			rm := rec.Machine
			if rm == "" {
				rm = "local"
			}
			if rm != mach {
				continue
			}
			cRec := canonComparePath(rec.Path)
			if cRec == cTarget || (isD && strings.HasPrefix(cRec, cTarget+"/")) {
				delete(m.bookmarks, k)
				bmChanged = true
			}
		}
	}
	if tagChanged && !m.cfg.DryRun {
		_ = saveTagStore(m.cfg.Root, m.tagDB)
		m.refreshTagAndWorkPanes()
	}
	if bmChanged && !m.cfg.DryRun {
		_ = saveBookmarkStore(m.cfg.Root, m.bookmarks)
	}
}
