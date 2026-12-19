package mp4

import (
	"bytes"
	"errors"
	"math/rand"
	"os"
	"testing"
)

// The fragmented test files hold av.mp4's samples:
//
//	frag.mp4: av.mp4 fragmented at each key frame, audio and video in each
//	          fragment (-movflags frag_keyframe+empty_moov+default_base_moof),
//	          without edit lists
//	dash/: av.mp4 as DASH segments of 0.4 s, video (v-) and audio (a-)
//	       apart, each with an init segment (with edit lists), and styp and
//	       sidx boxes before each fragment
func readFile(t testing.TB, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// byTrack groups frames by their track's kind.
func byTrack(frames []Frame) map[Kind][]Frame {
	out := map[Kind][]Frame{}
	for _, f := range frames {
		out[f.Track.Kind] = append(out[f.Track.Kind], f)
	}
	return out
}

// sameSamples checks frames against a progressive track's samples: the
// same data and sync flags, with times shifted by shift (times false: the
// times aren't checked).
func sameSamples(t *testing.T, name string, frames []Frame, tr *Track, data []byte, shift int64, times bool) {
	t.Helper()
	if len(frames) != len(tr.Samples) {
		t.Fatalf("%s: %d frames, want %d", name, len(frames), len(tr.Samples))
	}
	for i, s := range tr.Samples {
		f := frames[i]
		if times && (f.DTS != s.DTS+shift || f.PTS != s.PTS+shift || f.Duration != s.Duration) || f.Sync != s.Sync ||
			!bytes.Equal(f.Data, data[s.Offset:s.Offset+int64(s.Size)]) {
			t.Fatalf("%s frame %d: dts %d pts %d dur %d sync %v (%d bytes), want %+v", name, i, f.DTS, f.PTS, f.Duration, f.Sync, len(f.Data), s)
		}
	}
}

func TestFragmented(t *testing.T) {
	m, data := open(t, "av.mp4")
	frag := readFile(t, "frag.mp4")
	// all at once, then in pieces of every size
	for _, chunk := range []int{len(frag), 1, 7, 100, 1000} {
		var p SegmentParser
		var inits []*Init
		var frames []Frame
		for i := 0; i < len(frag); i += chunk {
			in, fs, err := p.Append(frag[i:min(i+chunk, len(frag))])
			if err != nil {
				t.Fatalf("chunks of %d: %v", chunk, err)
			}
			inits, frames = append(inits, in...), append(frames, fs...)
		}
		if len(inits) != 1 || len(inits[0].Tracks) != 2 {
			t.Fatalf("chunks of %d: %d init segments", chunk, len(inits))
		}
		v, a := inits[0].Tracks[0], inits[0].Tracks[1]
		if v.Codec != "avc1.4d400a" || v.Width != 64 || v.Timescale != 12800 || a.Codec != "mp4a.40.2" || a.SampleRate != 22050 {
			t.Errorf("tracks: %s %dx%d %d, %s %v", v.Codec, v.Width, v.Height, v.Timescale, a.Codec, a.SampleRate)
		}
		k := byTrack(frames)
		// (no edit lists: the times are av.mp4's before its edit list;
		// ffmpeg made the first audio frame longer for the encoder's
		// delay, 1764 for 1024)
		sameSamples(t, "video", k[Video], m.Tracks[0], data, 1024, true)
		sameSamples(t, "audio", k[Audio], m.Tracks[1], data, 0, false)
		au := k[Audio]
		for i, f := range au {
			if want := int64(0); i > 0 {
				want = au[i-1].DTS + int64(au[i-1].Duration)
				if f.DTS != want || f.PTS != f.DTS {
					t.Fatalf("audio frame %d at %d, want %d", i, f.DTS, want)
				}
			}
		}
		if au[0].DTS != 0 || au[1].DTS != 1764 {
			t.Errorf("audio starts %d, %d", au[0].DTS, au[1].DTS)
		}
	}
}

func TestDASHSegments(t *testing.T) {
	m, data := open(t, "av.mp4")
	for i, kind := range []string{"v", "a"} {
		var p SegmentParser
		var frames []Frame
		in, _, err := p.Append(readFile(t, "dash/"+kind+"-init.m4s"))
		if err != nil || len(in) != 1 {
			t.Fatalf("%s init: %v", kind, err)
		}
		for _, seg := range []string{"-1", "-2", "-3"} {
			_, fs, err := p.Append(readFile(t, "dash/"+kind+seg+".m4s"))
			if err != nil {
				t.Fatalf("%s%s: %v", kind, seg, err)
			}
			frames = append(frames, fs...)
		}
		// (edit lists: the same times as av.mp4)
		sameSamples(t, kind, frames, m.Tracks[i], data, 0, true)
	}
}

func TestSegmentErrors(t *testing.T) {
	var p SegmentParser
	if _, _, err := p.Append(readFile(t, "dash/v-1.m4s")); !errors.Is(err, ErrNoInit) {
		t.Errorf("media segment first: %v", err)
	}
	// an abort in the middle of a segment: the next starts afresh
	p = SegmentParser{}
	if _, _, err := p.Append(readFile(t, "dash/v-init.m4s")); err != nil {
		t.Fatal(err)
	}
	seg := readFile(t, "dash/v-1.m4s")
	if _, fs, err := p.Append(seg[:len(seg)/2]); err != nil || len(fs) != 0 {
		t.Fatalf("half a segment: %d frames, %v", len(fs), err)
	}
	p.Reset()
	if _, fs, err := p.Append(readFile(t, "dash/v-2.m4s")); err != nil || len(fs) == 0 {
		t.Fatalf("after Reset: %d frames, %v", len(fs), err)
	}
	// damaged streams fail, never panic
	frag := readFile(t, "frag.mp4")
	r := rand.New(rand.NewSource(1))
	for range 3000 {
		d := bytes.Clone(frag)
		for range 1 + r.Intn(4) {
			d[r.Intn(len(d))] ^= byte(1 + r.Intn(255))
		}
		var p SegmentParser
		_, _, _ = p.Append(d)
	}
}

func FuzzSegments(f *testing.F) {
	f.Add(readFile(f, "frag.mp4"))
	f.Add(append(readFile(f, "dash/a-init.m4s"), readFile(f, "dash/a-1.m4s")...))
	f.Fuzz(func(t *testing.T, data []byte) {
		var p SegmentParser
		_, _, _ = p.Append(data)
	})
}
