package main

import (
	"fmt"
	"sort"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

type optSubMode int

const (
	optSubNone optSubMode = iota
	optSubFilter
	optSubEditScalar
	optSubEditMulti
	optSubPickEnum
	optSubEditKeyCmd
	optSubAddKey
)

type optionDlgState struct {
	catIdx          int
	keyMode         Mode
	sub             optSubMode
	subSel          int
	multiChecks     map[string]bool
	multiOrder      []string
	editingSpecIdx  int
	editingKeyCanon string
	errMsg          string

	draft     *AppConfig
	nonLocal  *AppConfig
	localKeys map[Mode]map[string]string
	patch     localConfigPatch
}

func cloneAppConfigForDraft(src *AppConfig) *AppConfig {
	if src == nil {
		return defaultAppConfig()
	}
	cp := *src
	cp.General.ProtectDirs = append([]string(nil), src.General.ProtectDirs...)
	cp.Layout.ListColumns = append([]string(nil), src.Layout.ListColumns...)
	cp.Preview.VideoFields = append([]string(nil), src.Preview.VideoFields...)
	cp.External.TextEditorArgs = append([]string(nil), src.External.TextEditorArgs...)
	if src.External.TextEditorTerminal != nil {
		b := *src.External.TextEditorTerminal
		cp.External.TextEditorTerminal = &b
	}
	cp.RegDirs = append([]RegDirEntry(nil), src.RegDirs...)
	cp.ExtTools = append([]ExtToolEntry(nil), src.ExtTools...)
	cp.Masks = append([]PathMaskEntry(nil), src.Masks...)
	if src.Keys != nil {
		cp.Keys = src.Keys.Clone()
	} else {
		cp.Keys = defaultKeyMap()
	}
	cp.Sources = make(map[string]string, len(src.Sources))
	for k, v := range src.Sources {
		cp.Sources[k] = v
	}
	if src.ColorOverrides != nil {
		cp.ColorOverrides = make(map[string]string, len(src.ColorOverrides))
		for k, v := range src.ColorOverrides {
			cp.ColorOverrides[k] = v
		}
	}
	cp.Loaded = append([]string(nil), src.Loaded...)
	return &cp
}

// loadAppConfigWithoutLocal は local 層を除いた設定値を読み込む (「既定に戻す」用)。
func loadAppConfigWithoutLocal(root, explicitPath string) *AppConfig {
	cfg, _ := loadAppConfigWithSkipLocal(root, explicitPath, true)
	return cfg
}

func (m *model) openOptionDlg(param string) tea.Cmd {
	localPath := localConfigPath(m.cfg.Root)
	draft := cloneAppConfigForDraft(m.appCfg)
	nonLocal := loadAppConfigWithoutLocal(m.cfg.Root, m.cfg.ConfigPath)
	localKeys := loadLocalKeyTable(localPath)

	catIdx := 0
	p := strings.ToUpper(strings.TrimSpace(param))
	switch {
	case p == "DS" || p == "IV":
		catIdx = 1
	case p == "PRV" || p == "VIDEO":
		catIdx = 2
	case p == "XT" || p == "ED":
		catIdx = 3
	case p == "EV":
		catIdx = 4
	case p == "KY":
		catIdx = 5
	}

	m.ov = overlayState{
		kind:  ovOptionDlg,
		title: "設定 (OptionDlg) -> 保存先: state/nyancli.local.toml",
		input: newOverlayInput("/", "設定名・説明・キーで絞り込み...", ""),
		opt: &optionDlgState{
			catIdx:    catIdx,
			keyMode:   m.mode,
			draft:     draft,
			nonLocal:  nonLocal,
			localKeys: localKeys,
			patch: localConfigPatch{
				SetScalars: map[string]string{},
				DelScalars: map[string]bool{},
				SetKeys:    map[Mode]map[string]string{},
				DelKeys:    map[Mode]map[string]bool{},
			},
		},
	}
	m.ov.input.Blur()
	m.refreshOptionDlgItems()
	return nil
}

func (m *model) refreshOptionDlgItems() {
	st := m.ov.opt
	if st == nil {
		return
	}
	prevPayload := ""
	if m.ov.sel >= 0 && m.ov.sel < len(m.ov.items) {
		prevPayload = fmt.Sprint(m.ov.items[m.ov.sel].Payload)
	}
	q := strings.ToLower(strings.TrimSpace(m.ov.filter))
	cat := optionCategories[st.catIdx]
	var items []choiceItem

	if cat == "キー割り当て" {
		entries := st.draft.Keys.Entries(st.keyMode, m.reg)
		localSet := st.localKeys[st.keyMode]
		for _, e := range entries {
			if q != "" && !strings.Contains(strings.ToLower(e.Canon+" "+e.Cmd+" "+e.Desc), q) {
				continue
			}
			srcTag := "既定/共通"
			if localSet != nil {
				if _, ok := localSet[e.Canon]; ok {
					srcTag = "local"
				}
			}
			if st.patch.SetKeys[st.keyMode] != nil {
				if _, ok := st.patch.SetKeys[st.keyMode][e.Canon]; ok {
					srcTag = "local*"
				}
			}
			sub := e.Desc
			if sub == "" {
				sub = e.Cmd
			}
			items = append(items, choiceItem{
				Shortcut: e.Canon,
				Label:    e.Cmd,
				Sub:      sub,
				Tag:      srcTag,
				Payload:  "key:" + e.Canon,
			})
		}
		// 明示的に "" で無効化されている local キーも表示して復元しやすくする
		var disabled []string
		for k, v := range localSet {
			if strings.TrimSpace(v) == "" || strings.TrimSpace(v) == "-" {
				disabled = append(disabled, k)
			}
		}
		for k, v := range st.patch.SetKeys[st.keyMode] {
			if (strings.TrimSpace(v) == "" || strings.TrimSpace(v) == "-") && (localSet == nil || localSet[k] != v) {
				disabled = append(disabled, k)
			}
		}
		sort.Strings(disabled)
		seenDisabled := map[string]bool{}
		for _, k := range disabled {
			if seenDisabled[k] {
				continue
			}
			seenDisabled[k] = true
			if st.patch.DelKeys[st.keyMode] != nil && st.patch.DelKeys[st.keyMode][k] {
				continue
			}
			if st.patch.SetKeys[st.keyMode] != nil {
				if v, ok := st.patch.SetKeys[st.keyMode][k]; ok && strings.TrimSpace(v) != "" && strings.TrimSpace(v) != "-" {
					continue
				}
			}
			if q != "" && !strings.Contains(strings.ToLower(k+" 無効"), q) {
				continue
			}
			items = append(items, choiceItem{
				Shortcut: k,
				Label:    "(無効化中)",
				Sub:      "u / BkSp で元に戻す",
				Tag:      "local",
				Payload:  "key:" + k,
			})
		}
	} else {
		for idx, sp := range optionSchemas {
			if sp.Category != cat {
				continue
			}
			valStr := sp.formatValue(st.draft)
			hay := strings.ToLower(sp.ID() + " " + sp.Label + " " + sp.Desc + " " + valStr)
			if q != "" && !strings.Contains(hay, q) {
				continue
			}
			src := sourceBadge(st.draft.Sources[sp.ID()])
			if st.patch.SetScalars[sp.ID()] != "" {
				src = "local*"
			} else if st.patch.DelScalars[sp.ID()] {
				src = sourceBadge(st.nonLocal.Sources[sp.ID()]) + "*"
			}
			items = append(items, choiceItem{
				Label:   fmt.Sprintf("%-22s = %s", sp.Key, valStr),
				Sub:     sp.Label + " — " + sp.Desc,
				Tag:     src,
				Payload: idx,
			})
		}
	}

	m.ov.items = items
	m.ov.sel = 0
	m.ov.off = 0
	if prevPayload != "" {
		for i, it := range items {
			if fmt.Sprint(it.Payload) == prevPayload {
				m.ov.sel = i
				break
			}
		}
	}
}

func (s *optionDlgState) hasPendingChanges() bool {
	if len(s.patch.SetScalars) > 0 || len(s.patch.DelScalars) > 0 {
		return true
	}
	for _, m := range s.patch.SetKeys {
		if len(m) > 0 {
			return true
		}
	}
	for _, m := range s.patch.DelKeys {
		if len(m) > 0 {
			return true
		}
	}
	return false
}

func (s *optionDlgState) markSetScalar(sp optionSpec, tomlLit string) {
	id := sp.ID()
	delete(s.patch.DelScalars, id)
	s.patch.SetScalars[id] = tomlLit
	s.draft.Sources[id] = "local"
}

func (s *optionDlgState) resetScalar(sp optionSpec) {
	id := sp.ID()
	delete(s.patch.SetScalars, id)
	s.patch.DelScalars[id] = true
	switch sp.Kind {
	case optBool:
		*sp.getBool(s.draft) = *sp.getBool(s.nonLocal)
	case optInt:
		*sp.getInt(s.draft) = *sp.getInt(s.nonLocal)
	case optStr, optEnum, optDuration:
		*sp.getStr(s.draft) = *sp.getStr(s.nonLocal)
	case optStrList, optMultiSet:
		*sp.getSlice(s.draft) = append([]string(nil), (*sp.getSlice(s.nonLocal))...)
	case optTriBool:
		pb := *sp.getTriBool(s.nonLocal)
		if pb == nil {
			*sp.getTriBool(s.draft) = nil
		} else {
			bv := *pb
			*sp.getTriBool(s.draft) = &bv
		}
	}
	src := s.nonLocal.Sources[id]
	if src == "" {
		src = "default"
	}
	s.draft.Sources[id] = src
}

func (s *optionDlgState) selectedSpec(items []choiceItem, sel int) (optionSpec, int, bool) {
	if sel < 0 || sel >= len(items) {
		return optionSpec{}, -1, false
	}
	idx, ok := items[sel].Payload.(int)
	if !ok || idx < 0 || idx >= len(optionSchemas) {
		return optionSpec{}, -1, false
	}
	return optionSchemas[idx], idx, true
}

func (m *model) handleOptionDlgKey(k tea.KeyMsg, key string) tea.Cmd {
	st := m.ov.opt
	if st == nil {
		m.ov = overlayState{}
		return nil
	}

	switch st.sub {
	case optSubFilter:
		return m.handleOptionFilterKey(k, key)
	case optSubEditScalar:
		return m.handleOptionEditScalarKey(k, key)
	case optSubEditMulti:
		return m.handleOptionMultiKey(key)
	case optSubPickEnum:
		return m.handleOptionEnumKey(key)
	case optSubEditKeyCmd:
		return m.handleOptionEditKeyCmdKey(k, key)
	case optSubAddKey:
		return m.handleOptionAddKeyKey(k, key)
	}

	switch key {
	case "esc", "q":
		m.ov = overlayState{}
		return nil
	case "ctrl+s", "s", "w":
		return m.commitOptionDlg()
	case "ctrl+e":
		m.ov = overlayState{}
		return m.editIniFileCmd("")
	case "/":
		st.sub = optSubFilter
		st.errMsg = ""
		m.ov.input = newOverlayInput("/", "絞り込み...", m.ov.filter)
		return textinput.Blink
	case "tab", "right", "l":
		st.catIdx = (st.catIdx + 1) % len(optionCategories)
		st.errMsg = ""
		m.refreshOptionDlgItems()
		return nil
	case "shift+tab", "left", "h":
		st.catIdx = (st.catIdx - 1 + len(optionCategories)) % len(optionCategories)
		st.errMsg = ""
		m.refreshOptionDlgItems()
		return nil
	case "1", "2", "3", "4", "5", "6":
		idx := int(key[0] - '1')
		if idx >= 0 && idx < len(optionCategories) {
			st.catIdx = idx
			st.errMsg = ""
			m.refreshOptionDlgItems()
		}
		return nil
	case "up", "k", "ctrl+p":
		m.moveHelpSel(-1)
		return nil
	case "down", "j", "ctrl+n":
		m.moveHelpSel(1)
		return nil
	case "pgup", "ctrl+u":
		m.moveHelpSel(-10)
		return nil
	case "pgdn", "ctrl+d":
		m.moveHelpSel(10)
		return nil
	case "home":
		m.moveHelpSel(-len(m.ov.items))
		return nil
	case "end", "shift+g":
		m.moveHelpSel(len(m.ov.items))
		return nil
	}

	if optionCategories[st.catIdx] == "キー割り当て" {
		return m.handleOptionKeyTabAction(key)
	}

	sp, idx, ok := st.selectedSpec(m.ov.items, m.ov.sel)
	if !ok {
		return nil
	}
	st.errMsg = ""

	switch key {
	case "u", "backspace", "bksp":
		st.resetScalar(sp)
		m.refreshOptionDlgItems()
		return nil
	case " ", "space":
		switch sp.Kind {
		case optBool:
			val := !*sp.getBool(st.draft)
			*sp.getBool(st.draft) = val
			if val {
				st.markSetScalar(sp, "true")
			} else {
				st.markSetScalar(sp, "false")
			}
			m.refreshOptionDlgItems()
			return nil
		case optTriBool:
			cur := *sp.getTriBool(st.draft)
			if cur == nil {
				b := true
				*sp.getTriBool(st.draft) = &b
				st.markSetScalar(sp, "true")
			} else if *cur {
				b := false
				*sp.getTriBool(st.draft) = &b
				st.markSetScalar(sp, "false")
			} else {
				*sp.getTriBool(st.draft) = nil
				delete(st.patch.SetScalars, sp.ID())
				st.patch.DelScalars[sp.ID()] = true
				st.draft.Sources[sp.ID()] = sourceBadge(st.nonLocal.Sources[sp.ID()])
			}
			m.refreshOptionDlgItems()
			return nil
		case optEnum:
			if len(sp.Choices) > 0 {
				cur := *sp.getStr(st.draft)
				nextIdx := 0
				for i, ch := range sp.Choices {
					if ch.Value == cur {
						nextIdx = (i + 1) % len(sp.Choices)
						break
					}
				}
				nv := sp.Choices[nextIdx].Value
				*sp.getStr(st.draft) = nv
				st.markSetScalar(sp, tomlQuote(nv))
				m.refreshOptionDlgItems()
			}
			return nil
		case optMultiSet:
			return m.beginOptionMultiEdit(idx)
		}
	case "enter", "e":
		switch sp.Kind {
		case optBool:
			val := !*sp.getBool(st.draft)
			*sp.getBool(st.draft) = val
			if val {
				st.markSetScalar(sp, "true")
			} else {
				st.markSetScalar(sp, "false")
			}
			m.refreshOptionDlgItems()
		case optTriBool:
			return m.handleOptionDlgKey(tea.KeyMsg{}, "space")
		case optEnum:
			st.sub = optSubPickEnum
			st.editingSpecIdx = idx
			st.subSel = 0
			cur := *sp.getStr(st.draft)
			for i, ch := range sp.Choices {
				if ch.Value == cur {
					st.subSel = i
					break
				}
			}
		case optMultiSet:
			return m.beginOptionMultiEdit(idx)
		default:
			st.sub = optSubEditScalar
			st.editingSpecIdx = idx
			m.ov.input = newOverlayInput(sp.Key+" = ", sp.Desc, sp.editInitialValue(st.draft))
			return textinput.Blink
		}
	}
	return nil
}

func (m *model) beginOptionMultiEdit(specIdx int) tea.Cmd {
	st := m.ov.opt
	sp := optionSchemas[specIdx]
	st.sub = optSubEditMulti
	st.editingSpecIdx = specIdx
	st.subSel = 0
	st.multiChecks = map[string]bool{}
	st.multiOrder = nil
	cur := *sp.getSlice(st.draft)
	for _, v := range cur {
		st.multiChecks[v] = true
		st.multiOrder = append(st.multiOrder, v)
	}
	return nil
}

func (m *model) handleOptionFilterKey(k tea.KeyMsg, key string) tea.Cmd {
	st := m.ov.opt
	switch key {
	case "esc":
		st.sub = optSubNone
		m.ov.filter = ""
		m.ov.input.Blur()
		m.refreshOptionDlgItems()
		return nil
	case "enter":
		st.sub = optSubNone
		m.ov.input.Blur()
		return nil
	}
	var cmd tea.Cmd
	m.ov.input, cmd = m.ov.input.Update(k)
	m.ov.filter = m.ov.input.Value()
	m.refreshOptionDlgItems()
	return cmd
}

func (m *model) handleOptionEditScalarKey(k tea.KeyMsg, key string) tea.Cmd {
	st := m.ov.opt
	sp := optionSchemas[st.editingSpecIdx]
	switch key {
	case "esc":
		st.sub = optSubNone
		st.errMsg = ""
		return nil
	case "enter":
		tomlLit, clearLocal, err := sp.parseAndSetInput(st.draft, m.ov.input.Value())
		if err != nil {
			st.errMsg = err.Error()
			return nil
		}
		if clearLocal {
			st.resetScalar(sp)
		} else {
			st.markSetScalar(sp, tomlLit)
		}
		st.sub = optSubNone
		st.errMsg = ""
		m.refreshOptionDlgItems()
		return nil
	}
	var cmd tea.Cmd
	m.ov.input, cmd = m.ov.input.Update(k)
	return cmd
}

func (m *model) handleOptionMultiKey(key string) tea.Cmd {
	st := m.ov.opt
	sp := optionSchemas[st.editingSpecIdx]
	switch key {
	case "esc":
		st.sub = optSubNone
		return nil
	case "up", "k":
		if st.subSel > 0 {
			st.subSel--
		}
		return nil
	case "down", "j":
		if st.subSel < len(sp.Choices)-1 {
			st.subSel++
		}
		return nil
	case " ", "space":
		if st.subSel >= 0 && st.subSel < len(sp.Choices) {
			val := sp.Choices[st.subSel].Value
			if st.multiChecks[val] {
				delete(st.multiChecks, val)
			} else {
				st.multiChecks[val] = true
			}
		}
		return nil
	case "enter":
		// 定義順と既存の選択を保ちつつ確定
		var next []string
		for _, ch := range sp.Choices {
			if st.multiChecks[ch.Value] {
				next = append(next, ch.Value)
			}
		}
		*sp.getSlice(st.draft) = next
		st.markSetScalar(sp, formatTOMLStrArray(next))
		st.sub = optSubNone
		m.refreshOptionDlgItems()
		return nil
	}
	return nil
}

func (m *model) handleOptionEnumKey(key string) tea.Cmd {
	st := m.ov.opt
	sp := optionSchemas[st.editingSpecIdx]
	switch key {
	case "esc":
		st.sub = optSubNone
		return nil
	case "up", "k":
		if st.subSel > 0 {
			st.subSel--
		}
		return nil
	case "down", "j":
		if st.subSel < len(sp.Choices)-1 {
			st.subSel++
		}
		return nil
	case "enter":
		if st.subSel >= 0 && st.subSel < len(sp.Choices) {
			val := sp.Choices[st.subSel].Value
			*sp.getStr(st.draft) = val
			st.markSetScalar(sp, tomlQuote(val))
		}
		st.sub = optSubNone
		m.refreshOptionDlgItems()
		return nil
	}
	return nil
}

func (m *model) handleOptionKeyTabAction(key string) tea.Cmd {
	st := m.ov.opt
	modes := []Mode{ModeFiler, ModeIncSearch, ModeTextViewer, ModeImageViewer, ModeLogTask}
	cycleMode := func(delta int) {
		for i, md := range modes {
			if md == st.keyMode {
				st.keyMode = modes[(i+delta+len(modes))%len(modes)]
				return
			}
		}
		st.keyMode = ModeFiler
	}

	switch key {
	case "m", "]":
		cycleMode(1)
		m.refreshOptionDlgItems()
		return nil
	case "[":
		cycleMode(-1)
		m.refreshOptionDlgItems()
		return nil
	case "a":
		st.sub = optSubAddKey
		st.errMsg = ""
		m.ov.focus2 = false
		m.ov.input = newOverlayInput("キー: ", "例: Alt+V, Ctrl+W~t, SELECT+Space", "")
		m.ov.input2 = newOverlayInput("コマンド: ", "例: OptionDlg, Copy _CC, PlayVideoInPane", "")
		m.ov.input2.Blur()
		return textinput.Blink
	}

	if m.ov.sel < 0 || m.ov.sel >= len(m.ov.items) {
		return nil
	}
	payload := fmt.Sprint(m.ov.items[m.ov.sel].Payload)
	if !strings.HasPrefix(payload, "key:") {
		return nil
	}
	canon := strings.TrimPrefix(payload, "key:")

	switch key {
	case "enter", "e":
		curCmd := m.ov.items[m.ov.sel].Label
		if curCmd == "(無効化中)" {
			curCmd = ""
		}
		st.sub = optSubEditKeyCmd
		st.editingKeyCanon = canon
		st.errMsg = ""
		m.ov.input = newOverlayInput(canon+" = ", "コマンド名 (空または - で無効化)", curCmd)
		return textinput.Blink
	case "d", "delete":
		st.setDraftKeyBinding(st.keyMode, canon, "")
		m.refreshOptionDlgItems()
		return nil
	case "u", "backspace", "bksp":
		st.resetDraftKeyBinding(st.keyMode, canon)
		m.refreshOptionDlgItems()
		return nil
	}
	return nil
}

func (s *optionDlgState) setDraftKeyBinding(md Mode, canon, rawCmd string) {
	if s.patch.SetKeys[md] == nil {
		s.patch.SetKeys[md] = map[string]string{}
	}
	if s.patch.DelKeys[md] != nil {
		delete(s.patch.DelKeys[md], canon)
	}
	_ = s.draft.Keys.Bind(md, canon, rawCmd)
	s.patch.SetKeys[md][canon] = rawCmd
}

func (s *optionDlgState) resetDraftKeyBinding(md Mode, canon string) {
	if s.patch.SetKeys[md] != nil {
		delete(s.patch.SetKeys[md], canon)
	}
	if s.patch.DelKeys[md] == nil {
		s.patch.DelKeys[md] = map[string]bool{}
	}
	s.patch.DelKeys[md][canon] = true
	// nonLocal の定義があれば復元、無ければ unbind
	_ = s.draft.Keys.Bind(md, canon, "")
	for _, e := range s.nonLocal.Keys.Entries(md, nil) {
		if e.Canon == canon {
			_ = s.draft.Keys.Bind(md, canon, e.Cmd)
			break
		}
	}
}

func (m *model) handleOptionEditKeyCmdKey(k tea.KeyMsg, key string) tea.Cmd {
	st := m.ov.opt
	switch key {
	case "esc":
		st.sub = optSubNone
		st.errMsg = ""
		return nil
	case "enter":
		rawCmd := strings.TrimSpace(m.ov.input.Value())
		if rawCmd != "" && rawCmd != "-" {
			if _, err := parseCmdPipeline(rawCmd); err != nil {
				st.errMsg = err.Error()
				return nil
			}
		} else {
			rawCmd = ""
		}
		st.setDraftKeyBinding(st.keyMode, st.editingKeyCanon, rawCmd)
		st.sub = optSubNone
		st.errMsg = ""
		m.refreshOptionDlgItems()
		return nil
	}
	var cmd tea.Cmd
	m.ov.input, cmd = m.ov.input.Update(k)
	return cmd
}

func (m *model) handleOptionAddKeyKey(k tea.KeyMsg, key string) tea.Cmd {
	st := m.ov.opt
	switch key {
	case "esc":
		st.sub = optSubNone
		st.errMsg = ""
		return nil
	case "tab":
		m.ov.focus2 = !m.ov.focus2
		if m.ov.focus2 {
			m.ov.input.Blur()
			m.ov.input2.Focus()
		} else {
			m.ov.input2.Blur()
			m.ov.input.Focus()
		}
		return textinput.Blink
	case "enter":
		if !m.ov.focus2 {
			m.ov.focus2 = true
			m.ov.input.Blur()
			m.ov.input2.Focus()
			return textinput.Blink
		}
		canon, err := normalizeConfigKeySpec(m.ov.input.Value())
		if err != nil {
			st.errMsg = err.Error()
			return nil
		}
		rawCmd := strings.TrimSpace(m.ov.input2.Value())
		if rawCmd == "" {
			st.errMsg = "コマンド名を入力してください"
			return nil
		}
		if _, err := parseCmdPipeline(rawCmd); err != nil {
			st.errMsg = err.Error()
			return nil
		}
		st.setDraftKeyBinding(st.keyMode, canon, rawCmd)
		st.sub = optSubNone
		st.errMsg = ""
		m.refreshOptionDlgItems()
		return nil
	}
	var cmd tea.Cmd
	if m.ov.focus2 {
		m.ov.input2, cmd = m.ov.input2.Update(k)
	} else {
		m.ov.input, cmd = m.ov.input.Update(k)
	}
	return cmd
}

func (m *model) commitOptionDlg() tea.Cmd {
	st := m.ov.opt
	if st == nil {
		m.ov = overlayState{}
		return nil
	}
	localPath := localConfigPath(m.cfg.Root)
	if err := saveLocalTOMLPatch(localPath, st.patch); err != nil {
		st.errMsg = "保存エラー: " + err.Error()
		return nil
	}
	m.ov = overlayState{}
	cmds := m.reloadAppConfig()
	m.setStatus("設定を保存し再読込した: "+filepathToSlashShort(localPath), false)
	return cmds
}

func filepathToSlashShort(p string) string {
	s := strings.ReplaceAll(p, "\\", "/")
	if idx := strings.Index(s, "/state/nyancli.local.toml"); idx >= 0 {
		return "state/nyancli.local.toml"
	}
	return s
}

func (m *model) renderOptionDlg(innerW, maxH int) []string {
	st := m.ov.opt
	if st == nil {
		return nil
	}
	var lines []string

	// タブバー
	var tabs []string
	for i, cat := range optionCategories {
		lbl := fmt.Sprintf(" %d:%s ", i+1, cat)
		if i == st.catIdx {
			tabs = append(tabs, stKey.Render("["+strings.TrimSpace(lbl)+"]"))
		} else {
			tabs = append(tabs, stSub.Render(lbl))
		}
	}
	lines = append(lines, fit(strings.Join(tabs, " "), innerW))

	if optionCategories[st.catIdx] == "キー割り当て" {
		modeLine := fmt.Sprintf(" モード [%s] (%s)   m / [ / ]: モード切替   a: 追加  e/Enter: 変更  d: 無効化  u: 戻す",
			st.keyMode.String(), modeHumanName(st.keyMode))
		lines = append(lines, stBold.Render(fit(modeLine, innerW)))
	}

	if st.sub == optSubFilter {
		lines = append(lines, m.ov.input.View())
	} else {
		filterText := "(/:絞り込み)"
		if m.ov.filter != "" {
			filterText = fmt.Sprintf("絞り込み: %q (/:編集)", m.ov.filter)
		}
		saveHint := "Ctrl+S / s: local保存 & 即時反映"
		if st.hasPendingChanges() {
			saveHint = stWait.Bold(true).Render("*未保存あり* Ctrl+S / s: 保存 & 反映")
		}
		lines = append(lines, fit(" "+stSub.Render(filterText)+"   "+saveHint, innerW))
	}

	if st.errMsg != "" {
		lines = append(lines, stErr.Render(fit(" ! "+st.errMsg, innerW)))
	}
	lines = append(lines, stSub.Render(strings.Repeat(g.Rule, innerW)))

	// サブエディタ表示
	switch st.sub {
	case optSubEditScalar:
		sp := optionSchemas[st.editingSpecIdx]
		lines = append(lines, stBold.Render(fit(" 編集 ["+sp.ID()+"] — "+sp.Label, innerW)))
		for _, seg := range hardWrap("説明: "+sp.Desc, max(8, innerW-2)) {
			lines = append(lines, stSub.Render(fit(" "+seg, innerW)))
		}
		lines = append(lines, m.ov.input.View())
		lines = append(lines, stSub.Render(fit(" Enter: 確定   Esc: キャンセル", innerW)))
		return lines
	case optSubEditKeyCmd:
		lines = append(lines, stBold.Render(fit(fmt.Sprintf(" キー編集 [%s] %s", st.keyMode.String(), st.editingKeyCanon), innerW)))
		lines = append(lines, m.ov.input.View())
		lines = append(lines, stSub.Render(fit(" Enter: 確定 (空/-で無効化)   Esc: キャンセル", innerW)))
		return lines
	case optSubAddKey:
		lines = append(lines, stBold.Render(fit(fmt.Sprintf(" キー割り当て追加 [%s]", st.keyMode.String()), innerW)))
		m.ov.input.Width = max(10, innerW-ansi.StringWidth(m.ov.input.Prompt)-4)
		m.ov.input2.Width = max(10, innerW-ansi.StringWidth(m.ov.input2.Prompt)-4)
		lines = append(lines, m.ov.input.View())
		lines = append(lines, m.ov.input2.View())
		lines = append(lines, stSub.Render(fit(" Tab: 入力欄切替   Enter: 次欄/追加   Esc: キャンセル", innerW)))
		return lines
	case optSubEditMulti:
		sp := optionSchemas[st.editingSpecIdx]
		lines = append(lines, stBold.Render(fit(" 複数選択 ["+sp.ID()+"] — "+sp.Label, innerW)))
		for i, ch := range sp.Choices {
			mark := "[ ]"
			if st.multiChecks[ch.Value] {
				mark = "[x]"
			}
			row := fmt.Sprintf("  %s %-14s %s", mark, ch.Value, ch.Label)
			if i == st.subSel {
				lines = append(lines, stKey.Render(fit(row, innerW)))
			} else {
				lines = append(lines, fit(row, innerW))
			}
		}
		lines = append(lines, stSub.Render(fit(" Space: オン/オフ   j/k: 移動   Enter: 確定   Esc: キャンセル", innerW)))
		return lines
	case optSubPickEnum:
		sp := optionSchemas[st.editingSpecIdx]
		lines = append(lines, stBold.Render(fit(" 選択 ["+sp.ID()+"] — "+sp.Label, innerW)))
		for i, ch := range sp.Choices {
			row := fmt.Sprintf("  %-14s %s", ch.Value, ch.Label)
			if i == st.subSel {
				lines = append(lines, stKey.Render(fit(row, innerW)))
			} else {
				lines = append(lines, fit(row, innerW))
			}
		}
		lines = append(lines, stSub.Render(fit(" j/k: 移動   Enter: 確定   Esc: キャンセル", innerW)))
		return lines
	}

	// 一覧の下に、選んでいる項目の詳細 (説明を折り返す)。低い画面では行を減らす
	detailN := 4
	if maxH < 24 {
		detailN = 2
	}
	reserved := len(lines) + 2 + detailN + 1
	maxShow := max(maxH-reserved, 4)
	rows := m.renderChoiceRows(innerW, maxShow)
	for len(rows) < maxShow {
		rows = append(rows, "")
	}
	lines = append(lines, rows...)
	lines = append(lines, stSub.Render(strings.Repeat(g.Rule, innerW)))
	detail := m.optionDetailLines(innerW, detailN)
	for len(detail) < detailN {
		detail = append(detail, "")
	}
	lines = append(lines, detail...)
	lines = append(lines, stSub.Render(fit(" Enter/Space: 編集・切替  u/BkSp: local上書解除  Ctrl+S/s: 保存  Ctrl+E: 設定ファイル直接編集  Esc: 閉じる", innerW)))
	return lines
}

func modeHumanName(m Mode) string {
	switch m {
	case ModeFiler:
		return "ファイラ"
	case ModeIncSearch:
		return "INCサーチ"
	case ModeTextViewer:
		return "テキストビューア"
	case ModeImageViewer:
		return "イメージビューア"
	case ModeLogTask:
		return "ログ・タスク"
	default:
		return m.String()
	}
}

// --- 設定の画面の行と詳細 ---
// 行は キー・値・出所・項目名 の列に分け、説明は一覧の下の詳細の欄に折り返して出す。

// optionColWidths は設定の行の列の幅 (キー・値・出所。残りが項目名)。狭いときは項目名の列を出さない (0)
func optionColWidths(w int) (keyW, valW, tagW, nameW int) {
	keyW, tagW = 24, 9
	if w < 90 {
		keyW = 20
	}
	rest := w - 2 - keyW - 1 - tagW - 1
	if w < 70 {
		return keyW, max(8, rest), tagW, 0
	}
	valW = max(12, min(48, rest*45/100))
	return keyW, valW, tagW, max(0, rest-valW-1)
}

// renderOptionRows は設定の画面の一覧の行 (from..end)
func (m *model) renderOptionRows(w, from, end int) []string {
	st := m.ov.opt
	keysTab := st != nil && optionCategories[st.catIdx] == "キー割り当て"
	keyW, valW, tagW, nameW := optionColWidths(w)
	if keysTab {
		keyW = 16
		valW = max(10, min(30, (w-2-keyW-1-tagW-1)*40/100))
		nameW = max(0, w-2-keyW-1-valW-1-tagW-1)
		if w < 70 {
			nameW = 0
			valW = max(8, w-2-keyW-1-tagW-1)
		}
	}
	// 出所の列は、見えている行の印 ([既定/共通] など) が切れない幅にする (広げた分は項目名・説明から取る)
	longestTag := 0
	for i := from; i < end; i++ {
		if tg := m.ov.items[i].Tag; tg != "" {
			longestTag = max(longestTag, ansi.StringWidth(tg)+2)
		}
	}
	if extra := min(longestTag, 14) - tagW; extra > 0 {
		tagW += extra
		if nameW > extra+8 {
			nameW -= extra
		} else {
			valW = max(8, valW-extra)
		}
	}
	// 値の列は、見えている行の値の長さまで縮め、残りを項目名に回す
	if nameW > 0 && st != nil {
		longest := 8
		for i := from; i < end; i++ {
			it := m.ov.items[i]
			v := it.Label
			if idx, ok := it.Payload.(int); ok && idx >= 0 && idx < len(optionSchemas) {
				v = optionSchemas[idx].formatValue(st.draft)
			}
			longest = max(longest, ansi.StringWidth(v))
		}
		if longest+2 < valW {
			nameW += valW - (longest + 2)
			valW = longest + 2
		}
	}
	var out []string
	for i := from; i < end; i++ {
		it := m.ov.items[i]
		if it.IsHeader {
			out = append(out, choiceHeader(it, w))
			continue
		}
		var key, val, name string
		if idx, ok := it.Payload.(int); ok && st != nil && idx >= 0 && idx < len(optionSchemas) {
			sp := optionSchemas[idx]
			key, val, name = sp.Key, sp.formatValue(st.draft), sp.Label
		} else {
			key, val, name = it.Shortcut, it.Label, it.Sub
		}
		tag := ""
		if it.Tag != "" {
			tag = "[" + it.Tag + "]"
		}
		selected := i == m.ov.sel
		prefix := "  "
		if selected {
			prefix = g.Sel
		}
		keyCell := fit(key, keyW)
		valCell := fit(val, valW)
		tagCell := fit(tag, tagW)
		nameCell := ""
		if nameW > 0 {
			nameCell = " " + fit(name, nameW)
		}
		if selected {
			line := prefix + keyCell + " " + valCell + " " + tagCell + nameCell
			out = append(out, fitBg(lipgloss.NewStyle().Background(cSelBg).Bold(true).Render(line), w, cSelBg))
			continue
		}
		tagSt := stSub
		if strings.HasPrefix(it.Tag, "local") {
			tagSt = stGreen
		}
		keySt := lipgloss.NewStyle()
		if keysTab {
			keySt = stKey
		}
		line := prefix + keySt.Render(keyCell) + " " + valCell + " " + tagSt.Render(tagCell) + stSub.Render(nameCell)
		out = append(out, fit(line, w))
	}
	return out
}

// optionDetailLines は選んでいる項目の詳細 (名前・値の全体・説明を折り返したもの)。maxLines 行まで
func (m *model) optionDetailLines(w, maxLines int) []string {
	st := m.ov.opt
	if st == nil || maxLines <= 0 || m.ov.sel < 0 || m.ov.sel >= len(m.ov.items) {
		return nil
	}
	it := m.ov.items[m.ov.sel]
	var head, val, desc string
	if idx, ok := it.Payload.(int); ok && idx >= 0 && idx < len(optionSchemas) {
		sp := optionSchemas[idx]
		head = sp.ID() + " — " + sp.Label
		val = "値: " + sp.formatValue(st.draft)
		desc = sp.Desc
		if sp.DumpNote != "" {
			desc += " (" + sp.DumpNote + ")"
		}
	} else {
		head = it.Shortcut + " → " + it.Label
		desc = it.Sub
	}
	if it.Tag != "" {
		head += "  [" + it.Tag + "]"
	}
	var out []string
	add := func(s string, style lipgloss.Style) {
		for _, seg := range hardWrap(s, max(8, w-2)) {
			if len(out) >= maxLines {
				return
			}
			out = append(out, style.Render(fit(" "+seg, w)))
		}
	}
	add(head, stBold)
	if val != "" {
		add(val, lipgloss.NewStyle())
	}
	if desc != "" {
		add(desc, stSub)
	}
	return out
}
