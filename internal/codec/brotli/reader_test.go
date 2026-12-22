package brotli

import (
	"bytes"
	"errors"
	"io"
	"testing"
	"testing/iotest"
)

func TestReader(t *testing.T) {
	for _, v := range vectors(t) {
		for name, in := range map[string]io.Reader{
			"whole": bytes.NewReader(v.data), "bytes": iotest.OneByteReader(bytes.NewReader(v.data)),
			"halves": iotest.DataErrReader(iotest.HalfReader(bytes.NewReader(v.data)))} {
			if got, err := io.ReadAll(NewReader(in)); err != nil || !v.want(got) {
				t.Errorf("%s, %s: %d bytes, %v", v.name, name, len(got), err)
			}
		}
		if len(v.data) > 2 {
			_, want := Decode(v.data[:len(v.data)-1], 1<<30)
			if _, err := io.ReadAll(NewReader(bytes.NewReader(v.data[:len(v.data)-1]))); err != want {
				t.Errorf("%s, cut: %v, want %v", v.name, err, want)
			}
		}
	}
	failed := errors.New("failed")
	if _, err := io.ReadAll(NewReader(io.MultiReader(bytes.NewReader([]byte{0x1b}), iotest.ErrReader(failed)))); err != failed {
		t.Errorf("a failing input: %v", err)
	}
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
	{[]byte("\x0b\x00\x80\x61"), "a"},
	{[]byte("\x78\x00\x08\x64\x61\x74\x61\x3a\x20\x7b\x22\x6e\x22\x3a\x20\x31\x7d\x0a\x0a"), "data: {\"n\": 1}\n\n"},
	{[]byte("\x78\x00\x80\x5f\x52\x41\xa6\xaf\x44\x09\x26\x06\x48\x63\x00"), "data: {\"n\": 2}\n\n"},
	{[]byte("\x90\x01\x80\xde\x91\x60\xe3\x24\x9f\xfb\x5e\xac\x04\x51\x98\x2b\x32\xb3\x7c\x3b\xc3\x03\x87\x1c\x1c\x18\xbf\x05\x9a\x07\x58\xf3\x00\x3d\x7d\xc1\x7b\xa4\x45\x5a\x53\x75\x64\xf6\xaa\x87\xca\x00"), "data: the quick brown fox jumps over the lazy dog\n\n"},
	{[]byte("\x00\x00\x08\x78"), "x"},
	{[]byte("\x03"), ""},
}
