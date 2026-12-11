// File browser for one host: browse, upload (button or drag from the OS file manager), download,
// rename, delete, new folder, and drag between two browsers to move or copy across hosts.
import { ic } from './icons';

interface Entry { name: string; dir: boolean; size: number; mtime: number; link?: boolean; hide?: boolean }
interface Listing { path: string; parent: string; home: string; sep: string; entries: Entry[] }
export interface FilesCtx {
  host: string;
  hostName: string;
  path?: string;
  onPath: (p: string) => void;
  toast: (msg: string, kind?: 'ok' | 'err') => void;
}

const esc = (s: string) => s.replace(/[&<>"']/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]!));
const DRAG = 'application/x-swarmroom-files';

function size(n: number) {
  if (n < 1024) return n + ' B';
  const u = ['KB', 'MB', 'GB', 'TB'];
  let i = -1;
  do { n /= 1024; i++; } while (n >= 1024 && i < u.length - 1);
  return (n < 10 ? n.toFixed(1) : Math.round(n)) + ' ' + u[i];
}
function when(t: number) {
  if (!t) return '';
  const d = new Date(t * 1000), now = new Date();
  const same = d.getFullYear() === now.getFullYear();
  return d.toLocaleDateString(undefined, same ? { month: 'short', day: 'numeric' } : { year: 'numeric', month: 'short', day: 'numeric' }) + ' ' + d.toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit' });
}
async function api<T>(method: string, url: string, body?: unknown): Promise<T> {
  const r = await fetch(url, { method, headers: body ? { 'Content-Type': 'application/json' } : {}, body: body ? JSON.stringify(body) : undefined });
  const j = await r.json().catch(() => ({}));
  if (!r.ok) throw new Error((j as { error?: string }).error || `${r.status} ${r.statusText}`);
  return j as T;
}

export class FileBrowser {
  private l: Listing | null = null;
  private sel = new Set<string>();
  private last = '';
  private hidden = false;
  private busy = 0;
  private err = '';
  private transfers = new Map<number, { name: string; pct: number }>();
  private tid = 0;
  private root: HTMLElement;
  /** The browser's element, to put back where it was shown before. */
  get el(): HTMLElement { return this.root; }

  constructor(parent: HTMLElement, private c: FilesCtx) {
    this.root = document.createElement('div');
    this.root.className = 'fb';
    this.root.tabIndex = 0;
    parent.append(this.root);
    this.root.addEventListener('keydown', e => this.key(e));
    this.root.addEventListener('click', e => this.click(e));
    this.root.addEventListener('dblclick', e => this.dbl(e));
    this.root.addEventListener('contextmenu', e => this.menu(e));
    this.root.addEventListener('dragstart', e => this.dragStart(e));
    this.root.addEventListener('dragover', e => this.dragOver(e));
    this.root.addEventListener('dragleave', e => { if (!this.root.contains(e.relatedTarget as Node)) this.root.querySelector('.fb-list')?.classList.remove('over'); this.root.querySelectorAll('.drop').forEach(x => x.classList.remove('drop')); });
    this.root.addEventListener('drop', e => void this.drop(e));
    void this.go(c.path ?? '');
  }

  // ---- data ----

  private url(path: string, extra = '') { return `api/fs/${path}${path.includes('?') ? '&' : '?'}host=${encodeURIComponent(this.c.host)}${extra}`; }

  async go(path: string) {
    this.busy++; this.render();
    try {
      const l = await api<Listing>('GET', this.url('list?path=' + encodeURIComponent(path)));
      this.l = l; this.err = ''; this.sel.clear(); this.last = '';
      this.c.onPath(l.path);
    } catch (e) { this.err = (e as Error).message; } finally { this.busy--; }
    this.render();
  }
  private refresh() { return this.go(this.l?.path ?? ''); }

  private join(name: string) {
    const sep = this.l?.sep ?? '/';
    const p = this.l?.path ?? '';
    return p.endsWith(sep) ? p + name : p + sep + name;
  }
  private entries() { return (this.l?.entries ?? []).filter(e => this.hidden || !e.hide); }
  private selected() { return this.entries().filter(e => this.sel.has(e.name)); }

  // ---- drawing ----

  private crumbs() {
    if (!this.l) return '';
    if (this.l.path === 'drives:') return '<span class="cr">Drives</span>';
    const sep = this.l.sep;
    const parts = this.l.path.split(sep).filter(Boolean);
    const win = sep === '\\';
    let acc = win ? '' : sep;
    const out: string[] = [win ? `<button class="cr" data-go="drives:" title="All drives">This PC</button>` : `<button class="cr" data-go="${esc(sep)}">/</button>`];
    parts.forEach((p, i) => {
      acc = win ? (i === 0 ? p + sep : acc + p + sep) : acc + p + sep;
      out.push(`<span class="cs">›</span><button class="cr" data-go="${esc(acc)}">${esc(p)}</button>`);
    });
    return out.join('');
  }

  render() {
    const l = this.l;
    const scroll = this.root.querySelector('.fb-list')?.scrollTop ?? 0;
    const es = this.entries();
    const sel = this.selected();
    const tr = [...this.transfers.values()];
    this.root.innerHTML = `
      <div class="fb-bar">
        <button class="iconbtn" data-a="up" title="Up one folder" ${l?.parent ? '' : 'disabled'}>${ic('up', 'sm')}</button>
        <button class="iconbtn" data-a="home" title="Home folder">${ic('home', 'sm')}</button>
        <button class="iconbtn" data-a="refresh" title="Refresh">${ic('refresh', 'sm')}</button>
        <div class="fb-path" title="Click to type a path">${l ? `<div class="crumbs">${this.crumbs()}</div><input class="pin" value="${esc(l.path)}" spellcheck="false" hidden><button class="pedit" title="Type a path (Ctrl+L)">${ic('pencil', 'xs')}</button>` : ''}</div>
        <button class="iconbtn" data-a="mkdir" title="New folder" ${l && l.path !== 'drives:' ? '' : 'disabled'}>${ic('folderplus', 'sm')}</button>
        <button class="iconbtn" data-a="upload" title="Upload files here (or drag files and folders in)" ${l && l.path !== 'drives:' ? '' : 'disabled'}>${ic('upload', 'sm')}</button>
        <button class="iconbtn" data-a="uploaddir" title="Upload a folder here, with everything in it" ${l && l.path !== 'drives:' ? '' : 'disabled'}>${ic('folderup', 'sm')}</button>
        <button class="iconbtn" data-a="download" title="Download the selection (folders as a zip)" ${sel.length ? '' : 'disabled'}>${ic('download', 'sm')}</button>
        <button class="iconbtn" data-a="rename" title="Rename (F2)" ${sel.length === 1 ? '' : 'disabled'}>${ic('pencil', 'sm')}</button>
        <button class="iconbtn" data-a="delete" title="Delete (Del)" ${sel.length ? '' : 'disabled'}>${ic('trash', 'sm')}</button>
        <button class="iconbtn ${this.hidden ? 'on' : ''}" data-a="hidden" title="${this.hidden ? 'Hide' : 'Show'} hidden files">${ic('eye', 'sm')}</button>
      </div>
      <div class="fb-list ${this.busy ? 'busy' : ''}">
        ${this.err ? `<div class="fb-err">${esc(this.err)}</div>` : ''}
        ${l && !this.err ? `<div class="fb-head"><span></span><span>Name</span><span class="r">Size</span><span class="r">Modified</span></div>` : ''}
        ${es.map(e => `<div class="fb-row ${this.sel.has(e.name) ? 'sel' : ''} ${e.hide ? 'hide' : ''}" draggable="true" data-n="${esc(e.name)}" data-d="${e.dir ? 1 : 0}">
          <span class="fi">${ic(e.dir ? 'folder' : 'file', 'sm')}</span><span class="nm" title="${esc(e.name)}">${esc(e.name)}${e.link ? '<i> ⤷</i>' : ''}</span>
          <span class="r">${e.dir ? '' : size(e.size)}</span><span class="r">${when(e.mtime)}</span></div>`).join('')}
        ${l && !this.err && !es.length ? '<div class="fb-none">Empty folder. Drop files here to upload.</div>' : ''}
        <div class="fb-drop">${ic('upload', 'lg')}<b>Drop to upload to ${esc(this.c.hostName)}</b></div>
      </div>
      ${tr.length ? `<div class="fb-xfer">${this.batch ? `<div class="all"><span class="nm">${this.batchText()}</span><span class="bar"><i style="width:${this.batchPct()}%"></i></span></div>` : ''}${tr.map(t => `<div><span class="nm">${esc(t.name)}</span><span class="bar"><i style="width:${t.pct}%"></i></span></div>`).join('')}</div>` : ''}
      <div class="fb-foot"><span>${this.c.hostName ? esc(this.c.hostName) : ''}</span><span>${es.length} item${es.length === 1 ? '' : 's'}${sel.length ? ` · ${sel.length} selected` : ''}</span></div>
      <input type="file" class="fb-file" multiple hidden>
      <input type="file" class="fb-dir" webkitdirectory multiple hidden>`;
    const crumbs = this.root.querySelector<HTMLElement>('.crumbs');
    if (crumbs) crumbs.scrollLeft = crumbs.scrollWidth;
    const lst = this.root.querySelector('.fb-list') as HTMLElement;
    lst.scrollTop = scroll;
    // a folder chosen in the picker: every file in it, under the folder's own name
    (this.root.querySelector('.fb-dir') as HTMLInputElement).onchange = ev => {
      const f = (ev.target as HTMLInputElement).files;
      if (f?.length) void this.upload([...f].map(file => ({ file, rel: file.webkitRelativePath || file.name })), this.l!.path);
      (ev.target as HTMLInputElement).value = '';
    };
    (this.root.querySelector('.fb-file') as HTMLInputElement).onchange = ev => {
      const f = (ev.target as HTMLInputElement).files;
      if (f?.length) void this.upload([...f].map(file => ({ file, rel: file.name })), this.l!.path);
      (ev.target as HTMLInputElement).value = '';
    };
    const pathBox = this.root.querySelector('.fb-path') as HTMLElement | null;
    if (pathBox) pathBox.onclick = e => {
      if ((e.target as HTMLElement).closest('.cr')) return;
      const pin = pathBox.querySelector('.pin') as HTMLInputElement, cr = pathBox.querySelector('.crumbs') as HTMLElement;
      cr.hidden = true; pin.hidden = false; pin.focus(); pin.select();
      pin.onkeydown = ev => { ev.stopPropagation(); if (ev.key === 'Enter') void this.go(pin.value.trim()); if (ev.key === 'Escape') { pin.hidden = true; cr.hidden = false; } };
      pin.onblur = () => { pin.hidden = true; cr.hidden = false; };
    };
  }

  // ---- interaction ----

  /** Selection changed: update the rows and buttons in place. Redrawing here would replace the row
   *  between the two clicks of a double click, and the browser would lose the double click. */
  private paint() {
    const sel = this.selected();
    this.root.querySelectorAll<HTMLElement>('.fb-row').forEach(r => r.classList.toggle('sel', this.sel.has(r.dataset.n!)));
    const dis = (a: string, d: boolean) => { const b = this.root.querySelector<HTMLButtonElement>(`[data-a="${a}"]`); if (b) b.disabled = d; };
    dis('download', !sel.length); dis('rename', sel.length !== 1); dis('delete', !sel.length);
    const f = this.root.querySelector('.fb-foot span:last-child');
    if (f) { const n = this.entries().length; f.textContent = `${n} item${n === 1 ? '' : 's'}${sel.length ? ` · ${sel.length} selected` : ''}`; }
  }

  private rowOf(e: Event) { return (e.target as HTMLElement).closest<HTMLElement>('.fb-row'); }

  private click(e: MouseEvent) {
    const t = e.target as HTMLElement;
    const go = t.closest<HTMLElement>('[data-go]');
    if (go) { void this.go(go.dataset.go!); return; }
    const a = t.closest<HTMLElement>('[data-a]');
    if (a && !(a as HTMLButtonElement).disabled) { this.act(a.dataset.a!); return; }
    const row = this.rowOf(e);
    if (!row) { if (t.closest('.fb-list')) { this.sel.clear(); this.paint(); } return; }
    const n = row.dataset.n!;
    const names = this.entries().map(x => x.name);
    if (e.shiftKey && this.last) {
      const a1 = names.indexOf(this.last), b1 = names.indexOf(n);
      this.sel.clear();
      names.slice(Math.min(a1, b1), Math.max(a1, b1) + 1).forEach(x => this.sel.add(x));
    } else if (e.ctrlKey || e.metaKey) {
      this.sel.has(n) ? this.sel.delete(n) : this.sel.add(n); this.last = n;
    } else { this.sel = new Set([n]); this.last = n; }
    this.paint();
    this.root.focus();
  }

  private dbl(e: MouseEvent) {
    const row = this.rowOf(e);
    if (!row) return;
    if (row.dataset.d === '1') void this.go(this.join(row.dataset.n!));
    else this.download([row.dataset.n!]);
  }

  private key(e: KeyboardEvent) {
    if ((e.target as HTMLElement).tagName === 'INPUT') return;
    if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'l') { e.preventDefault(); (this.root.querySelector('.fb-path') as HTMLElement | null)?.click(); return; }
    const es = this.entries();
    if (e.key === 'Delete' && this.sel.size) { e.preventDefault(); void this.del(); }
    else if (e.key === 'F2' && this.sel.size === 1) { e.preventDefault(); void this.rename(); }
    else if (e.key === 'Enter' && this.sel.size === 1) { const x = this.selected()[0]; if (x.dir) void this.go(this.join(x.name)); else this.download([x.name]); }
    else if (e.key === 'Backspace' && this.l?.parent) { e.preventDefault(); void this.go(this.l.parent); }
    else if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'a') { e.preventDefault(); this.sel = new Set(es.map(x => x.name)); this.paint(); }
    else if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      e.preventDefault();
      const i = es.findIndex(x => x.name === this.last);
      const n = es[Math.max(0, Math.min(es.length - 1, i + (e.key === 'ArrowDown' ? 1 : -1)))];
      if (n) { this.sel = new Set([n.name]); this.last = n.name; this.paint(); this.root.querySelector('.fb-row.sel')?.scrollIntoView({ block: 'nearest' }); }
    }
  }

  private act(a: string) {
    switch (a) {
      case 'up': if (this.l?.parent) void this.go(this.l.parent); break;
      case 'home': void this.go(''); break;
      case 'refresh': void this.refresh(); break;
      case 'mkdir': void this.mkdir(); break;
      case 'upload': (this.root.querySelector('.fb-file') as HTMLInputElement).click(); break;
      case 'uploaddir': (this.root.querySelector('.fb-dir') as HTMLInputElement).click(); break;
      case 'download': this.download(this.selected().map(x => x.name)); break;
      case 'rename': void this.rename(); break;
      case 'delete': void this.del(); break;
      case 'hidden': this.hidden = !this.hidden; this.render(); break;
    }
  }

  private menu(e: MouseEvent) {
    const row = this.rowOf(e);
    if (!this.l || this.l.path === 'drives:') return;
    e.preventDefault();
    if (row && !this.sel.has(row.dataset.n!)) { this.sel = new Set([row.dataset.n!]); this.last = row.dataset.n!; this.paint(); }
    document.querySelector('.fb-menu')?.remove();
    const m = document.createElement('div');
    m.className = 'fb-menu';
    const sel = this.selected();
    const items: [string, string, string][] = sel.length
      ? [['download', 'download', 'Download' + (sel.some(x => x.dir) ? ' (folders as zip)' : '')], ...(sel.length === 1 ? [['rename', 'pencil', 'Rename'] as [string, string, string]] : []), ['delete', 'trash', 'Delete'], ['sep', '', ''], ['mkdir', 'folderplus', 'New folder'], ['upload', 'upload', 'Upload files here…'], ['uploaddir', 'folderup', 'Upload a folder here…']]
      : [['mkdir', 'folderplus', 'New folder'], ['upload', 'upload', 'Upload files here…'], ['uploaddir', 'folderup', 'Upload a folder here…'], ['refresh', 'refresh', 'Refresh']];
    m.innerHTML = items.map(([a, i, t]) => a === 'sep' ? '<div class="sep"></div>' : `<button data-m="${a}">${ic(i, 'sm')}${t}</button>`).join('');
    m.style.left = Math.min(e.clientX, innerWidth - 200) + 'px';
    m.style.top = Math.min(e.clientY, innerHeight - items.length * 30 - 20) + 'px';
    document.body.append(m);
    const close = () => { m.remove(); document.removeEventListener('mousedown', away, true); };
    const away = (ev: MouseEvent) => { if (!m.contains(ev.target as Node)) close(); };
    document.addEventListener('mousedown', away, true);
    m.onclick = ev => { const b = (ev.target as HTMLElement).closest<HTMLElement>('[data-m]'); if (b) { close(); this.act(b.dataset.m!); } };
  }

  // ---- operations ----

  private async op(verb: string, path: string, to = '') {
    await api('POST', 'api/fs/op', { host: this.c.host, verb, path, to });
  }

  private async mkdir() {
    const name = prompt('New folder name');
    if (!name) return;
    try { await this.op('mkdir', this.join(name)); await this.refresh(); this.sel = new Set([name]); this.render(); } catch (e) { this.c.toast((e as Error).message, 'err'); }
  }

  private async rename() {
    const x = this.selected()[0];
    if (!x) return;
    const name = prompt('Rename to', x.name);
    if (!name || name === x.name) return;
    try { await this.op('rename', this.join(x.name), this.join(name)); await this.refresh(); this.sel = new Set([name]); this.render(); } catch (e) { this.c.toast((e as Error).message, 'err'); }
  }

  private async del() {
    const xs = this.selected();
    if (!xs.length) return;
    const what = xs.length === 1 ? `"${xs[0].name}"${xs[0].dir ? ' and everything in it' : ''}` : `${xs.length} items (folders with everything in them)`;
    if (!confirm(`Delete ${what} on ${this.c.hostName}? This cannot be undone.`)) return;
    try { for (const x of xs) await this.op('rm', this.join(x.name)); } catch (e) { this.c.toast((e as Error).message, 'err'); }
    await this.refresh();
  }

  private download(names: string[]) {
    // one link click each: the browser's own download handling shows progress and saves it
    names.forEach((n, i) => setTimeout(() => {
      const a = document.createElement('a');
      a.href = this.url('get?path=' + encodeURIComponent(this.join(n)));
      a.download = '';
      document.body.append(a); a.click(); a.remove();
    }, i * 300));
  }

  /** Upload files (with their folder-relative names) into a folder, asking once before replacing. */
  private async upload(files: { file: File; rel: string }[], dir: string) {
    if (!files.length) return;
    const sep = this.l?.sep ?? '/';
    const same = dir === this.l?.path;
    const clash = same ? files.filter(f => !f.rel.includes('/') && this.l!.entries.some(e => e.name === f.rel)) : [];
    let overwrite = false;
    if (clash.length) {
      if (!confirm(`${clash.length === 1 ? `"${clash[0].rel}" already exists` : `${clash.length} files already exist`} in this folder. Replace ${clash.length === 1 ? 'it' : 'them'}?`)) return;
      overwrite = true;
    }
    let failed = 0;
    // the whole upload: one bar over the per-file ones, by bytes
    const b = this.batch = { files: files.length, done: 0, total: files.reduce((n, f) => n + f.file.size, 0), sent: 0 };
    for (const f of files) {
      const target = (dir.endsWith(sep) ? dir : dir + sep) + f.rel.split('/').join(sep);
      const id = ++this.tid;
      const sentBefore = b.sent;
      this.transfers.set(id, { name: f.rel, pct: 0 });
      this.render();
      try {
        await new Promise<void>((res, rej) => {
          const x = new XMLHttpRequest();
          x.open('PUT', this.url('put?path=' + encodeURIComponent(target) + (overwrite ? '&overwrite=1' : '') + '&mtime=' + f.file.lastModified));
          x.upload.onprogress = ev => { const t = this.transfers.get(id); if (t && ev.lengthComputable) { t.pct = Math.round(ev.loaded / ev.total * 100); b.sent = sentBefore + Math.min(ev.loaded, f.file.size); this.paintXfer(); } };
          x.onload = () => { if (x.status < 300) res(); else { let m = x.statusText; try { m = JSON.parse(x.responseText).error || m; } catch { /* keep */ } rej(new Error(m)); } };
          x.onerror = () => rej(new Error('network error'));
          x.send(f.file);
        });
      } catch (e) { failed++; this.c.toast(`${f.rel}: ${(e as Error).message}`, 'err'); }
      b.done++;
      b.sent = sentBefore + f.file.size;
      this.transfers.delete(id);
    }
    this.batch = null;
    if (files.length - failed) this.c.toast(`Uploaded ${files.length - failed} file${files.length - failed === 1 ? '' : 's'} to ${this.c.hostName}`);
    await this.refresh();
  }

  private batch: { files: number; done: number; total: number; sent: number } | null = null;
  private batchPct() { const b = this.batch!; return b.total ? Math.round(b.sent / b.total * 100) : Math.round(b.done / Math.max(1, b.files) * 100); }
  private batchText() { const b = this.batch!; return `${b.files === 1 ? 'Uploading' : `${Math.min(b.done + 1, b.files)} of ${b.files} files`} · ${size(b.sent)} of ${size(b.total)} · ${this.batchPct()}%`; }

  private paintXfer() {
    const all = this.root.querySelector<HTMLElement>('.fb-xfer > .all');
    if (all && this.batch) {
      (all.querySelector('.nm') as HTMLElement).textContent = this.batchText();
      (all.querySelector('i') as HTMLElement).style.width = this.batchPct() + '%';
    }
    const rows = this.root.querySelectorAll<HTMLElement>('.fb-xfer > div:not(.all)');
    [...this.transfers.values()].forEach((t, i) => { const b = rows[i]?.querySelector('i') as HTMLElement | null; if (b) b.style.width = t.pct + '%'; });
  }

  // ---- drag and drop ----

  private dragStart(e: DragEvent) {
    const row = this.rowOf(e);
    if (!row || !e.dataTransfer) return;
    if (!this.sel.has(row.dataset.n!)) { this.sel = new Set([row.dataset.n!]); this.paint(); }
    const paths = this.selected().map(x => this.join(x.name));
    e.dataTransfer.setData(DRAG, JSON.stringify({ host: this.c.host, paths }));
    e.dataTransfer.setData('text/plain', paths.join('\n'));
    e.dataTransfer.effectAllowed = 'copyMove';
  }

  private dragOver(e: DragEvent) {
    if (!this.l || this.l.path === 'drives:') return;
    const types = e.dataTransfer?.types ?? [];
    if (!types.includes('Files') && !types.includes(DRAG)) return;
    e.preventDefault();
    this.root.querySelectorAll('.drop').forEach(x => x.classList.remove('drop'));
    const row = this.rowOf(e);
    if (row?.dataset.d === '1') row.classList.add('drop');
    else this.root.querySelector('.fb-list')?.classList.add('over');
  }

  private async drop(e: DragEvent) {
    if (!this.l || this.l.path === 'drives:') return;
    const dt = e.dataTransfer;
    if (!dt) return;
    const types = dt.types;
    if (!types.includes('Files') && !types.includes(DRAG)) return;
    e.preventDefault();
    this.root.querySelector('.fb-list')?.classList.remove('over');
    const row = this.rowOf(e);
    this.root.querySelectorAll('.drop').forEach(x => x.classList.remove('drop'));
    const dir = row?.dataset.d === '1' ? this.join(row.dataset.n!) : this.l.path;
    if (types.includes(DRAG)) {
      const src = JSON.parse(dt.getData(DRAG)) as { host: string; paths: string[] };
      if (src.host === this.c.host) {
        // inside one host: a move into the folder dropped on
        if (dir === this.l.path && !row) return;
        try { for (const p of src.paths) { const base = p.split(/[\\/]/).filter(Boolean).pop()!; if (p !== dir) await this.op('rename', p, (dir.endsWith(this.l.sep) ? dir : dir + this.l.sep) + base); } this.c.toast('Moved'); } catch (er) { this.c.toast((er as Error).message, 'err'); }
      } else {
        try {
          this.c.toast(`Copying to ${this.c.hostName}…`);
          const r = await api<{ files: number }>('POST', 'api/fs/copy', { fromHost: src.host, toHost: this.c.host, paths: src.paths, to: dir });
          this.c.toast(`Copied ${r.files} file${r.files === 1 ? '' : 's'} to ${this.c.hostName}`);
        } catch (er) { this.c.toast((er as Error).message, 'err'); }
      }
      await this.refresh();
      return;
    }
    // from the OS file manager: files and whole folders
    const items = [...dt.items].map(i => i.webkitGetAsEntry?.()).filter(Boolean) as FileSystemEntry[];
    const out: { file: File; rel: string }[] = [];
    if (items.length) { for (const it of items) await this.walk(it, '', out); }
    else [...dt.files].forEach(f => out.push({ file: f, rel: f.name }));
    await this.upload(out, dir);
  }

  private async walk(en: FileSystemEntry, prefix: string, out: { file: File; rel: string }[]) {
    if (en.isFile) {
      const f = await new Promise<File>((res, rej) => (en as FileSystemFileEntry).file(res, rej));
      out.push({ file: f, rel: prefix + en.name });
    } else if (en.isDirectory) {
      const rd = (en as FileSystemDirectoryEntry).createReader();
      for (;;) {
        const batch = await new Promise<FileSystemEntry[]>((res, rej) => rd.readEntries(res, rej));
        if (!batch.length) break;
        for (const b of batch) await this.walk(b, prefix + en.name + '/', out);
      }
    }
  }
}
