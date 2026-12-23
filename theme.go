package main

// 配色・ファイル種別の色・アイコン。
//
// 色はすべて true color (#RRGGBB) で持つ。ANSI の 0〜15 番は端末の配色で置き換わり、
// 256 色の 16〜 も配色によっては置き換わる (例: WezTerm の Catppuccin は 16 番を peach #fab387 にする) ため、
// 番号の色は使わない。黒背景用は Catppuccin Mocha、白背景用は Catppuccin Latte

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// palette は Catppuccin の色 (https://catppuccin.com/palette、MIT)
type palette struct {
	Rosewater, Flamingo, Pink, Mauve, Red, Maroon, Peach, Yellow, Green, Teal, Sky, Sapphire, Blue, Lavender  string
	Text, Subtext1, Subtext0, Overlay2, Overlay1, Overlay0, Surface2, Surface1, Surface0, Base, Mantle, Crust string
}

var (
	mocha = palette{
		"#f5e0dc", "#f2cdcd", "#f5c2e7", "#cba6f7", "#f38ba8", "#eba0ac", "#fab387", "#f9e2af", "#a6e3a1", "#94e2d5", "#89dceb", "#74c7ec", "#89b4fa", "#b4befe",
		"#cdd6f4", "#bac2de", "#a6adc8", "#9399b2", "#7f849c", "#6c7086", "#585b70", "#45475a", "#313244", "#1e1e2e", "#181825", "#11111b",
	}
	// 白背景用は Catppuccin Latte を基に、白 (#fff・#eff1f5) に対してコントラスト比 4.5 以上になるよう濃くしたもの
	// (Latte のままでは黄・水色などが白背景で読みにくい)
	latte = palette{
		"#a0503c", "#a83e3e", "#a8327f", "#7a3fd1", "#c0102f", "#b8323e", "#b0420a", "#8a5a00", "#2c7320", "#116a66", "#0a6278", "#13707f", "#1e56c8", "#4a5bd6",
		"#4c4f69", "#5c5f77", "#4c4f69", "#5c5f77", "#6c6f85", "#7c7f93", "#acb0be", "#bcc0cc", "#ccd0da", "#eff1f5", "#e6e9ef", "#dce0e8",
	}
)

// cp は Mocha と Latte の同じ名前の色を AdaptiveColor にする
func cp(f func(palette) string) lipgloss.AdaptiveColor {
	return lipgloss.AdaptiveColor{Dark: f(mocha), Light: f(latte)}
}

// ---- ファイル種別 ----

type fkind int

const (
	fkOther fkind = iota
	fkDir
	fkMarkdown
	fkText
	fkSource
	fkScript
	fkData
	fkOffice
	fkPDF
	fkImage
	fkArchive
	fkExec
	fkMedia
)

// 種別ごとの色 (yazi・eza の LS_COLORS の分け方を参考に、Catppuccin の色に合わせる)
var kindColors = map[fkind]lipgloss.AdaptiveColor{
	fkDir:      cp(func(p palette) string { return p.Blue }),
	fkMarkdown: cp(func(p palette) string { return p.Sky }),
	fkText:     cp(func(p palette) string { return p.Text }),
	fkSource:   cp(func(p palette) string { return p.Green }),
	fkScript:   cp(func(p palette) string { return p.Teal }),
	fkData:     cp(func(p palette) string { return p.Yellow }),
	fkOffice:   cp(func(p palette) string { return p.Peach }),
	fkPDF:      cp(func(p palette) string { return p.Red }),
	fkImage:    cp(func(p palette) string { return p.Mauve }),
	fkArchive:  cp(func(p palette) string { return p.Maroon }),
	fkExec:     cp(func(p palette) string { return p.Pink }),
	fkMedia:    cp(func(p palette) string { return p.Lavender }),
	fkOther:    cp(func(p palette) string { return p.Subtext1 }),
}

// 拡張子 → 種別とアイコン (Nerd Font。yazi・eza の対応表を参考に、Nerd Fonts v3 にある BMP の私用領域の字だけを使う)
type ftype struct {
	kind fkind
	icon string
}

const (
	icFile    = "" // nf-fa-file
	icText    = "" // nf-fa-file_text
	icCode    = "" // nf-fa-file_code_o
	icDir     = "" // nf-fa-folder
	icUp      = "" // nf-fa-level_up
	icTerm    = "" // nf-oct-terminal
	icExcel   = "" // nf-fa-file_excel_o
	icWord    = "" // nf-fa-file_word_o
	icPPT     = "" // nf-fa-file_powerpoint_o
	icPDF     = "" // nf-fa-file_pdf_o
	icImage   = "" // nf-fa-file_image_o
	icArchive = "" // nf-fa-file_archive_o
	icAudio   = "" // nf-fa-file_audio_o
	icVideo   = "" // nf-fa-file_video_o
	icDB      = "" // nf-fa-database
	icConfig  = "" // nf-seti-config
	icJSON    = "" // nf-seti-json
	icMD      = "" // nf-oct-markdown
	icWin     = "" // nf-fa-windows
	icLink    = "" // nf-fa-link
	icBinary  = "" // nf-oct-file_binary
	icLock    = "" // nf-fa-lock
	icGit     = "" // nf-fa-git
	icMail    = "" // nf-fa-envelope
	icCloud   = "" // nf-fa-cloud
)

