package main

// リモートのファイルを ssh で読む。接続先は設定の [[machines]] と ~/.ssh/config の Host (machines.go)

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	sshMu                sync.Mutex
	sshTargets           = map[string]string{}
	cachedMachines       []machineInfo
	machinesLoaded       bool
	remoteConnectTimeout = 8 * time.Second
	remoteListTimeout    = 10 * time.Second
	machinesHook         func(ctx context.Context, cfg Config) ([]machineInfo, error)
	remoteListHook       func(ctx context.Context, cfg Config, machine, dir string, showHidden bool, mode SortMode) ([]item, error)
)

// cleanRemoteDirPath はリモート上の POSIX パスを "/" 起点の整理済み形式にそろえる。
func cleanRemoteDirPath(dir string) string {
	s := strings.TrimSpace(dir)
	if s == "" {
		return "/"
	}
	rp := "/" + strings.TrimLeft(filepath.ToSlash(s), "/")
	if rp != "/" {
		rp = path.Clean(rp)
	}
	return rp
}

// formatRemoteURI はマシン名とリモートパスを "machine:/path" 形式に整形する。
func formatRemoteURI(machine, dir string) string {
	return strings.TrimSpace(machine) + ":" + cleanRemoteDirPath(dir)
}

// splitRemoteRegDirPath は "machine:/path" 形式の登録パスをマシン名・パスに分解する (Windows ドライブ文字は除外)。
func splitRemoteRegDirPath(raw string) (machine, dir string, ok bool) {
	s := strings.TrimSpace(raw)
	if s == "" || isWinDriveColon(s) {
		return "", "", false
	}
	idx := strings.IndexByte(s, ':')
	if idx <= 1 {
		return "", "", false
	}
	cand := strings.TrimSpace(s[:idx])
	if cand == "" || strings.EqualFold(cand, "local") || strings.ContainsAny(cand, "/\\ \t") {
		return "", "", false
	}
	rest := strings.TrimSpace(s[idx+1:])
	if rest == "" {
		return "", "", false
	}
	return cand, cleanRemoteDirPath(rest), true
}

func isRemoteRegDirPath(raw string) bool {
	_, _, ok := splitRemoteRegDirPath(raw)
	return ok
}

func fetchMachineList(ctx context.Context, cfg Config) ([]machineInfo, error) {
	if machinesHook != nil {
		ms, err := machinesHook(ctx, cfg)
		if err == nil {
			cacheMachines(ms)
		}
		return ms, err
	}
	ms := configuredMachines(cfg.App)
	cacheMachines(ms)
	return ms, nil
}

func cacheMachines(ms []machineInfo) {
	sshMu.Lock()
	defer sshMu.Unlock()
	copied := make([]machineInfo, 0, len(ms))
	for _, m := range ms {
		if m.Label != "" && m.Target != "" {
			sshTargets[m.Label] = m.Target
		}
		copied = append(copied, m)
	}
	cachedMachines = copied
	machinesLoaded = true
}

func cachedRemoteMachineLabels() ([]string, bool) {
	sshMu.Lock()
	defer sshMu.Unlock()
	var out []string
	seen := map[string]bool{}
	add := func(lbl string) {
		if lbl == "" || strings.EqualFold(lbl, "local") {
			return
		}
		k := strings.ToLower(lbl)
		if seen[k] {
			return
		}
		seen[k] = true
		out = append(out, lbl)
	}
	for _, m := range cachedMachines {
		add(m.Label)
	}
	for lbl := range sshTargets {
		add(lbl)
	}
	return out, machinesLoaded
}

func resolveRemoteMachineFromCache(cand string) (string, bool) {
	sshMu.Lock()
	defer sshMu.Unlock()
	if _, ok := sshTargets[cand]; ok {
		return cand, true
	}
	for lbl := range sshTargets {
		if strings.EqualFold(lbl, cand) {
			return lbl, true
		}
	}
	for _, m := range cachedMachines {
		if strings.EqualFold(m.Label, cand) {
			return m.Label, true
		}
	}
	return "", false
}

func sshConnectTimeoutArg() string {
	secs := int(remoteConnectTimeout.Seconds())
	if secs < 1 {
		secs = 1
	}
	return strconv.Itoa(secs)
}

// sshTarget はマシンのラベルから ssh の接続先を引く
func (cfg Config) sshTarget(label string) (string, error) {
	return cfg.sshTargetCtx(context.Background(), label)
}

