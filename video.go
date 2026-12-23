package main

// 動画のコマタイルシート (3x2 / 4x3) 生成・合成、および mpv 別窓再生 (PlayVideo)

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/color"
	_ "image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"golang.org/x/image/draw"
)

// resolveVideoTileGrid は [preview].video_tiles 設定と表示状況からタイル格子 (列×行) と有効/無効を返す
func resolveVideoTileGrid(spec string, widePreview, inViewer bool) (cols, rows int, enabled bool) {
	s := strings.ToLower(strings.TrimSpace(spec))
	switch s {
	case "", "auto":
		if inViewer || widePreview {
			return 4, 3, true
		}
		return 3, 2, true
	case "off", "none", "0", "1x1":
		return 1, 1, false
	case "3x2":
		return 3, 2, true
	case "4x3":
		return 4, 3, true
	case "2x2":
		return 2, 2, true
	}
	if parts := strings.SplitN(s, "x", 2); len(parts) == 2 {
		c, err1 := strconv.Atoi(strings.TrimSpace(parts[0]))
		r, err2 := strconv.Atoi(strings.TrimSpace(parts[1]))
		if err1 == nil && err2 == nil && c >= 1 && r >= 1 {
			if c > 6 {
				c = 6
			}
			if r > 6 {
				r = 6
			}
			if c*r <= 1 {
				return 1, 1, false
			}
			return c, r, true
		}
	}
	if inViewer || widePreview {
		return 4, 3, true
	}
	return 3, 2, true
}

func videoTileGridKey(cols, rows int) string {
	return fmt.Sprintf("%dx%d", cols, rows)
}

// computeVideoTileTimestamps は動画長から count 枚の等間隔切り出し時刻 (秒) を決める。
// 短時間動画では長さに収まる位置に割り振り、長さ不明時は安全な代表位置リストを返す
func computeVideoTileTimestamps(info *VideoInfo, count int) []float64 {
	if count <= 0 {
		return nil
	}
	if info != nil && info.HasDuration && info.DurationSec > 0 {
		dur := info.DurationSec
		out := make([]float64, 0, count)
		maxSeek := dur - 0.05
		if maxSeek <= 0 {
			maxSeek = dur * 0.8
		}
		for i := 0; i < count; i++ {
			t := dur * float64(i+1) / float64(count+1)
			if t > maxSeek {
				t = maxSeek
			}
			if t < 0 {
				t = 0
			}
			out = append(out, t)
		}
		return out
	}
	// ffprobe 不在・長さ不明時: 先頭から安全に取得を試みるフォールバック時刻
	fallback := []float64{0, 1, 2, 5, 10, 20, 30, 45, 60, 90, 120, 180}
	out := make([]float64, 0, count)
	for i := 0; i < count; i++ {
		if i < len(fallback) {
			out = append(out, fallback[i])
		} else {
			out = append(out, float64((i-len(fallback)+4)*60))
		}
	}
	return out
}

func videoTileCachePath(root, itemKey string, size int64, mt time.Time, cols, rows int, ts []float64) string {
	var b strings.Builder
	fmt.Fprintf(&b, "tiles|%s|%d|%d|%dx%d", itemKey, size, mt.UnixNano(), cols, rows)
	for _, t := range ts {
		fmt.Fprintf(&b, "|%.3f", t)
	}
	sum := sha256.Sum256([]byte(b.String()))
	dir := filepath.Join(filepath.FromSlash(root), "state", "video-thumb-cache")
	return filepath.Join(dir, fmt.Sprintf("%s_%dx%d_tiles.png", hex.EncodeToString(sum[:16]), cols, rows))
}

func runSingleFFmpegFrameBytes(ctx context.Context, app *AppConfig, ffmpegExe, localPath string, seekSec float64) ([]byte, error) {
	fctx, cancel := withVideoTimeout(ctx, app)
	defer cancel()
	args := []string{
		"-hide_banner", "-loglevel", "error", "-nostdin",
		"-ss", fmt.Sprintf("%.3f", max(0.0, seekSec)),
		"-i", localPath,
		"-frames:v", "1",
		"-vf", "scale='min(480,iw)':-2",
		"-f", "image2pipe", "-vcodec", "png", "pipe:1",
	}
	cmd := exec.CommandContext(fctx, ffmpegExe, args...)
	var out, errBuf bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	if err := managedRun(cmd); err != nil {
		if fctx.Err() != nil {
			return nil, fctx.Err()
		}
		return nil, fmt.Errorf("ffmpeg: %w (%s)", err, firstLine(errBuf.String()))
	}
	if out.Len() == 0 {
		return nil, errors.New("empty ffmpeg frame")
	}
	return out.Bytes(), nil
}

