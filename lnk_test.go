package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	tea "github.com/charmbracelet/bubbletea"
)

// lnkSpec は試験用の .lnk の中身 ([MS-SHLLINK] の形でバイト列を組み立てる)
type lnkSpec struct {
	idList    bool   // LinkTargetIDList を持つ (中身はダミー)
	local     string // LinkInfo の LocalBasePath
	localANSI bool   // LocalBasePath を ANSI (cp932) だけで持つ (Unicode のオフセットを持たない)
	netName   string // LinkInfo の CommonNetworkRelativeLink の NetName (\\server\share)
	device    string // 同 DeviceName (Z:)
	suffix    string // CommonPathSuffix
	relPath   string
	workDir   string
	args      string
	envTarget string // EnvironmentVariableDataBlock (%VAR%\…)
}

func u16z(s string) []byte {
	var b bytes.Buffer
	for _, v := range utf16.Encode([]rune(s)) {
		binary.Write(&b, binary.LittleEndian, v)
	}
	b.Write([]byte{0, 0})
	return b.Bytes()
}

func ansiz(t *testing.T, s string) []byte { return append(encodeCP932(t, s), 0) }

func buildLnk(t *testing.T, sp lnkSpec) []byte {
	t.Helper()
	var flags uint32 = lnkIsUnicode
	var body bytes.Buffer
	if sp.idList {
		flags |= lnkHasIDList
		id := []byte{0x14, 0x00, 0x1F, 0x50, 0xE0, 0x4F, 0xD0, 0x20, 0xEA, 0x3A, 0x69, 0x10, 0xA2, 0xD8, 0x08, 0x00, 0x2B, 0x30, 0x30, 0x9D, 0x00, 0x00}
		binary.Write(&body, binary.LittleEndian, uint16(len(id)))
		body.Write(id)
	}
	if sp.local != "" || sp.netName != "" {
		flags |= lnkHasLinkInfo
		unicodeHdr := !sp.localANSI
		hdr := 28
		if unicodeHdr {
			hdr = 36
		}
		var tail bytes.Buffer
		field := map[string]int{}
		put := func(name string, b []byte) {
			field[name] = hdr + tail.Len()
			tail.Write(b)
		}
		var liFlags uint32
		if sp.local != "" {
			liFlags |= 1
			put("vol", []byte{0x10, 0, 0, 0, 3, 0, 0, 0, 0, 0, 0, 0, 0x10, 0, 0, 0, 0})
			put("base", ansiz(t, sp.local))
			if unicodeHdr {
				put("baseU", u16z(sp.local))
			}
		}
		if sp.netName != "" {
			liFlags |= 2
			var c bytes.Buffer
			cnrFlags := uint32(0)
			if sp.device != "" {
				cnrFlags = 1
			}
			netOff := 0x14
			devOff := 0
			nb := ansiz(t, sp.netName)
			if sp.device != "" {
				devOff = netOff + len(nb)
			}
			size := 0x14 + len(nb)
			if sp.device != "" {
				size += len(sp.device) + 1
			}
			binary.Write(&c, binary.LittleEndian, uint32(size))
			binary.Write(&c, binary.LittleEndian, cnrFlags)
			binary.Write(&c, binary.LittleEndian, uint32(netOff))
			binary.Write(&c, binary.LittleEndian, uint32(devOff))
			binary.Write(&c, binary.LittleEndian, uint32(0x20000))
			c.Write(nb)
			if sp.device != "" {
				c.Write(append([]byte(sp.device), 0))
			}
			put("cnr", c.Bytes())
		}
		put("suffix", ansiz(t, sp.suffix))
		if unicodeHdr {
			put("suffixU", u16z(sp.suffix))
		}
		h := make([]byte, hdr)
		binary.LittleEndian.PutUint32(h[0:4], uint32(hdr+tail.Len()))
		binary.LittleEndian.PutUint32(h[4:8], uint32(hdr))
		binary.LittleEndian.PutUint32(h[8:12], liFlags)
		binary.LittleEndian.PutUint32(h[12:16], uint32(field["vol"]))
		binary.LittleEndian.PutUint32(h[16:20], uint32(field["base"]))
		binary.LittleEndian.PutUint32(h[20:24], uint32(field["cnr"]))
		binary.LittleEndian.PutUint32(h[24:28], uint32(field["suffix"]))
		if unicodeHdr {
			binary.LittleEndian.PutUint32(h[28:32], uint32(field["baseU"]))
			binary.LittleEndian.PutUint32(h[32:36], uint32(field["suffixU"]))
		}
		body.Write(h)
		body.Write(tail.Bytes())
	}
	str := func(f uint32, s string) {
		if s == "" {
			return
		}
		flags |= f
		u := utf16.Encode([]rune(s))
		binary.Write(&body, binary.LittleEndian, uint16(len(u)))
		for _, v := range u {
			binary.Write(&body, binary.LittleEndian, v)
		}
	}
	str(lnkHasRelPath, sp.relPath)
	str(lnkHasWorkingDir, sp.workDir)
	str(lnkHasArguments, sp.args)
	if sp.envTarget != "" {
		flags |= lnkHasExpString
		blk := make([]byte, 0x314)
		binary.LittleEndian.PutUint32(blk[0:4], 0x314)
		binary.LittleEndian.PutUint32(blk[4:8], lnkEnvBlockSig)
		copy(blk[8:8+260], []byte(sp.envTarget))
		copy(blk[8+260:], u16z(sp.envTarget))
		body.Write(blk)
	}
	body.Write([]byte{0, 0, 0, 0}) // TerminalBlock

	hdr := make([]byte, 76)
	binary.LittleEndian.PutUint32(hdr[0:4], 0x4C)
	copy(hdr[4:20], []byte{0x01, 0x14, 0x02, 0x00, 0x00, 0x00, 0x00, 0x00, 0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46})
	binary.LittleEndian.PutUint32(hdr[20:24], flags)
	return append(hdr, body.Bytes()...)
}

