package browser

import "time"

// Hold a short gap open for reordered or retransmitted H.264 fragments
// before handing them to the frame assembler.
const rtcVideoReorderWindow = 32
const rtcVideoReorderDelay = 40 * time.Millisecond

type rtcVideoPacket struct {
	seq     uint16
	stamp   uint32
	payload uint8
	marker  bool
	data    []byte
}

type rtcVideoOrder struct {
	started bool
	next    uint16
	pending map[uint16]rtcVideoPacket
	timer   *time.Timer
}

func (q *rtcVideoOrder) stop() {
	if q.timer != nil {
		q.timer.Stop()
		q.timer = nil
	}
	clear(q.pending)
}

func (q *rtcVideoOrder) push(packet rtcVideoPacket, deliver func(rtcVideoPacket)) {
	if !q.started {
		q.started, q.next = true, packet.seq
	}
	ahead := int16(packet.seq - q.next)
	switch {
	case ahead < 0:
		return
	case ahead > rtcVideoReorderWindow:
		q.stop()
		q.next = packet.seq
	case ahead > 0:
		if q.pending == nil {
			q.pending = make(map[uint16]rtcVideoPacket)
		}
		q.pending[packet.seq] = packet
		return
	}
	deliver(packet)
	q.next++
	q.drain(deliver)
}

func (q *rtcVideoOrder) drain(deliver func(rtcVideoPacket)) {
	for {
		packet, ok := q.pending[q.next]
		if !ok {
			break
		}
		delete(q.pending, q.next)
		deliver(packet)
		q.next++
	}
	if len(q.pending) == 0 {
		q.stop()
	}
}

func (q *rtcVideoOrder) flush(deliver func(rtcVideoPacket)) {
	// Skip only the packets whose recovery deadline expired.
	for len(q.pending) > 0 {
		ahead := uint16(rtcVideoReorderWindow)
		for seq := range q.pending {
			ahead = min(ahead, seq-q.next)
		}
		q.next += ahead
		q.drain(deliver)
	}
}

func (s *rtcMediaSession) queueVideo(track *rtcMediaBinding, packet rtcVideoPacket) {
	q := &track.in.order
	deliver := func(p rtcVideoPacket) { s.receiveVideo(track, p) }
	q.push(packet, deliver)
	if len(q.pending) > 0 && q.timer == nil {
		var timer *time.Timer
		timer = time.AfterFunc(rtcVideoReorderDelay, func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			if q.timer != timer {
				return
			}
			q.timer = nil
			q.flush(deliver)
		})
		q.timer = timer
	}
}