// composeVideoTileSheetPNG は切り出した複数フレーム画像を cols×rows の 1 枚の PNG へ合成する
func composeVideoTileSheetPNG(frames []image.Image, cols, rows int) ([]byte, error) {
	if cols < 1 || rows < 1 {
		return nil, errors.New("invalid tile grid")
	}
	var first image.Image
	for _, img := range frames {
		if img != nil {
			first = img
			break
		}
	}
	if first == nil {
		return nil, errors.New("合成できる動画フレームがありません")
	}
	fb := first.Bounds()
	fw, fh := fb.Dx(), fb.Dy()
	if fw <= 0 || fh <= 0 {
		return nil, errors.New("フレームサイズが 0 です")
	}

	// 1 枚の合計サイズが見やすくかつ軽量になるようセル幅を決める (最大幅 ~1280px 目標)
	cellW := fw
	maxSheetW := 1280
	gap := 4
	if cellW*cols+gap*(cols+1) > maxSheetW {
		cellW = max(120, (maxSheetW-gap*(cols+1))/cols)
	}
	cellH := max(68, int(float64(fh)*float64(cellW)/float64(fw)+0.5))

	sheetW := cols*cellW + (cols+1)*gap
	sheetH := rows*cellH + (rows+1)*gap
	canvas := image.NewRGBA(image.Rect(0, 0, sheetW, sheetH))
	bg := color.RGBA{R: 18, G: 20, B: 26, A: 255}
	emptyCell := color.RGBA{R: 32, G: 36, B: 46, A: 255}
	borderCol := color.RGBA{R: 70, G: 76, B: 92, A: 255}
	draw.Draw(canvas, canvas.Bounds(), image.NewUniform(bg), image.Point{}, draw.Src)

	total := cols * rows
	for i := 0; i < total; i++ {
		c := i % cols
		r := i / cols
		x0 := gap + c*(cellW+gap)
		y0 := gap + r*(cellH+gap)
		dst := image.Rect(x0, y0, x0+cellW, y0+cellH)

		var img image.Image
		if i < len(frames) {
			img = frames[i]
		}
		if img == nil {
			draw.Draw(canvas, dst, image.NewUniform(emptyCell), image.Point{}, draw.Src)
			continue
		}
		draw.Draw(canvas, image.Rect(x0-1, y0-1, x0+cellW+1, y0+cellH+1), image.NewUniform(borderCol), image.Point{}, draw.Src)
		ib := img.Bounds()
		if ib.Dx() == cellW && ib.Dy() == cellH {
			draw.Draw(canvas, dst, img, ib.Min, draw.Src)
		} else {
			draw.BiLinear.Scale(canvas, dst, img, ib, draw.Src, nil)
		}
	}
	return encodeRGB(canvas), nil
}

// extractLocalVideoTileSheet はローカル動画から cols×rows コマの合成タイルシート PNG を作成・キャッシュする
func extractLocalVideoTileSheet(ctx context.Context, cfg Config, itemKey, fp string, info *VideoInfo, size int64, mt time.Time, cols, rows int) (string, error) {
	app := appFromConfig(cfg)
	ffmpegExe := resolveExternalExe(app.External.FfmpegExe, "ffmpeg")
	if ffmpegExe == "" {
		return "", errToolMissing
	}
	count := cols * rows
	timestamps := computeVideoTileTimestamps(info, count)
	if len(timestamps) == 0 {
		return "", errors.New("タイル数 0")
	}
	cachePath := videoTileCachePath(cfg.Root, itemKey, size, mt, cols, rows, timestamps)
	if videoThumbCacheHit(cfg, cachePath, 0) {
		return cachePath, nil
	}

	sctx, cancel := withVideoTimeout(ctx, cfg.App)
	defer cancel()

	// 先頭フレーム (t0) をまず試し、全く取れなければ終了する
	frames := make([]image.Image, len(timestamps))
	var firstErr error
	var mu sync.Mutex
	sem := make(chan struct{}, 2)
	var wg sync.WaitGroup
	for i, ts := range timestamps {
		if sctx.Err() != nil {
			break
		}
		wg.Add(1)
		go func(idx int, seek float64) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-sctx.Done():
				return
			}
			defer func() { <-sem }()

			raw, err := runSingleFFmpegFrameBytes(sctx, app, ffmpegExe, fp, seek)
			if err != nil {
				// 高時刻が EOF で失敗し、かつ長さが取れていない場合は 0s にフォールバックしない (空コマとして扱う)
				mu.Lock()
				if firstErr == nil {
					firstErr = err
				}
				mu.Unlock()
				return
			}
			img, _, err := image.Decode(bytes.NewReader(raw))
			if err != nil {
				return
			}
			mu.Lock()
			frames[idx] = img
			mu.Unlock()
		}(i, ts)
	}
	wg.Wait()
	if sctx.Err() != nil {
		return "", sctx.Err()
	}

	hasAny := false
	for _, f := range frames {
		if f != nil {
			hasAny = true
			break
		}
	}
	if !hasAny {
		// 長さ誤認識などで全コマが空なら 0 秒だけ再試行する
		if raw0, err0 := runSingleFFmpegFrameBytes(sctx, app, ffmpegExe, fp, 0); err0 == nil {
			if img0, _, dErr := image.Decode(bytes.NewReader(raw0)); dErr == nil {
				frames[0] = img0
				hasAny = true
			}
		}
	}
	if !hasAny {
		if sctx.Err() != nil {
			return "", sctx.Err()
		}
		if firstErr != nil {
			return "", firstErr
		}
		return "", errors.New("動画フレームを 1 枚も切り出せませんでした")
	}

	sheetPNG, err := composeVideoTileSheetPNG(frames, cols, rows)
	if err != nil {
		return "", err
	}
	if err := savePNGThumbToCache(cachePath, sheetPNG); err != nil {
		return "", err
	}
	return cachePath, nil
}