func TestParseLnk(t *testing.T) {
	t.Setenv("NYANCLI_LNK_TEST", `D:\データ`)
	saved := driveExists
	defer func() { driveExists = saved }()
	cases := []struct {
		name  string
		sp    lnkSpec
		dir   string
		drive bool
		want  lnkInfo
	}{
		{"ローカル (Unicode)", lnkSpec{idList: true, local: `C:\Users\me\資料\報告.txt`, workDir: `C:\Users\me`, args: `/x "a b"`},
			"", false, lnkInfo{Target: `C:\Users\me\資料\報告.txt`, WorkDir: `C:\Users\me`, Args: `/x "a b"`}},
		{"ローカル (ANSI・cp932 だけ)", lnkSpec{local: `C:\作業\フォルダ`, localANSI: true}, "", false, lnkInfo{Target: `C:\作業\フォルダ`}},
		{"ネットワーク (UNC)", lnkSpec{netName: `\\server\share`, suffix: `部署\資料.xlsx`}, "", false, lnkInfo{Target: `\\server\share\部署\資料.xlsx`}},
		{"ネットワーク (割り当てたドライブがある)", lnkSpec{netName: `\\server\share`, device: "Z:", suffix: `部署`}, "", true, lnkInfo{Target: `Z:\部署`}},
		{"環境変数", lnkSpec{local: `C:\old`, envTarget: `%nyancli_lnk_test%\sub`, workDir: `%NYANCLI_LNK_TEST%`}, "", false,
			lnkInfo{Target: `D:\データ\sub`, WorkDir: `D:\データ`}},
		{"相対パスだけ", lnkSpec{relPath: `..\other\a.txt`}, `C:\base\lnks`, false, lnkInfo{Target: filepath.Join(`C:\base\other\a.txt`)}},
		{"特殊フォルダ (IDList だけ)", lnkSpec{idList: true}, "", false, lnkInfo{Special: true}},
	}
	for _, c := range cases {
		driveExists = func(string) bool { return c.drive }
		got, err := parseLnk(buildLnk(t, c.sp), c.dir)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if c.name == "相対パスだけ" && runtime.GOOS != "windows" {
			// Windows 以外では filepath.Join が \ を区切りとして扱わないので、つないだことだけを確かめる
			if !strings.HasSuffix(got.Target, `other\a.txt`) {
				t.Errorf("%s: %+v", c.name, got)
			}
			continue
		}
		if got != c.want {
			t.Errorf("%s:\n got  %+v\n want %+v", c.name, got, c.want)
		}
	}
	for _, bad := range [][]byte{nil, []byte("not a lnk"), make([]byte, 80)} {
		if _, err := parseLnk(bad, ""); err == nil {
			t.Errorf("壊れたもの %q を読めてしまう", bad)
		}
	}
	// 途中で切れた .lnk でも落ちない
	full := buildLnk(t, lnkSpec{idList: true, local: `C:\a\b.txt`, args: "x", envTarget: `%A%\b`})
	for n := 76; n < len(full); n += 7 {
		parseLnk(full[:n], "")
	}
	if expandWinEnv(`%NO_SUCH_VAR_CT%\x %`) != `%NO_SUCH_VAR_CT%\x %` {
		t.Error("無い変数はそのまま残す")
	}
}

