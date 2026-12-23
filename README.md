# NyanCLI

キーボードで使う 2 画面のファイラーです。端末の中で動く端末版 (`nyancli`) と、窓を持つ GUI 版 (`nyancli-gui`、Windows だけ) があり、画面・キー・設定は同じです。

- コピー・移動・ごみ箱・一括の名前変更・圧縮と展開 (zip・tar・tar.gz は組み込み。7z・tar.zst は 7-Zip を使う)
- テキスト (Markdown・JSON・XML・CSV・16 進)・画像・動画のコマ・画像のメタ情報 (EXIF など) の表示
- ローマ字での日本語の絞り込み、条件つきの検索、grep、重複の検索
- アーカイブの中と、ssh の先 (`machine:/path`) を、フォルダと同じように開く
- タブ、栞、タグ、ワークリスト、履歴、Git の状態

操作の一部は、Windows のファイラー [NyanFi](https://nekomimi.la.coocan.jp/freesoft/nyanfi.htm) と vim を参考にしています。NyanCLI は独立に作ったもので、NyanFi の作者とは関係がなく、公式版・派生版ではありません。

## ビルド

Go 1.24.2 以上だけで作れます (cgo・Node.js は要りません)。

```text
git clone https://github.com/Echos/NyanCLI.git
cd NyanCLI
```

端末版 (Windows):

```powershell
go build -o nyancli.exe .
```

端末版 (Linux・macOS):

```sh
go build -o nyancli .
```

GUI 版 (Windows。PowerShell):

```powershell
$env:CGO_ENABLED = "0"
go build -tags "gui,desktop,production" -ldflags "-H windowsgui" -o nyancli-gui.exe .
```

GUI 版は Microsoft Edge WebView2 ランタイムを使います (Windows 11 には入っています)。

動作を確かめているのは Windows 11 (x64) です。Linux は起動と基本の操作、macOS と ARM64 はビルドだけを確かめています。

### ポータブル版

```text
go run ./portable -targets windows/amd64
```

`dist` に、実行ファイル・説明・ライセンスの全文・設定の置き場所 (`nyancli-data`) をまとめた zip (Linux・macOS は tar.gz) ができます。

## 使い方

```text
nyancli [フォルダ]
nyancli -L <左の場所> -R <右の場所>
nyancli --help
```

- フォルダを省くと、左はホーム、右はダウンロードを開きます。GUI 版は前回のフォルダを開きます
- 24bit の色が出る端末で使います。アイコンは Nerd Font の文字です。フォントが無ければ `--no-icons`、枠も ASCII にするなら `--ascii`
- 画像は Kitty graphics に対応した端末 (WezTerm・kitty・Ghostty など) と GUI 版で出ます
- `nyancli --env` で、設定のフォルダ・ssh・色・画像の判定を出します

あれば使う外部の道具: `7z`、`rg`、`git`、`ffmpeg`・`ffprobe`・`mpv`、`ssh`。無くても、その機能のほかは動きます。

## 主なキー

`?` で全部の機能とキーの一覧、`:` で機能名を直接実行、`Ctrl+O` で設定の画面が出ます。

| キー | 内容 |
|---|---|
| `j` `k` / 矢印 | カーソル移動 (`5j` のように数も付けられる) |
| `h` `l` / `←` `→` | 左右の画面の切り替え |
| `Enter` / `BkSp` / `\` | 開く / 親のフォルダへ / ルートへ |
| `Ctrl+Enter`・`Alt+O` | OS のアプリで開く |
| `Ctrl+L` | パスを入力して移動 |
| `Space` / `A` / `Shift+A` / `Shift+V` | 選ぶ / 全ファイル / 反転 / 範囲 |
| `C` `M` / `Shift+C` `Alt+M` | 反対の画面へコピー・移動 / 行き先を指定 |
| `D` / `Shift+D` | ごみ箱へ / 完全に削除 |
| `R` / `Shift+U` | 名前の変更 (一括・正規表現・連番) / 取り消し |
| `Alt+K` / `Shift+K` | フォルダ / ファイルを作る |
| `P` / `U` | 圧縮 / 展開 |
| `V` / `Alt+I` / `E` | テキスト / 画像のビューア / 外部のエディタ |
| `F`・`/` / `F3` / `Alt+G` | 絞り込み / 条件つきの検索 / grep |
| `S` / `Alt+P` | 並べ替え / 名前のマスク |
| `G` / `Shift+H` / `B` / `Alt+L` | 登録したフォルダ / 履歴 / 戻る / ドライブとリモート |
| `Tab` / `Shift+Tab` | 検索結果などの一覧から、項目のあるフォルダを開く / 反対の画面で開く |
| `O` / `Alt+X` / `Alt+D` | 反対の画面と同じ場所 / 左右の入れ替え / 比較 |
| `Alt+W` / `Shift+W` | ワークリスト / 選んだものを送る |
| `Alt+B` / `Alt+T` / `Shift+T` | 栞 / タグを付ける / タグで探す |
| `Ctrl+G` / `Shift+Ctrl+G` | Git の履歴 / 差分 |
| `Ctrl+T` / `Alt+1`〜`5` | タブを足す / 切り替える |
| `x` / `Shift+X` | OS の右クリックメニュー / NyanCLI のメニュー |
| `Ctrl+C` / `Ctrl+V` / `Ctrl+E` | (Windows) ファイルをクリップボードへ / 貼り付け / ほかのアプリへドラッグ |
| `Z` / `Alt+H` | 画面の配置 / 隠しファイル |
| `Q` | 終わる |

## 設定

設定のフォルダは次のとおりです。環境変数 `NYANCLI_HOME` があればそのフォルダ、実行ファイルの横に `nyancli-data` フォルダがあればそこを使います。

| OS | 設定と記録 | キャッシュ |
|---|---|---|
| Windows | `%APPDATA%\nyancli` | `%LOCALAPPDATA%\nyancli` |
| Linux | `~/.config/nyancli` | `~/.cache/nyancli` |
| macOS | `~/Library/Application Support/nyancli` | `~/Library/Caches/nyancli` |

| ファイル | 中身 |
|---|---|
| `nyancli.toml` | 手で書く設定。雛形は `nyancli --dump-config` |
| `state/nyancli.local.toml` | `Ctrl+O` の画面で保存した設定。`nyancli.toml` より優先する |
| `state/` | 履歴・栞・タグ・ワークリスト・タブのグループ |
| `commands/` | 自分で作るコマンドのファイル |

`--config <ファイル>` で渡した設定が、いちばん優先されます。

```toml
[general]
confirm_delete = true

[external]
text_editor = 'nvim'

[keys.F]                    # F: 一覧  V: テキスト  I: 画像  S: 絞り込み  L: ログ
"Ctrl+S" = "ToggleRawMD"
"Alt+K"  = "-"              # 割り当てを外す

[[reg_dirs]]
key   = "W"
label = "作業"
path  = "~/work"
```

漢字もローマ字で絞り込むには、cmigemo の辞書 (UTF-8 の `migemo-dict`) を設定のフォルダに置きます。無くても、ひらがな・カタカナは絞り込めます。

NyanFi の設定は `nyancli --import-nyanfi NyanFi.INI` で TOML に変換して標準出力に出せます (元のファイルは変えません)。

### リモート (ssh)

`~/.ssh/config` の `Host` の名前が、そのまま `名前:/path` で使えます。別の名前にするとき・使わないときは設定に書きます。

```toml
[[machines]]
label  = "web"
target = "user@web.example.com"

[[machines]]
label   = "old-server"
enabled = false
```

パスワードの入力はできないので、鍵で繋がるようにしておきます。

## 安全のための既定

- 外からの接続は待ち受けません。利用の記録も送りません
- 書庫の中の `..` や絶対パスは展開しません。シンボリックリンクは作りません
- 削除はごみ箱へ送ります。ドライブの直下などの保護したフォルダ (`protect_dirs`) は削除・移動しません
- フォルダ別の設定 (`.nyancli.toml`) に書いたコマンドは、`[general] folder_commands = true` にするまで動きません
- Git のリポジトリを開くと `git status` を動かします。リポジトリの設定 (`.git/config` のフィルターなど) によっては外部のコマンドが動くことがあるので、信頼できないリポジトリを開くときは `[general] git_status = false` にします

## 開発

```text
go vet . ./portable
go vet -tags "gui,desktop,production" .
go test ./...
```

- アイコンは `gui/icon` で `go run .` を動かすと作り直せます
- 依存を変えたら `go run ./portable -licenses THIRD_PARTY_LICENSES.txt` でライセンスの一覧を作り直します

## ライセンス

[MIT License](LICENSE)。組み込んでいる第三者のソフトウェアのライセンスは [THIRD_PARTY_LICENSES.txt](THIRD_PARTY_LICENSES.txt) にあります。
