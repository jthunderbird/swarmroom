// Package browse is the browser pane: a headless Chrome (or Edge, or Chromium) on the computer
// swarmroom runs on, one browser tab per pane, shown in the page as a stream of screenshots
// (DevTools screencast) with the pane's mouse and keys sent back to it. Pages see the network
// from this computer, so a dev server on its localhost works from any device showing swarmroom.
package browse

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// ErrNoBrowser means no Chrome, Edge or Chromium was found (Install can fetch one).
var ErrNoBrowser = errors.New("no Chrome, Edge or Chromium found on this computer")

const (
	tabIdle     = 30 * time.Minute // a tab nobody has shown for this long is closed
	browserIdle = 2 * time.Minute  // the browser ends this long after its last tab
)

// Manager runs the browser and its tabs.
type Manager struct {
	cacheDir, profile string

	mu        sync.Mutex
	cmd       *exec.Cmd
	c         *cdp
	starting  chan struct{} // closed when a start attempt ends
	startErr  error
	tabs      map[string]*Tab // by pane id
	byTarget  map[string]*Tab
	bySession map[string]*Tab
	popups    map[string]*Tab // a page a tab opened (target=_blank, window.open) -> that tab
	stopAt    time.Time
}

// New makes a manager; the browser starts with the first tab. Its profile (cookies, logins) is
// kept in profileDir.
func New(cacheDir, profileDir string) *Manager {
	m := &Manager{cacheDir: cacheDir, profile: profileDir, tabs: map[string]*Tab{}, byTarget: map[string]*Tab{}, bySession: map[string]*Tab{}, popups: map[string]*Tab{}}
	go m.reap()
	return m
}

// Close ends the browser.
func (m *Manager) Close() {
	m.mu.Lock()
	cmd := m.cmd
	m.mu.Unlock()
	kill(cmd)
}

// browser returns the running browser connection, starting the browser if needed.
func (m *Manager) browser() (*cdp, error) {
	for {
		m.mu.Lock()
		if m.c != nil {
			c := m.c
			m.mu.Unlock()
			return c, nil
		}
		if ch := m.starting; ch != nil {
			m.mu.Unlock()
			<-ch
			m.mu.Lock()
			err := m.startErr
			m.mu.Unlock()
			if err != nil {
				return nil, err
			}
			continue
		}
		ch := make(chan struct{})
		m.starting = ch
		m.mu.Unlock()
		err := m.start()
		m.mu.Lock()
		m.startErr, m.starting = err, nil
		m.mu.Unlock()
		close(ch)
		if err != nil {
			return nil, err
		}
	}
}

