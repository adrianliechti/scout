// Render Scout's portrait on a transparent background for the app icon:
// appbundle gives it the shape of macOS icons on macOS.
package main

import (
	"image/png"
	"log"
	"os"

	"github.com/adrianliechti/scout/paint"
)

func main() {
	data, err := os.ReadFile("../../internal/engine/mascot.svg")
	if err != nil {
		log.Fatal(err)
	}
	if err := os.MkdirAll("build", 0o755); err != nil {
		log.Fatal(err)
	}
	f, err := os.Create("build/icon.png")
	if err != nil {
		log.Fatal(err)
	}
	if err := png.Encode(f, paint.ParseSVG(data).Render(1024, 1024)); err != nil {
		log.Fatal(err)
	}
	if err := f.Close(); err != nil {
		log.Fatal(err)
	}
}
