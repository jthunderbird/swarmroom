package fsx

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestListMakeRenameDelete(t *testing.T) {
	d := t.TempDir()
	os.WriteFile(filepath.Join(d, "b.txt"), []byte("hello"), 0o644)
	os.Mkdir(filepath.Join(d, "adir"), 0o755)
	os.WriteFile(filepath.Join(d, ".hidden"), nil, 0o644)
	l, err := List(d)
	if err != nil || l.Path != d || len(l.Entries) != 3 || l.Entries[0].Name != "adir" || !l.Entries[0].Dir || l.Parent == "" {
		t.Fatalf("%+v %v", l, err)
	}
	if err := Mkdir(filepath.Join(d, "x", "y")); err != nil {
		t.Fatal(err)
	}
	if err := Rename(filepath.Join(d, "b.txt"), filepath.Join(d, "c.txt")); err != nil {
		t.Fatal(err)
	}
	if err := Rename(filepath.Join(d, "c.txt"), filepath.Join(d, ".hidden")); err == nil {
		t.Fatal("rename replaced a file")
	}
	if err := Remove(filepath.Join(d, "x")); err != nil {
		t.Fatal(err)
	}
	if err := Remove(Home()); err == nil {
		t.Fatal("deleted home")
	}
	if _, err := List("relative/path"); err == nil {
		t.Fatal("relative path accepted")
	}
}

func TestCreateAndZip(t *testing.T) {
	d := t.TempDir()
	p := filepath.Join(d, "new", "f.bin")
	if err := Create(p, strings.NewReader("abcdef-extra"), 6, false, 1700000000); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p); string(b) != "abcdef" {
		t.Fatalf("got %q", b)
	}
	if st, _ := os.Stat(p); st.ModTime().Unix() != 1700000000 {
		t.Fatal("mtime not kept")
	}
	if err := Create(p, strings.NewReader("zzzzzz"), 6, false, 0); err == nil {
		t.Fatal("replaced without overwrite")
	}
	if err := Create(p, strings.NewReader("zzzzzz"), 6, true, 0); err != nil {
		t.Fatal(err)
	}
	if err := Create(filepath.Join(d, "short"), strings.NewReader("ab"), 5, false, 0); err == nil {
		t.Fatal("short upload accepted")
	}
	if _, err := os.Stat(filepath.Join(d, "short")); err == nil {
		t.Fatal("half file left behind")
	}
	var buf bytes.Buffer
	if err := WriteTo(&buf, filepath.Join(d, "new")); err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range zr.File {
		names = append(names, f.Name)
	}
	if strings.Join(names, ",") != "new/,new/f.bin" {
		t.Fatalf("zip has %v", names)
	}
}