func (m *Manager) start() error {
	bin := Find(m.cacheDir)
	if bin == "" {
		return ErrNoBrowser
	}
	_ = os.MkdirAll(m.profile, 0o700)
	args := []string{
		"--user-data-dir=" + m.profile,
		"--no-first-run", "--no-default-browser-check", "--mute-audio",
		"--hide-crash-restore-bubble", "--disable-features=Translate,MediaRouter",
		"--password-store=basic", "--use-mock-keychain",
		// a dev browser: self-signed and other invalid certificates (a local app on https)
		// load without the warning page, which a streamed headless browser cannot click past
		"--ignore-certificate-errors",
	}
	if strings.Contains(strings.ToLower(filepath.Base(bin)), "headless") {
		args = append(args, "--headless")
	} else {
		args = append(args, "--headless=new")
	}
	if runtime.GOOS == "linux" && os.Geteuid() == 0 {
		args = append(args, "--no-sandbox") // Chrome refuses to run as root otherwise
	}
	args = append(args, "about:blank")
	cmd, write, read, err := launch(bin, args)
	if err != nil {
		return err
	}
	c := newCDP(write)
	c.onEvent = m.event
	go c.run(read)
	go func() {
		<-c.done
		_ = cmd.Wait()
		m.gone(c)
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := c.call(ctx, "", "Target.setDiscoverTargets", map[string]any{"discover": true}, nil); err != nil {
		kill(cmd)
		return err
	}
	_ = c.call(ctx, "", "Browser.setDownloadBehavior", map[string]any{"behavior": "deny"}, nil)
	m.mu.Lock()
	m.cmd, m.c = cmd, c
	m.mu.Unlock()
	return nil
}

// gone: the browser ended. Its tabs are gone with it; viewers reconnect and open them again.
func (m *Manager) gone(c *cdp) {
	m.mu.Lock()
	if m.c != c {
		m.mu.Unlock()
		return
	}
	tabs := m.tabs
	m.c, m.cmd = nil, nil
	m.tabs, m.byTarget, m.bySession, m.popups = map[string]*Tab{}, map[string]*Tab{}, map[string]*Tab{}, map[string]*Tab{}
	m.mu.Unlock()
	for _, t := range tabs {
		t.end()
	}
}

// tabEvents are the page events a tab acts on; the rest (console messages and so on) are
// dropped before they can fill its queue.
var tabEvents = map[string]bool{
	"Page.screencastFrame": true, "Page.javascriptDialogOpening": true,
	"Page.frameStartedLoading": true, "Page.frameStoppedLoading": true,
	"Page.navigatedWithinDocument": true, "Page.frameNavigated": true,
	"Runtime.bindingCalled": true,
}

// titleJS reports the page's title whenever it changes (Chrome only reports the title it had
// when it finished loading).
const titleJS = `(() => { if (window.top !== window) return; let last = null;
  setInterval(() => { if (document.title !== last) { last = document.title; try { __srTitle(last); } catch (e) {} } }, 700); })()`

// event runs on the reading goroutine: hand it on without blocking.
func (m *Manager) event(method, session string, params json.RawMessage) {
	if session != "" {
		if !tabEvents[method] {
			return
		}
		m.mu.Lock()
		t := m.bySession[session]
		m.mu.Unlock()
		if t != nil {
			select {
			case t.ev <- event{method, params}:
			default: // a stuck tab: drop rather than stall every tab
			}
		}
		return
	}
	switch method {
	case "Target.targetCreated", "Target.targetInfoChanged":
		var p struct {
			TargetInfo struct {
				TargetID string `json:"targetId"`
				Type     string `json:"type"`
				OpenerID string `json:"openerId"`
				URL      string `json:"url"`
				Title    string `json:"title"`
			} `json:"targetInfo"`
		}
		if json.Unmarshal(params, &p) != nil {
			return
		}
		ti := p.TargetInfo
		m.mu.Lock()
		if t := m.byTarget[ti.OpenerID]; t != nil && ti.Type == "page" && method == "Target.targetCreated" {
			m.popups[ti.TargetID] = t
		}
		opener := m.popups[ti.TargetID]
		t := m.byTarget[ti.TargetID]
		c := m.c
		m.mu.Unlock()
		if opener != nil && ti.URL != "" && ti.URL != "about:blank" {
			// one pane is one tab: a page opened in a new tab or window opens here instead
			m.mu.Lock()
			delete(m.popups, ti.TargetID)
			m.mu.Unlock()
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				if c != nil {
					_ = c.call(ctx, "", "Target.closeTarget", map[string]any{"targetId": ti.TargetID}, nil)
				}
				opener.navigate(ti.URL)
			}()
		}
		if t != nil {
			select {
			case t.ev <- event{"info", params}:
			default:
			}
		}
	case "Target.targetDestroyed":
		var p struct {
			TargetID string `json:"targetId"`
		}
		_ = json.Unmarshal(params, &p)
		m.mu.Lock()
		delete(m.popups, p.TargetID)
		t := m.byTarget[p.TargetID]
		m.mu.Unlock()
		if t != nil {
			m.drop(t)
			t.end()
		}
	}
}

func (m *Manager) drop(t *Tab) {
	m.mu.Lock()
	if m.tabs[t.id] == t {
		delete(m.tabs, t.id)
	}
	delete(m.byTarget, t.target)
	delete(m.bySession, t.session)
	if len(m.tabs) == 0 {
		m.stopAt = time.Now().Add(browserIdle)
	}
	m.mu.Unlock()
}

