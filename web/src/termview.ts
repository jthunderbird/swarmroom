// One xterm.js view of a server-side terminal, streamed over a websocket.
import { Terminal } from '@xterm/xterm';
import { FitAddon } from '@xterm/addon-fit';
import { WebLinksAddon } from '@xterm/addon-web-links';
import '@xterm/xterm/css/xterm.css';

const darkTheme = {
  background: '#0b0e13', foreground: '#d7dbe3', cursor: '#e3895f', cursorAccent: '#0b0e13',
  selectionBackground: 'rgba(128,136,255,.35)',
  black: '#1b1f27', red: '#f87171', green: '#34d399', yellow: '#fbbf24', blue: '#60a5fa', magenta: '#c084fc', cyan: '#22d3ee', white: '#d7dbe3',
  brightBlack: '#5b6476', brightRed: '#fca5a5', brightGreen: '#6ee7b7', brightYellow: '#fcd34d', brightBlue: '#93c5fd', brightMagenta: '#d8b4fe', brightCyan: '#67e8f9', brightWhite: '#f8fafc',
};
const lightTheme = {
  background: '#fbfcfd', foreground: '#1d2230', cursor: '#c4673a', cursorAccent: '#fbfcfd',
  selectionBackground: 'rgba(90,95,224,.25)',
  black: '#1d2230', red: '#dc3d3d', green: '#0f9f6e', yellow: '#b07800', blue: '#2563eb', magenta: '#9333ea', cyan: '#0891b2', white: '#d6dae2',
  brightBlack: '#5d6576', brightRed: '#ef4444', brightGreen: '#10b981', brightYellow: '#c98a04', brightBlue: '#3b82f6', brightMagenta: '#a855f7', brightCyan: '#06b6d4', brightWhite: '#ffffff',
};
/** The ANSI palette of the theme's kind, on the page theme's terminal background and text colors. */
function termTheme(light: boolean) {
  const base = light ? lightTheme : darkTheme;
  const css = getComputedStyle(document.documentElement);
  const bg = css.getPropertyValue('--term').trim() || base.background;
  const fg = css.getPropertyValue('--term-text').trim() || base.foreground;
  return { ...base, background: bg, foreground: fg, cursorAccent: bg };
}

/** Copy text, falling back to execCommand where the clipboard API is unavailable (plain http).
 *  Tells the page (a "swarmroom:copied" event) so it can say so. */
export function copyText(t: string) {
  if (!t) return;
  const done = () => window.dispatchEvent(new CustomEvent('swarmroom:copied', { detail: t.length }));
  if (navigator.clipboard && window.isSecureContext) { void navigator.clipboard.writeText(t).then(done, () => { if (fallbackCopy(t)) done(); }); return; }
  if (fallbackCopy(t)) done();
}
function fallbackCopy(t: string): boolean {
  const back = document.activeElement as HTMLElement | null;
  const ta = document.createElement('textarea');
  ta.value = t; ta.style.position = 'fixed'; ta.style.opacity = '0';
  document.body.append(ta); ta.select();
  let ok = false;
  try { ok = document.execCommand('copy'); } catch { /* nothing more to try */ }
  ta.replaceWith();
  back?.focus(); // the terminal keeps the keyboard
  return ok;
}
/** Decode an OSC 52 payload ("c;<base64>") into text; null for a query or anything else. */
function osc52Text(data: string): string | null {
  const b64 = data.slice(data.indexOf(';') + 1);
  if (!b64 || b64 === '?') return null;
  try {
    const bin = atob(b64);
    return new TextDecoder().decode(Uint8Array.from(bin, c => c.charCodeAt(0)));
  } catch { return null; }
}

/** Keys the app handles itself even while a terminal has focus. */
export let appKeys: (e: KeyboardEvent) => boolean = () => false;
/** A finger dragged over a terminal scrolls it (see TermView.touchScroll), on any touch screen:
 *  a phone, an unfolded foldable or a tablet showing the desktop layout, a touch laptop. A mouse
 *  is not affected (touch events only come from fingers). */
const touchOn = true;
/** When the last finger drag over a terminal ended: the tap that a drag also fires is not a tap. */
export let lastDrag = 0;
export function setAppKeys(f: (e: KeyboardEvent) => boolean) { appKeys = f; }

