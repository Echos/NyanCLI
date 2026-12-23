package main

import (
	"bufio"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"unicode"
)

// migemoEngine は純 Go による Migemo ローマ字→日本語 (ひらがな・カタカナ・漢字) マッチャー。
// cmigemo の migemo-dict / roma2hira.dat があればバックグラウンドで読み込み、無くても組込表で動作する。
type migemoEngine struct {
	mu       sync.RWMutex
	roma     map[string]string
	buckets  map[rune][]dictEntry // 読みの先頭 1 文字でバケット分けして高速検索
	dictLoad bool
	loading  bool
}

type dictEntry struct {
	yomi  string
	words []string
}

var defaultMigemo = newMigemoEngine()

func newMigemoEngine() *migemoEngine {
	m := &migemoEngine{
		roma:    builtinRomaTable(),
		buckets: map[rune][]dictEntry{},
	}
	return m
}

// initAsync は migemo-dict が指定されていればバックグラウンドで読み込む。
func (m *migemoEngine) initAsync(dictPath string) {
	if dictPath == "" {
		return
	}
	m.mu.Lock()
	if m.dictLoad || m.loading {
		m.mu.Unlock()
		return
	}
	m.loading = true
	m.mu.Unlock()

	go func() {
		dir := filepath.Dir(dictPath)
		romaPath := filepath.Join(dir, "roma2hira.dat")
		if r, err := loadRomaFile(romaPath); err == nil && len(r) > 0 {
			m.mu.Lock()
			for k, v := range r {
				m.roma[k] = v
			}
			m.mu.Unlock()
		}
		if b, err := loadMigemoDict(dictPath); err == nil {
			m.mu.Lock()
			m.buckets = b
			m.dictLoad = true
			m.loading = false
			m.mu.Unlock()
		} else {
			m.mu.Lock()
			m.loading = false
			m.mu.Unlock()
		}
	}()
}

// loadSync はテストや同期実行向けに migemo-dict を同期読み込みする。
func (m *migemoEngine) loadSync(dictPath string) error {
	b, err := loadMigemoDict(dictPath)
	if err != nil {
		return err
	}
	m.mu.Lock()
	m.buckets = b
	m.dictLoad = true
	m.mu.Unlock()
	return nil
}

func loadRomaFile(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	out := map[string]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) >= 2 {
			out[fields[0]] = fields[1]
		}
	}
	return out, sc.Err()
}

func loadMigemoDict(path string) (map[rune][]dictEntry, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	buckets := map[rune][]dictEntry{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		line := sc.Text()
		if line == "" || strings.HasPrefix(line, ";") || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.Split(line, "\t")
		if len(parts) < 2 {
			continue
		}
		yomi := parts[0]
		if yomi == "" {
			continue
		}
		var first rune
		for _, r := range yomi {
			first = r
			break
		}
		buckets[first] = append(buckets[first], dictEntry{yomi: yomi, words: parts[1:]})
	}
	return buckets, sc.Err()
}

// expandTerms は検索語 1 トークンを Migemo 展開した候補スライスを返す。
func (m *migemoEngine) expandTerms(token string) []string {
	low := strings.ToLower(token)
	seen := map[string]bool{low: true}
	terms := []string{low}
	add := func(s string) {
		if s != "" && !seen[s] {
			seen[s] = true
			terms = append(terms, s)
		}
	}

	m.mu.RLock()
	hiraVariants := romaToHiraVariants(low, m.roma)
	hasDict := m.dictLoad
	var buckets map[rune][]dictEntry
	if hasDict {
		buckets = m.buckets
	}
	m.mu.RUnlock()

	for _, h := range hiraVariants {
		add(h)
		add(hiraToKata(h))
		if hasDict && len([]rune(h)) >= 1 {
			var first rune
			for _, r := range h {
				first = r
				break
			}
			// 長すぎる語は負荷を抑えるため件数上限を設け、前方一致・完全一致を集める
			count := 0
			for _, e := range buckets[first] {
				if strings.HasPrefix(e.yomi, h) {
					for _, w := range e.words {
						add(strings.ToLower(w))
						count++
						if count >= 48 {
							break
						}
					}
					if count >= 48 {
						break
					}
				}
			}
		}
	}
	return terms
}

