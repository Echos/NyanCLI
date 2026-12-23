package main

// リモート (machine:/path) のアーカイブの中を、手元のアーカイブと同じくフォルダとして見る。
//
// やり方の候補:
//   - リモートで開く (unzip -l・7z l をリモートで動かす): リモートに道具があるとは限らず、一覧・プレビュー・取り出しをすべて作り直しになる
//   - 丸ごと手元に持ってくる: 手元のアーカイブの仕組みがそのまま使えるが、大きなアーカイブでは時間とディスクを使う
//   → zip は「必要な所だけ」読む。zip は末尾に目次 (central directory) があり、各ファイルの位置が分かるので、
//     末尾と目次だけを ssh で持ってきて一覧を出し、中のファイルは開いたとき・写すときにその範囲だけを持ってくる。
//     持ってきた範囲は state/view-cache/remote-arc/ に残し、同じアーカイブ (大きさ・更新日時が同じ) なら持ってこない。
//     手元には小さな印のファイル (アーカイブと同じ名前) を置き、zip を開く所 (openZipDisk) がそれを見てリモートを読む。
//     ほかの形式 (tar.gz・7z・rar など) は途中から読めないので丸ごと持ってくる。大きいもの (remoteArcConfirmBytes 超) は確認を出す。
//   - dry-run では、リモートから手元に写さないので開かない (理由を出す)。

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"archive/zip"
	tea "github.com/charmbracelet/bubbletea"
)

const (
	remoteZipMaxFetch = 32 << 20 // 1 回で持ってくる範囲の上限
	remoteArcMetaName = ".nyancli-remote.json"
)

// remoteArcConfirmBytes は、丸ごと持ってくる形式でこれより大きければ確認する大きさ (試験で変える)
var remoteArcConfirmBytes int64 = 64 << 20

// remoteArcMeta は手元の印のフォルダに置く、元のリモートのアーカイブの情報
type remoteArcMeta struct {
	Machine string `json:"machine"`
	Path    string `json:"path"`
	Size    int64  `json:"size"`
	Mtime   int64  `json:"mtime"`
	Zip     bool   `json:"zip"`   // 必要な所だけ読む
	Whole   bool   `json:"whole"` // 丸ごと持ってきた
}

var (
	remoteArcMu      sync.Mutex
	remoteArcCfg     Config                          // ssh の設定 (newModel で入れる)
	remoteZipReaders = map[string]*remoteZipReader{} // 印のファイルのパス → 読むもの
)

func setRemoteArcConfig(cfg Config) {
	remoteArcMu.Lock()
	remoteArcCfg = cfg
	remoteArcMu.Unlock()
}

func remoteArcBase(root string) string {
	if root == "" {
		return filepath.Join(os.TempDir(), "nyancli-remote-arc")
	}
	return filepath.Join(filepath.FromSlash(root), "state", "view-cache", "remote-arc")
}

// remoteArcMirrorPath は、リモートのアーカイブの代わりに置く手元のパス (アーカイブと同じ名前。大きさ・更新日時が変われば別の場所)
func remoteArcMirrorPath(root, machine, rpath string, size, mtime int64) string {
	h := sha1.Sum([]byte(machine + ":" + rpath))
	dir := fmt.Sprintf("%s-%s-%d-%d", unsafeNameRe.ReplaceAllString(machine, "_"), hex.EncodeToString(h[:])[:12], size, mtime)
	return filepath.ToSlash(filepath.Join(remoteArcBase(root), dir, baseName(rpath)))
}

func readRemoteArcMeta(mirror string) (remoteArcMeta, bool) {
	var m remoteArcMeta
	b, err := os.ReadFile(filepath.Join(filepath.Dir(filepath.FromSlash(mirror)), remoteArcMetaName))
	if err != nil || json.Unmarshal(b, &m) != nil || m.Machine == "" {
		return m, false
	}
	return m, true
}

func writeRemoteArcMeta(mirror string, m remoteArcMeta) error {
	b, _ := json.MarshalIndent(m, "", "  ")
	return writeAtomicTextFile(filepath.Join(filepath.Dir(filepath.FromSlash(mirror)), remoteArcMetaName), string(b)+"\n")
}

