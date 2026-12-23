package main

import (
	"fmt"
	"strconv"
	"strings"
)

// tomlDoc は外部依存なしで読める軽量 TOML パーサの結果。
// 設定ファイル (nyancli.toml・state/nyancli.local.toml) の読込に使う。
type tomlDoc struct {
	Tables map[string]map[string]any
	Arrays map[string][]map[string]any
}

func parseTOML(src string) (*tomlDoc, error) {
	doc := &tomlDoc{
		Tables: map[string]map[string]any{},
		Arrays: map[string][]map[string]any{},
	}
	src = strings.TrimPrefix(src, "\xef\xbb\xbf")
	lines := strings.Split(strings.ReplaceAll(src, "\r\n", "\n"), "\n")

	curTable := ""
	curIsArray := false

	getTarget := func() map[string]any {
		if curIsArray {
			arr := doc.Arrays[curTable]
			if len(arr) == 0 {
				return nil
			}
			return arr[len(arr)-1]
		}
		if _, ok := doc.Tables[curTable]; !ok {
			doc.Tables[curTable] = map[string]any{}
		}
		return doc.Tables[curTable]
	}

	for i := 0; i < len(lines); i++ {
		line := strings.TrimSpace(stripTOMLComment(lines[i]))
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[[") && strings.HasSuffix(line, "]]") {
			name := strings.TrimSpace(line[2 : len(line)-2])
			if name == "" {
				return nil, fmt.Errorf("line %d: empty array table name", i+1)
			}
			curTable = name
			curIsArray = true
			doc.Arrays[name] = append(doc.Arrays[name], map[string]any{})
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			name := strings.TrimSpace(line[1 : len(line)-1])
			if name == "" {
				return nil, fmt.Errorf("line %d: empty table name", i+1)
			}
			curTable = name
			curIsArray = false
			if _, ok := doc.Tables[name]; !ok {
				doc.Tables[name] = map[string]any{}
			}
			continue
		}
		keyPart, valPart, ok := splitTOMLKeyVal(line)
		if !ok {
			return nil, fmt.Errorf("line %d: invalid assignment: %s", i+1, line)
		}
		key, err := parseTOMLKey(keyPart)
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", i+1, err)
		}
		// 複数行配列 [ ... \n ... ] に対応
		rawVal := strings.TrimSpace(valPart)
		if strings.HasPrefix(rawVal, "[") && !tomlArrayClosed(rawVal) {
			var sb strings.Builder
			sb.WriteString(rawVal)
			for i+1 < len(lines) {
				i++
				next := strings.TrimSpace(stripTOMLComment(lines[i]))
				if next == "" {
					continue
				}
				sb.WriteByte(' ')
				sb.WriteString(next)
				if tomlArrayClosed(sb.String()) {
					break
				}
			}
			rawVal = sb.String()
		}
		val, err := parseTOMLValue(rawVal)
		if err != nil {
			return nil, fmt.Errorf("line %d (%s): %w", i+1, key, err)
		}
		tgt := getTarget()
		if tgt == nil {
			return nil, fmt.Errorf("line %d: no active table", i+1)
		}
		tgt[key] = val
	}
	return doc, nil
}

func stripTOMLComment(line string) string {
	var inDQ, inSQ, esc bool
	for i := 0; i < len(line); i++ {
		c := line[i]
		if esc {
			esc = false
			continue
		}
		if inDQ {
			if c == '\\' {
				esc = true
			} else if c == '"' {
				inDQ = false
			}
			continue
		}
		if inSQ {
			if c == '\'' {
				inSQ = false
			}
			continue
		}
		switch c {
		case '"':
			inDQ = true
		case '\'':
			inSQ = true
		case '#':
			return line[:i]
		}
	}
	return line
}

func splitTOMLKeyVal(line string) (string, string, bool) {
	var inDQ, inSQ, esc bool
	for i := 0; i < len(line); i++ {
		c := line[i]
		if esc {
			esc = false
			continue
		}
		if inDQ {
			if c == '\\' {
				esc = true
			} else if c == '"' {
				inDQ = false
			}
			continue
		}
		if inSQ {
			if c == '\'' {
				inSQ = false
			}
			continue
		}
		switch c {
		case '"':
			inDQ = true
		case '\'':
			inSQ = true
		case '=':
			return strings.TrimSpace(line[:i]), strings.TrimSpace(line[i+1:]), true
		}
	}
	return "", "", false
}

