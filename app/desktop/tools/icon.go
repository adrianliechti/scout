// Keep the portrait transparent so appbundle can put the macOS icon
// background on a separate layer for light, dark and tinted appearances.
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
