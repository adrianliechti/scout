package browser

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"runtime"
	"sync"
)

// Keep small responses available to the inspector as before. Larger
// navigations use random access, either on the original file or on a
// private copy of a non-seekable input.
const pdfMemoryLimit = 4 << 20

// An untrusted response can be chunked or expand far beyond its
// Content-Length. Bound automatic temporary storage, independently of
// the size of a local file or a stream supplied by the caller.
const pdfNetworkBudget = 1 << 30

type pdfFile struct {
	*os.File
	size    int64
	release func()
}

func newPDFFile(file *os.File, size int64, temporary bool) *pdfFile {
	// Unlink immediately where supported. On Windows the file may
	// have to be removed after closing the handle.
	remove := temporary && os.Remove(file.Name()) != nil
	f := &pdfFile{File: file, size: size, release: sync.OnceFunc(func() {
		file.Close()
		if remove {
			os.Remove(file.Name())
		}
	})}
	// Normally the document closes the file. A navigation can also
	// be abandoned before it ever gets a document, e.g. on tab close.
	runtime.AddCleanup(f, func(release func()) { release() }, f.release)
	return f
}

func (f *pdfFile) close() {
	if f != nil {
		f.release()
	}
}

func (d *fetchedDocument) closePDF() {
	if d != nil && d.pdf != nil {
		d.pdf.file.close()
	}
}

func possiblePDF(typ string) bool {
	return typ == "" || typ == "application/octet-stream" || pdfType(typ)
}

func localPDF(path, typ string) (*pdfFile, error) {
	if st, err := os.Stat(path); err != nil || !st.Mode().IsRegular() || st.Size() <= pdfMemoryLimit {
		return nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err == nil && st.Mode().IsRegular() && st.Size() > pdfMemoryLimit {
		if pdfType(typ) || officeType(typ) {
			return newPDFFile(f, st.Size(), false), nil
		}
		var buf [1024]byte
		n, readErr := f.ReadAt(buf[:], 0)
		if readErr != nil && readErr != io.EOF {
			f.Close()
			return nil, readErr
		}
		if hasPDFHeader(buf[:n]) {
			return newPDFFile(f, st.Size(), false), nil
		}
	}
	f.Close()
	return nil, err
}

func hasPDFHeader(b []byte) bool {
	return bytes.HasPrefix(bytes.TrimSpace(b), []byte("%PDF-"))
}

// Sniff only the navigation types for which fetchDocument accepts a PDF.
// The buffered prefix remains available to the ordinary body reader.
func (res *resourceResponse) readDocumentBody(ctx context.Context, resp *http.Response, coding string, budget int64) error {
	typ := mimeOf(res.headers.Get("Content-Type"))
	var r io.Reader = resp.Body
	if coding != "" {
		r = &decodedBody{body: resp.Body, coding: coding}
	}
	if officeType(typ) {
		res.office = true
	} else if !pdfType(typ) {
		b := bufio.NewReader(r)
		prefix, err := b.Peek(1024)
		if err != nil && err != io.EOF {
			return err
		}
		if !hasPDFHeader(prefix) {
			res.body, err = readLimitedBody(b, resp.ContentLength, maxBodySize)
			return err
		}
		r = b
	}
	// Refuse a response that exceeds the budget, never pass a truncated
	// file to the index reader.
	if err := res.bufferPDF(ctx, io.LimitReader(r, budget+1), resp.ContentLength); err != nil {
		return err
	}
	if f := res.pdfFile; f != nil && f.size > budget {
		f.close()
		res.pdfFile = nil
		return fmt.Errorf("document: response exceeds %d MiB of temporary storage", budget>>20)
	}
	return nil
}

// bufferPDF consumes the input before returning. Content-Length is only
// a hint, including for chunked or compressed responses.
func (res *resourceResponse) bufferPDF(ctx context.Context, r io.Reader, length int64) error {
	r = pdfReader{ctx, r}
	if length <= pdfMemoryLimit {
		b, err := readLimitedBody(r, length, pdfMemoryLimit+1)
		if err != nil {
			return err
		}
		if len(b) <= pdfMemoryLimit {
			res.body = b
			return nil
		}
		r = io.MultiReader(bytes.NewReader(b), r)
	}
	file, err := os.CreateTemp("", "scout-document-*")
	if err != nil {
		return err
	}
	f := newPDFFile(file, 0, true)
	f.size, err = io.Copy(file, r)
	if err != nil {
		f.close()
		return err
	}
	res.pdfFile = f
	return nil
}

type pdfReader struct {
	ctx context.Context
	io.Reader
}

func (r pdfReader) Read(b []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.Reader.Read(b)
}
