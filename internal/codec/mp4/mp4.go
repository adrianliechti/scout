// Package mp4 reads progressive MP4 files (ISO BMFF: .mp4, .m4a, .m4v,
// .mov) for playback. Open reads the movie box and gives each track's
// codec, its decoder configuration and its sample table: where each sample
// is in the file, its decode and presentation times, and whether a decoder
// can start at it. The samples themselves stay in the file, for a player
// to read as it plays.
//
// Fragmented files (moof boxes, as Media Source Extensions append them)
// and encrypted tracks are not read.
package mp4

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

var (
	// ErrNotMP4 is returned for data that is not an ISO BMFF file.
	ErrNotMP4 = errors.New("mp4: not an MP4 file")
	// ErrFragmented is returned for a fragmented file, whose samples are
	// in movie fragments: Open returns its movie (the tracks, without
	// samples) with it, for a SegmentParser to read the file.
	ErrFragmented = errors.New("mp4: fragmented file")
	// ErrNoTracks is returned for a movie with no audio or video track a
	// player could decode.
	ErrNoTracks = errors.New("mp4: no audio or video track")
)

var errInvalid = errors.New("mp4: invalid file")

// Kind is what a track carries.
type Kind uint8

const (
	Other Kind = iota
	Video
	Audio
)

func (k Kind) String() string {
	switch k {
	case Video:
		return "video"
	case Audio:
		return "audio"
	}
	return "other"
}

// Movie is an MP4 file's movie.
type Movie struct {
	// Duration in seconds: the longest track's.
	Duration float64
	// Tracks are the audio and video tracks, in the file's order.
	Tracks []*Track
}

// Track is an audio or video track.
type Track struct {
	ID   uint32
	Kind Kind
	// Format is the sample entry's type: avc1, avc3, hvc1, hev1, av01,
	// mp4a, Opus, fLaC...
	Format string
	// Codec is the codecs parameter of RFC 6381 for it, as canPlayType
	// takes it: "avc1.4d400a", "hvc1.1.6.L30.90", "mp4a.40.2".
	Codec string
	// ConfigBox names the decoder configuration box (avcC, hvcC, av1C,
	// esds, dOps, dfLa) and Config is its payload: for esds, the
	// ES_Descriptor after the box's version and flags.
	ConfigBox string
	Config    []byte
	// ObjectType is an esds's objectTypeIndication (0x40 AAC, 0x6B MP3).
	ObjectType byte
	// Timescale is the number of time units in a second of the samples'
	// times.
	Timescale uint32
	// Width and Height are a video's display size (the track header's);
	// CodedWidth and CodedHeight the size of its pictures.
	Width, Height           int
	CodedWidth, CodedHeight int
	// SampleRate and Channels are an audio track's.
	SampleRate float64
	Channels   int
	// Duration in seconds.
	Duration float64
	// Samples in decode order. Their times are in Timescale units, the
	// edit list applied: the first sample presented is at 0, unless the
	// track starts later.
	Samples []Sample

	shift int64 // the edit list's: added to the times of the media
}

// Sample is a sample (an access unit: a coded picture, or audio frame) of
// a track.
type Sample struct {
	Offset   int64 // in the file
	Size     uint32
	DTS, PTS int64
	Duration uint32
	// Sync: a decoder can start at this sample (a key frame).
	Sync bool
}

// Seconds converts a time of the track's samples to seconds.
func (t *Track) Seconds(v int64) float64 { return float64(v) / float64(t.Timescale) }

// Time converts seconds to a time of the track's samples.
func (t *Track) Time(s float64) int64 { return int64(s * float64(t.Timescale)) }

// DecodeStart returns the index of the sample to start decoding at for the
// sample presented at time pts: the last sync sample presented at or
// before it (0 when there is none).
func (t *Track) DecodeStart(pts int64) int {
	best := 0
	for i, s := range t.Samples {
		if s.Sync && s.PTS <= pts {
			best = i
		}
	}
	return best
}

// Sniff reports whether data starts like an MP4 file: with a box an MP4
// file starts with.
func Sniff(head []byte) bool {
	if len(head) < 8 {
		return false
	}
	switch string(head[4:8]) {
	case "ftyp", "moov", "free", "skip", "wide", "mdat", "pnot", "styp":
		return true
	}
	return false
}

