package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/rivo/uniseg"
)

const maxTextViewBytes = 4 << 20 // 4 MB まで内蔵ビューアで扱う

type textSelMode int

const (
	tvSelNone textSelMode = iota
	tvSelChar
	tvSelLine
	tvSelBox
)

func (m textSelMode) label() string {
	switch m {
	case tvSelChar:
		return "選択"
	case tvSelLine:
		return "行選択"
	case tvSelBox:
		return "箱選択"
	default:
		return ""
	}
}

type textViewerState struct {
	Item       item
	Lines      []string
	LineEOLs   []string
	RawData    []byte
	RawMD      bool // Markdown を整形せず生ソースで出す
	mdCache    []string
	mdW        int
	Enc        string
	CodePage   string
	HexMode    bool
	HexLines   []string
	ShowLineNo bool
	WordWrap   bool
	Scroll     int

	// キャレット・選択・表示強化・TAIL/構造ビューア
	CurLine  int
	CurCol   int
	WantCol  int
	HorizOff int
	TabWidth int

	SelMode       textSelMode
	SelSticky     bool
	SelAnchorLine int
	SelAnchorCol  int

	Highlight  bool
	FixedLen   bool
	ShowTAB    bool
	ShowCR     bool
	Truncated  bool
	FileSize   int64
	TailView   bool
	TailRev    bool
	TailCount  int
	TailOffset int64
	WatchTail  bool
	WatchGen   int

	SearchStartLine   int
	SearchStartCol    int
	SearchStartScroll int
	SearchSaved       bool

	Marks      map[int]string
	StructTree *structTreeState

	Search     string
	SearchRe   *regexp.Regexp
	MatchLines []int
	MatchIdx   int
	Err        string
}

type tvCluster struct {
	text      string
	byteStart int
	byteEnd   int
	colStart  int
	colEnd    int
	isTab     bool
}

func clampInt(v, lo, hi int) int {
	if hi < lo {
		return lo
	}
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func (tv *textViewerState) effectiveTabWidth() int {
	if tv.TabWidth <= 0 {
		return 4
	}
	return tv.TabWidth
}

func cleanViewerLineKeepTab(s string) string {
	s = ansi.Strip(s)
	return strings.Map(func(r rune) rune {
		if r == '\t' {
			return r
		}
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) {
			return -1
		}
		return r
	}, s)
}

func splitViewerTextLines(text string) ([]string, []string) {
	if text == "" {
		return []string{""}, []string{""}
	}
	var rawLines []string
	var eols []string
	start := 0
	for i := 0; i < len(text); i++ {
		if text[i] == '\r' {
			rawLines = append(rawLines, cleanViewerLineKeepTab(text[start:i]))
			if i+1 < len(text) && text[i+1] == '\n' {
				eols = append(eols, "CRLF")
				i++
			} else {
				eols = append(eols, "CR")
			}
			start = i + 1
		} else if text[i] == '\n' {
			rawLines = append(rawLines, cleanViewerLineKeepTab(text[start:i]))
			eols = append(eols, "LF")
			start = i + 1
		}
	}
	// 末尾改行直後の空末尾要素は落とす
	if start < len(text) {
		rawLines = append(rawLines, cleanViewerLineKeepTab(text[start:]))
		eols = append(eols, "")
	} else if len(rawLines) == 0 {
		rawLines = []string{""}
		eols = []string{""}
	}
	return rawLines, eols
}

func lineClusters(line string, tabW int) ([]tvCluster, int) {
	if tabW <= 0 {
		tabW = 4
	}
	var out []tvCluster
	col := 0
	gr := uniseg.NewGraphemes(line)
	for gr.Next() {
		b0, b1 := gr.Positions()
		txt := gr.Str()
		isTab := txt == "\t"
		w := 0
		if isTab {
			w = tabW - (col % tabW)
			if w <= 0 {
				w = tabW
			}
		} else {
			w = gr.Width()
			if w < 0 {
				w = 0
			}
		}
		out = append(out, tvCluster{
			text:      txt,
			byteStart: b0,
			byteEnd:   b1,
			colStart:  col,
			colEnd:    col + w,
			isTab:     isTab,
		})
		col += w
	}
	return out, col
}

func lineDisplayWidth(line string, tabW int) int {
	_, w := lineClusters(line, tabW)
	return w
}

func snapCol(line string, col, tabW int) int {
	clusters, totalW := lineClusters(line, tabW)
	if col <= 0 || len(clusters) == 0 {
		return 0
	}
	if col >= totalW {
		return totalW
	}
	for _, cl := range clusters {
		if col < cl.colEnd {
			return cl.colStart
		}
	}
	return totalW
}

