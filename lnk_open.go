package main

// Windows のショートカット (.lnk) をファイラーの中で辿る。
//
// Enter (OpenStandard) は NyanFi と同じく、リンク先がフォルダならそこへ移り、ファイルならリンク先のファイルを開く
// (このファイラーの Enter と同じ: テキストは内蔵ビューア・画像は画像ビューア・ZIP は中へ・それ以外は OS のアプリ)。
// リンク先が実行ファイルのとき・読めないとき・特殊フォルダのときは、.lnk そのものを OS に渡す
// (引数・作業フォルダ・管理者として実行の設定を保つため。実行確認あり)。
// 設定 [general] open_lnk_target = false で、常に OS のアプリで開く。
// LinkToOpp は NyanFi の同名のコマンド (リンク先を反対側に開く)

import (
	"errors"
	"os"
	"path/filepath"

	tea "github.com/charmbracelet/bubbletea"
)

const maxLnkBytes = 1 << 20

// readLnkItem は項目 (.lnk) を読む。ローカルと ZIP の中のものを読める
func readLnkItem(it item) (lnkInfo, error) {
	switch {
	case it.remote():
		return lnkInfo{}, errors.New("リモートのショートカットは辿れない")
	case it.inZip():
		b, _, _, err := readZipEntryBytes(it, maxLnkBytes)
		if err != nil {
			return lnkInfo{}, err
		}
		return parseLnk(b, "")
	}
	fp := filepath.FromSlash(it.path)
	fi, err := os.Stat(fp)
	if err != nil {
		return lnkInfo{}, err
	}
	if fi.Size() > maxLnkBytes {
		return lnkInfo{}, errNotLnk
	}
	b, err := os.ReadFile(fp)
	if err != nil {
		return lnkInfo{}, err
	}
	return parseLnk(b, filepath.Dir(fp))
}

// lnkTargetItem は .lnk のリンク先を、このファイラーのローカルの項目にする。msg は辿れないときの理由
func lnkTargetItem(it item) (tgt item, isDir bool, li lnkInfo, msg string, err error) {
	li, err = readLnkItem(it)
	if err != nil {
		return item{}, false, li, "", err
	}
	if li.Special || li.Target == "" {
		return item{}, false, li, "", errors.New("リンク先のパスが無い (特殊フォルダなど)")
	}
	lp, ok, why := lnkTargetLocal(li.Target)
	if !ok {
		return item{}, false, li, why, nil
	}
	fi, serr := os.Stat(filepath.FromSlash(lp))
	if serr != nil {
		return item{}, false, li, "リンク先が無い: " + li.Target, nil
	}
	tgt = item{kind: itFile, machine: "local", path: lp, name: baseName(lp), size: fi.Size(), mtime: fi.ModTime(), hasStat: true}
	if fi.IsDir() {
		tgt.kind = itDir
	}
	return tgt, fi.IsDir(), li, "", nil
}

// openLnk は Enter (OpenStandard) で .lnk を開く。depth は .lnk を指す .lnk を辿った回数
func (m *model) openLnk(it item, depth int) tea.Cmd {
	if it.remote() {
		m.setStatus("リモートのショートカットはリンク先を辿れない ("+it.machine+")", true)
		return nil
	}
	tgt, isDir, li, msg, err := lnkTargetItem(it)
	if err != nil {
		// 読めない・特殊フォルダ: NyanFi と同じく .lnk そのものを OS で開く
		return m.startOpenOS(it, false)
	}
	if msg != "" {
		m.setStatus(msg, true)
		return nil
	}
	p := m.activePane()
	if isDir {
		if p.Kind.IsVirtual() {
			p.Return = p.returnState(it.key())
		}
		m.setStatus("ショートカットのリンク先へ移った: "+li.Target, false)
		return m.openPaneLocation(p, ProvLocal, "local", tgt.path, "first")
	}
	switch {
	case isLnkFile(tgt.name):
		if depth >= 4 {
			m.setStatus("ショートカットの入れ子が深すぎる: "+li.Target, true)
			return nil
		}
		return m.openLnk(tgt, depth+1)
	case isExecutable(tgt.name):
		// 引数・作業フォルダ・管理者として実行の設定を保つため、.lnk そのものを OS に渡す (実行確認あり)
		return m.startOpenOS(it, false)
	case isImageFile(tgt.name):
		// 画像のビューアは今の一覧の画像を集めるので、リンク先の画像だけを渡す
		m.iv = imageViewerState{Items: []item{tgt}}
		m.setMode(ModeImageViewer)
		return m.ensurePreview()
	}
	return m.openStandard(tgt)
}

