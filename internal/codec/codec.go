// Package codec converts what WebCodecs pages give decoders to what
// MP4-style decoders take: H.264 Annex B streams to length-prefixed
// samples with an avcC, ADTS AAC frames to raw ones with an
// ES_Descriptor, codec strings to VP9 and AV1 configuration records. It
// also reads how many pictures an H.264 or HEVC stream holds back for
// display order.
package codec

import (
	"bytes"
	"encoding/binary"
	"strconv"
	"strings"
)

// IsAnnexB reports whether data starts with a start code (00 00 01),
// possibly after leading zeros.
func IsAnnexB(b []byte) bool {
	i := 0
	for i < len(b) && b[i] == 0 {
		i++
	}
	return i >= 2 && i < len(b) && b[i] == 1
}

// SplitAnnexB returns the NAL units of an Annex B byte stream.
func SplitAnnexB(b []byte) [][]byte {
	var out [][]byte
	start := []byte{0, 0, 1}
	_, b, ok := bytes.Cut(b, start)
	for ok {
		var u []byte
		u, b, ok = bytes.Cut(b, start)
		if ok { // zeros before the next start code
			u = bytes.TrimRight(u, "\x00")
		}
		if len(u) > 0 {
			out = append(out, u)
		}
	}
	return out
}

// LengthPrefixed returns NAL units with 4-byte big-endian lengths.
func LengthPrefixed(nalus [][]byte) []byte {
	n := 0
	for _, u := range nalus {
		n += 4 + len(u)
	}
	out := make([]byte, 0, n)
	for _, u := range nalus {
		out = binary.BigEndian.AppendUint32(out, uint32(len(u)))
		out = append(out, u...)
	}
	return out
}

// SplitLengths returns the NAL units of a sample that gives each its
// length, in size bytes, before it; a unit cut short ends it.
func SplitLengths(b []byte, size int) [][]byte {
	if size < 1 || size > 4 {
		return nil
	}
	var out [][]byte
	for len(b) >= size {
		n := 0
		for _, c := range b[:size] {
			n = n<<8 | int(c)
		}
		b = b[size:]
		if n < 0 || n > len(b) {
			return out
		}
		if n > 0 {
			out = append(out, b[:n])
		}
		b = b[n:]
	}
	return out
}

// AnnexB returns NAL units as a byte stream, with 4-byte start codes.
func AnnexB(nalus [][]byte) []byte {
	n := 0
	for _, u := range nalus {
		n += 4 + len(u)
	}
	out := make([]byte, 0, n)
	for _, u := range nalus {
		out = append(append(out, 0, 0, 0, 1), u...)
	}
	return out
}

// AVCConfig builds an AVCDecoderConfigurationRecord (avcC) from SPS and
// PPS NAL units; nil without either.
func AVCConfig(sps, pps [][]byte) []byte {
	if len(sps) == 0 || len(pps) == 0 || len(sps[0]) < 4 || len(sps) > 31 || len(pps) > 255 {
		return nil
	}
	out := []byte{1, sps[0][1], sps[0][2], sps[0][3], 0xFF, 0xE0 | byte(len(sps))}
	if out = appendParameterSets(out, sps); out == nil {
		return nil
	}
	return appendParameterSets(append(out, byte(len(pps))), pps)
}

// AVC and HEVC configuration records use 16-bit parameter set lengths.
func appendParameterSets(out []byte, units [][]byte) []byte {
	for _, u := range units {
		if len(u) == 0 || len(u) > 0xFFFF {
			return nil
		}
		out = binary.BigEndian.AppendUint16(out, uint16(len(u)))
		out = append(out, u...)
	}
	return out
}

// AVCParameterSets returns the SPS and PPS NAL units of an avcC.
func AVCParameterSets(avcC []byte) (sps, pps [][]byte) {
	if len(avcC) < 6 {
		return nil, nil
	}
	b := avcC[6:]
	list := func(n int) [][]byte {
		var out [][]byte
		for i := 0; i < n && len(b) >= 2; i++ {
			l := int(binary.BigEndian.Uint16(b))
			if len(b) < 2+l {
				b = nil
				return out
			}
			out = append(out, b[2:2+l])
			b = b[2+l:]
		}
		return out
	}
	sps = list(int(avcC[5] & 0x1F))
	if len(b) > 0 {
		n := int(b[0])
		b = b[1:]
		pps = list(n)
	}
	return sps, pps
}

// ESDescriptor wraps an AAC AudioSpecificConfig in an ES_Descriptor, an
// esds box's payload after its version and flags (the magic cookie of
// AAC decoders).
func ESDescriptor(asc []byte) []byte {
	// Each descriptor has a tag and four seven-bit length groups.
	const header = 5
	const decoder = 13 + header                  // DecoderConfig fields, then the ASC header
	const es = 3 + header + decoder + header + 1 // ES fields, decoder and SL
	if len(asc) > 0x0FFFFFFF-es {
		return nil
	}
	out := make([]byte, 0, header+es+len(asc))
	desc := func(tag byte, n int) {
		out = append(out, tag, byte(n>>21)|0x80, byte(n>>14)|0x80, byte(n>>7)|0x80, byte(n)&0x7F)
	}
	desc(3, es+len(asc))
	out = append(out, 0, 0, 0)
	desc(4, decoder+len(asc))
	out = append(out, 0x40, 0x15, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0)
	desc(5, len(asc))
	out = append(out, asc...)
	desc(6, 1)
	return append(out, 2)
}

