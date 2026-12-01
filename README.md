# swarmroom

One window for all of your Claude Code sessions, on this computer and over SSH. You get real terminals, split panes, [promptpad](https://github.com/jthunderbird/promptpad) for the prompts you haven't sent yet, and [hivewire](https://github.com/jthunderbird/hivewire) for watching every subagent live.

swarmroom doesn't replace Claude Code. It drives the `claude` CLI you already use, so sessions behave exactly as they do in a terminal. Claude Code's own supervisor keeps them running in the background, and they keep running when you close swarmroom.

## What it does

- **Sessions on the left, grouped by host.** Each session shows a status dot (working, needs you, idle, stale, logged out, host offline) and a **Remote Control** pill. The pill shows whether the session is reachable from claude.ai and the Claude app.
- **Real split panes**, like VS Code. Split any pane right or down, split the new panes again, drag the dividers to resize, and maximize one pane. The layout is remembered per browser.
- **Attach to background sessions** in a pane. This runs `claude attach` in a real terminal (xterm.js on a pseudo-terminal, ConPTY on Windows).
- **Terminals** on any host, opened beside a session in the session's own folder.
- **New session dialog.** Pick a host, folder, model, permission mode and first prompt. Remote Control is **on by default** (you can change this in Settings), and each session can opt out.
- **Promptpad** is always one click away, at the top left (Alt+P). It opens full screen or as a split pane next to your sessions. swarmroom downloads the current promptpad web build from its GitHub releases and keeps it up to date.
- **Hivewire** starts with swarmroom and sits right under Promptpad (Alt+H). It opens full screen or as a pane for the session you're in.
- **Remote hosts over SSH** use your normal OpenSSH setup (`~/.ssh/config`, keys, agent), the same way VS Code Remote-SSH does. Nothing is installed on the remote host. It only needs `claude` on its PATH.
- **Phone friendly.** Below 768 px the sidebar becomes a drawer, and splits still work.

## Run it

Download the binary for your platform from [Releases](https://github.com/jthunderbird/swarmroom/releases) and run it:

```sh
./swarmroom
```

swarmroom prints a link with a token and opens it in a chromeless app window (Edge or Chrome `--app`), falling back to your default browser:

```text
swarmroom v0.0.1
  open: http://127.0.0.1:7878/?token=3c5f…
```

| Flag | Default | Meaning |
| --- | --- | --- |
| `--listen` | `127.0.0.1:7878` | Address to serve on. Use `0.0.0.0:7878` to open it from your phone or another machine. |
| `--open` | `true` | Open the app window on start. |
| `--hivewire` | PATH, then next to swarmroom | Path to the hivewire binary. |
| `--no-hivewire` | off | Don't start hivewire. |
| `--config` | `~/.config/swarmroom/config.json` | Settings file: SSH hosts, the Remote Control default and the access token. |

Put `hivewire` next to `swarmroom` (or on your PATH) and it starts automatically. If it can't be found, swarmroom runs without it and the Hivewire button says so.

### Security

Anyone who can reach swarmroom **and** has the token can run commands as you, on every host you added. The token is stored in the config file and required on every request. The cookie is HttpOnly and SameSite=Strict. swarmroom listens only on localhost unless you pass `--listen`. If you expose it beyond your LAN, put it behind HTTPS (for example a reverse proxy) and treat the token like a password.

## How it works

| Need | Source |
| --- | --- |
| Session list and status | `claude agents --json` (running) and `claude agents --json --all` (also finished background sessions) |
| Remote Control on or off | `bridgeSessionId` in `~/.claude/sessions/<pid>.json`. This file is undocumented, so the check could break when Claude Code changes |
| Logged out | `claude auth status` |
| Open a session in a pane | `claude attach <id>` in a pseudo-terminal |
| New session | `claude --bg --name … [--remote-control …] -- "<prompt>"` |
| Stop, respawn, remove | `claude stop`, `claude respawn`, `claude rm` |
| Remote hosts | the same commands over `ssh` (ControlMaster keeps one connection per host on Linux and macOS) |

Interactive sessions you started in another terminal show up with their live status and Remote Control state, but they can't be attached. Type `/bg` in that terminal to hand the session over to the background supervisor, and then you can open it in swarmroom.

Terminals live in the swarmroom process, not the browser, so a reload or a second device picks up where you left off. An attach pane that nobody is watching closes after a few minutes, and the session itself keeps running.

## Build from source

Needs Go 1.26+ and Node 22+.

```sh
make build        # web UI (web/ → internal/server/dist) + single binary ./swarmroom
make test
cd web && npm run dev   # UI dev server, proxying the API to a running swarmroom on :7878
```

Every push to `main` builds Linux, Windows and macOS binaries and publishes a release.

## Status

This is the first working version. What isn't done yet:

- Hivewire shows all agents. The per-session pane passes `?session=<id>`, but hivewire doesn't filter on it yet.
- Hivewire runs on this computer only. Remote hosts don't get their own hivewire tunneled back yet.
- There is no "send this promptpad block to that session" button yet. Copy the prompt in promptpad and paste it into the session.
- Remote Control can't be switched on or off for a session that is already running. In that session, type `/remote-control` instead.
- Android app: later, as a thin client of the same web UI.

## License

Apache-2.0. See [LICENSE](LICENSE) and [NOTICE](NOTICE).
