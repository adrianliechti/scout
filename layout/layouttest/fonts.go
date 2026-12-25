package layouttest

import (
	"os"

	"github.com/adrianliechti/scout/layout/font"
)

// UseReferenceFonts selects the optional fonts from test/reference-fonts.sh
// for the browser, layout and paint tests. Call before measuring any text.
func UseReferenceFonts() {
	const dir = "../test/reference-fonts"
	if info, err := os.Stat(dir); err == nil && info.IsDir() {
		font.SystemFontDirs = []string{dir}
	}
}