func moveCaretCluster(line string, col, delta, tabW int) int {
	clusters, totalW := lineClusters(line, tabW)
	if len(clusters) == 0 {
		return 0
	}
	if delta == 0 {
		return snapCol(line, col, tabW)
	}
	// 境界位置配列: [cl[0].colStart, ..., cl[n-1].colStart, totalW]
	bounds := make([]int, 0, len(clusters)+1)
	for _, cl := range clusters {
		bounds = append(bounds, cl.colStart)
	}
	bounds = append(bounds, totalW)

	curIdx := len(bounds) - 1
	for i := 0; i < len(clusters); i++ {
		if col < clusters[i].colEnd {
			curIdx = i
			break
		}
	}
	ni := curIdx + delta
	if ni < 0 {
		ni = 0
	}
	if ni >= len(bounds) {
		ni = len(bounds) - 1
	}
	return bounds[ni]
}

func sliceDisplayRange(line string, startCol, endCol, tabW int) string {
	if endCol <= startCol {
		return ""
	}
	clusters, _ := lineClusters(line, tabW)
	var sb strings.Builder
	for _, cl := range clusters {
		if cl.colEnd <= startCol {
			continue
		}
		if cl.colStart >= endCol {
			break
		}
		sb.WriteString(cl.text)
	}
	return sb.String()
}

func clusterWidthAt(line string, col, tabW int) int {
	clusters, totalW := lineClusters(line, tabW)
	if col >= totalW {
		return 0
	}
	for _, cl := range clusters {
		if col < cl.colEnd {
			return cl.colEnd - cl.colStart
		}
	}
	return 0
}

func loadTextViewer(cfg Config, it item, savedScroll int, rawMD bool) textViewerState {
	tv := textViewerState{
		Item:       it,
		ShowLineNo: true,
		WordWrap:   true,
		Highlight:  true,
		TabWidth:   4,
		RawMD:      rawMD,
		MatchIdx:   -1,
		Marks:      map[int]string{},
	}
	var data []byte
	var err error
	if it.inZip() {
		if it.size > maxZipReadBytes {
			tv.Err = fmt.Sprintf("アーカイブ内ファイルは上限 (%s) を超えている", humanSize(maxZipReadBytes))
			return tv
		}
		var totalSz int64
		data, totalSz, _, err = readArchiveEntryBytes(nil, it, maxZipReadBytes+1)
		if err == nil && (totalSz > maxZipReadBytes || int64(len(data)) > maxZipReadBytes) {
			tv.Err = fmt.Sprintf("アーカイブ内ファイルは上限 (%s) を超えている", humanSize(maxZipReadBytes))
			return tv
		}
		tv.FileSize = totalSz
	} else if it.remote() {
		var rsz int64
		data, rsz, _, err = cfg.remoteHead(it.machine, it.path, maxTextViewBytes)
		tv.FileSize = rsz
		if rsz > maxTextViewBytes {
			tv.Truncated = true
		}
	} else {
		f, oerr := os.Open(filepath.FromSlash(it.path))
		if oerr != nil {
			err = oerr
		} else {
			if st, serr := f.Stat(); serr == nil {
				tv.FileSize = st.Size()
			}
			buf := make([]byte, maxTextViewBytes+1)
			n, rerr := f.Read(buf)
			f.Close()
			if rerr != nil && n == 0 {
				err = rerr
			} else {
				if n > maxTextViewBytes {
					n = maxTextViewBytes
					tv.Truncated = true
				}
				data = buf[:n]
			}
		}
	}
	if err != nil {
		tv.Err = err.Error()
		return tv
	}
	tv.RawData = data
	if tv.FileSize == 0 {
		tv.FileSize = int64(len(data))
	}
	tv.HexLines = hexLines(data, 16)
	text, enc, ok := decodeText(data, len(data) >= maxTextViewBytes)
	if !ok {
		tv.Enc = "バイナリ"
		tv.CodePage = "binary"
		tv.HexMode = true
		tv.Lines = tv.HexLines
		tv.LineEOLs = make([]string, len(tv.Lines))
	} else {
		tv.Enc = enc
		tv.CodePage = codePageFromEncLabel(enc)
		tv.Lines, tv.LineEOLs = splitViewerTextLines(text)
	}
	if savedScroll > 0 && savedScroll < len(tv.Lines) {
		tv.Scroll = savedScroll
		tv.CurLine = savedScroll
	}
	return tv
}

// loadTextViewerLines は文字列スライスからテキストビューア状態を作る (git show / diff 等用)。
func loadTextViewerLines(label, enc string, lines []string) textViewerState {
	if enc == "" {
		enc = "UTF-8"
	}
	cleaned := make([]string, len(lines))
	for i, l := range lines {
		cleaned[i] = cleanViewerLineKeepTab(l)
	}
	if len(cleaned) == 0 {
		cleaned = []string{"(空)"}
	}
	return textViewerState{
		Item:       item{name: label, path: label, kind: itFile},
		Lines:      cleaned,
		LineEOLs:   make([]string, len(cleaned)),
		Enc:        enc,
		CodePage:   codePageFromEncLabel(enc),
		ShowLineNo: true,
		WordWrap:   true,
		Highlight:  true,
		TabWidth:   4,
		MatchIdx:   -1,
		Marks:      map[int]string{},
	}
}

