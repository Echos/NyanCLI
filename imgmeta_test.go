package main

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
)

// ---- 試験用の画像を作る ----

func pngWith(t testing.TB, chunks ...[2]string) []byte {
	return pngSized(t, 64, 48, chunks...)
}

func pngSized(t testing.TB, w, h int, chunks ...[2]string) []byte {
	var b bytes.Buffer
	if err := png.Encode(&b, testImage(w, h)); err != nil {
		t.Fatal(err)
	}
	raw := b.Bytes()
	iend := raw[len(raw)-12:]
	var out bytes.Buffer
	out.Write(raw[:len(raw)-12])
	for _, c := range chunks {
		pngChunk(&out, c[0], []byte(c[1]))
	}
	out.Write(iend)
	return out.Bytes()
}

func zlibBytes(s []byte) string {
	var b bytes.Buffer
	w := zlib.NewWriter(&b)
	w.Write(s)
	w.Close()
	return b.String()
}

// tiffEntry は EXIF の 1 項目 (data が 4 バイトを超えれば後ろに置く)
type tiffEntry struct {
	tag, typ uint16
	count    uint32
	data     []byte
	sub      []tiffEntry // 下の IFD (data は使わない)
}

func tiffASCII(tag uint16, s string) tiffEntry {
	return tiffEntry{tag: tag, typ: 2, count: uint32(len(s) + 1), data: append([]byte(s), 0)}
}

func tiffShort(tag uint16, v uint16) tiffEntry {
	return tiffEntry{tag: tag, typ: 3, count: 1, data: binary.BigEndian.AppendUint16(nil, v)}
}

func tiffRat(tag uint16, v ...uint32) tiffEntry {
	var d []byte
	for _, x := range v {
		d = binary.BigEndian.AppendUint32(d, x)
	}
	return tiffEntry{tag: tag, typ: 5, count: uint32(len(v) / 2), data: d}
}

// buildTIFF は大きいバイト順 (MM) の EXIF を作る
func buildTIFF(entries []tiffEntry) []byte {
	out := []byte{'M', 'M', 0, 42, 0, 0, 0, 8}
	var write func(es []tiffEntry)
	write = func(es []tiffEntry) {
		start := len(out)
		out = binary.BigEndian.AppendUint16(out, uint16(len(es)))
		out = append(out, make([]byte, len(es)*12+4)...)
		for i, e := range es {
			p := start + 2 + i*12
			binary.BigEndian.PutUint16(out[p:], e.tag)
			if e.sub != nil {
				binary.BigEndian.PutUint16(out[p+2:], 4)
				binary.BigEndian.PutUint32(out[p+4:], 1)
				binary.BigEndian.PutUint32(out[p+8:], uint32(len(out)))
				write(e.sub)
				continue
			}
			binary.BigEndian.PutUint16(out[p+2:], e.typ)
			binary.BigEndian.PutUint32(out[p+4:], e.count)
			if len(e.data) <= 4 {
				copy(out[p+8:], e.data)
			} else {
				binary.BigEndian.PutUint32(out[p+8:], uint32(len(out)))
				out = append(out, e.data...)
			}
		}
	}
	write(entries)
	return out
}

func userComment(s string) tiffEntry {
	d := []byte("UNICODE\x00")
	for _, u := range utf16.Encode([]rune(s)) {
		d = binary.BigEndian.AppendUint16(d, u)
	}
	return tiffEntry{tag: 0x9286, typ: 7, count: uint32(len(d)), data: d}
}

func jpegWith(t testing.TB, segments ...[]byte) []byte {
	var b bytes.Buffer
	if err := jpeg.Encode(&b, testImage(80, 60), nil); err != nil {
		t.Fatal(err)
	}
	out := append([]byte{}, b.Bytes()[:2]...)
	for _, s := range segments {
		out = append(out, s...)
	}
	return append(out, b.Bytes()[2:]...)
}

func seg(marker byte, data []byte) []byte {
	s := []byte{0xFF, marker}
	s = binary.BigEndian.AppendUint16(s, uint16(len(data)+2))
	return append(s, data...)
}

func riffChunk(typ string, d []byte) []byte {
	c := append([]byte(typ), binary.LittleEndian.AppendUint32(nil, uint32(len(d)))...)
	c = append(c, d...)
	if len(d)&1 == 1 {
		c = append(c, 0)
	}
	return c
}

