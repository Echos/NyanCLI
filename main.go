// NyanCLI は端末と窓で動く 2 画面ファイラー。
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/mattn/go-runewidth"
	"github.com/muesli/termenv"
)

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

const version = "0.3.0"

func init() {
	// テスト・CLI とも東アジアの「幅があいまいな文字」を幅1で統一する (--ascii 指定時は ASCII 文字へ切替)
	runewidth.DefaultCondition.EastAsianWidth = false
}

type Config struct {
	Root   string // 設定と記録を置くフォルダ (区切りは /。userHomeDir)
	SSH    string // リモートのファイルを読む ssh
	DryRun bool
	// CloudPreviewKB は、オンラインのみのファイルを確認なしにプレビューする大きさの上限 (KB。0 なら常に確認する)。設定 general.cloud_preview_kb から写す
	CloudPreviewKB int
	// HistoryFile は履歴の保存先 (--history-file / NYANCLI_HISTORY。空なら <Root>/state/history.json)。
	// dry-run では、これを指定したときだけ履歴を書く
	HistoryFile string
	ASCII       bool
	Images      bool   // 画像を Kitty graphics でプレビューに出す (端末への問い合わせの後に決まる)
	StartLeft   string // -L: 左の画面の最初の場所
	StartRight  string // -R: 右の画面の最初の場所
	StartCmd    string // -X: 起動直後に実行するコマンド
	Single      bool   // --single: 1 画面+大プレビューで起動
	ConfigPath  string // --config: 追加で読み込む TOML 設定ファイル
	App         *AppConfig
}

// launchOpts は起動引数を読んだ結果。TUI (tuiMain) と GUI 版 (guiMain、ビルドタグ gui) で同じ引数を使う
type launchOpts struct {
	cfg                                        Config
	dumpConfig, snapshot, showEnv, showVersion *bool
	trueColor, noIcons, noImages               *bool
	importNyan, theme, images, cell, size      *string
	imageID                                    *int
}

// parseLaunch は起動引数を読む (flag.CommandLine を使う)
func parseLaunch() *launchOpts {
	l := &launchOpts{}
	flag.StringVar(&l.cfg.SSH, "ssh", "", "リモートのファイルを取る ssh (既定は環境変数 NYANCLI_SSH_DIR の ssh、Windows の OpenSSH-Win64、PATH の順)")
	flag.BoolVar(&l.cfg.DryRun, "dry-run", false, "開く・リモートから写す操作を実行せず、実行するはずの内容を表示するだけにする")
	flag.StringVar(&l.cfg.HistoryFile, "history-file", os.Getenv("NYANCLI_HISTORY"), "履歴を保存するファイル (既定は設定のフォルダの state/history.json。環境変数 NYANCLI_HISTORY。dry-run でも指定すれば書く)")
	flag.BoolVar(&l.cfg.ASCII, "ascii", os.Getenv("NYANCLI_ASCII") == "1", "枠や印を ASCII で描く (幅があいまいな文字を全角で出す端末用。環境変数 NYANCLI_ASCII=1)")
	flag.StringVar(&l.cfg.StartLeft, "L", "", "左ペインの初期パス (この PC のパス / machine:/path)")
	flag.StringVar(&l.cfg.StartRight, "R", "", "右ペインの初期パス (この PC のパス / machine:/path)")
	flag.StringVar(&l.cfg.StartCmd, "X", "", "起動直後に実行するコマンド (例: LayoutWidePreview)")
	flag.BoolVar(&l.cfg.Single, "single", false, "1 画面+大プレビューで起動")
	flag.StringVar(&l.cfg.ConfigPath, "config", "", "読み込む設定 TOML ファイルのパス")
	l.dumpConfig = flag.Bool("dump-config", false, "既定の設定ファイル (TOML) を標準出力へ出して終わる")
	l.importNyan = flag.String("import-nyanfi", "", "指定した NyanFi.INI / TAGDATA.TXT / WORKLIST.nwl を変換・取り込みして終わる (元ファイルは変更しない)")
	l.theme = flag.String("theme", envOr("NYANCLI_THEME", "auto"), "配色: auto (端末の背景色から判断。分からなければ dark) / dark / light (環境変数 NYANCLI_THEME)")
	l.trueColor = flag.Bool("truecolor", os.Getenv("NYANCLI_TRUECOLOR") == "1", "端末の判定 (COLORTERM 等) によらず true color (#RRGGBB) で色を出す (環境変数 NYANCLI_TRUECOLOR=1)")
	l.noIcons = flag.Bool("no-icons", os.Getenv("NYANCLI_ICONS") == "0", "ファイルのアイコン (Nerd Font) を出さない (Nerd Font の無い端末用。環境変数 NYANCLI_ICONS=0。--ascii でも出さない)")
	l.images = flag.String("images", envOr("NYANCLI_IMAGES", "auto"), "画像のプレビュー (Kitty graphics): auto (端末に問い合わせて決める) / on (問い合わせによらず出す) / off (環境変数 NYANCLI_IMAGES。0・1 も可)")
	l.noImages = flag.Bool("no-images", false, "画像を Kitty graphics で出さない (--images off と同じ)")
	l.cell = flag.String("cell", "", "セルのピクセル数 WxH (例 8x16)。既定は端末に問い合わせる (応答が無ければ 9x19)")
	l.imageID = flag.Int("image-id", defaultImageID, "Kitty graphics の画像 ID (問い合わせにこの番号、画像に +1 を使う)")
	l.snapshot = flag.Bool("snapshot", false, "1画面分を標準出力に色の制御文字つきで描いて終わる (動作確認用。NO_COLOR があれば色なし)")
	l.size = flag.String("size", "160x45", "--snapshot の幅x高さ")
	l.showEnv = flag.Bool("env", false, "設定のフォルダ・ssh・色・画像の出し方を出して終わる")
	l.showVersion = flag.Bool("version", false, "バージョンを出して終わる")
	flag.Usage = func() {
		fmt.Fprint(flag.CommandLine.Output(), "usage: nyancli [flags] [開くフォルダ]\n  フォルダを書くと左の画面で開く。省くとホームを開く\n\nflags:\n")
		flag.PrintDefaults()
	}
	flag.Parse()
	return l
}

