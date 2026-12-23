package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

var (
	errToolMissing = errors.New("external tool not found")

	videoExts = map[string]bool{
		".mp4": true, ".mkv": true, ".mov": true, ".webm": true, ".avi": true,
		".m4v": true, ".ts": true, ".wmv": true, ".flv": true, ".mpeg": true, ".mpg": true,
	}
	audioExts = map[string]bool{
		".mp3": true, ".wav": true, ".flac": true, ".m4a": true, ".aac": true,
		".ogg": true, ".opus": true, ".wma": true,
	}
)

func isVideoFile(name string) bool {
	return videoExts[strings.ToLower(filepath.Ext(name))]
}

func isAudioFile(name string) bool {
	return audioExts[strings.ToLower(filepath.Ext(name))]
}

func isMediaFile(name string) bool {
	return isVideoFile(name) || isAudioFile(name)
}

// VideoInfo は ffprobe から取得したメディア属性情報。
type VideoInfo struct {
	DurationSec float64
	HasDuration bool
	Width       int
	Height      int
	VCodec      string
	ACodec      string
	BitRate     int64 // bits/sec
	FPS         float64
	Size        int64
}

type ffprobeCacheEntry struct {
	info    *VideoInfo
	missing bool
}

type remoteMediaCaps struct {
	checked bool
	ffprobe bool
	ffmpeg  bool
}

var (
	mediaCacheMu         sync.RWMutex
	ffprobeCache         = map[string]ffprobeCacheEntry{}
	remoteMediaCapsCache = map[string]remoteMediaCaps{}
	durationBadgeCache   = map[string]string{} // item.key() -> "01:23"
	mediaSSHRunner       = func(ctx context.Context, cfg Config, machine, remoteCmd string, out *bytes.Buffer) (string, error) {
		return cfg.sshRaw(ctx, machine, remoteCmd, out)
	}
)

func resetMediaCaches() {
	mediaCacheMu.Lock()
	ffprobeCache = map[string]ffprobeCacheEntry{}
	remoteMediaCapsCache = map[string]remoteMediaCaps{}
	durationBadgeCache = map[string]string{}
	mediaCacheMu.Unlock()
}

func lookupCachedMediaDuration(it item) string {
	mediaCacheMu.RLock()
	d := durationBadgeCache[it.key()]
	mediaCacheMu.RUnlock()
	return d
}

func storeCachedMediaDuration(key string, info *VideoInfo) {
	if info == nil || !info.HasDuration {
		return
	}
	lbl := formatMediaDuration(info.DurationSec)
	mediaCacheMu.Lock()
	durationBadgeCache[key] = lbl
	mediaCacheMu.Unlock()
}

