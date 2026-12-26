package browser

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io/fs"
	"math"
	"os"
	"sort"
	"sync"
	"time"
)

// The profile: what pages store, kept across runs in Options.Storage, as
// a browser's profile keeps it. It holds the cookies that have an expiry
// (session cookies end with the browser, as in Chrome when it does not
// restore the session) and each storage key's localStorage, IndexedDB
// databases, Cache API caches and origin private file system, and the hosts
// that want to be asked over https only (HSTS). Session
// storage and service worker registrations are not kept.
//
// A storage key's parts are read when a page first uses one of them, and
// a part that changed is written once a second (storeInterval) and when
// the browser closes. Each part is a file of its own, which
// CacheFS.WriteFile replaces whole: "cookies", and for each storage key
// a name made of its hash and the part (".local", ".idb", ".caches",
// ".opfs"). A file starts with storeMagic and the storage key it is
// for; its values are in a binary form of their own (storeWriter), which
// keeps strings as they are (WTF-8: JSON would not). A directory-backed
// OPFS uses a separate index format and one file per body. The old
// inline form remains readable and is still used by memory profiles.

// The parts of a storage key's storage.
const (
	partLocal = iota
	partIDB
	partCaches
	partOPFS
	storeParts
)

var partNames = [storeParts]string{".local", ".idb", ".caches", ".opfs"}

const (
	storeMagic    = "scout-storage\x00\x01"
	opfsMagic     = "scout-opfs\x00\x01"
	cookiesFile   = "cookies"
	hstsFile      = "hsts" // the hosts to ask over https only (hsts.go), as JSON
	storeInterval = time.Second
	// maxStoreDepth bounds the nesting of a stored value read back.
	maxStoreDepth = 512
)

// profile keeps a browser's storage in its file system.
type profile struct {
	fsys CacheFS
	b    *Browser

	mu      sync.Mutex                   // (one writer at a time)
	saved   map[string][storeParts]int64 // the edits of each storage key written
	idbBuf  []byte                       // scratch for consecutive IndexedDB snapshots on disk
	cookies int64                        // the cookie edits written
	hsts    int                          // the version of the hstsStore written
	stop    chan struct{}
	done    chan struct{}
	once    sync.Once
}

// openProfile reads the cookies of fsys into b and starts writing what
// changes.
func openProfile(b *Browser, fsys CacheFS) *profile {
	p := &profile{fsys: fsys, b: b, saved: map[string][storeParts]int64{}, stop: make(chan struct{}), done: make(chan struct{})}
	if j := b.Jar(); j != nil {
		if data, err := fs.ReadFile(fsys, cookiesFile); err == nil {
			if recs, err := decodeCookies(data); err == nil {
				j.restore(recs)
			} else {
				b.log.Warn("profile: cookies", "err", err)
			}
		}
		p.cookies = j.editCount()
	}
	if data, err := fs.ReadFile(fsys, hstsFile); err == nil {
		b.hsts.decode(data)
	}
	go p.run()
	return p
}

func (p *profile) run() {
	defer close(p.done)
	t := time.NewTicker(storeInterval)
	defer t.Stop()
	for {
		select {
		case <-p.stop:
			return
		case <-t.C:
			p.flush()
		}
	}
}

// close writes what changed and stops writing.
func (p *profile) close() {
	p.once.Do(func() {
		close(p.stop)
		<-p.done
		p.flush()
	})
}

// storeName is the file of a part of a storage key's storage.
func storeName(key string, part int) string {
	h := sha256.Sum256([]byte(key))
	return "s" + hex.EncodeToString(h[:16]) + partNames[part]
}

