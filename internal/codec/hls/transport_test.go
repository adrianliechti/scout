package hls

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"testing"

	"github.com/adrianliechti/scout/internal/codec/mp4"
)

// A one-packet PES with an adaptation field and a presentation timestamp.
func packet(stream byte, pts int64, body []byte) []byte {
	p := make([]byte, 188)
	p[0], p[1], p[2], p[3] = 0x47, 0x41, stream, 0x30
	p[4] = byte(len(p) - 5 - 14 - len(body))
	b := p[5+int(p[4]):]
	b[2], b[3], b[6], b[7], b[8] = 1, stream, 0x80, 0x80, 5
	binary.BigEndian.PutUint16(b[4:], uint16(len(b)-6))
	b[9] = 0x21 | byte(pts>>29)&14
	binary.BigEndian.PutUint16(b[10:], uint16(pts>>14)|1)
	binary.BigEndian.PutUint16(b[12:], uint16(pts<<1)|1)
	copy(b[14:], body)
	return p
}

func TestTransport(t *testing.T) {
	// The parameter sets of a 480x270 generated test pattern. Dummy
	// picture and AAC payloads are enough to check the packet conversion.
	avc, _ := hex.DecodeString("00000001674d4015eca0f047f580880000030008000003018078b16cb00000000168ce0fc80000000165aaaa")
	aac := []byte{0xff, 0xf1, 0x4c, 0x80, 0x01, 0x3f, 0xfc, 3, 4}
	b := packet(0xe0, 1<<33-3000, avc)
	b = append(b, packet(0xc0, 1<<33-3000, bytes.Repeat(aac, 2))...)
	b = append(b, packet(0xe0, 0, []byte{0, 0, 1, 0x41, 0xaa})...)
	var ts Transport
	in, frames, err := ts.Segment(b)
	if err != nil || in == nil || len(in.Tracks) != 2 || len(frames) != 4 {
		t.Fatalf("init %v, frames %d, err %v", in, len(frames), err)
	}
	v, a := in.Tracks[0], in.Tracks[1]
	if v.Kind != mp4.Video || v.Width != 480 || v.Height != 270 || v.Codec != "avc1.4d4015" ||
		a.Kind != mp4.Audio || a.SampleRate != 48000 || a.Channels != 2 || a.Codec != "mp4a.40.2" {
		t.Fatalf("tracks: %+v, %+v", v, a)
	}
	if !frames[0].Sync || frames[1].Sync || frames[1].DTS-frames[0].DTS != 3000 || frames[0].Duration != 3000 ||
		!bytes.Equal(frames[0].Data, []byte{0, 0, 0, 3, 0x65, 0xaa, 0xaa}) ||
		frames[3].PTS-frames[2].PTS != 1024 || !bytes.Equal(frames[2].Data, []byte{3, 4}) {
		t.Fatalf("frames: %+v", frames)
	}
}

func FuzzTransport(f *testing.F) {
	f.Add(packet(0xc0, 1234, []byte{0xff, 0xf1, 0x4c, 0x80, 1, 0x3f, 0xfc, 3, 4}))
	f.Fuzz(func(t *testing.T, b []byte) {
		var ts Transport
		_, _, _ = ts.Segment(b)
	})
}
