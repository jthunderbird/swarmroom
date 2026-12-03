package main

import (
	"path/filepath"
	"syscall"
	"unsafe"

	webview2 "github.com/jchv/go-webview2"

	"github.com/jthunderbird/swarmroom/internal/config"
)

// On Windows the UI opens in swarmroom's own window: a WebView2 (the Edge engine that comes
// with Windows 10 and 11) in a window this process owns. Closing it ends swarmroom for sure
// (an Edge or Chrome app window could be handed to a browser process already running in the
// background, and then swarmroom never saw it close), and swarmroom colors the title bar to
// match the theme, which a page in a browser's app window cannot do.

var (
	dwmapi                = syscall.NewLazyDLL("dwmapi.dll")
	dwmSetWindowAttribute = dwmapi.NewProc("DwmSetWindowAttribute")
	user32                = syscall.NewLazyDLL("user32.dll")
	showWindow            = user32.NewProc("ShowWindow")
	setForegroundWindow   = user32.NewProc("SetForegroundWindow")
)

// newWindow opens the window on url. It must run on the thread that then calls Run. nil means
// WebView2 is not available.
func newWindow(url string) webview2.WebView {
	w := webview2.NewWithOptions(webview2.WebViewOptions{
		AutoFocus: true,
		DataPath:  filepath.Join(config.Dir(), "webview"),
		WindowOptions: webview2.WindowOptions{
			Title: "swarmroom", Width: 1440, Height: 900, Center: true,
			IconId: 1, // the exe's icon (rsrc_windows_*.syso)
		},
	})
	if w == nil {
		return nil
	}
	hwnd := uintptr(w.Window())
	// the page reports its theme (main.ts paintTitleBar) on load and on every toggle
	_ = w.Bind("swarmroomTitleBar", func(dark bool, color string) { paintCaption(hwnd, dark, color) })
	w.Navigate(url)
	return w
}

// paintCaption colors the window's title bar: dark or light (Windows 10 1809 and later), and
// the exact color with a matching text color (Windows 11; ignored by Windows 10).
func paintCaption(hwnd uintptr, dark bool, color string) {
	const (
		dwmwaUseImmersiveDarkModeOld = 19
		dwmwaUseImmersiveDarkMode    = 20
		dwmwaCaptionColor            = 35
		dwmwaTextColor               = 36
	)
	set := func(attr uintptr, v uint32) uintptr {
		r, _, _ := dwmSetWindowAttribute.Call(hwnd, attr, uintptr(unsafe.Pointer(&v)), 4)
		return r
	}
	var on uint32
	if dark {
		on = 1
	}
	if set(dwmwaUseImmersiveDarkMode, on) != 0 {
		set(dwmwaUseImmersiveDarkModeOld, on)
	}
	if c, ok := colorRef(color); ok {
		set(dwmwaCaptionColor, c)
		text := uint32(0x00202020)
		if dark {
			text = 0x00e8e8e8
		}
		set(dwmwaTextColor, text)
	}
}

// raise brings the window to the front (restoring it if minimized).
func raise(w webview2.WebView) {
	w.Dispatch(func() {
		h := uintptr(w.Window())
		const swRestore = 9
		showWindow.Call(h, swRestore)
		setForegroundWindow.Call(h)
	})
}
