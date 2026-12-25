package browser

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/rand/v2"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
)

// CacheFS is the file system an HTTP cache keeps its entries in
// (Options.Cache): an fs.FS that can also write and remove files. The
// cache uses flat names, without directories, and lists "." to find its
// entries when it starts.
//
// DirCache keeps the entries in a directory, so that they outlive the
// process, as a browser's disk cache does; MemoryCache keeps them in
// memory, for one process (tests, or a private session). Any other
// implementation works too, such as one that records what a test fetched
// to replay it.
type CacheFS interface {
	fs.FS
	// WriteFile replaces the named file with data. A reader sees the old
	// content or the new, never a part.
	WriteFile(name string, data []byte, perm fs.FileMode) error
	// Remove removes the named file.
	Remove(name string) error
}

// DirCache returns a CacheFS on directory dir, which it creates if
// needed: RootCache on dir opened as an os.Root. Close the returned file
// system (it is an io.Closer) once no browser uses it.
func DirCache(dir string) (CacheFS, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	return RootCache(root), nil
}

// RootCache returns a CacheFS on the directory of root: the cache's files
// stay inside it, whatever their names (os.Root). Closing the returned
// file system closes root.
func RootCache(root *os.Root) CacheFS {
	return &dirCache{root: root, fsys: root.FS()}
}

type dirCache struct {
	root *os.Root
	fsys fs.FS
}

func (d *dirCache) Open(name string) (fs.File, error)          { return d.fsys.Open(name) }
func (d *dirCache) ReadFile(name string) ([]byte, error)       { return d.root.ReadFile(name) }
func (d *dirCache) ReadDir(name string) ([]fs.DirEntry, error) { return fs.ReadDir(d.fsys, name) }
func (d *dirCache) Stat(name string) (fs.FileInfo, error)      { return d.root.Stat(name) }
func (d *dirCache) Remove(name string) error                   { return d.root.Remove(name) }
func (d *dirCache) Close() error                               { return d.root.Close() }

// WriteFile writes a temporary file next to name and renames it over name.
func (d *dirCache) WriteFile(name string, data []byte, perm fs.FileMode) error {
	return d.writeParts(name, perm, data)
}

func (d *dirCache) writeParts(name string, perm fs.FileMode, parts ...[]byte) error {
	if !fs.ValidPath(name) || strings.Contains(name, "/") {
		return &fs.PathError{Op: "write", Path: name, Err: fs.ErrInvalid}
	}
	tmp := fmt.Sprintf(".%s.%016x.tmp", name, rand.Uint64())
	f, err := d.root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, perm)
	if err != nil {
		return err
	}
	for _, part := range parts {
		if _, err = f.Write(part); err != nil {
			break
		}
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = d.root.Remove(tmp)
		return err
	}
	if err := d.root.Rename(tmp, name); err != nil {
		_ = d.root.Remove(tmp)
		return err
	}
	return nil
}

// MemoryCache returns a CacheFS in memory, empty.
func MemoryCache() CacheFS { return &memCache{files: map[string]*memFile{}} }

// memCache is a flat file system in memory.
type memCache struct {
	mu    sync.RWMutex
	files map[string]*memFile
}

type memFile struct {
	name string
	data []byte
	mode fs.FileMode
	mod  time.Time
}

func (m *memCache) Open(name string) (fs.File, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if name == "." {
		return &memDir{entries: m.entries()}, nil
	}
	f := m.files[name]
	if f == nil {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	return &memOpen{f: f}, nil
}

func (m *memCache) ReadFile(name string) ([]byte, error) {
	m.mu.RLock()
	f := m.files[name]
	m.mu.RUnlock()
	if f == nil {
		return nil, &fs.PathError{Op: "read", Path: name, Err: fs.ErrNotExist}
	}
	return slices.Clone(f.data), nil
}

func (m *memCache) ReadDir(name string) ([]fs.DirEntry, error) {
	if name != "." {
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: fs.ErrNotExist}
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.entries(), nil
}

// entries lists the files, sorted by name (m.mu is held).
func (m *memCache) entries() []fs.DirEntry {
	out := make([]fs.DirEntry, 0, len(m.files))
	for _, f := range m.files {
		out = append(out, fs.FileInfoToDirEntry(f))
	}
	slices.SortFunc(out, func(a, b fs.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	return out
}

func (m *memCache) WriteFile(name string, data []byte, perm fs.FileMode) error {
	return m.writeOwned(name, slices.Clone(data), perm)
}

func (m *memCache) writeOwned(name string, data []byte, perm fs.FileMode) error {
	if !fs.ValidPath(name) || name == "." || strings.Contains(name, "/") {
		return &fs.PathError{Op: "write", Path: name, Err: fs.ErrInvalid}
	}
	f := &memFile{name: name, data: data, mode: perm, mod: time.Now()}
	m.mu.Lock()
	m.files[name] = f
	m.mu.Unlock()
	return nil
}

func (m *memCache) Remove(name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.files[name] == nil {
		return &fs.PathError{Op: "remove", Path: name, Err: fs.ErrNotExist}
	}
	delete(m.files, name)
	return nil
}

// memFile is its own fs.FileInfo.
func (f *memFile) Name() string       { return f.name }
func (f *memFile) Size() int64        { return int64(len(f.data)) }
func (f *memFile) Mode() fs.FileMode  { return f.mode }
func (f *memFile) ModTime() time.Time { return f.mod }
func (f *memFile) IsDir() bool        { return false }
func (f *memFile) Sys() any           { return nil }

// memOpen is an open memFile.
type memOpen struct {
	f   *memFile
	off int
}

func (o *memOpen) Stat() (fs.FileInfo, error) { return o.f, nil }
func (o *memOpen) Close() error               { return nil }
func (o *memOpen) Read(b []byte) (int, error) {
	if o.off >= len(o.f.data) {
		return 0, io.EOF
	}
	n := copy(b, o.f.data[o.off:])
	o.off += n
	return n, nil
}

// memDir is the open root directory.
type memDir struct {
	entries []fs.DirEntry
	off     int
}

func (d *memDir) Stat() (fs.FileInfo, error) { return memRoot{}, nil }
func (d *memDir) Close() error               { return nil }
func (d *memDir) Read([]byte) (int, error) {
	return 0, &fs.PathError{Op: "read", Path: ".", Err: errors.New("is a directory")}
}
func (d *memDir) ReadDir(n int) ([]fs.DirEntry, error) {
	rest := d.entries[d.off:]
	if n <= 0 {
		d.off = len(d.entries)
		return rest, nil
	}
	if len(rest) == 0 {
		return nil, io.EOF
	}
	rest = rest[:min(n, len(rest))]
	d.off += len(rest)
	return rest, nil
}

type memRoot struct{}

func (memRoot) Name() string       { return "." }
func (memRoot) Size() int64        { return 0 }
func (memRoot) Mode() fs.FileMode  { return fs.ModeDir | 0o700 }
func (memRoot) ModTime() time.Time { return time.Time{} }
func (memRoot) IsDir() bool        { return true }
func (memRoot) Sys() any           { return nil }
