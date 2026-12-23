// GUI 版 NyanCLI の窓の中。xterm.js に本体 (Go の Bubble Tea) の画面を描き、キー・文字入力・窓の大きさを本体へ渡す。
// 画像は本体が OSC 5379 で「今のカーソルの位置に id の画像を c×r セルで置く / 消す」と知らせてくるので、<img> を重ねる。
// 入力欄のカーソル (反転したセル) があれば、端末のカーソルをそこへ置いておく (IME の変換の窓がそこに出る)。
(() => {
  'use strict';
  const OSC = 5379;
  const go = () => window.go.main.FilerApp;
  const $ = (id) => document.getElementById(id);

  let term, fit, cfg;
  let cellW = 8, cellH = 16; // CSS の画素
  const images = new Map(); // id -> {el, x, y, c, r, ver}
  let parked = false;       // 端末のカーソルを入力欄に置いている (次の画面の前に \x1b8 で戻す)
  let composing = false;    // IME の変換中 (画面の書き込みを止めておく)
  let pending = [];         // 変換中に届いた画面
  let inflight = 0;         // xterm.js がまだ処理していない書き込みの数
  let parkScheduled = false;
  let firstFrameAt = 0;
  const log = [];

  function dbg(s) {
    log.push(Math.round(performance.now()) + ' ' + s);
    if (log.length > 200) log.shift();
  }

  // ---- 画面の書き込み ----
  // 計測 (試験の台本の perfreset / perf)。画面 1 回ごとに: 受けた量、xterm.js が読み終わるまで、次の描画 (paint) まで
  const perf = { frames: 0, bytes: 0, parse: [], paint: [], keyAt: 0, lastPaint: 0 };
  function writeRaw(data) {
    inflight++;
    const t0 = performance.now();
    perf.frames++;
    perf.bytes += data.length;
    (perf.sizes = perf.sizes || []).push(Math.round(data.length / 1024 * 10) / 10 + 'K@' + Math.round(t0 - perf.keyAt));
    term.write(data, () => {
      const t1 = performance.now();
      perf.parse.push(t1 - t0);
      requestAnimationFrame(() => {
        const t2 = performance.now();
        perf.paint.push(t2 - t0);
        perf.lastPaint = t2;
        if (!perf.firstPaint) perf.firstPaint = t2;
      });
      inflight--;
      if (inflight === 0) schedulePark();
    });
  }
  function perfSummary() {
    const st = (a) => {
      if (!a.length) return '-';
      const b = [...a].sort((x, y) => x - y);
      const q = (p) => b[Math.min(b.length - 1, Math.floor(b.length * p))].toFixed(1);
      return 'avg ' + (b.reduce((x, y) => x + y, 0) / b.length).toFixed(1) + ' p50 ' + q(0.5) + ' p90 ' + q(0.9) + ' max ' + b[b.length - 1].toFixed(1);
    };
    return {
      frames: perf.frames, kb: Math.round(perf.bytes / 1024), parseMs: st(perf.parse), paintMs: st(perf.paint),
      keyToLastPaintMs: perf.keyAt ? Math.round(perf.lastPaint - perf.keyAt) : -1,
      keyToFirstPaintMs: perf.keyAt && perf.firstPaint ? Math.round(perf.firstPaint - perf.keyAt) : -1,
      sel: (() => { const b = term.buffer.active; for (let y = 0; y < term.rows; y++) { const l = b.getLine(b.viewportY + y); const t = l ? l.translateToString(true) : ''; const i = t.indexOf('▶'); if (i >= 0) return t.slice(i, i + 50).trim(); } return ''; })(),
      gpu: (() => { try { const g = document.createElement('canvas').getContext('webgl'); if (!g) return 'webgl なし'; const e = g.getExtension('WEBGL_debug_renderer_info'); return e ? g.getParameter(e.UNMASKED_RENDERER_WEBGL) : 'unknown'; } catch (x) { return 'err ' + x; } })(),
      cells: term.cols + 'x' + term.rows,
      sizes: (perf.sizes || []).join(' '),
      renderer: term._core && term._core._renderService && term._core._renderService._renderer && term._core._renderService._renderer.value ? term._core._renderService._renderer.value.constructor.name : '?',
    };
  }

  function writeFrame(data) {
    if (!firstFrameAt) firstFrameAt = performance.now();
    if (composing) { pending.push(data); return; }
    if (parked) { data = '\x1b8' + data; parked = false; }
    writeRaw(data);
  }

  // 画面を 1 度なめて、入力欄のカーソル (反転したセル) と、選んでいる行の印 (▶) の位置を探す
  function scanScreen() {
    const buf = term.buffer.active;
    const cell = buf.getNullCell();
    let inverse = null, anchor = null;
    for (let y = 0; y < term.rows && !(inverse && anchor); y++) {
      const line = buf.getLine(buf.viewportY + y);
      if (!line) continue;
      for (let x = 0; x < term.cols; x++) {
        const c = line.getCell(x, cell);
        if (!c) continue;
        if (!inverse && c.isInverse()) inverse = { x, y };
        if (!anchor && c.getChars() === '▶') anchor = { x, y };
      }
    }
    return { inverse, anchor };
  }

  function findInverseCell() { return scanScreen().inverse; }

  // 選んでいる行の下 (OS の右クリックメニューを出す位置) を本体へ知らせる (変わったときだけ)
  let lastAnchor = '';
  function sendAnchor(a) {
    let x = -1, y = -1;
    if (a) {
      const s = screenEl().getBoundingClientRect();
      const dpr = window.devicePixelRatio || 1;
      x = Math.round((s.left + (a.x + 2) * cellW) * dpr);
      y = Math.round((s.top + (a.y + 1) * cellH) * dpr);
    }
    const k = x + ',' + y;
    if (k !== lastAnchor) { lastAnchor = k; go().Anchor(x, y); }
  }

  function schedulePark() {
    if (parkScheduled) return;
    parkScheduled = true;
    requestAnimationFrame(() => {
      parkScheduled = false;
      if (parked || composing || inflight > 0) return;
      const sc = scanScreen();
      sendAnchor(sc.anchor);
      const p = sc.inverse;
      if (!p) return;
      parked = true;
      writeRaw('\x1b7\x1b[' + (p.y + 1) + ';' + (p.x + 1) + 'H');
    });
  }

  // ---- 画像の重ね描き ----
  function screenEl() { return term.element.querySelector('.xterm-screen'); }

  function measure() {
    const s = screenEl();
    if (!s || !term.cols || !term.rows) return;
    const r = s.getBoundingClientRect();
    cellW = r.width / term.cols;
    cellH = r.height / term.rows;
    const w = $('wrap').getBoundingClientRect();
    const ov = $('overlay');
    ov.style.left = (r.left - w.left) + 'px';
    ov.style.top = (r.top - w.top) + 'px';
    ov.style.width = r.width + 'px';
    ov.style.height = r.height + 'px';
    for (const im of images.values()) layoutImg(im);
  }

  function layoutImg(im) {
    im.el.style.left = (im.x * cellW) + 'px';
    im.el.style.top = (im.y * cellH) + 'px';
    im.el.style.width = (im.c * cellW) + 'px';
    im.el.style.height = (im.r * cellH) + 'px';
  }

  function placeImg(id, ver, x, y, c, r) {
    let im = images.get(id);
    if (!im) {
      const el = document.createElement('img');
      el.decoding = 'async';
      el.addEventListener('load', () => dbg('load ' + id + ' ' + el.naturalWidth + 'x' + el.naturalHeight)); // 試験の計測 (report の log)
      $('overlay').appendChild(el);
      im = { el, ver: '' };
      images.set(id, im);
    }
    Object.assign(im, { x, y, c, r });
    if (im.ver !== ver) {
      im.ver = ver;
      im.el.src = '/ctimg/' + id + '/' + ver;
    }
    layoutImg(im);
    dbg('place ' + id + ' v' + ver + ' @' + x + ',' + y + ' ' + c + 'x' + r);
  }

  function removeImg(id) {
    const im = images.get(id);
    if (!im) return;
    im.el.remove();
    images.delete(id);
    dbg('del ' + id);
  }

  // ---- キー ----
  const modifierOnly = new Set(['Shift', 'Control', 'Alt', 'Meta', 'CapsLock', 'NumLock', 'ScrollLock', 'OS']);

  // 文字の大きさ (Ctrl+= / Ctrl+; / Ctrl+- / Ctrl+0 / Ctrl+ホイール)。その回だけ (保存は [gui] font_size)
  function zoom(d) {
    const n = d === 0 ? cfg.fontSize : Math.max(8, Math.min(48, term.options.fontSize + d));
    if (n === term.options.fontSize) return;
    term.options.fontSize = n;
    resized();
  }

  function onKey(ev) {
    // IME の変換中・変換の開始は xterm.js に任せる (確定した文字が onData で来る)
    if (ev.isComposing || ev.keyCode === 229 || ev.key === 'Process' || ev.key === 'Dead') return true;
    if (modifierOnly.has(ev.key)) {
      if (ev.key === 'Alt') ev.preventDefault(); // Alt 単独で窓のメニューに移らない
      return false;
    }
    if (ev.metaKey) return false;
    if (ev.ctrlKey && !ev.altKey && ['=', '+', ';', '-', '0'].includes(ev.key)) {
      if (ev.type === 'keydown') {
        ev.preventDefault();
        zoom(ev.key === '0' ? 0 : ev.key === '-' ? -1 : 1);
      }
      return false;
    }
    const printable = [...ev.key].length === 1 && !ev.ctrlKey && !ev.altKey;
    if (printable) return true; // 文字は xterm.js の onData で送る (IME と同じ道)
    if (ev.type === 'keydown') {
      ev.preventDefault();
      go().Key({ key: ev.key, code: ev.code, ctrl: ev.ctrlKey, shift: ev.shiftKey, alt: ev.altKey });
    }
    return false;
  }

  // ---- 試験用 (環境変数 NYANCLI_GUI_SCRIPT の台本から呼ばれる) ----
  function report(tag) {
    const ta = term.textarea;
    const tr = ta ? ta.getBoundingClientRect() : null;
    const inv = findInverseCell();
    const st = {
      tag, cols: term.cols, rows: term.rows, cellW, cellH, dpr: window.devicePixelRatio,
      cursor: { x: term.buffer.active.cursorX, y: term.buffer.active.cursorY },
      inverse: inv, parked, composing,
      textarea: tr ? { left: Math.round(tr.left), top: Math.round(tr.top), cellX: Math.round((tr.left - screenEl().getBoundingClientRect().left) / cellW), cellY: Math.round((tr.top - screenEl().getBoundingClientRect().top) / cellH) } : null,
      images: [...images.entries()].map(([id, im]) => ({ id, x: im.x, y: im.y, c: im.c, r: im.r, ver: im.ver, loaded: im.el.complete && im.el.naturalWidth > 0, natural: im.el.naturalWidth + 'x' + im.el.naturalHeight })),
      firstFrameMs: Math.round(firstFrameAt),
      screen: screenText(),
      log: log.slice(-200),
    };
    go().Report(JSON.stringify(st));
  }

  function screenText() {
    const buf = term.buffer.active;
    const out = [];
    for (let y = 0; y < term.rows; y++) {
      const l = buf.getLine(buf.viewportY + y);
      out.push(l ? l.translateToString(true) : '');
    }
    return out;
  }

  function simulateIME(text) {
    const ta = term.textarea;
    ta.focus();
    ta.dispatchEvent(new CompositionEvent('compositionstart', { data: '', bubbles: true }));
    ta.value += text;
    ta.dispatchEvent(new CompositionEvent('compositionupdate', { data: text, bubbles: true }));
    setTimeout(() => {
      report('ime-composing');
      ta.dispatchEvent(new CompositionEvent('compositionend', { data: text, bubbles: true }));
    }, 50);
  }

  function onDebug(cmd, arg) {
    try { onDebug1(cmd, arg); } catch (e) { go().Report('error in ' + cmd + ': ' + e + ' ' + (e && e.stack)); }
  }

  function onDebug1(cmd, arg) {
    switch (cmd) {
      case 'jskey': {
        const a = JSON.parse(arg);
        term.textarea.dispatchEvent(new KeyboardEvent('keydown', {
          key: a.key, code: a.code || '', ctrlKey: !!a.ctrl, shiftKey: !!a.shift, altKey: !!a.alt, bubbles: true, cancelable: true,
        }));
        break;
      }
      case 'text': term.input(arg, true); break;
      case 'ime': simulateIME(arg); break;
      case 'report': report(arg); break;
      case 'perfreset': dbg('perfreset'); Object.assign(perf, { frames: 0, bytes: 0, parse: [], paint: [], keyAt: performance.now(), lastPaint: 0, firstPaint: 0, sizes: [] }); break;
      case 'perf': go().Report(JSON.stringify({ tag: 'perf ' + arg, ...perfSummary() })); break;
      case 'keys': {
        // 'keys ArrowDown 30 33': 33ms ごとに 30 回 (キーの連打をまねる)
        const [k, n, iv] = arg.split(' ');
        let i = 0;
        const tick = () => {
          term.textarea.dispatchEvent(new KeyboardEvent('keydown', { key: k, code: k, bubbles: true, cancelable: true }));
          if (++i < Number(n)) setTimeout(tick, Number(iv));
        };
        tick();
        break;
      }
      case 'font': term.options.fontSize = Number(arg); resized(); break;
      case 'mouse': {
        // 窓の中で mousedown を起こす (右クリックの位置の計算も通る)
        const a = JSON.parse(arg);
        const r = screenEl().getBoundingClientRect();
        $('term').dispatchEvent(new MouseEvent('mousedown', {
          bubbles: true, cancelable: true, button: a.button === 'right' ? 2 : 0,
          clientX: r.left + (a.x + 0.5) * cellW, clientY: r.top + (a.y + 0.5) * cellH,
        }));
        if (a.button === 'wheelup' || a.button === 'wheeldown') go().Mouse(a.x, a.y, a.button);
        break;
      }
    }
  }

  // 窓・文字の大きさが変わったら、セルの数と画素数を本体へ知らせる
  function resized() {
    fit.fit();
    measure();
    const dpr = window.devicePixelRatio || 1;
    go().Resize(term.cols, term.rows, Math.round(cellW * dpr), Math.round(cellH * dpr));
  }

  // ---- 起動 ----
  async function main() {
    cfg = await go().Config();
    document.documentElement.style.setProperty('--bg', cfg.background);
    term = new Terminal({
      fontFamily: cfg.fontFamily,
      fontSize: cfg.fontSize,
      lineHeight: 1.0,
      cursorBlink: false,
      scrollback: 0,
      allowProposedApi: true,
      customGlyphs: true,
      drawBoldTextInBrightColors: false,
      minimumContrastRatio: 1,
      theme: cfg.theme,
    });
    fit = new FitAddon.FitAddon();
    term.loadAddon(fit);
    term.loadAddon(new Unicode11Addon.Unicode11Addon());
    term.unicode.activeVersion = '11';
    term.open($('term'));
    term.attachCustomKeyEventHandler(onKey);
    term.parser.registerOscHandler(OSC, (data) => {
      const p = data.split(';');
      const buf = term.buffer.active;
      if (p[0] === 'place') placeImg(p[1], p[2], buf.cursorX, buf.cursorY, Number(p[3]), Number(p[4]));
      else if (p[0] === 'del') removeImg(p[1]);
      return true;
    });
    term.onData((d) => go().Text(d));

    const ta = term.textarea;
    // 変換の始まりより前に xterm.js がカーソルの位置へ入力欄を動かすので、ここでは書き込みを止めるだけ
    ta.addEventListener('compositionstart', () => { composing = true; dbg('compositionstart parked=' + parked); }, true);
    ta.addEventListener('compositionend', () => {
      setTimeout(() => {
        composing = false;
        const q = pending; pending = [];
        for (const d of q) writeFrame(d);
        dbg('compositionend flushed=' + q.length);
      }, 0);
    }, true);

    // マウス: クリック・右クリック・ホイールをセルの位置にして本体へ (mouse.go)
    const cellAt = (ev) => {
      const r = screenEl().getBoundingClientRect();
      return { x: Math.floor((ev.clientX - r.left) / cellW), y: Math.floor((ev.clientY - r.top) / cellH) };
    };
    const host = $('term');
    host.addEventListener('mousedown', (ev) => {
      if (ev.button !== 0 && ev.button !== 2) return;
      const c = cellAt(ev);
      if (ev.button === 2) {
        // 右クリックは OS のメニューを開く。出す位置 (クリックした行の下、窓の中の装置の画素) を一緒に渡す
        const r = screenEl().getBoundingClientRect();
        const dpr = window.devicePixelRatio || 1;
        go().MouseAt(c.x, c.y, 'right', Math.round(ev.clientX * dpr), Math.round((r.top + (c.y + 1) * cellH) * dpr));
      } else {
        go().Mouse(c.x, c.y, 'left');
      }
      term.focus();
    }, true);
    host.addEventListener('contextmenu', (ev) => ev.preventDefault(), true);
    let wheelAcc = 0;
    host.addEventListener('wheel', (ev) => {
      ev.preventDefault();
      ev.stopPropagation();
      if (ev.ctrlKey) { zoom(ev.deltaY < 0 ? 1 : -1); return; }
      wheelAcc += ev.deltaMode === 1 ? ev.deltaY * 40 : ev.deltaY;
      if (Math.abs(wheelAcc) < 50) return;
      const c = cellAt(ev);
      go().Mouse(c.x, c.y, wheelAcc > 0 ? 'wheeldown' : 'wheelup');
      wheelAcc = 0;
    }, { capture: true, passive: false });

    window.runtime.EventsOn('out', (data) => writeFrame(data));
    window.runtime.EventsOn('dbg', (cmd, arg) => onDebug(cmd, arg));

    let t = 0;
    new ResizeObserver(() => { clearTimeout(t); t = setTimeout(resized, 30); }).observe($('term'));
    // 画面の拡大率が変わった (別のモニターへ動かした) ときもセルの画素数が変わる
    const watchDpr = () => {
      matchMedia('(resolution: ' + window.devicePixelRatio + 'dppx)').addEventListener('change', () => { resized(); watchDpr(); }, { once: true });
    };
    watchDpr();
    fit.fit();
    measure();
    const dpr = window.devicePixelRatio || 1;
    await go().Start(term.cols, term.rows, Math.round(cellW * dpr), Math.round(cellH * dpr));
    term.focus();
  }

  window.addEventListener('error', (e) => { try { go().Report('window error: ' + e.message + ' @' + e.filename + ':' + e.lineno); } catch (_) {} });
  window.addEventListener('DOMContentLoaded', () => { main().catch((e) => go().Report('error: ' + e)); });
})();
