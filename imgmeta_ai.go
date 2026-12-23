package main

// 画像生成 AI の情報を読みやすくまとめる (imgmeta.go)。対応する書き方:
//   - AUTOMATIC1111 / Forge など: PNG の parameters、JPEG・WebP の EXIF の UserComment、コメント、XMP
//   - ComfyUI: PNG の prompt・workflow (JSON)、WebP の EXIF の Model / Make に "prompt:{…}" "workflow:{…}"
//   - NovelAI: PNG の Software = NovelAI と、Description (プロンプト)・Comment (JSON)
//   - InvokeAI (invokeai_metadata・sd-metadata)、SwarmUI (sui_image_params)、Fooocus (parameters の JSON)
//   - IPTC の作り方 (trainedAlgorithmicMedia) と C2PA
// 画素の中に隠した情報 (NovelAI の stealth alpha など) は読まない。

import (
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// aiInfo は 1 つの生成の情報
type aiInfo struct {
	tool, prompt, negative, model, seed, sampler, steps, cfg, size string
	extra                                                          []metaField
}

func (m *imageMeta) addAI(a aiInfo) {
	m.AI = true
	add := func(label, v string) { m.add(secAI, label, v) }
	add("生成ツール", a.tool)
	add("プロンプト", a.prompt)
	add("ネガティブ", a.negative)
	add("モデル", a.model)
	add("シード", a.seed)
	add("サンプラー", a.sampler)
	add("ステップ", a.steps)
	add("CFG", a.cfg)
	add("サイズ", a.size)
	for _, f := range a.extra {
		m.addField(secAI, f)
	}
}

const (
	maxSettingsLine = 32 << 10 // A1111 の設定の行を分ける長さの上限
	maxComfyNodes   = 4000     // ComfyUI のノードを調べる数の上限
	maxComfyVisits  = 50000    // ComfyUI のつながりをたどる回数の上限
)

var reA1111Last = regexp.MustCompile(`(?m)^Steps: \d+`)

// isA1111 は AUTOMATIC1111 の形の文字か
func isA1111(s string) bool { return reA1111Last.MatchString(s) }

// splitSettings は "Steps: 20, Sampler: Euler a, ..." を分ける (引用符・括弧の中の , は区切らない)
func splitSettings(s string) []metaKV {
	var out []metaKV
	depth, quoted, start := 0, false, 0
	flush := func(end int) {
		part := strings.TrimSpace(s[start:end])
		if k, v, ok := strings.Cut(part, ":"); ok {
			out = append(out, metaKV{strings.TrimSpace(k), strings.Trim(strings.TrimSpace(v), `"`)})
		} else if part != "" && len(out) > 0 {
			out[len(out)-1].val += ", " + part
		}
	}
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '\\' && quoted:
			i++
		case c == '"':
			quoted = !quoted
		case !quoted && (c == '{' || c == '[' || c == '('):
			depth++
		case !quoted && (c == '}' || c == ']' || c == ')') && depth > 0:
			depth--
		case c == ',' && !quoted && depth == 0:
			flush(i)
			start = i + 1
		}
	}
	flush(len(s))
	return out
}

func parseA1111(s string) aiInfo {
	a := aiInfo{tool: "AUTOMATIC1111 の形式 (Stable Diffusion WebUI / Forge など)"}
	loc := reA1111Last.FindAllStringIndex(s, -1)
	body, settings := s, ""
	if len(loc) > 0 {
		i := loc[len(loc)-1][0]
		body, settings = s[:i], s[i:]
	}
	if i := strings.Index(body, "Negative prompt:"); i >= 0 {
		a.prompt, a.negative = body[:i], body[i+len("Negative prompt:"):]
	} else {
		a.prompt = body
	}
	first, rest, _ := strings.Cut(settings, "\n")
	if len(first) > maxSettingsLine { // 分けるのはここまで (全部は「元の文字」にある)
		first = first[:maxSettingsLine]
	}
	for _, kv := range splitSettings(first) {
		switch kv.key {
		case "Steps":
			a.steps = kv.val
		case "Sampler":
			a.sampler = joinNonEmpty(" / ", kv.val, a.sampler)
		case "Schedule type":
			a.sampler = joinNonEmpty(" / ", a.sampler, kv.val)
		case "CFG scale":
			a.cfg = kv.val
		case "Seed":
			a.seed = kv.val
		case "Size":
			a.size = kv.val
		case "Model":
			a.model = joinNonEmpty(" ", kv.val, a.model)
		case "Model hash":
			a.model = joinNonEmpty(" ", a.model, "["+kv.val+"]")
		case "Version":
			a.tool += "  " + kv.val
		default:
			a.extra = append(a.extra, metaField{Label: kv.key, Value: kv.val})
		}
	}
	if strings.TrimSpace(rest) != "" {
		a.extra = append(a.extra, metaField{Label: "その他", Value: rest})
	}
	return a
}

