package browser

import "testing"

func TestWebRTCTrickledDescriptions(t *testing.T) {
	p := fingerprintPage(t, Options{})
	got := await(t, p, `(async () => {
		const a = new RTCPeerConnection(), b = new RTCPeerConnection();
		const attribute = 'candidate:1 1 udp 2113929471 192.0.2.1 5000 typ host';
		const parts = d => d.sdp.split(/\r?\n(?=m=)/).slice(1);
		const line = (sdp, value) => sdp.split(/\r?\n/).filter(l => l === value).length;
		try {
			a.addTransceiver('audio');
			a.addTransceiver('video');
			await a.setLocalDescription();
			await b.setRemoteDescription(a.localDescription);
			const old = b.pendingRemoteDescription;
			const fragment = /^a=ice-ufrag:(\S+)/m.exec(old.sdp)[1];
			const candidate = {candidate:attribute, sdpMLineIndex:1, usernameFragment:fragment};
			await b.addIceCandidate(candidate);
			await b.addIceCandidate(candidate);
			await b.addIceCandidate({sdpMLineIndex:0});
			let sections = parts(b.pendingRemoteDescription);
			if (sections.length !== 2 || old.sdp.includes(attribute) || sections[0].includes(attribute) ||
			    line(sections[1], 'a='+attribute) !== 1 || line(sections[0], 'a=end-of-candidates') !== 1 ||
			    sections[1].includes('a=end-of-candidates')) return 'wrong pending description';
			for (const init of [{usernameFragment:'unknown'},
				{candidate:attribute+'\r\na=ice-ufrag:other', sdpMLineIndex:1}]) {
				try { await b.addIceCandidate(init); return 'accepted invalid candidate'; }
				catch (e) { if (e.name !== 'OperationError') return e.name; }
			}
			await b.setLocalDescription();
			await a.setRemoteDescription(b.localDescription);
			a.restartIce();
			await a.setLocalDescription();
			await b.setRemoteDescription(a.localDescription);
			const late = attribute.replace('5000', '5001');
			await b.addIceCandidate({...candidate, candidate:late});
			if (!b.currentRemoteDescription.sdp.includes(late) || b.pendingRemoteDescription.sdp.includes(late)) return 'late candidate changed wrong generation';
			await b.addIceCandidate(null);
			sections = parts(b.remoteDescription);
			return sections.map(s => line(s, 'a=end-of-candidates')).join();
		} finally { a.close(); b.close(); }
	})()`)
	if got != "1,1" {
		t.Fatal(got)
	}
}

// Candidates often arrive while setRemoteDescription is still applying
// the offer. Both the candidate and the end marker must wait for it.
func TestWebRTCCandidateOrder(t *testing.T) {
	for _, native := range []bool{false, true} {
		p := fingerprintPage(t, Options{WebRTC: native})
		got := await(t, p, `(async () => {
			const a = new RTCPeerConnection(), b = new RTCPeerConnection();
			try {
				a.addTransceiver('audio');
				const offer = await a.createOffer();
				const candidate = {candidate:'candidate:1 1 udp 1 127.0.0.1 9 typ host', sdpMLineIndex:0};
				const order = [];
				const record = (p, name) => p.then(() => order.push(name), e => order.push(e.name));
				await record(b.addIceCandidate(candidate), 'early');
				const description = record(b.setRemoteDescription(offer), 'offer');
				const added = record(b.addIceCandidate(candidate), 'candidate');
				candidate.sdpMLineIndex = 10;
				const end = record(b.addIceCandidate(null), 'end');
				await Promise.all([description, added, end]);
				await record(b.addIceCandidate(candidate), 'bad index');
				return order.join();
			} finally {
				a.close();
				b.close();
			}
		})()`)
		if want := "InvalidStateError,offer,candidate,end,OperationError"; got != want {
			t.Errorf("native = %v: got %q, want %q", native, got, want)
		}
	}
}

func TestWebRTCTransport(t *testing.T) {
	p := fingerprintPage(t, Options{WebRTC: true})
	got := await(t, p, `(async () => {
	  const a = new RTCPeerConnection(), b = new RTCPeerConnection();
	  const gather = (pc) => new Promise(resolve => {
	    pc.addEventListener('icegatheringstatechange', () => {
	      if (pc.iceGatheringState === 'complete') resolve();
	    });
	  });
	  const connected = (pc) => new Promise(resolve => {
	    pc.addEventListener('connectionstatechange', () => {
	      if (pc.connectionState === 'connected') resolve();
	    });
	  });
	  try {
	    const done = [connected(a), connected(b)];
	    const aLocal = gather(a), bLocal = gather(b);
	    a.addTransceiver('audio');
	    await a.setLocalDescription();
	    await aLocal;
	    await b.setRemoteDescription(a.localDescription);
	    await b.setLocalDescription();
	    await bLocal;
	    await a.setRemoteDescription(b.localDescription);
	    await Promise.all(done);
	    return [a.iceConnectionState, b.iceConnectionState,
	      a.connectionState, b.connectionState,
	      a.localDescription.sdp.includes('a=candidate:'),
	      b.localDescription.sdp.includes('a=end-of-candidates')].join();
	  } finally {
	    a.close();
	    b.close();
	  }
	})()`)
	if want := "connected,connected,connected,connected,true,true"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

// A page must be able to detect whether it can transform media before
// transmission. The native transport has no encoded-frame pipeline.
func TestWebRTCEncodedTransforms(t *testing.T) {
	p := fingerprintPage(t, Options{WebRTC: true})
	// Test before any other access triggers the lazy WebRTC globals.
	if got := eval(t, p, `'RTCRtpScriptTransform' in globalThis`); got != "false" {
		t.Errorf("script transform exposed before WebRTC initialization")
	}
	got := eval(t, p, `(() => {
		const pc = new RTCPeerConnection();
		const tx = pc.addTransceiver('audio');
		const exposed = [tx.sender, tx.receiver].some(o => 'transform' in o || 'createEncodedStreams' in o);
		pc.close();
		try {
			new RTCPeerConnection({encodedInsertableStreams:true}).close();
			return 'accepted';
		} catch (e) {
			return [exposed, typeof RTCRtpScriptTransform, e.name].join();
		}
	})()`)
	if got != "false,undefined,NotSupportedError" {
		t.Errorf("encoded streams = %q", got)
	}
}

func TestNativeRecorderFormats(t *testing.T) {
	p := fingerprintPage(t, Options{WebRTC: true})
	expectEval(t, p, [][2]string{
		{`['audio/webm;codecs=opus', 'audio/mp4;codecs=opus', 'audio/mp4;codecs=mp4a.40.2',
			'video/webm', 'video/mp4', 'audio/webm;codecs=pcm', 'audio/mp4;codecs=opus,mp4a.40.2']
			.map(t => MediaRecorder.isTypeSupported(t)).join()`, "true,true,true,false,false,false,false"},
		{`(() => {
			const stream = document.createElement('canvas').captureStream();
			try {
				const rec = new MediaRecorder(stream);
				rec.start();
				rec.stop();
				return 'accepted';
			} catch (e) { return e.name; }
			finally { stream.getTracks().forEach(t => t.stop()); }
		})()`, "NotSupportedError"},
	})
}
