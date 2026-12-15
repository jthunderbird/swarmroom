// Dictation with the browser's own speech recognition (Web Speech API): Chrome and Edge send
// the audio to their maker's speech service, Safari to Apple's. Words arrive as you speak.
//
// Two quirks are handled here:
// - Recognition ends by itself after some silence (on Android after a few seconds) even in
//   continuous mode: while dictation is on, it is started again and the pieces are joined.
// - Android Chrome repeats itself in continuous mode: each final result can hold the whole
//   phrase so far ("hello", "hello world", ...). A result that starts with the text before it
//   replaces that text instead of adding to it.

/* eslint-disable @typescript-eslint/no-explicit-any */
type Rec = any;

const Ctor: (new () => Rec) | undefined = (window as any).SpeechRecognition ?? (window as any).webkitSpeechRecognition;

/** Whether this browser can dictate here (it has recognition, and the page may use the microphone). */
export const canDictate = () => !!Ctor && window.isSecureContext;

/** Joins the results of one recognition run, dropping Android's cumulative repeats. */
export function joinResults(parts: string[]): string {
  let out = '';
  for (const raw of parts) {
    const p = raw.trim();
    if (!p) continue;
    const o = out.trim().toLowerCase();
    if (o && p.toLowerCase().startsWith(o)) out = p; // the same phrase, grown
    else if (o && o.endsWith(p.toLowerCase())) continue; // a repeat of the end
    else out = out ? out + ' ' + p : p;
  }
  return out;
}

/** Puts two pieces of dictated text together with one space. */
export const glue = (a: string, b: string) => (!a ? b : !b ? a : a.replace(/\s+$/, '') + ' ' + b.replace(/^\s+/, ''));

export type DictationError = 'denied' | 'no-mic' | 'network' | 'unsupported' | 'other';

export const errorText: Record<DictationError, string> = {
  denied: 'The microphone is blocked for this page. Allow it in the browser\'s site settings (the icon left of the address), then try again.',
  'no-mic': 'No microphone was found.',
  network: 'The browser\'s speech service could not be reached. It needs an internet connection, and Chrome, Edge or Safari (plain Chromium has no speech service).',
  unsupported: 'This browser has no speech recognition. Chrome, Edge and Safari do.',
  other: 'Dictation stopped with an error.',
};

export class Dictation {
  /** Text heard so far (final), and the words still being recognized. */
  onText: (final: string, interim: string) => void = () => {};
  onState: (listening: boolean) => void = () => {};
  onError: (e: DictationError, detail: string) => void = () => {};

  private rec: Rec | null = null;
  private on = false;
  private done = '';      // final text of earlier runs
  private run = '';       // final text of this run
  private interim = '';
  private settle: (() => void) | null = null;
  private failed = false;
  private restarts = 0;

  constructor(private lang = '') {}

  get listening() { return this.on; }
  get text() { return glue(this.done, this.run); }

  start() {
    if (this.on) return;
    if (!canDictate()) { this.onError('unsupported', ''); return; }
    this.on = true;
    this.failed = false;
    this.restarts = 0;
    this.begin();
    this.onState(true);
  }

  private begin() {
    const r: Rec = new Ctor!();
    this.rec = r;
    r.continuous = true;
    r.interimResults = true;
    if (this.lang) r.lang = this.lang;
    r.onresult = (e: any) => {
      const finals: string[] = [];
      let interim = '';
      for (let i = 0; i < e.results.length; i++) {
        const t = e.results[i][0]?.transcript ?? '';
        if (e.results[i].isFinal) finals.push(t); else interim += t;
      }
      this.run = joinResults(finals);
      this.interim = interim.trim();
      this.restarts = 0; // it hears us: a later end is a pause, not a failure
      this.onText(this.text, this.interim);
    };
    r.onerror = (e: any) => {
      const code = String(e.error || '');
      if (code === 'no-speech' || code === 'aborted') return; // silence: onend starts again
      this.failed = true;
      const kind: DictationError = code === 'not-allowed' || code === 'service-not-allowed' ? 'denied'
        : code === 'audio-capture' ? 'no-mic' : code === 'network' ? 'network' : 'other';
      this.onError(kind, code);
    };
    r.onend = () => {
      // keep what this run heard, including words that never became final
      this.done = glue(this.done, glue(this.run, this.interim));
      this.run = ''; this.interim = '';
      this.rec = null;
      if (this.on && !this.failed && this.restarts++ < 20) {
        try { this.begin(); return; } catch { /* fall through: stop */ }
      }
      const was = this.on;
      this.on = false;
      this.onText(this.text, '');
      if (was || this.settle) this.onState(false);
      this.settle?.();
      this.settle = null;
    };
    try { r.start(); } catch (err) { this.failed = true; this.on = false; this.onError('other', String(err)); this.onState(false); }
  }

  /** Stops listening; resolves with all the text once the last words are in (at most 1.5 s). */
  stop(): Promise<string> {
    if (!this.on && !this.rec) return Promise.resolve(this.text);
    this.on = false;
    return new Promise(res => {
      const t = setTimeout(() => { this.settle = null; this.rec?.abort?.(); this.onState(false); res(this.text); }, 1500);
      this.settle = () => { clearTimeout(t); res(this.text); };
      try { this.rec?.stop(); } catch { this.settle(); }
    });
  }

  /** Stops at once and forgets the words not yet final (closing without sending). */
  abort() {
    this.on = false;
    this.settle = null;
    try { this.rec?.abort(); } catch { /* already ended */ }
    this.rec = null;
  }
}
