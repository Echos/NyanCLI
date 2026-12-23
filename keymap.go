package main

import (
	"fmt"
	"sort"
	"strings"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"
)

// Mode は NyanFi 互換の 5 画面モード識別子 (F / S / V / I / L)。
type Mode uint8

const (
	ModeFiler Mode = iota
	ModeIncSearch
	ModeTextViewer
	ModeImageViewer
	ModeLogTask
)

func (m Mode) String() string {
	switch m {
	case ModeFiler:
		return "F"
	case ModeIncSearch:
		return "S"
	case ModeTextViewer:
		return "V"
	case ModeImageViewer:
		return "I"
	case ModeLogTask:
		return "L"
	default:
		return "?"
	}
}

func (m Mode) Label() string {
	switch m {
	case ModeFiler:
		return "ファイラー (F)"
	case ModeIncSearch:
		return "インクリメンタルサーチ (S)"
	case ModeTextViewer:
		return "テキストビューア (V)"
	case ModeImageViewer:
		return "イメージビューア (I)"
	case ModeLogTask:
		return "タスク・ログ管理 (L)"
	default:
		return "?"
	}
}

func parseModeStr(s string) (Mode, bool) {
	switch strings.ToUpper(strings.TrimSpace(s)) {
	case "F", "FILER":
		return ModeFiler, true
	case "S", "INCSEARCH":
		return ModeIncSearch, true
	case "V", "TEXTVIEWER":
		return ModeTextViewer, true
	case "I", "IMAGEVIEWER":
		return ModeImageViewer, true
	case "L", "LOG", "TASKMAN":
		return ModeLogTask, true
	default:
		return ModeFiler, false
	}
}

// KeyBinding はキーに割り当てられたコマンド列。
type KeyBinding struct {
	Raw      string
	Pipeline CmdPipeline
	Desc     string
}

// KeyHint は 2 ストローク待機中の Which-Key 候補表示用。
type KeyHint struct {
	Key  string
	Raw  string
	Desc string
}

// KeyListItem はキー割り当て一覧 (?) 表示用。
type KeyListItem struct {
	Mode   Mode
	Key    string // 表示用キー文字列
	Canon  string // 正規化キー文字列
	Select bool
	Cmd    string
	Desc   string
}

// KeyMap はモード別の単打・SELECT+・2 ストロークキーマップを保持する。
type KeyMap struct {
	Single    map[Mode]map[string]KeyBinding
	Select    map[Mode]map[string]KeyBinding
	TwoStroke map[Mode]map[string]map[string]KeyBinding
}

func newKeyMap() *KeyMap {
	return &KeyMap{
		Single:    map[Mode]map[string]KeyBinding{},
		Select:    map[Mode]map[string]KeyBinding{},
		TwoStroke: map[Mode]map[string]map[string]KeyBinding{},
	}
}

// Clone は KeyMap のディープコピーを返す。
func (km *KeyMap) Clone() *KeyMap {
	cp := newKeyMap()
	for m, mp := range km.Single {
		cp.Single[m] = make(map[string]KeyBinding, len(mp))
		for k, v := range mp {
			cp.Single[m][k] = v
		}
	}
	for m, mp := range km.Select {
		cp.Select[m] = make(map[string]KeyBinding, len(mp))
		for k, v := range mp {
			cp.Select[m][k] = v
		}
	}
	for m, mp := range km.TwoStroke {
		cp.TwoStroke[m] = make(map[string]map[string]KeyBinding, len(mp))
		for p, sub := range mp {
			cp.TwoStroke[m][p] = make(map[string]KeyBinding, len(sub))
			for k, v := range sub {
				cp.TwoStroke[m][p][k] = v
			}
		}
	}
	return cp
}