func hexLines(b []byte, limit int) []string {
	if limit > 0 && len(b) > limit*4096 {
		b = b[:limit*4096]
	}
	var out []string
	for off := 0; off < len(b); off += 16 {
		end := min(off+16, len(b))
		var hx, asc strings.Builder
		for i := 0; i < 16; i++ {
			if i == 8 {
				hx.WriteByte(' ')
			}
			if off+i < end {
				c := b[off+i]
				hx.WriteString(fmt.Sprintf("%02x ", c))
				if c >= 0x20 && c < 0x7f {
					asc.WriteByte(c)
				} else {
					asc.WriteByte('.')
				}
			} else {
				hx.WriteString("   ")
			}
		}
		out = append(out, fmt.Sprintf("%08x  %s |%s|", off, hx.String(), asc.String()))
	}
	if len(out) == 0 {
		return []string{"(空ファイル)"}
	}
	return out
}

func (tv *textViewerState) currentLineText() string {
	if len(tv.Lines) == 0 || tv.CurLine < 0 || tv.CurLine >= len(tv.Lines) {
		return ""
	}
	return tv.Lines[tv.CurLine]
}

func (tv *textViewerState) hasSelection() bool {
	return tv.SelMode != tvSelNone && len(tv.Lines) > 0
}

func (tv *textViewerState) clearSelection() {
	tv.SelMode = tvSelNone
	tv.SelSticky = false
	tv.SelAnchorLine = 0
	tv.SelAnchorCol = 0
}

func (tv *textViewerState) startOrToggleSelection(mode textSelMode) {
	if tv.SelMode == mode {
		tv.clearSelection()
		return
	}
	tv.SelMode = mode
	tv.SelSticky = true
	tv.SelAnchorLine = tv.CurLine
	tv.SelAnchorCol = tv.CurCol
}

func (tv *textViewerState) ensureSelAnchor(extend bool, defaultMode textSelMode) {
	if !extend {
		if !tv.SelSticky {
			tv.clearSelection()
		}
		return
	}
	if tv.SelMode == tvSelNone {
		if defaultMode == tvSelNone {
			defaultMode = tvSelChar
		}
		tv.SelMode = defaultMode
		tv.SelSticky = false
		tv.SelAnchorLine = tv.CurLine
		tv.SelAnchorCol = tv.CurCol
	}
}

func (tv *textViewerState) selNormalizedRange() (sl, sc, el, ec int, ok bool) {
	if tv.SelMode == tvSelNone || len(tv.Lines) == 0 {
		return 0, 0, 0, 0, false
	}
	aL, aC := clampInt(tv.SelAnchorLine, 0, len(tv.Lines)-1), max(0, tv.SelAnchorCol)
	cL, cC := clampInt(tv.CurLine, 0, len(tv.Lines)-1), max(0, tv.CurCol)
	switch tv.SelMode {
	case tvSelLine:
		if aL <= cL {
			return aL, 0, cL, lineDisplayWidth(tv.Lines[cL], tv.effectiveTabWidth()), true
		}
		return cL, 0, aL, lineDisplayWidth(tv.Lines[aL], tv.effectiveTabWidth()), true
	case tvSelBox:
		sl, el = min(aL, cL), max(aL, cL)
		sc, ec = min(aC, cC), max(aC, cC)
		return sl, sc, el, ec, true
	case tvSelChar:
		if aL < cL || (aL == cL && aC <= cC) {
			return aL, aC, cL, cC, true
		}
		return cL, cC, aL, aC, true
	}
	return 0, 0, 0, 0, false
}

func (tv *textViewerState) selectedText() string {
	sl, sc, el, ec, ok := tv.selNormalizedRange()
	if !ok {
		return ""
	}
	tw := tv.effectiveTabWidth()
	switch tv.SelMode {
	case tvSelLine:
		return strings.Join(tv.Lines[sl:el+1], "\n")
	case tvSelBox:
		if ec == sc {
			w := clusterWidthAt(tv.Lines[sl], sc, tw)
			if w <= 0 {
				w = 1
			}
			ec = sc + w
		}
		var out []string
		for l := sl; l <= el; l++ {
			out = append(out, sliceDisplayRange(tv.Lines[l], sc, ec, tw))
		}
		return strings.Join(out, "\n")
	case tvSelChar:
		if sl == el {
			if sc == ec {
				w := clusterWidthAt(tv.Lines[sl], sc, tw)
				if w <= 0 {
					return ""
				}
				return sliceDisplayRange(tv.Lines[sl], sc, sc+w, tw)
			}
			return sliceDisplayRange(tv.Lines[sl], sc, ec, tw)
		}
		var out []string
		firstW := lineDisplayWidth(tv.Lines[sl], tw)
		out = append(out, sliceDisplayRange(tv.Lines[sl], sc, firstW, tw))
		for l := sl + 1; l < el; l++ {
			out = append(out, tv.Lines[l])
		}
		out = append(out, sliceDisplayRange(tv.Lines[el], 0, ec, tw))
		return strings.Join(out, "\n")
	}
	return ""
}

