// Package rtpsrtp implements the SRTP_AES128_CM_HMAC_SHA1_80 profile
// for RTP and RTCP (RFC 3711). Each direction has its own context.
package rtpsrtp

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/binary"
	"errors"
	"hash"
	"sync"
)

const tagSize = 10

var errPacket = errors.New("invalid SRTP packet")

type keys struct {
	cipher cipher.Block
	salt   [14]byte
	mac    hash.Hash
}

type history struct {
	last   uint64
	window uint64
}

type Context struct {
	mu        sync.Mutex
	rtp, rtcp keys
	packets   map[uint32]history
	control   map[uint32]history
}

func New(masterKey [16]byte, masterSalt [14]byte) *Context {
	master, _ := aes.NewCipher(masterKey[:])
	return &Context{rtp: keySet(master, masterSalt, 0), rtcp: keySet(master, masterSalt, 3),
		packets: make(map[uint32]history), control: make(map[uint32]history)}
}

func derive(master cipher.Block, salt [14]byte, label byte, size int) []byte {
	var iv [16]byte
	copy(iv[:], salt[:])
	iv[7] ^= label
	out := make([]byte, size)
	cipher.NewCTR(master, iv[:]).XORKeyStream(out, out)
	return out
}

func keySet(master cipher.Block, salt [14]byte, label byte) keys {
	block, _ := aes.NewCipher(derive(master, salt, label, 16))
	k := keys{cipher: block, mac: hmac.New(sha1.New, derive(master, salt, label+1, sha1.Size))}
	copy(k.salt[:], derive(master, salt, label+2, 14))
	return k
}

func (k keys) crypt(payload []byte, source uint32, index uint64) {
	var iv [16]byte
	copy(iv[:], k.salt[:])
	binary.BigEndian.PutUint32(iv[4:], binary.BigEndian.Uint32(iv[4:])^source)
	binary.BigEndian.PutUint64(iv[8:], binary.BigEndian.Uint64(iv[8:])^(index<<16))
	cipher.NewCTR(k.cipher, iv[:]).XORKeyStream(payload, payload)
}

func (k keys) tag(packet []byte, rollover *uint32) [sha1.Size]byte {
	k.mac.Reset()
	k.mac.Write(packet)
	if rollover != nil {
		var roc [4]byte
		binary.BigEndian.PutUint32(roc[:], *rollover)
		k.mac.Write(roc[:])
	}
	var out [sha1.Size]byte
	k.mac.Sum(out[:0])
	return out
}

func (h history) estimate(seq uint16) (uint64, bool) {
	if h.window == 0 {
		return uint64(seq), true
	}
	// Pick the index closest to the highest authenticated index, including
	// packets reordered across the 16-bit sequence rollover.
	index := int64(h.last) + int64(int16(seq-uint16(h.last)))
	return uint64(index), index >= 0 && index < 1<<48
}

func (h history) allowed(index uint64) bool {
	if h.window == 0 || index > h.last {
		return true
	}
	delta := h.last - index
	return delta < 64 && h.window&(uint64(1)<<delta) == 0
}

func (h history) accept(index uint64) history {
	if h.window == 0 {
		return history{last: index, window: 1}
	}
	if index > h.last {
		return history{last: index, window: h.window<<(index-h.last) | 1}
	}
	h.window |= uint64(1) << (h.last - index)
	return h
}

// HeaderLen validates the RTP header and finds the start of its payload.
func HeaderLen(packet []byte) int {
	if len(packet) < 12 || packet[0]>>6 != 2 {
		return 0
	}
	header := 12 + int(packet[0]&15)*4
	if header > len(packet) {
		return 0
	}
	if packet[0]&16 != 0 {
		if len(packet) < header+4 {
			return 0
		}
		header += 4 + 4*int(binary.BigEndian.Uint16(packet[header+2:]))
		if header > len(packet) {
			return 0
		}
	}
	return header
}

// ProtectRTP encrypts the packet in place and appends its authentication tag.
// Retransmissions must use saved ciphertext or an independent RTX SSRC.
func (c *Context) ProtectRTP(packet []byte) ([]byte, error) {
	header := HeaderLen(packet)
	if header == 0 {
		return nil, errPacket
	}
	source := binary.BigEndian.Uint32(packet[8:])
	c.mu.Lock()
	defer c.mu.Unlock()
	h := c.packets[source]
	index, ok := h.estimate(binary.BigEndian.Uint16(packet[2:]))
	if !ok || !h.allowed(index) || h.window == 0 && len(c.packets) >= 256 {
		return nil, errPacket
	}
	roc := uint32(index >> 16)
	c.rtp.crypt(packet[header:], source, index)
	tag := c.rtp.tag(packet, &roc)
	c.packets[source] = h.accept(index)
	return append(packet, tag[:tagSize]...), nil
}

// UnprotectRTP authenticates, checks replay and decrypts the packet in place.
func (c *Context) UnprotectRTP(packet []byte) ([]byte, error) {
	if len(packet) < 12+tagSize {
		return nil, errPacket
	}
	data := packet[:len(packet)-tagSize]
	header := HeaderLen(data)
	if header == 0 {
		return nil, errPacket
	}
	source := binary.BigEndian.Uint32(data[8:])
	c.mu.Lock()
	defer c.mu.Unlock()
	h := c.packets[source]
	index, ok := h.estimate(binary.BigEndian.Uint16(data[2:]))
	if !ok || !h.allowed(index) || h.window == 0 && len(c.packets) >= 256 {
		return nil, errPacket
	}
	roc := uint32(index >> 16)
	tag := c.rtp.tag(data, &roc)
	if !hmac.Equal(tag[:tagSize], packet[len(data):]) {
		return nil, errPacket
	}
	c.rtp.crypt(data[header:], source, index)
	c.packets[source] = h.accept(index)
	return data, nil
}

func (c *Context) ProtectRTCP(packet []byte) ([]byte, error) {
	if len(packet) < 8 || packet[0]>>6 != 2 {
		return nil, errPacket
	}
	source := binary.BigEndian.Uint32(packet[4:])
	c.mu.Lock()
	defer c.mu.Unlock()
	h := c.control[source]
	index := h.last
	if h.window != 0 {
		index++
	}
	if index >= 1<<31 || h.window == 0 && len(c.control) >= 256 {
		return nil, errPacket
	}
	c.rtcp.crypt(packet[8:], source, index)
	packet = binary.BigEndian.AppendUint32(packet, uint32(index)|1<<31)
	tag := c.rtcp.tag(packet, nil)
	c.control[source] = h.accept(index)
	return append(packet, tag[:tagSize]...), nil
}

func (c *Context) UnprotectRTCP(packet []byte) ([]byte, error) {
	if len(packet) < 8+4+tagSize || packet[0]>>6 != 2 {
		return nil, errPacket
	}
	end := len(packet) - 4 - tagSize
	prefix := binary.BigEndian.Uint32(packet[end:])
	if prefix&(1<<31) == 0 {
		return nil, errPacket
	}
	index := uint64(prefix & 0x7fffffff)
	source := binary.BigEndian.Uint32(packet[4:])
	c.mu.Lock()
	defer c.mu.Unlock()
	h := c.control[source]
	if !h.allowed(index) || h.window == 0 && len(c.control) >= 256 {
		return nil, errPacket
	}
	tag := c.rtcp.tag(packet[:end+4], nil)
	if !hmac.Equal(tag[:tagSize], packet[end+4:]) {
		return nil, errPacket
	}
	c.rtcp.crypt(packet[8:end], source, index)
	c.control[source] = h.accept(index)
	return packet[:end], nil
}