// ---- Enter (OpenStandard)・LinkToOpp ----

// lnkModel は dir に .lnk とリンク先を置いたモデル。Windows でだけ動かす (リンク先が Windows のパスのため)
func lnkModel(t *testing.T) (*model, string) {
	t.Helper()
	if runtime.GOOS != "windows" {
		t.Skip("リンク先が Windows のパスなので Windows でだけ試す")
	}
	root := t.TempDir()
	dir := filepath.Join(root, "lnks")
	tgt := filepath.Join(root, "targets")
	os.MkdirAll(filepath.Join(tgt, "sub フォルダ"), 0o755)
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(tgt, "メモ.txt"), []byte("hello lnk"), 0o644)
	os.WriteFile(filepath.Join(tgt, "tool.bat"), []byte("@echo off"), 0o644)
	var pb bytes.Buffer
	png.Encode(&pb, image.NewNRGBA(image.Rect(0, 0, 4, 4)))
	os.WriteFile(filepath.Join(tgt, "pic.png"), pb.Bytes(), 0o644)
	lnks := map[string]lnkSpec{
		"folder.lnk":  {local: filepath.Join(tgt, "sub フォルダ")},
		"text.lnk":    {local: filepath.Join(tgt, "メモ.txt")},
		"pic.lnk":     {local: filepath.Join(tgt, "pic.png")},
		"tool.lnk":    {local: filepath.Join(tgt, "tool.bat"), args: "/q"},
		"missing.lnk": {local: filepath.Join(tgt, "無い.txt")},
		"special.lnk": {idList: true},
		"nested.lnk":  {local: filepath.Join(dir, "folder.lnk")},
	}
	for n, sp := range lnks {
		if err := os.WriteFile(filepath.Join(dir, n), buildLnk(t, sp), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	m := setupLocalModel(t, dir, nil)
	ap := m.activePane()
	ents, err := listLocalWithAttrs(ap.Dir, true, false, SortNameAsc)
	if err != nil {
		t.Fatal(err)
	}
	ap.Entries = ents
	m.rebuildPaneRows(ap, 20)
	return m, tgt
}

// runCmdsT はコマンドを実行してメッセージを Update に渡す (tea.Batch は中を展開。止まるコマンドは捨てる)
func runCmdsT(m *model, c tea.Cmd, depth int) {
	if c == nil || depth > 4 {
		return
	}
	ch := make(chan tea.Msg, 1)
	go func() { ch <- c() }()
	var msg tea.Msg
	select {
	case msg = <-ch:
	case <-time.After(2 * time.Second):
		return
	}
	switch v := msg.(type) {
	case nil:
	case tea.BatchMsg:
		for _, cc := range v {
			runCmdsT(m, cc, depth+1)
		}
	default:
		_, next := m.Update(v)
		runCmdsT(m, next, depth+1)
	}
}

func selectRow(t *testing.T, m *model, p *PaneState, name string) item {
	t.Helper()
	for i, r := range p.Rows {
		if r.it.name == name {
			p.Sel, p.SelKey = i, r.it.key()
			return r.it
		}
	}
	t.Fatalf("%s が一覧に無い", name)
	return item{}
}

func enterOn(t *testing.T, m *model, name string) {
	t.Helper()
	ap := m.activePane()
	m.setMode(ModeFiler)
	m.ov = overlayState{}
	it := selectRow(t, m, ap, name)
	runCmdsT(m, m.openStandard(it), 0)
}

func TestOpenLnkTargets(t *testing.T) {
	m, tgt := lnkModel(t)
	ap := m.activePane()
	home := ap.Dir

	// フォルダ: ファイラーの中でリンク先へ移る (Explorer に渡さない)
	enterOn(t, m, "folder.lnk")
	if !sameKey(ap.Dir, normLocal(filepath.Join(tgt, "sub フォルダ"))) || m.ov.kind == ovConfirm {
		t.Fatalf("フォルダへ移らない: dir=%s ov=%v status=%s", ap.Dir, m.ov.kind, m.status)
	}
	openTestDirSync(t, m, ap, home)

	// .lnk を指す .lnk も辿る
	enterOn(t, m, "nested.lnk")
	if !sameKey(ap.Dir, normLocal(filepath.Join(tgt, "sub フォルダ"))) {
		t.Fatalf("入れ子の .lnk: dir=%s", ap.Dir)
	}
	openTestDirSync(t, m, ap, home)

	// テキスト: 内蔵のテキストビューア
	enterOn(t, m, "text.lnk")
	if m.mode != ModeTextViewer || !sameKey(m.tv.Item.path, normLocal(filepath.Join(tgt, "メモ.txt"))) {
		t.Fatalf("テキストのビューアで開かない: mode=%v path=%s status=%s", m.mode, m.tv.Item.path, m.status)
	}

	// 画像: 画像のビューアにリンク先の画像だけ
	enterOn(t, m, "pic.lnk")
	if m.mode != ModeImageViewer || len(m.iv.Items) != 1 || !sameKey(m.iv.Items[0].path, normLocal(filepath.Join(tgt, "pic.png"))) {
		t.Fatalf("画像のビューアで開かない: mode=%v items=%+v", m.mode, m.iv.Items)
	}

	// 実行ファイル: .lnk そのものを OS に渡す (実行確認)
	enterOn(t, m, "tool.lnk")
	if m.ov.kind != ovConfirm || m.ov.openItem.name != "tool.lnk" {
		t.Fatalf("実行ファイルは .lnk のまま実行確認: ov=%v item=%s", m.ov.kind, m.ov.openItem.name)
	}

	// リンク先が無い: 理由を出して何もしない
	enterOn(t, m, "missing.lnk")
	if m.ov.kind == ovConfirm || !strings.Contains(m.status, "リンク先が無い") || m.mode != ModeFiler || !sameKey(ap.Dir, home) {
		t.Fatalf("リンク先が無い: ov=%v status=%s", m.ov.kind, m.status)
	}

	// 特殊フォルダ (パスが無い): OS に渡す (実行確認)
	enterOn(t, m, "special.lnk")
	if m.ov.kind != ovConfirm {
		t.Fatalf("特殊フォルダは OS へ: ov=%v status=%s", m.ov.kind, m.status)
	}

	// 設定で切ると、フォルダの .lnk も OS に渡す
	m.appCfg.General.OpenLnkTarget = false
	enterOn(t, m, "folder.lnk")
	if m.ov.kind != ovConfirm || !sameKey(ap.Dir, home) {
		t.Fatalf("open_lnk_target=false: ov=%v dir=%s", m.ov.kind, ap.Dir)
	}
}

func TestLinkToOpp(t *testing.T) {
	m, tgt := lnkModel(t)
	ap, opp := m.activePane(), m.oppositePane()

	selectRow(t, m, ap, "text.lnk")
	runCmdsT(m, m.linkToOpp(false), 0)
	if !sameKey(opp.Dir, normLocal(tgt)) || !strings.Contains(opp.SelKey, "/メモ.txt") {
		t.Fatalf("ファイル: 反対側がそのフォルダでカーソルを合わせる: dir=%s sel=%s status=%s", opp.Dir, opp.SelKey, m.status)
	}
	if m.activePane() != ap {
		t.Error("TO が無いのに反対側へ移った")
	}

	selectRow(t, m, ap, "folder.lnk")
	runCmdsT(m, m.linkToOpp(true), 0)
	if !sameKey(opp.Dir, normLocal(filepath.Join(tgt, "sub フォルダ"))) || m.activePane() != opp {
		t.Fatalf("フォルダ + TO: dir=%s active=%v", opp.Dir, m.activePane() == opp)
	}

	// コマンドとして登録されている (:LinkToOpp)
	if _, ok := m.reg.Lookup("LinkToOpp"); !ok {
		t.Error("LinkToOpp が登録されていない")
	}
}

func TestLnkPreviewInfo(t *testing.T) {
	m, tgt := lnkModel(t)
	ap := m.activePane()
	it := selectRow(t, m, ap, "folder.lnk")
	p := loadPreview(m.cfg, it)
	if !strings.Contains(p.info, "→ "+filepath.Join(tgt, "sub フォルダ")) || !strings.Contains(p.note, "フォルダへのショートカット") {
		t.Errorf("フォルダ: info=%q note=%q", p.info, p.note)
	}
	it = selectRow(t, m, ap, "missing.lnk")
	if p := loadPreview(m.cfg, it); !strings.Contains(p.note, "リンク先が無い") {
		t.Errorf("無い: note=%q", p.note)
	}
	it = selectRow(t, m, ap, "tool.lnk")
	if p := loadPreview(m.cfg, it); !strings.Contains(p.note, "引数: /q") {
		t.Errorf("引数: note=%q", p.note)
	}
}

// Shift+X のメニューに .lnk の項目が出る
func TestLnkContextMenu(t *testing.T) {
	m, _ := lnkModel(t)
	selectRow(t, m, m.activePane(), "folder.lnk")
	var cmds []string
	_, items := m.buildFilerContextMenu(m.activePane())
	for _, ci := range items {
		if c, ok := ci.Payload.(string); ok {
			cmds = append(cmds, c)
		}
	}
	j := strings.Join(cmds, " ")
	if !strings.Contains(j, "LinkToOpp") || !strings.Contains(j, "OpenByWin") {
		t.Errorf("メニュー: %s", j)
	}
}

// Windows が書いた本物の .lnk (CreateShortcut と同じ COM の IShellLinkW で作る) を読み戻せる
func TestParseLnkRealCOM(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("COM で .lnk を作るのは Windows だけ")
	}
	root := t.TempDir()
	dir := filepath.Join(root, "資料 フォルダ")
	file := filepath.Join(root, "メモ.txt")
	os.MkdirAll(dir, 0o755)
	os.WriteFile(file, []byte("x"), 0o644)
	for _, target := range []string{dir, file} {
		lp := filepath.Join(root, filepath.Base(target)+".lnk")
		if err := winCreateShortcut(target, lp, root, "nyancli test"); err != nil {
			t.Skipf("COM でショートカットを作れない: %v", err)
		}
		b, err := os.ReadFile(lp)
		if err != nil {
			t.Fatal(err)
		}
		li, err := parseLnk(b, root)
		if err != nil {
			t.Fatalf("%s: %v", lp, err)
		}
		if !strings.EqualFold(li.Target, target) || !strings.EqualFold(li.WorkDir, root) {
			t.Errorf("%s: target=%q workdir=%q, want %q", filepath.Base(lp), li.Target, li.WorkDir, target)
		}
	}
}