func (cfg Config) sshTargetCtx(ctx context.Context, label string) (string, error) {
	sshMu.Lock()
	if t, ok := sshTargets[label]; ok {
		sshMu.Unlock()
		return t, nil
	}
	for k, t := range sshTargets {
		if strings.EqualFold(k, label) {
			sshMu.Unlock()
			return t, nil
		}
	}
	sshMu.Unlock()

	ms, err := fetchMachineList(ctx, cfg)
	if err != nil {
		return "", err
	}
	for _, m := range ms {
		if m.Label == label && m.Target != "" {
			return m.Target, nil
		}
	}
	for _, m := range ms {
		if strings.EqualFold(m.Label, label) && m.Target != "" {
			return m.Target, nil
		}
	}
	return "", errors.New("マシンが見つからない: " + label + " (設定の [[machines]] か ~/.ssh/config の Host に書く)")
}

// shQuote は sh に渡す単一引用符の文字列にする
func shQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// sshRaw はリモートで sh の1行を実行し、標準出力を out に流す。パスワードの入力待ちで止まらないよう BatchMode にする
func (cfg Config) sshRaw(ctx context.Context, machine, remoteCmd string, out *bytes.Buffer) (string, error) {
	target, err := cfg.sshTargetCtx(ctx, machine)
	if err != nil {
		return "", err
	}
	return runRaw(ctx, out, cfg.SSH, "-o", "BatchMode=yes", "-o", "ConnectTimeout="+sshConnectTimeoutArg(), target, remoteCmd)
}

// remoteHead はリモートのファイルの先頭 n バイトと、大きさ・更新時刻 (epoch 秒) を1回の接続で取る
func (cfg Config) remoteHead(machine, p string, n int) (head []byte, size int64, mt time.Time, err error) {
	ctx, cancel := withCmdTimeout(context.Background(), cfg.App)
	defer cancel()
	q := shQuote(p)
	// 1 行目が「大きさ 更新時刻」(GNU の stat、無ければ BSD の stat)、続きが中身
	cmd := "{ stat -c '%s %Y' -- " + q + " 2>/dev/null || stat -f '%z %m' " + q + "; } && head -c " + strconv.Itoa(n) + " -- " + q
	var out bytes.Buffer
	stderr, err := cfg.sshRaw(ctx, machine, cmd, &out)
	if err != nil {
		return nil, 0, time.Time{}, errors.New(errText(err, stderr))
	}
	b := out.Bytes()
	i := bytes.IndexByte(b, '\n')
	if i < 0 {
		return nil, 0, time.Time{}, errors.New("リモートの応答を読めない")
	}
	f := strings.Fields(string(b[:i]))
	if len(f) == 2 {
		size, _ = strconv.ParseInt(f[0], 10, 64)
		if e, err := strconv.ParseInt(f[1], 10, 64); err == nil {
			mt = time.Unix(e, 0)
		}
	}
	return b[i+1:], size, mt, nil
}

// remoteList はリモートのフォルダの中身をサイズ・更新日時・リンク属性付きで取得する。
// GNU find/ls があれば 1 回の SSH でサイズとエポック秒を取り、無い環境は ls -1p にフォールバックする。
func (cfg Config) remoteList(machine, dir string) ([]item, error) {
	return cfg.remoteListEx(machine, dir, false, SortNameNatural)
}

func (cfg Config) remoteListEx(machine, dir string, showHidden bool, mode SortMode) ([]item, error) {
	timeout := remoteListTimeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	if remoteListHook != nil {
		items, err := remoteListHook(ctx, cfg, machine, dir, showHidden, mode)
		if err != nil {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return nil, fmt.Errorf("接続タイムアウト (%s): %s", timeout.Round(time.Millisecond), formatRemoteURI(machine, dir))
			}
			return nil, err
		}
		return items, nil
	}
	q := shQuote(dir)
	// GNU ls --time-style=+%s または find -printf で属性を一括取得し、失敗時は ls -1p へフォールバック
	allFlag := ""
	if showHidden {
		allFlag = "A"
	}
	cmd := "cd " + q + " && (LC_ALL=C ls -l" + allFlag + " --time-style=+%s 2>/dev/null || { echo __FALLBACK__; ls -1p" + allFlag + "; })"
	var out bytes.Buffer
	stderr, err := cfg.sshRaw(ctx, machine, cmd, &out)
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, fmt.Errorf("接続タイムアウト (%s): %s", timeout.Round(time.Millisecond), formatRemoteURI(machine, dir))
		}
		return nil, errors.New(errText(err, stderr))
	}
	text := strings.ReplaceAll(toUTF8(out.Bytes()), "\r", "")
	baseDir := strings.TrimRight(dir, "/")
	if baseDir == "" && strings.HasPrefix(dir, "/") {
		baseDir = ""
	}
	var items []item
	if strings.Contains(text, "__FALLBACK__\n") {
		_, rest, _ := strings.Cut(text, "__FALLBACK__\n")
		items = parseRemoteLs1p(rest, machine, baseDir, showHidden)
	} else {
		items = parseRemoteLsLong(text, machine, baseDir, showHidden)
	}
	sortEntriesWithMode(items, mode)
	return items, nil
}