// webpWith は大きさ 100x50 の拡張形式の WebP (画素は入れない)
func webpWith(chunks ...[]byte) []byte {
	body := []byte("WEBP")
	body = append(body, riffChunk("VP8X", []byte{0x1c, 0, 0, 0, 99, 0, 0, 49, 0, 0})...)
	for _, c := range chunks {
		body = append(body, c...)
	}
	return append(append([]byte("RIFF"), binary.LittleEndian.AppendUint32(nil, uint32(len(body)))...), body...)
}

const testXMP = `<?xpacket begin="" id="x"?><x:xmpmeta xmlns:x="adobe:ns:meta/"><rdf:RDF xmlns:rdf="r">
<rdf:Description rdf:about="" xmlns:xmp="x" xmp:CreatorTool="試験ツール" xmlns:Iptc4xmpExt="i" Iptc4xmpExt:DigitalSourceType="http://cv.iptc.org/newscodes/digitalsourcetype/trainedAlgorithmicMedia">
<dc:title xmlns:dc="d"><rdf:Alt><rdf:li xml:lang="x-default">試験の題名</rdf:li></rdf:Alt></dc:title>
</rdf:Description></rdf:RDF></x:xmpmeta><?xpacket end="w"?>`

const testA1111 = "masterpiece, 1girl, (blue sky:1.2)\nsecond line\nNegative prompt: lowres, bad hands\nSteps: 28, Sampler: DPM++ 2M, Schedule type: Karras, CFG scale: 7, Seed: 1234567890, Size: 832x1216, Model hash: abc123, Model: testModel_v1, Lora hashes: \"a: 11, b: 22\", Version: v1.10"

const testComfy = `{"3":{"class_type":"KSampler","inputs":{"seed":["10",0],"steps":30,"cfg":6.5,"sampler_name":"euler","scheduler":"normal","denoise":1,"model":["4",0],"positive":["6",0],"negative":["7",0],"latent_image":["5",0]}},
"4":{"class_type":"CheckpointLoaderSimple","inputs":{"ckpt_name":"comfyModel.safetensors"}},
"5":{"class_type":"EmptyLatentImage","inputs":{"width":1024,"height":768,"batch_size":1}},
"6":{"class_type":"CLIPTextEncode","inputs":{"text":["11",0],"clip":["8",1]}},
"7":{"class_type":"CLIPTextEncode","inputs":{"text":"ugly, blurry","clip":["8",1]}},
"8":{"class_type":"LoraLoader","inputs":{"lora_name":"detail.safetensors","strength_model":0.8,"model":["4",0],"clip":["4",1]}},
"10":{"class_type":"PrimitiveInt","inputs":{"value":987654}},
"11":{"class_type":"PrimitiveString","inputs":{"value":"a castle on a hill"}},
"12":{"class_type":"IsChanged","inputs":{"x":NaN}}}`

func metaOf(t testing.TB, name string, data []byte) *imageMeta {
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return readImageMeta(p)
}

// want は区分の項目の値に部分文字列があるか
func want(t *testing.T, m *imageMeta, section, label, sub string) {
	t.Helper()
	for _, s := range m.Sections {
		if s.Title != section {
			continue
		}
		for _, f := range s.Fields {
			if f.Label == label && strings.Contains(f.Value, sub) {
				return
			}
		}
	}
	t.Errorf("[%s] %s に %q が無い\n%s", section, label, sub, strings.Join(metaFullText("x", m), "\n"))
}

