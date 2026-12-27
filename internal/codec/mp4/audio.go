package mp4

import "encoding/binary"

// AudioWriter packs 48 kHz AAC-LC or Opus samples in fragmented MP4. Each
// chunk contains one movie fragment and its media data. The first includes
// the initialization segment so concatenated chunks form one recording.
type AudioWriter struct {
	Channels int
	// ESDescriptor is the AAC decoder configuration, nil for Opus.
	ESDescriptor  []byte
	sequence      uint32
	start, ticks  uint64
	entries, data []byte
}

func (w *AudioWriter) Len() int { return len(w.entries) + len(w.data) }

func (w *AudioWriter) Write(packet []byte, duration uint32) {
	w.data = append(w.data, packet...)
	w.entries = binary.BigEndian.AppendUint32(w.entries, duration)
	w.entries = binary.BigEndian.AppendUint32(w.entries, uint32(len(packet)))
	w.ticks += uint64(duration)
}

func (w *AudioWriter) Flush(final bool) []byte {
	if len(w.entries) == 0 {
		return nil
	}
	out := make([]byte, 0, 800+w.Len())
	if w.sequence == 0 {
		var duration uint64
		if final {
			duration = w.ticks
		}
		out = w.header(out, duration)
	}
	w.sequence++
	mfhd := makeBox("mfhd", words(0, w.sequence))
	tfhd := makeBox("tfhd", words(0x020000, 1)) // offsets relative to moof
	tfdt := makeBox("tfdt", words(1<<24), binary.BigEndian.AppendUint64(nil, w.start))
	// trun gives the data offset and each packet's duration and size.
	trun := makeBox("trun", words(0x0301, uint32(len(w.entries)/8), 0), w.entries)
	offset := 8 + len(mfhd) + 8 + len(tfhd) + len(tfdt) + len(trun) + 8
	binary.BigEndian.PutUint32(trun[16:], uint32(offset))
	out = append(out, makeBox("moof", mfhd, makeBox("traf", tfhd, tfdt, trun))...)
	out = binary.BigEndian.AppendUint32(out, uint32(len(w.data)+8))
	out = append(out, "mdat"...)
	out = append(out, w.data...)
	w.start = w.ticks
	w.entries, w.data = nil, nil
	return out
}

func (w *AudioWriter) header(out []byte, duration uint64) []byte {
	out = append(out, makeBox("ftyp", []byte("iso6"), words(1), []byte("iso6mp41"))...)
	// One enabled sound track, at normal rate and volume.
	matrix := words(1<<16, 0, 0, 0, 1<<16, 0, 0, 0, 1<<30)
	mvhd := makeBox("mvhd", words(0, 0, 0, 48000, 0, 1<<16, 1<<24, 0, 0), matrix, make([]byte, 24), words(2))
	tkhd := makeBox("tkhd", words(3, 0, 0, 1, 0, 0, 0, 0, 0, 1<<24), matrix, words(0, 0))
	mdhd := makeBox("mdhd", words(0, 0, 0, 48000, 0, 0x55c40000)) // language und
	hdlr := makeBox("hdlr", words(0, 0), []byte("soun"), words(0, 0, 0), []byte("Sound\x00"))
	dref := makeBox("dref", words(0, 1), makeBox("url ", words(1)))

	sound := words(0, 1, 0, 0, uint32(w.Channels)<<16|16, 0, 48000<<16)
	var entry []byte
	if w.ESDescriptor != nil {
		entry = makeBox("mp4a", sound, makeBox("esds", words(0), w.ESDescriptor))
	} else {
		dops := makeBox("dOps", []byte{0, byte(w.Channels), 0, 0}, words(48000), []byte{0, 0, 0})
		entry = makeBox("Opus", sound, dops)
	}
	stsd := makeBox("stsd", words(0, 1), entry)
	stbl := makeBox("stbl", stsd, makeBox("stts", words(0, 0)), makeBox("stsc", words(0, 0)),
		makeBox("stsz", words(0, 0, 0)), makeBox("stco", words(0, 0)))
	minf := makeBox("minf", makeBox("smhd", words(0, 0)), makeBox("dinf", dref), stbl)
	trak := makeBox("trak", tkhd, makeBox("mdia", mdhd, hdlr, minf))
	trex := makeBox("trex", words(0, 1, 1, 0, 0, 0))
	var mehd []byte
	if duration > 0 {
		mehd = makeBox("mehd", words(1<<24), binary.BigEndian.AppendUint64(nil, duration))
	}
	return append(out, makeBox("moov", mvhd, trak, makeBox("mvex", mehd, trex))...)
}

func words(values ...uint32) []byte {
	out := make([]byte, 0, len(values)*4)
	for _, v := range values {
		out = binary.BigEndian.AppendUint32(out, v)
	}
	return out
}

func makeBox(kind string, parts ...[]byte) []byte {
	size := 8
	for _, p := range parts {
		size += len(p)
	}
	b := make([]byte, 8, size)
	binary.BigEndian.PutUint32(b, uint32(size))
	copy(b[4:], kind)
	for _, p := range parts {
		b = append(b, p...)
	}
	return b
}