func parseTOMLKey(s string) (string, error) {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && ((s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'')) {
		return unquoteTOMLString(s)
	}
	if s == "" {
		return "", fmt.Errorf("empty key")
	}
	return s, nil
}

func tomlArrayClosed(s string) bool {
	depth := 0
	var inDQ, inSQ, esc bool
	for i := 0; i < len(s); i++ {
		c := s[i]
		if esc {
			esc = false
			continue
		}
		if inDQ {
			if c == '\\' {
				esc = true
			} else if c == '"' {
				inDQ = false
			}
			continue
		}
		if inSQ {
			if c == '\'' {
				inSQ = false
			}
			continue
		}
		switch c {
		case '"':
			inDQ = true
		case '\'':
			inSQ = true
		case '[':
			depth++
		case ']':
			depth--
			if depth == 0 {
				return true
			}
		}
	}
	return false
}

func parseTOMLValue(s string) (any, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, fmt.Errorf("empty value")
	}
	switch {
	case s == "true":
		return true, nil
	case s == "false":
		return false, nil
	case (strings.HasPrefix(s, `"`) && strings.HasSuffix(s, `"`)) || (strings.HasPrefix(s, `'`) && strings.HasSuffix(s, `'`)):
		return unquoteTOMLString(s)
	case strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]"):
		return parseTOMLArray(s[1 : len(s)-1])
	}
	if !strings.ContainsAny(s, ".eE") {
		if n, err := strconv.ParseInt(strings.ReplaceAll(s, "_", ""), 10, 64); err == nil {
			return int(n), nil
		}
	} else if f, err := strconv.ParseFloat(strings.ReplaceAll(s, "_", ""), 64); err == nil {
		return f, nil
	}
	return nil, fmt.Errorf("unsupported value: %s", s)
}

func unquoteTOMLString(s string) (string, error) {
	if len(s) < 2 {
		return "", fmt.Errorf("invalid string: %s", s)
	}
	if s[0] == '\'' && s[len(s)-1] == '\'' {
		return s[1 : len(s)-1], nil
	}
	if s[0] == '"' && s[len(s)-1] == '"' {
		var sb strings.Builder
		inner := s[1 : len(s)-1]
		for i := 0; i < len(inner); i++ {
			c := inner[i]
			if c != '\\' {
				sb.WriteByte(c)
				continue
			}
			i++
			if i >= len(inner) {
				return "", fmt.Errorf("trailing backslash in string")
			}
			switch inner[i] {
			case '\\':
				sb.WriteByte('\\')
			case '"':
				sb.WriteByte('"')
			case 'n':
				sb.WriteByte('\n')
			case 'r':
				sb.WriteByte('\r')
			case 't':
				sb.WriteByte('\t')
			default:
				sb.WriteByte(inner[i])
			}
		}
		return sb.String(), nil
	}
	return "", fmt.Errorf("unterminated string: %s", s)
}

func parseTOMLArray(inner string) ([]string, error) {
	var out []string
	var cur strings.Builder
	var inDQ, inSQ, esc bool
	flush := func() error {
		t := strings.TrimSpace(cur.String())
		cur.Reset()
		if t == "" {
			return nil
		}
		v, err := parseTOMLValue(t)
		if err != nil {
			return err
		}
		out = append(out, fmt.Sprint(v))
		return nil
	}
	for i := 0; i < len(inner); i++ {
		c := inner[i]
		if esc {
			cur.WriteByte(c)
			esc = false
			continue
		}
		if inDQ {
			cur.WriteByte(c)
			if c == '\\' {
				esc = true
			} else if c == '"' {
				inDQ = false
			}
			continue
		}
		if inSQ {
			cur.WriteByte(c)
			if c == '\'' {
				inSQ = false
			}
			continue
		}
		switch c {
		case '"':
			inDQ = true
			cur.WriteByte(c)
		case '\'':
			inSQ = true
			cur.WriteByte(c)
		case ',':
			if err := flush(); err != nil {
				return nil, err
			}
		default:
			cur.WriteByte(c)
		}
	}
	if err := flush(); err != nil {
		return nil, err
	}
	return out, nil
}