func TestImageMetaPNGAndAI(t *testing.T) {
	m := metaOf(t, "a.png", pngWith(t,
		[2]string{"tEXt", "parameters\x00" + testA1111},
		[2]string{"zTXt", "Comment2\x00\x00" + zlibBytes([]byte("圧縮したコメント"))},
		[2]string{"iTXt", "XML:com.adobe.xmp\x00\x00\x00\x00\x00" + testXMP},
		[2]string{"iTXt", "Title\x00\x01\x00ja\x00題\x00" + zlibBytes([]byte("国際テキスト"))},
		[2]string{"pHYs", "\x00\x00\x2e\x23\x00\x00\x2e\x23\x01"},
	))
	if !m.AI || m.Sections[0].Title != secAI {
		t.Fatal("生成 AI の区分が先頭に無い")
	}
	want(t, m, secAI, "プロンプト", "second line")
	want(t, m, secAI, "ネガティブ", "bad hands")
	want(t, m, secAI, "モデル", "testModel_v1 [abc123]")
	want(t, m, secAI, "シード", "1234567890")
	want(t, m, secAI, "サンプラー", "DPM++ 2M / Karras")
	want(t, m, secAI, "ステップ", "28")
	want(t, m, secAI, "CFG", "7")
	want(t, m, secAI, "サイズ", "832x1216")
	want(t, m, secAI, "Lora hashes", "b: 22")
	want(t, m, secBasic, "寸法", "64 × 48")
	want(t, m, secBasic, "色の形式", "8 bit")
	want(t, m, secBasic, "解像度", "300")
	want(t, m, secText, "Comment2", "圧縮したコメント")
	want(t, m, secText, "Title", "国際テキスト")
	want(t, m, secXMP, "作成したツール", "試験ツール")
	want(t, m, secXMP, "題名", "試験の題名")
	want(t, m, secAI, "作り方 (IPTC)", "trainedAlgorithmicMedia")

	m = metaOf(t, "c.png", pngWith(t, [2]string{"tEXt", "prompt\x00" + testComfy}, [2]string{"tEXt", "workflow\x00" + `{"nodes":[],"version":0.4}`}))
	want(t, m, secAI, "生成ツール", "ComfyUI")
	want(t, m, secAI, "プロンプト", "a castle on a hill")
	want(t, m, secAI, "ネガティブ", "ugly, blurry")
	want(t, m, secAI, "モデル", "comfyModel.safetensors")
	want(t, m, secAI, "シード", "987654")
	want(t, m, secAI, "サンプラー", "euler / normal")
	want(t, m, secAI, "ステップ", "30")
	want(t, m, secAI, "CFG", "6.5")
	want(t, m, secAI, "サイズ", "1024x768")
	want(t, m, secAI, "LoRA", "detail.safetensors (0.8)")
	want(t, m, secAI, "ComfyUI の workflow (JSON)", "nodes")

	m = metaOf(t, "n.png", pngWith(t,
		[2]string{"tEXt", "Software\x00NovelAI"}, [2]string{"tEXt", "Source\x00NovelAI Diffusion V4"},
		[2]string{"iTXt", "Description\x00\x00\x00\x00\x00novel prompt"},
		[2]string{"tEXt", "Comment\x00" + `{"prompt":"novel prompt","uc":"nsfw, bad","steps":23,"scale":5.0,"seed":4242,"sampler":"k_euler","noise_schedule":"karras","width":832,"height":1216}`}))
	want(t, m, secAI, "生成ツール", "NovelAI")
	want(t, m, secAI, "ネガティブ", "nsfw, bad")
	want(t, m, secAI, "シード", "4242")
	want(t, m, secAI, "モデル", "NovelAI Diffusion V4")

	m = metaOf(t, "i.png", pngWith(t, [2]string{"tEXt", "invokeai_metadata\x00" + `{"positive_prompt":"invoke p","model":{"name":"sdxl"},"seed":5,"steps":20,"cfg_scale":6}`}))
	want(t, m, secAI, "生成ツール", "InvokeAI")
	want(t, m, secAI, "モデル", "sdxl")
	m = metaOf(t, "s.png", pngWith(t, [2]string{"tEXt", "parameters\x00" + `{"sui_image_params":{"prompt":"swarm p","model":"m1","seed":7,"steps":10,"cfgscale":4,"width":512,"height":512}}`}))
	want(t, m, secAI, "生成ツール", "SwarmUI")
	want(t, m, secAI, "サイズ", "512x512")
}