// load fills s, new, with the storage key's storage the profile kept.
func (p *profile) load(key string, s *originStorage) {
	for part := range storeParts {
		data, err := fs.ReadFile(p.fsys, storeName(key, part))
		if err != nil {
			continue
		}
		r := &storeReader{buf: data}
		external := part == partOPFS && bytes.HasPrefix(data, []byte(opfsMagic))
		if external {
			r.buf = r.buf[len(opfsMagic):]
			if r.str() != key || s.files.profile == nil {
				continue
			}
		} else if r.header() != key {
			continue // (a hash collision, or damaged)
		}
		switch part {
		case partLocal:
			n := r.count()
			for range n {
				k := r.str()
				s.local.set(k, r.str())
			}
		case partIDB:
			s.idb = r.idb()
		case partCaches:
			s.caches = r.caches()
		case partOPFS:
			var files *opfsFiles
			if external {
				files = &s.files
				r.bodies = make(map[string]bool)
			}
			s.opfs = r.opfs(nil, 0, files)
			if r.missing {
				p.b.log.Warn("profile: missing or invalid OPFS file", "key", key)
			}
			if r.err == nil && s.opfs != nil {
				if s.files.restore(s.opfs) {
					s.edits[partOPFS]++
				}
			}
		}
		if r.err != nil {
			p.b.log.Warn("profile: storage", "key", key, "part", partNames[part], "err", r.err)
			if part == partOPFS {
				s.opfs = nil
				continue
			}
			// (none of it rather than half)
			s.local, s.idb, s.caches, s.opfs = newStorageArea(), map[string]*idbDatabase{}, nil, nil
			return
		}
	}
	s.local.mu.Lock()
	s.local.edits = 0
	s.local.mu.Unlock()
}

// flush writes the cookies and the parts of storage that changed since
// they were written.
func (p *profile) flush() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if j := p.b.Jar(); j != nil && j.editCount() != p.cookies {
		recs, edits := j.persistent()
		if p.write(cookiesFile, len(recs) == 0, func() []byte { return encodeCookies(recs) }) {
			p.cookies = edits
		}
	}
	if data, empty, version := p.b.hsts.encode(p.hsts); version != p.hsts {
		if p.write(hstsFile, empty, func() []byte { return data }) {
			p.hsts = version
		}
	}
	p.b.mu.Lock()
	keys := make([]string, 0, len(p.b.origins))
	stores := make([]*originStorage, 0, len(p.b.origins))
	for k, s := range p.b.origins {
		keys = append(keys, k)
		stores = append(stores, s)
	}
	p.b.mu.Unlock()
	wroteIDB := false
	for i, s := range stores {
		key := keys[i]
		saved := p.saved[key]
		edits := s.editCounts()
		for part := range storeParts {
			if edits[part] != saved[part] {
				p.savePart(key, s, part)
				wroteIDB = wroteIDB || part == partIDB
			}
		}
	}
	if !wroteIDB {
		p.idbBuf = nil
	}
}

// savePart writes a changed part with p.mu held. The edits count comes
// from the same snapshot as the bytes, even if other pages keep writing.
func (p *profile) savePart(key string, s *originStorage, part int) bool {
	// During a sync even a small edit can mean encoding tens of MiB
	// again under the storage lock. Reuse the last buffer until a quiet
	// tick. Only the disk backend is known to consume it synchronously
	// without retaining it or making an in-memory copy.
	var buf []byte
	if part == partIDB {
		buf = p.idbBuf
	}
	revision, data, empty := s.encodePart(key, part, buf)
	if _, disk := p.fsys.(*dirCache); disk && part == partIDB {
		p.idbBuf = nil
		if !empty && cap(data) <= 64<<20 {
			p.idbBuf = data[:0]
		}
	}
	if !p.write(storeName(key, part), empty, func() []byte { return data }) {
		return false
	}
	saved := p.saved[key]
	saved[part] = revision
	p.saved[key] = saved
	if part == partOPFS {
		s.opfsSaved(revision)
	}
	return true
}

// FileSystemSyncAccessHandle.flush also publishes the index that lets a
// new browser find the file. It needn't serialize any other site data.
func (p *profile) syncOPFS(key string, s *originStorage) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if s.editCounts()[partOPFS] != p.saved[key][partOPFS] && !p.savePart(key, s, partOPFS) {
		return false
	}
	f, err := s.files.root.OpenFile(storeName(key, partOPFS), os.O_RDWR, 0)
	if err != nil {
		return false
	}
	err = f.Sync()
	return f.Close() == nil && err == nil
}

// write writes a file of the profile, or removes it when it would be
// empty, and reports whether it did.
func (p *profile) write(name string, empty bool, data func() []byte) bool {
	var err error
	if empty {
		if err = p.fsys.Remove(name); errors.Is(err, fs.ErrNotExist) {
			err = nil
		}
	} else {
		err = p.fsys.WriteFile(name, data(), 0o600)
	}
	if err != nil {
		p.b.log.Warn("profile: write", "file", name, "err", err)
		return false
	}
	return true
}