func (tv *textViewerState) ensureCaretVisible(bodyH int) {
	if len(tv.Lines) == 0 {
		tv.CurLine, tv.CurCol, tv.Scroll = 0, 0, 0
		return
	}
	tv.CurLine = clampInt(tv.CurLine, 0, len(tv.Lines)-1)
	if bodyH <= 0 {
		bodyH = 20
	}
	if tv.CurLine < tv.Scroll {
		tv.Scroll = tv.CurLine
	} else if tv.CurLine >= tv.Scroll+bodyH {
		tv.Scroll = tv.CurLine - bodyH + 1
	}
	if tv.Scroll < 0 {
		tv.Scroll = 0
	}
	if tv.Scroll >= len(tv.Lines) {
		tv.Scroll = len(tv.Lines) - 1
	}
}

func (tv *textViewerState) moveCaretLines(delta, bodyH int, extend bool) {
	if len(tv.Lines) == 0 {
		return
	}
	tv.ensureSelAnchor(extend, tvSelChar)
	tv.CurLine = clampInt(tv.CurLine+delta, 0, len(tv.Lines)-1)
	tv.CurCol = snapCol(tv.Lines[tv.CurLine], tv.WantCol, tv.effectiveTabWidth())
	tv.ensureCaretVisible(bodyH)
}

func (tv *textViewerState) pageMove(pages, bodyH int, extend bool) {
	if len(tv.Lines) == 0 {
		return
	}
	if bodyH <= 0 {
		bodyH = 20
	}
	tv.ensureSelAnchor(extend, tvSelChar)
	step := max(bodyH-2, 3) * pages
	tv.CurLine = clampInt(tv.CurLine+step, 0, len(tv.Lines)-1)
	tv.CurCol = snapCol(tv.Lines[tv.CurLine], tv.WantCol, tv.effectiveTabWidth())
	tv.Scroll = clampInt(tv.Scroll+step, 0, max(0, len(tv.Lines)-1))
	tv.ensureCaretVisible(bodyH)
}

func (tv *textViewerState) moveCaretHoriz(delta, bodyH int, extend bool) {
	if len(tv.Lines) == 0 {
		return
	}
	tv.ensureSelAnchor(extend, tvSelChar)
	tw := tv.effectiveTabWidth()
	if tv.SelMode == tvSelBox {
		// 箱型選択中は行をまたがず、行末を超えた列も移動可 (矩形列揃え)
		if delta > 0 {
			tv.CurCol += delta
		} else {
			tv.CurCol = max(0, tv.CurCol+delta)
		}
		tv.WantCol = tv.CurCol
		tv.ensureCaretVisible(bodyH)
		return
	}
	line := tv.Lines[tv.CurLine]
	totalW := lineDisplayWidth(line, tw)
	if delta > 0 {
		for i := 0; i < delta; i++ {
			if tv.CurCol >= totalW {
				if tv.CurLine+1 < len(tv.Lines) {
					tv.CurLine++
					tv.CurCol = 0
					line = tv.Lines[tv.CurLine]
					totalW = lineDisplayWidth(line, tw)
				}
			} else {
				tv.CurCol = moveCaretCluster(line, tv.CurCol, 1, tw)
			}
		}
	} else if delta < 0 {
		for i := 0; i < -delta; i++ {
			if tv.CurCol <= 0 {
				if tv.CurLine > 0 {
					tv.CurLine--
					line = tv.Lines[tv.CurLine]
					totalW = lineDisplayWidth(line, tw)
					tv.CurCol = totalW
				}
			} else {
				tv.CurCol = moveCaretCluster(line, tv.CurCol, -1, tw)
			}
		}
	}
	tv.WantCol = tv.CurCol
	tv.ensureCaretVisible(bodyH)
}

func (tv *textViewerState) moveCaretLineEdge(end bool, bodyH int, extend bool) {
	if len(tv.Lines) == 0 {
		return
	}
	tv.ensureSelAnchor(extend, tvSelChar)
	if end {
		tv.CurCol = lineDisplayWidth(tv.Lines[tv.CurLine], tv.effectiveTabWidth())
	} else {
		tv.CurCol = 0
	}
	tv.WantCol = tv.CurCol
	tv.ensureCaretVisible(bodyH)
}

func (tv *textViewerState) jumpToLine(line1Based, bodyH int, extend bool) {
	if len(tv.Lines) == 0 {
		return
	}
	tv.ensureSelAnchor(extend, tvSelChar)
	tv.CurLine = clampInt(line1Based-1, 0, len(tv.Lines)-1)
	tv.CurCol = 0
	tv.WantCol = 0
	tv.Scroll = tv.CurLine
	tv.ensureCaretVisible(bodyH)
}

