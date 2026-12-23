package main

import (
	"context"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"fmt"
	"hash/crc32"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

func moveCursorToName(p *PaneState, name string) bool {
	for i, r := range p.Rows {
		if !r.header && r.it.name == name {
			p.Sel = i
			return true
		}
	}
	return false
}

func isNameMarked(p *PaneState, name string) bool {
	for _, r := range p.Rows {
		if !r.header && r.it.name == name {
			return p.Marked[r.it.key()]
		}
	}
	return false
}

func pressKeyStr(m *model, spec string) tea.Cmd {
	if spec == "" {
		return nil
	}
	var km tea.KeyMsg
	k := spec
	if strings.HasPrefix(k, "Alt+") {
		km.Alt = true
		k = strings.TrimPrefix(k, "Alt+")
	}
	switch k {
	case "Up":
		km.Type = tea.KeyUp
	case "Down":
		km.Type = tea.KeyDown
	case "Left":
		km.Type = tea.KeyLeft
	case "Right":
		km.Type = tea.KeyRight
	case "PgDn":
		km.Type = tea.KeyPgDown
	case "PgUp":
		km.Type = tea.KeyPgUp
	case "Home":
		km.Type = tea.KeyHome
	case "End":
		km.Type = tea.KeyEnd
	case "Enter":
		km.Type = tea.KeyEnter
	case "Space":
		km.Type = tea.KeySpace
	case "BkSp":
		km.Type = tea.KeyBackspace
	case "Esc":
		km.Type = tea.KeyEsc
	case "F5":
		km.Type = tea.KeyF5
	case "F6":
		km.Type = tea.KeyF6
	case "F7":
		km.Type = tea.KeyF7
	default:
		if strings.HasPrefix(k, "Shift+") {
			rest := strings.TrimPrefix(k, "Shift+")
			switch rest {
			case "End":
				km.Type = tea.KeyShiftEnd
			case "Home":
				km.Type = tea.KeyShiftHome
			default:
				if r := []rune(rest); len(r) == 1 {
					km.Type = tea.KeyRunes
					km.Runes = []rune(strings.ToUpper(rest))
				}
			}
		} else if r := []rune(k); len(r) == 1 {
			km.Type = tea.KeyRunes
			if r[0] >= 'A' && r[0] <= 'Z' && !km.Alt {
				km.Runes = []rune{r[0]}
			} else {
				km.Runes = []rune(strings.ToLower(k))
			}
		}
	}
	nm, cmd := m.Update(km)
	*m = *(nm.(*model))
	return cmd
}

func TestEmptyTrashConfirmAndDryRun(t *testing.T) {
	m, proj := testModel(t)
	m.cfg.DryRun = true
	openPaneDirSync(m, m.activePane(), ProvLocal, proj, "")

	if kb, ok := m.appCfg.Keys.Lookup(ModeFiler, normKeySpec("Shift+Ctrl+Alt+D"), false); !ok || kb.Raw != "EmptyTrash" {
		t.Fatalf("Shift+Ctrl+Alt+D binding = (%+v, %v), want EmptyTrash", kb, ok)
	}

	// EmptyTrash must ALWAYS show confirmation dialog first
	_ = m.executeCommandString("EmptyTrash", false)
	if m.ov.kind != ovConfirm || m.ov.cnfPurpose != cnfEmptyTrash {
		t.Fatalf("expected cnfEmptyTrash overlay, got kind=%v cnfKind=%v", m.ov.kind, m.ov.cnfPurpose)
	}

	// 'n' cancels cleanly
	nm, _ := m.Update(keyRune('n'))
	m = nm.(*model)
	if m.ov.kind != ovNone {
		t.Fatalf("expected confirm overlay closed after n, got %v", m.ov.kind)
	}

	// Confirm in dry-run should report dry-run without emptying OS trash
	_ = m.executeCommandString("EmptyTrash", false)
	nm, _ = m.Update(keyRune('y'))
	m = nm.(*model)
	if !strings.Contains(m.status, "dry-run") {
		t.Fatalf("expected dry-run message in status, got %q", m.status)
	}

	// Shift+X menu should expose EmptyTrash for local file and '..'
	ap := m.activePane()
	moveCursorToName(ap, "top.txt")
	cur := m.current()
	specs := m.buildFilerContextSpecs(ap, []item{*cur}, cur, true)
	found := false
	for _, sp := range specs {
		if sp.Cmd == "EmptyTrash" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected EmptyTrash in Shift+X local file menu")
	}
}

func TestUndoRenamePersistenceAndPartialFailure(t *testing.T) {
	m, proj := testModel(t)
	openPaneDirSync(m, m.activePane(), ProvLocal, proj, "")

	// Direct rename pair application + persistence
	old1 := filepath.ToSlash(filepath.Join(proj, "top.txt"))
	new1 := filepath.ToSlash(filepath.Join(proj, "TOP_RENAMED.txt"))
	cmd := m.applyRenamePairs([][2]string{{old1, new1}}, "local", true, "リネーム")
	pumpCmds(m, cmd, 50)
	if _, err := os.Stat(filepath.FromSlash(new1)); err != nil {
		t.Fatalf("renamed file missing: %v (status=%q)", err, m.status)
	}
	if rec, err := loadUndoRename(m.cfg.Root); err != nil || len(rec.Pairs) != 1 || rec.Pairs[0][0] != old1 {
		t.Fatalf("undo record invalid: rec=%+v err=%v", rec, err)
	}

	// UndoRename via Shift+U key reverts back to old1
	cmd = pressKeyStr(m, "Shift+U")
	pumpCmds(m, cmd, 50)
	if _, err := os.Stat(filepath.FromSlash(old1)); err != nil {
		t.Fatalf("expected reverted file at %s: %v", old1, err)
	}
	if _, err := os.Stat(filepath.FromSlash(new1)); !os.IsNotExist(err) {
		t.Fatalf("expected renamed path gone after undo, got err=%v", err)
	}
	if _, err := loadUndoRename(m.cfg.Root); err == nil {
		t.Fatalf("expected undo record consumed after successful undo")
	}

	// Dry-run UndoRename keeps record untouched
	cmd = m.applyRenamePairs([][2]string{{old1, new1}}, "local", true, "リネーム")
	pumpCmds(m, cmd, 50)
	m.cfg.DryRun = true
	_ = m.executeCommandString("UndoRename", false)
	if !strings.Contains(m.status, "dry-run") {
		t.Fatalf("expected dry-run undo status, got %q", m.status)
	}
	if _, err := os.Stat(filepath.FromSlash(new1)); err != nil {
		t.Fatalf("dry-run should not rename file on disk")
	}
	m.cfg.DryRun = false

	// Partial failure reporting when one of two renamed paths no longer exists
	f2 := filepath.ToSlash(filepath.Join(proj, "extra.txt"))
	n2 := filepath.ToSlash(filepath.Join(proj, "extra2.txt"))
	m.lastRename = nil
	_ = saveUndoRename(m.cfg.Root, &renameRecord{
		Machine: "local",
		At:      time.Now(),
		Pairs:   [][2]string{{old1, new1}, {f2, n2}},
	})
	_ = m.executeCommandString("UndoRename", false)
	if _, err := os.Stat(filepath.FromSlash(old1)); err != nil {
		t.Fatalf("first pair should have reverted despite second pair missing")
	}
	if !strings.Contains(m.status, "件失敗") {
		t.Fatalf("expected partial failure notice in status, got %q", m.status)
	}
}

func TestRenameLowerUpperAndEditorPlan(t *testing.T) {
	m, proj := testModel(t)
	mixFile := filepath.Join(proj, "MiXeD_Case.TXT")
	_ = os.WriteFile(mixFile, []byte("abc"), 0o644)
	openPaneDirSync(m, m.activePane(), ProvLocal, proj, "")
	if !moveCursorToName(m.activePane(), "MiXeD_Case.TXT") {
		t.Fatalf("cursor failed to locate MiXeD_Case.TXT")
	}

	// NameToLower command
	cmd := m.executeCommandString("NameToLower", false)
	pumpCmds(m, cmd, 50)
	ents, _ := os.ReadDir(proj)
	hasLower := false
	for _, e := range ents {
		if e.Name() == "mixed_case.txt" {
			hasLower = true
		}
	}
	if !hasLower {
		t.Fatalf("NameToLower did not create mixed_case.txt (status=%q)", m.status)
	}

	// NameToUpper via RenameDlg F6 -> Enter
	openPaneDirSync(m, m.activePane(), ProvLocal, proj, "")
	if !moveCursorToName(m.activePane(), "mixed_case.txt") {
		t.Fatalf("failed to locate mixed_case.txt")
	}
	_ = m.executeCommandString("RenameDlg", false)
	if m.ov.kind != ovRename {
		t.Fatalf("expected ovRename, got %v", m.ov.kind)
	}
	pressKeyStr(m, "F6")
	if m.ov.renMode != "upper" {
		t.Fatalf("F6 inside RenameDlg should switch renMode to upper, got %q", m.ov.renMode)
	}
	cmd = pressKeyStr(m, "Enter")
	pumpCmds(m, cmd, 50)
	ents, _ = os.ReadDir(proj)
	hasUpper := false
	for _, e := range ents {
		if e.Name() == "MIXED_CASE.TXT" {
			hasUpper = true
		}
	}
	if !hasUpper {
		t.Fatalf("F6 upper inside RenameDlg did not rename to MIXED_CASE.TXT (status=%q)", m.status)
	}

	// buildEditorRenamePlan validation & success
	items := []item{
		{kind: itFile, name: "a.txt", path: filepath.ToSlash(filepath.Join(proj, "a.txt"))},
		{kind: itFile, name: "b.txt", path: filepath.ToSlash(filepath.Join(proj, "b.txt"))},
	}
	if _, err := buildEditorRenamePlan(items, "only_one_line\n"); err == nil {
		t.Fatalf("expected line-count mismatch error")
	}
	if _, err := buildEditorRenamePlan(items, "\nb.txt\n"); err == nil {
		t.Fatalf("expected empty line error")
	}
	if _, err := buildEditorRenamePlan(items, "sub/a.txt\nb.txt\n"); err == nil {
		t.Fatalf("expected path separator error")
	}
	if _, err := buildEditorRenamePlan(items, "dup.txt\ndup.txt\n"); err == nil {
		t.Fatalf("expected duplicate name error")
	}
	plan, err := buildEditorRenamePlan(items, "alpha.txt\nb.txt\n")
	if err != nil || len(plan) != 1 || filepath.Base(plan[0][1]) != "alpha.txt" {
		t.Fatalf("unexpected valid editor rename plan: %+v err=%v", plan, err)
	}
}

func TestCopyToMoveToAndDestHelpers(t *testing.T) {
	tmp := t.TempDir()
	subAlpha := filepath.Join(tmp, "alpha_one")
	subBeta := filepath.Join(tmp, "alpha_two")
	_ = os.MkdirAll(subAlpha, 0o755)
	_ = os.MkdirAll(subBeta, 0o755)

	comp, cands := completeLocalDirPath(filepath.ToSlash(filepath.Join(tmp, "alp")), filepath.ToSlash(tmp))
	if !strings.HasSuffix(comp, "/alpha_") || len(cands) != 2 {
		t.Fatalf("completeLocalDirPath common prefix got (%q, %v)", comp, cands)
	}
	_ = os.RemoveAll(subBeta)
	comp2, _ := completeLocalDirPath(filepath.ToSlash(filepath.Join(tmp, "alp")), filepath.ToSlash(tmp))
	if !strings.HasSuffix(comp2, "/alpha_one/") {
		t.Fatalf("completeLocalDirPath unique match got %q", comp2)
	}

	zipDst := filepath.ToSlash(filepath.Join(tmp, "a.zip"))
	buildTestZipFile(t, zipDst, []testZipEntry{{name: "inside/f.txt", body: []byte("z")}})
	if _, _, _, err := parseDestPath(zipDst+"/inside", filepath.ToSlash(tmp), nil); err == nil {
		t.Fatalf("expected ZIP destination error")
	}
	mc, dst, isLoc, err := parseDestPath("m1:/work/out", filepath.ToSlash(tmp), []string{"m1"})
	if err != nil || isLoc || mc != "m1" || dst != "/work/out" {
		t.Fatalf("parseDestPath remote = (%q,%q,%v,%v)", mc, dst, isLoc, err)
	}

	m, proj := testModel(t)
	openPaneDirSync(m, m.activePane(), ProvLocal, proj, "")
	if !moveCursorToName(m.activePane(), "top.txt") {
		t.Fatalf("failed to locate top.txt")
	}

	// Shift+C opens CopyTo input overlay with RegDirs/DirHistory candidates
	pressKeyStr(m, "Shift+C")
	if m.ov.kind != ovInput || m.ov.inpPurpose != inpCopyTo {
		t.Fatalf("Shift+C did not open inpCopyTo overlay (kind=%v inp=%v)", m.ov.kind, m.ov.inpPurpose)
	}
	if len(m.ov.items) == 0 {
		t.Fatalf("expected RegDirs/DirHistory choices in CopyTo overlay")
	}
	pressKeyStr(m, "Esc")

	// Missing destination asks confirmation to create dir, confirming copies file
	missingDst := filepath.ToSlash(filepath.Join(tmp, "new_copy_dir"))
	_ = m.executeCommandString("CopyTo "+missingDst, false)
	if m.ov.kind != ovConfirm || m.ov.cnfPurpose != cnfCreateAndCopy {
		t.Fatalf("expected cnfCreateAndCopy for missing dir, got %v / %v (status=%q)", m.ov.kind, m.ov.cnfPurpose, m.status)
	}
	nm, cmd := m.Update(keyRune('y'))
	m = nm.(*model)
	pumpCmds(m, cmd, 50)
	waitTaskQueueDrain(t, m)
	copiedPath := filepath.Join(filepath.FromSlash(missingDst), "top.txt")
	if _, err := os.Stat(copiedPath); err != nil {
		t.Fatalf("copied file missing at %s (status=%q): %v", copiedPath, m.status, err)
	}

	// MoveTo moves file to another existing dir
	moveSrc := filepath.Join(proj, "movable.txt")
	_ = os.WriteFile(moveSrc, []byte("mv"), 0o644)
	openPaneDirSync(m, m.activePane(), ProvLocal, proj, "")
	if !moveCursorToName(m.activePane(), "movable.txt") {
		t.Fatalf("failed to locate movable.txt")
	}
	moveDst := filepath.ToSlash(filepath.Join(tmp, "move_dst"))
	_ = os.MkdirAll(filepath.FromSlash(moveDst), 0o755)
	cmd = m.executeCommandString("MoveTo "+moveDst, false)
	if m.ov.kind == ovConfirm {
		nm, cmd = m.Update(keyRune('y'))
		m = nm.(*model)
	}
	pumpCmds(m, cmd, 50)
	waitTaskQueueDrain(t, m)
	movedPath := filepath.Join(filepath.FromSlash(moveDst), "movable.txt")
	if _, err := os.Stat(movedPath); err != nil {
		t.Fatalf("moved file missing at %s (status=%q): %v", movedPath, m.status, err)
	}
	if _, err := os.Stat(moveSrc); !os.IsNotExist(err) {
		t.Fatalf("source file should be gone after MoveTo (err=%v)", err)
	}
}

func TestNavigationSmalls(t *testing.T) {
	m, proj := testModel(t)
	lp := &m.tabs[0].Panes[0]
	rp := &m.tabs[0].Panes[1]
	subDir := filepath.ToSlash(filepath.Join(proj, "notes", "sub"))
	openPaneDirSync(m, lp, ProvLocal, subDir, "")
	openPaneDirSync(m, rp, ProvLocal, proj, "notes")
	m.activeTab().Active = 0

	// ChangeOppDir
	cmd := m.executeCommandString("ChangeOppDir "+subDir, false)
	pumpCmds(m, cmd, 20)
	if !strings.EqualFold(filepath.ToSlash(rp.Dir), filepath.ToSlash(subDir)) {
		t.Fatalf("ChangeOppDir failed: right.Dir=%s want=%s", rp.Dir, subDir)
	}

	// CsrDirToOpp (on dir item) & CsrDirToOpp_TO (fallback on regular file)
	openPaneDirSync(m, lp, ProvLocal, proj, "notes")
	cmd = m.executeCommandString("CsrDirToOpp", false)
	pumpCmds(m, cmd, 20)
	if !strings.HasSuffix(strings.ToLower(rp.Dir), "/notes") {
		t.Fatalf("CsrDirToOpp dir failed: right.Dir=%s", rp.Dir)
	}
	moveCursorToName(lp, "top.txt")
	cmd = m.executeCommandString("CsrDirToOpp_TO", false)
	pumpCmds(m, cmd, 20)
	if !strings.EqualFold(filepath.ToSlash(rp.Dir), filepath.ToSlash(proj)) {
		t.Fatalf("CsrDirToOpp_TO file fallback failed: right.Dir=%s", rp.Dir)
	}

	// ToParentOnLeft & ToParentOnRight
	openPaneDirSync(m, lp, ProvLocal, subDir, "")
	openPaneDirSync(m, rp, ProvLocal, subDir, "")
	m.activeTab().Active = 0
	cmd = m.executeCommandString("ToParentOnRight", false)
	pumpCmds(m, cmd, 20)
	if !strings.HasSuffix(strings.ToLower(rp.Dir), "/notes") {
		t.Fatalf("ToParentOnRight did not ascend right pane: %s", rp.Dir)
	}
	if !strings.HasSuffix(strings.ToLower(lp.Dir), "/sub") {
		t.Fatalf("ToParentOnRight should keep left dir: %s", lp.Dir)
	}
	cmd = m.executeCommandString("ToParentOnLeft", false)
	pumpCmds(m, cmd, 20)
	if !strings.HasSuffix(strings.ToLower(lp.Dir), "/notes") {
		t.Fatalf("ToParentOnLeft did not ascend left pane: %s", lp.Dir)
	}

	// ToParentOnLeft_DL when already at local root -> opens DriveList
	m.activeTab().Active = 0
	cmd = m.executeCommandString("ToRoot", false)
	pumpCmds(m, cmd, 20)
	rootDir := lp.Dir
	wantRoot := localRootPath(proj)
	if !strings.EqualFold(rootDir, wantRoot) {
		t.Fatalf("ToRoot (\\) = %q, want %q", rootDir, wantRoot)
	}
	_ = m.executeCommandString("ToParentOnLeft_DL", false)
	if m.ov.kind != ovDriveList {
		t.Fatalf("ToParentOnLeft_DL at root expected ovDriveList, got %v", m.ov.kind)
	}
	pressKeyStr(m, "Esc")

	// ToRoot inside ZIP goes to ZIP container root
	zPath := filepath.ToSlash(filepath.Join(proj, "nav.zip"))
	buildTestZipFile(t, zPath, []testZipEntry{
		{name: "dir/deep/file.txt", body: []byte("z")},
	})
	openPaneDirSync(m, lp, ProvZip, zPath+"/dir/deep", "")
	cmd = pressKeyStr(m, `\`)
	pumpCmds(m, cmd, 20)
	if lp.Kind != ProvZip || lp.Dir != zPath {
		t.Fatalf("ToRoot inside ZIP expected zip root %q, got kind=%v dir=%q", zPath, lp.Kind, lp.Dir)
	}

	// NextSameName in Filer & ImageViewer
	_ = os.WriteFile(filepath.Join(proj, "same.png"), makeTinyPNGBytes(), 0o644)
	_ = os.WriteFile(filepath.Join(proj, "same.md"), []byte("# same"), 0o644)
	_ = os.WriteFile(filepath.Join(proj, "same.txt"), []byte("txt"), 0o644)
	openPaneDirSync(m, lp, ProvLocal, proj, "")
	if !moveCursorToName(lp, "same.md") {
		t.Fatalf("failed to locate same.md")
	}
	_ = m.executeCommandString("NextSameName", false)
	if cur := m.current(); cur == nil || !strings.HasPrefix(cur.name, "same.") || cur.name == "same.md" {
		t.Fatalf("NextSameName did not advance to another same.* item: cur=%+v", cur)
	}
	moveCursorToName(lp, "same.png")
	_ = m.executeCommandString("ImageViewer", false)
	if m.mode != ModeImageViewer {
		t.Fatalf("expected ModeImageViewer, got %v", m.mode)
	}
	_ = m.executeCommandString("NextSameName", false)
	m.mode = ModeFiler
}

func TestSelectionAndRangeSelect(t *testing.T) {
	m, proj := testModel(t)
	now := time.Now()
	emptySub := filepath.Join(proj, "empty_sub")
	dirOnlyEmpty := filepath.Join(proj, "dir_only", "inner_empty")
	_ = os.MkdirAll(emptySub, 0o755)
	_ = os.MkdirAll(dirOnlyEmpty, 0o755)
	for _, fn := range []string{"p1.jpg", "p2.jpg", "p1.txt", "p3.log", "p4.txt", "p5.md"} {
		_ = os.WriteFile(filepath.Join(proj, fn), []byte(fn), 0o644)
	}
	oldT := now.AddDate(0, 0, -20)
	_ = os.Chtimes(filepath.Join(proj, "p3.log"), oldT, oldT)

	ap := m.activePane()
	openPaneDirSync(m, ap, ProvLocal, proj, "")
	if !moveCursorToName(ap, "p1.jpg") {
		t.Fatalf("failed to locate p1.jpg")
	}

	// Alt+E -> SelSameExt
	pressKeyStr(m, "Alt+E")
	if !isNameMarked(ap, "p1.jpg") || !isNameMarked(ap, "p2.jpg") || isNameMarked(ap, "p1.txt") {
		t.Fatalf("SelSameExt unexpected marks: %+v", ap.Marked)
	}

	// Alt+N -> SelSameName
	ap.clearMarks()
	pressKeyStr(m, "Alt+N")
	if !isNameMarked(ap, "p1.jpg") || !isNameMarked(ap, "p1.txt") || isNameMarked(ap, "p2.jpg") {
		t.Fatalf("SelSameName unexpected marks: %+v", ap.Marked)
	}

	// SelEmptyDir & SelEmptyDir_NF
	ap.clearMarks()
	_ = m.executeCommandString("SelEmptyDir", false)
	if !isNameMarked(ap, "empty_sub") {
		t.Fatalf("SelEmptyDir should select empty_sub: %+v", ap.Marked)
	}
	if isNameMarked(ap, "dir_only") {
		t.Fatalf("SelEmptyDir without _NF should not select dir_only (contains inner dir): %+v", ap.Marked)
	}
	_ = m.executeCommandString("SelEmptyDir_NF", false)
	if !isNameMarked(ap, "dir_only") {
		t.Fatalf("SelEmptyDir_NF should select dir_only (0 files): %+v", ap.Marked)
	}

	// DateSelect <-7D & DateSelect_TD
	ap.clearMarks()
	_ = m.executeCommandString("DateSelect <-7D", false)
	if !isNameMarked(ap, "p3.log") || isNameMarked(ap, "p1.txt") {
		t.Fatalf("DateSelect <-7D unexpected marks: %+v", ap.Marked)
	}
	ap.clearMarks()
	_ = m.executeCommandString("DateSelect_TD", false)
	if !isNameMarked(ap, "p1.txt") || isNameMarked(ap, "p3.log") {
		t.Fatalf("DateSelect_TD unexpected marks: %+v", ap.Marked)
	}

	// Range select: CursorEndSel, CursorTopSel, PageDownSel with count, SelectUp
	ap.clearMarks()
	ap.Sel = 1
	pressKeyStr(m, "Shift+End")
	if ap.Sel != len(ap.Rows)-1 || !ap.Marked[ap.Rows[1].it.key()] || !ap.Marked[ap.Rows[len(ap.Rows)-1].it.key()] {
		t.Fatalf("Shift+End (CursorEndSel) failed: sel=%d marked=%+v", ap.Sel, ap.Marked)
	}
	ap.clearMarks()
	ap.Sel = 3
	pressKeyStr(m, "Shift+Home")
	if ap.Sel != 0 || !ap.Marked[ap.Rows[3].it.key()] {
		t.Fatalf("Shift+Home (CursorTopSel) failed: sel=%d marked=%+v", ap.Sel, ap.Marked)
	}
	ap.clearMarks()
	ap.Sel = 1
	m.rangeSelect("pgdn", 2, true)
	if !ap.Marked[ap.Rows[1].it.key()] || ap.Sel <= 1 {
		t.Fatalf("2PageDownSel failed: sel=%d marked=%+v", ap.Sel, ap.Marked)
	}
	ap.clearMarks()
	prevSel := ap.Sel
	_ = m.executeCommandString("SelectUp", false)
	if ap.Sel != prevSel-1 || !ap.Marked[ap.Rows[prevSel].it.key()] {
		t.Fatalf("SelectUp failed: prev=%d sel=%d", prevSel, ap.Sel)
	}

	// TextViewer PageDownSel / PageUpSel (keymap + command)
	if kb, ok := m.appCfg.Keys.Lookup(ModeTextViewer, normKeySpec("Shift+PgDn"), false); !ok || kb.Raw != "PageDownSel" {
		t.Fatalf("ModeTextViewer Shift+PgDn = (%+v, %v), want PageDownSel", kb, ok)
	}
	if kb, ok := m.appCfg.Keys.Lookup(ModeFiler, normKeySpec("Shift+PgDn"), false); !ok || kb.Raw != "PageDownSel" {
		t.Fatalf("ModeFiler Shift+PgDn = (%+v, %v), want PageDownSel", kb, ok)
	}
	longTxt := filepath.Join(proj, "lines.txt")
	var lb strings.Builder
	for i := 1; i <= 80; i++ {
		lb.WriteString(fmt.Sprintf("line %02d\n", i))
	}
	_ = os.WriteFile(longTxt, []byte(lb.String()), 0o644)
	openPaneDirSync(m, ap, ProvLocal, proj, "")
	if !moveCursorToName(ap, "lines.txt") {
		t.Fatalf("failed to locate lines.txt")
	}
	_ = m.executeCommandString("TextViewer", false)
	if m.mode != ModeTextViewer {
		t.Fatalf("expected ModeTextViewer, got %v", m.mode)
	}
	_ = m.executeCommandString("PageDownSel", false)
	if m.tv.Scroll == 0 {
		t.Fatalf("TextViewer PageDownSel did not scroll: Scroll=%d", m.tv.Scroll)
	}
	afterDown := m.tv.Scroll
	_ = m.executeCommandString("PageUpSel", false)
	if m.tv.Scroll >= afterDown {
		t.Fatalf("TextViewer PageUpSel did not scroll up: before=%d after=%d", afterDown, m.tv.Scroll)
	}
}

func TestCalcDirSizeGraphAndDriveGraph(t *testing.T) {
	m, proj := testModel(t)
	bigDir := filepath.Join(proj, "big_dir")
	smallDir := filepath.Join(proj, "small_dir")
	_ = os.MkdirAll(bigDir, 0o755)
	_ = os.MkdirAll(smallDir, 0o755)
	_ = os.WriteFile(filepath.Join(bigDir, "b.bin"), make([]byte, 4096), 0o644)
	_ = os.WriteFile(filepath.Join(smallDir, "s.bin"), make([]byte, 512), 0o644)

	ap := m.activePane()
	openPaneDirSync(m, ap, ProvLocal, proj, "")
	cmd := m.executeCommandString("CalcDirSizeAll_SG", false)
	pumpCmds(m, cmd, 50)
	if !ap.ShowSizeGraph || ap.MaxDirSize < 4096 {
		t.Fatalf("CalcDirSizeAll_SG expected ShowSizeGraph=true & MaxDirSize>=4096, got (%v, %d)", ap.ShowSizeGraph, ap.MaxDirSize)
	}
	snap := m.View()
	if !strings.Contains(snap, "[#") {
		t.Fatalf("expected ASCII size graph bar [#...] in view snapshot")
	}
	for i, line := range strings.Split(snap, "\n") {
		if w := cellWidth(line); w != m.w {
			t.Fatalf("line %d width mismatch with size graph: got %d want %d", i, w, m.w)
		}
	}

	// DriveGraph state/drive-log.tsv upsert (1 row per day per drive) & bar output
	day1 := time.Date(2026, 11, 13, 10, 0, 0, 0, time.Local)
	day2 := time.Date(2026, 11, 14, 10, 0, 0, 0, time.Local)
	d1 := []DriveInfo{{Root: "C:/", Label: "SYS", Total: 1000, Free: 600}}
	d2Morning := []DriveInfo{{Root: "C:/", Label: "SYS", Total: 1000, Free: 500}}
	d2Evening := []DriveInfo{{Root: "C:/", Label: "SYS", Total: 1000, Free: 400}}
	if err := recordDriveUsage(m.cfg.Root, d1, day1); err != nil {
		t.Fatalf("recordDriveUsage day1 failed: %v", err)
	}
	if err := recordDriveUsage(m.cfg.Root, d2Morning, day2); err != nil {
		t.Fatalf("recordDriveUsage day2 morning failed: %v", err)
	}
	if err := recordDriveUsage(m.cfg.Root, d2Evening, day2); err != nil {
		t.Fatalf("recordDriveUsage day2 evening failed: %v", err)
	}
	entries := loadDriveLog(m.cfg.Root)
	if len(entries) != 2 || entries[1].Used != 600 {
		t.Fatalf("expected 2 upserted drive log entries (Used=600), got %+v", entries)
	}
	graphItems := buildDriveGraphData(d2Evening, entries, "")
	if len(graphItems) != 1 || !strings.Contains(graphItems[0].Label, "[#") || !strings.Contains(graphItems[0].Sub, "600 B") {
		t.Fatalf("unexpected DriveGraph output: %+v", graphItems)
	}

	// Pressing 'g' inside DriveList opens ovDriveGraph
	_ = m.executeCommandString("DriveList", false)
	if m.ov.kind != ovDriveList {
		t.Fatalf("expected ovDriveList, got %v", m.ov.kind)
	}
	pressKeyStr(m, "g")
	if m.ov.kind != ovDriveGraph {
		t.Fatalf("pressing g inside DriveList expected ovDriveGraph, got %v", m.ov.kind)
	}
}

func TestSearchExtensionsAndMaxResults(t *testing.T) {
	tmp := t.TempDir()
	now := time.Now()
	subDir := filepath.Join(tmp, "match_dir", "nested")
	_ = os.MkdirAll(subDir, 0o755)
	smallNew := filepath.Join(tmp, "small.txt")
	bigNew := filepath.Join(tmp, "match_dir", "big.go")
	bigOld := filepath.Join(subDir, "old_big.go")
	_ = os.WriteFile(smallNew, []byte("s"), 0o644)
	_ = os.WriteFile(bigNew, make([]byte, 4096), 0o644)
	_ = os.WriteFile(bigOld, make([]byte, 4096), 0o644)
	oldTime := now.AddDate(0, 0, -30)
	_ = os.Chtimes(bigOld, oldTime, oldTime)

	opts, err := parseFindQuery("size:>2K date:>-7D type:f *.go", findKindAll, 500, false, now)
	if err != nil {
		t.Fatalf("parseFindQuery failed: %v", err)
	}
	res, err := findItemsLocal(context.Background(), filepath.ToSlash(tmp), opts)
	if err != nil {
		t.Fatalf("findItemsLocal failed: %v", err)
	}
	if len(res) != 1 || filepath.Base(res[0].name) != "big.go" {
		t.Fatalf("expected only big.go matching size+date+type+mask, got %+v", res)
	}

	if _, err := parseFindQuery("size:abc", findKindAll, 10, false, now); err == nil {
		t.Fatalf("expected error on invalid size:abc")
	}
	if _, err := parseFindQuery("date:notadate", findKindAll, 10, false, now); err == nil {
		t.Fatalf("expected error on invalid date:notadate")
	}

	optsTopOnly := opts
	optsTopOnly.NoSubdirs = true
	resTop, err := findItemsLocal(context.Background(), filepath.ToSlash(tmp), optsTopOnly)
	if err != nil || len(resTop) != 0 {
		t.Fatalf("NoSubdirs (_R0) expected 0 *.go at root, got %+v err=%v", resTop, err)
	}

	mOpts := parseMaskFindOptions(`match*\`, 100)
	resDir, err := findItemsLocal(context.Background(), filepath.ToSlash(tmp), mOpts)
	if err != nil || len(resDir) != 1 || resDir[0].kind != itDir || resDir[0].name != "match_dir" {
		t.Fatalf("MaskFind trailing \\ failed: %+v err=%v", resDir, err)
	}

	cfgFile := filepath.Join(tmp, "find_cap.toml")
	_ = os.WriteFile(cfgFile, []byte("[general]\nfind_max_results = 2\n"), 0o644)
	cfg, warns := loadAppConfig(tmp, cfgFile)
	if len(warns) > 0 {
		t.Fatalf("loadAppConfig warnings: %v", warns)
	}
	if cfg.General.FindMaxResults != 2 {
		t.Fatalf("cfg.General.FindMaxResults = %d, want 2", cfg.General.FindMaxResults)
	}
	capOpts, _ := parseFindQuery("", findKindAll, cfg.General.FindMaxResults, false, now)
	resCap, _ := findItemsLocal(context.Background(), filepath.ToSlash(tmp), capOpts)
	if len(resCap) != 2 {
		t.Fatalf("find_max_results cap = %d, want 2", len(resCap))
	}
}

func TestHashCopyInfoAndCopyFileName(t *testing.T) {
	payload := []byte("nyancli-hash-sample")
	sumMD5 := md5.Sum(payload)
	sumSHA1 := sha1.Sum(payload)
	sumSHA256 := sha256.Sum256(payload)
	sumSHA384 := sha512.Sum384(payload)
	sumSHA512 := sha512.Sum512(payload)
	crcVal := crc32.ChecksumIEEE(payload)

	tmp := t.TempDir()
	fpath := filepath.Join(tmp, "sample.bin")
	_ = os.WriteFile(fpath, payload, 0o644)
	it := item{kind: itFile, machine: "local", name: "sample.bin", path: filepath.ToSlash(fpath), size: int64(len(payload)), hasStat: true}

	checks := map[string]string{
		"MD5":    hex.EncodeToString(sumMD5[:]),
		"SHA1":   hex.EncodeToString(sumSHA1[:]),
		"SHA256": hex.EncodeToString(sumSHA256[:]),
		"SHA384": hex.EncodeToString(sumSHA384[:]),
		"SHA512": hex.EncodeToString(sumSHA512[:]),
		"CRC32":  fmt.Sprintf("%08x", crcVal),
	}
	for alg, want := range checks {
		got, err := computeItemHash(alg, it)
		if err != nil || got != want {
			t.Fatalf("computeItemHash(%s) = (%q, %v), want %q", alg, got, err, want)
		}
	}

	zpath := filepath.ToSlash(filepath.Join(tmp, "h.zip"))
	buildTestZipFile(t, zpath, []testZipEntry{{name: "in.bin", body: payload}})
	zIt := item{kind: itFile, machine: "local", name: "in.bin", path: zpath + "/in.bin", zipArchive: zpath, zipEntry: "in.bin"}
	if got, err := computeItemHash("SHA256", zIt); err != nil || got != checks["SHA256"] {
		t.Fatalf("ZIP computeItemHash(SHA256) = (%q, %v), want %q", got, err, checks["SHA256"])
	}

	if _, err := computeItemHash("SHA256", item{kind: itDir, name: "d"}); err == nil {
		t.Fatalf("expected error hashing directory")
	}

	if got := formatFileNameSpec(it, true, ""); got != "sample.bin" {
		t.Fatalf("CopyFileName_FN = %q, want sample.bin", got)
	}
	if got := formatFileNameSpec(it, false, "$B|$E"); got != "sample|.bin" {
		t.Fatalf("CopyFileName spec = %q, want sample|.bin", got)
	}

	info := formatItemInfo(it, nil)
	if !strings.Contains(info, "sample.bin") || !strings.Contains(info, "19 B") {
		t.Fatalf("unexpected formatItemInfo: %q", info)
	}
	reg := buildCommandRegistry()
	copyInfoDef, ok := reg.Lookup("CopyFileInfo")
	if !ok {
		t.Fatalf("CopyFileInfo missing from buildCommandRegistry")
	}
	for _, md := range []Mode{ModeFiler, ModeTextViewer, ModeImageViewer} {
		hasMode := false
		for _, cm := range copyInfoDef.Modes {
			if cm == md {
				hasMode = true
			}
		}
		if !hasMode {
			t.Fatalf("CopyFileInfo should support mode %v", md)
		}
	}
}

func TestUnusedConfigWiringAndKeyListDesc(t *testing.T) {
	m, proj := testModel(t)
	m.appCfg.General.ConfirmCopy = true
	m.appCfg.General.ConfirmMove = true
	m.appCfg.General.ConfirmUnpack = true
	m.appCfg.Layout.IndependentSort = false

	lp := &m.tabs[0].Panes[0]
	rp := &m.tabs[0].Panes[1]
	dstDir := filepath.ToSlash(t.TempDir())
	openPaneDirSync(m, lp, ProvLocal, proj, "top.txt")
	openPaneDirSync(m, rp, ProvLocal, dstDir, "")
	m.activeTab().Active = 0

	// confirm_copy opens cnfCopy instead of running immediately
	_ = m.executeCommandString("Copy", false)
	if m.ov.kind != ovConfirm || m.ov.cnfPurpose != cnfCopy {
		t.Fatalf("confirm_copy=true expected cnfCopy overlay, got %v/%v", m.ov.kind, m.ov.cnfPurpose)
	}
	pressKeyStr(m, "Esc")

	// confirm_move opens cnfMove
	_ = m.executeCommandString("Move", false)
	if m.ov.kind != ovConfirm || m.ov.cnfPurpose != cnfMove {
		t.Fatalf("confirm_move=true expected cnfMove overlay, got %v/%v", m.ov.kind, m.ov.cnfPurpose)
	}
	pressKeyStr(m, "Esc")

	// confirm_unpack opens cnfUnpack
	zp := filepath.ToSlash(filepath.Join(proj, "arc.zip"))
	buildTestZipFile(t, zp, []testZipEntry{{name: "x.txt", body: []byte("x")}})
	openPaneDirSync(m, lp, ProvLocal, proj, "")
	if !moveCursorToName(lp, "arc.zip") {
		t.Fatalf("failed to locate arc.zip")
	}
	_ = m.executeCommandString("UnPackToCurr", false)
	if m.ov.kind != ovConfirm || m.ov.cnfPurpose != cnfUnpack {
		t.Fatalf("confirm_unpack=true expected cnfUnpack overlay, got %v/%v", m.ov.kind, m.ov.cnfPurpose)
	}
	pressKeyStr(m, "Esc")

	// independent_sort = false syncs right pane sort with left pane sort
	m.applyPaneSort(m.activePane(), SortSizeDesc)
	if lp.Sort != SortSizeDesc || rp.Sort != SortSizeDesc {
		t.Fatalf("independent_sort=false did not sync sorts: left=%v right=%v", lp.Sort, rp.Sort)
	}

	// ShowSystemAtr _OFF / _ON toggles pane ShowSystem
	_ = m.executeCommandString("ShowSystemAtr_OFF", false)
	if lp.ShowSystem {
		t.Fatalf("ShowSystemAtr_OFF should disable ShowSystem")
	}
	_ = m.executeCommandString("ShowSystemAtr_ON", false)
	if !lp.ShowSystem {
		t.Fatalf("ShowSystemAtr_ON should enable ShowSystem")
	}

	// defaultFilerTOML parses cleanly and includes find_max_results
	dump := defaultFilerTOML()
	if !strings.Contains(dump, "find_max_results") {
		t.Fatalf("defaultFilerTOML missing find_max_results")
	}
	if _, err := parseTOML(dump); err != nil {
		t.Fatalf("defaultFilerTOML parse failed: %v", err)
	}

	// Every registered command must have non-empty Desc & Category for '?' KeyList
	for _, spec := range buildCommandRegistry().All() {
		if strings.TrimSpace(spec.Desc) == "" || strings.TrimSpace(spec.Category) == "" {
			t.Fatalf("command %s missing Desc or Category", spec.Name)
		}
	}
}
