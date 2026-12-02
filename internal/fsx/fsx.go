// Package fsx is the file browser's view of one computer's files: list a folder, make, rename and
// delete, and stream a file (or a whole folder as a zip) out and in. It runs on the computer whose
// files they are: in swarmroom for this computer, in the agent for a remote host. Paths are that
// computer's own (C:\Users\me on Windows, /home/me on Linux and macOS).
package fsx

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

// Entry is one file or folder in a listing.
type Entry struct {
	Name  string `json:"name"`
	Dir   bool   `json:"dir"`
	Size  int64  `json:"size"`
	Mtime int64  `json:"mtime"` // unix seconds
	Link  bool   `json:"link,omitempty"`
	Hide  bool   `json:"hide,omitempty"` // dot file
}

// Listing is a folder and what is in it.
type Listing struct {
	Path    string  `json:"path"`   // cleaned, absolute
	Parent  string  `json:"parent"` // "" at the top
	Home    string  `json:"home"`
	Sep     string  `json:"sep"`
	Entries []Entry `json:"entries"`
}

// Drives is the path that stands for the list of drives on Windows.
const Drives = "drives:"

// Home is the user's home folder.
func Home() string {
	h, err := os.UserHomeDir()
	if err != nil || h == "" {
		return string(filepath.Separator)
	}
	return h
}

// Resolve turns what the browser sends into a path: "" is home, and "~" starts at home.
func Resolve(p string) string {
	switch {
	case p == "":
		return Home()
	case p == "~":
		return Home()
	case strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`):
		return filepath.Join(Home(), p[2:])
	}
	return filepath.Clean(p)
}

// List lists a folder, folders first, then by name.
func List(p string) (Listing, error) {
	l := Listing{Home: Home(), Sep: string(filepath.Separator), Entries: []Entry{}}
	if runtime.GOOS == "windows" && p == Drives {
		l.Path = Drives
		for c := 'A'; c <= 'Z'; c++ {
			d := string(c) + `:\`
			if st, err := os.Stat(d); err == nil {
				l.Entries = append(l.Entries, Entry{Name: d, Dir: true, Mtime: st.ModTime().Unix()})
			}
		}
		return l, nil
	}
	p = Resolve(p)
	if !filepath.IsAbs(p) {
		return l, fmt.Errorf("not an absolute path: %s", p)
	}
	des, err := os.ReadDir(p)
	if err != nil {
		return l, err
	}
	l.Path = p
	if parent := filepath.Dir(p); parent != p {
		l.Parent = parent
	} else if runtime.GOOS == "windows" {
		l.Parent = Drives
	}
	for _, de := range des {
		e := Entry{Name: de.Name(), Hide: strings.HasPrefix(de.Name(), ".")}
		info, err := de.Info()
		if err != nil {
			continue // vanished while listing
		}
		e.Dir, e.Size, e.Mtime = info.IsDir(), info.Size(), info.ModTime().Unix()
		if info.Mode()&fs.ModeSymlink != 0 {
			e.Link = true
			if st, err := os.Stat(filepath.Join(p, de.Name())); err == nil { // follow it for the type
				e.Dir, e.Size, e.Mtime = st.IsDir(), st.Size(), st.ModTime().Unix()
			}
		}
		if e.Dir {
			e.Size = 0
		}
		l.Entries = append(l.Entries, e)
	}
	sort.Slice(l.Entries, func(i, j int) bool {
		a, b := l.Entries[i], l.Entries[j]
		if a.Dir != b.Dir {
			return a.Dir
		}
		return strings.ToLower(a.Name) < strings.ToLower(b.Name)
	})
	return l, nil
}

func abs(p string) (string, error) {
	p = Resolve(p)
	if !filepath.IsAbs(p) {
		return "", fmt.Errorf("not an absolute path: %s", p)
	}
	return p, nil
}

// Mkdir makes a folder (and any missing parents).
func Mkdir(p string) error {
	p, err := abs(p)
	if err != nil {
		return err
	}
	return os.MkdirAll(p, 0o755)
}

// Rename moves a file or folder to a new path; it never replaces an existing one.
func Rename(from, to string) error {
	from, err := abs(from)
	if err != nil {
		return err
	}
	to, err = abs(to)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(to); err == nil {
		return fmt.Errorf("%s already exists", filepath.Base(to))
	}
	return os.Rename(from, to)
}

// Remove deletes a file, or a folder and everything in it. It refuses a root.
func Remove(p string) error {
	p, err := abs(p)
	if err != nil {
		return err
	}
	if filepath.Dir(p) == p || p == Home() {
		return errors.New("refusing to delete " + p)
	}
	return os.RemoveAll(p)
}

// Stat tells whether p is a folder, and its size if not.
func Stat(p string) (dir bool, size int64, err error) {
	p, err = abs(p)
	if err != nil {
		return
	}
	st, err := os.Stat(p)
	if err != nil {
		return
	}
	return st.IsDir(), st.Size(), nil
}

// WriteTo streams p to w: a file as it is, a folder as a zip of its contents.
func WriteTo(w io.Writer, p string) error {
	p, err := abs(p)
	if err != nil {
		return err
	}
	st, err := os.Stat(p)
	if err != nil {
		return err
	}
	if !st.IsDir() {
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		defer f.Close()
		_, err = io.Copy(w, f)
		return err
	}
	zw := zip.NewWriter(w)
	root := filepath.Dir(p)
	err = filepath.WalkDir(p, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // unreadable: leave it out
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		info, err := d.Info()
		if err != nil || (!d.IsDir() && !info.Mode().IsRegular()) {
			return nil
		}
		h, err := zip.FileInfoHeader(info)
		if err != nil {
			return nil
		}
		h.Name = rel
		if d.IsDir() {
			h.Name += "/"
			_, err = zw.CreateHeader(h)
			return err
		}
		h.Method = zip.Deflate
		fw, err := zw.CreateHeader(h)
		if err != nil {
			return err
		}
		f, err := os.Open(path)
		if err != nil {
			return nil
		}
		defer f.Close()
		_, err = io.Copy(fw, f)
		return err
	})
	if cerr := zw.Close(); err == nil {
		err = cerr
	}
	return err
}

// Create writes exactly size bytes from r to p, through a temporary file so a broken upload never
// leaves half a file there. Missing parent folders are made. It refuses to replace an existing
// file unless overwrite is set.
func Create(p string, r io.Reader, size int64, overwrite bool, mtime int64) error {
	p, err := abs(p)
	if err != nil {
		return err
	}
	if !overwrite {
		if _, err := os.Lstat(p); err == nil {
			return fmt.Errorf("%s already exists", filepath.Base(p))
		}
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(p), ".swarmroom-upload-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	n, err := io.Copy(tmp, io.LimitReader(r, size))
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil && n != size {
		err = io.ErrUnexpectedEOF
	}
	if err != nil {
		os.Remove(name)
		return err
	}
	_ = os.Chmod(name, 0o644)
	if mtime > 0 {
		t := time.Unix(mtime, 0)
		_ = os.Chtimes(name, t, t)
	}
	if runtime.GOOS == "windows" && overwrite {
		os.Remove(p) // rename does not replace on Windows when the target is open elsewhere; best effort
	}
	if err := os.Rename(name, p); err != nil {
		os.Remove(name)
		return err
	}
	return nil
}
