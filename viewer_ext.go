package main

import (
	"bytes"
	"encoding/base64"
	"encoding/csv"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"golang.org/x/term"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/unicode"
)

// --- 1. OSC 52 + ローカルクリップボードコピー ---

var (
	osc52TestWriter   io.Writer
	clipboardCopyHook func(string) error
)

func buildOSC52Sequence(text string) string {
	b64 := base64.StdEncoding.EncodeToString([]byte(text))
	return "\x1b]52;c;" + b64 + "\x07"
}

func emitOSC52(text string) {
	seq := buildOSC52Sequence(text)
	if osc52TestWriter != nil {
		_, _ = io.WriteString(osc52TestWriter, seq)
		return
	}
	if term.IsTerminal(int(os.Stdout.Fd())) {
		_, _ = io.WriteString(os.Stdout, seq)
	}
}

func copyTextEverywhere(text string) error {
	emitOSC52(text)
	if clipboardCopyHook != nil {
		return clipboardCopyHook(text)
	}
	return copyToClipboard(text)
}

// --- 2. 文字コード切替 (ChangeCodePage) ---

type codePageOption struct {
	ID    string
	Label string
	CP    string
}

var supportedCodePages = []codePageOption{
	{ID: "utf-8", Label: "UTF-8 (65001)", CP: "65001"},
	{ID: "utf-16le", Label: "UTF-16 LE (1200)", CP: "1200"},
	{ID: "utf-16be", Label: "UTF-16 BE (1201)", CP: "1201"},
	{ID: "shift_jis", Label: "Shift_JIS / CP932 (932)", CP: "932"},
	{ID: "euc-jp", Label: "EUC-JP (20932)", CP: "20932"},
	{ID: "iso-2022-jp", Label: "JIS / ISO-2022-JP (50220)", CP: "50220"},
	{ID: "windows-1252", Label: "Latin-1 / CP1252 (1252)", CP: "1252"},
}

func codePageFromEncLabel(enc string) string {
	low := strings.ToLower(strings.TrimSpace(enc))
	switch {
	case strings.Contains(low, "utf-16le") || strings.Contains(low, "1200"):
		return "utf-16le"
	case strings.Contains(low, "utf-16be") || strings.Contains(low, "1201"):
		return "utf-16be"
	case strings.Contains(low, "shift") || strings.Contains(low, "sjis") || strings.Contains(low, "932"):
		return "shift_jis"
	case strings.Contains(low, "euc") || strings.Contains(low, "20932"):
		return "euc-jp"
	case strings.Contains(low, "jis") || strings.Contains(low, "50220"):
		return "iso-2022-jp"
	case strings.Contains(low, "1252") || strings.Contains(low, "latin"):
		return "windows-1252"
	default:
		return "utf-8"
	}
}

func normalizeCodePage(arg string) (string, bool) {
	low := strings.ToLower(strings.TrimSpace(arg))
	low = strings.TrimPrefix(low, "_")
	switch low {
	case "utf8", "utf-8", "65001":
		return "utf-8", true
	case "utf16", "utf-16", "utf16le", "utf-16le", "1200":
		return "utf-16le", true
	case "utf16be", "utf-16be", "1201":
		return "utf-16be", true
	case "sjis", "shift_jis", "shift-jis", "cp932", "932":
		return "shift_jis", true
	case "euc", "eucjp", "euc-jp", "20932":
		return "euc-jp", true
	case "jis", "iso2022jp", "iso-2022-jp", "50220":
		return "iso-2022-jp", true
	case "latin1", "latin-1", "cp1252", "windows-1252", "1252":
		return "windows-1252", true
	}
	return "", false
}

func decodeBytesWithCodePage(data []byte, cp string) (text string, encLabel string, ok bool) {
	norm, known := normalizeCodePage(cp)
	if !known {
		return "", "", false
	}
	switch norm {
	case "utf-8":
		b := bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})
		if utf8.Valid(b) {
			return string(b), "UTF-8", true
		}
		// 強制指定時は不正バイトを置換しつつ読めるようにする
		return strings.ToValidUTF8(string(b), ""), "UTF-8", true
	case "utf-16le":
		dec := unicode.UTF16(unicode.LittleEndian, unicode.UseBOM).NewDecoder()
		out, err := dec.Bytes(data)
		if err == nil {
			return string(out), "UTF-16LE", true
		}
		return decodeUTF16Manual(data, true), "UTF-16LE", true
	case "utf-16be":
		dec := unicode.UTF16(unicode.BigEndian, unicode.UseBOM).NewDecoder()
		out, err := dec.Bytes(data)
		if err == nil {
			return string(out), "UTF-16BE", true
		}
		return decodeUTF16Manual(data, false), "UTF-16BE", true
	case "shift_jis":
		out, err := japanese.ShiftJIS.NewDecoder().Bytes(data)
		if err != nil {
			return "", "", false
		}
		return string(out), "Shift_JIS", true
	case "euc-jp":
		out, err := japanese.EUCJP.NewDecoder().Bytes(data)
		if err != nil {
			return "", "", false
		}
		return string(out), "EUC-JP", true
	case "iso-2022-jp":
		out, err := japanese.ISO2022JP.NewDecoder().Bytes(data)
		if err != nil {
			return "", "", false
		}
		return string(out), "JIS", true
	case "windows-1252":
		out, err := charmap.Windows1252.NewDecoder().Bytes(data)
		if err != nil {
			return "", "", false
		}
		return string(out), "CP1252", true
	}
	return "", "", false
}

