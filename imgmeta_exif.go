package main

// EXIF (TIFF の形)・XMP (XML)・C2PA (JUMBF) の読み取り (imgmeta.go)

import (
	"bytes"
	"encoding/binary"
	"encoding/xml"
	"fmt"
	"io"
	"math"
	"strings"
	"unicode/utf16"
)

// ---- EXIF ----

type exifTag struct {
	name   string
	format func(v exifValue) string
}

// exifValue は 1 つの項目の値
type exifValue struct {
	typ   uint16
	count int
	data  []byte
	order binary.ByteOrder
}

var exifTypeSize = map[uint16]int{1: 1, 2: 1, 3: 2, 4: 4, 5: 8, 6: 1, 7: 1, 8: 2, 9: 4, 10: 8, 11: 4, 12: 8}

// num は i 番目の数値
func (v exifValue) num(i int) float64 {
	sz := exifTypeSize[v.typ]
	if sz == 0 || i < 0 || (i+1)*sz > len(v.data) {
		return math.NaN()
	}
	b := v.data[i*sz:]
	switch v.typ {
	case 1, 7:
		return float64(b[0])
	case 6:
		return float64(int8(b[0]))
	case 3:
		return float64(v.order.Uint16(b))
	case 8:
		return float64(int16(v.order.Uint16(b)))
	case 4:
		return float64(v.order.Uint32(b))
	case 9:
		return float64(int32(v.order.Uint32(b)))
	case 5:
		d := v.order.Uint32(b[4:])
		if d == 0 {
			return math.NaN()
		}
		return float64(v.order.Uint32(b)) / float64(d)
	case 10:
		d := int32(v.order.Uint32(b[4:]))
		if d == 0 {
			return math.NaN()
		}
		return float64(int32(v.order.Uint32(b))) / float64(d)
	case 11:
		return float64(math.Float32frombits(v.order.Uint32(b)))
	case 12:
		return math.Float64frombits(v.order.Uint64(b))
	}
	return math.NaN()
}

// str は文字の値
func (v exifValue) str() string {
	return latin1OrUTF8(bytes.TrimRight(v.data, "\x00"))
}

// generic は決まった書き方の無い値を文字にする
func (v exifValue) generic() string {
	switch v.typ {
	case 2:
		return v.str()
	case 7:
		if len(v.data) <= 64 && isPrintable(v.data) {
			return string(bytes.TrimRight(v.data, "\x00"))
		}
		return fmt.Sprintf("(バイナリ %d バイト)", len(v.data))
	}
	var s []string
	for i := 0; i < v.count && i < 16; i++ {
		x := v.num(i)
		if math.IsNaN(x) {
			break
		}
		s = append(s, trimFloat(x))
	}
	if v.count > 16 {
		s = append(s, "…")
	}
	return strings.Join(s, ", ")
}

func isPrintable(b []byte) bool {
	for _, c := range bytes.TrimRight(b, "\x00") {
		if c < 0x20 || c > 0x7e {
			return false
		}
	}
	return len(b) > 0
}

func trimFloat(x float64) string {
	s := fmt.Sprintf("%.4f", x)
	s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	if s == "" || s == "-0" {
		return "0"
	}
	return s
}

func enumFmt(m map[int]string) func(exifValue) string {
	return func(v exifValue) string {
		x := v.num(0)
		if math.IsNaN(x) {
			return ""
		}
		if s, ok := m[int(x)]; ok {
			return s
		}
		return trimFloat(x)
	}
}

func unitFmt(prefix, unit string) func(exifValue) string {
	return func(v exifValue) string {
		x := v.num(0)
		if math.IsNaN(x) {
			return ""
		}
		return prefix + trimFloat(math.Round(x*100)/100) + unit
	}
}

func exposureFmt(v exifValue) string {
	x := v.num(0)
	if math.IsNaN(x) || x <= 0 {
		return ""
	}
	if x < 0.5 {
		return fmt.Sprintf("1/%.0f 秒", 1/x)
	}
	return trimFloat(x) + " 秒"
}

var orientationNames = map[int]string{1: "そのまま", 2: "左右反転", 3: "180 度回転", 4: "上下反転", 5: "左右反転して左に 90 度", 6: "右に 90 度回転して表示", 7: "左右反転して右に 90 度", 8: "左に 90 度回転して表示"}

