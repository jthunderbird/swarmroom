package server

// The file browser's API. This computer's files are read in swarmroom itself, a remote host's
// through its agent (which runs there and reads that host's own files), so every host works the
// same whichever systems are on the two ends.

import (
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"

	"github.com/jthunderbird/swarmroom/internal/agent"
	"github.com/jthunderbird/swarmroom/internal/fsx"
)

// files is one computer's file operations.
type files interface {
	List(p string) (fsx.Listing, error)
	Op(verb, p, to string) error
	Get(p string) (rc io.ReadCloser, dir bool, size int64, err error)
	Put(p string, r io.Reader, size int64, overwrite bool, mtime int64) error
}

type localFiles struct{}

func (localFiles) List(p string) (fsx.Listing, error) { return fsx.List(p) }
func (localFiles) Op(verb, p, to string) error {
	switch verb {
	case "mkdir":
		return fsx.Mkdir(p)
	case "rename":
		return fsx.Rename(p, to)
	case "rm":
		return fsx.Remove(p)
	}
	return errors.New("unknown file operation")
}
func (localFiles) Get(p string) (io.ReadCloser, bool, int64, error) {
	dir, size, err := fsx.Stat(p)
	if err != nil {
		return nil, false, 0, err
	}
	pr, pw := io.Pipe()
	go func() { pw.CloseWithError(fsx.WriteTo(pw, p)) }()
	return pr, dir, size, nil
}
func (localFiles) Put(p string, r io.Reader, size int64, overwrite bool, mtime int64) error {
	return fsx.Create(p, r, size, overwrite, mtime)
}

type remoteFiles struct{ c *agent.Client }

func (f remoteFiles) List(p string) (fsx.Listing, error) { return f.c.FsList(p) }
func (f remoteFiles) Op(verb, p, to string) error        { return f.c.FsOp(verb, p, to) }
func (f remoteFiles) Get(p string) (io.ReadCloser, bool, int64, error) {
	return f.c.FsGet(p)
}
func (f remoteFiles) Put(p string, r io.Reader, size int64, overwrite bool, mtime int64) error {
	return f.c.FsPut(p, r, size, overwrite, mtime)
}

// filesOn returns the file operations for a host.
func (s *Server) filesOn(id string) (files, error) {
	h, ok := s.host(id)
	if !ok {
		return nil, errors.New("unknown host")
	}
	if h.Local() {
		return localFiles{}, nil
	}
	if agentsOff() {
		return nil, errors.New("browsing a remote host's files needs swarmroom's agent (it is turned off with --no-agent)")
	}
	c, err := s.agentFor(h)
	if err != nil {
		return nil, fmt.Errorf("swarmroom's agent on %s is not reachable: %v", h.Name, err)
	}
	return remoteFiles{c}, nil
}

func (s *Server) fsList(w http.ResponseWriter, r *http.Request) {
	f, err := s.filesOn(r.URL.Query().Get("host"))
	if err != nil {
		fail(w, 502, err)
		return
	}
	l, err := f.List(r.URL.Query().Get("path"))
	if err != nil {
		fail(w, 400, err)
		return
	}
	writeJSON(w, l)
}

func (s *Server) fsOp(w http.ResponseWriter, r *http.Request) {
	var req struct{ Host, Verb, Path, To string }
	if err := decode(r, &req); err != nil {
		fail(w, 400, err)
		return
	}
	f, err := s.filesOn(req.Host)
	if err != nil {
		fail(w, 502, err)
		return
	}
	if err := f.Op(req.Verb, req.Path, req.To); err != nil {
		fail(w, 400, err)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) fsGet(w http.ResponseWriter, r *http.Request) {
	f, err := s.filesOn(r.URL.Query().Get("host"))
	if err != nil {
		fail(w, 502, err)
		return
	}
	p := r.URL.Query().Get("path")
	rc, dir, size, err := f.Get(p)
	if err != nil {
		fail(w, 400, err)
		return
	}
	defer rc.Close()
	name := baseName(p)
	if dir {
		name += ".zip"
		w.Header().Set("Content-Type", "application/zip")
	} else {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	}
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	_, _ = io.Copy(w, rc)
}

func (s *Server) fsPut(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f, err := s.filesOn(q.Get("host"))
	if err != nil {
		fail(w, 502, err)
		return
	}
	if r.ContentLength < 0 {
		fail(w, 411, errors.New("upload needs a length"))
		return
	}
	mtime, _ := strconv.ParseInt(q.Get("mtime"), 10, 64)
	if err := f.Put(q.Get("path"), r.Body, r.ContentLength, q.Get("overwrite") == "1", mtime/1000); err != nil {
		fail(w, 400, err)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

// fsCopy copies files and folders from one host to another (or within one): drag from one file
// browser pane onto another. The bytes pass through swarmroom.
func (s *Server) fsCopy(w http.ResponseWriter, r *http.Request) {
	var req struct {
		FromHost, ToHost string
		Paths            []string // on FromHost
		To               string   // a folder on ToHost
		Overwrite        bool
	}
	if err := decode(r, &req); err != nil {
		fail(w, 400, err)
		return
	}
	src, err := s.filesOn(req.FromHost)
	if err != nil {
		fail(w, 502, err)
		return
	}
	dst, err := s.filesOn(req.ToHost)
	if err != nil {
		fail(w, 502, err)
		return
	}
	n := 0
	for _, p := range req.Paths {
		c, err := copyTree(src, dst, p, joinPath(req.To, baseName(p)), req.Overwrite)
		n += c
		if err != nil {
			fail(w, 400, fmt.Errorf("%s: %v", baseName(p), err))
			return
		}
	}
	writeJSON(w, map[string]int{"files": n})
}

func copyTree(src, dst files, from, to string, overwrite bool) (int, error) {
	l, err := src.List(from)
	if err != nil { // not a folder: a file
		rc, _, size, gerr := src.Get(from)
		if gerr != nil {
			return 0, gerr
		}
		defer rc.Close()
		return 1, dst.Put(to, rc, size, overwrite, 0)
	}
	if err := dst.Op("mkdir", to, ""); err != nil {
		return 0, err
	}
	n := 0
	for _, e := range l.Entries {
		c, err := copyTree(src, dst, joinPath(from, e.Name), joinPath(to, e.Name), overwrite)
		n += c
		if err != nil {
			return n, err
		}
	}
	return n, nil
}

// joinPath joins using the separator the path itself uses (a path never mixes styles).
func joinPath(dir, name string) string {
	sep := "/"
	if strings.Contains(dir, `\`) && !strings.Contains(dir, "/") {
		sep = `\`
	}
	return strings.TrimRight(dir, `/\`) + sep + name
}

func baseName(p string) string {
	p = strings.TrimRight(p, `/\`)
	if i := strings.LastIndexAny(p, `/\`); i >= 0 {
		p = p[i+1:]
	}
	if p == "" {
		return "files"
	}
	return path.Base(p)
}
