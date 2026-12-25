package hls

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"

	"github.com/adrianliechti/scout/internal/codec"
	"github.com/adrianliechti/scout/internal/codec/mp4"
)

// Transport reads single-program MPEG-TS segments. Each AVC access unit
// has a PES timestamp. An audio PES may carry several ADTS frames. Return
// the same length-prefixed AVC and raw AAC samples as the MP4 reader.
type Transport struct {
	video, audio *mp4.Track
	asc          []byte
	last         int64 // unwrapped 90 kHz timestamp
	clock        bool
}

var errTransport = errors.New("hls: invalid or unsupported transport stream")

type elementary struct {
	pid  int
	data []byte
}

func (t *Transport) Segment(b []byte) (*mp4.Init, []mp4.Frame, error) {
	const packet = 188
	if len(b)%packet != 0 {
		return nil, nil, errTransport
	}
	oldVideo, oldAudio := t.video, t.audio
	var video, audio elementary
	var frames []mp4.Frame
	lastVideo := -1
	flush := func(es *elementary) error {
		if len(es.data) == 0 {
			return nil
		}
		payload, pts, dts, ok := t.pes(es.data)
		es.data = es.data[:0]
		if !ok {
			return errTransport
		}
		if es == &audio {
			var err error
			frames, err = t.adts(frames, payload, pts)
			return err
		}
		fr, err := t.avc(payload)
		if err != nil || fr.Track == nil {
			return err
		}
		fr.PTS, fr.DTS = pts, dts
		fr.Duration = 3000 // a single picture with no following timestamp
		if lastVideo >= 0 {
			prev := &frames[lastVideo]
			if d := dts - prev.DTS; d > 0 && d <= 90000 {
				prev.Duration, fr.Duration = uint32(d), uint32(d)
			}
		}
		lastVideo = len(frames)
		frames = append(frames, fr)
		return nil
	}
	for len(b) >= packet {
		p := b[:packet]
		b = b[packet:]
		if p[0] != 0x47 || p[1]&0x80 != 0 || p[3]&0xc0 != 0 {
			return nil, nil, errTransport
		}
		if p[3]&0x10 == 0 {
			continue // no payload
		}
		pid := int(binary.BigEndian.Uint16(p[1:]) & 0x1fff)
		if pid == 0 || pid == 0x1fff {
			continue
		}
		off := 4
		if p[3]&0x20 != 0 {
			off += 1 + int(p[4])
		}
		if off > packet {
			return nil, nil, errTransport
		}
		data := p[off:]
		start := p[1]&0x40 != 0
		// Take the first video and audio PIDs by their PES stream IDs.
		// Program tables, null packets and timed metadata are skipped.
		if start && len(data) >= 4 && data[0] == 0 && data[1] == 0 && data[2] == 1 {
			switch {
			case video.pid == 0 && data[3]&0xf0 == 0xe0:
				video.pid = pid
			case audio.pid == 0 && data[3]&0xe0 == 0xc0:
				audio.pid = pid
			}
		}
		var es *elementary
		switch pid {
		case video.pid:
			es = &video
		case audio.pid:
			es = &audio
		default:
			continue
		}
		if start {
			if err := flush(es); err != nil {
				return nil, nil, err
			}
		}
		es.data = append(es.data, data...)
	}
	if err := flush(&video); err != nil {
		return nil, nil, err
	}
	if err := flush(&audio); err != nil {
		return nil, nil, err
	}
	if len(frames) == 0 {
		return nil, nil, errTransport
	}
	var init *mp4.Init
	if oldVideo != t.video || oldAudio != t.audio {
		init = new(mp4.Init)
		for _, track := range []*mp4.Track{t.video, t.audio} {
			if track != nil {
				init.Tracks = append(init.Tracks, track)
			}
		}
	}
	return init, frames, nil
}

