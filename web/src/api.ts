// Client for swarmroom's HTTP API.

export interface Session {
  host: string; id: string; sessionId: string; name: string; cwd: string; branch?: string;
  kind: 'background' | 'interactive' | string; status: string; state: string; waitingFor?: string;
  pid: number; startedAt: number; activity: number; rc: boolean; running: boolean;
  ui: 'working' | 'waiting' | 'idle' | 'stale' | 'failed' | 'loggedout' | 'offline';
  held?: string; // terminal id when swarmroom's agent holds the session
  harness?: 'codex' | 'opencode' | 'omp' | 'agy'; // absent for Claude Code
  background?: 'shell' | 'subagent'; // what keeps an otherwise idle session working
  conversation?: string; // a harness session's own id, once it has one
}
export interface UsageWindow { group?: string; label: string; pct: number; resetsAt: number }
export interface Tool { id: string; name: string; version?: string; signedIn: boolean; plan?: string; windows?: UsageWindow[]; estimated?: boolean; spend?: { label: string; tokens: number; cost: number }[]; ctx?: { id: string; pct: number; at: number }[] }
export interface HostState {
  id: string; name: string; ssh?: string; local: boolean; polled: boolean; auth: string; needsLogin: boolean;
  reachable: boolean; error?: string; errorDetail?: string; noClaude?: boolean; loggedIn: boolean; version?: string; latencyMs: number;
  agent: boolean; // swarmroom's agent there is connected
  agentError?: string; // the agent there stopped answering
  agentPending?: boolean; // swarmroom just started and is still connecting to the agent there
  toolsKnown?: boolean; // the tool list has been read at least once
  tools?: Tool[]; // coding tools installed on the host, with plan usage when there is some
  sessions: Session[];
}
export interface TermInfo { id: string; host: string; kind: 'shell' | 'attach'; session?: string; title: string; cwd?: string; alive: boolean; started: string; viewers: number; mine?: boolean }
export interface State {
  version: string; ui?: string; hosts: HostState[]; terms: TermInfo[];
  hivewire: { running: boolean; error?: string };
  pad: { version?: string; error?: string };
  settings: { remoteControlDefault: boolean; padSendSubmits?: boolean };
  update?: UpdateStatus;
}

/** swarmroom's own updates (release builds only). */
export interface UpdateStatus { current: string; enabled: boolean; latest?: string; ready: boolean; downloading?: boolean; error?: string; checked?: string; note?: string }

async function call<T>(method: string, path: string, body?: unknown): Promise<T> {
  const r = await fetch(path, {
    method,
    headers: body !== undefined ? { 'Content-Type': 'application/json' } : {},
    body: body !== undefined ? JSON.stringify(body) : undefined,
  });
  const j = await r.json().catch(() => ({}));
  if (!r.ok) throw new Error((j as { error?: string }).error || `${r.status} ${r.statusText}`);
  return j as T;
}

export const api = {
  state: () => call<State>('GET', '/api/state'),
  newSession: (b: { host: string; harness?: string; cwd: string; name: string; model: string; permissionMode: string; remoteControl: boolean; prompt: string }) =>
    call<{ id: string; term?: string }>('POST', '/api/sessions', b),
  history: (host: string) => call<{ entries: HistoryEntry[] }>('GET', '/api/history?host=' + encodeURIComponent(host)),
  resumeHistory: (b: { host: string; tool: string; id: string; cwd: string; name: string }) => call<{ id: string; term: string }>('POST', '/api/history/resume', b),
  takeOver: (host: string, sessionId: string, force = false, rc = false) => call<{ id: string; term?: string }>('POST', '/api/sessions/takeover', { host, sessionId, force, rc }),
  reply: (host: string, id: string) => call<{ text: string; key: string }>('GET', `/api/sessions/reply?host=${encodeURIComponent(host)}&id=${encodeURIComponent(id)}`),
  remoteControl: (host: string, sessionId: string) => call('POST', '/api/sessions/rc', { host, sessionId }),
  action: (host: string, id: string, verb: 'stop' | 'respawn' | 'rm') => call('POST', '/api/sessions/action', { host, id, verb }),
  newTerm: (b: { host: string; kind: 'shell' | 'attach'; cwd?: string; session?: string; cols?: number; rows?: number }) =>
    call<TermInfo>('POST', '/api/terms', b),
  killTerm: (id: string) => call('DELETE', '/api/terms?id=' + encodeURIComponent(id)),
  sshConfig: () => call<string[]>('GET', '/api/hosts/ssh-config'),
  testHost: (b: { ssh?: string; id?: string; password?: string }) => call<{ ok: boolean; needsLogin: boolean; error?: string }>('POST', '/api/hosts/test', b),
  addHost: (b: { ssh?: string; id?: string; name?: string; password?: string; mode?: string }) => call<{ id: string }>('POST', '/api/hosts', b),
  delHost: (id: string) => call('DELETE', '/api/hosts?id=' + encodeURIComponent(id)),
  settings: (b: { remoteControlDefault?: boolean; padSendSubmits?: boolean }) => call('PUT', '/api/settings', b),
  update: (action: 'check' | 'install') => call<UpdateStatus>('POST', '/api/update', { action }),
};

/** A conversation a coding tool keeps on a host (older sessions in the sidebar). */
export interface HistoryEntry {
  tool: 'claude' | 'codex' | 'opencode' | 'omp' | 'agy';
  id: string; name: string; cwd: string;
  at: number; // last written, ms
  folderGone?: boolean;
}
