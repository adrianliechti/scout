package browser

import (
	"encoding/binary"
	"slices"
	"testing"
	"time"
)

func TestRTCProvisionalReceiverMID(t *testing.T) {
	source := &rtcMediaSource{}
	track := &rtcMediaBinding{receive: source, config: rtcMediaConfig{
		Kind: "audio", MID: "1", MIDExt: 1, RequireMID: true, Payloads: []uint8{111},
	}}
	s := &rtcMediaSession{tracks: map[string]*rtcMediaBinding{"1": track}, notify: func(string, string) {}}
	packet := func(seq uint16, mid byte) []byte {
		p := make([]byte, 12)
		p[0], p[1] = 0x80, 111
		binary.BigEndian.PutUint16(p[2:], seq)
		binary.BigEndian.PutUint32(p[4:], uint32(seq)*960)
		if mid != 0 {
			p[0] |= 0x10
			p = append(p, 0xbe, 0xde, 0, 1, 0x10, mid, 0, 0)
		}
		return append(p, 0xf8, 0xff, 0xfe)
	}
	s.receivePacket(packet(10, 0))
	s.receivePacket(packet(10, '2'))
	if got := s.receiverStats("1"); got.packets != 0 {
		t.Fatalf("unidentified RTP created stats: %+v", got)
	}
	s.receivePacket(packet(10, '1'))
	s.receivePacket(packet(12, 0))
	if got := s.receiverStats("1"); got.packets != 2 || got.lost != 1 || got.payload != 6 || got.headers != 32 {
		t.Fatalf("RTP with one gap: %+v", got)
	}
	s.receivePacket(packet(11, 0))
	s.receivePacket(packet(11, 0))
	if got := s.receiverStats("1"); got.packets != 3 || got.lost != 0 || got.payload != 9 || got.headers != 44 {
		t.Fatalf("RTP after reordering and duplication: %+v", got)
	}
}

func TestRTCVideoReorder(t *testing.T) {
	var q rtcVideoOrder
	var received []uint16
	deliver := func(packet rtcVideoPacket) { received = append(received, packet.seq) }
	for _, seq := range []uint16{65534, 0, 1, 65535, 65535, 4, 6} {
		q.push(rtcVideoPacket{seq: seq}, deliver)
	}
	if want := []uint16{65534, 65535, 0, 1}; !slices.Equal(received, want) {
		t.Fatalf("before timeout got %v, want %v", received, want)
	}
	q.flush(deliver)
	q.push(rtcVideoPacket{seq: 5}, deliver) // too late to repair the gap
	if want := []uint16{65534, 65535, 0, 1, 4, 6}; !slices.Equal(received, want) {
		t.Fatalf("after timeout got %v, want %v", received, want)
	}
}

func TestRTCReceptionReport(t *testing.T) {
	var r rtcReception
	now := time.Now()
	r.record(65534, 0, 90000, now)
	if gap := r.record(0, 1800, 90000, now.Add(20*time.Millisecond)); gap != 1 {
		t.Fatalf("gap across sequence rollover = %d", gap)
	}
	report := r.report(5, now)
	if report.LastSequenceNumber != 65536 || report.TotalLost != 1 || report.FractionLost != 85 {
		t.Fatalf("report with packet missing: %+v", report)
	}
	r.record(65535, 900, 90000, now.Add(21*time.Millisecond))
	r.record(65535, 900, 90000, now.Add(22*time.Millisecond))
	if report = r.report(5, now); report.TotalLost != 0 || r.packets != 3 {
		t.Fatalf("report after retransmission: %+v, packets = %d", report, r.packets)
	}
}

func TestWebRTCAudioReceiveCodecs(t *testing.T) {
	p := fingerprintPage(t, Options{WebRTC: true})
	got := await(t, p, `(async () => {
		const a = new RTCPeerConnection(), b = new RTCPeerConnection();
		try {
			a.addTransceiver('audio', {direction:'sendonly'});
			const {sdp, type} = await a.createOffer();
			const pcmu = sdp.replace(/^m=audio (\S+ \S+) .*$/m, 'm=audio $1 0')
				.replace(/^a=(rtpmap|fmtp|rtcp-fb):(?!0 ).*\r?\n/gm, '');
			await b.setRemoteDescription({type, sdp:pcmu});
			const answer = await b.createAnswer();
			return [/^m=audio 0 /m.test(answer.sdp),
				RTCRtpReceiver.getCapabilities('audio').codecs.some(c => c.mimeType.toLowerCase() === 'audio/pcmu')].join();
		} finally { a.close(); b.close(); }
	})()`)
	if got != "true,false" {
		t.Fatal(got)
	}
}
