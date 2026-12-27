package rtcdtls

import (
	"context"
	"encoding/binary"
	"errors"
	"time"
)

func uint24(v []byte) int {
	return int(v[0])<<16 | int(v[1])<<8 | int(v[2])
}

func append24(buf []byte, n int) []byte {
	return append(buf, byte(n>>16), byte(n>>8), byte(n))
}

func handshakeBytes(kind byte, sequence uint16, body []byte) []byte {
	out := append24([]byte{kind}, len(body))
	out = binary.BigEndian.AppendUint16(out, sequence)
	out = append24(out, 0)
	out = append24(out, len(body))
	return append(out, body...)
}

func (c *client) outgoing(kind byte, body []byte) []byte {
	message := handshakeBytes(kind, c.writeSeq, body)
	c.writeSeq++
	c.transcript = append(c.transcript, message...)
	return message
}

func (c *client) appendIncoming(message *incomingHandshake) {
	c.transcript = append(c.transcript, handshakeBytes(message.kind, c.readSeq-1, message.body)...)
}

func (c *client) record(kind byte, epoch uint16, payload []byte) []byte {
	number := c.epochSequence[epoch] | uint64(epoch)<<48
	c.epochSequence[epoch]++
	header := binary.BigEndian.AppendUint16([]byte{kind}, dtls12)
	header = binary.BigEndian.AppendUint64(header, number)
	if epoch != 0 {
		var nonce [12]byte
		copy(nonce[:4], c.writeIV)
		copy(nonce[4:], header[3:11])
		aad := recordAAD(header, len(payload))
		header = binary.BigEndian.AppendUint16(header, uint16(8+len(payload)+c.writeAEAD.Overhead()))
		header = append(header, nonce[4:]...)
		return c.writeAEAD.Seal(header, nonce[:], payload, aad)
	}
	header = binary.BigEndian.AppendUint16(header, uint16(len(payload)))
	return append(header, payload...)
}

func recordAAD(header []byte, plainLen int) []byte {
	aad := make([]byte, 0, 13)
	aad = append(aad, header[3:11]...)
	aad = append(aad, header[:3]...)
	return binary.BigEndian.AppendUint16(aad, uint16(plainLen))
}

func (c *client) next(ctx context.Context) (*incomingHandshake, error) {
	for retry := 300 * time.Millisecond; ; {
		if msg := c.incoming[c.readSeq]; msg != nil && msg.received == len(msg.body) {
			delete(c.incoming, c.readSeq)
			c.readSeq++
			return msg, nil
		}
		wait, cancel := context.WithTimeout(ctx, retry)
		packet, err := c.endpoint.Read(wait)
		cancel()
		if err != nil {
			if !errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
				return nil, err
			}
			if err := c.send(); err != nil {
				return nil, err
			}
			retry = min(retry*2, 2*time.Second)
			continue
		}
		if err := c.readRecords(packet); err != nil {
			return nil, err
		}
	}
}

func (c *client) readRecords(packet []byte) error {
	for len(packet) >= 13 {
		size := int(binary.BigEndian.Uint16(packet[11:13]))
		if size > len(packet)-13 {
			break
		}
		header, payload := packet[:13], packet[13:13+size]
		packet = packet[13+size:]
		version := binary.BigEndian.Uint16(header[1:3])
		if version != dtls12 && version != 0xfeff {
			continue
		}
		epoch := binary.BigEndian.Uint16(header[3:5])
		if epoch == 1 {
			if c.readAEAD == nil || len(payload) < 8+c.readAEAD.Overhead() {
				continue
			}
			var nonce [12]byte
			copy(nonce[:4], c.readIV)
			copy(nonce[4:], payload[:8])
			aad := recordAAD(header, len(payload)-8-c.readAEAD.Overhead())
			var err error
			payload, err = c.readAEAD.Open(nil, nonce[:], payload[8:], aad)
			if err != nil {
				continue
			}
		} else if epoch != 0 {
			continue
		}
		switch header[0] {
		case recordHandshake:
			c.reassemble(payload, epoch)
		case recordAlert:
			if epoch == 1 {
				return errors.New("peer sent a DTLS alert")
			}
		}
	}
	return nil
}

func (c *client) reassemble(payload []byte, epoch uint16) {
	for len(payload) >= 12 {
		kind, size := payload[0], uint24(payload[1:])
		seq := binary.BigEndian.Uint16(payload[4:6])
		offset, length := uint24(payload[6:]), uint24(payload[9:])
		if length > len(payload)-12 {
			return
		}
		fragment := payload[12 : 12+length]
		payload = payload[12+length:]
		if size > 64<<10 || offset+length > size || seq < c.readSeq || seq-c.readSeq > 8 ||
			kind == finished && epoch != 1 || kind != finished && epoch != 0 {
			continue
		}
		msg := c.incoming[seq]
		if msg == nil {
			msg = &incomingHandshake{kind: kind, body: make([]byte, size), present: make([]bool, size)}
			c.incoming[seq] = msg
		}
		if len(msg.body) != size || kind != msg.kind {
			continue
		}
		for index, value := range fragment {
			pos := offset + index
			if !msg.present[pos] {
				msg.present[pos] = true
				msg.body[pos] = value
				msg.received++
			}
		}
	}
}