// 0th IFD・Exif IFD の項目 (この順に出すのではなく、ファイルの順)
var exifTags = map[uint16]exifTag{
	0x010e: {"説明", nil}, 0x010f: {"メーカー", nil}, 0x0110: {"機種", nil},
	0x0112: {"向き", enumFmt(orientationNames)}, 0x011a: {"解像度 X", unitFmt("", "")}, 0x011b: {"解像度 Y", unitFmt("", "")},
	0x0128: {"解像度の単位", enumFmt(map[int]string{2: "dpi", 3: "dpcm"})},
	0x0131: {"ソフトウェア", nil}, 0x0132: {"更新日時", nil}, 0x013b: {"撮影者・作者", nil}, 0x8298: {"著作権", nil},
	0x829a: {"露出時間", exposureFmt}, 0x829d: {"絞り (F 値)", unitFmt("f/", "")},
	0x8822: {"露出プログラム", enumFmt(map[int]string{0: "未定義", 1: "マニュアル", 2: "プログラム", 3: "絞り優先", 4: "シャッター優先", 5: "クリエイティブ", 6: "アクション", 7: "ポートレート", 8: "風景"})},
	0x8827: {"ISO 感度", nil}, 0x8830: {"感度の種類", nil}, 0x8832: {"推奨露光指数", nil},
	0x9003: {"撮影日時", nil}, 0x9004: {"デジタル化した日時", nil},
	0x9010: {"時差", nil}, 0x9011: {"撮影日時の時差", nil}, 0x9291: {"撮影日時の端数", nil},
	0x9201: {"シャッター速度 (APEX)", nil}, 0x9202: {"絞り (APEX)", nil}, 0x9203: {"明るさ (APEX)", nil},
	0x9204: {"露出補正", unitFmt("", " EV")}, 0x9205: {"開放 F 値 (APEX)", nil},
	0x9206: {"被写体までの距離", unitFmt("", " m")},
	0x9207: {"測光方式", enumFmt(map[int]string{0: "不明", 1: "平均", 2: "中央重点", 3: "スポット", 4: "マルチスポット", 5: "パターン (分割)", 6: "部分"})},
	0x9208: {"光源", enumFmt(map[int]string{0: "不明", 1: "昼光", 2: "蛍光灯", 3: "タングステン", 4: "フラッシュ", 9: "晴天", 10: "曇天", 11: "日陰"})},
	0x9209: {"フラッシュ", func(v exifValue) string {
		x := v.num(0)
		if math.IsNaN(x) {
			return ""
		}
		if int(x)&1 == 1 {
			return fmt.Sprintf("発光 (%d)", int(x))
		}
		return fmt.Sprintf("発光なし (%d)", int(x))
	}},
	0x920a: {"焦点距離", unitFmt("", " mm")}, 0xa405: {"焦点距離 (35mm 換算)", unitFmt("", " mm")},
	0xa001: {"色空間", enumFmt(map[int]string{1: "sRGB", 65535: "未較正"})},
	0xa002: {"画像の幅", nil}, 0xa003: {"画像の高さ", nil},
	0xa402: {"露出モード", enumFmt(map[int]string{0: "自動", 1: "マニュアル", 2: "自動ブラケット"})},
	0xa403: {"ホワイトバランス", enumFmt(map[int]string{0: "自動", 1: "マニュアル"})},
	0xa404: {"デジタルズーム倍率", unitFmt("", " 倍")},
	0xa406: {"撮影シーン", enumFmt(map[int]string{0: "標準", 1: "風景", 2: "ポートレート", 3: "夜景"})},
	0xa420: {"画像の固有 ID", nil}, 0xa430: {"カメラの所有者", nil}, 0xa431: {"本体のシリアル番号", nil},
	0xa432: {"レンズの仕様", nil}, 0xa433: {"レンズのメーカー", nil}, 0xa434: {"レンズ", nil}, 0xa435: {"レンズのシリアル番号", nil},
	0x4746: {"評価 (Windows)", nil},
}

var gpsTags = map[uint16]string{
	0x0007: "時刻 (UTC)", 0x001d: "日付 (UTC)", 0x0010: "撮影方向の基準", 0x0011: "撮影方向", 0x000c: "速度の単位", 0x000d: "速度", 0x0012: "測地系",
}