func (tv *textViewerState) selectCurWord() bool {
	if len(tv.Lines) == 0 {
		return false
	}
	line := tv.Lines[tv.CurLine]
	tw := tv.effectiveTabWidth()
	clusters, _ := lineClusters(line, tw)
	if len(clusters) == 0 {
		return false
	}
	idx := len(clusters) - 1
	for i, cl := range clusters {
		if tv.CurCol < cl.colEnd {
			idx = i
			break
		}
	}
	isWord := func(s string) bool {
		for _, r := range s {
			if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r >= 0x3040 {
				return true
			}
		}
		return false
	}
	if !isWord(clusters[idx].text) {
		tv.SelMode = tvSelChar
		tv.SelAnchorLine = tv.CurLine
		tv.SelAnchorCol = clusters[idx].colStart
		tv.CurCol = clusters[idx].colEnd
		tv.WantCol = tv.CurCol
		return true
	}
	l, r := idx, idx
	for l > 0 && isWord(clusters[l-1].text) {
		l--
	}
	for r+1 < len(clusters) && isWord(clusters[r+1].text) {
		r++
	}
	tv.SelMode = tvSelChar
	tv.SelAnchorLine = tv.CurLine
	tv.SelAnchorCol = clusters[l].colStart
	tv.CurCol = clusters[r].colEnd
	tv.WantCol = tv.CurCol
	return true
}

func (tv *textViewerState) selectAll() {
	if len(tv.Lines) == 0 {
		return
	}
	last := len(tv.Lines) - 1
	tv.SelMode = tvSelChar
	tv.SelAnchorLine = 0
	tv.SelAnchorCol = 0
	tv.CurLine = last
	tv.CurCol = lineDisplayWidth(tv.Lines[last], tv.effectiveTabWidth())
	tv.WantCol = tv.CurCol
}

func isWordStartRune(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r >= 0x3040
}

func clusterClass(s string) int {
	if s == "" || s == " " || s == "\t" {
		return 0
	}
	for _, r := range s {
		if isWordStartRune(r) {
			return 1
		}
	}
	return 2
}

func (tv *textViewerState) moveWord(delta, bodyH int, extend bool) {
	if len(tv.Lines) == 0 {
		return
	}
	tv.ensureSelAnchor(extend, tvSelChar)
	tw := tv.effectiveTabWidth()
	if delta >= 0 {
		for step := 0; step < delta; step++ {
			line := tv.Lines[tv.CurLine]
			clusters, totalW := lineClusters(line, tw)
			idx := 0
			for idx < len(clusters) && clusters[idx].colEnd <= tv.CurCol {
				idx++
			}
			if idx >= len(clusters) {
				if tv.CurLine+1 < len(tv.Lines) {
					tv.CurLine++
					line = tv.Lines[tv.CurLine]
					clusters, _ = lineClusters(line, tw)
					idx = 0
					for idx < len(clusters) && clusterClass(clusters[idx].text) == 0 {
						idx++
					}
					if idx < len(clusters) {
						tv.CurCol = clusters[idx].colStart
					} else {
						tv.CurCol = 0
					}
				} else {
					tv.CurCol = totalW
				}
				continue
			}
			startCls := clusterClass(clusters[idx].text)
			if startCls != 0 {
				for idx < len(clusters) && clusterClass(clusters[idx].text) == startCls {
					idx++
				}
			}
			for idx < len(clusters) && clusterClass(clusters[idx].text) == 0 {
				idx++
			}
			if idx < len(clusters) {
				tv.CurCol = clusters[idx].colStart
			} else {
				tv.CurCol = totalW
			}
		}
	} else {
		for step := 0; step < -delta; step++ {
			line := tv.Lines[tv.CurLine]
			clusters, _ := lineClusters(line, tw)
			if tv.CurCol <= 0 || len(clusters) == 0 {
				if tv.CurLine > 0 {
					tv.CurLine--
					line = tv.Lines[tv.CurLine]
					clusters, _ = lineClusters(line, tw)
					i := len(clusters) - 1
					for i >= 0 && clusterClass(clusters[i].text) == 0 {
						i--
					}
					if i >= 0 {
						c := clusterClass(clusters[i].text)
						for i > 0 && clusterClass(clusters[i-1].text) == c {
							i--
						}
						tv.CurCol = clusters[i].colStart
					} else {
						tv.CurCol = 0
					}
				}
				continue
			}
			i := len(clusters) - 1
			for i >= 0 && clusters[i].colStart >= tv.CurCol {
				i--
			}
			for i >= 0 && clusterClass(clusters[i].text) == 0 {
				i--
			}
			if i >= 0 {
				c := clusterClass(clusters[i].text)
				for i > 0 && clusterClass(clusters[i-1].text) == c {
					i--
				}
				tv.CurCol = clusters[i].colStart
			} else {
				tv.CurCol = 0
			}
		}
	}
	tv.WantCol = tv.CurCol
	tv.ensureCaretVisible(bodyH)
}

func (tv *textViewerState) sourceLines() []string {
	if tv.HexMode {
		return tv.HexLines
	}
	if tv.FixedLen {
		if formatted, ok := formatFixedLenLines(tv.Lines); ok {
			return formatted
		}
	}
	return tv.Lines
}

