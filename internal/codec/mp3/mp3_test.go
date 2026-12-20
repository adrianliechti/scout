package mp3

import (
	"bytes"
	"math/rand"
	"os"
	"testing"

	"github.com/adrianliechti/scout/internal/codec/mp4"
)

// The test files are made with ffmpeg (libmp3lame): a 440 Hz sine, 2 s,
//
//	cbr.mp3: 44.1 kHz stereo, 64 kbit/s, an ID3 tag (its title)
//	vbr.mp3: 44.1 kHz stereo, VBR (quality 6), a Xing table
//	mpeg2.mp3: 22.05 kHz mono, 32 kbit/s (MPEG-2, 576 samples a frame)
//
// They have 78, 78 and 79 frames of audio (ffprobe), after the Xing or
// Info frame.
func parseAll(t *testing.T, name string, chunk int) (*mp4.Init, []mp4.Frame) {
	t.Helper()
	data, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	p := Parser{}
	p.SetSize(int64(len(data)))
	var inits []*mp4.Init
	var frames []mp4.Frame
	for i := 0; i < len(data); i += chunk {
		in, fs, err := p.Append(data[i:min(i+chunk, len(data))])
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		inits, frames = append(inits, in...), append(frames, fs...)
	}
	frames = append(frames, p.Flush()...)
	if len(inits) != 1 {
		t.Fatalf("%s: %d init segments", name, len(inits))
	}
	return inits[0], frames
}

func TestFiles(t *testing.T) {
	for _, c := range []struct {
		name             string
		rate, ch, frames int
		samples          uint32
		duration         float64
	}{
		{"cbr.mp3", 44100, 2, 78, 1152, 2.0375},
		{"vbr.mp3", 44100, 2, 78, 1152, 2.0375},
		{"mpeg2.mp3", 22050, 1, 79, 576, 2.0637},
	} {
		for _, chunk := range []int{1 << 20, 1, 333} {
			in, frames := parseAll(t, c.name, chunk)
			tr := in.Tracks[0]
			if tr.Codec != "mp3" || tr.ObjectType != 0x6B || int(tr.SampleRate) != c.rate || tr.Channels != c.ch || tr.Timescale != uint32(c.rate) {
				t.Errorf("%s: track %+v", c.name, *tr)
			}
			if d := in.Duration; d < c.duration-0.002 || d > c.duration+0.03 {
				t.Errorf("%s: duration %v, want %v", c.name, d, c.duration)
			}
			if len(frames) != c.frames {
				t.Fatalf("%s (chunks of %d): %d frames, want %d", c.name, chunk, len(frames), c.frames)
			}
			for i, f := range frames {
				if f.PTS != int64(i)*int64(c.samples) || f.Duration != c.samples || !f.Sync || f.Data[0] != 0xff {
					t.Fatalf("%s frame %d: pts %d dur %d", c.name, i, f.PTS, f.Duration)
				}
			}
		}
	}
}

func TestIndex(t *testing.T) {
	for _, name := range []string{"cbr.mp3", "vbr.mp3"} {
		data, _ := os.ReadFile("testdata/" + name)
		cues := Index(bytes.NewReader(data), int64(len(data)))
		if len(cues) == 0 || cues[0].Time != 0 {
			t.Fatalf("%s: cues %v", name, cues)
		}
		// a seek: the parser finds the frame after a cue, at its time
		in, _ := parseAll(t, name, 1<<20)
		c := cues[len(cues)/2]
		var p Parser
		p.Append(data[:c.Offset])
		p.Reset()
		p.SeekTime(c.Time)
		_, fs, err := p.Append(data[c.Offset:])
		if err != nil || len(fs) == 0 {
			t.Fatalf("%s: after the seek to %+v: %d frames, %v", name, c, len(fs), err)
		}
		if got := float64(fs[0].PTS) / float64(in.Tracks[0].Timescale); got < c.Time-0.001 || got > c.Time+0.001 {
			t.Errorf("%s: the frame after the seek at %v s, want %v", name, got, c.Time)
		}
	}
	if !Sniff([]byte("ID3\x04\x00")) || Sniff([]byte("\x1a\x45\xdf\xa3....")) || Sniff([]byte("<html>")) {
		t.Error("Sniff")
	}
}

func TestDamaged(t *testing.T) {
	data, _ := os.ReadFile("testdata/vbr.mp3")
	r := rand.New(rand.NewSource(1))
	for range 2000 {
		d := bytes.Clone(data)
		for range 1 + r.Intn(4) {
			d[r.Intn(len(d))] ^= byte(1 + r.Intn(255))
		}
		var p Parser
		_, _, _ = p.Append(d)
		_ = Index(bytes.NewReader(d), int64(len(d)))
	}
	// not MP3 at all: no frames, an error once it has looked far enough
	var p Parser
	_, fs, err := p.Append(bytes.Repeat([]byte("x"), maxScan+10))
	if err == nil || len(fs) != 0 {
		t.Errorf("not MP3: %d frames, %v", len(fs), err)
	}
}

func FuzzParser(f *testing.F) {
	data, _ := os.ReadFile("testdata/cbr.mp3")
	f.Add(data)
	f.Fuzz(func(t *testing.T, data []byte) {
		var p Parser
		_, _, _ = p.Append(data)
		_ = Index(bytes.NewReader(data), int64(len(data)))
	})
}
