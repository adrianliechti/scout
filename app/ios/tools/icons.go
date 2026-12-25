// Render the same portrait as the desktop app on an opaque background.
package main

import (
	"fmt"
	"image"
	"image/color"
	"image/png"
	"log"
	"os"
	"path/filepath"

	"github.com/adrianliechti/scout/paint"
	"golang.org/x/image/draw"
)

func main() {
	data, err := os.ReadFile("../../internal/engine/mascot.svg")
	if err != nil {
		log.Fatal(err)
	}
	preview := filepath.Ext(os.Args[1]) == ".iconset"
	sizes := map[string]int{
		"AppIcon60x60@2x": 120, "AppIcon60x60@3x": 180, "AppIcon76x76@2x": 152, "AppIcon83.5x83.5@2x": 167,
	}
	if preview {
		sizes = map[string]int{}
		for _, size := range []int{16, 32, 128, 256, 512} {
			name := fmt.Sprintf("icon_%dx%d", size, size)
			sizes[name], sizes[name+"@2x"] = size, 2*size
		}
	}
	portrait := paint.ParseSVG(data).Render(1024, 1024)
	for name, n := range sizes {
		icon := image.NewRGBA(image.Rect(0, 0, n, n))
		if !preview {
			draw.Draw(icon, icon.Bounds(), image.NewUniform(color.RGBA{250, 249, 246, 255}), image.Point{}, draw.Src)
		}
		draw.CatmullRom.Scale(icon, icon.Bounds().Inset(n/14), portrait, portrait.Bounds(), draw.Over, nil)
		f, err := os.Create(filepath.Join(os.Args[1], name+".png"))
		if err != nil {
			log.Fatal(err)
		}
		if err := png.Encode(f, icon); err != nil {
			log.Fatal(err)
		}
		if err := f.Close(); err != nil {
			log.Fatal(err)
		}
	}
}
