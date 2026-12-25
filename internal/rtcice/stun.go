// Package rtcice implements the IPv4 UDP portion of ICE used by Scout's
// peer connections. STUN wire messages follow RFC 8489.
package rtcice

import (
	"crypto/hmac"
	"crypto/sha1"
	"encoding/binary"
	"hash/crc32"
	"net/netip"
)

const (
	stunCookie = 0x2112a442

	bindingRequest = 0x0001
	bindingSuccess = 0x0101
	bindingError   = 0x0111

	stunUsername       = 0x0006
	stunIntegrity      = 0x0008
	stunErrorCode      = 0x0009
	stunXORMapped      = 0x0020
	stunPriority       = 0x0024
	stunUseCandidate   = 0x0025
	stunFingerprint    = 0x8028
	stunICEControlled  = 0x8029
	stunICEControlling = 0x802a
)

type transaction [12]byte

type stunAttribute struct {
	kind  uint16
	value []byte
	index int
}

type stunMessage struct {
	kind  uint16
	id    transaction
	data  []byte
	attrs []stunAttribute
}

func parseSTUN(data []byte) (stunMessage, bool) {
	var m stunMessage
	if len(data) < 20 || data[0]&0xc0 != 0 || binary.BigEndian.Uint32(data[4:]) != stunCookie ||
		int(binary.BigEndian.Uint16(data[2:])) != len(data)-20 || len(data)%4 != 0 {
		return m, false
	}
	m.kind, m.data = binary.BigEndian.Uint16(data), data
	copy(m.id[:], data[8:20])
	for pos := 20; pos < len(data); {
		kind := binary.BigEndian.Uint16(data[pos:])
		size := int(binary.BigEndian.Uint16(data[pos+2:]))
		end := pos + 4 + (size+3)&^3
		if end > len(data) {
			return stunMessage{}, false
		}
		if kind == stunFingerprint && (size != 4 || end != len(data) ||
			binary.BigEndian.Uint32(data[pos+4:]) != crc32.ChecksumIEEE(data[:pos])^0x5354554e) {
			return stunMessage{}, false
		}
		m.attrs = append(m.attrs, stunAttribute{kind, data[pos+4 : pos+4+size], pos})
		pos = end
	}
	return m, true
}

func (m stunMessage) attr(kind uint16) []byte {
	for _, attr := range m.attrs {
		if attr.kind == kind {
			return attr.value
		}
		// Only the fingerprint may be interpreted after MESSAGE-INTEGRITY.
		if attr.kind == stunIntegrity {
			break
		}
	}
	return nil
}

func (m stunMessage) integrity(key string) bool {
	for _, attr := range m.attrs {
		if attr.kind != stunIntegrity {
			continue
		}
		return len(attr.value) == sha1.Size && hmac.Equal(attr.value, stunMAC(m.data[:attr.index], key))
	}
	return false
}

// The HMAC covers the message before MESSAGE-INTEGRITY, with the header
// length adjusted through the end of the MESSAGE-INTEGRITY attribute.
func stunMAC(headerAndAttrs []byte, key string) []byte {
	var length [2]byte
	binary.BigEndian.PutUint16(length[:], uint16(len(headerAndAttrs)-20+4+sha1.Size))
	mac := hmac.New(sha1.New, []byte(key))
	mac.Write(headerAndAttrs[:2])
	mac.Write(length[:])
	mac.Write(headerAndAttrs[4:])
	return mac.Sum(nil)
}

func stunHeader(kind uint16, id transaction) []byte {
	data := make([]byte, 20, 128)
	binary.BigEndian.PutUint16(data, kind)
	binary.BigEndian.PutUint32(data[4:], stunCookie)
	copy(data[8:], id[:])
	return data
}

func addSTUN(data []byte, kind uint16, value []byte) []byte {
	data = binary.BigEndian.AppendUint16(data, kind)
	data = binary.BigEndian.AppendUint16(data, uint16(len(value)))
	data = append(data, value...)
	return append(data, make([]byte, -len(value)&3)...)
}

func finishSTUN(data []byte, key string) []byte {
	if key != "" {
		data = addSTUN(data, stunIntegrity, stunMAC(data, key))
	}
	binary.BigEndian.PutUint16(data[2:], uint16(len(data)-20+8))
	var checksum [4]byte
	binary.BigEndian.PutUint32(checksum[:], crc32.ChecksumIEEE(data)^0x5354554e)
	return addSTUN(data, stunFingerprint, checksum[:])
}

func xorAddress(addr netip.AddrPort) []byte {
	data := []byte{0, 1, 0, 0, 0, 0, 0, 0}
	binary.BigEndian.PutUint16(data[2:], addr.Port()^(stunCookie>>16))
	ip := addr.Addr().As4()
	binary.BigEndian.PutUint32(data[4:], binary.BigEndian.Uint32(ip[:])^stunCookie)
	return data
}

func readXORAddress(data []byte) netip.AddrPort {
	if len(data) != 8 || data[1] != 1 {
		return netip.AddrPort{}
	}
	var ip [4]byte
	binary.BigEndian.PutUint32(ip[:], binary.BigEndian.Uint32(data[4:])^stunCookie)
	return netip.AddrPortFrom(netip.AddrFrom4(ip), binary.BigEndian.Uint16(data[2:])^(stunCookie>>16))
}
