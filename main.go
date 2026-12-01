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

	"github.com/jthunderbird/swarmroom/internal/config"
	"github.com/jthunderbird/swarmroom/internal/hive"
	"github.com/jthunderbird/swarmroom/internal/hosts"
	"github.com/jthunderbird/swarmroom/internal/pad"
	"github.com/jthunderbird/swarmroom/internal/server"
)

var version = "dev"

// app is the running swarmroom, shared with the platform shells (tray on Windows).
type app struct {
	url  string
	stop func()
}

func main() {
	// ssh runs swarmroom as its password helper (SSH_ASKPASS) for hosts that log in with one.
	if os.Getenv(hosts.AskpassEnv) == "1" {
		askpass()
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "agent" {
		runAgent(os.Args[2:])
		return
	}
	listen := flag.String("listen", "0.0.0.0:7878", "address to serve the UI on; if the port is taken the next free one is used")
	open := flag.Bool("open", true, "open the UI in an app window (Edge/Chrome) or the default browser")
	noHive := flag.Bool("no-hivewire", false, "do not run the built-in hivewire")
	cfgPath := flag.String("config", filepath.Join(config.Dir(), "config.json"), "settings file")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println("swarmroom", version)
		return
	}
	server.Version = version
	setupLogging()
	forgetParentSession()

	a, err := start(*listen, *noHive, *cfgPath)
	if err != nil {
		fatal(err)
	}
	if *open {
		openUI(a.url)
	}
	// On Windows this is the tray icon (blocks until Quit); elsewhere it waits for Ctrl+C.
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
	return &app{url: url, stop: func() {
		sctx, c := context.WithTimeout(context.Background(), 3*time.Second)
		defer c()
		_ = hs.Shutdown(sctx)
		srv.Close()
		hv.Stop()
		cancel()
	}}, nil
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
	for _, k := range []string{
		"CLAUDECODE", "AI_AGENT", "CLAUDE_PID", "CLAUDE_EFFORT",
		"CLAUDE_CODE_ENTRYPOINT", "CLAUDE_CODE_EXECPATH", "CLAUDE_CODE_SSE_PORT",
		"CLAUDE_CODE_SESSION_ID", "CLAUDE_CODE_SESSION_ATTENDED", "CLAUDE_CODE_BRIDGE_SESSION_ID",
		"CLAUDE_CODE_CHILD_SESSION", "CLAUDE_CODE_CHILD_NOTES_DIR",
		"CLAUDE_CODE_MESSAGING_SOCKET", "CLAUDE_CODE_MESSAGING_TOKEN",
		"CLAUDE_JOB_DIR", "CLAUDE_CODE_HOST_SHORT_TEMP_DIRS",
	} {
		_ = os.Unsetenv(k)
	}
}

// waitForSignal blocks until Ctrl+C or SIGTERM.
func waitForSignal() {
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	<-sig
}

// openUI prefers a chromeless app window (Edge or Chrome --app) and falls back to the default browser.
func openUI(url string) {
	if runtime.GOOS == "linux" && os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		return
	}
	var candidates []string
	switch runtime.GOOS {
	case "windows":
		pf, pf86, local := os.Getenv("ProgramFiles"), os.Getenv("ProgramFiles(x86)"), os.Getenv("LocalAppData")
		candidates = []string{
			filepath.Join(pf86, `Microsoft\Edge\Application\msedge.exe`),
			filepath.Join(pf, `Microsoft\Edge\Application\msedge.exe`),
			filepath.Join(pf, `Google\Chrome\Application\chrome.exe`),
			filepath.Join(local, `Google\Chrome\Application\chrome.exe`),
		}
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
			cmd := exec.Command(c, "--app="+url, "--new-window")
			hosts.NoWindow(cmd)
			if cmd.Start() == nil {
				return
			}
		}
	}
	openBrowser(url)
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
