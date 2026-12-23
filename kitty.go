package main

// Kitty graphics protocol で画像をプレビュー欄に置く。
//
// 守ること:
//   - 決まった画像 ID と placement ID (p=1) で a=T を送り、前の画像を置き換える。端末に画像を溜めない
//   - base64 は 4096 文字ごとのチャンク (m=1) に分け、q=2 で応答を抑える。1 フレームは 1 回の write で送る
//     (Bubble Tea は 1 フレームを 1 回で書く。途中で切れると、画像のデータが文字として画面に出る端末がある)
//   - 消すときは d=I で配置と画像データを両方消す
//   - 画像の下のセルには文字を書かない (カーソルを進めるだけ。CSI n C)
//
// 1 枚の画像 (プレビュー・画像のビューア) は、データの送信 (a=t) と置く命令 (a=p) を分ける。
//   - 描画 (View) の行には、小さな置く命令 (a=p) だけを入れる。画像のある行は一覧の行と同じ行に並ぶため、
//     データ (写真で 1 MB 超) を行に埋め込むと、一覧が少し変わるだけで丸ごと送り直しになる
//   - データは termOut が、置く命令を含む書き込みの先頭に 1 度だけ付ける (端末に送ったデータと違う画像のときだけ)。
//     同じ 1 回の write に入れる。端末に残すデータは1 枚 (同じ id で置き換える)
//   - 置く命令の z (重なり順) を画像ごとに変え、画像が替われば行も必ず変わるようにする (Bubble Tea は同じ行を書き直さないため)
// サムネイルの一覧も同じく、行には置く命令 (a=p) だけを入れ、データ (a=t) はタイルの画像が替わったときだけ送る。
// 消すのは、端末への書き込みを包む termOut が、画像を出さないフレームになったときに付け足す
// (古いフレームが後から書かれても、画像が残らないようにするため)

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/term"
)

const kittyChunk = 4096

// 画像 ID の既定。
// 問い合わせに base、画像に base+1 を使う
const defaultImageID = 4400

// kittyTransmit は PNG を画像 id・placement 1 として、今のカーソルの位置に cols×rows セルの大きさで置くシーケンス
// (C=1 でカーソルは動かさない)。同じ id で送り直すと前の画像と置き換わる
func kittyTransmit(png []byte, id, cols, rows int) string {
	return kittyTransmitB64(base64.StdEncoding.EncodeToString(png), id, cols, rows)
}

// kittyTransmitB64 は base64 済み PNG データを任意の Kitty 画像 ID・placement 1 で配置するシーケンスを組み立てる。
func kittyTransmitB64(data string, id, cols, rows int) string {
	var b strings.Builder
	b.Grow(len(data) + len(data)/kittyChunk*8 + 96)
	for off := 0; off < len(data); off += kittyChunk {
		end := off + kittyChunk
		more := 1
		if end >= len(data) {
			end, more = len(data), 0
		}
		if off == 0 {
			fmt.Fprintf(&b, "%sp=1,c=%d,r=%d,C=1,q=2,m=%d;%s\x1b\\", transmitPrefix(id), cols, rows, more, data[off:end])
		} else {
			fmt.Fprintf(&b, "\x1b_Gm=%d;%s\x1b\\", more, data[off:end])
		}
	}
	return b.String()
}

// kittyUpload は PNG を画像 id のデータとして送るだけのシーケンス (a=t。置かない)。同じ id で送ると前のデータと置き換わる
func kittyUpload(png []byte, id int) string {
	return kittyUploadB64(base64.StdEncoding.EncodeToString(png), id)
}

// kittyUploadB64 は base64 済みの PNG を画像 id のデータとして送るだけのシーケンス (a=t)
func kittyUploadB64(data string, id int) string {
	var b strings.Builder
	b.Grow(len(data) + len(data)/kittyChunk*8 + 64)
	for off := 0; off < len(data); off += kittyChunk {
		end := off + kittyChunk
		more := 1
		if end >= len(data) {
			end, more = len(data), 0
		}
		if off == 0 {
			fmt.Fprintf(&b, "\x1b_Ga=t,f=100,t=d,i=%d,q=2,m=%d;%s\x1b\\", id, more, data[off:end])
		} else {
			fmt.Fprintf(&b, "\x1b_Gm=%d;%s\x1b\\", more, data[off:end])
		}
	}
	return b.String()
}

