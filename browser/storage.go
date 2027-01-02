package browser

import (
	"mime"
	"net/url"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/adrianliechti/scout/js"
)

// Origin storage: what an origin keeps in the browser, shared by all its
// pages and kept for the life of the Browser, or across runs in a
// profile (Options.Storage, profile.go): localStorage, IndexedDB
// databases, Cache API caches and the origin private file system (OPFS).
// Values cross runtimes as plain Go data (storeValue), so any page's
// realm can read what another wrote.
type originStorage struct {
	local *storageArea

	mu     sync.Mutex
	idb    map[string]*idbDatabase
	opfs   *opfsNode // the root directory, created on first use
	files  opfsFiles
	caches []*cacheList
	// edits counts the changes to the IndexedDB databases, the caches and
	// the file system, for the profile to write
	edits [storeParts]int64

	nextID   int64
	writes   map[int64]*opfsWritable
	syncs    map[int64]*opfsSyncHandle
	writeIDs map[*opfsNode]int // open writable streams per file (a shared lock)
	syncIDs  map[*opfsNode]int // open sync access handles per file (exclusive)
}

func newOriginStorage() *originStorage {
	return &originStorage{
		local:    newStorageArea(),
		idb:      map[string]*idbDatabase{},
		writes:   map[int64]*opfsWritable{},
		syncs:    map[int64]*opfsSyncHandle{},
		writeIDs: map[*opfsNode]int{},
		syncIDs:  map[*opfsNode]int{},
	}
}

// originStorage returns the storage of origin, creating it: as the
// profile kept it, if the browser has one.
func (b *Browser) originStorage(origin string) *originStorage {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := b.origins[origin]
	if s == nil {
		s = newOriginStorage()
		s.files = b.opfsFiles(origin)
		if b.profile != nil {
			b.profile.load(origin, s)
		}
		b.origins[origin] = s
	}
	return s
}

// clear empties the storage. Files that are open close.
func (s *originStorage) clear() {
	s.local.clear()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.idb) > 0 {
		clear(s.idb)
		s.edits[partIDB]++
	}
	if len(s.caches) > 0 {
		s.caches = nil
		s.edits[partCaches]++
	}
	for id, w := range s.writes {
		s.discardWritable(id, w)
	}
	clear(s.syncs)
	clear(s.syncIDs)
	if root := s.opfs; root != nil && len(root.kids) > 0 {
		s.edits[partOPFS]++
		// Detach the whole directory in one pass. Removing each entry
		// separately copies all the remaining siblings every time.
		for _, n := range root.kids {
			n.parent = nil
			s.files.remove(n, s.edits[partOPFS])
		}
		root.kids = nil
		root.modified = time.Now()
	}
}

// storage returns the origin storage of c (its storage key), or nil for
// an opaque origin, whose IndexedDB and file system then live and die
// with its realm.
func (c *Context) storage() *originStorage {
	key := c.storageKey()
	if key == "" {
		return nil
	}
	return c.page.b.originStorage(key)
}

// storageKey is c's origin, partitioned by the top-level site when a
// frame above it is cross-site (Storage Partitioning, as Chrome keys
// storage): a site embedded by another gets storage of its own there.
// A worker has its owner's key; an opaque origin, which is also that of a
// data: worker, has none.
func (c *Context) storageKey() string {
	if c.worker != nil && c.worker.service != nil {
		return c.worker.service.reg.key
	}
	o := c.origin()
	if o == "null" || o == "" {
		return ""
	}
	if c.worker != nil {
		return c.worker.owner.storageKey
	}
	if c.cookies.party != "" || c.fr == nil || c.fr.frame == nil {
		return o // (all of one site)
	}
	f := c.fr.frame
	for f.parent != nil {
		f = f.parent
	}
	if f.ctx == nil || f.ctx == c {
		return o
	}
	return o + " ^" + f.ctx.cookies.asker
}

