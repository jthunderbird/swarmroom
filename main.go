// swarmroom: one window for your Claude Code sessions, terminals, promptpad and hivewire,
// on this computer and over SSH. See README.md.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jthunderbird/swarmroom/internal/agent"
	"github.com/jthunderbird/swarmroom/internal/config"
	"github.com/jthunderbird/swarmroom/internal/hive"
	"github.com/jthunderbird/swarmroom/internal/hosts"
	"github.com/jthunderbird/swarmroom/internal/pad"
	"github.com/jthunderbird/swarmroom/internal/server"
	"github.com/jthunderbird/swarmroom/internal/update"
)

var version = "dev"

// app is the running swarmroom, shared with the platform shells (tray on Windows).
type app struct {
	url  string
	stop func()
	// open: show the UI at start (the -open flag).
	open bool
	// window is the app window openUI started, when swarmroom can tell that it was closed
	// (Linux and macOS; on Windows the window is swarmroom's own, see window_windows.go).
	window *exec.Cmd
	// windowPid: the app window a previous swarmroom started before it was replaced by an update
	// (Linux and macOS), watched instead of opening another.
	windowPid int
	exe       string
	upd       *update.Updater
}

const windowPidEnv = "SWARMROOM_WINDOW_PID"

func main() {
	// ssh runs swarmroom as its password helper (SSH_ASKPASS) for hosts that log in with one.
	if os.Getenv(hosts.AskpassEnv) == "1" {
		askpass()
		return
	}
	agent.Release = version
	// swarmroom agent …: the terminal holder (see internal/agent)
	if len(os.Args) > 1 && os.Args[1] == "agent" {
		os.Exit(agent.Main(os.Args[2:]))
	}
	listen := flag.String("listen", "0.0.0.0:7878", "address to serve the UI on; if the port is taken the next free one is used")
	open := flag.Bool("open", true, "open the UI in an app window (Edge/Chrome) or the default browser")
	noHive := flag.Bool("no-hivewire", false, "do not run the built-in hivewire")
	cfgPath := flag.String("config", filepath.Join(config.Dir(), "config.json"), "settings file")
	showVersion := flag.Bool("version", false, "print the version and exit")
	installLauncherFlag := flag.Bool("install-launcher", false, "add swarmroom to the application menu (Linux) or ~/Applications (macOS), then exit")
	noAgent := flag.Bool("no-agent", false, "run terminals inside swarmroom instead of its agent (they end when swarmroom does)")
	flag.Parse()
	if *installLauncherFlag {
		p, err := installLauncher()
		if err != nil {
			fmt.Fprintln(os.Stderr, "swarmroom:", err)
			os.Exit(1)
		}
		fmt.Println("installed", p)
		return
	}
	if *showVersion {
		fmt.Println("swarmroom", version)
		return
	}
	server.Version = version
	if *noAgent {
		_ = os.Setenv("SWARMROOM_NO_AGENT", "1")
	}
	setupLogging()
	forgetParentSession()
	afterPrevious()

	// A release build opened from the download folder installs itself and starts the installed copy.
	self := selfExe()
	home, _ := os.UserHomeDir()
	if shouldInstall(version, self, home) {
		if dst, err := install(self, version, home); err != nil {
			log.Printf("install: %v (running from %s)", err, self)
		} else {
			log.Printf("installed %s to %s; starting it", version, dst)
			fmt.Printf("swarmroom %s installed to %s (the downloaded file can be deleted)\n", version, dst)
			_ = os.Setenv("SWARMROOM_NO_INSTALL", "1")
			if err := relaunchAt(dst); err != nil {
				log.Printf("install: start %s: %v", dst, err)
			} else {
				return
			}
		}
	}
	winPid, _ := strconv.Atoi(os.Getenv(windowPidEnv))
	_ = os.Unsetenv(windowPidEnv)

	// One swarmroom per settings folder: starting it again just shows the window of the one that runs.
	if u := runningElsewhere(*cfgPath); u != "" {
		if *open {
			showElsewhere(u)
		}
		return
	}
	a, err := start(*listen, *noHive, *cfgPath)
	if err != nil {
		fatal(err)
	}
	a.open = *open
	if winPid > 0 {
		a.windowPid = winPid // restarted by an update: the window is still open
	} else if *open && runtime.GOOS != "windows" {
		a.window = openUI(a.url)
	}
	// On Windows this is the tray icon (blocks until Quit, or until the window is closed);
	// elsewhere it waits for Ctrl+C.
	runShell(a)
	a.stop()
}

