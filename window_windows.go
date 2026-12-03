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
// background, and then swarmroom never saw it close).
//
// The window has no Windows title bar: the page draws its own (swarmroom's top bar, in the
// theme, with search and the theme toggle on it, like VS Code or Discord). The page moves,
// maximizes, minimizes and closes the window through the swarmroomWindow binding; the side and
// bottom edges stay Windows' own resize borders, and the top edge resizes through the page too.

var (
	user32              = syscall.NewLazyDLL("user32.dll")
	showWindow          = user32.NewProc("ShowWindow")
	setForegroundWindow = user32.NewProc("SetForegroundWindow")
	setWindowLongPtr    = user32.NewProc("SetWindowLongPtrW")
	callWindowProc      = user32.NewProc("CallWindowProcW")
	setWindowPos        = user32.NewProc("SetWindowPos")
	isZoomed            = user32.NewProc("IsZoomed")
	isIconic            = user32.NewProc("IsIconic")
	releaseCapture      = user32.NewProc("ReleaseCapture")
	postMessage         = user32.NewProc("PostMessageW")
)

const (
	wmClose         = 0x0010
	wmNCCalcSize    = 0x0083
	wmNCLButtonDown = 0x00A1
	htCaption       = 2
	htTop           = 12
	swMaximize      = 3
	swMinimize      = 6
	swRestore       = 9
	gwlpWndProc     = ^uintptr(3) // -4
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
	dropCaption(hwnd)
	// bindings run on the window's thread (WebView2 delivers the page's messages there)
	_ = w.Bind("swarmroomWindow", func(op string) bool {
		maxed := zoomed(hwnd)
		switch op {
		case "drag", "top":
			ht := uintptr(htCaption)
			if op == "top" {
				if maxed {
					return maxed
				}
				ht = htTop
			}
			releaseCapture.Call()
			postMessage.Call(hwnd, wmNCLButtonDown, ht, 0)
		case "min":
			showWindow.Call(hwnd, swMinimize)
		case "max":
			if maxed {
				showWindow.Call(hwnd, swRestore)
			} else {
				showWindow.Call(hwnd, swMaximize)
			}
			return !maxed
		case "close":
			postMessage.Call(hwnd, wmClose, 0, 0)
		}
		return maxed
	})
	w.Navigate(url)
	return w
}

func zoomed(hwnd uintptr) bool { r, _, _ := isZoomed.Call(hwnd); return r != 0 }

type rect struct{ left, top, right, bottom int32 }

var oldProc uintptr

// dropCaption removes the title bar and keeps the rest of the frame: the client area starts at
// the window's top edge, while the side and bottom resize borders (and the shadow, snapping and
// rounded corners) stay Windows' own. A maximized window keeps a top inset as wide as the side
// border, since Windows pushes that much of a maximized window off the screen.
func dropCaption(hwnd uintptr) {
	proc := syscall.NewCallback(func(h, msg, wp, lp uintptr) uintptr {
		if msg == wmNCCalcSize && wp != 0 {
			r := *(**rect)(unsafe.Pointer(&lp)) // NCCALCSIZE_PARAMS starts with the proposed window rect
			top, left := r.top, r.left
			res, _, _ := callWindowProc.Call(oldProc, h, msg, wp, lp)
			r.top = top
			if zoomed(h) {
				r.top += r.left - left
			}
			return res
		}
		res, _, _ := callWindowProc.Call(oldProc, h, msg, wp, lp)
		return res
	})
	oldProc, _, _ = setWindowLongPtr.Call(hwnd, gwlpWndProc, proc)
	const swpFrameChanged, swpNoMove, swpNoSize, swpNoZOrder = 0x0020, 0x0002, 0x0001, 0x0004
	setWindowPos.Call(hwnd, 0, 0, 0, 0, 0, swpFrameChanged|swpNoMove|swpNoSize|swpNoZOrder)
}

// raise brings the window to the front (restoring it if minimized).
func raise(w webview2.WebView) {
	w.Dispatch(func() {
		h := uintptr(w.Window())
		if r, _, _ := isIconic.Call(h); r != 0 {
			showWindow.Call(h, swRestore)
		}
		setForegroundWindow.Call(h)
	})
}
