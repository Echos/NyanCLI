//go:build gui && windows

package main

// GUI 版 nyancli-gui.exe の入口。Wails v2 (WebView2) の窓の中で xterm.js に今の画面を描き、
// 本体 (Bubble Tea の model) は同じプロセスで動かす。機能・機能名・キー割り当て・設定は TUI と共有する。
// ビルド: CGO_ENABLED=0 go build -tags gui,desktop,production -ldflags "-H windowsgui" -o nyancli-gui.exe .

import (
	"bytes"
	"context"
	"embed"
	"flag"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/mattn/go-runewidth"
	"github.com/muesli/termenv"
	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/windows"
	wruntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

//go:embed all:gui/frontend
var guiAssets embed.FS

func main() { guiMain() }

// FilerApp は窓 (JavaScript) から呼ばれる口
type FilerApp struct {
	ctx    context.Context
	l      *launchOpts
	cfg    Config
	gui    GUIConfig // [gui] (フォント)
	note   string    // 起動時に状態行に出す説明
	dark   bool
	images *guiImages
	screen *guiScreen
	dbg    *guiDebug
	t0     time.Time

	mu      sync.Mutex
	anchor  [2]int // 選んでいる行の下の位置 (窓の中の装置の画素。-1 は無し)。OS の右クリックメニューを出す
	prog    *tea.Program
	done    chan struct{}
	frames  int
	firstAt time.Duration
}

// guiFrontConfig は窓の見た目の設定 (Config で JavaScript へ渡す)
type guiFrontConfig struct {
	FontFamily string            `json:"fontFamily"`
	FontSize   int               `json:"fontSize"`
	Background string            `json:"background"`
	Theme      map[string]string `json:"theme"`
}

func guiMain() {
	t0 := time.Now()
	guiMode = true
	applyPortableHome() // exe の横に nyancli-data があれば、設定・記録・窓の位置・キャッシュをそこに置く
	// 引数の誤り・--help は、標準エラーが無いのでダイアログで出す
	var flagOut bytes.Buffer
	flag.CommandLine.Init("nyancli-gui", flag.ContinueOnError)
	flag.CommandLine.SetOutput(&flagOut)
	l := parseLaunch()
	if flagOut.Len() > 0 {
		guiMessageBox("NyanCLI", flagOut.String())
		os.Exit(2)
	}
	cfg := l.cfg
	crashNote := setupCrashLog()
	cfg.prepare(flag.Arg(0))
	applyGUILastDirs(&cfg, guiLastDirsPath()) // 引数で指定していない画面は、前回終わったときのフォルダで開く (gui_lastdirs.go)
	runewidth.DefaultCondition.EastAsianWidth = false
	if cfg.ASCII {
		useASCII()
	}
	showIcons = !(*l.noIcons || cfg.ASCII)
	lipgloss.SetColorProfile(termenv.TrueColor)
	dark := *l.theme != "light"
	lipgloss.SetHasDarkBackground(dark)
	os.Setenv("MSYS_NO_PATHCONV", "1")

	appCfg, _ := loadAppConfig(cfg.Root, cfg.ConfigPath)
	app := &FilerApp{l: l, cfg: cfg, gui: appCfg.GUI, note: crashNote, dark: dark, images: newGuiImages(), dbg: newGuiDebug(), t0: t0}
	app.screen = &guiScreen{filter: newKittyFilter(app.images), send: app.sendScreen}
	app.anchor = [2]int{-1, -1}
	guiShellMenuHost = app.shellMenuHost
	shellMenuLog = app.dbg.logf
	sub, err := fs.Sub(guiAssets, "gui/frontend")
	if err != nil {
		guiFatal(err.Error())
	}
	bg := &options.RGBA{R: 0x1e, G: 0x1e, B: 0x2e, A: 255}
	theme := windows.Dark
	if !dark {
		bg = &options.RGBA{R: 0xef, G: 0xf1, B: 0xf5, A: 255}
		theme = windows.Light
	}
	err = wails.Run(&options.App{
		Title:            "NyanCLI",
		Width:            1400,
		Height:           860,
		MinWidth:         640,
		MinHeight:        400,
		BackgroundColour: bg,
		AssetServer:      &assetserver.Options{Assets: sub, Handler: app.images},
		OnStartup:        app.startup,
		OnDomReady:       app.domReady,
		OnBeforeClose:    app.beforeClose,
		Bind:             []interface{}{app},
		StartHidden:      true, // 覚えた位置・大きさにしてから出す (domReady)
		// 窓へのファイルのドロップは使わない。WebView2 の既定ではドロップしたファイルを窓の中で開いてしまい
		// (ファイラーの画面が置き換わる)、DragOut の小窓をうっかり自分の窓に落としたときにも起きるため、受け付けない
		DragAndDrop: &options.DragAndDrop{DisableWebViewDrop: true},
		Windows: &windows.Options{
			WebviewUserDataPath:  guiWebviewDataPath(),
			Theme:                theme,
			DisablePinchZoom:     true,
			IsZoomControlEnabled: false,
		},
	})
	if err != nil {
		guiFatal(err.Error())
	}
}

func (a *FilerApp) startup(ctx context.Context) { a.ctx = ctx }

func (a *FilerApp) domReady(ctx context.Context) {
	a.dbg.logf("domReady %dms", time.Since(a.t0).Milliseconds())
	if a.dbg.testWindow() {
		a.dbg.showWindow()
		return
	}
	if h := ownWindow(); h == 0 || !restoreWindowState(h, true) {
		wruntime.WindowShow(ctx)
	}
}

func (a *FilerApp) beforeClose(ctx context.Context) bool {
	if !a.dbg.testWindow() {
		saveWindowState(ownWindow())
	}
	a.mu.Lock()
	p, done := a.prog, a.done
	a.mu.Unlock()
	if p != nil {
		p.Quit()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
		}
	}
	return false
}