// reap closes tabs nobody has shown for a while, and the browser once it has no tabs.
func (m *Manager) reap() {
	for range time.Tick(30 * time.Second) {
		m.mu.Lock()
		var idle []*Tab
		for _, t := range m.tabs {
			if t.idleSince().After(time.Time{}) && time.Since(t.idleSince()) > tabIdle {
				idle = append(idle, t)
			}
		}
		m.mu.Unlock()
		for _, t := range idle {
			m.closeTab(t)
		}
		m.mu.Lock()
		cmd := m.cmd
		stop := cmd != nil && len(m.tabs) == 0 && !m.stopAt.IsZero() && time.Now().After(m.stopAt)
		m.mu.Unlock()
		if stop {
			kill(cmd)
		}
	}
}

// tab returns the tab for pane id, opening it at startURL if it is not open.
func (m *Manager) tab(id, startURL string) (*Tab, error) {
	m.mu.Lock()
	if t := m.tabs[id]; t != nil {
		m.mu.Unlock()
		return t, nil
	}
	m.mu.Unlock()
	c, err := m.browser()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var created struct {
		TargetID string `json:"targetId"`
	}
	if err := c.call(ctx, "", "Target.createTarget", map[string]any{"url": "about:blank"}, &created); err != nil {
		return nil, err
	}
	var att struct {
		SessionID string `json:"sessionId"`
	}
	if err := c.call(ctx, "", "Target.attachToTarget", map[string]any{"targetId": created.TargetID, "flatten": true}, &att); err != nil {
		return nil, err
	}
	t := &Tab{m: m, c: c, id: id, target: created.TargetID, session: att.SessionID, ev: make(chan event, 2048), viewers: map[*viewer]struct{}{}, w: 1024, h: 768, dpr: 1, idle: time.Now()}
	m.mu.Lock()
	if old := m.tabs[id]; old != nil { // opened twice at once: keep the first
		m.mu.Unlock()
		_ = c.call(ctx, "", "Target.closeTarget", map[string]any{"targetId": created.TargetID}, nil)
		return old, nil
	}
	m.tabs[id], m.byTarget[t.target], m.bySession[t.session] = t, t, t
	m.stopAt = time.Time{}
	m.mu.Unlock()
	go t.loop()
	_ = t.call(ctx, "Page.enable", nil, nil)
	_ = t.call(ctx, "Runtime.addBinding", map[string]any{"name": "__srTitle"}, nil)
	_ = t.call(ctx, "Page.addScriptToEvaluateOnNewDocument", map[string]any{"source": titleJS}, nil)
	_ = t.call(ctx, "Runtime.enable", nil, nil)
	t.applySize(ctx)
	if u := normalize(startURL); u != "" {
		t.navigate(u)
	}
	return t, nil
}

func (m *Manager) closeTab(t *Tab) {
	m.drop(t)
	t.end()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = t.c.call(ctx, "", "Target.closeTarget", map[string]any{"targetId": t.target}, nil)
}

// ---- one tab ----

type event struct {
	method string
	params json.RawMessage
}

type viewer struct {
	out chan frame  // a frame (jpeg)
	txt chan []byte // a JSON message
}

// frame is one screenshot on its way to a viewer; sent is marked done once it is written.
type frame struct {
	b    []byte
	sent *sync.WaitGroup
}

// Tab is one browser tab, shown in one pane (and on every device showing that pane).
type Tab struct {
	m               *Manager
	c               *cdp
	id              string
	target, session string
	ev              chan event
	mu              sync.Mutex
	viewers         map[*viewer]struct{}
	frame           []byte
	url, title      string
	back, fwd, busy bool
	errURL, errText string // the last page that could not be loaded, and why
	w, h            int
	dpr             float64
	casting, ended  bool
	idle            time.Time // when the last viewer left; zero while shown
}

func (t *Tab) call(ctx context.Context, method string, params, out any) error {
	return t.c.call(ctx, t.session, method, params, out)
}

func (t *Tab) idleSince() time.Time {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.idle
}

// end tells the viewers the tab is gone.
func (t *Tab) end() {
	t.mu.Lock()
	if t.ended {
		t.mu.Unlock()
		return
	}
	t.ended = true
	vs := t.viewers
	t.viewers = map[*viewer]struct{}{}
	t.mu.Unlock()
	for v := range vs {
		close(v.txt)
	}
}

