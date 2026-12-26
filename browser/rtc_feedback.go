package browser

import (
	"time"

	"encoding/binary"
)

// Keep a bounded window of sequence numbers for loss reports, including
// packets that arrive out of order around a 16-bit rollover.
type rtcReception struct {
	first, highest     uint32
	seen               uint64
	packets            uint32
	reported, expected uint32
	stamp              uint32
	arrival            time.Time
	jitter             float64
	lastSR             uint32
	senderReported     time.Time
}

func (r *rtcReception) record(seq uint16, stamp uint32, rate int64, now time.Time) (gap int) {
	if r.arrival.IsZero() {
		r.first, r.highest = uint32(seq), uint32(seq)
		r.seen = 1
	} else {
		delta := int(int16(seq - uint16(r.highest)))
		if delta > 0 {
			r.highest += uint32(delta)
			r.seen = r.seen<<delta | 1
			gap = delta - 1
		} else {
			offset := -delta
			if offset >= 64 || uint32(offset) > r.highest-r.first || r.seen&(uint64(1)<<offset) != 0 {
				return 0
			}
			r.seen |= uint64(1) << offset
		}
		d := float64(now.Sub(r.arrival).Microseconds()*rate)/1e6 - float64(int32(stamp-r.stamp))
		if d < 0 {
			d = -d
		}
		r.jitter += (d - r.jitter) / 16
	}
	r.arrival, r.stamp = now, stamp
	r.packets++
	return gap
}

type rtcReceptionReport struct {
	SSRC, TotalLost, LastSequenceNumber, Jitter, LastSenderReport, Delay uint32
	FractionLost                                                         uint8
}

func (r *rtcReception) report(ssrc uint32, now time.Time) rtcReceptionReport {
	expected := r.highest - r.first + 1
	interval := int64(expected - r.expected)
	lost := interval - int64(r.packets-r.reported)
	r.expected, r.reported = expected, r.packets
	var fraction uint8
	if lost > 0 && interval > 0 {
		fraction = uint8(min(lost*256/interval, 255))
	}
	var delay uint32
	if !r.senderReported.IsZero() {
		delay = uint32(min(now.Sub(r.senderReported).Microseconds()*65536/1e6, 1<<32-1))
	}
	return rtcReceptionReport{
		SSRC: ssrc, FractionLost: fraction, TotalLost: min(expected-r.packets, 1<<23-1),
		LastSequenceNumber: r.highest, Jitter: uint32(r.jitter), LastSenderReport: r.lastSR, Delay: delay,
	}
}

type rtcSentPacket struct {
	seq    uint16
	at     time.Time
	data   []byte
	resent time.Time
}

const rtcVideoHistory = 128

// receiveRTCP handles authenticated compound RTCP. See RFC 3550 for
// reports and SDES, RFC 4585 for NACK, and RFC 4585/5104 for feedback.
func (s *rtcMediaSession) receiveRTCP(data []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now, budget := time.Now(), 32
	for len(data) >= 4 && data[0]>>6 == 2 {
		size := (int(binary.BigEndian.Uint16(data[2:])) + 1) * 4
		if size > len(data) {
			return
		}
		packet := data[:size]
		data = data[size:]
		if packet[0]&0x20 != 0 {
			padding := int(packet[len(packet)-1])
			if padding == 0 || padding > len(packet)-4 {
				return
			}
			packet = packet[:len(packet)-padding]
		}
		switch {
		case packet[1] == 200 && len(packet) >= 28:
			ssrc := binary.BigEndian.Uint32(packet[4:])
			ntp := binary.BigEndian.Uint64(packet[8:])
			for _, track := range s.tracks {
				if track.receiveSSRC == ssrc && track.receive != nil {
					track.in.reception.lastSR = uint32(ntp >> 16)
					track.in.reception.senderReported = now
				}
			}
		case packet[1] == 205 && packet[0]&31 == 1 && len(packet) >= 16:
			ssrc := binary.BigEndian.Uint32(packet[8:])
			for _, track := range s.tracks {
				if track.config.SendSSRC == ssrc {
					s.resendVideo(track, packet[12:], now, &budget)
					break
				}
			}
		}
	}
}

