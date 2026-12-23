package main

// サムネイルをディスクに保存する。同じフォルダを開き直したとき・ファイラーを起動し直したときに、
// 画像を読み直さずにすぐ出す。
//   - 置き場所はこの PC のキャッシュのフォルダ (Windows は %LOCALAPPDATA%\nyancli\thumbs。NYANCLI_HOME があればその下の thumbs)
//   - 名前は、元のファイルのパス・大きさ・更新日時と、サムネイルの大きさ・背景の色などから作る。元のファイルが変わると
//     名前が変わるので作り直しになる (古いものは使われなくなり、掃除で消える)
//   - 手元のファイルだけを保存する。リモート (ssh で写した一時ファイル)・アーカイブの中 (取り出した一時ファイル) は保存しない
//     (元がこの PC に無いものの縮小画像を残さないため。一時ファイルの更新日時は元のファイルと一致しない)
//   - 容量の上限 ([preview] thumb_disk_mb) を超えたら、使っていない古いものから消す
//   - [preview] thumb_disk_cache = false で使わない (読み書きしない)

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"image/color"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

const thumbDiskVersion = "1" // サムネイルの作り方を変えたら上げる (前の版のものは使われなくなる)

type thumbDiskStore struct {
	mu       sync.Mutex
	dir      string // 空なら使わない
	maxBytes int64
	written  int64 // 前の掃除から書いた量
	cleaning bool
	hits     atomic.Int64
	writes   atomic.Int64
	// keepNewer より新しく使った (更新日時の新しい) ものは、上限を超えていても消さない。
	// 動画のキャッシュは、パスを返してから表示が読むまでの間に消さないために使う (0 なら制限なし)
	keepNewer time.Duration
}

var thumbDisk = &thumbDiskStore{}

// thumbDiskDir は既定の置き場所
func thumbDiskDir() string { return filepath.Join(localCacheDir(), "thumbs") }

// configure は設定を反映する (dir が空なら使わない)。初めて使うときに、上限を超えていれば裏で掃除する
func (s *thumbDiskStore) configure(dir string, maxBytes int64) {
	s.mu.Lock()
	changed := s.dir != dir
	s.dir, s.maxBytes = dir, maxBytes
	s.mu.Unlock()
	if changed && dir != "" {
		go s.cleanup()
	}
}

// thumbDiskKey はサムネイル 1 枚の名前。元のファイルの大きさ・更新日時が変わると変わる
func thumbDiskKey(pl imgPlan, bg color.Color) (string, bool) {
	fi, err := os.Stat(pl.src.path)
	if err != nil || !fi.Mode().IsRegular() {
		return "", false
	}
	abs, err := filepath.Abs(pl.src.path)
	if err != nil {
		return "", false
	}
	r, g, b, _ := bg.RGBA()
	k := fmt.Sprintf("v%s|%s|%d|%d|%dx%d|%dx%d|%dx%d|%d|%d|%02x%02x%02x", thumbDiskVersion, filepath.ToSlash(abs), fi.Size(),
		fi.ModTime().UnixNano(), pl.tw, pl.th, pl.c, pl.r, pl.cw, pl.ch, pl.src.orient, pl.maxBytes, r>>8, g>>8, b>>8)
	sum := sha256.Sum256([]byte(k))
	return hex.EncodeToString(sum[:]), true
}

func (s *thumbDiskStore) path(key string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dir == "" {
		return ""
	}
	return filepath.Join(s.dir, key[:2], key+".png")
}

// load は保存してあるサムネイル (PNG) を返す。使った印に更新日時を今にする (掃除で残すため)
func (s *thumbDiskStore) load(key string) ([]byte, bool) {
	p := s.path(key)
	if p == "" {
		return nil, false
	}
	b, err := os.ReadFile(p)
	if err != nil || len(b) < 8 || string(b[1:4]) != "PNG" {
		return nil, false
	}
	now := time.Now()
	_ = os.Chtimes(p, now, now)
	s.hits.Add(1)
	return b, true
}

// save はサムネイルを書く (一時ファイルに書いてから名前を変える。失敗しても表示には影響しない)
func (s *thumbDiskStore) save(key string, png []byte) {
	p := s.path(key)
	if p == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return
	}
	tmp := fmt.Sprintf("%s.%d.tmp", p, time.Now().UnixNano())
	if err := os.WriteFile(tmp, png, 0o644); err != nil {
		os.Remove(tmp)
		return
	}
	if err := os.Rename(tmp, p); err != nil {
		os.Remove(tmp)
		return
	}
	s.writes.Add(1)
	s.noteWritten(int64(len(png)))
}

// noteWritten は n バイト書いたことを数え、前の掃除から上限の 1 割を書いたら裏で掃除する
// (ファイルを自分で書く使い方 (動画のキャッシュ) からも呼ぶ)
func (s *thumbDiskStore) noteWritten(n int64) {
	s.mu.Lock()
	s.written += n
	over := s.dir != "" && s.maxBytes > 0 && s.written > s.maxBytes/10 // 上限の 1 割を書いたら掃除する
	s.mu.Unlock()
	if over {
		go s.cleanup()
	}
}

// cleanup は合計が上限を超えていたら、使っていない (更新日時の古い) ものから上限の 8 割まで消す。
// 書きかけの一時ファイルが 1 時間以上残っていれば消す
func (s *thumbDiskStore) cleanup() {
	s.mu.Lock()
	dir, limit := s.dir, s.maxBytes
	if dir == "" || s.cleaning {
		s.mu.Unlock()
		return
	}
	s.cleaning, s.written = true, 0
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.cleaning = false
		s.mu.Unlock()
	}()
	type ent struct {
		path string
		size int64
		mt   time.Time
	}
	var all []ent
	var total int64
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return nil
		}
		switch filepath.Ext(p) {
		case ".tmp":
			if time.Since(fi.ModTime()) > time.Hour {
				os.Remove(p)
			}
		case ".png":
			all = append(all, ent{p, fi.Size(), fi.ModTime()})
			total += fi.Size()
		}
		return nil
	})
	if limit <= 0 || total <= limit {
		return
	}
	slices.SortFunc(all, func(a, b ent) int { return a.mt.Compare(b.mt) })
	for _, e := range all {
		if total <= limit*8/10 {
			break
		}
		if s.keepNewer > 0 && time.Since(e.mt) < s.keepNewer {
			break // 古い順なので、ここから先はすべて直近に使ったもの
		}
		if os.Remove(e.path) == nil {
			total -= e.size
		}
	}
}

// applyImageSettings は画像の読み込みとサムネイルの保存の設定を反映する
func applyImageSettings(app *AppConfig) {
	if app == nil {
		return
	}
	wicEnabled.Store(app.Preview.UseWIC)
	dir := ""
	if app.Preview.ThumbDiskCache {
		dir = thumbDiskDirOverride
		if dir == "" {
			dir = thumbDiskDir()
		}
	}
	thumbDisk.configure(dir, int64(max(16, app.Preview.ThumbDiskMB))<<20)
}

// thumbDiskDirOverride は試験で置き場所を一時フォルダに変える
var thumbDiskDirOverride string