// joinStorage gives c the Web Storage areas of its storage key.
func (c *Context) joinStorage() {
	key := c.storageKey()
	if key == "" || c.worker != nil {
		return
	}
	c.localStorage = c.page.b.storageFor(key)
	c.sessionStorage = c.page.sessionStorage[key]
	if c.sessionStorage == nil {
		c.sessionStorage = newStorageArea()
		c.page.sessionStorage[key] = c.sessionStorage
	}
}

// denyStorage throws what Chrome says when a document of an opaque origin
// reads window.localStorage or sessionStorage.
func (c *Context) denyStorage(name string) {
	why := "Access is denied for this document."
	switch f := c.bctx(); {
	case c.url.Scheme == "data":
		why = "Storage is disabled inside 'data:' URLs."
	case f != nil && c.sandboxed(sandboxOrigin):
		why = "The document is sandboxed and lacks the 'allow-same-origin' flag."
	}
	c.throwDOM("SecurityError", "Failed to read the '"+name+"' property from 'Window': "+why)
}

// siteOf is the site (scheme and registrable domain) of a document URL.
func siteOf(u *url.URL) string {
	if u == nil {
		return ""
	}
	if u.Scheme == "blob" {
		if inner, err := url.Parse(urlOrigin(u)); err == nil {
			u = inner
		}
	}
	return u.Scheme + "://" + registrable(u.Hostname())
}

// ---------------------------------------------------------------------------
// IndexedDB (idb.js keeps the API and its transactions; this keeps the data)

// idbDatabase is a committed database: its schema and records. Records are
// keyed by idb.js's canonical key string; keys and values are neutral.
type idbDatabase struct {
	version any // a number
	nextSid any
	gen     int64 // bumped by every commit
	stores  map[int64]*idbStore
}

type idbStore struct {
	spec    any // {sid, name, keyPath, autoIncrement, indexes}, as idb.js sent it
	current any // the key generator
	records map[string]idbRecord
}

type idbRecord struct{ key, value any }

// Stored values are plain Go data, independent of any runtime (a string
// value carries its runtime's interned atoms): nil (null), storedUndefined,
// bool, float64, string (WTF-8), []byte (an ArrayBuffer), []any (an
// array) and *neutralObj (a plain object).
type storedUndefinedT struct{}

var storedUndefined = storedUndefinedT{}

// storeValue copies a record tree built by a script (plain objects, arrays,
// primitives and ArrayBuffers) out of its runtime.
func storeValue(v js.Value) any {
	switch {
	case v.IsUndefined():
		return storedUndefined
	case v.IsNull():
		return nil
	case v.IsString():
		s, _ := v.WTF8()
		return s
	case v.IsNumber():
		return v.Float()
	case v.IsBool():
		return v.Truthy()
	}
	o, ok := asObj(v)
	if !ok {
		return storedUndefined // symbols and bigints are not in record trees
	}
	if o.ClassName() == "Array" {
		n := int(toInt(jsGet(o, "length")))
		out := make([]any, n)
		for i := 0; i < n; i++ {
			out[i] = storeValue(jsGet(o, strconv.Itoa(i)))
		}
		return out
	}
	if b, ok := arrayBufferBytes(o.Value()); ok {
		return append([]byte{}, b...)
	}
	keys := keysOf(o)
	out := &neutralObj{keys: keys, vals: make([]any, len(keys))}
	for i, k := range keys {
		out.vals[i] = storeValue(jsGet(o, k))
	}
	return out
}

// loadValue builds a stored value in vm.
func loadValue(vm *js.Realm, x any) js.Value {
	switch v := x.(type) {
	case nil:
		return js.Null
	case storedUndefinedT:
		return js.Undefined
	case bool:
		return js.Bool(v)
	case float64:
		return js.Number(v)
	case int64:
		return js.Number(float64(v))
	case string:
		return js.StringValue(v)
	case []byte:
		return vm.NewArrayBuffer(append([]byte{}, v...)).Value()
	case []any:
		items := make([]any, len(v))
		for i, e := range v {
			items[i] = loadValue(vm, e)
		}
		return toValue(vm, items).Object().Value()
	case *neutralObj:
		o := vm.NewObject()
		for i, k := range v.keys {
			_ = o.Set(k, loadValue(vm, v.vals[i]))
		}
		return o.Value()
	}
	return js.Undefined
}