// linkToOpp はリンク先を反対側の画面に開く (NyanFi の LinkToOpp)。.lnk とシンボリックリンク・ジャンクションを辿る。
// フォルダはそのフォルダを、ファイルはそのファイルのあるフォルダを開いてカーソルを合わせる。toOpp なら反対側へ移る
func (m *model) linkToOpp(toOpp bool) tea.Cmd {
	cur := m.current()
	if cur == nil || cur.kind == itUp {
		return nil
	}
	if cur.remote() {
		m.setStatus("リモートのリンクは辿れない", true)
		return nil
	}
	var tgt item
	var isDir bool
	switch {
	case cur.kind == itFile && isLnkFile(cur.name):
		t, d, _, msg, err := lnkTargetItem(*cur)
		if err != nil {
			m.setStatus("リンク先を読めない: "+err.Error(), true)
			return nil
		}
		if msg != "" {
			m.setStatus(msg, true)
			return nil
		}
		tgt, isDir = t, d
	case cur.isLink && !cur.inZip():
		rp, err := filepath.EvalSymlinks(filepath.FromSlash(cur.path))
		if err != nil {
			m.setStatus("リンク先が無い: "+err.Error(), true)
			return nil
		}
		fi, err := os.Stat(rp)
		if err != nil {
			m.setStatus("リンク先が無い: "+rp, true)
			return nil
		}
		lp := normalizeWorkItemPath("local", rp)
		tgt, isDir = item{kind: itFile, machine: "local", path: lp, name: baseName(lp)}, fi.IsDir()
	default:
		m.setStatus("リンク (.lnk・シンボリックリンク) ではない: "+cur.name, true)
		return nil
	}
	opp := m.oppositePane()
	var cmd tea.Cmd
	if isDir {
		cmd = m.openPaneLocation(opp, ProvLocal, "local", tgt.path, "first")
	} else {
		parent := dirName(tgt.path)
		if parent == "" {
			parent = tgt.path
		}
		cmd = m.openPaneLocation(opp, ProvLocal, "local", parent, tgt.path)
	}
	m.setStatus("リンク先を反対側に開いた: "+tgt.path, false)
	if toOpp {
		t := m.activeTab()
		t.Active = 1 - t.Active
		return tea.Batch(cmd, m.ensurePreview())
	}
	return cmd
}

// attachLnkToPreview は .lnk のプレビューにリンク先を出す
func attachLnkToPreview(p *preview, b []byte, lnkDir string) {
	li, err := parseLnk(b, lnkDir)
	if err != nil {
		return
	}
	switch {
	case li.Special:
		p.info += " · 特殊フォルダへのショートカット"
		return
	case li.Target == "":
		return
	}
	p.info += " · → " + li.Target
	lp, ok, why := lnkTargetLocal(li.Target)
	if !ok {
		p.note = why
		return
	}
	fi, err := os.Stat(filepath.FromSlash(lp))
	switch {
	case err != nil:
		p.note = "リンク先が無い: " + li.Target
	case fi.IsDir():
		p.note = "フォルダへのショートカット (Enter でリンク先へ移る。:LinkToOpp で反対側に開く)"
	default:
		p.note = "ファイルへのショートカット (Enter でリンク先のファイルを開く。:LinkToOpp で反対側にそのフォルダを開く)"
	}
	if li.Args != "" {
		p.note += "  引数: " + li.Args
	}
}