// Bind はモード m のキー定義文字列 spec (例: "C", "Shift+O", "SELECT+D", "Ctrl+W~x") にコマンドを割り当てる。
// rawCmd が空または "-" の場合は割り当てを解除する。
func (km *KeyMap) Bind(m Mode, spec, rawCmd string) error {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return fmt.Errorf("空のキー指定")
	}
	selectOnly := false
	if strings.HasPrefix(strings.ToUpper(spec), "SELECT+") {
		selectOnly = true
		spec = strings.TrimSpace(spec[len("SELECT+"):])
	}
	rawCmd = strings.TrimSpace(rawCmd)
	if rawCmd == "" || rawCmd == "-" {
		km.unbindInternal(m, spec, selectOnly)
		return nil
	}
	pipe, err := parseCmdPipeline(rawCmd)
	if err != nil {
		return fmt.Errorf("コマンド構文エラー (%s = %q): %w", spec, rawCmd, err)
	}
	kb := KeyBinding{Raw: rawCmd, Pipeline: pipe}

	if k1, k2, ok := splitTwoStroke(spec); ok {
		c1, c2 := normKeySpec(k1), normKeySpec(k2)
		if c1 == "" || c2 == "" {
			return fmt.Errorf("2ストロークキー指定が不正: %s", spec)
		}
		if km.TwoStroke[m] == nil {
			km.TwoStroke[m] = map[string]map[string]KeyBinding{}
		}
		if km.TwoStroke[m][c1] == nil {
			km.TwoStroke[m][c1] = map[string]KeyBinding{}
		}
		km.TwoStroke[m][c1][c2] = kb
		return nil
	}

	canon := normKeySpec(spec)
	if canon == "" {
		return fmt.Errorf("キー指定が不正: %s", spec)
	}
	if selectOnly {
		if km.Select[m] == nil {
			km.Select[m] = map[string]KeyBinding{}
		}
		km.Select[m][canon] = kb
		return nil
	}
	if km.Single[m] == nil {
		km.Single[m] = map[string]KeyBinding{}
	}
	km.Single[m][canon] = kb
	return nil
}

func (km *KeyMap) unbindInternal(m Mode, spec string, selectOnly bool) {
	if k1, k2, ok := splitTwoStroke(spec); ok {
		c1, c2 := normKeySpec(k1), normKeySpec(k2)
		if km.TwoStroke[m] != nil && km.TwoStroke[m][c1] != nil {
			delete(km.TwoStroke[m][c1], c2)
			if len(km.TwoStroke[m][c1]) == 0 {
				delete(km.TwoStroke[m], c1)
			}
		}
		return
	}
	c := normKeySpec(spec)
	if selectOnly {
		if km.Select[m] != nil {
			delete(km.Select[m], c)
		}
		return
	}
	if km.Single[m] != nil {
		delete(km.Single[m], c)
	}
}

func splitTwoStroke(spec string) (string, string, bool) {
	// 単打の "~" 自体は2ストロークではなくそのままキーとして扱う
	if spec == "~" || strings.HasSuffix(spec, "+~") {
		return "", "", false
	}
	i := strings.IndexByte(spec, '~')
	if i <= 0 || i >= len(spec)-1 {
		return "", "", false
	}
	return spec[:i], spec[i+1:], true
}

// HasPrefix は 1 打鍵目が 2 ストロークキーの接頭辞に一致するか返す。
func (km *KeyMap) HasPrefix(m Mode, canon string) bool {
	if mp := km.TwoStroke[m]; mp != nil {
		return len(mp[canon]) > 0
	}
	return false
}

// Lookup は単打キーを解決する (SELECT+ があれば項目選択中に優先する)。
func (km *KeyMap) Lookup(m Mode, canon string, hasSelection bool) (KeyBinding, bool) {
	if hasSelection && km.Select[m] != nil {
		if kb, ok := km.Select[m][canon]; ok {
			return kb, true
		}
	}
	if km.Single[m] != nil {
		if kb, ok := km.Single[m][canon]; ok {
			return kb, true
		}
	}
	return KeyBinding{}, false
}

// LookupSecond は 2 ストロークキーの 2 打鍵目を解決する。
func (km *KeyMap) LookupSecond(m Mode, prefix, canon string) (KeyBinding, bool) {
	if km.TwoStroke[m] != nil && km.TwoStroke[m][prefix] != nil {
		kb, ok := km.TwoStroke[m][prefix][canon]
		return kb, ok
	}
	return KeyBinding{}, false
}

