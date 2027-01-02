package browser

import (
	"encoding/binary"
	"slices"
	"strings"
	"sync"

	"github.com/adrianliechti/scout/internal/codec"
	"github.com/adrianliechti/scout/internal/codec/h264"
)

// h264Host decodes H.264 for the pages whose own host doesn't: progressive
// video in 4:2:0, in software.
type h264Host struct{}

var h264Decoders sync.Map // id -> *h264Decoder

// h264Decoder is a decoder, and the goroutine that runs its calls in order
// while there are any.
type h264Decoder struct {
	out DecoderOutput

	mu      sync.Mutex
	calls   []func()
	running bool
	closed  bool

	// Of its goroutine:
	dec     h264.Decoder
	lengths int // the size of the lengths before NAL units
	failed  bool
}

// Decodes reports whether a track is of a profile that is decoded
// (Baseline, Main, High, High 10), and not interlaced as far as it says.
func (h264Host) Decodes(t MediaTrack) bool {
	if t.Format != "avc1" || len(t.Codec) < 7 || !slices.Contains([]string{"42", "4d", "64", "6e"}, strings.ToLower(t.Codec[5:7])) {
		return false
	}
	sps, _ := codec.AVCParameterSets(t.Config)
	return !slices.ContainsFunc(sps, func(n []byte) bool { return h264.Supported(n) != nil })
}

func (h h264Host) OpenDecoder(id int, t MediaTrack, out DecoderOutput) {
	h264Decoders.Store(id, &h264Decoder{out: out})
	h.ReformatDecoder(id, t)
}

func (h264Host) ReformatDecoder(id int, t MediaTrack) {
	h264Do(id, func(d *h264Decoder) {
		sps, pps := codec.AVCParameterSets(t.Config)
		d.lengths = 4
		if len(t.Config) > 4 {
			d.lengths = int(t.Config[4]&3) + 1
		}
		if err := d.dec.Decode(append(slices.Clone(sps), pps...), nil); err != nil {
			d.fail(err)
		}
	})
}

func (h264Host) Decode(id int, s MediaSample) {
	data := slices.Clone(s.Data)
	h264Do(id, func(d *h264Decoder) {
		// A chunk is a picture. Were there more, they'd have its timestamp:
		// only the last is shown.
		var f *h264.Frame
		if err := d.dec.Decode(codec.SplitLengths(data, d.lengths), func(next *h264.Frame) { f = next }); err != nil {
			d.fail(err)
			return
		}
		if f == nil {
			d.out.Skipped()
			return
		}
		d.out.Picture(h264Picture(f, s.PTS))
	})
}

func (h264Host) FlushDecoder(id int) {
	h264Do(id, func(d *h264Decoder) { d.out.Flushed() })
}

func (h264Host) CloseDecoder(id int) {
	v, ok := h264Decoders.LoadAndDelete(id)
	if !ok {
		return
	}
	d := v.(*h264Decoder)
	d.mu.Lock()
	d.closed, d.calls = true, nil
	d.mu.Unlock()
}

// h264Do runs fn on a decoder's goroutine, unless the decoder failed.
func h264Do(id int, fn func(d *h264Decoder)) {
	v, ok := h264Decoders.Load(id)
	if !ok {
		return
	}
	d := v.(*h264Decoder)
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return
	}
	d.calls = append(d.calls, func() {
		if !d.failed {
			fn(d)
		}
	})
	if !d.running {
		d.running = true
		go d.run()
	}
}

func (d *h264Decoder) run() {
	for {
		d.mu.Lock()
		if len(d.calls) == 0 {
			d.running = false
			d.mu.Unlock()
			return
		}
		call := d.calls[0]
		d.calls = d.calls[1:]
		d.mu.Unlock()
		call()
	}
}

func (d *h264Decoder) fail(err error) {
	d.failed = true
	d.out.Failed(err.Error())
}

// h264Picture is a decoded frame as WebCodecs has it: I420, or I420P10 with
// deeper samples in 10 bits.
func h264Picture(f *h264.Frame, timestamp int64) DecodedPicture {
	p := DecodedPicture{Timestamp: timestamp, Width: f.Width, Height: f.Height, Visible: f.Crop}
	if f.Depth == 8 {
		p.Format, p.Planes, p.Strides = "I420", f.Planes[:], f.Strides[:]
		return p
	}
	p.Format = "I420P10"
	for i, in := range f.Deep {
		out := make([]byte, 2*len(in))
		for j, v := range in {
			binary.LittleEndian.PutUint16(out[2*j:], v<<(10-f.Depth))
		}
		p.Planes, p.Strides = append(p.Planes, out), append(p.Strides, 2*f.Strides[i])
	}
	return p
}