// parseEXIF は TIFF の形の EXIF を読み、m に足す。texts には AI の情報を探すための文字の値を入れる
func parseEXIF(m *imageMeta, d []byte, texts map[string]string) {
	if len(d) < 8 {
		return
	}
	var order binary.ByteOrder
	switch string(d[:2]) {
	case "II":
		order = binary.LittleEndian
	case "MM":
		order = binary.BigEndian
	default:
		m.warn("EXIF の頭がおかしい")
		return
	}
	if order.Uint16(d[2:]) != 42 {
		m.warn("EXIF の頭がおかしい")
		return
	}
	visited := map[uint32]bool{}
	total := 0
	var gps map[uint16]exifValue
	var walk func(off uint32, kind string, depth int)
	walk = func(off uint32, kind string, depth int) {
		if depth > 4 || visited[off] || off < 8 || int64(off)+2 > int64(len(d)) {
			return
		}
		visited[off] = true
		n := int(order.Uint16(d[off:]))
		for i := 0; i < n && total < 1000; i++ {
			e := int(off) + 2 + i*12
			if e+12 > len(d) {
				m.warn("EXIF が途中で切れている")
				return
			}
			total++
			tag, typ := order.Uint16(d[e:]), order.Uint16(d[e+2:])
			count := int64(order.Uint32(d[e+4:]))
			sz := int64(exifTypeSize[typ])
			if sz == 0 || count < 0 || count > metaMaxChunk || count*sz > int64(len(d)) {
				continue
			}
			var data []byte
			if count*sz <= 4 {
				data = d[e+8 : e+8+int(count*sz)]
			} else {
				vo := int64(order.Uint32(d[e+8:]))
				if vo < 0 || vo+count*sz > int64(len(d)) {
					continue
				}
				data = d[vo : vo+count*sz]
			}
			// 多くの項目が同じ大きな値を指す形のファイルで、時間がかからないように
			if m.exifBytes += len(data); m.exifBytes > metaMaxTotal {
				m.warn("EXIF の値が多いので途中まで")
				return
			}
			v := exifValue{typ: typ, count: int(count), data: data, order: order}
			switch {
			case kind == "ifd0" && tag == 0x8769, kind == "exif" && tag == 0x8769:
				if x := v.num(0); !math.IsNaN(x) {
					walk(uint32(x), "exif", depth+1)
				}
			case kind == "ifd0" && tag == 0x8825:
				if x := v.num(0); !math.IsNaN(x) {
					gps = map[uint16]exifValue{}
					walk(uint32(x), "gps", depth+1)
				}
			case kind == "gps":
				if gps != nil {
					gps[tag] = v
				}
			case tag == 0x9286: // UserComment
				s := decodeUserComment(v.data, order)
				if strings.TrimSpace(s) != "" {
					texts["UserComment"] = s
				}
			case tag >= 0x9c9b && tag <= 0x9c9f: // Windows の XP 系 (UTF-16LE)
				name := map[uint16]string{0x9c9b: "題名 (Windows)", 0x9c9c: "コメント (Windows)", 0x9c9d: "作者 (Windows)", 0x9c9e: "キーワード (Windows)", 0x9c9f: "件名 (Windows)"}[tag]
				m.add(secExif, name, strings.TrimRight(decodeUTF16(v.data, false), "\x00"))
			case tag == 0x927c: // メーカーノート
				m.add(secExif, "メーカーノート", fmt.Sprintf("あり (%d バイト)", len(v.data)))
			default:
				t, ok := exifTags[tag]
				if !ok {
					continue
				}
				var s string
				if t.format != nil {
					s = t.format(v)
				} else {
					s = v.generic()
				}
				if typ == 2 {
					switch tag {
					case 0x010e:
						texts["ImageDescription"] = s
					case 0x010f:
						texts["Make"] = s
					case 0x0110:
						texts["Model"] = s
					case 0x0131:
						texts["Software"] = s
					}
				}
				m.addField(secExif, metaField{Label: t.name, Value: s, Raw: looksStructured(s)})
			}
		}
	}
	walk(order.Uint32(d[4:]), "ifd0", 0)
	if gps != nil {
		addGPS(m, gps)
	}
}

func addGPS(m *imageMeta, g map[uint16]exifValue) {
	coord := func(tag, ref uint16, neg string) (float64, string, bool) {
		v, ok := g[tag]
		if !ok || v.count < 3 {
			return 0, "", false
		}
		deg, min, sec := v.num(0), v.num(1), v.num(2)
		if math.IsNaN(deg + min + sec) {
			return 0, "", false
		}
		x := deg + min/60 + sec/3600
		r := ""
		if rv, ok := g[ref]; ok {
			r = rv.str()
		}
		if r == neg {
			x = -x
		}
		return x, r, true
	}
	lat, latRef, ok1 := coord(2, 1, "S")
	lon, lonRef, ok2 := coord(4, 3, "W")
	if ok1 && ok2 {
		m.add(secGPS, "緯度", fmt.Sprintf("%.6f (%s)", lat, latRef))
		m.add(secGPS, "経度", fmt.Sprintf("%.6f (%s)", lon, lonRef))
		m.add(secGPS, "座標", fmt.Sprintf("%.6f, %.6f", lat, lon))
	}
	if v, ok := g[6]; ok {
		if x := v.num(0); !math.IsNaN(x) {
			if rv, ok := g[5]; ok && rv.num(0) == 1 {
				x = -x
			}
			m.add(secGPS, "高度", trimFloat(math.Round(x*10)/10)+" m")
		}
	}
	for tag, name := range gpsTags {
		v, ok := g[tag]
		if !ok {
			continue
		}
		s := v.generic()
		if tag == 7 && v.count >= 3 {
			s = fmt.Sprintf("%02.0f:%02.0f:%02.0f", v.num(0), v.num(1), v.num(2))
		}
		m.add(secGPS, name, s)
	}
	sortFields(m, secGPS, []string{"緯度", "経度", "座標", "高度"})
}