func joinNonEmpty(sep string, s ...string) string {
	return strings.Join(slices.DeleteFunc(s, func(x string) bool { return x == "" }), sep)
}

// jsonObject は文字を JSON のオブジェクトとして読む (NaN は null にする。ComfyUI は NaN を書くことがある)
func jsonObject(s string) (map[string]any, bool) {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "{") {
		return nil, false
	}
	var v map[string]any
	d := json.NewDecoder(strings.NewReader(s))
	d.UseNumber()
	if err := d.Decode(&v); err != nil {
		d = json.NewDecoder(strings.NewReader(reNaN.ReplaceAllString(s, "${1}null")))
		d.UseNumber()
		if err := d.Decode(&v); err != nil {
			return nil, false
		}
	}
	return v, true
}

var reNaN = regexp.MustCompile(`([:\[,]\s*)-?(?:NaN|Infinity)`)

func jstr(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case json.Number:
		return x.String()
	case bool:
		return strconv.FormatBool(x)
	case float64:
		return trimFloat(x)
	}
	return ""
}

// ---- ComfyUI ----

type comfyNode struct {
	class  string
	inputs map[string]any
}

// parseComfy は ComfyUI の prompt (ノード番号 → class_type と inputs) をまとめる
func parseComfy(prompt map[string]any) (aiInfo, bool) {
	nodes := map[string]comfyNode{}
	for id, v := range prompt {
		o, ok := v.(map[string]any)
		if !ok {
			continue
		}
		class, _ := o["class_type"].(string)
		in, _ := o["inputs"].(map[string]any)
		if class != "" {
			nodes[id] = comfyNode{class, in}
		}
	}
	if len(nodes) == 0 {
		return aiInfo{}, false
	}
	ids := make([]string, 0, len(nodes))
	for id := range nodes {
		ids = append(ids, id)
	}
	slices.SortFunc(ids, func(a, b string) int {
		x, e1 := strconv.Atoi(a)
		y, e2 := strconv.Atoi(b)
		if e1 == nil && e2 == nil {
			return x - y
		}
		return strings.Compare(a, b)
	})
	count := len(nodes)
	if len(ids) > maxComfyNodes {
		ids = ids[:maxComfyNodes]
	}
	visits := 0 // 自分を指すつながり・大きな枝で終わらなくならないように
	link := func(v any) (comfyNode, string, bool) {
		l, ok := v.([]any)
		if !ok || len(l) != 2 {
			return comfyNode{}, "", false
		}
		id := jstr(l[0])
		n, ok := nodes[id]
		return n, id, ok
	}
	// value は値、またはつながった先の値 (整数・文字のノード) を返す
	var value func(v any, depth int, keys ...string) string
	value = func(v any, depth int, keys ...string) string {
		n, _, ok := link(v)
		if !ok {
			return jstr(v)
		}
		if visits++; depth > 8 || visits > maxComfyVisits {
			return ""
		}
		for _, k := range append(keys, "value", "seed", "noise_seed", "int", "float", "string", "text") {
			if x, ok := n.inputs[k]; ok {
				if s := value(x, depth+1, keys...); s != "" {
					return s
				}
			}
		}
		return ""
	}
	// texts は条件付け (conditioning) をたどって、文字を集める
	var texts func(v any, side string, depth int, seen map[string]bool) []string
	texts = func(v any, side string, depth int, seen map[string]bool) []string {
		n, id, ok := link(v)
		if !ok || depth > 12 || seen[id+side] || visits > maxComfyVisits {
			return nil
		}
		visits += 1 + len(n.inputs)/16 // 入力の多いノードは重く数える
		seen[id+side] = true
		var out []string
		for _, k := range []string{"text", "text_g", "text_l", "t5xxl", "clip_l", "prompt", "string", "value", "wildcard_text", "populated_text"} {
			x, ok := n.inputs[k]
			if !ok {
				continue
			}
			var s string
			if _, _, isLink := link(x); isLink {
				if sub := texts(x, side, depth+1, seen); len(sub) > 0 {
					s = strings.Join(sub, "\n")
				}
			} else {
				s, _ = x.(string)
			}
			if s != "" && !slices.Contains(out, s) {
				out = append(out, s)
			}
		}
		if len(out) > 0 {
			return out
		}
		keys := make([]string, 0, len(n.inputs))
		for k := range n.inputs {
			if k == "positive" && side == "negative" || k == "negative" && side == "positive" {
				continue
			}
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			if k == "conditioning" || k == "positive" || k == "negative" || strings.HasPrefix(k, "conditioning") || k == "guider" || k == "cond" {
				out = append(out, texts(n.inputs[k], side, depth+1, seen)...)
			}
		}
		return out
	}

	a := aiInfo{tool: "ComfyUI"}
	var models, loras, prompts, negs, samplers, seeds, steps, cfgs, sizes []string
	uniq := func(l *[]string, s string) {
		if s != "" && !slices.Contains(*l, s) {
			*l = append(*l, s)
		}
	}
	for _, id := range ids {
		n := nodes[id]
		for _, k := range []string{"ckpt_name", "unet_name", "model_name"} {
			if s, ok := n.inputs[k].(string); ok && !strings.Contains(strings.ToLower(n.class), "upscale") {
				uniq(&models, s)
			}
		}
		if s, ok := n.inputs["lora_name"].(string); ok {
			if w := jstr(n.inputs["strength_model"]); w != "" {
				s += " (" + w + ")"
			}
			uniq(&loras, s)
		}
		if _, ok := n.inputs["positive"]; ok {
			for _, s := range texts(n.inputs["positive"], "positive", 0, map[string]bool{}) {
				uniq(&prompts, s)
			}
			for _, s := range texts(n.inputs["negative"], "negative", 0, map[string]bool{}) {
				uniq(&negs, s)
			}
		}
		if g, ok := n.inputs["guider"]; ok {
			for _, s := range texts(g, "positive", 0, map[string]bool{}) {
				uniq(&prompts, s)
			}
		}
		for _, k := range []string{"seed", "noise_seed"} {
			if v, ok := n.inputs[k]; ok {
				uniq(&seeds, value(v, 0))
			}
		}
		if v, ok := n.inputs["steps"]; ok {
			uniq(&steps, value(v, 0, "steps"))
		}
		if v, ok := n.inputs["cfg"]; ok {
			uniq(&cfgs, value(v, 0, "cfg"))
		}
		if v, ok := n.inputs["sampler_name"]; ok {
			s := value(v, 0, "sampler_name")
			if sc := value(n.inputs["scheduler"], 0, "scheduler"); sc != "" {
				s += " / " + sc
			}
			if d := value(n.inputs["denoise"], 0); d != "" && d != "1" {
				s += " (denoise " + d + ")"
			}
			uniq(&samplers, s)
		}
		if strings.Contains(n.class, "Latent") {
			w, h := value(n.inputs["width"], 0, "width"), value(n.inputs["height"], 0, "height")
			if w != "" && h != "" {
				uniq(&sizes, w+"x"+h)
			}
		}
	}
	if len(prompts) == 0 {
		// サンプラーからたどれない構成: 文字を入力するノードの文字をすべて出す
		for _, id := range ids {
			if n := nodes[id]; strings.Contains(n.class, "TextEncode") {
				if s, ok := n.inputs["text"].(string); ok {
					uniq(&prompts, s)
				}
			}
		}
	}
	a.prompt = strings.Join(prompts, "\n---\n")
	a.negative = strings.Join(negs, "\n---\n")
	a.model = strings.Join(models, "\n")
	a.seed = strings.Join(seeds, ", ")
	a.sampler = strings.Join(samplers, "\n")
	a.steps = strings.Join(steps, ", ")
	a.cfg = strings.Join(cfgs, ", ")
	a.size = strings.Join(sizes, ", ")
	if len(loras) > 0 {
		a.extra = append(a.extra, metaField{Label: "LoRA", Value: strings.Join(loras, "\n")})
	}
	a.extra = append(a.extra, metaField{Label: "ノード数", Value: strconv.Itoa(count)})
	return a, true
}

