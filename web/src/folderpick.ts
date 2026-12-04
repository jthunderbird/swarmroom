// Folder field with completion: as you type a path, a list under the field shows the folders on
// the chosen host that match (read through the file browser's API), so a folder is picked by
// clicking down to it or completing with Tab, never typed out in full.

interface Entry { name: string; dir: boolean; hide?: boolean }
interface Listing { path: string; sep: string; entries: Entry[] }

const esc = (s: string) => s.replace(/[&<>"']/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]!));

/** Splits a typed path into the folder to list and the start of a name in it. */
export function splitPath(v: string): { dir: string; frag: string } {
  if (v === '' || v === '~') return { dir: '~', frag: '' };
  const i = Math.max(v.lastIndexOf('/'), v.lastIndexOf('\\'));
  if (i < 0) return { dir: '~', frag: v };
  return { dir: v.slice(0, i + 1), frag: v.slice(i + 1) };
}

/** Folders of a listing that match frag: names starting with it first, then names containing it. */
export function matches(entries: Entry[], frag: string): string[] {
  const f = frag.toLowerCase();
  const dirs = entries.filter(e => e.dir && (f.startsWith('.') || !(e.hide || e.name.startsWith('.')))).map(e => e.name);
  const a = dirs.filter(n => n.toLowerCase().startsWith(f));
  const b = f ? dirs.filter(n => !n.toLowerCase().startsWith(f) && n.toLowerCase().includes(f)) : [];
  return [...a.sort(cmp), ...b.sort(cmp)];
}
const cmp = (x: string, y: string) => x.localeCompare(y, undefined, { sensitivity: 'base', numeric: true });

export function folderPicker(input: HTMLInputElement, host: () => string, recent: () => string[]) {
  const box = document.createElement('div');
  box.className = 'fpick';
  box.hidden = true;
  document.body.append(box); // over the dialog, which scrolls and would clip it
  input.setAttribute('autocomplete', 'off');
  const cache = new Map<string, Promise<Listing>>();
  let rows: string[] = []; // full paths, in the order shown
  let hi = -1;
  let seq = 0;
  let typed = false;
  let timer = 0;

  const list = (dir: string) => {
    const k = host() + '|' + dir;
    let p = cache.get(k);
    if (!p) {
      p = fetch(`api/fs/list?path=${encodeURIComponent(dir)}&host=${encodeURIComponent(host())}`).then(async r => {
        const j = await r.json().catch(() => ({}));
        if (!r.ok) throw new Error((j as { error?: string }).error || r.statusText);
        return j as Listing;
      });
      p.catch(() => cache.delete(k));
      cache.set(k, p);
    }
    return p;
  };
  const draw = (head: string, items: { path: string; label: string; sub?: string }[], note = '') => {
    rows = items.map(x => x.path);
    hi = Math.min(hi, rows.length - 1);
    box.innerHTML = `<div class="fphead">${esc(head)}</div>` + items.map((x, i) =>
      `<button type="button" class="fprow${i === hi ? ' on' : ''}" data-i="${i}"><span class="fpic">▸</span><span class="nm">${esc(x.label)}</span>${x.sub ? `<small>${esc(x.sub)}</small>` : ''}</button>`).join('') +
      (note ? `<div class="fpnote">${esc(note)}</div>` : '');
    if (!input.isConnected) { box.remove(); return; }
    const r = input.getBoundingClientRect();
    const below = innerHeight - r.bottom - 12;
    Object.assign(box.style, { left: r.left + 'px', width: r.width + 'px', maxHeight: Math.max(140, Math.min(300, below > 160 ? below : r.top - 12)) + 'px' });
    if (below > 160 || below > r.top) { box.style.top = r.bottom + 4 + 'px'; box.style.bottom = ''; }
    else { box.style.bottom = innerHeight - r.top + 4 + 'px'; box.style.top = ''; }
    box.hidden = false;
    box.querySelector('.fprow.on')?.scrollIntoView({ block: 'nearest' });
  };
  const refresh = async () => {
    const my = ++seq;
    const v = input.value.trim();
    const rec = recent().filter(d => d && d !== v);
    if (!typed && rec.length) {
      draw('Recent folders · type to browse', rec.map(d => ({ path: d, label: d })));
      return;
    }
    const { dir, frag } = splitPath(v);
    try {
      const l = await list(dir);
      if (my !== seq) return;
      const base = l.path.endsWith(l.sep) ? l.path : l.path + l.sep;
      const ms = matches(l.entries, frag).slice(0, 200);
      draw(base, ms.map(n => ({ path: base + n, label: n })), ms.length ? '' : frag ? 'No folder here starts with that' : 'No folders inside');
    } catch (e) {
      if (my !== seq) return;
      draw(dir, [], (e as Error).message);
    }
  };
  const later = () => { clearTimeout(timer); timer = window.setTimeout(() => void refresh(), 120); };
  const pick = (i: number, into: boolean) => {
    const p = rows[i];
    if (p === undefined) return;
    const sep = p.includes('\\') && !p.includes('/') ? '\\' : '/';
    typed = true;
    input.value = into ? p + sep : p;
    hi = -1;
    input.focus();
    if (into) void refresh(); else box.hidden = true;
  };

  input.addEventListener('focus', () => void refresh());
  input.addEventListener('input', () => { typed = true; hi = -1; later(); });
  input.addEventListener('blur', () => setTimeout(() => {
    box.hidden = true;
    if (!input.isConnected) { box.remove(); removeEventListener('scroll', away, true); removeEventListener('resize', away); }
  }, 150));
  // the dialog scrolled or the window changed size: the list would be out of place
  const away = (e: Event) => { if (!box.contains(e.target as Node)) box.hidden = true; };
  addEventListener('scroll', away, true);
  addEventListener('resize', away);
  input.addEventListener('keydown', e => {
    if (box.hidden) return;
    if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      e.preventDefault();
      const n = rows.length;
      if (!n) return;
      hi = e.key === 'ArrowDown' ? (hi + 1) % n : (hi <= 0 ? n - 1 : hi - 1);
      box.querySelectorAll('.fprow').forEach((r, i) => r.classList.toggle('on', i === hi));
      box.querySelector('.fprow.on')?.scrollIntoView({ block: 'nearest' });
    } else if ((e.key === 'Tab' || (e.key === 'Enter' && !e.ctrlKey && !e.metaKey)) && rows.length && (hi >= 0 || e.key === 'Tab')) {
      e.preventDefault();
      pick(Math.max(hi, 0), true);
    } else if (e.key === 'Escape') {
      e.stopPropagation();
      box.hidden = true;
    }
  }, true);
  box.addEventListener('mousedown', e => e.preventDefault()); // keep the focus in the field
  box.addEventListener('click', e => {
    const r = (e.target as HTMLElement).closest<HTMLElement>('.fprow');
    if (r) pick(Number(r.dataset.i), true);
  });
  return {
    /** the host changed: list that host's folders */
    reset() { cache.clear(); if (document.activeElement === input) void refresh(); },
    close() { box.hidden = true; },
  };
}