export class TermView {
  el: HTMLDivElement;
  term: Terminal;
  private fit = new FitAddon();
  private ws: WebSocket | null = null;
  private ro: ResizeObserver;
  private closed = false;
  private retry = 0;
  private opened = false;
  private wantFocus = false;
  /** The terminal ended ('exited'), or swarmroom could not reach it after retrying ('lost'). */
  onExit: (why: 'exited' | 'lost') => void = () => {};
  /** Called once, when the first output arrives. */
  onFirstData: () => void = () => {};
  private gotData = false;
  private touched = 0; // last mouse or key use of this view
  private resync = false; // reconnecting on purpose, right away
  private following = false; // showing another view's size instead of fitting the pane
  private shown = false; // has a usable size (not a hidden tab or page)
  private remote = { cols: 0, rows: 0 }; // the terminal's size as swarmroom last reported it

  constructor(public id: string) {
    this.el = document.createElement('div');
    this.el.className = 'xt';
    const light = document.documentElement.dataset.theme === 'light';
    this.term = new Terminal({
      fontFamily: "'JetBrains Mono', ui-monospace, Menlo, Consolas, monospace",
      fontSize: 13, lineHeight: 1.15, cursorBlink: true, allowProposedApi: true, scrollback: 10000,
      theme: termTheme(light),
    });
    this.term.loadAddon(this.fit);
    this.term.loadAddon(new WebLinksAddon());
    this.term.attachCustomKeyEventHandler(e => {
      if (appKeys(e)) return false;
      if (e.type !== 'keydown') return true;
      const k = e.key.toLowerCase();
      // Ctrl+V / Ctrl+Shift+V paste like any browser text box: let the browser fire its paste
      // event, which xterm turns into input (bracketed paste). Works over plain http, where the
      // clipboard API is not available.
      if ((e.ctrlKey || e.metaKey) && k === 'v') return false;
      // Ctrl+C copies when text is selected; otherwise it is the usual interrupt.
      if ((e.ctrlKey || e.metaKey) && k === 'c' && this.term.hasSelection()) {
        copyText(this.term.getSelection());
        this.term.clearSelection();
        e.preventDefault();
        return false;
      }
      if (e.ctrlKey && e.shiftKey && k === 'c') { if (this.term.hasSelection()) copyText(this.term.getSelection()); e.preventDefault(); return false; }
      return true;
    });
    // Copying. Programs that handle the mouse themselves (Claude Code does) select text on their
    // own and put it on the clipboard with OSC 52, the way they do over ssh; xterm.js ignores
    // that unless asked. Only a copy right after you used this view is taken, so a selection made
    // on another device showing the same terminal doesn't land on this one's clipboard.
    this.term.parser.registerOscHandler(52, data => {
      const t = osc52Text(data);
      if (t !== null && Date.now() - this.touched < 5000) copyText(t);
      return true;
    });
    // A selection made in the terminal itself (Shift+drag over such a program, or any drag
    // otherwise) is copied as soon as it is made, like Claude Code does.
    // A click in the pane is someone starting to use it: fit it to the pane again (and take the
    // size back from another view, as typing does).
    this.el.addEventListener('mousedown', e => { if ((e.target as Element).closest('.xsb')) return; this.touched = Date.now(); this.claimFit(); }, true);
    this.el.addEventListener('mouseup', () => {
      this.touched = Date.now();
      setTimeout(() => { if (this.term.hasSelection()) copyText(this.term.getSelection()); });
    }, true);
    this.el.addEventListener('keydown', () => { this.touched = Date.now(); this.claimFit(); }, true);
    this.el.addEventListener('focusin', () => this.claimFit());
    // Right-click over a selection copies it instead of opening the browser's menu (which
    // would clear the selection).
    this.el.addEventListener('contextmenu', e => {
      if (!this.term.hasSelection()) return;
      e.preventDefault();
      copyText(this.term.getSelection());
    });
    this.touchScroll();
    this.scrollBar();
    this.term.onData(d => this.send(new TextEncoder().encode(d)));
    this.term.onBinary(d => this.send(Uint8Array.from(d, c => c.charCodeAt(0))));
    // xterm must be opened on an element that is in the page and has a size; opened while
    // detached or hidden it never draws. So wait for that (the observer fires when it happens).
    // Coming back into view (another tab, page or pane was shown) counts as use: someone is
    // looking at it now, so it fits its pane instead of keeping a size set while it was hidden.
    this.ro = new ResizeObserver(() => {
      const shown = this.visible();
      if (shown && !this.shown) this.touched = Date.now();
      this.shown = shown;
      if (!this.opened) this.tryOpen();
      else if (!this.following || Date.now() - this.touched < 10000) { this.following = false; this.resize(); }
    });
    this.ro.observe(this.el);
    // the first connection waits for the view to have its size (tryOpen), so the attach carries
    // that size: the terminal is resized before its screen is sent, instead of sending the screen
    // at the size another view left (a phone's, a narrow pane's) and fixing it a moment later
    requestAnimationFrame(() => this.tryOpen());
  }