// remoteArcOf は、手元のパス (アーカイブの中を含む) がリモートのアーカイブの代わりなら、元のマシン・パスと、中のパスを返す
func remoteArcOf(p string) (meta remoteArcMeta, mirror, inner string, ok bool) {
	host, rest, found := splitHostArchivePath(p)
	if !found {
		return meta, "", "", false
	}
	m, ok := readRemoteArcMeta(host)
	if !ok {
		return meta, "", "", false
	}
	return m, host, rest, true
}

// displayArcPath は、リモートのアーカイブの中のパスを machine:/path/arc.zip/中 の形で出す (手元のアーカイブはそのまま)
func displayArcPath(p string) string {
	if m, _, inner, ok := remoteArcOf(p); ok {
		s := m.Machine + ":" + m.Path
		if inner != "" {
			s += "/" + inner
		}
		return s
	}
	return p
}

// prepareRemoteArchive は、リモートのアーカイブを開けるように手元に用意し、印のファイルのパスを返す。
// 丸ごと持ってくる形式で大きいときは、allowWhole が false なら needBytes に大きさを返す (確認してからもう一度呼ぶ)
func prepareRemoteArchive(ctx context.Context, cfg Config, machine, rpath string, allowWhole bool, upd func(int64)) (mirror string, needBytes int64, err error) {
	out, err := cfg.sshOutput(ctx, machine, "stat -L -c '%s %Y' -- "+shQuote(rpath))
	if err != nil {
		return "", 0, fmt.Errorf("%s を調べられない: %w", xferLoc(machine, rpath), err)
	}
	f := strings.Fields(strings.TrimSpace(out))
	if len(f) < 2 {
		return "", 0, fmt.Errorf("%s の大きさが分からない", xferLoc(machine, rpath))
	}
	size, _ := strconv.ParseInt(f[0], 10, 64)
	mt, _ := strconv.ParseInt(f[1], 10, 64)
	mirror = remoteArcMirrorPath(cfg.Root, machine, rpath, size, mt)
	meta := remoteArcMeta{Machine: machine, Path: rpath, Size: size, Mtime: mt}
	if old, ok := readRemoteArcMeta(mirror); ok && (old.Zip || old.Whole) {
		if old.Zip {
			_, err = getRemoteZipReader(mirror, old)
		}
		return mirror, 0, err
	}
	if err := os.MkdirAll(filepath.Dir(filepath.FromSlash(mirror)), 0o755); err != nil {
		return "", 0, err
	}
	if isZipFile(rpath) {
		meta.Zip = true
		// 印のファイル (中身は使わない。zip を開く所が隣の情報を見てリモートを読む)
		if err := os.WriteFile(filepath.FromSlash(mirror), []byte("nyancli: remote zip placeholder\n"), 0o644); err != nil {
			return "", 0, err
		}
		if err := writeRemoteArcMeta(mirror, meta); err != nil {
			return "", 0, err
		}
		if _, err := getRemoteZipReader(mirror, meta); err != nil {
			_ = os.Remove(filepath.Join(filepath.Dir(filepath.FromSlash(mirror)), remoteArcMetaName))
			return "", 0, err
		}
		return mirror, 0, nil
	}
	if size > remoteArcConfirmBytes && !allowWhole {
		return "", size, nil
	}
	tmp := filepath.FromSlash(mirror) + ".part"
	fw, err := os.Create(tmp)
	if err != nil {
		return "", 0, err
	}
	var w io.Writer = fw
	if upd != nil {
		w = progressWriter{w: fw, fn: upd}
	}
	stderr, err := cfg.sshExec(ctx, machine, "cat -- "+shQuote(rpath), nil, w)
	fw.Close()
	if err != nil {
		_ = os.Remove(tmp)
		return "", 0, fmt.Errorf("%s を持ってこられない: %s", xferLoc(machine, rpath), errText(err, stderr))
	}
	if fi, err := os.Stat(tmp); err != nil || fi.Size() != size {
		_ = os.Remove(tmp)
		return "", 0, fmt.Errorf("%s を持ってくる途中で切れた", xferLoc(machine, rpath))
	}
	_ = os.Remove(filepath.FromSlash(mirror))
	if err := os.Rename(tmp, filepath.FromSlash(mirror)); err != nil {
		return "", 0, err
	}
	_ = os.Chtimes(filepath.FromSlash(mirror), time.Unix(mt, 0), time.Unix(mt, 0))
	meta.Whole = true
	return mirror, 0, writeRemoteArcMeta(mirror, meta)
}

type progressWriter struct {
	w  io.Writer
	fn func(int64)
}

