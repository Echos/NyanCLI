package main

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func runArchiveTaskCmd(t *testing.T, m *model, trigger func() bool) taskFinishedMsg {
	t.Helper()
	if !trigger() {
		t.Fatalf("expected task to start cleanly, status=%q err=%v", m.status, m.statusErr)
	}
	timer := time.NewTimer(15 * time.Second)
	defer timer.Stop()
	for {
		select {
		case msg := <-m.tasks.events:
			switch ev := msg.(type) {
			case taskProgressMsg:
				_, _ = m.Update(ev)
			case taskFinishedMsg:
				_, _ = m.Update(ev)
				return ev
			}
		case <-timer.C:
			t.Fatal("timed out waiting for background archive task")
			return taskFinishedMsg{}
		}
	}
}

func makeSampleTreeForPack(t *testing.T, root string) ([]item, string) {
	t.Helper()
	srcDir := filepath.Join(root, "pkg")
	subDir := filepath.Join(srcDir, "sub")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "hello.txt"), []byte("hello archive\nline two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subDir, "img.png"), makeTinyPNGBytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(srcDir)
	if err != nil {
		t.Fatal(err)
	}
	return []item{{
		kind:    itDir,
		machine: "local",
		path:    normLocal(srcDir),
		name:    "pkg",
		mtime:   fi.ModTime(),
		hasStat: true,
	}}, normLocal(srcDir)
}

