package main

// 文字の入力欄への貼り付け (名前の変更・新規作成・パス欄の編集・検索・コマンド行など、textinput の欄すべて)。
//   - Ctrl+V・Shift+Insert・入力中の右クリックで、クリップボードの文字を今フォーカスのある欄に入れる
//   - 改行を含む文字は 1 行目 (空でない最初の行) だけを入れる。末尾の改行は外す。タブは空白になる (textinput の決まり)
//   - 端末・窓が「貼り付け」として送ってきた文字 (KeyMsg.Paste) も同じ扱いにする
//
// bubbles の textinput の Ctrl+V は、クリップボードを読む命令を返し、その結果のメッセージ (非公開の型) を
// 自分の Update で受ける作り。このファイラーは入力欄へキーしか渡さないため、その結果が届かない。
// そこで textinput の Ctrl+V は止め、ここで読んで、打った文字と同じ道 (handleKey) で欄へ入れる。

import (
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
)

// clipboardTextReader はクリップボードの文字を読む (試験で差し替える)
var clipboardTextReader = readTextFromClipboard

// readClipboardTextRetry はクリップボードの文字を読む。ほかのアプリが開いている間は失敗するので、少し待って読み直す
func readClipboardTextRetry() (string, error) {
	var s string
	var err error
	for i := 0; i < 5; i++ {
		if s, err = clipboardTextReader(); err == nil {
			return s, nil
		}
		time.Sleep(30 * time.Millisecond)
	}
	return s, err
}

// isPasteKey は入力欄で貼り付けにするキーか
func isPasteKey(key string) bool {
	return key == "ctrl+v" || key == "shift+insert"
}

// activeTextInput は今フォーカスのある文字の入力欄 (無ければ nil)
func (m *model) activeTextInput() *textinput.Model {
	switch {
	case m.ov.kind != ovNone:
		for _, in := range []*textinput.Model{&m.ov.input, &m.ov.input2, &m.ov.input3} {
			if in.Focused() {
				return in
			}
		}
		return nil
	case m.pathEdit.on:
		return &m.pathEdit.input
	case m.mode == ModeIncSearch:
		return &m.incInput
	}
	return nil
}

// pasteLine は貼り付ける文字を 1 行にする。改行を含むときは空でない最初の行だけにし、multi を返す
func pasteLine(s string) (line string, multi bool) {
	s = strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(s)
	s = strings.TrimRight(s, "\n")
	if !strings.Contains(s, "\n") {
		return s, false
	}
	for _, l := range strings.Split(s, "\n") {
		if strings.TrimSpace(l) != "" {
			return l, true
		}
	}
	return "", true
}

// pasteIntoTextInput はクリップボードの文字を今の入力欄に貼る
func (m *model) pasteIntoTextInput() tea.Cmd {
	s, err := readClipboardTextRetry()
	if err != nil {
		m.setStatus("クリップボードを読めません: "+err.Error(), true)
		return nil
	}
	if s == "" {
		m.setStatus("クリップボードに文字がありません", true)
		return nil
	}
	return m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s), Paste: true})
}