// ---- そのほかの JSON ----

// pick は JSON のオブジェクトから最初にある名前の値
func pick(o map[string]any, keys ...string) string {
	for _, k := range keys {
		if s := jstr(o[k]); s != "" {
			return s
		}
	}
	return ""
}

// parseParamsJSON は SwarmUI・InvokeAI・Fooocus などの JSON の生成の情報
func parseParamsJSON(tool string, o map[string]any) (aiInfo, bool) {
	if sui, ok := o["sui_image_params"].(map[string]any); ok {
		o, tool = sui, "SwarmUI"
	}
	if img, ok := o["image"].(map[string]any); ok && tool == "InvokeAI" {
		for k, v := range img {
			if _, dup := o[k]; !dup {
				o[k] = v
			}
		}
	}
	a := aiInfo{
		tool:     tool,
		prompt:   pick(o, "prompt", "positive_prompt", "full_prompt"),
		negative: pick(o, "negative_prompt", "negativeprompt", "uc", "negative"),
		model:    pick(o, "model", "base_model", "model_weights", "base_model_name"),
		seed:     pick(o, "seed"),
		sampler:  joinNonEmpty(" / ", pick(o, "sampler", "sampler_name", "scheduler_name"), pick(o, "scheduler", "noise_schedule")),
		steps:    pick(o, "steps"),
		cfg:      pick(o, "cfg_scale", "cfgscale", "cfg", "guidance_scale", "scale"),
	}
	if mo, ok := o["model"].(map[string]any); ok {
		a.model = pick(mo, "name", "model_name", "key")
	}
	if p, ok := o["prompt"].([]any); ok && a.prompt == "" {
		var s []string
		for _, x := range p {
			if po, ok := x.(map[string]any); ok {
				s = append(s, pick(po, "prompt"))
			}
		}
		a.prompt = strings.Join(s, "\n")
	}
	if w, h := pick(o, "width"), pick(o, "height"); w != "" && h != "" {
		a.size = w + "x" + h
	}
	return a, a.prompt != "" || a.model != "" || a.seed != ""
}