func TestImageMetaJPEG(t *testing.T) {
	exif := buildTIFF([]tiffEntry{
		tiffASCII(0x010f, "試験カメラ社"), tiffASCII(0x0110, "TestCam 1"), tiffShort(0x0112, 6),
		{tag: 0x8769, sub: []tiffEntry{
			tiffRat(0x829a, 1, 250), tiffRat(0x829d, 28, 10), tiffShort(0x8827, 400), tiffASCII(0x9003, "2026:11:29 12:34:56"),
			tiffRat(0x920a, 50, 1), tiffASCII(0xa434, "Test Lens 50mm"), userComment(testA1111 + " 日本語"),
		}},
		{tag: 0x8825, sub: []tiffEntry{
			tiffASCII(1, "N"), tiffRat(2, 35, 1, 30, 1, 0, 1), tiffASCII(3, "E"), tiffRat(4, 139, 1, 45, 1, 36, 1),
			{tag: 5, typ: 1, count: 1, data: []byte{0}}, tiffRat(6, 405, 10),
		}},
	})
	c2pa := append([]byte("JP\x00\x01\x00\x00\x00\x01"), []byte("jumbc2pa claim_generator\x6dTestMaker/1.0 digitalsourcetype/trainedAlgorithmicMedia")...)
	m := metaOf(t, "a.jpg", jpegWith(t,
		seg(0xE1, append([]byte("Exif\x00\x00"), exif...)),
		seg(0xE1, append([]byte("http://ns.adobe.com/xap/1.0/\x00"), testXMP...)),
		seg(0xFE, []byte("JPEG のコメント")),
		seg(0xEB, c2pa),
	))
	want(t, m, secBasic, "形式", "JPEG")
	want(t, m, secBasic, "寸法", "80 × 60")
	want(t, m, secExif, "メーカー", "試験カメラ社")
	want(t, m, secExif, "向き", "右に 90 度")
	want(t, m, secExif, "露出時間", "1/250 秒")
	want(t, m, secExif, "絞り (F 値)", "f/2.8")
	want(t, m, secExif, "ISO 感度", "400")
	want(t, m, secExif, "撮影日時", "2026:11:29 12:34:56")
	want(t, m, secExif, "焦点距離", "50 mm")
	want(t, m, secExif, "レンズ", "Test Lens 50mm")
	want(t, m, secGPS, "緯度", "35.500000")
	want(t, m, secGPS, "経度", "139.760000")
	want(t, m, secGPS, "高度", "40.5 m")
	want(t, m, secAI, "プロンプト", "masterpiece")
	want(t, m, secAI, "シード", "1234567890")
	want(t, m, secText, "コメント", "JPEG のコメント")
	want(t, m, secXMP, "作成したツール", "試験ツール")
	want(t, m, secC2PA, "C2PA", "あり")
	want(t, m, secC2PA, "作成したもの (claim_generator)", "TestMaker/1.0")
	want(t, m, secC2PA, "作り方", "生成 AI")
}

func TestImageMetaWebPGIFBMP(t *testing.T) {
	exif := buildTIFF([]tiffEntry{tiffASCII(0x010f, `workflow:{"nodes":[1]}`), tiffASCII(0x0110, "prompt:"+testComfy)})
	m := metaOf(t, "c.webp", webpWith(riffChunk("EXIF", exif), riffChunk("XMP ", []byte(testXMP)), riffChunk("C2PA", []byte("c2pa"))))
	want(t, m, secBasic, "寸法", "100 × 50")
	want(t, m, secAI, "プロンプト", "a castle on a hill")
	want(t, m, secAI, "ComfyUI の workflow (JSON)", "nodes")
	want(t, m, secXMP, "題名", "試験の題名")
	want(t, m, secC2PA, "C2PA", "あり")

	var g bytes.Buffer
	p := image.NewPaletted(image.Rect(0, 0, 20, 10), color.Palette{color.Black, color.White})
	if err := gif.EncodeAll(&g, &gif.GIF{Image: []*image.Paletted{p, p, p}, Delay: []int{10, 20, 30}, LoopCount: 0}); err != nil {
		t.Fatal(err)
	}
	b := g.Bytes()
	body := append([]byte{}, b[:len(b)-1]...)
	body = append(body, 0x21, 0xFE, 12)
	body = append(body, "gif comment!"...)
	body = append(body, 0, 0x3B)
	m = metaOf(t, "a.gif", body)
	want(t, m, secBasic, "寸法", "20 × 10")
	want(t, m, secBasic, "アニメーション", "3 コマ、1 周 0.60 秒")
	want(t, m, secText, "コメント", "gif comment!")

	bmp := make([]byte, 54)
	copy(bmp, "BM")
	binary.LittleEndian.PutUint32(bmp[14:], 40)
	binary.LittleEndian.PutUint32(bmp[18:], 30)
	binary.LittleEndian.PutUint32(bmp[22:], 20)
	binary.LittleEndian.PutUint16(bmp[28:], 24)
	m = metaOf(t, "a.bmp", bmp)
	want(t, m, secBasic, "寸法", "30 × 20")
	want(t, m, secBasic, "色の形式", "24 bit")
}

