package codec_test

import (
	"bytes"
	"os"
	"testing"

	"github.com/adrianliechti/scout/internal/codec"
	"github.com/adrianliechti/scout/internal/codec/mp4"
	"github.com/adrianliechti/scout/internal/codec/webm"
)

func TestAV1Sample(t *testing.T) {
	b, err := os.ReadFile("webm/testdata/av1.webm")
	if err != nil {
		t.Fatal(err)
	}
	inits, frames, err := new(webm.Parser).Append(b)
	if err != nil {
		t.Fatal(err)
	}
	var track *mp4.Track
	for _, tr := range inits[0].Tracks {
		if tr.Kind == mp4.Video {
			track = tr
		}
	}
	if track == nil {
		t.Fatal("no video")
	}
	for _, f := range frames {
		if f.Track != track {
			continue
		}
		// As WebCodecs has it: a temporal delimiter goes first.
		config, sample, stream := codec.AV1Sample(append([]byte{0x12, 0}, f.Data...))
		if !bytes.Equal(config, track.Config) {
			t.Errorf("config = % x\nwant % x", config, track.Config)
		}
		if !bytes.Equal(sample, f.Data) {
			t.Error("the sample isn't the unit without its delimiter")
		}
		if stream.Width != track.CodedWidth || stream.Height != track.CodedHeight {
			t.Errorf("stream = %+v, want %d×%d", stream, track.CodedWidth, track.CodedHeight)
		}
		for i := range f.Data { // (cut short, it must not panic)
			codec.AV1Sample(f.Data[:i])
		}
		return
	}
	t.Fatal("no frame")
}

func TestAV1TruncatedSize(t *testing.T) {
	// A delimiter with an unterminated length stays intact for the decoder.
	for n := 1; n <= 8; n++ {
		b := append([]byte{0x12}, bytes.Repeat([]byte{0x80}, n)...)
		if n == 8 {
			b = append(b, 0, 0x32, 0)
		}
		if _, sample, _ := codec.AV1Sample(b); !bytes.Equal(sample, b) {
			t.Errorf("%d length bytes: sample = % x, want % x", n, sample, b)
		}
	}
}