// maxMoov bounds the size of the movie box read into memory.
const maxMoov = 256 << 20

// Open reads the movie of an MP4 file of size bytes. It reads the
// top-level box headers up to the movie box, wherever that is, and the
// movie box.
func Open(r io.ReaderAt, size int64) (*Movie, error) {
	var hdr [16]byte
	off := int64(0)
	first := true
	for off+8 <= size {
		n, err := r.ReadAt(hdr[:], off)
		if n < 8 {
			if err == nil || err == io.EOF {
				err = errInvalid
			}
			return nil, err
		}
		bsize := int64(binary.BigEndian.Uint32(hdr[:4]))
		kind := string(hdr[4:8])
		head := int64(8)
		switch bsize {
		case 1:
			if n < 16 {
				return nil, errInvalid
			}
			bsize, head = int64(binary.BigEndian.Uint64(hdr[8:16])), 16
		case 0:
			bsize = size - off
		}
		if first {
			if !Sniff(hdr[:8]) {
				return nil, ErrNotMP4
			}
			first = false
		}
		if bsize < head || off+bsize > size && kind != "mdat" {
			return nil, errInvalid
		}
		switch kind {
		case "moov":
			if bsize-head > maxMoov {
				return nil, fmt.Errorf("mp4: movie box of %d bytes", bsize)
			}
			body := make([]byte, bsize-head)
			if _, err := r.ReadAt(body, off+head); err != nil && !(err == io.EOF && len(body) > 0) {
				return nil, err
			}
			return parseMovie(body, size)
		case "moof":
			return nil, ErrFragmented
		}
		off += bsize
	}
	if first {
		return nil, ErrNotMP4
	}
	return nil, errors.New("mp4: no movie box")
}

// parseMovie reads a movie box's body.
func parseMovie(body []byte, size int64) (m *Movie, err error) {
	defer func() {
		if r := recover(); r != nil {
			if e, ok := r.(error); ok && (e == errInvalid || errors.Is(e, ErrFragmented)) {
				m, err = nil, e
				return
			}
			panic(r)
		}
	}()
	c := cursor(body)
	var timescale uint32
	var traks []cursor
	fragmented := false
	for len(c) > 0 {
		b := c.box()
		switch b.kind {
		case "mvhd":
			v, _ := b.body.fullBox()
			if v == 1 {
				b.body.skip(16)
			} else {
				b.body.skip(8)
			}
			timescale = uint32(b.body.uint(4))
		case "trak":
			traks = append(traks, b.body)
		case "mvex":
			fragmented = true
		}
	}
	if timescale == 0 {
		timescale = 1000
	}
	m = &Movie{}
	for _, tc := range traks {
		t := parseTrack(tc, timescale, size, fragmented)
		if t == nil {
			continue
		}
		m.Tracks = append(m.Tracks, t)
		m.Duration = max(m.Duration, t.Duration)
	}
	if fragmented {
		// the samples are in movie fragments: the movie, its tracks
		// without samples, and ErrFragmented (see FragmentIndex)
		m.Duration = 0
		for _, t := range m.Tracks {
			t.Samples = nil
		}
		if len(m.Tracks) == 0 {
			return nil, ErrNoTracks
		}
		return m, ErrFragmented
	}
	if len(m.Tracks) == 0 {
		return nil, ErrNoTracks
	}
	return m, nil
}

// edit is a track's edit list, reduced to what players honor: an empty
// edit that delays the track, and where in the media it starts.
type edit struct {
	delay     uint64 // movie time units
	mediaTime int64  // track time units
	duration  uint64 // movie time units of the media edit (0: to the end)
	ok        bool
}