func decodeUTF16Manual(data []byte, littleEndian bool) string {
	if len(data) >= 2 && ((data[0] == 0xff && data[1] == 0xfe) || (data[0] == 0xfe && data[1] == 0xff)) {
		littleEndian = data[0] == 0xff
		data = data[2:]
	}
	u := make([]uint16, 0, len(data)/2)
	for i := 0; i+1 < len(data); i += 2 {
		if littleEndian {
			u = append(u, uint16(data[i])|uint16(data[i+1])<<8)
		} else {
			u = append(u, uint16(data[i])<<8|uint16(data[i+1]))
		}
	}
	return string(utf16.Decode(u))
}

func (tv *textViewerState) applyCodePage(cp string) bool {
	if len(tv.RawData) == 0 && len(tv.Lines) > 0 {
		return false
	}
	text, lbl, ok := decodeBytesWithCodePage(tv.RawData, cp)
	if !ok {
		return false
	}
	norm, _ := normalizeCodePage(cp)
	tv.Enc = lbl
	tv.CodePage = norm
	tv.HexMode = false
	tv.Lines, tv.LineEOLs = splitViewerTextLines(text)
	tv.CurLine = clampInt(tv.CurLine, 0, max(0, len(tv.Lines)-1))
	tv.CurCol = snapCol(tv.currentLineText(), tv.CurCol, tv.effectiveTabWidth())
	tv.mdCache = nil
	tv.mdW = 0
	if tv.Search != "" {
		tv.updateSearch(tv.Search)
	}
	return true
}

func (m *model) openViewerListOverlay(kind overlayKind, listKind, title, placeholder string, items []choiceItem, sel int) {
	m.ov = overlayState{
		kind:     kind,
		listKind: listKind,
		title:    title,
		input:    newOverlayInput("絞込: ", placeholder, ""),
		allItems: items,
		items:    items,
		sel:      sel,
	}
}

func (m *model) openCodePageOverlay() {
	var items []choiceItem
	for i, opt := range supportedCodePages {
		cur := ""
		if m.tv.CodePage == opt.ID {
			cur = " (現在)"
		}
		sc := strconv.Itoa(i + 1)
		items = append(items, choiceItem{
			Shortcut: sc,
			Label:    opt.Label + cur,
			Sub:      opt.ID,
			Payload:  opt.ID,
		})
	}
	m.openViewerListOverlay(ovCodePage, "codepage", "文字コード切替 (ChangeCodePage)", "UTF-8 / 932 / EUC", items, 0)
}

// --- 3. ReloadFile / NextFile / PrevFile (Vモード) ---

func (m *model) reloadTextViewer() {
	if m.tv.Item.path == "" {
		return
	}
	prevLine := m.tv.CurLine
	prevCol := m.tv.CurCol
	prevScroll := m.tv.Scroll
	prevCP := m.tv.CodePage
	prevMarks := m.tv.Marks
	prevFixed := m.tv.FixedLen
	prevTab := m.tv.ShowTAB
	prevCR := m.tv.ShowCR
	prevTW := m.tv.TabWidth
	prevHL := m.tv.Highlight
	prevWatch := m.tv.WatchTail
	prevWatchGen := m.tv.WatchGen
	prevTail := m.tv.TailView
	prevTailRev := m.tv.TailRev
	prevTailCnt := m.tv.TailCount
	prevStruct := m.tv.StructTree != nil
	prevRawTree := m.tv.StructTree != nil && m.tv.StructTree.RawMode

	if prevTail && !m.tv.Item.remote() && !m.tv.Item.inZip() {
		ntv := loadTextViewerTail(m.cfg, m.tv.Item, prevTailCnt, prevTailRev)
		ntv.WatchTail = prevWatch
		ntv.WatchGen = prevWatchGen
		m.tv = ntv
	} else {
		m.tv = loadTextViewer(m.cfg, m.tv.Item, prevScroll, m.tv.RawMD)
		if prevCP != "" && prevCP != "binary" && prevCP != m.tv.CodePage {
			m.tv.applyCodePage(prevCP)
		}
		m.tv.CurLine = clampInt(prevLine, 0, max(0, len(m.tv.Lines)-1))
		m.tv.CurCol = snapCol(m.tv.currentLineText(), prevCol, m.tv.effectiveTabWidth())
		m.tv.Scroll = clampInt(prevScroll, 0, max(0, len(m.tv.Lines)-1))
	}
	m.tv.FixedLen = prevFixed
	m.tv.ShowTAB = prevTab
	m.tv.ShowCR = prevCR
	m.tv.TabWidth = prevTW
	m.tv.Highlight = prevHL
	if len(prevMarks) > 0 {
		m.tv.Marks = prevMarks
	}
	if prevStruct {
		m.tv.initStructTreeForItem()
		if m.tv.StructTree != nil {
			m.tv.StructTree.RawMode = prevRawTree
		}
	}
	m.setStatus("再読込した: "+m.tv.Item.name, false)
}

