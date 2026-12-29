// swarmroom web UI: sidebar of hosts and sessions, a split-pane stage, and full-screen promptpad and hivewire.
import './style.css';
import './app.css';
import { ic } from './icons';
import { logo } from './logos';
import { FileBrowser } from './files';
import { folderPicker } from './folderpick';
import { BrowserView } from './browser';
import { canDictate, Dictation, errorText, glue } from './voice';
import { canTalk, Talk, type TalkState } from './talk';
import { api, type HistoryEntry, type HostState, type Session, type State, type TermInfo } from './api';
import { TermView, setAppKeys, lastDrag } from './termview';
import { THEMES, type Kind, type Theme, applyTheme, byId, defaultFor } from './themes';

// ================= types =================
type View =
  | { k: 'session'; host: string; id: string }
  | { k: 'term'; id: string; host?: string; cwd?: string }
  | { k: 'pad' }
  | { k: 'hive'; host?: string; id?: string }
  | { k: 'files'; host: string; path?: string }
  | { k: 'browser'; id: string; host?: string; url?: string; title?: string } // host: whose browser (absent: this computer)
  | { k: 'empty'; from?: { host: string; id: string } };
// A pane (leaf) holds one or more tabs; v is the tab shown. Each tab keeps its own body (terminal,
// page) while another tab is shown, so switching tabs is instant and nothing reloads.
// name: what the user renamed the tab to (not for a session, which shows the session's name)
interface Tab { id: string; v: View; name?: string }
class Leaf {
  readonly t = 'leaf' as const;
  id: string;
  tabs: Tab[];
  cur: number;
  constructor(v: View, id = nid(), tabs?: Tab[], cur = 0) {
    this.id = id;
    this.tabs = tabs?.length ? tabs : [{ id, v }];
    this.cur = Math.min(Math.max(0, cur), this.tabs.length - 1);
  }
  get v(): View { return this.tabs[this.cur].v; }
  set v(x: View) {
    const t = this.tabs[this.cur];
    if (t.v.k !== x.k) delete t.name; // a custom name belongs to what the tab showed
    t.v = x;
  }
  /** The shown tab's id: bodies are kept per tab. */
  get tid(): string { return this.tabs[this.cur].id; }
  toJSON() { return { t: this.t, id: this.id, tabs: this.tabs, cur: this.cur }; }
}
interface Split { t: 'split'; id: string; dir: 'row' | 'col'; a: Node; b: Node; ratio: number }
type Node = Leaf | Split;

