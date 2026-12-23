package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

var (
	fastHelperOnce sync.Once
	fastHelperPath string
	fastHelperDir  string
)

func TestMain(m *testing.M) {
	if runTestHelperIfRequested() {
		return
	}
	// ほかのテストが作るファイラーも履歴を書くので、一時フォルダを消す前に書き終えるよう、テストではその場で書く。
	// 裏で書く経路は useAsyncHistory を呼ぶテストで確かめる
	historySyncWrites = true
	// サムネイルのディスクのキャッシュは、本物の置き場所ではなく一時フォルダに書く (thumb_disk.go)
	thumbDir, _ := os.MkdirTemp("", "nyancli-thumbs-")
	thumbDiskDirOverride = thumbDir
	// 本物の設定・ホームのフォルダを読まない
	testHome, _ := os.MkdirTemp("", "nyancli-home-")
	os.Setenv("NYANCLI_HOME", filepath.Join(testHome, "data"))
	osHomeDir = func() (string, error) { return testHome, nil }
	code := m.Run()
	_ = os.RemoveAll(testHome)
	_ = os.RemoveAll(thumbDir)
	if fastHelperDir != "" {
		_ = os.RemoveAll(fastHelperDir)
	}
	os.Exit(code)
}

func resolveTestHelperExe(t *testing.T) string {
	t.Helper()
	fastHelperOnce.Do(func() {
		if _, err := exec.LookPath("go"); err != nil {
			return
		}
		tmpDir, err := os.MkdirTemp("", "nyancli-test-helper-*")
		if err != nil {
			return
		}
		srcPath := filepath.Join(tmpDir, "main.go")
		binName := "helper"
		if runtime.GOOS == "windows" {
			binName += ".exe"
		}
		binPath := filepath.Join(tmpDir, binName)
		src := `package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"
)

func writePID(path string, pid int) {
	if path == "" || pid <= 0 {
		return
	}
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	tmp := path + ".tmp"
	_ = os.WriteFile(tmp, []byte(strconv.Itoa(pid)), 0o644)
	_ = os.Rename(tmp, path)
}

func main() {
	mode := os.Getenv("NYANCLI_TEST_HELPER_MODE")
	switch mode {
	case "sleep-leaf":
		writePID(os.Getenv("NYANCLI_TEST_CHILD_PID"), os.Getpid())
		time.Sleep(120 * time.Second)
	case "sleep-with-grandchild":
		exe, err := os.Executable()
		if err != nil {
			os.Exit(2)
		}
		if gp := os.Getenv("NYANCLI_TEST_GRANDCHILD_PID"); gp != "" {
			gcmd := exec.Command(exe)
			gcmd.Env = append(os.Environ(),
				"NYANCLI_TEST_HELPER_MODE=sleep-leaf",
				"NYANCLI_TEST_CHILD_PID="+gp,
				"NYANCLI_TEST_GRANDCHILD_PID=",
			)
			if err := gcmd.Start(); err != nil {
				os.Exit(3)
			}
			writePID(gp, gcmd.Process.Pid)
		}
		writePID(os.Getenv("NYANCLI_TEST_CHILD_PID"), os.Getpid())
		if ready := os.Getenv("NYANCLI_TEST_READY_FILE"); ready != "" {
			_ = os.WriteFile(ready, []byte("READY"), 0o644)
		}
		time.Sleep(120 * time.Second)
	}
}
`
		if err := os.WriteFile(srcPath, []byte(src), 0o644); err != nil {
			_ = os.RemoveAll(tmpDir)
			return
		}
		cmd := exec.Command("go", "build", "-o", binPath, srcPath)
		if err := cmd.Run(); err != nil {
			_ = os.RemoveAll(tmpDir)
			return
		}
		fastHelperDir = tmpDir
		fastHelperPath = binPath
	})
	if fastHelperPath != "" {
		return fastHelperPath
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return exe
}

func writePIDFile(path string, pid int) {
	if path == "" || pid <= 0 {
		return
	}
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	tmp := path + ".tmp"
	_ = os.WriteFile(tmp, []byte(strconv.Itoa(pid)), 0o644)
	_ = os.Rename(tmp, path)
}

func runTestHelperIfRequested() bool {
	mode := os.Getenv("NYANCLI_TEST_HELPER_MODE")
	if mode == "" {
		return false
	}
	switch mode {
	case "sleep-leaf":
		writePIDFile(os.Getenv("NYANCLI_TEST_CHILD_PID"), os.Getpid())
		time.Sleep(120 * time.Second)
		os.Exit(0)

	case "sleep-with-grandchild":
		exe, err := os.Executable()
		if err != nil {
			os.Exit(2)
		}
		if gp := os.Getenv("NYANCLI_TEST_GRANDCHILD_PID"); gp != "" {
			gcmd := exec.Command(exe)
			detachConsole(gcmd)
			gcmd.Env = append(os.Environ(),
				"NYANCLI_TEST_HELPER_MODE=sleep-leaf",
				"NYANCLI_TEST_CHILD_PID="+gp,
				"NYANCLI_TEST_GRANDCHILD_PID=",
			)
			if err := gcmd.Start(); err != nil {
				os.Exit(3)
			}
			writePIDFile(gp, gcmd.Process.Pid)
		}
		writePIDFile(os.Getenv("NYANCLI_TEST_CHILD_PID"), os.Getpid())
		if ready := os.Getenv("NYANCLI_TEST_READY_FILE"); ready != "" {
			_ = os.WriteFile(ready, []byte("READY"), 0o644)
		}
		time.Sleep(120 * time.Second)
		os.Exit(0)

	case "parent-kill-on-close":
		childExe := os.Getenv("NYANCLI_TEST_CHILD_EXE")
		if childExe == "" {
			var err error
			childExe, err = os.Executable()
			if err != nil {
				os.Exit(2)
			}
		}
		ctx := context.Background()
		cmd := exec.CommandContext(ctx, childExe)
		cmd.Env = append(os.Environ(),
			"NYANCLI_TEST_HELPER_MODE=sleep-with-grandchild",
		)
		cleanup, err := startManagedCmd(cmd)
		if err != nil {
			os.Exit(4)
		}
		defer cleanup()
		_ = cmd.Wait()
		os.Exit(0)
	}
	return false
}

func waitForPIDFile(t *testing.T, path string, timeout time.Duration) int {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(path); err == nil {
			s := strings.TrimSpace(string(b))
			if pid, perr := strconv.Atoi(s); perr == nil && pid > 0 {
				return pid
			}
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for PID file %s", path)
	return 0
}

func waitForProcessDead(t *testing.T, label string, pid int, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if !testProcessAlive(pid) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("%s process (pid=%d) still alive after %v", label, pid, timeout)
}

func waitForFile(t *testing.T, path string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for file %s", path)
}

func TestConfigTimeoutsDefaultsAndOverrides(t *testing.T) {
	def := defaultAppConfig()
	if def.Preview.VideoTimeoutSec != 15 {
		t.Fatalf("expected default preview.video_timeout_sec=15, got %d", def.Preview.VideoTimeoutSec)
	}
	if def.External.CmdTimeoutSec != 60 {
		t.Fatalf("expected default external.cmd_timeout_sec=60, got %d", def.External.CmdTimeoutSec)
	}
	if got := videoCommandTimeout(def); got != 15*time.Second {
		t.Fatalf("expected videoCommandTimeout=15s, got %v", got)
	}
	if got := externalCommandTimeout(def); got != 60*time.Second {
		t.Fatalf("expected externalCommandTimeout=60s, got %v", got)
	}

	tmp := t.TempDir()
	tomlPath := filepath.Join(tmp, "nyancli.toml")
	err := os.WriteFile(tomlPath, []byte("[preview]\nvideo_timeout_sec = 7\n\n[external]\ncmd_timeout_sec = 19\n"), 0o644)
	if err != nil {
		t.Fatal(err)
	}
	loaded, warns := loadAppConfigWithSkipLocal(tmp, tomlPath, true)
	if len(warns) > 0 {
		t.Fatalf("unexpected loadAppConfigWithSkipLocal warnings: %v", warns)
	}
	if loaded.Preview.VideoTimeoutSec != 7 {
		t.Fatalf("expected video_timeout_sec=7, got %d", loaded.Preview.VideoTimeoutSec)
	}
	if loaded.External.CmdTimeoutSec != 19 {
		t.Fatalf("expected cmd_timeout_sec=19, got %d", loaded.External.CmdTimeoutSec)
	}
	if got := videoCommandTimeout(loaded); got != 7*time.Second {
		t.Fatalf("expected overridden videoCommandTimeout=7s, got %v", got)
	}
	if got := externalCommandTimeout(loaded); got != 19*time.Second {
		t.Fatalf("expected overridden externalCommandTimeout=19s, got %v", got)
	}
}

func TestExternalTimeoutsKillChildAndGrandchild(t *testing.T) {
	exe := resolveTestHelperExe(t)
	dir := t.TempDir()
	vidPath := filepath.Join(dir, "sample.mp4")
	_ = os.WriteFile(vidPath, []byte("dummy"), 0o644)
	arcPath := filepath.Join(dir, "sample.7z")
	_ = os.WriteFile(arcPath, []byte("dummy"), 0o644)

	checkTimeout := func(name string, run func() error) {
		t.Run(name, func(t *testing.T) {
			sub := t.TempDir()
			childPIDFile := filepath.Join(sub, "child.pid")
			grandPIDFile := filepath.Join(sub, "grandchild.pid")
			t.Setenv("NYANCLI_TEST_HELPER_MODE", "sleep-with-grandchild")
			t.Setenv("NYANCLI_TEST_CHILD_PID", childPIDFile)
			t.Setenv("NYANCLI_TEST_GRANDCHILD_PID", grandPIDFile)
			t.Setenv("NYANCLI_TEST_READY_FILE", "")

			t0 := time.Now()
			rerr := run()
			elapsed := time.Since(t0)
			if rerr == nil {
				t.Fatalf("%s: expected timeout error, got nil", name)
			}
			if elapsed > 12*time.Second {
				t.Fatalf("%s: timeout took too long: %v", name, elapsed)
			}
			cpid := waitForPIDFile(t, childPIDFile, 15*time.Second)
			gpid := waitForPIDFile(t, grandPIDFile, 15*time.Second)
			waitForProcessDead(t, name+"-child", cpid, 15*time.Second)
			waitForProcessDead(t, name+"-grandchild", gpid, 15*time.Second)
			if activeManagedProcessCount() != 0 {
				t.Fatalf("%s: expected 0 active managed processes, got %d", name, activeManagedProcessCount())
			}
		})
	}

	app := defaultAppConfig()
	app.Preview.VideoTimeoutSec = 2
	app.External.CmdTimeoutSec = 2
	app.External.FfprobeExe = exe
	app.External.FfmpegExe = exe
	app.External.GrepExe = exe
	app.External.SevenZipExe = exe
	app.External.GitExe = exe
	cfg := Config{Root: dir, Images: true, App: app}

	checkTimeout("ffprobe", func() error {
		_, err := probeLocalMedia(context.Background(), cfg, "test:ffprobe", vidPath, 5, time.Now())
		return err
	})
	checkTimeout("ffmpeg-frame", func() error {
		_, err := extractLocalVideoFrame(context.Background(), cfg, "test:ffmpeg-frame", vidPath, 5, time.Now(), 1.0)
		return err
	})
	checkTimeout("ffmpeg-tiles", func() error {
		_, err := extractLocalVideoTileSheet(context.Background(), cfg, "test:ffmpeg-tiles", vidPath, &VideoInfo{HasDuration: true, DurationSec: 10}, 5, time.Now(), 2, 2)
		return err
	})
	checkTimeout("rg", func() error {
		_, _, err := runGrepLocal(context.Background(), app, dir, "needle", 100)
		return err
	})
	checkTimeout("7z-slt", func() error {
		_, err := readSevenZipSLTEntries(app, exe, arcPath, "7z")
		return err
	})
	checkTimeout("git", func() error {
		ctx, cancel := withCmdTimeout(context.Background(), app)
		defer cancel()
		_, _, err := runGitCommand(ctx, exe, dir, "status")
		return err
	})
}

func TestCursorMoveCancelsRunningVideoPreviewAndTiles(t *testing.T) {
	exe := resolveTestHelperExe(t)
	left := t.TempDir()
	right := t.TempDir()
	vidA := filepath.Join(left, "alpha.mp4")
	txtB := filepath.Join(left, "beta.txt")
	_ = os.WriteFile(vidA, []byte("vid"), 0o644)
	_ = os.WriteFile(txtB, []byte("hello"), 0o644)

	sub := t.TempDir()
	childPIDFile := filepath.Join(sub, "child.pid")
	grandPIDFile := filepath.Join(sub, "grandchild.pid")
	t.Setenv("NYANCLI_TEST_HELPER_MODE", "sleep-with-grandchild")
	t.Setenv("NYANCLI_TEST_CHILD_PID", childPIDFile)
	t.Setenv("NYANCLI_TEST_GRANDCHILD_PID", grandPIDFile)
	t.Setenv("NYANCLI_TEST_READY_FILE", "")

	app := defaultAppConfig()
	app.Preview.VideoTimeoutSec = 30
	app.External.FfprobeExe = exe
	app.External.FfmpegExe = exe

	cfg := Config{Root: t.TempDir(), Images: true, StartLeft: filepath.ToSlash(left), StartRight: filepath.ToSlash(right), App: app}
	m := newModel(cfg)
	t.Cleanup(func() {
		m.cancelPreviewWork()
		killAllManagedProcesses()
	})
	m.w, m.h = 160, 45
	ap := m.activePane()
	ap.Kind = ProvLocal
	ap.Dir = filepath.ToSlash(left)
	fiA, _ := os.Stat(vidA)
	fiB, _ := os.Stat(txtB)
	itA := item{name: "alpha.mp4", machine: "local", path: filepath.ToSlash(vidA), kind: itFile, size: fiA.Size(), mtime: fiA.ModTime(), hasStat: true}
	itB := item{name: "beta.txt", machine: "local", path: filepath.ToSlash(txtB), kind: itFile, size: fiB.Size(), mtime: fiB.ModTime(), hasStat: true}
	ap.Entries = []item{itA, itB}
	m.rebuildPaneRows(ap, m.listHeight())
	selKey := func(k string) {
		for i, r := range ap.Rows {
			if !r.header && r.it.key() == k {
				ap.setSel(i, m.listHeight())
				return
			}
		}
		t.Fatalf("row not found for %s", k)
	}
	selKey(itA.key())

	// Trigger preview directly for alpha.mp4 via previewDebounceMsg so video preview subprocess launches immediately.
	m.pvKey = itA.key()
	m.pvGen = 42
	_, cmd := m.Update(previewDebounceMsg{gen: 42, key: itA.key(), it: itA})
	if cmd == nil {
		t.Fatalf("expected non-nil preview cmd for video (cur=%v)", m.current())
	}
	done := make(chan tea.Msg, 1)
	go func() {
		done <- cmd()
	}()

	cpid := waitForPIDFile(t, childPIDFile, 15*time.Second)
	gpid := waitForPIDFile(t, grandPIDFile, 15*time.Second)

	// Cursor moves to beta.txt -> must cancel pvCancel and kill child+grandchild immediately!
	selKey(itB.key())
	_ = m.ensurePreviewFor(&itB)

	waitForProcessDead(t, "preview-child", cpid, 15*time.Second)
	waitForProcessDead(t, "preview-grandchild", gpid, 15*time.Second)

	select {
	case msg := <-done:
		pmsg, ok := msg.(previewMsg)
		if !ok || !pmsg.canceled {
			t.Fatalf("expected canceled previewMsg, got %#v", msg)
		}
	case <-time.After(15 * time.Second):
		t.Fatalf("preview cmd did not return promptly after cancellation")
	}

	// Also verify startLoadVideoTileSheet cancels on cursor move!
	sub2 := t.TempDir()
	tileChildFile := filepath.Join(sub2, "child.pid")
	tileGrandFile := filepath.Join(sub2, "grandchild.pid")
	t.Setenv("NYANCLI_TEST_CHILD_PID", tileChildFile)
	t.Setenv("NYANCLI_TEST_GRANDCHILD_PID", tileGrandFile)

	m.previews[itA.key()] = &preview{loaded: true, kind: "video", media: &VideoInfo{HasDuration: true, DurationSec: 12}}
	selKey(itA.key())
	m.pvKey = itA.key()
	tileCmd := m.startLoadVideoTileSheet(itA, 3, 2)
	if tileCmd == nil {
		t.Fatalf("expected tile sheet cmd")
	}
	tileDone := make(chan tea.Msg, 1)
	go func() {
		tileDone <- tileCmd()
	}()
	tcpid := waitForPIDFile(t, tileChildFile, 15*time.Second)
	tgpid := waitForPIDFile(t, tileGrandFile, 15*time.Second)

	selKey(itB.key())
	_ = m.ensurePreviewFor(&itB)
	waitForProcessDead(t, "tile-child", tcpid, 15*time.Second)
	waitForProcessDead(t, "tile-grandchild", tgpid, 15*time.Second)
	select {
	case <-tileDone:
	case <-time.After(15 * time.Second):
		t.Fatalf("tile cmd did not return promptly after cancellation")
	}
}

func TestQuitAndCtrlCKillManagedProcesses(t *testing.T) {
	exe := resolveTestHelperExe(t)
	for _, quitViaCtrlC := range []bool{false, true} {
		name := "quitApp"
		if quitViaCtrlC {
			name = "ctrl+c"
		}
		t.Run(name, func(t *testing.T) {
			sub := t.TempDir()
			childPIDFile := filepath.Join(sub, "child.pid")
			grandPIDFile := filepath.Join(sub, "grandchild.pid")
			t.Setenv("NYANCLI_TEST_HELPER_MODE", "sleep-with-grandchild")
			t.Setenv("NYANCLI_TEST_CHILD_PID", childPIDFile)
			t.Setenv("NYANCLI_TEST_GRANDCHILD_PID", grandPIDFile)
			t.Setenv("NYANCLI_TEST_READY_FILE", "")

			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, exe)
			cleanup, err := startManagedCmd(cmd)
			if err != nil {
				t.Fatal(err)
			}
			waitDone := make(chan error, 1)
			go func() {
				defer cleanup()
				waitDone <- cmd.Wait()
			}()

			cpid := waitForPIDFile(t, childPIDFile, 15*time.Second)
			gpid := waitForPIDFile(t, grandPIDFile, 15*time.Second)

			m := newModel(Config{Root: t.TempDir(), App: defaultAppConfig()})
			if quitViaCtrlC {
				// ファイラーの Ctrl+C は既定で CopyToClip。割り当てを外したとき (と割り当ての無いモード) の終了を確かめる
				if err := m.appCfg.Keys.Bind(ModeFiler, "Ctrl+C", "-"); err != nil {
					t.Fatal(err)
				}
				_, quitCmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
				if quitCmd == nil {
					t.Fatalf("expected non-nil quit cmd on ctrl+c")
				}
			} else {
				quitCmd := m.quitApp()
				if quitCmd == nil {
					t.Fatalf("expected non-nil quit cmd on quitApp")
				}
			}

			waitForProcessDead(t, name+"-child", cpid, 15*time.Second)
			waitForProcessDead(t, name+"-grandchild", gpid, 15*time.Second)
			select {
			case <-waitDone:
			case <-time.After(15 * time.Second):
				t.Fatalf("cmd.Wait did not finish after quit")
			}
		})
	}
}

func TestForcedParentExitKillsChildTree(t *testing.T) {
	if runtime.GOOS != "windows" && runtime.GOOS != "linux" {
		t.Skip("OS-enforced kill-on-parent-death tested on Windows (Job Object KILL_ON_JOB_CLOSE) and Linux (Pdeathsig)")
	}
	parentExe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	childExe := resolveTestHelperExe(t)
	sub := t.TempDir()
	childPIDFile := filepath.Join(sub, "child.pid")
	grandPIDFile := filepath.Join(sub, "grandchild.pid")
	readyFile := filepath.Join(sub, "ready")

	parentCmd := exec.Command(parentExe)
	detachConsole(parentCmd)
	parentCmd.Env = append(os.Environ(),
		"NYANCLI_TEST_HELPER_MODE=parent-kill-on-close",
		"NYANCLI_TEST_CHILD_EXE="+childExe,
		"NYANCLI_TEST_CHILD_PID="+childPIDFile,
		"NYANCLI_TEST_GRANDCHILD_PID="+grandPIDFile,
		"NYANCLI_TEST_READY_FILE="+readyFile,
	)
	if err := parentCmd.Start(); err != nil {
		t.Fatal(err)
	}

	waitForFile(t, readyFile, 15*time.Second)
	cpid := waitForPIDFile(t, childPIDFile, 15*time.Second)
	gpid := waitForPIDFile(t, grandPIDFile, 15*time.Second)

	// Hard-kill the parent helper without calling any graceful cleanup or quitApp().
	if err := parentCmd.Process.Kill(); err != nil {
		t.Fatalf("failed to kill parent helper: %v", err)
	}
	_ = parentCmd.Wait()

	waitForProcessDead(t, "orphan-child", cpid, 15*time.Second)
	if runtime.GOOS == "windows" {
		// Windows Job Object KILL_ON_JOB_CLOSE terminates the entire tree including grandchildren.
		waitForProcessDead(t, "orphan-grandchild", gpid, 15*time.Second)
	}
}

func TestRealFFmpegPreviewCancelAndCleanup(t *testing.T) {
	ffmpegExe := resolveExternalExe("", "ffmpeg")
	if ffmpegExe == "" {
		t.Skip("ffmpeg not found on PATH; skipping real ffmpeg cancellation test")
	}
	ffprobeExe := resolveExternalExe("", "ffprobe")

	dir := t.TempDir()
	vidPath := filepath.Join(dir, "real_sample.mp4")
	genCmd := exec.Command(ffmpegExe,
		"-y", "-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "testsrc=duration=2:size=320x180:rate=15",
		"-c:v", "libx264", "-pix_fmt", "yuv420p", vidPath,
	)
	if out, err := genCmd.CombinedOutput(); err != nil {
		t.Skipf("ffmpeg sample generation skipped (%v): %s", err, string(out))
	}

	app := defaultAppConfig()
	app.Preview.VideoTimeoutSec = 15
	app.External.FfmpegExe = ffmpegExe
	app.External.FfprobeExe = ffprobeExe
	cfg := Config{Root: t.TempDir(), Images: true, App: app}

	fi, _ := os.Stat(vidPath)
	it := item{name: "real_sample.mp4", machine: "local", path: filepath.ToSlash(vidPath), kind: itFile, size: fi.Size(), mtime: fi.ModTime(), hasStat: true}
	pv := loadPreviewWithContext(context.Background(), cfg, it)
	if pv.kind != "video" && pv.img == nil {
		t.Fatalf("expected video preview from real ffmpeg/ffprobe, got %+v", pv)
	}
	if ffprobeExe != "" && (pv.media == nil || !pv.media.HasDuration) {
		t.Fatalf("expected duration from real ffprobe, got %+v", pv.media)
	}
	if activeManagedProcessCount() != 0 {
		t.Fatalf("expected 0 active managed processes after real preview, got %d", activeManagedProcessCount())
	}

	// Verify canceled context returns cleanly with 0 leaked processes.
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	_ = loadPreviewWithContext(cctx, cfg, item{name: "real_sample.mp4", machine: "local", path: filepath.ToSlash(vidPath), kind: itFile, size: fi.Size(), mtime: fi.ModTime().Add(time.Second), hasStat: true})
	if activeManagedProcessCount() != 0 {
		t.Fatalf("expected 0 active managed processes after canceled preview, got %d", activeManagedProcessCount())
	}
	_ = fmt.Sprintf("verified real ffmpeg=%s", ffmpegExe)
}