func parseNovelAI(desc, comment, source string) aiInfo {
	a := aiInfo{tool: "NovelAI", prompt: desc, model: source}
	o, ok := jsonObject(comment)
	if !ok {
		return a
	}
	if p := pick(o, "prompt"); p != "" {
		a.prompt = p
	}
	a.negative = pick(o, "uc", "negative_prompt")
	a.seed = pick(o, "seed")
	a.steps = pick(o, "steps")
	a.cfg = pick(o, "scale")
	a.sampler = joinNonEmpty(" / ", pick(o, "sampler"), pick(o, "noise_schedule"))
	if w, h := pick(o, "width"), pick(o, "height"); w != "" && h != "" {
		a.size = w + "x" + h
	}
	// V4 の人物ごとのプロンプト
	var chars []string
	if v4, ok := o["v4_prompt"].(map[string]any); ok {
		if c, ok := v4["caption"].(map[string]any); ok {
			if l, ok := c["char_captions"].([]any); ok {
				for _, x := range l {
					if co, ok := x.(map[string]any); ok {
						chars = append(chars, pick(co, "char_caption"))
					}
				}
			}
		}
	}
	if s := joinNonEmpty("\n---\n", chars...); s != "" {
		a.extra = append(a.extra, metaField{Label: "人物ごとのプロンプト", Value: s})
	}
	return a
}

// cutPrefixFold は大文字・小文字を区別せずに頭の言葉を外す
func cutPrefixFold(s, prefix string) (string, bool) {
	if len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix) {
		return s[len(prefix):], true
	}
	return "", false
}

