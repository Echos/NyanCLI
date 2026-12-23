package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

func runTaskEventsWithConflicts(t *testing.T, m *model, resolveConflict func(ConflictPrompt) string) {
	t.Helper()
	timer := time.NewTimer(15 * time.Second)
	defer timer.Stop()
	for {
		select {
		case msg := <-m.tasks.events:
			switch ev := msg.(type) {
			case taskProgressMsg:
				_, _ = m.Update(ev)
			case taskConflictMsg:
				_, _ = m.Update(ev)
				if m.ov.kind != ovConflict || m.ov.conflict == nil {
					t.Fatalf("expected ovConflict overlay, got kind=%v", m.ov.kind)
				}
				key := resolveConflict(ConflictPrompt(ev))
				_, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(key)})
			case taskFinishedMsg:
				_, _ = m.Update(ev)
				return
			}
		case <-timer.C:
			t.Fatal("timed out waiting for background task completion")
		}
	}
}

func openFindPaneFromDisk(t *testing.T, m *model, root string, query string) {
	t.Helper()
	opts, err := parseFindQuery(query, findKindAll, 500, false, time.Now())
	if err != nil {
		t.Fatalf("parseFindQuery(%q): %v", query, err)
	}
	items, err := findItemsLocal(context.Background(), normLocal(root), opts)
	if err != nil {
		t.Fatalf("findItemsLocal(%q): %v", query, err)
	}
	ap := m.activePane()
	_, _ = m.Update(findDoneMsg{paneID: ap.ID, query: query, items: items})
	if m.activePane().Kind != ProvFind {
		t.Fatalf("expected ProvFind, got %v", m.activePane().Kind)
	}
}

func markMatchingItems(p *PaneState, pred func(item) bool) int {
	p.clearMarks()
	cnt := 0
	for _, r := range p.Rows {
		if r.header || r.it.kind == itUp {
			continue
		}
		if pred(r.it) {
			p.Marked[r.it.key()] = true
			cnt++
		}
	}
	return cnt
}

