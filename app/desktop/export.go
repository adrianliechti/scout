package main

import (
	"cmp"
	"context"
	"fmt"
	"image/jpeg"
	"image/png"
	"io"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/adrianliechti/go-shell"
	"github.com/adrianliechti/scout/app/desktop/engine"
)

// Export as PDF and Export as Image save a picture of the whole page, as
// it is laid out in the window: a PDF of one long page with the page's
// links (pdf.go), or a PNG or JPEG image, as the file name's extension
// says. The Save dialog comes first, then Scout paints the page.

// exportTimeout bounds painting and writing an export.
const exportTimeout = 2 * time.Minute

// export asks where to save the tab's page as a PDF ("pdf") or an image
// ("image"), and saves it there. One export of a tab runs at a time.
func (v *view) export(format string) {
	if !v.exporting.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer v.exporting.Store(false)
		loc := v.tab.Location()
		opts := shell.SaveFileOptions{Title: "Export as PDF", Name: exportName(loc.Title, loc.URL) + ".pdf", Extensions: []string{"pdf"}}
		if format == "image" {
			opts = shell.SaveFileOptions{Title: "Export as Image", Name: exportName(loc.Title, loc.URL) + ".png", Extensions: []string{"png", "jpg", "jpeg"}}
		}
		path, err := shell.SaveFile(opts)
		if err != nil || path == "" {
			if err != nil {
				log.Printf("scout: export: %v", err)
			}
			return
		}
		ctx, cancel := context.WithTimeout(v.ctx, exportTimeout)
		defer cancel()
		capture, err := v.tab.Capture(ctx)
		if err == nil {
			err = writeExport(path, capture, time.Now())
		}
		if err != nil && v.ctx.Err() == nil {
			log.Printf("scout: export: %v", err)
			_ = shell.ShowMessage("The page could not be exported", err.Error())
		}
	}()
}

// writeExport writes a captured page to path as its extension says: a
// PDF, a JPEG or else a PNG. The file is replaced only once it is whole.
func writeExport(path string, c *engine.Capture, now time.Time) error {
	var write func(io.Writer) error
	switch strings.ToLower(filepath.Ext(path)) {
	case ".pdf":
		write = func(w io.Writer) error { return writePDF(w, c, now) }
	case ".jpg", ".jpeg":
		write = func(w io.Writer) error {
			flatten(c.Image)
			return jpeg.Encode(w, c.Image, &jpeg.Options{Quality: 92})
		}
	default:
		write = func(w io.Writer) error { return png.Encode(w, c.Image) }
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	err = tmp.Chmod(0o644) // (as other saved files, not CreateTemp's 0600)
	if err == nil {
		err = write(tmp)
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		os.Remove(tmp.Name())
		return fmt.Errorf("writing %s: %w", filepath.Base(path), err)
	}
	return nil
}

// exportName is the file name to suggest for an export, without its
// extension: the page's title, else its host, made safe for a file name.
func exportName(title, address string) string {
	name := title
	if strings.TrimSpace(name) == "" {
		if u, err := url.Parse(address); err == nil {
			name = u.Hostname()
		}
	}
	name = strings.Map(func(r rune) rune {
		switch {
		case r < 0x20 || r == 0x7f:
			return ' '
		case strings.ContainsRune(`/\:*?"<>|`, r):
			return '-'
		}
		return r
	}, name)
	name = strings.Join(strings.Fields(name), " ")
	if r := []rune(name); len(r) > 100 {
		name = strings.TrimSpace(string(r[:100]))
	}
	return cmp.Or(strings.Trim(name, ". "), "Page")
}