func (tv *textViewerState) updateSearch(q string) {
	tv.Search = q
	tv.SearchRe = nil
	tv.MatchLines = nil
	tv.MatchIdx = -1
	if q == "" {
		return
	}
	var re *regexp.Regexp
	if len(q) >= 2 && strings.HasPrefix(q, "/") && strings.HasSuffix(q, "/") {
		re, _ = regexp.Compile("(?i)" + q[1:len(q)-1])
	} else {
		re, _ = regexp.Compile("(?i)" + regexp.QuoteMeta(q))
	}
	tv.SearchRe = re
	lines := tv.sourceLines()
	for i, l := range lines {
		if (re != nil && re.MatchString(l)) || (re == nil && strings.Contains(strings.ToLower(l), strings.ToLower(q))) {
			tv.MatchLines = append(tv.MatchLines, i)
		}
	}
	if len(tv.MatchLines) > 0 {
		for i, ln := range tv.MatchLines {
			if ln >= tv.Scroll {
				tv.MatchIdx = i
				tv.Scroll = ln
				if !tv.HexMode && !tv.FixedLen {
					tv.CurLine = ln
					tv.CurCol = 0
				}
				return
			}
		}
		tv.MatchIdx = 0
		tv.Scroll = tv.MatchLines[0]
		if !tv.HexMode && !tv.FixedLen {
			tv.CurLine = tv.MatchLines[0]
			tv.CurCol = 0
		}
	}
}

func (tv *textViewerState) jumpMatch(dir int) {
	if len(tv.MatchLines) == 0 {
		return
	}
	if tv.MatchIdx < 0 {
		tv.MatchIdx = 0
	} else {
		tv.MatchIdx = (tv.MatchIdx + dir + len(tv.MatchLines)) % len(tv.MatchLines)
	}
	ln := tv.MatchLines[tv.MatchIdx]
	tv.Scroll = ln
	if !tv.HexMode && !tv.FixedLen {
		tv.CurLine = ln
		tv.CurCol = 0
	}
}

func expandTabsAndControlMarks(line string, tw int, showTab bool, eol string, showCR bool) string {
	clusters, _ := lineClusters(line, tw)
	var sb strings.Builder
	for _, cl := range clusters {
		if cl.isTab {
			w := cl.colEnd - cl.colStart
			if showTab {
				sb.WriteRune('»')
				if w > 1 {
					sb.WriteString(strings.Repeat(" ", w-1))
				}
			} else {
				sb.WriteString(strings.Repeat(" ", w))
			}
		} else {
			sb.WriteString(cl.text)
		}
	}
	if showCR && eol != "" {
		switch eol {
		case "CRLF":
			sb.WriteString("↵")
		case "LF":
			sb.WriteString("↓")
		case "CR":
			sb.WriteString("←")
		}
	}
	return sb.String()
}

var (
	stTVCaret   = lipgloss.NewStyle().Reverse(true)
	stTVSel     = lipgloss.NewStyle().Background(lipgloss.Color("24")).Foreground(lipgloss.Color("255"))
	stTVSearchH = lipgloss.NewStyle().Background(lipgloss.Color("220")).Foreground(lipgloss.Color("0")).Bold(true)
)

func (tv *textViewerState) styleViewerDisplayLine(rawLineIdx int, rawLine, dispLine string, baseCol int) string {
	tw := tv.effectiveTabWidth()
	if tv.CurLine < 0 {
		tv.CurLine = 0
	}
	// 検索一致位置をディスプレイ列単位で収集
	var matchCols [][2]int
	if tv.Highlight && tv.Search != "" && !tv.FixedLen {
		clusters, _ := lineClusters(rawLine, tw)
		colAtByte := func(bo int) int {
			for _, cl := range clusters {
				if bo <= cl.byteStart {
					return cl.colStart
				}
				if bo < cl.byteEnd {
					return cl.colStart
				}
			}
			if len(clusters) > 0 {
				return clusters[len(clusters)-1].colEnd
			}
			return 0
		}
		if tv.SearchRe != nil {
			for _, loc := range tv.SearchRe.FindAllStringIndex(rawLine, -1) {
				matchCols = append(matchCols, [2]int{colAtByte(loc[0]), colAtByte(loc[1])})
			}
		}
	}
	sl, sc, el, ec, hasSel := tv.selNormalizedRange()
	inSelCol := func(c int) bool {
		if !hasSel || rawLineIdx < sl || rawLineIdx > el {
			return false
		}
		switch tv.SelMode {
		case tvSelLine:
			return true
		case tvSelBox:
			bEnd := ec
			if bEnd == sc {
				bEnd = sc + 1
			}
			return c >= sc && c < bEnd
		case tvSelChar:
			if sl == el {
				if sc == ec {
					return c == sc
				}
				return c >= sc && c < ec
			}
			if rawLineIdx == sl {
				return c >= sc
			}
			if rawLineIdx == el {
				return c < ec
			}
			return true
		}
		return false
	}
	inMatchCol := func(c int) bool {
		for _, r := range matchCols {
			if c >= r[0] && c < r[1] {
				return true
			}
		}
		return false
	}
	isCaretLine := rawLineIdx == tv.CurLine && !tv.HexMode && !tv.FixedLen
	if !hasSel && len(matchCols) == 0 && !isCaretLine {
		return dispLine
	}

	// dispLine の表示列ごとにスタイル適用
	var sb strings.Builder
	col := baseCol
	gr := uniseg.NewGraphemes(dispLine)
	caretDone := false
	for gr.Next() {
		txt := gr.Str()
		w := gr.Width()
		if w <= 0 {
			w = 1
		}
		isCaret := isCaretLine && !caretDone && col == tv.CurCol
		if isCaret {
			caretDone = true
			sb.WriteString(stTVCaret.Render(txt))
		} else if inSelCol(col) {
			sb.WriteString(stTVSel.Render(txt))
		} else if inMatchCol(col) {
			sb.WriteString(stTVSearchH.Render(txt))
		} else {
			sb.WriteString(txt)
		}
		col += w
	}
	if isCaretLine && !caretDone && tv.CurCol >= col {
		if pad := tv.CurCol - col; pad > 0 {
			sb.WriteString(strings.Repeat(" ", pad))
		}
		sb.WriteString(stTVCaret.Render(" "))
	}
	return sb.String()
}

