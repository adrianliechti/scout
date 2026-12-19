package mp4

import (
	"bytes"
	"errors"
	"os"
	"testing"
)

// The test files are made with ffmpeg:
//
//	av.mp4: testsrc 64x48, 25 fps, 1 s, H.264 Main with B-frames (GOP 10);
//	        a 440 Hz sine, 22050 Hz mono, AAC LC; the movie box at the end
//	faststart.mp4: av.mp4 with the movie box first (-movflags +faststart)
//	hevc.mp4: testsrc 64x48, 10 fps, 0.5 s, HEVC Main (hvc1)
//	audio.m4a: a sine, 22050 Hz stereo, 0.5 s, AAC LC
func open(t *testing.T, name string) (*Movie, []byte) {
	t.Helper()
	data, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	m, err := Open(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return m, data
}

func TestAudioVideo(t *testing.T) {
	for _, name := range []string{"av.mp4", "faststart.mp4"} {
		m, data := open(t, name)
		if m.Duration != 1 || len(m.Tracks) != 2 {
			t.Fatalf("%s: duration %v, %d tracks", name, m.Duration, len(m.Tracks))
		}
		v, a := m.Tracks[0], m.Tracks[1]
		if v.Kind != Video || v.Format != "avc1" || v.Codec != "avc1.4d400a" || v.ConfigBox != "avcC" || v.Config[0] != 1 {
			t.Errorf("%s: video %v %s %s %s", name, v.Kind, v.Format, v.Codec, v.ConfigBox)
		}
		if v.Width != 64 || v.Height != 48 || v.Timescale != 12800 || v.Duration != 1 || len(v.Samples) != 25 {
			t.Errorf("%s: video %dx%d timescale %d duration %v, %d samples", name, v.Width, v.Height, v.Timescale, v.Duration, len(v.Samples))
		}
		// (ffprobe -show_packets: the edit list starts the media at 1024)
		want := []struct {
			i        int
			dts, pts int64
			size     uint32
			sync     bool
		}{{0, -1024, 0, 1050, true}, {1, -512, 1536, 18, false}, {2, 0, 512, 12, false}, {10, 4096, 5120, 371, true}, {24, 11264, 12288, 28, false}}
		for _, w := range want {
			s := v.Samples[w.i]
			if s.DTS != w.dts || s.PTS != w.pts || s.Size != w.size || s.Sync != w.sync || s.Duration != 512 {
				t.Errorf("%s: video sample %d: %+v", name, w.i, s)
			}
		}
		if a.Kind != Audio || a.Codec != "mp4a.40.2" || a.ConfigBox != "esds" || a.Config[0] != 3 || a.ObjectType != 0x40 {
			t.Errorf("%s: audio %v %s %s %x", name, a.Kind, a.Codec, a.ConfigBox, a.ObjectType)
		}
		if a.SampleRate != 22050 || a.Channels != 1 || a.Timescale != 22050 || len(a.Samples) != 23 || a.Duration != 1 {
			t.Errorf("%s: audio %v Hz, %d channels, timescale %d, %d samples, duration %v", name, a.SampleRate, a.Channels, a.Timescale, len(a.Samples), a.Duration)
		}
		if s := a.Samples[0]; s.PTS != -1024 || s.Size != 219 || !s.Sync { // the encoder's priming
			t.Errorf("%s: audio sample 0: %+v", name, s)
		}
		if s := a.Samples[22]; s.PTS != 21504 || s.Duration != 546 {
			t.Errorf("%s: last audio sample: %+v", name, s)
		}
		// every sample is in the file, and the two files have the same
		for _, tr := range m.Tracks {
			for _, s := range tr.Samples {
				if s.Offset < 0 || s.Offset+int64(s.Size) > int64(len(data)) {
					t.Fatalf("%s: sample outside the file: %+v", name, s)
				}
			}
		}
	}
	m1, d1 := open(t, "av.mp4")
	m2, d2 := open(t, "faststart.mp4")
	for k := range m1.Tracks {
		for i, s := range m1.Tracks[k].Samples {
			s2 := m2.Tracks[k].Samples[i]
			if !bytes.Equal(d1[s.Offset:s.Offset+int64(s.Size)], d2[s2.Offset:s2.Offset+int64(s2.Size)]) {
				t.Fatalf("track %d sample %d differs between the files", k, i)
			}
		}
	}
	if d1[m1.Tracks[0].Samples[0].Offset+4]&0x1f != 6 && d1[m1.Tracks[0].Samples[0].Offset+4]&0x1f != 5 {
		t.Errorf("the first video sample is not length-prefixed NAL units")
	}
}

func TestHEVC(t *testing.T) {
	m, _ := open(t, "hevc.mp4")
	v := m.Tracks[0]
	if v.Codec != "hvc1.1.6.L30.90" || v.ConfigBox != "hvcC" || v.Width != 64 || v.Height != 48 || len(v.Samples) != 5 || m.Duration != 0.5 {
		t.Errorf("hevc: %s %s %dx%d, %d samples, %v s", v.Codec, v.ConfigBox, v.Width, v.Height, len(v.Samples), m.Duration)
	}
	if s := v.Samples[0]; s.PTS != 0 || !s.Sync {
		t.Errorf("hevc: first sample %+v", s)
	}
}

func TestAudioOnly(t *testing.T) {
	m, _ := open(t, "audio.m4a")
	if len(m.Tracks) != 1 || m.Duration != 0.5 {
		t.Fatalf("m4a: %d tracks, %v s", len(m.Tracks), m.Duration)
	}
	a := m.Tracks[0]
	if a.Kind != Audio || a.Codec != "mp4a.40.2" || a.Channels != 2 || a.SampleRate != 22050 || len(a.Samples) != 12 {
		t.Errorf("m4a: %v %s, %d channels, %v Hz, %d samples", a.Kind, a.Codec, a.Channels, a.SampleRate, len(a.Samples))
	}
}

func TestDecodeStart(t *testing.T) {
	m, _ := open(t, "av.mp4")
	v, a := m.Tracks[0], m.Tracks[1]
	for _, c := range []struct {
		pts  int64
		want int
	}{{0, 0}, {5119, 0}, {5120, 10}, {12288, 20}, {-5, 0}} {
		if got := v.DecodeStart(c.pts); got != c.want {
			t.Errorf("video DecodeStart(%d) = %d, want %d", c.pts, got, c.want)
		}
	}
	if got := a.DecodeStart(a.Time(0.5)); a.Samples[got].PTS > a.Time(0.5) || a.Samples[got].PTS+1024 <= a.Time(0.5) {
		t.Errorf("audio DecodeStart(0.5 s) = %d (%+v)", got, a.Samples[got])
	}
}

func TestNotMP4(t *testing.T) {
	for _, data := range [][]byte{nil, []byte("RIFF\x00\x00\x00\x00WEBPVP8 "), []byte("\x1a\x45\xdf\xa3\x01\x00\x00\x00webm"), []byte("<html>")} {
		if _, err := Open(bytes.NewReader(data), int64(len(data))); !errors.Is(err, ErrNotMP4) {
			t.Errorf("%q: %v", data, err)
		}
	}
	if !Sniff([]byte("\x00\x00\x00\x18ftypmp42")) || Sniff([]byte("\x1a\x45\xdf\xa3")) {
		t.Error("Sniff")
	}
}

// Damaged files fail with an error, never a panic.
func TestDamaged(t *testing.T) {
	_, data := open(t, "faststart.mp4")
	for n := 0; n < len(data); n += 7 {
		_, _ = Open(bytes.NewReader(data[:n]), int64(n))
	}
	for i := 0; i < 2100; i += 3 {
		d := bytes.Clone(data)
		d[i] ^= 0xff
		_, _ = Open(bytes.NewReader(d), int64(len(d)))
	}
}

func FuzzOpen(f *testing.F) {
	for _, name := range []string{"faststart.mp4", "audio.m4a", "hevc.mp4"} {
		data, err := os.ReadFile("testdata/" + name)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(data)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		m, err := Open(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			return
		}
		for _, tr := range m.Tracks {
			tr.DecodeStart(0)
		}
	})
}
