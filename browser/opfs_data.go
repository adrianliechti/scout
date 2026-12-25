package browser

import (
	"encoding/hex"
	"io"
	"os"
)

// The OPFS quota belongs to the storage key, including any in-progress
// writable streams. It is independent of the HTTP cache's eviction policy.
const opfsQuota int64 = 1 << 30

// opfsFiles is protected by originStorage.mu. A disk profile stores file
// contents separately from the directory tree. With only a disk cache the
// same operations use scratch files for the lifetime of the browser.
// Private sessions and embedders without a directory stay in memory.
type opfsFiles struct {
	root    *os.Root
	prefix  string
	profile *profile
	key     string
	used    int64
	retired map[string]int64 // delete once this tree revision was saved
}

func (b *Browser) opfsFiles(key string) opfsFiles {
	dir, _ := b.opts.Storage.(*dirCache)
	if b.opts.Storage == nil {
		dir, _ = b.opts.Cache.(*dirCache)
	}
	if dir == nil {
		return opfsFiles{}
	}
	// Neither origin strings nor page-supplied names are filesystem paths.
	// These names also stay outside the HTTP cache's 64-digit index.
	return opfsFiles{root: dir.root, prefix: storeName(key, partOPFS) + ".", profile: b.profile, key: key}
}

type opfsData struct {
	size    int64
	id      string // a random file name suffix, empty for inline or empty files
	mem     []byte
	indexed bool // the saved or about-to-be-saved index may name this file
}

func (f *opfsFiles) fits(d *opfsData, size int64) bool {
	// In a memory-only session, also limit each contiguous allocation.
	return size >= 0 && (f.root != nil || size <= 64<<20) && size-d.size <= opfsQuota-f.used
}

// Each swap file has a different name, including for two writers of the
// same path. The original remains readable until the stream commits.
func (f *opfsFiles) openWrite(d *opfsData) (*os.File, error) {
	if d.id != "" {
		return f.root.OpenFile(f.prefix+d.id, os.O_RDWR, 0)
	}
	id := newID()
	file, err := f.root.OpenFile(f.prefix+id, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return nil, err
	}
	if len(d.mem) != 0 {
		// An older profile stored the contents inline.
		if _, err = file.Write(d.mem); err != nil {
			file.Close()
			f.root.Remove(f.prefix + id)
			return nil, err
		}
		d.mem = nil
	}
	d.id = id
	return file, nil
}

func (f *opfsFiles) setSize(d *opfsData, size int64) {
	f.used += size - d.size
	d.size = size
}

// write updates the requested range or truncates to at. Gaps are zero-filled
// by the filesystem, even for a write near the end of the quota.
func (f *opfsFiles) write(d *opfsData, at int64, data []byte, truncate bool) string {
	if at < 0 || at > opfsQuota-int64(len(data)) {
		return opfsQuotaExceeded
	}
	size := at
	if !truncate {
		size = max(d.size, at+int64(len(data)))
	}
	if !f.fits(d, size) {
		return opfsQuotaExceeded
	}
	if f.root == nil || (size == 0 && d.id == "") {
		if truncate {
			d.mem = truncateTo(d.mem, size)
		} else {
			d.mem = writeAt(d.mem, at, data)
		}
	} else {
		file, err := f.openWrite(d)
		if err != nil {
			return opfsQuotaExceeded
		}
		if truncate || len(data) == 0 {
			err = file.Truncate(size)
		} else {
			_, err = file.WriteAt(data, at)
		}
		// A failed sync write may have extended the file partially.
		if err != nil {
			if info, e := file.Stat(); e == nil {
				f.setSize(d, info.Size())
			}
			file.Close()
			return opfsQuotaExceeded
		}
		f.setSize(d, size)
		if file.Close() != nil {
			return opfsQuotaExceeded
		}
		return ""
	}
	f.setSize(d, size)
	return ""
}

func (f *opfsFiles) read(d *opfsData, at, n int64) ([]byte, string) {
	if at < 0 || n < 0 {
		return nil, opfsInvalidState
	}
	if at >= d.size || n == 0 {
		return nil, ""
	}
	n = min(n, d.size-at)
	if d.id == "" {
		return append([]byte(nil), d.mem[at:at+n]...), ""
	}
	file, err := f.root.Open(f.prefix + d.id)
	if err != nil {
		return nil, "NotReadableError"
	}
	defer file.Close()
	buf := make([]byte, n)
	if _, err = file.ReadAt(buf, at); err != nil {
		return nil, "NotReadableError"
	}
	return buf, ""
}

