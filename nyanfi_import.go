package main

import (
	"encoding/csv"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type nyanfiImportExtras struct {
	WorkListSummary string
	TagDataSummary  string
}

// importNyanFiAuto は NyanFi.INI / TAGDATA.TXT / WORKLIST.nwl を自動判別して読み取り専用で取り込む。
// INI の場合は TOML 設定文字列を返し (isINI=true)、同じフォルダや参照先の TAGDATA.TXT / WORKLIST.nwl があれば併せて取り込む。
func importNyanFiAuto(srcPath, root string) (out string, isINI bool, err error) {
	base := strings.ToUpper(filepath.Base(srcPath))
	ext := strings.ToLower(filepath.Ext(srcPath))
	if ext == ".nwl" || strings.HasPrefix(base, "WORKLIST") {
		doc, err := loadNyanFiWorkListFile(srcPath)
		if err != nil {
			return "", false, err
		}
		if err := saveWorkListDoc(root, &doc); err != nil {
			return "", false, err
		}
		return fmt.Sprintf("NyanFi ワークリスト取り込み完了 (%s): %d件 → %s\n", doc.Name, len(doc.Items), workListFilePath(root, doc.Name)), false, nil
	}
	if base == "TAGDATA.TXT" {
		n, dst, err := importNyanFiTagDataFile(srcPath, root)
		if err != nil {
			return "", false, err
		}
		return fmt.Sprintf("NyanFi タグデータ取り込み完了: %d件 → %s\n", n, dst), false, nil
	}
	if ext != ".ini" {
		if b, rErr := os.ReadFile(srcPath); rErr == nil {
			txt, _, _ := decodeText(b, false)
			if !strings.Contains(txt, "\n[") && !strings.HasPrefix(strings.TrimSpace(txt), "[") && strings.Contains(txt, "\t") {
				n, dst, err := importNyanFiTagDataFile(srcPath, root)
				if err != nil {
					return "", false, err
				}
				return fmt.Sprintf("NyanFi タグデータ取り込み完了: %d件 → %s\n", n, dst), false, nil
			}
		}
	}
	tomlOut, err := importNyanFiINIWithRoot(srcPath, root)
	return tomlOut, true, err
}

// importNyanFiINI は NyanFi.INI を読み込み、nyancli 用の TOML 設定テキストへ変換する。
func importNyanFiINI(iniPath string) (string, error) {
	return importNyanFiINIWithRoot(iniPath, "")
}

func importNyanFiINIWithRoot(iniPath, root string) (string, error) {
	b, err := os.ReadFile(iniPath)
	if err != nil {
		return "", err
	}
	text, _, _ := decodeText(b, false)
	text = strings.TrimPrefix(text, "\xef\xbb\xbf")
	text = strings.ReplaceAll(text, "\r\n", "\n")

	var (
		section         string
		protectDirs     []string
		regDirs         []RegDirEntry
		pathMasks       []PathMaskEntry
		extTools        []ExtToolEntry
		keyMaps         = map[string][][2]string{} // mode -> [][key, cmd]
		events          = map[string]string{}
		colorMap        = map[string]string{}
		colorOrder      []string
		showHidden      = true
		showSystem      = false
		useTrash        = true
		confirmCopy     = false
		confirmMove     = false
		confirmUnpack   = false
		confirmDel      = true
		confirmCompDel  = true
		confirmExit     = false
		loopCursor      = false
		restoreViewLine = true
		indSort         = false
		leftSort        = ""
		rightSort       = ""
		workListRef     = ""
		tagFileRef      = ""
	)

	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, ";") || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = strings.TrimSpace(line[1 : len(line)-1])
			continue
		}
		eq := strings.IndexByte(line, '=')
		if eq < 0 {
			continue
		}
		k := strings.TrimSpace(line[:eq])
		v := strings.TrimSpace(line[eq+1:])

		switch section {
		case "Option":
			switch k {
			case "ShowHideFiles":
				showHidden = iniBool(v)
			case "ShowSystemAtr":
				showSystem = iniBool(v)
			case "DelUseTrash":
				useTrash = iniBool(v)
			case "SureCopy":
				confirmCopy = iniBool(v)
			case "SureMove":
				confirmMove = iniBool(v)
			case "SureUnPack":
				confirmUnpack = iniBool(v)
			case "SureDelete":
				confirmDel = iniBool(v)
			case "SureCmpDel":
				confirmCompDel = iniBool(v)
			case "SureExit", "AskExit":
				confirmExit = iniBool(v)
			case "FlLoopCsr", "LoopFilerCursor", "LoopCursor":
				loopCursor = iniBool(v)
			case "RestoreViewLine":
				restoreViewLine = iniBool(v)
			case "IndSort", "IndependentSort":
				indSort = iniBool(v)
			case "SortMode", "SortModeL", "LeftSortMode":
				if sm := mapNyanFiSortValue(v); sm != "" {
					leftSort = sm
				}
			case "SortModeR", "RightSortMode":
				if sm := mapNyanFiSortValue(v); sm != "" {
					rightSort = sm
				}
			case "WorkListFile":
				workListRef = v
			case "TagDataFile":
				tagFileRef = v
			}

		case "EventCmdList":
			if canon := canonicalEventName(k); canon != "" && v != "" {
				events[eventTOMLKey(canon)] = v
			}

		case "Color":
			if hex := parseNyanFiColor(v); hex != "" && k != "" {
				ck := toSnakeCaseKey(k)
				if _, exists := colorMap[ck]; !exists {
					colorOrder = append(colorOrder, ck)
				}
				colorMap[ck] = hex
			}

		case "ProtectDirList":
			if v != "" {
				protectDirs = append(protectDirs, filepath.ToSlash(v))
			}

		case "PathMaskList":
			fields := splitINICSV(v)
			if len(fields) >= 3 {
				pathMasks = append(pathMasks, PathMaskEntry{
					Key:   strings.TrimSpace(fields[0]),
					Label: fields[1],
					Mask:  fields[2],
				})
			}

		case "RegDirList":
			fields := splitINICSV(v)
			if len(fields) >= 3 {
				p := filepath.ToSlash(strings.TrimSpace(fields[2]))
				if p != "" {
					regDirs = append(regDirs, RegDirEntry{
						Key:   strings.TrimSpace(fields[0]),
						Label: fields[1],
						Path:  p,
					})
				}
			}

		case "ExtToolList":
			fields := splitINICSV(v)
			if len(fields) >= 3 {
				var args []string
				if strings.TrimSpace(fields[2]) != "" {
					args = strings.Fields(fields[2])
				}
				alias := ""
				if len(fields) >= 5 {
					alias = strings.TrimSpace(fields[4])
				}
				extTools = append(extTools, ExtToolEntry{
					Alias: alias,
					Label: fields[0],
					Cmd:   fields[1],
					Args:  args,
				})
			}

		case "KeyFuncList":
			colon := strings.IndexByte(k, ':')
			if colon <= 0 {
				continue
			}
			modeStr := strings.ToUpper(strings.TrimSpace(k[:colon]))
			keySpec := strings.TrimSpace(k[colon+1:])
			if keySpec == "" || v == "" {
				continue
			}
			keySpec = strings.ReplaceAll(keySpec, "SELECT+", "Select+")
			keyMaps[modeStr] = append(keyMaps[modeStr], [2]string{normINIKeySpec(keySpec), v})
		}
	}

	var extras nyanfiImportExtras
	if root != "" {
		iniDir := filepath.Dir(iniPath)
		wlCand := resolveSiblingOrRef(iniDir, workListRef, "WORKLIST.nwl")
		if wlCand != "" && fileExists(wlCand) {
			if doc, err := loadNyanFiWorkListFile(wlCand); err == nil {
				if err := saveWorkListDoc(root, &doc); err == nil {
					extras.WorkListSummary = fmt.Sprintf("%s (%d件 -> %s)", filepath.ToSlash(wlCand), len(doc.Items), workListFilePath(root, doc.Name))
				}
			}
		}
		tagCand := resolveSiblingOrRef(iniDir, tagFileRef, "TAGDATA.TXT")
		if tagCand != "" && fileExists(tagCand) {
			if n, dst, err := importNyanFiTagDataFile(tagCand, root); err == nil {
				extras.TagDataSummary = fmt.Sprintf("%s (%d件 -> %s)", filepath.ToSlash(tagCand), n, dst)
			}
		}
	}

	var sb strings.Builder
	sb.WriteString("# NyanFi.INI から変換した nyancli 設定\n")
	sb.WriteString(fmt.Sprintf("# 取込元: %s\n", filepath.ToSlash(iniPath)))
	if extras.WorkListSummary != "" {
		sb.WriteString("# 取込済みワークリスト: " + extras.WorkListSummary + "\n")
	}
	if extras.TagDataSummary != "" {
		sb.WriteString("# 取込済みタグデータ: " + extras.TagDataSummary + "\n")
	}
	sb.WriteString("\n")

	sb.WriteString("[general]\n")
	sb.WriteString(fmt.Sprintf("confirm_copy = %v\n", confirmCopy))
	sb.WriteString(fmt.Sprintf("confirm_move = %v\n", confirmMove))
	sb.WriteString(fmt.Sprintf("confirm_unpack = %v\n", confirmUnpack))
	sb.WriteString(fmt.Sprintf("confirm_delete = %v\n", confirmDel))
	sb.WriteString(fmt.Sprintf("confirm_comp_delete = %v\n", confirmCompDel))
	sb.WriteString(fmt.Sprintf("confirm_exit = %v\n", confirmExit))
	sb.WriteString(fmt.Sprintf("use_trash = %v\n", useTrash))
	sb.WriteString(fmt.Sprintf("loop_cursor = %v\n", loopCursor))
	sb.WriteString(fmt.Sprintf("show_hidden = %v\n", showHidden))
	sb.WriteString(fmt.Sprintf("show_system = %v\n", showSystem))
	sb.WriteString(fmt.Sprintf("restore_view_line = %v\n", restoreViewLine))
	if len(protectDirs) > 0 {
		sb.WriteString("protect_dirs = [")
		for i, d := range protectDirs {
			if i > 0 {
				sb.WriteString(", ")
			}
			sb.WriteString(tomlQuote(d))
		}
		sb.WriteString("]\n")
	}
	sb.WriteString("\n")

	if leftSort != "" || rightSort != "" || indSort {
		sb.WriteString("[layout]\n")
		sb.WriteString(fmt.Sprintf("independent_sort = %v\n", indSort))
		if leftSort != "" {
			sb.WriteString(fmt.Sprintf("left_sort = %s\n", tomlQuote(leftSort)))
		}
		if rightSort != "" {
			sb.WriteString(fmt.Sprintf("right_sort = %s\n", tomlQuote(rightSort)))
		}
		sb.WriteString("\n")
	}

	if len(events) > 0 {
		sb.WriteString("[events]\n")
		for _, evName := range allEventNames {
			k := eventTOMLKey(evName)
			if cmd, ok := events[k]; ok && cmd != "" {
				sb.WriteString(fmt.Sprintf("%s = %s\n", k, tomlQuote(cmd)))
			}
		}
		sb.WriteString("\n")
	}

	if len(colorOrder) > 0 {
		sb.WriteString("[color]\n")
		for _, k := range colorOrder {
			sb.WriteString(fmt.Sprintf("%s = %s\n", k, tomlQuote(colorMap[k])))
		}
		sb.WriteString("\n")
	}

	for _, pm := range pathMasks {
		sb.WriteString("[[path_masks]]\n")
		sb.WriteString(fmt.Sprintf("key = %s\n", tomlQuote(pm.Key)))
		sb.WriteString(fmt.Sprintf("label = %s\n", tomlQuote(pm.Label)))
		sb.WriteString(fmt.Sprintf("mask = %s\n\n", tomlQuote(pm.Mask)))
	}

	for _, rd := range regDirs {
		sb.WriteString("[[reg_dirs]]\n")
		sb.WriteString(fmt.Sprintf("key = %s\n", tomlQuote(rd.Key)))
		sb.WriteString(fmt.Sprintf("label = %s\n", tomlQuote(rd.Label)))
		sb.WriteString(fmt.Sprintf("path = %s\n\n", tomlQuote(rd.Path)))
	}

	for _, et := range extTools {
		sb.WriteString("[[ext_tools]]\n")
		if et.Alias != "" {
			sb.WriteString(fmt.Sprintf("alias = %s\n", tomlQuote(et.Alias)))
		}
		sb.WriteString(fmt.Sprintf("label = %s\n", tomlQuote(et.Label)))
		sb.WriteString(fmt.Sprintf("cmd = %s\n", tomlQuote(et.Cmd)))
		if len(et.Args) > 0 {
			sb.WriteString("args = [")
			for i, a := range et.Args {
				if i > 0 {
					sb.WriteString(", ")
				}
				sb.WriteString(tomlQuote(a))
			}
			sb.WriteString("]\n")
		}
		sb.WriteString("\n")
	}

	for _, md := range []string{"F", "S", "V", "I", "L"} {
		entries := keyMaps[md]
		if len(entries) == 0 {
			continue
		}
		sb.WriteString(fmt.Sprintf("[keys.%s]\n", md))
		for _, pair := range entries {
			sb.WriteString(fmt.Sprintf("%s = %s\n", tomlQuote(pair[0]), tomlQuote(pair[1])))
		}
		sb.WriteString("\n")
	}
	return sb.String(), nil
}