  /** Shown with a usable size. A hidden workspace or tab is not display:none (embedded pages keep
   *  their scroll position) but squeezed, and a split pane in it keeps its minimum width (140 px):
   *  a view there must neither fit to that sliver nor tell the terminal its size, or the view
   *  someone is looking at follows it and draws the screen a few columns wide. */
  private visible() {
    return this.el.isConnected && this.el.clientWidth >= 20 && this.el.clientHeight >= 20 && !this.el.closest('[hidden]');
  }

  private tryOpen() {
    if (this.opened || this.closed || !this.visible()) return;
    this.term.open(this.el);
    this.opened = true;
    // xterm already turns autocorrect, capitals and spellcheck off; autocomplete off as well is
    // what makes some phone keyboards (Samsung, Gboard) stop correcting "ls" to "Is"
    this.term.textarea?.setAttribute('autocomplete', 'off');
    this.keyboard = this.kb;
    this.resize();
    if (!this.ws) this.connect();
    if (this.wantFocus) this.term.focus();
  }

  /** The terminal's own scroll bar. xterm's native one sits under the text layer and cannot be
   *  grabbed, so it is hidden and this one, drawn the same as every scroll bar in swarmroom (a
   *  thin thumb, no track), is laid over the right edge: drag the thumb, or click above or below
   *  it to move a page. It shows only when there is scrollback. */
  private scrollBar() {
    const bar = document.createElement('div');
    bar.className = 'xsb';
    const thumb = document.createElement('div');
    bar.append(thumb);
    this.el.append(bar);
    const metrics = () => {
      const b = this.term.buffer.active;
      return { total: b.length, rows: this.term.rows, at: b.viewportY, h: bar.clientHeight };
    };
    const paint = () => {
      const m = metrics();
      const max = m.total - m.rows;
      bar.hidden = max <= 0;
      if (max <= 0) return;
      const th = Math.max(24, m.h * m.rows / m.total);
      thumb.style.height = th + 'px';
      thumb.style.transform = `translateY(${(m.h - th) * m.at / max}px)`;
    };
    let pending = 0;
    const later = () => { if (!pending) pending = requestAnimationFrame(() => { pending = 0; paint(); }); };
    this.term.onScroll(later);
    this.term.onRender(later);
    this.term.onResize(later);
    const lineAt = (y: number, grab: number) => {
      const m = metrics();
      const th = Math.max(24, m.h * m.rows / m.total);
      const r = bar.getBoundingClientRect();
      const f = Math.min(1, Math.max(0, (y - r.top - grab) / Math.max(1, m.h - th)));
      return Math.round(f * (m.total - m.rows));
    };
    bar.addEventListener('pointerdown', e => {
      e.preventDefault();
      e.stopPropagation();
      const tr = thumb.getBoundingClientRect();
      if (e.target !== thumb) {
        // a click on the track moves a page toward it
        this.term.scrollPages(e.clientY < tr.top ? -1 : 1);
        return;
      }
      const grab = e.clientY - tr.top;
      bar.setPointerCapture(e.pointerId);
      bar.classList.add('drag');
      const move = (ev: PointerEvent) => this.term.scrollToLine(lineAt(ev.clientY, grab));
      const up = () => { bar.classList.remove('drag'); bar.removeEventListener('pointermove', move); bar.removeEventListener('pointerup', up); bar.removeEventListener('pointercancel', up); };
      bar.addEventListener('pointermove', move);
      bar.addEventListener('pointerup', up);
      bar.addEventListener('pointercancel', up);
    });
    for (const t of ['mousedown', 'mouseup', 'click', 'wheel'] as const) bar.addEventListener(t, e => { if (t !== 'wheel') e.preventDefault(); e.stopPropagation(); }, { passive: t !== 'wheel' } as AddEventListenerOptions);
  }