// 壊れたファイル・大きすぎる値でも落ちず、すぐ終わる
func TestImageMetaBrokenAndHuge(t *testing.T) {
	good := [][]byte{
		pngWith(t, [2]string{"tEXt", "parameters\x00" + testA1111}, [2]string{"tEXt", "prompt\x00" + testComfy}),
		jpegWith(t, seg(0xE1, append([]byte("Exif\x00\x00"), buildTIFF([]tiffEntry{tiffASCII(0x010f, "x"), {tag: 0x8769, sub: []tiffEntry{userComment("abc")}}, {tag: 0x8825, sub: []tiffEntry{tiffRat(2, 1, 0, 1, 0, 1, 0)}}})...))),
		webpWith(riffChunk("EXIF", buildTIFF([]tiffEntry{tiffASCII(0x0110, "prompt:{")})), riffChunk("XMP ", []byte("<a><b><c>"))),
		[]byte("GIF89a\x01\x00\x01\x00\x00\x00\x00\x21\xff\x0bXMP DataXMP<x/>"),
		[]byte("BM\x00\x00"),
	}
	rng := rand.New(rand.NewSource(1))
	dir := t.TempDir()
	p := filepath.Join(dir, "x")
	run := func(b []byte) *imageMeta {
		if err := os.WriteFile(p, b, 0o644); err != nil {
			t.Fatal(err)
		}
		m := readImageMeta(p)
		metaPreviewLines(m, 40, "k")
		metaFullText("x", m)
		for _, w := range m.Warnings {
			if strings.Contains(w, "runtime error") {
				t.Fatalf("読み取りの中で panic した: %s (%x)", w, b[:min(len(b), 64)])
			}
		}
		return m
	}
	for _, g := range good {
		for n := 0; n <= len(g); n += 1 + len(g)/300 {
			run(g[:n])
		}
		for i := 0; i < 250; i++ {
			c := append([]byte{}, g...)
			for k := rng.Intn(8) + 1; k > 0; k-- {
				j := rng.Intn(len(c))
				switch rng.Intn(3) {
				case 0:
					c[j] = byte(rng.Intn(256))
				case 1:
					c[j] = 0xff
				default:
					c[j] = 0
				}
			}
			run(c)
		}
	}
	// 大きすぎる長さ・展開の爆弾・自分を指す IFD・深い JSON・循環するつながり
	huge := append([]byte("\x89PNG\r\n\x1a\n"), 0xff, 0xff, 0xff, 0xff, 't', 'E', 'X', 't', 1, 2, 3)
	run(huge)
	m := run(pngWith(t, [2]string{"zTXt", "bomb\x00\x00" + zlibBytes(bytes.Repeat([]byte("a"), 100<<20))}))
	for _, s := range m.Sections {
		for _, f := range s.Fields {
			if len(f.Value) > metaMaxValue+100 {
				t.Fatalf("値が大きすぎる: %s %d", f.Label, len(f.Value))
			}
		}
	}
	loop := []byte{'M', 'M', 0, 42, 0, 0, 0, 8, 0, 1, 0x87, 0x69, 0, 4, 0, 0, 0, 1, 0, 0, 0, 8, 0, 0, 0, 0}
	run(jpegWith(t, seg(0xE1, append([]byte("Exif\x00\x00"), loop...))))
	count := []byte{'M', 'M', 0, 42, 0, 0, 0, 8, 0xff, 0xff, 0x01, 0x0f, 0, 5, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff}
	run(jpegWith(t, seg(0xE1, append([]byte("Exif\x00\x00"), count...))))
	run(pngWith(t, [2]string{"tEXt", "prompt\x00" + strings.Repeat(`{"a":`, 200000)}))
	run(pngWith(t, [2]string{"tEXt", "prompt\x00" + `{"1":{"class_type":"KSampler","inputs":{"positive":["2",0],"negative":["1",0],"seed":["2",0]}},"2":{"class_type":"X","inputs":{"conditioning":["2",0],"seed":["1",0],"text":["2",0]}}}`}))
	run(pngWith(t, [2]string{"tEXt", "parameters\x00Steps: 1, " + strings.Repeat("(", 100000)}))
	run(nil)
	run([]byte("これは画像ではない"))
	if m := readImageMeta(filepath.Join(dir, "none")); len(m.Warnings) == 0 {
		t.Fatal("無いファイルの警告が無い")
	}
}