func resolveSiblingOrRef(dir, ref, defName string) string {
	ref = strings.TrimSpace(strings.Trim(ref, `"`))
	if ref != "" {
		p := filepath.FromSlash(ref)
		if filepath.IsAbs(p) {
			return p
		}
		return filepath.Join(dir, p)
	}
	return filepath.Join(dir, defName)
}

func iniBool(v string) bool {
	s := strings.TrimSpace(strings.ToLower(v))
	return s != "" && s != "0" && s != "false" && s != "no"
}

func mapNyanFiSortValue(v string) string {
	s := strings.TrimSpace(strings.ToLower(v))
	switch s {
	case "0", "name":
		return "name_natural"
	case "1", "ext":
		return "ext_asc"
	case "2", "time", "mtime":
		return "mtime_desc"
	case "3", "size":
		return "size_desc"
	case "4", "none", "unsort":
		return "none"
	case "5", "name_asc":
		return "name_asc"
	case "6", "name_desc":
		return "name_desc"
	case "mtime_asc", "size_asc", "name_natural", "ext_asc", "mtime_desc", "size_desc":
		return s
	}
	return ""
}

func eventTOMLKey(canon string) string {
	return toSnakeCaseKey(canon)
}

func toSnakeCaseKey(s string) string {
	var b strings.Builder
	for i, r := range s {
		if r >= 'A' && r <= 'Z' {
			if i > 0 {
				b.WriteByte('_')
			}
			b.WriteByte(byte(r - 'A' + 'a'))
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// parseNyanFiColor は Delphi TColor ($BBGGRR / 0xBBGGRR / clBlack 等) を #RRGGBB へ変換する。
func parseNyanFiColor(v string) string {
	s := strings.TrimSpace(v)
	if s == "" {
		return ""
	}
	named := map[string]string{
		"clblack":   "#000000",
		"clmaroon":  "#800000",
		"clgreen":   "#008000",
		"clolive":   "#808000",
		"clnavy":    "#000080",
		"clpurple":  "#800080",
		"clteal":    "#008080",
		"clgray":    "#808080",
		"clsilver":  "#C0C0C0",
		"clred":     "#FF0000",
		"cllime":    "#00FF00",
		"clyellow":  "#FFFF00",
		"clblue":    "#0000FF",
		"clfuchsia": "#FF00FF",
		"claqua":    "#00FFFF",
		"clwhite":   "#FFFFFF",
	}
	if h, ok := named[strings.ToLower(s)]; ok {
		return h
	}
	if strings.HasPrefix(s, "#") && len(s) == 7 {
		return strings.ToUpper(s)
	}
	var n uint64
	var err error
	if strings.HasPrefix(s, "$") {
		n, err = strconv.ParseUint(s[1:], 16, 32)
	} else if strings.HasPrefix(strings.ToLower(s), "0x") {
		n, err = strconv.ParseUint(s[2:], 16, 32)
	} else {
		n, err = strconv.ParseUint(s, 10, 32)
	}
	if err != nil {
		return ""
	}
	// Delphi TColor = 0x00BBGGRR -> RGB
	if n&0x80000000 != 0 {
		return ""
	}
	r := byte(n & 0xFF)
	g := byte((n >> 8) & 0xFF)
	b := byte((n >> 16) & 0xFF)
	return fmt.Sprintf("#%02X%02X%02X", r, g, b)
}

func splitINICSV(s string) []string {
	r := csv.NewReader(strings.NewReader(s))
	r.LazyQuotes = true
	recs, err := r.Read()
	if err != nil {
		parts := strings.Split(s, ",")
		for i := range parts {
			parts[i] = strings.Trim(strings.TrimSpace(parts[i]), `"`)
		}
		return parts
	}
	return recs
}

func normINIKeySpec(s string) string {
	// NyanFi のキー表記を nyancli の正規キー表記に寄せる
	if strings.Contains(s, "~") {
		parts := strings.SplitN(s, "~", 2)
		return normKeySpec(parts[0]) + "~" + normKeySpec(parts[1])
	}
	return normKeySpec(s)
}

func tomlQuote(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`, "\t", `\t`)
	return `"` + r.Replace(s) + `"`
}