// editCounts returns the counts of edits to each part.
func (s *originStorage) editCounts() [storeParts]int64 {
	s.mu.Lock()
	edits := s.edits
	s.mu.Unlock()
	s.local.mu.Lock()
	edits[partLocal] = s.local.edits
	s.local.mu.Unlock()
	return edits
}

// encodePart encodes a part of s, with the count of edits it reflects,
// and whether it is empty.
func (s *originStorage) encodePart(key string, part int, buf []byte) (int64, []byte, bool) {
	w := &storeWriter{buf: buf[:0]}
	if part == partOPFS && s.files.profile != nil {
		w.buf = append(w.buf, opfsMagic...)
		w.str(key)
	} else {
		w.header(key)
	}
	if part == partLocal {
		a := s.local
		a.mu.Lock()
		defer a.mu.Unlock()
		w.uvarint(uint64(len(a.keys)))
		for _, k := range a.keys {
			w.str(k)
			w.str(a.items[k])
		}
		return a.edits, w.buf, len(a.keys) == 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var empty bool
	switch part {
	case partIDB:
		w.idb(s.idb)
		empty = len(s.idb) == 0
	case partCaches:
		w.caches(s.caches)
		empty = len(s.caches) == 0
	case partOPFS:
		if s.opfs == nil {
			w.bool(false)
		} else {
			w.opfs(s.opfs, s.files.profile != nil)
		}
		empty = s.opfs == nil || len(s.opfs.kids) == 0
	}
	return s.edits[part], w.buf, empty
}

// ---------------------------------------------------------------------------
// The files' form: unsigned varints for counts and lengths, and stored
// values tagged by their type.

const (
	tagNull = iota
	tagUndefined
	tagFalse
	tagTrue
	tagFloat
	tagInt
	tagString
	tagBytes
	tagArray
	tagObject
)

type storeWriter struct{ buf []byte }

func (w *storeWriter) header(key string) {
	w.buf = append(w.buf, storeMagic...)
	w.str(key)
}

func (w *storeWriter) uvarint(x uint64) { w.buf = binary.AppendUvarint(w.buf, x) }
func (w *storeWriter) varint(x int64)   { w.buf = binary.AppendVarint(w.buf, x) }

func (w *storeWriter) str(s string) {
	w.uvarint(uint64(len(s)))
	w.buf = append(w.buf, s...)
}

func (w *storeWriter) bytes(b []byte) {
	w.uvarint(uint64(len(b)))
	w.buf = append(w.buf, b...)
}

func (w *storeWriter) bool(b bool) {
	if b {
		w.buf = append(w.buf, 1)
	} else {
		w.buf = append(w.buf, 0)
	}
}

func (w *storeWriter) time(t time.Time) {
	if t.IsZero() {
		w.varint(math.MinInt64)
		return
	}
	w.varint(t.UnixNano())
}

func (w *storeWriter) value(x any) {
	switch v := x.(type) {
	case nil:
		w.buf = append(w.buf, tagNull)
	case storedUndefinedT:
		w.buf = append(w.buf, tagUndefined)
	case bool:
		if v {
			w.buf = append(w.buf, tagTrue)
		} else {
			w.buf = append(w.buf, tagFalse)
		}
	case float64:
		w.buf = append(w.buf, tagFloat)
		w.buf = binary.LittleEndian.AppendUint64(w.buf, math.Float64bits(v))
	case int64:
		w.buf = append(w.buf, tagInt)
		w.varint(v)
	case int:
		w.buf = append(w.buf, tagInt)
		w.varint(int64(v))
	case string:
		w.buf = append(w.buf, tagString)
		w.str(v)
	case []byte:
		w.buf = append(w.buf, tagBytes)
		w.bytes(v)
	case []any:
		w.buf = append(w.buf, tagArray)
		w.uvarint(uint64(len(v)))
		for _, e := range v {
			w.value(e)
		}
	case *neutralObj:
		w.buf = append(w.buf, tagObject)
		w.uvarint(uint64(len(v.keys)))
		for i, k := range v.keys {
			w.str(k)
			w.value(v.vals[i])
		}
	default:
		w.buf = append(w.buf, tagUndefined) // (not a stored value)
	}
}

func (w *storeWriter) idb(dbs map[string]*idbDatabase) {
	names := make([]string, 0, len(dbs))
	for n := range dbs {
		names = append(names, n)
	}
	sort.Strings(names)
	w.uvarint(uint64(len(names)))
	for _, n := range names {
		db := dbs[n]
		w.str(n)
		w.value(db.version)
		w.value(db.nextSid)
		sids := make([]int64, 0, len(db.stores))
		for sid := range db.stores {
			sids = append(sids, sid)
		}
		sort.Slice(sids, func(i, j int) bool { return sids[i] < sids[j] })
		w.uvarint(uint64(len(sids)))
		for _, sid := range sids {
			st := db.stores[sid]
			w.varint(sid)
			w.value(st.spec)
			w.value(st.current)
			keys := make([]string, 0, len(st.records))
			for k := range st.records {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			w.uvarint(uint64(len(keys)))
			for _, k := range keys {
				r := st.records[k]
				w.str(k)
				w.value(r.key)
				w.value(r.value)
			}
		}
	}
}

func (w *storeWriter) caches(caches []*cacheList) {
	w.uvarint(uint64(len(caches)))
	for _, c := range caches {
		w.str(c.name)
		w.value(c.entries)
	}
}

// opfs writes the tree of n: a node is present (true), then its name, its
// kind, its time, its data and its children.
func (w *storeWriter) opfs(n *opfsNode, external bool) {
	w.bool(true)
	w.str(n.name)
	w.bool(n.dir)
	w.time(n.modified)
	if external {
		w.str(n.data.id)
		n.data.indexed = n.data.id != ""
	}
	if n.data.id == "" {
		w.bytes(n.data.mem)
	}
	w.uvarint(uint64(len(n.kids)))
	for _, k := range n.kids {
		w.opfs(k, external)
	}
}

func encodeCookies(recs []CookieRecord) []byte {
	w := &storeWriter{}
	w.header(cookiesFile)
	w.uvarint(uint64(len(recs)))
	for _, r := range recs {
		w.str(r.Name)
		w.str(r.Value)
		w.str(r.Domain)
		w.str(r.Path)
		w.time(r.Expires)
		w.time(r.lastAccess)
		w.bool(r.HttpOnly)
		w.bool(r.Secure)
		w.bool(r.HostOnly)
		w.str(r.SameSite)
	}
	return w.buf
}

func decodeCookies(data []byte) ([]CookieRecord, error) {
	r := &storeReader{buf: data}
	if r.header() != cookiesFile {
		return nil, errBadStore
	}
	n := r.count()
	recs := make([]CookieRecord, 0, n)
	for range n {
		var c CookieRecord
		c.Name, c.Value, c.Domain, c.Path = r.str(), r.str(), r.str(), r.str()
		c.Expires, c.lastAccess = r.time(), r.time()
		c.HttpOnly, c.Secure, c.HostOnly = r.bool(), r.bool(), r.bool()
		c.SameSite = r.str()
		recs = append(recs, c)
	}
	return recs, r.err
}

var errBadStore = errors.New("damaged storage file")

// storeReader reads what a storeWriter wrote. Past an error it reads
// zero values, and err tells.
type storeReader struct {
	buf     []byte
	err     error
	bodies  map[string]bool // a disk file must belong to only one entry
	missing bool
}

func (r *storeReader) fail() {
	if r.err == nil {
		r.err = errBadStore
	}
	r.buf = nil
}

// header returns the storage key a file is for ("" if it is not one).
func (r *storeReader) header() string {
	if len(r.buf) < len(storeMagic) || string(r.buf[:len(storeMagic)]) != storeMagic {
		r.fail()
		return ""
	}
	r.buf = r.buf[len(storeMagic):]
	return r.str()
}

func (r *storeReader) uvarint() uint64 {
	x, n := binary.Uvarint(r.buf)
	if n <= 0 {
		r.fail()
		return 0
	}
	r.buf = r.buf[n:]
	return x
}

func (r *storeReader) varint() int64 {
	x, n := binary.Varint(r.buf)
	if n <= 0 {
		r.fail()
		return 0
	}
	r.buf = r.buf[n:]
	return x
}

// count reads a count of items, each taking a byte at least.
func (r *storeReader) count() int {
	n := r.uvarint()
	if n > uint64(len(r.buf)) {
		r.fail()
		return 0
	}
	return int(n)
}

func (r *storeReader) take(n uint64) []byte {
	if n > uint64(len(r.buf)) {
		r.fail()
		return nil
	}
	b := r.buf[:n:n]
	r.buf = r.buf[n:]
	return b
}

func (r *storeReader) str() string { return string(r.take(r.uvarint())) }

func (r *storeReader) bytes() []byte { return append([]byte{}, r.take(r.uvarint())...) }

func (r *storeReader) bool() bool {
	b := r.take(1)
	return len(b) == 1 && b[0] != 0
}

func (r *storeReader) time() time.Time {
	x := r.varint()
	if x == math.MinInt64 {
		return time.Time{}
	}
	return time.Unix(0, x)
}

func (r *storeReader) value(depth int) any {
	if depth > maxStoreDepth {
		r.fail()
		return nil
	}
	tag := r.take(1)
	if len(tag) == 0 {
		return nil
	}
	switch tag[0] {
	case tagNull:
		return nil
	case tagUndefined:
		return storedUndefined
	case tagFalse:
		return false
	case tagTrue:
		return true
	case tagFloat:
		b := r.take(8)
		if len(b) < 8 {
			return nil
		}
		return math.Float64frombits(binary.LittleEndian.Uint64(b))
	case tagInt:
		return r.varint()
	case tagString:
		return r.str()
	case tagBytes:
		return r.bytes()
	case tagArray:
		n := r.count()
		out := make([]any, n)
		for i := range out {
			out[i] = r.value(depth + 1)
		}
		return out
	case tagObject:
		n := r.count()
		o := &neutralObj{keys: make([]string, n), vals: make([]any, n)}
		for i := range n {
			o.keys[i] = r.str()
			o.vals[i] = r.value(depth + 1)
		}
		return o
	}
	r.fail()
	return nil
}

func (r *storeReader) idb() map[string]*idbDatabase {
	dbs := map[string]*idbDatabase{}
	n := r.count()
	for range n {
		name := r.str()
		db := &idbDatabase{version: r.value(0), nextSid: r.value(0), gen: 1, stores: map[int64]*idbStore{}}
		ns := r.count()
		for range ns {
			sid := r.varint()
			st := &idbStore{spec: r.value(0), current: r.value(0), records: map[string]idbRecord{}}
			nr := r.count()
			for range nr {
				k := r.str()
				st.records[k] = idbRecord{key: r.value(0), value: r.value(0)}
			}
			db.stores[sid] = st
		}
		dbs[name] = db
	}
	return dbs
}

func (r *storeReader) caches() []*cacheList {
	n := r.count()
	out := make([]*cacheList, 0, n)
	for range n {
		c := &cacheList{name: r.str()}
		c.entries, _ = r.value(0).([]any)
		out = append(out, c)
	}
	return out
}

func (r *storeReader) opfs(parent *opfsNode, depth int, files *opfsFiles) *opfsNode {
	if !r.bool() {
		return nil
	}
	if depth > maxStoreDepth {
		r.fail()
		return nil
	}
	n := &opfsNode{name: r.str(), dir: r.bool(), parent: parent}
	n.modified = r.time()
	var id string
	if files != nil {
		id = r.str()
	}
	if id == "" {
		data := r.bytes()
		n.data = opfsData{mem: data, size: int64(len(data))}
	} else {
		if n.dir {
			r.fail()
			return nil
		}
		if !r.bodies[id] {
			n.data = files.attach(id)
			r.bodies[id] = true
		}
	}
	k := r.count()
	if id != "" && n.data.id == "" {
		// A lost body doesn't make its siblings unreadable. Don't rewrite
		// the index just because loading a file failed.
		if k != 0 {
			r.fail()
		}
		r.missing = true
		return nil
	}
	for range k {
		if kid := r.opfs(n, depth+1, files); kid != nil {
			n.kids = append(n.kids, kid)
		}
	}
	return n
}
