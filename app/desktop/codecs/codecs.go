// Package codecs decodes and encodes for the pages' WebCodecs with the
// operating system's codecs, through go-shell: VideoToolbox and
// AudioToolbox on macOS, Media Foundation on Windows. The pixels and the
// sound go back to the page, unlike those of media elements, whose players
// show and play them.
package codecs

import (
	"bytes"
	"encoding/binary"
	"errors"
	"runtime"
	"strings"
	"sync"

	"github.com/adrianliechti/go-shell"
	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/internal/codec"
)

// Host is a page's browser.CodecHost and browser.EncoderHost. Its zero
// value is ready to use. Each codec runs on a goroutine of its own.
type Host struct {
	mu       sync.Mutex
	decoders map[int]*decoder
	encoders map[int]*encoder
}

var (
	_ browser.CodecHost   = (*Host)(nil)
	_ browser.EncoderHost = (*Host)(nil)
)

// maxPixels is the limit on a VideoFrame in the browser.
const maxPixels = 1 << 25

// decodable reports whether a track is one the platform is asked about:
// what has a sane size, or takes it from its stream.
func decodable(t browser.MediaTrack) bool {
	switch t.Kind {
	case "audio":
		// The Mac's AVAudioFormat without a channel layout is mono or stereo.
		return t.Channels >= 1 && t.Channels <= 8 && (runtime.GOOS != "darwin" || t.Channels <= 2) &&
			t.SampleRate >= 8000 && t.SampleRate <= 192000
	case "video":
		w, h := t.CodedWidth, t.CodedHeight
		if w == 0 && h == 0 {
			return inBand(t.Codec)
		}
		return validSize(w, h) && !(runtime.GOOS == "darwin" && tooSmall(t))
	}
	return false
}

func validSize(w, h int) bool {
	return w > 0 && h > 0 && w <= 8192 && h <= 8192 && w*h <= maxPixels
}

// inBand reports whether the page reads a codec's size from its stream.
func inBand(codec string) bool {
	for _, p := range []string{"avc1.", "avc3.", "hvc1.", "hev1.", "av01.", "vp09."} {
		if strings.HasPrefix(codec, p) {
			return true
		}
	}
	return false
}

// Decodes reports whether the platform decodes a track.
func (h *Host) Decodes(t browser.MediaTrack) bool {
	return decodable(t) && shell.CanDecode(t.Codec)
}

// tooSmall reports whether a track is known to be smaller than what Apple's
// hardware decodes of VP9 and AV1, for which macOS has no other decoder.
func tooSmall(t browser.MediaTrack) bool {
	const side = 64
	w, h := t.CodedWidth, t.CodedHeight
	return (strings.HasPrefix(t.Codec, "vp09.") || strings.HasPrefix(t.Codec, "av01.")) &&
		(w > 0 && w < side || h > 0 && h < side)
}

// Encodes reports whether the platform encodes a configuration.
func (h *Host) Encodes(c browser.EncoderConfig) bool {
	return validSize(c.Width, c.Height) && c.Width%2 == 0 && c.Height%2 == 0 && shell.CanEncode(c.Codec)
}

func newDecoder(t browser.MediaTrack) (*shell.Decoder, error) {
	if !decodable(t) { // (as its stream says by now)
		return nil, errors.New("the stream's format is not supported")
	}
	return shell.NewDecoder(shell.MediaTrack{Video: t.Kind == "video", Codec: t.Codec, Config: t.Config, Timescale: t.Timescale,
		Width: t.CodedWidth, Height: t.CodedHeight, SampleRate: t.SampleRate, Channels: t.Channels},
		shell.DecoderOptions{LowLatency: t.LowLatency && !t.Reordered, FullRange: t.FullRange})
}