func (m *model) stepTextViewerFile(dir int) {
	p := m.activePane()
	if len(p.Rows) == 0 {
		return
	}
	// 現在のファイルの位置を探す
	curIdx := p.Sel
	for i, r := range p.Rows {
		if !r.header && sameKey(r.it.key(), m.tv.Item.key()) {
			curIdx = i
			break
		}
	}
	if curIdx < 0 || curIdx >= len(p.Rows) {
		curIdx = 0
	}
	n := len(p.Rows)
	for step := 1; step <= n; step++ {
		idx := (curIdx + step*dir + n) % n
		r := p.Rows[idx]
		if r.header || r.it.kind != itFile {
			continue
		}
		if binaryExt[strings.ToLower(filepath.Ext(r.it.name))] != "" {
			continue
		}
		if m.appCfg.General.RestoreViewLine && m.tv.Item.path != "" && m.tv.Item.gitHash == "" {
			base := m.tv.Item
			base.grepLine = 0
			m.recordViewLine(base.key(), m.tv.Scroll)
		}
		p.setSel(idx, m.listHeight())
		m.openTextViewerFor(r.it)
		m.setStatus(fmt.Sprintf("ファイル移動: %s (%d/%d)", r.it.name, idx+1, n), false)
		return
	}
	m.setStatus("前後に開けるテキストファイルがない", false)
}

// --- 4. FixedLen (CSV/TSV 固定長整列) ---

func formatFixedLenLines(lines []string) ([]string, bool) {
	if len(lines) == 0 {
		return nil, false
	}
	delim := detectTabularDelimiter(lines)
	if delim == 0 {
		return nil, false
	}
	rows := make([][]string, len(lines))
	maxCols := 0
	for i, l := range lines {
		if l == "" {
			rows[i] = []string{""}
			continue
		}
		if delim == '\t' {
			rows[i] = strings.Split(l, "\t")
		} else {
			r := csv.NewReader(strings.NewReader(l))
			r.Comma = delim
			r.LazyQuotes = true
			r.FieldsPerRecord = -1
			rec, err := r.Read()
			if err != nil {
				rows[i] = strings.Split(l, string(delim))
			} else {
				rows[i] = rec
			}
		}
		if len(rows[i]) > maxCols {
			maxCols = len(rows[i])
		}
	}
	if maxCols < 2 {
		return nil, false
	}
	widths := make([]int, maxCols)
	for _, rec := range rows {
		for c, cell := range rec {
			cw := lineDisplayWidth(cell, 4)
			if cw > 48 {
				cw = 48
			}
			if cw > widths[c] {
				widths[c] = cw
			}
		}
	}
	out := make([]string, len(rows))
	for i, rec := range rows {
		var sb strings.Builder
		for c := 0; c < len(rec); c++ {
			if c > 0 {
				sb.WriteString(" │ ")
			}
			cell := strings.TrimSpace(rec[c])
			if c < len(widths) {
				outCell := fit(cell, widths[c])
				sb.WriteString(outCell)
			} else {
				sb.WriteString(cell)
			}
		}
		out[i] = strings.TrimRight(sb.String(), " ")
	}
	return out, true
}

func detectTabularDelimiter(lines []string) rune {
	tabCnt, commaCnt := 0, 0
	sample := min(len(lines), 16)
	for i := 0; i < sample; i++ {
		if strings.ContainsRune(lines[i], '\t') {
			tabCnt++
		}
		if strings.ContainsRune(lines[i], ',') {
			commaCnt++
		}
	}
	if tabCnt > 0 && tabCnt >= commaCnt {
		return '\t'
	}
	if commaCnt > 0 {
		return ','
	}
	return 0
}

// --- 5. ViewTail / WatchTail ---

type watchTailTickMsg struct {
	gen int
}

const defaultTailReadWindow = 512 << 10 // 512 KB

func loadTextViewerTail(cfg Config, it item, tailLines int, reverse bool) textViewerState {
	if tailLines <= 0 {
		tailLines = 200
	}
	tv := textViewerState{
		Item:       it,
		ShowLineNo: true,
		WordWrap:   true,
		Highlight:  true,
		TabWidth:   4,
		MatchIdx:   -1,
		Marks:      map[int]string{},
		TailView:   true,
		TailRev:    reverse,
		TailCount:  tailLines,
	}
	if it.inZip() || it.remote() {
		base := loadTextViewer(cfg, it, 0, false)
		base.TailView = true
		base.TailRev = reverse
		base.TailCount = tailLines
		applyTailSlice(&base, tailLines, reverse)
		return base
	}
	f, err := os.Open(filepath.FromSlash(it.path))
	if err != nil {
		tv.Err = err.Error()
		return tv
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		tv.Err = err.Error()
		return tv
	}
	sz := st.Size()
	tv.FileSize = sz
	startOff := int64(0)
	if sz > defaultTailReadWindow {
		startOff = sz - defaultTailReadWindow
	}
	if startOff > 0 {
		if _, err := f.Seek(startOff, io.SeekStart); err != nil {
			tv.Err = err.Error()
			return tv
		}
	}
	data, err := io.ReadAll(f)
	if err != nil {
		tv.Err = err.Error()
		return tv
	}
	if startOff > 0 {
		// 行途中から切れた先頭を捨てる (UTF-8 / 行境界整合)
		if idx := bytes.IndexByte(data, '\n'); idx >= 0 {
			data = data[idx+1:]
		}
	}
	tv.RawData = data
	text, enc, ok := decodeText(data, false)
	if !ok {
		tv.Enc = "バイナリ"
		tv.CodePage = "binary"
		tv.HexMode = true
		tv.Lines = hexLines(data, 16)
		tv.LineEOLs = make([]string, len(tv.Lines))
	} else {
		tv.Enc = enc
		tv.CodePage = codePageFromEncLabel(enc)
		tv.Lines, tv.LineEOLs = splitViewerTextLines(text)
	}
	applyTailSlice(&tv, tailLines, reverse)
	return tv
}