func tuiMain() {
	portable := applyPortableHome() // 実行ファイルの横に nyancli-data があれば、設定と記録をそこに置く
	l := parseLaunch()
	cfg := l.cfg
	dumpConfig, importNyan, theme, trueColor, noIcons := l.dumpConfig, l.importNyan, l.theme, l.trueColor, l.noIcons
	images, noImages, cell, imageID, snapshot, size := l.images, l.noImages, l.cell, l.imageID, l.snapshot, l.size
	showEnv, showVersion := l.showEnv, l.showVersion
	if *showVersion {
		fmt.Println("nyancli", version)
		return
	}
	if *dumpConfig {
		fmt.Print(defaultFilerTOML())
		return
	}
	if *importNyan != "" {
		out, _, err := importNyanFiAuto(*importNyan, dataRoot())
		if err != nil {
			die("NyanFi ファイル読込失敗: %v", err)
		}
		fmt.Print(out)
		return
	}
	if flag.NArg() > 1 {
		flag.Usage()
		os.Exit(2)
	}

	cfg.prepare(flag.Arg(0))
	// 色はすべて true color で指定している。端末が 256 色以下と判定されると近い番号に置き換わり、
	// その番号を端末の配色が別の色にしていると読めなくなることがあるため、判定が外れる端末では --truecolor で強制する
	// --snapshot も true color で出す
	if *trueColor || (*snapshot && os.Getenv("NO_COLOR") == "") {
		lipgloss.SetColorProfile(termenv.TrueColor)
	}
	if *showEnv {
		profile := map[termenv.Profile]string{termenv.TrueColor: "truecolor", termenv.ANSI256: "256 色 (#RRGGBB を近い番号に置き換える。--truecolor で強制できる)", termenv.ANSI: "16 色", termenv.Ascii: "色なし"}
		home := cfg.Root
		if portable != "" {
			home += " (持ち運び用。実行ファイルの横の " + portableDataDir + ")"
		}
		fmt.Printf("home\t%s\nssh\t%s\nos\t%s/%s\ncolor\t%s (TERM=%s COLORTERM=%s)\nicons\t%v\n",
			home, cfg.SSH, runtime.GOOS, runtime.GOARCH,
			profile[lipgloss.ColorProfile()], os.Getenv("TERM"), os.Getenv("COLORTERM"), !(*noIcons || cfg.ASCII))
		im, err := imageMode(*images, *noImages)
		if err != nil {
			die("%v", err)
		}
		fmt.Printf("images\t%s\n", describeImages(im, *cell, *imageID))
		return
	}

	// 東アジアの「幅があいまいな文字」(罫線・矢印・… 等) は幅1で数える。
	// 端末がこれらを全角で出す場合は --ascii で枠や印を ASCII にする
	runewidth.DefaultCondition.EastAsianWidth = false
	if cfg.ASCII {
		useASCII()
	}
	showIcons = !(*noIcons || cfg.ASCII)
	// 背景色の判定は、Bubble Tea がキー入力を読み始める前に一度だけ済ませる
	// (端末への問い合わせの応答がキー入力に混ざらないように)
	switch *theme {
	case "dark":
		lipgloss.SetHasDarkBackground(true)
	case "light":
		lipgloss.SetHasDarkBackground(false)
	case "auto":
		lipgloss.SetHasDarkBackground(lipgloss.HasDarkBackground())
	default:
		die("--theme は auto / dark / light: %s", *theme)
	}

	// 子プロセスが Git Bash (MSYS) のプログラムでも、/home/... のようなリモートのパスを Windows のパスに変換されないようにする
	os.Setenv("MSYS_NO_PATHCONV", "1")

	im, err := imageMode(*images, *noImages)
	if err != nil {
		die("%v", err)
	}
	var out *termOut
	var kit *kittyState
	startNote := ""
	if im != "off" && !*snapshot {
		r := probeTerminal(*imageID, 1500*time.Millisecond)
		if r.kitty || im == "on" {
			cw, ch := cellSize(r, *cell)
			out = newTermOut(os.Stdout, *imageID+1)
			kit = newKittyState(out, *imageID+1, cw, ch, lipgloss.HasDarkBackground())
			cfg.Images = true
		} else {
			startNote = "Kitty graphics に応答が無いため、画像は情報だけ出す (--images on で強制)"
		}
	}

	m := newModel(cfg)
	m.kit = kit
	if cfg.StartCmd != "" {
		_ = m.executeCommandString(cfg.StartCmd, false)
	}
	if startNote != "" {
		m.setStatus(startNote, false)
	}
	if *snapshot {
		w, h := 160, 45
		if a, b, ok := strings.Cut(*size, "x"); ok {
			w, _ = strconv.Atoi(a)
			h, _ = strconv.Atoi(b)
		}
		m.w, m.h = w, h
		t := m.activeTab()
		m.rebuildPaneRows(&t.Panes[0], m.listHeight())
		m.rebuildPaneRows(&t.Panes[1], m.listHeight())
		m.previewSync()
		fmt.Println(m.View())
		m.flushHistory() // 裏で書いている履歴を書き終えてから終わる (途中の一時ファイルを残さない)
		return
	}
	opts := []tea.ProgramOption{tea.WithAltScreen()}
	if m.appCfg != nil && m.appCfg.General.TUIMouse {
		opts = append(opts, tea.WithMouseCellMotion()) // パス欄のクリックで編集など (mouse.go)
	}
	if out != nil {
		opts = append(opts, tea.WithOutput(out))
	}
	defer killAllManagedProcesses()
	_, err = tea.NewProgram(m, opts...).Run()
	m.flushHistory() // 裏で書いている履歴を書き終えてから終わる
	killAllManagedProcesses()
	if out != nil {
		out.clear() // 端末に画像を残さない
	}
	if err != nil {
		die("%v", err)
	}
}

