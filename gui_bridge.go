package main

// GUI 版 (nyancli-gui.exe) の画面の橋渡し。Bubble Tea が書く画面 (ANSI の文字列) を窓の xterm.js へ渡す。
//
// 画像は TUI と同じく Kitty graphics の命令 (kitty.go) として画面に入ってくる。xterm.js は Kitty graphics を
// 一部しか扱えない (addon-image の Kitty は alpha) ので、ここで命令を読み替える:
//   - データの送信 (a=t / a=T。4096 文字ごとの分割を含む) は、画像を guiImages に溜め、窓には渡さない
//   - 置く命令 (a=p、a=T の置く部分) は、独自の OSC 5379 "place;<id>;<版>;<列数>;<行数>" に替える。
//     xterm.js は OSC を読んだ時点のカーソルの位置を教えてくれるので、窓はそのセルに <img> を重ねる
//   - 消す命令 (a=d) は OSC 5379 "del;<id>" に替える
// 画像のデータは窓が /ctimg/<id>/<版> で取りに来る (guiImages.ServeHTTP)。
// どれも窓に依存しないので、ビルドタグなしで TUI と一緒にテストする。

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
)

// guiOSC は窓 (frontend/main.js) と決めた OSC の番号
const guiOSC = 5379

// guiImages は窓へ渡す画像 (Kitty の画像 ID ごとに最新の 1 枚)
type guiImages struct {
	mu   sync.Mutex
	data map[int][]byte
	ver  map[int]int
}

func newGuiImages() *guiImages {
	return &guiImages{data: map[int][]byte{}, ver: map[int]int{}}
}

func (g *guiImages) put(id int, png []byte) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.data[id] = png
	g.ver[id]++
	return g.ver[id]
}

func (g *guiImages) version(id int) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.ver[id]
}

func (g *guiImages) drop(id int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.data, id)
}

// ServeHTTP は /ctimg/<id>/<版> に画像 (PNG) を返す。版が古くても今の画像を返す (窓は新しい版の命令で取り直す)
func (g *guiImages) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(parts) < 2 || parts[0] != "ctimg" {
		http.NotFound(w, r)
		return
	}
	id, err := strconv.Atoi(parts[1])
	if err != nil {
		http.NotFound(w, r)
		return
	}
	g.mu.Lock()
	b := g.data[id]
	g.mu.Unlock()
	if b == nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "max-age=60")
	_, _ = w.Write(b)
}

// kittyFilter は画面の文字列の中の Kitty graphics の命令を OSC 5379 に読み替える (書き込みをまたぐ命令にも対応する)
type kittyFilter struct {
	img   *guiImages
	carry []byte // 前の書き込みの末尾で切れていた命令

	cur      int             // 分割して送られている最中の画像 ID (0: なし)
	curB64   strings.Builder // その base64
	curPlace string          // 送り終えたら置く命令 (a=T の c・r。空: 置かない)
}

func newKittyFilter(img *guiImages) *kittyFilter { return &kittyFilter{img: img} }

var kittyAPC = []byte("\x1b_G")

// translate は 1 回の書き込みを読み替える
func (f *kittyFilter) translate(p []byte) []byte {
	if len(f.carry) > 0 {
		p = append(f.carry, p...)
		f.carry = nil
	}
	if !bytes.Contains(p, kittyAPC) && !bytes.HasSuffix(p, []byte("\x1b")) && !bytes.HasSuffix(p, []byte("\x1b_")) {
		return p
	}
	out := make([]byte, 0, len(p))
	for {
		i := bytes.Index(p, kittyAPC)
		if i < 0 {
			// 末尾が命令の始まりの途中なら次の書き込みへ回す
			for _, pre := range [][]byte{[]byte("\x1b_"), []byte("\x1b")} {
				if bytes.HasSuffix(p, pre) {
					f.carry = append([]byte(nil), pre...)
					p = p[:len(p)-len(pre)]
					break
				}
			}
			return append(out, p...)
		}
		out = append(out, p[:i]...)
		rest := p[i+len(kittyAPC):]
		j := bytes.Index(rest, []byte("\x1b\\"))
		if j < 0 {
			f.carry = append([]byte(nil), p[i:]...)
			return out
		}
		out = append(out, f.command(string(rest[:j]))...)
		p = rest[j+2:]
	}
}

// command は 1 つの命令 ("a=T,f=100,...;<base64>" の部分) を読み、窓へ渡す文字列を返す
func (f *kittyFilter) command(s string) string {
	ctrl, payload, _ := strings.Cut(s, ";")
	kv := map[string]string{}
	for _, part := range strings.Split(ctrl, ",") {
		if k, v, ok := strings.Cut(part, "="); ok {
			kv[k] = v
		}
	}
	id, _ := strconv.Atoi(kv["i"])
	switch kv["a"] {
	case "":
		// 分割の続き (m=1 / m=0)
		if f.cur == 0 {
			return ""
		}
		f.curB64.WriteString(payload)
		if kv["m"] != "1" {
			return f.finish()
		}
		return ""
	case "t", "T":
		f.cur = id
		f.curB64.Reset()
		f.curB64.WriteString(payload)
		f.curPlace = ""
		if kv["a"] == "T" {
			f.curPlace = kv["c"] + ";" + kv["r"]
		}
		if kv["m"] != "1" {
			return f.finish()
		}
		return ""
	case "p":
		return guiOSCPlace(id, f.img.version(id), kv["c"]+";"+kv["r"])
	case "d":
		f.img.drop(id)
		return fmt.Sprintf("\x1b]%d;del;%d\x07", guiOSC, id)
	}
	return "" // a=q (問い合わせ) など
}

func (f *kittyFilter) finish() string {
	id, place := f.cur, f.curPlace
	f.cur, f.curPlace = 0, ""
	png, err := base64.StdEncoding.DecodeString(f.curB64.String())
	f.curB64.Reset()
	if err != nil || id == 0 {
		return ""
	}
	ver := f.img.put(id, png)
	if place == "" {
		return ""
	}
	return guiOSCPlace(id, ver, place)
}

func guiOSCPlace(id, ver int, cr string) string {
	return fmt.Sprintf("\x1b]%d;place;%d;%d;%s\x07", guiOSC, id, ver, cr)
}

// guiScreen は Bubble Tea の書き込み先。読み替えた文字列を send (窓へ渡す関数) に渡す
type guiScreen struct {
	mu     sync.Mutex
	filter *kittyFilter
	send   func(string)
}

func (s *guiScreen) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.filter.translate(append([]byte(nil), p...))
	if len(out) > 0 && s.send != nil {
		s.send(string(out))
	}
	return len(p), nil
}
