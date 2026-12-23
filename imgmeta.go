package main

// 画像のメタ情報 (EXIF・形式ごとの情報・画像生成 AI の情報) を読む。
//
// 画像の画素は読まず (復号しない)、ファイルの区切り (セグメント・チャンク) をたどって、情報のある所だけを読む
// (画素のデータは読み飛ばす)。読むのは表示とは別の裏の仕事 (imgmeta_view.go) で、画像の表示を待たせない。
// 形式は拡張子ではなく中身の先頭で見分ける。壊れたファイル・大きすぎる値でも落ちないよう、
// 1 つの区切り・展開後の大きさ・項目の数・たどる深さに上限を置き、最後に recover する。

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"unicode/utf8"
)

const (
	metaMaxChunk    = 8 << 20   // 1 つの区切りで読む上限
	metaMaxTotal    = 24 << 20  // 情報として読む合計の上限
	metaMaxValue    = 1 << 20   // 1 つの値の上限 (全文の画面でもここまで)
	metaMaxChunks   = 20000     // たどる区切りの数の上限
	metaMaxFields   = 400       // 1 つの区分の項目の上限
	metaMaxGIFBytes = 256 << 20 // GIF のコマを数えるために読み進める上限
	metaMaxSection  = 4 << 20   // 1 つの区分の値の合計の上限 (保持する大きさ)
)

// metaField は 1 つの項目。Raw は長い生のデータ (JSON・XML)。プレビュー欄では中身を畳む
type metaField struct {
	Label string
	Value string
	Raw   bool
}

type metaSection struct {
	Title  string
	Fields []metaField
	size   int // 値の合計のバイト数
}

// imageMeta は 1 枚の画像のメタ情報
type imageMeta struct {
	Format   string
	Sections []metaSection
	AI       bool     // 生成 AI の情報がある
	Warnings []string // 読めなかった所

	exifBytes int // EXIF の項目が指す値を読んだ合計
}

func (m *imageMeta) section(title string) *metaSection {
	for i := range m.Sections {
		if m.Sections[i].Title == title {
			return &m.Sections[i]
		}
	}
	m.Sections = append(m.Sections, metaSection{Title: title})
	return &m.Sections[len(m.Sections)-1]
}

func (m *imageMeta) add(title, label, value string) {
	m.addField(title, metaField{Label: label, Value: value})
}

func (m *imageMeta) addRaw(title, label, value string) {
	m.addField(title, metaField{Label: label, Value: value, Raw: true})
}

func (m *imageMeta) addField(title string, f metaField) {
	// 上限に達した区分には、値を整える前に足すのをやめる
	for _, s := range m.Sections {
		if s.Title == title && (len(s.Fields) >= metaMaxFields || s.size >= metaMaxSection) {
			return
		}
	}
	f.Value = cleanMetaValue(f.Value)
	if len(f.Label) > 200 {
		f.Label = strings.ToValidUTF8(f.Label[:200], "") + "…"
	}
	f.Label = strings.ReplaceAll(cleanMetaValue(f.Label), "\n", " ")
	if f.Value == "" {
		return
	}
	s := m.section(title)
	s.size += len(f.Value)
	s.Fields = append(s.Fields, f)
}

func (m *imageMeta) warn(s string) {
	if len(m.Warnings) < 20 {
		m.Warnings = append(m.Warnings, s)
	}
}

// cleanMetaValue は端末を乱す文字を取り、長すぎる値を切る
func cleanMetaValue(s string) string {
	cut := false
	if len(s) > metaMaxValue {
		s, cut = s[:metaMaxValue], true
	}
	s = strings.ToValidUTF8(s, "�")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = strings.Map(func(r rune) rune {
		switch {
		case r == '\n':
			return r
		case r == '\t':
			return ' '
		case r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0):
			return -1
		case r >= 0x202a && r <= 0x202e || r >= 0x2066 && r <= 0x2069 || r == 0x200e || r == 0x200f:
			return -1 // 文字の向きを変える制御文字
		}
		return r
	}, s)
	s = strings.Trim(s, " \n")
	if cut {
		s += "\n… (長いので切った)"
	}
	return s
}

