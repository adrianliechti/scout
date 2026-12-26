package browser

import "testing"

func TestWebRTCRestart(t *testing.T) {
	p := fingerprintPage(t, Options{WebRTC: true})
	got := await(t, p, `(async () => {
		const a = new RTCPeerConnection(), b = new RTCPeerConnection();
		const credentials = d => d.sdp.match(/^a=ice-(ufrag|pwd):.*$/gm).join(',');
		const apply = async pc => {
			const done = new Promise(resolve => {
				pc.onicecandidate = e => { if (!e.candidate) resolve(); };
			});
			await pc.setLocalDescription();
			if (pc.iceGatheringState !== 'complete') await done;
			return pc.localDescription;
		};
		const exchange = async () => {
			await b.setRemoteDescription(await apply(a));
			await a.setRemoteDescription(await apply(b));
			for (let i = 0; i < 100; i++) {
				if ([a,b].every(pc => pc.connectionState === 'connected')) return;
				await new Promise(resolve => setTimeout(resolve, 10));
			}
			throw Error([a.connectionState,b.connectionState].join());
		};
		try {
			a.addTransceiver('audio');
			await exchange();
			const before = [a,b].map(pc => credentials(pc.currentLocalDescription));
			const dtls = a.getTransceivers()[0].sender.transport;
			const stale = dtls.iceTransport.getLocalCandidates()[0];
			a.restartIce();
			const pending = await apply(a);
			if (credentials(pending) === before[0]) return 'old offer credentials';
			await a.setLocalDescription({type:'rollback'});
			if (credentials(a.currentLocalDescription) !== before[0] || a.connectionState !== 'connected') return 'rollback broke connection';
			if (!a.localDescription.sdp.includes('a=candidate:') ||
			    stale.usernameFragment !== dtls.iceTransport.getLocalParameters()?.usernameFragment) return 'rollback lost the selected generation';
			await exchange();
			if ([a,b].some((pc,i) => credentials(pc.currentLocalDescription) === before[i])) return 'old negotiated credentials';
			if (a.getTransceivers()[0].sender.transport !== dtls) return 'replaced DTLS transport';
			if (credentials(await a.createOffer()) !== credentials(a.currentLocalDescription)) return 'restart request still pending';
			try {
				await b.addIceCandidate(stale);
				return 'accepted stale candidate';
			} catch (e) { return e.name; }
		} finally { a.close(); b.close(); }
	})()`)
	if got != "OperationError" {
		t.Fatal(got)
	}
}