// parseTrack reads a track box. A fragmented file's track (frag) has its
// samples in movie fragments: its sample table may be missing.
func parseTrack(c cursor, movieScale uint32, size int64, frag bool) *Track {
	t := &Track{}
	var mdia cursor
	var ed edit
	var tkhdW, tkhdH int
	for len(c) > 0 {
		b := c.box()
		switch b.kind {
		case "tkhd":
			v, _ := b.body.fullBox()
			if v == 1 {
				b.body.skip(16)
				t.ID = uint32(b.body.uint(4))
				b.body.skip(4 + 8)
			} else {
				b.body.skip(8)
				t.ID = uint32(b.body.uint(4))
				b.body.skip(4 + 4)
			}
			b.body.skip(8 + 2 + 2 + 2 + 2 + 36)
			tkhdW, tkhdH = int(b.body.uint(4)>>16), int(b.body.uint(4)>>16)
		case "edts":
			for len(b.body) > 0 {
				e := b.body.box()
				if e.kind == "elst" {
					ed = parseEdits(e.body)
				}
			}
		case "mdia":
			mdia = b.body
		}
	}
	var stbl cursor
	var mediaDuration uint64
	for len(mdia) > 0 {
		b := mdia.box()
		switch b.kind {
		case "mdhd":
			v, _ := b.body.fullBox()
			if v == 1 {
				b.body.skip(16)
				t.Timescale = uint32(b.body.uint(4))
				mediaDuration = b.body.uint(8)
			} else {
				b.body.skip(8)
				t.Timescale = uint32(b.body.uint(4))
				mediaDuration = b.body.uint(4)
			}
		case "hdlr":
			b.body.fullBox()
			b.body.skip(4)
			switch string(b.body.take(4)) {
			case "vide":
				t.Kind = Video
			case "soun":
				t.Kind = Audio
			}
		case "minf":
			for len(b.body) > 0 {
				m := b.body.box()
				if m.kind == "stbl" {
					stbl = m.body
				}
			}
		}
	}
	if t.Kind == Other || t.Timescale == 0 || stbl == nil {
		return nil
	}
	tables := parseTables(stbl, t)
	if t.Format == "" || t.Codec == "" {
		return nil // encrypted, or a format with no configuration we know
	}
	if t.Kind == Video {
		t.Width, t.Height = tkhdW, tkhdH
		if t.Width <= 0 || t.Height <= 0 {
			t.Width, t.Height = t.CodedWidth, t.CodedHeight
		}
	}
	if err := tables.samples(t, size); err != nil && !frag {
		return nil
	}

	// the edit list: shift the times so that the media time it starts at
	// is presented at its delay
	shift := -ed.mediaTime
	if ed.ok {
		shift += int64(ed.delay * uint64(t.Timescale) / uint64(movieScale))
	}
	t.shift = shift
	var end int64
	for i := range t.Samples {
		s := &t.Samples[i]
		s.DTS += shift
		s.PTS += shift
		end = max(end, s.PTS+int64(s.Duration))
	}
	switch {
	case ed.ok && ed.duration > 0:
		t.Duration = float64(ed.delay+ed.duration) / float64(movieScale)
	case len(t.Samples) > 0:
		t.Duration = t.Seconds(end)
	default:
		t.Duration = float64(mediaDuration) / float64(t.Timescale)
	}
	return t
}

func parseEdits(c cursor) edit {
	v, _ := c.fullBox()
	n := int(c.uint(4))
	var e edit
	for i := 0; i < n && len(c) > 0; i++ {
		var dur uint64
		var mt int64
		if v == 1 {
			dur, mt = c.uint(8), int64(c.uint(8))
		} else {
			dur, mt = c.uint(4), int64(int32(c.uint(4)))
		}
		c.skip(4) // rate
		if mt == -1 {
			if !e.ok {
				e.delay += dur
			}
			continue
		}
		if !e.ok {
			e.mediaTime, e.duration, e.ok = mt, dur, true
		} else {
			e.duration += dur // (later edits: as if they continued it)
		}
	}
	if !e.ok && e.delay > 0 {
		e.ok = true
	}
	return e
}

// tables are a track's sample tables.
type tables struct {
	stts, ctts, stsc, stsz, stco, stss cursor
	stszKind                           int
	co64                               bool
}

func parseTables(c cursor, t *Track) *tables {
	tb := &tables{}
	for len(c) > 0 {
		b := c.box()
		switch b.kind {
		case "stsd":
			parseSampleEntry(b.body, t)
		case "stts":
			tb.stts = b.body
		case "ctts":
			tb.ctts = b.body
		case "stsc":
			tb.stsc = b.body
		case "stsz":
			tb.stsz, tb.stszKind = b.body, 0
		case "stz2":
			tb.stsz, tb.stszKind = b.body, 2
		case "stco":
			tb.stco = b.body
		case "co64":
			tb.stco, tb.co64 = b.body, true
		case "stss":
			tb.stss = b.body
		}
	}
	return tb
}