// compileMatcher は空白区切り AND・'|' 区切り OR・SmartCase・Migemo に対応したマッチャーを返す。
func (m *migemoEngine) compileMatcher(query string, useMigemo bool) func(text string) bool {
	query = strings.TrimSpace(query)
	if query == "" {
		return func(string) bool { return true }
	}
	hasUpper := false
	for _, r := range query {
		if unicode.IsUpper(r) {
			hasUpper = true
			break
		}
	}

	// 空白で AND 分割し、各トークン内の '|' で OR 分割する ("foo|bar baz" => (foo OR bar) AND baz)
	tokens := strings.Fields(query)
	type clause struct {
		alts    []string
		rawAlts []string
		regexes []*regexp.Regexp
	}
	var clauses []clause
	for _, tok := range tokens {
		var cl clause
		for _, w := range strings.Split(tok, "|") {
			if w == "" {
				continue
			}
			if strings.HasPrefix(w, "/") && strings.HasSuffix(w, "/") && len(w) > 2 {
				pat := w[1 : len(w)-1]
				if !hasUpper {
					pat = "(?i)" + pat
				}
				if re, err := regexp.Compile(pat); err == nil {
					cl.regexes = append(cl.regexes, re)
					continue
				}
			}
			cl.rawAlts = append(cl.rawAlts, w)
			if useMigemo && isASCIIAlphaNum(w) {
				cl.alts = append(cl.alts, m.expandTerms(w)...)
			} else if hasUpper {
				cl.alts = append(cl.alts, w)
			} else {
				cl.alts = append(cl.alts, strings.ToLower(w))
			}
		}
		if len(cl.alts) > 0 || len(cl.regexes) > 0 {
			clauses = append(clauses, cl)
		}
	}
	if len(clauses) == 0 {
		return func(string) bool { return true }
	}
	return func(text string) bool {
		target := text
		if !hasUpper {
			target = strings.ToLower(text)
		}
		for _, cl := range clauses {
			matched := false
			for _, re := range cl.regexes {
				if re.MatchString(text) {
					matched = true
					break
				}
			}
			if !matched && hasUpper {
				for _, rw := range cl.rawAlts {
					if strings.Contains(text, rw) {
						matched = true
						break
					}
				}
			}
			if !matched {
				for _, alt := range cl.alts {
					if strings.Contains(target, alt) {
						matched = true
						break
					}
				}
			}
			if !matched {
				return false
			}
		}
		return true
	}
}

func isASCIIAlphaNum(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_') {
			return false
		}
	}
	return len(s) > 0
}

// romaToHiraVariants はローマ字列をひらがな候補列に変換する (末尾の未完成子音も展開)。
func romaToHiraVariants(s string, table map[string]string) []string {
	var sb strings.Builder
	i := 0
	for i < len(s) {
		// 促音 ("kk" -> "っ" + "k...")
		if i+1 < len(s) && s[i] == s[i+1] && isConsonant(s[i]) && s[i] != 'n' {
			sb.WriteString("っ")
			i++
			continue
		}
		// 長い一致を優先 (最大 4 文字: xtsu 等)
		matched := false
		for l := min(4, len(s)-i); l >= 1; l-- {
			sub := s[i : i+l]
			if h, ok := table[sub]; ok {
				sb.WriteString(h)
				i += l
				matched = true
				break
			}
		}
		if matched {
			continue
		}
		// 単独の 'n' で後ろが母音/'y'/'n' でなければ 'ん'
		if s[i] == 'n' && i+1 < len(s) && !isVowelOrYN(s[i+1]) {
			sb.WriteString("ん")
			i++
			continue
		}
		// 末尾に未完成の子音が残った場合
		rem := s[i:]
		var out []string
		prefix := sb.String()
		for k, v := range table {
			if strings.HasPrefix(k, rem) {
				out = append(out, prefix+v)
				if len(out) >= 12 {
					break
				}
			}
		}
		if rem == "n" {
			out = append(out, prefix+"ん")
		}
		if len(out) > 0 {
			return out
		}
		sb.WriteByte(s[i])
		i++
	}
	res := sb.String()
	if res == "" {
		return nil
	}
	return []string{res}
}