// nget reads key of a stored object.
func nget(x any, key string) any {
	o, ok := x.(*neutralObj)
	if !ok {
		return nil
	}
	for i, k := range o.keys {
		if k == key {
			return o.vals[i]
		}
	}
	return nil
}

func nlist(x any) []any { l, _ := x.([]any); return l }

func nnum(x any) float64 { f, _ := x.(float64); return f }

func nstr(x any) string { s, _ := x.(string); return s }

func nobj(keys []string, vals ...any) *neutralObj { return &neutralObj{keys: keys, vals: vals} }

// idbCommit applies a transaction: a new schema (a versionchange
// transaction), then each store's changed records.
func (s *originStorage) idbCommit(name string, p any) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	db := s.idb[name]
	schema, upgrade := nget(p, "schema").([]any)
	if db == nil {
		if !upgrade {
			return -1 // deleted while the transaction ran
		}
		db = &idbDatabase{stores: map[int64]*idbStore{}}
		s.idb[name] = db
	}
	db.version = nget(p, "version")
	db.nextSid = nget(p, "nextSid")
	if upgrade {
		keep := map[int64]bool{}
		for _, spec := range schema {
			sid := int64(nnum(nget(spec, "sid")))
			keep[sid] = true
			st := db.stores[sid]
			if st == nil {
				st = &idbStore{records: map[string]idbRecord{}}
				db.stores[sid] = st
			}
			st.spec = spec
		}
		for sid := range db.stores {
			if !keep[sid] {
				delete(db.stores, sid)
			}
		}
	}
	for _, ch := range nlist(nget(p, "stores")) {
		st := db.stores[int64(nnum(nget(ch, "sid")))]
		if st == nil {
			continue
		}
		st.current = nget(ch, "current")
		for _, d := range nlist(nget(ch, "dels")) {
			delete(st.records, nstr(d))
		}
		for _, put := range nlist(nget(ch, "puts")) {
			if r := nlist(put); len(r) == 3 {
				st.records[nstr(r[0])] = idbRecord{key: r[1], value: r[2]}
			}
		}
	}
	db.gen++
	s.edits[partIDB]++
	return db.gen
}

// idbLoad is the committed state of a database, nil if there is none.
func (s *originStorage) idbLoad(name string) any {
	s.mu.Lock()
	defer s.mu.Unlock()
	db := s.idb[name]
	if db == nil {
		return nil
	}
	sids := make([]int64, 0, len(db.stores))
	for sid := range db.stores {
		sids = append(sids, sid)
	}
	sort.Slice(sids, func(i, j int) bool { return sids[i] < sids[j] })
	stores := make([]any, 0, len(sids))
	for _, sid := range sids {
		st := db.stores[sid]
		recs := make([]any, 0, len(st.records))
		for _, r := range st.records {
			recs = append(recs, []any{r.key, r.value})
		}
		stores = append(stores, nobj([]string{"spec", "current", "records"}, st.spec, st.current, recs))
	}
	return nobj([]string{"version", "nextSid", "gen", "stores"}, db.version, db.nextSid, float64(db.gen), stores)
}

func (s *originStorage) idbGen(name string) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if db := s.idb[name]; db != nil {
		return db.gen
	}
	return -1
}

func (s *originStorage) idbDelete(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.idb, name)
	s.edits[partIDB]++
}

// idbList is IDBFactory.databases(): the names and versions, by name.
func (s *originStorage) idbList() []any {
	s.mu.Lock()
	defer s.mu.Unlock()
	names := make([]string, 0, len(s.idb))
	for n := range s.idb {
		names = append(names, n)
	}
	sort.Strings(names)
	out := make([]any, len(names))
	for i, n := range names {
		out[i] = nobj([]string{"name", "version"}, n, s.idb[n].version)
	}
	return out
}