func (t *Tab) state() []byte {
	m := map[string]any{"t": "state", "url": t.url, "title": t.title, "back": t.back, "fwd": t.fwd, "busy": t.busy, "where": hostname}
	if t.errText != "" {
		m["err"], m["errURL"] = t.errText, t.errURL
	}
	b, _ := json.Marshal(m)
	return b
}

func (t *Tab) broadcast(b []byte) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for v := range t.viewers {
		select {
		case v.txt <- b:
		default:
		}
	}
}

// sendFrame hands a frame to every viewer; the result is done when all have written it.
func (t *Tab) sendFrame(b []byte) *sync.WaitGroup {
	wg := &sync.WaitGroup{}
	t.mu.Lock()
	defer t.mu.Unlock()
	for v := range t.viewers {
		wg.Add(1)
		select {
		case v.out <- frame{b, wg}:
		default: // still busy with the last one: skip this frame (the next replaces it)
			wg.Done()
		}
	}
	return wg
}

func (t *Tab) sendState() {
	t.mu.Lock()
	b := t.state()
	t.mu.Unlock()
	t.broadcast(b)
}

// loop handles the tab's events one at a time.
func (t *Tab) loop() {
	ctx := context.Background()
	for e := range t.ev {
		switch e.method {
		case "Page.screencastFrame":
			var p struct {
				Data      string `json:"data"`
				SessionID int    `json:"sessionId"`
			}
			if json.Unmarshal(e.params, &p) != nil {
				continue
			}
			b, err := base64.StdEncoding.DecodeString(p.Data)
			if err != nil {
				b = nil
			}
			var sent *sync.WaitGroup
			if b != nil {
				t.mu.Lock()
				t.frame = b
				t.mu.Unlock()
				sent = t.sendFrame(b)
			}
			// The browser sends the next frame only after this one is acknowledged. Acknowledge
			// it once the viewers have it: on a slow connection frames then come as fast as
			// they can be shown, instead of piling up and lagging behind the page.
			go func(id int) {
				if sent != nil {
					done := make(chan struct{})
					go func() { sent.Wait(); close(done) }()
					select {
					case <-done:
					case <-time.After(2 * time.Second):
					}
				}
				c, cancel := context.WithTimeout(ctx, 5*time.Second)
				_ = t.call(c, "Page.screencastFrameAck", map[string]any{"sessionId": id}, nil)
				cancel()
			}(p.SessionID)
		case "Page.javascriptDialogOpening":
			// nobody can answer a dialog in a headless browser: accept it so the page goes on
			go func() {
				c, cancel := context.WithTimeout(ctx, 5*time.Second)
				_ = t.call(c, "Page.handleJavaScriptDialog", map[string]any{"accept": true}, nil)
				cancel()
			}()
		case "Page.frameStartedLoading", "Page.frameStoppedLoading":
			var p struct {
				FrameID string `json:"frameId"`
			}
			_ = json.Unmarshal(e.params, &p)
			if p.FrameID == t.target {
				t.mu.Lock()
				t.busy = e.method == "Page.frameStartedLoading"
				t.mu.Unlock()
				t.history(ctx)
			}
		case "Page.navigatedWithinDocument", "Page.frameNavigated":
			if e.method == "Page.frameNavigated" {
				// the browser's own error page (a link that failed) has unreachableUrl; any
				// other page in the main frame clears a shown error
				var p struct {
					Frame struct {
						ParentID       string `json:"parentId"`
						UnreachableURL string `json:"unreachableUrl"`
					} `json:"frame"`
				}
				if json.Unmarshal(e.params, &p) == nil && p.Frame.ParentID == "" {
					t.mu.Lock()
					if p.Frame.UnreachableURL != "" {
						if t.errText == "" { // keep the reason Page.navigate gave
							t.errURL, t.errText = p.Frame.UnreachableURL, "net::ERR_FAILED"
						}
					} else {
						t.errURL, t.errText = "", ""
					}
					t.mu.Unlock()
				}
			}
			t.history(ctx)
		case "Runtime.bindingCalled":
			var p struct {
				Name    string `json:"name"`
				Payload string `json:"payload"`
			}
			if json.Unmarshal(e.params, &p) == nil && p.Name == "__srTitle" {
				t.mu.Lock()
				changed := t.title != p.Payload
				t.title = p.Payload
				t.mu.Unlock()
				if changed {
					t.sendState()
				}
			}
		case "info":
			var p struct {
				TargetInfo struct {
					URL   string `json:"url"`
					Title string `json:"title"`
				} `json:"targetInfo"`
			}
			if json.Unmarshal(e.params, &p) == nil {
				t.mu.Lock()
				t.url, t.title = p.TargetInfo.URL, p.TargetInfo.Title
				t.mu.Unlock()
				t.sendState()
			}
		}
	}
}

