# Developing swarmroom

How swarmroom works underneath, and how to build it. The user-facing description is in the [README](../README.md).

## How it works

| Need | Source |
| --- | --- |
| Session list and status | `claude agents --json` (running sessions) and `claude agents --json --all` (also finished background ones) |
| Session names | The last `custom-title` (`/rename`, `--name`) or `ai-title` line in the session's transcript, which is the same name `/resume` shows |
| Remote Control on or off | `bridgeSessionId` in `~/.claude/sessions/<pid>.json`. This file is undocumented, so the check could break when Claude Code changes |
| Logged out | `claude auth status` |
| Open a session in a pane | Its terminal in the agent; a background session gets `claude attach <id>` there |
| Open a session started elsewhere | End that process (SIGTERM), then `claude --resume <session id> [--remote-control …]` in the agent. A session dropped to a shell (its session file says `shell`) is not mid-turn and is taken over right away |
| New session | `claude --session-id <new id> --name … [--remote-control …] -- "<prompt>"` in the agent |
| Stop, respawn, remove | `claude stop`, `claude respawn`, `claude rm` |
| Codex, OpenCode and omp sessions | Processes named `codex`, `opencode` or `omp` that have a terminal (Linux `/proc`, through the host's agent). Each is matched to its conversation by its own resume arguments, or else the newest session in its folder written since it started: `~/.codex/sessions/`, `opencode session list`, `~/.omp/agent/sessions/`. They report no status, so a transcript written in the last few seconds means working. Taking one over ends it (SIGTERM, then SIGKILL after 10 s; OpenCode ignores SIGTERM) and resumes it in the agent |
| Remote hosts | `ssh host ~/.swarmroom/bin/<version>/swarmroom-agent agent stdio`: one connection per host carries the terminals and the status polls. An older agent is upgraded in place when swarmroom connects, and the programs it holds keep running. Agents are compared by release, so a newer agent is never downgraded and two swarmrooms of one release share it as it is |
| The agent | One per user per host, on a unix socket (AF_UNIX on Windows too). It owns each pseudo-terminal (ConPTY on Windows) and keeps a terminal emulator for each, so a new viewer gets the current screen, not a replay. On Windows it runs from a copy in `%LOCALAPPDATA%\swarmroom\bin\`, so swarmroom.exe can still be replaced. Windows can't replace a running program in place, so an agent there that holds sessions keeps its version and is upgraded once it holds none |
| Hivewire | [`github.com/jthunderbird/hivewire/service`](https://github.com/jthunderbird/hivewire), compiled in and served at `/hivewire/`; a remote host's at `/hivewire-at/<host>/`, from its agent |
| Promptpad | The latest promptpad release's single-file web build, compiled in and served at `/promptpad/` |

Terminals live in the agent, not in swarmroom or the browser, so a restart, a reload or a second device picks up where you left off.

## Build from source

You need Go 1.26+ and Node 22+.

```sh
make promptpad    # bundle the latest promptpad release into internal/pad/bundle
make build        # web UI (web/ → internal/server/dist) + single binary ./swarmroom
make test
cd web && npm run dev   # UI dev server, proxying the API to a running swarmroom on :7878
```

Every push to `main` builds Linux, Windows and macOS binaries and publishes a release.


### Files and data

- **Where each tool keeps its data** (read by `internal/usage`, in the host's own agent): Claude Code `~/.claude` (`CLAUDE_CONFIG_DIR`; login in `.credentials.json`, or the macOS keychain), Codex `~/.codex` (`CODEX_HOME`), OpenCode `~/.local/share/opencode` (`XDG_DATA_HOME`, on every OS), omp `~/.omp/agent` (`PI_CODING_AGENT_DIR`).
- **Plan usage:** Codex's `rate_limits` come from its session logs. Claude's are asked from the account usage endpoint with the host's own login (nothing on disk has them); the token never leaves the host.
- **Context use (CTX):** Claude's from the last reply's token counts in the session transcript (window 200,000, or 1,000,000 for a `1m` model or a session past 200,000); Codex's from `token_count` in its session log, which carries the model's window.
- **Web icons:** `web/public/swarmroom.png`, the installed-app icons and the manifest icons are written by `python3 scripts/genicons.py` from `assets/swarmroom-icon.png`, the only logo; run it again when the icon changes.
- **Windows icon:** `rsrc_windows_*.syso` are written by `go run ./scripts/genwinres` from `assets/swarmroom-icon.png`; run it again when the icon changes.

## Build from source

You need Go 1.26+ and Node 22+.

```sh
make promptpad    # bundle the latest promptpad release into internal/pad/bundle
make build        # web UI (web/ → internal/server/dist) + single binary ./swarmroom
make test
cd web && npm run dev   # UI dev server, proxying the API to a running swarmroom on :7878
```

Every push to `main` builds Linux, Windows and macOS binaries and publishes a release.

