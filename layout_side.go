package main

import (
	"strconv"
	"strings"
)

// 標準の配置で、プレビューと「項目情報 & 操作ログ」を縦 1 列にまとめ、2 列のファイル一覧の右に置く (3 列)。
// 端末が狭いとき (side_min_col 未満・上下分割になる幅) は、下段の配置にする。

const (
	sideMinW      = 36 // 右の列の最小の幅
	sideListMinW  = 20 // ファイル一覧 1 列の最小の幅
	sideListFullW = 54 // ファイル一覧 1 列がサイズ・日時まで出せる幅 (renderPaneList)
)

// sideColumn は今のフレームを 3 列の配置で描くか
func (m *model) sideColumn() bool {
	lc := m.appCfg.Layout
	if m.layout != LayoutStandard || lc.PanelPos == "bottom" {
		return false
	}
	if !lc.ShowPreview && !lc.ShowLog {
		return false
	}
	if !m.isSplitHorizontal() || m.w < lc.SideMinCol || m.bodyH() < 6 {
		return false
	}
	return m.w-m.sideWidth()-1 >= sideListMinW*2+1
}

// parseColumnRatio は "1.5:1.5:1" を 3 つの比にする (正の数が 3 つでなければ ok = false)
func parseColumnRatio(s string) (a, b, c float64, ok bool) {
	parts := strings.Split(strings.ReplaceAll(strings.TrimSpace(s), " ", ""), ":")
	if len(parts) != 3 {
		return 0, 0, 0, false
	}
	var v [3]float64
	for i, p := range parts {
		f, err := strconv.ParseFloat(p, 64)
		if err != nil || f <= 0 || f > 100 {
			return 0, 0, 0, false
		}
		v[i] = f
	}
	return v[0], v[1], v[2], true
}

// listRatioDefault は左右の一覧の既定の比 (左の %。column_ratio の左:右から。無ければ 50)
func (m *model) listRatioDefault() int {
	if a, b, _, ok := parseColumnRatio(m.appCfg.Layout.ColumnRatio); ok {
		return max(25, min(75, int(a/(a+b)*100+0.5)))
	}
	return 50
}

// sideWidth は右の列の幅 (区切りの 1 列を含まない)
func (m *model) sideWidth() int {
	pct := m.appCfg.Layout.SideWidth
	if pct <= 0 {
		pct = 36
	}
	sw := max(sideMinW, m.w*pct/100)
	if a, b, c, ok := parseColumnRatio(m.appCfg.Layout.ColumnRatio); ok {
		sw = max(sideMinW, int(float64(m.w-2)*c/(a+b+c)+0.5)) // 区切りの 2 列を除いて比で分ける
	}
	// 一覧が 2 列ともサイズ・日時まで出せるよう、足りなければ右の列を縮める (sideMinW まで)
	if full := sideListFullW*2 + 1; m.w-sw-1 < full {
		sw = max(sideMinW, m.w-1-full)
	}
	return sw
}

// listsWidth はファイル一覧 2 列ぶんの幅 (3 列の配置では右の列を除いた幅)
func (m *model) listsWidth() int {
	if m.sideColumn() {
		return m.w - m.sideWidth() - 1
	}
	return m.w
}

// sideSplit は右の列の高さ h を、プレビューと操作ログに分ける (間に区切り 1 行)。
// 片方しか出さないときは、もう片方を 0 にする
func (m *model) sideSplit(h int) (pvH, logH int) {
	lc := m.appCfg.Layout
	switch {
	case lc.ShowPreview && !lc.ShowLog:
		return h, 0
	case !lc.ShowPreview && lc.ShowLog:
		return 0, h
	}
	pct := lc.SidePreviewPct
	if pct <= 0 {
		pct = 65
	}
	pvH = (h - 1) * pct / 100
	pvH = max(3, min(h-1-3, pvH))
	return pvH, h - 1 - pvH
}

// splitListWidths は一覧の左右の幅 (間の区切り 1 列を除く)
func splitListWidths(total, ratio int) (lw, rw int) {
	lw = max(sideListMinW, min(total-sideListMinW, total*ratio/100))
	return lw, max(10, total-lw-1)
}

// renderSideColumn は右の列 (プレビューと操作ログ) を幅 w・高さ h で描く
func (m *model) renderSideColumn(w, h int) ([]string, []bool) {
	pvH, logH := m.sideSplit(h)
	out := make([]string, 0, h)
	ex := make([]bool, 0, h)
	var pv, lg []string
	var pvEx []bool
	if pvH > 0 {
		pv, pvEx = m.renderPreview(w, pvH)
	}
	if logH > 0 {
		lg = m.renderInfoLogSubpane(w, logH)
	}
	addPv := func() {
		for i := 0; i < pvH; i++ {
			if pvEx[i] {
				out = append(out, pv[i])
				ex = append(ex, true)
			} else {
				out = append(out, fit(pv[i], w))
				ex = append(ex, false)
			}
		}
	}
	addLog := func() {
		for i := 0; i < logH; i++ {
			out = append(out, fit(lg[i], w))
			ex = append(ex, false)
		}
	}
	sep := func() {
		if pvH > 0 && logH > 0 {
			out = append(out, stBorder.Render(strings.Repeat(g.Rule, w)))
			ex = append(ex, false)
		}
	}
	if m.appCfg.Layout.SideOrder == "log_top" {
		addLog()
		sep()
		addPv()
	} else {
		addPv()
		sep()
		addLog()
	}
	for len(out) < h {
		out = append(out, strings.Repeat(" ", w))
		ex = append(ex, false)
	}
	return out[:h], ex[:h]
}

// layoutLabel は見出しに出す配置の名前 (標準の配置は、いま 3 列か下段かを分けて出す)
func (m *model) layoutLabel() string {
	if m.layout == LayoutStandard && m.sideColumn() {
		return "標準 3列"
	}
	return m.layout.String()
}