// extractRemoteVideoTileSheet はリモート動画から cols×rows コマの合成タイルシート PNG を作成・キャッシュする
func extractRemoteVideoTileSheet(ctx context.Context, cfg Config, itemKey, machine, remotePath string, info *VideoInfo, size int64, mt time.Time, cols, rows int) (string, error) {
	if cfg.DryRun || cfg.SSH == "" {
		return "", errToolMissing
	}
	caps := probeRemoteMediaCaps(ctx, cfg, machine)
	if !caps.ffmpeg {
		return "", errToolMissing
	}
	timestamps := computeVideoTileTimestamps(info, cols*rows)
	cachePath := videoTileCachePath(cfg.Root, itemKey, size, mt, cols, rows, timestamps)
	if videoThumbCacheHit(cfg, cachePath, 0) {
		return cachePath, nil
	}

	sctx, cancel := withVideoTimeout(ctx, cfg.App)
	defer cancel()
	frames := make([]image.Image, len(timestamps))
	for i, ts := range timestamps {
		if sctx.Err() != nil {
			break
		}
		tmpSingle, err := extractRemoteVideoFrame(sctx, cfg, fmt.Sprintf("%s#%d", itemKey, i), machine, remotePath, size, mt, ts)
		if err != nil || tmpSingle == "" {
			continue
		}
		raw, err := os.ReadFile(tmpSingle)
		if err != nil {
			continue
		}
		if img, _, err := image.Decode(bytes.NewReader(raw)); err == nil {
			frames[i] = img
		}
	}
	if ctx.Err() == context.Canceled {
		return "", ctx.Err()
	}
	sheetPNG, err := composeVideoTileSheetPNG(frames, cols, rows)
	if err != nil {
		return "", err
	}
	if err := savePNGThumbToCache(cachePath, sheetPNG); err != nil {
		return "", err
	}
	return cachePath, nil
}

// attachVideoTileSheetToPreview は preview に cols×rows の動画コマタイル画像を付与する
func attachVideoTileSheetToPreview(ctx context.Context, p *preview, cfg Config, it item, size int64, mt time.Time, remote bool, cols, rows int) {
	if p == nil || cols*rows <= 1 || !cfg.Images {
		return
	}
	var (
		sheetPath string
		err       error
	)
	if remote {
		if cfg.DryRun {
			return
		}
		sheetPath, err = extractRemoteVideoTileSheet(ctx, cfg, it.key(), it.machine, it.path, p.media, size, mt, cols, rows)
	} else {
		sheetPath, err = extractLocalVideoTileSheet(ctx, cfg, it.key(), filepath.FromSlash(it.path), p.media, size, mt, cols, rows)
	}
	if ctx.Err() == context.Canceled || err != nil || sheetPath == "" {
		return
	}
	st := probeImage(sheetPath)
	st.stamp = fmt.Sprintf("vidtile-%d-%d-%dx%d", size, mt.UnixNano(), cols, rows)
	if p.vidTiles == nil {
		p.vidTiles = make(map[string]*imgSrc)
	}
	p.vidTiles[videoTileGridKey(cols, rows)] = &st
}

// videoTileMsg は非同期に生成した別サイズ動画タイルシートの結果を届ける
type videoTileMsg struct {
	key     string
	gridKey string
	img     *imgSrc
	err     string
}

