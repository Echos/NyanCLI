# NyanCLI ポータブル版 {{VERSION}} ({{TARGET}})

キーボードで使う 2 画面のファイラーです。展開するだけで動き、インストールは要りません。

- 版: {{VERSION}} (ソースのコミット {{REV}}、{{GOVERSION}} でビルド、{{BUILT}})
- 入っている実行ファイル: {{FILES}}

| ファイル | 中身 |
|---|---|
| `nyancli-gui.exe` | GUI 版 (Windows だけ)。窓を持つアプリ。ダブルクリックで起動する |
| `nyancli` / `nyancli.exe` | 端末版。Windows Terminal・WezTerm などの端末の中で動く |
| `nyancli-data/` | 設定と記録の置き場所 (下の「設定と記録の置き場所」) |
| `README.md` | この説明 |
| `THIRD_PARTY_LICENSES.txt` | 組み込んでいる第三者のソフトウェアのライセンスの全文 |

## 使い方

### GUI 版 (Windows)

1. zip を好きなフォルダに展開する (例: `C:\Tools\nyancli`)
   - インターネットやメールから受け取った zip は、展開する前に zip のプロパティで「許可する」(ブロックの解除) にチェックを入れる。署名の無い exe なので、初回に SmartScreen の確認が出ることがある
2. `nyancli-gui.exe` をダブルクリックする
   - 左の画面はホーム (`%USERPROFILE%`)、右の画面はダウンロードで開く。前回終わったときのフォルダがあればそこで開く
   - フォルダを引数に渡す (exe にフォルダをドロップする・ショートカットのリンク先に書く・「送る」に入れる) と、左の画面でそこを開く

### 端末版

```text
nyancli.exe [フォルダ]          (Windows)
./nyancli [フォルダ]            (Linux・macOS)
```

- 24bit の色 (true color) の出る端末で使う。色がおかしいときは `--truecolor`
- アイコンは Nerd Font の文字。フォントが無ければ `--no-icons` (枠も ASCII にするなら `--ascii`)
- 画像のプレビューは Kitty graphics に対応した端末 (WezTerm・kitty・Ghostty など) で出る。ほかの端末では画像の情報だけ出す
- `nyancli --help` で引数の一覧、`nyancli --env` で見つけた置き場所・端末の判定を出す
- Linux・macOS で「実行できない」と出たら `chmod +x nyancli`。macOS で「開発元を確認できない」と出たら `xattr -d com.apple.quarantine nyancli`

### よく使うキー (GUI 版・端末版で同じ)

| キー | 内容 |
|---|---|
| `j` `k` / 矢印 | カーソル移動 |
| `h` `l` / `←` `→` | 左右の画面を切り替える |
| `Enter` | フォルダに入る・テキストや画像をビューアで開く・ほかは OS のアプリで開く |
| `BkSp` | 親のフォルダへ |
| `Space` | 選ぶ (選んだものをまとめて操作する) |
| `C` / `M` / `D` | 反対の画面へコピー / 移動 / ごみ箱へ削除 |
| `R` / `Alt+K` / `Shift+K` | 名前の変更 / フォルダを作る / ファイルを作る |
| `V` | テキストのビューア |
| `/` | 絞り込み (ローマ字で日本語も探せる) |
| `S` | 並べ替え |
| `x` / `Shift+X` | OS の右クリックメニュー / ファイラーのメニュー |
| `G` / `Shift+H` | 登録したフォルダ / 履歴 |
| `Ctrl+O` | 設定の画面 (キーの割り当てもここで変える) |
| `?` | 機能とキーの一覧 |
| `Q` | 終わる |

GUI 版の窓では、マウスでも選べます (クリックで選ぶ、ダブルクリックで開く、右クリックで OS のメニュー、ホイールで動かす)。文字の大きさは `Ctrl+=`・`Ctrl+-`・`Ctrl+0`。

## 設定と記録の置き場所

**exe の横に `nyancli-data` フォルダがあれば、設定と記録をすべてそこに置きます** (この zip には入っています)。USB メモリなどに入れて持ち運べます。

