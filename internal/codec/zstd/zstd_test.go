package zstd

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"testing/iotest"
)

// The test vectors were made with the reference implementation. The
// originals' SHA-256 stand in for them.
var digests = map[string]string{
	"text.1.zst":    "74bafd24523f8e4e3724b9ba40522cafc534887c568d9cca0cf2136a2b7eb740",
	"text.19.zst":   "74bafd24523f8e4e3724b9ba40522cafc534887c568d9cca0cf2136a2b7eb740",
	"text.fast.zst": "74bafd24523f8e4e3724b9ba40522cafc534887c568d9cca0cf2136a2b7eb740",
	"zeros.zst":     "886715e4051e827f4fe215df3053af3f85ad0d352db2c829c7487af6d78efe30",
	"random.zst":    "ca75a29c832d9e22676de6f4ec25c2b14b9c5ad7bbf25db652de02d68180a115",
	"skew.zst":      "5c7fe9e5ed39865e3134cbedf446fbb614802e7562aa2932d4c9312a93211808",
	"short.zst":     "448b5e839ac9b9eb9921f6a3aef18088144439fc8ccd161c38b9467137501927",
	"empty.zst":     "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
}

func digest(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func read(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestReader(t *testing.T) {
	for name, want := range digests {
		data := read(t, name)
		for how, in := range map[string]io.Reader{
			"whole": bytes.NewReader(data), "bytes": iotest.OneByteReader(bytes.NewReader(data))} {
			got, err := io.ReadAll(NewReader(in))
			if err != nil || digest(got) != want {
				t.Errorf("%s, %s: %d bytes, %v", name, how, len(got), err)
			}
		}
		for _, cut := range []int{1, 5, len(data) / 2} {
			if len(data) > cut {
				if _, err := io.ReadAll(NewReader(bytes.NewReader(data[:len(data)-cut]))); err == nil {
					t.Errorf("%s without its last %d bytes: no error", name, cut)
				}
			}
		}
	}
}

// A stream is a sequence of frames, with others to skip.
func TestFrames(t *testing.T) {
	short := read(t, "short.zst")
	skip := append([]byte{0x53, 0x2a, 0x4d, 0x18, 5, 0, 0, 0}, "skip!"...)
	got, err := io.ReadAll(NewReader(bytes.NewReader(bytes.Join([][]byte{skip, short, skip, short}, nil))))
	const text = "hello hello hello, zstd zstd frames frames\n"
	if err != nil || string(got) != text+text {
		t.Errorf("got %q, %v", got, err)
	}
}

func TestInvalid(t *testing.T) {
	for name, data := range map[string][]byte{
		"no zstd": []byte("<!doctype html>"), "large window": {0x28, 0xb5, 0x2f, 0xfd, 0, 0x71, 1, 0, 0},
		"a dictionary": {0x28, 0xb5, 0x2f, 0xfd, 0x21, 7, 0, 1, 0, 0}, "reserved block": {0x28, 0xb5, 0x2f, 0xfd, 0, 0x58, 7, 0, 0}} {
		if got, err := io.ReadAll(NewReader(bytes.NewReader(data))); err == nil {
			t.Errorf("%s: %q, no error", name, got)
		}
	}
	failed := errors.New("failed")
	if _, err := io.ReadAll(NewReader(iotest.ErrReader(failed))); err != failed {
		t.Errorf("a failing input: %v", err)
	}
}

// Damaged data gives an error or other output, never a panic.
func FuzzReader(f *testing.F) {
	for name := range digests {
		if b, err := os.ReadFile(filepath.Join("testdata", name)); err == nil {
			f.Add(b)
		}
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		_, _ = io.Copy(io.Discard, io.LimitReader(NewReader(bytes.NewReader(b)), 8<<20))
	})
}

// What was flushed is decoded without waiting for more.
func TestReaderFlush(t *testing.T) {
	r, w := io.Pipe()
	defer r.Close()
	z := NewReader(r)
	buf := make([]byte, 100)
	for i, part := range flushed {
		go func() {
			w.Write(part.data)
			if i == len(flushed)-1 {
				w.Close()
			}
		}()
		for got := ""; got != part.text; {
			n, err := z.Read(buf)
			if err != nil {
				t.Fatalf("after %q: %v", got, err)
			}
			got += string(buf[:n])
		}
	}
	if n, err := z.Read(buf); n != 0 || err != io.EOF {
		t.Errorf("at the end: %d, %v", n, err)
	}
}

var flushed = []struct {
	data []byte
	text string
}{
	{[]byte("\x28\xb5\x2f\xfd\x00\x58\x08\x00\x00\x61"), "a"},
	{[]byte("\x80\x00\x00\x64\x61\x74\x61\x3a\x20\x7b\x22\x6e\x22\x3a\x20\x31\x7d\x0a\x0a"), "data: {\"n\": 1}\n\n"},
	{[]byte("\x54\x00\x00\x20\x32\x7d\x0a\x0a\x01\x00\xc3\x4d\x20"), "data: {\"n\": 2}\n\n"},
	{[]byte("\x98\x01\x00\x64\x61\x74\x61\x3a\x20\x74\x68\x65\x20\x71\x75\x69\x63\x6b\x20\x62\x72\x6f\x77\x6e\x20\x66\x6f\x78\x20\x6a\x75\x6d\x70\x73\x20\x6f\x76\x65\x72\x20\x74\x68\x65\x20\x6c\x61\x7a\x79\x20\x64\x6f\x67\x0a\x0a"), "data: the quick brown fox jumps over the lazy dog\n\n"},
	{[]byte("\x08\x00\x00\x78"), "x"},
	{[]byte("\x01\x00\x00"), ""},
}