func (f *opfsFiles) clone(src *opfsData) (opfsData, string) {
	var d opfsData
	if !f.fits(&d, src.size) {
		return d, opfsQuotaExceeded
	}
	if src.id == "" {
		if e := f.write(&d, 0, src.mem, false); e != "" {
			f.drop(&d, 0)
			return opfsData{}, e
		}
		return d, ""
	}
	in, err := f.root.Open(f.prefix + src.id)
	if err != nil {
		return d, "NotReadableError"
	}
	defer in.Close()
	out, err := f.openWrite(&d)
	if err != nil {
		return d, opfsQuotaExceeded
	}
	_, err = io.CopyN(out, in, src.size)
	if out.Close() != nil || err != nil {
		f.drop(&d, 0)
		return opfsData{}, opfsQuotaExceeded
	}
	f.setSize(&d, src.size)
	return d, ""
}

// Do not unlink data still referenced by the on-disk directory tree.
// A nonzero revision is the edit that removed the last reference.
// Uncommitted swap files and scratch files can be deleted immediately.
func (f *opfsFiles) drop(d *opfsData, revision int64) {
	if d.id != "" {
		if d.indexed && revision != 0 {
			if f.retired == nil {
				f.retired = make(map[string]int64)
			}
			f.retired[d.id] = revision
		} else {
			f.root.Remove(f.prefix + d.id)
		}
	}
	f.used -= d.size
	*d = opfsData{}
}

func (f *opfsFiles) remove(n *opfsNode, revision int64) {
	f.drop(&n.data, revision)
	for _, k := range n.kids {
		f.remove(k, revision)
	}
}

func (s *originStorage) opfsSaved(revision int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f := &s.files
	for id, at := range f.retired {
		if at <= revision {
			if err := f.root.Remove(f.prefix + id); err == nil || os.IsNotExist(err) {
				delete(f.retired, id)
			}
		}
	}
}

// Browser.Close has stopped the pages, workers and profile writer.
func (s *originStorage) closeOPFS() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.files.root == nil {
		return
	}
	for id, w := range s.writes {
		s.discardWritable(id, w)
	}
	if s.files.profile == nil && s.opfs != nil {
		s.files.remove(s.opfs, 0)
		s.opfs = nil
	}
}

// attach reads metadata only. A damaged index cannot name an unrelated
// file, a directory, a symlink or another storage key's data.
func (f *opfsFiles) attach(id string) opfsData {
	if f.root == nil || len(id) != 32 {
		return opfsData{}
	}
	if raw, err := hex.DecodeString(id); err != nil || hex.EncodeToString(raw) != id {
		return opfsData{}
	}
	info, err := f.root.Lstat(f.prefix + id)
	if err != nil || !info.Mode().IsRegular() || info.Size() > opfsQuota {
		return opfsData{}
	}
	return opfsData{id: id, size: info.Size(), indexed: true}
}

func (s *originStorage) opfsSyncFlush(id int64) string {
	// The profile writer takes its own lock before the storage lock.
	// Release the latter before publishing a new file's directory entry.
	if e := s.syncBody(id); e != "" {
		return e
	}
	if p := s.files.profile; p != nil && !p.syncOPFS(s.files.key, s) {
		return opfsInvalidState
	}
	return ""
}

func (s *originStorage) syncBody(id int64) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := s.syncs[id]
	if h == nil {
		return opfsInvalidState
	}
	d := &h.node.data
	if d.id != "" {
		file, err := s.files.openWrite(d)
		if err != nil {
			return opfsInvalidState
		}
		err = file.Sync()
		if file.Close() != nil || err != nil {
			return opfsInvalidState
		}
	}
	return ""
}

// restore runs once, before a loaded tree is visible. Migrate older
// inline files without destroying the old profile if the disk is full.
func (f *opfsFiles) restore(n *opfsNode) bool {
	changed := false
	f.used += n.data.size
	if f.profile != nil && len(n.data.mem) > 0 {
		data := n.data
		if out, err := f.openWrite(&data); err == nil {
			if out.Close() == nil {
				n.data = data
				changed = true
			} else {
				f.root.Remove(f.prefix + data.id)
			}
		}
	}
	for _, kid := range n.kids {
		if f.restore(kid) {
			changed = true
		}
	}
	return changed
}
