//go:build ignore

// From the module root on the host OS: go run ./winres/generate.go
// This command writes only winres/icon* and rsrc_windows_{amd64,arm64}.syso.
package main

import (
	"fmt"
	"image"
	"image/color"
	"image/png"
	"log"
	"math"
	"os"
	"os/exec"
)

// Geometry in a 256-unit artboard. Mirror the left half about x=128.
// The tray turns through two quarter circles tangent to the straight sections.
type glyph struct {
	inset, radius, weight float64
	tip, wing, stem       float64
	side, lip, base, bend float64
}

var master = glyph{4, 58, 24, 54, 49, 147, 56, 145, 201, 20}

func (g glyph) svg() string {
	return fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 256 256">
  <defs>
    <linearGradient id="bg" x1="0" y1="0" x2="1" y2="1">
      <stop stop-color="#1855de"/><stop offset="1" stop-color="#4836c8"/>
    </linearGradient>
  </defs>
  <rect x="%[1]g" y="%[1]g" width="%[2]g" height="%[2]g" rx="%[3]g" fill="url(#bg)"/>
  <g fill="none" stroke="#fff" stroke-width="%[4]g" stroke-linecap="round" stroke-linejoin="round">
    <path d="M128 %[5]gV%[6]g M%[7]g %[8]gL128 %[6]gL%[9]g %[8]g"/>
    <path d="M%[10]g %[11]gV%[12]g a%[13]g %[13]g 0 0 0 %[13]g %[13]g H%[14]g a%[13]g %[13]g 0 0 0 %[13]g -%[13]g V%[11]g"/>
  </g>
</svg>
`, g.inset, 256-2*g.inset, g.radius, g.weight, g.stem, g.tip, 128-g.wing, g.tip+g.wing, 128+g.wing, g.side, g.lip, g.base-g.bend, g.bend, 256-g.side-g.bend)
}

func disk(x, y, r float64) bool { return x*x+y*y <= r*r }
func (g glyph) ink(x, y float64) bool {
	r := g.weight / 2
	t := min(g.wing, max(0, (128-x+y-g.tip)/2))
	if disk(x-128, y-min(g.stem, max(g.tip, y)), r) || disk(x-128+t, y-g.tip-t, r) {
		return true
	}
	cx, cy := g.side+g.bend, g.base-g.bend
	if x >= cx {
		return math.Abs(y-g.base) <= r
	}
	if y <= cy {
		return disk(x-g.side, min(0, y-g.lip), r)
	}
	return math.Abs(math.Hypot(x-cx, y-cy)-g.bend) <= r
}

func (g glyph) raster(n int) *image.NRGBA {
	const samples = 12
	img := image.NewNRGBA(image.Rect(0, 0, n, n))
	step := 256.0 / float64(n*samples)
	edge := 128 - g.inset - g.radius
	for j := 0; j < n; j++ {
		for i := 0; i < n; i++ {
			var a, white float64
			for v := 0; v < samples; v++ {
				y := (float64(j*samples+v) + .5) * step
				for u := 0; u < samples; u++ {
					x := (float64(i*samples+u) + .5) * step
					if !disk(max(0, math.Abs(x-128)-edge), max(0, math.Abs(y-128)-edge), g.radius) {
						continue
					}
					a++
					if g.ink(min(x, 256-x), y) {
						white++
					}
				}
			}
			if a == 0 {
				continue
			}
			t := (float64(i+j+1)*step*samples - 2*g.inset) / (512 - 4*g.inset)
			mix := func(start, end float64) uint8 {
				return uint8(math.Round(((start+(end-start)*t)*(a-white) + 255*white) / a))
			}
			img.SetNRGBA(i, j, color.NRGBA{mix(0x18, 0x48), mix(0x55, 0x36), mix(0xde, 0xc8), uint8(math.Round(a * 255 / (samples * samples)))})
		}
	}
	return img
}
func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}
func main() {
	check(os.WriteFile("winres/icon.svg", []byte(master.svg()), 0644))
	for _, n := range []int{16, 32, 48, 64, 128, 256} {
		g := master
		// Snap straight edges at small sizes and keep a clear gap above the tray.
		if n == 16 {
			g = glyph{0, 56, 32, 48, 48, 144, 48, 144, 208, 24}
		}
		if n == 32 {
			g.inset = 0
			g.side = 52
			g.base = 204
			g.tip = 52
			g.wing = 48
		}
		f, err := os.Create(fmt.Sprintf("winres/icon%d.png", n))
		check(err)
		check(png.Encode(f, g.raster(n)))
		check(f.Close())
	}
	cmd := exec.Command("go", "run", "github.com/tc-hib/go-winres@v0.3.3", "make", "--arch", "amd64,arm64")
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	check(cmd.Run())
}