func (p progressWriter) Write(b []byte) (int, error) {
	n, err := p.w.Write(b)
	p.fn(int64(n))
	return n, err
}

// openRemoteZipMirror は、p がリモートの zip の印のファイルなら、リモートを必要な所だけ読む zip を返す (ok=true)
func openRemoteZipMirror(p string) (*zipRC, bool, error) {
	meta, ok := readRemoteArcMeta(p)
	if !ok || !meta.Zip || !strings.EqualFold(filepath.Base(filepath.FromSlash(p)), baseName(meta.Path)) {
		return nil, false, nil
	}
	r, err := getRemoteZipReader(p, meta)
	if err != nil {
		return nil, true, err
	}
	zr, err := zip.NewReader(r, meta.Size)
	if err != nil {
		return nil, true, fmt.Errorf("%s を zip として読めない: %w", xferLoc(meta.Machine, meta.Path), err)
	}
	return &zipRC{Reader: zr}, true, nil
}

func getRemoteZipReader(mirror string, meta remoteArcMeta) (*remoteZipReader, error) {
	key := strings.ToLower(filepath.ToSlash(mirror))
	remoteArcMu.Lock()
	r := remoteZipReaders[key]
	cfg := remoteArcCfg
	remoteArcMu.Unlock()
	if r != nil {
		return r, nil
	}
	r = &remoteZipReader{cfg: cfg, meta: meta, dir: filepath.Join(filepath.Dir(filepath.FromSlash(mirror)), "chunks")}
	if err := r.init(); err != nil {
		return nil, err
	}
	remoteArcMu.Lock()
	remoteZipReaders[key] = r
	remoteArcMu.Unlock()
	return r, nil
}

// --- リモートの zip を必要な所だけ読む ---

type rzChunk struct {
	off, n int64
	file   string
}

// remoteZipReader は io.ReaderAt。持っていない範囲を読もうとしたら、その範囲を含む項目 (次の項目の頭まで) をまとめて ssh で持ってくる
type remoteZipReader struct {
	cfg    Config
	meta   remoteArcMeta
	dir    string
	mu     sync.Mutex
	chunks []rzChunk
	bounds []int64 // 各項目の頭・目次の頭・末尾 (持ってくる範囲の区切り)
	fetchN int     // 持ってきた回数 (試験用)
}

func (r *remoteZipReader) init() error {
	if err := os.MkdirAll(r.dir, 0o755); err != nil {
		return err
	}
	// 前に持ってきた範囲
	ents, _ := os.ReadDir(r.dir)
	for _, e := range ents {
		var off, n int64
		if _, err := fmt.Sscanf(e.Name(), "%d-%d.bin", &off, &n); err == nil {
			if fi, err := e.Info(); err == nil && fi.Size() == n {
				r.chunks = append(r.chunks, rzChunk{off: off, n: n, file: filepath.Join(r.dir, e.Name())})
			}
		}
	}
	r.sortChunks()
	size := r.meta.Size
	if size < 22 {
		return errors.New("zip として小さすぎる")
	}
	// 末尾 (終わりの印と、あれば zip64 の印) を読み、目次の位置を知る
	tailLen := min(size, int64(64<<10+22+20+56))
	tail := make([]byte, tailLen)
	if _, err := r.readAtBounded(tail, size-tailLen, size); err != nil {
		return err
	}
	i := bytes.LastIndex(tail, []byte{0x50, 0x4b, 0x05, 0x06})
	if i < 0 || len(tail)-i < 22 {
		return errors.New("zip の終わりの印が無い")
	}
	cdSize := int64(binary.LittleEndian.Uint32(tail[i+12:]))
	cdOff := int64(binary.LittleEndian.Uint32(tail[i+16:]))
	if (cdOff == 0xFFFFFFFF || cdSize == 0xFFFFFFFF) && i >= 20 && bytes.Equal(tail[i-20:i-16], []byte{0x50, 0x4b, 0x06, 0x07}) {
		z64 := int64(binary.LittleEndian.Uint64(tail[i-20+8:]))
		rec := make([]byte, 56)
		if _, err := r.readAtBounded(rec, z64, size); err == nil && bytes.Equal(rec[:4], []byte{0x50, 0x4b, 0x06, 0x06}) {
			cdSize = int64(binary.LittleEndian.Uint64(rec[40:]))
			cdOff = int64(binary.LittleEndian.Uint64(rec[48:]))
		}
	}
	if cdOff < 0 || cdOff+cdSize > size {
		return errors.New("zip の目次の位置がおかしい")
	}
	cd := make([]byte, cdSize)
	if _, err := r.readAtBounded(cd, cdOff, size); err != nil {
		return err
	}
	offs := parseZipCDOffsets(cd)
	offs = append(offs, cdOff, size)
	sort.Slice(offs, func(a, b int) bool { return offs[a] < offs[b] })
	r.mu.Lock()
	r.bounds = offs
	r.mu.Unlock()
	return nil
}