// WhichKeyHints は 2 ストローク待機中の候補一覧を返す。
func (km *KeyMap) WhichKeyHints(m Mode, prefix string, reg *CommandRegistry) []KeyHint {
	mp := km.TwoStroke[m]
	if mp == nil {
		return nil
	}
	sub := mp[prefix]
	if len(sub) == 0 {
		return nil
	}
	out := make([]KeyHint, 0, len(sub))
	for k, kb := range sub {
		desc := kb.Desc
		if desc == "" && reg != nil {
			desc = reg.DescribePipeline(kb.Pipeline)
		}
		out = append(out, KeyHint{
			Key:  displayKey(k),
			Raw:  kb.Raw,
			Desc: desc,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

// Entries はヘルプ (?) やキー一覧向けに、モード内の全キー割り当てを返す。
func (km *KeyMap) Entries(m Mode, reg *CommandRegistry) []KeyListItem {
	var out []KeyListItem
	describe := func(kb KeyBinding) string {
		if kb.Desc != "" {
			return kb.Desc
		}
		if reg != nil {
			return reg.DescribePipeline(kb.Pipeline)
		}
		return kb.Raw
	}
	for k, kb := range km.Single[m] {
		out = append(out, KeyListItem{
			Mode:  m,
			Key:   displayKey(k),
			Canon: k,
			Cmd:   kb.Raw,
			Desc:  describe(kb),
		})
	}
	for k, kb := range km.Select[m] {
		out = append(out, KeyListItem{
			Mode:   m,
			Key:    "SELECT+" + displayKey(k),
			Canon:  "SELECT+" + k,
			Select: true,
			Cmd:    kb.Raw,
			Desc:   describe(kb),
		})
	}
	for p, sub := range km.TwoStroke[m] {
		for k, kb := range sub {
			out = append(out, KeyListItem{
				Mode:  m,
				Key:   displayKey(p) + " " + displayKey(k),
				Canon: p + "~" + k,
				Cmd:   kb.Raw,
				Desc:  describe(kb),
			})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Cmd != out[j].Cmd {
			return out[i].Cmd < out[j].Cmd
		}
		return out[i].Key < out[j].Key
	})
	return out
}

// KeysForCommand は指定コマンドに現在割り当てられているキー文字列を返す。
func (km *KeyMap) KeysForCommand(m Mode, cmdName string) []string {
	var keys []string
	match := func(kb KeyBinding) bool {
		return len(kb.Pipeline.Calls) == 1 && strings.EqualFold(kb.Pipeline.Calls[0].Name, cmdName) && len(kb.Pipeline.Calls[0].Params) == 0 && kb.Pipeline.Calls[0].Arg == ""
	}
	matchLoose := func(kb KeyBinding) bool {
		return len(kb.Pipeline.Calls) == 1 && strings.EqualFold(kb.Pipeline.Calls[0].Name, cmdName)
	}
	collect := func(exact bool) {
		pred := match
		if !exact {
			pred = matchLoose
		}
		for k, kb := range km.Single[m] {
			if pred(kb) {
				keys = append(keys, displayKey(k))
			}
		}
		for k, kb := range km.Select[m] {
			if pred(kb) {
				keys = append(keys, "SELECT+"+displayKey(k))
			}
		}
		for p, sub := range km.TwoStroke[m] {
			for k, kb := range sub {
				if pred(kb) {
					keys = append(keys, displayKey(p)+" "+displayKey(k))
				}
			}
		}
	}
	collect(true)
	if len(keys) == 0 {
		collect(false)
	}
	sort.Strings(keys)
	return keys
}

// normKeySpec は設定ファイルや NyanFi.INI のキー表現を内部標準形式にそろえる。
// 例: "C" -> "c", "Shift+L" -> "shift+l", "Shift+Ctrl+S" -> "ctrl+shift+s", "BkSp" -> "bksp", "PgDn" -> "pgdn"
func normKeySpec(spec string) string {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return ""
	}
	if spec == "+" {
		return "+"
	}
	// 末尾が "++" のようなケース (例: Ctrl++)
	trailingPlus := false
	if strings.HasSuffix(spec, "++") {
		trailingPlus = true
		spec = spec[:len(spec)-2]
	}
	parts := strings.Split(spec, "+")
	if trailingPlus {
		parts = append(parts, "+")
	}
	var ctrl, shift, alt bool
	var base string
	for i, p := range parts {
		pl := strings.ToLower(strings.TrimSpace(p))
		if i < len(parts)-1 {
			switch pl {
			case "ctrl", "control", "c":
				ctrl = true
				continue
			case "shift", "s":
				shift = true
				continue
			case "alt", "meta", "m":
				alt = true
				continue
			}
		}
		base = p
	}
	base = normBaseKey(base)
	if base == "" {
		return ""
	}
	// 単一文字で Shift が付いている場合、base が大文字なら小文字に統一する
	if shift && len([]rune(base)) == 1 {
		r := []rune(base)[0]
		base = string(unicode.ToLower(r))
	}
	return buildCanonKey(ctrl, shift, alt, base)
}

func normBaseKey(b string) string {
	b = strings.TrimSpace(b)
	if b == "" {
		return ""
	}
	low := strings.ToLower(b)
	switch low {
	case "bksp", "backspace", "bs":
		return "bksp"
	case "enter", "return", "cr":
		return "enter"
	case "esc", "escape":
		return "esc"
	case "space", "spc", " ":
		return "space"
	case "pgup", "pageup", "prior":
		return "pgup"
	case "pgdn", "pagedown", "pgdown", "next":
		return "pgdn"
	case "del", "delete":
		return "delete"
	case "ins", "insert":
		return "insert"
	case "up", "down", "left", "right", "home", "end", "tab":
		return low
	}
	if len(low) >= 2 && low[0] == 'f' {
		allDigits := true
		for _, c := range low[1:] {
			if c < '0' || c > '9' {
				allDigits = false
				break
			}
		}
		if allDigits {
			return low
		}
	}
	rs := []rune(b)
	if len(rs) == 1 {
		r := rs[0]
		// NyanFi 仕様: 修飾なしの単一英大文字 "C" は小文字 "c" と同一扱い
		if r >= 'A' && r <= 'Z' {
			return string(unicode.ToLower(r))
		}
		return string(r)
	}
	return low
}

func buildCanonKey(ctrl, shift, alt bool, base string) string {
	var mods []string
	if ctrl {
		mods = append(mods, "ctrl")
	}
	if shift {
		mods = append(mods, "shift")
	}
	if alt {
		mods = append(mods, "alt")
	}
	if len(mods) == 0 {
		return base
	}
	return strings.Join(mods, "+") + "+" + base
}

// keyMsgToCanon は Bubble Tea の KeyMsg を内部標準キー文字列へ変換する。
// 大文字ルーン ('G', 'L', 'O' 等) は "shift+g", "shift+l", "shift+o" として返す。
func keyMsgToCanon(k tea.KeyMsg) string {
	if k.Type == keyTypeGUI {
		return guiKeyCanon // GUI 版の窓から届いた、KeyMsg で表せないキー (gui_keys.go)
	}
	if k.Type == tea.KeyRunes && len(k.Runes) == 1 {
		r := k.Runes[0]
		if r == ' ' {
			return buildCanonKey(false, false, k.Alt, "space")
		}
		if r >= 'A' && r <= 'Z' {
			return buildCanonKey(false, true, k.Alt, string(unicode.ToLower(r)))
		}
		return buildCanonKey(false, false, k.Alt, string(r))
	}
	s := k.String()
	if s == "" {
		return ""
	}
	// Bubble Tea が "alt+G" のように返すケースに備えて分解する
	if s == "+" {
		return "+"
	}
	parts := strings.Split(s, "+")
	var ctrl, shift, alt bool
	base := parts[len(parts)-1]
	for _, p := range parts[:len(parts)-1] {
		switch strings.ToLower(p) {
		case "ctrl":
			ctrl = true
		case "shift":
			shift = true
		case "alt":
			alt = true
		}
	}
	if len([]rune(base)) == 1 {
		r := []rune(base)[0]
		if r >= 'A' && r <= 'Z' {
			shift = true
			base = string(unicode.ToLower(r))
		}
	}
	base = normBaseKeyRaw(base)
	return buildCanonKey(ctrl, shift, alt, base)
}

func normBaseKeyRaw(b string) string {
	switch strings.ToLower(b) {
	case "backspace":
		return "bksp"
	case "pgdown":
		return "pgdn"
	case " ":
		return "space"
	default:
		return strings.ToLower(b)
	}
}

// displayKey は内部標準キー文字列を人間が読みやすい形式に整形する。
func displayKey(canon string) string {
	if k1, k2, ok := splitTwoStroke(canon); ok {
		return displayKey(k1) + " " + displayKey(k2)
	}
	if canon == "+" {
		return "+"
	}
	parts := strings.Split(canon, "+")
	base := parts[len(parts)-1]
	var mods []string
	hasShift := false
	for _, p := range parts[:len(parts)-1] {
		switch p {
		case "ctrl":
			mods = append(mods, "Ctrl")
		case "shift":
			mods = append(mods, "Shift")
			hasShift = true
		case "alt":
			mods = append(mods, "Alt")
		}
	}
	var dispBase string
	switch base {
	case "bksp":
		dispBase = "BkSp"
	case "enter":
		dispBase = "Enter"
	case "esc":
		dispBase = "Esc"
	case "space":
		dispBase = "Space"
	case "pgup":
		dispBase = "PgUp"
	case "pgdn":
		dispBase = "PgDn"
	case "up":
		dispBase = "Up"
	case "down":
		dispBase = "Down"
	case "left":
		dispBase = "Left"
	case "right":
		dispBase = "Right"
	case "home":
		dispBase = "Home"
	case "end":
		dispBase = "End"
	case "tab":
		dispBase = "Tab"
	case "delete":
		dispBase = "Del"
	case "insert":
		dispBase = "Ins"
	default:
		if len(base) >= 2 && base[0] == 'f' && base[1] >= '0' && base[1] <= '9' {
			dispBase = strings.ToUpper(base)
		} else if hasShift && len([]rune(base)) == 1 {
			dispBase = strings.ToUpper(base)
		} else {
			dispBase = base
		}
	}
	if len(mods) == 0 {
		return dispBase
	}
	return strings.Join(mods, "+") + "+" + dispBase
}