func isConsonant(c byte) bool {
	return c >= 'a' && c <= 'z' && c != 'a' && c != 'i' && c != 'u' && c != 'e' && c != 'o'
}

func isVowelOrYN(c byte) bool {
	return c == 'a' || c == 'i' || c == 'u' || c == 'e' || c == 'o' || c == 'y' || c == 'n'
}

func hiraToKata(s string) string {
	var sb strings.Builder
	for _, r := range s {
		if r >= 'ぁ' && r <= 'ゖ' {
			sb.WriteRune(r + 0x60)
		} else {
			sb.WriteRune(r)
		}
	}
	return sb.String()
}

func builtinRomaTable() map[string]string {
	return map[string]string{
		"a": "あ", "i": "い", "u": "う", "e": "え", "o": "お",
		"ka": "か", "ki": "き", "ku": "く", "ke": "け", "ko": "こ",
		"sa": "さ", "si": "し", "shi": "し", "su": "す", "se": "せ", "so": "そ",
		"ta": "た", "ti": "ち", "chi": "ち", "tu": "つ", "tsu": "つ", "te": "て", "to": "と",
		"na": "な", "ni": "に", "nu": "ぬ", "ne": "ね", "no": "の",
		"ha": "は", "hi": "ひ", "hu": "ふ", "fu": "ふ", "he": "へ", "ho": "ほ",
		"ma": "ま", "mi": "み", "mu": "む", "me": "め", "mo": "も",
		"ya": "や", "yu": "ゆ", "yo": "よ",
		"ra": "ら", "ri": "り", "ru": "る", "re": "れ", "ro": "ろ",
		"wa": "わ", "wi": "ゐ", "we": "ゑ", "wo": "を", "nn": "ん", "xn": "ん",
		"ga": "が", "gi": "ぎ", "gu": "ぐ", "ge": "げ", "go": "ご",
		"za": "ざ", "zi": "じ", "ji": "じ", "zu": "ず", "ze": "ぜ", "zo": "ぞ",
		"da": "だ", "di": "ぢ", "du": "づ", "de": "で", "do": "ど",
		"ba": "ば", "bi": "び", "bu": "ぶ", "be": "べ", "bo": "ぼ",
		"pa": "ぱ", "pi": "ぴ", "pu": "ぷ", "pe": "ぺ", "po": "ぽ",
		"kya": "きゃ", "kyu": "きゅ", "kyo": "きょ",
		"sya": "しゃ", "syu": "しゅ", "syo": "しょ",
		"sha": "しゃ", "shu": "しゅ", "sho": "しょ",
		"tya": "ちゃ", "tyu": "ちゅ", "tyo": "ちょ",
		"cha": "ちゃ", "chu": "ちゅ", "cho": "ちょ",
		"nya": "にゃ", "nyu": "にゅ", "nyo": "にょ",
		"hya": "ひゃ", "hyu": "ひゅ", "hyo": "ひょ",
		"mya": "みゃ", "myu": "みゅ", "myo": "みょ",
		"rya": "りゃ", "ryu": "りゅ", "ryo": "りょ",
		"gya": "ぎゃ", "gyu": "ぎゅ", "gyo": "ぎょ",
		"zya": "じゃ", "zyu": "じゅ", "zyo": "じょ",
		"ja": "じゃ", "ju": "じゅ", "jo": "じょ",
		"bya": "びゃ", "byu": "びゅ", "byo": "びょ",
		"pya": "ぴゃ", "pyu": "ぴゅ", "pyo": "ぴょ",
		"xa": "ぁ", "xi": "ぃ", "xu": "ぅ", "xe": "ぇ", "xo": "ぉ",
		"xtu": "っ", "xtsu": "っ", "ltu": "っ", "-": "ー",
	}
}