func TestArchiveConfigKeysAndOptionSchema(t *testing.T) {
	m, _ := testModel(t)

	// 既定のキー
	if kb, ok := m.appCfg.Keys.Lookup(ModeFiler, "shift+p", false); !ok || kb.Raw != "PackToCurr" {
		t.Fatalf("shift+p binding = %+v (ok=%v), want PackToCurr", kb, ok)
	}
	if kb, ok := m.appCfg.Keys.Lookup(ModeFiler, "alt+u", false); !ok || kb.Raw != "UnPack" {
		t.Fatalf("alt+u binding = %+v (ok=%v), want UnPack", kb, ok)
	}
	if kb, ok := m.appCfg.Keys.Lookup(ModeFiler, "p", false); !ok || kb.Raw != "Pack" {
		t.Fatalf("p binding = %+v (ok=%v), want Pack", kb, ok)
	}
	if kb, ok := m.appCfg.Keys.Lookup(ModeFiler, "u", false); !ok || kb.Raw != "UnPackToCurr_CD2" {
		t.Fatalf("u binding = %+v (ok=%v), want UnPackToCurr_CD2", kb, ok)
	}

	// Archive commands registered with Category & Desc
	for _, name := range []string{"Pack", "PackToCurr", "UnPack", "UnPackToCurr", "TestArchive", "ListArchive", "UpdateFromArc"} {
		d, ok := m.reg.Lookup(name)
		if !ok {
			t.Fatalf("command %s not registered", name)
		}
		if d.Category != "アーカイブ" {
			t.Fatalf("%s category = %q, want アーカイブ", name, d.Category)
		}
		if strings.TrimSpace(d.Desc) == "" {
			t.Fatalf("%s missing Desc", name)
		}
	}

	// Option schema & TOML config
	if m.appCfg.General.PackFormat != "zip" {
		t.Fatalf("default General.PackFormat = %q, want zip", m.appCfg.General.PackFormat)
	}
	dump := defaultFilerTOML()
	if !strings.Contains(dump, "pack_format") || !strings.Contains(dump, "sevenzip_exe") {
		t.Fatalf("defaultFilerTOML missing pack_format / sevenzip_exe:\n%s", dump)
	}

	tmpTOML := filepath.Join(t.TempDir(), "custom.toml")
	if err := os.WriteFile(tmpTOML, []byte("[general]\npack_format = \"tar.zst\"\n[external]\nsevenzip_exe = \"C:/tools/7z.exe\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	loaded, _ := loadAppConfigWithSkipLocal("", tmpTOML, true)
	if loaded.General.PackFormat != "tar.zst" {
		t.Fatalf("loaded pack_format = %q, want tar.zst", loaded.General.PackFormat)
	}
	if loaded.External.SevenZipExe != "C:/tools/7z.exe" {
		t.Fatalf("loaded sevenzip_exe = %q", loaded.External.SevenZipExe)
	}
}

func TestPackDialogAndMissing7zDisabledBehavior(t *testing.T) {
	m, proj := testModel(t)
	_, srcDir := makeSampleTreeForPack(t, proj)
	oppDir := filepath.Join(proj, "opp")
	if err := os.MkdirAll(oppDir, 0o755); err != nil {
		t.Fatal(err)
	}

	lp := &m.tabs[0].Panes[0]
	rp := &m.tabs[0].Panes[1]
	openPaneDirSync(m, lp, ProvLocal, filepath.Dir(srcDir), "local:"+srcDir)
	openPaneDirSync(m, rp, ProvLocal, oppDir, "first")

	// Simulate an environment WITHOUT 7-Zip
	prevHook := archiveToolHookForTest
	archiveToolHookForTest = func(*AppConfig) *archiveToolSet {
		return &archiveToolSet{} // no 7z, no tar
	}
	defer func() { archiveToolHookForTest = prevHook }()

	opts := buildPackFormatOptions(m.appCfg)
	availByID := map[string]packFormatOption{}
	for _, o := range opts {
		availByID[o.ID] = o
	}
	if !availByID["zip"].Available || !availByID["tar"].Available || !availByID["tar.gz"].Available {
		t.Fatalf("stdlib formats must remain available without 7-Zip: %+v", opts)
	}
	if availByID["7z"].Available || availByID["7z"].Reason == "" {
		t.Fatalf("7z should be unavailable with reason when 7z missing: %+v", availByID["7z"])
	}
	if availByID["tar.zst"].Available || availByID["tar.zst"].Reason == "" {
		t.Fatalf("tar.zst should be unavailable with reason when 7z missing: %+v", availByID["tar.zst"])
	}

	// Open Pack dialog -> Down cycles to 7z -> Enter is blocked with reason
	_ = m.executeCommandString("Pack", false)
	if m.ov.kind != ovPack || m.ov.packToCurr {
		t.Fatalf("expected ovPack (!toCurr), got kind=%v toCurr=%v", m.ov.kind, m.ov.packToCurr)
	}
	if m.ov.input.Value() != "pkg.zip" {
		t.Fatalf("initial pack input = %q, want pkg.zip", m.ov.input.Value())
	}

	pressKeyStr(m, "Down")
	if m.ov.packFormats[m.ov.packFmtIdx].ID != "7z" {
		t.Fatalf("after Down expected 7z, got %s", m.ov.packFormats[m.ov.packFmtIdx].ID)
	}
	if m.ov.input.Value() != "pkg.7z" {
		t.Fatalf("after switching to 7z input = %q, want pkg.7z", m.ov.input.Value())
	}
	pressKeyStr(m, "Enter")
	if m.ov.kind != ovPack || m.ov.packErr == "" || !m.statusErr {
		t.Fatalf("selecting unavailable 7z must keep ovPack open with error: kind=%v err=%q status=%q", m.ov.kind, m.ov.packErr, m.status)
	}

	// Direct command Pack_out.7z also refuses cleanly without 7-Zip
	pressKeyStr(m, "Esc")
	if cmd := m.executeCommandString("Pack_out.7z", false); cmd != nil || !m.statusErr || m.status == "" {
		t.Fatalf("Pack_out.7z without 7-Zip should fail cleanly: status=%q", m.status)
	}

	// Switch to tar.gz (Alt+5) via PackToCurr (Shift+P) -> runs without 7-Zip and remembers format
	_ = m.executeCommandString("PackToCurr", false)
	if m.ov.kind != ovPack || !m.ov.packToCurr {
		t.Fatalf("expected ovPack (toCurr), got kind=%v toCurr=%v", m.ov.kind, m.ov.packToCurr)
	}
	pressKeyStr(m, "Alt+5")
	if m.ov.packFormats[m.ov.packFmtIdx].ID != "tar.gz" || m.ov.input.Value() != "pkg.tar.gz" {
		t.Fatalf("Alt+5 expected tar.gz / pkg.tar.gz, got %s / %q", m.ov.packFormats[m.ov.packFmtIdx].ID, m.ov.input.Value())
	}
	fm := runArchiveTaskCmd(t, m, func() bool {
		pressKeyStr(m, "Enter")
		return m.ov.kind == ovNone && !m.statusErr
	})
	if fm.Err != "" {
		t.Fatalf("tar.gz pack failed without 7z: %s", fm.Err)
	}
	arcPath := filepath.Join(filepath.Dir(srcDir), "pkg.tar.gz")
	if st, err := os.Stat(arcPath); err != nil || st.Size() == 0 {
		t.Fatalf("expected created pkg.tar.gz: %v", err)
	}
	if m.lastPackFormat != "tar.gz" {
		t.Fatalf("lastPackFormat = %q, want tar.gz", m.lastPackFormat)
	}
	// Opening Pack again defaults to remembered tar.gz
	_ = m.executeCommandString("Pack", false)
	if m.ov.packFormats[m.ov.packFmtIdx].ID != "tar.gz" {
		t.Fatalf("reopened Pack should remember tar.gz, got %s", m.ov.packFormats[m.ov.packFmtIdx].ID)
	}
	pressKeyStr(m, "Esc")
}

func TestPackUnpackAllFormatsAndBrowseExtract(t *testing.T) {
	m, proj := testModel(t)
	items, srcDir := makeSampleTreeForPack(t, proj)
	tools := resolveArchiveTools(m.appCfg)

	formats := []string{"zip", "tar", "tar.gz"}
	if tools.Has7z {
		formats = append(formats, "7z")
		if tools.TarHasZstd || tools.SevenZipCanCreateZst {
			formats = append(formats, "tar.zst")
		}
	}

	arcDir := filepath.Join(proj, "arcs")
	if err := os.MkdirAll(arcDir, 0o755); err != nil {
		t.Fatal(err)
	}

	for _, fmtID := range formats {
		ext := packFormatExt(fmtID)
		arcPath := normLocal(filepath.Join(arcDir, "bundle"+ext))
		if err := packArchive(context.Background(), m.appCfg, items, fmtID, arcPath, nil); err != nil {
			t.Fatalf("packArchive(%s): %v", fmtID, err)
		}

		// Browse inside archive via ProvZip
		ap := m.activePane()
		openPaneDirSync(m, ap, ProvLocal, arcDir, "local:"+arcPath)
		if cmd := m.openStandard(*m.current()); cmd != nil {
			m.Update(cmd())
		}
		if ap.Kind != ProvZip || ap.DisplayURI() != arcPath {
			t.Fatalf("[%s] openStandard did not enter archive: Kind=%v Dir=%q", fmtID, ap.Kind, ap.DisplayURI())
		}
		if got := paneKindBadge(ap); got != strings.ToUpper(fmtID) {
			t.Fatalf("[%s] paneKindBadge = %q, want %s", fmtID, got, strings.ToUpper(fmtID))
		}

		// Navigate into pkg -> read hello.txt preview & TextViewer
		if !moveCursorToName(ap, "pkg") {
			t.Fatalf("[%s] missing pkg entry", fmtID)
		}
		if cmd := m.openStandard(*m.current()); cmd != nil {
			m.Update(cmd())
		}
		if !moveCursorToName(ap, "hello.txt") {
			t.Fatalf("[%s] missing hello.txt inside pkg", fmtID)
		}
		pv := loadPreview(m.cfg, *m.current())
		if pv.kind != "text" || len(pv.lines) == 0 || !strings.Contains(pv.lines[0].text, "hello archive") {
			t.Fatalf("[%s] preview = (%s) %+v", fmtID, pv.kind, pv.lines)
		}
		tv := loadTextViewer(m.cfg, *m.current(), 0, false)
		if tv.Err != "" || !strings.Contains(strings.Join(tv.Lines, "\n"), "line two") {
			t.Fatalf("[%s] TextViewer err=%q lines=%v", fmtID, tv.Err, tv.Lines)
		}

		// Image preview + ImageViewer thumbnail inside pkg/sub
		if !moveCursorToName(ap, "sub") {
			t.Fatalf("[%s] missing sub dir", fmtID)
		}
		if cmd := m.openStandard(*m.current()); cmd != nil {
			m.Update(cmd())
		}
		if !moveCursorToName(ap, "img.png") {
			t.Fatalf("[%s] missing img.png inside sub", fmtID)
		}
		imgCfg := m.cfg
		imgCfg.Images = true
		imgPv := loadPreview(imgCfg, *m.current())
		if imgPv.img == nil || imgPv.img.w != 8 || imgPv.img.h != 6 {
			t.Fatalf("[%s] image preview failed: note=%q img=%v", fmtID, imgPv.note, imgPv.img)
		}

		// Context menu inside archive suppresses Delete & RenameDlg, enables Copy
		_ = m.executeCommandString("ContextMenu", false)
		if m.ov.kind != ovContextMenu {
			t.Fatalf("[%s] ContextMenu failed to open inside archive: kind=%v", fmtID, m.ov.kind)
		}
		menuItems := append([]choiceItem(nil), m.ov.items...)
		pressKeyStr(m, "Esc")
		menuSet := map[string]bool{}
		for _, ci := range menuItems {
			if c, ok := ci.Payload.(string); ok {
				menuSet[c] = true
			}
		}
		if menuSet["Delete"] || menuSet["RenameDlg"] || !menuSet["Copy"] {
			t.Fatalf("[%s] in-archive context menu mismatch: %+v", fmtID, menuSet)
		}

		// Read-only guard inside archive
		if cmd := m.requestDelete(false); cmd != nil || !m.statusErr || !strings.Contains(m.status, "読み取り専用") {
			t.Fatalf("[%s] Delete inside archive must fail read-only: %q", fmtID, m.status)
		}

		// Copy out file & folder to opposite dir via copyFromArchive / executeCopyOrMove
		copyOut := filepath.Join(proj, "copy_out_"+strings.ReplaceAll(fmtID, ".", "_"))
		if err := os.MkdirAll(copyOut, 0o755); err != nil {
			t.Fatal(err)
		}
		if cmd := m.goParent(ap); cmd != nil {
			m.Update(cmd())
		}
		if !moveCursorToName(ap, "sub") {
			t.Fatalf("[%s] lost sub dir", fmtID)
		}
		done, err := executeCopyOrMove(context.Background(), m.cfg, m.appCfg, []item{*m.current()}, "local", normLocal(copyOut), false, nil, nil)
		if err != nil || done != 1 {
			t.Fatalf("[%s] copy dir out failed: done=%d err=%v", fmtID, done, err)
		}
		if got, err := os.ReadFile(filepath.Join(copyOut, "sub", "img.png")); err != nil || len(got) == 0 {
			t.Fatalf("[%s] extracted copy missing sub/img.png: %v", fmtID, err)
		}

		// Unpack _CD (always creates stem folder without .tar left in .tar.zst)
		unpackDir := normLocal(filepath.Join(proj, "unpack_cd_"+strings.ReplaceAll(fmtID, ".", "_")))
		if err := os.MkdirAll(filepath.FromSlash(unpackDir), 0o755); err != nil {
			t.Fatal(err)
		}
		outCD, err := unpackArchiveCD2(context.Background(), m.appCfg, arcPath, unpackDir, "cd", true, nil, nil)
		if err != nil {
			t.Fatalf("[%s] unpack CD: %v", fmtID, err)
		}
		if filepath.Base(outCD) != "bundle" {
			t.Fatalf("[%s] CD base = %q, want bundle", fmtID, filepath.Base(outCD))
		}
		if got, err := os.ReadFile(filepath.Join(outCD, "pkg", "hello.txt")); err != nil || !strings.Contains(string(got), "hello archive") {
			t.Fatalf("[%s] unpacked hello.txt mismatch: %v %q", fmtID, err, string(got))
		}

		// TestArchive & ListArchive
		if err := testSingleArchiveFile(context.Background(), m.appCfg, arcPath); err != nil {
			t.Fatalf("[%s] testSingleArchiveFile: %v", fmtID, err)
		}
		openPaneDirSync(m, ap, ProvLocal, arcDir, "local:"+arcPath)
		rep, err := buildArchiveListReport(m.appCfg, []item{*m.current()})
		if err != nil || !strings.Contains(rep.Report, "hello.txt") || !strings.Contains(rep.Report, "img.png") {
			t.Fatalf("[%s] buildArchiveListReport missing entries: err=%v report=%q", fmtID, err, rep.Report)
		}
	}

	// Ensure real source path still untouched
	if _, err := os.Stat(filepath.FromSlash(srcDir)); err != nil {
		t.Fatal(err)
	}
}

func TestUnpackCD2ModesConfirmAndSecurity(t *testing.T) {
	m, proj := testModel(t)

	// Build a tar.gz with 2 top-level files + Zip Slip + symlink entry
	tarGz := filepath.Join(proj, "multi_unsafe.tar.gz")
	func() {
		f, err := os.Create(tarGz)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		gw := gzip.NewWriter(f)
		defer gw.Close()
		tw := tar.NewWriter(gw)
		defer tw.Close()
		writeTar := func(name string, typ byte, body []byte, linkname string) {
			hdr := &tar.Header{
				Name:     name,
				Mode:     0o644,
				Typeflag: typ,
				Size:     int64(len(body)),
				Linkname: linkname,
				ModTime:  time.Now(),
			}
			if err := tw.WriteHeader(hdr); err != nil {
				t.Fatal(err)
			}
			if len(body) > 0 {
				if _, err := tw.Write(body); err != nil {
					t.Fatal(err)
				}
			}
		}
		writeTar("a.txt", tar.TypeReg, []byte("file-a"), "")
		writeTar("b.txt", tar.TypeReg, []byte("file-b"), "")
		writeTar("../escaped.txt", tar.TypeReg, []byte("evil"), "")
		writeTar("sym", tar.TypeSymlink, nil, "/etc/passwd")
	}()

	// Safe entries only listed cleanly
	entries, _, err := listArchiveAllEntries(m.appCfg, normLocal(tarGz))
	if err != nil {
		t.Fatal(err)
	}
	var unsafeCount, linkCount int
	for _, e := range entries {
		if e.Unsafe {
			unsafeCount++
		}
		if e.IsLink {
			linkCount++
		}
	}
	if unsafeCount == 0 || linkCount == 0 {
		t.Fatalf("expected unsafe=%d link=%d > 0 in tar.gz inspection", unsafeCount, linkCount)
	}

	// _CD2 creates stem dir for 2 roots, ignores unsafe/symlink
	dst := filepath.Join(proj, "out_cd2")
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	outPath, err := unpackArchiveCD2(context.Background(), m.appCfg, normLocal(tarGz), normLocal(dst), "cd2", false, nil, nil)
	if err != nil {
		t.Fatalf("unpackArchiveCD2: %v", err)
	}
	if filepath.Base(outPath) != "multi_unsafe" {
		t.Fatalf("CD2 outPath base = %q, want multi_unsafe", filepath.Base(outPath))
	}
	if _, err := os.Stat(filepath.Join(proj, "escaped.txt")); err == nil {
		t.Fatal("Zip Slip escaped.txt must not be created!")
	}
	if _, err := os.Lstat(filepath.Join(outPath, "sym")); err == nil {
		t.Fatal("symlink must not be created during archive unpack!")
	}

	// Conflict without _OW vs _OW overwrite
	aTarget := filepath.Join(outPath, "a.txt")
	if err := os.WriteFile(aTarget, []byte("local-newer"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Extract directly without _OW using ConflictSkip
	if _, err := unpackArchiveCD2(context.Background(), m.appCfg, normLocal(tarGz), normLocal(outPath), "", false, nil, func(ConflictPrompt) ConflictChoice {
		return ConflictChoice{Action: ConflictSkip}
	}); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(aTarget); string(got) != "local-newer" {
		t.Fatalf("without _OW + ConflictSkip expected local-newer, got %q", string(got))
	}
	// With _OW (overwrite=true): overwrites with archive's content
	if _, err := unpackArchiveCD2(context.Background(), m.appCfg, normLocal(tarGz), normLocal(outPath), "", true, nil, nil); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(aTarget); string(got) != "file-a" {
		t.Fatalf("with _OW expected file-a, got %q", string(got))
	}

	// UnPack (Alt+U) extracts to opposite pane via UI confirm flow
	oppDir := filepath.Join(proj, "opp_unpack")
	if err := os.MkdirAll(oppDir, 0o755); err != nil {
		t.Fatal(err)
	}
	m.appCfg.General.ConfirmUnpack = true
	openPaneDirSync(m, &m.tabs[0].Panes[0], ProvLocal, proj, "local:"+normLocal(tarGz))
	openPaneDirSync(m, &m.tabs[0].Panes[1], ProvLocal, oppDir, "first")
	m.tabs[0].Active = 0
	_ = m.executeCommandString("UnPack_CD2;OW", false)
	if m.ov.kind != ovConfirm || m.ov.cnfPurpose != cnfUnpack || m.ov.cnfDstDir != normLocal(oppDir) || !m.ov.cnfUnpackOW {
		t.Fatalf("expected UnPack confirm overlay to oppDir with OW, got kind=%v dst=%q ow=%v", m.ov.kind, m.ov.cnfDstDir, m.ov.cnfUnpackOW)
	}
	fm := runArchiveTaskCmd(t, m, func() bool {
		pressKeyStr(m, "y")
		return m.ov.kind == ovNone
	})
	if fm.Err != "" {
		t.Fatalf("UnPack task err: %s", fm.Err)
	}
	if _, err := os.Stat(filepath.Join(oppDir, "multi_unsafe", "b.txt")); err != nil {
		t.Fatalf("UnPack opposite missing multi_unsafe/b.txt: %v", err)
	}
}

func TestArcTestListAndUpdateFromArc(t *testing.T) {
	m, proj := testModel(t)

	srcDir := filepath.Join(proj, "src")
	dstDir := filepath.Join(proj, "dst")
	arcDir := filepath.Join(proj, "arcdir")
	for _, d := range []string{srcDir, dstDir, arcDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	// Corrupt archive fails TestArchive
	badZip := filepath.Join(arcDir, "broken.zip")
	if err := os.WriteFile(badZip, []byte("not a zip archive"), 0o644); err != nil {
		t.Fatal(err)
	}
	goodZip := filepath.Join(arcDir, "release.zip")
	now := time.Now().Truncate(2 * time.Second)
	newer := now.Add(2 * time.Hour)
	older := now.Add(-2 * time.Hour)

	buildTestZipFile(t, goodZip, []testZipEntry{
		{name: "keep_newer_local.txt", body: []byte("archive-old")},
		{name: "update_me.txt", body: []byte("archive-new")},
		{name: "not_extracted.txt", body: []byte("ignore-missing")},
	})

	// Set timestamps inside tar.gz / zip cleanly via helper: build tar.gz with exact mtimes!
	relArc := filepath.Join(arcDir, "rel_v2.tar.gz")
	func() {
		f, err := os.Create(relArc)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		gw := gzip.NewWriter(f)
		defer gw.Close()
		tw := tar.NewWriter(gw)
		defer tw.Close()
		add := func(name, body string, mt time.Time) {
			hdr := &tar.Header{Name: name, Mode: 0o644, Typeflag: tar.TypeReg, Size: int64(len(body)), ModTime: mt}
			if err := tw.WriteHeader(hdr); err != nil {
				t.Fatal(err)
			}
			if _, err := tw.Write([]byte(body)); err != nil {
				t.Fatal(err)
			}
		}
		add("keep_local.txt", "arc-old", older)
		add("update_me.txt", "arc-v2", newer)
		add("extra.txt", "not-on-disk", newer)
	}()

	// Prepare dstDir files: keep_local (mtime=now, body="disk-newer"), update_me (mtime=now, body="disk-v1")
	keepDisk := filepath.Join(dstDir, "keep_local.txt")
	updDisk := filepath.Join(dstDir, "update_me.txt")
	if err := os.WriteFile(keepDisk, []byte("disk-newer"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(updDisk, []byte("disk-v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(keepDisk, now, now)
	_ = os.Chtimes(updDisk, now, now)

	// TestArchive on goodZip vs broken.zip
	ap := m.activePane()
	openPaneDirSync(m, ap, ProvLocal, arcDir, "local:"+normLocal(badZip))
	fmBad := runArchiveTaskCmd(t, m, func() bool {
		m.executeCommandString("TestArchive", false)
		return true
	})
	if fmBad.Err == "" {
		t.Fatal("expected TestArchive to fail on broken.zip")
	}

	moveCursorToName(ap, "release.zip")
	fmGood := runArchiveTaskCmd(t, m, func() bool {
		m.executeCommandString("TestArchive", false)
		return true
	})
	if fmGood.Err != "" {
		t.Fatalf("TestArchive release.zip failed: %s", fmGood.Err)
	}

	// ListArchive _LS opens TextViewer, _report.txt writes file
	moveCursorToName(ap, "rel_v2.tar.gz")
	fmList := runArchiveTaskCmd(t, m, func() bool {
		m.executeCommandString("ListArchive_LS", false)
		return true
	})
	if fmList.Err != "" || m.mode != ModeTextViewer {
		t.Fatalf("ListArchive_LS expected ModeTextViewer, err=%q mode=%v", fmList.Err, m.mode)
	}
	if !strings.Contains(strings.Join(m.tv.Lines, "\n"), "update_me.txt") {
		t.Fatalf("TextViewer lines missing update_me.txt: %v", m.tv.Lines)
	}
	m.setMode(ModeFiler)

	listOut := filepath.Join(proj, "arc_list_out.txt")
	fmFile := runArchiveTaskCmd(t, m, func() bool {
		m.executeCommandString("ListArchive_"+normLocal(listOut), false)
		return true
	})
	if fmFile.Err != "" {
		t.Fatalf("ListArchive_file failed: %s", fmFile.Err)
	}
	if body, err := os.ReadFile(listOut); err != nil || !strings.Contains(string(body), "keep_local.txt") {
		t.Fatalf("ListArchive saved file mismatch: %v %q", err, string(body))
	}

	// UpdateFromArc: updates only update_me.txt (newer), keeps keep_local.txt, does not create extra.txt
	openPaneDirSync(m, &m.tabs[0].Panes[1], ProvLocal, dstDir, "first")
	openPaneDirSync(m, ap, ProvLocal, arcDir, "local:"+normLocal(relArc))
	fmUpd := runArchiveTaskCmd(t, m, func() bool {
		m.executeCommandString("UpdateFromArc", false)
		return true
	})
	if fmUpd.Err != "" {
		t.Fatalf("UpdateFromArc failed: %s", fmUpd.Err)
	}
	if got, _ := os.ReadFile(updDisk); string(got) != "arc-v2" {
		t.Fatalf("update_me.txt = %q, want arc-v2", string(got))
	}
	if got, _ := os.ReadFile(keepDisk); string(got) != "disk-newer" {
		t.Fatalf("keep_local.txt = %q, want disk-newer", string(got))
	}
	if _, err := os.Stat(filepath.Join(dstDir, "extra.txt")); err == nil {
		t.Fatal("extra.txt must not be created by UpdateFromArc")
	}

	// UpdateFromArc_UN: select update_me.txt in dstDir, opposite pane points to arcDir -> finds newest archive (build newer .tar.gz)
	_ = os.WriteFile(updDisk, []byte("disk-stale"), 0o644)
	_ = os.Chtimes(updDisk, now, now)
	openPaneDirSync(m, ap, ProvLocal, dstDir, "local:"+normLocal(updDisk))
	openPaneDirSync(m, &m.tabs[0].Panes[1], ProvLocal, arcDir, "first")
	fmUN := runArchiveTaskCmd(t, m, func() bool {
		m.executeCommandString("UpdateFromArc_UN", false)
		return true
	})
	if fmUN.Err != "" {
		t.Fatalf("UpdateFromArc_UN failed: %s", fmUN.Err)
	}
	if got, _ := os.ReadFile(updDisk); string(got) != "arc-v2" {
		t.Fatalf("UpdateFromArc_UN update_me.txt = %q, want arc-v2", string(got))
	}
}

func TestArchiveToolsAreAvailableOnThisPC(t *testing.T) {
	// Skip cleanly on PCs without 7-Zip or tar --zstd (macOS / Linux / minimal Windows).
	app := defaultAppConfig()
	tools := resolveArchiveTools(app)
	if !tools.Has7z {
		t.Skip("7z not installed in PATH; skipping external 7-Zip integration check")
	}
	if !tools.TarHasZstd && !tools.SevenZipCanCreateZst {
		t.Skip("tar --zstd / 7z zstd create not available; skipping tar.zst check")
	}
}

func writeTestZip(t *testing.T, path string, files map[string]string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zw := zip.NewWriter(f)
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestUnpackMultipleMarkedZips(t *testing.T) {
	m, proj := testModel(t)
	src := filepath.Join(proj, "multi_src")
	dst := filepath.Join(proj, "multi_dst")
	for _, d := range []string{src, dst} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeTestZip(t, filepath.Join(src, "a.zip"), map[string]string{"a1.txt": "A1", "a2.txt": "A2"})
	writeTestZip(t, filepath.Join(src, "b.zip"), map[string]string{"bdir/b1.txt": "B1"})
	if err := os.WriteFile(filepath.Join(src, "broken.zip"), []byte("not a zip"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "note.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	m.appCfg.General.ConfirmUnpack = false
	openPaneDirSync(m, &m.tabs[0].Panes[0], ProvLocal, src, "first")
	openPaneDirSync(m, &m.tabs[0].Panes[1], ProvLocal, dst, "first")
	m.tabs[0].Active = 0
	ap := &m.tabs[0].Panes[0]
	for _, r := range ap.Rows {
		if !r.header && r.it.kind != itUp {
			ap.Marked[r.it.key()] = true
		}
	}
	fm := runArchiveTaskCmd(t, m, func() bool {
		_ = m.executeCommandString("UnPack", false)
		return m.status != "" && !m.statusErr
	})
	if fm.Err == "" {
		t.Fatalf("broken.zip の失敗が結果に出ていない")
	}
	if !strings.Contains(fm.Err, "broken.zip") || !strings.Contains(fm.Err, "成功 2 件") || !strings.Contains(fm.Err, "失敗 1 件") || !strings.Contains(fm.Err, "飛ばした 1 件") {
		t.Fatalf("結果の要約が想定外: %s", fm.Err)
	}
	// a.zip は 2 ルート → zip 名のフォルダ、b.zip は 1 ルート → そのまま (CD2 既定ではなく UnPack は cdMode なし)
	if _, err := os.Stat(filepath.Join(dst, "a1.txt")); err != nil {
		t.Fatalf("a.zip が反対側に解凍されていない: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dst, "bdir", "b1.txt")); err != nil {
		t.Fatalf("b.zip が反対側に解凍されていない (残りを続けていない): %v", err)
	}
}

func TestUnpackMultipleConfirmAndNoArchive(t *testing.T) {
	m, proj := testModel(t)
	src := filepath.Join(proj, "multi_src2")
	dst := filepath.Join(proj, "multi_dst2")
	for _, d := range []string{src, dst} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeTestZip(t, filepath.Join(src, "a.zip"), map[string]string{"x.txt": "X"})
	writeTestZip(t, filepath.Join(src, "b.zip"), map[string]string{"y.txt": "Y"})
	m.appCfg.General.ConfirmUnpack = true
	openPaneDirSync(m, &m.tabs[0].Panes[0], ProvLocal, src, "first")
	openPaneDirSync(m, &m.tabs[0].Panes[1], ProvLocal, dst, "first")
	m.tabs[0].Active = 0
	ap := &m.tabs[0].Panes[0]
	for _, r := range ap.Rows {
		if !r.header && r.it.kind != itUp {
			ap.Marked[r.it.key()] = true
		}
	}
	_ = m.executeCommandString("UnPack", false)
	if m.ov.kind != ovConfirm || m.ov.cnfPurpose != cnfUnpack || len(m.ov.cnfItems) != 2 {
		t.Fatalf("複数解凍の確認が出ていない: kind=%v items=%d", m.ov.kind, len(m.ov.cnfItems))
	}
	fm := runArchiveTaskCmd(t, m, func() bool {
		pressKeyStr(m, "y")
		return m.ov.kind == ovNone
	})
	if fm.Err != "" {
		t.Fatalf("task err: %s", fm.Err)
	}
	for _, f := range []string{"x.txt", "y.txt"} {
		if _, err := os.Stat(filepath.Join(dst, f)); err != nil {
			t.Fatalf("%s が解凍されていない: %v", f, err)
		}
	}
}