const $ = <T extends Element = HTMLElement>(s: string, r: ParentNode = document) => r.querySelector(s) as T | null;
const $$ = <T extends Element = HTMLElement>(s: string, r: ParentNode = document) => [...r.querySelectorAll(s)] as T[];
const esc = (s: unknown) => String(s ?? '').replace(/[&<>"]/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' }[c]!));
const ls = {
  get(k: string) { try { return localStorage.getItem(k); } catch { return null; } },
  set(k: string, v: string) { try { localStorage.setItem(k, v); } catch { /* private mode */ } },
};

// ================= phone view =================
// On a phone (a window 767 px wide or less, or forced in Settings) swarmroom shows the session
// list as its home page and one pane at a time, and a session is typed into through the
// composer, a native text box above the keyboard (see docs/plan-phone-view.md in the context
// repository). Layouts are not changed: a phone only draws them differently.
type ViewMode = 'auto' | 'phone' | 'desktop';
let viewMode = (ls.get('swarmroom.view') as ViewMode) || 'auto';
const narrow = matchMedia('(max-width: 767px)');
const isPhone = () => viewMode === 'phone' || (viewMode === 'auto' && narrow.matches);
function applyPhone() { document.body.classList.toggle('phone', isPhone()); }
narrow.addEventListener('change', () => { applyPhone(); renderAll(); });
// the area the on-screen keyboard leaves free: the app and the composer fit in it
if (window.visualViewport) {
  const vv = window.visualViewport;
  const fit = () => {
    document.documentElement.style.setProperty('--vvh', vv.height + 'px');
    document.documentElement.style.setProperty('--vvtop', vv.offsetTop + 'px');
  };
  vv.addEventListener('resize', fit);
  vv.addEventListener('scroll', fit);
  fit();
}
// the phone key row, in order: [key, label, what it types]
const KEYS: [string, string, string][] = [
  ['esc', 'Esc', '\x1b'], ['tab', 'Tab', '\t'], ['up', '↑', '\x1b[A'], ['down', '↓', '\x1b[B'], ['enter', '⏎', '\r'],
  ['ctrlc', '^C', '\x03'], ['1', '1', '1'], ['2', '2', '2'], ['3', '3', '3'],
];

// Installable as an app (Chrome's "Install swarmroom"): the browser wants a service worker. It
// only works over https or on localhost, and is not needed in swarmroom's own window.
if ('serviceWorker' in navigator && isSecureContext && !(window as unknown as { swarmroomWindow?: unknown }).swarmroomWindow) {
  navigator.serviceWorker.register('sw.js').catch(() => { /* not installable here; nothing else depends on it */ });
}

// ================= state =================
let S: State | null = null;
const nid = () => 'n' + Math.random().toString(36).slice(2, 10);
const leaf = (v: View): Leaf => new Leaf(v);
/** Stored layouts are plain JSON: make their panes Leaf objects again (older ones have one view, no tabs). */
function hydrate(n: any): Node {
  if (n?.t === 'split') return { ...n, a: hydrate(n.a), b: hydrate(n.b) } as Split;
  return new Leaf(n?.v ?? { k: 'empty' }, n?.id ?? nid(), n?.tabs, n?.cur);
}
const mkSplit = (dir: 'row' | 'col', a: Node, b: Node, ratio = 0.5): Split => ({ t: 'split', id: nid(), dir, a, b, ratio });

// Every session has its own workspace: the splits, terminals and panes you built around it.
// Clicking a session in the sidebar brings its workspace back exactly as you left it. "home" is
// the workspace shown before any session is picked. Workspaces are kept by swarmroom (/api/ui),
// so they survive restarts and are the same on every device; which one is open is per device.
interface Workspace { layout: Node; focus: string; maxed: string | null }
let workspaces: Record<string, Workspace> = {};
let current = ls.get('swarmroom.current') || 'home';
let layout: Node = leaf({ k: 'empty' });
let focus = layout.id;
let maxed: string | null = null;
const wsKeyOf = (s: Session) => s.host + '|' + s.sessionId;
function newWorkspace(key: string): Workspace {
  const [host, sid] = key.split('|');
  const l = leaf(sid ? { k: 'session', host, id: sid } : { k: 'empty' });
  return { layout: l, focus: l.id, maxed: null };
}
function stash() { workspaces[current] = { layout, focus, maxed }; }
function load(key: string) {
  const w = workspaces[key] ??= newWorkspace(key);
  current = key; layout = w.layout; focus = w.focus; maxed = w.maxed;
  if (!findLeaf(focus)) focus = leaves()[0].id;
  ls.set('swarmroom.current', key);
}
/** Show a session's workspace (creating it with just the session the first time). */
function switchTo(key: string) {
  full = null;
  swarm = null;
  if (key === current) { renderAll(); return; }
  stash(); load(key); renderAll(); focusBody(focus);
}
let full: 'pad' | 'hive' | 'files' | null = null;
// ---- swarm view: the workspaces of the 4 most recently active running sessions, in a 2x2 grid ----
// swarm holds the workspace keys shown, in their cells' order (null: not shown). While the same
// sessions stay the top 4 their cells keep their places; one that is new to the top 4 reorders the
// cells. Leaving the view and coming back takes the current order.
let swarm: string[] | null = null;
function swarmTop(): string[] {
  return allSessions().filter(s => s.running && s.ui !== 'offline')
    .sort((a, b) => (b.activity || b.startedAt) - (a.activity || a.startedAt))
    .slice(0, 4).map(wsKeyOf);
}
/** Runs fn with workspace key loaded as the current one, then puts the current one back. */
function withWs(key: string, fn: () => void) {
  const prev = current;
  if (key === prev) { fn(); return; }
  stash(); load(key);
  try { fn(); } finally { stash(); load(prev); }
}
function openSwarm() {
  const top = swarmTop();
  if (!top.length) { toast('No session is running'); return; }
  full = null;
  swarm = top;
  if (!top.includes(current)) { stash(); load(top[0]); }
  renderAll();
  focusBody(focus);
}
/** After a poll: a session new to the top 4 reorders the cells; the top 4 shuffling does not. */
function updateSwarm(): boolean {
  if (!swarm) return false;
  const top = swarmTop();
  if (top.length === swarm.length && top.every(k => swarm!.includes(k))) return false;
  if (!top.length) { swarm = null; return true; }
  swarm = top;
  if (!top.includes(current)) { stash(); load(top[0]); }
  return true;
}
let fullFiles = 'local'; // host shown in the Files page
const filePages: Record<string, FileBrowser> = {};
let fullHive = ''; // host shown in the full-screen hivewire
let theme: 'dark' | 'light' = (ls.get('swarmroom.theme') as 'dark' | 'light') || (matchMedia('(prefers-color-scheme: light)').matches ? 'light' : 'dark');
const closedHosts = new Set<string>(JSON.parse(ls.get('swarmroom.closedHosts') || '[]'));
const pending = new Map<string, number>(); // host|id of sessions we just started -> time
// host|sessionId -> the agent terminal a takeover or new session just put it in, so the pane
// shows it at once instead of waiting for the next poll to report the session as held.
const heldHint = new Map<string, { term: string; at: number }>();
function heldTerm(host: string, id: string, s?: Session | null): string | undefined {
  if (s?.held) return s.held;
  const h = heldHint.get(host + '|' + (s?.sessionId ?? id));
  if (h && Date.now() - h.at < 60000 && (!s || s.pid === 0 || !s.running || s.kind !== 'background')) return h.term;
  return undefined;
}
let splitDir: 'row' | 'col' | 'tab' = 'row';

let saveT = 0;
let uiLoaded = false;
/** Store all workspaces in swarmroom (debounced). */
function save() {
  stash();
  if (!uiLoaded) return;
  clearTimeout(saveT);
  saveT = window.setTimeout(() => { void fetch('api/ui', { method: 'PUT', body: JSON.stringify({ v: 1, workspaces, pins }) }).catch(() => {}); }, 400);
}
async function loadUI() {
  try {
    const j = await (await fetch('api/ui', { cache: 'no-store' })).json();
    if (j && j.v === 1 && j.workspaces) {
      workspaces = j.workspaces;
      for (const w of Object.values(workspaces)) w.layout = hydrate(w.layout);
      if (Array.isArray(j.pins)) pins = j.pins;
    }
  } catch { /* start fresh */ }
  uiLoaded = true;
  load(workspaces[current] ? current : 'home');
}
const allLeaves = () => { stash(); return Object.values(workspaces).flatMap(w => leaves(w.layout)); };

function leaves(n: Node = layout, out: Leaf[] = []): Leaf[] {
  if (n.t === 'leaf') out.push(n); else { leaves(n.a, out); leaves(n.b, out); }
  return out;
}
const findLeaf = (id: string | null) => leaves().find(l => l.id === id) || null;
function mapTree(n: Node, fn: (n: Node) => Node | undefined): Node {
  const r = fn(n);
  if (r !== undefined) return r;
  if (n.t === 'split') { n.a = mapTree(n.a, fn); n.b = mapTree(n.b, fn); }
  return n;
}
function splitLeaf(id: string, dir: 'row' | 'col' | 'tab', v: View) {
  if (v.k === 'empty' && !v.from) {
    const o = findLeaf(id);
    if (o?.v.k === 'session') v.from = { host: o.v.host, id: o.v.id };
    else if (o?.v.k === 'hive' && o.v.host && o.v.id) v.from = { host: o.v.host, id: o.v.id };
    else if (current.includes('|')) { const [host, sid] = current.split('|'); v.from = { host, id: sid }; } // the workspace's own session
  }
  if (dir === 'tab') {
    const l = findLeaf(id);
    if (l) {
      l.tabs.push({ id: nid(), v });
      l.cur = l.tabs.length - 1;
      focus = l.id; full = null;
      if (maxed && maxed !== l.id) maxed = null;
      renderAll();
      focusBody(l.id);
      return;
    }
    dir = 'row';
  }
  // a phone shows one pane at a time: an empty pane is filled instead of split
  const o = findLeaf(id);
  if (isPhone() && o && o.v.k === 'empty' && o.tabs.length < 2 && v.k !== 'empty') {
    o.tabs[o.cur].v = v;
    focus = o.id; full = null;
    renderAll();
    focusBody(o.id);
    return;
  }
  const nl = leaf(v);
  layout = mapTree(layout, n => (n.t === 'leaf' && n.id === id ? mkSplit(dir as 'row' | 'col', n, nl) : undefined));
  focus = nl.id; maxed = null; full = null;
  renderAll();
  focusBody(nl.id);
}
/** A terminal belongs to the pane tab it was opened in: closing that ends it. */
function endTerms(views: View[]) {
  for (const v of views) if (v.k === 'term') void api.killTerm(v.id).catch(() => {});
}
/** Show tab i of a pane, without rebuilding it (pages and terminals in other tabs stay as they are). */
function showTab(lid: string, i: number) {
  const l = findLeaf(lid);
  if (!l || i < 0 || i >= l.tabs.length) return;
  l.cur = i; focus = l.id;
  const sec = $$('.pane', wsBox(current)).find(x => x.dataset.leaf === l.id);
  if (!sec) { renderAll(); return; }
  const nb = bodyFor(l);
  if (nb.el.parentElement !== sec) sec.append(nb.el);
  for (const b of $$(':scope > .pbody', sec)) b.hidden = b !== nb.el;
  const head = $('.phead', sec)!;
  const html = headHTML(l);
  head.innerHTML = html; head.dataset.h = html;
  $$('.pane').forEach(p => p.classList.toggle('focus', p.dataset.leaf === focus));
  renderSide(); renderTop(); save();
  focusBody(l.id);
}
/** Close tab i of a pane; closing its last tab closes the pane. */
function closeTab(lid: string, i: number) {
  const l = findLeaf(lid);
  if (!l) return;
  if (l.tabs.length < 2) return closeLeaf(lid);
  const [gone] = l.tabs.splice(i, 1);
  endTerms([gone.v]);
  if (l.cur >= l.tabs.length || l.cur > i) l.cur = Math.max(0, l.cur - 1);
  renderAll();
  focusBody(l.id);
}
function closeLeaf(id: string) {
  const gone = findLeaf(id);
  if (gone) endTerms(gone.tabs.map(t => t.v));
  if (layout.t === 'leaf') { layout = leaf({ k: 'empty' }); focus = layout.id; renderAll(); return; }
  layout = mapTree(layout, n => {
    if (n.t !== 'split') return undefined;
    if (n.a.t === 'leaf' && n.a.id === id) return n.b;
    if (n.b.t === 'leaf' && n.b.id === id) return n.a;
    return undefined;
  });
  if (!findLeaf(focus)) focus = leaves()[0].id;
  if (maxed === id) maxed = null;
  renderAll();
}
const sameView = (a: View, b: View) => JSON.stringify(a) === JSON.stringify(b);
function showIn(v: View, where: 'focus' | 'right' = 'focus') {
  full = null;
  if (v.k === 'session') {
    const s = findSession(v.host, v.id);
    if (s) wantTake.add(wsKeyOf(s));
    if (where === 'focus' && s) { switchTo(wsKeyOf(s)); driveTakeovers(); return; }
    if (s) v = { k: 'session', host: s.host, id: s.sessionId };
  }
  for (const l of leaves()) {
    const i = l.tabs.findIndex(t => sameView(t.v, v));
    if (i >= 0) { l.cur = i; focus = l.id; renderAll(); focusBody(l.id); return; }
  }
  const f = findLeaf(focus) || leaves()[0];
  // a terminal stays in its pane until that is closed: open beside it instead of replacing it
  if (where === 'right' || f.v.k === 'term') return splitLeaf(f.id, 'row', v);
  f.v = v; focus = f.id; renderAll(); focusBody(f.id);
}

// ================= lookups =================
const hostOf = (id: string) => S?.hosts.find(h => h.id === id);
const allSessions = () => (S?.hosts ?? []).flatMap(h => h.sessions);
const findSession = (host: string, id: string) => hostOf(host)?.sessions.find(s => s.id === id || s.sessionId === id) || null;
const termOf = (id: string) => S?.terms.find(t => t.id === id) || null;
function focusedSession(): Session | null {
  const f = findLeaf(focus);
  if (f?.v.k === 'session') return findSession(f.v.host, f.v.id);
  if (f?.v.k === 'hive' && f.v.host && f.v.id) return findSession(f.v.host, f.v.id);
  if (f?.v.k === 'empty' && f.v.from) return findSession(f.v.from.host, f.v.from.id);
  return wsSession();
}
/** The session whose workspace is shown (null on the home workspace). Terminals and file browsers
 *  opened in it start in its folder. */
function wsSession(): Session | null {
  if (!current.includes('|')) return null;
  const [h, sid] = current.split('|');
  return findSession(h, sid);
}
/** The host of the session workspace shown, even when its session is no longer listed. */
function wsHost(): string | undefined {
  const h = current.includes('|') ? current.split('|')[0] : '';
  return h && hostOf(h) ? h : undefined;
}
// what the dot means, with the work that keeps an otherwise idle session working
const stateText = (s: Session) => LABEL[s.ui] + (s.background === 'shell' ? ': a command is still running' : s.background === 'subagent' ? ': a subagent is still running' : '');
const LABEL: Record<string, string> = { working: 'Working', waiting: 'Needs you', idle: 'Idle', stale: 'Stale', failed: 'Failed', loggedout: 'Logged out', offline: 'Host offline' };
const base = (p: string) => p.replace(/[\\/]+$/, '').split(/[\\/]/).pop() || p;
// a branch name in a session row: at most 15 characters, the full name on hover
const clipBranch = (b: string) => b.length > 15 ? b.slice(0, 14) + '…' : b;
/** A session's name in a pane's title bar or tab: long names are cut to 15 characters, so tabs
 *  stay small enough to switch between (the whole name is in the tooltip). */
const clipName = (n: string) => n.length > 15 ? n.slice(0, 14).trimEnd() + '…' : n;
const sessName = (n: string) => `<b${n.length > 15 ? ` title="${esc(n)}"` : ''}>${esc(clipName(n))}</b>`;
function ago(ms: number) {
  const s = Math.max(0, (Date.now() - ms) / 1000);
  if (s < 60) return 'now';
  if (s < 3600) return Math.floor(s / 60) + 'm';
  if (s < 86400) return Math.floor(s / 3600) + 'h';
  return Math.floor(s / 86400) + 'd';
}

// ================= toasts =================
function toast(msg: string, kind: 'ok' | 'err' = 'ok', action?: { label: string; run: () => void }) {
  const el = document.createElement('div');
  el.className = 'toast ' + kind;
  el.innerHTML = `${ic(kind === 'ok' ? 'check' : 'x')}<span class="sp">${msg}</span>${action ? `<button class="btn sm ghost" data-tact>${esc(action.label)}</button>` : ''}`;
  if (action) (el.querySelector('[data-tact]') as HTMLElement).onclick = () => { action.run(); el.remove(); };
  $('#toasts')!.append(el);
  setTimeout(() => el.remove(), kind === 'err' ? 8000 : 4200);
}
const errMsg = (e: unknown) => esc((e as Error)?.message ?? e);

// ================= sidebar =================
const HARNESS: Record<string, string> = { claude: 'Claude Code', codex: 'Codex', opencode: 'OpenCode', omp: 'omp', agy: 'Antigravity' };
const agentName = (s?: Session | null) => HARNESS[s?.harness ?? 'claude'];
function rcState(s: Session) { return !s.rc ? (s.running ? 'off' : 'off') : 'live'; }
// promptpad (in a frame of this page) shows these marks in its Copy to session list
(window as unknown as { swarmroomLogo: (id: string) => string }).swarmroomLogo = (id) => logo(id);
/** Which tool a session is, as its mark; hover for the name. */
const toolMark = (s: Session) => `<span class="toolmark" title="${esc(agentName(s))}">${logo(s.harness ?? 'claude')}</span>`;
function rcPill(s: Session) {
  // Remote Control is a Claude Code feature today, but any tool can have it: show it wherever a
  // session has it on, and the "off" hint only for tools that can have it.
  if (s.harness && !s.rc) return '';
  const st = rcState(s);
  const tip = s.harness === 'agy' ? 'Remote Control on: reachable from Antigravity on the web and in its app.' : st === 'live'
    ? 'Remote Control connected: reachable from claude.ai and the Claude app.'
    : 'Remote Control off. New sessions start with it on (Settings); in a running session type /remote-control.';
  const on = st === 'off' && !s.harness && s.ui !== 'offline' && s.ui !== 'loggedout';
  return `<span class="rcpill ${st}${on ? ' can' : ''}" ${on ? `data-act="rcon" data-host="${esc(s.host)}" data-id="${esc(s.id)}"` : ''} title="${on ? 'Remote Control is off. Click to turn it on.' : tip}">${ic('rc')}${st === 'off' ? 'off' : 'RC'}</span>`;
}
function sessionItem(s: Session) {
  const cur = current === wsKeyOf(s);
  const dim = s.ui === 'stale' || s.ui === 'offline' || s.ui === 'failed';
  // "working" is the pulsing green dot; the other states get a word
  const act = actingOn(s);
  const badge = act ? `<span class="badge working hideonhover"><span class="spinner"></span> ${act.verb === 'respawn' ? 'Respawning' : act.verb === 'rm' ? 'Removing' : 'Stopping'}</span>`
    : s.ui === 'idle' || s.ui === 'working' ? '' : `<span class="badge ${s.ui} hideonhover">${LABEL[s.ui]}</span>`;
  return `<div class="item ${cur ? 'cur' : ''} ${dim ? 'dim' : ''}" data-act="open" data-host="${esc(s.host)}" data-id="${esc(s.id)}" title="${esc(s.name)} · ${esc(s.cwd)}">
    <span class="dotcol"><span class="sdot st ${s.ui}" title="${esc(stateText(s))}"></span>${pinOf(s) ? PIN_SVG : ''}</span>
    <div class="body">
      <div class="name">${toolMark(s)}<span>${esc(s.name)}</span></div>
      <div class="line2"><div class="meta">${ic('folder')}${esc(base(s.cwd))}${s.branch ? `<span>·</span><span class="branch" title="branch ${esc(s.branch)}">${esc(clipBranch(s.branch))}</span>` : ''}<span>·</span><span title="last activity">${ago(s.activity || s.startedAt)}</span></div>${rcPill(s)}</div>
    </div>
    <div class="right">${badge}
      <span class="hov"><button class="iconbtn" style="width:22px;height:22px" data-act="side" data-host="${esc(s.host)}" data-id="${esc(s.id)}" title="Open to the side">${ic('right', 'sm')}</button>
      <button class="iconbtn" style="width:22px;height:22px" data-act="smenu" data-host="${esc(s.host)}" data-id="${esc(s.id)}" title="More">${ic('more', 'sm')}</button></span>
    </div>
  </div>`;
}
const SUPPORTED = 'Claude Code, Codex, OpenCode, omp';
/** No supported coding tool at all on the host (Claude Code missing alone is fine). */
const noTools = (h: HostState) => !!h.noClaude && !!h.toolsKnown && !(h.tools ?? []).length;
function hostHead(h: HostState) {
  const ok = h.reachable, lat = !h.polled ? '…' : !ok ? 'offline' : h.local ? '' : h.latencyMs + ' ms';
  const warn = noTools(h) ? 'no coding tools' : ok && !h.noClaude && !h.loggedIn ? 'logged out' : '';
  const warnTip = noTools(h) ? `None of the supported coding tools (${SUPPORTED}) is installed on ${h.name}.` : 'Claude Code is not signed in on this host.';
  const login = h.needsLogin ? `<button class="badge loggedout" data-act="hostlogin" data-id="${esc(h.id)}" title="${esc(h.errorDetail || h.error || '')}">${ic('login', 'xs')} log in</button>` : '';
  return `<div class="hosthead" data-act="togglehost" data-id="${esc(h.id)}" title="${esc(h.errorDetail || h.error || h.ssh || 'this computer')}">${ic('chev', 'xs chev')}${ic(h.local ? 'laptop' : 'server', 'sm')}
    <span class="nm">${esc(h.name)}</span><span class="hdot ${ok || !h.polled ? '' : 'down'}"></span>
    ${warn ? `<span class="badge loggedout" style="margin-left:4px" title="${esc(warnTip)}">${warn}</span>` : ''}
    ${login}
    ${h.agentError ? `<span class="badge loggedout" style="margin-left:4px" title="${esc(h.agentError)}">agent not answering</span>` : ''}
    <span class="lat ${ok || !h.polled ? '' : 'bad'}">${lat}</span>
    <button class="iconbtn add" data-act="files" data-host="${esc(h.id)}" title="Browse files on ${esc(h.name)}">${ic('folder', 'xs')}</button>
    <button class="iconbtn add" data-act="newsession" data-host="${esc(h.id)}" title="New session on ${esc(h.name)}">${ic('plus', 'xs')}</button>
    <button class="iconbtn add" data-act="hmenu" data-id="${esc(h.id)}" title="Host actions">${ic('more', 'xs')}</button></div>`;
}
// ---- pinned sessions: kept at the top of their host, running or not ----
// A pin is a conversation (a Claude session id, or a harness's own conversation id) on a host.
// It remembers the name, folder and tool, so a stopped one still shows and can be resumed.
interface Pin { host: string; id: string; tool: HistoryEntry['tool']; name: string; cwd: string; at: number }
let pins: Pin[] = [];
const convOf = (s: Session) => s.harness ? s.conversation ?? '' : s.sessionId;
const pinOf = (s: Session) => { const c = convOf(s); return c ? pins.find(p => p.host === s.host && p.id === c) : undefined; };
const PIN_SVG = `<svg class="pinmark" viewBox="0 0 16 16" aria-hidden="true"><path d="M8 9.2v5.3" stroke="#9aa3ad" stroke-width="1.6" stroke-linecap="round"/><path d="M5 2.2h6l-.9 3.3 2.2 2.4c.3.4 0 1-.5 1H4.2c-.5 0-.8-.6-.5-1l2.2-2.4z" fill="#ef4f6b"/><ellipse cx="7" cy="3.6" rx="1.1" ry=".7" fill="#ffb3c0"/></svg>`;
function togglePin(host: string, e: { id: string; tool: Pin['tool']; name: string; cwd: string }) {
  const i = pins.findIndex(p => p.host === host && p.id === e.id);
  if (i >= 0) pins.splice(i, 1);
  else pins.push({ host, id: e.id, tool: e.tool, name: e.name, cwd: e.cwd, at: Date.now() });
  save();
  renderSide();
}
/** A host's rows: pinned conversations first, in pin order (a stopped one as its own row), then the rest. */
function hostItems(h: HostState) {
  const rest = [...h.sessions], out: string[] = [];
  let changed = false;
  for (const p of pins.filter(p => p.host === h.id)) {
    const i = rest.findIndex(s => convOf(s) === p.id);
    if (i >= 0) {
      const s = rest.splice(i, 1)[0];
      if (s.name !== p.name || s.cwd !== p.cwd) { p.name = s.name; p.cwd = s.cwd; changed = true; }
      out.push(sessionItem(s));
    } else if (h.polled && h.reachable) out.push(pinnedItem(p));
  }
  if (changed) save();
  return out.join('') + rest.map(sessionItem).join('');
}
/** A pinned conversation that is not running: click to resume it. */
function pinnedItem(p: Pin) {
  return `<div class="item dim pinned" data-act="pinresume" data-host="${esc(p.host)}" data-id="${esc(p.id)}" title="${esc(p.name)} · ${esc(p.cwd)} · not running: click to resume">
    <span class="dotcol"><span class="sdot st stale" title="Not running"></span>${PIN_SVG}</span>
    <div class="body">
      <div class="name"><span class="toolmark" title="${esc(HARNESS[p.tool])}">${logo(p.tool)}</span><span>${esc(p.name)}</span></div>
      <div class="line2"><div class="meta">${ic('folder')}${esc(base(p.cwd))}<span>·</span><span>not running</span></div></div>
    </div>
    <div class="right"><span class="hov"><button class="iconbtn" style="width:22px;height:22px" data-act="pinmenu" data-host="${esc(p.host)}" data-id="${esc(p.id)}" title="More">${ic('more', 'sm')}</button></span></div>
  </div>`;
}
function pinMenu(btn: Element, host: string, id: string) {
  const p = pins.find(x => x.host === host && x.id === id);
  if (!p) return;
  openPop(btn, `<button class="mi" data-pact="resume">${ic('refresh')}Resume in swarmroom<small>${esc(resumeCmd(p))}</small></button>
    <button class="mi" data-pact="unpin">${PIN_SVG}Unpin</button>`, 'left', b => {
    closePop();
    if (b.dataset.pact === 'resume') void resumeOlder(host, { ...p, at: p.at });
    if (b.dataset.pact === 'unpin') togglePin(host, p);
  });
}
function hostBlock(h: HostState) {
  return `<div class="host ${closedHosts.has(h.id) ? 'closed' : ''}">${hostHead(h)}
    <div class="items">${hostItems(h) || `<div class="none"${h.errorDetail ? ` title="${esc(h.errorDetail)}"` : ''}>${h.polled ? (h.reachable ? 'No sessions' : esc(h.error || 'unreachable') + (h.errorDetail && h.errorDetail !== h.error ? ' <span class="more">(hover for details)</span>' : '')) : 'Checking…'}</div>`}
    ${h.reachable && !h.noClaude || (h.tools ?? []).length ? olderBlock(h) : ''}</div></div>`;
}

// ---- older sessions: conversations the coding tools keep on a host that no longer run ----
// Collapsed under each host. Opening it asks the host's agent for the 100 newest; picking one
// resumes it in swarmroom (claude --resume, codex resume, opencode -s, omp -r) in a terminal
// that is that session's view, as a takeover is.
interface OlderState { open: boolean; loading: boolean; at: number; entries: HistoryEntry[]; err: string; q: string }
const older = new Map<string, OlderState>();
const olderOf = (host: string) => {
  let o = older.get(host);
  if (!o) older.set(host, o = { open: false, loading: false, at: 0, entries: [], err: '', q: '' });
  return o;
};
async function loadOlder(host: string) {
  const o = olderOf(host);
  o.loading = true; o.err = '';
  renderSide();
  try {
    o.entries = (await api.history(host)).entries;
    o.at = Date.now();
  } catch (e) {
    o.err = (e as Error).message;
  }
  o.loading = false;
  renderSide();
}
function olderBlock(h: HostState) {
  const o = olderOf(h.id);
  // a session that runs again (resumed here or elsewhere) leaves the list
  const listed = new Set(h.sessions.flatMap(s => [s.sessionId, s.conversation ?? '']));
  const all = o.entries.filter(e => !listed.has(e.id) && !pins.some(p => p.host === h.id && p.id === e.id));
  const q = o.q.trim().toLowerCase();
  const shown = q ? all.filter(e => (e.name + ' ' + e.cwd + ' ' + HARNESS[e.tool]).toLowerCase().includes(q)) : all;
  const head = `<div class="older-h" data-act="older" data-host="${esc(h.id)}" title="Conversations on ${esc(h.name)} that no longer run: pick one to resume it here">
    ${ic('chev', 'xs chev')}<span>Older sessions</span>${o.open && o.at ? `<small>${all.length}</small>` : ''}
    ${o.open ? `<button class="iconbtn" data-act="olderrefresh" data-host="${esc(h.id)}" title="Look again">${o.loading ? '<span class="spinner"></span>' : ic('refresh', 'xs')}</button>` : ''}</div>`;
  if (!o.open) return `<div class="older">${head}</div>`;
  const body = o.err ? `<div class="none" title="${esc(o.err)}">Could not list them: ${esc(o.err)}</div>`
    : !o.at ? `<div class="none"><span class="spinner"></span> Looking…</div>`
    : `${all.length > 8 ? `<div class="older-q"><input class="olderq" data-host="${esc(h.id)}" placeholder="Filter by name, folder or tool" value="${esc(o.q)}" autocomplete="off" spellcheck="false"></div>` : ''}
      ${shown.map(e => `<div class="item older-i ${e.folderGone ? 'dim' : ''}" data-act="olderpick" data-host="${esc(h.id)}" data-id="${esc(e.id)}" title="${esc(e.name)} · ${esc(e.cwd)}${e.folderGone ? ' (folder no longer exists)' : ''}">
        <span class="toolmark">${logo(e.tool)}</span>
        <div class="body"><div class="name"><span>${esc(e.name)}</span></div>
        <div class="line2"><div class="meta">${ic('folder')}${esc(base(e.cwd))}${e.folderGone ? ' <span class="gone">gone</span>' : ''}<span>·</span><span>${ago(e.at)}</span></div></div></div></div>`).join('')
      || `<div class="none">${q ? 'Nothing matches' : 'No older sessions'}</div>`}`;
  return `<div class="older open">${head}${body}</div>`;
}
function olderMenu(btn: Element, host: string, id: string) {
  const e = olderOf(host).entries.find(x => x.id === id);
  if (!e) return;
  const h = hostOf(host);
  openPop(btn, `
    <div class="older-info"><b>${esc(e.name)}</b><small>${esc(HARNESS[e.tool])} on ${esc(h?.name ?? host)} · last active ${ago(e.at)}</small><small class="path">${esc(e.cwd)}</small></div>
    <div class="msep"></div>
    ${e.folderGone ? `<div class="older-info"><small>Its folder no longer exists on ${esc(h?.name ?? host)}, so it cannot be resumed there.</small></div>`
      : `<button class="mi" data-pact="resume">${ic('refresh')}Resume in swarmroom<small>${esc(resumeCmd(e))}</small></button>`}
    <button class="mi" data-pact="pin">${PIN_SVG}Pin to the top of ${esc(h?.name ?? host)}</button>`, 'left', async b => {
    closePop();
    if (b.dataset.pact === 'resume') await resumeOlder(host, e);
    if (b.dataset.pact === 'pin') togglePin(host, e);
  });
}
const resumeCmd = (e: HistoryEntry) => ({ claude: 'claude --resume', codex: 'codex resume', opencode: 'opencode -s', omp: 'omp -r', agy: 'agy --resume' } as Record<string, string>)[e.tool] ?? '';
async function resumeOlder(host: string, e: HistoryEntry) {
  toast(`Resuming ${esc(e.name)}…`);
  try {
    const r = await api.resumeHistory({ host, tool: e.tool, id: e.id, cwd: e.cwd, name: e.name });
    heldHint.set(host + '|' + r.id, { term: r.term, at: Date.now() });
    pending.set(host + '|' + r.id, Date.now());
    const o = olderOf(host);
    o.entries = o.entries.filter(x => x.id !== e.id);
    if (isPhone()) document.body.classList.remove('drawer', 'athome');
    switchTo(host + '|' + r.id);
    toast(`${esc(e.name)} is running in swarmroom again`);
    poll();
  } catch (err) {
    toast(`Could not resume ${esc(e.name)}: ${esc((err as Error).message)}`, 'err');
  }
}
/** This computer under "Local", then the SSH hosts under "Hosts" (where you add one). */
function hostGroups() {
  const hs = S?.hosts ?? [];
  const local = hs.filter(h => h.local), remote = hs.filter(h => !h.local);
  return `<div class="grp"><span>Local</span><i></i></div>
    ${local.map(hostBlock).join('')}
    <div class="grp"><span>Hosts</span><i></i><button class="iconbtn" data-act="addhost" title="Add SSH host">${ic('plus', 'xs')}</button></div>
    ${remote.map(hostBlock).join('') || `<div class="none" style="padding-left:14px">No SSH hosts · <a href="#" data-act="addhost">Add host</a></div>`}`;
}
/** Time until a usage window resets: 3h12m, 2d4h. */
function until(at: number) {
  const s = Math.max(0, at - Date.now() / 1000);
  const d = Math.floor(s / 86400), h = Math.floor((s % 86400) / 3600), m = Math.floor((s % 3600) / 60);
  return d ? `${d}d${h}h` : h ? `${h}h${m}m` : `${m}m`;
}
const tokens = (n: number) => n >= 1e6 ? (n / 1e6).toFixed(1) + 'M tok' : n >= 1e3 ? Math.round(n / 1e3) + 'K tok' : n + ' tok';
const usageClass = (p: number) => p >= 80 ? 'bad' : p >= 50 ? 'warn' : 'ok';
/** Bottom of the sidebar: the coding tools installed on the host you are looking at, and plan usage where there is some. */
function toolsPanel() {
  const hid = focusedSession()?.host ?? current.split('|')[0];
  const h = hostOf(hid && hostOf(hid) ? hid : 'local');
  const tools = h?.tools ?? [];
  if (!h || !tools.length) {
    return `<div class="acct"><div class="avatar">${ic('session', 'sm')}</div><div><b>Claude Code ${esc(hostOf('local')?.version || '')}</b><small>${hostOf('local')?.loggedIn ? 'signed in on this computer' : 'not signed in here'}</small></div></div>`;
  }
  const fs = focusedSession();
  const rows = tools.map(t => {
    // context use: of the session in view if it is this tool's, else of its most recent one
    const mine = fs && (fs.harness ?? 'claude') === t.id ? [fs.sessionId, fs.conversation].filter(Boolean) : [];
    const c = (t.ctx ?? []).find(x => mine.includes(x.id)) ?? (t.ctx ?? [])[0];
    const ctx = c ? `<span class="ctx ${usageClass(c.pct)}" title="Context window ${Math.round(c.pct)}% full${(t.ctx ?? []).includes(c) && mine.includes(c.id) ? ' in the session you are in' : ' in its most recent session'}">CTX ${Math.round(c.pct)}%</span>` : '';
    const bars = (t.windows ?? []).map((w, i, ws) => {
      const p = Math.min(100, Math.round(w.pct));
      const tip = `${w.group ? w.group + ' ' : ''}${w.label} window: ${p}% used${w.resetsAt ? `, resets in ${until(w.resetsAt)}` : ''}${t.estimated ? ' (last known)' : ''}`;
      // limits per model group (agy): each group's windows under its name
      const head = w.group && w.group !== ws[i - 1]?.group ? `<div class="ugroup">${esc(w.group)}</div>` : '';
      return `${head}<div class="ubar" title="${esc(tip)}"><span class="ul">${esc(w.label)}</span><span class="bar"><i class="${usageClass(w.pct)}" style="width:${Math.max(p, 2)}%"></i></span><span class="up">${p}%</span><span class="ur">${w.resetsAt ? until(w.resetsAt) : ''}</span></div>`;
    }).join('');
    const spend = (t.spend ?? []).map(x => `<span title="${esc(x.label)}: ${x.tokens.toLocaleString()} tokens${x.cost ? ', $' + x.cost.toFixed(2) : ''}"><i>${esc(x.label)}</i> ${tokens(x.tokens)}${x.cost ? ' · $' + (x.cost < 10 ? x.cost.toFixed(2) : Math.round(x.cost)) : ''}</span>`).join('');
    return `<div class="tool ${t.signedIn ? '' : 'dim'}"><div class="th"><span class="toolmark lg" title="${esc(t.name)}${t.version ? ' ' + esc(t.version) : ''}${t.plan ? ' · ' + esc(t.plan) : ''}">${logo(t.id)}</span><b>${esc(t.name)}</b>${ctx}${t.signedIn ? '' : '<small>not signed in</small>'}</div>${bars}${spend ? `<div class="uspend">${spend}</div>` : ''}</div>`;
  }).join('');
  return `<div class="tools">${h.local ? '' : `<div class="toolshost">${ic('server', 'xs')} ${esc(h.name)}</div>`}${rows}</div>`;
}
// The sidebar can be collapsed to a rail of icons (desktop layout only; a phone has its drawer):
// the apps, every session as its tool's logo with its status dot, settings. Each does what its
// full entry does, and the rail stays a rail; hovering shows what it is.
let sideCollapsed = ls.get('swarmroom.sidecollapsed') === '1';
const railed = () => sideCollapsed && !isPhone();
function railHTML() {
  const tip = (t: string) => `data-tip="${esc(t)}"`;
  const sessions = (S?.hosts ?? []).map(h => h.sessions.length ? `<div class="rsep" ${tip(h.name)}></div>` + h.sessions.map(s =>
    `<button class="ritem ${current === wsKeyOf(s) ? 'cur' : ''} ${s.ui === 'stale' || s.ui === 'offline' || s.ui === 'failed' ? 'dim' : ''}" data-act="open" data-host="${esc(s.host)}" data-id="${esc(s.id)}"
      ${tip(`${s.name}\n${agentName(s)} on ${hostOf(s.host)?.name ?? s.host} · ${base(s.cwd)}\n${stateText(s)}`)}>${logo(s.harness ?? 'claude')}<span class="sdot ${s.ui}"></span></button>`).join('') : '').join('');
  return `<div class="rail">
    <button class="ritem pad ${full === 'pad' ? 'on' : ''}" data-act="full" data-app="pad" ${tip('Promptpad (Alt P)')}>${ic('pad', 'lg')}</button>
    <button class="ritem hive ${full === 'hive' ? 'on' : ''}" data-act="full" data-app="hive" ${tip('Hivewire (Alt H)')}>${ic('hive', 'lg')}</button>
    <button class="ritem files ${full === 'files' ? 'on' : ''}" data-act="full" data-app="files" data-host="local" ${tip('Files on this computer (Alt F)')}>${ic('folder')}</button>
    <div class="rsep"></div>
    <button class="ritem" data-act="newsession" ${tip('New session')}>${ic('plus')}</button>
    <div class="rlist">${sessions}</div>
    <div class="rsep"></div>
    <button class="ritem" data-act="sidecollapse" ${tip('Show the sidebar')}>${ic('side')}</button>
    <button class="ritem" data-act="settings" ${tip('Settings')}>${ic('sliders')}</button>
  </div>`;
}
function renderSide() {
  const side = $('#side')!;
  const fq = document.activeElement instanceof HTMLInputElement && document.activeElement.classList.contains('olderq') ? { host: document.activeElement.dataset.host, at: document.activeElement.selectionStart } : null;
  try { renderSideInner(side); } finally {
    if (fq) {
      const i = $<HTMLInputElement>(`#side .olderq[data-host="${CSS.escape(fq.host ?? '')}"]`);
      if (i) { i.focus(); i.setSelectionRange(fq.at ?? i.value.length, fq.at ?? i.value.length); }
    }
  }
}
function renderSideInner(side: HTMLElement) {
  document.body.classList.toggle('sidecol', railed());
  if (railed()) {
    const st = $('.rlist', side)?.scrollTop ?? 0;
    side.innerHTML = railHTML();
    const rl = $('.rlist', side);
    if (rl) rl.scrollTop = st;
    return;
  }
  const scroll = $('.scroll', side)?.scrollTop ?? 0;
  const ss = allSessions();
  const c = (u: string) => ss.filter(s => s.ui === u).length;
  const problems = c('loggedout') + c('offline');
  const hw = S?.hivewire;
  side.innerHTML = `
    <div class="apps">
      <button class="appbtn pad ${full === 'pad' ? 'on' : ''}" data-act="full" data-app="pad" data-tip="${esc(`Promptpad (Alt P)\n${S?.pad.error || 'Your unsent prompts'}`)}" aria-label="Promptpad"><span class="glyph">${ic('pad', 'lg')}</span></button>
      <button class="appbtn hive ${full === 'hive' ? 'on' : ''}" data-act="full" data-app="hive" data-tip="${esc(`Hivewire (Alt H)\n${hw?.running ? 'Live subagents' : 'Off' + (hw?.error ? ': ' + hw.error : '')}`)}" aria-label="Hivewire"><span class="glyph">${ic('hive', 'lg')}</span><span class="livedot${hw?.running ? '' : ' off'}"></span></button>
      <button class="appbtn files ${full === 'files' ? 'on' : ''}" data-act="full" data-app="files" data-host="local" data-tip="Files (Alt F)\nBrowse and transfer files on this computer" aria-label="Files"><span class="glyph">${ic('folder', 'lg')}</span></button>
      <button class="appbtn swarmbtn ${swarm ? 'on' : ''}" data-act="swarm" data-tip="Swarm (Alt S)\nThe 4 most recently active running sessions, each with its tabs" aria-label="Swarm"><span class="glyph">${SWARM_ICON}</span></button>
    </div>
    <div class="scroll">
      <div class="sec">Sessions<span class="sp"></span><button class="iconbtn" data-act="newsession" title="New session">${ic('plus', 'sm')}</button></div>
      <div class="legend" title="Remote Control per session"><span><span class="rcpill live">${ic('rc')}RC</span> remote live</span><span><span class="rcpill off">${ic('rc')}off</span> local only</span></div>
      <div class="summary">
        ${c('working') ? `<i><span class="sdot working mini"></span>${c('working')} working</i>` : ''}
        ${c('waiting') ? `<i><span class="sdot waiting mini"></span>${c('waiting')} needs you</i>` : ''}
        ${problems ? `<i><span class="sdot loggedout mini"></span>${problems} problem${problems > 1 ? 's' : ''}</i>` : ''}
      </div>
      ${hostGroups()}
    </div>
    <div class="sidefoot">
      ${toolsPanel()}
      <button class="iconbtn" data-act="settings" title="Settings">${ic('sliders')}</button>
      <button class="iconbtn hide-narrow" data-act="sidecollapse" title="Collapse the sidebar to icons">${ic('side')}</button>
    </div>`;
  const sc = $('.scroll', side);
  if (sc) sc.scrollTop = scroll;
}

// Hover labels for the rail: right of the icon, at once (a title shows late and small).
let tipEl: HTMLDivElement | null = null;
const SWARM_ICON = `<span class="swarmicon">${[1, 2, 3, 4].map(i => `<img class="s${i}" src="swarmroom.png" alt="" draggable="false">`).join('')}</span>`;
function hideTip() { tipEl?.remove(); tipEl = null; }
document.addEventListener('mouseover', e => {
  const t = (e.target as HTMLElement).closest<HTMLElement>('#side [data-tip]');
  // the rail's icons, and the app buttons at the top of the full sidebar
  if (!t || (!railed() && !t.closest('.apps'))) { hideTip(); return; }
  if (tipEl?.dataset.for === t.dataset.tip) return;
  hideTip();
  if (!t.dataset.tip) return;
  tipEl = document.createElement('div');
  tipEl.className = 'railtip';
  tipEl.dataset.for = t.dataset.tip;
  const [first, ...rest] = t.dataset.tip.split('\n');
  tipEl.innerHTML = `<b>${esc(first)}</b>${rest.map(x => `<small>${esc(x)}</small>`).join('')}`;
  document.body.append(tipEl);
  const r = t.getBoundingClientRect();
  if (t.closest('.apps')) { // under the button
    tipEl.style.left = Math.max(4, Math.min(innerWidth - tipEl.offsetWidth - 4, r.left + r.width / 2 - tipEl.offsetWidth / 2)) + 'px';
    tipEl.style.top = r.bottom + 6 + 'px';
    return;
  }
  tipEl.style.left = r.right + 8 + 'px';
  tipEl.style.top = Math.max(4, Math.min(innerHeight - tipEl.offsetHeight - 4, r.top + r.height / 2 - tipEl.offsetHeight / 2)) + 'px';
});
document.addEventListener('mousedown', hideTip, true);

// ================= pane bodies (persistent) =================
interface Body { key: string; el: HTMLElement; tv?: TermView; bw?: BrowserView; dispose(): void; gone?(): void; ended?: { at: number; why: 'exited' | 'lost'; term: string } }
const bodies = new Map<string, Body>();
const frames: Record<string, HTMLIFrameElement> = {};

function sessionMode(v: Extract<View, { k: 'session' }>): string {
  const h = hostOf(v.host);
  const s = findSession(v.host, v.id);
  if ((!s || !s.held) && heldTerm(v.host, v.id, s)) return 'held';
  if (!s) return pending.has(v.host + '|' + v.id) && Date.now() - pending.get(v.host + '|' + v.id)! < 60000 ? 'starting' : (h?.polled ? 'gone' : 'loading');
  if (h && !h.reachable) return 'offline';
  if (s.ui === 'loggedout') return 'loggedout';
  if (s.held) return 'held';
  if (!s.running) return 'stale';
  // just after swarmroom starts, a session it holds looks like one running elsewhere until the agent answers
  if (s.kind !== 'background' && h?.agentPending) return 'loading';
  if (s.kind !== 'background') return 'external';
  return 'attach';
}
/** An agent terminal (a.<host>.<id>) whose host's agent swarmroom is still connecting to. */
const termPending = (id: string) => id.startsWith('a.') && !!hostOf(id.slice(2, id.lastIndexOf('.')))?.agentPending;
function bodyKey(v: View): string {
  switch (v.k) {
    case 'session': {
      const s = findSession(v.host, v.id);
      const t = s ? takeovers.get(takeKey(s.host, s.sessionId)) : undefined;
      return `s|${v.host}|${v.id}|${sessionMode(v)}|${heldTerm(v.host, v.id, s) ?? ''}|${t ? t.state + (t.msg ?? '') : ''}|${actingOn(s)?.verb ?? ''}`;
    }
    case 'term': return `t|${v.id}|${termOf(v.id) ? 'ok' : S && !termPending(v.id) ? 'gone' : 'loading'}`;
    case 'pad': return 'pad';
    case 'files': return `f|${v.host}`;
    case 'browser': return `w|${v.id}|${v.host ?? 'local'}`;
    case 'hive': return `h|${v.host ?? ''}|${v.id ?? ''}`;
    case 'empty': return `e|${v.from?.host ?? ''}|${v.from?.id ?? ''}|${allSessions().map(s => s.id + s.ui).join(',')}`;
  }
}
function card(title: string, text: string, buttons: string, dot = '') {
  return `<div class="blocker"><div class="card"><h3>${dot ? `<span class="sdot ${dot}"></span>` : ''}${title}</h3><p>${text}</p><div class="row">${buttons}</div></div></div>`;
}
// One scroll bar look everywhere (see "scroll bars" in app.css): Promptpad and Hivewire are pages
// of their own in frames, so they get the same rules, in this theme's colors.
function frameScrollbars(f: HTMLIFrameElement) {
  try {
    const d = f.contentDocument;
    if (!d?.head) return;
    const cs = getComputedStyle(document.documentElement);
    const thumb = cs.getPropertyValue('--border2').trim(), hover = cs.getPropertyValue('--muted').trim();
    let st = d.getElementById('swarmroom-scrollbars');
    if (!st) { st = d.createElement('style'); st.id = 'swarmroom-scrollbars'; d.head.append(st); }
    st.textContent = `::-webkit-scrollbar{width:10px;height:10px;background:transparent}::-webkit-scrollbar-track,::-webkit-scrollbar-corner{background:transparent}
::-webkit-scrollbar-thumb{background:${thumb};border-radius:8px;border:2px solid transparent;background-clip:padding-box;min-height:24px}
::-webkit-scrollbar-thumb:hover,::-webkit-scrollbar-thumb:active{background-color:${hover}}
@supports not selector(::-webkit-scrollbar){*{scrollbar-width:thin;scrollbar-color:${thumb} transparent}}`;
  } catch { /* not same-origin: leave it */ }
}
function iframe(src: string) {
  const f = document.createElement('iframe');
  f.className = 'appframe';
  f.addEventListener('load', () => frameScrollbars(f));
  f.src = src;
  f.setAttribute('allow', 'clipboard-read; clipboard-write');
  return f;
}
// send=1: promptpad offers "Copy to session" (swarmroom types the block into a session)
const padSrc = () => 'promptpad/?host=1&send=1&theme=' + theme;
// Hivewire runs on every host: this computer's in swarmroom, a remote host's in its agent.
const isRemote = (host?: string) => !!host && !!hostOf(host) && !hostOf(host)!.local;
function hiveSrc(host?: string, sessionId?: string) {
  const base = isRemote(host) ? `hivewire-at/${encodeURIComponent(host!)}/` : 'hivewire/';
  return base + (sessionId ? '?session=' + encodeURIComponent(sessionId) : '');
}
// hosts whose hivewire can be shown: this computer, and remote hosts with a connected agent
function hiveHosts(cur?: string) {
  return (S?.hosts ?? []).filter(h => h.local || h.agent || h.id === cur);
}
function hivePicker(cur: string | undefined, leaf?: string) {
  const hs = hiveHosts(cur);
  if (hs.length < 2) return '';
  const sel = cur && isRemote(cur) ? cur : (hs.find(h => h.local)?.id ?? '');
  return `<select class="hivehost" data-hivehost="${leaf ?? 'full'}" title="Show hivewire on this host">${hs.map(h => `<option value="${esc(h.id)}"${h.id === sel ? ' selected' : ''}>${esc(h.name)}</option>`).join('')}</select>`;
}
function syncPadTheme() {
  for (const f of $$<HTMLIFrameElement>('iframe.appframe')) {
    if (f.src.includes('promptpad/')) f.contentWindow?.postMessage({ type: 'promptpad:theme', theme }, '*');
  }
}

// ---- taking over sessions started outside swarmroom ----
// The CLI can only attach background sessions, so an interactive one is ended in its terminal
// and resumed in swarmroom (in its agent, or in the background where there is none; same conversation, name and Remote Control). A session in the
// middle of a turn is taken over when the turn finishes.
const takeovers = new Map<string, { state: 'waiting' | 'running' | 'error'; msg?: string }>();
const rcWanted = new Set<string>(); // sessions to bring up with Remote Control on when taken over
const wantTake = new Set<string>(); // sessions the user opened this visit (restored layouts never take over by themselves)
const takeKey = (host: string, sid: string) => host + '|' + sid;
// A Codex, OpenCode or omp session is named after its process, so resuming it in the agent
// renames it: move its workspace and panes along.
function renameSession(host: string, from: string, to: string) {
  stash();
  const fk = host + '|' + from, tk = host + '|' + to;
  if (workspaces[fk] && !workspaces[tk]) { workspaces[tk] = workspaces[fk]; delete workspaces[fk]; }
  for (const w of Object.values(workspaces)) for (const l of leaves(w.layout)) {
    if ((l.v.k === 'session' || l.v.k === 'hive') && l.v.host === host && l.v.id === from) l.v.id = to;
  }
  if (current === fk) current = tk;
  load(current);
  save();
}
async function takeOver(s: Session, force = false) {
  const k = takeKey(s.host, s.sessionId);
  if (takeovers.get(k)?.state === 'running') return;
  if (s.status === 'busy' && !force) { takeovers.set(k, { state: 'waiting' }); refreshPanes(); return; }
  takeovers.set(k, { state: 'running' });
  refreshPanes();
  try {
    const r = await api.takeOver(s.host, s.sessionId, force, rcWanted.delete(k));
    if (r.id && r.id !== s.sessionId && s.harness) renameSession(s.host, s.sessionId, r.id);
    if (r.term) heldHint.set(takeKey(s.host, r.id && s.harness ? r.id : s.sessionId), { term: r.term, at: Date.now() });
    takeovers.delete(k);
    pending.set(s.host + '|' + s.sessionId, Date.now());
    void r;
    toast(`${esc(s.name)} is now in swarmroom`);
    renderAll();
    poll();
  } catch (e) {
    takeovers.set(k, { state: 'error', msg: (e as Error).message });
    refreshPanes();
  }
}

/** A progress overlay with the elapsed time, so a slow start never looks like a blank pane. */
function loader(el: HTMLElement, label: string) {
  const box = document.createElement('div');
  box.className = 'loadingterm';
  const t0 = Date.now();
  let text = label;
  const paint = () => {
    const sec = Math.floor((Date.now() - t0) / 1000);
    box.innerHTML = `<div class="ldcard"><div class="ldrow"><span class="spinner"></span><span>${esc(text)}</span><span class="ldsec">${sec}s</span></div><div class="ldbar"><i></i></div>${sec >= 25 && retry ? `<button class="btn sm" data-ldretry>Reconnect</button>` : ''}</div>`;
    const r = box.querySelector<HTMLElement>('[data-ldretry]');
    if (r && retry) r.onclick = retry;
  };
  let retry: (() => void) | null = null;
  paint();
  el.append(box);
  const iv = setInterval(() => { if (!box.isConnected && !el.isConnected) return; paint(); }, 1000);
  return {
    set(l: string) { text = l; paint(); },
    onRetry(f: () => void) { retry = f; },
    done() { clearInterval(iv); box.remove(); },
  };
}

function makeBody(l: Leaf, key: string): Body {
  const el = document.createElement('div');
  el.className = 'pbody';
  const tid = l.tid;
  el.dataset.tab = tid;
  const b: Body = { key, el, dispose() { b.tv?.dispose(); b.bw?.dispose(); el.remove(); } };
  const v = l.v;
  if (v.k === 'session') {
    const s = findSession(v.host, v.id);
    const h = hostOf(v.host);
    const mode = sessionMode(v);
    const hn = esc(h?.name ?? v.host);
    const ht = heldTerm(v.host, v.id, s);
    if (mode === 'held' && ht) {
      const ld = loader(el, `Opening ${esc(s?.name ?? 'the session')}…`);
      b.tv = new TermView(ht);
      b.tv.keyboard = !isPhone();
      b.tv.onFirstData = () => ld.done();
      b.tv.onExit = why => {
        ld.done();
        b.ended = { at: Date.now(), why, term: ht };
        el.insertAdjacentHTML('beforeend', why === 'lost'
          ? card('Connection lost', 'swarmroom could not reach this session for a while (the phone slept, or the network dropped). It reconnects when the session answers again.', `<button class="btn primary" data-act="reattach" data-leaf="${l.id}">${ic('refresh', 'sm')} Reconnect</button>`)
          : card('Session ended', `${esc(agentName(s))} exited in this terminal. The conversation is on disk.`, ''));
      };
      el.prepend(b.tv.el);
      if (focus === l.id && !isPhone()) b.tv.focus();
    } else if (mode === 'attach' && s) {
      const ld = loader(el, `Attaching to ${s.name}…`);
      const reattach = () => { bodies.get(tid)?.dispose(); bodies.delete(tid); refreshPanes(); };
      ld.onRetry(reattach);
      api.newTerm({ host: v.host, kind: 'attach', session: s.id, cols: 120, rows: 32 }).then(t => {
        if (bodies.get(tid) !== b) return;
        b.tv = new TermView(t.id);
        b.tv.keyboard = !isPhone();
        ld.set('Loading Claude Code…');
        b.tv.onFirstData = () => ld.done();
        b.tv.onExit = () => {
          ld.done();
          el.insertAdjacentHTML('beforeend', card('Detached', 'The attach ended. The session itself keeps running.', `<button class="btn primary" data-act="reattach" data-leaf="${l.id}">${ic('refresh', 'sm')} Attach again</button>`));
        };
        el.prepend(b.tv.el);
        if (focus === l.id && !isPhone()) b.tv.focus();
      }).catch(e => { ld.done(); el.innerHTML = card('Could not attach', errMsg(e), `<button class="btn primary" data-act="reattach" data-leaf="${l.id}">Try again</button>`, 'loggedout'); });
    } else if (mode === 'starting' || mode === 'loading') {
      loader(el, mode === 'starting' ? 'Starting the session…' : 'Looking for the session…');
    } else if (mode === 'external' && s) {
      const t = takeovers.get(takeKey(s.host, s.sessionId));
      if (t?.state === 'running' || (!t && wantTake.has(wsKeyOf(s)))) {
        loader(el, `Moving ${s.name} into swarmroom: closing it in the other terminal, then resuming it here…`);
      } else if (t?.state === 'waiting') {
        el.innerHTML = card(`Taking over ${esc(s.name)} when this turn finishes`, `It is working in another terminal (pid ${s.pid}). When the turn ends swarmroom closes it there and resumes it here, with the same conversation${s.rc ? ' and Remote Control' : ''}.`,
          `<button class="btn" data-act="takenow" data-leaf="${l.id}" title="Interrupts the turn that is running">Take over now</button><button class="btn ghost" data-act="canceltake" data-host="${esc(v.host)}" data-id="${esc(s.sessionId)}">Cancel</button>`, 'working');
      } else {
        el.innerHTML = card(`${esc(s.name)} is open in another terminal`, `${t?.state === 'error' ? `<span class="errtext">${esc(t.msg)}</span><br>` : ''}To show it here, swarmroom closes it in that terminal (pid ${s.pid}) and resumes it here, with the same conversation${s.rc ? ' and Remote Control' : ''}.`,
          `<button class="btn primary" data-act="take" data-leaf="${l.id}">${ic('session', 'sm')} Open it here</button>`, s.ui);
      }
    } else if (mode === 'stale' && s && actingOn(s)) {
      const a = actingOn(s)!;
      el.innerHTML = card(`${a.verb === 'respawn' ? 'Respawning' : a.verb === 'rm' ? 'Removing' : 'Stopping'} ${esc(s.name)}…`,
        `<span class="spinner"></span> ${a.verb === 'respawn' ? `<code>claude respawn</code> is starting it again from its conversation on ${hn}. This can take a minute; the session opens here when it runs.` : 'Waiting for Claude Code…'} <span class="actsecs" data-since="${a.at}"></span>`, '', 'working');
    } else if (mode === 'stale' && s) {
      el.innerHTML = card(`${esc(s.name)} is ${s.state === 'failed' ? 'failed' : 'parked'}`, 'The background session is no longer running (finished, stopped, or stopped by the supervisor after about an hour unattached). Its conversation is on disk; respawning picks it up where it left off.',
        `<button class="btn primary" data-act="sact" data-verb="respawn" data-host="${esc(v.host)}" data-id="${esc(s.id)}">${ic('refresh', 'sm')} Respawn</button><button class="btn ghost danger" data-act="sact" data-verb="rm" data-host="${esc(v.host)}" data-id="${esc(s.id)}">Remove</button>`, 'stale');
    } else if (mode === 'loggedout') {
      el.innerHTML = card(`Logged out on ${hn}`, '<code>claude auth status</code> reports not logged in on this host. Log in from a terminal there; sessions resume when Claude Code is signed in again.',
        `<button class="btn primary" data-act="loginterm" data-host="${esc(v.host)}">${ic('login', 'sm')} Open a terminal to log in</button>`, 'loggedout');
    } else if (mode === 'offline') {
      el.innerHTML = card(`${hn} is unreachable`, `<code>${esc(h?.error || 'ssh failed')}</code><br>The session may still be running there. swarmroom keeps retrying.`, '', 'offline');
    } else {
      el.innerHTML = card('Session not found', 'It may have been removed. Pick another from the left.', `<button class="btn" data-act="emptyhere" data-leaf="${l.id}">Choose something else</button>`);
    }
  } else if (v.k === 'term') {
    const ti = termOf(v.id);
    if (ti) {
      if (!v.host) { v.host = ti.host; v.cwd = ti.cwd; save(); }
      const ld = loader(el, 'Connecting…');
      b.tv = new TermView(v.id);
      b.tv.onFirstData = () => ld.done();
      setTimeout(() => ld.done(), 3000); // a quiet shell may have printed nothing yet
      b.tv.onExit = (why) => {
        ld.done();
        if (why === 'exited') { const ll = allLeaves().find(x => x.tabs.some(t => t.id === tid)); if (ll) closeTabById(ll, tid); return; }
        el.insertAdjacentHTML('beforeend', card('Connection lost', 'swarmroom cannot reach this terminal any more.', `<button class="btn primary" data-act="reattach" data-leaf="${l.id}">${ic('refresh', 'sm')} Reconnect</button>`));
      };
      el.prepend(b.tv.el);
    } else if (termPending(v.id)) {
      loader(el, 'Connecting…');
    } else if (S && v.host && hostOf(v.host)?.reachable) {
      // swarmroom restarted (terminals live in its process): open a new shell in the same place
      loader(el, `Reopening a terminal on ${hostOf(v.host)?.name ?? v.host}…`);
      void openShell(v.host, v.cwd).then(t => { if (t) { v.id = t.id; save(); refreshPanes(); } });
    } else if (S) {
      el.innerHTML = card('Terminal closed', 'This terminal no longer exists.', `<button class="btn primary" data-act="close" data-leaf="${l.id}">Close it</button>`);
    } else el.innerHTML = '<div class="loadingterm"><span class="spinner"></span></div>';
  } else if (v.k === 'files') {
    const fv = v;
    new FileBrowser(el, { host: fv.host, hostName: hostOf(fv.host)?.name ?? fv.host, path: fv.path, onPath: p => { if (fv.path !== p) { fv.path = p; save(); } }, toast });
  } else if (v.k === 'browser') {
    const bv = v;
    const bh = bv.host ?? 'local';
    b.bw = new BrowserView(bv.id, bh, hostOf(bh)?.name ?? bh, bv.url);
    b.bw.onState = st => { bv.url = st.url; bv.title = st.title; save(); refreshPanes(); };
    b.gone = () => b.bw?.close();
    el.append(b.bw.el);
  } else if (v.k === 'pad') {
    el.append(iframe(padSrc()));
  } else if (v.k === 'hive') {
    const s = v.host && v.id ? findSession(v.host, v.id) : null;
    el.append(iframe(hiveSrc(v.host, s ? s.conversation || (s.harness ? undefined : s.sessionId) : undefined)));
  } else {
    el.innerHTML = emptyHTML(l);
  }
  return b;
}
function emptyHTML(l: Leaf) {
  const v = l.v as Extract<View, { k: 'empty' }>;
  const from = (v.from ? findSession(v.from.host, v.from.id) : null) ?? wsSession();
  const fh = from?.host ?? wsHost() ?? 'local';
  const where = from ? `On ${hostOf(from.host)?.name} in ${base(from.cwd)}` : fh === 'local' ? 'On this computer' : `On ${hostOf(fh)?.name ?? fh}`;
  const list = allSessions().filter(x => x.ui !== 'offline').slice(0, 8);
  return `<div class="empty" style="overflow:auto"><div style="width:100%"><h4 style="margin-bottom:10px">Open in this pane</h4>
    ${list.length ? `<div class="launch-sess">${list.map(x => `<button data-act="fillsess" data-host="${esc(x.host)}" data-id="${esc(x.id)}" data-leaf="${l.id}"><span class="sdot ${x.ui}"></span><span class="nm">${esc(x.name)}</span>${rcPill(x)}<small>${esc(hostOf(x.host)?.name ?? '')}</small></button>`).join('')}</div>` : ''}
    <div class="launch">
      ${from ? `<button data-act="fill" data-k="hive" data-host="${esc(from.host)}" data-id="${esc(from.id)}" data-leaf="${l.id}"><span style="color:var(--hive)">${ic('hive')}</span><b>Hivewire · this session</b><small>${esc(from.name)}</small></button>`
      : `<button data-act="fill" data-k="hive" data-leaf="${l.id}"><span style="color:var(--hive)">${ic('hive')}</span><b>Hivewire</b><small>All live subagents</small></button>`}
      <button data-act="fill" data-k="pad" data-leaf="${l.id}"><span style="color:var(--pad)">${ic('pad')}</span><b>Promptpad</b><small>Your unsent prompts</small></button>
      <button data-act="fill" data-k="files" data-host="${esc(fh)}" data-leaf="${l.id}">${ic('folder')}<b>Files</b><small>${esc(where)}</small></button>
      <button data-act="fill" data-k="browser" data-host="${esc(fh)}" data-leaf="${l.id}">${ic('globe')}<b>Browser</b><small>On ${esc(hostOf(fh)?.name ?? 'this computer')}</small></button>
      <button data-act="fill" data-k="term" data-leaf="${l.id}">${ic('term')}<b>Terminal</b><small>${esc(where)}</small></button>
      <button data-act="newsession">${ic('plus')}<b>New session</b><small>Any host</small></button>
    </div></div></div>`;
}
function bodyFor(l: Leaf): Body {
  const key = bodyKey(l.v);
  let b = bodies.get(l.tid);
  if (b && b.key === key) return b;
  b?.dispose();
  b = makeBody(l, key);
  bodies.set(l.tid, b);
  return b;
}
/** A session view that lost its connection, or was told its terminal ended, while swarmroom still
 *  lists that session as running in that same terminal: connect it again. A phone that slept or
 *  lost signal for half a minute used to show "Session ended" for a session that never stopped.
 *  Tried at most every 10 s per view. */
function reviveEnded(force = false) {
  for (const l of leaves()) {
    const b = bodies.get(l.tid);
    if (!b?.ended || l.v.k !== 'session') continue;
    if (!force && Date.now() - b.ended.at < 10000) continue;
    const s = findSession(l.v.host, l.v.id);
    if (!s?.running || heldTerm(l.v.host, l.v.id, s) !== b.ended.term) continue;
    b.dispose();
    bodies.delete(l.tid);
  }
}
addEventListener('visibilitychange', () => { if (!document.hidden) void poll(true).then(() => { reviveEnded(true); refreshPanes(); }); });
addEventListener('online', () => void poll(true).then(() => { reviveEnded(true); refreshPanes(); }));
function gcBodies() {
  const live = new Set(allLeaves().flatMap(l => l.tabs.map(t => t.id)));
  for (const [id, b] of bodies) if (!live.has(id)) { b.gone?.(); b.dispose(); bodies.delete(id); }
}
function focusBody(id: string) { requestAnimationFrame(() => { const b = bodies.get(findLeaf(id)?.tid ?? id); b?.tv?.focus(); b?.bw?.focus(); }); }
/** Close a pane tab by its id, in whichever workspace it is (a terminal there exited). */
function closeTabById(l: Leaf, tid: string) {
  const i = l.tabs.findIndex(t => t.id === tid);
  if (i < 0) return;
  if (leaves().includes(l)) return closeTab(l.id, i);
  // another workspace: edit its stored layout
  if (l.tabs.length > 1) { l.tabs.splice(i, 1); if (l.cur >= l.tabs.length || l.cur > i) l.cur = Math.max(0, l.cur - 1); save(); return; }
  for (const w of Object.values(workspaces)) {
    if (!leaves(w.layout).includes(l)) continue;
    if (w.layout === l) { w.layout = leaf({ k: 'empty' }); w.focus = w.layout.id; }
    else w.layout = mapTree(w.layout, n => n.t === 'split' && (n.a === l || n.b === l) ? (n.a === l ? n.b : n.a) : undefined);
    if (!leaves(w.layout).some(x => x.id === w.focus)) w.focus = leaves(w.layout)[0].id;
  }
  save();
}

// ================= pane headers =================
function viewTitle(v: View, l?: Leaf) {
  if (v.k === 'session') {
    const s = findSession(v.host, v.id), h = hostOf(v.host);
    if (!s) return `${ic('session', 'k-session')}<b>${esc(v.id)}</b>`;
    return `${ic('session', 'k-session')}${sessName(s.name)}<span class="badge host">${esc(h?.name ?? '')}</span>${s.ui === 'working' ? '' : `<span class="badge ${s.ui}">${LABEL[s.ui]}</span>`}${rcPill(s)}`;
  }
  if (v.k === 'term') { const t = termOf(v.id); return `${ic('term', 'k-term')}<b>${esc(t ? hostOf(t.host)?.name ?? t.host : 'terminal')}</b><span class="sub">${esc(t?.cwd || '')}</span>`; }
  if (v.k === 'pad') return `${ic('pad', 'k-pad')}<b>Promptpad</b>`;
  if (v.k === 'files') return `${ic('folder', 'k-files')}<b>Files</b><span class="badge host">${esc(hostOf(v.host)?.name ?? v.host)}</span>`;
  if (v.k === 'browser') return `${ic('globe', 'k-browser')}<b>${esc(browserName(v))}</b><span class="badge host">${esc(hostOf(v.host ?? 'local')?.name ?? v.host ?? '')}</span>${v.url ? `<span class="sub">${esc(v.url)}</span>` : ''}`;
  if (v.k === 'hive') {
    const s = v.host && v.id ? findSession(v.host, v.id) : null;
    if (s) return `${ic('hive', 'k-hive')}<b>Hivewire</b><span class="sub" title="${esc(s.name)}">· ${esc(clipName(s.name))}</span>${isRemote(s.host) ? `<span class="badge host">${esc(hostOf(s.host)?.name ?? '')}</span>` : ''}`;
    return `${ic('hive', 'k-hive')}<b>Hivewire</b><span class="sub">· all sessions</span>${hivePicker(v.host, l?.id)}`;
  }
  return `${ic('layout')}<b>New pane</b>`;
}
/** A browser pane's name: its page title, else its address's host, else "Browser". */
function browserName(v: Extract<View, { k: 'browser' }>) {
  if (v.title) return v.title.length > 40 ? v.title.slice(0, 39) + '…' : v.title;
  try { if (v.url) return new URL(v.url).host || 'Browser'; } catch { /* not a URL */ }
  return 'Browser';
}
const newBrowser = (host = 'local'): View => ({ k: 'browser', id: nid(), host });
/** Short tab label: icon and name, no badges. */
function tabLabel(v: View) {
  if (v.k === 'session') { const s = findSession(v.host, v.id); return `${s ? `<span class="sdot ${s.ui}"></span>` : ic('session', 'k-session')}${sessName(s?.name ?? v.id)}`; }
  if (v.k === 'term') { const t = termOf(v.id); return `${ic('term', 'k-term')}<b>${esc(t ? hostOf(t.host)?.name ?? t.host : 'terminal')}</b>`; }
  if (v.k === 'pad') return `${ic('pad', 'k-pad')}<b>Promptpad</b>`;
  if (v.k === 'files') return `${ic('folder', 'k-files')}<b>Files</b><small>${esc(hostOf(v.host)?.name ?? v.host)}</small>`;
  if (v.k === 'browser') return `${ic('globe', 'k-browser')}<b>${esc(browserName(v))}</b><small>${esc(hostOf(v.host ?? 'local')?.name ?? '')}</small>`;
  if (v.k === 'hive') return `${ic('hive', 'k-hive')}<b>Hivewire</b>`;
  return `${ic('layout')}<b>New tab</b>`;
}
/** A tab's label or title with the name the user gave it (the first <b> is the name). */
function named(t: Tab, html: string) {
  return t.name && t.v.k !== 'session' ? html.replace(/<b>[\s\S]*?<\/b>/, `<b>${esc(t.name)}</b>`) : html;
}
const curTab = (l: Leaf) => l.tabs[l.cur];
function headHTML(l: Leaf) {
  if (isPhone()) {
    const ls2 = leaves();
    const sw = ls2.length > 1 ? `<div class="ttl pswitch">${ls2.map(x => x.id === l.id
      ? `<span class="ptab on">${named(curTab(x), viewTitle(x.v, x))}</span>`
      : `<button class="ptab" data-act="phonepane" data-leaf="${x.id}">${named(curTab(x), tabLabel(x.v))}</button>`).join('')}</div>` : `<div class="ttl" data-leaf="${l.id}" data-i="${l.cur}">${named(curTab(l), viewTitle(l.v, l))}</div>`;
    return `${sw}
    <div class="acts">
      <button class="splitbtn" data-act="splitmenu" data-leaf="${l.id}" title="Open another pane: a terminal, files, Promptpad or another session">${ic('plus', 'sm')}${ic('chev', 'xs')}</button>
      <button class="iconbtn" data-act="${l.tabs.length > 1 ? 'closetab' : 'close'}" data-leaf="${l.id}" data-i="${l.cur}" title="Close">${ic('x', 'sm')}</button>
    </div>`;
  }
  const title = l.tabs.length < 2 ? `<div class="ttl" data-leaf="${l.id}" data-i="0">${named(curTab(l), viewTitle(l.v, l))}</div>` : `<div class="ttl ptabs">${l.tabs.map((t, i) => i === l.cur
    ? `<span class="ptab on" data-leaf="${l.id}" data-i="${i}" title="${esc(tabTitleText(t))}">${named(t, viewTitle(t.v, l))}<button class="tx" data-act="closetab" data-leaf="${l.id}" data-i="${i}" title="Close this tab">${ic('x', 'xs')}</button></span>`
    : `<button class="ptab" data-act="tab" data-leaf="${l.id}" data-i="${i}" title="${esc(tabTitleText(t))}">${named(t, tabLabel(t.v))}<span class="tx" data-act="closetab" data-leaf="${l.id}" data-i="${i}" title="Close this tab">${ic('x', 'xs')}</span></button>`).join('')}</div>
    <button class="iconbtn tabmore" data-act="tabmore" data-leaf="${l.id}" title="All tabs in this pane" hidden>${ic('chev', 'sm')}</button>`;
  const mic = canDictate() && (l.v.k === 'session' || l.v.k === 'term')
    ? `<button class="iconbtn" data-act="voice" data-leaf="${l.id}" title="Dictate a ${l.v.k === 'session' ? 'prompt' : 'command'}: speak, then Send">${ic('mic', 'sm')}</button>${talkBtn(l)}<span class="asep"></span>` : '';
  return `${title}
    <div class="acts">${mic}
      <button class="iconbtn" data-act="split" data-dir="row" data-leaf="${l.id}" title="Split this pane right (Ctrl+\\)">${ic('right', 'sm')}</button>
      <button class="iconbtn" data-act="split" data-dir="col" data-leaf="${l.id}" title="Split this pane down (Ctrl+Shift+\\)">${ic('down', 'sm')}</button>
      <button class="iconbtn" data-act="split" data-dir="tab" data-leaf="${l.id}" title="New tab in this pane">${ic('tab', 'sm')}</button>
      <button class="splitbtn" data-act="splitmenu" data-leaf="${l.id}" title="Open beside: Hivewire for this session, Promptpad, a terminal or another session">${ic('plus', 'sm')}${ic('chev', 'xs')}</button>
      <button class="iconbtn" data-act="max" data-leaf="${l.id}" title="${maxed ? 'Restore' : 'Maximize'}">${ic(maxed ? 'min' : 'max', 'sm')}</button>
      <button class="iconbtn" data-act="${l.tabs.length > 1 ? 'closetab' : 'close'}" data-leaf="${l.id}" data-i="${l.cur}" title="${l.tabs.length > 1 ? 'Close this tab' : 'Close pane'}">${ic('x', 'sm')}</button>
    </div>`;
}

// ================= stage =================
function tabTitleText(t: Tab) {
  if (t.v.k === 'session') return findSession(t.v.host, t.v.id)?.name ?? t.v.id; // the whole name, not the cut one
  const d = document.createElement('div');
  d.innerHTML = named(t, tabLabel(t.v));
  return d.textContent ?? '';
}
/** On a phone, under a session or terminal: the key row and the composer bar. */
function barHTML(l: Leaf) {
  if (!isPhone() || (l.v.k !== 'session' && l.v.k !== 'term')) return '';
  const who = l.v.k === 'session' ? findSession(l.v.host, l.v.id)?.name ?? 'session' : 'terminal';
  const draft = ls.get(draftKey(l.v)) ?? '';
  return `<div class="keyrow">${KEYS.map(([k, t]) => `<button data-act="key" data-k="${k}" data-leaf="${l.id}">${t}</button>`).join('')}</div>
    <div class="cbar"><button class="cmsg${draft ? ' draft' : ''}" data-act="compose" data-leaf="${l.id}">${esc(draft ? draft.split('\n')[0] : l.v.k === 'session' ? `Message ${who}…` : 'Type a command…')}</button>
    ${canDictate() ? `<button class="iconbtn" data-act="voice" data-leaf="${l.id}" title="Dictate">${ic('mic', 'sm')}</button>${talkBtn(l)}` : ''}
    <button class="iconbtn" data-act="rawkb" data-leaf="${l.id}" title="Type straight into the terminal">${ic('keyboard', 'sm')}</button></div>`;
}
const draftKey = (v: View) => 'swarmroom.draft.' + (v.k === 'session' ? v.host + '|' + v.id : v.k === 'term' ? v.id : '');
function syncBar(sec: HTMLElement, l: Leaf) {
  const html = barHTML(l);
  let bar = $<HTMLElement>(':scope > .pbar', sec);
  if (!html) { bar?.remove(); return; }
  if (!bar) { bar = document.createElement('div'); bar.className = 'pbar'; }
  if (bar.dataset.h !== html) { bar.innerHTML = html; bar.dataset.h = html; }
  sec.append(bar); // last, under the body
  const tv = bodies.get(l.tid)?.tv;
  // a session's terminal keeps the keyboard away (a tap opens the composer); a shell's does not
  if (tv && !rawKb.has(tv)) tv.keyboard = l.v.k === 'term';
}
const rawKb = new WeakSet<TermView>();
const tvOf = (lid: string) => { const l = findLeaf(lid); return l ? bodies.get(l.tid)?.tv : undefined; };
const VOICE_LANGS: [string, string][] = [['', 'Same as the browser'], ['en-US', 'English (US)'], ['en-GB', 'English (UK)'], ['en-AU', 'English (Australia)'], ['es-ES', 'Spanish (Spain)'], ['es-MX', 'Spanish (Mexico)'], ['fr-FR', 'French'], ['de-DE', 'German'], ['it-IT', 'Italian'], ['pt-BR', 'Portuguese (Brazil)'], ['nl-NL', 'Dutch'], ['pl-PL', 'Polish'], ['ja-JP', 'Japanese'], ['ko-KR', 'Korean'], ['zh-CN', 'Chinese (Mandarin)'], ['hi-IN', 'Hindi']];
const voiceLang = () => ls.get('swarmroom.voicelang') ?? '';
// ---- voice conversation mode (talk.ts): one per pane, for the session it shows ----
const talks = new Map<string, { talk: Talk; host: string; id: string; bar: HTMLElement }>();
const talkOver = () => ls.get('swarmroom.talkover') === '1';
const TALK_WORD: Record<TalkState, string> = { listening: 'Listening…', sending: 'Sending…', waiting: 'Working…', speaking: 'Speaking', asking: 'Your answer?', off: '' };
function talkBtn(l: Leaf) {
  if (l.v.k !== 'session' || !canTalk()) return '';
  const on = talks.get(l.id);
  return `<button class="iconbtn talkbtn${on ? ' on ' + on.talk.state : ''}" data-act="talk" data-leaf="${l.id}" title="${on ? 'Voice conversation on: tap to interrupt or send now' : 'Voice conversation: talk to this session hands-free, and hear its answers'}">${ic('talk', 'sm')}</button>`;
}
function startTalk(lid: string) {
  const l = findLeaf(lid);
  if (!l || l.v.k !== 'session') return;
  const { host, id } = l.v;
  const s = findSession(host, id);
  if (!s) return;
  const bar = document.createElement('div');
  bar.className = 'talkbar';
  bar.innerHTML = `<span class="tdot"></span><div class="tt"><b></b><small></small></div><button class="btn sm ghost" data-t="tap"></button><button class="btn sm" data-t="end">End</button>`;
  document.body.append(bar);
  const t = new Talk({
    ui: () => findSession(host, id)?.ui ?? '',
    submit: text => tvOf(lid)?.submit(text),
    keys: k => tvOf(lid)?.keys(k),
    screen: () => {
      const tv = tvOf(lid);
      if (!tv) return [];
      const b = tv.term.buffer.active, rows: string[] = [];
      for (let i = 0; i < tv.term.rows; i++) rows.push(b.getLine(b.viewportY + i)?.translateToString(true) ?? '');
      return rows;
    },
    reply: () => api.reply(host, id),
    lang: voiceLang(),
    bargeIn: talkOver(),
    onState: (st, heard) => {
      if (st === 'off') { bar.remove(); talks.delete(lid); refreshPanes(); return; }
      bar.dataset.st = st;
      $('b', bar)!.textContent = TALK_WORD[st] + (st === 'listening' || st === 'asking' ? '' : ' · ' + (findSession(host, id)?.name ?? ''));
      $('small', bar)!.textContent = heard;
      const tap = $<HTMLElement>('[data-t="tap"]', bar)!;
      tap.textContent = st === 'speaking' ? 'Interrupt' : st === 'listening' || st === 'asking' ? 'Send now' : '';
      tap.hidden = !tap.textContent;
      placeTalk(lid, bar);
      const b = $(`.talkbtn[data-leaf="${CSS.escape(lid)}"]`);
      if (b) b.className = `iconbtn talkbtn on ${st}`;
    },
    onError: msg => toast(esc(msg), 'err'),
  });
  bar.onclick = e => {
    const a = (e.target as HTMLElement).closest<HTMLElement>('[data-t]')?.dataset.t;
    if (a === 'end') t.stop();
    if (a === 'tap') t.tap();
  };
  talks.set(lid, { talk: t, host, id, bar });
  refreshPanes();
  void t.start();
}
/** The bar floats over the bottom of its pane (the whole width on a phone). */
function placeTalk(lid: string, bar: HTMLElement) {
  if (isPhone()) { Object.assign(bar.style, { left: '8px', right: '8px', width: 'auto', bottom: '120px' }); return; }
  const r = $(`.pane[data-leaf="${CSS.escape(lid)}"]`)?.getBoundingClientRect();
  if (!r) return;
  const w = Math.min(Math.max(r.width - 24, 300), 640);
  Object.assign(bar.style, { left: Math.max(8, r.left + (r.width - w) / 2) + 'px', width: w + 'px', bottom: Math.max(8, innerHeight - r.bottom + 12) + 'px' });
}
function compose(lid: string, voice = false) {
  const l = findLeaf(lid);
  if (!l || (l.v.k !== 'session' && l.v.k !== 'term')) return;
  const v = l.v;
  const tv = tvOf(lid);
  if (!tv) return toast(v.k === 'session' ? 'This session is not open in swarmroom yet' : 'This terminal is not connected', 'err');
  const name = v.k === 'session' ? findSession(v.host, v.id)?.name ?? 'session' : 'terminal';
  const dk = draftKey(v);
  const d = document.createElement('div');
  d.className = 'composer' + (isPhone() ? '' : ' float');
  // Autocorrect: a phone keyboard turns "ls" into "Is". Off for terminals, on for prompts (prose),
  // and switchable per kind with the Aa button; the choice is remembered on this device.
  const acKey = 'swarmroom.autocorrect.' + v.k;
  let ac = (ls.get(acKey) ?? (v.k === 'session' ? '1' : '0')) === '1';
  d.innerHTML = `<div class="chead"><b>${esc(v.k === 'session' ? 'Message ' + name : 'Command')}</b><span class="sp"></span>
    ${isPhone() ? '<button class="btn ghost acbtn" data-c="ac" title="Autocorrect and capitals from the phone keyboard"></button>' : ''}
    ${canDictate() ? `<button class="btn ghost micbtn" data-c="mic" title="Dictate">${ic('mic', 'sm')}<span></span></button>` : ''}
    <button class="btn ghost" data-c="cancel">Cancel</button><button class="btn primary" data-c="send">${ic('send', 'sm')} Send</button></div>
    <textarea placeholder="${v.k === 'session' ? 'Return makes a new line. Send runs the prompt.' : 'Send runs the command.'}${isPhone() ? '' : ' Ctrl+Enter sends, Esc cancels.'}"></textarea>
    <div class="vstate" hidden></div>`;
  document.body.append(d);
  if (!isPhone()) {
    // on a desktop it floats over the bottom of its pane
    const r = $(`.pane[data-leaf="${CSS.escape(lid)}"]`)?.getBoundingClientRect();
    if (r) {
      const w = Math.min(Math.max(r.width - 24, 320), 760);
      Object.assign(d.style, { left: Math.max(8, r.left + (r.width - w) / 2) + 'px', width: w + 'px', top: 'auto', bottom: Math.max(8, innerHeight - r.bottom + 12) + 'px' });
    }
  }
  const ta = $<HTMLTextAreaElement>('textarea', d)!;
  const setAc = () => {
    for (const [k, on, off] of [['autocorrect', 'on', 'off'], ['autocapitalize', 'sentences', 'off'], ['autocomplete', 'on', 'off']]) ta.setAttribute(k, ac ? on : off);
    ta.spellcheck = ac;
    const b = $('.acbtn', d);
    if (b) { b.innerHTML = ac ? 'Autocorrect on' : 'Autocorrect off'; b.classList.toggle('off', !ac); }
  };
  setAc();
  ta.value = ls.get(dk) ?? '';
  ta.addEventListener('input', () => ls.set(dk, ta.value));

  // ---- dictation: words go in where the caret was, as they are heard ----
  let dict: Dictation | null = null;
  let anchor = { before: '', after: '' };
  let since = 0, tick = 0;
  const micBtn = $<HTMLElement>('.micbtn', d), vstate = $<HTMLElement>('.vstate', d)!;
  const paintMic = () => {
    const on = !!dict?.listening;
    d.classList.toggle('listening', on);
    if (!micBtn) return;
    const secs = Math.floor((Date.now() - since) / 1000);
    // a phone's header is narrow: the time shows in the status line instead
    const clock = `${Math.floor(secs / 60)}:${String(secs % 60).padStart(2, '0')}`;
    $('span', micBtn)!.textContent = on ? (isPhone() ? ' Stop' : ` ${clock} Stop`) : '';
    if (on && isPhone() && !vstate.hidden) vstate.dataset.clock = clock;
    micBtn.title = on ? 'Stop dictating (the text stays, to edit or send)' : 'Dictate';
  };
  const startVoice = () => {
    if (dict?.listening) return;
    const at = ta.selectionStart ?? ta.value.length;
    anchor = { before: ta.value.slice(0, at), after: ta.value.slice(ta.selectionEnd ?? at) };
    dict = new Dictation(voiceLang());
    dict.onText = (fin, interim) => {
      const said = glue(fin, interim);
      ta.value = glue(anchor.before, said) + (anchor.after ? (said ? ' ' : '') + anchor.after.replace(/^\s+/, '') : '');
      ta.scrollTop = ta.scrollHeight;
      if (!interim) ls.set(dk, ta.value);
      vstate.hidden = false;
      vstate.textContent = interim ? 'Listening… ' + interim : 'Listening…';
    };
    dict.onState = on => {
      clearInterval(tick);
      if (on) { since = Date.now(); tick = window.setInterval(paintMic, 500); vstate.hidden = false; vstate.textContent = 'Listening…'; }
      else { vstate.hidden = true; ls.set(dk, ta.value); }
      paintMic();
    };
    dict.onError = (k, detail) => { vstate.hidden = true; toast(errorText[k] + (k === 'other' && detail ? ` (${esc(detail)})` : ''), 'err'); paintMic(); };
    dict.start();
  };
  const stopVoice = async () => { if (dict?.listening) await dict.stop(); paintMic(); };
  if (voice) startVoice();
  // a phone dictating keeps its keyboard down (it would cover the text); a desktop types along
  if (!voice || !isPhone()) ta.focus();
  const onKey = (e: KeyboardEvent) => { if (e.key === 'Escape' && d.isConnected) { e.preventDefault(); close(); } };
  document.addEventListener('keydown', onKey);

  const close = () => { document.removeEventListener('keydown', onKey); dict?.abort(); clearInterval(tick); d.remove(); refreshPanes(); };
  const send = async () => {
    if (dict?.listening) {
      const b = $<HTMLButtonElement>('[data-c="send"]', d)!;
      b.disabled = true; b.innerHTML = '<span class="spinner"></span> Sending';
      await stopVoice(); // the last words arrive just after the stop
    }
    const text = ta.value.replace(/\s+$/, '');
    if (!text) return close();
    tv.submit(text);
    try { localStorage.removeItem(dk); } catch { /* private mode */ }
    close();
  };
  ta.addEventListener('keydown', e => {
    if (e.key === 'Enter' && (e.ctrlKey || e.metaKey)) { e.preventDefault(); void send(); }
  });
  d.addEventListener('click', e => {
    const c = (e.target as HTMLElement).closest<HTMLElement>('[data-c]')?.dataset.c;
    if (c === 'ac') {
      ac = !ac;
      ls.set(acKey, ac ? '1' : '0');
      setAc();
      // the keyboard reads these when the field gains focus: give it the focus again
      ta.blur();
      ta.focus();
    }
    if (c === 'mic') { if (dict?.listening) void stopVoice(); else startVoice(); }
    if (c === 'cancel') close();
    if (c === 'send') void send();
  });
}
function paneEl(l: Leaf): HTMLElement {
  const sec = document.createElement('section');
  sec.className = 'pane' + (l.id === focus ? ' focus' : '');
  sec.dataset.leaf = l.id;
  const head = document.createElement('div');
  head.className = 'phead';
  head.innerHTML = headHTML(l);
  const shown = bodyFor(l);
  sec.append(head);
  // other tabs that have been shown keep their bodies (hidden), in tab order
  for (const t of l.tabs) {
    const b = t.id === l.tid ? shown : bodies.get(t.id);
    if (!b) continue;
    b.el.hidden = b !== shown;
    sec.append(b.el);
  }
  syncBar(sec, l);
  return sec;
}
function nodeEl(n: Node): HTMLElement {
  if (n.t === 'leaf') return paneEl(n);
  const d = document.createElement('div');
  d.className = 'split ' + n.dir;
  d.dataset.split = n.id;
  const ca = document.createElement('div'); ca.className = 'cell'; ca.style.flex = `${n.ratio} 1 0`; ca.append(nodeEl(n.a));
  const g = document.createElement('div'); g.className = 'gutter'; g.dataset.gutter = n.id;
  const cb = document.createElement('div'); cb.className = 'cell'; cb.style.flex = `${1 - n.ratio} 1 0`; cb.append(nodeEl(n.b));
  d.append(ca, g, cb);
  return d;
}
function filesPicker() {
  return `<select class="hivehost" data-fileshost="1" title="Browse files on this host">${(S?.hosts ?? []).map(h => `<option value="${esc(h.id)}"${h.id === fullFiles ? ' selected' : ''}>${esc(h.name)}${h.local ? ' (this computer)' : ''}</option>`).join('')}</select>`;
}
function fullEl(app: 'pad' | 'hive' | 'files') {
  const d = document.createElement('div');
  d.className = 'full';
  if (app === 'files') {
    d.innerHTML = `<div class="fullhead">
      <button class="btn ghost sm" data-act="exitfull">${ic('back', 'sm')} Back to layout</button>
      <span style="color:var(--accent)">${ic('folder', 'lg')}</span><b>Files</b>${filesPicker()}
      <span class="hide-narrow" style="color:var(--faint)">upload, download and move files, on any host</span>
      <span class="sp"></span>
      <button class="btn sm" data-act="pinfull">${ic('right', 'sm')} Open as split pane</button><kbd class="hide-narrow">Esc</kbd></div>`;
    const body = document.createElement('div');
    body.className = 'pbody';
    const host = fullFiles;
    const box = document.createElement('div');
    box.style.cssText = 'position:absolute;inset:0';
    body.append(box);
    // one browser per host, remembered while swarmroom is open (it keeps its folder and selection)
    const prev = filePages[host];
    const fb = prev ?? new FileBrowser(box, { host, hostName: hostOf(host)?.name ?? host, onPath: () => {}, toast });
    if (prev) box.append(prev.el);
    filePages[host] = fb;
    d.append(body);
    return d;
  }
  const isPad = app === 'pad';
  d.innerHTML = `<div class="fullhead">
      <button class="btn ghost sm" data-act="exitfull">${ic('back', 'sm')} Back to layout</button>
      <span style="color:${isPad ? 'var(--pad)' : 'var(--hive)'}">${ic(isPad ? 'pad' : 'hive', 'lg')}</span><b>${isPad ? 'Promptpad' : 'Hivewire'}</b>
      <span class="hide-narrow" style="color:var(--faint)">${isPad ? 'prompts you have not sent yet' : 'every subagent, live'}</span>${isPad ? '' : hivePicker(fullHive)}
      <span class="sp"></span>
      <button class="btn sm" data-act="pinfull">${ic('right', 'sm')} Open as split pane</button><kbd class="hide-narrow">Esc</kbd></div>`;
  const body = document.createElement('div');
  body.className = 'pbody';
  const fk = isPad ? 'pad' : 'hive|' + (isRemote(fullHive) ? fullHive : '');
  frames[fk] ??= iframe(isPad ? padSrc() : hiveSrc(fullHive));
  body.append(frames[fk]);
  d.append(body);
  return d;
}
// The stage keeps one container per workspace that has been shown. Switching only hides and
// shows containers, so terminals keep streaming and embedded pages (promptpad, hivewire) are
// not reloaded. Only the current workspace is rebuilt when its layout changes.
function wsBox(key: string): HTMLElement {
  const st = $('#stage')!;
  let box = $$('.wsbox', st).find(b => b.dataset.ws === key);
  if (!box) { box = document.createElement('div'); box.className = 'wsbox'; box.dataset.ws = key; st.append(box); }
  return box;
}
function renderStage() {
  const phone = isPhone();
  applyPhone();
  // home on a phone is the session list, unless panes were opened there (a terminal from a host's menu)
  document.body.classList.toggle('athome', phone && current === 'home' && !full && !swarm && leaves().every(l => l.v.k === 'empty'));
  if (swarm) for (const k of swarm) if (k !== current) withWs(k, buildBox);
  buildBox();
  const st = $('#stage')!;
  st.classList.toggle('swarm', !!swarm);
  st.dataset.n = String(swarm?.length ?? 0);
  for (const b of $$('.wsbox', st)) {
    const i = swarm ? swarm.indexOf(b.dataset.ws!) : -1;
    b.hidden = swarm ? i < 0 : b.dataset.ws !== current || !!full;
    b.style.order = i >= 0 ? String(i) : '';
    b.classList.toggle('cur', !!swarm && b.dataset.ws === current);
  }
  for (const b of $$('.wsbox', st)) if (b.dataset.ws !== current && !workspaces[b.dataset.ws!]) b.remove();
  $('#stage > .full')?.remove();
  if (full) st.append(fullEl(full));
  gcBodies();
  save();
}
/** The pane that holds the current workspace's own session (with its other tabs), if any. */
function sessionLeaf(): Leaf | undefined {
  const [host, id] = current.split('|');
  if (!id) return undefined;
  return leaves().find(l => l.tabs.some(t => t.v.k === 'session' && t.v.host === host && t.v.id === id));
}
/** Builds (or refreshes) the current workspace's box. In the swarm view a box shows only the
 *  session's own pane and its tabs, not the other panes split around it. */
function buildBox() {
  const box = wsBox(current);
  const phone = isPhone() && !swarm;
  const sl = swarm ? sessionLeaf() : undefined;
  if (sl && focus !== sl.id) focus = sl.id; // keys go to the pane that is shown
  const m = sl ?? (phone ? findLeaf(focus) ?? leaves()[0] : maxed ? findLeaf(maxed) : null);
  // Take a pane out of the page and put it back and an embedded page (promptpad) reloads and
  // loses its place. So the layout is only rebuilt when its structure changed (not for a focus,
  // a resize, coming back to this workspace, or a tab opened, closed or switched in a pane);
  // otherwise the panes are just refreshed, which shows each pane's current tab in place.
  const sig = JSON.stringify([sl ? 'swarm:' + sl.id : phone ? 'phone:' + m?.id : maxed, layout, 'r'], (k, v) => k === 'ratio' || k === 'path' || k === 'tabs' || k === 'cur' ? undefined : v);
  if (box.dataset.sig === sig && box.firstChild) {
    refreshPanes();
    for (const p of $$('.pane', box)) p.classList.toggle('focus', p.dataset.leaf === focus);
  } else {
    for (const l of leaves()) for (const t of l.tabs) bodies.get(t.id)?.el.remove(); // detach so rebuilding does not destroy them
    box.replaceChildren(m ? paneEl(m) : nodeEl(layout));
    box.dataset.sig = sig;
  }
}
/** Cheap refresh after a poll: headers, and only bodies whose state changed (in every workspace
 *  the swarm view shows). */
function refreshPanes() {
  if (swarm) for (const k of swarm) if (k !== current) withWs(k, refreshPanesOf);
  refreshPanesOf();
}
function refreshPanesOf() {
  for (const sec of $$('.pane', wsBox(current))) {
    const l = findLeaf(sec.dataset.leaf!);
    if (!l) continue;
    const head = $('.phead', sec)!;
    const html = headHTML(l);
    if (head.dataset.h !== html) { head.innerHTML = html; head.dataset.h = html; }
    // the current tab's body (bodyFor makes a new one when its state changed, disposing the
    // old one); the pane's other tabs stay in place, hidden, so an embedded page keeps its place
    const nb = bodyFor(l);
    for (const old of $$(':scope > .pbody', sec)) if (old !== nb.el && old.dataset.tab === l.tid) old.replaceWith();
    if (nb.el.parentElement !== sec) sec.append(nb.el);
    for (const x of $$(':scope > .pbody', sec)) x.hidden = x !== nb.el;
    syncBar(sec, l);
  }
}
function setFocus(id: string) {
  if (focus === id) return;
  focus = id;
  $$('.pane').forEach(p => p.classList.toggle('focus', p.dataset.leaf === focus));
  renderSide(); renderTop(); save();
}

// A click inside an embedded page (promptpad, hivewire) never reaches this page, but focus moving
// into its frame takes it from this window: the frame's pane becomes the focused one.
addEventListener('blur', () => setTimeout(() => {
  const f = document.activeElement;
  if (!(f instanceof HTMLIFrameElement)) return;
  const p = f.closest<HTMLElement>('.pane');
  if (p?.dataset.leaf) setFocus(p.dataset.leaf);
}));

// ================= top + status bars =================
function renderTop() {
  const s = focusedSession();
  const ctl = winCtl ? `<div class="winctl">
      <button data-act="win" data-op="min" title="Minimize"><svg viewBox="0 0 10 10"><path d="M0 5.5h10"/></svg></button>
      <button data-act="win" data-op="max" title="${winMaxed ? 'Restore' : 'Maximize'}">${winMaxed
        ? '<svg viewBox="0 0 10 10"><path d="M2.5 2.5V.5h7v7h-2"/><rect x=".5" y="2.5" width="7" height="7"/></svg>'
        : '<svg viewBox="0 0 10 10"><rect x=".5" y=".5" width="9" height="9"/></svg>'}</button>
      <button data-act="win" data-op="close" class="close" title="Close"><svg viewBox="0 0 10 10"><path d="M0 0l10 10M10 0L0 10"/></svg></button></div>` : '';
  $('#topbar')!.classList.toggle('native', !!winCtl);
  $('#topbar')!.innerHTML = `
    <div class="tside">
    <button class="iconbtn" id="menuBtn" data-act="drawer">${ic('menu')}</button>
    <div class="brandbtn"><img class="logo" src="swarmroom.png" alt="" draggable="false"><b>swarmroom</b></div>
    <div class="crumb hide-narrow">${s ? `<span class="sep">/</span><span class="nm">${esc(s.name)}</span><span class="cwd">${esc(s.cwd)}</span>` : ''}</div>
    </div>
    <button class="topsearch" data-act="palette" title="Search sessions, open things, run commands">${ic('search', 'sm')}<span>Search sessions, run a command…</span><kbd>Ctrl ⇧ K</kbd></button>
    <div class="tside right">
    ${S?.update?.ready ? `<button class="updbtn" data-act="update" title="swarmroom ${esc(S.update.latest || '')} is downloaded. Restart to install it: sessions keep running.">${ic('download', 'sm')}<span>Restart to update</span></button>` : ''}
    <button class="iconbtn" data-act="newsession" title="New session">${ic('plus')}</button>
    <button class="iconbtn" data-act="theme" title="Toggle theme">${ic(theme === 'dark' ? 'sun' : 'moon')}</button>
    ${ctl}</div>`;
}
/** swarmroom's own window (Windows): the page is the title bar, so it moves, sizes and closes the
 *  window through this binding. Elsewhere (a browser, an app window with its own title bar) it is absent. */
const winCtl = (window as unknown as { swarmroomWindow?: (op: string) => Promise<boolean> }).swarmroomWindow;
let winMaxed = false;
async function winOp(op: string) {
  if (!winCtl) return;
  const m = await winCtl(op).catch(() => winMaxed);
  if (m !== winMaxed) { winMaxed = m; renderTop(); }
}
if (winCtl) {
  // empty parts of the top bar move the window; a double click maximizes; its top edge resizes
  $('#topbar')!.addEventListener('mousedown', (e) => {
    if (e.button !== 0 || (e.target as HTMLElement).closest('button,a,input,kbd')) return;
    e.preventDefault();
    if (e.detail === 2) void winOp('max');
    else void winOp(e.clientY < 5 && !winMaxed ? 'top' : 'drag');
  });
  addEventListener('resize', () => void winOp('state'));
  void winOp('state');
}
function renderStatus() {
  if (!S) return;
  const hw = S.hivewire;
  $('#statusbar')!.innerHTML = `
    ${S.hosts.map(h => `<span class="${h.local ? '' : ''}"><span class="hdot ${h.reachable || !h.polled ? '' : 'down'}"></span>${esc(h.name)}${h.local ? '' : h.reachable ? ' · ' + h.latencyMs + ' ms' : ' offline'}</span>`).join('')}
    <span style="color:${hw.running ? 'var(--hive)' : 'var(--faint)'}" title="${esc(hw.error || '')}">${ic('hive', 'xs')} hivewire ${hw.running ? 'running' : 'off'}</span>
    <span class="hide-narrow" title="${esc(S.pad.error || '')}">${ic('pad', 'xs')} promptpad ${esc(S.pad.version || '…')}</span>
    <span class="hide-narrow">${ic('rc', 'xs')} Remote Control ${S.settings.remoteControlDefault ? 'on' : 'off'} for new sessions</span>
    <span class="sp"></span><span class="hide-narrow">swarmroom ${esc(S.version)}</span>`;
}
function renderAll() { renderSide(); renderTop(); renderStage(); renderStatus(); }

// ================= popovers =================
function openPop(anchor: Element, html: string, align: 'right' | 'left' = 'right', onClick?: (b: HTMLElement) => void) {
  const p = $('#pop')!;
  p.innerHTML = html; p.classList.add('show');
  const r = anchor.getBoundingClientRect(), pw = p.offsetWidth, ph = p.offsetHeight;
  const x = align === 'right' ? r.right - pw : r.left;
  let y = r.bottom + 6;
  if (y + ph > innerHeight - 8) y = Math.max(8, r.top - ph - 6);
  p.style.left = Math.max(8, Math.min(x, innerWidth - pw - 8)) + 'px';
  p.style.top = y + 'px';
  p.onclick = e => { const b = (e.target as HTMLElement).closest<HTMLElement>('[data-pact]'); if (b && onClick) onClick(b); };
}
const closePop = () => $('#pop')!.classList.remove('show');

/** The pane's tabs as a list (when they do not all fit in its header): pick one to show it. */
function tabMenu(btn: Element, lid: string) {
  const l = findLeaf(lid);
  if (!l) return;
  openPop(btn, l.tabs.map((t, i) => `<button class="mi${i === l.cur ? ' on' : ''}" data-pact="t" data-i="${i}">${named(t, tabLabel(t.v))}</button>`).join(''), 'right', (b) => {
    closePop();
    showTab(lid, +b.dataset.i!);
  });
}
/** A pane header whose tabs overflow shows the all-tabs button, and keeps the shown tab in view. */
const tabsRO = new ResizeObserver((es) => { for (const e of es) fitTabs(e.target as HTMLElement); });
function fitTabs(row: HTMLElement) {
  const more = row.parentElement?.querySelector<HTMLElement>('.tabmore');
  if (more) more.hidden = row.scrollWidth <= row.clientWidth + 1;
  const on = row.querySelector<HTMLElement>('.ptab.on');
  if (on) {
    if (on.offsetLeft < row.scrollLeft) row.scrollLeft = on.offsetLeft;
    else if (on.offsetLeft + on.offsetWidth > row.scrollLeft + row.clientWidth) row.scrollLeft = on.offsetLeft + on.offsetWidth - row.clientWidth;
  }
}
new MutationObserver(() => $$('.ptabs').forEach((r) => tabsRO.observe(r))).observe(document.getElementById('stage')!, { childList: true, subtree: true });
// the mouse wheel scrolls a row of tabs sideways; a middle click closes a tab
document.addEventListener('wheel', (e) => {
  const row = (e.target as HTMLElement).closest<HTMLElement>('.ptabs');
  if (!row || row.scrollWidth <= row.clientWidth || Math.abs(e.deltaX) > Math.abs(e.deltaY)) return;
  e.preventDefault();
  row.scrollLeft += e.deltaY;
}, { passive: false });
document.addEventListener('mousedown', (e) => { if (e.button === 1 && (e.target as HTMLElement).closest('.ptab')) e.preventDefault(); });
document.addEventListener('auxclick', (e) => {
  if (e.button !== 1) return;
  const x = (e.target as HTMLElement).closest('.ptab')?.querySelector<HTMLElement>('[data-act="closetab"]');
  if (!x) return;
  e.preventDefault();
  closeTab(x.dataset.leaf!, +x.dataset.i!);
});

function splitMenu(btn: Element, lid: string) {
  const l = findLeaf(lid)!;
  const sess = (l.v.k === 'session' ? findSession(l.v.host, l.v.id) : null) ?? wsSession();
  const host = sess?.host ?? (l.v.k === 'term' ? termOf(l.v.id)?.host : undefined) ?? wsHost() ?? 'local';
  const html = `<div class="mseg"><button class="${splitDir === 'row' ? 'on' : ''}" data-pact="dir" data-d="row">${ic('right', 'sm')} Right</button><button class="${splitDir === 'col' ? 'on' : ''}" data-pact="dir" data-d="col">${ic('down', 'sm')} Down</button><button class="${splitDir === 'tab' ? 'on' : ''}" data-pact="dir" data-d="tab" title="Open it as another tab of this pane">${ic('tab', 'sm')} Tab</button></div>
    <div class="msep"></div>
    ${sess ? `<button class="mi" data-pact="hive-this"><span style="color:var(--hive)">${ic('hive')}</span>Hivewire · this session</button>` : ''}
    <button class="mi" data-pact="pad"><span style="color:var(--pad)">${ic('pad')}</span>Promptpad</button>
    <button class="mi" data-pact="files">${ic('folder')}Files on ${esc(hostOf(host)?.name ?? host)}</button>
    <button class="mi" data-pact="term">${ic('term')}New terminal on ${esc(hostOf(host)?.name ?? host)}</button>
    <button class="mi" data-pact="browser">${ic('globe')}Browser on ${esc(hostOf(host)?.name ?? host)}</button>
    <button class="mi" data-pact="hive">${ic('hive')}Hivewire · all sessions</button>
    ${allSessions().length ? '<div class="mlabel">Sessions</div>' : ''}
    ${allSessions().slice(0, 12).map(s => `<button class="mi" data-pact="sess" data-host="${esc(s.host)}" data-id="${esc(s.id)}"><span class="sdot ${s.ui}"></span>${esc(s.name)}<small>${esc(hostOf(s.host)?.name ?? '')}</small></button>`).join('')}
    <div class="msep"></div><button class="mi" data-pact="new">${ic('plus')}New session…</button>`;
  openPop(btn, html, 'right', async b => {
    const a = b.dataset.pact;
    if (a === 'dir') {
      // update in place: redrawing the menu would detach the clicked button, and the page's
      // click handler would then take the click as one outside the menu and close it
      splitDir = b.dataset.d as 'row' | 'col' | 'tab';
      for (const x of $$<HTMLElement>('[data-pact="dir"]', $('#pop')!)) x.classList.toggle('on', x.dataset.d === splitDir);
      return;
    }
    closePop();
    if (a === 'new') return newSession();
    if (a === 'hive-this' && sess) return splitLeaf(lid, splitDir, { k: 'hive', host: sess.host, id: sess.id });
    if (a === 'hive') return splitLeaf(lid, splitDir, { k: 'hive' });
    if (a === 'pad') return splitLeaf(lid, splitDir, { k: 'pad' });
    if (a === 'files') return splitLeaf(lid, splitDir, { k: 'files', host, path: sess?.host === host ? sess.cwd : undefined });
    if (a === 'browser') return splitLeaf(lid, splitDir, newBrowser(host));
    if (a === 'sess') return splitLeaf(lid, splitDir, { k: 'session', host: b.dataset.host!, id: b.dataset.id! });
    if (a === 'term') {
      const t = await openShell(host, sess?.cwd);
      if (t) splitLeaf(lid, splitDir, { k: 'term', id: t.id });
    }
  });
}
function sessionMenu(btn: Element, host: string, id: string) {
  const s = findSession(host, id);
  if (!s) return;
  openPop(btn, `
    <button class="mi" data-pact="open">${ic('session')}Open here</button>
    <button class="mi" data-pact="side">${ic('right')}Open to the side</button>
    <button class="mi" data-pact="hive"><span style="color:var(--hive)">${ic('hive')}</span>Hivewire for this session</button>
    <button class="mi" data-pact="term">${ic('term')}Terminal in ${esc(base(s.cwd))}</button>
    ${!s.harness && !s.rc && s.ui !== 'offline' ? `<button class="mi" data-pact="rc">${ic('rc')}Turn on Remote Control</button>` : ''}
    ${convOf(s) ? `<button class="mi" data-pact="pin">${PIN_SVG}${pinOf(s) ? 'Unpin' : 'Pin to the top'}</button>` : ''}
    ${s.kind === 'background' ? `<div class="msep"></div>
    ${s.running ? `<button class="mi" data-pact="stop">${ic('stop')}Stop<small>claude stop</small></button>` : `<button class="mi" data-pact="respawn">${ic('refresh')}Respawn<small>claude respawn</small></button>`}
    ${s.running ? '' : `<button class="mi danger" data-pact="rm">${ic('x')}Remove<small>claude rm</small></button>`}` : ''}`, 'left', async b => {
    closePop();
    const a = b.dataset.pact;
    if (a === 'open') showIn({ k: 'session', host, id });
    if (a === 'side') showIn({ k: 'session', host, id }, 'right');
    if (a === 'hive') splitLeaf(focus, 'row', { k: 'hive', host, id });
    if (a === 'term') { const t = await openShell(host, s.cwd); if (t) splitLeaf(focus, 'col', { k: 'term', id: t.id }); }
    if (a === 'stop' || a === 'respawn' || a === 'rm') sessionAction(host, s.id, a);
    if (a === 'rc') void turnOnRC(host, s.id);
    if (a === 'pin') togglePin(host, { id: convOf(s), tool: (s.harness || 'claude') as Pin['tool'], name: s.name, cwd: s.cwd });
  });
}
/** Turn Remote Control on for a session: typed into its terminal when swarmroom already holds it,
 *  otherwise by resuming the session in swarmroom with Remote Control on (also for one that is stopped). */
async function turnOnRC(host: string, id: string) {
  const s = findSession(host, id);
  if (!s || s.harness || s.rc) return;
  try {
    if (s.held && s.running) {
      await api.remoteControl(host, s.sessionId);
      toast(`Remote Control is turning on for ${esc(s.name)}`);
      poll();
      return;
    }
    if (s.running && s.kind !== 'background' && !confirm(`Turn on Remote Control for "${s.name}"?\n\nIt is open in another terminal. swarmroom closes it there and resumes the same conversation here with Remote Control on.`)) return;
    rcWanted.add(takeKey(s.host, s.sessionId));
    wantTake.add(wsKeyOf(s));
    showIn({ k: 'session', host, id: s.sessionId });
    setTimeout(driveTakeovers);
  } catch (e) { toast(errMsg(e), 'err'); }
}
function hostMenu(btn: Element, id: string) {
  const h = hostOf(id);
  if (!h) return;
  openPop(btn, `
    <button class="mi" data-pact="new">${ic('plus')}New session on ${esc(h.name)}</button>
    <button class="mi" data-pact="term">${ic('term')}Terminal on ${esc(h.name)}</button>
    ${h.local ? '' : `<div class="msep"></div><button class="mi danger" data-pact="rm">${ic('x')}Remove host</button>`}`, 'left', async b => {
    closePop();
    const a = b.dataset.pact;
    if (a === 'new') newSession('', id);
    if (a === 'term') { const t = await openShell(id); if (t) splitLeaf(focus, 'col', { k: 'term', id: t.id }); }
    if (a === 'rm') { await api.delHost(id).catch(e => toast(errMsg(e), 'err')); poll(); }
  });
}

// ================= actions =================
async function openShell(host: string, cwd?: string): Promise<TermInfo | null> {
  try {
    const t = await api.newTerm({ host, kind: 'shell', cwd, cols: 120, rows: 32 });
    S?.terms.push(t);
    return t;
  } catch (e) { toast('Could not open a terminal: ' + errMsg(e), 'err'); return null; }
}
/** Sessions with a stop, respawn or remove under way ("host|id"): `claude respawn` can take a
 *  minute, so the session's pane says so instead of looking like nothing happened. */
const acting = new Map<string, { verb: string; at: number }>();
const actKey = (host: string, id: string) => host + '|' + id;
function actingOn(s: Session | null) {
  if (!s) return undefined;
  const a = acting.get(actKey(s.host, s.id));
  // a respawn is over once the session runs again (or after 3 minutes, whatever happened)
  if (a && ((a.verb === 'respawn' && s.running) || Date.now() - a.at > 180_000)) { acting.delete(actKey(s.host, s.id)); return undefined; }
  return a;
}
async function sessionAction(host: string, id: string, verb: 'stop' | 'respawn' | 'rm') {
  const k = actKey(host, id);
  if (acting.has(k)) return;
  const name = esc(findSession(host, id)?.name ?? id);
  acting.set(k, { verb, at: Date.now() });
  renderSide(); refreshPanes();
  toast({ stop: `Stopping ${name}…`, respawn: `Respawning ${name}… this can take a minute`, rm: `Removing ${name}…` }[verb]);
  try {
    await api.action(host, id, verb);
    toast({ stop: 'Stopped', respawn: 'Respawned', rm: 'Removed' }[verb] + ' ' + name);
    if (verb === 'respawn') acting.set(k, { verb, at: Date.now() }); // until it shows as running
    else acting.delete(k);
  } catch (e) { acting.delete(k); toast(errMsg(e), 'err'); }
  await poll();
  renderSide(); refreshPanes();
}

// ================= modals =================
function openVeil(html: string) { const v = $('#veil')!; v.innerHTML = html; v.classList.add('show'); }
const closeVeil = () => { const v = $('#veil')!; v.classList.remove('show'); v.innerHTML = ''; };

/** The tools that have Remote Control of their own, which a new session can start with. */
const RC_TOOLS = ['claude', 'agy'];
function newSession(prompt = '', hostId?: string) {
  const f = focusedSession();
  const hostsList = S?.hosts ?? [];
  let host = hostId || (f && hostOf(f.host)?.reachable ? f.host : 'local');
  let rc = S?.settings.remoteControlDefault ?? true;
  let harness = ls.get('swarmroom.harness') || 'claude';
  const recent = [...new Set(allSessions().filter(s => s.host === host).map(s => s.cwd))].slice(0, 8);
  openVeil(`<div class="modal" role="dialog">
    <header><h2>New session</h2><p>Starts a coding agent on the host you pick. It runs in swarmroom's agent there, so it keeps running when swarmroom or this page closes.</p></header>
    <div class="mb">
      <div class="field"><label>Agent</label><div class="seg harnesspick">${Object.entries(HARNESS).map(([k, v]) => `<button data-hn="${k}" class="${k === harness ? 'on' : ''}">${esc(v)}</button>`).join('')}</div></div>
      <div class="field"><label>Host</label><div class="hostpick">${hostsList.map(h => `<button data-h="${esc(h.id)}" class="${h.id === host ? 'on' : ''}" ${h.reachable ? '' : 'disabled'}>${ic(h.local ? 'laptop' : 'server', 'sm')}<b>${esc(h.name)}</b><small>${h.reachable ? (noTools(h) ? 'no coding tools' : h.local ? 'local' : h.latencyMs + ' ms') : 'offline'}</small></button>`).join('')}</div></div>
      <div class="two"><div class="field"><label>Folder</label><input class="input" id="nsDir" value="${esc(f?.cwd || recent[0] || '~')}" spellcheck="false"></div>
      <div class="field"><label>Name</label><input class="input" id="nsName" placeholder="optional"></div></div>
      <div class="two"><div class="field cl-only"><label>Model</label><select class="input" id="nsModel"><option value="">Default</option><option value="opus">Opus</option><option value="sonnet">Sonnet</option><option value="haiku">Haiku</option><option value="fable">Fable</option></select></div>
      <div class="field hn-only"><label>Model</label><input class="input" id="nsHModel" placeholder="Default"></div>
      <div class="field cl-only"><label>Permission mode</label><select class="input" id="nsPerm"><option value="">Default</option><option value="auto">Auto</option><option value="acceptEdits">Accept edits</option><option value="plan">Plan</option><option value="manual">Manual</option></select></div>
      <div class="field agy-only"><label>Mode</label><select class="input" id="nsAMode"><option value="">Default</option><option value="accept-edits">Accept edits</option><option value="auto">Auto</option><option value="plan">Plan</option></select></div></div>
      <div class="toggle rc-ok"><div class="t"><b>${ic('rc', 'sm')} Remote Control</b><small id="nsRcHint"></small></div><button class="sw ${rc ? 'on' : ''}" id="nsRc" aria-label="Remote Control"></button></div>
      <div class="field"><label>First prompt</label><textarea class="input" id="nsPrompt" placeholder="Optional. Paste from Promptpad, or leave empty to start idle.">${esc(prompt)}</textarea>
      <div class="hint cl-only">Runs <code>claude</code> in a terminal held by the host's agent (<code>claude --bg</code> on a host without one).</div>
      <div class="hint hn-only">Runs in a terminal held by the host's agent, which it needs.</div></div>
      <div class="err" id="nsErr"></div>
    </div>
    <footer><span class="sp">Ctrl+Enter to start · Esc to cancel</span><button class="btn ghost" data-close>Cancel</button><button class="btn primary" id="nsGo">${ic('plus', 'sm')} Start session</button></footer></div>`);
  $$<HTMLButtonElement>('#veil .hostpick button').forEach(b => b.onclick = () => {
    if (host === b.dataset.h) return;
    host = b.dataset.h!;
    $$('#veil .hostpick button').forEach(x => x.classList.toggle('on', x === b));
    ($('#nsDir') as HTMLInputElement).value = recentOn(host)[0] || '~';
    fp.reset();
  });
  const recentOn = (h: string) => [...new Set(allSessions().filter(s => s.host === h).map(s => s.cwd))].slice(0, 8);
  const fp = folderPicker($('#nsDir') as HTMLInputElement, () => host, () => recentOn(host));
  $('#nsRc')!.onclick = () => { rc = !rc; $('#nsRc')!.classList.toggle('on', rc); };
  const showHarness = () => {
    $$('#veil .harnesspick button').forEach(x => x.classList.toggle('on', (x as HTMLElement).dataset.hn === harness));
    $$<HTMLElement>('#veil .cl-only').forEach(x => x.hidden = harness !== 'claude');
    $$<HTMLElement>('#veil .hn-only').forEach(x => x.hidden = harness === 'claude');
    $$<HTMLElement>('#veil .agy-only').forEach(x => x.hidden = harness !== 'agy');
    $$<HTMLElement>('#veil .rc-ok').forEach(x => x.hidden = !RC_TOOLS.includes(harness));
    $('#nsRcHint')!.textContent = harness === 'agy' ? 'Reach this session from Antigravity on the web and in its app. Default set in Settings.' : 'Reach this session from claude.ai and the Claude app. Default set in Settings.';
  };
  $$<HTMLButtonElement>('#veil .harnesspick button').forEach(b => b.onclick = () => { harness = b.dataset.hn!; ls.set('swarmroom.harness', harness); showHarness(); });
  showHarness();
  ($('#veil [data-close]') as HTMLElement).onclick = closeVeil;
  const go = async () => {
    const btn = $<HTMLButtonElement>('#nsGo')!;
    btn.disabled = true; btn.innerHTML = '<span class="spinner"></span> Starting…';
    const val = (s: string) => ($(s) as HTMLInputElement).value.trim();
    const cl = harness === 'claude';
    const req = { host, harness, cwd: val('#nsDir').replace(/([^:\\/])[\\/]+$/, '$1'), name: val('#nsName'), model: cl ? val('#nsModel') : val('#nsHModel'), permissionMode: cl ? val('#nsPerm') : harness === 'agy' ? val('#nsAMode') : '', remoteControl: RC_TOOLS.includes(harness) && rc, prompt: val('#nsPrompt') };
    try {
      const r = await api.newSession(req);
      if (r.term) {
        // it runs in swarmroom's agent: show its terminal right away
        heldHint.set(host + '|' + r.id, { term: r.term, at: Date.now() });
        pending.set(host + '|' + r.id, Date.now());
        closeVeil();
        switchTo(host + '|' + r.id);
        toast(`Started ${esc(req.name || HARNESS[harness])} on ${esc(hostOf(host)?.name)}${req.remoteControl ? ' · Remote Control on' : ''}`);
        poll();
        return;
      }
      btn.innerHTML = '<span class="spinner"></span> Waiting for the session…';
      let s: Session | null = null;
      for (let i = 0; i < 30 && !s; i++) { await poll(true); s = findSession(host, r.id); if (!s) await new Promise(res => setTimeout(res, 700)); }
      closeVeil();
      if (s) switchTo(wsKeyOf(s)); else toast('Started; it will appear in the sidebar in a moment');
      toast(`Started ${esc(req.name || r.id)} on ${esc(hostOf(host)?.name)}${rc ? ' · Remote Control on' : ''}`);
      poll();
    } catch (e) {
      if (!$('#nsErr')) return;
      $('#nsErr')!.textContent = (e as Error).message;
      btn.disabled = false; btn.innerHTML = `${ic('plus', 'sm')} Start session`;
    }
  };
  $('#nsGo')!.onclick = go;
  $('#veil .modal')!.addEventListener('keydown', e => { if ((e as KeyboardEvent).key === 'Enter' && (e as KeyboardEvent).ctrlKey) go(); });
  setTimeout(() => ($('#nsName') as HTMLInputElement)?.focus(), 30);
}
async function addHost() {
  const known = new Set((S?.hosts ?? []).map(h => h.ssh));
  openVeil(`<div class="modal"><header><h2>Add SSH host</h2><p>Uses your OpenSSH config and keys, like VS Code Remote-SSH. Nothing is installed on the host; it needs Claude Code on its PATH.</p></header>
    <div class="mb"><div class="field"><label>From ~/.ssh/config</label><div class="sshlist" id="sshl"><label><span class="spinner"></span> Reading…</label></div></div>
    <div class="field"><label>Or connect to</label><input class="input" id="hDest" placeholder="user@host or user@host:port"></div>
    <div id="hLogin"></div>
    <div class="err" id="hErr"></div></div>
    <footer><span class="sp" id="hNote"></span><button class="btn ghost" data-close>Cancel</button><button class="btn primary" id="hgo">${ic('plug', 'sm')} Connect</button></footer></div>`);
  ($('#veil [data-close]') as HTMLElement).onclick = closeVeil;
  try {
    const list = await api.sshConfig();
    $('#sshl')!.innerHTML = list.length ? list.map(n => `<label><input type="radio" name="hh" value="${esc(n)}" ${known.has(n) ? 'disabled' : ''}>${ic('server', 'sm')}<b>${esc(n)}</b><small>${known.has(n) ? 'added' : ''}</small></label>`).join('') : '<label>No hosts in ~/.ssh/config on the swarmroom machine</label>';
  } catch { $('#sshl')!.innerHTML = '<label>Could not read ~/.ssh/config</label>'; }
  let needPw = false;
  $('#hgo')!.onclick = async () => {
    const pick = ($('#veil input[name=hh]:checked') as HTMLInputElement | null)?.value;
    const dest = ($('#hDest') as HTMLInputElement).value.trim() || pick;
    if (!dest) { $('#hErr')!.textContent = 'Pick a host or type one.'; return; }
    await connectHost({ ssh: dest }, needPw, v => { needPw = v; });
  };
}

/** The password part of the add-host and log-in dialogs. */
function loginFields() {
  return `<div class="field"><label>Password</label><input class="input" id="hPw" type="password" autocomplete="current-password"></div>
    <div class="field"><label>Next time</label><div class="sshlist">
      <label><input type="radio" name="hMode" value="key" checked><b>Install a swarmroom key</b><small>recommended: password used once, then key login</small></label>
      <label><input type="radio" name="hMode" value="remember"><b>Remember the password</b><small>saved in swarmroom's settings file</small></label>
      <label><input type="radio" name="hMode" value="session"><b>Just this time</b><small>until swarmroom restarts</small></label>
    </div></div>`;
}

/** Test, then add (or log in to) a host; shows the password fields when the host asks for one. */
async function connectHost(target: { ssh?: string; id?: string }, needPw: boolean, setNeed: (v: boolean) => void) {
  const btn = $<HTMLButtonElement>('#hgo')!;
  const err = $('#hErr')!;
  err.textContent = '';
  btn.disabled = true; btn.innerHTML = '<span class="spinner"></span> Connecting…';
  try {
    if (!needPw) {
      const t = await api.testHost(target);
      if (!t.ok && t.needsLogin) {
        setNeed(true);
        $('#hLogin')!.innerHTML = loginFields();
        $('#hNote')!.textContent = 'The host asked for a password.';
        setTimeout(() => ($('#hPw') as HTMLInputElement)?.focus(), 30);
        return;
      }
      if (!t.ok) { err.textContent = t.error || 'Could not connect'; return; }
      await api.addHost({ ...target });
    } else {
      const password = ($('#hPw') as HTMLInputElement).value;
      const mode = ($('#veil input[name=hMode]:checked') as HTMLInputElement).value;
      if (!password) { err.textContent = 'Enter the password.'; return; }
      btn.innerHTML = `<span class="spinner"></span> ${mode === 'key' ? 'Installing key…' : 'Logging in…'}`;
      await api.addHost({ ...target, password, mode });
    }
    closeVeil();
    toast(target.id ? 'Logged in' : `Added ${esc(target.ssh)} · checking it now`);
    poll();
  } catch (e) {
    err.textContent = (e as Error).message;
  } finally {
    if (btn.isConnected) { btn.disabled = false; btn.innerHTML = `${ic('plug', 'sm')} ${needPw || $('#hPw') ? 'Log in' : 'Connect'}`; }
  }
}

/** Log in to a host that refused swarmroom (no key login set up). */
function loginHost(id: string) {
  const h = hostOf(id);
  if (!h) return;
  openVeil(`<div class="modal"><header><h2>Log in to ${esc(h.name)}</h2><p><code>${esc(h.ssh)}</code> refused key login: ${esc(h.error || '')}</p></header>
    <div class="mb"><div id="hLogin">${loginFields()}</div><div class="err" id="hErr"></div></div>
    <footer><span class="sp" id="hNote"></span><button class="btn ghost" data-close>Cancel</button><button class="btn primary" id="hgo">${ic('login', 'sm')} Log in</button></footer></div>`);
  ($('#veil [data-close]') as HTMLElement).onclick = closeVeil;
  setTimeout(() => ($('#hPw') as HTMLInputElement)?.focus(), 30);
  $('#hgo')!.onclick = () => connectHost({ id }, true, () => {});
}
function settings() {
  const rc = S?.settings.remoteControlDefault ?? true;
  openVeil(`<div class="modal"><header><h2>Settings</h2></header><div class="mb">
    <div class="toggle themes"><div class="t"><b>${ic(theme === 'dark' ? 'moon' : 'sun', 'sm')} Theme</b><small>The top bar's sun/moon switches between the dark and the light theme picked here.</small>
      ${(['dark', 'light'] as Kind[]).map(k => `<div class="throw"><span>${k === 'dark' ? 'Dark' : 'Light'}</span>${THEMES.filter(t => t.kind === k).map(t => `<button class="thpick ${pickedTheme(k).id === t.id ? 'picked' : ''} ${theme === k && pickedTheme(k).id === t.id ? 'on' : ''}" data-th="${t.id}" title="${esc(t.name)}"><i style="${themeSwatch(t)}"></i>${esc(t.name)}</button>`).join('')}</div>`).join('')}</div></div>
    <div class="toggle"><div class="t"><b>${ic('download', 'sm')} Updates</b><small id="stUpdLine">${updateLine()}</small></div>${S?.update?.enabled ? (S.update.ready ? `<button class="btn primary" id="stUpd">Restart to update</button>` : `<button class="btn ghost" id="stUpdCheck">Check now</button>`) : ''}</div>
    <div class="toggle"><div class="t"><b>${ic('laptop', 'sm')} Layout on this device</b><small>Automatic: the phone layout (one pane at a time, a text box for prompts) on a window 767 px wide or less.</small></div>
      <div class="seg" id="stView">${(['auto', 'phone', 'desktop'] as ViewMode[]).map(m => `<button data-vm="${m}" class="${viewMode === m ? 'on' : ''}">${m === 'auto' ? 'Automatic' : m === 'phone' ? 'Phone' : 'Desktop'}</button>`).join('')}</div></div>
    ${canDictate() ? `<div class="toggle"><div class="t"><b>${ic('mic', 'sm')} Dictation language</b><small>For the microphone button on this device. The browser turns speech into text with its own speech service (Google in Chrome, Microsoft in Edge, Apple in Safari).</small></div>
      <select id="stVoice">${VOICE_LANGS.map(([c, n]) => `<option value="${c}"${voiceLang() === c ? ' selected' : ''}>${n}</option>`).join('')}</select></div>
    <div class="toggle"><div class="t"><b>${ic('talk', 'sm')} Talk over replies</b><small>In a voice conversation, speaking while an answer is read stops it. Use with headphones or car audio only: through a speaker the microphone hears the answer and stops it by itself.</small></div><button class="sw ${talkOver() ? 'on' : ''}" id="stTalkOver"></button></div>` : ''}
    <div class="toggle"><div class="t"><b>${ic('rc', 'sm')} Remote Control for new sessions</b><small>Default on. Each new session can still opt out.</small></div><button class="sw ${rc ? 'on' : ''}" id="stRc"></button></div>
    <div class="toggle"><div class="t"><b>${ic('hive', 'sm')} Hivewire</b><small>${S?.hivewire.running ? 'Built in and running.' : esc(S?.hivewire.error || 'Not running.')}</small></div></div>
    <div class="toggle"><div class="t"><b>${ic('pad', 'sm')} Promptpad</b><small>${S?.pad.version ? 'Built in, version ' + esc(S.pad.version) + '. Follows the swarmroom theme.' : esc(S?.pad.error || 'Downloading…')}</small></div></div>
    <div class="toggle"><div class="t"><b>${ic('send', 'sm')} Copy to session runs the prompt</b><small>Default off: the prompt waits in the session until you press Enter. On: it is sent at once.</small></div><button class="sw ${S?.settings.padSendSubmits ? 'on' : ''}" id="stSend"></button></div>
  </div><footer><button class="btn primary" data-close>Done</button></footer></div>`);
  const sv = $<HTMLSelectElement>('#stVoice');
  if (sv) sv.onchange = () => ls.set('swarmroom.voicelang', sv.value);
  const sto = $<HTMLElement>('#stTalkOver');
  if (sto) sto.onclick = () => { const on = !talkOver(); ls.set('swarmroom.talkover', on ? '1' : '0'); sto.classList.toggle('on', on); };
  $('#stView')!.onclick = e => {
    const m = (e.target as HTMLElement).closest<HTMLElement>('[data-vm]')?.dataset.vm as ViewMode | undefined;
    if (!m) return;
    viewMode = m;
    ls.set('swarmroom.view', m);
    for (const b of $$('#stView [data-vm]')) b.classList.toggle('on', b.dataset.vm === m);
    renderAll();
  };
  $('#stRc')!.onclick = async () => {
    const on = !$('#stRc')!.classList.contains('on');
    $('#stRc')!.classList.toggle('on', on);
    await api.settings({ remoteControlDefault: on }).catch(e => toast(errMsg(e), 'err'));
    poll();
  };
  $('#stSend')!.onclick = async () => {
    const on = !$('#stSend')!.classList.contains('on');
    $('#stSend')!.classList.toggle('on', on);
    await api.settings({ padSendSubmits: on }).catch(e => toast(errMsg(e), 'err'));
    poll();
  };
  $('#stUpd')?.addEventListener('click', () => { closeVeil(); void installUpdate(); });
  $('#stUpdCheck')?.addEventListener('click', async () => {
    try { await api.update('check'); } catch (e) { toast(errMsg(e), 'err'); return; }
    $('#stUpdLine')!.textContent = 'Checking…';
    const asked = Date.now();
    // until the check is done: ready, failed, or checked with nothing to download (a download of
    // about 30 MB, scanned by antivirus on Windows, can take a while)
    for (let i = 0; i < 300; i++) {
      await new Promise(r => setTimeout(r, 1000));
      await poll(true);
      if (!$('#stUpdLine')) return;
      const u = S?.update;
      if (u?.downloading) { $('#stUpdLine')!.textContent = updateLine(); continue; }
      if (u?.ready || u?.error || (u?.checked && Date.parse(u.checked) >= asked - 2000)) { settings(); return; }
    }
  });
  $('#veil .themes')!.addEventListener('click', e => {
    const b = (e.target as HTMLElement).closest<HTMLElement>('[data-th]');
    const t = b && byId(b.dataset.th);
    if (!t) return;
    setTheme(t);
    for (const x of $('#veil .themes')!.querySelectorAll<HTMLElement>('[data-th]')) {
      const y = byId(x.dataset.th)!;
      x.classList.toggle('picked', pickedTheme(y.kind).id === y.id);
      x.classList.toggle('on', y.id === t.id);
    }
  });
  ($('#veil [data-close]') as HTMLElement).onclick = closeVeil;
}
/** A small preview of a theme: its side, panel and accent colors. */
function themeSwatch(t: Theme): string {
  const base = t.kind === 'dark' ? { '--side': '#0d1015', '--panel': '#10141a', '--accent': '#8088ff', '--border2': '#2a3240' } : { '--side': '#fafbfc', '--panel': '#ffffff', '--accent': '#5a5fe0', '--border2': '#d6dae2' };
  const v = { ...base, ...t.vars } as Record<string, string>;
  return `background:linear-gradient(90deg,${v['--side']} 0 40%,${v['--panel']} 40% 75%,${v['--accent']} 75%);border-color:${v['--border2']}`;
}
/** What Settings says about swarmroom's own version and updates. */
function updateLine(): string {
  const u = S?.update;
  if (!u) return `Version ${esc(S?.version || '')}.`;
  if (!u.enabled) return `Version ${esc(u.current)}. ${u.note ? esc(u.note) + '.' : u.error ? esc(u.error) + '.' : 'A development build: it does not update itself.'}`;
  if (u.ready) return `Version ${esc(u.current)}. ${esc(u.latest || '')} is downloaded and ready.`;
  if (u.downloading) return `Version ${esc(u.current)}. Downloading ${esc(u.latest || 'the new version')}…`;
  if (u.error) return `Version ${esc(u.current)}. Update check failed: ${esc(u.error)}`;
  if (u.checked && u.latest && u.latest !== u.current) return `Version ${esc(u.current)}. The latest release is ${esc(u.latest)} (checked ${new Date(u.checked).toLocaleString()}).`;
  if (u.checked) return `Version ${esc(u.current)}. Up to date: ${esc(u.latest || u.current)} is the latest release (checked ${new Date(u.checked).toLocaleString()}).`;
  return `Version ${esc(u.current)}. Checks for updates a minute after start, then every hour.`;
}
let updating = false;
/** Install the downloaded update: swarmroom restarts as the new build, and this page reloads once
 *  the new one answers. */
async function installUpdate() {
  if (updating) return;
  const from = S?.version;
  updating = true;
  try { await api.update('install'); } catch (e) { updating = false; toast(errMsg(e), 'err'); return; }
  toast('Restarting swarmroom to update. Sessions keep running…');
  const until = Date.now() + 90000;
  while (Date.now() < until) {
    await new Promise(r => setTimeout(r, 1000));
    try {
      const st = await api.state();
      if (st.version !== from) { location.reload(); return; }
    } catch { /* restarting */ }
  }
  updating = false;
  toast('swarmroom did not come back after the update; start it again', 'err');
}
function palette() {
  interface It { icon: string; t: string; sub: string; run: () => void }
  const ps = focusedSession(); // the session of the focused pane or of this workspace: a terminal there first
  const ph = !ps ? wsHost() : undefined;
  const items: It[] = [
    ...allSessions().map(s => ({ icon: `<span class="sdot ${s.ui}"></span>`, t: s.name, sub: `${hostOf(s.host)?.name} · ${stateText(s)}`, run: () => showIn({ k: 'session', host: s.host, id: s.id }) })),
    { icon: ic('plus'), t: 'New session…', sub: '', run: () => newSession() },
    ...(ps ? [{ icon: ic('term'), t: 'New terminal', sub: `${hostOf(ps.host)?.name ?? ps.host} in ${base(ps.cwd)}`, run: async () => { const t = await openShell(ps.host, ps.cwd); if (t) splitLeaf(focus, 'col', { k: 'term', id: t.id }); } }] : []),
    ...(ph && ph !== 'local' ? [{ icon: ic('term'), t: 'New terminal', sub: hostOf(ph)?.name ?? ph, run: async () => { const t = await openShell(ph); if (t) splitLeaf(focus, 'col', { k: 'term', id: t.id }); } }] : []),
    { icon: ic('term'), t: 'New terminal', sub: 'this computer', run: async () => { const t = await openShell('local'); if (t) splitLeaf(focus, 'col', { k: 'term', id: t.id }); } },
    { icon: ic('right'), t: 'Split right', sub: 'Ctrl \\', run: () => splitLeaf(focus, 'row', { k: 'empty' }) },
    { icon: ic('down'), t: 'Split down', sub: 'Ctrl ⇧ \\', run: () => splitLeaf(focus, 'col', { k: 'empty' }) },
    { icon: `<span style="color:var(--pad)">${ic('pad')}</span>`, t: 'Open Promptpad', sub: 'Alt P', run: () => { full = 'pad'; renderAll(); } },
    ...(S?.hosts ?? []).map(h => ({ icon: ic('globe'), t: `Browser on ${h.name}`, sub: '', run: () => splitLeaf(focus, 'row', newBrowser(h.id)) })),
    ...(S?.hosts ?? []).map(h => ({ icon: ic('folder'), t: `Files on ${h.name}`, sub: h.local ? 'Alt F' : '', run: () => { fullFiles = h.id; full = 'files'; renderAll(); } })),
    { icon: `<span style="color:var(--hive)">${ic('hive')}</span>`, t: 'Open Hivewire', sub: 'Alt H', run: () => { full = 'hive'; renderAll(); } },
    { icon: ic('server'), t: 'Add SSH host…', sub: '', run: addHost },
    { icon: ic('sliders'), t: 'Settings', sub: '', run: settings },
    { icon: ic(theme === 'dark' ? 'sun' : 'moon'), t: 'Toggle light / dark', sub: '', run: toggleTheme },
    ...THEMES.map(t => ({ icon: ic(t.kind === 'dark' ? 'moon' : 'sun'), t: 'Theme: ' + t.name, sub: t.kind, run: () => setTheme(t) })),
  ];
  openVeil(`<div class="palette"><div class="pin">${ic('search')}<input id="pq" placeholder="Search sessions and commands…"></div><div class="plist" id="pl"></div>
    <div class="pfoot"><span>↑↓ navigate</span><span>Enter open</span><span>Esc close</span></div></div>`);
  let hl = 0, shown = items;
  const draw = () => { $('#pl')!.innerHTML = shown.map((x, i) => `<button class="mi ${i === hl ? 'hl' : ''}" data-i="${i}">${x.icon}<span>${esc(x.t)}</span><small>${esc(x.sub)}</small></button>`).join('') || '<div class="mlabel">No matches</div>'; };
  draw();
  const q = $('#pq') as HTMLInputElement;
  q.focus();
  q.oninput = () => { const v = q.value.toLowerCase(); shown = items.filter(x => (x.t + ' ' + x.sub).toLowerCase().includes(v)); hl = 0; draw(); };
  q.onkeydown = e => {
    if (e.key === 'ArrowDown') { hl = Math.min(hl + 1, shown.length - 1); draw(); e.preventDefault(); }
    if (e.key === 'ArrowUp') { hl = Math.max(hl - 1, 0); draw(); e.preventDefault(); }
    if (e.key === 'Enter' && shown[hl]) { closeVeil(); shown[hl].run(); }
  };
  $('#pl')!.onclick = e => { const b = (e.target as HTMLElement).closest<HTMLElement>('[data-i]'); if (b) { closeVeil(); shown[+b.dataset.i!].run(); } };
}
/** Match the browser's own bar to the theme where it reads theme-color (an installed web app, a
 *  phone). swarmroom's own window on Windows has no title bar of its own: the top bar is it. */
function paintTitleBar() {
  const color = getComputedStyle(document.documentElement).getPropertyValue('--side').trim() || (theme === 'light' ? '#fafbfc' : '#0d1015');
  const m = document.querySelector<HTMLMetaElement>('meta[name="theme-color"]');
  if (m) m.content = color;
}
/** The theme last picked for each kind (the top bar toggle switches between the two). */
const pickedTheme = (k: Kind): Theme => byId(ls.get('swarmroom.theme.' + k)) ?? defaultFor(k);
function toggleTheme() { setTheme(pickedTheme(theme === 'dark' ? 'light' : 'dark')); }
function setTheme(t: Theme) {
  theme = t.kind;
  ls.set('swarmroom.theme', t.kind);
  ls.set('swarmroom.theme.' + t.kind, t.id);
  applyTheme(t);
  paintTitleBar();
  for (const b of bodies.values()) b.tv?.setTheme(theme === 'light');
  syncPadTheme();
  for (const f of $$<HTMLIFrameElement>('iframe.appframe')) frameScrollbars(f);
  renderSide(); renderTop();
}

// ================= events =================
document.addEventListener('change', e => {
  const t = e.target as HTMLSelectElement;
  if (!t.matches?.('select.hivehost')) return;
  const host = isRemote(t.value) ? t.value : undefined;
  if (t.dataset.fileshost) { fullFiles = (t as HTMLSelectElement).value; renderAll(); return; }
  if (t.dataset.hivehost === 'full') { fullHive = host ?? ''; renderAll(); return; }
  const l = findLeaf(t.dataset.hivehost!);
  if (l) { l.v = host ? { k: 'hive', host } : { k: 'hive' }; save(); renderAll(); }
});
// On a phone a tap on a session's terminal opens the composer (that terminal keeps the
// on-screen keyboard away; the keyboard button in the bar types into it directly).
document.addEventListener('click', e => {
  if (!isPhone()) return;
  const x = (e.target as HTMLElement).closest('.pane .xt');
  const lid = x?.closest<HTMLElement>('.pane')?.dataset.leaf;
  if (!lid) return;
  const tv = tvOf(lid);
  if (Date.now() - lastDrag < 400) return; // the end of a scroll, not a tap
  if (findLeaf(lid)?.v.k === 'session' && tv && !rawKb.has(tv) && !tv.term.hasSelection()) compose(lid);
}, true);
document.addEventListener('input', e => {
  const i = e.target as HTMLInputElement;
  if (!i.classList?.contains('olderq')) return;
  olderOf(i.dataset.host!).q = i.value;
  renderSide();
});
// Right-click a tab (or a one-tab pane's title) to rename it. A session's tab shows the
// session's name, so it has none.
document.addEventListener('contextmenu', e => {
  const el = (e.target as HTMLElement).closest<HTMLElement>('.pane .ttl[data-i], .pane .ptab[data-i]');
  if (!el) return;
  const l = findLeaf(el.dataset.leaf!), t = l?.tabs[+el.dataset.i!];
  if (!l || !t || t.v.k === 'session') return;
  e.preventDefault();
  renameTab(el, l, t);
});
function renameTab(anchor: HTMLElement, l: Leaf, t: Tab) {
  const auto = (() => { const d = document.createElement('div'); d.innerHTML = tabLabel(t.v); return d.querySelector('b')?.textContent ?? ''; })();
  openPop(anchor, `<div class="renamebox"><label>Tab name</label><input class="input" id="tabName" maxlength="60" placeholder="${esc(auto)}" value="${esc(t.name ?? auto)}">
    <div class="rnacts">${t.name ? `<button class="btn sm ghost" data-pact="reset">Use “${esc(auto)}”</button>` : ''}<button class="btn sm" data-pact="ok">Rename</button></div></div>`, 'left', b => {
    if (b.dataset.pact === 'reset') set('');
    if (b.dataset.pact === 'ok') set($<HTMLInputElement>('#tabName')!.value);
  });
  const inp = $<HTMLInputElement>('#tabName')!;
  inp.focus(); inp.select();
  inp.onkeydown = ev => {
    if (ev.key === 'Enter') { ev.preventDefault(); set(inp.value); }
    if (ev.key === 'Escape') { ev.preventDefault(); ev.stopPropagation(); closePop(); }
  };
  function set(v: string) {
    v = v.trim();
    if (v && v !== auto) t.name = v; else delete t.name;
    closePop();
    save();
    renderStage();
  }
}
// A press in a pane makes it the focused one. On the press, not the click: a terminal that redraws
// the row under the pointer between press and release (a harness's spinner or status line, its
// answer to a mouse report, a resize) leaves the browser no element to send the click to.
document.addEventListener('pointerdown', e => {
  const target = e.target as HTMLElement;
  // in the swarm view, a press in another cell makes its workspace the current one
  const cell = swarm ? target.closest<HTMLElement>('#stage .wsbox')?.dataset.ws : undefined;
  if (cell && cell !== current) { stash(); load(cell); renderAll(); }
  const pane = target.closest<HTMLElement>('.pane');
  if (pane?.dataset.leaf && !target.closest('[data-act="close"]')) setFocus(pane.dataset.leaf);
}, true);
document.addEventListener('click', async e => {
  const target = e.target as HTMLElement;
  if (!target.closest('#pop') && !target.closest('[data-act="splitmenu"],[data-act="smenu"],[data-act="pinmenu"],[data-act="hmenu"],[data-act="olderpick"]')) closePop();
  if (target.id === 'veil') return closeVeil();
  const pane = target.closest<HTMLElement>('.pane');
  if (pane && !target.closest('[data-act="close"]')) setFocus(pane.dataset.leaf!); // a keyboard or scripted click
  const t = target.closest<HTMLElement>('[data-act]');
  if (!t) return;
  const a = t.dataset.act!, id = t.dataset.id!, host = t.dataset.host!;
  if (t.tagName === 'A') e.preventDefault();
  if (t.closest('#side') && !['drawer', 'togglehost', 'smenu', 'pinmenu', 'hmenu', 'theme', 'older', 'olderrefresh', 'olderpick'].includes(a)) document.body.classList.remove('drawer');
  switch (a) {
    case 'open': if (target.closest('[data-act="side"],[data-act="smenu"],[data-act="rcon"]')) return; showIn({ k: 'session', host, id }); break;
    case 'side': e.stopPropagation(); showIn({ k: 'session', host, id }, 'right'); break;
    case 'smenu': e.stopPropagation(); sessionMenu(t, host, id); break;
    case 'pinmenu': e.stopPropagation(); pinMenu(t, host, id); break;
    case 'pinresume': { const p = pins.find(x => x.host === host && x.id === id); if (p) void resumeOlder(host, { ...p }); break; }
    case 'rcon': e.stopPropagation(); void turnOnRC(host, id); break;
    case 'hmenu': e.stopPropagation(); hostMenu(t, id); break;
    case 'home': switchTo('home'); break;
    case 'voice': if (!document.querySelector('.composer')) compose(t.dataset.leaf!, true); break;
    case 'talk': { const x = talks.get(t.dataset.leaf!); if (x) x.talk.tap(); else startTalk(t.dataset.leaf!); break; }
    case 'older': {
      if (target.closest('[data-act="olderrefresh"]')) break;
      const o = olderOf(t.dataset.host!);
      o.open = !o.open;
      if (o.open && !o.loading && Date.now() - o.at > 30000) void loadOlder(t.dataset.host!); else renderSide();
      break;
    }
    case 'olderrefresh': e.stopPropagation(); void loadOlder(t.dataset.host!); break;
    case 'olderpick': olderMenu(t, t.dataset.host!, t.dataset.id!); break;
    case 'sidecollapse': sideCollapsed = !sideCollapsed; ls.set('swarmroom.sidecollapsed', sideCollapsed ? '1' : '0'); hideTip(); renderSide(); break;
    case 'phonepane': focus = t.dataset.leaf!; renderAll(); break;
    case 'key': tvOf(t.dataset.leaf!)?.keys(KEYS.find(x => x[0] === t.dataset.k)![2]); break;
    case 'compose': compose(t.dataset.leaf!); break;
    case 'rawkb': {
      const tv = tvOf(t.dataset.leaf!);
      if (!tv) break;
      rawKb.add(tv);
      tv.keyboard = true;
      tv.focus();
      // back to the composer once the keyboard is put away
      tv.term.textarea?.addEventListener('blur', () => { rawKb.delete(tv); refreshPanes(); }, { once: true });
      break;
    }
    case 'win': void winOp(t.dataset.op!); break;
    case 'togglehost': {
      if (target.closest('[data-act="newsession"],[data-act="hmenu"],[data-act="hostlogin"]')) return;
      if (closedHosts.has(id)) closedHosts.delete(id); else closedHosts.add(id);
      ls.set('swarmroom.closedHosts', JSON.stringify([...closedHosts])); renderSide(); break;
    }
    case 'newsession': e.stopPropagation(); newSession('', host); break;
    case 'newterm': { const f = focusedSession(); const tt = await openShell(f?.host ?? wsHost() ?? 'local', f?.cwd); if (tt) splitLeaf(focus, 'col', { k: 'term', id: tt.id }); break; }
    case 'cwdterm': { const s = findSession(host, id); const tt = await openShell(host, s?.cwd); if (tt) splitLeaf(focus, 'col', { k: 'term', id: tt.id }); break; }
    case 'loginterm': { const tt = await openShell(host); if (tt) { splitLeaf(focus, 'col', { k: 'term', id: tt.id }); toast('Run: claude auth login'); } break; }
    case 'hivefor': splitLeaf(focus, 'row', { k: 'hive', host, id }); break;
    case 'addhost': addHost(); break;
    case 'hostlogin': e.stopPropagation(); loginHost(id); break;
    case 'settings': settings(); break;
    case 'palette': palette(); break;
    case 'theme': toggleTheme(); break;
    case 'update': void installUpdate(); break;
    case 'drawer': document.body.classList.toggle('drawer'); break;
    case 'swarm': if (swarm) { swarm = null; renderAll(); } else openSwarm(); break;
    case 'full': swarm = null; full = full === t.dataset.app ? null : (t.dataset.app as 'pad' | 'hive' | 'files'); if (full === 'files' && host) fullFiles = host; renderAll(); break;
    case 'exitfull': full = null; renderAll(); break;
    case 'pinfull': { const k = full!; full = null; if (k === 'files') { splitLeaf(focus, 'row', { k: 'files', host: fullFiles }); break; } splitLeaf(focus, 'row', k === 'pad' ? { k: 'pad' } : isRemote(fullHive) ? { k: 'hive', host: fullHive } : { k: 'hive' }); break; }
    case 'splitmenu': splitMenu(t, t.dataset.leaf!); break;
    case 'split': splitLeaf(t.dataset.leaf!, t.dataset.dir as 'row' | 'col' | 'tab', { k: 'empty' }); break;
    case 'tab': if (!target.closest('[data-act="closetab"]')) showTab(t.dataset.leaf!, +t.dataset.i!); break;
    case 'closetab': e.stopPropagation(); closeTab(t.dataset.leaf!, +t.dataset.i!); break;
    case 'tabmore': e.stopPropagation(); tabMenu(t, t.dataset.leaf!); break;
    case 'max': maxed = maxed ? null : t.dataset.leaf!; focus = t.dataset.leaf!; renderAll(); break;
    case 'close': closeLeaf(t.dataset.leaf!); break;
    case 'hiveside': {
      const s = focusedSession();
      const v: View = s ? { k: 'hive', host: s.host, id: s.id } : { k: 'hive' };
      const ex = leaves().find(l => sameView(l.v, v));
      if (ex) { focus = ex.id; renderAll(); } else splitLeaf(focus, 'row', v);
      break;
    }
    case 'files': fullFiles = host || 'local'; full = 'files'; renderAll(); break;
    case 'padside': { const ex = leaves().find(l => l.v.k === 'pad'); if (ex) { focus = ex.id; renderAll(); } else splitLeaf(focus, 'row', { k: 'pad' }); break; }
    case 'fill': {
      const l = findLeaf(t.dataset.leaf!)!;
      const k = t.dataset.k;
      const from = l.v.k === 'empty' ? l.v.from : undefined;
      // in a session's workspace a terminal or file browser starts in that session's folder
      const s = (from ? findSession(from.host, from.id) : null) ?? wsSession();
      if (k === 'term') {
        const tt = await openShell(s?.host ?? wsHost() ?? 'local', s?.cwd);
        if (!tt) return;
        l.v = { k: 'term', id: tt.id };
      } else if (k === 'pad') l.v = { k: 'pad' };
      else if (k === 'files') { const fh = host || 'local'; l.v = { k: 'files', host: fh, path: s?.host === fh ? s.cwd : undefined }; }
      else if (k === 'browser') l.v = newBrowser(host || 'local');
      else l.v = host && id ? { k: 'hive', host, id } : { k: 'hive' };
      focus = l.id; renderAll(); focusBody(l.id); break;
    }
    case 'fillsess': { const l = findLeaf(t.dataset.leaf!)!; { const s = findSession(host, id); if (s) wantTake.add(wsKeyOf(s)); l.v = { k: 'session', host, id: s?.sessionId ?? id }; setTimeout(driveTakeovers); } focus = l.id; renderAll(); focusBody(l.id); break; }
    case 'emptyhere': { const l = findLeaf(t.dataset.leaf!)!; l.v = { k: 'empty' }; renderAll(); break; }
    case 'reattach': { const l = findLeaf(t.dataset.leaf!); if (l) { bodies.get(l.tid)?.dispose(); bodies.delete(l.tid); renderStage(); } break; }
    case 'take': { const l = findLeaf(t.dataset.leaf!); if (l?.v.k === 'session') { const s = findSession(l.v.host, l.v.id); if (s) takeOver(s); } break; }
    case 'takenow': { const l = findLeaf(t.dataset.leaf!); if (l?.v.k === 'session') { const s = findSession(l.v.host, l.v.id); if (s) takeOver(s, true); } break; }
    case 'canceltake': takeovers.delete(takeKey(host, id)); refreshPanes(); break;
    case 'sact': sessionAction(host, id, t.dataset.verb as 'stop' | 'respawn' | 'rm'); break;
  }
});
const isAppKey = (e: KeyboardEvent) =>
  (e.ctrlKey && e.shiftKey && e.key.toLowerCase() === 'k') ||
  (e.ctrlKey && (e.key === '\\' || e.key === '|' || e.code === 'Backslash')) ||
  (e.altKey && !e.ctrlKey && (e.code === 'KeyP' || e.code === 'KeyH' || e.code === 'KeyF' || e.code === 'KeyS'));
setAppKeys(e => e.type === 'keydown' && isAppKey(e));
document.addEventListener('keydown', e => {
  if (isAppKey(e)) {
    e.preventDefault();
    if (e.key.toLowerCase() === 'k') return palette();
    if (e.code === 'KeyS') { if (swarm) { swarm = null; return renderAll(); } return openSwarm(); }
    if (e.code === 'KeyP') { swarm = null; full = full === 'pad' ? null : 'pad'; return renderAll(); }
    if (e.code === 'KeyH') { swarm = null; full = full === 'hive' ? null : 'hive'; return renderAll(); }
    if (e.code === 'KeyF') { swarm = null; full = full === 'files' ? null : 'files'; return renderAll(); }
    return splitLeaf(focus, e.shiftKey ? 'col' : 'row', { k: 'empty' });
  }
  if (e.key === 'Escape') {
    if ($('#veil')!.classList.contains('show')) closeVeil();
    else if ($('#pop')!.classList.contains('show')) closePop();
    else if (full && !(e.target as HTMLElement).closest('.xt')) { full = null; renderAll(); }
  }
});
document.addEventListener('mousedown', e => {
  const g = (e.target as HTMLElement).closest<HTMLElement>('[data-gutter]');
  if (!g) return;
  e.preventDefault();
  const find = (n: Node): Split | null => n.t !== 'split' ? null : n.id === g.dataset.gutter ? n : find(n.a) || find(n.b);
  const node = find(layout);
  if (!node) return;
  const box = g.parentElement!, r = box.getBoundingClientRect(), row = node.dir === 'row';
  const [ca, , cb] = [...box.children] as HTMLElement[];
  g.classList.add('drag');
  document.body.classList.add('dragging');
  const move = (ev: MouseEvent) => {
    let x = row ? (ev.clientX - r.left) / r.width : (ev.clientY - r.top) / r.height;
    x = Math.max(0.12, Math.min(0.88, x));
    node.ratio = x; ca.style.flex = `${x} 1 0`; cb.style.flex = `${1 - x} 1 0`;
  };
  const up = () => { g.classList.remove('drag'); document.body.classList.remove('dragging'); removeEventListener('mousemove', move); removeEventListener('mouseup', up); save(); };
  addEventListener('mousemove', move); addEventListener('mouseup', up);
});

// ================= polling =================
/** Start takeovers the user asked for, and finish the ones waiting for a turn to end. */
function driveTakeovers() {
  for (const l of leaves()) {
    if (l.v.k !== 'session') continue;
    const s = findSession(l.v.host, l.v.id);
    if (!s || s.kind === 'background' || s.held || !s.running || s.ui === 'loggedout' || s.ui === 'offline') continue;
    const k = takeKey(s.host, s.sessionId);
    const t = takeovers.get(k);
    const asked = wantTake.has(wsKeyOf(s));
    if ((asked && !t) || (t?.state === 'waiting' && s.status !== 'busy')) {
      wantTake.delete(wsKeyOf(s));
      takeOver(s);
    }
  }
}
let polling = false;
// how long a respawn has been going, in its pane
setInterval(() => { for (const e of $$<HTMLElement>('.actsecs')) e.textContent = `(${Math.round((Date.now() - +e.dataset.since!) / 1000)} s)`; }, 1000);
// This page's own script; swarmroom reports the one it serves now (State.ui). They differ when
// swarmroom was updated while this page stayed open (an installed app's window lives for days):
// load the new page, at most once a minute so a mismatch that does not go away cannot loop.
const myBuild = new URL(import.meta.url).pathname.split('/').pop() ?? '';
function reloadIfStale() {
  if (!S?.ui || !myBuild.startsWith('index-') || S.ui === myBuild) return;
  if (document.querySelector('.composer')) return; // not while a message is being written
  const last = Number(sessionStorage.getItem('swarmroom.reloaded') || 0);
  if (Date.now() - last < 60000) return;
  sessionStorage.setItem('swarmroom.reloaded', String(Date.now()));
  location.reload();
}
async function poll(force = false) {
  if (polling && !force) return;
  polling = true;
  try {
    const first = !S;
    S = await api.state();
    reloadIfStale();
    for (const [k, t] of pending) if (Date.now() - t > 60000 || findSession(k.split('|')[0], k.split('|')[1])) pending.delete(k);
    if (first) {
      // first visit on this device: open the most interesting session instead of an empty pane
      if (current === 'home' && Object.keys(workspaces).length <= 1 && layout.t === 'leaf' && layout.v.k === 'empty') {
        const s = allSessions().find(x => x.kind === 'background' && x.running);
        if (s) { stash(); load(wsKeyOf(s)); }
      }
      renderAll();
      endUnshownTerms();
    } else {
      reviveEnded();
      renderSide(); renderTop(); renderStatus();
      if (updateSwarm()) renderStage(); else refreshPanes();
    }
    driveTakeovers();
  } catch (e) { console.error('poll', e); /* keep the last state; the status bar shows hosts */ }
  finally { polling = false; }
}

window.addEventListener('swarmroom:copied', e => toast(`Copied ${(e as CustomEvent<number>).detail} character${(e as CustomEvent<number>).detail === 1 ? '' : 's'}`));

/** Terminals live in pane tabs; one that no tab shows (its pane closed before terminals ended with
 *  it, or a pane that was never saved) would run unseen forever. End those, once, when the layout
 *  has just been loaded fresh. Only ones older than two minutes: a terminal just opened on another
 *  device may not be in the stored layout yet. */
function endUnshownTerms() {
  const shown = new Set(allLeaves().flatMap(l => l.tabs.map(t => t.v)).filter(v => v.k === 'term').map(v => (v as { id: string }).id));
  for (const t of S?.terms ?? []) {
    if (t.kind !== 'shell' || !t.mine || shown.has(t.id)) continue; // another swarmroom's terminal: its layouts, not ours
    const at = Date.parse(t.started);
    if (!(Date.now() - at >= 120000)) continue; // unknown or recent: leave it
    void api.killTerm(t.id).catch(() => {});
  }
}

applyTheme(pickedTheme(theme));
paintTitleBar();
loadUI().then(() => { renderAll(); poll(); setInterval(poll, 2000); });