func (m *model) renderTextViewer(w, h int) []string {
	if h <= 0 {
		return nil
	}
	if m.tv.Err != "" {
		out := []string{
			bandStyle(cBand).Render(fit(" テキストビューア: "+m.tv.Item.name, w)),
			stErr.Render(" エラー: " + m.tv.Err),
		}
		for len(out) < h {
			out = append(out, strings.Repeat(" ", w))
		}
		return out
	}

	if m.tv.StructTree != nil && !m.tv.StructTree.RawMode && !m.tv.HexMode {
		return m.renderStructTreeViewer(w, h)
	}

	modeTag := "TEXT"
	if m.tv.HexMode {
		modeTag = "HEX"
	} else if !m.tv.RawMD && isMarkdown(m.tv.Item.name) {
		modeTag = "MD"
	}
	if m.tv.FixedLen {
		modeTag += " FIX"
	}
	if m.tv.TailView {
		if m.tv.TailRev {
			modeTag += " TAIL-R"
		} else {
			modeTag += " TAIL"
		}
	}
	if m.tv.WatchTail {
		modeTag += " WATCH"
	}
	if m.tv.ShowTAB {
		modeTag += fmt.Sprintf(" TAB:%d", m.tv.effectiveTabWidth())
	}
	if m.tv.ShowCR {
		modeTag += " EOL"
	}
	if lbl := m.tv.SelMode.label(); lbl != "" {
		modeTag += " [" + lbl + "]"
	}

	src := m.tv.sourceLines()
	total := len(src)
	bodyH := max(1, h-2)
	maxSc := max(0, total-bodyH)
	if m.tv.Scroll > maxSc {
		m.tv.Scroll = maxSc
	}
	if m.tv.Scroll < 0 {
		m.tv.Scroll = 0
	}

	tw := m.tv.effectiveTabWidth()
	title := fmt.Sprintf(" %s  [%s · %s]  %d行  L%d:%d  (Sc:%d/%d)",
		m.tv.Item.name, m.tv.Enc, modeTag, len(m.tv.Lines), m.tv.CurLine+1, m.tv.CurCol+1, m.tv.Scroll+1, max(1, total))
	if m.tv.Search != "" {
		title += fmt.Sprintf("  検索:%q(%d/%d)", m.tv.Search, m.tv.MatchIdx+1, len(m.tv.MatchLines))
	}
	if !m.tv.Highlight {
		title += " [HL:OFF]"
	}

	gutterW := 0
	if m.tv.ShowLineNo {
		digits := len(fmt.Sprintf("%d", max(1, total)))
		gutterW = digits + 2
	}
	contentW := max(10, w-gutterW-1)
	if !m.tv.WordWrap {
		if m.tv.CurCol < m.tv.HorizOff {
			m.tv.HorizOff = m.tv.CurCol
		} else if m.tv.CurCol >= m.tv.HorizOff+contentW-2 {
			m.tv.HorizOff = max(0, m.tv.CurCol-contentW+3)
		}
	}

	// Markdown は既定で折返し+見出し修飾して読みやすく表示 (M で生切替)
	if !m.tv.HexMode && !m.tv.FixedLen && !m.tv.ShowTAB && !m.tv.ShowCR && !m.tv.hasSelection() && !m.tv.RawMD && isMarkdown(m.tv.Item.name) && m.tv.Search == "" {
		if m.tv.mdW != contentW || len(m.tv.mdCache) == 0 {
			if rendered, rerr := renderMarkdown(strings.Join(m.tv.Lines, "\n"), contentW, lipgloss.HasDarkBackground()); rerr == nil && len(rendered) > 0 {
				m.tv.mdCache = rendered
			} else {
				m.tv.mdCache = append([]string(nil), m.tv.Lines...)
			}
			m.tv.mdW = contentW
		}
		mdTotal := len(m.tv.mdCache)
		maxM := max(0, mdTotal-bodyH)
		if m.tv.Scroll > maxM {
			m.tv.Scroll = maxM
		}
		out := []string{
			bandStyle(cBand).Render(fit(title, w)),
			stBorder.Render(strings.Repeat("─", w)),
		}
		for i := 0; i < bodyH; i++ {
			li := m.tv.Scroll + i
			if li >= mdTotal {
				out = append(out, strings.Repeat(" ", w))
				continue
			}
			l := m.tv.mdCache[li]
			num := ""
			if m.tv.ShowLineNo {
				num = stSub.Render(fmt.Sprintf("%*d ", gutterW-1, li+1))
			}
			out = append(out, num+fit(l, contentW))
		}
		return out
	}

	// 表示行を折返し対応で展開する
	type vline struct {
		ln    int
		mark  bool
		match bool
		text  string
	}
	matchSet := map[int]bool{}
	for _, l := range m.tv.MatchLines {
		matchSet[l] = true
	}
	var vlines []vline
	endLine := min(total, m.tv.Scroll+bodyH)
	for li := m.tv.Scroll; li < endLine; li++ {
		raw := src[li]
		eol := ""
		if !m.tv.HexMode && !m.tv.FixedLen && li < len(m.tv.LineEOLs) {
			eol = m.tv.LineEOLs[li]
		}
		disp := expandTabsAndControlMarks(raw, tw, m.tv.ShowTAB, eol, m.tv.ShowCR)
		if m.tv.WordWrap && !m.tv.FixedLen {
			// キャレット/選択がある行や通常行はスタイル適用前に折り返すか、非ラップは水平スクロール
			styled := m.tv.styleViewerDisplayLine(li, raw, disp, 0)
			wrapped := wrapStyledOrPlainLine(styled, contentW)
			for j, wl := range wrapped {
				ln := -1
				if j == 0 {
					ln = li + 1
				}
				vlines = append(vlines, vline{ln: ln, mark: m.tv.Marks[li] != "" && j == 0, match: matchSet[li], text: wl})
			}
		} else {
			horizDisp := disp
			baseCol := 0
			if !m.tv.WordWrap && m.tv.HorizOff > 0 {
				horizDisp = sliceDisplayRange(disp, m.tv.HorizOff, m.tv.HorizOff+contentW, tw)
				baseCol = m.tv.HorizOff
			}
			styled := m.tv.styleViewerDisplayLine(li, raw, horizDisp, baseCol)
			vlines = append(vlines, vline{ln: li + 1, mark: m.tv.Marks[li] != "", match: matchSet[li], text: fit(styled, contentW)})
		}
		if len(vlines) >= bodyH {
			break
		}
	}

	out := []string{
		bandStyle(cBand).Render(fit(title, w)),
		stBorder.Render(strings.Repeat("─", w)),
	}
	for i := 0; i < bodyH; i++ {
		if i >= len(vlines) {
			out = append(out, strings.Repeat(" ", w))
			continue
		}
		vl := vlines[i]
		num := ""
		if m.tv.ShowLineNo {
			if vl.ln > 0 {
				s := fmt.Sprintf("%*d", gutterW-1, vl.ln)
				if vl.mark {
					s = "*" + s[min(1, len(s)):]
					num = stMark.Render(s) + " "
				} else if vl.match && m.tv.Highlight {
					num = stAmber.Render(s) + " "
				} else {
					num = stSub.Render(s) + " "
				}
			} else {
				num = strings.Repeat(" ", gutterW)
			}
		} else if vl.mark {
			num = stMark.Render("*")
		}
		out = append(out, fit(num+vl.text, w))
	}
	return out
}