// sendScreen は読み替えた画面を窓へ渡す
func (a *FilerApp) sendScreen(s string) {
	a.frames++
	if a.frames == 1 {
		a.firstAt = time.Since(a.t0)
		a.dbg.logf("first frame %dms (%d bytes)", a.firstAt.Milliseconds(), len(s))
	}
	if a.ctx != nil {
		wruntime.EventsEmit(a.ctx, "out", s)
	}
}

// Config は窓の見た目の設定を返す
func (a *FilerApp) Config() guiFrontConfig {
	c := guiFrontConfig{
		FontFamily: `"UDEV Gothic 35NF", "UDEV Gothic NF", "HackGen35 Console NF", "HackGen Console NF", "Cascadia Mono", "BIZ UDGothic", "MS Gothic", monospace`,
		FontSize:   15,
	}
	if a.gui.FontFamily != "" {
		c.FontFamily = a.gui.FontFamily
	}
	if a.gui.FontSize >= 8 && a.gui.FontSize <= 48 {
		c.FontSize = a.gui.FontSize
	}
	if a.dark {
		c.Background = "#1e1e2e"
		c.Theme = map[string]string{"background": "#1e1e2e", "foreground": "#cdd6f4", "cursor": "#f5e0dc", "selectionBackground": "#585b70",
			"black": "#45475a", "red": "#f38ba8", "green": "#a6e3a1", "yellow": "#f9e2af", "blue": "#89b4fa", "magenta": "#f5c2e7", "cyan": "#94e2d5", "white": "#bac2de",
			"brightBlack": "#585b70", "brightRed": "#f38ba8", "brightGreen": "#a6e3a1", "brightYellow": "#f9e2af", "brightBlue": "#89b4fa", "brightMagenta": "#f5c2e7", "brightCyan": "#94e2d5", "brightWhite": "#a6adc8"}
	} else {
		c.Background = "#eff1f5"
		c.Theme = map[string]string{"background": "#eff1f5", "foreground": "#4c4f69", "cursor": "#dc8a78", "selectionBackground": "#acb0be",
			"black": "#5c5f77", "red": "#d20f39", "green": "#40a02b", "yellow": "#df8e1d", "blue": "#1e66f5", "magenta": "#ea76cb", "cyan": "#179299", "white": "#acb0be",
			"brightBlack": "#6c6f85", "brightRed": "#d20f39", "brightGreen": "#40a02b", "brightYellow": "#df8e1d", "brightBlue": "#1e66f5", "brightMagenta": "#ea76cb", "brightCyan": "#179299", "brightWhite": "#bcc0cc"}
	}
	return c
}

// Start は窓が用意できたときに 1 度だけ呼ばれ、本体を動かし始める (cw・ch は 1 セルの装置の画素)
func (a *FilerApp) Start(cols, rows, cw, ch int) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.prog != nil {
		return nil
	}
	a.dbg.logf("Start %dx%d cell %dx%d at %dms", cols, rows, cw, ch, time.Since(a.t0).Milliseconds())
	cfg := a.cfg
	var kit *kittyState
	var out *termOut
	im, err := imageMode(*a.l.images, *a.l.noImages)
	if err != nil {
		return err
	}
	out = newTermOutWriter(a.screen, *a.l.imageID+1)
	if im != "off" {
		kit = newKittyState(out, *a.l.imageID+1, cw, ch, a.dark)
		cfg.Images = true
	}
	m := newModel(cfg)
	m.kit = kit
	if cfg.StartCmd != "" {
		_ = m.executeCommandString(cfg.StartCmd, false)
	}
	if a.note != "" {
		m.setStatus(a.note, false)
	}
	p := tea.NewProgram(m, tea.WithAltScreen(), tea.WithOutput(out), tea.WithInput(nil))
	a.prog = p
	a.done = make(chan struct{})
	done := a.done
	go func() {
		_, err := p.Run()
		m.flushHistory()
		if !cfg.DryRun {
			if serr := saveGUILastDirs(guiLastDirsPath(), m); serr != nil {
				a.dbg.logf("last dirs: %v", serr)
			}
		}
		killAllManagedProcesses()
		if err != nil {
			a.dbg.logf("program error: %v", err)
		}
		close(done)
		if a.ctx != nil {
			wruntime.Quit(a.ctx)
		}
	}()
	go p.Send(tea.WindowSizeMsg{Width: cols, Height: rows})
	go a.dbg.runScript(a)
	return nil
}