func (t *Tab) history(ctx context.Context) {
	c, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var h struct {
		CurrentIndex int `json:"currentIndex"`
		Entries      []struct {
			URL   string `json:"url"`
			Title string `json:"title"`
		} `json:"entries"`
	}
	if t.call(c, "Page.getNavigationHistory", nil, &h) != nil {
		return
	}
	t.mu.Lock()
	t.back, t.fwd = false, h.CurrentIndex < len(h.Entries)-1
	for i := 0; i < h.CurrentIndex && i < len(h.Entries); i++ {
		if h.Entries[i].URL != "about:blank" {
			t.back = true // not just the blank page the tab started on
		}
	}
	if h.CurrentIndex >= 0 && h.CurrentIndex < len(h.Entries) {
		t.url, t.title = h.Entries[h.CurrentIndex].URL, h.Entries[h.CurrentIndex].Title
	}
	t.mu.Unlock()
	t.sendState()
}

func (t *Tab) navigate(u string) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var r struct {
		ErrorText string `json:"errorText"`
	}
	err := t.call(ctx, "Page.navigate", map[string]any{"url": u}, &r)
	if err == nil && r.ErrorText == "" {
		return
	}
	if r.ErrorText == "" {
		r.ErrorText = err.Error()
	}
	t.mu.Lock()
	t.errURL, t.errText = u, r.ErrorText
	t.mu.Unlock()
	t.sendState()
}

// hostname names this computer in the pane ("the browser runs on ...").
var hostname = func() string { h, _ := os.Hostname(); return h }()

func (t *Tab) go_(delta int) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var h struct {
		CurrentIndex int `json:"currentIndex"`
		Entries      []struct {
			ID int `json:"id"`
		} `json:"entries"`
	}
	if t.call(ctx, "Page.getNavigationHistory", nil, &h) != nil {
		return
	}
	i := h.CurrentIndex + delta
	if i < 0 || i >= len(h.Entries) {
		return
	}
	_ = t.call(ctx, "Page.navigateToHistoryEntry", map[string]any{"entryId": h.Entries[i].ID}, nil)
}

// applySize sets the page's viewport to the pane's size and (re)starts the screencast at it.
func (t *Tab) applySize(ctx context.Context) {
	t.mu.Lock()
	w, h, dpr, cast := t.w, t.h, t.dpr, len(t.viewers) > 0
	t.mu.Unlock()
	_ = t.call(ctx, "Emulation.setDeviceMetricsOverride", map[string]any{"width": w, "height": h, "deviceScaleFactor": dpr, "mobile": false}, nil)
	t.cast(ctx, cast, true)
}

// cast starts or stops the screencast (restart: start again even if running, for a new size).
func (t *Tab) cast(ctx context.Context, on, restart bool) {
	t.mu.Lock()
	running, w, h, dpr := t.casting, t.w, t.h, t.dpr
	t.casting = on
	t.mu.Unlock()
	if running && (!on || restart) {
		_ = t.call(ctx, "Page.stopScreencast", nil, nil)
	}
	if on && (!running || restart) {
		_ = t.call(ctx, "Page.startScreencast", map[string]any{"format": "jpeg", "quality": 70, "maxWidth": int(float64(w) * dpr), "maxHeight": int(float64(h) * dpr), "everyNthFrame": 1}, nil)
	}
}

