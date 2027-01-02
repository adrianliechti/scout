package codec

import (
	"bytes"
	"os"
	"testing"

	"github.com/adrianliechti/scout/internal/codec/mp4"
)

func track(t *testing.T, name string) *mp4.Track {
	t.Helper()
	f, err := os.Open("mp4/testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	st, _ := f.Stat()
	m, err := mp4.Open(f, st.Size())
	if err != nil {
		t.Fatal(err)
	}
	for _, tr := range m.Tracks {
		if tr.Kind == mp4.Video {
			return tr
		}
	}
	t.Fatal("no video track")
	return nil
}

func TestReorder(t *testing.T) {
	// ffprobe: has_b_frames=2 for both.
	avc := track(t, "av.mp4")
	sps, pps := AVCParameterSets(avc.Config)
	if len(sps) != 1 || len(pps) != 1 {
		t.Fatalf("parameter sets: %d %d", len(sps), len(pps))
	}
	if got := AVCReorder(sps[0]); got != 2 {
		t.Errorf("AVCReorder = %d, want 2", got)
	}
	if got := AVCConfig(sps, pps); !bytes.Equal(got[:5], avc.Config[:5]) || !bytes.Equal(got[6:], avc.Config[6:len(got)]) {
		t.Errorf("AVCConfig = % x, want % x", got, avc.Config)
	}
	if got := HEVCReorder(track(t, "hevc.mp4").Config); got != 2 {
		t.Errorf("HEVCReorder = %d, want 2", got)
	}
	// Baseline: none.
	if got := AVCReorder([]byte{0x67, 66, 0xC0, 30, 0xF4}); got != 0 {
		t.Errorf("baseline AVCReorder = %d", got)
	}
}

func TestAnnexB(t *testing.T) {
	s := []byte{0, 0, 0, 1, 0x67, 1, 2, 0, 0, 1, 0x68, 3, 0, 0, 0, 1, 0x65, 4, 5, 0}
	nalus := SplitAnnexB(s)
	if len(nalus) != 3 || !bytes.Equal(nalus[0], []byte{0x67, 1, 2}) || !bytes.Equal(nalus[1], []byte{0x68, 3}) || !bytes.Equal(nalus[2], []byte{0x65, 4, 5, 0}) {
		t.Fatalf("SplitAnnexB = % x", nalus)
	}
	if !IsAnnexB(s) || !IsAnnexB(append([]byte{0, 0}, s...)) || IsAnnexB([]byte{0, 0, 0, 3, 1, 2, 3}) {
		t.Error("IsAnnexB")
	}
	if got := LengthPrefixed(nalus[1:2]); !bytes.Equal(got, []byte{0, 0, 0, 2, 0x68, 3}) {
		t.Errorf("LengthPrefixed = % x", got)
	}
}

func TestADTS(t *testing.T) {
	// AAC LC, 44.1 kHz, stereo, 9 bytes: a 7-byte header and 2 of payload.
	frame := []byte{0xFF, 0xF1, 0x50, 0x80, 0x01, 0x3F, 0xFC, 0xAA, 0xBB}
	asc, payload, ok := ADTS(frame)
	if !ok || !bytes.Equal(asc, []byte{0x12, 0x10}) || !bytes.Equal(payload, []byte{0xAA, 0xBB}) {
		t.Fatalf("ADTS = % x % x %v", asc, payload, ok)
	}
	esds := ESDescriptor(asc)
	if esds[0] != 3 || !bytes.Contains(esds, []byte{5, 0x80, 0x80, 0x80, 2, 0x12, 0x10}) {
		t.Errorf("ESDescriptor = % x", esds)
	}
}

func TestConfigs(t *testing.T) {
	if got := VPCC("vp09.00.10.08"); !bytes.Equal(got, []byte{1, 0, 0, 0, 0, 10, 0x82, 1, 1, 1, 0, 0}) {
		t.Errorf("VPCC = % x", got)
	}
	if VPCC("vp09.00.10") != nil || VPCC("vp8") != nil {
		t.Error("VPCC of an invalid string")
	}
	if got := AV1C("av01.0.04M.08"); !bytes.Equal(got, []byte{0x81, 0x04, 0x0C, 0}) {
		t.Errorf("AV1C = % x", got)
	}
	if got := AV1C("av01.0.08H.10.0.110"); !bytes.Equal(got, []byte{0x81, 0x08, 0xCC, 0}) {
		t.Errorf("AV1C = % x", got)
	}
	if got := OpusHead(2, 48000); len(got) != 19 || got[9] != 2 {
		t.Errorf("OpusHead = % x", got)
	}
}

// An hvcC rebuilt from its parameter sets is the one a muxer wrote, but for
// what it may leave open (the segmentation and the frame rate).
func TestHEVCConfig(t *testing.T) {
	want := track(t, "hevc.mp4")
	sets := HEVCParameterSets(want.Config)
	got := HEVCConfig(sets[0], sets[1], sets[2])
	if len(got) < 23 || !bytes.Equal(got[:13], want.Config[:13]) || !bytes.Equal(got[16:19], want.Config[16:19]) || got[21] != want.Config[21] {
		t.Fatalf("HEVCConfig = % x\nwant % x", got, want.Config)
	}
	if again := HEVCParameterSets(got); !bytes.Equal(LengthPrefixed(again[1]), LengthPrefixed(sets[1])) || len(again[0]) != 1 || len(again[2]) != 1 {
		t.Errorf("parameter sets = % x", again)
	}
	if s := HEVCStream(got); s.Width != want.Width || s.Height != want.Height || !s.ReorderKnown {
		t.Errorf("HEVCStream = %+v, want %d×%d", s, want.Width, want.Height)
	}
	if HEVCConfig(nil, sets[1], sets[2]) != nil {
		t.Error("HEVCConfig without a VPS")
	}
}

func TestDescriptorLengths(t *testing.T) {
	// The nested descriptors cross the seven-bit boundaries at
	// different input lengths.
	for _, n := range []int{2, 96, 127, 128, 16384} {
		asc := bytes.Repeat([]byte{0xAA}, n)
		b := ESDescriptor(asc)
		for _, d := range []struct{ off, size int }{{0, n + 32}, {8, n + 18}, {26, n}} {
			got := 0
			for _, c := range b[d.off+1 : d.off+5] {
				got = got<<7 | int(c&127)
			}
			if got != d.size || b[d.off+4]&128 != 0 {
				t.Errorf("ASC %d, descriptor at %d = % x, want size %d", n, d.off, b[d.off:d.off+5], d.size)
			}
		}
		if !bytes.Equal(b[31:len(b)-6], asc) {
			t.Errorf("ASC of %d bytes did not survive", n)
		}
	}
}

func TestInvalidConfiguration(t *testing.T) {
	for _, c := range []string{
		"av01.0.99M.08", "av01.00.00M.08", "av01.0.00M.8", "av01.0.00M.08.0./10",
		"av01.0.00M.08.0.110.01.01.01.2", "av01.0.00M.08.0.110.01.01.01.0.extra",
	} {
		if AV1C(c) != nil {
			t.Errorf("accepted %s", c)
		}
	}
	if VPCC("vp09.+1.10.08") != nil {
		t.Error("accepted a signed VP9 profile")
	}
	if AVCConfig([][]byte{{0x67, 66, 0, 30}}, [][]byte{make([]byte, 65536)}) != nil {
		t.Error("accepted a PPS too large for avcC")
	}
	if SplitLengths(bytes.Repeat([]byte{255}, 8), 8) != nil {
		t.Error("accepted an invalid length field width")
	}
}