  /** On a touch screen, dragging a finger up or down scrolls the terminal, with a little momentum. Each
   *  line of movement becomes one mouse-wheel line on the terminal, so it does what the wheel
   *  does there: scroll the scrollback, or, for a program that takes the mouse or draws a full
   *  screen (Claude Code, Codex, OpenCode), scroll inside that program. */
  private touchScroll() {
    let y0 = 0, x0 = 0, acc = 0, lastY = 0, lastT = 0, v = 0, drag = false, raf = 0;
    const lineH = () => Math.max(8, this.el.clientHeight / Math.max(1, this.term.rows));
    const wheel = (lines: number, x: number, y: number) => {
      const target = this.el.querySelector('.xterm-screen');
      if (!target || !lines) return;
      for (let i = 0; i < Math.abs(lines); i++) {
        target.dispatchEvent(new WheelEvent('wheel', { deltaY: Math.sign(lines), deltaMode: WheelEvent.DOM_DELTA_LINE, clientX: x, clientY: y, bubbles: true, cancelable: true }));
      }
    };
    const move = (dy: number, x: number, y: number) => {
      acc += dy;
      const h = lineH();
      const n = Math.trunc(acc / h);
      if (n) { acc -= n * h; wheel(-n, x, y); } // finger down shows earlier lines, like a page
    };
    this.el.addEventListener('touchstart', e => {
      if (!touchOn || e.touches.length !== 1) return;
      cancelAnimationFrame(raf);
      const t = e.touches[0];
      y0 = lastY = t.clientY; x0 = t.clientX; lastT = e.timeStamp; acc = 0; v = 0; drag = false;
    }, { capture: true, passive: true });
    this.el.addEventListener('touchmove', e => {
      if (!touchOn || e.touches.length !== 1) return;
      const t = e.touches[0];
      if (!drag && Math.abs(t.clientY - y0) < 8 && Math.abs(t.clientX - x0) < 8) return;
      drag = true;
      e.preventDefault();
      e.stopPropagation(); // xterm's own touch handling would scroll a second time
      const dy = t.clientY - lastY;
      const dt = Math.max(1, e.timeStamp - lastT);
      v = 0.8 * (dy / dt) + 0.2 * v;
      lastY = t.clientY; lastT = e.timeStamp;
      move(dy, t.clientX, t.clientY);
    }, { capture: true, passive: false });
    this.el.addEventListener('touchend', e => {
      if (!touchOn || !drag) return;
      lastDrag = Date.now();
      e.stopPropagation();
      // momentum: keep going at the release speed, slowing down
      let prev = performance.now();
      const step = (now: number) => {
        const dt = now - prev; prev = now;
        v *= Math.pow(0.94, dt / 16);
        if (Math.abs(v) < 0.05) return;
        move(v * dt, x0, lastY);
        raf = requestAnimationFrame(step);
      };
      raf = requestAnimationFrame(step);
    }, { capture: true });
  }

  /** On a phone: false keeps the on-screen keyboard away when the terminal is tapped (a session
   *  is typed into through the composer instead); true is the usual terminal keyboard. */
  get keyboard() { return this.kb; }
  set keyboard(on: boolean) {
    this.kb = on;
    const ta = this.term.textarea;
    if (ta) ta.inputMode = on ? 'text' : 'none';
  }
  private kb = true;

  /** Keys as if typed (the phone key row). */
  keys(s: string) {
    this.touched = Date.now();
    this.claimFit();
    this.send(new TextEncoder().encode(s));
  }

