package webm

import (
	"bytes"
	"math/rand"
	"os"
	"testing"

	"github.com/adrianliechti/scout/internal/codec/mp4"
)

// The test files are made with ffmpeg:
//
//	av.webm: testsrc 64x48, 25 fps, 1 s, VP9 profile 0 (GOP 10); a sine,
//	         48 kHz mono, Opus (51 packets); known sizes, cues at the end
//	live.webm: av.webm remuxed as a live stream: a segment of unknown
//	           size, clusters of at most 400 ms, no cues
//	p2.webm: VP9 profile 2, 10 bits
//	av1.webm: testsrc 64x48, 10 fps, 0.5 s, AV1
func read(t testing.TB, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func parse(t *testing.T, data []byte, chunk int) ([]*mp4.Init, map[mp4.Kind][]mp4.Frame) {
	t.Helper()
	var p Parser
	var inits []*mp4.Init
	frames := map[mp4.Kind][]mp4.Frame{}
	for i := 0; i < len(data); i += chunk {
		in, fs, err := p.Append(data[i:min(i+chunk, len(data))])
		if err != nil {
			t.Fatalf("chunks of %d at %d: %v", chunk, i, err)
		}
		inits = append(inits, in...)
		for _, f := range fs {
			frames[f.Track.Kind] = append(frames[f.Track.Kind], f)
		}
	}
	// (the end of the stream: what the parser holds)
	for _, f := range p.flush(nil) {
		frames[f.Track.Kind] = append(frames[f.Track.Kind], f)
	}
	return inits, frames
}

func TestWebM(t *testing.T) {
	data := read(t, "av.webm")
	var ref map[mp4.Kind][]mp4.Frame
	for _, chunk := range []int{len(data), 1, 13, 500} {
		inits, frames := parse(t, data, chunk)
		if len(inits) != 1 || len(inits[0].Tracks) != 2 {
			t.Fatalf("chunks of %d: %d init segments", chunk, len(inits))
		}
		in := inits[0]
		v, a := in.Tracks[0], in.Tracks[1]
		if in.Duration < 0.99 || in.Duration > 1.01 || v.Kind != mp4.Video || v.Width != 64 || v.Height != 48 || v.Timescale != 1000 ||
			a.Kind != mp4.Audio || a.Codec != "opus" || a.SampleRate != 48000 || a.Channels != 1 || !bytes.HasPrefix(a.Config, []byte("OpusHead")) {
			t.Fatalf("init: %v s, %+v, %+v", in.Duration, *v, *a)
		}
		vf, af := frames[mp4.Video], frames[mp4.Audio]
		if len(vf) != 25 || len(af) != 51 {
			t.Fatalf("chunks of %d: %d video, %d audio frames", chunk, len(vf), len(af))
		}
		for i, f := range vf {
			if f.PTS != int64(i*40) || f.DTS != f.PTS || f.Duration != 40 || f.Sync != (i%10 == 0) {
				t.Fatalf("video frame %d: pts %d dur %d sync %v", i, f.PTS, f.Duration, f.Sync)
			}
		}
		// the codec, from the first key frame
		if c := vf[0].Track.Codec; c != "vp09.00.31.08" || vf[0].Track.ConfigBox != "vpcC" || len(vf[0].Track.Config) != 12 {
			t.Errorf("VP9: %s %x", c, vf[0].Track.Config)
		}
		for i, f := range af {
			if i > 0 && f.PTS != af[i-1].PTS+int64(af[i-1].Duration) || !f.Sync {
				t.Fatalf("audio frame %d: pts %d (after %d+%d)", i, f.PTS, af[i-1].PTS, af[i-1].Duration)
			}
		}
		if ref == nil {
			ref = frames
			continue
		}
		for k, fs := range frames {
			for i, f := range fs {
				if !bytes.Equal(f.Data, ref[k][i].Data) || f.PTS != ref[k][i].PTS {
					t.Fatalf("chunks of %d: %v frame %d differs", chunk, k, i)
				}
			}
		}
	}

	// the live stream: the same frames, in clusters of unknown sizes (its
	// remux put the audio 7 ms later, for Opus's codec delay)
	_, live := parse(t, read(t, "live.webm"), 777)
	for k, fs := range ref {
		if len(live[k]) != len(fs) {
			t.Fatalf("live: %d %v frames, want %d", len(live[k]), k, len(fs))
		}
		shift := live[k][0].PTS - fs[0].PTS
		for i, f := range fs {
			if !bytes.Equal(live[k][i].Data, f.Data) || live[k][i].PTS != f.PTS+shift {
				t.Fatalf("live: %v frame %d differs", k, i)
			}
		}
	}
}

func TestCodecs(t *testing.T) {
	_, f := parse(t, read(t, "p2.webm"), 4096)
	if v := f[mp4.Video]; len(v) == 0 || v[0].Track.Codec != "vp09.02.31.10" || v[0].Track.Config[6]>>4 != 10 {
		t.Errorf("VP9 profile 2: %v", v[0].Track.Codec)
	}
	in, f := parse(t, read(t, "av1.webm"), 4096)
	if v := in[0].Tracks[0]; v.Codec != "av01.0.00M.08" || v.ConfigBox != "av1C" || len(f[mp4.Video]) != 5 {
		t.Errorf("AV1: %s %s, %d frames", v.Codec, v.ConfigBox, len(f[mp4.Video]))
	}
}

func TestIndex(t *testing.T) {
	data := read(t, "av.webm")
	cues, err := Index(bytes.NewReader(data), int64(len(data)))
	if err != nil || len(cues) == 0 {
		t.Fatalf("Index: %v, %v", cues, err)
	}
	for _, c := range cues {
		if id, _, _, ok, _ := header(data[c.Offset:]); !ok || id != idCluster {
			t.Fatalf("cue %+v is not at a cluster", c)
		}
	}
	// seek: start again at a cue's cluster, after the tracks
	last := cues[len(cues)-1]
	var p Parser
	if _, _, err := p.Append(data[:cues[0].Offset]); err != nil || p.Init() == nil {
		t.Fatalf("init: %v", err)
	}
	p.Reset()
	_, fs, err := p.Append(data[last.Offset:])
	if err != nil {
		t.Fatal(err)
	}
	fs = append(fs, p.flush(nil)...)
	if len(fs) == 0 || float64(fs[0].PTS)/1000 < last.Time-0.001 {
		t.Errorf("after the seek to %v s: %d frames from %d", last.Time, len(fs), fs[0].PTS)
	}
	// a live stream has none
	live := read(t, "live.webm")
	if cues, err := Index(bytes.NewReader(live), int64(len(live))); err != nil || len(cues) != 0 {
		t.Errorf("live: %v, %v", cues, err)
	}
}

func TestDamaged(t *testing.T) {
	data := read(t, "av.webm")
	r := rand.New(rand.NewSource(1))
	for range 3000 {
		d := bytes.Clone(data)
		for range 1 + r.Intn(4) {
			d[r.Intn(len(d))] ^= byte(1 + r.Intn(255))
		}
		var p Parser
		_, _, _ = p.Append(d)
		_, _ = Index(bytes.NewReader(d), int64(len(d)))
	}
}

func FuzzParser(f *testing.F) {
	f.Add(read(f, "av.webm"))
	f.Add(read(f, "live.webm"))
	f.Fuzz(func(t *testing.T, data []byte) {
		var p Parser
		_, _, _ = p.Append(data)
		_, _ = Index(bytes.NewReader(data), int64(len(data)))
	})
}