var extTypes = map[string]ftype{
	".md": {fkMarkdown, icMD}, ".markdown": {fkMarkdown, icMD}, ".mdx": {fkMarkdown, icMD}, ".rst": {fkMarkdown, icText}, ".adoc": {fkMarkdown, icText},
	".txt": {fkText, icText}, ".log": {fkText, icText}, ".out": {fkText, icText},

	".go": {fkSource, ""}, ".py": {fkSource, ""}, ".js": {fkSource, ""}, ".mjs": {fkSource, ""}, ".cjs": {fkSource, ""},
	".ts": {fkSource, ""}, ".tsx": {fkSource, ""}, ".jsx": {fkSource, ""}, ".html": {fkSource, ""}, ".htm": {fkSource, ""},
	".css": {fkSource, ""}, ".scss": {fkSource, ""}, ".java": {fkSource, ""}, ".kt": {fkSource, icCode}, ".rb": {fkSource, ""},
	".rs": {fkSource, ""}, ".c": {fkSource, ""}, ".h": {fkSource, ""}, ".cpp": {fkSource, ""}, ".hpp": {fkSource, ""},
	".cs": {fkSource, icCode}, ".php": {fkSource, ""}, ".lua": {fkSource, ""}, ".swift": {fkSource, ""}, ".vue": {fkSource, icCode},
	".sql": {fkData, icDB}, ".r": {fkSource, icCode}, ".pl": {fkSource, icCode}, ".tf": {fkSource, icCode}, ".ipynb": {fkSource, icCode},

	".sh": {fkScript, icTerm}, ".bash": {fkScript, icTerm}, ".zsh": {fkScript, icTerm}, ".fish": {fkScript, icTerm},
	".ps1": {fkScript, icTerm}, ".psm1": {fkScript, icTerm}, ".bat": {fkScript, icTerm}, ".cmd": {fkScript, icTerm}, ".vbs": {fkScript, icTerm},

	".json": {fkData, icJSON}, ".jsonl": {fkData, icJSON}, ".csv": {fkData, icExcel}, ".tsv": {fkData, icExcel},
	".yaml": {fkData, icConfig}, ".yml": {fkData, icConfig}, ".toml": {fkData, icConfig}, ".ini": {fkData, icConfig}, ".conf": {fkData, icConfig},
	".cfg": {fkData, icConfig}, ".env": {fkData, icConfig}, ".xml": {fkData, icCode}, ".db": {fkData, icDB}, ".sqlite": {fkData, icDB},
	".parquet": {fkData, icDB}, ".lock": {fkData, icLock}, ".drawio": {fkData, icImage},

	".xlsx": {fkOffice, icExcel}, ".xlsm": {fkOffice, icExcel}, ".xls": {fkOffice, icExcel}, ".docx": {fkOffice, icWord}, ".doc": {fkOffice, icWord},
	".pptx": {fkOffice, icPPT}, ".ppt": {fkOffice, icPPT}, ".vsdx": {fkOffice, icFile}, ".one": {fkOffice, icFile}, ".msg": {fkOffice, icMail}, ".eml": {fkOffice, icMail},
	".pdf": {fkPDF, icPDF},

	".png": {fkImage, icImage}, ".jpg": {fkImage, icImage}, ".jpeg": {fkImage, icImage}, ".gif": {fkImage, icImage}, ".bmp": {fkImage, icImage},
	".webp": {fkImage, icImage}, ".svg": {fkImage, icImage}, ".ico": {fkImage, icImage},

	".zip": {fkArchive, icArchive}, ".7z": {fkArchive, icArchive}, ".gz": {fkArchive, icArchive}, ".tgz": {fkArchive, icArchive},
	".tar": {fkArchive, icArchive}, ".rar": {fkArchive, icArchive}, ".xz": {fkArchive, icArchive}, ".bz2": {fkArchive, icArchive}, ".jar": {fkArchive, icArchive},

	".exe": {fkExec, icWin}, ".msi": {fkExec, icWin}, ".dll": {fkExec, icBinary}, ".bin": {fkExec, icBinary}, ".lnk": {fkExec, icLink},
	".appimage": {fkExec, icBinary}, ".so": {fkExec, icBinary},

	".mp3": {fkMedia, icAudio}, ".wav": {fkMedia, icAudio}, ".m4a": {fkMedia, icAudio}, ".flac": {fkMedia, icAudio},
	".mp4": {fkMedia, icVideo}, ".mov": {fkMedia, icVideo}, ".mkv": {fkMedia, icVideo}, ".webm": {fkMedia, icVideo},
}

// 拡張子の無い名前・特別な名前
var nameTypes = map[string]ftype{
	".gitignore": {fkData, icGit}, ".gitattributes": {fkData, icGit}, "makefile": {fkSource, icTerm}, "dockerfile": {fkSource, icCode},
	"go.mod": {fkData, ""}, "go.sum": {fkData, ""}, "license": {fkText, icText}, "readme": {fkMarkdown, icText},
}

// fileType は項目の種別とアイコン
func fileType(it item) ftype {
	switch it.kind {
	case itDir:
		return ftype{fkDir, icDir}
	case itUp:
		return ftype{fkDir, icUp}
	}
	name := strings.ToLower(it.name)
	if t, ok := nameTypes[name]; ok {
		return t
	}
	if t, ok := extTypes[filepath.Ext(name)]; ok {
		return t
	}
	return ftype{fkOther, icFile}
}

// アイコンを出すか (--ascii や NYANCLI_ICONS=0 では出さない。Nerd Font の無い環境用)
var showIcons = os.Getenv("NYANCLI_ICONS") != "0"

var (
	cMarkFg        = cp(func(p palette) string { return p.Yellow })
	cBorderLine    = cp(func(p palette) string { return p.Surface2 })
	cTabActiveBg   = cp(func(p palette) string { return p.Blue })
	cTabInactiveBg = cp(func(p palette) string { return p.Surface1 })
	cSyncBadge     = cp(func(p palette) string { return p.Green })
)
