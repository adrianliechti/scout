package mp4

import (
	"bytes"
	"errors"
	"testing"

	"github.com/adrianliechti/scout/internal/codec"
)

func TestAudioRecording(t *testing.T) {
	for _, typ := range []string{"opus", "mp4a.40.2"} {
		for _, split := range []bool{false, true} {
			w := AudioWriter{Channels: 1}
			config, step := codec.OpusHead(1, 48000), uint32(960)
			if typ == "mp4a.40.2" {
				config, step = codec.ESDescriptor([]byte{0x11, 0x88}), 1024
				w.ESDescriptor = config
			}
			var data []byte
			for i := range 35 {
				w.Write(bytes.Repeat([]byte{byte(i)}, i+1), step)
				if split && i%4 == 0 {
					data = append(data, w.Flush(false)...)
				}
			}
			data = append(data, w.Flush(true)...)
			m, err := Open(bytes.NewReader(data), int64(len(data)))
			if !errors.Is(err, ErrFragmented) || m == nil || len(m.Tracks) != 1 {
				t.Fatalf("mp4 open: %v %v", m, err)
			}
			var parser SegmentParser
			inits, frames, err := parser.Append(data)
			if err != nil || len(inits) != 1 || len(frames) != 35 {
				t.Fatalf("%s: %d inits, %d frames: %v", typ, len(inits), len(frames), err)
			}
			track := inits[0].Tracks[0]
			if track.Codec != typ || track.SampleRate != 48000 || track.Channels != 1 || !bytes.Equal(track.Config, config) ||
				!split && inits[0].Duration != float64(35*step)/48000 {
				t.Fatalf("init: %+v track: %+v", inits[0], track)
			}
			for i, f := range frames {
				if f.Duration != step || f.PTS != int64(i)*int64(step) || !bytes.Equal(f.Data, bytes.Repeat([]byte{byte(i)}, i+1)) {
					t.Fatalf("sample %d: %+v", i, f)
				}
			}
		}
	}
}