func applyTailSlice(tv *textViewerState, tailLines int, reverse bool) {
	if tailLines > 0 && len(tv.Lines) > tailLines {
		drop := len(tv.Lines) - tailLines
		tv.Lines = append([]string(nil), tv.Lines[drop:]...)
		if len(tv.LineEOLs) >= drop {
			tv.LineEOLs = append([]string(nil), tv.LineEOLs[drop:]...)
		}
	}
	if reverse && len(tv.Lines) > 1 {
		for i, j := 0, len(tv.Lines)-1; i < j; i, j = i+1, j-1 {
			tv.Lines[i], tv.Lines[j] = tv.Lines[j], tv.Lines[i]
			if i < len(tv.LineEOLs) && j < len(tv.LineEOLs) {
				tv.LineEOLs[i], tv.LineEOLs[j] = tv.LineEOLs[j], tv.LineEOLs[i]
			}
		}
		tv.CurLine = 0
		tv.Scroll = 0
		return
	}
	if len(tv.Lines) > 0 {
		tv.CurLine = len(tv.Lines) - 1
		tv.Scroll = len(tv.Lines) - 1
	}
}

func (tv *textViewerState) pollWatchTailAppend(bodyH int) (int, error) {
	if tv.Item.path == "" || tv.Item.inZip() || tv.Item.remote() {
		return 0, nil
	}
	st, err := os.Stat(filepath.FromSlash(tv.Item.path))
	if err != nil {
		return 0, err
	}
	newSize := st.Size()
	if newSize == tv.FileSize {
		return 0, nil
	}
	// ローテーション / ファイル短縮時は先頭/末尾から読み直す
	if newSize < tv.FileSize {
		f, err := os.Open(filepath.FromSlash(tv.Item.path))
		if err != nil {
			return 0, err
		}
		data, rerr := io.ReadAll(f)
		f.Close()
		if rerr != nil {
			return 0, rerr
		}
		tv.FileSize = newSize
		tv.RawData = data
		cp := tv.CodePage
		if cp == "" || cp == "binary" {
			cp = "utf-8"
		}
		text, lbl, _ := decodeBytesWithCodePage(data, cp)
		tv.Enc = lbl
		tv.Lines, tv.LineEOLs = splitViewerTextLines(text)
		tv.CurLine = max(0, len(tv.Lines)-1)
		tv.ensureCaretVisible(bodyH)
		return len(tv.Lines), nil
	}
	f, err := os.Open(filepath.FromSlash(tv.Item.path))
	if err != nil {
		return 0, err
	}
	if _, err := f.Seek(tv.FileSize, io.SeekStart); err != nil {
		f.Close()
		return 0, err
	}
	chunk, err := io.ReadAll(f)
	f.Close()
	if err != nil {
		return 0, err
	}
	if len(chunk) == 0 {
		tv.FileSize = newSize
		return 0, nil
	}
	tv.FileSize = newSize
	tv.RawData = append(tv.RawData, chunk...)
	cp := tv.CodePage
	if cp == "" || cp == "binary" {
		cp = "utf-8"
	}
	text, _, _ := decodeBytesWithCodePage(chunk, cp)
	newLines, newEOLs := splitViewerTextLines(text)
	// 直前末尾に改行がなかった場合は結合するが、通常ログ行は改行後追記される
	if len(tv.Lines) == 1 && tv.Lines[0] == "" && len(newLines) > 0 {
		tv.Lines = newLines
		tv.LineEOLs = newEOLs
	} else {
		tv.Lines = append(tv.Lines, newLines...)
		tv.LineEOLs = append(tv.LineEOLs, newEOLs...)
	}
	if tv.TailCount > 0 && len(tv.Lines) > tv.TailCount {
		drop := len(tv.Lines) - tv.TailCount
		tv.Lines = tv.Lines[drop:]
		tv.LineEOLs = tv.LineEOLs[drop:]
	}
	if len(tv.Lines) > 0 {
		tv.CurLine = len(tv.Lines) - 1
		tv.CurCol = 0
		tv.ensureCaretVisible(bodyH)
	}
	return len(newLines), nil
}

func scheduleWatchTailTick(gen int) tea.Cmd {
	return tea.Tick(350*time.Millisecond, func(time.Time) tea.Msg {
		return watchTailTickMsg{gen: gen}
	})
}

// --- 6. JsonViewer / XmlViewer 構造木ビューア ---

type structTreeNode struct {
	Label    string
	Value    string
	Path     string // JSONPath ($...) または XPath (/...)
	Depth    int
	Expanded bool
	Children []*structTreeNode
	Parent   *structTreeNode
}

type structTreeState struct {
	Kind    string // "json" | "xml"
	Roots   []*structTreeNode
	Flat    []*structTreeNode
	Cursor  int
	Scroll  int
	RawMode bool
}