func (m *model) startLoadVideoTileSheet(it item, cols, rows int) tea.Cmd {
	if !m.cfg.Images || !isVideoFile(it.name) || cols*rows <= 1 {
		return nil
	}
	key := it.key()
	gkey := videoTileGridKey(cols, rows)
	if m.vidTileLoading == nil {
		m.vidTileLoading = make(map[string]bool)
	}
	loadID := key + "|" + gkey
	if m.vidTileLoading[loadID] {
		return nil
	}
	m.vidTileLoading[loadID] = true

	if m.vidTileCancel != nil {
		m.vidTileCancel()
		m.vidTileCancel = nil
	}
	parentCtx, cancel := context.WithCancel(context.Background())
	m.vidTileCancel = cancel
	m.vidTileKey = key

	var existingMedia *VideoInfo
	if pv := m.previews[key]; pv != nil {
		existingMedia = pv.media
	}
	cfg := m.cfg
	itCopy := it
	return func() tea.Msg {
		ctx, tcancel := withVideoTimeout(parentCtx, cfg.App)
		defer tcancel()
		var (
			sheetPath string
			err       error
		)
		if itCopy.remote() {
			sheetPath, err = extractRemoteVideoTileSheet(ctx, cfg, key, itCopy.machine, itCopy.path, existingMedia, itCopy.size, itCopy.mtime, cols, rows)
		} else {
			fp := filepath.FromSlash(itCopy.path)
			size, mt := itCopy.size, itCopy.mtime
			if size == 0 || mt.IsZero() {
				if fi, stErr := os.Stat(fp); stErr == nil {
					size, mt = fi.Size(), fi.ModTime()
				}
			}
			sheetPath, err = extractLocalVideoTileSheet(ctx, cfg, key, fp, existingMedia, size, mt, cols, rows)
		}
		if err != nil {
			return videoTileMsg{key: key, gridKey: gkey, err: firstLine(err.Error())}
		}
		st := probeImage(sheetPath)
		st.stamp = fmt.Sprintf("vidtile-%s-%dx%d", key, cols, rows)
		return videoTileMsg{key: key, gridKey: gkey, img: &st}
	}
}

// --- 別窓での mpv 動画再生 (PlayVideo) ---

// buildExternalMpvSpec は別窓 mpv 再生のコマンド・引数を組み立てる。
// mpv が見つからない場合は fallbackOS=true を返し、OS の既定アプリ起動へフォールバックできるようにする
func buildExternalMpvSpec(app *AppConfig, it item) (exe string, args []string, fallbackOS bool, err error) {
	if it.kind != itFile || !isVideoFile(it.name) {
		return "", nil, false, errors.New("動画ファイルではありません")
	}
	if it.remote() {
		return "", nil, false, errors.New("リモート動画の別窓再生は未対応です (手元にコピーしてから再生してください)")
	}
	if it.inZip() {
		return "", nil, false, errors.New("アーカイブ内の動画はそのまま再生できません (展開してから再生してください)")
	}
	configured := ""
	if app != nil {
		configured = app.External.MpvExe
	}
	exe = resolveExternalExe(configured, "mpv")
	if exe == "" {
		return "", nil, true, nil
	}
	fp := filepath.FromSlash(it.path)
	args = []string{"--force-window=yes", "--", fp}
	return exe, args, false, nil
}

type playVideoWindowMsg struct {
	name string
	err  error
}

func (m *model) startPlayVideoWindow() tea.Cmd {
	var it *item
	switch m.mode {
	case ModeImageViewer:
		it = m.iv.current()
	default:
		it = m.activePane().currentItem()
	}
	if it == nil {
		m.setStatus("項目が選択されていません", true)
		return nil
	}
	exe, args, fallbackOS, err := buildExternalMpvSpec(m.appConfig(), *it)
	if err != nil {
		m.setStatus(err.Error(), true)
		return nil
	}
	if fallbackOS {
		if it.machine == "local" && m.cfg.DryRun {
			m.setStatus("[dry-run] mpv 未検出のため OS 既定アプリで開く予定: "+it.name, false)
			return nil
		}
		m.setStatus("mpv 未検出のため OS のアプリで開きます: "+it.name, false)
		return m.startOpenOS(*it, false)
	}
	if m.cfg.DryRun {
		m.setStatus(fmt.Sprintf("[dry-run] 別窓で再生: %s %s", filepath.Base(exe), it.name), false)
		return nil
	}
	name := it.name
	m.setStatus("mpv で別窓再生を起動: "+name, false)
	return func() tea.Msg {
		cmd := exec.Command(exe, args...)
		detachGUI(cmd)
		if err := cmd.Start(); err != nil {
			return playVideoWindowMsg{name: name, err: fmt.Errorf("mpv 起動失敗: %w", err)}
		}
		go func() { _ = cmd.Wait() }()
		return playVideoWindowMsg{name: name}
	}
}