func start(listen string, noHive bool, cfgPath string) (*app, error) {
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return nil, fmt.Errorf("settings %s: %w", cfgPath, err)
	}
	ln, err := listenFrom(listen)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	hv := hive.Disabled()
	if !noHive {
		hv = hive.Start(ctx)
	}
	if st := hv.Status(); st.Error != "" {
		log.Printf("hivewire: %s", st.Error)
	}
	srv := server.New(cfg, hv, pad.New(filepath.Join(config.Dir(), "promptpad")))
	a := &app{exe: selfExe()}
	a.upd = update.New(version, a.exe)
	go a.upd.Run(ctx)
	srv.SetUpdater(a.upd, func() { a.restart() })
	hs := &http.Server{Handler: server.LogRequests(srv.Handler()), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if err := hs.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("serve: %v", err)
		}
	}()
	port := ln.Addr().(*net.TCPAddr).Port
	url := fmt.Sprintf("http://localhost:%d/", port)
	log.Printf("swarmroom %s serving on %s (open %s; from other machines use this computer's address)", version, ln.Addr(), url)
	fmt.Printf("swarmroom %s\n  open: %s\n  listening on %s; from other devices use http://<this machine>:%d/\n", version, url, ln.Addr(), port)
	urlFile := filepath.Join(filepath.Dir(cfgPath), "swarmroom.url")
	_ = os.WriteFile(urlFile, []byte(url), 0o600)
	a.url = url
	a.stop = func() {
		_ = os.Remove(urlFile)
		sctx, c := context.WithTimeout(context.Background(), 3*time.Second)
		defer c()
		_ = hs.Shutdown(sctx)
		srv.Close()
		hv.Stop()
		cancel()
	}
	return a, nil
}

// restart replaces this swarmroom with the build now at its file (after an update), keeping the
// same arguments. Sessions keep running in the agent; the page reconnects by itself.
func (a *app) restart() {
	a.stop()
	if err := relaunch(a, a.exe); err != nil {
		log.Printf("update: restart: %v; start swarmroom again to finish the update", err)
		os.Exit(1)
	}
}

// relaunchAt hands over to the program at exe (just installed) with the same arguments.
func relaunchAt(exe string) error {
	return relaunch(&app{}, exe)
}

// listenFrom binds addr, moving to the next port (up to 20 tries) when it is taken, for example
// by another swarmroom or by an editor forwarding that port from a remote machine.
func listenFrom(addr string) (net.Listener, error) {
	host, p, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("listen address %q: %w", addr, err)
	}
	port, err := strconv.Atoi(p)
	if err != nil {
		return nil, fmt.Errorf("listen port %q: %w", p, err)
	}
	var first error
	for i := 0; i < 20; i++ {
		ln, err := net.Listen("tcp", net.JoinHostPort(host, strconv.Itoa(port+i)))
		if err == nil {
			if i > 0 {
				log.Printf("port %d is in use; using %d", port, port+i)
			}
			return ln, nil
		}
		if first == nil {
			first = err
		}
		if port == 0 {
			break
		}
	}
	return nil, fmt.Errorf("cannot listen on %s or the next 19 ports: %w", addr, first)
}

// askpass answers ssh's password prompt (the prompt text is the first argument) and nothing else.
func askpass() {
	prompt := ""
	if len(os.Args) > 1 {
		prompt = strings.ToLower(os.Args[1])
	}
	if !strings.Contains(prompt, "password") {
		os.Exit(1)
	}
	fmt.Println(os.Getenv(hosts.PasswordEnv))
}

// forgetParentSession drops the variables Claude Code sets for the programs one session runs.
// When swarmroom itself was started from inside a Claude Code session, every claude it starts
// would otherwise think it is a child of that session (no transcript, not listed by
// `claude agents`). Settings such as CLAUDE_CODE_USE_BEDROCK are kept.
func forgetParentSession() {
	for k := range agent.LeakedEnv {
		_ = os.Unsetenv(k)
	}
}

// waitForSignal blocks until Ctrl+C or SIGTERM.
func waitForSignal() {
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	<-sig
}

// openUI (Linux and macOS) prefers a chromeless app window (Chrome or Edge --app) and falls back to
// the default browser.
//
// The window gets a browser profile of its own, so it is a browser process of its own: when it
// ends, the window was closed. The command is returned for that; nil means swarmroom
// cannot tell (the default browser).
func openUI(url string) *exec.Cmd {
	if runtime.GOOS == "linux" && os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		return nil
	}
	var candidates []string
	switch runtime.GOOS {
	case "darwin":
		candidates = []string{"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome", "/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge"}
	default:
		for _, n := range []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "microsoft-edge"} {
			if p, err := exec.LookPath(n); err == nil {
				candidates = append(candidates, p)
			}
		}
	}
	for _, c := range candidates {
		if _, err := os.Stat(c); err == nil {
			// its own browser profile: its own browser process, which ends when the window is closed
			args := []string{"--app=" + url, "--new-window", "--user-data-dir=" + filepath.Join(config.Dir(), "window"), "--no-first-run", "--no-default-browser-check"}
			cmd := exec.Command(c, args...)
			hosts.NoWindow(cmd)
			if cmd.Start() == nil {
				return cmd
			}
		}
	}
	openBrowser(url)
	return nil
}

func openBrowser(url string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	case "darwin":
		cmd = exec.Command("open", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	hosts.NoWindow(cmd)
	_ = cmd.Start()
}