// parseZipCDOffsets は目次から各項目の頭 (local header) の位置を取り出す (zip64 の拡張にも対応)
func parseZipCDOffsets(cd []byte) []int64 {
	var out []int64
	for p := 0; p+46 <= len(cd); {
		if binary.LittleEndian.Uint32(cd[p:]) != 0x02014b50 {
			break
		}
		comp := uint64(binary.LittleEndian.Uint32(cd[p+20:]))
		uncomp := uint64(binary.LittleEndian.Uint32(cd[p+24:]))
		nameLen := int(binary.LittleEndian.Uint16(cd[p+28:]))
		extraLen := int(binary.LittleEndian.Uint16(cd[p+30:]))
		commentLen := int(binary.LittleEndian.Uint16(cd[p+32:]))
		lho := uint64(binary.LittleEndian.Uint32(cd[p+42:]))
		extra := cd[min(len(cd), p+46+nameLen):min(len(cd), p+46+nameLen+extraLen)]
		if lho == 0xFFFFFFFF {
			for e := 0; e+4 <= len(extra); {
				id := binary.LittleEndian.Uint16(extra[e:])
				sz := int(binary.LittleEndian.Uint16(extra[e+2:]))
				if id == 0x0001 {
					f := extra[e+4 : min(len(extra), e+4+sz)]
					k := 0
					if uncomp == 0xFFFFFFFF {
						k += 8
					}
					if comp == 0xFFFFFFFF {
						k += 8
					}
					if k+8 <= len(f) {
						lho = binary.LittleEndian.Uint64(f[k:])
					}
				}
				e += 4 + sz
			}
		}
		out = append(out, int64(lho))
		p += 46 + nameLen + extraLen + commentLen
	}
	return out
}

func (r *remoteZipReader) sortChunks() {
	sort.Slice(r.chunks, func(i, j int) bool { return r.chunks[i].off < r.chunks[j].off })
}

// ReadAt は io.ReaderAt
func (r *remoteZipReader) ReadAt(p []byte, off int64) (int, error) {
	return r.readAtBounded(p, off, r.meta.Size)
}

func (r *remoteZipReader) readAtBounded(p []byte, off, size int64) (int, error) {
	if off < 0 {
		return 0, errors.New("負の位置")
	}
	n := 0
	for n < len(p) {
		cur := off + int64(n)
		if cur >= size {
			return n, io.EOF
		}
		c, err := r.chunkFor(cur)
		if err != nil {
			return n, err
		}
		f, err := os.Open(c.file)
		if err != nil {
			return n, err
		}
		want := min(int64(len(p)-n), c.off+c.n-cur)
		m, err := f.ReadAt(p[n:n+int(want)], cur-c.off)
		f.Close()
		n += m
		if err != nil && err != io.EOF {
			return n, err
		}
		if m == 0 {
			return n, io.ErrUnexpectedEOF
		}
	}
	return n, nil
}

