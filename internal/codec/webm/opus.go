package webm

import (
	"encoding/binary"
	"math"
	mbits "math/bits"

	"github.com/adrianliechti/scout/internal/codec"
)

// OpusWriter wraps encoded 48 kHz Opus packets in a single WebM segment.
// Each flush ends a cluster, so successive blobs can be concatenated.
type OpusWriter struct {
	Channels       int
	packetDuration uint32
	ticks          uint64 // samples written, excluding pauses
	header         bool   // already emitted
	cluster        int    // reserved size field in buf
	start          uint64 // cluster timestamp in milliseconds
	buf            []byte
}

func (w *OpusWriter) Len() int { return len(w.buf) }

func (w *OpusWriter) Write(packet []byte, duration uint32) {
	if w.ticks == 0 {
		w.packetDuration = duration
	}
	ms := w.ticks / 48
	// A block timestamp is a signed 16-bit offset from its cluster.
	if len(w.buf) == 0 || ms-w.start > math.MaxInt16 {
		w.finishCluster()
		w.start = ms
		w.buf = binary.BigEndian.AppendUint32(w.buf, idCluster)
		w.cluster = len(w.buf)
		w.buf = binary.BigEndian.AppendUint32(w.buf, 0)
		w.buf = element(w.buf, idTimecode, uintBytes(ms))
	}
	w.buf = append(w.buf, idSimpleBlock)
	w.buf = appendSize(w.buf, len(packet)+4)
	w.buf = append(w.buf, 0x81) // track 1
	w.buf = binary.BigEndian.AppendUint16(w.buf, uint16(ms-w.start))
	w.buf = append(w.buf, 0x80) // key frame
	w.buf = append(w.buf, packet...)
	w.ticks += uint64(duration)
}

func (w *OpusWriter) finishCluster() {
	if len(w.buf) != 0 {
		size := len(w.buf) - w.cluster - 4
		binary.BigEndian.PutUint32(w.buf[w.cluster:], 0x10000000|uint32(size))
	}
}

// Flush returns the pending bytes. The first chunk includes the header,
// with the duration if the recording is complete.
func (w *OpusWriter) Flush(final bool) []byte {
	w.finishCluster()
	data := w.buf
	w.buf = nil
	if len(data) == 0 || w.header {
		return data
	}
	w.header = true
	var duration float64
	if final {
		duration = float64(w.ticks) / 48
	}
	return append(w.headerBytes(duration, len(data)), data...)
}

func (w *OpusWriter) headerBytes(duration float64, size int) []byte {
	header := element(nil, idDocType, []byte("webm"))
	header = element(header, 0x4287, []byte{4}) // DocTypeVersion
	header = element(header, 0x4285, []byte{2}) // DocTypeReadVersion
	out := element(make([]byte, 0, 192+size), idEBML, header)
	out = binary.BigEndian.AppendUint32(out, idSegment)
	out = binary.BigEndian.AppendUint64(out, 0x01ffffffffffffff) // unknown size
	info := element(nil, idTimecodeSc, uintBytes(1000000))
	info = element(info, 0x4d80, []byte("Scout")) // MuxingApp
	info = element(info, 0x5741, []byte("Scout")) // WritingApp
	if duration > 0 {
		info = element(info, idDuration, binary.BigEndian.AppendUint64(nil, math.Float64bits(duration)))
	}
	out = element(out, idInfo, info)

	entry := element(nil, idTrackNumber, []byte{1})
	entry = element(entry, 0x73c5, []byte{1}) // TrackUID
	entry = element(entry, idTrackType, []byte{2})
	entry = element(entry, idDefaultDur, uintBytes(uint64(w.packetDuration)*1000000000/48000))
	entry = element(entry, idCodecID, []byte("A_OPUS"))
	entry = element(entry, idCodecPriv, codec.OpusHead(w.Channels, 48000))
	entry = element(entry, 0x56aa, []byte{0})           // CodecDelay
	entry = element(entry, 0x56bb, uintBytes(80000000)) // SeekPreRoll, 80 ms
	audio := element(nil, idSampleFreq, binary.BigEndian.AppendUint32(nil, math.Float32bits(48000)))
	audio = element(audio, idChannels, []byte{byte(w.Channels)})
	entry = element(entry, idAudio, audio)
	return element(out, idTracks, element(nil, idTrackEntry, entry))
}

func uintBytes(v uint64) []byte {
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], v)
	return buf[min(7, mbits.LeadingZeros64(v)/8):]
}

func appendSize(dst []byte, size int) []byte {
	// All value bits set is reserved for an unknown size.
	n := (mbits.Len64(uint64(size)+1) + 6) / 7
	return append(dst, uintBytes(uint64(size)|1<<(7*n))...)
}

func element(dst []byte, id uint64, body []byte) []byte {
	dst = append(dst, uintBytes(id)...)
	return append(appendSize(dst, len(body)), body...)
}