func parseRemoteLs1p(text, machine, baseDir string, showHidden bool) []item {
	var items []item
	for _, line := range strings.Split(text, "\n") {
		if line == "" || line == "." || line == ".." || line == "./" || line == "../" {
			continue
		}
		hidden := strings.HasPrefix(line, ".")
		if hidden && !showHidden {
			continue
		}
		it := item{kind: itFile, machine: machine, isHidden: hidden}
		if strings.HasSuffix(line, "/") {
			it.kind = itDir
			line = strings.TrimSuffix(line, "/")
		}
		it.name = line
		it.path = baseDir + "/" + line
		items = append(items, it)
	}
	return items
}

// parseRemoteLsLong は `LC_ALL=C ls -l(A) --time-style=+%s` の出力を解析する。
func parseRemoteLsLong(text, machine, baseDir string, showHidden bool) []item {
	var items []item
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "" || strings.HasPrefix(line, "total ") {
			continue
		}
		// perms links owner group size epoch name...
		fields := strings.Fields(line)
		if len(fields) < 7 {
			continue
		}
		perm := fields[0]
		if len(perm) < 1 {
			continue
		}
		size, _ := strconv.ParseInt(fields[4], 10, 64)
		epoch, err := strconv.ParseInt(fields[5], 10, 64)
		if err != nil {
			continue
		}
		// 6 番目のフィールド (epoch) 以降がファイル名 (空白を含むファイル名対応)
		idx := findFieldStart(line, 6)
		if idx < 0 || idx >= len(line) {
			continue
		}
		name := line[idx:]
		isLink := perm[0] == 'l'
		if isLink {
			if targetIdx := strings.Index(name, " -> "); targetIdx >= 0 {
				name = name[:targetIdx]
			}
		}
		if name == "." || name == ".." || name == "" {
			continue
		}
		hidden := strings.HasPrefix(name, ".")
		if hidden && !showHidden {
			continue
		}
		kind := itFile
		if perm[0] == 'd' {
			kind = itDir
		}
		fullPath := baseDir + "/" + name
		it := item{
			kind:     kind,
			machine:  machine,
			path:     fullPath,
			name:     name,
			size:     size,
			mtime:    time.Unix(epoch, 0),
			hasStat:  true,
			isLink:   isLink,
			isHidden: hidden,
		}
		items = append(items, it)
	}
	return items
}

func findFieldStart(line string, fieldIdx int) int {
	inSpace := true
	count := -1
	for i := 0; i < len(line); i++ {
		c := line[i]
		if c == ' ' || c == '\t' {
			inSpace = true
		} else if inSpace {
			inSpace = false
			count++
			if count == fieldIdx {
				return i
			}
		}
	}
	return -1
}

// remoteCopyToLocal はリモートのファイルをローカルの dstFile へ SSH 経由でコピーする。
func (cfg Config) remoteCopyToLocal(ctx context.Context, machine, remoteFile, localDst string) error {
	target, err := cfg.sshTarget(machine)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(filepath.FromSlash(localDst)), 0o755); err != nil {
		return err
	}
	tmp := filepath.FromSlash(localDst) + ".part"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	stderr, err := runRaw(ctx, f, cfg.SSH, "-o", "BatchMode=yes", "-o", "ConnectTimeout=10", target, "cat "+shQuote(remoteFile))
	f.Close()
	if err != nil {
		_ = os.Remove(tmp)
		return errors.New(errText(err, stderr))
	}
	_ = os.Remove(filepath.FromSlash(localDst))
	return os.Rename(tmp, filepath.FromSlash(localDst))
}