func (st *structTreeState) rebuildFlat() {
	st.Flat = nil
	var walk func([]*structTreeNode)
	walk = func(nodes []*structTreeNode) {
		for _, n := range nodes {
			st.Flat = append(st.Flat, n)
			if n.Expanded && len(n.Children) > 0 {
				walk(n.Children)
			}
		}
	}
	walk(st.Roots)
	if st.Cursor >= len(st.Flat) {
		st.Cursor = max(0, len(st.Flat)-1)
	}
}

func (st *structTreeState) currentNode() *structTreeNode {
	if st == nil || st.Cursor < 0 || st.Cursor >= len(st.Flat) {
		return nil
	}
	return st.Flat[st.Cursor]
}

func parseJSONStructTree(data []byte) (*structTreeState, error) {
	b := bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var root any
	if err := dec.Decode(&root); err != nil {
		return nil, err
	}
	var build func(label string, val any, path string, depth int, parent *structTreeNode) *structTreeNode
	build = func(label string, val any, p string, depth int, parent *structTreeNode) *structTreeNode {
		node := &structTreeNode{
			Label:    label,
			Path:     p,
			Depth:    depth,
			Expanded: depth < 2,
			Parent:   parent,
		}
		switch v := val.(type) {
		case map[string]any:
			keys := make([]string, 0, len(v))
			for k := range v {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			node.Value = fmt.Sprintf("{%d keys}", len(keys))
			for _, k := range keys {
				childPath := p + "." + k
				if !isSimpleJSONIdent(k) {
					childPath = fmt.Sprintf("%s[%q]", p, k)
				}
				node.Children = append(node.Children, build(k, v[k], childPath, depth+1, node))
			}
		case []any:
			node.Value = fmt.Sprintf("[%d items]", len(v))
			for i, item := range v {
				childPath := fmt.Sprintf("%s[%d]", p, i)
				node.Children = append(node.Children, build(fmt.Sprintf("[%d]", i), item, childPath, depth+1, node))
			}
		case string:
			node.Value = fmt.Sprintf("%q", v)
		case nil:
			node.Value = "null"
		default:
			node.Value = fmt.Sprint(v)
		}
		return node
	}
	rootNode := build("$", root, "$", 0, nil)
	st := &structTreeState{Kind: "json", Roots: []*structTreeNode{rootNode}}
	st.rebuildFlat()
	return st, nil
}

func isSimpleJSONIdent(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		ok := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r == '_' || (i > 0 && r >= '0' && r <= '9')
		if !ok {
			return false
		}
	}
	return true
}

func parseXMLStructTree(data []byte) (*structTreeState, error) {
	b := bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})
	dec := xml.NewDecoder(bytes.NewReader(b))
	var stack []*structTreeNode
	var roots []*structTreeNode

	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			var parent *structTreeNode
			depth := len(stack)
			var siblingIdx int
			if depth > 0 {
				parent = stack[depth-1]
				for _, ch := range parent.Children {
					if ch.Label == t.Name.Local {
						siblingIdx++
					}
				}
			}
			var attrParts []string
			for _, a := range t.Attr {
				attrParts = append(attrParts, fmt.Sprintf(`%s=%q`, a.Name.Local, a.Value))
			}
			basePath := "/" + t.Name.Local
			if parent != nil {
				basePath = parent.Path + "/" + t.Name.Local
			}
			// 同じタグ名が複数ある場合は XPath 述語風に番号を振る (後続も考慮し1始まり表記)
			if parent != nil && siblingIdx > 0 {
				basePath = fmt.Sprintf("%s[%d]", basePath, siblingIdx+1)
			} else if parent != nil {
				basePath = fmt.Sprintf("%s[1]", basePath)
			}
			node := &structTreeNode{
				Label:    t.Name.Local,
				Value:    strings.Join(attrParts, " "),
				Path:     basePath,
				Depth:    depth,
				Expanded: depth < 2,
				Parent:   parent,
			}
			if parent != nil {
				parent.Children = append(parent.Children, node)
			} else {
				roots = append(roots, node)
			}
			stack = append(stack, node)
		case xml.CharData:
			if len(stack) > 0 {
				txt := strings.TrimSpace(string(t))
				if txt != "" {
					cur := stack[len(stack)-1]
					if cur.Value == "" {
						cur.Value = txt
					} else {
						cur.Value += " | " + txt
					}
				}
			}
		case xml.EndElement:
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		}
	}
	if len(roots) == 0 {
		return nil, fmt.Errorf("XML 要素が見つかりません")
	}
	st := &structTreeState{Kind: "xml", Roots: roots}
	st.rebuildFlat()
	return st, nil
}

func (tv *textViewerState) initStructTreeKind(kind string) error {
	raw := tv.RawData
	if len(raw) == 0 && len(tv.Lines) > 0 {
		raw = []byte(strings.Join(tv.Lines, "\n"))
	}
	var (
		st  *structTreeState
		err error
	)
	switch kind {
	case "json":
		st, err = parseJSONStructTree(raw)
	case "xml":
		st, err = parseXMLStructTree(raw)
	default:
		return fmt.Errorf("未対応の構造形式: %s", kind)
	}
	if err != nil {
		return err
	}
	tv.StructTree = st
	return nil
}

