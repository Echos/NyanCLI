package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
)

const folderConfigFileName = ".nyancli.toml"

type folderConfigSpec struct {
	HasSort      bool
	Sort         SortMode
	SortRaw      string
	HasPathMask  bool
	PathMask     string
	ShowHidden   *bool
	ShowSystem   *bool
	Inherit      *bool
	Handled      *bool
	ExeCommands  string
	HasExeCmd    bool
	Description  string
	HasDesc      bool
	LeafFile     string
	MatchedFiles []string
	Warnings     []string
}

func parseFolderTOMLFile(path string) (folderConfigSpec, error) {
	b, err := os.ReadFile(filepath.FromSlash(path))
	if err != nil {
		return folderConfigSpec{}, err
	}
	doc, err := parseTOML(string(b))
	if err != nil {
		return folderConfigSpec{}, err
	}
	var spec folderConfigSpec
	spec.LeafFile = filepath.ToSlash(path)

	applyTable := func(tbl map[string]any) {
		if tbl == nil {
			return
		}
		if v, ok := tbl["inherit"]; ok {
			if bv, ok2 := v.(bool); ok2 {
				spec.Inherit = &bv
			}
		}
		if v, ok := tbl["sort"]; ok {
			if s, ok2 := v.(string); ok2 && strings.TrimSpace(s) != "" {
				spec.HasSort = true
				spec.SortRaw = strings.TrimSpace(s)
				spec.Sort = parseSortMode(s)
			}
		}
		if v, ok := tbl["path_mask"]; ok {
			if s, ok2 := v.(string); ok2 {
				spec.HasPathMask = true
				spec.PathMask = s
			}
		}
		if v, ok := tbl["show_hidden"]; ok {
			if bv, ok2 := v.(bool); ok2 {
				bCopy := bv
				spec.ShowHidden = &bCopy
			}
		}
		if v, ok := tbl["show_system"]; ok {
			if bv, ok2 := v.(bool); ok2 {
				bCopy := bv
				spec.ShowSystem = &bCopy
			}
		}
		if v, ok := tbl["handled"]; ok {
			if bv, ok2 := v.(bool); ok2 {
				bCopy := bv
				spec.Handled = &bCopy
			}
		}
		if v, ok := tbl["exe_commands"]; ok {
			if s, ok2 := v.(string); ok2 {
				spec.HasExeCmd = true
				spec.ExeCommands = s
			}
		}
		if v, ok := tbl["description"]; ok {
			if s, ok2 := v.(string); ok2 {
				spec.HasDesc = true
				spec.Description = s
			}
		}
	}

	applyTable(doc.Tables[""])
	applyTable(doc.Tables["folder"])
	return spec, nil
}