// chunkFor は位置 cur を含む範囲を返す。無ければ、cur から次の区切り (次の項目の頭) までを持ってくる
func (r *remoteZipReader) chunkFor(cur int64) (rzChunk, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, c := range r.chunks {
		if cur >= c.off && cur < c.off+c.n {
			return c, nil
		}
	}
	end := r.meta.Size
	if i := sort.Search(len(r.bounds), func(i int) bool { return r.bounds[i] > cur }); i < len(r.bounds) {
		end = r.bounds[i]
	}
	// 次に持っている範囲の手前まで
	for _, c := range r.chunks {
		if c.off > cur && c.off < end {
			end = c.off
		}
	}
	if end-cur > remoteZipMaxFetch {
		end = cur + remoteZipMaxFetch
	}
	if len(r.bounds) == 0 && end-cur < 64<<10 {
		end = min(r.meta.Size, cur+64<<10) // 目次を読む前は少し多めに
	}
	n := end - cur
	file := filepath.Join(r.dir, fmt.Sprintf("%d-%d.bin", cur, n))
	tmp := file + ".part"
	fw, err := os.Create(tmp)
	if err != nil {
		return rzChunk{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	cmd := fmt.Sprintf("tail -c +%d -- %s | head -c %d", cur+1, shQuote(r.meta.Path), n)
	stderr, err := r.cfg.sshExec(ctx, r.meta.Machine, cmd, nil, fw)
	fw.Close()
	if err != nil {
		_ = os.Remove(tmp)
		return rzChunk{}, fmt.Errorf("%s を読めない: %s", xferLoc(r.meta.Machine, r.meta.Path), errText(err, stderr))
	}
	if fi, err := os.Stat(tmp); err != nil || fi.Size() != n {
		_ = os.Remove(tmp)
		return rzChunk{}, fmt.Errorf("%s の読み取りが途中で切れた (アーカイブが変わった?)", xferLoc(r.meta.Machine, r.meta.Path))
	}
	if err := os.Rename(tmp, file); err != nil {
		return rzChunk{}, err
	}
	r.fetchN++
	c := rzChunk{off: cur, n: n, file: file}
	r.chunks = append(r.chunks, c)
	r.sortChunks()
	return c, nil
}

// --- 画面の側 ---

// remoteArcMsg は、リモートのアーカイブを開く用意ができた (または確認が要る・失敗した) という知らせ
type remoteArcMsg struct {
	paneID    int
	it        item
	mirror    string
	needBytes int64
	err       error
}

// openRemoteArchive はリモートのアーカイブを裏で用意し、できたらフォルダとして開く
func (m *model) openRemoteArchive(p *PaneState, it item, allowWhole bool) tea.Cmd {
	if m.cfg.DryRun {
		m.setStatus("[dry-run] リモートのアーカイブは手元に写さないので開かない: "+xferLoc(it.machine, it.path), false)
		return nil
	}
	if ok, reason := canReadArchiveFormat(m.appCfg, it.name); !ok {
		m.setStatus(reason, true)
		return nil
	}
	cfg := m.cfg
	paneID := p.ID
	if isZipFile(it.name) {
		m.setStatus("リモートの zip の目次を読んでいる: "+xferLoc(it.machine, it.path), false)
	} else {
		m.setStatus("リモートのアーカイブを持ってきている: "+xferLoc(it.machine, it.path), false)
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		mirror, need, err := prepareRemoteArchive(ctx, cfg, it.machine, it.path, allowWhole, nil)
		return remoteArcMsg{paneID: paneID, it: it, mirror: mirror, needBytes: need, err: err}
	}
}

func (m *model) handleRemoteArcMsg(msg remoteArcMsg) tea.Cmd {
	var p *PaneState
	for ti := range m.tabs {
		for pi := range m.tabs[ti].Panes {
			if m.tabs[ti].Panes[pi].ID == msg.paneID {
				p = &m.tabs[ti].Panes[pi]
			}
		}
	}
	if p == nil {
		return nil
	}
	switch {
	case msg.err != nil:
		m.setStatus(msg.err.Error(), true)
		return nil
	case msg.needBytes > 0:
		m.ov = overlayState{
			kind:       ovConfirm,
			title:      "リモートのアーカイブを持ってくる",
			cnfPurpose: cnfRemoteArcFetch,
			cnfPrompt:  fmt.Sprintf("%s (%s) は途中から読めない形式なので、丸ごと手元に持ってきてから開きます。持ってきますか？", xferLoc(msg.it.machine, msg.it.path), humanSize(msg.needBytes)),
			openItem:   msg.it,
		}
		return nil
	}
	m.setStatus("リモートのアーカイブを開いた: "+xferLoc(msg.it.machine, msg.it.path), false)
	return m.openPaneLocation(p, ProvZip, "local", msg.mirror, "first")
}

// remoteArcParent は、リモートのアーカイブの一番上から「上へ」行くときの行き先 (元のリモートのフォルダ)
func remoteArcParent(dir string) (machine, rdir, pick string, ok bool) {
	meta, _, inner, found := remoteArcOf(dir)
	if !found || strings.Trim(inner, "/") != "" {
		return "", "", "", false
	}
	it := item{kind: itFile, machine: meta.Machine, path: meta.Path}
	return meta.Machine, baseDirSlash(meta.Path), it.key(), true
}
