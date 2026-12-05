package winres

import (
	"bytes"
	"debug/pe"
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
	ico, err := ICO(p.Bytes())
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
	b, err := os.ReadFile("../../assets/swarmroom-icon.png")
	if err != nil {
		t.Skip(err)
	}
	if _, err := ICO(b); err != nil {
		t.Fatal(err)
	}
}

func TestObject(t *testing.T) {
	b, err := os.ReadFile("../../assets/swarmroom-icon.png")
	if err != nil {
		t.Skip(err)
	}
	for _, m := range []uint16{MachineAMD64, MachineARM64} {
		obj, err := Object(b, m)
		if err != nil {
			t.Fatal(err)
		}
		f, err := pe.NewFile(bytes.NewReader(obj))
		if err != nil {
			t.Fatal(err)
		}
		if f.Machine != m || len(f.Sections) != 1 || f.Sections[0].Name != ".rsrc" || f.Sections[0].NumberOfRelocations != 11 || len(f.Symbols) != 1 {
			t.Fatalf("machine %x: %+v", f.Machine, f.Sections[0])
		}
	}
}

// The picture fills its icon: Fit drops the transparent border around what is drawn.
func TestFitFillsSquare(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 100, 100))
	for y := 30; y < 70; y++ {
		for x := 40; x < 60; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 9, A: 255})
		}
	}
	f := Fit(img)
	if f.Bounds().Dx() != 40 || f.Bounds().Dy() != 40 {
		t.Fatalf("size %v", f.Bounds())
	}
	if _, _, _, a := f.At(20, 20).RGBA(); a == 0 {
		t.Fatal("center empty")
	}
	if _, _, _, a := f.At(5, 20).RGBA(); a != 0 {
		t.Fatal("side columns should stay empty (the picture keeps its ratio)")
	}
}
