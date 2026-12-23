package main

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"

	tea "github.com/charmbracelet/bubbletea"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/transform"
)

func execListCmd(t *testing.T, m *model, raw string) {
	t.Helper()
	pipe, err := parseCmdPipeline(raw)
	if err != nil {
		t.Fatalf("parseCmdPipeline(%q): %v", raw, err)
	}
	if cmd := m.runPipeline(pipe, 1, false, raw, false); cmd != nil {
		msg := cmd()
		if msg != nil {
			m.Update(msg)
		}
	}
}

func openTestDirSync(t *testing.T, m *model, p *PaneState, dir string) {
	t.Helper()
	if cmd := m.openPaneLocation(p, ProvLocal, "local", dir, "first"); cmd != nil {
		if msg := cmd(); msg != nil {
			m.Update(msg)
		}
	}
}

func encodeCP932(t *testing.T, s string) []byte {
	t.Helper()
	out, _, err := transform.Bytes(japanese.ShiftJIS.NewEncoder(), []byte(s))
	if err != nil {
		t.Fatalf("encodeCP932: %v", err)
	}
	return out
}

func TestWorkListNWLImportAndOps(t *testing.T) {
	m, proj := testModel(t)
	workDir := filepath.Join(proj, "wl_files")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	alphaPath := filepath.ToSlash(filepath.Join(workDir, "alpha.txt"))
	betaPath := filepath.ToSlash(filepath.Join(workDir, "beta.txt"))
	gammaPath := filepath.ToSlash(filepath.Join(workDir, "gamma.txt"))
	for _, p := range []string{alphaPath, betaPath, gammaPath} {
		if err := os.WriteFile(filepath.FromSlash(p), []byte("data:"+filepath.Base(p)), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// NyanFi .nwl (CP932, alias, separator \t-) の読み取り専用インポート検証
	nwlPath := filepath.Join(proj, "WORKLIST.nwl")
	rawNWL := filepath.FromSlash(alphaPath) + "\t設計メモ(日本語)\r\n\t-\r\n" + filepath.FromSlash(betaPath) + "\r\n"
	nwlBytes := encodeCP932(t, rawNWL)
	if err := os.WriteFile(nwlPath, nwlBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	out, isINI, err := importNyanFiAuto(nwlPath, m.cfg.Root)
	if err != nil || isINI {
		t.Fatalf("importNyanFiAuto(.nwl) = out=%q isINI=%v err=%v", out, isINI, err)
	}
	// 元の .nwl ファイルが書き換えられていないこと
	afterBytes, _ := os.ReadFile(nwlPath)
	if !bytes.Equal(afterBytes, nwlBytes) {
		t.Fatal("source WORKLIST.nwl must not be modified")
	}

	// 取り込んだワークリストを @work として開く
	execListCmd(t, m, "LoadWorkList "+filepath.ToSlash(nwlPath))
	ap := m.activePane()
	if ap.Kind != ProvWork || len(m.workList.Items) != 3 {
		t.Fatalf("loaded worklist kind=%v len=%d", ap.Kind, len(m.workList.Items))
	}
	if m.workList.Items[0].Alias != "設計メモ(日本語)" || !m.workList.Items[1].Separator {
		t.Fatalf("unexpected imported items: %+v", m.workList.Items)
	}

	// @work 内で RenameDlg を実行するとファイル名変更ではなく SetAlias 入力欄になる
	execListCmd(t, m, "CursorTop")
	execListCmd(t, m, "RenameDlg")
	if m.ov.kind != ovInput || m.ov.inpPurpose != inpSetAlias {
		t.Fatalf("RenameDlg in @work should open inpSetAlias, got kind=%v purpose=%v", m.ov.kind, m.ov.inpPurpose)
	}
	m.ov = overlayState{}

	// SetAlias / WorkItemDown / WorkItemUP / InsSeparator
	execListCmd(t, m, "SetAlias 新しい別名")
	if m.workList.Items[0].Alias != "新しい別名" {
		t.Fatalf("SetAlias failed: %+v", m.workList.Items[0])
	}
	// リスト表示行にも別名と区切り線が含まれること (Rows[0] はヘッダ行)
	sepLine := m.itemLine(ap, ap.Rows[2], 60, false, true)
	if !strings.Contains(sepLine, g.Rule) {
		t.Fatalf("expected separator rule in itemLine, got %q", sepLine)
	}
	aliasLine := m.itemLine(ap, ap.Rows[1], 60, true, true)
	if !strings.Contains(aliasLine, "新しい別名") {
		t.Fatalf("expected alias in itemLine, got %q", aliasLine)
	}

	// 順序入れ替え: 先頭項目を 2 段階下へ (0 -> 1 -> 2)
	execListCmd(t, m, "WorkItemDown")
	execListCmd(t, m, "WorkItemDown")
	if m.workList.Items[2].Path != alphaPath {
		t.Fatalf("WorkItemDown expected alpha at index 2, got %+v", m.workList.Items)
	}
	execListCmd(t, m, "WorkItemUP")
	if m.workList.Items[1].Path != alphaPath {
		t.Fatalf("WorkItemUP expected alpha at index 1, got %+v", m.workList.Items)
	}

	// 区切り線を先頭で Delete するとディスクには触れず区切り行だけ削除される
	execListCmd(t, m, "CursorTop") // header 後の先頭項目 = separator (index 0)
	if !ap.currentItem().workSep {
		t.Fatalf("expected separator at top, got %+v", ap.currentItem())
	}
	execListCmd(t, m, "Delete")
	for _, wi := range m.workList.Items {
		if wi.Separator {
			t.Fatalf("separator should be removed on Delete: %+v", m.workList.Items)
		}
	}

	// 左ペインは通常フォルダ、右ペインが @work の状態で C (Copy) するとワークリストへ追加される
	execListCmd(t, m, "WorkList_OP")
	lp := m.activePane()
	openTestDirSync(t, m, lp, workDir)
	if m.oppositePane().Kind != ProvWork {
		t.Fatalf("opposite pane expected ProvWork, got %v", m.oppositePane().Kind)
	}
	for i := range lp.Rows {
		if !lp.Rows[i].header && lp.Rows[i].it.name == "gamma.txt" {
			lp.Sel = i
			break
		}
	}
	execListCmd(t, m, "Copy")
	foundGamma := false
	for _, wi := range m.workList.Items {
		if wi.Path == gammaPath {
			foundGamma = true
		}
	}
	if !foundGamma {
		t.Fatalf("Copy into opposite @work pane should add gamma.txt, got %+v", m.workList.Items)
	}

	// SelWorkItem で左ペイン内のワークリスト該当ファイルが一括選択されること
	lp.clearMarks()
	execListCmd(t, m, "SelWorkItem")
	if len(lp.selectedItems()) < 2 {
		t.Fatalf("SelWorkItem should select alpha/beta/gamma, got %d", len(lp.selectedItems()))
	}

	// SaveAsWorkList で保存し、再読込して JSON 永続化を検証
	execListCmd(t, m, "SaveAsWorkList sprint-check")
	savedJSON := workListFilePath(m.cfg.Root, "sprint-check")
	if !fileExists(savedJSON) {
		t.Fatalf("expected saved worklist json at %s", savedJSON)
	}
	execListCmd(t, m, "NewWorkList")
	if len(m.workList.Items) != 0 {
		t.Fatalf("NewWorkList expected empty list, got %d", len(m.workList.Items))
	}
	execListCmd(t, m, "LoadWorkList sprint-check")
	if len(m.workList.Items) != 3 {
		t.Fatalf("reloaded sprint-check expected 3 items, got %d", len(m.workList.Items))
	}
}

func TestVimMarkRenameAndMemoBookmarks(t *testing.T) {
	m, proj := testModel(t)
	dir := filepath.Join(proj, "bm_test")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, fn := range []string{"01.txt", "02.txt", "03.txt"} {
		if err := os.WriteFile(filepath.Join(dir, fn), []byte("body "+fn), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	openTestDirSync(t, m, m.activePane(), dir)

	// 1. 既定キー表の確認: Alt+W=WorkList, Shift+M=VimMarkSet, Alt+B=Mark
	km := m.appCfg.Keys
	if kb, ok := km.Lookup(ModeFiler, "alt+w", false); !ok || kb.Raw != "WorkList" {
		t.Fatalf("Alt+W key = %+v (%v), want WorkList", kb, ok)
	}
	if kb, ok := km.Lookup(ModeFiler, "shift+m", false); !ok || kb.Raw != "VimMarkSet" {
		t.Fatalf("Shift+M key = %+v (%v), want VimMarkSet", kb, ok)
	}
	if kb, ok := km.Lookup(ModeFiler, "alt+b", false); !ok || kb.Raw != "Mark" {
		t.Fatalf("Alt+B key = %+v (%v), want Mark", kb, ok)
	}
	if kb, ok := km.LookupSecond(ModeFiler, "]", "b"); !ok || kb.Raw != "NextMark" {
		t.Fatalf("]~b key = %+v (%v), want NextMark", kb, ok)
	}
	if kb, ok := km.LookupSecond(ModeFiler, "[", "m"); !ok || kb.Raw != "PrevVimMark" {
		t.Fatalf("[~m key = %+v (%v), want PrevVimMark", kb, ok)
	}

	// 旧名 MarkSet / JumpMark エイリアス互換が生きていること
	execListCmd(t, m, "MarkSet a")
	if _, ok := m.marks['a']; !ok {
		t.Fatal("MarkSet alias should still register vim mark 'a'")
	}

	// 2. NyanFi のメモ付き栞 (Mark / Mark_IM / SelMark / MarkMask / NextMark / MarkList)
	execListCmd(t, m, "CursorDown") // 02.txt
	if m.current().name != "02.txt" {
		t.Fatalf("expected 02.txt, got %s", m.current().name)
	}
	execListCmd(t, m, "Mark_IM")
	if m.ov.kind != ovInput || m.ov.inpPurpose != inpBookmarkMemo {
		t.Fatalf("Mark_IM should open inpBookmarkMemo, got %v / %v", m.ov.kind, m.ov.inpPurpose)
	}
	m.ov.input.SetValue("重要な仕様メモ")
	m.handleOverlayKey(keySpecial(tea.KeyEnter))
	// _ND なしのためカーソルは 03.txt へ進むはず
	if m.current().name != "03.txt" {
		t.Fatalf("after Mark_IM without _ND cursor=%s, want 03.txt", m.current().name)
	}
	if !fileExists(bookmarksFilePath(m.cfg.Root)) {
		t.Fatal("bookmarks.json should be persisted")
	}

	// 01.txt (Rows[0] は .. なので 1つ下) にも直接引数でメモを付ける
	execListCmd(t, m, "CursorTop")
	execListCmd(t, m, "CursorDown") // 01.txt
	execListCmd(t, m, "Mark_ND 一番目の栞")
	if m.current().name != "01.txt" {
		t.Fatalf("_ND should keep cursor on 01.txt, got %s", m.current().name)
	}

	// プレビューヘッダと行描画に栞情報が含まれること
	ap := m.activePane()
	cur := *m.current()
	pHead := strings.Join(m.previewHead(cur, nil, 80), "\n")
	if !strings.Contains(pHead, "一番目の栞") {
		t.Fatalf("previewHead missing bookmark memo: %q", pHead)
	}
	if line := m.itemLine(ap, ap.Rows[ap.Sel], 70, true, true); !strings.Contains(line, "[栞]") {
		t.Fatalf("itemLine missing [栞]: %q", line)
	}

	// SelMark / NextMark / MarkMask
	ap.clearMarks()
	execListCmd(t, m, "SelMark")
	if len(ap.selectedItems()) != 2 {
		t.Fatalf("SelMark expected 2 bookmarked items selected, got %d", len(ap.selectedItems()))
	}
	execListCmd(t, m, "NextMark")
	if m.current().name != "02.txt" {
		t.Fatalf("NextMark expected 02.txt, got %s", m.current().name)
	}
	execListCmd(t, m, "MarkMask")
	if !ap.MarkMaskOnly || len(ap.Rows) != 3 { // .. + 01.txt + 02.txt
		t.Fatalf("MarkMask expected 3 rows (.. + 2 marked), MarkMaskOnly=%v rows=%d", ap.MarkMaskOnly, len(ap.Rows))
	}

	// 別フォルダ移動で MarkMaskOnly が自動解除されること (NyanFi 互換)
	openTestDirSync(t, m, ap, proj)
	if ap.MarkMaskOnly {
		t.Fatal("MarkMaskOnly should reset when changing directory")
	}

	// MarkList オーバーレイが開き、絞込後に Enter で該当ファイルへ戻る
	execListCmd(t, m, "MarkList")
	if m.ov.kind != ovBookmarkList || len(m.ov.items) < 2 {
		t.Fatalf("MarkList expected >=2 entries, got kind=%v n=%d", m.ov.kind, len(m.ov.items))
	}
	m.handleOverlayKey(keyRune('/'))
	m.handleOverlayKey(keyRune('重'))
	m.handleOverlayKey(keyRune('要'))
	m.handleOverlayKey(keySpecial(tea.KeyEnter)) // 絞込終了
	if cmd := m.handleOverlayKey(keySpecial(tea.KeyEnter)); cmd != nil {
		if msg := cmd(); msg != nil {
			m.Update(msg)
		}
	}
	if m.current() == nil || m.current().name != "02.txt" {
		t.Fatalf("MarkList jump expected 02.txt, got %+v", m.current())
	}
}

func TestTagsImportCopyAndPathTracking(t *testing.T) {
	m, proj := testModel(t)
	srcDir := filepath.Join(proj, "tag_src")
	dstDir := filepath.Join(proj, "tag_dst")
	folderDir := filepath.Join(srcDir, "nested")
	for _, d := range []string{srcDir, dstDir, folderDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	f1 := filepath.Join(srcDir, "spec.md")
	f2 := filepath.Join(folderDir, "child.txt")
	f3 := filepath.Join(srcDir, "extra.txt")
	for _, p := range []string{f1, f2, f3} {
		if err := os.WriteFile(p, []byte("content:"+filepath.Base(p)), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// 1. NyanFi TAGDATA.TXT 読み取り専用インポート
	tagTxtPath := filepath.Join(proj, "TAGDATA.TXT")
	rawTagTxt := filepath.FromSlash(f1) + "\tdocs;important\r\n" + filepath.FromSlash(f2) + "\tnestedtag\r\n"
	tagBytes := encodeCP932(t, rawTagTxt)
	if err := os.WriteFile(tagTxtPath, tagBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	out, isINI, err := importNyanFiAuto(tagTxtPath, m.cfg.Root)
	if err != nil || isINI || !strings.Contains(out, "2件") {
		t.Fatalf("importNyanFiAuto(TAGDATA.TXT) = %q isINI=%v err=%v", out, isINI, err)
	}
	afterTagBytes, _ := os.ReadFile(tagTxtPath)
	if !bytes.Equal(afterTagBytes, tagBytes) {
		t.Fatal("source TAGDATA.TXT must not be modified")
	}
	m.initBookmarksAndTags()

	// SetTag / AddTag / DelTag / TagSelect / FindTag
	openTestDirSync(t, m, m.activePane(), srcDir)
	for i := range m.activePane().Rows {
		if m.activePane().Rows[i].it.name == "spec.md" {
			m.activePane().Sel = i
			break
		}
	}
	execListCmd(t, m, "AddTag backend")
	tags := m.itemTagNames("local", filepath.ToSlash(f1))
	if strings.Join(tags, ",") != "backend,docs,important" && strings.Join(tags, ",") != "docs,important,backend" {
		if len(tags) != 3 {
			t.Fatalf("expected 3 tags after AddTag, got %+v", tags)
		}
	}
	execListCmd(t, m, "DelTag docs")
	tags = m.itemTagNames("local", filepath.ToSlash(f1))
	if len(tags) != 2 {
		t.Fatalf("expected 2 tags after DelTag, got %+v", tags)
	}

	execListCmd(t, m, "TagSelect important")
	if len(m.activePane().selectedItems()) != 1 || m.activePane().selectedItems()[0].name != "spec.md" {
		t.Fatalf("TagSelect failed: %+v", m.activePane().selectedItems())
	}

	// FindTag を反対側ペインに開き、そこへ別ファイルを C (Copy) すると検索タグが付与される (Rows[0] はヘッダ行)
	execListCmd(t, m, "FindTag_OP important")
	if m.oppositePane().Kind != ProvTag || len(m.oppositePane().Rows) != 2 || !m.oppositePane().Rows[0].header || m.oppositePane().Rows[1].it.name != "spec.md" {
		t.Fatalf("FindTag_OP expected header + spec.md in @tag pane, kind=%v rows=%+v", m.oppositePane().Kind, m.oppositePane().Rows)
	}
	m.activePane().clearMarks()
	for i := range m.activePane().Rows {
		if m.activePane().Rows[i].it.name == "extra.txt" {
			m.activePane().Sel = i
			break
		}
	}
	execListCmd(t, m, "Copy")
	if len(m.itemTagNames("local", filepath.ToSlash(f3))) != 1 || m.itemTagNames("local", filepath.ToSlash(f3))[0] != "important" {
		t.Fatalf("Copy into @tag:important should tag extra.txt, got %+v", m.itemTagNames("local", filepath.ToSlash(f3)))
	}

	// 2. リネーム・移動・削除へのタグ/栞/ワークリスト追従
	f1Slash := filepath.ToSlash(f1)
	f1Renamed := filepath.ToSlash(filepath.Join(srcDir, "spec_v2.md"))
	m.setBookmarksForItems([]item{{kind: itFile, machine: "local", path: f1Slash, name: "spec.md"}}, "設計書栞")
	m.workList = WorkListDoc{Name: "track", Items: []WorkItem{{Machine: "local", Path: f1Slash}, {Machine: "local", Path: filepath.ToSlash(f2)}}}

	// 単一ファイル名変更
	if cmd := m.applyRenamePairs([][2]string{{f1Slash, f1Renamed}}, "local", false, "rename"); cmd != nil {
		if msg := cmd(); msg != nil {
			m.Update(msg)
		}
	}
	if len(m.itemTagNames("local", f1Renamed)) != 2 || len(m.itemTagNames("local", f1Slash)) != 0 {
		t.Fatalf("tag should follow file rename: new=%v old=%v", m.itemTagNames("local", f1Renamed), m.itemTagNames("local", f1Slash))
	}
	if _, ok := m.lookupBookmark(item{machine: "local", path: f1Renamed}); !ok {
		t.Fatal("bookmark should follow file rename")
	}
	if m.workList.Items[0].Path != f1Renamed {
		t.Fatalf("worklist should follow file rename: got %q", m.workList.Items[0].Path)
	}

	// ディレクトリ名変更に伴う配下パス追従
	nestedOld := filepath.ToSlash(folderDir)
	nestedNew := filepath.ToSlash(filepath.Join(srcDir, "nested_renamed"))
	childAfterDirRen := filepath.ToSlash(filepath.Join(nestedNew, "child.txt"))
	if cmd := m.applyRenamePairs([][2]string{{nestedOld, nestedNew}}, "local", false, "dir-rename"); cmd != nil {
		if msg := cmd(); msg != nil {
			m.Update(msg)
		}
	}
	if len(m.itemTagNames("local", childAfterDirRen)) != 1 {
		t.Fatalf("tag inside renamed directory should follow prefix rewrite: %+v", m.tagDB)
	}
	if m.workList.Items[1].Path != childAfterDirRen {
		t.Fatalf("worklist inside renamed directory should follow prefix rewrite: got %q", m.workList.Items[1].Path)
	}

	// Move 完了通知 (taskFinishedMsg) による追従
	movedDestPath := filepath.ToSlash(filepath.Join(dstDir, "spec_v2.md"))
	if err := os.Rename(filepath.FromSlash(f1Renamed), filepath.FromSlash(movedDestPath)); err != nil {
		t.Fatal(err)
	}
	m.Update(taskFinishedMsg{
		Payload: transferHookResult{
			IsMove:     true,
			Items:      []item{{kind: itFile, machine: "local", path: f1Renamed, name: "spec_v2.md"}},
			DstMachine: "local",
			DstDir:     filepath.ToSlash(dstDir),
		},
	})
	if len(m.itemTagNames("local", movedDestPath)) != 2 || len(m.itemTagNames("local", f1Renamed)) != 0 {
		t.Fatalf("tag should follow move completion: dst=%v src=%v", m.itemTagNames("local", movedDestPath), m.itemTagNames("local", f1Renamed))
	}
	if m.workList.Items[0].Path != movedDestPath {
		t.Fatalf("worklist should follow move completion: got %q", m.workList.Items[0].Path)
	}

	// Delete 完了通知 (taskFinishedMsg) + TrimTagData で整理されること
	_ = os.Remove(filepath.FromSlash(movedDestPath))
	m.Update(taskFinishedMsg{
		Payload: deleteHookResult{
			Items: []item{{kind: itFile, machine: "local", path: movedDestPath, name: "spec_v2.md"}},
		},
	})
	if len(m.itemTagNames("local", movedDestPath)) != 0 {
		t.Fatal("deleted item tag should be cleaned up")
	}
	if _, ok := m.lookupBookmark(item{machine: "local", path: movedDestPath}); ok {
		t.Fatal("deleted item bookmark should be cleaned up")
	}
	if len(m.workList.Items) != 1 {
		t.Fatalf("deleted item should be pruned from worklist, got %+v", m.workList.Items)
	}

	// 存在しないパスのタグを手動で紛れ込ませて TrimTagData が掃除することを確認
	ghost := filepath.ToSlash(filepath.Join(srcDir, "nonexistent.txt"))
	m.tagDB[makeItemRecordKey("local", ghost)] = TagRecord{Machine: "local", Path: ghost, Tags: []string{"ghost"}}
	execListCmd(t, m, "TrimTagData")
	if len(m.itemTagNames("local", ghost)) != 0 {
		t.Fatal("TrimTagData should prune missing path tags")
	}
}

func buildSyntheticShellLnk(t *testing.T, targetPath string) []byte {
	t.Helper()
	var buf bytes.Buffer
	// 1. ShellLinkHeader (76 bytes)
	hdr := make([]byte, 76)
	binary.LittleEndian.PutUint32(hdr[0:4], 0x4C)
	// HasLinkInfo (0x02) | IsUnicode (0x80)
	binary.LittleEndian.PutUint32(hdr[20:24], 0x02|0x80)
	buf.Write(hdr)

	// 2. LinkInfo (headerSize=36 with Unicode offset at byte 28)
	u16 := utf16.Encode([]rune(targetPath))
	u16 = append(u16, 0)
	liHdr := make([]byte, 36)
	totalSize := uint32(36 + len(u16)*2)
	binary.LittleEndian.PutUint32(liHdr[0:4], totalSize)
	binary.LittleEndian.PutUint32(liHdr[4:8], 36)    // LinkInfoHeaderSize
	binary.LittleEndian.PutUint32(liHdr[8:12], 0x01) // VolumeIDAndLocalBasePath
	binary.LittleEndian.PutUint32(liHdr[28:32], 36)  // LocalBasePathOffsetUnicode
	buf.Write(liHdr)
	for _, v := range u16 {
		_ = binary.Write(&buf, binary.LittleEndian, v)
	}
	return buf.Bytes()
}

func TestHistoryDirStackAndShellLnk(t *testing.T) {
	m, proj := testModel(t)
	d1 := filepath.Join(proj, "hist1")
	d2 := filepath.Join(proj, "hist2")
	for _, d := range []string{d1, d2} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	txtFile := filepath.Join(d1, "readme.txt")
	if err := os.WriteFile(txtFile, []byte("hello view history"), 0o644); err != nil {
		t.Fatal(err)
	}

	// TextViewer 閲覧で ViewHistory が記録される
	it := item{kind: itFile, machine: "local", path: filepath.ToSlash(txtFile), name: "readme.txt"}
	m.openTextViewerFor(it)
	m.setMode(ModeFiler)
	m.recordEditHistory(it)

	if len(m.viewHistory) != 1 || m.viewHistory[0].Path != filepath.ToSlash(txtFile) {
		t.Fatalf("viewHistory = %+v", m.viewHistory)
	}
	if len(m.editHistory) != 1 || m.editHistory[0].Path != filepath.ToSlash(txtFile) {
		t.Fatalf("editHistory = %+v", m.editHistory)
	}
	execListCmd(t, m, "ViewHistory")
	if m.ov.kind != ovItemHist || m.ov.listKind != "view" || len(m.ov.items) != 1 {
		t.Fatalf("ViewHistory overlay = %+v", m.ov)
	}
	m.ov = overlayState{}

	// Windows Recent .lnk パーサ単体 + scanWindowsRecentLnk 検証
	recentDir := t.TempDir()
	lnkBytes := buildSyntheticShellLnk(t, filepath.FromSlash(txtFile))
	if got := parseWinShellLnkTarget(lnkBytes); filepath.FromSlash(got) != filepath.FromSlash(txtFile) {
		t.Fatalf("parseWinShellLnkTarget = %q, want %q", got, txtFile)
	}
	if err := os.WriteFile(filepath.Join(recentDir, "readme.txt.lnk"), lnkBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	scanned := scanWindowsRecentLnk(recentDir, 10)
	if len(scanned) != 1 || !sameKey(scanned[0].Path, filepath.ToSlash(txtFile)) {
		t.Fatalf("scanWindowsRecentLnk = %+v", scanned)
	}

	// PushDir / PopDir / DirStack
	openTestDirSync(t, m, m.activePane(), d1)
	execListCmd(t, m, "PushDir")
	openTestDirSync(t, m, m.activePane(), d2)
	if len(m.dirStack) != 1 || !sameKey(m.dirStack[0].Dir, filepath.ToSlash(d1)) {
		t.Fatalf("dirStack after PushDir = %+v", m.dirStack)
	}
	execListCmd(t, m, "DirStack")
	if m.ov.kind != ovDirStack || len(m.ov.items) != 1 {
		t.Fatalf("DirStack overlay = %+v", m.ov)
	}
	m.ov = overlayState{}

	if cmd := m.popDirCmd(false); cmd != nil {
		if msg := cmd(); msg != nil {
			m.Update(msg)
		}
	}
	if !sameKey(m.activePane().Dir, filepath.ToSlash(d1)) || len(m.dirStack) != 0 {
		t.Fatalf("PopDir expected back in d1=%s with empty stack, got dir=%s stack=%d", d1, m.activePane().Dir, len(m.dirStack))
	}
}

func TestTabOpsFixTabAndTabGroups(t *testing.T) {
	m, proj := testModel(t)
	t1Dir := filepath.Join(proj, "tab1")
	t2Dir := filepath.Join(proj, "tab2")
	for _, d := range []string{t1Dir, t2Dir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	openTestDirSync(t, m, &m.tabs[0].Panes[0], t1Dir)
	m.tabs[0].HomeLeft = m.tabs[0].Panes[0].snapshotHistEntry()
	m.tabs[0].HomeRight = m.tabs[0].Panes[1].snapshotHistEntry()

	// AddTab -> Tab 2 で別フォルダを開く
	execListCmd(t, m, "AddTab")
	if len(m.tabs) != 2 || m.tabIdx != 1 {
		t.Fatalf("AddTab tabs=%d idx=%d", len(m.tabs), m.tabIdx)
	}
	openTestDirSync(t, m, &m.tabs[1].Panes[0], t2Dir)

	// FixTabPath_ON (左ペイン固定) -> Tab 1 へ切り替えると Tab 1 左ペインにも t2Dir が引き継がれる
	m.activeTab().Active = 0
	execListCmd(t, m, "FixTabPath_ON")
	if m.pinnedSide != 0 {
		t.Fatalf("FixTabPath_ON expected pinnedSide=0, got %d", m.pinnedSide)
	}
	hdr := strings.Join(m.header(), "\n")
	if !strings.Contains(hdr, "[PIN]") {
		t.Fatalf("expected [PIN] in header, got %q", hdr)
	}
	execListCmd(t, m, "PrevTab")
	if !sameKey(m.tabs[0].Panes[0].Dir, filepath.ToSlash(t2Dir)) {
		t.Fatalf("FixTabPath should preserve pinned pane dir on PrevTab, got %s", m.tabs[0].Panes[0].Dir)
	}
	execListCmd(t, m, "FixTabPath_OFF")
	if m.pinnedSide != -1 {
		t.Fatalf("FixTabPath_OFF expected -1, got %d", m.pinnedSide)
	}

	// TabHome で Tab 1 を初期ディレクトリ (t1Dir) へ戻す
	if cmd := m.tabHomeCmd(false); cmd != nil {
		if msg := cmd(); msg != nil {
			m.Update(msg)
		}
	}
	if !sameKey(m.tabs[0].Panes[0].Dir, filepath.ToSlash(t1Dir)) {
		t.Fatalf("TabHome expected t1Dir=%s, got %s", t1Dir, m.tabs[0].Panes[0].Dir)
	}

	// MoveTab_ED で Tab 0 -> 末尾へ移動
	execListCmd(t, m, "MoveTab_ED")
	if m.tabIdx != 1 || !sameKey(m.tabs[1].Panes[0].Dir, filepath.ToSlash(t1Dir)) {
		t.Fatalf("MoveTab_ED failed: idx=%d dir=%s", m.tabIdx, m.tabs[1].Panes[0].Dir)
	}

	// SaveTabGroup -> SoloTab で 1 タブにしてから LoadTabGroup で 2 タブ復元
	execListCmd(t, m, "SaveTabGroup mytabs")
	execListCmd(t, m, "PopupTab")
	if m.ov.kind != ovTabPopup || len(m.ov.items) != 2 {
		t.Fatalf("PopupTab expected 2 tabs, got kind=%v items=%d", m.ov.kind, len(m.ov.items))
	}
	m.ov = overlayState{}

	execListCmd(t, m, "SoloTab")
	if len(m.tabs) != 1 {
		t.Fatalf("SoloTab expected 1 tab, got %d", len(m.tabs))
	}
	execListCmd(t, m, "LoadTabGroup mytabs")
	if len(m.tabs) != 2 {
		t.Fatalf("LoadTabGroup expected 2 tabs restored, got %d", len(m.tabs))
	}
}