// ---------------------------------------------------------------------------
// Cache API (cache.js makes requests and responses from the entries)

// cacheList is a named cache: its entries, stored values ({url, method,
// headers, parts, bytes}) in insertion order.
type cacheList struct {
	name    string
	entries []any
}

func (s *originStorage) cache(name string) *cacheList {
	for _, c := range s.caches {
		if c.name == name {
			return c
		}
	}
	return nil
}

func (s *originStorage) cacheNames() []any {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]any, len(s.caches))
	for i, c := range s.caches {
		out[i] = c.name
	}
	return out
}

func (s *originStorage) cacheOpen(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cache(name) == nil {
		s.caches = append(s.caches, &cacheList{name: name})
		s.edits[partCaches]++
	}
}

func (s *originStorage) cacheDelete(name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, c := range s.caches {
		if c.name == name {
			s.caches = without(s.caches, i)
			s.edits[partCaches]++
			return true
		}
	}
	return false
}

func (s *originStorage) cacheHas(name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cache(name) != nil
}

// A missing header differs from a present header with an empty value.
// Fetch stores header names in lower case, sometimes on more than one line.
func cacheHeader(headers []any, name string) (string, bool) {
	var value strings.Builder
	var present bool
	for _, line := range headers {
		pair := nlist(line)
		if len(pair) != 2 || nstr(pair[0]) != name {
			continue
		}
		if present {
			value.WriteString(", ")
		}
		value.WriteString(nstr(pair[1]))
		present = true
	}
	return value.String(), present
}

// https://w3c.github.io/ServiceWorker/#request-matches-cached-item-algorithm
func cacheMatches(query, entry any) bool {
	if query == nil {
		return true
	}
	want, url := nstr(nget(query, "url")), nstr(nget(entry, "url"))
	if nget(query, "ignoreSearch") == true {
		want, _, _ = strings.Cut(want, "?")
		url, _, _ = strings.Cut(url, "?")
	}
	if want != url {
		return false
	}
	if nget(query, "ignoreVary") == true {
		return true
	}
	vary, _ := cacheHeader(nlist(nget(nget(entry, "parts"), "headers")), "vary")
	for field := range strings.SplitSeq(vary, ",") {
		name := strings.ToLower(strings.TrimSpace(field))
		if name == "" {
			continue
		}
		a, hasA := cacheHeader(nlist(nget(query, "headers")), name)
		b, hasB := cacheHeader(nlist(nget(entry, "headers")), name)
		if name == "*" || hasA != hasB || a != b {
			return false
		}
	}
	return true
}

// Entries are immutable. Copy the matching references under the lock and
// build the JS values after releasing it, even for matchAll.
func (s *originStorage) cacheQuery(name string, query any, mode string) any {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.cache(name)
	if mode == "delete" {
		if c == nil {
			return false
		}
		n := len(c.entries)
		c.entries = slices.DeleteFunc(c.entries, func(e any) bool { return cacheMatches(query, e) })
		if len(c.entries) == n {
			return false
		}
		s.edits[partCaches]++
		return true
	}
	var results []any
	if c == nil {
		return results
	}
	for _, e := range c.entries {
		if !cacheMatches(query, e) {
			continue
		}
		if mode == "keys" {
			e = nobj([]string{"url", "headers"}, nget(e, "url"), nget(e, "headers"))
		}
		results = append(results, e)
		if mode == "first" {
			break
		}
	}
	return results
}

// Apply the whole put/addAll batch atomically with respect to other pages
// and workers. Unrelated entries keep their original bodies and order.
func (s *originStorage) cachePut(name string, items []any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c := s.cache(name); c != nil && len(items) > 0 {
		for _, item := range items {
			c.entries = slices.DeleteFunc(c.entries, func(e any) bool { return cacheMatches(item, e) })
			c.entries = append(c.entries, item)
		}
		s.edits[partCaches]++
	}
}

// ---------------------------------------------------------------------------
// Origin private file system