func FuzzImageMeta(f *testing.F) {
	f.Add(pngWith(f, [2]string{"tEXt", "parameters\x00" + testA1111}))
	f.Add(jpegWith(f, seg(0xE1, append([]byte("Exif\x00\x00"), buildTIFF([]tiffEntry{userComment("a"), {tag: 0x8825, sub: []tiffEntry{tiffRat(2, 1, 1, 1, 1, 1, 1)}}})...))))
	f.Add(webpWith(riffChunk("XMP ", []byte(testXMP))))
	f.Add([]byte("GIF89a\x01\x00\x01\x00\x00\x00\x00\x3b"))
	f.Fuzz(func(t *testing.T, b []byte) {
		p := filepath.Join(t.TempDir(), "x")
		os.WriteFile(p, b, 0o644)
		m := readImageMeta(p)
		for _, w := range m.Warnings {
			if strings.Contains(w, "runtime error") {
				t.Fatalf("panic: %s", w)
			}
		}
		metaPreviewLines(m, 30, "k")
	})
}

// TestWriteImageMetaSamples は画面で確かめる試験用の画像を NYANCLI_META_SAMPLES のフォルダに作る
func TestWriteImageMetaSamples(t *testing.T) {
	dir := os.Getenv("NYANCLI_META_SAMPLES")
	if dir == "" {
		t.Skip("NYANCLI_META_SAMPLES を指定したときだけ")
	}
	os.MkdirAll(dir, 0o755)
	long := strings.Repeat("highly detailed, intricate background, soft light, ", 25) + "END-OF-PROMPT"
	exif := buildTIFF([]tiffEntry{
		tiffASCII(0x010f, "SampleCam Co."), tiffASCII(0x0110, "SampleCam X1"), tiffShort(0x0112, 1), tiffASCII(0x0131, "sample 1.0"),
		{tag: 0x8769, sub: []tiffEntry{
			tiffRat(0x829a, 1, 125), tiffRat(0x829d, 18, 10), tiffShort(0x8827, 200), tiffASCII(0x9003, "2026:11:29 10:00:00"),
			tiffRat(0x920a, 35, 1), tiffASCII(0xa434, "Sample 35mm F1.8"),
		}},
		{tag: 0x8825, sub: []tiffEntry{tiffASCII(1, "N"), tiffRat(2, 35, 1, 41, 1, 22, 1), tiffASCII(3, "E"), tiffRat(4, 139, 1, 41, 1, 30, 1), tiffRat(6, 40, 1)}},
	})
	var jb bytes.Buffer
	jpeg.Encode(&jb, photoImage(1600, 1067, 5), &jpeg.Options{Quality: 88})
	jpg := append([]byte{}, jb.Bytes()[:2]...)
	jpg = append(jpg, seg(0xE1, append([]byte("Exif\x00\x00"), exif...))...)
	jpg = append(jpg, seg(0xE1, append([]byte("http://ns.adobe.com/xap/1.0/\x00"), strings.Replace(testXMP, "trainedAlgorithmicMedia", "digitalCapture", 1)...))...)
	jpg = append(jpg, seg(0xFE, []byte("サンプルのコメント"))...)
	jpg = append(jpg, jb.Bytes()[2:]...)
	chunks := func(w, h int, cs ...[2]string) []byte {
		var b bytes.Buffer
		png.Encode(&b, photoImage(w, h, int64(w)))
		raw := b.Bytes()
		out := bytes.NewBuffer(append([]byte{}, raw[:len(raw)-12]...))
		for _, c := range cs {
			pngChunk(out, c[0], []byte(c[1]))
		}
		out.Write(raw[len(raw)-12:])
		return out.Bytes()
	}
	files := map[string][]byte{
		"1_camera.jpg":  jpg,
		"2_a1111.png":   chunks(832, 1216, [2]string{"tEXt", "parameters\x00" + strings.Replace(testA1111, "masterpiece", "masterpiece, "+long, 1)}),
		"3_comfyui.png": chunks(1024, 768, [2]string{"tEXt", "prompt\x00" + testComfy}, [2]string{"tEXt", "workflow\x00" + `{"nodes":[{"id":3,"type":"KSampler"}],"links":[],"version":0.4}`}),
		"4_novelai.png": chunks(832, 1216, [2]string{"tEXt", "Software\x00NovelAI"}, [2]string{"tEXt", "Source\x00NovelAI Diffusion V4 (sample)"},
			[2]string{"tEXt", "Comment\x00" + `{"prompt":"sample prompt","uc":"lowres","steps":23,"scale":5,"seed":4242,"sampler":"k_euler","noise_schedule":"karras","width":832,"height":1216}`}),
		"5_plain.png": chunks(640, 400),
	}
	for n, b := range files {
		if err := os.WriteFile(filepath.Join(dir, n), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// 細工したファイル (同じ大きな値の繰り返し・展開の爆弾の山・区切りだらけの設定・自分を指すノード) でも
// 時間と大きさが抑えられること
func TestImageMetaAdversarialCost(t *testing.T) {
	check := func(name string, data []byte) {
		start := time.Now()
		m := metaOf(t, "x", data)
		metaPreviewLines(m, 40, "k")
		d := time.Since(start)
		total, largest := 0, 0
		for _, s := range m.Sections {
			n := 0
			for _, f := range s.Fields {
				n += len(f.Value)
			}
			total, largest = total+n, max(largest, n)
		}
		t.Logf("%s: %v、値の合計 %d バイト", name, d, total)
		if d > 3*time.Second {
			t.Errorf("%s: 時間がかかりすぎる (%v)", name, d)
		}
		if largest > metaMaxSection+metaMaxValue+64<<10 {
			t.Errorf("%s: 区分の値が大きすぎる (%d バイト)", name, largest)
		}
	}

	// 同じ 4MB のデータを指す EXIF の項目を 900 個
	for name, tag := range map[string]uint16{"EXIF の文字": 0x010e, "EXIF の UserComment": 0x9286} {
		const n, size = 900, 4 << 20
		off := 8 + 2 + n*12 + 4
		d := []byte{'M', 'M', 0, 42, 0, 0, 0, 8}
		d = binary.BigEndian.AppendUint16(d, n)
		for i := 0; i < n; i++ {
			d = binary.BigEndian.AppendUint16(d, tag)
			d = binary.BigEndian.AppendUint16(d, 2)
			d = binary.BigEndian.AppendUint32(d, size)
			d = binary.BigEndian.AppendUint32(d, uint32(off))
		}
		d = append(d, 0, 0, 0, 0)
		d = append(d, bytes.Repeat([]byte("a"), size)...)
		check(name, webpWith(riffChunk("EXIF", d)))
	}

	bomb := [2]string{"zTXt", "bomb\x00\x00" + zlibBytes(bytes.Repeat([]byte("a"), 100<<20))}
	var bombs [][2]string
	for i := 0; i < 200; i++ {
		bombs = append(bombs, bomb)
	}
	check("展開の爆弾 200 個", pngWith(t, bombs...))

	check("設定の行が区切りだけ", pngWith(t, [2]string{"tEXt", "parameters\x00Steps: 1, A: b" + strings.Repeat(",c", 2<<20)}))

	self := `["1",0]`
	var nodes []string
	nodes = append(nodes, `"1":{"class_type":"X","inputs":{"value":`+self+`,"seed":`+self+`,"noise_seed":`+self+`,"int":`+self+`,"float":`+self+`,"string":`+self+`,"text":`+self+`,"steps":`+self+`,"cfg":`+self+`}}`)
	var many []string
	for i := 0; i < 3000; i++ {
		many = append(many, fmt.Sprintf(`"conditioning_%d":["1",0]`, i))
	}
	nodes = append(nodes, `"2":{"class_type":"Y","inputs":{`+strings.Join(many, ",")+`}}`)
	for i := 3; i < 6000; i++ {
		nodes = append(nodes, fmt.Sprintf(`"%d":{"class_type":"KSampler","inputs":{"positive":["2",0],"negative":["2",0],"seed":["1",0],"steps":["1",0],"cfg":["1",0]}}`, i))
	}
	check("自分を指すノードと大きな枝", pngWith(t, [2]string{"tEXt", "prompt\x00{" + strings.Join(nodes, ",") + "}"}))

	m := metaOf(t, "x", webpWith(riffChunk("EXIF", buildTIFF([]tiffEntry{tiffASCII(0x0110, "Prompt:"+strings.Repeat("Ⱥ", 40)+testComfy)}))))
	for _, w := range m.Warnings {
		if strings.Contains(w, "runtime error") {
			t.Error(w)
		}
	}
}
