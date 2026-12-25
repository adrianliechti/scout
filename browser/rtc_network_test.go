package browser

import "testing"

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
