package rtpsrtp

import (
	"bytes"
	"crypto/aes"
	"encoding/hex"
	"testing"
)

func TestSessionKeys(t *testing.T) {
	key, _ := hex.DecodeString("e1f97a0d3e018be0d64fa32c06de4139")
	rawSalt, _ := hex.DecodeString("0ec675ad498afeebb6960b3aabe6")
	var salt [14]byte
	copy(salt[:], rawSalt)
	master, _ := aes.NewCipher(key)
	for _, v := range []struct {
		label byte
		want  string
	}{
		{0, "c61e7a93744f39ee10734afe3ff7a087"},
		{1, "cebe321f6ff7716b6fd4ab49af256a156d38baa4"},
		{2, "30cbbc08863d8c85d49db34a9ae1"},
	} {
		if got := hex.EncodeToString(derive(master, salt, v.label, len(v.want)/2)); got != v.want {
			t.Fatalf("session key %d = %q, want %q", v.label, got, v.want)
		}
	}
}

func TestRTPRolloverAndReplay(t *testing.T) {
	send := New([16]byte{42}, [14]byte{17})
	receive := New([16]byte{42}, [14]byte{17})
	packets := make(map[uint16][]byte)
	for _, seq := range []uint16{65534, 65535, 0, 1} {
		plain := []byte{0x80, 111, byte(seq >> 8), byte(seq), 0, 0, 0, 0, 0, 0, 0, 9, 1, 2, 3}
		protected, err := send.ProtectRTP(plain)
		if err != nil {
			t.Fatal(err)
		}
		packets[seq] = protected
	}
	for _, seq := range []uint16{65534, 0, 65535, 1} {
		data, err := receive.UnprotectRTP(bytes.Clone(packets[seq]))
		if err != nil || !bytes.Equal(data[12:], []byte{1, 2, 3}) {
			t.Fatalf("sequence %d: %v %v", seq, data, err)
		}
		if _, err := receive.UnprotectRTP(packets[seq]); err == nil {
			t.Fatalf("duplicate sequence %d passed replay protection", seq)
		}
	}
}