// remoteCopyFromLocal はローカルのファイルをリモートの remoteDst へ SSH 経由で書き込む。
func (cfg Config) remoteCopyFromLocal(ctx context.Context, localFile, machine, remoteDst string) error {
	target, err := cfg.sshTarget(machine)
	if err != nil {
		return err
	}
	f, err := os.Open(filepath.FromSlash(localFile))
	if err != nil {
		return err
	}
	defer f.Close()
	dir := baseDirSlash(remoteDst)
	cmdStr := "mkdir -p " + shQuote(dir) + " && cat > " + shQuote(remoteDst)
	out, stderr, err := runCmdStdin(ctx, f, cfg.SSH, "-o", "BatchMode=yes", "-o", "ConnectTimeout=10", target, cmdStr)
	_ = out
	if err != nil {
		return errors.New(errText(err, stderr))
	}
	return nil
}

func (cfg Config) remoteMkdir(ctx context.Context, machine, dir string) error {
	var out bytes.Buffer
	stderr, err := cfg.sshRaw(ctx, machine, "mkdir -p "+shQuote(dir), &out)
	if err != nil {
		return errors.New(errText(err, stderr))
	}
	return nil
}

func (cfg Config) remoteRemove(ctx context.Context, machine, p string, recursive bool) error {
	var out bytes.Buffer
	flag := ""
	if recursive {
		flag = "-rf "
	}
	stderr, err := cfg.sshRaw(ctx, machine, "rm "+flag+shQuote(p), &out)
	if err != nil {
		return errors.New(errText(err, stderr))
	}
	return nil
}

func (cfg Config) remoteRename(ctx context.Context, machine, oldP, newP string) error {
	var out bytes.Buffer
	stderr, err := cfg.sshRaw(ctx, machine, "mv "+shQuote(oldP)+" "+shQuote(newP), &out)
	if err != nil {
		return errors.New(errText(err, stderr))
	}
	return nil
}

func baseDirSlash(p string) string {
	p = strings.TrimRight(p, "/")
	if i := strings.LastIndexByte(p, '/'); i > 0 {
		return p[:i]
	}
	if strings.HasPrefix(p, "/") {
		return "/"
	}
	return "."
}

var unsafeNameRe = regexp.MustCompile(`[^\p{L}\p{N}._-]+`)

// cachePath は、リモートのファイルを写す手元の場所 (state/view-cache/<マシン>-<パスのハッシュ>-<名前>)
func (cfg Config) cachePath(it item) string {
	h := sha1.Sum([]byte(it.machine + ":" + it.path))
	prefix := unsafeNameRe.ReplaceAllString(it.machine, "_") + "-" + hex.EncodeToString(h[:])[:12]
	name := unsafeNameRe.ReplaceAllString(it.name, "_")
	if name == "" || name == "_" {
		name = "file"
	}
	return filepath.Join(filepath.FromSlash(cfg.Root), "state", "view-cache", prefix+"-"+name)
}

// fetchRemote はリモートのファイルを手元の state/view-cache/ に写して、そのパスを返す
func (cfg Config) fetchRemote(it item) (string, error) {
	dst := cfg.cachePath(it)
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return "", err
	}
	target, err := cfg.sshTarget(it.machine)
	if err != nil {
		return "", err
	}
	// 途中で切れたファイルを残さないよう、一時ファイルに写してから名前を替える
	// (プレビューの画像と開く操作が同時に写しても重ならないよう、一時ファイルの名前は毎回変える)
	f, err := os.CreateTemp(filepath.Dir(dst), filepath.Base(dst)+".*.part")
	if err != nil {
		return "", err
	}
	tmp := f.Name()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	stderr, err := runRaw(ctx, f, cfg.SSH, "-o", "BatchMode=yes", "-o", "ConnectTimeout=10", target, "cat "+shQuote(it.path))
	f.Close()
	if err != nil {
		os.Remove(tmp)
		return "", errors.New("取得できない: " + it.machine + ":" + it.path + " (" + errText(err, stderr) + ")")
	}
	os.Remove(dst)
	if err := os.Rename(tmp, dst); err != nil {
		return "", err
	}
	return dst, nil
}

// fetchRemoteCached は fetchRemote と同じだが、手元の写しが同じ大きさで、リモートの更新時刻より新しければ写し直さない
// (画像のプレビューで、選び直すたびに ssh で写さないため)
func (cfg Config) fetchRemoteCached(it item, size int64, mt time.Time) (string, error) {
	dst := cfg.cachePath(it)
	if fi, err := os.Stat(dst); err == nil && fi.Size() == size && !fi.ModTime().Before(mt) {
		return dst, nil
	}
	return cfg.fetchRemote(it)
}
