package main

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"
)

// CmdCall は「コマンド名_Prm1;Prm2 引数...」の 1 呼び出しを表す。
type CmdCall struct {
	Raw    string
	Name   string
	Params []string
	Arg    string
}

func (c CmdCall) HasParam(p string) bool {
	for _, x := range c.Params {
		if strings.EqualFold(x, p) {
			return true
		}
	}
	return false
}

// CmdPipeline は連結された 1 つ以上のコマンド列。
type CmdPipeline struct {
	Raw   string
	Desc  string
	Calls []CmdCall
}

// CmdContext はコマンド実行時にハンドラへ渡されるコンテキスト。
type CmdContext struct {
	Params   []string
	Arg      string
	Count    int  // Vim 風数値プレフィックス (未指定時は 1)
	HasCount bool // 数値プレフィックスが明示されたか
	FromKey  string
	Mode     Mode
}

func (c CmdContext) HasParam(p string) bool {
	for _, x := range c.Params {
		if strings.EqualFold(x, p) {
			return true
		}
	}
	return false
}

// CmdDef はコマンドレジストリの 1 エントリ。
type CmdDef struct {
	Name       string
	Aliases    []string
	Modes      []Mode // 空なら全モードで実行可
	Category   string
	Desc       string
	Repeatable bool // '.' (RepeatLastCmd) の対象になるか
	Run        func(m *model, ctx CmdContext) tea.Cmd
}

func (d CmdDef) SupportsMode(m Mode) bool {
	if len(d.Modes) == 0 {
		return true
	}
	for _, x := range d.Modes {
		if x == m {
			return true
		}
	}
	return false
}

// CommandRegistry は全機能を名前で引き当てるレジストリ。
type CommandRegistry struct {
	defs    map[string]CmdDef // lowercase canonical name -> def
	aliases map[string]string // lowercase alias -> canonical name
	order   []string          // 登録順 canonical names
}

func newCommandRegistry() *CommandRegistry {
	return &CommandRegistry{
		defs:    map[string]CmdDef{},
		aliases: map[string]string{},
	}
}

func (r *CommandRegistry) Register(def CmdDef) {
	low := strings.ToLower(def.Name)
	if _, exists := r.defs[low]; !exists {
		r.order = append(r.order, low)
	}
	r.defs[low] = def
	for _, a := range def.Aliases {
		r.aliases[strings.ToLower(a)] = low
	}
}

func (r *CommandRegistry) Lookup(name string) (CmdDef, bool) {
	low := strings.ToLower(strings.TrimSpace(name))
	if def, ok := r.defs[low]; ok {
		return def, true
	}
	if canon, ok := r.aliases[low]; ok {
		def, ok := r.defs[canon]
		return def, ok
	}
	return CmdDef{}, false
}

func (r *CommandRegistry) All() []CmdDef {
	out := make([]CmdDef, 0, len(r.order))
	for _, k := range r.order {
		out = append(out, r.defs[k])
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Category != out[j].Category {
			return out[i].Category < out[j].Category
		}
		return out[i].Name < out[j].Name
	})
	return out
}

func (r *CommandRegistry) Match(mode Mode, query string) []CmdDef {
	q := strings.ToLower(strings.TrimSpace(query))
	all := r.All()
	if q == "" {
		var out []CmdDef
		for _, d := range all {
			if d.SupportsMode(mode) {
				out = append(out, d)
			}
		}
		return out
	}
	var prefix, sub []CmdDef
	for _, d := range all {
		if !d.SupportsMode(mode) {
			continue
		}
		nl := strings.ToLower(d.Name)
		dl := strings.ToLower(d.Desc)
		matchedAlias := false
		for _, a := range d.Aliases {
			if strings.HasPrefix(strings.ToLower(a), q) {
				matchedAlias = true
				break
			}
		}
		switch {
		case strings.HasPrefix(nl, q) || matchedAlias:
			prefix = append(prefix, d)
		case strings.Contains(nl, q) || strings.Contains(dl, q) || strings.Contains(strings.ToLower(d.Category), q):
			sub = append(sub, d)
		}
	}
	return append(prefix, sub...)
}

func (r *CommandRegistry) DescribePipeline(p CmdPipeline) string {
	if p.Desc != "" {
		return p.Desc
	}
	if len(p.Calls) == 0 {
		return p.Raw
	}
	var parts []string
	for _, c := range p.Calls {
		if def, ok := r.Lookup(c.Name); ok {
			d := def.Desc
			if len(c.Params) > 0 {
				d += " [" + strings.Join(c.Params, ";") + "]"
			}
			if c.Arg != "" {
				d += " (" + c.Arg + ")"
			}
			parts = append(parts, d)
		} else {
			parts = append(parts, c.Raw)
		}
	}
	return strings.Join(parts, " → ")
}

