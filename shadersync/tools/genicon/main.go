// genicon renders winres/icon.svg (mdi:cloud-sync from Iconify, Apache-2.0)
// into the PNG sizes winres.json packs into the exe icon.
// Run from shadersync/: go run ./tools/genicon (in this folder's module).
package main

import (
	"image"
	"image/png"
	"log"
	"os"
	"path/filepath"

	"github.com/srwiley/oksvg"
	"github.com/srwiley/rasterx"
)

func main() {
	dir := "../../winres"
	if len(os.Args) > 1 {
		dir = os.Args[1]
	}
	for _, s := range []int{16, 20, 24, 32, 48, 64, 256} {
		icon, err := oksvg.ReadIcon(filepath.Join(dir, "icon.svg"), oksvg.StrictErrorMode)
		if err != nil {
			log.Fatal(err)
		}
		icon.SetTarget(0, 0, float64(s), float64(s))
		img := image.NewRGBA(image.Rect(0, 0, s, s))
		icon.Draw(rasterx.NewDasher(s, s, rasterx.NewScannerGV(s, s, img, img.Bounds())), 1)
		f, err := os.Create(filepath.Join(dir, "icon"+itoa(s)+".png"))
		if err != nil {
			log.Fatal(err)
		}
		png.Encode(f, img)
		f.Close()
	}
}

func itoa(n int) string {
	if n < 10 {
		return string(rune('0' + n))
	}
	return itoa(n/10) + string(rune('0'+n%10))
}
