package main

// GUI 版 (nyancli-gui.exe) の窓から届くキーを、TUI と同じ Bubble Tea のメッセージに直す。
// 窓 (WebView2 の keydown) は修飾キーをすべて区別できるが、Bubble Tea v1 の KeyMsg は Ctrl+Enter・Shift+Enter・
// Ctrl+Shift+S などを表せない。表せるキーは普通の KeyMsg にし (入力欄の bubbles textinput がそのまま動く)、
// 表せないキーだけ keyTypeGUI の KeyMsg にして、正規化した名前 (keymap.go の "ctrl+shift+s" の形) を guiKeyCanon で渡す。
// どれも窓に依存しないので、ビルドタグなしで TUI と一緒にテストする。

import (
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/charmbracelet/bubbles/cursor"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
)

// keyTypeGUI は Bubble Tea v1 の KeyMsg で表せないキー。Runes は空にする (入力欄に文字が入らない)
const keyTypeGUI tea.KeyType = -10000

// guiKeyCanon は処理中の keyTypeGUI のキーの名前。Update は 1 つのゴルーチンで動くので、
// guiKeyMsg を受けたときにここへ置いてから handleKey を呼ぶ (keyMsgToCanon がこれを返す)
var guiKeyCanon string

// guiKeyMsg は keyTypeGUI のキー (Update が guiKeyCanon に名前を置いて handleKey へ渡す)
type guiKeyMsg struct{ canon string }

// guiCellMsg は GUI 版の窓の 1 セルの画素数 (高 DPI の画面では装置の画素)。画像の大きさの計算に使う
type guiCellMsg struct{ w, h int }

// guiKeyEvent は窓の keydown の中身 (JavaScript の KeyboardEvent の key・code と修飾キー)
type guiKeyEvent struct {
	Key   string `json:"key"`
	Code  string `json:"code"`
	Ctrl  bool   `json:"ctrl"`
	Shift bool   `json:"shift"`
	Alt   bool   `json:"alt"`
}

// guiSpecialKeys は KeyboardEvent.key → 正規化した名前
var guiSpecialKeys = map[string]string{
	"Enter": "enter", "Tab": "tab", "Escape": "esc", "Backspace": "bksp", "Delete": "delete", "Insert": "insert",
	"Home": "home", "End": "end", "PageUp": "pgup", "PageDown": "pgdn",
	"ArrowUp": "up", "ArrowDown": "down", "ArrowLeft": "left", "ArrowRight": "right",
	" ": "space", "Spacebar": "space",
}

// guiKeyTypes は正規化した名前 (Alt なし) → Bubble Tea v1 の KeyType。KeyType を総なめして作る
var guiKeyTypes = func() map[string]tea.KeyType {
	t := map[string]tea.KeyType{}
	for k := tea.KeyType(-200); k <= 127; k++ {
		if k == tea.KeyRunes {
			continue
		}
		c := keyMsgToCanon(tea.KeyMsg{Type: k})
		if c == "" || strings.HasPrefix(c, "alt+") {
			continue
		}
		if _, ok := t[c]; !ok {
			t[c] = k
		}
	}
	return t
}()

// guiKeyBase は keydown の基本のキー名 (修飾キーだけ・IME の処理中などは "")
func guiKeyBase(ev guiKeyEvent) string {
	if b, ok := guiSpecialKeys[ev.Key]; ok {
		return b
	}
	if len(ev.Key) >= 2 && ev.Key[0] == 'F' && strings.Trim(ev.Key[1:], "0123456789") == "" {
		return strings.ToLower(ev.Key)
	}
	switch {
	case strings.HasPrefix(ev.Code, "Key") && len(ev.Code) == 4:
		return strings.ToLower(ev.Code[3:]) // 配列によらず Ctrl+A などを英字で取る
	case strings.HasPrefix(ev.Code, "Digit") && len(ev.Code) == 6:
		return ev.Code[5:]
	}
	if rs := []rune(ev.Key); len(rs) == 1 && unicode.IsPrint(rs[0]) {
		return string(unicode.ToLower(rs[0]))
	}
	return ""
}