func wrapStyledOrPlainLine(s string, w int) []string {
	if w <= 1 || ansi.StringWidth(s) <= w {
		return []string{fit(s, w)}
	}
	plain := ansi.Strip(s)
	if plain == s {
		return wrapLine(s, w)
	}
	// ANSI を含む行は truncate/slice する簡易折返し (トークン境界でリセットを挟む)
	var out []string
	totalW := ansi.StringWidth(s)
	for off := 0; off < totalW; off += w {
		chunk := ansi.TruncateLeft(s, off, "")
		chunk = ansi.Truncate(chunk, w, "")
		out = append(out, fit(chunk+"\x1b[0m", w))
	}
	if len(out) == 0 {
		out = []string{fit(s, w)}
	}
	return out
}

func wrapLine(s string, w int) []string {
	if w <= 1 || s == "" {
		return []string{fit(s, w)}
	}
	var out []string
	var cur strings.Builder
	cw := 0
	gr := uniseg.NewGraphemes(s)
	for gr.Next() {
		cl := gr.Str()
		rw := gr.Width()
		if rw <= 0 {
			rw = 1
		}
		if cw+rw > w && cw > 0 {
			out = append(out, fit(cur.String(), w))
			cur.Reset()
			cw = 0
		}
		cur.WriteString(cl)
		cw += rw
	}
	out = append(out, fit(cur.String(), w))
	return out
}