func (t *Transport) pes(p []byte) ([]byte, int64, int64, bool) {
	if len(p) < 14 || p[0] != 0 || p[1] != 0 || p[2] != 1 || p[7]&0x80 == 0 {
		return nil, 0, 0, false
	}
	end := len(p)
	if n := int(binary.BigEndian.Uint16(p[4:])); n != 0 {
		end = 6 + n
	}
	off := 9 + int(p[8])
	if end > len(p) || off < 14 || off >= end || p[7]&0x40 != 0 && off < 19 {
		return nil, 0, 0, false
	}
	stamp := func(b []byte) int64 {
		x := int64(b[0]&14)<<29 | int64(binary.BigEndian.Uint16(b[1:])>>1)<<15 | int64(binary.BigEndian.Uint16(b[3:])>>1)
		if t.clock {
			const wrap = 1 << 33
			x = t.last + ((x - t.last + wrap/2) & (wrap - 1)) - wrap/2
		}
		return x
	}
	pts := stamp(p[9:])
	t.last, t.clock = pts, true
	dts := pts
	if p[7]&0x40 != 0 {
		dts = stamp(p[14:])
	}
	return p[off:end], pts, dts, true
}

func (t *Transport) avc(b []byte) (mp4.Frame, error) {
	var sps, pps, data [][]byte
	var sync, picture bool
	for _, n := range codec.SplitAnnexB(b) {
		switch n[0] & 31 {
		case 7:
			sps = append(sps, n)
		case 8:
			pps = append(pps, n)
		case 9: // access unit delimiter
		default:
			picture = picture || n[0]&31 == 1 || n[0]&31 == 5
			sync = sync || n[0]&31 == 5
			data = append(data, n)
		}
	}
	if config := codec.AVCConfig(sps, pps); config != nil && (t.video == nil || !bytes.Equal(t.video.Config, config)) {
		w, h, _ := codec.AVCInfo(sps[0])
		if w <= 0 || h <= 0 || w > 16384 || h > 16384 {
			return mp4.Frame{}, errTransport
		}
		t.video = &mp4.Track{ID: 1, Kind: mp4.Video, Format: "avc1", Codec: fmt.Sprintf("avc1.%x", sps[0][1:4]),
			ConfigBox: "avcC", Config: config, Timescale: 90000, Width: w, Height: h, CodedWidth: w, CodedHeight: h}
	}
	if !picture {
		return mp4.Frame{}, nil
	}
	if t.video == nil {
		return mp4.Frame{}, errTransport
	}
	return mp4.Frame{Track: t.video, Sync: sync, Data: codec.LengthPrefixed(data)}, nil
}

func (t *Transport) adts(frames []mp4.Frame, b []byte, pts int64) ([]mp4.Frame, error) {
	rates := [...]uint32{96000, 88200, 64000, 48000, 44100, 32000, 24000, 22050, 16000, 12000, 11025, 8000, 7350}
	var at int64
	first := true
	for len(b) != 0 {
		asc, data, ok := codec.ADTS(b)
		if !ok || len(data) == 0 || b[6]&3 != 0 {
			return nil, errTransport
		}
		rate := rates[b[2]>>2&15]
		channels := int(asc[1]>>3) & 15
		if channels == 7 {
			channels = 8
		}
		if !bytes.Equal(asc, t.asc) {
			t.asc = asc
			t.audio = &mp4.Track{ID: 2, Kind: mp4.Audio, Format: "mp4a", Codec: fmt.Sprintf("mp4a.40.%d", asc[0]>>3),
				ConfigBox: "esds", Config: codec.ESDescriptor(asc), ObjectType: 0x40, Timescale: rate,
				SampleRate: float64(rate), Channels: channels}
		}
		if first {
			at, first = (pts*int64(rate)+45000)/90000, false
		}
		frames = append(frames, mp4.Frame{Track: t.audio, DTS: at, PTS: at, Duration: 1024, Sync: true,
			Data: bytes.Clone(data)})
		at += 1024
		size := int(b[3]&3)<<11 | int(b[4])<<3 | int(b[5])>>5
		b = b[size:]
	}
	return frames, nil
}
