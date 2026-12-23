package main

// 設定と記録の置き場所

import (
	"os"
	"path/filepath"
)

const (
	appDirName      = "nyancli"            // OS のユーザー設定・キャッシュのフォルダの下に作るフォルダ
	portableDataDir = "nyancli-data"       // 実行ファイルの横にあれば、設定・履歴・窓の位置・キャッシュをすべてここに置く
	configFileName  = "nyancli.toml"       // 手で書く設定
	localConfigName = "nyancli.local.toml" // オプション画面・登録ディレクトリの保存先 (state/ の下)
)

// userHomeDir は設定と記録のフォルダ。環境変数 NYANCLI_HOME があればそこ、無ければ OS のユーザー設定のフォルダの下の nyancli
// (Windows は %APPDATA%、Linux は ~/.config、macOS は ~/Library/Application Support)。分からなければ空
func userHomeDir() string {
	if v := os.Getenv("NYANCLI_HOME"); v != "" {
		return filepath.Clean(v)
	}
	if uc, err := os.UserConfigDir(); err == nil && uc != "" {
		return filepath.Join(uc, appDirName)
	}
	return ""
}

// dataRoot は userHomeDir を用意して返す (区切りは /)
func dataRoot() string {
	dir := userHomeDir()
	if dir == "" {
		dir = filepath.Join(os.TempDir(), appDirName)
	}
	_ = os.MkdirAll(filepath.Join(dir, "state"), 0o755)
	return filepath.ToSlash(dir)
}

// localCacheDir はこの PC だけの置き場所 (窓の位置・サムネイルなど)。NYANCLI_HOME があればそこ
func localCacheDir() string {
	if v := os.Getenv("NYANCLI_HOME"); v != "" {
		return filepath.Clean(v)
	}
	d, err := os.UserCacheDir()
	if err != nil || d == "" {
		d = os.TempDir()
	}
	return filepath.Join(d, appDirName)
}

// applyPortableHome は、NYANCLI_HOME が無く、実行ファイルの横に nyancli-data フォルダがあれば、NYANCLI_HOME をそこにする
// (起動の最初に呼ぶ)。使うことにしたフォルダを返す (使わなければ空)
func applyPortableHome() string {
	if os.Getenv("NYANCLI_HOME") != "" {
		return ""
	}
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		exe = r
	}
	dir := portableHomeIn(filepath.Dir(exe))
	if dir != "" {
		_ = os.Setenv("NYANCLI_HOME", dir)
	}
	return dir
}

// portableHomeIn は exeDir に持ち運び用のフォルダがあればそのパス、無ければ空
func portableHomeIn(exeDir string) string {
	dir := filepath.Join(exeDir, portableDataDir)
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return ""
	}
	return dir
}
