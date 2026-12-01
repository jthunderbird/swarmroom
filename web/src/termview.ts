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

/** Keys the app handles itself even while a terminal has focus. */
export let appKeys: (e: KeyboardEvent) => boolean = () => false;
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
  onExit: () => void = () => {};
  /** Called once, when the first output arrives. */
  onFirstData: () => void = () => {};
  private gotData = false;

  constructor(public id: string) {
    this.el = document.createElement('div');
    this.el.className = 'xt';
    const light = document.documentElement.dataset.theme === 'light';
    this.term = new Terminal({
      fontFamily: "'JetBrains Mono', ui-monospace, Menlo, Consolas, monospace",
      fontSize: 13, lineHeight: 1.15, cursorBlink: true, allowProposedApi: true, scrollback: 10000,
      theme: light ? lightTheme : darkTheme,
    });
    this.term.loadAddon(this.fit);
    this.term.loadAddon(new WebLinksAddon());
    this.term.attachCustomKeyEventHandler(e => !appKeys(e));
    this.term.onData(d => this.send(new TextEncoder().encode(d)));
    this.term.onBinary(d => this.send(Uint8Array.from(d, c => c.charCodeAt(0))));
    // xterm must be opened on an element that is in the page and has a size; opened while
    // detached or hidden it never draws. So wait for that (the observer fires when it happens).
    this.ro = new ResizeObserver(() => { if (this.opened) this.resize(); else this.tryOpen(); });
    this.ro.observe(this.el);
    this.connect();
    requestAnimationFrame(() => this.tryOpen());
  }

  private tryOpen() {
    if (this.opened || this.closed || !this.el.isConnected || this.el.clientWidth < 20 || this.el.clientHeight < 20) return;
    this.term.open(this.el);
    this.opened = true;
    this.resize();
    if (this.wantFocus) this.term.focus();
  }

  setTheme(light: boolean) { this.term.options.theme = light ? lightTheme : darkTheme; }

  private send(b: Uint8Array) { if (this.ws?.readyState === WebSocket.OPEN) this.ws.send(b); }

  private resize() {
    if (!this.el.isConnected || this.el.clientWidth < 20 || this.el.clientHeight < 20) return;
    try { this.fit.fit(); } catch { return; }
    if (this.ws?.readyState === WebSocket.OPEN) this.ws.send(JSON.stringify({ type: 'resize', cols: this.term.cols, rows: this.term.rows }));
  }

  private connect() {
    if (this.closed) return;
    const proto = location.protocol === 'https:' ? 'wss:' : 'ws:';
    const base = location.pathname.replace(/[^/]*$/, '');
    const ws = new WebSocket(`${proto}//${location.host}${base}api/ws?id=${encodeURIComponent(this.id)}`);
    ws.binaryType = 'arraybuffer';
    let first = true;
    ws.onopen = () => { this.retry = 0; if (this.opened) this.resize(); };
    ws.onmessage = ev => {
      if (first) { this.term.reset(); first = false; }
      this.term.write(new Uint8Array(ev.data as ArrayBuffer));
      if (!this.gotData) { this.gotData = true; this.onFirstData(); }
    };
    ws.onclose = ev => {
      this.ws = null;
      if (this.closed) return;
      if (ev.reason === 'exited' || ev.code === 1008) { this.onExit(); return; }
      if (ev.code === 1006 && this.retry > 8) { this.onExit(); return; }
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
