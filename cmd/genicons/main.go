// genicons draws the goodlna icon (pink rounded square, white smiling screen) with plain
// geometry, so it looks the same everywhere, and writes:
//
//	assets/icon.ico                 tray + exe icon (PNG-compressed entries)
//	internal/winui/icon.ico         copy embedded in the tray build
//	assets/store/*.png              MSIX / Store logos
//
// Run from the repo root: go run ./cmd/genicons
package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
)

var (
	pink  = color.NRGBA{0xb8, 0x5a, 0x7c, 0xff} // #b85a7c, muted rose
	white = color.NRGBA{0xff, 0xff, 0xff, 0xff}
)

// sample reports the colour at (x, y) in the 64x64 design grid, matching
// assets/icon.svg: a white screen with a smiling face, on a small stand.
func sample(x, y float64) (color.NRGBA, bool) {
	if !inRoundRect(x, y, 0, 0, 64, 64, 14) {
		return color.NRGBA{}, false
	}
	if inRoundRect(x, y, 10, 13, 44, 31, 8) {
		eye := math.Hypot(x-24.5, y-25.5) <= 3.2 || math.Hypot(x-39.5, y-25.5) <= 3.2
		if eye || onSmile(x, y) {
			return pink, true
		}
		return white, true
	}
	if inRoundRect(x, y, 25, 47, 14, 4.5, 2.25) {
		return white, true
	}
	return pink, true
}

// onSmile: the quadratic curve M23.5 32.5 Q32 39.5 40.5 32.5 stroked 3.6
// wide with round caps.
func onSmile(x, y float64) bool {
	if x < 21 || x > 43 || y < 30 || y > 38.5 {
		return false
	}
	const half = 1.8
	for i := 0; i <= 64; i++ {
		t := float64(i) / 64
		bx := (1-t)*(1-t)*23.5 + 2*(1-t)*t*32 + t*t*40.5
		by := (1-t)*(1-t)*32.5 + 2*(1-t)*t*39.5 + t*t*32.5
		if math.Hypot(x-bx, y-by) <= half {
			return true
		}
	}
	return false
}

func inRoundRect(x, y, x0, y0, w, h, rad float64) bool {
	if x < x0 || y < y0 || x > x0+w || y > y0+h {
		return false
	}
	cx := math.Max(x0+rad, math.Min(x, x0+w-rad))
	cy := math.Max(y0+rad, math.Min(y, y0+h-rad))
	return math.Hypot(x-cx, y-cy) <= rad
}

// render draws the icon at size px with 8x8 supersampling, inset by pad
// pixels on each side (Store tiles want breathing room).
func render(w, h int, size, offX, offY int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	const ss = 8
	scale := 64 / float64(size)
	for py := 0; py < size; py++ {
		for px := 0; px < size; px++ {
			var r, g, b, a float64
			for sy := 0; sy < ss; sy++ {
				for sx := 0; sx < ss; sx++ {
					x := (float64(px) + (float64(sx)+0.5)/ss) * scale
					y := (float64(py) + (float64(sy)+0.5)/ss) * scale
					if c, ok := sample(x, y); ok {
						r += float64(c.R)
						g += float64(c.G)
						b += float64(c.B)
						a++
					}
				}
			}
			if a == 0 {
				continue
			}
			img.SetNRGBA(offX+px, offY+py, color.NRGBA{
				uint8(r / a), uint8(g / a), uint8(b / a), uint8(a * 255 / ss / ss),
			})
		}
	}
	return img
}

func pngBytes(img image.Image) []byte {
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		panic(err)
	}
	return buf.Bytes()
}

// ico packs PNG images into an .ico file (supported since Windows Vista).
func ico(sizes []int) []byte {
	var imgs [][]byte
	for _, s := range sizes {
		imgs = append(imgs, pngBytes(render(s, s, s, 0, 0)))
	}
	var buf bytes.Buffer
	binary.Write(&buf, binary.LittleEndian, [3]uint16{0, 1, uint16(len(sizes))})
	offset := 6 + 16*len(sizes)
	for i, s := range sizes {
		dim := uint8(s)
		if s >= 256 {
			dim = 0
		}
		binary.Write(&buf, binary.LittleEndian, struct {
			W, H, Colors, Reserved uint8
			Planes, BPP            uint16
			Size, Offset           uint32
		}{dim, dim, 0, 0, 1, 32, uint32(len(imgs[i])), uint32(offset)})
		offset += len(imgs[i])
	}
	for _, b := range imgs {
		buf.Write(b)
	}
	return buf.Bytes()
}

func write(path string, data []byte) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		panic(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		panic(err)
	}
	fmt.Println("wrote", path, len(data), "bytes")
}

func main() {
	icon := ico([]int{16, 20, 24, 32, 40, 48, 64, 256})
	write("assets/icon.ico", icon)
	write("internal/winui/icon.ico", icon)

	// Square logos: the tile is drawn at ~80% with transparent margin, as the
	// Store guidelines suggest for app icons.
	square := func(name string, size int) {
		inner := size * 4 / 5
		off := (size - inner) / 2
		write(filepath.Join("assets", "store", name), pngBytes(render(size, size, inner, off, off)))
	}
	square("StoreLogo.png", 50)
	square("Square44x44Logo.png", 44)
	square("Square44x44Logo.targetsize-24_altform-unplated.png", 24)
	square("Square44x44Logo.targetsize-48_altform-unplated.png", 48)
	square("Square71x71Logo.png", 71)
	square("Square150x150Logo.png", 150)
	square("Square310x310Logo.png", 310)
	inner := 120
	write(filepath.Join("assets", "store", "Wide310x150Logo.png"),
		pngBytes(render(310, 150, inner, (310-inner)/2, (150-inner)/2)))
}