// input is one message from a viewer.
type input struct {
	T          string   `json:"t"`
	Type       string   `json:"type"`
	X          float64  `json:"x"`
	Y          float64  `json:"y"`
	Button     string   `json:"button"`
	Buttons    int      `json:"buttons"`
	ClickCount int      `json:"clickCount"`
	DX         float64  `json:"dx"`
	DY         float64  `json:"dy"`
	Mods       int      `json:"mods"`
	Key        string   `json:"key"`
	Code       string   `json:"code"`
	KeyCode    int      `json:"keyCode"`
	Text       string   `json:"text"`
	Commands   []string `json:"commands"`
	URL        string   `json:"url"`
	W          int      `json:"w"`
	H          int      `json:"h"`
	DPR        float64  `json:"dpr"`
}

const selectionJS = `(() => { const a = document.activeElement;
  if (a && (a.tagName === 'TEXTAREA' || a.tagName === 'INPUT') && typeof a.selectionStart === 'number') return a.value.slice(a.selectionStart, a.selectionEnd);
  return String(getSelection() || ''); })()`

func (t *Tab) handle(ctx context.Context, v *viewer, in input) {
	switch in.T {
	case "mouse":
		p := map[string]any{"type": in.Type, "x": in.X, "y": in.Y, "modifiers": in.Mods, "button": in.Button, "buttons": in.Buttons, "clickCount": in.ClickCount}
		_ = t.call(ctx, "Input.dispatchMouseEvent", p, nil)
	case "wheel":
		_ = t.call(ctx, "Input.dispatchMouseEvent", map[string]any{"type": "mouseWheel", "x": in.X, "y": in.Y, "deltaX": in.DX, "deltaY": in.DY, "modifiers": in.Mods}, nil)
	case "key":
		p := map[string]any{"type": in.Type, "modifiers": in.Mods, "key": in.Key, "code": in.Code, "windowsVirtualKeyCode": in.KeyCode, "nativeVirtualKeyCode": in.KeyCode}
		if in.Text != "" {
			p["text"], p["unmodifiedText"] = in.Text, in.Text
		}
		if len(in.Commands) > 0 {
			p["commands"] = in.Commands
		}
		_ = t.call(ctx, "Input.dispatchKeyEvent", p, nil)
	case "text":
		_ = t.call(ctx, "Input.insertText", map[string]any{"text": in.Text}, nil)
	case "copy":
		var r struct {
			Result struct {
				Value string `json:"value"`
			} `json:"result"`
		}
		if t.call(ctx, "Runtime.evaluate", map[string]any{"expression": selectionJS, "returnByValue": true}, &r) == nil && r.Result.Value != "" {
			b, _ := json.Marshal(map[string]any{"t": "copy", "text": r.Result.Value})
			t.mu.Lock()
			if _, ok := t.viewers[v]; ok {
				select {
				case v.txt <- b:
				default:
				}
			}
			t.mu.Unlock()
		}
	case "nav":
		if u := normalize(in.URL); u != "" {
			t.navigate(u)
		}
	case "back":
		t.go_(-1)
	case "fwd":
		t.go_(1)
	case "reload":
		_ = t.call(ctx, "Page.reload", nil, nil)
	case "stop":
		_ = t.call(ctx, "Page.stopLoading", nil, nil)
	case "size":
		if in.W < 50 || in.H < 50 {
			return
		}
		dpr := in.DPR
		if dpr < 1 {
			dpr = 1
		}
		if dpr > 1.5 {
			dpr = 1.5 // sharp enough on a high-density screen, and far fewer bytes per frame
		}
		in.W, in.H = min(in.W, 4096), min(in.H, 4096)
		t.mu.Lock()
		same := t.w == in.W && t.h == in.H && t.dpr == dpr
		t.w, t.h, t.dpr = in.W, in.H, dpr
		t.mu.Unlock()
		if !same {
			t.applySize(ctx)
		}
	}
}

