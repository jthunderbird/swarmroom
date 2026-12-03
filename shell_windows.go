package main

import (
	_ "embed"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"unsafe"

	"fyne.io/systray"
	webview2 "github.com/jchv/go-webview2"

	"github.com/jthunderbird/swarmroom/internal/agent"
	"github.com/jthunderbird/swarmroom/internal/config"
	"github.com/jthunderbird/swarmroom/internal/winres"
)

// On Windows swarmroom is built as a GUI program (no console window). It lives in the
// tray: Open, Open in browser, Quit. Logs go to %AppData%\swarmroom\swarmroom.log and
// errors pop up in a message box instead of a console that closes immediately.

func setupLogging() {
	dir := config.Dir()
	_ = os.MkdirAll(dir, 0o700)
	f, err := os.OpenFile(filepath.Join(dir, "swarmroom.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err == nil {
		log.SetOutput(f)
		os.Stdout, os.Stderr = f, f
	}
}

func init() {
	// the window's message loop must stay on the thread that made the window: keep main()
	// on the main thread
	runtime.LockOSThread()
}

// runShell shows swarmroom's window and the tray icon, and returns when swarmroom should stop:
// the window was closed, or Quit was picked in the tray.
func runShell(a *app) {
	var w webview2.WebView
	if a.open {
		if w = newWindow(a.url); w == nil {
			log.Printf("WebView2 is not available: opening the default browser instead")
			missingWebView2()
			openBrowser(a.url)
		}
	}
	trayDone := make(chan struct{})
	go func() {
		runtime.LockOSThread() // the tray has its own window and message loop
		defer close(trayDone)
		systray.Run(func() { trayMenu(a, w) }, func() {})
	}()
	if w == nil {
		<-trayDone // no window: the tray's Quit ends swarmroom
		return
	}
	w.Run() // until the window is closed (or Quit in the tray terminates it)
	w.Destroy()
	systray.Quit()
	<-trayDone
}

func trayMenu(a *app, w webview2.WebView) {
	if ico, err := winres.ICO(iconPNG); err == nil {
		systray.SetIcon(ico)
	}
	systray.SetTitle("swarmroom")
	systray.SetTooltip("swarmroom: " + a.url)
	open := systray.AddMenuItem("Open swarmroom", "Show the swarmroom window")
	browser := systray.AddMenuItem("Open in browser", a.url)
	systray.AddSeparator()
	quit := systray.AddMenuItem("Quit", "Stop swarmroom (sessions keep running)")
	quitAll := systray.AddMenuItem("Quit and end sessions", "Stop swarmroom and end every session and terminal its agent holds")
	stop := func() {
		if w != nil {
			w.Dispatch(w.Terminate) // runShell then quits the tray
			return
		}
		systray.Quit()
	}
	go func() {
		for {
			select {
			case <-open.ClickedCh:
				if w != nil {
					raise(w)
				} else {
					openBrowser(a.url)
				}
			case <-browser.ClickedCh:
				openBrowser(a.url)
			case <-quit.ClickedCh:
				stop()
				return
			case <-quitAll.ClickedCh:
				if err := agent.Stop(); err != nil {
					log.Printf("agent stop: %v", err)
				}
				stop()
				return
			}
		}
	}()
}

// showElsewhere: swarmroom already runs; open a window on it, for as long as it stays open.
func showElsewhere(url string) {
	w := newWindow(url)
	if w == nil {
		missingWebView2()
		openBrowser(url)
		return
	}
	w.Run()
	w.Destroy()
}

func missingWebView2() {
	msg, _ := syscall.UTF16PtrFromString("swarmroom opens in its own window, which needs the Microsoft Edge WebView2 Runtime (part of Windows 10 and 11; install it from https://go.microsoft.com/fwlink/p/?LinkId=2124703).\n\nOpening swarmroom in your browser instead.")
	title, _ := syscall.UTF16PtrFromString("swarmroom")
	box := syscall.NewLazyDLL("user32.dll").NewProc("MessageBoxW")
	_, _, _ = box.Call(0, uintptr(unsafe.Pointer(msg)), uintptr(unsafe.Pointer(title)), 0x30) // MB_ICONWARNING
}

func fatal(err error) {
	log.Printf("fatal: %v", err)
	msg, _ := syscall.UTF16PtrFromString("swarmroom could not start:\n\n" + err.Error())
	title, _ := syscall.UTF16PtrFromString("swarmroom")
	box := syscall.NewLazyDLL("user32.dll").NewProc("MessageBoxW")
	_, _, _ = box.Call(0, uintptr(unsafe.Pointer(msg)), uintptr(unsafe.Pointer(title)), 0x10) // MB_ICONERROR
	os.Exit(1)
}
