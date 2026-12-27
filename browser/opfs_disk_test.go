package browser

import (
	"bytes"
	"io/fs"
	"strings"
	"testing"
)

func opfsDirectory(t *testing.T) *dirCache {
	t.Helper()
	fsys, err := DirCache(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	d := fsys.(*dirCache)
	t.Cleanup(func() { d.Close() })
	return d
}

func opfsBodies(t *testing.T, store *dirCache) []string {
	t.Helper()
	items, err := fs.ReadDir(store, ".")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, item := range items {
		if strings.Contains(item.Name(), ".opfs.") {
			names = append(names, item.Name())
		}
	}
	return names
}

func TestOPFSDiskRanges(t *testing.T) {
	cache, profile := opfsDirectory(t), opfsDirectory(t)
	opts := Options{Storage: profile, Cache: cache, Transport: storageSite{}}
	b := New(opts)
	defer b.Close()
	const origin = "https://a.test"
	p := storagePage(t, b, origin+"/")
	// Use a sparse file. This checks the old 64 MiB boundary without
	// allocating the whole length to write it, save it or inspect it.
	if got := await(t, p, `(async()=>{
        const root=await navigator.storage.getDirectory();
        const h=await root.getFileHandle("model.gguf",{create:true});
        const w=await h.createWritable();
        await w.seek(96*1024*1024);
        await w.write("GGUF");
        await w.close();
        const f=await h.getFile();
        const part=f.slice(-6).slice(2);
        const a=await part.bytes();a[0]=0;
        const r=f.slice(-4).stream().getReader();
        const chunk=await r.read();
        const {quota,usage}=await navigator.storage.estimate();
        return [f instanceof File,f.name,f.size,await part.text(),new TextDecoder().decode(chunk.value),
                (await r.read()).done,usage,quota].join(' ');
    })()`); got != "true model.gguf 100663300 GGUF GGUF true 100663300 1073741824" {
		t.Fatal(got)
	}
	b.Close()
	if files := opfsBodies(t, cache); len(files) != 0 {
		t.Fatalf("profile leaked to cache: %v", files)
	}
	names := opfsBodies(t, profile)
	if len(names) != 1 || strings.Contains(names[0], "model") {
		t.Fatalf("bodies: %v", names)
	}
	meta, err := fs.ReadFile(profile, storeName(origin, partOPFS))
	if err != nil || len(meta) > 1024 || bytes.Contains(meta, []byte("GGUF")) {
		t.Fatalf("index size %d, err %v", len(meta), err)
	}

	second := New(opts)
	defer second.Close()
	s := second.originStorage(origin)
	if n := s.lookup([]string{"model.gguf"}); n == nil || n.data.id == "" || n.data.mem != nil {
		t.Fatal("did not reopen disk file")
	}
	if got := await(t, storagePage(t, second, origin+"/again"), `(async()=>{
        const root=await navigator.storage.getDirectory();
        const h=await root.getFileHandle("model.gguf");
        const f=await h.getFile();
        const content=await f.slice(-4).text();
        const w=await h.createWritable();
        await w.write("new");
        const before=await f.slice(-4).text();
        await w.close();
        let changed;
        try{await f.slice(-4).arrayBuffer()}catch(e){changed=e.name}
        return [content,before,changed,await (await h.getFile()).text()].join(' ');
    })()`); got != "GGUF GGUF NotReadableError new" {
		t.Fatal(got)
	}
	second.profile.flush()
	if f := opfsBodies(t, profile); len(f) != 1 || f[0] == names[0] {
		t.Fatalf("replacement: %v", f)
	}
	if e := s.opfsRemove(nil, "model.gguf", false); e != "" {
		t.Fatal(e)
	}
	second.Close()
	if f := opfsBodies(t, profile); len(f) != 0 {
		t.Fatalf("deleted files: %v", f)
	}
}

func TestOPFSCacheLifetime(t *testing.T) {
	cache := opfsDirectory(t)
	opts := Options{Cache: cache, CacheSize: 1, Transport: storageSite{}}
	b := New(opts)
	defer b.Close()
	s := b.originStorage("https://a.test")
	name := []string{"x"}
	if e := s.opfsGet(nil, "x", false, true); e != "" {
		t.Fatal(e)
	}
	id, e := s.opfsOpenSync(name)
	if e != "" {
		t.Fatal(e)
	}
	const offset = 70 << 20
	if e = s.opfsSyncWrite(id, offset, []byte("abc")); e != "" {
		t.Fatal(e)
	}
	if sz, e := s.opfsSyncSize(id); e != "" || sz != offset+3 {
		t.Fatal(sz, e)
	}
	if got, e := s.opfsSyncRead(id, offset-1, 9); e != "" || string(got) != "\x00abc" {
		t.Fatalf("read %q %s", got, e)
	}
	if e = s.opfsSyncTruncate(id, 5); e != "" {
		t.Fatal(e)
	}
	s.opfsSyncClose(id)
	if f := opfsBodies(t, cache); len(f) != 1 {
		t.Fatalf("cache scratch files: %v", f)
	}
	other := New(opts)
	if other.originStorage("https://a.test").opfsUsage() != 0 {
		t.Fatal("cache shared site data with another browser")
	}
	other.Close()
	if f := opfsBodies(t, cache); len(f) != 1 {
		t.Fatalf("another browser removed the file: %v", f)
	}
	b.Close()
	if f := opfsBodies(t, cache); len(f) != 0 {
		t.Fatalf("temporary files left behind: %v", f)
	}
}

func TestOPFSQuotaAndSwap(t *testing.T) {
	dir := opfsDirectory(t)
	b := New(Options{Storage: dir})
	defer b.Close()
	s := b.originStorage("https://a.test")
	p := []string{"model"}
	if e := s.opfsGet(nil, "model", false, true); e != "" {
		t.Fatal(e)
	}
	seed, e := s.opfsOpenSync(p)
	if e != "" {
		t.Fatal(e)
	}
	if e = s.opfsSyncWrite(seed, 0, []byte("model")); e != "" {
		t.Fatal(e)
	}
	s.opfsSyncClose(seed)
	b.profile.flush()

	// The swap and the committed file both consume space, even though
	// they are for the same path. An error must release the write lock.
	swap, e := s.opfsOpenWritable(p, true)
	if e != "" {
		t.Fatal(e)
	}
	if e = s.opfsWrite(swap, 0, []byte("other")); e != "" {
		t.Fatal(e)
	}
	if e = s.opfsTruncate(swap, opfsQuota-4); e != opfsQuotaExceeded {
		t.Fatalf("swap: %s", e)
	}
	if s.opfsUsage() != 5 || len(opfsBodies(t, dir)) != 1 {
		t.Fatal("leaked temporary file or reservation")
	}
	handle, e := s.opfsOpenSync(p)
	if e != "" {
		t.Fatal(e)
	}
	if text, e := s.opfsSyncRead(handle, 0, 6); e != "" || string(text) != "model" {
		t.Fatalf("original changed: %q %s", text, e)
	}
	if e = s.opfsGet(nil, "other", false, true); e != "" {
		t.Fatal(e)
	}
	other, e := s.opfsOpenSync([]string{"other"})
	if e != "" {
		t.Fatal(e)
	}
	if e = s.opfsSyncWrite(other, opfsQuota-5, []byte{1}); e != opfsQuotaExceeded {
		t.Fatalf("shared quota: %s", e)
	}
	if e = s.opfsSyncWrite(other, 1<<62, []byte{1}); e != opfsQuotaExceeded {
		t.Fatalf("huge offset: %s", e)
	}
	if e = s.opfsSyncTruncate(handle, 1); e != "" {
		t.Fatal(e)
	}
	if e = s.opfsSyncWrite(other, 0, []byte{1}); e != "" {
		t.Fatal(e)
	}
	s.opfsSyncClose(other)
	s.opfsSyncClose(handle)

	if e = s.opfsMove([]string{"other"}, nil, "model"); e != "" {
		t.Fatal(e)
	}
	if usage := s.opfsUsage(); usage != 1 {
		t.Fatal("overwritten file charged", usage)
	}
	b.profile.flush()
	if f := opfsBodies(t, dir); len(f) != 1 {
		t.Fatalf("overwritten bodies: %v", f)
	}
	if e = s.opfsRemove(nil, "model", false); e != "" {
		t.Fatal(e)
	}
	b.profile.flush()
	if s.opfsUsage() != 0 || len(opfsBodies(t, dir)) != 0 {
		t.Fatal("remove didn't release file")
	}
}

func TestOPFSMigrateInline(t *testing.T) {
	dir := opfsDirectory(t)
	const key = "https://a.test"
	legacy := newOriginStorage()
	legacy.opfsGet(nil, "x", false, true)
	handle, _ := legacy.opfsOpenSync([]string{"x"})
	if e := legacy.opfsSyncWrite(handle, 0, []byte("old file")); e != "" {
		t.Fatal(e)
	}
	legacy.opfsSyncClose(handle)
	_, body, _ := legacy.encodePart(key, partOPFS, nil)
	if !bytes.HasPrefix(body, []byte(storeMagic)) || !bytes.Contains(body, []byte("old file")) {
		t.Fatal("expected inline profile")
	}
	if err := dir.WriteFile(storeName(key, partOPFS), body, 0600); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		b := New(Options{Storage: dir})
		s := b.originStorage(key)
		snap, e := s.opfsSnapshot([]string{"x"})
		if e != "" || snap.data.mem != nil || snap.data.id == "" {
			b.Close()
			t.Fatalf("disk snapshot: %+v %s", snap, e)
		}
		data, e := snap.read(0, 8)
		b.Close()
		if e != "" || string(data) != "old file" || s.opfsUsage() != 8 {
			t.Fatalf("migrated contents %q, err %s, used %d", data, e, s.opfsUsage())
		}
		if names := opfsBodies(t, dir); len(names) != 1 {
			t.Fatalf("migration duplicated files: %v", names)
		}
	}
}