// sortFields は first の順の項目を先に、ほかは名前の順に並べる
func sortFields(m *imageMeta, sec string, first []string) {
	rank := func(l string) int {
		for i, f := range first {
			if f == l {
				return i
			}
		}
		return len(first)
	}
	for i := range m.Sections {
		if m.Sections[i].Title != sec {
			continue
		}
		fs := m.Sections[i].Fields
		for a := 1; a < len(fs); a++ {
			for b := a; b > 0; b-- {
				x, y := rank(fs[b].Label), rank(fs[b-1].Label)
				if x < y || (x == y && x == len(first) && fs[b].Label < fs[b-1].Label) {
					fs[b], fs[b-1] = fs[b-1], fs[b]
				}
			}
		}
	}
}

// decodeUserComment は EXIF の UserComment (先頭 8 バイトが文字の種類) を読む
func decodeUserComment(b []byte, order binary.ByteOrder) string {
	if len(b) < 8 {
		return latin1OrUTF8(bytes.TrimRight(b, "\x00"))
	}
	code, body := string(b[:8]), b[8:]
	switch {
	case strings.HasPrefix(code, "UNICODE"):
		// 本来は EXIF のバイト順だが、AUTOMATIC1111 などは常に UTF-16BE で書く。0 の位置で見分ける
		big := order == binary.BigEndian
		var z0, z1 int
		for i := 0; i+1 < len(body) && i < 400; i += 2 {
			if body[i] == 0 {
				z0++
			}
			if body[i+1] == 0 {
				z1++
			}
		}
		if z0 != z1 {
			big = z0 > z1
		}
		return strings.TrimRight(decodeUTF16(body, big), "\x00")
	case strings.HasPrefix(code, "ASCII"), code == "\x00\x00\x00\x00\x00\x00\x00\x00":
		return latin1OrUTF8(bytes.TrimRight(body, "\x00"))
	case strings.HasPrefix(code, "JIS"):
		return fmt.Sprintf("(JIS の文字 %d バイト)", len(body))
	}
	return latin1OrUTF8(bytes.TrimRight(b, "\x00"))
}

func decodeUTF16(b []byte, big bool) string {
	var order binary.ByteOrder = binary.LittleEndian
	if big {
		order = binary.BigEndian
	}
	if len(b) >= 2 {
		switch {
		case b[0] == 0xFE && b[1] == 0xFF:
			order, b = binary.BigEndian, b[2:]
		case b[0] == 0xFF && b[1] == 0xFE:
			order, b = binary.LittleEndian, b[2:]
		}
	}
	u := make([]uint16, len(b)/2)
	for i := range u {
		u[i] = order.Uint16(b[i*2:])
	}
	return string(utf16.Decode(u))
}

// ---- XMP ----

// XMP の項目の名前 (よく使うもの。ほかは XML の名前のまま)
var xmpNames = map[string]string{
	"dc:title": "題名", "dc:description": "説明", "dc:creator": "作者", "dc:subject": "キーワード", "dc:rights": "著作権",
	"xmp:CreatorTool": "作成したツール", "xmp:CreateDate": "作成日時", "xmp:ModifyDate": "更新日時", "xmp:MetadataDate": "情報の更新日時", "xmp:Rating": "評価",
	"photoshop:DateCreated": "撮影日", "photoshop:Credit": "クレジット", "photoshop:Source": "出所",
	"Iptc4xmpExt:DigitalSourceType": "作り方 (IPTC)", "exif:UserComment": "UserComment", "tiff:Software": "ソフトウェア",
	"aux:Lens": "レンズ",
}

