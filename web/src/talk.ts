// Voice conversation mode: a hands-free back and forth with one session.
//
//   listen → (about 2 s of quiet) send → wait for the turn to end → read the answer aloud → listen
//
// Speech in is the browser's recognition (voice.ts), speech out its speech synthesis. The turn's
// end comes from the session's status (working, then not); the answer from the conversation the
// tool keeps (GET /api/sessions/reply). When the agent stops to ask permission, the question and
// its options are read off the terminal screen and the spoken answer picks the option with the
// arrow keys and Enter, the way a person would.

import { Dictation, errorText, glue } from './voice';

export type TalkState = 'listening' | 'sending' | 'waiting' | 'speaking' | 'asking' | 'off';

export interface TalkEnv {
  /** The session's status as swarmroom last saw it ('' when it is gone). */
  ui(): string;
  /** Text into the session as a prompt (paste, then Enter). */
  submit(text: string): void;
  /** Raw keys into the session's terminal. */
  keys(s: string): void;
  /** The terminal's visible screen, one string per row (empty when the terminal is gone). */
  screen(): string[];
  /** The latest answer in the conversation. */
  reply(): Promise<{ text: string; key: string }>;
  lang: string;
  /** Keep listening while speaking, so talking interrupts the reply (headphones only). */
  bargeIn: boolean;
  onState(s: TalkState, heard: string): void;
  onError(msg: string): void;
}

const QUIET_MS = 2000;
const STOP_WORDS = /^(stop|end|exit|quit) (the )?(conversation|talking|voice( mode)?)\.?$/i;

