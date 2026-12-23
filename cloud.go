package main

// クラウドの同期フォルダ (Box Drive・OneDrive・Dropbox・Google ドライブ・iCloud Drive) を参照しやすくする。
//
// - オンラインのみのファイル (中身が手元に無く、読むとダウンロードが走るもの) は、一覧に印を付け、
//   カーソルを合わせただけではプレビューしない。Alt+Y (CloudFetchPreview) で確認してから取る。
//   見分け方は中身を読まない属性だけ (Windows: OFFLINE・RECALL_ON_OPEN・RECALL_ON_DATA_ACCESS、macOS: SF_DATALESS。attrs_*.go)
// - ドライブ一覧 (Alt+L) と登録ディレクトリ (G) に、この PC のクラウドの同期フォルダを自動で出す

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// cloudFetchMaxBytes を超えるオンラインのみのファイルは、プレビューのためにはダウンロードしない (Enter で開く)
const cloudFetchMaxBytes = 32 << 20

// cloudAutoPreview は、オンラインのみのファイルを確認なしにプレビューしてよいか (設定 general.cloud_preview_kb 以下のテキスト)
func cloudAutoPreview(cfg Config, name string, size int64) bool {
	if cfg.CloudPreviewKB <= 0 || size > int64(cfg.CloudPreviewKB)*1024 {
		return false
	}
	ext := strings.ToLower(filepath.Ext(name))
	if _, bin := binaryExt[ext]; bin {
		return false
	}
	return !isImageFile(name) && !isMediaFile(name)
}

// cloudOnlyPreview は、オンラインのみのファイルの中身を読まずに作るプレビュー
func cloudOnlyPreview(name string, size int64, mt time.Time) preview {
	ext := strings.ToLower(filepath.Ext(name))
	if _, bin := binaryExt[ext]; bin && !isImageFile(name) {
		// 拡張子でテキストでないと分かるもの (PDF・Office など) は、中身を読まなくても同じプレビューになる
		p := buildPreview(name, size, mt, nil)
		p.info += " · オンラインのみ"
		p.note = "テキストではないため、中身は出さない。オンラインのみのファイルなので、Enter で開くとダウンロードされる"
		return p
	}
	p := preview{loaded: true, kind: "cloud"}
	p.info = strings.Join([]string{humanSize(size), "更新 " + fmtTime(mt), "オンラインのみ"}, " · ")
	if size > cloudFetchMaxBytes {
		p.note = "オンラインのみのファイル (クラウドの同期フォルダ)。中身を読むとダウンロードが走るので、プレビューしない (" +
			humanSize(cloudFetchMaxBytes) + " を超えるため Alt+Y でも取らない)。Enter で開くとダウンロードされる"
		return p
	}
	p.note = "オンラインのみのファイル (クラウドの同期フォルダ)。中身を読むとダウンロードが走るので、プレビューしない。" +
		"Alt+Y でダウンロードしてプレビュー (確認あり)。Enter で開くとダウンロードされる"
	return p
}

// cloudFetchPreview はオンラインのみのファイルをダウンロードしてプレビューに出す (CloudFetchPreview・Alt+Y)
func (m *model) cloudFetchPreview(it item, confirmed bool) tea.Cmd {
	switch {
	case it.kind != itFile || it.remote() || it.inZip():
		m.setStatus("この PC のファイルではない", true)
		return nil
	case !it.cloudOnly && !localCloudOnly(filepath.FromSlash(it.path), nil):
		m.setStatus("オンラインのみのファイルではない (中身は手元にある): "+it.name, false)
		return nil
	case it.size > cloudFetchMaxBytes:
		m.setStatus(fmt.Sprintf("大きいのでプレビューのためにはダウンロードしない (%s。%s まで)。Enter で開く", humanSize(it.size), humanSize(cloudFetchMaxBytes)), true)
		return nil
	}
	if !confirmed {
		m.ov = overlayState{
			kind:       ovConfirm,
			title:      "ダウンロードの確認",
			cnfPurpose: cnfCloudFetch,
			cnfPrompt:  fmt.Sprintf("オンラインのみのファイル [%s] (%s) をダウンロードしてプレビューしますか？", it.name, humanSize(it.size)),
			openItem:   it,
		}
		return nil
	}
	key := it.key()
	if m.cloudFetched == nil {
		m.cloudFetched = map[string]bool{}
	}
	m.cloudFetched[key] = true
	delete(m.previews, key)
	delete(m.loading, key)
	m.setStatus("ダウンロードしてプレビューする: "+it.name, false)
	return m.ensurePreview()
}

// cloudDir はこの PC のクラウドの同期フォルダ
type cloudDir struct {
	Label string // 例: "Box Drive"・"OneDrive - 会社名"
	Path  string // 区切りは /
}

var (
	findCloudDirs  = cloudSyncDirs // テストで差し替える
	cloudDirsOnce  sync.Once
	cloudDirsCache []cloudDir
)

// cachedCloudDirs は cloudSyncDirs の結果を覚えておく (ドライブ一覧を開くたびに探さない)
func cachedCloudDirs() []cloudDir {
	cloudDirsOnce.Do(func() { cloudDirsCache = findCloudDirs() })
	return cloudDirsCache
}

