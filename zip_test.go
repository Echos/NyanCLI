package main

import (
	"archive/zip"
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"golang.org/x/text/encoding/japanese"
)

func makeTinyPNGBytes() []byte {
	img := image.NewRGBA(image.Rect(0, 0, 8, 6))
	for y := 0; y < 6; y++ {
		for x := 0; x < 8; x++ {
			img.Set(x, y, color.RGBA{R: 20, G: 120, B: 220, A: 255})
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

type testZipEntry struct {
	name    string
	body    []byte
	nonUTF8 bool
	rawName string // non-empty のとき header.Name にそのまま書き込む (Shift_JIS / Zip Slip 用)
}

func buildTestZipFile(t *testing.T, path string, entries []testZipEntry) {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		hdr := &zip.FileHeader{
			Name:     e.name,
			Method:   zip.Deflate,
			Modified: time.Date(2025, 11, 14, 12, 0, 0, 0, time.UTC),
		}
		if e.rawName != "" {
			hdr.Name = e.rawName
		}
		if e.nonUTF8 {
			hdr.NonUTF8 = true
			hdr.Flags = 0
		}
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			t.Fatalf("CreateHeader(%s): %v", hdr.Name, err)
		}
		if len(e.body) > 0 {
			if _, err := w.Write(e.body); err != nil {
				t.Fatalf("Write(%s): %v", hdr.Name, err)
			}
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zw.Close: %v", err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatalf("WriteFile(%s): %v", path, err)
	}
}

func openPaneDirSync(m *model, p *PaneState, kind ProviderKind, dir, pick string) {
	if cmd := m.openPaneLocation(p, kind, "local", dir, pick); cmd != nil {
		m.Update(cmd())
	}
}

func TestZipBrowseNavigatePreviewViewers(t *testing.T) {
	m, proj := testModel(t)
	zipPath := filepath.Join(proj, "sample.zip")
	pngBytes := makeTinyPNGBytes()
	buildTestZipFile(t, zipPath, []testZipEntry{
		{name: "hello.txt", body: []byte("こんにちは ZIP\nline 2")},
		{name: "docs/notes/readme.txt", body: []byte("deep note content")},
		{name: "assets/pic.png", body: pngBytes},
		{name: ".secret", body: []byte("hidden")},
	})
	otherBin := filepath.Join(proj, "other.bin")
	if err := os.WriteFile(otherBin, []byte("BIN"), 0o644); err != nil {
		t.Fatal(err)
	}

	ap := m.activePane()
	openPaneDirSync(m, ap, ProvLocal, proj, "local:"+normLocal(zipPath))
	if m.current() == nil || m.current().name != "sample.zip" {
		t.Fatalf("cursor = %+v, want sample.zip", m.current())
	}

	// 1. Enter (OpenStandard) で ZIP の中へ入る
	if cmd := m.openStandard(*m.current()); cmd != nil {
		m.Update(cmd())
	}
	if ap.Kind != ProvZip {
		t.Fatalf("Kind = %v, want ProvZip", ap.Kind)
	}
	if ap.DisplayURI() != normLocal(zipPath) {
		t.Fatalf("DisplayURI = %q, want %q", ap.DisplayURI(), normLocal(zipPath))
	}
	// 非隠し項目 (assets, docs, hello.txt) があり、ShowHidden=false 時 .secret は隠れる
	var names []string
	for _, e := range ap.Entries {
		names = append(names, e.name)
	}
	if !strings.Contains(strings.Join(names, ","), "docs") || !strings.Contains(strings.Join(names, ","), "hello.txt") {
		t.Fatalf("entries inside zip = %v", names)
	}
	noHidden, err := listZipDir(normLocal(zipPath), false, SortNameNatural)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range noHidden {
		if e.name == ".secret" {
			t.Fatalf("hidden entry should be hidden when showHidden=false: %+v", noHidden)
		}
	}

	// 2. hello.txt のプレビュー・内蔵テキストビューア (V)・OS起動(dry-run)
	for i, r := range ap.Rows {
		if !r.header && r.it.name == "hello.txt" {
			ap.setSel(i, 20)
			break
		}
	}
	pv := loadPreview(m.cfg, *m.current())
	if pv.kind != "text" || len(pv.lines) == 0 || !strings.Contains(pv.lines[0].text, "こんにちは ZIP") {
		t.Fatalf("text preview inside zip = %+v", pv)
	}
	m.openTextViewerFor(*m.current())
	if m.mode != ModeTextViewer || len(m.tv.Lines) < 2 || m.tv.Lines[0] != "こんにちは ZIP" {
		t.Fatalf("TextViewer inside zip = mode:%v err:%q lines:%v", m.mode, m.tv.Err, m.tv.Lines)
	}
	m.setMode(ModeFiler)

	// OpenByWin (DryRun)
	m.cfg.DryRun = true
	m.startOpenOS(*m.current(), true)
	if !strings.Contains(m.status, "ZIP 内展開して OS アプリで開く") {
		t.Fatalf("OpenByWin dry-run status = %q", m.status)
	}
	m.cfg.DryRun = false

	// 3. サブフォルダ docs -> notes へ入り、パス表示が <zip>/<inner> になる
	for i, r := range ap.Rows {
		if !r.header && r.it.name == "docs" {
			ap.setSel(i, 20)
			break
		}
	}
	if cmd := m.openStandard(*m.current()); cmd != nil {
		m.Update(cmd())
	}
	wantDocs := normLocal(zipPath) + "/docs"
	if ap.Kind != ProvZip || ap.DisplayURI() != wantDocs {
		t.Fatalf("inside docs: Kind=%v DisplayURI=%q want %q", ap.Kind, ap.DisplayURI(), wantDocs)
	}
	// notes の中へ
	for i, r := range ap.Rows {
		if !r.header && r.it.name == "notes" {
			ap.setSel(i, 20)
			break
		}
	}
	if cmd := m.openStandard(*m.current()); cmd != nil {
		m.Update(cmd())
	}
	if ap.DisplayURI() != wantDocs+"/notes" {
		t.Fatalf("DisplayURI = %q, want %s/notes", ap.DisplayURI(), wantDocs)
	}

	// 4. ".." で戻る、次に BkSp (goParent) で戻り、最後に ZIP の外のフォルダへ戻り sample.zip が選択される
	if ap.Rows[0].it.kind != itUp {
		t.Fatalf("row[0] inside zip = %+v, want ..", ap.Rows[0].it)
	}
	if cmd := m.openStandard(ap.Rows[0].it); cmd != nil {
		m.Update(cmd())
	}
	if ap.DisplayURI() != wantDocs {
		t.Fatalf("after .. DisplayURI = %q, want %q", ap.DisplayURI(), wantDocs)
	}
	if cmd := m.goParent(ap); cmd != nil {
		m.Update(cmd())
	}
	if ap.Kind != ProvZip || ap.DisplayURI() != normLocal(zipPath) {
		t.Fatalf("after 2nd parent: Kind=%v URI=%q", ap.Kind, ap.DisplayURI())
	}
	// 画像フォルダ assets に入って画像プレビュー & Alt+I ビューア確認
	for i, r := range ap.Rows {
		if !r.header && r.it.name == "assets" {
			ap.setSel(i, 20)
			break
		}
	}
	if cmd := m.openStandard(*m.current()); cmd != nil {
		m.Update(cmd())
	}
	for i, r := range ap.Rows {
		if !r.header && r.it.name == "pic.png" {
			ap.setSel(i, 20)
			break
		}
	}
	imgCfg := m.cfg
	imgCfg.Images = true
	imgPv := loadPreview(imgCfg, *m.current())
	if imgPv.img == nil || imgPv.img.w != 8 || imgPv.img.h != 6 {
		t.Fatalf("image preview inside zip = %+v (note=%s)", imgPv.img, imgPv.note)
	}
	m.openImageViewerAt(*m.current())
	if m.mode != ModeImageViewer || len(m.iv.Items) != 1 || m.iv.Items[0].name != "pic.png" {
		t.Fatalf("ImageViewer inside zip = mode:%v items:%v", m.mode, m.iv.Items)
	}
	m.setMode(ModeFiler)

	// ZIP ルートまで戻ってからもう1回 goParent -> ZIP があったフォルダへ戻り sample.zip を指す
	if cmd := m.goParent(ap); cmd != nil {
		m.Update(cmd())
	}
	if cmd := m.goParent(ap); cmd != nil {
		m.Update(cmd())
	}
	if ap.Kind != ProvLocal || !sameKey(ap.Dir, normLocal(proj)) {
		t.Fatalf("exited zip: Kind=%v Dir=%q want %q", ap.Kind, ap.Dir, normLocal(proj))
	}
	if m.current() == nil || m.current().name != "sample.zip" {
		t.Fatalf("cursor after exiting zip = %+v, want sample.zip", m.current())
	}

	// 5. 対応アーカイブ以外 (.bin) は仮想フォルダに入らず対象外のまま
	for i, r := range ap.Rows {
		if !r.header && r.it.name == "other.bin" {
			ap.setSel(i, 20)
			break
		}
	}
	m.cfg.DryRun = true
	if cmd := m.openStandard(*m.current()); cmd != nil {
		m.Update(cmd())
	}
	if ap.Kind != ProvLocal {
		t.Fatalf(".bin must not open as ProvZip, got Kind=%v", ap.Kind)
	}
}

func TestZipCopyOutAndReadOnlyGuards(t *testing.T) {
	m, proj := testModel(t)
	zipPath := filepath.Join(proj, "bundle.zip")
	buildTestZipFile(t, zipPath, []testZipEntry{
		{name: "alpha.txt", body: []byte("alpha body")},
		{name: "sub/beta.txt", body: []byte("beta body")},
		{name: "sub/deep/gamma.txt", body: []byte("gamma body")},
	})
	dstDir := filepath.Join(proj, "out")
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// 左ペイン: ZIP、右ペイン: 通常フォルダ out
	openPaneDirSync(m, &m.tabs[0].Panes[0], ProvZip, zipPath, "first")
	openPaneDirSync(m, &m.tabs[0].Panes[1], ProvLocal, dstDir, "first")
	m.tabs[0].Active = 0

	// 1. ZIP 内の変更・削除系操作はすべて読み取り専用として拒否される
	ap := m.activePane()
	if cmd := m.requestDelete(false); cmd != nil || !m.statusErr || !strings.Contains(m.status, "読み取り専用") {
		t.Fatalf("Delete inside zip must fail read-only: status=%q err=%v", m.status, m.statusErr)
	}
	if cmd := m.requestDelete(true); cmd != nil || !m.statusErr || !strings.Contains(m.status, "読み取り専用") {
		t.Fatalf("CompleteDelete inside zip must fail read-only: status=%q", m.status)
	}
	if cmd := m.startCopyOrMove(true, false); cmd != nil || !m.statusErr || !strings.Contains(m.status, "読み取り専用") {
		t.Fatalf("Move from zip must fail read-only: status=%q", m.status)
	}
	if cmd := m.applyTextInput(inpCreateDir, "newdir"); cmd != nil || !m.statusErr || !strings.Contains(m.status, "読み取り専用") {
		t.Fatalf("CreateDir inside zip must fail read-only: status=%q", m.status)
	}
	if cmd := m.applyTextInput(inpNewFile, "new.txt"); cmd != nil || !m.statusErr || !strings.Contains(m.status, "読み取り専用") {
		t.Fatalf("NewFile inside zip must fail read-only: status=%q", m.status)
	}
	if cmd := m.executeRename(ap.targetItems(), "single", "", "renamed.txt"); cmd != nil || !m.statusErr || !strings.Contains(m.status, "読み取り専用") {
		t.Fatalf("Rename inside zip must fail read-only: status=%q", m.status)
	}
	// ファイル alpha.txt にカーソルを合わせて FileEdit 拒否を検証
	for i, r := range ap.Rows {
		if !r.header && r.it.name == "alpha.txt" {
			ap.setSel(i, 20)
			break
		}
	}
	if cmd := m.startEdit(); cmd != nil || !m.statusErr || !strings.Contains(m.status, "読み取り専用") {
		t.Fatalf("FileEdit inside zip must fail read-only: status=%q", m.status)
	}

	// 反対側が ZIP のときに通常フォルダからコピー/移動・Pack も拒否
	plainSrc := filepath.Join(dstDir, "plain.txt")
	if err := os.WriteFile(plainSrc, []byte("p"), 0o644); err != nil {
		t.Fatal(err)
	}
	openPaneDirSync(m, &m.tabs[0].Panes[1], ProvLocal, dstDir, "first")
	m.tabs[0].Active = 1
	if cmd := m.startCopyOrMove(false, false); cmd != nil || !m.statusErr || !strings.Contains(m.status, "読み取り専用") {
		t.Fatalf("Copy into zip must fail read-only: status=%q", m.status)
	}
	if cmd := m.applyTextInput(inpPackZip, "x.zip"); cmd != nil || !m.statusErr || !strings.Contains(m.status, "読み取り専用") {
		t.Fatalf("Pack into zip must fail read-only: status=%q", m.status)
	}

	// 2. ZIP 内から反対側 (通常フォルダ) へファイル & フォルダをコピー (C) で取り出す
	m.tabs[0].Active = 0
	var itemsToCopy []item
	for _, it := range ap.Entries {
		if it.name == "alpha.txt" || it.name == "sub" {
			itemsToCopy = append(itemsToCopy, it)
		}
	}
	done, err := executeCopyOrMove(context.Background(), m.cfg, m.appCfg, itemsToCopy, "local", normLocal(dstDir), false, nil, func(ConflictPrompt) ConflictChoice {
		return ConflictChoice{Action: ConflictOverwrite}
	})
	if err != nil || done != 2 {
		t.Fatalf("executeCopyOrMove from zip: done=%d err=%v", done, err)
	}
	gotAlpha, err := os.ReadFile(filepath.Join(dstDir, "alpha.txt"))
	if err != nil || string(gotAlpha) != "alpha body" {
		t.Fatalf("copied alpha.txt = %q (%v)", string(gotAlpha), err)
	}
	gotGamma, err := os.ReadFile(filepath.Join(dstDir, "sub", "deep", "gamma.txt"))
	if err != nil || string(gotGamma) != "gamma body" {
		t.Fatalf("copied sub/deep/gamma.txt = %q (%v)", string(gotGamma), err)
	}

	// 3. 通常の U (UnPackToCurr) 機能はそのまま動作し、ZIP 内への解凍指定は拒否される
	if cmd := m.startUnpackZip(false); cmd != nil || !m.statusErr || m.status == "" {
		t.Fatalf("startUnpackZip inside zip should fail safely: status=%q err=%v", m.status, m.statusErr)
	}
	unpackOut := filepath.Join(proj, "unpack_u_test")
	if outDir, uerr := unpackZipCD2(context.Background(), normLocal(zipPath), normLocal(unpackOut), true, nil); uerr != nil {
		t.Fatalf("unpackZipCD2(true): %v", uerr)
	} else if _, err := os.Stat(filepath.Join(outDir, "alpha.txt")); err != nil {
		t.Fatalf("unpackZipCD2 output missing alpha.txt: %v", err)
	}
	// ? (KeyList) に OpenStandard の ZIP 説明が出る
	m.openHelpOverlay()
	foundOpenStd := false
	for _, it := range m.ov.items {
		if !it.IsHeader && it.Label == "OpenStandard" && strings.Contains(it.Sub, "ZIP") {
			foundOpenStd = true
		}
	}
	if !foundOpenStd {
		t.Fatal("KeyList (?) should display ZIP description on OpenStandard")
	}
	m.ov = overlayState{}
}

func TestZipShiftJISNestedCorruptZipSlipAndSizeLimit(t *testing.T) {
	dir := t.TempDir()

	// 1. Shift_JIS (cp932, 0x5c を2バイト目に含む「表」) の日本語ファイル名
	enc := japanese.ShiftJIS.NewEncoder()
	sjisFolderFile, err := enc.String("表\\日本語メモ.txt")
	if err != nil {
		t.Fatal(err)
	}
	sjisTopFile, err := enc.String("機能一覧.txt")
	if err != nil {
		t.Fatal(err)
	}
	sjisZip := filepath.Join(dir, "legacy_sjis.zip")
	buildTestZipFile(t, sjisZip, []testZipEntry{
		{rawName: sjisFolderFile, nonUTF8: true, body: []byte("表の中のメモ")},
		{rawName: sjisTopFile, nonUTF8: true, body: []byte("機能")},
	})

	ents, err := listZipDir(normLocal(sjisZip), false, SortNameNatural)
	if err != nil {
		t.Fatalf("listZipDir Shift_JIS: %v", err)
	}
	if len(ents) != 2 || ents[0].name != "表" || ents[0].kind != itDir || ents[1].name != "機能一覧.txt" {
		t.Fatalf("Shift_JIS root entries = %+v", ents)
	}
	subEnts, err := listZipDir(normLocal(sjisZip)+"/表", false, SortNameNatural)
	if err != nil || len(subEnts) != 1 || subEnts[0].name != "日本語メモ.txt" {
		t.Fatalf("Shift_JIS subdir entries = %+v, err=%v", subEnts, err)
	}
	data, _, _, err := readZipEntryBytes(subEnts[0], 1024)
	if err != nil || string(data) != "表の中のメモ" {
		t.Fatalf("Shift_JIS readZipEntryBytes = %q, err=%v", string(data), err)
	}

	// 2. ZIP の中の ZIP (入れ子) + パス表示・コピー取り出し
	innerZip := filepath.Join(dir, "inner.zip")
	buildTestZipFile(t, innerZip, []testZipEntry{
		{name: "nested/inside.txt", body: []byte("from nested zip")},
	})
	innerBytes, err := os.ReadFile(innerZip)
	if err != nil {
		t.Fatal(err)
	}
	outerZip := filepath.Join(dir, "outer.zip")
	buildTestZipFile(t, outerZip, []testZipEntry{
		{name: "wrap/inner.zip", body: innerBytes},
	})
	nestedDir := normLocal(outerZip) + "/wrap/inner.zip/nested"
	nEnts, err := listZipDir(nestedDir, false, SortNameNatural)
	if err != nil || len(nEnts) != 1 || nEnts[0].name != "inside.txt" {
		t.Fatalf("nested zip list = %+v, err=%v", nEnts, err)
	}
	nBody, _, _, err := readZipEntryBytes(nEnts[0], 1024)
	if err != nil || string(nBody) != "from nested zip" {
		t.Fatalf("nested zip read = %q, err=%v", string(nBody), err)
	}

	// 3. Zip Slip (.. / 先頭 / / C:) は一覧からもコピーからもブロック
	slipZip := filepath.Join(dir, "slip.zip")
	buildTestZipFile(t, slipZip, []testZipEntry{
		{rawName: "../../evil_outside.txt", body: []byte("pwned")},
		{rawName: "sub/../../../escape.txt", body: []byte("pwned2")},
		{rawName: "/abs/evil.txt", body: []byte("abs")},
		{rawName: `C:\win\evil.txt`, body: []byte("drv")},
		{name: "safe.txt", body: []byte("safe")},
	})
	sEnts, err := listZipDir(normLocal(slipZip), false, SortNameNatural)
	if err != nil || len(sEnts) != 1 || sEnts[0].name != "safe.txt" {
		t.Fatalf("Zip Slip filter failed, got %+v (err=%v)", sEnts, err)
	}
	unpackDst := filepath.Join(dir, "unpack_out")
	if _, err := unpackZipCD2(context.Background(), normLocal(slipZip), normLocal(unpackDst), false, nil); err != nil {
		t.Fatalf("unpackZipCD2(slip): %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "evil_outside.txt")); !os.IsNotExist(err) {
		t.Fatal("Zip Slip wrote evil_outside.txt outside target!")
	}
	if _, err := os.Stat(filepath.Join(unpackDst, "safe.txt")); err != nil {
		t.Fatalf("safe.txt should be extracted by U: %v", err)
	}

	// 4. 壊れた ZIP はパニックせずエラーになる + BkSp で脱出可能
	corruptZip := filepath.Join(dir, "broken.zip")
	if err := os.WriteFile(corruptZip, []byte("not a valid zip payload"), 0o644); err != nil {
		t.Fatal(err)
	}
	m, _ := testModel(t)
	ap := m.activePane()
	openPaneDirSync(m, ap, ProvZip, corruptZip, "first")
	if ap.Err == "" {
		t.Fatal("corrupt zip should set p.Err instead of panicking")
	}
	if cmd := m.goParent(ap); cmd != nil {
		m.Update(cmd())
	}
	if ap.Kind != ProvLocal || !sameKey(ap.Dir, normLocal(dir)) {
		t.Fatalf("BkSp out of corrupt zip failed: Kind=%v Dir=%q", ap.Kind, ap.Dir)
	}

	// 5. 大きいファイルの上限ガード (loadTextViewer / safeJoinUnder)
	oversizeItem := item{
		kind:       itFile,
		machine:    "local",
		path:       normLocal(outerZip) + "/huge.txt",
		name:       "huge.txt",
		size:       maxZipReadBytes + 1024,
		zipArchive: normLocal(outerZip),
		zipEntry:   "huge.txt",
	}
	tv := loadTextViewer(m.cfg, oversizeItem, 0, false)
	if tv.Err == "" || !strings.Contains(tv.Err, "上限") {
		t.Fatalf("oversize zip entry should fail with size limit: tv.Err=%q", tv.Err)
	}
	if _, jerr := safeJoinUnder(dir, "../escape"); jerr == nil {
		t.Fatal("safeJoinUnder should reject ../escape")
	}

	_ = tea.KeyMsg{}
}