func TestOPFSSyncFlush(t *testing.T) {
	store := opfsDirectory(t)
	b := New(Options{Storage: store})
	defer b.Close()
	const key = "https://model.test"
	s := b.originStorage(key)
	var first string
	for _, name := range []string{"a", "b"} {
		if e := s.opfsGet(nil, name, false, true); e != "" {
			t.Fatal(e)
		}
		id, e := s.opfsOpenSync([]string{name})
		if e != "" {
			t.Fatal(e)
		}
		if e = s.opfsSyncWrite(id, 0, []byte(name)); e != "" {
			t.Fatal(e)
		}
		if e = s.opfsSyncFlush(id); e != "" {
			t.Fatal(e)
		}

		// Load just the persisted state without waiting for the periodic
		// profile writer or closing the handle.
		reopened := newOriginStorage()
		reopened.files = b.opfsFiles(key)
		b.profile.load(key, reopened)
		snap, e := reopened.opfsSnapshot([]string{name})
		if e != "" || snap.data.id == "" {
			t.Fatalf("missing entry for %s after flush: %s", name, e)
		}
		if data, e := snap.read(0, 1); e != "" || string(data) != name {
			t.Fatalf("after flush, read %q, err %s", data, e)
		}
		if first == "" {
			first = reopened.files.prefix + snap.data.id
		}
		s.opfsSyncClose(id)
		if e := s.opfsSyncFlush(id); e != opfsInvalidState {
			t.Fatalf("flush after close: %s", e)
		}
	}
	b.Close()

	// Losing one body shouldn't hide or uncharge the rest of the tree.
	if err := store.Remove(first); err != nil {
		t.Fatal(err)
	}
	next := New(Options{Storage: store})
	defer next.Close()
	s = next.originStorage(key)
	if s.opfsUsage() != 1 || s.lookup([]string{"a"}) != nil || s.lookup([]string{"b"}) == nil {
		t.Fatal("unrelated file lost or missing file still charged")
	}
}