// normalize turns what was typed in the address bar into a URL: a scheme is added to an address
// (http for this computer and the local network, https otherwise); anything else is a search.
func normalize(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if strings.Contains(s, "://") || strings.HasPrefix(s, "about:") || strings.HasPrefix(s, "data:") {
		return s
	}
	if strings.ContainsAny(s, " \t") {
		return "https://duckduckgo.com/?q=" + url.QueryEscape(s)
	}
	host := s
	if i := strings.IndexAny(host, "/?#"); i >= 0 {
		host = host[:i]
	}
	h := host
	if hh, _, err := net.SplitHostPort(host); err == nil {
		h = hh
	}
	if h == "localhost" || strings.HasSuffix(h, ".localhost") || strings.HasSuffix(h, ".local") || strings.HasSuffix(h, ".lan") || net.ParseIP(strings.Trim(h, "[]")) != nil {
		return "http://" + s
	}
	if !strings.Contains(h, ".") {
		if h != host { // name:port
			return "http://" + s
		}
		return "https://duckduckgo.com/?q=" + url.QueryEscape(s)
	}
	return "https://" + s
}

// ---- HTTP ----

// Serve is the pane's websocket: GET ?id=<pane>&url=<start url>.
func (m *Manager) Serve(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	if id == "" {
		http.Error(w, "missing id", 400)
		return
	}
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	c.SetReadLimit(4 << 20)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	t, err := m.tab(id, r.URL.Query().Get("url"))
	if err != nil {
		code := "error"
		if errors.Is(err, ErrNoBrowser) {
			code = "nobrowser"
		}
		b, _ := json.Marshal(map[string]any{"t": "error", "code": code, "msg": err.Error(), "canInstall": CanInstall()})
		_ = c.Write(ctx, websocket.MessageText, b)
		c.Close(websocket.StatusNormalClosure, code)
		return
	}
	v := &viewer{out: make(chan frame, 1), txt: make(chan []byte, 64)}
	t.mu.Lock()
	if t.ended {
		t.mu.Unlock()
		c.Close(websocket.StatusNormalClosure, "gone")
		return
	}
	first := len(t.viewers) == 0
	t.viewers[v] = struct{}{}
	t.idle = time.Time{}
	last, st := t.frame, t.state()
	t.mu.Unlock()
	v.txt <- st
	if last != nil {
		v.out <- frame{b: last}
	}
	if first {
		t.cast(ctx, true, false)
	}
	defer func() {
		t.mu.Lock()
		delete(t.viewers, v)
		last := len(t.viewers) == 0 && !t.ended
		if last {
			t.idle = time.Now()
		}
		t.mu.Unlock()
		// a frame it never wrote must not hold up the browser's next one
		select {
		case f := <-v.out:
			if f.sent != nil {
				f.sent.Done()
			}
		default:
		}
		if last {
			cctx, ccancel := context.WithTimeout(context.Background(), 5*time.Second)
			t.cast(cctx, false, false)
			ccancel()
		}
	}()
	go func() {
		defer cancel()
		for {
			_, b, err := c.Read(ctx)
			if err != nil {
				return
			}
			var in input
			if json.Unmarshal(b, &in) == nil {
				t.handle(ctx, v, in)
			}
		}
	}()
	for {
		select {
		case <-ctx.Done():
			c.Close(websocket.StatusNormalClosure, "")
			return
		case b, ok := <-v.txt:
			if !ok {
				c.Close(websocket.StatusNormalClosure, "gone")
				return
			}
			if c.Write(ctx, websocket.MessageText, b) != nil {
				return
			}
		case f := <-v.out:
			err := c.Write(ctx, websocket.MessageBinary, f.b)
			if f.sent != nil {
				f.sent.Done()
			}
			if err != nil {
				return
			}
		}
	}
}

// CloseTab closes a pane's tab: DELETE ?id=<pane>.
func (m *Manager) CloseTab(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	t := m.tabs[r.URL.Query().Get("id")]
	m.mu.Unlock()
	if t != nil {
		m.closeTab(t)
	}
	w.WriteHeader(204)
}

// InstallHandler downloads a browser for the pane: POST.
func (m *Manager) InstallHandler(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
	defer cancel()
	p, err := Install(ctx, m.cacheDir)
	w.Header().Set("Content-Type", "application/json")
	if err != nil {
		w.WriteHeader(500)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]string{"browser": p})
}