// placePrefix は置く命令の先頭 (termOut が「このフレームは画像を置く」と見分けるのにも使う)
func placePrefix(id int) string { return fmt.Sprintf("\x1b_Ga=p,i=%d,", id) }

// kittyPlace は送ってあるデータ (id) を、今のカーソルの位置に cols×rows セルの大きさで placement 1 として置く (C=1 でカーソルは動かさない)。
// z は画像ごとに変える値 (imageZ)。置き直すと同じ placement が置き換わる
func kittyPlace(id, cols, rows, z int) string {
	return fmt.Sprintf("%sp=1,c=%d,r=%d,z=%d,C=1,q=2\x1b\\", placePrefix(id), cols, rows, z)
}

// imageZ は画像 (plan.key) ごとの z (1〜999。どれも文字の上に重なる)。画像が替われば置く命令の文字列も変わる
func imageZ(key string) int {
	h := uint32(2166136261)
	for i := 0; i < len(key); i++ {
		h = (h ^ uint32(key[i])) * 16777619
	}
	return int(h%999) + 1
}

// transmitPrefix は送信のシーケンスの先頭 (termOut が「画像を送った」と見分けるのにも使う)
func transmitPrefix(id int) string { return fmt.Sprintf("\x1b_Ga=T,f=100,t=d,i=%d,", id) }

// kittyDelete は画像 id の配置と画像データを両方消すシーケンス
func kittyDelete(id int) string { return fmt.Sprintf("\x1b_Ga=d,d=I,i=%d,q=2\x1b\\", id) }

// kittyQuery は対応の問い合わせ。応答 "\x1b_Gi=<id>;OK\x1b\\" が DA1 の応答より先に来れば対応している
func kittyQuery(id int) string {
	return fmt.Sprintf("\x1b_Gi=%d,s=1,v=1,a=q,t=d,f=24;AAAA\x1b\\", id)
}

// ---- 端末への問い合わせ ----

var (
	re16t = regexp.MustCompile(`\x1b\[6;(\d+);(\d+)t`)
	re14t = regexp.MustCompile(`\x1b\[4;(\d+);(\d+)t`)
	reDA  = regexp.MustCompile(`\x1b\[\?[0-9;]*c`)
)

// probeResult は端末への問い合わせの結果
type probeResult struct {
	kitty  bool
	cw, ch int    // セルのピクセル数 (分からなければ 0)
	src    string // セルの大きさの出どころ
	err    string // 問い合わせられなかった理由
}

// parseProbe は問い合わせの応答 (CSI 16 t・CSI 14 t・Kitty graphics・DA1) を読む
func parseProbe(s string, id, cols, rows int) probeResult {
	var r probeResult
	if m := re16t.FindStringSubmatch(s); m != nil {
		r.ch, _ = strconv.Atoi(m[1])
		r.cw, _ = strconv.Atoi(m[2])
		r.src = "CSI 16 t"
	}
	if (r.cw <= 0 || r.ch <= 0) && cols > 0 && rows > 0 {
		if m := re14t.FindStringSubmatch(s); m != nil {
			h, _ := strconv.Atoi(m[1])
			w, _ := strconv.Atoi(m[2])
			r.cw, r.ch, r.src = w/cols, h/rows, "CSI 14 t"
		}
	}
	if r.cw <= 0 || r.ch <= 0 {
		r.cw, r.ch, r.src = 0, 0, ""
	}
	r.kitty = strings.Contains(s, fmt.Sprintf("\x1b_Gi=%d;OK", id))
	return r
}

