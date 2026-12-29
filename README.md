<p align="center"><img src="assets/swarmroom-icon.png" width="110" alt="swarmroom"></p>

# swarmroom

One window for the AI coding agents you run: Claude Code, Codex, OpenCode, omp and Antigravity, on this computer and over SSH. It lists every session with its status, opens any of them in a pane next to a terminal, your unsent prompts, a live view of subagents and a file browser, and keeps them running when you close the window.

![A Claude Code session beside a terminal and promptpad; the session list with status on the left; tools and plan usage at the bottom left](docs/img/hero.png)

*The projects, sessions and usage numbers in these pictures are made up.*

**Download:** [latest release](https://github.com/jthunderbird/swarmroom/releases/latest)

| You have | Get this file | Notes |
| --- | --- | --- |
| Windows 10 or 11 | `swarmroom-windows-amd64.exe` (ARM: `-arm64.exe`) | Run it once from Downloads: it installs itself to `%LocalAppData%\Programs\swarmroom` with Start menu and desktop shortcuts. Windows may warn about an unrecognized app because it is not code-signed: choose More info, then Run anyway. |
| Linux | `swarmroom-linux-amd64` or `-arm64` | Run it once from Downloads (`chmod +x` it, or right-click > Run as a Program): it installs itself to `~/.local/bin/swarmroom` and adds itself to the application menu. |
| macOS (Apple silicon) | `swarmroom-darwin-arm64` | Run it once from Downloads (`chmod +x` it): it installs itself to `~/.local/bin/swarmroom` and makes `~/Applications/swarmroom.app`. |

On Windows swarmroom opens in its own window (WebView2, the Edge engine that comes with Windows 10 and 11) with no Windows title bar: swarmroom's own top bar (search, new session, theme) is the title bar, with the window buttons at its right; closing the window stops swarmroom (sessions keep running). On Linux and macOS it needs Chrome or Edge for its window. Install the agent tools you want to use as you normally do. promptpad and hivewire are built in.

## What you get

### Every session in one list

The sidebar lists sessions by host, most recently active first, under the names you know from `/resume`. A pulsing green dot is working (also while a session whose turn ended still has a command, monitor or subagent running; hover the dot to see which), amber is waiting for you, and the pill on the right shows whether Remote Control is on (click "off" to turn it on). A session you started in some other terminal moves into swarmroom when you open it, keeping its conversation. The tool's mark (Claude, Codex, OpenCode, omp, Antigravity) shows which agent a session is.

### Panes

Split any pane right (Ctrl+\) or down (Ctrl+Shift+\), or add a tab to it, and fill each with a session, a terminal in the session's folder, promptpad, hivewire, a file browser or a web browser. Each session has its own workspace that comes back as you left it. Right-click any tab other than a session's (or a one-tab pane's title) to rename it; the name is kept with the workspace, and clearing it brings back the automatic one.

| Shortcut | Does |
| --- | --- |
| Ctrl+Shift+K | Search sessions, open things, run commands |
| Ctrl+\ and Ctrl+Shift+\ | Split the focused pane right or down |
| Alt+P, Alt+H, Alt+F | Promptpad, Hivewire, Files |

### Sessions that keep running

Sessions and terminals live in swarmroom's agent on each host (built in, like a small tmux; nothing to install). Close the window, reload the page, lose the network or close the laptop and they are still running; you come back to the same screen. Several swarmrooms and browsers can show the same host at once, and the terminal takes the size of the window you last typed in.

### Other machines

Add a host from your `~/.ssh/config` (or `user@host`) and its sessions, terminals, files and subagents appear in the same window. The first connection copies the agent to the host over SSH.

### Moving files

![The Files page: browse a host, drag files in from your file manager, download, rename, drag between two hosts](docs/img/files.png)

The Files button opens a file browser for this computer or any host (pick it at the top). Upload files or a whole folder with the toolbar buttons, or drag files and folders in from your file manager (an upload of many files shows one overall progress bar above the per-file ones), download with a click (folders come as a zip), rename, delete, make folders, and drag between two Files panes to copy from one host to another. It works the same on Windows, Linux and macOS, locally and over SSH.

### Browser panes

A Browser pane shows web pages from one host, picked like Files (from a session's pane it is that session's host). The browser runs on that host, inside swarmroom's agent there, and its screen streams into the pane, so `localhost:3000` is that host's dev server or container even when you are looking from a phone or another PC. It uses the Chrome, Edge or Chromium installed on the host; if there is none, the pane offers to download Chromium there (Google's Chrome for Testing build, about 100 MB). Links that open a new tab open in the same pane. Ctrl+C copies the page's selection to your clipboard and Ctrl+V pastes into the page. Certificate errors are ignored (it is a browser for your own dev apps), so a self-signed https app opens without a warning.

### Tools and plan usage

![Claude Code and Codex with a context percentage and 5 hour and 7 day plan usage bars, OpenCode, omp with tokens and cost](docs/img/tools.png)

The bottom left lists the coding tools installed on the host you are looking at. **CTX** is how full the context window is in the session you are in (or the tool's most recent one), and turns amber and red like the bars. Claude Code and Codex show the 5 hour and 7 day plan windows with the time until each resets; an account with nothing used shows no bars. Antigravity has its limits per model group (Gemini; Claude and GPT), so it shows each group's 5 hour and 7 day windows, as `agy usage` reports them. OpenCode and omp bill by the token, so they show tokens and cost for today and the last 7 days. Each host's agent reads that host's own files and only percentages and times reach the window.

### Also

- **Copy and paste in terminals:** selecting text copies it (Claude Code's own selection too), right-click on a selection copies, Ctrl+V pastes.
- **Promptpad** (your unsent prompts) and **Hivewire** (every subagent, live; a remote host's too) are built in and follow the light or dark theme.
- **Themes:** Settings has four dark and four light themes (Swarmroom, Promptpad, which matches promptpad's own colors, Graphite, Deep Sea; Swarmroom, Promptpad, Paper, Mint). The sun/moon in the top bar switches between the dark and the light one you picked.
- **Copy to session:** in promptpad, the button under a block's copy button sends the block to any running session (on any host) as pasted text with a newline at the end. By default it is not submitted and you press Enter; turn on "Copy to session runs the prompt" in Settings to have swarmroom press Enter for you. The session list looks like the sidebar: the same status dots, in the same order (by host, pinned sessions first, with their pin).
- **Long session names** are cut to 15 characters in a pane's title bar and its tabs, so tabs stay small enough to switch between; hover one for the whole name.
- **Dictation:** the microphone button (in a session or terminal pane's header on a desktop, beside the message bar on a phone) opens the text box and listens: words appear as you speak. **Stop** ends listening and keeps the text to edit; **Send** sends at once, with the last words. It uses the browser's own speech recognition (Chrome, Edge, Safari; the audio goes to Google, Microsoft or Apple), so it needs HTTPS or this computer; the button is hidden where the browser has none (Firefox). Settings > Dictation language picks the language per device.
- **Voice conversation:** the speech-bubble button beside the microphone (session panes) talks with the session hands-free, for walking or driving. It listens; about 2 seconds after you stop talking it sends what you said; when the turn ends it reads the answer aloud (code and diffs are skipped: "code skipped"), then listens again. When the agent stops to ask permission, it reads the question and its options; say yes, no or a number and it picks that option. The bar over the pane shows what it is doing: **Interrupt** stops the voice and listens, **Send now** sends without waiting for the pause, **End** (or saying "stop the conversation") ends it. The screen is kept awake while it is on; a phone's browser still stops the microphone and the voice when the screen locks or you switch apps. The voice is the browser's own. Settings > Talk over replies lets you interrupt by speaking, for headphones or car audio only (through a speaker the microphone hears the answer). Answers are read from the conversation each tool keeps (Antigravity's format is unverified).
- **Older sessions:** under each host, a collapsed "Older sessions" section lists the 100 most recent conversations that Claude Code, Codex, OpenCode, omp and Antigravity keep there but that no longer run (including ones `claude agents` has forgotten), with a filter. Pick one and **Resume in swarmroom** runs `claude --resume`, `codex resume`, `opencode -s`, `omp -r` or `agy --resume` in its folder, and that terminal is the session's view. A conversation whose folder was deleted is shown but cannot be resumed.
- **Session rows:** under each session's name, its folder, its git branch (the short commit when detached; long names are cut to 15 characters, hover for the full one) and how long ago it last did something.
- **Pinned sessions:** Pin to the top (in a session's menu, or in an older session's) keeps a conversation at the top of its host with a small pin under its status dot, running or not. A pinned one that is not running stays there instead of in Older sessions; click it to resume it. Unpin is in the same menus.
- **Top of the sidebar:** Promptpad, Hivewire, Files and Swarm are four icon buttons in one row; hover one for its name, shortcut and what it is. Hivewire's dot is green while it runs.
- **Swarm view** (the button with four swarmroom marks, or Alt+S): the 4 most recently active running sessions, on every host, side by side in a 2×2 grid, each showing only its own pane with that pane's tabs (other panes split beside it stay in the session's workspace). Press in a cell to work there; the active cell is outlined. While the same four sessions trade places the cells stay put; a session new to the top four reorders them. Opening a session, Promptpad, Hivewire or Files leaves the view, and coming back shows the current order. Not on a phone.
- **Sidebar:** the button at the bottom of the sidebar collapses it to a rail of icons (Promptpad, Hivewire, Files, each session as its tool's logo with its status dot; the expand button stays at the bottom, above Settings). Hover an icon to see what it is; clicking does what the full sidebar does, and the rail stays until you expand it again.
- **On a phone:** a window 767 px wide or less (or Settings > Layout on this device > Phone) gets the phone layout. Home is the session list; a session shows on its own, with the hamburger to switch. Tapping the session opens a text box above the keyboard where Return makes a new line, and **Send** runs the prompt (Cancel keeps the draft). A key row gives Esc, Tab, arrows, Enter, Ctrl+C and 1 to 3 for menus and permission prompts, and the keyboard button types straight into the terminal. Panes you open show one at a time, with a switcher in the pane header.
- **Terminals and files in a session:** a terminal or file browser opened in a session's workspace starts in that session's folder (the Files button in the sidebar starts at home).
- **New sessions:** pick a host, agent, folder (type and it lists the matching folders on that host; Tab or a click goes into one), model, permission mode and first prompt. Remote Control is on by default (Settings).
- **Small screens:** below 768 px the sidebar becomes a drawer.

## Run it

- **Windows:** double-click the exe. swarmroom opens its window and sits in the tray (Open, Open in browser, Quit, Quit and end sessions). Closing the window ends swarmroom and leaves your sessions running in the agent. Errors are logged to `%AppData%\swarmroom\swarmroom.log`.
- **Ubuntu and other Linux desktops:** the file manager will not run a downloaded program (it has no permission to run, and recent GNOME Files does not start programs at all). Install it once from a terminal; after that it is **swarmroom** in the application menu (press Super and type swarmroom; right-click it in the dock to pin it), and it updates itself:

  ```sh
  mkdir -p ~/.local/bin
  curl -fLo ~/.local/bin/swarmroom https://github.com/jthunderbird/swarmroom/releases/latest/download/swarmroom-linux-amd64
  chmod +x ~/.local/bin/swarmroom && ~/.local/bin/swarmroom --install-launcher
  ```

  Use `swarmroom-linux-arm64` on an ARM computer. `~/.local/bin/swarmroom` in a terminal starts it too.
- **Linux and macOS, from a terminal:** run the binary. It opens its window and ends when you close it or press Ctrl+C.

Starting swarmroom again while one is running shows the window of the one that runs.

**Install and updates.** A release build started from your download folder (or a temp folder) copies itself to its install location, adds the menu entry or shortcuts, and starts from there; the downloaded file can be deleted. Started from anywhere else (a folder you chose, a server), it runs where it is. Either way it updates itself: a minute after start and every hour it looks for a newer release on GitHub, downloads the build for your computer, checks it against the release's `SHA256SUMS`, and shows **Restart to update** in the top bar (and in Settings, with Check now). Restarting keeps your sessions running in the agent, and the page reconnects; on a server reached through a browser this works the same. Development builds never update. The file swarmroom runs from must be writable by its user.

swarmroom listens on **all network interfaces on port 7878**, so you can open `http://<that machine>:7878/` from another device. If 7878 is taken it uses the next free port and logs which.

| Flag | Default | Meaning |
| --- | --- | --- |
| `--listen` | `0.0.0.0:7878` | Address to serve on. Use `127.0.0.1:7878` to allow this computer only. |
| `--open` | `true` | Open the app window on start. |
| `--no-hivewire` | off | Don't run the built-in hivewire. |
| `--no-agent` | off | Run terminals inside swarmroom itself (they end when swarmroom does). |
| `--config` | `~/.config/swarmroom/config.json` | Settings: SSH hosts and the Remote Control default. |
| `--install-launcher` | | Add the file as it is to the application menu (Linux), `~/Applications` (macOS) or the Start menu and desktop (Windows), then exit. |

`swarmroom agent stop` ends every session and terminal the agent on this computer holds, and the agent itself.

### Docker and Kubernetes

Every release is also a container image for linux/amd64 and arm64, `ghcr.io/jthunderbird/swarmroom` (tags `v0.0.N` and `latest`), with Claude Code, git and ssh inside. The container is one more host: sessions on it run in the container, and its home folder (`/home/swarmroom`: logins, swarmroom's settings and hosts, `~/.ssh`, checkouts) belongs on a volume. It does not update itself; pull a newer image.

```sh
docker run -d --name swarmroom --hostname swarmroom -p 7878:7878 \
  -v swarmroom-home:/home/swarmroom ghcr.io/jthunderbird/swarmroom:latest
docker build -t swarmroom .   # or build it from this repository
```

On Kubernetes, the Helm chart in [`deploy/helm/swarmroom`](deploy/helm/swarmroom) runs one swarmroom with its home on a PersistentVolumeClaim (kept when the chart is uninstalled), a Service and an optional Ingress. Each release publishes it with the same version:

```sh
helm install swarmroom oci://ghcr.io/jthunderbird/charts/swarmroom --version 0.0.N \
  --set ingress.enabled=true --set ingress.hosts[0].host=swarmroom.example.com
```

Then open a terminal in swarmroom and run `claude` once to log in, or pass `ANTHROPIC_API_KEY` through the chart's `env`. See [`values.yaml`](deploy/helm/swarmroom/values.yaml) for storage, resources and the Ingress (terminals use WebSockets, so raise the proxy timeouts).

### Access

swarmroom has **no login of its own**. Anyone who can reach the port can use it, which means running commands as you on every host you added. This holds for the container too: keep its Service internal or put an authenticating proxy in front of the Ingress. Keep it on a network you trust, use `--listen 127.0.0.1:7878` and an SSH tunnel or tailnet for remote access, or put it behind a reverse proxy that asks for a login (for example nginx or SWAG with basic auth, which browsers can remember).

### Where it looks for each tool

| Tool | Program | Data | Moved by |
| --- | --- | --- | --- |
| Claude Code | `claude` | `~/.claude` | `CLAUDE_CONFIG_DIR` |
| Codex | `codex` | `~/.codex` | `CODEX_HOME` |
| OpenCode | `opencode` | `~/.local/share/opencode` | `XDG_DATA_HOME` |
| omp | `omp` | `~/.omp/agent` | `PI_CODING_AGENT_DIR` |
| Antigravity | `agy` | `~/.gemini/antigravity-cli` | |

On Windows these are under your user folder (`%USERPROFILE%`). Programs are found on the PATH, then in the usual install folders (`~/.local/bin`, npm's global folder, Homebrew). On Windows itself, running sessions are found from the process list (each one's folder and command line), the same as `/proc` gives them on Linux.

## What swarmroom keeps

swarmroom stores nothing about the sessions themselves: the tools own them, and swarmroom reads their state every few seconds. It keeps these in its config folder (`~/.config/swarmroom` on Linux, `%AppData%\swarmroom` on Windows):

| File | What |
| --- | --- |
| `config.json` | SSH hosts and the Remote Control default (and a host's password only if you chose to remember it) |
| `ssh/id_ed25519` | swarmroom's own SSH key, created when you first choose to install it on a host |
| `ui.json` | Each session's workspace: its splits and panes |
| `promptpad/files/`, `promptpad/kv.json` | promptpad's workspace files, settings, GitHub sign-in and sync state |

Each host's agent keeps its socket, log and a list of what it holds in `~/.swarmroom/` (`%LOCALAPPDATA%\swarmroom` on Windows), and there the browser pane's profile (`browser-profile/`, the cookies and logins of sites opened in it) and a downloaded Chromium (`browser/`).

## Developing

[docs/DEVELOPING.md](docs/DEVELOPING.md) has how it works underneath and how to build it.

## License

Apache-2.0. See [LICENSE](LICENSE) and [NOTICE](NOTICE).

Claude, Claude Code, OpenAI and Codex are trademarks of their owners. swarmroom shows their marks only to say which tool a session is; it is not affiliated with or endorsed by them.