// imageMode は --images・--no-images・NYANCLI_IMAGES から auto / on / off を決める
func imageMode(v string, no bool) (string, error) {
	if no {
		return "off", nil
	}
	switch strings.ToLower(v) {
	case "auto", "":
		return "auto", nil
	case "on", "1", "true", "yes":
		return "on", nil
	case "off", "0", "false", "no":
		return "off", nil
	}
	return "", fmt.Errorf("--images は auto / on / off: %s", v)
}

// cellSize はセルのピクセル数 (--cell → 端末の応答 → 9x19 の順)
func cellSize(r probeResult, flagCell string) (int, int) {
	if a, b, ok := strings.Cut(strings.ToLower(flagCell), "x"); ok {
		w, e1 := strconv.Atoi(a)
		h, e2 := strconv.Atoi(b)
		if e1 == nil && e2 == nil && w > 0 && h > 0 {
			return w, h
		}
	}
	if r.cw > 0 && r.ch > 0 {
		return r.cw, r.ch
	}
	return 9, 19
}

// describeImages は --env 用。端末に問い合わせた結果を返す
func describeImages(im, flagCell string, id int) string {
	if im == "off" {
		return "off"
	}
	r := probeTerminal(id, 1500*time.Millisecond)
	cw, ch := cellSize(r, flagCell)
	src := r.src
	switch {
	case flagCell != "":
		src = "--cell"
	case src == "":
		src = "既定"
	}
	s := fmt.Sprintf("%s (Kitty graphics の応答 %v、セル %dx%d (%s)、画像 ID %d", im, r.kitty, cw, ch, src, id+1)
	if r.err != "" {
		s += "、" + r.err
	}
	return s + ")"
}

func die(format string, a ...any) {
	fmt.Fprintf(os.Stderr, "nyancli: "+format+"\n", a...)
	os.Exit(1)
}

// prepare は設定のフォルダと ssh を決める。dir がフォルダで -L が無ければ、左の画面でそこを開く
func (cfg *Config) prepare(dir string) {
	cfg.Root = dataRoot()
	if cfg.SSH == "" {
		cfg.SSH = findSSH()
	}
	if dir != "" && cfg.StartLeft == "" {
		if st, err := os.Stat(dir); err == nil && st.IsDir() {
			cfg.StartLeft = filepath.ToSlash(dir)
		}
	}
}