// probeTerminal は Bubble Tea がキー入力を読み始める前に一度だけ、端末にセルのピクセル数 (CSI 16 t / 14 t) と
// Kitty graphics の対応を問い合わせる。最後に DA1 (CSI c) を送り、その応答が来た時点で打ち切る
// (応答しない端末でも timeout で打ち切る)。起動後は問い合わせない (応答がキー入力として読まれるため)
func probeTerminal(id int, timeout time.Duration) probeResult {
	inFd, outFd := int(os.Stdin.Fd()), int(os.Stdout.Fd())
	if !term.IsTerminal(inFd) || !term.IsTerminal(outFd) {
		return probeResult{err: "端末ではない"}
	}
	restoreVT := enableVT()
	defer restoreVT()
	old, err := term.MakeRaw(inFd)
	if err != nil {
		return probeResult{err: err.Error()}
	}
	defer term.Restore(inFd, old)
	cols, rows, _ := term.GetSize(outFd)

	rd, cancel := probeReader()
	done := make(chan string, 1)
	go func() {
		var buf []byte
		b := make([]byte, 256)
		for !reDA.Match(buf) {
			n, err := rd.Read(b)
			buf = append(buf, b[:n]...)
			if err != nil {
				break
			}
		}
		done <- string(buf)
	}()
	os.Stdout.WriteString("\x1b[16t\x1b[14t" + kittyQuery(id) + "\x1b[c")
	var s string
	select {
	case s = <-done:
	case <-time.After(timeout):
		cancel()
		select {
		case s = <-done:
		case <-time.After(200 * time.Millisecond):
		}
		r := parseProbe(s, id, cols, rows)
		if !r.kitty {
			r.err = "端末が応答しない"
		}
		return r
	}
	cancel()
	r := parseProbe(s, id, cols, rows)
	// Linux・macOS はウィンドウのピクセル数 (TIOCGWINSZ) が取れればそれを使う
	if pw, ph := winPixels(); pw > 0 && ph > 0 {
		r.cw, r.ch, r.src = pw, ph, "TIOCGWINSZ"
	}
	return r
}

// ---- 端末への書き込み ----

// termOut は Bubble Tea の出力 (os.Stdout) を包む。画像を出さないフレームになったら、
// 同じ書き込みの末尾で画像を消す (古いフレームが画像を送り直した場合も、同じ書き込みの中で消える)。
// Bubble Tea が端末として扱えるよう、Read・Close・Fd は os.Stdout のものをそのまま使う
type termOut struct {
	*os.File              // 端末のとき。GUI 版では nil (Bubble Tea は端末ではないと判断する)
	w           io.Writer // 書き込み先 (端末のときは File と同じ)
	mu          sync.Mutex
	id          int
	prefix      []byte
	place       []byte             // 置く命令の先頭 (a=p,i=id)
	want        bool               // 最新のフレームが単体画像を出す
	shown       bool               // 端末に単体画像を送った (まだ消していない)
	wantKey     string             // 最新のフレームが置く画像 (plan.key)
	wantUpload  string             // その画像のデータの送信 (kittyUpload)
	uploaded    string             // 端末にデータを送ってある画像 (plan.key)
	uploads     int                // データを送った回数 (計測・試験用)
	wantThumbs  map[int]thumbFrame // 最新のフレームが置くサムネイル (画像 ID → 画像)
	shownThumbs map[int]bool       // 端末に置いたサムネイル (まだ消していない)
	thumbSent   map[int]string     // 端末にデータを送ってあるサムネイルの画像 (画像 ID → plan.key)
	thumbUps    int                // サムネイルのデータを送った回数 (計測・試験用)
}

// thumbFrame はサムネイル 1 枚の、置く画像 (plan.key) と base64 のデータ
type thumbFrame struct {
	key string
	b64 string
}

func newTermOut(f *os.File, id int) *termOut {
	o := newTermOutWriter(f, id)
	o.File = f
	return o
}