// guiKeyToMsg は窓の keydown を Bubble Tea のメッセージにする (送らないキーは nil)
func guiKeyToMsg(ev guiKeyEvent) tea.Msg {
	base := guiKeyBase(ev)
	if base == "" {
		return nil
	}
	rs := []rune(ev.Key)
	printable := len(rs) == 1 && unicode.IsPrint(rs[0]) && base != "space"
	// Alt + 文字は、端末と同じく「Alt 付きの文字」(Alt+Shift+O は Alt 付きの 'O')
	if printable && !ev.Ctrl {
		return tea.KeyMsg{Type: tea.KeyRunes, Runes: rs, Alt: ev.Alt}
	}
	canon := buildCanonKey(ev.Ctrl, ev.Shift, false, base)
	if t, ok := guiKeyTypes[canon]; ok {
		k := tea.KeyMsg{Type: t, Alt: ev.Alt}
		if t == tea.KeySpace {
			k.Runes = []rune{' '}
		}
		return k
	}
	return guiKeyMsg{canon: buildCanonKey(ev.Ctrl, ev.Shift, ev.Alt, base)}
}

// guiTextToMsgs は窓の文字入力 (xterm.js の onData: 打った文字・IME で確定した文字・貼り付け) をメッセージにする
func guiTextToMsgs(s string) []tea.Msg {
	const pasteStart, pasteEnd = "\x1b[200~", "\x1b[201~"
	var out []tea.Msg
	for s != "" {
		if strings.HasPrefix(s, pasteStart) {
			body := s[len(pasteStart):]
			end := strings.Index(body, pasteEnd)
			if end < 0 {
				end = len(body)
				s = ""
			} else {
				s = body[end+len(pasteEnd):]
			}
			if p := strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(body[:end]); p != "" {
				out = append(out, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(p), Paste: true})
			}
			continue
		}
		if s[0] == 0x1b {
			// 端末への問い合わせの応答などは捨てる (ESC 単独は Esc キー)
			if len(s) == 1 {
				out = append(out, tea.KeyMsg{Type: tea.KeyEsc})
			}
			if i := strings.Index(s[1:], "\x1b"); i >= 0 {
				s = s[1+i:]
			} else {
				s = ""
			}
			continue
		}
		i := strings.IndexAny(s, "\x1b\r\n\t\x7f\b")
		if i < 0 {
			i = len(s)
		}
		if i > 0 {
			rs := []rune(s[:i])
			if len(rs) == 1 && rs[0] == ' ' {
				out = append(out, tea.KeyMsg{Type: tea.KeySpace, Runes: rs})
			} else {
				out = append(out, tea.KeyMsg{Type: tea.KeyRunes, Runes: rs})
			}
			s = s[i:]
			continue
		}
		switch s[0] {
		case '\r', '\n':
			out = append(out, tea.KeyMsg{Type: tea.KeyEnter})
		case '\t':
			out = append(out, tea.KeyMsg{Type: tea.KeyTab})
		case 0x7f, '\b':
			out = append(out, tea.KeyMsg{Type: tea.KeyBackspace})
		}
		s = s[1:]
	}
	return out
}

// guiMode は GUI 版 (nyancli-gui.exe) で動いているか (guiMain が立てる)
var guiMode bool

// newTextInput は入力欄を作る。GUI 版ではカーソルを点滅させない: 窓は反転したセル (入力欄のカーソル) の位置に
// 端末のカーソルを置き、IME の変換の窓をそこに出すため、点滅で消えると変換の窓が飛ぶ
func newTextInput() textinput.Model {
	ti := textinput.New()
	// 貼り付け (Ctrl+V・Shift+Insert) は handleKey が受け持つ (input_paste.go)。textinput の Ctrl+V は結果が欄に届かない
	ti.KeyMap.Paste.SetEnabled(false)
	if guiMode {
		ti.Cursor.SetMode(cursor.CursorStatic)
	}
	return ti
}

// osHomeDir はホームのフォルダ (試験で差し替える)
var osHomeDir = os.UserHomeDir

// startDir は最初に開くフォルダ (ホーム。sub があればホームの下のそのフォルダ)
func startDir(sub string) string {
	home, err := osHomeDir()
	if err != nil || home == "" {
		home, _ = os.Getwd()
	}
	if sub != "" {
		if st, err := os.Stat(filepath.Join(home, sub)); err == nil && st.IsDir() {
			return filepath.ToSlash(filepath.Join(home, sub))
		}
	}
	return filepath.ToSlash(home)
}