  /** Text as the program's paste (bracketed when it asked for that, so a newline stays a newline),
   *  then Enter a moment later, once the program has taken the paste in. */
  submit(text: string) {
    this.touched = Date.now();
    this.claimFit();
    this.term.paste(text);
    setTimeout(() => this.send(new TextEncoder().encode('\r')), 150);
  }

  setTheme(light: boolean) { this.term.options.theme = termTheme(light); }

  private send(b: Uint8Array) { if (this.ws?.readyState === WebSocket.OPEN) this.ws.send(b); }

  /** Fit to the pane and tell the terminal. `claim` makes this view the one that sets the size. */
  private resize(claim = true) {
    if (!this.visible()) return;
    try { this.fit.fit(); } catch { return; }
    if (claim && this.ws?.readyState === WebSocket.OPEN) {
      this.ws.send(JSON.stringify({ type: 'resize', cols: this.term.cols, rows: this.term.rows }));
      this.remote = { cols: this.term.cols, rows: this.term.rows };
    }
  }

  /** Fit the pane now unless it already fits (a click or key in it, or the keyboard arriving). */
  private claimFit() {
    if (!this.opened || !this.visible()) return;
    const want = this.fit.proposeDimensions();
    // nothing to do only when this view fits its pane and the terminal has that size too
    const fits = want && want.cols === this.term.cols && want.rows === this.term.rows;
    const same = !this.remote.cols || (this.remote.cols === this.term.cols && this.remote.rows === this.term.rows);
    if (!this.following && fits && same) return;
    this.following = false;
    this.resize();
  }

  /** Another view changed the terminal's size: show that grid, clipped, rather than a mismatched one. */
  private follow(cols: number, rows: number) {
    if (!this.opened || (cols === this.term.cols && rows === this.term.rows)) return;
    // A view in use keeps its size (its next keystroke takes the size back).
    if (Date.now() - this.touched < 3000) { this.resize(); return; }
    this.following = true;
    this.term.resize(cols, rows);
    // Resizing xterm reflows what it has, which no longer matches what the program drew for this
    // size: attach again for a fresh copy of the screen at the new size.
    this.resync = true;
    this.ws?.close();
  }

  private connect() {
    if (this.closed) return;
    const proto = location.protocol === 'https:' ? 'wss:' : 'ws:';
    const base = location.pathname.replace(/[^/]*$/, '');
    // a hidden view attaches without a size: it would set the terminal to a size nobody sees
    const size = this.opened && this.visible() && !this.following ? `&cols=${this.term.cols}&rows=${this.term.rows}` : '';
    const ws = new WebSocket(`${proto}//${location.host}${base}api/ws?id=${encodeURIComponent(this.id)}${size}`);
    ws.binaryType = 'arraybuffer';
    let first = true;
    // a view that follows another's size must not answer a reconnect by claiming its own
    ws.onopen = () => { this.retry = 0; if (this.opened && !this.following) this.resize(); };
    ws.onmessage = ev => {
      if (typeof ev.data === 'string') {
        try { const m = JSON.parse(ev.data); if (m.type === 'size') { this.remote = { cols: m.cols, rows: m.rows }; this.follow(m.cols, m.rows); } } catch { /* ignore */ }
        return;
      }
      if (first) { this.term.reset(); first = false; }
      this.term.write(new Uint8Array(ev.data as ArrayBuffer));
      if (!this.gotData) { this.gotData = true; this.onFirstData(); }
    };
    ws.onclose = ev => {
      this.ws = null;
      if (this.closed) return;
      if (this.resync) { this.resync = false; this.connect(); return; }
      if (ev.reason === 'exited' || ev.code === 1008) { this.onExit('exited'); return; }
      if (ev.code === 1006 && this.retry > 8) { this.onExit('lost'); return; }
      setTimeout(() => this.connect(), Math.min(5000, 300 * 2 ** this.retry++));
    };
    this.ws = ws;
  }

  focus() { if (this.opened) this.term.focus(); else this.wantFocus = true; }

  dispose() {
    this.closed = true;
    this.ro.disconnect();
    this.ws?.close();
    this.term.dispose();
    this.el.remove();
  }
}