// resolveExternalExe は設定値のパス (あれば) または PATH から実行ファイルを探す。
func resolveExternalExe(configured, defaultName string) string {
	name := strings.TrimSpace(configured)
	if name == "" {
		name = defaultName
	}
	if name == "" {
		return ""
	}
	if strings.HasPrefix(name, "~/") || strings.HasPrefix(name, "~\\") {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			name = filepath.Join(home, name[2:])
		}
	}
	if strings.ContainsAny(name, `/\`) {
		p := filepath.FromSlash(name)
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			return p
		}
		return ""
	}
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	return ""
}

func appFromConfig(cfg Config) *AppConfig {
	if cfg.App != nil {
		return cfg.App
	}
	return defaultAppConfig()
}

type ffprobeJSON struct {
	Format struct {
		Duration string `json:"duration"`
		Size     string `json:"size"`
		BitRate  string `json:"bit_rate"`
	} `json:"format"`
	Streams []struct {
		CodecType    string `json:"codec_type"`
		CodecName    string `json:"codec_name"`
		Width        int    `json:"width"`
		Height       int    `json:"height"`
		AvgFrameRate string `json:"avg_frame_rate"`
		RFrameRate   string `json:"r_frame_rate"`
		Disposition  struct {
			AttachedPic int `json:"attached_pic"`
		} `json:"disposition"`
	} `json:"streams"`
}

func parseFFProbeRate(s string) float64 {
	s = strings.TrimSpace(s)
	if s == "" || s == "0/0" {
		return 0
	}
	if numStr, denStr, ok := strings.Cut(s, "/"); ok {
		num, err1 := strconv.ParseFloat(numStr, 64)
		den, err2 := strconv.ParseFloat(denStr, 64)
		if err1 == nil && err2 == nil && den > 0 {
			return num / den
		}
		return 0
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || f <= 0 {
		return 0
	}
	return f
}

func parseFFProbeJSON(data []byte, fallbackSize int64) (*VideoInfo, error) {
	var raw ffprobeJSON
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("ffprobe JSON 解析失敗: %w", err)
	}
	info := &VideoInfo{Size: fallbackSize}
	if d, err := strconv.ParseFloat(strings.TrimSpace(raw.Format.Duration), 64); err == nil && d >= 0 {
		info.DurationSec = d
		info.HasDuration = true
	}
	if sz, err := strconv.ParseInt(strings.TrimSpace(raw.Format.Size), 10, 64); err == nil && sz > 0 {
		info.Size = sz
	}
	if br, err := strconv.ParseInt(strings.TrimSpace(raw.Format.BitRate), 10, 64); err == nil && br > 0 {
		info.BitRate = br
	}

	pickedVideo := false
	for _, st := range raw.Streams {
		switch strings.ToLower(st.CodecType) {
		case "video":
			// 音声ファイル等に埋め込まれたカバーアートは動画本編があれば優先度を下げる
			if pickedVideo || (st.Disposition.AttachedPic == 1 && info.VCodec != "") {
				continue
			}
			if st.Disposition.AttachedPic == 1 && info.VCodec == "" {
				info.VCodec = st.CodecName
				info.Width = st.Width
				info.Height = st.Height
				continue
			}
			pickedVideo = true
			info.VCodec = st.CodecName
			info.Width = st.Width
			info.Height = st.Height
			fps := parseFFProbeRate(st.AvgFrameRate)
			if fps <= 0 {
				fps = parseFFProbeRate(st.RFrameRate)
			}
			info.FPS = fps
		case "audio":
			if info.ACodec == "" {
				info.ACodec = st.CodecName
			}
		}
	}
	if !info.HasDuration && info.VCodec == "" && info.ACodec == "" {
		return nil, errors.New("ffprobe から有効なストリーム情報を取得できない")
	}
	return info, nil
}

func formatMediaDuration(sec float64) string {
	if sec < 0 {
		sec = 0
	}
	total := int64(sec + 0.5)
	if total == 0 && sec > 0 {
		total = 0
	}
	h := total / 3600
	m := (total % 3600) / 60
	s := total % 60
	if h > 0 {
		return fmt.Sprintf("%02d:%02d:%02d", h, m, s)
	}
	return fmt.Sprintf("%02d:%02d", m, s)
}

func formatBitRate(bps int64) string {
	if bps <= 0 {
		return ""
	}
	if bps >= 1_000_000 {
		return fmt.Sprintf("%.1f Mbps", float64(bps)/1_000_000)
	}
	return fmt.Sprintf("%.0f kbps", float64(bps)/1_000)
}

func formatVideoFieldValue(info *VideoInfo, field string) (label, val string, ok bool) {
	if info == nil {
		return "", "", false
	}
	switch strings.ToLower(strings.TrimSpace(field)) {
	case "duration":
		if !info.HasDuration {
			return "", "", false
		}
		return "再生時間", formatMediaDuration(info.DurationSec), true
	case "resolution":
		if info.Width <= 0 || info.Height <= 0 {
			return "", "", false
		}
		return "解像度", fmt.Sprintf("%dx%d", info.Width, info.Height), true
	case "vcodec":
		if info.VCodec == "" {
			return "", "", false
		}
		return "映像コーデック", info.VCodec, true
	case "acodec":
		if info.ACodec == "" {
			return "", "", false
		}
		return "音声コーデック", info.ACodec, true
	case "bitrate":
		br := formatBitRate(info.BitRate)
		if br == "" {
			return "", "", false
		}
		return "ビットレート", br, true
	case "fps":
		if info.FPS <= 0 {
			return "", "", false
		}
		if info.FPS == float64(int(info.FPS)) {
			return "フレームレート", fmt.Sprintf("%.0ffps", info.FPS), true
		}
		return "フレームレート", fmt.Sprintf("%.2ffps", info.FPS), true
	case "size":
		if info.Size <= 0 {
			return "", "", false
		}
		return "サイズ", humanSize(info.Size), true
	}
	return "", "", false
}

func formatVideoInfoSummary(info *VideoInfo, fields []string) string {
	if info == nil {
		return ""
	}
	var parts []string
	for _, f := range fields {
		if _, val, ok := formatVideoFieldValue(info, f); ok {
			parts = append(parts, val)
		}
	}
	return strings.Join(parts, " · ")
}

func formatVideoInfoLines(info *VideoInfo, fields []string) []string {
	if info == nil {
		return nil
	}
	var lines []string
	for _, f := range fields {
		if lbl, val, ok := formatVideoFieldValue(info, f); ok {
			lines = append(lines, fmt.Sprintf("%s: %s", lbl, val))
		}
	}
	return lines
}

func mediaCacheKey(path string, size int64, mt time.Time) string {
	return fmt.Sprintf("%s|%d|%d", filepath.ToSlash(path), size, mt.UnixNano())
}

func probeLocalMedia(ctx context.Context, cfg Config, itemKey, fp string, size int64, mt time.Time) (*VideoInfo, error) {
	app := appFromConfig(cfg)
	exe := resolveExternalExe(app.External.FfprobeExe, "ffprobe")
	if exe == "" {
		return nil, errToolMissing
	}
	ck := exe + "|" + mediaCacheKey(fp, size, mt)
	mediaCacheMu.RLock()
	if ent, ok := ffprobeCache[ck]; ok {
		mediaCacheMu.RUnlock()
		if ent.missing {
			return nil, errors.New("cached probe failure")
		}
		return ent.info, nil
	}
	mediaCacheMu.RUnlock()

	probeCtx, cancel := withVideoTimeout(ctx, cfg.App)
	defer cancel()
	cmd := exec.CommandContext(probeCtx, exe,
		"-v", "error",
		"-print_format", "json",
		"-show_format",
		"-show_streams",
		fp,
	)
	var out, errBuf bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	if err := managedRun(cmd); err != nil {
		if probeCtx.Err() != nil {
			return nil, probeCtx.Err()
		}
		mediaCacheMu.Lock()
		ffprobeCache[ck] = ffprobeCacheEntry{missing: true}
		mediaCacheMu.Unlock()
		return nil, fmt.Errorf("ffprobe 失敗: %v", err)
	}
	info, err := parseFFProbeJSON(out.Bytes(), size)
	if err != nil {
		mediaCacheMu.Lock()
		ffprobeCache[ck] = ffprobeCacheEntry{missing: true}
		mediaCacheMu.Unlock()
		return nil, err
	}
	mediaCacheMu.Lock()
	ffprobeCache[ck] = ffprobeCacheEntry{info: info}
	mediaCacheMu.Unlock()
	if itemKey != "" {
		storeCachedMediaDuration(itemKey, info)
	}
	return info, nil
}

func probeRemoteMediaCaps(ctx context.Context, cfg Config, machine string) remoteMediaCaps {
	if machine == "" || cfg.DryRun {
		return remoteMediaCaps{}
	}
	mediaCacheMu.RLock()
	if caps, ok := remoteMediaCapsCache[machine]; ok && caps.checked {
		mediaCacheMu.RUnlock()
		return caps
	}
	mediaCacheMu.RUnlock()

	probeCtx, cancel := withVideoTimeout(ctx, cfg.App)
	defer cancel()
	var out bytes.Buffer
	_, err := mediaSSHRunner(probeCtx, cfg, machine, "command -v ffprobe >/dev/null 2>&1 && echo HAVE_FFPROBE; command -v ffmpeg >/dev/null 2>&1 && echo HAVE_FFMPEG; true", &out)
	if err != nil {
		return remoteMediaCaps{}
	}
	txt := out.String()
	caps := remoteMediaCaps{
		checked: true,
		ffprobe: strings.Contains(txt, "HAVE_FFPROBE"),
		ffmpeg:  strings.Contains(txt, "HAVE_FFMPEG"),
	}
	mediaCacheMu.Lock()
	remoteMediaCapsCache[machine] = caps
	mediaCacheMu.Unlock()
	return caps
}

func probeRemoteMedia(ctx context.Context, cfg Config, itemKey, machine, remotePath string, size int64, mt time.Time) (*VideoInfo, error) {
	caps := probeRemoteMediaCaps(ctx, cfg, machine)
	if !caps.ffprobe {
		return nil, errToolMissing
	}
	ck := "remote:" + machine + "|" + mediaCacheKey(remotePath, size, mt)
	mediaCacheMu.RLock()
	if ent, ok := ffprobeCache[ck]; ok {
		mediaCacheMu.RUnlock()
		if ent.missing {
			return nil, errors.New("cached remote probe failure")
		}
		return ent.info, nil
	}
	mediaCacheMu.RUnlock()

	probeCtx, cancel := withVideoTimeout(ctx, cfg.App)
	defer cancel()
	q := shQuote(remotePath)
	var out bytes.Buffer
	_, err := mediaSSHRunner(probeCtx, cfg, machine, "ffprobe -v error -print_format json -show_format -show_streams -- "+q, &out)
	if err != nil {
		if probeCtx.Err() != nil {
			return nil, probeCtx.Err()
		}
		mediaCacheMu.Lock()
		ffprobeCache[ck] = ffprobeCacheEntry{missing: true}
		mediaCacheMu.Unlock()
		return nil, err
	}
	info, err := parseFFProbeJSON(out.Bytes(), size)
	if err != nil {
		mediaCacheMu.Lock()
		ffprobeCache[ck] = ffprobeCacheEntry{missing: true}
		mediaCacheMu.Unlock()
		return nil, err
	}
	mediaCacheMu.Lock()
	ffprobeCache[ck] = ffprobeCacheEntry{info: info}
	mediaCacheMu.Unlock()
	if itemKey != "" {
		storeCachedMediaDuration(itemKey, info)
	}
	return info, nil
}

// computeVideoSeekSec は [preview] video_frame_at と実動画長から切り出し時刻(秒)を決める。
func computeVideoSeekSec(info *VideoInfo, frameAtSpec string) float64 {
	d, err := parsePositiveDuration(frameAtSpec)
	if err != nil {
		d = 5 * time.Second
	}
	target := d.Seconds()
	if target < 0 {
		target = 0
	}
	if info != nil && info.HasDuration && info.DurationSec > 0 && target >= info.DurationSec {
		return info.DurationSec / 2.0
	}
	return target
}

func videoThumbCachePath(root, itemKey string, size int64, mt time.Time, seekSec float64) string {
	dir := ""
	if root != "" {
		dir = filepath.Join(filepath.FromSlash(root), "state", "video-thumb-cache")
	} else {
		dir = filepath.Join(os.TempDir(), "nyancli-video-thumb-cache")
	}
	raw := fmt.Sprintf("%s|%d|%d|%.3f", itemKey, size, mt.UnixNano(), seekSec)
	sum := sha256.Sum256([]byte(raw))
	return filepath.Join(dir, hex.EncodeToString(sum[:])+".png")
}

var pngMagic = []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}

// videoThumbDisk は動画のサムネイル・タイルのキャッシュ (state/video-thumb-cache) の容量を抑える。
// 上限 ([preview] video_thumb_mb) を超えたら、使っていない古いものから 8 割まで消す (thumb_disk.go と同じ掃除)。
// パスを返してから表示が読むまでの間に消さないよう、直近 10 分に使ったものは消さない。消したものは次に開いたときに作り直す
var videoThumbDisk = &thumbDiskStore{keepNewer: 10 * time.Minute}

// videoThumbCacheHit はキャッシュの置き場所と上限を反映し (初めてなら裏で掃除する)、
// minSize より大きいキャッシュがあれば使った印 (更新日時を今) を付けて true を返す
func videoThumbCacheHit(cfg Config, cachePath string, minSize int64) bool {
	app := appFromConfig(cfg)
	videoThumbDisk.configure(filepath.Dir(cachePath), int64(max(16, app.Preview.VideoThumbMB))<<20)
	fi, err := os.Stat(cachePath)
	if err != nil || fi.Size() <= minSize {
		return false
	}
	now := time.Now()
	_ = os.Chtimes(cachePath, now, now)
	return true
}

func savePNGThumbToCache(cachePath string, data []byte) error {
	if err := writePNGThumbFile(cachePath, data); err != nil {
		return err
	}
	videoThumbDisk.noteWritten(int64(len(data)))
	return nil
}

func writePNGThumbFile(cachePath string, data []byte) error {
	if !bytes.HasPrefix(data, pngMagic) {
		return errors.New("PNG 画像を生成できなかった")
	}
	dir := filepath.Dir(cachePath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "thumb.*.tmp")
	if err != nil {
		return os.WriteFile(cachePath, data, 0o644)
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpPath)
		return err
	}
	return os.Rename(tmpPath, cachePath)
}

func extractLocalVideoFrame(ctx context.Context, cfg Config, itemKey, fp string, size int64, mt time.Time, seekSec float64) (string, error) {
	cachePath := videoThumbCachePath(cfg.Root, itemKey, size, mt, seekSec)
	if videoThumbCacheHit(cfg, cachePath, 8) {
		return cachePath, nil
	}
	app := appFromConfig(cfg)
	exe := resolveExternalExe(app.External.FfmpegExe, "ffmpeg")
	if exe == "" {
		return "", errToolMissing
	}

	runExtract := func(seek float64) ([]byte, error) {
		ffCtx, cancel := withVideoTimeout(ctx, cfg.App)
		defer cancel()
		seekStr := fmt.Sprintf("%.3f", seek)
		cmd := exec.CommandContext(ffCtx, exe,
			"-y",
			"-v", "error",
			"-nostdin",
			"-ss", seekStr,
			"-i", fp,
			"-frames:v", "1",
			"-f", "image2pipe",
			"-vcodec", "png",
			"pipe:1",
		)
		var out, errBuf bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &errBuf
		if err := managedRun(cmd); err != nil {
			if ffCtx.Err() != nil {
				return nil, ffCtx.Err()
			}
			msg := strings.TrimSpace(errBuf.String())
			if msg == "" {
				msg = err.Error()
			}
			return nil, fmt.Errorf("ffmpeg 失敗: %s", msg)
		}
		return out.Bytes(), nil
	}

	data, err := runExtract(seekSec)
	if err != nil {
		return "", err
	}
	// ffprobe が無く 5s 指定で終端を超えた場合など、出力空なら先頭 (0s) を再試行
	if len(data) == 0 && seekSec > 0 {
		if retryData, rErr := runExtract(0); rErr == nil && len(retryData) > 0 {
			data = retryData
		}
	}
	if err := savePNGThumbToCache(cachePath, data); err != nil {
		return "", err
	}
	return cachePath, nil
}

func extractRemoteVideoFrame(ctx context.Context, cfg Config, itemKey, machine, remotePath string, size int64, mt time.Time, seekSec float64) (string, error) {
	cachePath := videoThumbCachePath(cfg.Root, itemKey, size, mt, seekSec)
	if videoThumbCacheHit(cfg, cachePath, 8) {
		return cachePath, nil
	}
	caps := probeRemoteMediaCaps(ctx, cfg, machine)
	if !caps.ffmpeg {
		return "", errToolMissing
	}
	ffCtx, cancel := withVideoTimeout(ctx, cfg.App)
	defer cancel()
	seekStr := fmt.Sprintf("%.3f", seekSec)
	q := shQuote(remotePath)
	remoteCmd := "ffmpeg -y -v error -nostdin -ss " + seekStr + " -i " + q + " -frames:v 1 -f image2pipe -vcodec png pipe:1"
	var out bytes.Buffer
	_, err := mediaSSHRunner(ffCtx, cfg, machine, remoteCmd, &out)
	if err != nil {
		if ffCtx.Err() != nil {
			return "", ffCtx.Err()
		}
		return "", err
	}
	if err := savePNGThumbToCache(cachePath, out.Bytes()); err != nil {
		return "", err
	}
	return cachePath, nil
}

func attachMediaToPreview(ctx context.Context, p *preview, cfg Config, it item, size int64, mt time.Time, remote bool) {
	app := appFromConfig(cfg)
	fields := app.Preview.VideoFields
	if len(fields) == 0 {
		fields = []string{"duration", "resolution", "vcodec", "acodec", "bitrate", "fps"}
	}

	var (
		info *VideoInfo
		err  error
	)
	if remote {
		if !cfg.DryRun {
			info, err = probeRemoteMedia(ctx, cfg, it.key(), it.machine, it.path, size, mt)
		}
	} else {
		info, err = probeLocalMedia(ctx, cfg, it.key(), filepath.FromSlash(it.path), size, mt)
	}
	if ctx.Err() == context.Canceled {
		return
	}

	if err == nil && info != nil {
		p.media = info
		summary := formatVideoInfoSummary(info, fields)
		headType := "動画"
		if isAudioFile(it.name) {
			headType = "音声"
		}
		parts := []string{headType}
		if summary != "" {
			parts = append(parts, summary)
		}
		parts = append(parts, "更新 "+fmtTime(mt))
		p.info = strings.Join(parts, " · ")

		var detail []pline
		for _, ln := range formatVideoInfoLines(info, fields) {
			detail = append(detail, pline{text: ln, style: stPlain})
		}
		p.lines = detail
	}

	if !isVideoFile(it.name) {
		if info != nil {
			p.note = "音声ファイル (Enter で OS のアプリで再生)"
		}
		return
	}

	seekSec := computeVideoSeekSec(info, app.Preview.VideoFrameAt)
	if !cfg.Images {
		p.note = "動画 (--no-images / Kitty 非対応のため静止画フレームは省略。:PlayVideoInPane または Enter で再生)"
		return
	}
	if remote && cfg.DryRun {
		p.note = "[dry-run] リモート動画フレーム抽出を省略"
		return
	}

	var thumbPath string
	var tErr error
	if remote {
		thumbPath, tErr = extractRemoteVideoFrame(ctx, cfg, it.key(), it.machine, it.path, size, mt, seekSec)
	} else {
		thumbPath, tErr = extractLocalVideoFrame(ctx, cfg, it.key(), filepath.FromSlash(it.path), size, mt, seekSec)
	}
	if ctx.Err() == context.Canceled {
		return
	}
	if tErr == nil && thumbPath != "" {
		st := probeImage(thumbPath)
		st.stamp = fmt.Sprintf("vid-%d-%d-%.3f", size, mt.UnixNano(), seekSec)
		p.img = &st
		if tCols, tRows, tEnabled := resolveVideoTileGrid(app.Preview.VideoTiles, false, false); tEnabled {
			attachVideoTileSheetToPreview(ctx, p, cfg, it, size, mt, remote, tCols, tRows)
		}
		p.note = fmt.Sprintf("代表フレーム (%.1fs 地点) — Alt+I で拡大 / P・Alt+Shift+O で別窓再生 / Shift+P でその場再生", seekSec)
		return
	}
	if errors.Is(tErr, errToolMissing) {
		if info != nil {
			p.note = "ffmpeg 未検出のため動画情報のみ表示 (Enter / :PlayVideoInPane で再生)"
		}
		return
	}
	if tErr != nil && info != nil {
		p.note = "代表フレーム抽出失敗 (" + firstLine(tErr.Error()) + ") — Enter で OS 再生"
	}
}

// --- In-Pane Video Playback (PlayVideoInPane / Shift+P) ---

func buildMpvPlaySpec(app *AppConfig, voOverride string, paneCols, cellW int, it item) (exe string, args []string, vo string, err error) {
	if it.kind != itFile || !isVideoFile(it.name) {
		return "", nil, "", fmt.Errorf("動画ファイルではありません: %s", it.name)
	}
	if it.remote() {
		return "", nil, "", errors.New("リモート動画のその場再生には未対応です (C でローカルへコピーするか Enter で取得して開いてください)")
	}
	if it.inZip() {
		return "", nil, "", errors.New("ZIP 内の動画はその場再生できません (C で取り出してから再生してください)")
	}
	if app == nil {
		app = defaultAppConfig()
	}
	exe = resolveExternalExe(app.External.MpvExe, "mpv")
	if exe == "" {
		return "", nil, "", errors.New("mpv が見つかりません ([external] mpv_exe を設定するか PATH に追加してください)")
	}
	// Windows 版 mpv (shinchiro 等) では mpv.exe が GUI サブシステムで標準出力を切り離すため、隣に mpv.com があれば優先する
	if goos() == "windows" && strings.EqualFold(filepath.Ext(exe), ".exe") {
		com := strings.TrimSuffix(exe, filepath.Ext(exe)) + ".com"
		if fi, sErr := os.Stat(com); sErr == nil && !fi.IsDir() {
			exe = com
		}
	}

	vo = strings.ToLower(strings.TrimSpace(voOverride))
	if vo == "" {
		vo = strings.ToLower(strings.TrimSpace(app.External.MpvVO))
	}
	if vo != "kitty" && vo != "tct" && vo != "sixel" {
		vo = "kitty"
	}

	if cellW <= 0 {
		cellW = 10
	}
	if paneCols < 20 {
		paneCols = 80
	}
	pxW := paneCols * cellW
	if pxW < 320 {
		pxW = 320
	}
	if pxW > 1280 {
		pxW = 1280
	}
	pxW = (pxW / 2) * 2 // 偶数丸め

	fp := filepath.FromSlash(it.path)
	switch vo {
	case "tct":
		tctW := min(max(paneCols, 60), 180)
		tctW = (tctW / 2) * 2
		args = []string{
			"--vo=tct",
			"--vf=scale=" + strconv.Itoa(tctW) + ":-2,fps=15",
			"--profile=fast",
			"--really-quiet",
			fp,
		}
	case "sixel":
		args = []string{
			"--vo=sixel",
			"--vf=scale=" + strconv.Itoa(pxW) + ":-2,fps=15",
			"--profile=fast",
			"--really-quiet",
			fp,
		}
	default:
		args = []string{
			"--vo=kitty",
			"--vo-kitty-use-shm=no",
			"--vf=scale=" + strconv.Itoa(pxW) + ":-2,fps=15",
			"--profile=fast",
			"--really-quiet",
			fp,
		}
	}
	return exe, args, vo, nil
}

func (m *model) startPlayVideoInPane(voOverride string) tea.Cmd {
	if guiMode {
		// GUI 版の窓は端末ではないので mpv に明け渡せない。別窓で再生する
		return m.startPlayVideoWindow()
	}
	var it *item
	if m.mode == ModeImageViewer {
		it = m.iv.current()
	} else {
		it = m.current()
	}
	if it == nil {
		m.setStatus("再生する動画ファイルを選択してください", true)
		return nil
	}
	paneW, _ := m.previewSize()
	cellW := 10
	if m.kit != nil && m.kit.cw > 0 {
		cellW = m.kit.cw
	}
	exe, args, vo, err := buildMpvPlaySpec(m.appCfg, voOverride, paneW, cellW, *it)
	if err != nil {
		m.setStatus(err.Error(), true)
		return nil
	}
	if m.cfg.DryRun {
		m.setStatus(fmt.Sprintf("[dry-run] mpv (%s) で再生: %s %s", vo, exe, strings.Join(args, " ")), false)
		return nil
	}

	// Kitty graphics の残像を消去してから端末を mpv へ明け渡す
	if m.kit != nil && m.kit.out != nil {
		m.kit.out.clear()
	}
	itemName := it.name
	cmd := exec.Command(exe, args...)
	return tea.ExecProcess(cmd, func(err error) tea.Msg {
		return videoPlayDoneMsg{name: itemName, vo: vo, err: err}
	})
}

// --- ListDuration (背景キャンセル可能タスク) ---

type listDurationResult struct {
	Mode      string // "ls", "cc", "file"
	OutFile   string
	Report    string
	Durations map[string]string
	Files     int
	Measured  int
	TotalSec  float64
}

func (m *model) startListDuration(modeParam, argPath string) tea.Cmd {
	ap := m.activePane()
	targets := ap.targetItems()
	var roots []item
	if len(targets) == 0 || (len(targets) == 1 && targets[0].kind == itUp) {
		for _, e := range ap.Entries {
			if e.kind != itUp {
				roots = append(roots, e)
			}
		}
	} else {
		roots = targets
	}
	if len(roots) == 0 {
		m.setStatus("計測対象のファイルまたはフォルダがありません", true)
		return nil
	}

	mode := "ls"
	outFile := strings.TrimSpace(argPath)
	pUp := strings.ToUpper(strings.TrimSpace(modeParam))
	switch {
	case pUp == "CC":
		mode = "cc"
	case pUp == "LS" || pUp == "":
		if outFile != "" {
			mode = "file"
		} else {
			mode = "ls"
		}
	default:
		// ListDuration_ファイル名 互換
		mode = "file"
		outFile = strings.TrimSpace(modeParam)
	}
	if mode == "file" && outFile != "" && !filepath.IsAbs(outFile) && ap.Kind == ProvLocal && ap.Dir != "" {
		outFile = filepath.Join(filepath.FromSlash(ap.Dir), filepath.FromSlash(outFile))
	}

	cfg := m.cfg
	baseDir := ap.Dir
	hasLocal := false
	for _, r := range roots {
		if !r.remote() && !r.inZip() {
			hasLocal = true
			break
		}
	}
	if hasLocal && resolveExternalExe(appFromConfig(cfg).External.FfprobeExe, "ffprobe") == "" {
		m.setStatus("ffprobe が見つかりません ([external] ffprobe_exe または PATH を確認してください)", true)
		return nil
	}

	if cfg.DryRun {
		m.setStatus(fmt.Sprintf("[dry-run] 再生時間一覧を計測 (%d 項目, 出力=%s)", len(roots), mode), false)
		return nil
	}

	m.tasks.Submit("DUR", fmt.Sprintf("再生時間一覧 (%d項目)", len(roots)), baseDir, outFile, false,
		func(ctx context.Context, upd func(func(*TaskProgress)), _ func(ConflictPrompt) ConflictChoice) (string, any, error) {
			files, err := collectDurationTargets(ctx, roots)
			if err != nil {
				return "", nil, err
			}
			upd(func(tp *TaskProgress) {
				tp.TotalFiles = len(files)
			})
			var (
				rows     []string
				totalSec float64
				measured int
				durs     = make(map[string]string, len(files))
			)
			for i, it := range files {
				if err := ctx.Err(); err != nil {
					return "", nil, err
				}
				var (
					info *VideoInfo
					pErr error
				)
				if it.remote() {
					info, pErr = probeRemoteMedia(ctx, cfg, it.key(), it.machine, it.path, it.size, it.mtime)
				} else if !it.inZip() {
					info, pErr = probeLocalMedia(ctx, cfg, it.key(), filepath.FromSlash(it.path), it.size, it.mtime)
				}
				durLbl := "--:--"
				if pErr == nil && info != nil && info.HasDuration {
					durLbl = formatMediaDuration(info.DurationSec)
					durs[it.key()] = durLbl
					totalSec += info.DurationSec
					measured++
				}
				disp := it.name
				if baseDir != "" && strings.HasPrefix(it.path, strings.TrimRight(baseDir, "/")+"/") {
					disp = strings.TrimPrefix(it.path, strings.TrimRight(baseDir, "/")+"/")
				}
				rows = append(rows, fmt.Sprintf("%8s  %s", durLbl, disp))
				upd(func(tp *TaskProgress) {
					tp.DoneFiles = i + 1
				})
			}

			header := fmt.Sprintf("# 再生時間一覧 (%s)", baseDir)
			footer := fmt.Sprintf("合計再生時間: %s (%d 件計測 / 全 %d 件)", formatMediaDuration(totalSec), measured, len(files))
			reportLines := append([]string{header, strings.Repeat("-", 48)}, rows...)
			reportLines = append(reportLines, strings.Repeat("-", 48), footer)
			report := strings.Join(reportLines, "\n") + "\n"

			res := listDurationResult{
				Mode:      mode,
				OutFile:   outFile,
				Report:    report,
				Durations: durs,
				Files:     len(files),
				Measured:  measured,
				TotalSec:  totalSec,
			}
			opLog := fmt.Sprintf("ListDuration: %s", footer)
			return opLog, res, nil
		})
	m.setStatus("再生時間をバックグラウンドで計測中 (Esc -> TaskMan で状態/停止)...", false)
	return m.tasks.waitEventCmd()
}

func collectDurationTargets(ctx context.Context, roots []item) ([]item, error) {
	var out []item
	seen := map[string]bool{}
	addFile := func(it item) {
		k := it.key()
		if seen[k] {
			return
		}
		seen[k] = true
		out = append(out, it)
	}
	for _, r := range roots {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if r.kind == itUp {
			continue
		}
		if r.kind == itFile {
			if isMediaFile(r.name) || len(roots) == 1 {
				addFile(r)
			}
			continue
		}
		if r.kind == itDir && !r.remote() && !r.inZip() && r.path != "" {
			rootOS := filepath.FromSlash(r.path)
			err := filepath.WalkDir(rootOS, func(path string, d fs.DirEntry, err error) error {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if err != nil || d.IsDir() {
					return nil
				}
				if !isMediaFile(d.Name()) {
					return nil
				}
				fi, sErr := d.Info()
				if sErr != nil {
					return nil
				}
				addFile(item{
					name:    d.Name(),
					machine: "local",
					path:    filepath.ToSlash(path),
					kind:    itFile,
					size:    fi.Size(),
					mtime:   fi.ModTime(),
					hasStat: true,
				})
				return nil
			})
			if err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

func (m *model) finishListDuration(res listDurationResult) tea.Cmd {
	if m.mediaDurations == nil {
		m.mediaDurations = map[string]string{}
	}
	for k, d := range res.Durations {
		m.mediaDurations[k] = d
	}
	switch res.Mode {
	case "cc":
		if err := copyToClipboard(res.Report); err != nil {
			m.setStatus("クリップボードコピー失敗: "+err.Error(), true)
			return nil
		}
		m.setStatus(fmt.Sprintf("再生時間一覧をクリップボードにコピー (%s, %d件)", formatMediaDuration(res.TotalSec), res.Measured), false)
		return nil
	case "file":
		if res.OutFile == "" {
			m.setStatus("保存先ファイル名が空です", true)
			return nil
		}
		if err := writeAtomicTextFile(res.OutFile, res.Report); err != nil {
			m.setStatus("再生時間一覧の保存失敗: "+err.Error(), true)
			return nil
		}
		m.setStatus("再生時間一覧を保存した: "+filepath.ToSlash(res.OutFile), false)
		return m.reloadAll()
	default:
		lines := strings.Split(strings.TrimRight(res.Report, "\n"), "\n")
		m.tv = textViewerState{
			Item:       item{name: "ListDuration 結果", machine: "local", kind: itFile},
			Lines:      lines,
			Enc:        "UTF-8",
			ShowLineNo: true,
			WordWrap:   true,
			MatchIdx:   -1,
		}
		m.setMode(ModeTextViewer)
		m.setStatus(fmt.Sprintf("再生時間一覧: 合計 %s (%d/%d 件)", formatMediaDuration(res.TotalSec), res.Measured, res.Files), false)
		return nil
	}
}