// picture is a decoded picture as WebCodecs has it.
func picture(f shell.MediaFrame, ordered bool) browser.DecodedPicture {
	p := browser.DecodedPicture{Timestamp: f.PTS, Ordered: ordered, Width: f.Width, Height: f.Height}
	y, uv := f.Pix[:f.Stride*f.Height], f.Pix[f.Stride*f.Height:]
	if f.Depth == 8 {
		p.Format, p.Planes, p.Strides = "NV12", [][]byte{y, uv}, []int{f.Stride, f.Stride}
		return p
	}
	// Split P010 and move the samples to the low bits. The native decoder
	// gives us its buffer, so compact Y and U in place, always writing
	// behind the read position. Only V needs a separate allocation.
	p.Format = "I420P10"
	cw, ch := (f.Width+1)/2, (f.Height+1)/2
	p.Strides = []int{f.Width * 2, cw * 2, cw * 2}
	ny, nc := f.Width*2*f.Height, cw*2*ch
	p.Planes = [][]byte{y[:ny:ny], uv[:nc:nc], make([]byte, nc)}
	for r := range f.Height {
		in, out := y[r*f.Stride:][:f.Width*2], p.Planes[0][r*f.Width*2:][:f.Width*2]
		for i := 0; i < len(in); i += 2 {
			binary.LittleEndian.PutUint16(out[i:], binary.LittleEndian.Uint16(in[i:])>>6)
		}
	}
	for r := range ch {
		in, u, v := uv[r*f.Stride:][:cw*4], p.Planes[1][r*cw*2:][:cw*2], p.Planes[2][r*cw*2:][:cw*2]
		for i := 0; i < len(u); i += 2 {
			binary.LittleEndian.PutUint16(u[i:], binary.LittleEndian.Uint16(in[2*i:])>>6)
			binary.LittleEndian.PutUint16(v[i:], binary.LittleEndian.Uint16(in[2*i+2:])>>6)
		}
	}
	return p
}

// decoder is a page's decoder. Its fields belong to its worker.
type decoder struct {
	queue  codec.Queue
	out    browser.DecoderOutput
	native *shell.Decoder
	failed bool
}

func (h *Host) decoder(id int) *decoder {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.decoders[id]
}

func (h *Host) OpenDecoder(id int, t browser.MediaTrack, out browser.DecoderOutput) {
	d := &decoder{out: out}
	h.mu.Lock()
	if h.decoders == nil {
		h.decoders = map[int]*decoder{}
	}
	h.decoders[id] = d
	h.mu.Unlock()
	d.reformat(t)
}

func (h *Host) ReformatDecoder(id int, t browser.MediaTrack) {
	if d := h.decoder(id); d != nil {
		d.reformat(t)
	}
}

func (d *decoder) reformat(t browser.MediaTrack) {
	t.Config = bytes.Clone(t.Config)
	d.queue.Do(func() {
		if d.failed {
			return
		}
		if d.native != nil { // the page has drained the previous format
			d.native.Close()
		}
		var err error
		if d.native, err = newDecoder(t); err != nil {
			d.native = nil
			d.fail(err)
		}
	})
}

func (h *Host) Decode(id int, s browser.MediaSample) {
	d := h.decoder(id)
	if d == nil {
		return
	}
	s.Data = bytes.Clone(s.Data)
	d.queue.Do(func() {
		if d.failed || d.native == nil {
			return
		}
		if len(s.Data) == 0 {
			d.out.Skipped()
			return
		}
		got, err := d.native.Decode(shell.MediaSample{Data: s.Data, DTS: s.DTS, PTS: s.PTS, Duration: s.Duration, Sync: s.Sync})
		if err == nil {
			// VideoToolbox and AudioToolbox finish the sample in this call.
			// Media Foundation can give us an earlier sample's output.
			if runtime.GOOS == "windows" {
				d.out.Held()
			} else if len(got) == 0 {
				d.out.Skipped()
			}
		}
		d.report(got, err)
	})
}

func (h *Host) FlushDecoder(id int) {
	d := h.decoder(id)
	if d == nil {
		return
	}
	d.queue.Do(func() {
		if d.native != nil && !d.failed {
			d.report(d.native.Flush())
		}
		if !d.failed {
			d.out.Flushed()
		}
	})
}

func (h *Host) CloseDecoder(id int) {
	h.mu.Lock()
	d := h.decoders[id]
	delete(h.decoders, id)
	h.mu.Unlock()
	if d != nil {
		d.close()
	}
}

