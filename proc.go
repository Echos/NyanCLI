package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

const (
	defaultVideoTimeoutSec = 15
	defaultCmdTimeoutSec   = 60
	managedWaitDelay       = 2 * time.Second
)

func videoCommandTimeout(app *AppConfig) time.Duration {
	if app != nil && app.Preview.VideoTimeoutSec > 0 {
		return time.Duration(app.Preview.VideoTimeoutSec) * time.Second
	}
	return defaultVideoTimeoutSec * time.Second
}

func externalCommandTimeout(app *AppConfig) time.Duration {
	if app != nil && app.External.CmdTimeoutSec > 0 {
		return time.Duration(app.External.CmdTimeoutSec) * time.Second
	}
	return defaultCmdTimeoutSec * time.Second
}

func withVideoTimeout(ctx context.Context, app *AppConfig) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithTimeout(ctx, videoCommandTimeout(app))
}

func withCmdTimeout(ctx context.Context, app *AppConfig) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithTimeout(ctx, externalCommandTimeout(app))
}

func withBoundedCmdTimeout(ctx context.Context, app *AppConfig, maxDur time.Duration) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	d := externalCommandTimeout(app)
	if maxDur > 0 && maxDur < d {
		d = maxDur
	}
	return context.WithTimeout(ctx, d)
}

var (
	activeProcsMu sync.Mutex
	activeProcs   = map[*managedProc]struct{}{}
)

type managedProc struct {
	cmd    *exec.Cmd
	mu     sync.Mutex
	pid    int
	killed bool
	closed bool
	plat   platformManagedProc
}

func prepareManagedCmd(cmd *exec.Cmd) *managedProc {
	detachConsole(cmd)
	preparePlatformManagedCmd(cmd)
	if cmd.WaitDelay <= 0 {
		cmd.WaitDelay = managedWaitDelay
	}
	mp := &managedProc{cmd: cmd}
	cmd.Cancel = mp.kill
	return mp
}

// startManagedCmd starts cmd with platform process-group / Windows Job Object
// containment and returns a cleanup function that must be called after cmd.Wait().
func startManagedCmd(cmd *exec.Cmd) (func(), error) {
	mp := prepareManagedCmd(cmd)
	if err := cmd.Start(); err != nil {
		return func() {}, err
	}
	activeProcsMu.Lock()
	activeProcs[mp] = struct{}{}
	activeProcsMu.Unlock()
	mp.attach()
	return func() {
		mp.cleanup()
	}, nil
}

func (mp *managedProc) attach() {
	mp.mu.Lock()
	defer mp.mu.Unlock()
	if mp.closed {
		return
	}
	if mp.cmd != nil && mp.cmd.Process != nil {
		mp.pid = mp.cmd.Process.Pid
	}
	mp.attachPlatformLocked()
	if mp.killed {
		mp.killPlatformLocked(mp.pid)
	}
}

func (mp *managedProc) kill() error {
	mp.mu.Lock()
	defer mp.mu.Unlock()
	mp.killed = true
	if mp.closed {
		return os.ErrProcessDone
	}
	pid := mp.pid
	if pid == 0 && mp.cmd != nil && mp.cmd.Process != nil {
		pid = mp.cmd.Process.Pid
	}
	mp.killPlatformLocked(pid)
	if mp.cmd != nil && mp.cmd.Process != nil {
		if err := mp.cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
			return err
		}
	}
	return nil
}

func (mp *managedProc) cleanup() {
	activeProcsMu.Lock()
	delete(activeProcs, mp)
	activeProcsMu.Unlock()

	mp.mu.Lock()
	defer mp.mu.Unlock()
	if mp.closed {
		return
	}
	mp.closed = true
	mp.cleanupPlatformLocked()
}

// killAllManagedProcesses terminates every active managed child process and its process tree.
func killAllManagedProcesses() {
	activeProcsMu.Lock()
	list := make([]*managedProc, 0, len(activeProcs))
	for mp := range activeProcs {
		list = append(list, mp)
	}
	activeProcsMu.Unlock()

	for _, mp := range list {
		_ = mp.kill()
	}
}

func activeManagedProcessCount() int {
	activeProcsMu.Lock()
	defer activeProcsMu.Unlock()
	return len(activeProcs)
}

func managedRun(cmd *exec.Cmd) error {
	cleanup, err := startManagedCmd(cmd)
	if err != nil {
		return err
	}
	defer cleanup()
	return cmd.Wait()
}

func managedOutput(cmd *exec.Cmd) ([]byte, error) {
	if cmd.Stdout != nil {
		return nil, errors.New("exec: Stdout already set")
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	captureStderr := cmd.Stderr == nil
	if captureStderr {
		cmd.Stderr = &stderr
	}
	err := managedRun(cmd)
	if err != nil && captureStderr {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			ee.Stderr = stderr.Bytes()
		}
	}
	return stdout.Bytes(), err
}

func managedCombinedOutput(cmd *exec.Cmd) ([]byte, error) {
	if cmd.Stdout != nil {
		return nil, errors.New("exec: Stdout already set")
	}
	if cmd.Stderr != nil {
		return nil, errors.New("exec: Stderr already set")
	}
	var b bytes.Buffer
	cmd.Stdout = &b
	cmd.Stderr = &b
	err := managedRun(cmd)
	return b.Bytes(), err
}

// runRaw は外部コマンドを実行し、標準出力を out に流す (バイナリのまま)。標準エラーは文字列で返す。
// 標準入力は渡さない (nil = null デバイス)。TUI が使っている端末の入力を子プロセスに奪わせないため
func runRaw(ctx context.Context, out io.Writer, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var errb bytes.Buffer
	cmd.Stdout = out
	cmd.Stderr = &errb
	err := managedRun(cmd)
	stderr := strings.TrimSpace(strings.ReplaceAll(toUTF8(errb.Bytes()), "\r", ""))
	if ctx.Err() == context.DeadlineExceeded {
		err = errors.New("時間切れ")
	}
	return stderr, err
}

// runCmd は外部コマンドを実行し、標準出力と標準エラーを返す (CR は取り除く)
func runCmd(ctx context.Context, name string, args ...string) (string, string, error) {
	var out bytes.Buffer
	stderr, err := runRaw(ctx, &out, name, args...)
	// 文字コードは UTF-8、改行は LF にそろえる (Windows のコマンドは cp932・CRLF で出すことがある)
	return strings.ReplaceAll(toUTF8(out.Bytes()), "\r", ""), stderr, err
}

func runCmdStdin(ctx context.Context, stdin io.Reader, name string, args ...string) (string, string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var out, errb bytes.Buffer
	cmd.Stdin = stdin
	cmd.Stdout = &out
	cmd.Stderr = &errb
	err := managedRun(cmd)
	stderr := strings.TrimSpace(strings.ReplaceAll(toUTF8(errb.Bytes()), "\r", ""))
	if ctx.Err() == context.DeadlineExceeded {
		err = errors.New("時間切れ")
	}
	return strings.ReplaceAll(toUTF8(out.Bytes()), "\r", ""), stderr, err
}

// errText はコマンドの失敗を1行の説明にする (標準エラーがあればそれを優先)
func errText(err error, stderr string) string {
	if stderr != "" {
		lines := strings.Split(stderr, "\n")
		return lines[len(lines)-1]
	}
	return fmt.Sprint(err)
}