// 区分の名前 (表示の順は metaSectionOrder)
const (
	secAI    = "画像生成 AI"
	secBasic = "基本"
	secExif  = "EXIF"
	secGPS   = "GPS (撮影した場所)"
	secText  = "テキスト・コメント"
	secXMP   = "XMP"
	secC2PA  = "C2PA (出所の証明)"
)

var metaSectionOrder = map[string]int{secAI: 0, secBasic: 1, secExif: 2, secGPS: 3, secC2PA: 4, secText: 5, secXMP: 6}

// metaRaw は形式ごとの読み取りで集めた、解釈の前の情報
type metaRaw struct {
	texts []metaKV // PNG のテキスト・JPEG/GIF のコメント
	exif  [][]byte // TIFF の形の EXIF
	xmp   [][]byte
	c2pa  [][]byte
	total int
}

type metaKV struct{ key, val string }

func (r *metaRaw) room(n int) bool {
	if r.total+n > metaMaxTotal {
		return false
	}
	r.total += n
	return true
}

// readImageMeta はファイルのメタ情報を読む (読めない所があっても、読めた分を返す)
func readImageMeta(path string) (meta *imageMeta) {
	meta = &imageMeta{}
	defer func() {
		if r := recover(); r != nil {
			meta.warn(fmt.Sprintf("メタ情報を読み取れない所がある (%v)", r))
		}
		sort.SliceStable(meta.Sections, func(i, j int) bool {
			return metaSectionOrder[meta.Sections[i].Title] < metaSectionOrder[meta.Sections[j].Title]
		})
	}()
	f, err := os.Open(path)
	if err != nil {
		meta.warn("開けない: " + err.Error())
		return meta
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		meta.warn("通常のファイルではない")
		return meta
	}
	head := make([]byte, 12)
	n, _ := io.ReadFull(f, head)
	head = head[:n]
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		meta.warn(err.Error())
		return meta
	}
	raw := &metaRaw{}
	switch {
	case bytes.HasPrefix(head, []byte("\x89PNG\r\n\x1a\n")):
		meta.Format = "PNG"
		err = readPNGMeta(f, meta, raw)
	case bytes.HasPrefix(head, []byte{0xFF, 0xD8}):
		meta.Format = "JPEG"
		err = readJPEGMeta(f, meta, raw)
	case len(head) >= 12 && string(head[:4]) == "RIFF" && string(head[8:12]) == "WEBP":
		meta.Format = "WebP"
		err = readWebPMeta(f, st.Size(), meta, raw)
	case bytes.HasPrefix(head, []byte("GIF8")):
		meta.Format = "GIF"
		err = readGIFMeta(f, meta, raw)
	case bytes.HasPrefix(head, []byte("BM")):
		meta.Format = "BMP"
		err = readBMPMeta(f, meta)
	default:
		meta.warn("知らない形式")
		return meta
	}
	if err != nil && !errors.Is(err, io.EOF) {
		meta.warn("途中までしか読めない: " + err.Error())
	} else if errors.Is(err, io.ErrUnexpectedEOF) {
		meta.warn("ファイルが途中で終わっている")
	}
	interpretMeta(meta, raw)
	return meta
}

// interpretMeta は集めた情報を区分に分けて足す
func interpretMeta(m *imageMeta, r *metaRaw) {
	exifText := map[string]string{} // AI の情報を探すための EXIF の文字の値
	for _, b := range r.exif {
		parseEXIF(m, b, exifText)
	}
	xmpText := map[string]string{}
	for _, b := range r.xmp {
		parseXMP(m, b, xmpText)
	}
	for _, b := range r.c2pa {
		parseC2PA(m, b)
	}
	used := detectAI(m, r.texts, exifText, xmpText)
	for _, kv := range r.texts {
		if used[kv.key] {
			continue
		}
		m.addField(secText, metaField{Label: kv.key, Value: kv.val, Raw: looksStructured(kv.val)})
	}
}

// looksStructured は JSON・XML のような長いデータか (プレビュー欄では畳む)
func looksStructured(s string) bool {
	t := strings.TrimSpace(s)
	return len(t) > 600 && (strings.HasPrefix(t, "{") || strings.HasPrefix(t, "[") || strings.HasPrefix(t, "<"))
}

