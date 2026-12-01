// Package hive starts hivewire (https://github.com/jthunderbird/hivewire) next to swarmroom and
// serves its web UI under /hivewire/ so it works through the same address (and the same login)
// as the rest of the app.
package hive

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Status is shown in the UI.
type Status struct {
	Running bool   `json:"running"`
	Binary  string `json:"binary,omitempty"`
	Port    int    `json:"port,omitempty"`
	Error   string `json:"error,omitempty"`
}

// Hive supervises one hivewire process.
type Hive struct {
	mu     sync.Mutex
	st     Status
	proxy  *httputil.ReverseProxy
	cancel context.CancelFunc
}

// Find locates the hivewire binary: an explicit path, then PATH, then next to swarmroom.
func Find(explicit string) string {
	if explicit != "" {
		return explicit
	}
	name := "hivewire"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	if exe, err := os.Executable(); err == nil {
		p := filepath.Join(filepath.Dir(exe), name)
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

func freePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

// Start launches hivewire (web only, bound to localhost) and keeps it running.
func Start(binary string) *Hive {
	h := &Hive{}
	if binary == "" {
		h.st.Error = "hivewire not found: put it on PATH, next to swarmroom, or pass --hivewire"
		return h
	}
	port, err := freePort()
	if err != nil {
		h.st.Error = err.Error()
		return h
	}
	h.st.Binary, h.st.Port = binary, port
	target, _ := url.Parse("http://127.0.0.1:" + strconv.Itoa(port))
	p := httputil.NewSingleHostReverseProxy(target)
	p.FlushInterval = -1 // server-sent events
	p.ModifyResponse = rewrite
	p.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
		http.Error(w, "hivewire is not running: "+h.Status().Error, http.StatusBadGateway)
	}
	h.proxy = p
	ctx, cancel := context.WithCancel(context.Background())
	h.cancel = cancel
	go h.supervise(ctx)
	return h
}

func (h *Hive) supervise(ctx context.Context) {
	for ctx.Err() == nil {
		h.mu.Lock()
		bin, port := h.st.Binary, h.st.Port
		h.mu.Unlock()
		cmd := exec.CommandContext(ctx, bin, "--tui=false", "--addr", "127.0.0.1", "--port", strconv.Itoa(port))
		var errb bytes.Buffer
		cmd.Stderr = &tail{b: &errb}
		cmd.Stdout = io.Discard
		if err := cmd.Start(); err != nil {
			h.set(false, err.Error())
			return
		}
		h.set(true, "")
		err := cmd.Wait()
		if ctx.Err() != nil {
			return
		}
		msg := strings.TrimSpace(errb.String())
		if i := strings.LastIndex(msg, "\n"); i >= 0 {
			msg = msg[i+1:]
		}
		h.set(false, fmt.Sprintf("hivewire exited (%v) %s; restarting", err, msg))
		log.Printf("hivewire: %s", h.Status().Error)
		time.Sleep(5 * time.Second)
	}
}

func (h *Hive) set(running bool, e string) {
	h.mu.Lock()
	h.st.Running, h.st.Error = running, e
	h.mu.Unlock()
}

// Status returns the current status.
func (h *Hive) Status() Status {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.st
}

// Stop ends hivewire.
func (h *Hive) Stop() {
	if h.cancel != nil {
		h.cancel()
	}
}

// ServeHTTP serves hivewire's UI; mount it with the /hivewire prefix stripped.
func (h *Hive) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if h.proxy == nil {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprintf(w, `<body style="font:14px system-ui;background:#0b0e13;color:#aab;padding:40px">%s</body>`, h.Status().Error)
		return
	}
	h.proxy.ServeHTTP(w, r)
}

// rewrite makes hivewire's absolute /api/ calls relative so they resolve under /hivewire/.
func rewrite(res *http.Response) error {
	if !strings.HasSuffix(res.Request.URL.Path, ".js") {
		return nil
	}
	body, err := io.ReadAll(res.Body)
	res.Body.Close()
	if err != nil {
		return err
	}
	for _, q := range []string{"'", `"`, "`"} {
		body = bytes.ReplaceAll(body, []byte(q+"/api/"), []byte(q+"api/"))
	}
	res.Body = io.NopCloser(bytes.NewReader(body))
	res.ContentLength = int64(len(body))
	res.Header.Set("Content-Length", strconv.Itoa(len(body)))
	res.Header.Del("ETag")
	return nil
}

// tail keeps the last few KB of a stream.
type tail struct{ b *bytes.Buffer }

func (t *tail) Write(p []byte) (int, error) {
	t.b.Write(p)
	if t.b.Len() > 8<<10 {
		rest := append([]byte(nil), t.b.Bytes()[t.b.Len()-4<<10:]...)
		t.b.Reset()
		t.b.Write(rest)
	}
	return len(p), nil
}
