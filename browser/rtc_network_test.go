package browser

import "testing"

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