// readN は n バイトを読む (上限を超える大きさは読まずにエラー)
func readN(r io.Reader, n int) ([]byte, error) {
	if n < 0 || n > metaMaxChunk {
		return nil, fmt.Errorf("区切りが大きすぎる (%d バイト)", n)
	}
	b := make([]byte, n)
	_, err := io.ReadFull(r, b)
	if err == io.EOF {
		err = io.ErrUnexpectedEOF
	}
	return b, err
}

// inflate は圧縮した値を展開する。展開した大きさは、情報として読む合計の上限に数える (使い切ったら展開しない)
func (r *metaRaw) inflate(b []byte) ([]byte, error) {
	limit := min(metaMaxChunk, metaMaxTotal-r.total)
	if limit <= 0 {
		return nil, errors.New("情報が多すぎる")
	}
	zr, err := zlib.NewReader(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	out, err := io.ReadAll(io.LimitReader(zr, int64(limit)))
	r.total += len(out)
	return out, err
}

// latin1OrUTF8 は PNG の tEXt の文字 (本来は Latin-1。UTF-8 で書くツールが多いので、UTF-8 として正しければそのまま)
func latin1OrUTF8(b []byte) string {
	if utf8.Valid(b) {
		return string(b)
	}
	var s strings.Builder
	for _, c := range b {
		s.WriteRune(rune(c))
	}
	return s.String()
}

// ---- PNG ----

func readPNGMeta(f io.ReadSeeker, m *imageMeta, r *metaRaw) error {
	if _, err := f.Seek(8, io.SeekStart); err != nil {
		return err
	}
	frames := 0
	for i := 0; i < metaMaxChunks; i++ {
		var hdr [8]byte
		if _, err := io.ReadFull(f, hdr[:]); err != nil {
			return err
		}
		n := int64(binary.BigEndian.Uint32(hdr[:4]))
		typ := string(hdr[4:])
		var data []byte
		switch typ {
		case "IHDR", "pHYs", "acTL", "tIME", "gAMA", "sRGB", "cICP", "iCCP", "tEXt", "zTXt", "iTXt", "eXIf", "caBX":
			if n <= metaMaxChunk && r.room(int(n)) {
				b, err := readN(f, int(n))
				if err != nil {
					return err
				}
				data = b
			} else {
				m.warn(fmt.Sprintf("%s が大きいので読まない (%s)", typ, humanSize(n)))
				if _, err := f.Seek(n, io.SeekCurrent); err != nil {
					return err
				}
			}
		default:
			if typ == "fcTL" {
				frames++
			}
			if _, err := f.Seek(n, io.SeekCurrent); err != nil {
				return err
			}
		}
		if _, err := f.Seek(4, io.SeekCurrent); err != nil { // CRC
			return err
		}
		if typ == "IEND" {
			break
		}
		if data == nil {
			continue
		}
		switch typ {
		case "IHDR":
			if len(data) >= 13 {
				w, h := binary.BigEndian.Uint32(data), binary.BigEndian.Uint32(data[4:])
				depth, ct := data[8], data[9]
				names := map[byte]string{0: "グレースケール", 2: "RGB", 3: "パレット", 4: "グレースケール + アルファ", 6: "RGB + アルファ"}
				m.add(secBasic, "形式", "PNG")
				m.add(secBasic, "寸法", fmt.Sprintf("%d × %d", w, h))
				m.add(secBasic, "色の形式", fmt.Sprintf("%s、%d bit/チャンネル", orUnknown(names[ct]), depth))
				if data[12] == 1 {
					m.add(secBasic, "インターレース", "Adam7")
				}
			}
		case "pHYs":
			if len(data) >= 9 && data[8] == 1 {
				x, y := float64(binary.BigEndian.Uint32(data))*0.0254, float64(binary.BigEndian.Uint32(data[4:]))*0.0254
				m.add(secBasic, "解像度", fmt.Sprintf("%.0f × %.0f dpi", x, y))
			}
		case "acTL":
			if len(data) >= 8 {
				m.add(secBasic, "アニメーション (APNG)", fmt.Sprintf("%d コマ、繰り返し %s", binary.BigEndian.Uint32(data), loopText(int(binary.BigEndian.Uint32(data[4:])))))
			}
		case "tIME":
			if len(data) >= 7 {
				m.add(secBasic, "更新日時 (tIME)", fmt.Sprintf("%04d-%02d-%02d %02d:%02d:%02d UTC", binary.BigEndian.Uint16(data), data[2], data[3], data[4], data[5], data[6]))
			}
		case "gAMA":
			if len(data) >= 4 {
				m.add(secBasic, "ガンマ", fmt.Sprintf("%.5f", float64(binary.BigEndian.Uint32(data))/100000))
			}
		case "sRGB":
			m.add(secBasic, "色空間", "sRGB")
		case "cICP":
			if len(data) >= 4 {
				m.add(secBasic, "色の符号 (cICP)", fmt.Sprintf("原色 %d・伝達 %d・行列 %d", data[0], data[1], data[2]))
			}
		case "iCCP":
			if name, _, ok := bytes.Cut(data, []byte{0}); ok {
				m.add(secBasic, "ICC プロファイル", latin1OrUTF8(name))
			}
		case "tEXt":
			if k, v, ok := bytes.Cut(data, []byte{0}); ok {
				r.texts = append(r.texts, metaKV{latin1OrUTF8(k), latin1OrUTF8(v)})
			}
		case "zTXt":
			if k, v, ok := bytes.Cut(data, []byte{0}); ok && len(v) >= 1 {
				if out, err := r.inflate(v[1:]); err == nil {
					r.texts = append(r.texts, metaKV{latin1OrUTF8(k), latin1OrUTF8(out)})
				} else {
					m.warn("zTXt を展開できない: " + latin1OrUTF8(k))
				}
			}
		case "iTXt":
			k, rest, ok := bytes.Cut(data, []byte{0})
			if !ok || len(rest) < 2 {
				continue
			}
			compressed := rest[0] == 1
			_, rest, ok = bytes.Cut(rest[2:], []byte{0}) // 言語
			if !ok {
				continue
			}
			_, text, ok := bytes.Cut(rest, []byte{0}) // 翻訳した見出し
			if !ok {
				continue
			}
			if compressed {
				out, err := r.inflate(text)
				if err != nil {
					m.warn("iTXt を展開できない: " + latin1OrUTF8(k))
					continue
				}
				text = out
			}
			if string(k) == "XML:com.adobe.xmp" {
				r.xmp = append(r.xmp, text)
			} else {
				r.texts = append(r.texts, metaKV{latin1OrUTF8(k), string(text)})
			}
		case "eXIf":
			r.exif = append(r.exif, data)
		case "caBX":
			r.c2pa = append(r.c2pa, data)
		}
	}
	return nil
}

func loopText(n int) string {
	if n == 0 {
		return "無限"
	}
	return fmt.Sprintf("%d 回", n)
}

func orUnknown(s string) string {
	if s == "" {
		return "不明"
	}
	return s
}

// ---- JPEG ----

func readJPEGMeta(f io.ReadSeeker, m *imageMeta, r *metaRaw) error {
	br := bufio.NewReader(f)
	var soi [2]byte
	if _, err := io.ReadFull(br, soi[:]); err != nil {
		return err
	}
	var c2pa, xmpExt []byte
	icc := false
	defer func() {
		if len(c2pa) > 0 {
			r.c2pa = append(r.c2pa, c2pa)
		}
		if len(xmpExt) > 0 {
			r.xmp = append(r.xmp, xmpExt)
		}
	}()
	for i := 0; i < metaMaxChunks; i++ {
		c, err := br.ReadByte()
		if err != nil {
			return err
		}
		if c != 0xFF {
			continue
		}
		marker, err := br.ReadByte()
		for err == nil && marker == 0xFF {
			marker, err = br.ReadByte()
		}
		if err != nil {
			return err
		}
		if marker == 0xD9 || marker == 0xDA { // 終わり・画素の始まり
			return nil
		}
		if marker == 0x00 || marker == 0x01 || (marker >= 0xD0 && marker <= 0xD8) {
			continue
		}
		var l [2]byte
		if _, err := io.ReadFull(br, l[:]); err != nil {
			return io.ErrUnexpectedEOF
		}
		n := int(binary.BigEndian.Uint16(l[:])) - 2
		if n < 0 {
			return errors.New("区切りの長さがおかしい")
		}
		data, err := readN(br, n)
		if err != nil {
			return err
		}
		if !r.room(n) {
			m.warn("情報が多いので途中まで")
			return nil
		}
		switch {
		case marker >= 0xC0 && marker <= 0xCF && marker != 0xC4 && marker != 0xC8 && marker != 0xCC:
			jpegFrameInfo(m, marker, data)
		case marker == 0xE0 && bytes.HasPrefix(data, []byte("JFIF\x00")) && len(data) >= 12:
			unit, x, y := data[7], binary.BigEndian.Uint16(data[8:]), binary.BigEndian.Uint16(data[10:])
			if unit == 1 {
				m.add(secBasic, "解像度", fmt.Sprintf("%d × %d dpi (JFIF)", x, y))
			} else if unit == 2 {
				m.add(secBasic, "解像度", fmt.Sprintf("%.0f × %.0f dpi (JFIF)", float64(x)*2.54, float64(y)*2.54))
			}
		case marker == 0xE1 && bytes.HasPrefix(data, []byte("Exif\x00\x00")):
			r.exif = append(r.exif, data[6:])
		case marker == 0xE1 && bytes.HasPrefix(data, []byte("http://ns.adobe.com/xap/1.0/\x00")):
			r.xmp = append(r.xmp, data[29:])
		case marker == 0xE1 && bytes.HasPrefix(data, []byte("http://ns.adobe.com/xmp/extension/\x00")) && len(data) > 75:
			if len(xmpExt)+len(data) <= metaMaxChunk {
				xmpExt = append(xmpExt, data[75:]...) // 拡張 XMP (順に並んでいる前提でつなぐ)
			}
		case marker == 0xE2 && bytes.HasPrefix(data, []byte("ICC_PROFILE\x00")) && !icc:
			icc = true
			desc := ""
			if len(data) > 14 {
				desc = iccDescription(data[14:])
			}
			m.add(secBasic, "ICC プロファイル", orDefault(desc, "あり"))
		case marker == 0xEB && len(data) > 8 && string(data[:2]) == "JP":
			// APP11 (JUMBF)。C2PA は複数の区切りに分かれる
			if len(c2pa)+len(data) <= metaMaxChunk {
				c2pa = append(c2pa, data[8:]...)
			}
		case marker == 0xEE && bytes.HasPrefix(data, []byte("Adobe")) && len(data) >= 12:
			m.add(secBasic, "Adobe の色変換", map[byte]string{0: "なし (RGB / CMYK)", 1: "YCbCr", 2: "YCCK"}[data[11]])
		case marker == 0xFE:
			r.texts = append(r.texts, metaKV{"コメント", latin1OrUTF8(bytes.TrimRight(data, "\x00"))})
		}
	}
	return nil
}

func jpegFrameInfo(m *imageMeta, marker byte, d []byte) {
	if len(d) < 6 {
		return
	}
	precision, h, w, comps := d[0], binary.BigEndian.Uint16(d[1:]), binary.BigEndian.Uint16(d[3:]), int(d[5])
	kind := map[byte]string{0xC0: "ベースライン", 0xC1: "拡張シーケンシャル", 0xC2: "プログレッシブ", 0xC3: "ロスレス"}[marker]
	color := map[int]string{1: "グレースケール", 3: "YCbCr (カラー)", 4: "CMYK"}[comps]
	sub := ""
	if comps == 3 && len(d) >= 6+3*3 {
		h0, v0 := d[7]>>4, d[7]&15
		h1, v1 := d[10]>>4, d[10]&15
		if h1 == 1 && v1 == 1 {
			sub = map[[2]byte]string{{2, 2}: "4:2:0", {2, 1}: "4:2:2", {1, 1}: "4:4:4", {1, 2}: "4:4:0", {4, 1}: "4:1:1"}[[2]byte{h0, v0}]
		}
	}
	m.add(secBasic, "形式", "JPEG ("+orUnknown(kind)+")")
	m.add(secBasic, "寸法", fmt.Sprintf("%d × %d", w, h))
	s := fmt.Sprintf("%s、%d bit/チャンネル", orUnknown(color), precision)
	if sub != "" {
		s += "、色差の間引き " + sub
	}
	m.add(secBasic, "色の形式", s)
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

// iccDescription は ICC プロファイルの説明 (desc タグ)。読めなければ空
func iccDescription(p []byte) string {
	if len(p) < 132 {
		return ""
	}
	n := int(binary.BigEndian.Uint32(p[128:]))
	for i := 0; i < n && i < 200; i++ {
		o := 132 + i*12
		if o+12 > len(p) {
			break
		}
		if string(p[o:o+4]) != "desc" {
			continue
		}
		off, size := int(binary.BigEndian.Uint32(p[o+4:])), int(binary.BigEndian.Uint32(p[o+8:]))
		if off < 0 || size < 12 || off+size > len(p) || off+size < off {
			return ""
		}
		d := p[off : off+size]
		switch string(d[:4]) {
		case "desc":
			l := int(binary.BigEndian.Uint32(d[8:]))
			if l > 0 && 12+l <= len(d) {
				return strings.TrimRight(string(d[12:12+l]), "\x00")
			}
		case "mluc":
			if len(d) >= 28 {
				l, s := int(binary.BigEndian.Uint32(d[20:])), int(binary.BigEndian.Uint32(d[24:]))
				if s >= 0 && l > 0 && s+l <= len(d) && s+l >= s {
					return decodeUTF16(d[s:s+l], true)
				}
			}
		}
	}
	return ""
}

// ---- WebP ----

func readWebPMeta(f io.ReadSeeker, size int64, m *imageMeta, r *metaRaw) error {
	if _, err := f.Seek(12, io.SeekStart); err != nil {
		return err
	}
	frames, loop := 0, -1
	kind := ""
	var flags byte
	w, h := 0, 0
	defer func() {
		if kind == "" && flags == 0 {
			return
		}
		m.add(secBasic, "形式", "WebP ("+orUnknown(kind)+")")
		if w > 0 {
			m.add(secBasic, "寸法", fmt.Sprintf("%d × %d", w, h))
		}
		var fs []string
		if flags&0x10 != 0 {
			fs = append(fs, "透過あり")
		}
		if flags&0x20 != 0 {
			fs = append(fs, "ICC プロファイル")
		}
		if flags&0x02 != 0 {
			fs = append(fs, "アニメーション")
		}
		if len(fs) > 0 {
			m.add(secBasic, "色の形式", strings.Join(fs, "、"))
		}
		if frames > 0 {
			s := fmt.Sprintf("%d コマ", frames)
			if loop >= 0 {
				s += "、繰り返し " + loopText(loop)
			}
			m.add(secBasic, "アニメーション", s)
		}
	}()
	pos := int64(12)
	for i := 0; i < metaMaxChunks && pos+8 <= size; i++ {
		var hdr [8]byte
		if _, err := io.ReadFull(f, hdr[:]); err != nil {
			return err
		}
		typ := string(hdr[:4])
		n := int64(binary.LittleEndian.Uint32(hdr[4:]))
		padded := n + n&1
		read := int64(0)
		switch typ {
		case "VP8X":
			if b, err := readN(f, int(min(n, 10))); err == nil && len(b) >= 10 {
				read = int64(len(b))
				flags = b[0]
				w = 1 + (int(b[4]) | int(b[5])<<8 | int(b[6])<<16)
				h = 1 + (int(b[7]) | int(b[8])<<8 | int(b[9])<<16)
			} else if err != nil {
				return err
			}
		case "VP8 ":
			b, err := readN(f, int(min(n, 10)))
			if err != nil {
				return err
			}
			read = int64(len(b))
			if kind == "" {
				kind = "非可逆"
			}
			if len(b) >= 10 && w == 0 {
				w, h = int(binary.LittleEndian.Uint16(b[6:])&0x3fff), int(binary.LittleEndian.Uint16(b[8:])&0x3fff)
			}
		case "VP8L":
			b, err := readN(f, int(min(n, 5)))
			if err != nil {
				return err
			}
			read = int64(len(b))
			kind = "可逆"
			if len(b) >= 5 && w == 0 {
				v := binary.LittleEndian.Uint32(b[1:])
				w, h = int(v&0x3fff)+1, int(v>>14&0x3fff)+1
				if v>>28&1 == 1 {
					flags |= 0x10
				}
			}
		case "ANIM":
			b, err := readN(f, int(min(n, 6)))
			if err != nil {
				return err
			}
			read = int64(len(b))
			if len(b) >= 6 {
				loop = int(binary.LittleEndian.Uint16(b[4:]))
			}
		case "ANMF":
			frames++
		case "EXIF", "XMP ", "C2PA", "ICCP":
			if n <= metaMaxChunk && r.room(int(n)) {
				b, err := readN(f, int(n))
				if err != nil {
					return err
				}
				read = n
				switch typ {
				case "EXIF":
					r.exif = append(r.exif, bytes.TrimPrefix(b, []byte("Exif\x00\x00")))
				case "XMP ":
					r.xmp = append(r.xmp, b)
				case "C2PA":
					r.c2pa = append(r.c2pa, b)
				case "ICCP":
					m.add(secBasic, "ICC プロファイル", orDefault(iccDescription(b), "あり"))
				}
			} else {
				m.warn(fmt.Sprintf("%s が大きいので読まない (%s)", strings.TrimSpace(typ), humanSize(n)))
			}
		}
		if _, err := f.Seek(padded-read, io.SeekCurrent); err != nil {
			return err
		}
		pos += 8 + padded
	}
	return nil
}

// ---- GIF ----

func readGIFMeta(f io.Reader, m *imageMeta, r *metaRaw) error {
	br := bufio.NewReaderSize(io.LimitReader(f, metaMaxGIFBytes), 64<<10)
	hdr, err := readN(br, 13)
	if err != nil {
		return err
	}
	w, h := binary.LittleEndian.Uint16(hdr[6:]), binary.LittleEndian.Uint16(hdr[8:])
	m.add(secBasic, "形式", "GIF ("+string(hdr[3:6])+")")
	m.add(secBasic, "寸法", fmt.Sprintf("%d × %d", w, h))
	colors := "全体のパレットなし"
	if hdr[10]&0x80 != 0 {
		n := 2 << (hdr[10] & 7)
		colors = fmt.Sprintf("パレット %d 色", n)
		if _, err := br.Discard(3 * n); err != nil {
			return io.ErrUnexpectedEOF
		}
	}
	m.add(secBasic, "色の形式", colors)
	frames, delay, loop := 0, 0, -1
	defer func() {
		if frames > 1 {
			s := fmt.Sprintf("%d コマ、1 周 %.2f 秒", frames, float64(delay)/100)
			if loop >= 0 {
				s += "、繰り返し " + loopText(loop)
			}
			m.add(secBasic, "アニメーション", s)
		}
	}()
	// subBlocks は続く小分けのデータを読む。keep なら中身を返す (上限まで)
	subBlocks := func(keep bool) ([]byte, error) {
		var out []byte
		for {
			n, err := br.ReadByte()
			if err != nil {
				return out, io.ErrUnexpectedEOF
			}
			if n == 0 {
				return out, nil
			}
			if keep && len(out)+int(n) <= metaMaxValue {
				b, err := readN(br, int(n))
				if err != nil {
					return out, err
				}
				out = append(out, b...)
			} else if _, err := br.Discard(int(n)); err != nil {
				return out, io.ErrUnexpectedEOF
			}
		}
	}
	for blocks := 0; blocks < metaMaxChunks*10; blocks++ {
		c, err := br.ReadByte()
		if err != nil {
			return io.ErrUnexpectedEOF
		}
		switch c {
		case 0x3B:
			return nil
		case 0x2C: // 画像
			d, err := readN(br, 9)
			if err != nil {
				return err
			}
			if d[8]&0x80 != 0 {
				if _, err := br.Discard(3 * (2 << (d[8] & 7))); err != nil {
					return io.ErrUnexpectedEOF
				}
			}
			if _, err := br.ReadByte(); err != nil { // LZW の最小の長さ
				return io.ErrUnexpectedEOF
			}
			if _, err := subBlocks(false); err != nil {
				return err
			}
			frames++
		case 0x21: // 拡張
			label, err := br.ReadByte()
			if err != nil {
				return io.ErrUnexpectedEOF
			}
			switch label {
			case 0xFE:
				b, err := subBlocks(true)
				if len(b) > 0 && r.room(len(b)) {
					r.texts = append(r.texts, metaKV{"コメント", latin1OrUTF8(b)})
				}
				if err != nil {
					return err
				}
			case 0xF9:
				b, err := subBlocks(true)
				if len(b) >= 4 {
					delay += int(binary.LittleEndian.Uint16(b[1:]))
				}
				if err != nil {
					return err
				}
			case 0xFF:
				n, err := br.ReadByte()
				if err != nil {
					return io.ErrUnexpectedEOF
				}
				app, err := readN(br, int(n))
				if err != nil {
					return err
				}
				switch string(app) {
				case "NETSCAPE2.0", "ANIMEXTS1.0":
					b, err := subBlocks(true)
					if len(b) >= 3 && b[0] == 1 {
						loop = int(binary.LittleEndian.Uint16(b[1:]))
					}
					if err != nil {
						return err
					}
				case "XMP DataXMP":
					// XMP は小分けにせず、そのまま書いてあり、最後に飾りの並びが続く
					var x []byte
					for len(x) < metaMaxChunk {
						ch, err := br.ReadByte()
						if err != nil {
							return io.ErrUnexpectedEOF
						}
						if ch == 0 && len(x) > 256 && x[len(x)-1] == 0 {
							break
						}
						x = append(x, ch)
					}
					if i := bytes.LastIndex(x, []byte("<?xpacket end")); i >= 0 {
						if j := bytes.Index(x[i:], []byte("?>")); j >= 0 {
							x = x[:i+j+2]
						}
					}
					if r.room(len(x)) {
						r.xmp = append(r.xmp, x)
					}
				default:
					if _, err := subBlocks(false); err != nil {
						return err
					}
				}
			default:
				if _, err := subBlocks(false); err != nil {
					return err
				}
			}
		default:
			return errors.New("GIF の区切りがおかしい")
		}
	}
	return nil
}

// ---- BMP ----

func readBMPMeta(f io.Reader, m *imageMeta) error {
	h, err := readN(f, 14+40)
	if err != nil && len(h) < 26 {
		return err
	}
	size := binary.LittleEndian.Uint32(h[14:])
	m.add(secBasic, "形式", "BMP")
	if size == 12 {
		m.add(secBasic, "寸法", fmt.Sprintf("%d × %d", binary.LittleEndian.Uint16(h[18:]), binary.LittleEndian.Uint16(h[20:])))
		m.add(secBasic, "色の形式", fmt.Sprintf("%d bit/画素", binary.LittleEndian.Uint16(h[24:])))
		return nil
	}
	if err != nil {
		return err
	}
	wd, ht := int32(binary.LittleEndian.Uint32(h[18:])), int32(binary.LittleEndian.Uint32(h[22:]))
	if ht < 0 {
		ht = -ht
	}
	m.add(secBasic, "寸法", fmt.Sprintf("%d × %d", wd, ht))
	comp := binary.LittleEndian.Uint32(h[30:])
	cn := map[uint32]string{0: "無圧縮", 1: "RLE8", 2: "RLE4", 3: "ビットフィールド", 4: "JPEG", 5: "PNG"}[comp]
	m.add(secBasic, "色の形式", fmt.Sprintf("%d bit/画素、%s", binary.LittleEndian.Uint16(h[28:]), orUnknown(cn)))
	x, y := int32(binary.LittleEndian.Uint32(h[38:])), int32(binary.LittleEndian.Uint32(h[42:]))
	if x > 0 && y > 0 {
		m.add(secBasic, "解像度", fmt.Sprintf("%.0f × %.0f dpi", float64(x)*0.0254, float64(y)*0.0254))
	}
	return nil
}
