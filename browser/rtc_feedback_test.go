package browser

import (
	"slices"
	"testing"
	"time"
)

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
