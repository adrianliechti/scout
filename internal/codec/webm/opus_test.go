package webm

import (
	"bytes"
	"testing"

	"github.com/adrianliechti/scout/internal/codec/mp4"
)

func TestOpusRecording(t *testing.T) {
	for _, split := range []bool{false, true} {
		var p Parser
		w := OpusWriter{Channels: 1}
		var frames []mp4.Frame
		flush := func(final bool) {
			t.Helper()
			data := w.Flush(final)
			if w.Len() != 0 {
				t.Fatal("recorded data retained across flush")
			}
			_, fs, err := p.Append(data)
			if err != nil {
				t.Fatal(err)
			}
			frames = append(frames, fs...)
		}
		// Include an empty flush, several VINT sizes, and a cluster rollover.
		flush(false)
		for i := range 1900 {
			w.Write(bytes.Repeat([]byte{byte(i)}, i%200+1), 960)
			if split && (i == 0 || i == 12 || i == 1750) {
				flush(false)
			}
		}
		flush(true)
		frames = append(frames, p.Flush()...)
		in := p.Init()
		if in == nil || len(in.Tracks) != 1 || in.Tracks[0].Codec != "opus" ||
			in.Tracks[0].SampleRate != 48000 || in.Tracks[0].Channels != 1 || !split && in.Duration != 38 {
			t.Fatalf("init = %+v", in)
		}
		if len(frames) != 1900 {
			t.Fatalf("got %d frames", len(frames))
		}
		for i, f := range frames {
			if f.PTS != int64(i*20) || f.Duration != 20 || !bytes.Equal(f.Data, bytes.Repeat([]byte{byte(i)}, i%200+1)) {
				t.Fatalf("wrong frame %d: timestamp %d, duration %d, length %d", i, f.PTS, f.Duration, len(f.Data))
			}
		}
	}
}