/** Text made fit to be heard: code is not read, markdown marks go, links become their words. */
export function speakable(md: string): string {
  return md
    .replace(/```[\s\S]*?(```|$)/g, ' (code skipped) ')
    .replace(/^(\s*)(diff --git|@@ |[+-]{3} ).*$/gm, '')
    .replace(/!\[[^\]]*\]\([^)]*\)/g, '')
    .replace(/\[([^\]]+)\]\([^)]*\)/g, '$1')
    .replace(/https?:\/\/\S+/g, 'a link')
    .replace(/`([^`]+)`/g, '$1')
    .replace(/^\s{0,3}#{1,6}\s+/gm, '')
    .replace(/^\s*[-*+]\s+/gm, '')
    .replace(/^\s*>\s?/gm, '')
    .replace(/^\s*\|?[-:| ]{3,}\|?\s*$/gm, '')
    .replace(/\|/g, ', ')
    .replace(/(\*\*|__|\*|_|~~)(\S[^*_~]*?\S|\S)\1/g, '$2')
    .replace(/\n{2,}/g, '. ')
    .replace(/\s+/g, ' ')
    .replace(/(\s*\.\s*){2,}/g, '. ')
    .replace(/\s+([.,!?])/g, '$1')
    .replace(/([:;])\./g, '$1')
    .trim();
}

/** Pieces short enough for Chrome, which stops reading a long utterance after about 15 s. */
export function chunks(text: string, max = 180): string[] {
  const out: string[] = [];
  for (const s of text.match(/[^.!?]+[.!?]+["')\]]*\s*|[^.!?]+$/g) ?? []) {
    let rest = s.trim();
    while (rest.length > max) {
      const cut = rest.lastIndexOf(' ', max);
      out.push(rest.slice(0, cut > 40 ? cut : max));
      rest = rest.slice(cut > 40 ? cut + 1 : max);
    }
    if (rest) out.push(rest);
  }
  return out;
}

export interface Choice { n: number; label: string }
export interface Question { text: string; options: Choice[]; at: number }

/** Finds a permission question on the screen: the last run of numbered options ("1. Yes",
 *  "❯ 2. No"), and the lines just above it. at is the option the cursor is on (index). */
export function findQuestion(rows: string[]): Question | null {
  const opt = /^[\s│┃|]*([❯›>▶→●]?)\s*(\d)[.)]\s+(.+?)[\s│┃|]*$/;
  let end = -1;
  for (let i = rows.length - 1; i >= 0; i--) if (opt.test(rows[i])) { end = i; break; }
  if (end < 0) return null;
  let start = end;
  while (start > 0 && (opt.test(rows[start - 1]) || !rows[start - 1].trim())) start--;
  const options: Choice[] = [];
  let at = 0;
  for (let i = start; i <= end; i++) {
    const m = rows[i].match(opt);
    if (!m) continue;
    if (m[1]) at = options.length;
    options.push({ n: +m[2], label: m[3].replace(/\s+\(([a-z]|esc|shift\+tab)\)\s*$/i, '').trim() });
  }
  if (options.length < 2) return null;
  // the question and what it is about ("Bash command", the command, "Do you want to proceed?"):
  // up to 6 lines above the options, across single blank lines, up to a rule or a box edge
  const above: string[] = [];
  let blanks = 0;
  for (let i = start - 1; i >= 0 && above.length < 6; i--) {
    const raw = rows[i];
    if (/^[\s─━═╌┄╭╮╰╯┌┐└┘-]{3,}$/.test(raw) && /[─━═╌┄-]{3}/.test(raw)) break;
    const t = raw.replace(/[│┃|╭╮╰╯─━┌┐└┘]+/g, ' ').trim();
    if (!t) { if (above.length && ++blanks > 1) break; continue; }
    blanks = 0;
    above.unshift(t);
  }
  return { text: above.map(t => /[.?!:]$/.test(t) ? t : t + '.').join(' '), options, at };
}

const NUMS: Record<string, number> = { one: 1, first: 1, two: 2, second: 2, to: 2, too: 2, three: 3, third: 3, four: 4, for: 4, fourth: 4, five: 5, fifth: 5 };

/** Which option a spoken answer picks: a number, "yes" (the first option that says yes), "no". */
export function pick(said: string, q: Question): number {
  const s = said.toLowerCase().replace(/[.,!?]/g, ' ').trim();
  const num = s.match(/\b(\d)\b/)?.[1] ?? s.split(/\s+/).map(w => NUMS[w]).find(Boolean);
  if (num) { const i = q.options.findIndex(o => o.n === +num); if (i >= 0) return i; }
  const yes = /^(yes|yeah|yep|sure|ok|okay|approve|allow|do it|go ahead|proceed)\b/.test(s);
  const no = /^(no|nope|deny|don't|do not|stop|cancel|reject)\b/.test(s);
  if (yes) { const i = q.options.findIndex(o => /^yes\b/i.test(o.label)); if (i >= 0) return i; }
  if (no) { const i = q.options.findIndex(o => /^no\b/i.test(o.label)); if (i >= 0) return i; }
  // the words of an option ("don't ask again")
  const i = q.options.findIndex(o => s.length > 3 && o.label.toLowerCase().includes(s));
  return i;
}

export class Talk {
  state: TalkState = 'off';
  private dict: Dictation | null = null;
  private quiet = 0;
  private watch = 0;
  private heard = '';
  private last = { text: '', key: '' };
  private sentAt = 0;
  private sawWork = false;
  private q: Question | null = null;
  private quietAsk = 0; // a question answered: ignore "waiting" until the status catches up
  private lock: { release(): Promise<void> } | null = null;
  private token = 0;
  private done: (() => void) | null = null;

  /** Stops the voice; the say() in progress resolves at once. */
  private hush() {
    this.token++;
    speechSynthesis.cancel();
    const d = this.done;
    this.done = null;
    d?.();
  }

  constructor(private env: TalkEnv) {}

  async start() {
    if (this.state !== 'off') return;
    this.state = 'sending';
    this.env.onState('sending', '');
    void this.keepAwake();
    document.addEventListener('visibilitychange', this.onVis);
    try { this.last = await this.env.reply(); } catch { /* none yet */ }
    if ((this.state as TalkState) === 'off') return;
    this.listen();
  }

  stop() {
    this.token++;
    this.state = 'off';
    clearTimeout(this.quiet);
    clearInterval(this.watch);
    this.dict?.abort();
    this.dict = null;
    this.hush();
    document.removeEventListener('visibilitychange', this.onVis);
    void this.lock?.release().catch(() => {});
    this.lock = null;
    this.env.onState('off', '');
  }

  /** The talk button pressed while on: stop the voice and listen, or send what was heard now. */
  tap() {
    if (this.state === 'speaking') this.hush(); // whoever was speaking goes on to listen
    else if (this.state === 'listening' || this.state === 'asking') void this.finish();
  }

  private onVis = () => { if (document.visibilityState === 'visible' && this.state !== 'off') void this.keepAwake(); };

  private async keepAwake() {
    try {
      const wl = (navigator as unknown as { wakeLock?: { request(t: string): Promise<{ release(): Promise<void> }> } }).wakeLock;
      if (wl && !this.lock) this.lock = await wl.request('screen');
    } catch { /* not allowed here (insecure page, battery saver): the screen may sleep */ }
  }

  private set(s: TalkState) { this.state = s; this.env.onState(s, this.heard); }

  private listen(asking = false) {
    clearTimeout(this.quiet);
    this.heard = '';
    this.set(asking ? 'asking' : 'listening');
    const d = new Dictation(this.env.lang);
    this.dict = d;
    d.onText = (fin, interim) => {
      if (this.dict !== d) return;
      this.heard = glue(fin, interim);
      this.env.onState(this.state, this.heard);
      clearTimeout(this.quiet);
      if (this.heard.trim()) this.quiet = window.setTimeout(() => void this.finish(), QUIET_MS);
    };
    d.onError = (k, detail) => { this.env.onError(errorText[k] + (detail ? ` (${detail})` : '')); this.stop(); };
    d.start();
  }

  private async finish() {
    const d = this.dict;
    if (!d) return;
    clearTimeout(this.quiet);
    this.dict = null;
    const said = (await d.stop()).trim() || this.heard.trim();
    if (this.state === 'off') return;
    if (!said) { this.listen(this.state === 'asking'); return; }
    if (STOP_WORDS.test(said)) { await this.say('Conversation ended.'); this.stop(); return; }
    if (this.state === 'asking' && this.q) { await this.answer(said); return; }
    this.heard = said;
    this.set('sending');
    this.env.submit(said);
    this.sentAt = Date.now();
    this.sawWork = false;
    this.waitTurn();
  }

  private waitTurn() {
    this.set('waiting');
    clearInterval(this.watch);
    let toldWaiting = false;
    this.watch = window.setInterval(async () => {
      const ui = this.env.ui();
      if (!ui) { this.env.onError('The session is gone.'); this.stop(); return; }
      if (ui === 'working') this.sawWork = true;
      if (ui === 'waiting' && Date.now() > this.quietAsk) {
        clearInterval(this.watch);
        const q = findQuestion(this.env.screen());
        if (q) { await this.ask(q); return; }
        if (!toldWaiting) { toldWaiting = true; await this.say('It needs you on the screen.'); }
        this.waitTurn();
        return;
      }
      const idle = ui === 'idle' || ui === 'stale' || ui === 'failed';
      // a turn that ended before swarmroom saw it working: give up waiting for "working" after 20 s
      if (idle && (this.sawWork || Date.now() - this.sentAt > 20000)) {
        clearInterval(this.watch);
        await this.answerTurn();
      }
    }, 1000);
  }

  private async answerTurn() {
    let r = { text: '', key: '' };
    try { r = await this.env.reply(); } catch { /* read failed */ }
    if (this.state === 'off') return;
    if (r.key && r.key !== this.last.key && r.text.trim()) {
      this.last = r;
      await this.say(speakable(r.text) || 'Done.');
    } else await this.say('Done.');
    if ((this.state as TalkState) !== 'off') this.listen();
  }

  private async ask(q: Question) {
    this.q = q;
    const opts = q.options.map(o => `${o.n}: ${o.label}`).join('. ');
    const what = speakable(q.text);
    await this.say(`It needs your OK. ${what}${/[.?!:]$/.test(what) ? '' : '.'} ${opts}. Say yes, no, or a number.`);
    if (this.state !== 'off') this.listen(true);
  }

  private async answer(said: string) {
    const q = this.q!;
    const i = pick(said, q);
    if (i < 0) { await this.say(`Sorry, I heard "${said}". Say yes, no, or a number.`); if (this.state !== 'off') this.listen(true); return; }
    // move from the option the cursor is on to the one picked, then Enter
    const d = i - q.at;
    this.env.keys((d > 0 ? '\x1b[B' : '\x1b[A').repeat(Math.abs(d)) + '\r');
    this.q = null;
    this.quietAsk = Date.now() + 6000;
    await this.say(q.options[i].label);
    if (this.state !== 'off') this.waitTurn();
  }

  /** Reads text aloud, a sentence or so at a time; resolves when done or interrupted. */
  private say(text: string): Promise<void> {
    const my = ++this.token;
    this.set('speaking');
    const parts = chunks(text);
    const voice = pickVoice(this.env.lang);
    let barge: Dictation | null = null;
    if (this.env.bargeIn) {
      barge = new Dictation(this.env.lang);
      barge.onText = (fin) => { if (fin.trim().split(/\s+/).length >= 2 && this.token === my) this.hush(); };
      barge.start();
    }
    return new Promise(res => {
      const end = () => { barge?.abort(); barge = null; if (this.done === end) this.done = null; res(); };
      this.done = end;
      const next = (i: number) => {
        if (this.token !== my) return; // hushed: already resolved
        if (i >= parts.length) { end(); return; }
        const u = new SpeechSynthesisUtterance(parts[i]);
        if (voice) u.voice = voice;
        if (this.env.lang) u.lang = this.env.lang;
        u.rate = 1.05;
        u.onend = () => next(i + 1);
        u.onerror = () => next(i + 1);
        speechSynthesis.speak(u);
      };
      speechSynthesis.cancel();
      next(0);
    });
  }
}

/** A natural voice for the language when the browser has one (Google's in Chrome, the
 *  "Natural"/"Online" ones in Edge). */
function pickVoice(lang: string): SpeechSynthesisVoice | null {
  const vs = speechSynthesis.getVoices();
  const want = (lang || navigator.language || 'en-US').toLowerCase();
  const same = vs.filter(v => v.lang.toLowerCase() === want);
  const near = same.length ? same : vs.filter(v => v.lang.toLowerCase().startsWith(want.slice(0, 2)));
  return near.find(v => /natural|online|google/i.test(v.name)) ?? near.find(v => v.default) ?? near[0] ?? null;
}

export const canTalk = () => 'speechSynthesis' in window;