// maxSamples bounds a track's samples (a day of 48 kHz AAC, 19 hours
// of 60 fps video).
const maxSamples = 1 << 22

// samples builds the track's sample table; the file has size bytes.
func (tb *tables) samples(t *Track, size int64) error {
	if tb.stsz == nil || tb.stco == nil || tb.stsc == nil || tb.stts == nil {
		return errInvalid
	}
	// sizes
	c := tb.stsz
	c.fullBox()
	var fixed uint32
	field := 32
	if tb.stszKind == 2 {
		c.skip(3)
		field = int(c.uint(1))
		if field != 4 && field != 8 && field != 16 {
			return errInvalid
		}
	} else {
		fixed = uint32(c.uint(4))
	}
	n := int(c.uint(4))
	if n > maxSamples || fixed == 0 && n*field/8 > len(c) || int64(n)*int64(fixed) > size {
		return errInvalid
	}
	samples := make([]Sample, n)
	for i := range samples {
		switch {
		case fixed != 0:
			samples[i].Size = fixed
		case field == 32:
			samples[i].Size = uint32(c.uint(4))
		case field == 16:
			samples[i].Size = uint32(c.uint(2))
		case field == 8:
			samples[i].Size = uint32(c.uint(1))
		default: // 4
			b := c[i/2]
			if i%2 == 0 {
				b >>= 4
			}
			samples[i].Size = uint32(b & 15)
		}
	}

	// times
	c = tb.stts
	c.fullBox()
	var dts int64
	i := 0
	for e, ne := 0, int(c.uint(4)); e < ne && i < n; e++ {
		count, delta := int(c.uint(4)), uint32(c.uint(4))
		for k := 0; k < count && i < n; k++ {
			samples[i].DTS, samples[i].PTS, samples[i].Duration = dts, dts, delta
			dts += int64(delta)
			i++
		}
	}
	for ; i < n; i++ { // a short table: the last delta for the rest
		d := uint32(0)
		if i > 0 {
			d = samples[i-1].Duration
		}
		samples[i].DTS, samples[i].PTS, samples[i].Duration = dts, dts, d
		dts += int64(d)
	}
	if c := tb.ctts; c != nil {
		c.fullBox()
		i := 0
		for e, ne := 0, int(c.uint(4)); e < ne && i < n; e++ {
			count, off := int(c.uint(4)), int64(int32(c.uint(4))) // (version 0's are signed in practice)
			for k := 0; k < count && i < n; k++ {
				samples[i].PTS += off
				i++
			}
		}
	}

	// sync samples
	if c := tb.stss; c != nil {
		c.fullBox()
		for e, ne := 0, int(c.uint(4)); e < ne; e++ {
			if k := int(c.uint(4)) - 1; k >= 0 && k < n {
				samples[k].Sync = true
			}
		}
	} else {
		for i := range samples {
			samples[i].Sync = true
		}
	}

	// offsets: the chunks, and the samples in each
	c = tb.stco
	c.fullBox()
	nc := int(c.uint(4))
	w := 4
	if tb.co64 {
		w = 8
	}
	if nc > maxSamples || nc*w > len(c) {
		return errInvalid
	}
	chunks := make([]int64, nc)
	for k := range chunks {
		chunks[k] = int64(c.uint(w))
	}
	c = tb.stsc
	c.fullBox()
	type run struct{ first, per int }
	var runs []run
	for e, ne := 0, int(c.uint(4)); e < ne; e++ {
		first, per := int(c.uint(4)), int(c.uint(4))
		c.skip(4)
		if first < 1 || len(runs) > 0 && first <= runs[len(runs)-1].first {
			return errInvalid
		}
		runs = append(runs, run{first, per})
	}
	i = 0
	for r, ru := range runs {
		last := nc
		if r+1 < len(runs) {
			last = min(nc, runs[r+1].first-1)
		}
		for ch := ru.first; ch <= last && i < n; ch++ {
			off := chunks[ch-1]
			for k := 0; k < ru.per && i < n; k++ {
				samples[i].Offset = off
				off += int64(samples[i].Size)
				i++
			}
		}
	}
	if i < n {
		samples = samples[:i]
	}
	t.Samples = samples
	return nil
}