// insideCloudDir は、パスがクラウドの同期フォルダ (またはその中) か。
// Box Drive は、まだ一覧を取っていないフォルダでは無いファイルの Stat にも 1 秒ほどかかる (クラウドに問い合わせる) ため、
// フォルダを開くたびに走る探し物 (.nyancli.toml・git) をここでは省く
func insideCloudDir(p string) bool {
	return insideCloudDirOf(p, cachedCloudDirs(), runtime.GOOS)
}

// statUnlessCloud は dir がクラウドの同期フォルダの中なら調べずに「無い」とし、それ以外は os.Stat(p) を返す
func statUnlessCloud(p, dir string) (os.FileInfo, error) {
	if insideCloudDir(dir) {
		return nil, os.ErrNotExist
	}
	return os.Stat(p)
}

func insideCloudDirOf(p string, dirs []cloudDir, goos string) bool {
	norm := func(s string) string {
		s = strings.TrimRight(filepath.ToSlash(filepath.Clean(s)), "/")
		if goos == "windows" || goos == "darwin" {
			s = strings.ToLower(s)
		}
		return s
	}
	np := norm(p)
	for _, d := range dirs {
		root := norm(d.Path)
		if root != "" && (np == root || strings.HasPrefix(np, root+"/")) {
			return true
		}
	}
	return false
}

// cloudSyncDirs はこの PC のクラウドの同期フォルダを見つける (起動時に 1 回。中身は読まず、フォルダがあるかだけを見る)
func cloudSyncDirs() []cloudDir {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil
	}
	return detectCloudDirs(runtime.GOOS, home, os.Getenv, readDirNames, isDirPath)
}

func readDirNames(dir string) []string {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	names := make([]string, 0, len(ents))
	for _, e := range ents {
		names = append(names, e.Name())
	}
	return names
}

func isDirPath(p string) bool {
	st, err := os.Stat(p) // ジャンクション (Box Drive の ~/Box) も辿る
	return err == nil && st.IsDir()
}

// detectCloudDirs は OS ごとの決まった置き場所から、クラウドの同期フォルダを探す (テストのため OS とファイルの操作を引数で受ける)
func detectCloudDirs(goos, home string, getenv func(string) string, readDir func(string) []string, isDir func(string) bool) []cloudDir {
	var out []cloudDir
	seen := map[string]bool{}
	add := func(label, p string) {
		if p == "" || !isDir(p) {
			return
		}
		k := strings.ToLower(filepath.ToSlash(filepath.Clean(p)))
		if seen[k] {
			return
		}
		seen[k] = true
		out = append(out, cloudDir{Label: label, Path: filepath.ToSlash(filepath.Clean(p))})
	}
	join := func(elem ...string) string { return filepath.Join(append([]string{home}, elem...)...) }
	homeNames := readDir(home)
	sort.Strings(homeNames)
	switch goos {
	case "windows":
		add("Box Drive", join("Box"))
		for _, ev := range []string{"OneDriveCommercial", "OneDriveConsumer", "OneDrive"} {
			if p := getenv(ev); p != "" {
				add(filepath.Base(p), p)
			}
		}
		for _, n := range homeNames {
			if n == "OneDrive" || strings.HasPrefix(n, "OneDrive - ") {
				add(n, join(n))
			}
		}
		add("Dropbox", join("Dropbox"))
		add("Google ドライブ", join("Google Drive"))
		add("iCloud Drive", join("iCloudDrive"))
	case "darwin":
		// macOS の File Provider の同期フォルダ (Box・OneDrive・Google ドライブ・Dropbox など) はここに並ぶ
		cs := join("Library", "CloudStorage")
		names := readDir(cs)
		sort.Strings(names)
		for _, n := range names {
			add(cloudStorageLabel(n), filepath.Join(cs, n))
		}
		add("iCloud Drive", join("Library", "Mobile Documents", "com~apple~CloudDocs"))
		add("Box Drive", join("Box"))
		add("Dropbox", join("Dropbox"))
	default:
		add("Dropbox", join("Dropbox"))
		add("OneDrive", join("OneDrive"))
		add("Box", join("Box"))
		add("Google ドライブ", join("Google Drive"))
		add("pCloud Drive", join("pCloudDrive"))
	}
	return out
}

// cloudStorageLabel は ~/Library/CloudStorage の名前 (例: "Box-Box"・"OneDrive-Personal"・"GoogleDrive-<アカウント>") を表示名にする
func cloudStorageLabel(name string) string {
	prov, acct, _ := strings.Cut(name, "-")
	switch prov {
	case "Box":
		prov = "Box Drive"
	case "GoogleDrive":
		prov = "Google ドライブ"
	}
	if acct == "" || acct == "Box" {
		return prov
	}
	return prov + " (" + acct + ")"
}

// cloudRegDirs はクラウドの同期フォルダを、登録ディレクトリ (G) の組み込みの項目にする
func cloudRegDirs(dirs []cloudDir) []RegDirEntry {
	out := make([]RegDirEntry, 0, len(dirs))
	for _, d := range dirs {
		out = append(out, RegDirEntry{Label: d.Label + " (クラウド)", Path: d.Path, Source: "builtin"})
	}
	return out
}