func (s *rtcMediaSession) resendVideo(track *rtcMediaBinding, pairs []byte, now time.Time, budget *int) {
	ref := track.local
	if !track.config.SendNACK || ref == nil || track.history == nil || ref.stopped.Load() ||
		!ref.enabled.Load() || ref.source.capture != nil && ref.source.capture.Err() != nil {
		return
	}
	for len(pairs) >= 4 && *budget > 0 {
		seq := binary.BigEndian.Uint16(pairs)
		mask := uint32(binary.BigEndian.Uint16(pairs[2:]))<<1 | 1
		pairs = pairs[4:]
		for mask != 0 && *budget > 0 {
			if mask&1 != 0 {
				cached := &track.history[seq%rtcVideoHistory]
				if cached.seq == seq && cached.data != nil && now.Sub(cached.at) < 2*time.Second &&
					now.Sub(cached.resent) >= 50*time.Millisecond {
					cached.resent = now
					_ = s.ice.Write(cached.data)
					*budget = *budget - 1
				}
			}
			mask >>= 1
			seq++
		}
	}
}

func (s *rtcMediaSession) sendRTCP(data []byte) {
	if s.send == nil {
		return
	}
	if protected, err := s.send.ProtectRTCP(data); err == nil {
		_ = s.ice.Write(protected)
	}
}

func appendCNAME(data []byte, ssrc uint32, cname string) []byte {
	start := len(data)
	if len(cname) > 255 {
		cname = cname[:255]
	}
	data = append(data, 0x81, 202, 0, 0)
	data = binary.BigEndian.AppendUint32(data, ssrc)
	data = append(data, 1, byte(len(cname)))
	data = append(data, cname...)
	data = append(data, 0)
	data = append(data, make([]byte, -len(data)&3)...)
	binary.BigEndian.PutUint16(data[start+2:], uint16((len(data)-start)/4-1))
	return data
}

func (s *rtcMediaSession) receiverReport(track *rtcMediaBinding, source uint32, now time.Time) {
	r := track.in.reception.report(source, now)
	data := binary.BigEndian.AppendUint32([]byte{0x81, 201, 0, 7}, track.config.SendSSRC)
	data = binary.BigEndian.AppendUint32(data, r.SSRC)
	data = binary.BigEndian.AppendUint32(data, uint32(r.FractionLost)<<24|r.TotalLost)
	data = binary.BigEndian.AppendUint32(data, r.LastSequenceNumber)
	data = binary.BigEndian.AppendUint32(data, r.Jitter)
	data = binary.BigEndian.AppendUint32(data, r.LastSenderReport)
	data = binary.BigEndian.AppendUint32(data, r.Delay)
	s.sendRTCP(appendCNAME(data, track.config.SendSSRC, track.config.CNAME))
}

func (s *rtcMediaSession) senderReport(track *rtcMediaBinding, timestamp uint32, now time.Time) {
	seconds := uint64(now.Unix() + 2208988800)
	fraction := (uint64(now.Nanosecond()) << 32) / 1e9
	data := binary.BigEndian.AppendUint32([]byte{0x80, 200, 0, 6}, track.config.SendSSRC)
	data = binary.BigEndian.AppendUint64(data, seconds<<32|fraction)
	data = binary.BigEndian.AppendUint32(data, timestamp)
	data = binary.BigEndian.AppendUint32(data, uint32(track.out.packets))
	data = binary.BigEndian.AppendUint32(data, uint32(track.out.payload))
	s.sendRTCP(appendCNAME(data, track.config.SendSSRC, track.config.CNAME))
}

func (s *rtcMediaSession) nack(sender, media uint32, first uint16, count int) {
	data := binary.BigEndian.AppendUint32([]byte{0x81, 205, 0, 0}, sender)
	data = binary.BigEndian.AppendUint32(data, media)
	for count > 0 {
		covered := min(count, 17)
		data = binary.BigEndian.AppendUint16(data, first)
		data = binary.BigEndian.AppendUint16(data, uint16((1<<(covered-1))-1))
		first += uint16(covered)
		count -= covered
	}
	binary.BigEndian.PutUint16(data[2:], uint16(len(data)/4-1))
	s.sendRTCP(data)
}

func (s *rtcMediaSession) pictureLoss(sender, media uint32) {
	data := binary.BigEndian.AppendUint32([]byte{0x81, 206, 0, 2}, sender)
	s.sendRTCP(binary.BigEndian.AppendUint32(data, media))
}