// opfsNode is a file or a directory. Handles name entries by path, as
// Chrome's do: a handle to a removed file works again once a file of that
// name is back.
type opfsNode struct {
	name     string
	dir      bool
	parent   *opfsNode
	kids     []*opfsNode // in creation order
	data     opfsData
	modified time.Time
}

// opfsWritable is an open FileSystemWritableFileStream: writes go to a
// swap copy that replaces the file's data when the stream closes.
type opfsWritable struct {
	node *opfsNode
	data opfsData
	pos  int64
}

// opfsSyncHandle is an open FileSystemSyncAccessHandle: it reads and
// writes the file directly.
type opfsSyncHandle struct{ node *opfsNode }

// OPFS errors, which opfs.js turns into Chrome's DOMExceptions.
const (
	opfsNotFound       = "NotFoundError"
	opfsTypeMismatch   = "TypeMismatchError"
	opfsInvalidMod     = "InvalidModificationError"
	opfsNoModification = "NoModificationAllowedError"
	opfsAccessHandle   = "AccessHandleLocked"
	opfsInvalidState   = "InvalidStateError"
	opfsQuotaExceeded  = "QuotaExceededError"
)

func (s *originStorage) root() *opfsNode {
	if s.opfs == nil {
		s.opfs = &opfsNode{dir: true, modified: time.Now()}
	}
	return s.opfs
}

func (n *opfsNode) child(name string) *opfsNode {
	for _, k := range n.kids {
		if k.name == name {
			return k
		}
	}
	return nil
}

// lookup resolves a path of names from the root.
func (s *originStorage) lookup(p []string) *opfsNode {
	n := s.root()
	for _, name := range p {
		if !n.dir {
			return nil
		}
		if n = n.child(name); n == nil {
			return nil
		}
	}
	return n
}

// lookupKind resolves a path to an entry of the kind its handle has.
func (s *originStorage) lookupKind(p []string, dir bool) (*opfsNode, string) {
	n := s.lookup(p)
	if n == nil {
		return nil, opfsNotFound
	}
	if n.dir != dir {
		return nil, opfsTypeMismatch
	}
	return n, ""
}

// locked reports whether n, or an entry under it, has an open writable
// stream or sync access handle.
func (s *originStorage) locked(n *opfsNode) bool {
	if s.writeIDs[n] > 0 || s.syncIDs[n] > 0 {
		return true
	}
	for _, k := range n.kids {
		if s.locked(k) {
			return true
		}
	}
	return false
}

// opfsGet is getFileHandle/getDirectoryHandle on the directory at dir.
func (s *originStorage) opfsGet(dir []string, name string, wantDir, create bool) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, e := s.lookupKind(dir, true)
	if e != "" {
		return e
	}
	if n := d.child(name); n != nil {
		if n.dir != wantDir {
			return opfsTypeMismatch
		}
		return ""
	}
	if !create {
		return opfsNotFound
	}
	d.kids = append(d.kids, &opfsNode{name: name, dir: wantDir, parent: d, modified: time.Now()})
	s.edits[partOPFS]++
	return ""
}

// opfsList is the entries of the directory at dir: [name, kind] pairs.
func (s *originStorage) opfsList(dir []string) ([][2]string, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, e := s.lookupKind(dir, true)
	if e != "" {
		return nil, e
	}
	out := make([][2]string, len(d.kids))
	for i, k := range d.kids {
		kind := "file"
		if k.dir {
			kind = "directory"
		}
		out[i] = [2]string{k.name, kind}
	}
	return out, ""
}

func (n *opfsNode) detach() {
	p := n.parent
	for i, k := range p.kids {
		if k == n {
			p.kids = without(p.kids, i)
			break
		}
	}
	n.parent = nil
	p.modified = time.Now()
}

// opfsRemove is removeEntry(name) on the directory at dir.
func (s *originStorage) opfsRemove(dir []string, name string, recursive bool) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, e := s.lookupKind(dir, true)
	if e != "" {
		return e
	}
	n := d.child(name)
	if n == nil {
		return opfsNotFound
	}
	return s.remove(n, recursive)
}