func (tv *textViewerState) initStructTreeForItem() {
	ext := strings.ToLower(filepath.Ext(tv.Item.name))
	switch ext {
	case ".json":
		_ = tv.initStructTreeKind("json")
	case ".xml", ".svg", ".plist", ".csproj", ".xaml":
		_ = tv.initStructTreeKind("xml")
	}
}

func (m *model) openStructViewerForItem(it item, kind string) {
	m.openTextViewerFor(it)
	if m.tv.Err != "" {
		return
	}
	if err := m.tv.initStructTreeKind(kind); err != nil {
		m.setStatus(strings.ToUpper(kind)+" 解析エラー (生テキストで表示): "+err.Error(), true)
		return
	}
	m.setStatus(strings.ToUpper(kind)+" ツリー表示 (M:生テキスト切替, Enter:開閉, Y:パスコピー)", false)
}

func (m *model) openOrToggleStructViewer(kind string) tea.Cmd {
	if m.mode == ModeFiler {
		cur := m.current()
		if cur == nil || cur.kind != itFile {
			m.setStatus("ファイルを選択してください", true)
			return nil
		}
		m.openStructViewerForItem(*cur, kind)
		return nil
	}
	if m.tv.StructTree != nil && m.tv.StructTree.Kind == kind {
		m.tv.StructTree.RawMode = !m.tv.StructTree.RawMode
		m.setStatus(fmt.Sprintf("%s ツリー生表示: %v", strings.ToUpper(kind), m.tv.StructTree.RawMode), false)
		return nil
	}
	if err := m.tv.initStructTreeKind(kind); err != nil {
		m.setStatus(strings.ToUpper(kind)+" 解析エラー: "+err.Error(), true)
		return nil
	}
	m.setStatus(strings.ToUpper(kind)+" ツリー表示 (M:生テキスト切替, Enter:開閉, Y:パスコピー)", false)
	return nil
}

func (m *model) renderStructTreeViewer(w, h int) []string {
	st := m.tv.StructTree
	bodyH := max(1, h-2)
	if st.Cursor < st.Scroll {
		st.Scroll = st.Cursor
	}
	if st.Cursor >= st.Scroll+bodyH {
		st.Scroll = st.Cursor - bodyH + 1
	}
	st.Scroll = clampInt(st.Scroll, 0, max(0, len(st.Flat)-bodyH))

	curPath := ""
	if cur := st.currentNode(); cur != nil {
		curPath = cur.Path
	}
	title := fmt.Sprintf(" %s [%s TREE] %dノード  Path: %s",
		m.tv.Item.name, strings.ToUpper(st.Kind), len(st.Flat), curPath)
	out := []string{
		bandStyle(cBand).Render(fit(title, w)),
		stBorder.Render(strings.Repeat("─", w)),
	}
	for i := 0; i < bodyH; i++ {
		idx := st.Scroll + i
		if idx >= len(st.Flat) {
			out = append(out, strings.Repeat(" ", w))
			continue
		}
		n := st.Flat[idx]
		indent := strings.Repeat("  ", n.Depth)
		marker := "  "
		if len(n.Children) > 0 {
			if n.Expanded {
				marker = "▾ "
			} else {
				marker = "▸ "
			}
		}
		lineText := fmt.Sprintf("%s%s%s", indent, marker, n.Label)
		if n.Value != "" {
			lineText += ": " + n.Value
		}
		if idx == st.Cursor {
			out = append(out, lipgloss.NewStyle().Reverse(true).Render(fit(lineText, w)))
		} else {
			out = append(out, fit(lineText, w))
		}
	}
	return out
}

func (m *model) handleStructTreeAction(act string) bool {
	st := m.tv.StructTree
	if st == nil || st.RawMode || m.tv.HexMode {
		return false
	}
	bodyH := max(1, m.bodyH()-2)
	switch act {
	case "up":
		if st.Cursor > 0 {
			st.Cursor--
		}
		if st.Cursor < st.Scroll {
			st.Scroll = st.Cursor
		}
		return true
	case "down":
		if st.Cursor+1 < len(st.Flat) {
			st.Cursor++
		}
		if st.Cursor >= st.Scroll+bodyH {
			st.Scroll = st.Cursor - bodyH + 1
		}
		return true
	case "toggle":
		n := st.currentNode()
		if n != nil && len(n.Children) > 0 {
			n.Expanded = !n.Expanded
			st.rebuildFlat()
		}
		return true
	case "expand":
		n := st.currentNode()
		if n != nil && len(n.Children) > 0 {
			if !n.Expanded {
				n.Expanded = true
				st.rebuildFlat()
			} else if st.Cursor+1 < len(st.Flat) {
				st.Cursor++
			}
		}
		return true
	case "collapse":
		n := st.currentNode()
		if n == nil {
			return true
		}
		if n.Expanded && len(n.Children) > 0 {
			n.Expanded = false
			st.rebuildFlat()
		} else if n.Parent != nil {
			for i, cand := range st.Flat {
				if cand == n.Parent {
					st.Cursor = i
					break
				}
			}
		}
		return true
	case "top":
		st.Cursor = 0
		st.Scroll = 0
		return true
	case "end":
		st.Cursor = max(0, len(st.Flat)-1)
		return true
	}
	return false
}

// --- 7. FunctionList (拡張子別関数・見出し一覧) ---

