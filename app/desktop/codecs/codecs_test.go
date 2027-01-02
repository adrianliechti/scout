package codecs

import (
	"bytes"
	"encoding/binary"
	"runtime"
	"testing"
	"time"

	"github.com/adrianliechti/go-shell"
	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/internal/codec"
)

// output collects what a codec reports.
type output struct {
	pictures chan browser.DecodedPicture
	chunks   chan browser.EncodedPicture
	events   chan string
}

func newOutput() *output {
	return &output{make(chan browser.DecodedPicture, 64), make(chan browser.EncodedPicture, 64), make(chan string, 64)}
}

func (o *output) Picture(p browser.DecodedPicture) { o.pictures <- p }
func (o *output) Chunk(p browser.EncodedPicture)   { o.chunks <- p }
func (o *output) Audio(browser.DecodedAudio)       {}
func (o *output) Skipped()                         {}
func (o *output) Held()                            {}
func (o *output) Taken()                           {}
func (o *output) Flushed()                         { o.events <- "flushed" }
func (o *output) Failed(reason string)             { o.events <- reason }

func (o *output) wait(t *testing.T) {
	t.Helper()
	select {
	case e := <-o.events:
		if e != "flushed" {
			t.Fatal(e)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("nothing was flushed")
	}
}

// What the platform encodes, it decodes: eight grays, in order.
func TestHost(t *testing.T) {
	var h Host
	defer h.Close()
	c := browser.EncoderConfig{Codec: "avc1.42e01e", Width: 64, Height: 48, Bitrate: 1_000_000, Framerate: 30, Realtime: true}
	track := browser.MediaTrack{Kind: "video", Codec: c.Codec, Format: "avc1", Timescale: 1_000_000, LowLatency: true}
	if !h.Encodes(c) || !h.Decodes(track) {
		t.Skip("no codecs here")
	}
	out := newOutput()
	h.OpenEncoder(1, c, out)
	const count = 8
	gray := func(n int) byte { return byte(30 + 25*n) }
	for n := range count {
		h.Encode(1, browser.DecodedPicture{Timestamp: int64(n) * 33333, Format: "I420", Width: 64, Height: 48,
			Planes:  [][]byte{bytes.Repeat([]byte{gray(n)}, 64*48), bytes.Repeat([]byte{128}, 32*24), bytes.Repeat([]byte{128}, 32*24)},
			Strides: []int{64, 32, 32}}, n == 0)
	}
	h.FlushEncoder(1)
	out.wait(t)
	if len(out.chunks) != count {
		t.Fatalf("%d chunks of %d pictures", len(out.chunks), count)
	}
	for i := range count {
		p := <-out.chunks
		if i == 0 {
			sps, _ := codec.AVCParameterSets(p.Config)
			if s := codec.AVCStream(sps[0]); !p.Key || s.Width != 64 || s.Height != 48 {
				t.Fatalf("first chunk: key %v, %+v", p.Key, s)
			}
			track.Config, track.CodedWidth, track.CodedHeight = p.Config, 64, 48
			h.OpenDecoder(2, track, out)
		}
		h.Decode(2, browser.MediaSample{Data: p.Data, PTS: p.Timestamp, DTS: p.Timestamp, Sync: p.Key})
	}
	h.FlushDecoder(2)
	out.wait(t)
	if len(out.pictures) != count {
		t.Fatalf("%d pictures decoded", len(out.pictures))
	}
	for n := range count {
		p := <-out.pictures
		y := int(p.Planes[0][24*p.Strides[0]+32])
		if p.Timestamp != int64(n)*33333 || p.Width != 64 || p.Height != 48 || y < int(gray(n))-5 || y > int(gray(n))+5 {
			t.Errorf("picture %d: %d×%d at %d, Y %d, want %d", n, p.Width, p.Height, p.Timestamp, y, gray(n))
		}
	}
	// A track that can't be opened fails; the calls after it do nothing.
	track.CodedWidth = 0
	h.OpenDecoder(3, track, out)
	if e := <-out.events; e == "flushed" || e == "" {
		t.Errorf("event %q", e)
	}
	h.Decode(3, browser.MediaSample{Data: []byte{1}})
	h.FlushDecoder(3)
	h.CloseDecoder(3)
}

// A change of range starts a new stream. The parameter sets must describe
// the samples we sent, including when an RGB frame follows full-range YUV.
func TestHostRange(t *testing.T) {
	var h Host
	defer h.Close()
	c := browser.EncoderConfig{Codec: "avc1.42e01f", Width: 96, Height: 64}
	if !h.Encodes(c) {
		t.Skip("no encoder here")
	}
	out := newOutput()
	h.OpenEncoder(1, c, out)
	for i := range 3 {
		p := scene(i, c.Width, c.Height)
		p.FullRange = i != 0
		if i == 2 {
			p.Format, p.Strides, p.Planes = "RGBA", []int{4 * c.Width}, [][]byte{make([]byte, 4*c.Width*c.Height)}
		}
		h.Encode(1, p, false)
	}
	h.FlushEncoder(1)
	out.wait(t)
	if len(out.chunks) != 3 {
		t.Fatalf("got %d chunks, want 3", len(out.chunks))
	}
	for i := range 3 {
		p := <-out.chunks
		sps, _ := codec.AVCParameterSets(p.Config)
		if !p.Key || len(sps) == 0 || p.Timestamp != int64(i)*33333 {
			t.Fatalf("picture %d: key %t, %d SPS, timestamp %d", i, p.Key, len(sps), p.Timestamp)
		}
		if runtime.GOOS == "darwin" && codec.AVCStream(sps[0]).Color.Full != (i == 1) {
			t.Errorf("picture %d: wrong range in the SPS", i)
		}
	}
}

func TestDecodable(t *testing.T) {
	for _, c := range []struct {
		t    browser.MediaTrack
		want bool
	}{
		{browser.MediaTrack{Kind: "video", Codec: "avc1.42e01e"}, true}, // (its size comes with the stream)
		{browser.MediaTrack{Kind: "video", Codec: "vp09.00.10.08"}, true},
		{browser.MediaTrack{Kind: "video", Codec: "vp09.00.10.08", CodedWidth: 640, CodedHeight: 480}, true},
		{browser.MediaTrack{Kind: "video", Codec: "vp09.00.10.08", CodedWidth: 640}, false},
		{browser.MediaTrack{Kind: "video", Codec: "avc1.42e01e", CodedHeight: -1}, false},
		{browser.MediaTrack{Kind: "video", Codec: "av01.0.00M.08", CodedWidth: 8192, CodedHeight: 4352}, false},
		{browser.MediaTrack{Kind: "video", Codec: "avc1.42e01e", CodedWidth: 20000, CodedHeight: 480}, false},
		{browser.MediaTrack{Kind: "audio", Codec: "opus", Channels: 2, SampleRate: 48000}, true},
		{browser.MediaTrack{Kind: "audio", Codec: "opus", Channels: 0, SampleRate: 48000}, false},
	} {
		if got := decodable(c.t); got != c.want {
			t.Errorf("decodable(%+v) = %v", c.t, got)
		}
	}
}

// A decoder opens for the sizes Decodes says, around the smallest that
// Apple's hardware takes.
func TestSmallest(t *testing.T) {
	var h Host
	track := func(w, hh int) browser.MediaTrack {
		return browser.MediaTrack{Kind: "video", Codec: "vp09.00.10.08", Format: "vp09", Config: codec.VPCC("vp09.00.10.08"),
			Timescale: 1_000_000, CodedWidth: w, CodedHeight: hh}
	}
	if !h.Decodes(track(640, 480)) {
		t.Skip("no VP9 decoder here")
	}
	for _, size := range [][2]int{{62, 480}, {640, 62}, {64, 64}, {66, 50}, {640, 480}} {
		tr := track(size[0], size[1])
		d, err := newDecoder(tr)
		if err == nil {
			d.Close()
		}
		if got := h.Decodes(tr); got != (err == nil) {
			t.Errorf("Decodes(%d×%d) = %v, but opening it: %v", size[0], size[1], got, err)
		}
	}
	for _, c := range []struct {
		codec string
		w, h  int
		want  bool
	}{
		{"av01.0.00M.08", 62, 480, true}, {"av01.0.00M.08", 64, 64, false}, {"av01.0.00M.08", 0, 0, false},
		{"avc1.42e01e", 32, 32, false}, {"hvc1.1.6.L30.90", 32, 32, false},
	} {
		if got := tooSmall(browser.MediaTrack{Codec: c.codec, CodedWidth: c.w, CodedHeight: c.h}); got != c.want {
			t.Errorf("tooSmall(%s, %d×%d) = %v", c.codec, c.w, c.h, got)
		}
	}
}

// Ten-bit pictures come as P010: two samples of 3×1 luma, and its chroma.
func TestPictureP010(t *testing.T) {
	f := shell.MediaFrame{PTS: 7, Width: 3, Height: 1, Stride: 8, Depth: 10, Pix: []byte{
		0x40, 0x00, 0x80, 0x00, 0xC0, 0xFF, 0, 0, // Y: 1, 2, 1023
		0x40, 0x01, 0x80, 0x01, 0xC0, 0x01, 0x00, 0x02, // UV: 5 6, 7 8
	}}
	p := picture(f, true)
	want := [][]byte{{1, 0, 2, 0, 0xFF, 3}, {5, 0, 7, 0}, {6, 0, 8, 0}}
	if p.Format != "I420P10" || !p.Ordered || p.Timestamp != 7 || len(p.Planes) != 3 {
		t.Fatalf("picture = %+v", p)
	}
	for i := range want {
		if !bytes.Equal(p.Planes[i], want[i]) {
			t.Errorf("plane %d = % x, want % x", i, p.Planes[i], want[i])
		}
	}
}

// Compacting the luma and chroma must leave the next padded row intact.
func TestPictureP010Rows(t *testing.T) {
	const stride = 16
	f := shell.MediaFrame{Width: 5, Height: 3, Stride: stride, Depth: 10, Pix: make([]byte, 5*stride)}
	for i := 0; i < len(f.Pix); i += 2 {
		binary.LittleEndian.PutUint16(f.Pix[i:], uint16(i/2+1)<<6|63)
	}
	p := picture(f, false)
	for i, want := range [][]byte{
		{1, 2, 3, 4, 5, 9, 10, 11, 12, 13, 17, 18, 19, 20, 21},
		{25, 27, 29, 33, 35, 37}, {26, 28, 30, 34, 36, 38},
	} {
		var got []byte
		for j := 0; j < len(p.Planes[i]); j += 2 {
			got = append(got, p.Planes[i][j])
		}
		if !bytes.Equal(got, want) {
			t.Errorf("plane %d = %v, want %v", i, got, want)
		}
	}
}