func (s *originStorage) remove(n *opfsNode, recursive bool) string {
	if n.dir && len(n.kids) > 0 && !recursive {
		return opfsInvalidMod
	}
	if s.locked(n) {
		return opfsNoModification
	}
	n.detach()
	s.edits[partOPFS]++
	s.files.remove(n, s.edits[partOPFS])
	return ""
}

// opfsRemoveSelf is FileSystemHandle.remove(): the entry at p, recursively.
func (s *originStorage) opfsRemoveSelf(p []string, dir, recursive bool) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	n, e := s.lookupKind(p, dir)
	if e != "" {
		return e
	}
	if n.parent == nil {
		return opfsNoModification // the root
	}
	return s.remove(n, recursive)
}

// opfsMove renames or moves the file at p into the directory to (nil:
// where it is) as name.
func (s *originStorage) opfsMove(p []string, to []string, name string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	n, e := s.lookupKind(p, false)
	if e != "" {
		return e
	}
	d := n.parent
	if to != nil {
		if d, e = s.lookupKind(to, true); e != "" {
			return e
		}
	}
	if s.locked(n) {
		return opfsNoModification
	}
	if x := d.child(name); x != nil && x != n {
		if x.dir || s.locked(x) {
			return opfsInvalidMod
		}
		x.detach()
		s.files.remove(x, s.edits[partOPFS]+1)
	}
	n.detach()
	n.name, n.parent = name, d
	d.kids = append(d.kids, n)
	d.modified = time.Now()
	s.edits[partOPFS]++
	return ""
}

// Disk snapshots retain only the identity and modification time. A File
// must not silently return bytes from a later version of the file.
type opfsSnapshot struct {
	s        *originStorage
	path     []string
	data     opfsData
	modified time.Time
	typ      string
}

func (s *originStorage) opfsSnapshot(p []string) (*opfsSnapshot, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n, e := s.lookupKind(p, false)
	if e != "" {
		return nil, e
	}
	typ := ""
	if ext := path.Ext(n.name); ext != "" {
		if t := mime.TypeByExtension(strings.ToLower(ext)); t != "" {
			typ, _, _ = strings.Cut(t, ";")
		}
	}
	d := n.data
	d.mem = append([]byte(nil), d.mem...)
	return &opfsSnapshot{s, p, d, n.modified, typ}, ""
}

func (snap *opfsSnapshot) read(at, length int64) ([]byte, string) {
	s := snap.s
	s.mu.Lock()
	defer s.mu.Unlock()
	if snap.data.id != "" {
		n := s.lookup(snap.path)
		if n == nil || n.data.id != snap.data.id || !n.modified.Equal(snap.modified) {
			return nil, "NotReadableError"
		}
	}
	return s.files.read(&snap.data, at, length)
}

func (s *originStorage) id() int64 {
	s.nextID++
	return s.nextID
}

// opfsOpenWritable is createWritable(): a swap copy of the file (empty
// unless keepExistingData).
func (s *originStorage) opfsOpenWritable(p []string, keep bool) (int64, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n, e := s.lookupKind(p, false)
	if e != "" {
		return 0, e
	}
	if s.syncIDs[n] > 0 {
		return 0, opfsNoModification
	}
	w := &opfsWritable{node: n}
	if keep {
		w.data, e = s.files.clone(&n.data)
		if e != "" {
			return 0, e
		}
	}
	id := s.id()
	s.writes[id] = w
	s.writeIDs[n]++
	return id, ""
}

// opfsWrite writes data at position (or the stream's position when it is
// negative), padding with zeros past the end.
func (s *originStorage) opfsWrite(id, position int64, data []byte) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	w := s.writes[id]
	if w == nil {
		return opfsInvalidState
	}
	if position < 0 {
		position = w.pos
	}
	if e := s.files.write(&w.data, position, data, false); e != "" {
		s.discardWritable(id, w)
		return e
	}
	w.pos = position + int64(len(data))
	return ""
}