type functionEntry struct {
	Line int // 0-based
	Text string
}

var (
	reFuncGo   = regexp.MustCompile(`^\s*(?:func\s+(?:\([^)]+\)\s*)?[A-Za-z_]\w*|type\s+[A-Za-z_]\w*\s+(?:struct|interface))`)
	reFuncPy   = regexp.MustCompile(`^\s*(?:async\s+)?(?:def|class)\s+[A-Za-z_]\w*`)
	reFuncJS   = regexp.MustCompile(`^\s*(?:export\s+)?(?:async\s+)?(?:function\s+[A-Za-z_$][\w$]*|class\s+[A-Za-z_$][\w$]*|(?:const|let|var)\s+[A-Za-z_$][\w$]*\s*=\s*(?:async\s+)?(?:\([^)]*\)|[A-Za-z_$][\w$]*)\s*=>)`)
	reFuncRust = regexp.MustCompile(`^\s*(?:pub(?:\([^)]+\))?\s+)?(?:async\s+)?(?:fn|struct|enum|trait|impl)\s+[A-Za-z_]\w*`)
	reFuncMD   = regexp.MustCompile(`^\s*#{1,6}\s+.+`)
	reFuncGen  = regexp.MustCompile(`^\s*(?:func\s+\w+|def\s+\w+|class\s+\w+|function\s+\w+|sub\s+\w+)`)
)

func extractFunctionEntries(filename string, lines []string) []functionEntry {
	ext := strings.ToLower(filepath.Ext(filename))
	var re *regexp.Regexp
	switch ext {
	case ".go":
		re = reFuncGo
	case ".py":
		re = reFuncPy
	case ".js", ".ts", ".jsx", ".tsx", ".mjs":
		re = reFuncJS
	case ".rs":
		re = reFuncRust
	case ".md", ".markdown", ".mdx":
		re = reFuncMD
	default:
		re = reFuncGen
	}
	var out []functionEntry
	for i, l := range lines {
		if re.MatchString(l) {
			out = append(out, functionEntry{Line: i, Text: strings.TrimSpace(l)})
		}
	}
	return out
}

func (m *model) openFunctionListOverlay() {
	entries := extractFunctionEntries(m.tv.Item.name, m.tv.Lines)
	if len(entries) == 0 {
		m.setStatus("関数・見出しが見つかりません: "+m.tv.Item.name, false)
		return
	}
	var items []choiceItem
	sel := 0
	for i, e := range entries {
		if e.Line <= m.tv.CurLine {
			sel = i
		}
		items = append(items, choiceItem{
			Label:   fmt.Sprintf("L%5d: %s", e.Line+1, e.Text),
			Payload: e.Line,
		})
	}
	m.openViewerListOverlay(ovFunctionList, "functions", "関数・見出し一覧 ("+m.tv.Item.name+")", "関数名・見出し", items, sel)
}

// --- 8. ビューア内行マーク ---

func (m *model) toggleViewerLineMark() {
	if m.tv.Marks == nil {
		m.tv.Marks = map[int]string{}
	}
	ln := m.tv.CurLine
	if _, ok := m.tv.Marks[ln]; ok {
		delete(m.tv.Marks, ln)
		m.setStatus(fmt.Sprintf("行マーク解除: L%d", ln+1), false)
		return
	}
	m.tv.Marks[ln] = strings.TrimSpace(m.tv.currentLineText())
	m.setStatus(fmt.Sprintf("行マーク登録: L%d", ln+1), false)
}

func (m *model) openViewerLineMarkList() {
	if len(m.tv.Marks) == 0 {
		m.setStatus("このテキストに行マークはありません", false)
		return
	}
	lines := make([]int, 0, len(m.tv.Marks))
	for l := range m.tv.Marks {
		lines = append(lines, l)
	}
	sort.Ints(lines)
	var items []choiceItem
	for _, l := range lines {
		preview := strings.TrimSpace(m.tv.Marks[l])
		if preview == "" && l >= 0 && l < len(m.tv.Lines) {
			preview = strings.TrimSpace(m.tv.Lines[l])
		}
		items = append(items, choiceItem{
			Label:   fmt.Sprintf("L%5d: %s", l+1, preview),
			Payload: l,
		})
	}
	m.openViewerListOverlay(ovLineMarkList, "linemarks", "行マーク一覧 ("+m.tv.Item.name+")", "行番号・内容", items, 0)
}

func (m *model) jumpViewerLineMark(dir int) {
	if len(m.tv.Marks) == 0 {
		m.setStatus("このテキストに行マークはありません", false)
		return
	}
	lines := make([]int, 0, len(m.tv.Marks))
	for l := range m.tv.Marks {
		lines = append(lines, l)
	}
	sort.Ints(lines)
	target := lines[0]
	if dir >= 0 {
		found := false
		for _, l := range lines {
			if l > m.tv.CurLine {
				target = l
				found = true
				break
			}
		}
		if !found {
			target = lines[0]
		}
	} else {
		target = lines[len(lines)-1]
		for i := len(lines) - 1; i >= 0; i-- {
			if lines[i] < m.tv.CurLine {
				target = lines[i]
				break
			}
		}
	}
	m.tv.jumpToLine(target+1, max(1, m.bodyH()-2), false)
	m.setStatus(fmt.Sprintf("行マークへ移動: L%d", target+1), false)
}