// ADTS reads an ADTS frame: its AudioSpecificConfig and raw payload.
func ADTS(b []byte) (asc, payload []byte, ok bool) {
	if len(b) < 7 || b[0] != 0xFF || b[1]&0xF6 != 0xF0 {
		return nil, nil, false
	}
	head := 7
	if b[1]&1 == 0 { // a CRC follows
		head = 9
	}
	profile := b[2] >> 6
	rate := (b[2] >> 2) & 0xF
	ch := (b[2]&1)<<2 | b[3]>>6
	size := int(b[3]&3)<<11 | int(b[4])<<3 | int(b[5])>>5
	if size < head || size > len(b) || rate > 12 {
		return nil, nil, false
	}
	aot := profile + 1
	asc = []byte{aot<<3 | rate>>1, rate<<7 | ch<<3}
	return asc, b[head:size], true
}

// OpusHead returns the identification header of an Opus stream without
// one (mapping family 0: mono or stereo).
func OpusHead(channels, rate int) []byte {
	h := []byte("OpusHead")
	h = append(h, 1, byte(channels), 0, 0)
	h = binary.LittleEndian.AppendUint32(h, uint32(rate))
	return append(h, 0, 0, 0)
}

// fields splits a codec string's dot-separated fields after its 4CC.
func fields(codec, fourcc string) ([]string, bool) {
	rest, ok := strings.CutPrefix(codec, fourcc+".")
	if !ok {
		return nil, false
	}
	return strings.Split(rest, "."), true
}

func num(s string) (int, bool) {
	n, err := strconv.ParseUint(s, 10, 8)
	return int(n), err == nil
}

// VPCC builds a VP9 configuration (a vpcC box's payload, version 1, with
// its version and flags) from a codec string, vp09.PP.LL.DD with the
// optional .CC.cp.tc.mc.FF; nil when it isn't one.
func VPCC(codec string) []byte {
	f, ok := fields(codec, "vp09")
	if !ok || len(f) < 3 || len(f) > 8 {
		return nil
	}
	v := []int{0, 10, 8, 1, 1, 1, 1, 0} // profile, level, depth, chroma, primaries, transfer, matrix, full range
	for i, s := range f {
		n, ok := num(s)
		if !ok || len(s) != 2 {
			return nil
		}
		v[i] = n
	}
	if v[0] > 3 || (v[2] != 8 && v[2] != 10 && v[2] != 12) || v[3] > 3 || v[7] > 1 {
		return nil
	}
	return []byte{1, 0, 0, 0, byte(v[0]), byte(v[1]), byte(v[2]<<4 | v[3]<<1 | v[7]), byte(v[4]), byte(v[5]), byte(v[6]), 0, 0}
}

// AV1C builds an AV1 configuration record (av1C) from a codec string,
// av01.P.LLT.DD with the optional .M.CCC.cp.tc.mc.F; nil when it isn't
// one.
func AV1C(codec string) []byte {
	f, ok := fields(codec, "av01")
	if !ok || len(f) < 3 || len(f) > 9 {
		return nil
	}
	profile, ok1 := num(f[0])
	if !ok1 || profile > 2 || len(f[0]) != 1 || len(f[1]) != 3 || len(f[2]) != 2 {
		return nil
	}
	level, ok2 := num(f[1][:2])
	tier := f[1][2]
	depth, ok3 := num(f[2])
	if !ok2 || level > 31 || !ok3 || (tier != 'M' && tier != 'H') || (depth != 8 && depth != 10 && depth != 12) {
		return nil
	}
	mono, sx, sy, pos := 0, 1, 1, 0
	if len(f) > 3 {
		if m, ok := num(f[3]); ok && len(f[3]) == 1 && m <= 1 {
			mono = m
		} else {
			return nil
		}
	}
	if len(f) > 4 {
		c := f[4]
		if len(c) != 3 || c[0] < '0' || c[0] > '1' || c[1] < '0' || c[1] > '1' || c[2] < '0' || c[2] > '3' {
			return nil
		}
		sx, sy, pos = int(c[0]-'0'), int(c[1]-'0'), int(c[2]-'0')
	}
	for i := 5; i < len(f); i++ {
		v, ok := num(f[i])
		if !ok || i < 8 && len(f[i]) != 2 || i == 8 && (len(f[i]) != 1 || v > 1) {
			return nil
		}
	}
	high, twelve := 0, 0
	if depth > 8 {
		high = 1
	}
	if depth == 12 {
		twelve = 1
	}
	t := 0
	if tier == 'H' {
		t = 1
	}
	return []byte{0x81, byte(profile<<5 | level), byte(t<<7 | high<<6 | twelve<<5 | mono<<4 | sx<<3 | sy<<2 | pos), 0}
}