// resolveFolderConfigChain は dir から親ディレクトリ方向へ .nyancli.toml のみを辿り、有効設定を合成する。
// NyanFi の .nyanfi は一切読まない。
func resolveFolderConfigChain(dir string) (folderConfigSpec, bool) {
	if strings.TrimSpace(dir) == "" {
		return folderConfigSpec{}, false
	}
	cur := filepath.Clean(filepath.FromSlash(dir))
	var chain []folderConfigSpec
	var warnings []string

	for {
		cfgPath := filepath.Join(cur, folderConfigFileName)
		// クラウドの同期フォルダの中は探さない (Box Drive では無いファイルの Stat にも 1 秒ほどかかり、画面が止まるため。cloud.go)
		if info, err := statUnlessCloud(cfgPath, cur); err == nil && !info.IsDir() {
			sp, err := parseFolderTOMLFile(filepath.ToSlash(cfgPath))
			if err != nil {
				warnings = append(warnings, fmt.Sprintf("%s 読込失敗: %v", filepath.ToSlash(cfgPath), err))
			} else {
				chain = append(chain, sp)
				if sp.Inherit != nil && !*sp.Inherit {
					break
				}
			}
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}

	if len(chain) == 0 {
		if len(warnings) > 0 {
			return folderConfigSpec{Warnings: warnings}, false
		}
		return folderConfigSpec{}, false
	}

	// 祖先 -> 子孫の順で上書き適用する
	var merged folderConfigSpec
	merged.Warnings = warnings
	for i := len(chain) - 1; i >= 0; i-- {
		c := chain[i]
		merged.MatchedFiles = append(merged.MatchedFiles, c.LeafFile)
		merged.LeafFile = c.LeafFile
		if c.HasSort {
			merged.HasSort = true
			merged.Sort = c.Sort
			merged.SortRaw = c.SortRaw
		}
		if c.HasPathMask {
			merged.HasPathMask = true
			merged.PathMask = c.PathMask
		}
		if c.ShowHidden != nil {
			b := *c.ShowHidden
			merged.ShowHidden = &b
		}
		if c.ShowSystem != nil {
			b := *c.ShowSystem
			merged.ShowSystem = &b
		}
		if c.Inherit != nil {
			b := *c.Inherit
			merged.Inherit = &b
		}
		if c.Handled != nil {
			b := *c.Handled
			merged.Handled = &b
		}
		if c.HasExeCmd {
			merged.HasExeCmd = true
			merged.ExeCommands = c.ExeCommands
		}
		if c.HasDesc {
			merged.HasDesc = true
			merged.Description = c.Description
		}
	}
	return merged, true
}

func (m *model) applyFolderConfigForPane(p *PaneState, runExe bool) tea.Cmd {
	if p == nil {
		return nil
	}
	if p.FolderCfgApplied {
		p.Sort = p.FolderBaseSort
		p.ShowHidden = p.FolderBaseHidden
		p.ShowSystem = p.FolderBaseSystem
		p.FolderCfgApplied = false
		p.FolderCfgPath = ""
		p.FolderCfgHandled = false
	}
	if p.Kind != ProvLocal || p.Dir == "" {
		return nil
	}
	eff, ok := resolveFolderConfigChain(p.Dir)
	if len(eff.Warnings) > 0 {
		m.setStatus(strings.Join(eff.Warnings, "; "), true)
	}
	if !ok {
		return nil
	}
	p.FolderBaseSort = p.Sort
	p.FolderBaseHidden = p.ShowHidden
	p.FolderBaseSystem = p.ShowSystem
	p.FolderCfgApplied = true
	p.FolderCfgPath = eff.LeafFile
	if eff.Handled != nil {
		p.FolderCfgHandled = *eff.Handled
	}

	if eff.HasSort {
		p.Sort = eff.Sort
	}
	if eff.HasPathMask {
		p.PathMask = eff.PathMask
	}
	if eff.ShowHidden != nil {
		p.ShowHidden = *eff.ShowHidden
	}
	if eff.ShowSystem != nil {
		p.ShowSystem = *eff.ShowSystem
	}
	if runExe && eff.HasExeCmd && strings.TrimSpace(eff.ExeCommands) != "" && p == m.activePane() {
		if !m.appCfg.General.FolderCommands {
			m.setStatus(eff.LeafFile+" の exe_commands は実行していない (設定 [general] folder_commands = true で実行する)", false)
			return nil
		}
		return m.runExeCommands(eff.ExeCommands, eff.LeafFile, nil)
	}
	return nil
}

// --- DotNyanDlg (.nyancli.toml 編集ダイアログ) ---

type dotNyanDlgState struct {
	Dir         string
	Path        string
	Inherit     bool
	Sort        string // "" = 変更なし, else name_natural/mtime_desc/...
	PathMask    string
	ShowHidden  *bool
	ShowSystem  *bool
	Handled     bool
	ExeCommands string
	Description string
	Sel         int
	Editing     bool
	ErrMsg      string
}

func (m *model) openDotNyanDlg() tea.Cmd {
	ap := m.activePane()
	if ap == nil || ap.Kind != ProvLocal || ap.Dir == "" {
		m.setStatus("フォルダ別設定 (.nyancli.toml) はローカルフォルダでのみ編集できる", true)
		return nil
	}
	cfgPath := filepath.ToSlash(filepath.Join(filepath.FromSlash(ap.Dir), folderConfigFileName))
	st := &dotNyanDlgState{
		Dir:     ap.Dir,
		Path:    cfgPath,
		Inherit: true,
	}
	if fileExists(filepath.FromSlash(cfgPath)) {
		if sp, err := parseFolderTOMLFile(cfgPath); err == nil {
			if sp.Inherit != nil {
				st.Inherit = *sp.Inherit
			}
			if sp.HasSort {
				st.Sort = sp.SortRaw
			}
			st.PathMask = sp.PathMask
			st.ShowHidden = sp.ShowHidden
			st.ShowSystem = sp.ShowSystem
			if sp.Handled != nil {
				st.Handled = *sp.Handled
			}
			st.ExeCommands = sp.ExeCommands
			st.Description = sp.Description
		} else {
			st.ErrMsg = "既存ファイル読込警告: " + err.Error()
		}
	}
	m.ov = overlayState{
		kind:    ovDotNyan,
		title:   "フォルダ別設定 (.nyancli.toml): " + ap.Dir,
		dotNyan: st,
	}
	return nil
}

func triBoolLabel(pb *bool) string {
	if pb == nil {
		return "(親/既定を引き継ぐ)"
	}
	if *pb {
		return "true"
	}
	return "false"
}

func cycleTriBool(pb **bool) {
	if *pb == nil {
		b := true
		*pb = &b
	} else if **pb {
		b := false
		*pb = &b
	} else {
		*pb = nil
	}
}

func renderDotNyanTOML(st *dotNyanDlgState) string {
	var sb strings.Builder
	sb.WriteString("# nyancli フォルダ別設定 (.nyancli.toml)\n")
	sb.WriteString(fmt.Sprintf("inherit = %v\n", st.Inherit))
	if strings.TrimSpace(st.Sort) != "" {
		sb.WriteString(fmt.Sprintf("sort = %s\n", tomlQuote(strings.TrimSpace(st.Sort))))
	}
	if strings.TrimSpace(st.PathMask) != "" {
		sb.WriteString(fmt.Sprintf("path_mask = %s\n", tomlQuote(strings.TrimSpace(st.PathMask))))
	}
	if st.ShowHidden != nil {
		sb.WriteString(fmt.Sprintf("show_hidden = %v\n", *st.ShowHidden))
	}
	if st.ShowSystem != nil {
		sb.WriteString(fmt.Sprintf("show_system = %v\n", *st.ShowSystem))
	}
	if st.Handled {
		sb.WriteString("handled = true\n")
	}
	if strings.TrimSpace(st.ExeCommands) != "" {
		sb.WriteString(fmt.Sprintf("exe_commands = %s\n", tomlQuote(strings.TrimSpace(st.ExeCommands))))
	}
	if strings.TrimSpace(st.Description) != "" {
		sb.WriteString(fmt.Sprintf("description = %s\n", tomlQuote(strings.TrimSpace(st.Description))))
	}
	return sb.String()
}

func (m *model) handleDotNyanKey(k tea.KeyMsg, key string) tea.Cmd {
	st := m.ov.dotNyan
	if st == nil {
		m.ov = overlayState{}
		return nil
	}
	const fieldCount = 8
	if st.Editing {
		switch key {
		case "esc":
			st.Editing = false
			return nil
		case "enter":
			val := strings.TrimSpace(m.ov.input.Value())
			st.Editing = false
			switch st.Sel {
			case 2:
				st.PathMask = val
			case 6:
				st.ExeCommands = val
			case 7:
				st.Description = val
			}
			return nil
		}
		var c tea.Cmd
		m.ov.input, c = m.ov.input.Update(k)
		return c
	}

	switch key {
	case "esc", "q":
		m.ov = overlayState{}
		return nil
	case "up", "k", "ctrl+p":
		st.Sel = (st.Sel - 1 + fieldCount) % fieldCount
		return nil
	case "down", "j", "ctrl+n":
		st.Sel = (st.Sel + 1) % fieldCount
		return nil
	case " ", "space", "enter", "e":
		switch st.Sel {
		case 0:
			st.Inherit = !st.Inherit
		case 1:
			opts := append([]string{""}, func() []string {
				var out []string
				for _, c := range sortModeChoices {
					out = append(out, c.Value)
				}
				return out
			}()...)
			idx := 0
			for i, o := range opts {
				if o == st.Sort {
					idx = (i + 1) % len(opts)
					break
				}
			}
			st.Sort = opts[idx]
		case 2:
			st.Editing = true
			m.ov.input = newOverlayInput("path_mask = ", "例: *.go;!*.bak", st.PathMask)
			return textinput.Blink
		case 3:
			cycleTriBool(&st.ShowHidden)
		case 4:
			cycleTriBool(&st.ShowSystem)
		case 5:
			st.Handled = !st.Handled
		case 6:
			st.Editing = true
			m.ov.input = newOverlayInput("exe_commands = ", "例: Echo entered", st.ExeCommands)
			return textinput.Blink
		case 7:
			st.Editing = true
			m.ov.input = newOverlayInput("description = ", "フォルダの説明", st.Description)
			return textinput.Blink
		}
		return nil
	case "ctrl+s", "s":
		native := filepath.FromSlash(st.Path)
		content := renderDotNyanTOML(st)
		if err := writeAtomicTextFile(native, content); err != nil {
			st.ErrMsg = "保存失敗: " + err.Error()
			return nil
		}
		markFileHiddenIfWindows(native)
		m.ov = overlayState{}
		ap := m.activePane()
		cmd := m.applyFolderConfigForPane(ap, false)
		m.setStatus(".nyancli.toml を保存した: "+st.Path, false)
		if ap != nil && ap.Kind == ProvLocal {
			return tea.Batch(cmd, m.loadPaneDir(ap, ""))
		}
		return cmd
	case "d":
		native := filepath.FromSlash(st.Path)
		if fileExists(native) {
			if err := os.Remove(native); err != nil {
				st.ErrMsg = "削除失敗: " + err.Error()
				return nil
			}
			m.ov = overlayState{}
			ap := m.activePane()
			_ = m.applyFolderConfigForPane(ap, false)
			m.setStatus(".nyancli.toml を削除した: "+st.Path, false)
			if ap != nil && ap.Kind == ProvLocal {
				return m.loadPaneDir(ap, "")
			}
			return nil
		}
		st.ErrMsg = "まだ .nyancli.toml ファイルが存在しない"
		return nil
	}
	return nil
}

func ifEmptyStr(s, fallback string) string {
	if strings.TrimSpace(s) == "" {
		return fallback
	}
	return s
}

func (m *model) renderDotNyanOverlay(innerW int) []string {
	st := m.ov.dotNyan
	if st == nil {
		return nil
	}
	sortDisp := ifEmptyStr(st.Sort, "(親/既定を引き継ぐ)")
	rows := [][2]string{
		{"inherit", strconv.FormatBool(st.Inherit) + "  (親フォルダの .nyancli.toml を引き継ぐ)"},
		{"sort", sortDisp},
		{"path_mask", ifEmptyStr(st.PathMask, "(なし)")},
		{"show_hidden", triBoolLabel(st.ShowHidden)},
		{"show_system", triBoolLabel(st.ShowSystem)},
		{"handled", strconv.FormatBool(st.Handled) + "  (OnCurChange イベントを抑止)"},
		{"exe_commands", ifEmptyStr(st.ExeCommands, "(なし)")},
		{"description", ifEmptyStr(st.Description, "(なし)")},
	}
	var lines []string
	lines = append(lines, stSub.Render(fit(" 対象: "+st.Path+"  (NyanFi の .nyanfi は参照しません)", innerW)))
	if st.ErrMsg != "" {
		lines = append(lines, stErr.Render(fit(" ! "+st.ErrMsg, innerW)))
	}
	lines = append(lines, "")
	for i, r := range rows {
		line := fmt.Sprintf("  %-14s = %s", r[0], r[1])
		if i == st.Sel {
			lines = append(lines, stKey.Render(fit("> "+line[2:], innerW)))
		} else {
			lines = append(lines, fit(line, innerW))
		}
	}
	if st.Editing {
		lines = append(lines, "", m.ov.input.View(), stSub.Render(fit(" Enter: 確定   Esc: キャンセル", innerW)))
	} else {
		lines = append(lines, "", stSub.Render(fit(" Space/Enter: 変更・編集   Ctrl+S/s: 保存＆再読込   d: ファイル削除   Esc/q: 閉じる", innerW)))
	}
	return lines
}

// compile-time helper ensuring sort import stays used if sorted output needed later
var _ = sort.StringsAreSorted