// --- 9. 対応括弧ジャンプ (SearchPair / %) ---

func (tv *textViewerState) findMatchingPair(bodyH int) (int, int, bool) {
	if len(tv.Lines) == 0 {
		return 0, 0, false
	}
	line := tv.Lines[tv.CurLine]
	tw := tv.effectiveTabWidth()
	clusters, _ := lineClusters(line, tw)

	type bracketPair struct {
		open, close string
		dir         int
	}
	pairs := map[string]bracketPair{
		"(": {"(", ")", 1},
		"[": {"[", "]", 1},
		"{": {"{", "}", 1},
		"<": {"<", ">", 1},
		")": {"(", ")", -1},
		"]": {"[", "]", -1},
		"}": {"{", "}", -1},
		">": {"<", ">", -1},
	}

	startIdx := -1
	for i, cl := range clusters {
		if cl.colStart <= tv.CurCol && tv.CurCol < cl.colEnd {
			if _, ok := pairs[cl.text]; ok {
				startIdx = i
			}
			break
		}
	}
	// カーソル上に括弧がなければ、同じ行の右側の最初の括弧を探す (Vim % と同じ挙動)
	if startIdx < 0 {
		for i, cl := range clusters {
			if cl.colStart >= tv.CurCol {
				if _, ok := pairs[cl.text]; ok {
					startIdx = i
					break
				}
			}
		}
	}
	if startIdx < 0 {
		return 0, 0, false
	}

	bp := pairs[clusters[startIdx].text]
	depth := 1
	if bp.dir > 0 {
		for l := tv.CurLine; l < len(tv.Lines); l++ {
			cls, _ := lineClusters(tv.Lines[l], tw)
			from := 0
			if l == tv.CurLine {
				from = startIdx + 1
			}
			for i := from; i < len(cls); i++ {
				if cls[i].text == bp.open {
					depth++
				} else if cls[i].text == bp.close {
					depth--
					if depth == 0 {
						tv.CurLine = l
						tv.CurCol = cls[i].colStart
						tv.WantCol = tv.CurCol
						tv.ensureCaretVisible(bodyH)
						return l, cls[i].colStart, true
					}
				}
			}
		}
	} else {
		for l := tv.CurLine; l >= 0; l-- {
			cls, _ := lineClusters(tv.Lines[l], tw)
			from := len(cls) - 1
			if l == tv.CurLine {
				from = startIdx - 1
			}
			for i := from; i >= 0; i-- {
				if cls[i].text == bp.close {
					depth++
				} else if cls[i].text == bp.open {
					depth--
					if depth == 0 {
						tv.CurLine = l
						tv.CurCol = cls[i].colStart
						tv.WantCol = tv.CurCol
						tv.ensureCaretVisible(bodyH)
						return l, cls[i].colStart, true
					}
				}
			}
		}
	}
	return 0, 0, false
}

// --- 10. URL 抽出 & ブラウザで開く (OpenURL) ---

var (
	reViewerURL = regexp.MustCompile(`https?://[^\s<>"'\)\]]+`)
	urlOpenHook func(string) error
)

func (tv *textViewerState) extractURLNearCaret() string {
	if len(tv.Lines) == 0 {
		return ""
	}
	tw := tv.effectiveTabWidth()
	pickOnLine := func(line string, col int, preferCol bool) string {
		locs := reViewerURL.FindAllStringIndex(line, -1)
		if len(locs) == 0 {
			return ""
		}
		if preferCol {
			cls, _ := lineClusters(line, tw)
			byteOff := len(line)
			for _, cl := range cls {
				if col < cl.colEnd {
					byteOff = cl.byteStart
					break
				}
			}
			for _, loc := range locs {
				if byteOff >= loc[0] && byteOff <= loc[1] {
					return strings.TrimRight(line[loc[0]:loc[1]], ".,;:")
				}
			}
		}
		return strings.TrimRight(line[locs[0][0]:locs[0][1]], ".,;:")
	}

	if u := pickOnLine(tv.Lines[tv.CurLine], tv.CurCol, true); u != "" {
		return u
	}
	for off := 1; off <= 3; off++ {
		if tv.CurLine+off < len(tv.Lines) {
			if u := pickOnLine(tv.Lines[tv.CurLine+off], 0, false); u != "" {
				return u
			}
		}
		if tv.CurLine-off >= 0 {
			if u := pickOnLine(tv.Lines[tv.CurLine-off], 0, false); u != "" {
				return u
			}
		}
	}
	return ""
}

func (m *model) openURLInViewerCmd() tea.Cmd {
	u := m.tv.extractURLNearCaret()
	if u == "" {
		m.setStatus("カーソル付近に URL が見つかりません", false)
		return nil
	}
	if urlOpenHook != nil {
		if err := urlOpenHook(u); err != nil {
			m.setStatus("URL 起動失敗: "+err.Error(), true)
		} else {
			m.setStatus("URL を開いた: "+u, false)
		}
		return nil
	}
	if m.cfg.DryRun {
		m.setStatus("[dry-run] URL を開く: "+u, false)
		return nil
	}
	m.setStatus("URL をブラウザで開いている: "+u, false)
	return func() tea.Msg {
		_, err := openLocal(u, false, false)
		return openMsg{key: m.tv.Item.key(), local: u, how: "URL", err: err}
	}
}