func (d *decoder) close() {
	d.queue.Close(func() {
		if d.native != nil {
			d.native.Close()
		}
	})
}

func (d *decoder) report(got []shell.MediaFrame, err error) {
	for _, f := range got {
		if f.Channels > 0 {
			d.out.Audio(browser.DecodedAudio{Timestamp: f.PTS, SampleRate: f.SampleRate, Channels: f.Channels, Data: f.Samples})
		} else {
			d.out.Picture(picture(f, d.native.Ordered()))
		}
	}
	if err != nil {
		d.fail(err)
	}
}

func (d *decoder) fail(err error) {
	if !d.failed {
		d.failed = true
		d.out.Failed(err.Error())
	}
}

// encoder is a page's encoder. Its fields belong to its worker.
type encoder struct {
	queue  codec.Queue
	out    browser.EncoderOutput
	native *shell.Encoder
	opts   shell.EncoderOptions
	pix    []byte // NV12, reusable once native.Encode returns
	failed bool
}

func (h *Host) encoder(id int) *encoder {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.encoders[id]
}

func (h *Host) OpenEncoder(id int, c browser.EncoderConfig, out browser.EncoderOutput) {
	e := &encoder{out: out, opts: shell.EncoderOptions{Codec: c.Codec, Width: c.Width, Height: c.Height, Timescale: 1_000_000,
		Bitrate: c.Bitrate, Constant: c.Constant, Framerate: c.Framerate, LowLatency: c.Realtime}}
	h.mu.Lock()
	if h.encoders == nil {
		h.encoders = map[int]*encoder{}
	}
	h.encoders[id] = e
	h.mu.Unlock()
}

// The range is known with the first picture and fixed for the life of
// the native encoder. Drain the old stream before starting a new one.
func (e *encoder) prepare(full bool) bool {
	if e.native != nil && e.opts.FullRange != full {
		e.report(e.native.Flush())
		e.native.Close()
		e.native = nil
	}
	if e.native == nil && !e.failed {
		e.opts.FullRange = full
		var err error
		e.native, err = shell.NewEncoder(e.opts)
		if err != nil {
			e.report(nil, err)
		}
	}
	return !e.failed
}

func (h *Host) Encode(id int, p browser.DecodedPicture, key bool) {
	e := h.encoder(id)
	if e == nil {
		return
	}
	e.queue.Do(func() {
		if e.failed || !e.prepare(p.NV12FullRange()) {
			return
		}
		w, h := e.opts.Width, e.opts.Height
		e.pix = p.AppendNV12(e.pix[:0], w, h)
		got, err := e.native.Encode(shell.MediaFrame{PTS: p.Timestamp, Width: w, Height: h, Stride: w, Depth: 8, Pix: e.pix}, key)
		if err == nil {
			e.out.Taken()
		}
		e.report(got, err)
	})
}

func (h *Host) FlushEncoder(id int) {
	e := h.encoder(id)
	if e == nil {
		return
	}
	e.queue.Do(func() {
		e.pix = nil
		if e.native != nil && !e.failed {
			e.report(e.native.Flush())
		}
		if !e.failed {
			e.out.Flushed()
		}
	})
}

func (h *Host) CloseEncoder(id int) {
	h.mu.Lock()
	e := h.encoders[id]
	delete(h.encoders, id)
	h.mu.Unlock()
	if e != nil {
		e.close()
	}
}

func (e *encoder) close() {
	e.queue.Close(func() {
		if e.native != nil {
			e.native.Close()
		}
	})
}

func (e *encoder) report(got []shell.MediaSample, err error) {
	for _, s := range got {
		p := browser.EncodedPicture{Timestamp: s.PTS, Key: s.Sync, Data: s.Data}
		if s.Sync {
			p.Config = e.native.Config()
		}
		e.out.Chunk(p)
	}
	if err != nil && !e.failed {
		e.failed = true
		e.out.Failed(err.Error())
	}
}

// Close closes the codecs still open.
func (h *Host) Close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, d := range h.decoders {
		d.close()
	}
	for _, e := range h.encoders {
		e.close()
	}
	h.decoders, h.encoders = nil, nil
}
