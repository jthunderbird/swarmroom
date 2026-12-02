<p align="center"><img src="assets/swarmroom-icon.png" width="120" alt="swarmroom"></p>

# swarmroom

**See every AI coding agent you have running, on every machine you own, in one window, and never lose one again.** swarmroom lists your Claude Code, Codex, OpenCode and omp sessions on this computer and over SSH, shows which are working and which are waiting for you, and opens any of them next to a terminal, your unsent prompts, a live view of their subagents, and a file browser that moves files to and from any host.

![swarmroom: a Claude Code session beside a terminal, the session list with live status on the left, tools and plan usage at the bottom left](docs/img/hero.png)

*The projects, sessions and usage numbers in these pictures are made up.*

**Download:** [latest release](https://github.com/jthunderbird/swarmroom/releases/latest)

| You have | Get this file | Notes |
| --- | --- | --- |
| Windows 10 or 11 | `swarmroom-windows-amd64.exe` (ARM: `-arm64.exe`) | One portable file. Windows may warn about an unrecognized app because it is not code-signed yet: choose More info, then Run anyway. |
| Linux | `swarmroom-linux-amd64` or `-arm64` | `chmod +x` it and run it. `--install-launcher` adds it to your application menu. |
| macOS (Apple silicon) | `swarmroom-darwin-arm64` | `chmod +x` it and run it; `--install-launcher` makes `~/Applications/swarmroom.app`. Not tested on a Mac yet. |

swarmroom needs Chrome or Edge for its window (it opens an app window with no browser chrome), and the agent CLIs you want to use, installed as you normally do. It is a single file; promptpad and hivewire are inside it.

## So what?

If you use AI coding agents for real work you end up with five terminals on the laptop, two SSH windows to the dev server, and one on the home lab. Which one is waiting for a permission? Which one finished an hour ago? Did closing that window just kill the one that was halfway through a refactor?

swarmroom puts them in one place:

- **You see state at a glance.** A pulsing green dot is working, amber means it needs you, and every session shows whether Remote Control is on. The most recently active are on top.
- **Closing things stops hurting.** Sessions and terminals live in a small background agent on each host (like tmux, built in, nothing to install). Close swarmroom, reload the page, lose the network, close the laptop: everything is still running and you come back to the same screen. Closing the app window ends only the window.
- **Any session, wherever it started.** One that you started in some other terminal moves into swarmroom when you open it, keeping its conversation.
- **Your whole setup around it.** Split panes like VS Code: a session, a terminal in its folder, [promptpad](https://github.com/jthunderbird/promptpad) for the prompts you have not sent yet, and [hivewire](https://github.com/jthunderbird/hivewire) for every subagent, live.
- **Remote machines are not second class.** Add a host from your `~/.ssh/config` and its sessions, terminals, files and subagents are right there. The same window can show this computer and three servers.
- **You see what you are spending.** The panel at the bottom left lists the coding tools installed on the host you are looking at, with your Claude and Codex 5 hour and 7 day plan usage and time to reset, and tokens and cost for OpenCode and omp.

swarmroom does not replace Claude Code or the others. It drives the CLIs you already use, so a session behaves exactly as it does in a terminal.

## Moving files, any direction

![The Files page: browse any host, drag files in from your file manager, download, rename, drag between two hosts](docs/img/files.png)

The Files button under Hivewire opens a file browser for this computer or any host (pick it at the top). Drag files or whole folders in from Explorer, Finder or your file manager to upload, download with a click (folders come as a zip), and drag between two Files panes to copy from one host to another. It works the same on Windows, Linux and macOS, locally and over SSH.

## Tools and plan usage

![The panel at the bottom left: Claude Code and Codex with 5 hour and 7 day bars and time to reset, OpenCode, omp with tokens and cost](docs/img/tools.png)

Each host lists the tools installed on it. Claude Code and Codex show how much of the 5 hour and 7 day plan windows is used and when each resets; an idle account with nothing used shows no bars. OpenCode and omp bill by the token, so they show tokens and cost for today and the last 7 days. Each host's own agent reads that host's own files, and only percentages and times travel to the window.

## An app, not a browser tab

swarmroom opens in a Chrome or Edge app window with its own profile. Closing the window ends swarmroom (no tray icon left behind on Windows) and leaves your sessions running in the agent; starting swarmroom again shows the one that runs, or opens the window of the new one. You can also open its address from any other browser or device.

## Everything it does


- **Every session, however it started.** The sidebar lists sessions by host, most recently active first, under the names you know from `/resume`, such as "OBD2 support feasibility assessment". Each one has a status (working, needs you, idle, stale, logged out, host offline) and a **Remote Control** pill that shows whether it's reachable from claude.ai and the Claude app.
- **Open any session in a pane.** Sessions started in swarmroom open straight away. A session started in some other terminal is moved into swarmroom when you open it: swarmroom closes it there and resumes it in its agent (about a second), with the same conversation, name and Remote Control. If it's in the middle of a turn, swarmroom waits for the turn to finish first. Background sessions (`claude --bg`) attach directly with `claude attach`.
- **A workspace per session.** Clicking a session shows its own workspace: the session plus whatever you split in beside it (terminals, hivewire, promptpad, even other sessions). Click another session and back, and the first one is exactly as you left it. Workspaces are kept by swarmroom, so they survive restarts and look the same from every device.
- **Real split panes**, like VS Code. Split any pane right or down, split those panes again, drag the dividers, and maximize one pane.
- **Progress, not blank panes.** Starting, taking over or attaching a session shows what it's doing and how long it has taken.
- **Terminals** on any host, opened beside a session in the session's own folder. A terminal stays in the pane (or tab) you opened it in, and closing that pane or tab ends it; typing `exit` closes its tab.
- **Tools and plan usage.** The bottom left lists the coding tools installed on the host you are looking at (Claude Code, Codex, OpenCode, omp) with their versions, and the 5 hour and 7 day plan usage with time to reset where there is some. Each session shows its tool's mark; hover for the name. The agent on each host reads that host's own files and sends only percentages and times: Codex's limits come from its session logs, Claude's from the account usage, asked with the Claude login already on that computer (the token never leaves it). An idle account at 0% shows no bars.
- **File browser.** A Files page (button under Hivewire, with a host picker; the folder button on a host's row opens it for that host, and Open as split pane puts it in the layout): browse, upload by dragging files or folders from your file manager (or the upload button), download (folders as a zip), rename, delete, new folder. Drag between two Files panes to copy between hosts, or onto a folder in the same host to move. It works the same on Windows, Linux and macOS, locally and over SSH, because the agent on each host does the file work.
- **Remote Control on any session.** Click the "off" pill on a session (or More, Turn on Remote Control). A session swarmroom already holds gets `/remote-control` typed into it; any other, running or stopped, is resumed in swarmroom with Remote Control on.
- **Tabs in a pane.** Open something as another tab of a pane instead of a split (the tab button in the pane header, or Tab in the pane's + menu): Promptpad in one tab and a terminal in the next, each using the whole pane. Tabs keep running while hidden.
- **New sessions.** Pick a host, folder, model, permission mode and first prompt. The session runs on that host, in its agent, and its pane shows it at once. Remote Control is **on by default** (you can change that in Settings), and each session can opt out.
- **Codex, OpenCode and omp too.** The New session dialog has an agent picker. Running Codex, OpenCode and omp sessions show in the sidebar with a label, and one started in another terminal is moved into swarmroom when you open it, like a Claude session: swarmroom ends it there and resumes the same conversation in its agent (`codex resume`, `opencode -s`, `omp -r`). Remote Control is Claude only.
- **Promptpad, built in.** It's at the top left (Alt+P). Open it full screen, or as a pane next to your sessions. It follows swarmroom's light or dark theme. Its workspace is a real file that swarmroom keeps, along with its settings and GitHub sign-in, so it's loaded and ready on every device. GitHub sign-in goes through swarmroom, because GitHub refuses that request from a browser.
- **Copy and paste in terminals:** selecting text copies it, as in Claude Code itself (Claude Code selects and copies on its own; swarmroom passes its copy to your clipboard). Right-click on a selection copies it too. Ctrl+V pastes. Ctrl+C copies when text is selected, and otherwise interrupts as usual.
- **Windows: closing the window closes swarmroom.** The window has its own browser profile, so when you close it swarmroom.exe exits (no tray icon left behind) while its agent keeps your sessions and terminals running; starting swarmroom again shows the window of the one already running. "Quit and end sessions" in the tray still ends everything.
- **Several swarmrooms, one host.** swarmroom on this computer and swarmroom on another computer reaching it over SSH share the host's agent, and both can show the same sessions at once. Like tmux, the terminal takes the size of whichever window you last typed in.
- **Hivewire, built in.** It runs as soon as swarmroom starts and sits right under Promptpad (Alt+H). Open it full screen, or as a pane that shows only the subagents of the session you're in. A remote host's subagents show too: pick the host at the top of the hivewire pane. Each host's agent runs hivewire there, over the same SSH connection.
- **Remote hosts over SSH** use your normal OpenSSH setup (`~/.ssh/config`, keys, agent), the same as VS Code Remote-SSH. On first connect swarmroom copies its agent to `~/.swarmroom/bin/` on the host (Linux x86-64 and ARM64; it's built into every release, so swarmroom on Windows can do this too). There's nothing for you to install, and no tmux. The host only needs `claude` on its PATH. One SSH connection per host carries every terminal. If the host wants a password, swarmroom asks for it once. Then it can install its own key on the host (recommended, and the password is not kept), remember the password, or use it only until swarmroom restarts.
- **Phone friendly.** Below 768 px the sidebar becomes a drawer, and splits still work.

## Run it

Download the binary for your platform from [Releases](https://github.com/jthunderbird/swarmroom/releases).

- **Windows:** double-click `swarmroom-windows-amd64.exe`. swarmroom runs in the system tray (Open, Open in browser, Quit, Quit and end sessions) and opens its window. There's no console window. Errors pop up in a message box and are logged to `%AppData%\swarmroom\swarmroom.log`.
- **Linux and macOS:** run `./swarmroom-linux-amd64` (or `swarmroom-darwin-arm64`). It opens its window and ends when you close it or press Ctrl+C. `swarmroom --install-launcher` adds it to your application menu (Linux) or `~/Applications` (macOS) so you can start it like any app.

swarmroom listens on **all network interfaces on port 7878**, so you can open `http://<that machine>:7878/` from any other device. If 7878 is taken, it uses the next free port and logs which one. This happens when another swarmroom is running, or when an editor like VS Code Remote-SSH forwards that port.

| Flag | Default | Meaning |
| --- | --- | --- |
| `--listen` | `0.0.0.0:7878` | Address to serve on. Use `127.0.0.1:7878` to allow this computer only. |
| `--open` | `true` | Open the app window on start (Edge or Chrome `--app`, else your browser). |
| `--no-hivewire` | off | Don't run the built-in hivewire. |
| `--no-agent` | off | Run terminals inside swarmroom itself, as before the agent (they end when swarmroom does), and start sessions with `claude --bg`. |

`swarmroom agent stop` ends every session and terminal the agent on this computer holds, and the agent itself. The agent starts again the next time swarmroom needs it.
| `--config` | `~/.config/swarmroom/config.json` | Settings: SSH hosts and the Remote Control default. |

### Access

There is **no login yet**; a login page is planned. Anyone who can reach the port can use swarmroom, and that means running commands as you on every host you added. Keep it on networks you trust, or use `--listen 127.0.0.1:7878`. Before exposing it to the internet, put it behind a reverse proxy that requires a login.

## What swarmroom keeps

swarmroom stores nothing about the sessions themselves: Claude Code owns them, and swarmroom reads their state fresh every few seconds. It keeps only these, in its config folder (`~/.config/swarmroom` on Linux, `%AppData%\swarmroom` on Windows):

| File | What |
| --- | --- |
| `config.json` | SSH hosts and the Remote Control default (and a host's password only if you chose to remember it) |
| `ssh/id_ed25519` | swarmroom's own SSH key, created when you first choose to install it on a host |
| `ui.json` | Each session's workspace: its splits and panes. Terminals in a workspace reopen in the same folder after a restart |
| `promptpad/files/` | promptpad's workspace files (`workspace.ppad` and any you open or save) |
| `promptpad/kv.json` | promptpad's settings, GitHub sign-in and sync state |

Each host's agent keeps its socket, log and a list of what it holds in `~/.swarmroom/` (`%LOCALAPPDATA%\swarmroom` on Windows), and its binaries in `bin/` there on remote hosts and on Windows.

Which workspace is open, and the light or dark theme, are per browser.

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

## Not done yet

- Authentication. There is no login in the app (see Access); put it behind a tailnet, an SSH tunnel or a reverse proxy with a login if it is reachable by anyone else.
- Codex, OpenCode and omp sessions on Windows itself aren't listed (finding them reads Linux `/proc`); new ones can still be started there. On macOS hosts they aren't listed either, and no agent is bundled for remote macOS hosts.
- There's no "send this promptpad block to that session" button yet. Copy the prompt in promptpad and paste it into the session.
- Remote Control can be turned on for a listed session but not off again; turn it off in that session with `/remote-control`.
- Android app: later, as a thin client of the same web UI.

## License

Apache-2.0. See [LICENSE](LICENSE) and [NOTICE](NOTICE).

Claude, Claude Code, OpenAI and Codex are trademarks of their owners. swarmroom shows their marks only to say which tool a session is; it is not affiliated with or endorsed by them.
