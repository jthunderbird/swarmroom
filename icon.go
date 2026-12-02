package main

import (
	"bytes"
	_ "embed"
	"encoding/binary"
	"image"
	"image/color"
	_ "image/png"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

//go:embed assets/swarmroom-icon.png
var iconPNG []byte

// runningElsewhere returns the address of the swarmroom already running with this settings
// folder, or "" if there is none.
func runningElsewhere(cfgPath string) string {
	b, err := os.ReadFile(filepath.Join(filepath.Dir(cfgPath), "swarmroom.url"))
	if err != nil {
		return ""
	}
	u := strings.TrimSpace(string(b))
	c := http.Client{Timeout: 2 * time.Second}
	r, err := c.Get(u + "api/state")
	if err != nil {
		return ""
	}
	r.Body.Close()
	return u
}

// icoFromPNG builds a Windows .ico from a PNG, in memory: the tray icon wants that format, and
// the repository keeps only the PNG. Each size is a plain 32-bit bitmap (any Windows reads it).
func icoFromPNG(src []byte) ([]byte, error) {
	img, _, err := image.Decode(bytes.NewReader(src))
	if err != nil {
		return nil, err
	}
	sizes := []int{16, 24, 32, 48, 64}
	var frames [][]byte
	for _, n := range sizes {
		frames = append(frames, dib(scale(img, n), n))
	}
	var out bytes.Buffer
	binary.Write(&out, binary.LittleEndian, [3]uint16{0, 1, uint16(len(sizes))}) // reserved, type icon, count
	off := 6 + 16*len(sizes)
	for i, n := range sizes {
		out.Write([]byte{byte(n), byte(n), 0, 0})
		binary.Write(&out, binary.LittleEndian, [2]uint16{1, 32}) // planes, bits per pixel
		binary.Write(&out, binary.LittleEndian, [2]uint32{uint32(len(frames[i])), uint32(off)})
		off += len(frames[i])
	}
	for _, f := range frames {
		out.Write(f)
	}
	return out.Bytes(), nil
}

// scale shrinks img to n by n by averaging the source pixels under each target pixel
// (premultiplied, so a transparent edge does not darken).
func scale(img image.Image, n int) *image.NRGBA {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	dst := image.NewNRGBA(image.Rect(0, 0, n, n))
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			x0, x1 := x*w/n, (x+1)*w/n
			y0, y1 := y*h/n, (y+1)*h/n
			if x1 <= x0 {
				x1 = x0 + 1
			}
			if y1 <= y0 {
				y1 = y0 + 1
			}
			var r, g, bl, a, cnt uint64
			for yy := y0; yy < y1; yy++ {
				for xx := x0; xx < x1; xx++ {
					pr, pg, pb, pa := img.At(b.Min.X+xx, b.Min.Y+yy).RGBA() // premultiplied, 16 bit
					r, g, bl, a, cnt = r+uint64(pr), g+uint64(pg), bl+uint64(pb), a+uint64(pa), cnt+1
				}
			}
			a /= cnt
			if a == 0 {
				continue
			}
			// un-premultiply the average
			un := func(v uint64) uint8 {
				c := v / cnt * 255 / a
				if c > 255 {
					c = 255
				}
				return uint8(c)
			}
			dst.SetNRGBA(x, y, color.NRGBA{R: un(r), G: un(g), B: un(bl), A: uint8(a >> 8)})
		}
	}
	return dst
}

// dib is one icon image: a BITMAPINFOHEADER (height doubled for the mask), BGRA rows from the
// bottom, and an all-zero 1-bit mask.
func dib(img *image.NRGBA, n int) []byte {
	var b bytes.Buffer
	binary.Write(&b, binary.LittleEndian, struct {
		Size                  uint32
		W, H                  int32
		Planes, Bits          uint16
		Compression, ImgSize  uint32
		XPPM, YPPM            int32
		ColorsUsed, Important uint32
	}{40, int32(n), int32(2 * n), 1, 32, 0, uint32(n * n * 4), 0, 0, 0, 0})
	for y := n - 1; y >= 0; y-- {
		for x := 0; x < n; x++ {
			c := img.NRGBAAt(x, y)
			b.Write([]byte{c.B, c.G, c.R, c.A})
		}
	}
	maskRow := ((n + 31) / 32) * 4
	b.Write(make([]byte, maskRow*n))
	return b.Bytes()
}