// parseCmdPipeline は NyanFi の ExeCommands 記法 (例: "MaskSelect *.png:Copy_SO:ClearAll" や
// "ExeCommands_:説明:Cmd1:Cmd2") や単一コマンド ("IncSearch_MM") を解析する。
func parseCmdPipeline(raw string) (CmdPipeline, error) {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, ":")
	s = strings.TrimSpace(s)
	if s == "" {
		return CmdPipeline{}, fmt.Errorf("コマンドが空")
	}
	p := CmdPipeline{Raw: raw}
	if strings.HasPrefix(s, "ExeCommands_") {
		rest := s[len("ExeCommands_"):]
		if strings.HasPrefix(rest, ":") {
			rest = rest[1:]
			if idx := strings.IndexByte(rest, ':'); idx >= 0 {
				p.Desc = rest[:idx]
				s = rest[idx+1:]
			}
		} else {
			s = rest
		}
	}

	stages := splitPipelineStages(s)
	for _, st := range stages {
		st = strings.TrimSpace(st)
		if st == "" {
			continue
		}
		call, err := parseCmdCall(st)
		if err != nil {
			return CmdPipeline{}, err
		}
		p.Calls = append(p.Calls, call)
	}
	if len(p.Calls) == 0 {
		return CmdPipeline{}, fmt.Errorf("有効なコマンドがない: %s", raw)
	}
	return p, nil
}

// splitPipelineStages は ':' でコマンド列を分割する。ただし Windows ドライブ (C:/, C:\),
// リモート/仮想 URI (wsl:/, @find:x), 引用符内の ':' は区切りとみなさない。
func splitPipelineStages(s string) []string {
	var out []string
	var cur strings.Builder
	var inDQ, inSQ bool
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '"' && !inSQ {
			inDQ = !inDQ
			cur.WriteByte(c)
			continue
		}
		if c == '\'' && !inDQ {
			inSQ = !inSQ
			cur.WriteByte(c)
			continue
		}
		if !inDQ && !inSQ && c == ':' {
			token := cur.String()
			if isNonSeparatorColon(token, s[i+1:]) {
				cur.WriteByte(c)
				continue
			}
			out = append(out, cur.String())
			cur.Reset()
			continue
		}
		cur.WriteByte(c)
	}
	out = append(out, cur.String())
	return out
}

func isNonSeparatorColon(before, after string) bool {
	// 直後が / または \ (例: C:/..., C:\..., wsl:/...)
	if strings.HasPrefix(after, "/") || strings.HasPrefix(after, `\`) {
		return true
	}
	// 直前トークンが @arc, @find 等
	lastField := before
	if idx := strings.LastIndexAny(before, " \t"); idx >= 0 {
		lastField = before[idx+1:]
	}
	if strings.HasPrefix(lastField, "@") {
		return true
	}
	// Windows ドライブレター (例: "C:")
	if len(lastField) == 1 && unicode.IsLetter(rune(lastField[0])) {
		return true
	}
	return false
}

// parseCmdCall は "CmdName_P1;P2 arg1 arg2" を CmdCall に分解する。
func parseCmdCall(s string) (CmdCall, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return CmdCall{}, fmt.Errorf("コマンド名が空")
	}
	head := s
	arg := ""
	if idx := strings.IndexAny(s, " \t"); idx >= 0 {
		head = s[:idx]
		arg = strings.TrimSpace(s[idx+1:])
	}
	name := head
	var params []string
	if u := strings.IndexByte(head, '_'); u >= 0 {
		name = head[:u]
		prmStr := head[u+1:]
		if prmStr != "" {
			for _, p := range strings.Split(prmStr, ";") {
				p = strings.TrimSpace(p)
				if p != "" {
					params = append(params, p)
				}
			}
		}
	}
	if name == "" {
		return CmdCall{}, fmt.Errorf("コマンド名が不正: %s", s)
	}
	return CmdCall{
		Raw:    s,
		Name:   name,
		Params: params,
		Arg:    arg,
	}, nil
}

// expandMacros は 変数 ($F, $B, $N, $E, $P, $O, $S) を展開する。
func (m *model) expandMacros(s string) string {
	if !strings.Contains(s, "$") {
		return s
	}
	ap := m.activePane()
	op := m.oppositePane()
	it := ap.currentItem()

	var full, base, stem, ext string
	if it != nil {
		full = nativePath(goos(), it.path)
		if it.remote() {
			full = it.machine + ":" + it.path
		}
		base = it.name
		ext = filepath.Ext(it.name)
		stem = strings.TrimSuffix(it.name, ext)
	}
	paneDir := ap.Dir
	oppDir := op.Dir

	var selPaths []string
	for _, sit := range ap.selectedItems() {
		p := nativePath(goos(), sit.path)
		if sit.remote() {
			p = sit.machine + ":" + sit.path
		}
		if strings.ContainsAny(p, " \t") {
			p = `"` + p + `"`
		}
		selPaths = append(selPaths, p)
	}
	if len(selPaths) == 0 && full != "" {
		p := full
		if strings.ContainsAny(p, " \t") {
			p = `"` + p + `"`
		}
		selPaths = append(selPaths, p)
	}

	rep := strings.NewReplacer(
		"$F", full,
		"$B", base,
		"$N", stem,
		"$E", ext,
		"$P", paneDir,
		"$O", oppDir,
		"$S", strings.Join(selPaths, " "),
	)
	return rep.Replace(s)
}