// parseSampleEntry reads the first sample entry of a sample description
// box: the track's format and decoder configuration.
func parseSampleEntry(c cursor, t *Track) {
	c.fullBox()
	if c.uint(4) == 0 {
		return
	}
	e := c.box()
	b := e.body
	b.skip(6 + 2) // reserved, data reference index
	switch t.Kind {
	case Video:
		b.skip(16)
		t.CodedWidth, t.CodedHeight = int(b.uint(2)), int(b.uint(2))
		b.skip(4 + 4 + 4 + 2 + 32 + 2 + 2)
	case Audio:
		version := b.uint(2) // QuickTime's sound description version
		b.skip(6)
		t.Channels = int(b.uint(2))
		b.skip(2 + 2 + 2)
		t.SampleRate = float64(b.uint(4) >> 16)
		switch version {
		case 1:
			b.skip(16)
		case 2:
			b.skip(36)
		}
	}
	children := map[string]cursor{}
	for len(b) >= 8 {
		ch := b.box()
		if ch.kind == "wave" { // QuickTime: the esds in a wave box
			for len(ch.body) >= 8 {
				w := ch.body.box()
				if _, ok := children[w.kind]; !ok {
					children[w.kind] = w.body
				}
			}
			continue
		}
		if _, ok := children[ch.kind]; !ok {
			children[ch.kind] = ch.body
		}
	}
	format := e.kind
	config := func(kind string) bool {
		cfg, ok := children[kind]
		if ok {
			t.ConfigBox, t.Config = kind, bytes.Clone(cfg)
		}
		return ok
	}
	switch format {
	case "avc1", "avc3":
		if config("avcC") && len(t.Config) >= 4 {
			t.Codec = fmt.Sprintf("%s.%02x%02x%02x", format, t.Config[1], t.Config[2], t.Config[3])
		}
	case "hvc1", "hev1":
		if config("hvcC") && len(t.Config) >= 13 {
			t.Codec = hevcCodec(format, t.Config)
		}
	case "av01":
		if config("av1C") && len(t.Config) >= 4 {
			t.Codec = av1Codec(t.Config)
		}
	case "vp09":
		if cfg, ok := children["vpcC"]; ok && len(cfg) >= 8 {
			t.ConfigBox, t.Config = "vpcC", bytes.Clone(cfg)
			t.Codec = fmt.Sprintf("vp09.%02d.%02d.%02d", cfg[4], cfg[5], cfg[6]>>4)
		}
	case "mp4a", ".mp3":
		if format == ".mp3" {
			t.Codec, t.ObjectType = "mp3", 0x6B
		} else if config("esds") {
			parseESDS(t)
		}
	case "Opus":
		if config("dOps") && len(t.Config) >= 11 {
			t.Codec = "opus"
			t.ConfigBox, t.Config = "OpusHead", OpusHead(t.Config)
			t.SampleRate = 48000 // (Opus decodes at 48 kHz)
		}
	case "fLaC":
		if config("dfLa") {
			t.Codec = "flac"
		}
	}
	if t.Codec != "" {
		t.Format = format
	}
}

// parseESDS reads an esds's ES_Descriptor: the object type and, for AAC,
// the AudioSpecificConfig's audio object type, sampling rate and channels.
// t.Config becomes the ES_Descriptor (after the box's version and flags).
func parseESDS(t *Track) {
	c := cursor(t.Config)
	c.fullBox()
	t.Config = bytes.Clone(c)
	tag, d := c.descriptor()
	if tag != 3 {
		return
	}
	d.skip(2)
	flags := d.uint(1)
	if flags&0x80 != 0 {
		d.skip(2)
	}
	if flags&0x40 != 0 {
		d.skip(int(d.uint(1)))
	}
	if flags&0x20 != 0 {
		d.skip(2)
	}
	tag, dc := d.descriptor()
	if tag != 4 {
		return
	}
	t.ObjectType = byte(dc.uint(1))
	dc.skip(1 + 3 + 4 + 4)
	switch t.ObjectType {
	case 0x40, 0x66, 0x67, 0x68: // MPEG-4 and MPEG-2 AAC
		aot := 2
		if t.ObjectType == 0x40 && len(dc) > 0 {
			if tag, asc := dc.descriptor(); tag == 5 && len(asc) >= 2 {
				aot = audioSpecificConfig(asc, t)
			}
		}
		if t.ObjectType == 0x40 {
			t.Codec = fmt.Sprintf("mp4a.40.%d", aot)
		} else {
			t.Codec = fmt.Sprintf("mp4a.%02x", t.ObjectType)
		}
	case 0x69, 0x6B: // MPEG audio (MP3)
		t.Codec = "mp3"
	case 0xA5:
		t.Codec = "ac-3"
	case 0xA6:
		t.Codec = "ec-3"
	}
}