func writeAt(buf []byte, at int64, data []byte) []byte {
	if end := at + int64(len(data)); end > int64(len(buf)) {
		buf = append(buf, make([]byte, end-int64(len(buf)))...)
	}
	copy(buf[at:], data)
	return buf
}

func truncateTo(buf []byte, size int64) []byte {
	if size <= int64(len(buf)) {
		return buf[:size:size]
	}
	return append(buf, make([]byte, size-int64(len(buf)))...)
}

func (s *originStorage) opfsSeek(id, pos int64) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	w := s.writes[id]
	if w == nil {
		return opfsInvalidState
	}
	w.pos = pos
	return ""
}

func (s *originStorage) opfsTruncate(id, size int64) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	w := s.writes[id]
	if w == nil {
		return opfsInvalidState
	}
	if e := s.files.write(&w.data, size, nil, true); e != "" {
		s.discardWritable(id, w)
		return e
	}
	if w.pos > size {
		w.pos = size
	}
	return ""
}

// A failed write errors the stream, so it will no longer close or abort.
// Release the shared lock and swap copy on failure as well as on close.
func (s *originStorage) discardWritable(id int64, w *opfsWritable) {
	s.files.drop(&w.data, 0)
	delete(s.writes, id)
	if s.writeIDs[w.node]--; s.writeIDs[w.node] <= 0 {
		delete(s.writeIDs, w.node)
	}
}

// opfsCloseWritable ends a writable stream: commit replaces the file's
// data with the swap copy (close), or drops it (abort).
func (s *originStorage) opfsCloseWritable(id int64, commit bool) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	w := s.writes[id]
	if w == nil {
		return ""
	}
	defer s.discardWritable(id, w)
	if !commit {
		return ""
	}
	if w.node.parent == nil && w.node != s.opfs {
		return opfsNotFound // removed meanwhile
	}
	s.edits[partOPFS]++
	s.files.drop(&w.node.data, s.edits[partOPFS])
	w.node.data, w.data = w.data, opfsData{}
	w.node.modified = time.Now()
	return ""
}

// opfsOpenSync is createSyncAccessHandle(): an exclusive handle.
func (s *originStorage) opfsOpenSync(p []string) (int64, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n, e := s.lookupKind(p, false)
	if e != "" {
		return 0, e
	}
	if s.syncIDs[n] > 0 || s.writeIDs[n] > 0 {
		return 0, opfsAccessHandle
	}
	id := s.id()
	s.syncs[id] = &opfsSyncHandle{node: n}
	s.syncIDs[n]++
	return id, ""
}

// opfsSyncRead reads up to n bytes at at.
func (s *originStorage) opfsSyncRead(id, at, n int64) ([]byte, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := s.syncs[id]
	if h == nil {
		return nil, opfsInvalidState
	}
	return s.files.read(&h.node.data, at, n)
}

func (s *originStorage) opfsSyncWrite(id, at int64, data []byte) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := s.syncs[id]
	if h == nil {
		return opfsInvalidState
	}
	if e := s.files.write(&h.node.data, at, data, false); e != "" {
		return e
	}
	h.node.modified = time.Now()
	s.edits[partOPFS]++
	return ""
}

func (s *originStorage) opfsSyncTruncate(id, size int64) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := s.syncs[id]
	if h == nil {
		return opfsInvalidState
	}
	if e := s.files.write(&h.node.data, size, nil, true); e != "" {
		return e
	}
	h.node.modified = time.Now()
	s.edits[partOPFS]++
	return ""
}

func (s *originStorage) opfsSyncSize(id int64) (int64, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := s.syncs[id]
	if h == nil {
		return 0, opfsInvalidState
	}
	return h.node.data.size, ""
}

func (s *originStorage) opfsSyncClose(id int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := s.syncs[id]
	if h == nil {
		return
	}
	delete(s.syncs, id)
	if s.syncIDs[h.node]--; s.syncIDs[h.node] <= 0 {
		delete(s.syncIDs, h.node)
	}
}

// opfsUsage is the bytes the origin's files take (StorageManager.estimate).
func (s *originStorage) opfsUsage() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.files.used
}
