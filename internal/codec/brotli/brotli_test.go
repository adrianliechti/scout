package brotli

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The test vectors are from the reference implementation's tests/testdata.
// Where the original is too large to keep, its SHA-256 stands in for it.
var digests = map[string]string{
	"zeros.compressed":               "8a39d2abd3999ab73c34db2476849cddf303ce389b35826850f9a700589b4a90",
	"zerosukkanooa.compressed":       "3f54e9caa8aa46d5eafde978d92ab5ebff42bac1396327320430c3b02fdcb77a",
	"backward65536.compressed":       "a6dbac2165542001c574fe1d5ed6ca646203660c228cac57b47a9fec68c20217",
	"quickfox_repeated.compressed":   "254fdc641d1a65d0b1e427e4b0a1e16a96a5242adb98af71833782ba99c3dd82",
	"alice29.txt.compressed":         "7467306ee0feed4971260f3c87421154a05be571d944e9cb021a5713700c38f0",
	"compressed_file.compressed":     "69e902ef5cd9247302e4f66c313271bcff32eeb38e5eec7ca7744cf98106d5c2",
	"compressed_repeated.compressed": "9538e078cb2d9493befede2c004dafcfcbf5a3caf0329285e7d4d49b48da0734",
}

type vector struct {
	name string
	data []byte
	want func(got []byte) bool
}

func vectors(t testing.TB) []vector {
	t.Helper()
	files, err := filepath.Glob("testdata/*.compressed*")
	if err != nil || len(files) == 0 {
		t.Fatal("no test vectors", err)
	}
	var vs []vector
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		name := filepath.Base(f)
		v := vector{name: name, data: data}
		if digest, ok := digests[name]; ok {
			v.want = func(got []byte) bool {
				sum := sha256.Sum256(got)
				return hex.EncodeToString(sum[:]) == digest
			}
		} else {
			orig, err := os.ReadFile(f[:strings.Index(f, ".compressed")])
			if err != nil {
				t.Fatal(err)
			}
			v.want = func(got []byte) bool { return bytes.Equal(got, orig) }
		}
		vs = append(vs, v)
	}
	// Streams of 65535 empty metadata meta-blocks, and of as many empty
	// uncompressed meta-blocks, as in empty.compressed.17 and .18.
	empty := func(got []byte) bool { return len(got) == 0 }
	vs = append(vs,
		vector{"metadata", append(append([]byte{1, 3}, bytes.Repeat([]byte{6}, 65535)...), 3), empty},
		vector{"padding", append(append([]byte{1, 0xb}, bytes.Repeat([]byte{0, 0x58, 0x16}, 65535)...), 0, 0x58, 3), empty})
	return vs
}

func TestDecode(t *testing.T) {
	for _, v := range vectors(t) {
		got, err := Decode(v.data, 1<<30)
		if err != nil {
			t.Errorf("%s: %v", v.name, err)
			continue
		}
		if !v.want(got) {
			t.Errorf("%s: wrong output (%d bytes)", v.name, len(got))
		}
		if _, err := Decode(v.data, len(got)); err != nil {
			t.Errorf("%s: limit %d: %v", v.name, len(got), err)
		}
		if len(got) > 0 {
			if _, err := Decode(v.data, len(got)-1); err != errTooLarge {
				t.Errorf("%s: limit %d: %v, want %v", v.name, len(got)-1, err, errTooLarge)
			}
		}
		// Data after the stream is ignored.
		if got2, err := Decode(append(v.data[:len(v.data):len(v.data)], 0xff, 1, 2), 1<<30); err != nil || !bytes.Equal(got, got2) {
			t.Errorf("%s: with trailing data: %v", v.name, err)
		}
	}
}

func TestDictionary(t *testing.T) {
	sum := sha256.Sum256(dictionary())
	if len(dictionary()) != 122784 || hex.EncodeToString(sum[:]) != "20e42eb1b511c21806d4d227d07e5dd06877d8ce7b3a817f378f313653f35c70" {
		t.Errorf("dictionary: %d bytes, SHA-256 %x", len(dictionary()), sum)
	}
}

// Every proper prefix of a stream is truncated.
func TestTruncated(t *testing.T) {
	for _, v := range vectors(t) {
		step := max(1, len(v.data)/200)
		for n := len(v.data) - 1; n >= 0; n -= step {
			if _, err := Decode(v.data[:n], 1<<30); err == nil {
				t.Errorf("%s: no error for %d of %d bytes", v.name, n, len(v.data))
			}
		}
	}
}

// Corrupt streams decode or fail, without panicking.
func TestCorrupt(t *testing.T) {
	for _, v := range vectors(t) {
		data := bytes.Clone(v.data)
		step := max(1, len(data)*8/400)
		for bit := 0; bit < len(data)*8; bit += step {
			data[bit/8] ^= 1 << (bit % 8)
			Decode(data, 1<<24)
			data[bit/8] ^= 1 << (bit % 8)
		}
	}
	// Streams that differ from valid ones in a reserved or padding bit.
	for _, tc := range []struct{ valid, invalid []byte }{
		{[]byte{0x81, 1}, []byte{0x91, 1}},                                     // window size, large window
		{[]byte{0x1a}, []byte{0x3a}},                                           // metadata, reserved bit
		{[]byte{0, 0, 0x10, 'a', 3}, []byte{0, 0, 0x30, 'a', 3}},               // uncompressed, padding
		{[]byte{0x0b, 0, 0x80, 0x61, 0x03}, []byte{0x0b, 0, 0x80, 0x61, 0x13}}, // last, padding
	} {
		if _, err := Decode(tc.valid, 1<<20); err != nil {
			t.Errorf("%x: %v", tc.valid, err)
		}
		if _, err := Decode(tc.invalid, 1<<20); err == nil {
			t.Errorf("%x: no error", tc.invalid)
		}
	}
}

func FuzzDecode(f *testing.F) {
	for _, v := range vectors(f) {
		if len(v.data) < 4096 {
			f.Add(v.data)
		}
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		got, err := Decode(data, 1<<22)
		if err != nil {
			return
		}
		if again, err := Decode(data, len(got)); err != nil || !bytes.Equal(got, again) {
			t.Fatalf("limit %d: %v", len(got), err)
		}
		if len(got) > 0 {
			if _, err := Decode(data, len(got)-1); err != errTooLarge {
				t.Fatalf("limit %d: %v", len(got)-1, err)
			}
		}
	})
}

func BenchmarkDecode(b *testing.B) {
	for _, name := range []string{"alice29.txt.compressed", "compressed_repeated.compressed"} {
		data, err := os.ReadFile("testdata/" + name)
		if err != nil {
			b.Fatal(err)
		}
		out, _ := Decode(data, 1<<30)
		b.Run(name, func(b *testing.B) {
			b.SetBytes(int64(len(out)))
			for b.Loop() {
				Decode(data, 1<<30)
			}
		})
	}
}
