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
	"strings"
	"syscall"
	"time"

	"github.com/jthunderbird/swarmroom/internal/config"
	"github.com/jthunderbird/swarmroom/internal/hive"
	"github.com/jthunderbird/swarmroom/internal/pad"
	"github.com/jthunderbird/swarmroom/internal/server"
)

var version = "dev"

func main() {
	listen := flag.String("listen", "127.0.0.1:7878", "address to serve the UI on (use 0.0.0.0:7878 to reach it from other devices; the token is always required)")
	open := flag.Bool("open", true, "open the UI in an app window (Chrome/Edge) or the default browser")
	hivePath := flag.String("hivewire", "", "path to the hivewire binary (default: PATH, then next to swarmroom)")
	noHive := flag.Bool("no-hivewire", false, "do not start hivewire")
	cfgPath := flag.String("config", filepath.Join(config.Dir(), "config.json"), "settings file")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println("swarmroom", version)
		return
	}
	server.Version = version

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		log.Fatalf("config: %v", err)
	}
	var hv *hive.Hive
	if *noHive {
		hv = hive.Start("")
	} else {
		hv = hive.Start(hive.Find(*hivePath))
	}
	if st := hv.Status(); st.Error != "" {
		log.Printf("hivewire: %s", st.Error)
	}
	pd := pad.New(filepath.Join(config.CacheDir(), "promptpad"))

	srv := server.New(cfg, hv, pd)
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		log.Fatalf("listen %s: %v", *listen, err)
	}
	host := *listen
	if h, p, err := net.SplitHostPort(*listen); err == nil && (h == "0.0.0.0" || h == "" || h == "::") {
		host = net.JoinHostPort("localhost", p)
	}
	url := fmt.Sprintf("http://%s/?token=%s", host, cfg.Get().Token)
	fmt.Printf("swarmroom %s\n  open: %s\n", version, url)
	if !strings.HasPrefix(*listen, "127.") && !strings.HasPrefix(*listen, "localhost") {
		fmt.Println("  note: reachable from other devices; anyone with the token can run commands as you")
	}

	hs := &http.Server{Handler: server.LogRequests(srv.Handler()), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if err := hs.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatal(err)
		}
	}()
	if *open {
		openUI(url)
	}

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	<-sig
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = hs.Shutdown(ctx)
	srv.Close()
	hv.Stop()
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
			if exec.Command(c, "--app="+url, "--new-window").Start() == nil {
				return
			}
		}
	}
	switch runtime.GOOS {
	case "windows":
		_ = exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
	case "darwin":
		_ = exec.Command("open", url).Start()
	default:
		_ = exec.Command("xdg-open", url).Start()
	}
}
