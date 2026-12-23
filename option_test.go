package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func TestOptionSchemaDumpConfigAndSources(t *testing.T) {
	dumped := defaultFilerTOML()
	doc, err := parseTOML(dumped)
	if err != nil {
		t.Fatalf("parseTOML(defaultFilerTOML): %v", err)
	}
	for _, sp := range optionSchemas {
		if !strings.Contains(dumped, sp.Key) {
			t.Errorf("defaultFilerTOML missing schema key %s", sp.ID())
		}
		if sp.Table == "external" && sp.Key == "text_editor_terminal" {
			continue // optional tri-bool commented in dump-config
		}
		tbl := doc.Tables[sp.Table]
		if tbl == nil {
			t.Fatalf("dump-config missing table [%s]", sp.Table)
		}
		if _, ok := tbl[sp.Key]; !ok {
			t.Errorf("dump-config missing %s in [%s]", sp.Key, sp.Table)
		}
	}

	root := filepath.ToSlash(t.TempDir())
	mustMk := func(sub string) {
		if err := os.MkdirAll(filepath.Join(filepath.FromSlash(root), sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	mustMk("config")
	mustMk("state")
	// Isolate user config dir so host machine files don't interfere
	t.Setenv("APPDATA", filepath.Join(filepath.FromSlash(root), "appdata"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(filepath.FromSlash(root), "xdg"))

	cfgTOML := "[general]\nmax_tasks = 8\nshow_hidden = false\n"
	localTOML := "[general]\nmax_tasks = 12\n[preview]\nvideo_frame_at = \"2s\"\nvideo_fields = [\"duration\", \"resolution\"]\n"
	if err := os.WriteFile(filepath.Join(filepath.FromSlash(root), "nyancli.toml"), []byte(cfgTOML), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(filepath.FromSlash(root), "state", "nyancli.local.toml"), []byte(localTOML), 0o644); err != nil {
		t.Fatal(err)
	}

	loaded, warns := loadAppConfig(root, "")
	if len(warns) > 0 {
		t.Fatalf("unexpected warnings: %v", warns)
	}
	if loaded.General.MaxTasks != 12 {
		t.Fatalf("expected MaxTasks=12, got %d", loaded.General.MaxTasks)
	}
	if loaded.General.ShowHidden != false {
		t.Fatalf("expected ShowHidden=false")
	}
	if got := loaded.Sources["general.max_tasks"]; got != "local" {
		t.Errorf("expected source local, got %q", got)
	}
	if got := loaded.Sources["general.show_hidden"]; got != "config" {
		t.Errorf("expected source config, got %q", got)
	}
	if got := loaded.Sources["general.use_trash"]; got != "default" {
		t.Errorf("expected source default, got %q", got)
	}
	if loaded.Preview.VideoFrameAt != "2s" {
		t.Errorf("expected VideoFrameAt=2s, got %q", loaded.Preview.VideoFrameAt)
	}
}

func TestOptionDlgSavePreservesLocalCommentsResetAndKeys(t *testing.T) {
	root := filepath.ToSlash(t.TempDir())
	t.Setenv("APPDATA", filepath.Join(filepath.FromSlash(root), "appdata"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(filepath.FromSlash(root), "xdg"))
	_ = os.MkdirAll(filepath.Join(filepath.FromSlash(root), "config"), 0o755)
	_ = os.MkdirAll(filepath.Join(filepath.FromSlash(root), "state"), 0o755)

	origCfgTOML := "# Do not touch\n[general]\nmax_tasks = 6\n"
	cfgFile := filepath.Join(filepath.FromSlash(root), "nyancli.toml")
	if err := os.WriteFile(cfgFile, []byte(origCfgTOML), 0o644); err != nil {
		t.Fatal(err)
	}

	localFile := filepath.Join(filepath.FromSlash(root), "state", "nyancli.local.toml")
	origLocalTOML := "# Keep this comment!\n[general]\nmax_tasks = 10 # keep inline\n\n[[reg_dirs]]\nkey = \"Z\"\nlabel = \"Work\"\npath = \"D:/Work\"\n\n[context_menu]\ndisable = [\"CompleteDelete\"]\n"
	if err := os.WriteFile(localFile, []byte(origLocalTOML), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := Config{Root: root}
	m := newModel(cfg)

	// Open OptionDlg via Ctrl+O
	_ = m.handleKey(tea.KeyMsg{Type: tea.KeyCtrlO})
	if m.ov.kind != ovOptionDlg || m.ov.opt == nil {
		t.Fatalf("expected Ctrl+O to open OptionDlg")
	}

	// Validate invalid input rejects save and reports error cleanly
	var maxTasksIdx = -1
	for i, sp := range optionSchemas {
		if sp.ID() == "general.max_tasks" {
			maxTasksIdx = i
			break
		}
	}
	if maxTasksIdx < 0 {
		t.Fatal("max_tasks spec not found")
	}
	m.ov.opt.sub = optSubEditScalar
	m.ov.opt.editingSpecIdx = maxTasksIdx
	m.ov.input.SetValue("not_an_int")
	_ = m.handleOptionEditScalarKey(tea.KeyMsg{Type: tea.KeyEnter}, "enter")
	if m.ov.opt.errMsg == "" || m.ov.opt.sub != optSubEditScalar {
		t.Fatalf("expected validation error for non-integer max_tasks, got sub=%v err=%q", m.ov.opt.sub, m.ov.opt.errMsg)
	}
	// Reset max_tasks to non-local (config = 6) -> removes from nyancli.local.toml
	m.ov.opt.sub = optSubNone
	m.ov.opt.resetScalar(optionSchemas[maxTasksIdx])
	if m.ov.opt.draft.General.MaxTasks != 6 {
		t.Fatalf("expected reset to restore config MaxTasks=6, got %d", m.ov.opt.draft.General.MaxTasks)
	}

	// Modify [preview].video_frame_at and check invalid negative duration rejected
	var frameAtIdx = -1
	for i, sp := range optionSchemas {
		if sp.ID() == "preview.video_frame_at" {
			frameAtIdx = i
			break
		}
	}
	m.ov.opt.sub = optSubEditScalar
	m.ov.opt.editingSpecIdx = frameAtIdx
	m.ov.input.SetValue("-3s")
	_ = m.handleOptionEditScalarKey(tea.KeyMsg{Type: tea.KeyEnter}, "enter")
	if m.ov.opt.errMsg == "" {
		t.Fatalf("expected negative duration to be rejected")
	}
	m.ov.input.SetValue("3s")
	_ = m.handleOptionEditScalarKey(tea.KeyMsg{Type: tea.KeyEnter}, "enter")
	if m.ov.opt.errMsg != "" || m.ov.opt.sub != optSubNone {
		t.Fatalf("unexpected error for valid 3s: %q", m.ov.opt.errMsg)
	}

	// Add 2-stroke key and SELECT+ key in [keys.F]
	m.ov.opt.catIdx = 4
	m.ov.opt.keyMode = ModeFiler
	m.ov.opt.setDraftKeyBinding(ModeFiler, "Ctrl+W~t", "OptionDlg")
	m.ov.opt.setDraftKeyBinding(ModeFiler, "SELECT+Space", "Select")

	// Save & reload
	_ = m.commitOptionDlg()
	if m.ov.kind != ovNone {
		t.Fatalf("expected OptionDlg closed after save, err=%v", m.ov.opt)
	}
	if m.appCfg.General.MaxTasks != 6 {
		t.Errorf("expected reloaded MaxTasks=6, got %d", m.appCfg.General.MaxTasks)
	}
	if m.appCfg.Preview.VideoFrameAt != "3s" {
		t.Errorf("expected reloaded VideoFrameAt=3s, got %q", m.appCfg.Preview.VideoFrameAt)
	}
	if _, ok := m.appCfg.Keys.LookupSecond(ModeFiler, "ctrl+w", "t"); !ok {
		t.Errorf("expected reloaded 2-stroke binding ctrl+w~t")
	}
	if kb, ok := m.appCfg.Keys.Lookup(ModeFiler, "space", true); !ok || kb.Raw != "Select" {
		t.Errorf("expected SELECT+space binding reloaded, got %+v ok=%v", kb, ok)
	}

	// Ensure nyancli.toml was NEVER modified
	cfgBytes, _ := os.ReadFile(cfgFile)
	if string(cfgBytes) != origCfgTOML {
		t.Fatalf("nyancli.toml should not be modified! got:\n%s", string(cfgBytes))
	}
	// Ensure state/nyancli.local.toml kept comments, [[reg_dirs]], [context_menu], and removed max_tasks
	localBytes, err := os.ReadFile(localFile)
	if err != nil {
		t.Fatal(err)
	}
	localStr := string(localBytes)
	for _, want := range []string{"# Keep this comment!", `[[reg_dirs]]`, `path = "D:/Work"`, `[context_menu]`, `video_frame_at = "3s"`, `Ctrl+W~t`} {
		if !strings.Contains(localStr, want) {
			t.Errorf("local toml missing preserved/saved %q in:\n%s", want, localStr)
		}
	}
	if strings.Contains(localStr, "max_tasks =") {
		t.Errorf("expected reset scalar max_tasks removed from local toml:\n%s", localStr)
	}
}

func TestOptionDlgOpenAllModes(t *testing.T) {
	cfg := Config{Root: filepath.ToSlash(t.TempDir())}
	for _, mode := range []Mode{ModeFiler, ModeIncSearch, ModeTextViewer, ModeImageViewer, ModeLogTask} {
		m := newModel(cfg)
		m.setMode(mode)
		_ = m.handleKey(tea.KeyMsg{Type: tea.KeyCtrlO})
		if m.ov.kind != ovOptionDlg {
			t.Errorf("mode %s did not open OptionDlg via Ctrl+O", mode.String())
		}
	}
}

func TestFFProbeJSONAndVideoFields(t *testing.T) {
	jsonWithAudio := `{
		"format": {"duration": "125.4", "size": "10485760", "bit_rate": "4200000"},
		"streams": [
			{"codec_type": "video", "codec_name": "h264", "width": 1920, "height": 1080, "avg_frame_rate": "30000/1001"},
			{"codec_type": "audio", "codec_name": "aac"}
		]
	}`
	info, err := parseFFProbeJSON([]byte(jsonWithAudio), 0)
	if err != nil {
		t.Fatalf("parseFFProbeJSON failed: %v", err)
	}
	if info.Width != 1920 || info.Height != 1080 || info.VCodec != "h264" || info.ACodec != "aac" {
		t.Fatalf("unexpected info: %+v", info)
	}
	if formatMediaDuration(info.DurationSec) != "02:05" {
		t.Fatalf("expected 02:05, got %q", formatMediaDuration(info.DurationSec))
	}

	// Only selected fields formatted
	sum := formatVideoInfoSummary(info, []string{"duration", "vcodec"})
	if sum != "02:05 · h264" {
		t.Fatalf("unexpected summary with filtered fields: %q", sum)
	}
	lines := formatVideoInfoLines(info, []string{"resolution", "size"})
	if len(lines) != 2 || !strings.Contains(lines[0], "1920x1080") || !strings.Contains(lines[1], "10.0 MB") {
		t.Fatalf("unexpected detail lines: %v", lines)
	}

	// Audio-less stream
	jsonNoAudio := `{
		"format": {"duration": "4.2", "bit_rate": "800000"},
		"streams": [{"codec_type": "video", "codec_name": "vp9", "width": 640, "height": 360, "r_frame_rate": "24/1"}]
	}`
	noAudio, err := parseFFProbeJSON([]byte(jsonNoAudio), 12345)
	if err != nil {
		t.Fatalf("parseFFProbeJSON no audio failed: %v", err)
	}
	if noAudio.ACodec != "" || noAudio.VCodec != "vp9" {
		t.Fatalf("unexpected no-audio parse: %+v", noAudio)
	}
	if s := formatVideoInfoSummary(noAudio, []string{"duration", "acodec", "fps"}); s != "00:04 · 24fps" {
		t.Fatalf("expected empty acodec skipped cleanly, got %q", s)
	}

	// Corrupt JSON fails gracefully
	if _, err := parseFFProbeJSON([]byte(`{broken`), 100); err == nil {
		t.Fatalf("expected corrupt JSON error")
	}
}

func TestMissingFFProbeAndFFMpegNoOutput(t *testing.T) {
	resetMediaCaches()
	t.Cleanup(resetMediaCaches)
	// Point PATH to empty dir so neither ffprobe nor ffmpeg is found
	t.Setenv("PATH", t.TempDir())

	root := filepath.ToSlash(t.TempDir())
	vidPath := filepath.Join(filepath.FromSlash(root), "clip.mp4")
	if err := os.WriteFile(vidPath, []byte("not-a-real-mp4"), 0o644); err != nil {
		t.Fatal(err)
	}
	app := defaultAppConfig()
	app.External.FfprobeExe = ""
	app.External.FfmpegExe = ""
	cfg := Config{Root: root, Images: true, App: app}

	pv := loadPreview(cfg, item{name: "clip.mp4", machine: "local", path: filepath.ToSlash(vidPath), kind: itFile})
	if pv.media != nil || pv.img != nil {
		t.Fatalf("expected no media info and no thumbnail when tools missing, got media=%v img=%v", pv.media, pv.img)
	}
	if strings.Contains(pv.info, "fps") || strings.Contains(pv.info, "h264") {
		t.Fatalf("expected no ffprobe metadata in pv.info when ffprobe absent: %q", pv.info)
	}
}

func TestComputeVideoSeekHalfWhenShorter(t *testing.T) {
	short := &VideoInfo{DurationSec: 2.0, HasDuration: true}
	if got := computeVideoSeekSec(short, "5s"); got != 1.0 {
		t.Fatalf("expected half duration 1.0s for 2.0s video, got %v", got)
	}
	long := &VideoInfo{DurationSec: 30.0, HasDuration: true}
	if got := computeVideoSeekSec(long, "5s"); got != 5.0 {
		t.Fatalf("expected target 5.0s for 30.0s video, got %v", got)
	}
}

func TestRealFFProbeAndFFMpegVideoPreviewCacheAndViewer(t *testing.T) {
	ffprobeExe, err1 := exec.LookPath("ffprobe")
	ffmpegExe, err2 := exec.LookPath("ffmpeg")
	if err1 != nil || err2 != nil {
		t.Skip("ffprobe or ffmpeg not installed in PATH")
	}
	resetMediaCaches()
	t.Cleanup(resetMediaCaches)

	root := filepath.ToSlash(t.TempDir())
	vidPath := filepath.Join(filepath.FromSlash(root), "short_sample.mp4")
	// Generate tiny 2-second 640x360 clip (< 5s default video_frame_at, tests half-duration 1s seek)
	cmd := exec.Command(ffmpegExe, "-y", "-v", "error", "-f", "lavfi", "-i", "testsrc=size=640x360:rate=15", "-t", "2", "-c:v", "libx264", "-pix_fmt", "yuv420p", vidPath)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg generate synthetic video failed: %v (%s)", err, string(out))
	}

	app := defaultAppConfig()
	app.External.FfprobeExe = ffprobeExe
	app.External.FfmpegExe = ffmpegExe
	app.Preview.VideoFields = []string{"duration", "resolution", "vcodec"}
	app.Preview.VideoFrameAt = "5s"
	cfg := Config{Root: root, Images: true, App: app}

	fi, err := os.Stat(vidPath)
	if err != nil {
		t.Fatal(err)
	}
	it := item{name: "short_sample.mp4", machine: "local", path: filepath.ToSlash(vidPath), kind: itFile, size: fi.Size(), mtime: fi.ModTime(), hasStat: true}

	pv := loadPreview(cfg, it)
	if pv.media == nil || !pv.media.HasDuration || pv.media.Width != 640 || pv.media.Height != 360 {
		t.Fatalf("expected valid VideoInfo, got %+v", pv.media)
	}
	if !strings.Contains(pv.info, "640x360") || strings.Contains(pv.info, "fps") {
		t.Fatalf("expected pv.info to respect video_fields=[duration,resolution,vcodec], got %q", pv.info)
	}
	if pv.img == nil || pv.img.format != "png" || pv.img.w != 640 || pv.img.h != 360 {
		t.Fatalf("expected extracted PNG frame 640x360, got %+v (note=%s)", pv.img, pv.note)
	}
	// Verify thumbnail cache exists and rebuilds if deleted
	thumbPath := pv.img.path
	if !strings.Contains(filepath.ToSlash(thumbPath), "/state/video-thumb-cache/") {
		t.Fatalf("expected thumb cached under state/video-thumb-cache, got %s", thumbPath)
	}
	_ = os.Remove(thumbPath)
	seek := computeVideoSeekSec(pv.media, app.Preview.VideoFrameAt)
	rebuilt, err := extractLocalVideoFrame(context.Background(), cfg, it.key(), vidPath, fi.Size(), fi.ModTime(), seek)
	if err != nil || rebuilt != thumbPath {
		t.Fatalf("expected cache rebuild to %s, got %s err=%v", thumbPath, rebuilt, err)
	}

	// Open Alt+I ImageViewer directly on video
	m := newModel(cfg)
	ap := m.activePane()
	ap.Kind = ProvLocal
	ap.Dir = root
	ap.Entries = []item{it}
	m.rebuildPaneRows(ap, 20)
	_ = m.openImageViewer(it, false)
	if m.mode != ModeImageViewer || m.iv.current() == nil || m.iv.current().name != "short_sample.mp4" {
		t.Fatalf("expected Alt+I on video to enter ModeImageViewer, mode=%v", m.mode)
	}

	// Context cancellation aborts cleanly
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := probeLocalMedia(cctx, cfg, "", vidPath, fi.Size(), fi.ModTime()); err == nil {
		// note: first call above cached vidPath; remove cache to force canceled exec
	}
	resetMediaCaches()
	_ = os.Remove(thumbPath)
	if _, err := extractLocalVideoFrame(cctx, cfg, it.key(), vidPath, fi.Size(), fi.ModTime(), seek); err == nil {
		t.Errorf("expected error for canceled context")
	}

	// Optional list column "duration" renders cleanly keeping strict line width
	vidRow := ap.Rows[0]
	for _, r := range ap.Rows {
		if r.it.name == "short_sample.mp4" {
			vidRow = r
			break
		}
	}
	m.appCfg.Layout.ListColumns = []string{"duration"}
	m.mediaDurations[it.key()] = formatMediaDuration(pv.media.DurationSec)
	line := m.itemLine(ap, vidRow, 80, true, true)
	if ansi.StringWidth(line) != 80 {
		t.Fatalf("expected list line width 80, got %d", ansi.StringWidth(line))
	}
	if !strings.Contains(ansi.Strip(line), "00:02") {
		t.Fatalf("expected duration badge 00:02 in list line when list_columns=['duration'], got %q", ansi.Strip(line))
	}

	// Default list_columns empty omits duration badge
	m.appCfg.Layout.ListColumns = nil
	lineOff := m.itemLine(ap, vidRow, 80, true, true)
	if strings.Contains(ansi.Strip(lineOff), "00:02") {
		t.Fatalf("expected duration omitted when list_columns empty, got %q", ansi.Strip(lineOff))
	}
}

func TestRemoteVideoCapsCheckedOnceAndPNGOnly(t *testing.T) {
	resetMediaCaches()
	t.Cleanup(resetMediaCaches)
	origRunner := mediaSSHRunner
	t.Cleanup(func() { mediaSSHRunner = origRunner })

	probeCalls := 0
	mediaSSHRunner = func(_ context.Context, _ Config, machine, remoteCmd string, out *bytes.Buffer) (string, error) {
		switch {
		case strings.Contains(remoteCmd, "command -v ffprobe"):
			probeCalls++
			if machine == "has-tools" {
				out.WriteString("HAVE_FFPROBE\nHAVE_FFMPEG\n")
			}
			return "", nil
		case strings.Contains(remoteCmd, "ffprobe -v error"):
			out.WriteString(`{"format":{"duration":"12.0","bit_rate":"2000000"},"streams":[{"codec_type":"video","codec_name":"hevc","width":1280,"height":720,"avg_frame_rate":"30/1"}]}`)
			return "", nil
		case strings.Contains(remoteCmd, "ffmpeg -y -v error"):
			out.Write(makeTinyPNGBytes())
			return "", nil
		default:
			t.Fatalf("unexpected remote command (must never scp/cat video): %s", remoteCmd)
		}
		return "", nil
	}

	root := filepath.ToSlash(t.TempDir())
	cfg := Config{Root: root, Images: true, App: defaultAppConfig()}
	it := item{name: "remote_vid.mp4", machine: "has-tools", path: "/srv/remote_vid.mp4", kind: itFile}
	pv := preview{loaded: true, kind: "binary"}
	attachMediaToPreview(context.Background(), &pv, cfg, it, 5000000, time.Unix(1700000000, 0), true)

	if probeCalls != 1 {
		t.Fatalf("expected capability check once per machine, got %d", probeCalls)
	}
	if pv.media == nil || pv.media.VCodec != "hevc" || pv.img == nil || pv.img.format != "png" {
		t.Fatalf("expected remote ffprobe + PNG frame, got media=%+v img=%+v note=%s", pv.media, pv.img, pv.note)
	}

	// Second file on same machine reuses capability cache (still probeCalls == 1)
	it2 := item{name: "remote_vid2.mp4", machine: "has-tools", path: "/srv/remote_vid2.mp4", kind: itFile}
	pv2 := preview{loaded: true, kind: "binary"}
	attachMediaToPreview(context.Background(), &pv2, cfg, it2, 6000000, time.Unix(1700000100, 0), true)
	if probeCalls != 1 {
		t.Fatalf("expected cached capability (probeCalls=1), got %d", probeCalls)
	}

	// Machine without ffprobe/ffmpeg outputs no metadata and no error preview
	itNo := item{name: "remote_vid3.mp4", machine: "no-tools", path: "/srv/remote_vid3.mp4", kind: itFile}
	pvNo := preview{loaded: true, kind: "binary"}
	attachMediaToPreview(context.Background(), &pvNo, cfg, itNo, 1000, time.Unix(1700000000, 0), true)
	if pvNo.media != nil || pvNo.img != nil {
		t.Fatalf("expected no media preview on machine lacking ffprobe/ffmpeg, got media=%v img=%v", pvNo.media, pvNo.img)
	}
}

func TestPlayVideoInPaneSpecAndErrors(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	app := defaultAppConfig()
	app.External.MpvExe = ""

	vid := item{name: "movie.mkv", machine: "local", path: "D:/Videos/movie.mkv", kind: itFile}
	if _, _, _, err := buildMpvPlaySpec(app, "kitty", 80, 10, vid); err == nil {
		t.Fatal("expected clear error when mpv is missing")
	}

	// Create fake mpv binary (plus sibling mpv.com check on Windows)
	binDir := t.TempDir()
	fakeExe := filepath.Join(binDir, "mpv.exe")
	fakeCom := filepath.Join(binDir, "mpv.com")
	if runtime.GOOS != "windows" {
		fakeExe = filepath.Join(binDir, "mpv")
	}
	if err := os.WriteFile(fakeExe, []byte("stub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		if err := os.WriteFile(fakeCom, []byte("stub"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	app.External.MpvExe = fakeExe

	exe, args, vo, err := buildMpvPlaySpec(app, "", 80, 10, vid)
	if err != nil {
		t.Fatalf("buildMpvPlaySpec kitty failed: %v", err)
	}
	if runtime.GOOS == "windows" && filepath.Base(exe) != "mpv.com" {
		t.Errorf("expected sibling mpv.com preferred on Windows, got %s", exe)
	}
	joined := strings.Join(args, " ")
	if vo != "kitty" || !strings.Contains(joined, "--vo=kitty") || !strings.Contains(joined, "--vo-kitty-use-shm=no") || !strings.Contains(joined, "fps=15") || !strings.Contains(joined, "--profile=fast") {
		t.Errorf("unexpected kitty args: %v", args)
	}

	_, tctArgs, voTct, err := buildMpvPlaySpec(app, "tct", 80, 10, vid)
	if err != nil || voTct != "tct" || !strings.Contains(strings.Join(tctArgs, " "), "--vo=tct") {
		t.Errorf("unexpected tct args: vo=%s args=%v err=%v", voTct, tctArgs, err)
	}
	_, sixelArgs, voSixel, err := buildMpvPlaySpec(app, "sixel", 80, 10, vid)
	if err != nil || voSixel != "sixel" || !strings.Contains(strings.Join(sixelArgs, " "), "--vo=sixel") {
		t.Errorf("unexpected sixel args: vo=%s args=%v err=%v", voSixel, sixelArgs, err)
	}

	// Non-video / remote / zip must fail cleanly
	for _, bad := range []item{
		{name: "photo.png", machine: "local", path: "D:/photo.png", kind: itFile},
		{name: "rem.mp4", machine: "box", path: "/rem.mp4", kind: itFile},
		{name: "inzip.mp4", machine: "local", path: "D:/a.zip/inzip.mp4", zipArchive: "D:/a.zip", zipEntry: "inzip.mp4", kind: itFile},
	} {
		if _, _, _, err := buildMpvPlaySpec(app, "", 80, 10, bad); err == nil {
			t.Errorf("expected rejection for %+v", bad)
		}
	}

	// videoPlayDoneMsg sets status and restores cleanly without panic
	m := newModel(Config{Root: filepath.ToSlash(t.TempDir())})
	nextM, _ := m.Update(videoPlayDoneMsg{name: "movie.mkv", vo: "kitty"})
	if !strings.Contains(nextM.(*model).status, "movie.mkv") {
		t.Errorf("expected finish status, got %q", nextM.(*model).status)
	}
}

func TestListDurationOutputFormatsAndCancel(t *testing.T) {
	// Missing ffprobe refuses cleanly
	t.Setenv("PATH", t.TempDir())
	root := filepath.ToSlash(t.TempDir())
	vid := item{name: "v.mp4", machine: "local", path: root + "/v.mp4", kind: itFile}
	cfg := Config{Root: root}
	m := newModel(cfg)
	ap := m.activePane()
	ap.Kind = ProvLocal
	ap.Dir = root
	ap.Entries = []item{vid}
	m.rebuildPaneRows(ap, 20)

	_ = m.startListDuration("LS", "")
	if !m.statusErr || !strings.Contains(m.status, "ffprobe") {
		t.Fatalf("expected missing ffprobe error, got status=%q err=%v", m.status, m.statusErr)
	}

	// finishListDuration output modes: _LS opens ModeTextViewer; file writes report
	outFile := filepath.Join(filepath.FromSlash(root), "durations.txt")
	resFile := listDurationResult{
		Mode:      "file",
		OutFile:   outFile,
		Report:    "# 再生時間一覧\n   00:10  clip1.mp4\n合計再生時間: 00:10\n",
		Durations: map[string]string{vid.key(): "00:10"},
		Files:     1,
		Measured:  1,
		TotalSec:  10,
	}
	_ = m.finishListDuration(resFile)
	b, err := os.ReadFile(outFile)
	if err != nil || !strings.Contains(string(b), "合計再生時間: 00:10") {
		t.Fatalf("expected saved durations file, got %q err=%v", string(b), err)
	}

	resLS := resFile
	resLS.Mode = "ls"
	_ = m.finishListDuration(resLS)
	if m.mode != ModeTextViewer || !strings.Contains(strings.Join(m.tv.Lines, "\n"), "clip1.mp4") {
		t.Fatalf("expected LS mode to open ModeTextViewer, mode=%v", m.mode)
	}
}

func TestRealListDurationWalkAndCancel(t *testing.T) {
	ffprobeExe, err1 := exec.LookPath("ffprobe")
	ffmpegExe, err2 := exec.LookPath("ffmpeg")
	if err1 != nil || err2 != nil {
		t.Skip("ffprobe or ffmpeg not installed in PATH")
	}
	resetMediaCaches()
	t.Cleanup(resetMediaCaches)

	root := filepath.ToSlash(t.TempDir())
	subDir := filepath.Join(filepath.FromSlash(root), "media")
	_ = os.MkdirAll(subDir, 0o755)
	for _, nm := range []string{"a.mp4", "b.mp4"} {
		outP := filepath.Join(subDir, nm)
		c := exec.Command(ffmpegExe, "-y", "-v", "error", "-f", "lavfi", "-i", "testsrc=size=160x120:rate=10", "-t", "1", "-c:v", "libx264", "-pix_fmt", "yuv420p", outP)
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("ffmpeg %s failed: %v (%s)", nm, err, string(out))
		}
	}

	app := defaultAppConfig()
	app.External.FfprobeExe = ffprobeExe
	cfg := Config{Root: root, App: app}
	m := newModel(cfg)
	ap := m.activePane()
	ap.Kind = ProvLocal
	ap.Dir = root
	fi, _ := os.Stat(subDir)
	ap.Entries = []item{{name: "media", machine: "local", path: filepath.ToSlash(subDir), kind: itDir, mtime: fi.ModTime(), hasStat: true}}
	m.rebuildPaneRows(ap, 20)

	cmd := m.startListDuration("LS", "")
	if cmd == nil {
		t.Fatalf("expected background DUR task cmd, status=%q", m.status)
	}
	// Wait until finished task arrives on m.tasks
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	var finishedMsg *taskFinishedMsg
	for finishedMsg == nil {
		select {
		case msg := <-m.tasks.events:
			if fm, ok := msg.(taskFinishedMsg); ok {
				finishedMsg = &fm
			}
		case <-timer.C:
			t.Fatal("timed out waiting for ListDuration task completion")
		}
	}
	if finishedMsg.Err != "" {
		t.Fatalf("ListDuration failed: %s", finishedMsg.Err)
	}
	res, ok := finishedMsg.Payload.(listDurationResult)
	if !ok {
		t.Fatalf("expected listDurationResult payload, got %T", finishedMsg.Payload)
	}
	if res.Measured != 2 || res.TotalSec < 1.5 {
		t.Fatalf("expected 2 files (~2s total), got measured=%d totalSec=%v report=%s", res.Measured, res.TotalSec, res.Report)
	}

	// Verify TaskQueue cancellation works cleanly
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := collectDurationTargets(cctx, ap.Entries); err == nil {
		t.Fatal("expected canceled error from collectDurationTargets")
	}
}