var aacRates = [...]float64{96000, 88200, 64000, 48000, 44100, 32000, 24000, 22050, 16000, 12000, 11025, 8000, 7350}

// audioSpecificConfig reads an AAC AudioSpecificConfig: its audio object
// type, and the sampling rate and channels (when the sample entry's are
// missing).
func audioSpecificConfig(asc cursor, t *Track) int {
	br := bitReader{b: asc}
	aot := int(br.bits(5))
	if aot == 31 {
		aot = 32 + int(br.bits(6))
	}
	idx := br.bits(4)
	rate := 0.0
	if idx == 15 {
		rate = float64(br.bits(24))
	} else if int(idx) < len(aacRates) {
		rate = aacRates[idx]
	}
	ch := int(br.bits(4))
	if rate > 0 && t.SampleRate == 0 {
		t.SampleRate = rate
	}
	if ch > 0 && t.Channels == 0 {
		t.Channels = ch
	}
	return aot
}

// hevcCodec returns the codecs parameter of an HEVC track (ISO/IEC
// 14496-15 Annex E).
func hevcCodec(format string, cfg []byte) string {
	space := cfg[1] >> 6
	tier := cfg[1] >> 5 & 1
	profile := cfg[1] & 31
	compat := binary.BigEndian.Uint32(cfg[2:6])
	var rev uint32
	for i := range 32 {
		if compat&(1<<i) != 0 {
			rev |= 1 << (31 - i)
		}
	}
	s := format + "."
	if space > 0 {
		s += string(rune('A' + space - 1))
	}
	s += fmt.Sprintf("%d.%X.", profile, rev)
	if tier == 1 {
		s += "H"
	} else {
		s += "L"
	}
	s += fmt.Sprintf("%d", cfg[12])
	cons := cfg[6:12]
	last := len(cons)
	for last > 0 && cons[last-1] == 0 {
		last--
	}
	for _, b := range cons[:last] {
		s += fmt.Sprintf(".%X", b)
	}
	return s
}

// AV1Codec returns the codecs parameter of an AV1 track from its
// AV1CodecConfigurationRecord (av1C).
func AV1Codec(cfg []byte) string {
	if len(cfg) < 4 {
		return "av01"
	}
	return av1Codec(cfg)
}

// av1Codec returns the codecs parameter of an AV1 track (the AV1 codec
// ISO media file format binding, 5).
func av1Codec(cfg []byte) string {
	profile := cfg[1] >> 5
	level := cfg[1] & 31
	tier := "M"
	if cfg[2]&0x80 != 0 {
		tier = "H"
	}
	depth := 8
	if cfg[2]&0x40 != 0 {
		depth = 10
		if profile == 2 && cfg[2]&0x20 != 0 {
			depth = 12
		}
	}
	return fmt.Sprintf("av01.%d.%02d%s.%02d", profile, level, tier, depth)
}

// OpusHead converts an Opus Specific Box (dOps, big-endian) to the Opus
// identification header (OpusHead, little-endian), as WebM and Ogg have
// it.
func OpusHead(dops []byte) []byte {
	h := []byte("OpusHead")
	h = append(h, 1, dops[1])                         // version, channels
	h = append(h, dops[3], dops[2])                   // pre-skip
	h = append(h, dops[7], dops[6], dops[5], dops[4]) // input sample rate
	h = append(h, dops[9], dops[8])                   // output gain
	h = append(h, dops[10:]...)                       // channel mapping family, table
	return h
}