// newTermOutWriter は端末でない書き込み先 (GUI 版の橋渡し) の termOut を作る
func newTermOutWriter(w io.Writer, id int) *termOut {
	return &termOut{
		w:           w,
		id:          id,
		prefix:      []byte(transmitPrefix(id)),
		place:       []byte(placePrefix(id)),
		wantThumbs:  map[int]thumbFrame{},
		shownThumbs: map[int]bool{},
		thumbSent:   map[int]string{},
	}
}

// setWant は描画 (View) が、そのフレームで画像 (o.id) を出すかを伝える
func (o *termOut) setWant(v bool) {
	o.mu.Lock()
	o.want = v
	o.mu.Unlock()
}

// setUpload は、最新のフレームが置く画像と、そのデータの送信を伝える (置かないフレームは空)
func (o *termOut) setUpload(key, seq string) {
	o.mu.Lock()
	o.wantKey, o.wantUpload = key, seq
	o.mu.Unlock()
}

// resetUpload は、端末のデータが消えたかもしれないとき (大きさの変更・外のプログラムから戻った) に、次に置くときに送り直させる
func (o *termOut) resetUpload() {
	o.mu.Lock()
	o.uploaded = ""
	clear(o.thumbSent)
	o.mu.Unlock()
}

// setWantThumbs はサムネイルの一覧で、最新のフレームが置く画像 (画像 ID → 画像とデータ) を伝える
func (o *termOut) setWantThumbs(want map[int]thumbFrame) {
	o.mu.Lock()
	clear(o.wantThumbs)
	for id, f := range want {
		if id > 0 {
			o.wantThumbs[id] = f
		}
	}
	o.mu.Unlock()
}

func (o *termOut) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	var pre string
	if bytes.Contains(p, o.prefix) {
		o.shown = true
		o.uploaded = ""
	}
	if bytes.Contains(p, o.place) {
		o.shown = true
		// 置く画像のデータを、まだ端末に送っていなければ、同じ書き込みの先頭で送る
		if o.wantKey != "" && o.wantKey != o.uploaded && o.wantUpload != "" {
			pre = o.wantUpload
			o.uploaded = o.wantKey
			o.uploads++
		}
	}
	var thumbPre strings.Builder
	for id, f := range o.wantThumbs {
		if !bytes.Contains(p, []byte(placePrefix(id))) {
			continue
		}
		o.shownThumbs[id] = true
		// そのタイルの画像のデータを、まだ端末に送っていなければ (画像が替わったときだけ)、同じ書き込みの先頭で送る
		if f.b64 != "" && o.thumbSent[id] != f.key {
			thumbPre.WriteString(kittyUploadB64(f.b64, id))
			o.thumbSent[id] = f.key
			o.thumbUps++
		}
	}
	pre += thumbPre.String()

	var delSeq strings.Builder
	if o.shown && !o.want {
		o.shown = false
		o.uploaded = "" // d=I でデータも消える
		delSeq.WriteString(kittyDelete(o.id))
	}
	for id := range o.shownThumbs {
		if _, ok := o.wantThumbs[id]; !ok {
			delSeq.WriteString(kittyDelete(id))
			delete(o.shownThumbs, id)
			delete(o.thumbSent, id) // d=I でデータも消える
		}
	}

	if delSeq.Len() > 0 || pre != "" {
		delBytes := delSeq.String()
		buf := make([]byte, 0, len(pre)+len(p)+len(delBytes))
		buf = append(append(append(buf, pre...), p...), delBytes...)
		if _, err := o.w.Write(buf); err != nil {
			return 0, err
		}
		return len(p), nil
	}
	return o.w.Write(p)
}

// clear は終了時に画像を消す
func (o *termOut) clear() {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.want, o.shown = false, false
	o.uploaded = ""
	var sb strings.Builder
	sb.WriteString(kittyDelete(o.id))
	for id := range o.shownThumbs {
		sb.WriteString(kittyDelete(id))
	}
	clear(o.wantThumbs)
	clear(o.shownThumbs)
	clear(o.thumbSent)
	io.WriteString(o.w, sb.String())
}