func TestFindFlattenCopyCopyToMoveMoveTo(t *testing.T) {
	m, _ := testModel(t)
	tmp := t.TempDir()

	srcRoot := filepath.Join(tmp, "src")
	dstCopy := filepath.Join(tmp, "dst_copy")
	dstCopyTo := filepath.Join(tmp, "dst_copyto")
	dstMove := filepath.Join(tmp, "dst_move")
	dstMoveTo := filepath.Join(tmp, "dst_moveto")
	for _, d := range []string{
		filepath.Join(srcRoot, "sub1", "nested"),
		filepath.Join(srcRoot, "sub2"),
		filepath.Join(srcRoot, "sub3", "dirA"),
		dstCopy,
		dstCopyTo,
		dstMove,
		dstMoveTo,
	} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	fA := filepath.Join(srcRoot, "sub1", "a.txt")
	fB := filepath.Join(srcRoot, "sub1", "nested", "b.txt")
	fC := filepath.Join(srcRoot, "sub2", "c.txt")
	fInside := filepath.Join(srcRoot, "sub3", "dirA", "inside.txt")
	for p, body := range map[string]string{
		fA:      "alpha",
		fB:      "bravo",
		fC:      "charlie",
		fInside: "dir-inside",
	} {
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	m.tabs[0].Active = 0
	openTestDirSync(t, m, &m.tabs[0].Panes[0], srcRoot)
	openTestDirSync(t, m, &m.tabs[0].Panes[1], dstCopy)

	// F3 (@find) でサブディレクトリを含む一覧を取得
	openFindPaneFromDisk(t, m, srcRoot, "*.txt")
	ap := m.activePane()
	if got := markMatchingItems(ap, func(it item) bool { return it.kind == itFile }); got != 4 {
		t.Fatalf("expected 4 matched txt files, got %d (%+v)", got, ap.Entries)
	}

	// 1. Copy (C) -> a.txt / b.txt / c.txt / inside.txt が dstCopy 直下にフラット配置される
	_ = m.startCopyOrMoveWithOpts(false, false, true)
	if m.statusErr {
		t.Fatalf("unexpected Copy start error: %s", m.status)
	}
	runTaskEventsWithConflicts(t, m, func(ConflictPrompt) string {
		t.Fatalf("unexpected conflict on Copy")
		return "s"
	})
	for name, want := range map[string]string{
		"a.txt":      "alpha",
		"b.txt":      "bravo",
		"c.txt":      "charlie",
		"inside.txt": "dir-inside",
	} {
		got, err := os.ReadFile(filepath.Join(dstCopy, name))
		if err != nil || string(got) != want {
			t.Fatalf("Copy flat %s: got=%q err=%v want=%q", name, string(got), err, want)
		}
	}
	for _, badDir := range []string{"sub1", "sub2", "sub3"} {
		if _, err := os.Stat(filepath.Join(dstCopy, badDir)); !os.IsNotExist(err) {
			t.Fatalf("intermediate dir %s must not be created in %s", badDir, dstCopy)
		}
	}

	// 2. CopyTo (Shift+C) -> dstCopyTo 直下にフラット配置
	if got := markMatchingItems(ap, func(it item) bool {
		b := baseName(it.path)
		return b == "b.txt" || b == "c.txt"
	}); got != 2 {
		t.Fatalf("expected 2 marked items for CopyTo, got %d", got)
	}
	_ = m.executeDestTransfer(false, normLocal(dstCopyTo), nil)
	if m.statusErr {
		t.Fatalf("unexpected CopyTo start error: %s", m.status)
	}
	runTaskEventsWithConflicts(t, m, func(ConflictPrompt) string {
		t.Fatalf("unexpected conflict on CopyTo")
		return "s"
	})
	for name, want := range map[string]string{"b.txt": "bravo", "c.txt": "charlie"} {
		got, err := os.ReadFile(filepath.Join(dstCopyTo, name))
		if err != nil || string(got) != want {
			t.Fatalf("CopyTo flat %s: got=%q err=%v", name, string(got), err)
		}
	}
	if _, err := os.Stat(filepath.Join(dstCopyTo, "sub1")); !os.IsNotExist(err) {
		t.Fatalf("intermediate sub1 must not be created on CopyTo")
	}

	// 3. @find でフォルダ項目 (sub3/dirA) を選んでコピー -> フォルダごと中身ごとコピーされる
	openFindPaneFromDisk(t, m, srcRoot, "")
	ap = m.activePane()
	if got := markMatchingItems(ap, func(it item) bool {
		return it.kind == itDir && baseName(it.path) == "dirA"
	}); got != 1 {
		t.Fatalf("expected dirA in @find, got %d (%+v)", got, ap.Entries)
	}
	dstDirCopy := filepath.Join(tmp, "dst_dir_copy")
	_ = os.MkdirAll(dstDirCopy, 0o755)
	openTestDirSync(t, m, &m.tabs[0].Panes[1], dstDirCopy)
	_ = m.startCopyOrMoveWithOpts(false, false, true)
	if m.statusErr {
		t.Fatalf("unexpected dir Copy start error: %s", m.status)
	}
	runTaskEventsWithConflicts(t, m, func(ConflictPrompt) string {
		t.Fatalf("unexpected conflict on dir copy")
		return "s"
	})
	if got, err := os.ReadFile(filepath.Join(dstDirCopy, "dirA", "inside.txt")); err != nil || string(got) != "dir-inside" {
		t.Fatalf("expected dirA/inside.txt copied recursively, got=%q err=%v", string(got), err)
	}
	if _, err := os.Stat(filepath.Join(dstDirCopy, "sub3")); !os.IsNotExist(err) {
		t.Fatalf("intermediate sub3 should not wrap dirA")
	}

	// 4. Move (M) & MoveTo (Alt+M) -> フラット移動され、@find 一覧から消え、タグ・栞も追従する
	m.applyTagsToItems([]item{{kind: itFile, machine: "local", path: normLocal(fA), name: "a.txt"}}, []string{"work"}, "add")
	m.bookmarks[makeItemRecordKey("local", normLocal(fC))] = BookmarkRecord{
		Machine:   "local",
		Path:      normLocal(fC),
		Name:      "c.txt",
		Memo:      "memo-c",
		UpdatedAt: time.Now(),
	}

	openTestDirSync(t, m, &m.tabs[0].Panes[1], dstMove)
	if got := markMatchingItems(ap, func(it item) bool {
		b := baseName(it.path)
		return it.kind == itFile && (b == "a.txt" || b == "b.txt")
	}); got != 2 {
		t.Fatalf("expected 2 marked files for Move, got %d", got)
	}
	_ = m.startCopyOrMoveWithOpts(true, false, true)
	if m.statusErr {
		t.Fatalf("unexpected Move start error: %s", m.status)
	}
	runTaskEventsWithConflicts(t, m, func(ConflictPrompt) string {
		t.Fatalf("unexpected conflict on Move")
		return "s"
	})
	if _, err := os.Stat(fA); !os.IsNotExist(err) {
		t.Fatalf("source fA should have been moved away")
	}
	if _, err := os.Stat(fB); !os.IsNotExist(err) {
		t.Fatalf("source fB should have been moved away")
	}
	if got, err := os.ReadFile(filepath.Join(dstMove, "a.txt")); err != nil || string(got) != "alpha" {
		t.Fatalf("moved a.txt mismatch: %q %v", string(got), err)
	}
	if got, err := os.ReadFile(filepath.Join(dstMove, "b.txt")); err != nil || string(got) != "bravo" {
		t.Fatalf("moved b.txt mismatch: %q %v", string(got), err)
	}
	for _, entry := range ap.Entries {
		if normLocal(entry.path) == normLocal(fA) || normLocal(entry.path) == normLocal(fB) {
			t.Fatalf("moved file %s must be removed from @find list", entry.path)
		}
	}
	if tags := m.itemTagNames("local", filepath.ToSlash(filepath.Join(dstMove, "a.txt"))); len(tags) != 1 || tags[0] != "work" {
		t.Fatalf("expected tag 'work' to follow moved a.txt, got %v", tags)
	}

	// MoveTo (Alt+M) で c.txt を移動 -> @find から消えて栞も追従
	if got := markMatchingItems(ap, func(it item) bool {
		return it.kind == itFile && baseName(it.path) == "c.txt"
	}); got != 1 {
		t.Fatalf("expected c.txt remaining in @find, got %d", got)
	}
	_ = m.executeDestTransfer(true, normLocal(dstMoveTo), nil)
	if m.statusErr {
		t.Fatalf("unexpected MoveTo start error: %s", m.status)
	}
	runTaskEventsWithConflicts(t, m, func(ConflictPrompt) string {
		t.Fatalf("unexpected conflict on MoveTo")
		return "s"
	})
	if _, err := os.Stat(fC); !os.IsNotExist(err) {
		t.Fatalf("source fC should have been moved away")
	}
	if got, err := os.ReadFile(filepath.Join(dstMoveTo, "c.txt")); err != nil || string(got) != "charlie" {
		t.Fatalf("moved c.txt mismatch: %q %v", string(got), err)
	}
	for _, entry := range ap.Entries {
		if normLocal(entry.path) == normLocal(fC) {
			t.Fatalf("moved file c.txt must be removed from @find list")
		}
	}
	if gotBM, ok := m.lookupBookmark(item{machine: "local", path: filepath.ToSlash(filepath.Join(dstMoveTo, "c.txt"))}); !ok || gotBM.Memo != "memo-c" {
		t.Fatalf("expected bookmark to follow MoveTo, got ok=%v bm=%+v", ok, gotBM)
	}
}

func TestFindConflictHandlingCopyAndMove(t *testing.T) {
	m, _ := testModel(t)
	tmp := t.TempDir()

	srcRoot := filepath.Join(tmp, "src")
	dstSkipCopy := filepath.Join(tmp, "dst_skip_copy")
	dstAutoCopy := filepath.Join(tmp, "dst_auto_copy")
	dstMove := filepath.Join(tmp, "dst_move")
	for _, d := range []string{
		filepath.Join(srcRoot, "sub1"),
		filepath.Join(srcRoot, "sub2"),
		dstSkipCopy,
		dstAutoCopy,
		dstMove,
	} {
		_ = os.MkdirAll(d, 0o755)
	}
	s1 := filepath.Join(srcRoot, "sub1", "dup.txt")
	s2 := filepath.Join(srcRoot, "sub2", "dup.txt")
	_ = os.WriteFile(s1, []byte("from-sub1"), 0o644)
	_ = os.WriteFile(s2, []byte("from-sub2"), 0o644)

	m.tabs[0].Active = 0
	openTestDirSync(t, m, &m.tabs[0].Panes[0], srcRoot)
	openTestDirSync(t, m, &m.tabs[0].Panes[1], dstSkipCopy)
	openFindPaneFromDisk(t, m, srcRoot, "dup.txt")
	ap := m.activePane()
	if got := markMatchingItems(ap, func(it item) bool { return it.kind == itFile }); got != 2 {
		t.Fatalf("expected 2 dup.txt entries, got %d", got)
	}

	// 1. Copy 衝突時にスキップ ("s") -> 黙って上書きせず 1 個目を保持
	conflicts := 0
	m.startCopyOrMoveWithOpts(false, false, true)
	runTaskEventsWithConflicts(t, m, func(cp ConflictPrompt) string {
		conflicts++
		if !strings.HasSuffix(cp.DstPath, "/dup.txt") {
			t.Fatalf("unexpected conflict path: %+v", cp)
		}
		return "s"
	})
	if conflicts != 1 {
		t.Fatalf("expected exactly 1 conflict prompt on duplicate basenames Copy, got %d", conflicts)
	}
	if got, _ := os.ReadFile(filepath.Join(dstSkipCopy, "dup.txt")); string(got) != "from-sub1" {
		t.Fatalf("expected skipped second dup not to overwrite first, got %q", string(got))
	}

	// 2. Copy 衝突時に自動リネーム ("r") -> 両方が別名でフラット保存される
	openTestDirSync(t, m, &m.tabs[0].Panes[1], dstAutoCopy)
	markMatchingItems(ap, func(it item) bool { return it.kind == itFile })
	conflicts = 0
	m.startCopyOrMoveWithOpts(false, false, true)
	runTaskEventsWithConflicts(t, m, func(ConflictPrompt) string {
		conflicts++
		return "r"
	})
	if conflicts != 1 {
		t.Fatalf("expected 1 conflict on AutoRename Copy, got %d", conflicts)
	}
	ents, _ := os.ReadDir(dstAutoCopy)
	if len(ents) != 2 {
		t.Fatalf("expected 2 flat files in dstAutoCopy after auto-rename, got %d", len(ents))
	}
	seenBodies := map[string]bool{}
	for _, e := range ents {
		if e.IsDir() {
			t.Fatalf("no subdir expected in %s, found %s", dstAutoCopy, e.Name())
		}
		b, _ := os.ReadFile(filepath.Join(dstAutoCopy, e.Name()))
		seenBodies[string(b)] = true
	}
	if !seenBodies["from-sub1"] || !seenBodies["from-sub2"] {
		t.Fatalf("expected both contents preserved after auto-rename, got %+v", seenBodies)
	}

	// 3. Move 衝突時にスキップ ("s") -> 移動した sub1 だけ @find から消え、スキップした sub2 は残る
	m.applyTagsToItems([]item{{kind: itFile, machine: "local", path: normLocal(s2), name: "dup.txt"}}, []string{"keep"}, "add")
	openTestDirSync(t, m, &m.tabs[0].Panes[1], dstMove)
	markMatchingItems(ap, func(it item) bool { return it.kind == itFile })
	conflicts = 0
	m.startCopyOrMoveWithOpts(true, false, true)
	runTaskEventsWithConflicts(t, m, func(ConflictPrompt) string {
		conflicts++
		return "s"
	})
	if conflicts != 1 {
		t.Fatalf("expected 1 conflict on Move skip, got %d", conflicts)
	}
	if _, err := os.Stat(s1); !os.IsNotExist(err) {
		t.Fatalf("expected s1 to be moved away")
	}
	if _, err := os.Stat(s2); err != nil {
		t.Fatalf("expected skipped s2 to still exist: %v", err)
	}
	if len(ap.Entries) != 1 || normLocal(ap.Entries[0].path) != normLocal(s2) {
		t.Fatalf("expected only skipped s2 left in @find, got %+v", ap.Entries)
	}

	// 4. 残った sub2/dup.txt を同宛先へ Move して上書き ("o") -> 衝突確認が 1 回だけで上書きされ @find から消える
	markMatchingItems(ap, func(it item) bool { return it.kind == itFile })
	conflicts = 0
	m.startCopyOrMoveWithOpts(true, false, true)
	runTaskEventsWithConflicts(t, m, func(ConflictPrompt) string {
		conflicts++
		return "o"
	})
	if conflicts != 1 {
		t.Fatalf("expected single overwrite conflict prompt on Move, got %d", conflicts)
	}
	if got, _ := os.ReadFile(filepath.Join(dstMove, "dup.txt")); string(got) != "from-sub2" {
		t.Fatalf("expected overwritten dup.txt content 'from-sub2', got %q", string(got))
	}
	if _, err := os.Stat(s2); !os.IsNotExist(err) {
		t.Fatalf("expected overwritten s2 to be removed from source")
	}
	if len(ap.Entries) != 0 {
		t.Fatalf("expected empty @find after moving remaining item, got %+v", ap.Entries)
	}
	if tags := m.itemTagNames("local", filepath.ToSlash(filepath.Join(dstMove, "dup.txt"))); len(tags) != 1 || tags[0] != "keep" {
		t.Fatalf("expected tag 'keep' to follow overwritten move, got %v", tags)
	}
}

func TestOtherVirtualListsAndNormalDirUnchanged(t *testing.T) {
	m, _ := testModel(t)
	tmp := t.TempDir()

	srcRoot := filepath.Join(tmp, "src")
	dstGrep := filepath.Join(tmp, "dst_grep")
	dstDupl := filepath.Join(tmp, "dst_dupl")
	dstTag := filepath.Join(tmp, "dst_tag")
	dstNorm := filepath.Join(tmp, "dst_norm")
	for _, d := range []string{
		filepath.Join(srcRoot, "deep", "sub"),
		filepath.Join(srcRoot, "outer", "inner"),
		dstGrep, dstDupl, dstTag, dstNorm,
	} {
		_ = os.MkdirAll(d, 0o755)
	}
	grepF := filepath.Join(srcRoot, "deep", "sub", "hit.txt")
	duplF := filepath.Join(srcRoot, "deep", "dup_src.txt")
	tagF := filepath.Join(srcRoot, "deep", "tagged.txt")
	normF := filepath.Join(srcRoot, "outer", "inner", "keep_tree.txt")
	_ = os.WriteFile(grepF, []byte("line1\nline2\n"), 0o644)
	_ = os.WriteFile(duplF, []byte("samebody"), 0o644)
	_ = os.WriteFile(tagF, []byte("tagbody"), 0o644)
	_ = os.WriteFile(normF, []byte("treebody"), 0o644)

	// 1. @grep で同じファイルの複数行が選択されても 1 回だけフラット移動され @grep から除去される
	ap := &m.tabs[0].Panes[0]
	m.tabs[0].Active = 0
	ap.Kind = ProvGrep
	ap.Dir = "@grep:line"
	ap.Entries = []item{
		{kind: itFile, machine: "local", path: normLocal(grepF), name: "hit.txt", label: "deep/sub/hit.txt", grepLine: 1, grepText: "line1"},
		{kind: itFile, machine: "local", path: normLocal(grepF), name: "hit.txt", label: "deep/sub/hit.txt", grepLine: 2, grepText: "line2"},
	}
	m.rebuildPaneRows(ap, m.listHeight())
	markMatchingItems(ap, func(item) bool { return true })
	openTestDirSync(t, m, &m.tabs[0].Panes[1], dstGrep)
	m.startCopyOrMoveWithOpts(true, false, true)
	runTaskEventsWithConflicts(t, m, func(ConflictPrompt) string {
		t.Fatalf("unexpected conflict for duplicate grep rows of same file")
		return "s"
	})
	if got, err := os.ReadFile(filepath.Join(dstGrep, "hit.txt")); err != nil || string(got) != "line1\nline2\n" {
		t.Fatalf("expected flat hit.txt in dstGrep, got=%q err=%v", string(got), err)
	}
	if _, err := os.Stat(filepath.Join(dstGrep, "deep")); !os.IsNotExist(err) {
		t.Fatalf("intermediate deep dir must not be created from @grep")
	}
	if len(ap.Entries) != 0 {
		t.Fatalf("expected moved file entries removed from @grep, got %+v", ap.Entries)
	}

	// 2. @dupl からフラット移動し @dupl から除去される
	ap.Kind = ProvDupl
	ap.Dir = "@dupl"
	ap.Entries = []item{
		{kind: itFile, machine: "local", path: normLocal(duplF), name: "dup_src.txt", label: "deep/dup_src.txt", duplGroup: 1},
	}
	m.rebuildPaneRows(ap, m.listHeight())
	markMatchingItems(ap, func(item) bool { return true })
	openTestDirSync(t, m, &m.tabs[0].Panes[1], dstDupl)
	m.startCopyOrMoveWithOpts(true, false, true)
	runTaskEventsWithConflicts(t, m, func(ConflictPrompt) string { return "s" })
	if got, err := os.ReadFile(filepath.Join(dstDupl, "dup_src.txt")); err != nil || string(got) != "samebody" {
		t.Fatalf("expected flat dup_src.txt in dstDupl, got=%q err=%v", string(got), err)
	}
	if len(ap.Entries) != 0 {
		t.Fatalf("expected moved entry removed from @dupl, got %+v", ap.Entries)
	}

	// 3. @tag: からフラット移動し @tag: のパスが追従更新される
	m.applyTagsToItems([]item{{kind: itFile, machine: "local", path: normLocal(tagF), name: "tagged.txt"}}, []string{"alpha"}, "add")
	m.openTagFindPane("alpha", false)
	ap = m.activePane()
	markMatchingItems(ap, func(item) bool { return true })
	openTestDirSync(t, m, &m.tabs[0].Panes[1], dstTag)
	m.startCopyOrMoveWithOpts(true, false, true)
	runTaskEventsWithConflicts(t, m, func(ConflictPrompt) string { return "s" })
	if got, err := os.ReadFile(filepath.Join(dstTag, "tagged.txt")); err != nil || string(got) != "tagbody" {
		t.Fatalf("expected flat tagged.txt in dstTag, got=%q err=%v", string(got), err)
	}
	if len(ap.Entries) != 1 || normLocal(ap.Entries[0].path) != normLocal(filepath.Join(dstTag, "tagged.txt")) {
		t.Fatalf("expected @tag pane entry updated to moved destination, got %+v", ap.Entries)
	}

	// 4. 通常ディレクトリ (ProvLocal) からのフォルダコピーはディレクトリ構成を保つ
	m.tabs[0].Active = 0
	openTestDirSync(t, m, &m.tabs[0].Panes[0], srcRoot)
	openTestDirSync(t, m, &m.tabs[0].Panes[1], dstNorm)
	lp := &m.tabs[0].Panes[0]
	if got := markMatchingItems(lp, func(it item) bool { return it.kind == itDir && it.name == "outer" }); got != 1 {
		t.Fatalf("expected outer dir in ProvLocal, got %d", got)
	}
	m.startCopyOrMoveWithOpts(false, false, true)
	runTaskEventsWithConflicts(t, m, func(ConflictPrompt) string { return "s" })
	if got, err := os.ReadFile(filepath.Join(dstNorm, "outer", "inner", "keep_tree.txt")); err != nil || string(got) != "treebody" {
		t.Fatalf("normal directory recursive copy must preserve tree, got=%q err=%v", string(got), err)
	}
}