// detectAI は集めた文字から生成 AI の情報を見つけて足す。戻り値は、AI の区分に出したので「テキスト」に重ねて出さない見出し
func detectAI(m *imageMeta, texts []metaKV, exif, xmp map[string]string) map[string]bool {
	used := map[string]bool{}
	get := map[string]string{}
	for _, kv := range texts {
		if _, dup := get[kv.key]; !dup {
			get[kv.key] = kv.val
		}
	}
	var raws []metaField
	raw := func(label, v string) {
		if v != "" {
			raws = append(raws, metaField{Label: label, Value: v, Raw: true})
		}
	}
	found := false
	add := func(a aiInfo) { m.addAI(a); found = true }

	// NovelAI
	if strings.Contains(get["Software"], "NovelAI") || strings.Contains(get["Source"], "NovelAI") {
		add(parseNovelAI(get["Description"], get["Comment"], get["Source"]))
		raw("Comment (JSON)", get["Comment"])
		used["Comment"], used["Description"] = true, true
	}
	// ComfyUI: PNG の prompt / workflow、EXIF の Model / Make
	prompt, workflow := get["prompt"], get["workflow"]
	for _, k := range []string{"Model", "Make", "ImageDescription"} {
		v := exif[k]
		if rest, ok := cutPrefixFold(v, "prompt:"); ok && prompt == "" {
			prompt = rest
		}
		if rest, ok := cutPrefixFold(v, "workflow:"); ok && workflow == "" {
			workflow = rest
		}
	}
	if o, ok := jsonObject(prompt); ok {
		if a, ok := parseComfy(o); ok {
			add(a)
			raw("ComfyUI の prompt (JSON)", prompt)
			used["prompt"] = true
		}
	}
	if o, ok := jsonObject(workflow); ok {
		if _, has := o["nodes"]; has {
			if !found {
				add(aiInfo{tool: "ComfyUI (workflow だけ)"})
			}
			raw("ComfyUI の workflow (JSON)", workflow)
			used["workflow"] = true
		}
	}
	// AUTOMATIC1111 の形の文字 (どこに入っていても)
	candidates := []metaKV{
		{"parameters", get["parameters"]}, {"UserComment", exif["UserComment"]}, {"コメント", get["コメント"]},
		{"ImageDescription", exif["ImageDescription"]}, {"XMP UserComment", xmp["XMP UserComment"]}, {"XMP 説明", xmp["XMP 説明"]},
		{"Comment", get["Comment"]}, {"Description", get["Description"]},
	}
	done := map[string]bool{}
	for _, c := range candidates {
		v := strings.TrimSpace(c.val)
		if v == "" || done[v] || used[c.key] {
			continue
		}
		done[v] = true
		if isA1111(v) {
			add(parseA1111(v))
			raw(c.key+" (元の文字)", v)
			used[c.key] = true
			continue
		}
		if o, ok := jsonObject(v); ok {
			tool := "生成の情報 (JSON)"
			if c.key == "parameters" && (o["base_model"] != nil || o["fooocus_scheme"] != nil) || get["fooocus_scheme"] != "" {
				tool = "Fooocus"
			}
			if po, ok := o["prompt"].(map[string]any); ok { // UserComment に ComfyUI の prompt を入れる形
				if a, ok := parseComfy(po); ok {
					add(a)
					raw(c.key+" (JSON)", v)
					used[c.key] = true
					continue
				}
			}
			if a, ok := parseComfy(o); ok && a.prompt != "" {
				add(a)
				raw(c.key+" (JSON)", v)
				used[c.key] = true
				continue
			}
			isParams := o["sui_image_params"] != nil || o["seed"] != nil || o["steps"] != nil || c.key == "parameters"
			if isParams {
				if a, ok := parseParamsJSON(tool, o); ok {
					add(a)
					raw(c.key+" (JSON)", v)
					used[c.key] = true
				}
			}
		} else if c.key == "parameters" {
			add(aiInfo{tool: "parameters (知らない形)", prompt: v})
			used[c.key] = true
		}
	}
	// InvokeAI
	for _, k := range []string{"invokeai_metadata", "sd-metadata", "invokeai_graph", "Dream"} {
		v := get[k]
		if v == "" {
			continue
		}
		if o, ok := jsonObject(v); ok && (k == "invokeai_metadata" || k == "sd-metadata") {
			if a, ok := parseParamsJSON("InvokeAI", o); ok {
				add(a)
			}
		} else if k == "Dream" {
			add(aiInfo{tool: "InvokeAI (dream)", prompt: v})
		}
		raw(k, v)
		used[k] = true
	}
	// 作り方の印だけがある (OpenAI・Google など)
	if s := xmp["XMP DigitalSourceType"]; strings.Contains(strings.ToLower(s), "algorithmicmedia") {
		m.add(secAI, "作り方 (IPTC)", s)
		m.AI = true
	}
	if !found && m.AI {
		m.add(secAI, "生成の印", "C2PA / IPTC に生成 AI の印がある (プロンプトなどは書かれていない)")
	}
	for _, f := range raws {
		m.addField(secAI, f)
	}
	return used
}
