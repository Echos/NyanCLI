package main

// GUI 版は、終わるときに左右の画面で表示していたフォルダを覚え、次に開いたときにそこで開く (gui-last-dirs.json)。
//   - 起動の引数で場所を指定した画面は、指定を優先する
//   - 覚えるのはこの PC のフォルダだけ。アーカイブの中はそのアーカイブのあるフォルダ。リモート・検索の結果などは覚えない
//   - 前回のフォルダが無い・開けないときは、既定の表示にする

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const guiLastDirsFile = "gui-last-dirs.json"

// guiLastDirs は覚えておく左右の画面の場所 (applyStartSpec に渡せる形)
type guiLastDirs struct {
	Left  string `json:"left,omitempty"`
	Right string `json:"right,omitempty"`
	Saved string `json:"saved,omitempty"`
}

// lastDirSpec は画面の今の場所を、次に開くときの場所にする (覚えないものは空)
func lastDirSpec(p *PaneState) string {
	switch p.Kind {
	case ProvLocal:
		return p.Dir
	case ProvZip:
		// アーカイブの中は、アーカイブのあるフォルダにする (中の場所はアーカイブが変わると無くなるため)
		d := filepath.FromSlash(p.Dir)
		for d != "" {
			if st, err := os.Stat(d); err == nil {
				if st.IsDir() {
					return filepath.ToSlash(d)
				}
				return filepath.ToSlash(filepath.Dir(d))
			}
			parent := filepath.Dir(d)
			if parent == d {
				break
			}
			d = parent
		}
		return ""
	}
	return ""
}

// saveGUILastDirs は今のタブの左右の画面の場所を書く。覚えない場所の画面は空 (次は既定の表示)
func saveGUILastDirs(path string, m *model) error {
	if m == nil || len(m.tabs) == 0 {
		return nil
	}
	t := m.activeTab()
	d := guiLastDirs{
		Left:  lastDirSpec(&t.Panes[0]),
		Right: lastDirSpec(&t.Panes[1]),
		Saved: time.Now().Format(time.RFC3339),
	}
	b, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// applyGUILastDirs は、起動の引数で指定していない画面に、前回の場所を入れる。
// 前回の場所が使えない (無い・開けない) 画面は、何もしない (既定の表示)
func applyGUILastDirs(cfg *Config, path string) {
	b, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var d guiLastDirs
	if json.Unmarshal(b, &d) != nil {
		return
	}
	if cfg.StartLeft == "" && usableLastDir(d.Left) {
		cfg.StartLeft = d.Left
	}
	if cfg.StartRight == "" && usableLastDir(d.Right) {
		cfg.StartRight = d.Right
	}
}

// usableLastDir は前回の場所が今も開けるか
func usableLastDir(spec string) bool {
	s := strings.TrimSpace(spec)
	if s == "" {
		return false
	}
	if strings.HasPrefix(s, "@") || (strings.Contains(s, ":") && !isWinDriveColon(s)) {
		return false // 覚えないもの (リモートなど)。手で書き換えられていても使わない
	}
	f, err := os.Open(filepath.FromSlash(s))
	if err != nil {
		return false
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || !st.IsDir() {
		return false
	}
	_, err = f.Readdirnames(1) // 中を読めるか (空のフォルダは io.EOF で読める)
	return err == nil || errors.Is(err, io.EOF)
}