// Resize は窓の大きさ (セル数) とセルの画素数が変わったときに呼ばれる
func (a *FilerApp) Resize(cols, rows, cw, ch int) {
	p := a.program()
	if p == nil {
		return
	}
	p.Send(tea.WindowSizeMsg{Width: cols, Height: rows})
	p.Send(guiCellMsg{w: cw, h: ch})
}

// Key は文字以外のキー (修飾キー付きを含む) を受ける
func (a *FilerApp) Key(ev guiKeyEvent) {
	a.dbg.logf("key %+v", ev)
	if p := a.program(); p != nil {
		if msg := guiKeyToMsg(ev); msg != nil {
			p.Send(msg)
		}
	}
}

// Text は打った文字・IME で確定した文字・貼り付けを受ける (xterm.js の onData)
func (a *FilerApp) Text(s string) {
	a.dbg.logf("text %q", s)
	if p := a.program(); p != nil {
		for _, msg := range guiTextToMsgs(s) {
			p.Send(msg)
		}
	}
}

// Anchor は選んでいる行の位置 (窓の中の装置の画素) を受ける。x < 0 は無し
func (a *FilerApp) Anchor(x, y int) {
	a.mu.Lock()
	a.anchor = [2]int{x, y}
	a.mu.Unlock()
}

// shellMenuHost は OS の右クリックメニュー (context_windows.go) に、窓と出す位置 (画面の座標) を渡す
func (a *FilerApp) shellMenuHost() (uintptr, int32, int32, bool) {
	h := ownWindow()
	if h == 0 {
		return 0, 0, 0, false
	}
	a.mu.Lock()
	x, y := a.anchor[0], a.anchor[1]
	a.mu.Unlock()
	if x < 0 {
		// 位置が分からなければ窓の左上の少し内側
		x, y = 40, 80
	}
	sx, sy := clientToScreen(h, x, y)
	a.dbg.logf("shell menu at client (%d,%d) screen (%d,%d)", x, y, sx, sy)
	return h, sx, sy, true
}

// Mouse はマウスの操作 (セルの位置と left / right / wheelup / wheeldown) を受ける
func (a *FilerApp) Mouse(x, y int, button string) {
	b, ok := map[string]tea.MouseButton{"left": tea.MouseButtonLeft, "right": tea.MouseButtonRight,
		"wheelup": tea.MouseButtonWheelUp, "wheeldown": tea.MouseButtonWheelDown}[button]
	if !ok {
		return
	}
	a.dbg.logf("mouse %d,%d %s", x, y, button)
	if p := a.program(); p != nil {
		p.Send(tea.MouseMsg{X: x, Y: y, Button: b, Action: tea.MouseActionPress})
	}
}

// MouseAt は位置つきのマウスの操作 (右クリック)。OS のメニューを px・py (窓の中の装置の画素。クリックした行の下) に出す
func (a *FilerApp) MouseAt(x, y int, button string, px, py int) {
	a.Anchor(px, py)
	a.Mouse(x, y, button)
}

// Report は窓の状態 (試験用) を記録に書く
func (a *FilerApp) Report(s string) { a.dbg.logf("report %s", s) }

func (a *FilerApp) program() *tea.Program {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.prog
}

// guiWebviewDataPath は WebView2 の作業フォルダ (キャッシュなど)。既定は %LOCALAPPDATA%\nyancli\WebView2
// (NYANCLI_HOME・持ち運び用の nyancli-data があればその下の WebView2)。
// 環境変数 NYANCLI_GUI_WEBVIEW_DATA で変えられる (試験で前の回と分けるため)
func guiWebviewDataPath() string {
	if v := os.Getenv("NYANCLI_GUI_WEBVIEW_DATA"); v != "" {
		return v
	}
	return filepath.Join(localCacheDir(), "WebView2")
}

// guiFatal は起動できない理由をダイアログで出して終わる (GUI の exe には標準エラーが無い)
func guiFatal(msg string) {
	guiMessageBox("NyanCLI", "起動できません:\n\n"+msg)
	os.Exit(1)
}
