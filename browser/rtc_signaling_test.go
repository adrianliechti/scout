package browser

import "testing"

func TestWebRTCOfferCollision(t *testing.T) {
	p := fingerprintPage(t, Options{})
	got := await(t, p, `(async () => {
		const a = new RTCPeerConnection(), b = new RTCPeerConnection();
		try {
			a.addTransceiver('audio');
			const video = b.addTransceiver('video');
			await Promise.all([a.setLocalDescription(), b.setLocalDescription()]);
			const original = b.pendingLocalDescription;
			await b.setRemoteDescription(a.localDescription);
			if (!original || b.pendingLocalDescription || video.mid !== null ||
			    b.signalingState !== 'have-remote-offer') return 'did not roll back the conflicting offer';
			await b.setLocalDescription();
			await a.setRemoteDescription(b.localDescription);
			await b.setLocalDescription();
			await a.setRemoteDescription(b.localDescription);
			await a.setLocalDescription();
			await b.setRemoteDescription(a.localDescription);
			return [a.signalingState, b.signalingState, a.getTransceivers().length, b.getTransceivers().length].join();
		} finally { a.close(); b.close(); }
	})()`)
	if got != "stable,stable,2,2" {
		t.Fatal(got)
	}
}

func TestWebRTCRetireTransport(t *testing.T) {
	for _, native := range []bool{false, true} {
		p := fingerprintPage(t, Options{WebRTC: native})
		got := await(t, p, `(async () => {
			const a = new RTCPeerConnection(), b = new RTCPeerConnection();
			const gather = async pc => {
				const complete = new Promise(resolve => pc.onicecandidate = e => { if (!e.candidate) resolve(); });
				await pc.setLocalDescription();
				if (pc.iceGatheringState !== 'complete') await complete;
			};
			try {
				const tx = a.addTransceiver('audio');
				await gather(a);
				await b.setRemoteDescription(a.localDescription);
				await gather(b);
				await a.setRemoteDescription(b.localDescription);
				const dtls = tx.sender.transport;
				tx.stop();
				await a.setLocalDescription();
				await b.setRemoteDescription(a.localDescription);
				await b.setLocalDescription();
				await a.setRemoteDescription(b.localDescription);
				return [a.getTransceivers().length, b.getTransceivers().length, dtls.state,
				        a.iceGatheringState, b.iceGatheringState].join();
			} finally { a.close(); b.close(); }
		})()`)
		if got != "0,0,closed,new,new" {
			t.Fatalf("native=%t: %s", native, got)
		}
	}
}
