package main

import (
	_ "embed"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"fyne.io/systray"

	"github.com/jthunderbird/swarmroom/internal/agent"
	"github.com/jthunderbird/swarmroom/internal/config"
)

// On Windows swarmroom is built as a GUI program (no console window). It lives in the
// tray: Open, Open in browser, Quit. Logs go to %AppData%\swarmroom\swarmroom.log and
// errors pop up in a message box instead of a console that closes immediately.

//go:embed assets/swarmroom-icon.png
var trayPNG []byte

// runningElsewhere returns the address of the swarmroom already running with this settings
// folder, or "" if there is none.
func runningElsewhere(cfgPath string) string {
	b, err := os.ReadFile(filepath.Join(filepath.Dir(cfgPath), "swarmroom.url"))
	if err != nil {
		return ""
	}
	u := strings.TrimSpace(string(b))
	c := http.Client{Timeout: 2 * time.Second}
	r, err := c.Get(u + "api/state")
	if err != nil {
		return ""
	}
	r.Body.Close()
	return u
}

func setupLogging() {
	dir := config.Dir()
	_ = os.MkdirAll(dir, 0o700)
	f, err := os.OpenFile(filepath.Join(dir, "swarmroom.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err == nil {
		log.SetOutput(f)
		os.Stdout, os.Stderr = f, f
	}
}

func runShell(a *app) {
	systray.Run(func() {
		if ico, err := icoFromPNG(trayPNG); err == nil {
			systray.SetIcon(ico)
		}
		systray.SetTitle("swarmroom")
		systray.SetTooltip("swarmroom: " + a.url)
		open := systray.AddMenuItem("Open swarmroom", "Open the swarmroom window")
		browser := systray.AddMenuItem("Open in browser", a.url)
		systray.AddSeparator()
		quit := systray.AddMenuItem("Quit", "Stop swarmroom (sessions keep running)")
		quitAll := systray.AddMenuItem("Quit and end sessions", "Stop swarmroom and end every session and terminal its agent holds")
		// the window was closed: swarmroom ends with it (sessions live on in the agent). A launch that
		// only handed the window to the running browser ends at once and does not count.
		if w := a.window; w != nil {
			go func() {
				start := time.Now()
				_ = w.Wait()
				if time.Since(start) > 5*time.Second {
					systray.Quit()
				}
			}()
		}
		go func() {
			for {
				select {
				case <-open.ClickedCh:
					openUI(a.url)
				case <-browser.ClickedCh:
					openBrowser(a.url)
				case <-quit.ClickedCh:
					systray.Quit()
					return
				case <-quitAll.ClickedCh:
					if err := agent.Stop(); err != nil {
						log.Printf("agent stop: %v", err)
					}
					systray.Quit()
					return
				}
			}
		}()
	}, func() {})
}

func fatal(err error) {
	log.Printf("fatal: %v", err)
	msg, _ := syscall.UTF16PtrFromString("swarmroom could not start:\n\n" + err.Error())
	title, _ := syscall.UTF16PtrFromString("swarmroom")
	box := syscall.NewLazyDLL("user32.dll").NewProc("MessageBoxW")
	_, _, _ = box.Call(0, uintptr(unsafe.Pointer(msg)), uintptr(unsafe.Pointer(title)), 0x10) // MB_ICONERROR
	os.Exit(1)
}
