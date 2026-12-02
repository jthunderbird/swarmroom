// The browser pane: a tab of the headless browser swarmroom runs on its computer, shown as a
// stream of frames, with this pane's mouse, keys and clipboard sent to it.
import { ic } from './icons';
import { appKeys, copyText } from './termview';

const esc = (s: string) => s.replace(/[&<>"']/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]!));

export interface BrowserState { url: string; title: string }

export class BrowserView {
  el: HTMLDivElement;
  private img: HTMLImageElement;
  private view: HTMLDivElement;
  private keys: HTMLTextAreaElement;
  private addr: HTMLInputElement;
  private note: HTMLDivElement;
  private ws: WebSocket | null = null;
  private closed = false;
  private retry = 0;
  private url: string;
  private title = '';
  private busy = false;
  private frameURL = '';
  private size = { w: 0, h: 0 };
  private moveQ: MouseEvent | null = null;
  private ro: ResizeObserver;
  private sizeT = 0;
  private down = false;
  private onUp: (e: MouseEvent) => void = () => {};
  /** The page changed (address or title): the pane saves it and updates its header. */
  onState: (s: BrowserState) => void = () => {};
  /** The expand button: fill the window with this pane, or go back to the layout. */
  onExpand: () => void = () => {};
  /** Whether the pane fills the window now (for the expand button's icon). */
  expanded: () => boolean = () => false;
  private shownExpanded: boolean | null = null;

  /** `host` is the host whose browser shows this pane (its agent runs it); `hostName` names it. */
  constructor(public id: string, public host: string, private hostName: string, url = '') {
    this.url = url;
    this.el = document.createElement('div');
    this.el.className = 'bw';
    this.el.innerHTML = `
      <div class="bw-bar">
        <button class="iconbtn" data-b="back" title="Back (Alt+Left)" disabled>${ic('back', 'sm')}</button>
        <button class="iconbtn fwd" data-b="fwd" title="Forward (Alt+Right)" disabled>${ic('back', 'sm')}</button>
        <button class="iconbtn" data-b="reload" title="Reload (F5)">${ic('refresh', 'sm')}</button>
        <input class="bw-addr" spellcheck="false" placeholder="Address or search (localhost is ${esc(hostName)})" value="${esc(url)}">
        <button class="iconbtn" data-b="expand" title="Fill the window">${ic('max', 'sm')}</button>
      </div>
      <div class="bw-view"><img alt="" draggable="false"><textarea class="bw-keys" aria-label="Browser page" spellcheck="false"></textarea><div class="bw-note" hidden></div></div>`;
    this.view = this.el.querySelector('.bw-view')!;
    this.img = this.el.querySelector('img')!;
    this.keys = this.el.querySelector('.bw-keys')!;
    this.addr = this.el.querySelector('.bw-addr')!;
    this.note = this.el.querySelector('.bw-note')!;
    this.wire();
    this.ro = new ResizeObserver(() => { clearTimeout(this.sizeT); this.sizeT = window.setTimeout(() => this.sendSize(), 80); });
    this.ro.observe(this.view);
    this.connect();
  }

  private send(m: object) { if (this.ws?.readyState === WebSocket.OPEN) this.ws.send(JSON.stringify(m)); }

  private paintExpand() {
    const x = this.expanded();
    if (x === this.shownExpanded) return;
    this.shownExpanded = x;
    const b = this.el.querySelector('[data-b="expand"]')!;
    b.innerHTML = ic(x ? 'min' : 'max', 'sm');
    b.setAttribute('title', x ? 'Back to the layout' : 'Fill the window');
  }

  private sendSize() {
    this.paintExpand();
    const w = Math.floor(this.view.clientWidth), h = Math.floor(this.view.clientHeight);
    if (w < 50 || h < 50) return; // hidden tab or page
    this.size = { w, h };
    this.img.style.width = w + 'px';
    this.img.style.height = h + 'px';
    this.send({ t: 'size', w, h, dpr: Math.min(2, Math.max(1, window.devicePixelRatio || 1)) });
  }

  private connect() {
    if (this.closed) return;
    const proto = location.protocol === 'https:' ? 'wss:' : 'ws:';
    const base = location.pathname.replace(/[^/]*$/, '');
    const ws = new WebSocket(`${proto}//${location.host}${base}api/browser/ws?host=${encodeURIComponent(this.host)}&id=${encodeURIComponent(this.id)}&url=${encodeURIComponent(this.url)}`);
    ws.binaryType = 'arraybuffer';
    let failed = false, opened = false;
    ws.onopen = () => { opened = true; this.retry = 0; this.sendSize(); };
    ws.onmessage = ev => {
      if (typeof ev.data !== 'string') return this.frame(ev.data as ArrayBuffer);
      let m: { t: string; url?: string; title?: string; back?: boolean; fwd?: boolean; busy?: boolean; text?: string; code?: string; msg?: string; canInstall?: boolean; err?: string; errURL?: string; where?: string };
      try { m = JSON.parse(ev.data); } catch { return; }
      if (m.t === 'state') {
        if (m.err) {
          let local = false;
          try { const h = new URL(m.errURL ?? '').hostname; local = h === 'localhost' || h === '127.0.0.1' || h === '[::1]' || h.endsWith('.localhost'); } catch { /* not a URL */ }
          this.showNote(`<b>Could not open ${esc(m.errURL ?? '')}</b><p><code>${esc(m.err)}</code></p>${local ? `<p>This browser runs on <b>${esc(m.where ?? 'the computer swarmroom runs on')}</b>, so localhost is that computer. Is the app running there, on that port?</p>` : ''}<button class="btn" data-b="again" data-u="${esc(m.errURL ?? '')}">Try again</button>`);
        } else this.showNote('');
        (this.el.querySelector('[data-b="back"]') as HTMLButtonElement).disabled = !m.back;
        (this.el.querySelector('[data-b="fwd"]') as HTMLButtonElement).disabled = !m.fwd;
        this.busy = !!m.busy;
        const rl = this.el.querySelector('[data-b="reload"]')!;
        rl.innerHTML = ic(this.busy ? 'x' : 'refresh', 'sm');
        rl.setAttribute('title', this.busy ? 'Stop' : 'Reload (F5)');
        const url = m.url === 'about:blank' ? '' : m.url ?? '';
        if (document.activeElement !== this.addr) this.addr.value = url;
        if (url !== this.url || (m.title ?? '') !== this.title) {
          this.url = url; this.title = m.title ?? '';
          this.onState({ url: this.url, title: this.title });
        }
      } else if (m.t === 'copy' && m.text) copyText(m.text);
      else if (m.t === 'error') {
        failed = true;
        if (m.code === 'nobrowser') this.showNote(`<b>No browser on ${esc(this.hostName)}</b><p>The browser pane runs Chrome, Edge or Chromium on the host it shows, so its localhost is that host. None was found there.</p>${m.canInstall ? `<button class="btn primary" data-b="install">Download Chromium (about 100 MB)</button><p class="sub">Google's Chrome for Testing build, downloaded by ${esc(this.hostName)} into swarmroom's folder there.</p>` : ''}`);
        else this.showNote(`<b>The browser could not start</b><p>${esc(m.msg ?? '')}</p><button class="btn" data-b="retry">Try again</button>`);
      }
    };
    ws.onclose = ev => {
      this.ws = null;
      if (this.closed || failed) return;
      if (ev.reason === 'gone') { this.connect(); return; } // the tab ended: open it again
      if (!opened && this.retry >= 2) this.showNote(`<b>Cannot reach the browser on ${esc(this.hostName)}</b><p>It runs in swarmroom's agent there. swarmroom keeps trying.</p>`);
      setTimeout(() => this.connect(), Math.min(5000, 300 * 2 ** this.retry++));
    };
    this.ws = ws;
  }

  private showNote(html: string) {
    this.note.hidden = !html;
    if (html) this.note.innerHTML = `<div class="card">${html}</div>`;
  }

  private frame(b: ArrayBuffer) {
    const u = URL.createObjectURL(new Blob([b], { type: 'image/jpeg' }));
    const old = this.frameURL;
    this.frameURL = u;
    this.img.onload = () => { if (old) URL.revokeObjectURL(old); };
    this.img.src = u;
  }

  private navigate(u: string) {
    u = u.trim();
    if (!u) return;
    this.send({ t: 'nav', url: u });
    this.keys.focus({ preventScroll: true }); // the page has the keyboard now; the address bar shows where it went
  }

  private wire() {
    this.el.addEventListener('click', e => {
      const b = (e.target as HTMLElement).closest<HTMLElement>('[data-b]');
      if (!b) return;
      switch (b.dataset.b) {
        case 'back': this.send({ t: 'back' }); break;
        case 'fwd': this.send({ t: 'fwd' }); break;
        case 'reload': this.send({ t: this.busy ? 'stop' : 'reload' }); break;
        case 'again': this.navigate(b.dataset.u ?? this.addr.value); break;
        case 'expand': this.onExpand(); break;
        case 'retry': this.showNote(''); this.connect(); break;
        case 'install': void this.install(b); break;
      }
    });
    this.addr.addEventListener('keydown', e => {
      if (e.key === 'Enter') { e.preventDefault(); this.navigate(this.addr.value); }
      if (e.key === 'Escape') { this.addr.value = this.url; this.focus(); }
    });
    this.addr.addEventListener('focus', () => this.addr.select());

    const pos = (e: MouseEvent) => { const r = this.img.getBoundingClientRect(); return { x: Math.round(e.clientX - r.left), y: Math.round(e.clientY - r.top) }; };
    const btn = (b: number) => ['left', 'middle', 'right'][b] ?? 'none';
    const surface = this.view;
    surface.addEventListener('mousedown', e => {
      if ((e.target as HTMLElement).closest('.bw-note')) return;
      e.preventDefault();
      this.down = true;
      this.keys.focus({ preventScroll: true });
      this.send({ t: 'mouse', type: 'mousePressed', ...pos(e), button: btn(e.button), buttons: e.buttons, clickCount: e.detail || 1, mods: mods(e) });
    });
    // released anywhere (the drag may leave the pane)
    this.onUp = e => {
      if (!this.down) return;
      this.down = false;
      this.send({ t: 'mouse', type: 'mouseReleased', ...pos(e), button: btn(e.button), buttons: e.buttons, clickCount: e.detail || 1, mods: mods(e) });
    };
    window.addEventListener('mouseup', this.onUp);
    surface.addEventListener('mousemove', e => {
      if (!this.moveQ) requestAnimationFrame(() => {
        const m = this.moveQ; this.moveQ = null;
        if (m) this.send({ t: 'mouse', type: 'mouseMoved', ...pos(m), button: m.buttons & 1 ? 'left' : m.buttons & 2 ? 'right' : 'none', buttons: m.buttons, mods: mods(m) });
      });
      this.moveQ = e;
    });
    surface.addEventListener('wheel', e => {
      e.preventDefault();
      const k = e.deltaMode === 1 ? 40 : e.deltaMode === 2 ? this.size.h : 1;
      this.send({ t: 'wheel', ...pos(e), dx: e.deltaX * k, dy: e.deltaY * k, mods: mods(e) });
    }, { passive: false });
    surface.addEventListener('contextmenu', e => e.preventDefault());

    this.keys.addEventListener('keydown', e => {
      if (appKeys(e)) return;
      if (e.isComposing) return;
      const c = e.ctrlKey || e.metaKey, k = e.key.toLowerCase();
      if (c && k === 'v') return; // the browser's paste event brings the text (below)
      if (c && k === 'l') { e.preventDefault(); this.addr.focus(); return; }
      if (e.key === 'F5' || (c && k === 'r')) { e.preventDefault(); this.send({ t: 'reload' }); return; }
      if (e.altKey && e.key === 'ArrowLeft') { e.preventDefault(); this.send({ t: 'back' }); return; }
      if (e.altKey && e.key === 'ArrowRight') { e.preventDefault(); this.send({ t: 'fwd' }); return; }
      e.preventDefault();
      if (c && (k === 'c' || k === 'x')) this.send({ t: 'copy' }); // the page's clipboard is not this one: bring the selection here
      const commands = c ? ({ a: ['selectAll'], c: ['copy'], x: ['cut'], z: e.shiftKey ? ['redo'] : ['undo'], y: ['redo'] } as Record<string, string[]>)[k] : undefined;
      const text = e.key === 'Enter' ? '\r' : (e.key.length === 1 && !c && !e.altKey ? e.key : '');
      this.send({ t: 'key', type: text ? 'keyDown' : 'rawKeyDown', key: e.key, code: e.code, keyCode: e.keyCode, text, mods: mods(e), commands });
    });
    this.keys.addEventListener('keyup', e => {
      if (appKeys(e)) return;
      this.send({ t: 'key', type: 'keyUp', key: e.key, code: e.code, keyCode: e.keyCode, mods: mods(e) });
    });
    this.keys.addEventListener('paste', e => {
      e.preventDefault();
      const t = e.clipboardData?.getData('text/plain');
      if (t) this.send({ t: 'text', text: t });
    });
    // typed with an input method (composition): the finished text arrives here
    this.keys.addEventListener('compositionend', e => { if (e.data) this.send({ t: 'text', text: e.data }); this.keys.value = ''; });
    this.keys.addEventListener('input', () => { if (!(this.keys as unknown as { isComposing?: boolean }).isComposing) this.keys.value = ''; });
  }

  private async install(b: HTMLElement) {
    b.setAttribute('disabled', '');
    b.textContent = 'Downloading…';
    const base = location.pathname.replace(/[^/]*$/, '');
    try {
      const r = await fetch(`${base}api/browser/install?host=${encodeURIComponent(this.host)}`, { method: 'POST' });
      const j = await r.json() as { error?: string };
      if (!r.ok) throw new Error(j.error || r.statusText);
      this.showNote('');
      this.connect();
    } catch (err) {
      this.showNote(`<b>Download failed</b><p>${esc(String((err as Error).message ?? err))}</p><button class="btn" data-b="retry">Try again</button>`);
    }
  }

  focus() { if (this.url) this.keys.focus({ preventScroll: true }); else this.addr.focus(); }

  /** The pane is closed for good: close the browser tab too. */
  close() {
    const base = location.pathname.replace(/[^/]*$/, '');
    void fetch(`${base}api/browser/tab?host=${encodeURIComponent(this.host)}&id=${encodeURIComponent(this.id)}`, { method: 'DELETE' });
  }

  dispose() {
    this.closed = true;
    this.ro.disconnect();
    window.removeEventListener('mouseup', this.onUp);
    this.ws?.close();
    if (this.frameURL) URL.revokeObjectURL(this.frameURL);
    this.el.remove();
  }
}

/** DevTools modifier bits: Alt 1, Ctrl 2, Meta 4, Shift 8. */
function mods(e: MouseEvent | KeyboardEvent) { return (e.altKey ? 1 : 0) | (e.ctrlKey ? 2 : 0) | (e.metaKey ? 4 : 0) | (e.shiftKey ? 8 : 0); }
