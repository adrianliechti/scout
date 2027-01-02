package codecs

import (
	"testing"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/internal/codec"
	"github.com/adrianliechti/scout/internal/codec/h264"
)

// scene is picture n of a moving scene with edges, gradients and noise.
func scene(n, w, h int) browser.DecodedPicture {
	y, u, v := make([]byte, w*h), make([]byte, w*h/4), make([]byte, w*h/4)
	seed := uint32(n*7919 + 1)
	for i := range y {
		x, row := i%w, i/w
		y[i] = byte((x + row + 3*n) / 8)
		if (x+5*n)/40%2 == (row+2*n)/24%2 {
			y[i] = 220 - y[i]/2
		}
		if x > w/2 && row > h/2 {
			seed = seed*1664525 + 1013904223
			y[i] += byte(seed >> 28)
		}
	}
	for i := range u {
		u[i], v[i] = byte(64+(i%(w/2)+2*n)%128), byte(64+(i/(w/2)+n)%128)
	}
	return browser.DecodedPicture{Timestamp: int64(n) * 33333, Format: "I420", Width: w, Height: h,
		Planes: [][]byte{y, u, v}, Strides: []int{w, w / 2, w / 2}}
}

// Scout's own H.264 decoder and the platform's give the same pictures, to
// the bit, of what the platform encodes.
func TestH264AsPlatform(t *testing.T) {
	const w, h, count = 642, 362, 12
	for _, name := range []string{"avc1.42e01f", "avc1.4d401f", "avc1.64001f"} {
		t.Run(name, func(t *testing.T) {
			var host Host
			defer host.Close()
			c := browser.EncoderConfig{Codec: name, Width: w, Height: h, Bitrate: 2_000_000, Framerate: 30}
			track := browser.MediaTrack{Kind: "video", Codec: name, Format: "avc1", Timescale: 1_000_000, CodedWidth: w, CodedHeight: h}
			if !host.Encodes(c) || !host.Decodes(track) {
				t.Skip("no codecs here")
			}
			out := newOutput()
			host.OpenEncoder(1, c, out)
			for n := range count {
				host.Encode(1, scene(n, w, h), n == 0)
			}
			host.FlushEncoder(1)
			out.wait(t)

			var d h264.Decoder
			ours := map[int64]*h264.Frame{}
			for i := range len(out.chunks) {
				p := <-out.chunks
				if i == 0 {
					track.Config = p.Config
					host.OpenDecoder(2, track, out)
					sps, pps := codec.AVCParameterSets(p.Config)
					if err := d.Decode(append(sps, pps...), nil); err != nil {
						t.Fatal(err)
					}
				}
				host.Decode(2, browser.MediaSample{Data: p.Data, PTS: p.Timestamp, DTS: int64(i) * 33333, Sync: p.Key})
				if err := d.Decode(codec.SplitLengths(p.Data, 4), func(f *h264.Frame) { ours[p.Timestamp] = f }); err != nil {
					t.Fatal(err)
				}
			}
			host.FlushDecoder(2)
			out.wait(t)
			if len(out.pictures) != count || len(ours) != count {
				t.Fatalf("%d pictures of the platform's, %d of ours, want %d", len(out.pictures), len(ours), count)
			}
			for range count {
				p := <-out.pictures
				f := ours[p.Timestamp]
				if f == nil || p.Format != "NV12" {
					t.Fatalf("at %d: ours %v, the platform's in %s", p.Timestamp, f != nil, p.Format)
				}
				differ := 0
				for y := range h {
					for x := range w {
						if p.Planes[0][y*p.Strides[0]+x] != f.Planes[0][y*f.Strides[0]+x] {
							differ++
						}
						// Cb and Cr take turns in a row of NV12.
						if y < h/2 && p.Planes[1][y*p.Strides[1]+x] != f.Planes[1+x%2][y*f.Strides[1+x%2]+x/2] {
							differ++
						}
					}
				}
				if differ > 0 {
					t.Errorf("at %d: %d samples differ", p.Timestamp, differ)
				}
			}
		})
	}
}