| 置き場所 | 中身 |
|---|---|
| `nyancli-data/nyancli.toml` | 手で書く設定 (無ければ作る。雛形は `nyancli --dump-config`)。`Ctrl+O` で保存したものが優先される |
| `nyancli-data/state/nyancli.local.toml` | `Ctrl+O` の設定の画面で保存した設定・登録したフォルダ |
| `nyancli-data/state/` | 履歴 (`history.json`)・タグ (`tags.json`)・栞 (`bookmarks.json`)・ワークリスト (`worklists/`)・タブのグループ (`tabgroups/`) |
| `nyancli-data/commands/` | 自分で作るコマンドのファイル (任意) |
| `nyancli-data/gui-window.json`・`gui-last-dirs.json` | GUI 版の窓の位置と大きさ・前回のフォルダ |
| `nyancli-data/crash.log` | GUI 版が落ちたときの記録 |
| `nyancli-data/thumbs/`・`nyancli-data/WebView2/` | 画像の縮小版のキャッシュ・GUI 版の窓 (WebView2) のキャッシュ。消してもよい |

- **ユーザーのフォルダに置きたいとき**は、`nyancli-data` フォルダを消す (か名前を変える)。そのときの置き場所は次のとおり
  - Windows: `%APPDATA%\nyancli\` (窓の位置・キャッシュは `%LOCALAPPDATA%\nyancli\`)
  - Linux: `~/.config/nyancli/` (キャッシュは `~/.cache/nyancli/`)
  - macOS: `~/Library/Application Support/nyancli/` (キャッシュは `~/Library/Caches/nyancli/`)
- 環境変数 `NYANCLI_HOME` を付けると、どちらよりも優先してそのフォルダに置く
- 書き込めないフォルダ (`C:\Program Files` の下など) に置くときは、`nyancli-data` を消してユーザーのフォルダを使う
- 今どこを使っているかは `nyancli --env` の `home` の行で分かる

## 要るもの・あれば使うもの

- **Windows の GUI 版**: Microsoft Edge WebView2 ランタイム。Windows 11 には入っています。Windows 10 で窓が開かないときは、Microsoft の「WebView2 ランタイム (Evergreen)」を入れる。exe は 1 つで、DLL・.NET などは要りません
- 対応する OS: Windows 10 / 11 (64 ビット)。端末版は Linux・macOS も
- 次のものは**無くても動きます**。入っていれば、その機能で使います (PATH から探す)
  - `7z` (7-Zip): 7z・tar.zst の圧縮と展開 (zip・tar・tar.gz は組み込みで扱う)
  - `ffprobe`・`ffmpeg`・`mpv`: 動画のコマの表示・長さの一覧・再生 (無ければ OS のアプリで開く)
  - `git`: Git の印・履歴・差分
  - `rg` (ripgrep): GREP
  - テキストのエディタ: `E` で開く (`nyancli.toml` の `text_editor`、環境変数 `NYANCLI_EDITOR`・`VISUAL`・`EDITOR`、無ければ OS のアプリ)
  - cmigemo の辞書 (UTF-8 の `migemo-dict`): ローマ字の絞り込みで漢字も探す (無くてもひらがな・カタカナは探せる)。`nyancli-data/migemo-dict` に置くか、`Ctrl+O` の「外部ツール」で場所を書く
  - (Linux) `xdg-open`・`gio`・`trash-put`: OS のアプリで開く・ごみ箱

## リモート (ssh)

`~/.ssh/config` の `Host` の名前が、そのまま `名前:/path` で使えます。設定の `[[machines]]` (`label`・`target`・`enabled`) でも足せます。鍵で繋がるようにしておきます。

## 制限

- GUI 版は Windows だけです。Linux・macOS は端末版だけです (GUI 版の窓は Windows の WebView2 で作っているため)
- 窓へのファイルのドロップは受け付けません。別のアプリへファイルを渡すときは `Ctrl+E` (ドラッグ用の小窓) か `Ctrl+C` (クリップボード)
- 端末版を端末の中で動かすときは、端末のエディタ (nvim など) が同じ画面を使います。GUI 版では新しいコンソールの窓で開きます
- exe には署名がありません
- 動作を確かめた環境は Windows 11 (x64) です。Linux の端末版は起動と基本の操作、Windows の ARM64 版と macOS の端末版はビルドだけを確かめています

## ライセンス

組み込んでいる第三者のソフトウェア (Go、Bubble Tea などの charmbracelet のライブラリ、Wails、xterm.js など) のライセンスは `THIRD_PARTY_LICENSES.txt` にあります。