// parseXMP は XMP の主な値を取り出し、全文は畳んで足す。texts には AI の情報を探すための値を入れる
func parseXMP(m *imageMeta, d []byte, texts map[string]string) {
	d = bytes.TrimRight(d, "\x00 ")
	if len(d) == 0 {
		return
	}
	dec := xml.NewDecoder(bytes.NewReader(d))
	dec.Strict = false
	dec.CharsetReader = func(_ string, r io.Reader) (io.Reader, error) { return r, nil }
	var stack []string
	vals := map[string][]string{}
	var order []string
	put := func(k, v string) {
		v = strings.TrimSpace(v)
		if v == "" || k == "" || len(order) > 200 {
			return
		}
		if _, ok := vals[k]; !ok {
			order = append(order, k)
		}
		if len(vals[k]) < 50 {
			vals[k] = append(vals[k], v)
		}
	}
	name := func(n xml.Name) string {
		if n.Space != "" {
			return n.Space + ":" + n.Local
		}
		return n.Local
	}
	structural := map[string]bool{"x:xmpmeta": true, "rdf:RDF": true, "rdf:Description": true, "rdf:Alt": true, "rdf:Seq": true, "rdf:Bag": true, "rdf:li": true}
	owner := func() string {
		for i := len(stack) - 1; i >= 0; i-- {
			if !structural[stack[i]] {
				return stack[i]
			}
		}
		return ""
	}
	for i := 0; i < 50000; i++ {
		tok, err := dec.RawToken()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if len(stack) < 64 {
				stack = append(stack, name(t.Name))
			}
			for _, a := range t.Attr {
				k := name(a.Name)
				if a.Name.Space == "xmlns" || a.Name.Space == "" || k == "rdf:about" || strings.HasPrefix(k, "xml:") || k == "x:xmptk" || a.Name.Space == "rdf" {
					continue
				}
				put(k, a.Value)
			}
		case xml.EndElement:
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		case xml.CharData:
			put(owner(), string(t))
		}
	}
	shown := 0
	for _, k := range order {
		v := strings.Join(vals[k], ", ")
		switch k {
		case "exif:UserComment":
			texts["XMP UserComment"] = v
		case "dc:description":
			texts["XMP 説明"] = v
		case "xmp:CreatorTool":
			texts["XMP CreatorTool"] = v
		case "Iptc4xmpExt:DigitalSourceType":
			texts["XMP DigitalSourceType"] = v
		}
		label, ok := xmpNames[k]
		if !ok {
			if shown >= 60 || strings.HasPrefix(k, "xmpMM:") || strings.HasPrefix(k, "stEvt:") || strings.HasPrefix(k, "crs:") {
				continue
			}
			label = k
		}
		shown++
		m.addField(secXMP, metaField{Label: label, Value: v, Raw: looksStructured(v)})
	}
	m.addRaw(secXMP, "XMP の全文", latin1OrUTF8(d))
}

// ---- C2PA ----

// cborText は b の先頭の CBOR の文字列 (短いもの) を読む
func cborText(b []byte) (string, bool) {
	if len(b) == 0 || b[0]>>5 != 3 {
		return "", false
	}
	n, off := int(b[0]&31), 1
	switch {
	case n < 24:
	case n == 24 && len(b) > 1:
		n, off = int(b[1]), 2
	case n == 25 && len(b) > 2:
		n, off = int(binary.BigEndian.Uint16(b[1:])), 3
	default:
		return "", false
	}
	if n <= 0 || off+n > len(b) {
		return "", false
	}
	return string(b[off : off+n]), true
}

// parseC2PA は C2PA の有無と、分かる範囲の中身を足す。署名の確認 (正しいかどうか) はしない
func parseC2PA(m *imageMeta, d []byte) {
	if !bytes.Contains(d, []byte("c2pa")) {
		return
	}
	m.add(secC2PA, "C2PA", fmt.Sprintf("あり (%s。署名は確認していない)", humanSize(int64(len(d)))))
	seen := map[string]bool{}
	find := func(key, label string) {
		rest := d
		for i := 0; i < 20; i++ {
			j := bytes.Index(rest, []byte(key))
			if j < 0 {
				return
			}
			rest = rest[j+len(key):]
			if s, ok := cborText(rest); ok && !seen[label+s] && len(s) < 300 {
				seen[label+s] = true
				m.add(secC2PA, label, s)
			}
		}
	}
	find("claim_generator", "作成したもの (claim_generator)")
	find("dname", "名前")
	find("dsoftwareAgent", "ソフトウェア")
	switch {
	case bytes.Contains(d, []byte("compositeWithTrainedAlgorithmicMedia")):
		m.add(secC2PA, "作り方", "一部を生成 AI で作った (compositeWithTrainedAlgorithmicMedia)")
		m.AI = true
	case bytes.Contains(d, []byte("trainedAlgorithmicMedia")):
		m.add(secC2PA, "作り方", "生成 AI で作った (trainedAlgorithmicMedia)")
		m.AI = true
	}
}
