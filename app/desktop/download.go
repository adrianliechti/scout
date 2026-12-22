package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/adrianliechti/go-shell"
	"github.com/adrianliechti/scout/browser"
)

func (p *preferences) saveDownload(ctx context.Context, d browser.Download) error {
	var err error
	if p.general().Downloads == "downloads" {
		var dir string
		dir, err = downloadsDirectory()
		if err == nil {
			err = saveInFolder(ctx, d, dir)
		}
	} else {
		err = saveWithDialog(ctx, d, shell.SaveFile)
	}
	if err != nil && ctx.Err() == nil {
		_ = shell.ShowMessage("Download failed", "Scout could not save "+d.Name+".")
	}
	return err
}

func saveWithDialog(ctx context.Context, d browser.Download, choose func(shell.SaveFileOptions) (string, error)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	dst, err := choose(shell.SaveFileOptions{Title: "Save Download", Name: d.Name})
	if err != nil || dst == "" {
		return err // canceled or the dialog failed
	}
	return writeDownload(ctx, d, filepath.Dir(dst), func(tmp string) error { return os.Rename(tmp, dst) })
}

// Link the completed file under a new name, without replacing anything
// (even if two downloads with the same name finish at the same time).
func saveInFolder(ctx context.Context, d browser.Download, dir string) error {
	if !filepath.IsLocal(d.Name) || d.Name != filepath.Base(d.Name) || d.Name == "." {
		return errors.New("invalid download name")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return writeDownload(ctx, d, dir, func(tmp string) error {
		ext := filepath.Ext(d.Name)
		for i := 0; i < 10000; i++ {
			name := d.Name
			if i > 0 {
				name = fmt.Sprintf("%s (%d)%s", strings.TrimSuffix(d.Name, ext), i, ext)
			}
			err := os.Link(tmp, filepath.Join(dir, name))
			if !errors.Is(err, os.ErrExist) {
				return err
			}
		}
		return os.ErrExist
	})
}

func writeDownload(ctx context.Context, d browser.Download, dir string, publish func(string) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	// Keep an existing destination intact until the whole response has
	// arrived. The temporary file is on the same volume as the destination.
	f, err := os.CreateTemp(dir, ".scout-download-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	n, err := io.Copy(f, d.Body)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if d.Size >= 0 && n != d.Size {
		return io.ErrUnexpectedEOF
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return publish(f.Name())
}
