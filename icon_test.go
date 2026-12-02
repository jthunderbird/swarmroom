package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"os"
	"testing"
)

func TestIcoFromPNG(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 100, 100))
	for y := 20; y < 80; y++ {
		for x := 20; x < 80; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 200, G: 100, B: 50, A: 255})
		}
	}
	var p bytes.Buffer
	png.Encode(&p, img)
	ico, err := icoFromPNG(p.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	var hdr [3]uint16
	binary.Read(bytes.NewReader(ico), binary.LittleEndian, &hdr)
	if hdr != [3]uint16{0, 1, 5} {
		t.Fatalf("header %v", hdr)
	}
	// the first entry points at a frame inside the file
	off := binary.LittleEndian.Uint32(ico[6+12:])
	size := binary.LittleEndian.Uint32(ico[6+8:])
	if int(off+size) > len(ico) || ico[off] != 40 {
		t.Fatalf("bad frame at %d size %d of %d", off, size, len(ico))
	}
	// the middle pixel of the 32x32 frame keeps its color (BGRA, bottom-up rows)
	off32 := binary.LittleEndian.Uint32(ico[6+16*2+12:])
	px := ico[int(off32)+40+(16*32+16)*4:][:4]
	if px[0] != 50 || px[1] != 100 || px[2] != 200 || px[3] != 255 {
		t.Fatalf("middle pixel BGRA = %v", px)
	}
	if os.Getenv("WRITE_ICO") != "" {
		os.WriteFile(os.Getenv("WRITE_ICO"), ico, 0o644)
	}
}

func TestRealIcon(t *testing.T) {
	b, err := os.ReadFile("assets/swarmroom-icon.png")
	if err != nil {
		t.Skip(err)
	}
	if _, err := icoFromPNG(b); err != nil {
		t.Fatal(err)
	}
}
