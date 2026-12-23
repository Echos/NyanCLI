# 同梱しているもの (GUI 版 NyanCLI の窓の中で使う)

npm の公開パッケージから、版を固定して `lib/` の UMD ファイルと LICENSE だけを写したもの。中身は書き換えていない。
更新するときは、同じファイルを新しい版で置き換え、この表と `gui/frontend/main.js` の動作を確かめる。

| フォルダ | パッケージ | 版 | ライセンス | 写したファイル |
|---|---|---|---|---|
| `xterm/` | `@xterm/xterm` | 6.0.0 | MIT (`xterm/LICENSE`) | `lib/xterm.js`・`css/xterm.css`・`LICENSE` |
| `addon-fit/` | `@xterm/addon-fit` | 0.11.0 | MIT (`addon-fit/LICENSE`) | `lib/addon-fit.js`・`LICENSE` |
| `addon-unicode11/` | `@xterm/addon-unicode11` | 0.9.0 | MIT (`addon-unicode11/LICENSE`) | `lib/addon-unicode11.js`・`LICENSE` |

取り方 (例): `npm pack @xterm/xterm@6.0.0 @xterm/addon-fit@0.11.0 @xterm/addon-unicode11@0.9.0` で tgz を落とし、展開した `package/` から写す。
