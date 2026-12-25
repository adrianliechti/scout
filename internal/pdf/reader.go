package pdf

// The object lexer, cross-reference reader and stream filters here and
// in lexer.go, xref.go and stream.go are adapted from go-extract's
// internal/pdf reader. The viewer needs the original image data, page
// geometry and resource dictionaries as well as text.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
)

var (
	ErrEncrypted = errors.New("pdf: encrypted document")
	ErrLimit     = errors.New("pdf: document too large")
)

const (
	maxPages   = 4096
	maxObjects = 500_000
	maxStream  = 32 << 20
	maxDecoded = 128 << 20
)

type pageDict struct {
	ref       ref
	rotate    int
	dict      dict
	resources dict
	mediaBox  *[4]float64
	cropBox   *[4]float64
}

type file struct {
	catalog dict
	pages   []pageDict
	info    dict

	ctx context.Context
	source
	entries  map[int]*entry
	trailer  dict
	streams  map[*stream]streamResult
	inflater io.ReadCloser
	decoded  int
	depth    int
	err      error
}

// A zero offset is a free entry. A nonzero container stores the object in
// an object stream at the given index instead of a byte offset.
type entry struct {
	offset           int64
	generation       int
	container, index int
	value            object
	loaded, indexed  bool
	freeRevision     uint16
}

func readFile(ctx context.Context, data []byte) (*file, error) {
	return readSource(ctx, source{data: data, size: int64(len(data))})
}

func readSource(ctx context.Context, src source) (*file, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f := &file{
		ctx: ctx, source: src,
		entries: make(map[int]*entry), trailer: make(dict),
	}
	header := f.header()
	if header < 0 {
		if f.err != nil {
			return nil, f.err
		}
		return nil, errors.New("pdf: missing header")
	}
	if err := f.readXRefs(int64(header)); err != nil {
		if f.err != nil {
			return nil, f.err
		}
		if errors.Is(err, ErrLimit) || ctx.Err() != nil {
			return nil, err
		}
		if recoverErr := f.rebuildIndex(); recoverErr != nil {
			return nil, fmt.Errorf("%w: %w", err, recoverErr)
		}
	}
	if enc := f.trailer["Encrypt"]; enc != nil && enc != (null{}) {
		return nil, ErrEncrypted
	}
	f.info = f.dict(f.trailer["Info"])
	f.catalog = f.dict(f.trailer["Root"])
	if f.err != nil {
		return nil, f.err
	}
	if err := f.readPages(f.catalog["Pages"], pageDict{}, map[ref]bool{}, 0); err != nil {
		return nil, err
	}
	if f.err != nil {
		return nil, f.err
	}
	return f, nil
}

func (f *file) readPages(value object, inherited pageDict, visited map[ref]bool, depth int) error {
	if err := f.ctx.Err(); err != nil {
		return err
	}
	if depth >= 128 || len(f.pages) >= maxPages {
		return fmt.Errorf("%w: PDF page tree", ErrLimit)
	}
	if r, ok := value.(ref); ok {
		if visited[r] {
			return fmt.Errorf("pdf: cyclic or duplicate page reference %d", r.id)
		}
		visited[r] = true
	}
	d := f.dict(value)
	if f.err != nil {
		return f.err
	}
	if d == nil {
		if depth == 0 {
			return errors.New("pdf: missing page tree")
		}
		// Keep a failed page in its original slot. Omitting it silently
		// changes the destinations of links to following pages.
		f.pages = append(f.pages, pageDict{})
		return nil
	}
	if res := f.dict(d["Resources"]); res != nil {
		inherited.resources = res
	}
	if box := f.rectangle(d["MediaBox"]); box != nil {
		inherited.mediaBox = box
	}
	if box := f.rectangle(d["CropBox"]); box != nil {
		inherited.cropBox = box
	}
	if rotation, ok := integer(f.resolve(d["Rotate"])); ok {
		inherited.rotate = int(rotation % 360)
	}
	if kids := f.array(d["Kids"]); kids != nil {
		for _, child := range kids {
			if err := f.readPages(child, inherited, visited, depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	if d["Type"] == name("Pages") {
		return errors.New("pdf: missing page tree children")
	}
	inherited.ref, _ = value.(ref)
	inherited.dict = d
	f.pages = append(f.pages, inherited)
	return nil
}

// rectangle resolves the four coordinates of a PDF rectangle.
func (f *file) rectangle(o object) *[4]float64 {
	a := f.array(o)
	if len(a) != 4 {
		return nil
	}
	var box [4]float64
	for i := range box {
		n, ok := numeric(f.resolve(a[i]))
		if !ok {
			return nil
		}
		box[i] = n
	}
	return &box
}

// resolve follows indirect references. Mark the object before reading it
// so a circular length or filter reference cannot re-enter the same parser.
func (f *file) resolve(o object) object {
	r, indirect := o.(ref)
	if !indirect {
		return o
	}
	e := f.entries[r.id]
	if e == nil || r.gen != e.generation || f.err != nil {
		return nil
	}
	if e.loaded {
		return e.value
	}
	if f.depth >= 64 {
		f.err = fmt.Errorf("%w: too many indirect references", ErrLimit)
		return nil
	}
	e.loaded = true
	f.depth++
	defer func() { f.depth-- }()
	var value object
	var err error
	switch {
	case e.container > 0:
		value, err = f.compressed(r.id, e)
	case e.offset > 0:
		var found ref
		found, value, err = f.indirect(e.offset)
		if found != r {
			return nil
		}
	}
	if err != nil {
		// A broken optional object need not sink the whole file. Resource
		// limits are different: they must be visible to the caller.
		if errors.Is(err, ErrLimit) {
			f.err = err
		}
		return nil
	}
	e.value = f.resolve(value)
	return e.value
}

func (f *file) dict(o object) dict {
	switch v := f.resolve(o).(type) {
	case dict:
		return v
	case *stream:
		return v.dict
	}
	return nil
}

func (f *file) array(o object) array {
	a, _ := f.resolve(o).(array)
	return a
}

func (f *file) number(o object) int {
	n, _ := integer(f.resolve(o))
	if n < 0 || n > 1<<31-1 {
		return -1
	}
	return int(n)
}

// pageContent joins separate content streams in the author's order, with a
// separator so adjacent tokens cannot accidentally merge.
func (f *file) pageContent(page pageDict) ([]byte, error) {
	if page.dict == nil {
		return nil, errors.New("pdf: missing page dictionary")
	}
	o := f.resolve(page.dict["Contents"])
	if f.err != nil {
		return nil, f.err
	}
	switch v := o.(type) {
	case nil, null:
		if o == nil && page.dict["Contents"] != nil {
			return nil, errors.New("pdf: missing page contents")
		}
		return nil, nil
	case array:
		var b bytes.Buffer
		var damaged error
		for _, item := range v {
			if err := f.ctx.Err(); err != nil {
				return nil, err
			}
			data, err := f.readStream(item, true)
			if err != nil {
				if f.err != nil || f.ctx.Err() != nil {
					return nil, err
				}
				damaged = err
			}
			if len(data) >= maxStream-b.Len() {
				return nil, errPageLimit
			}
			b.Write(data)
			b.WriteByte('\n')
		}
		return b.Bytes(), damaged
	default:
		return f.readStream(v, true)
	}
}
