package rtc

import (
	"testing"
	"time"

	"github.com/adrianliechti/scout/browser"
)

// Keep video flowing while switching the audio sender on and off. The
// capture track stays live throughout, even across a pending offer.
func TestSenderControls(t *testing.T) {
	p, eval := rtcPage(t, browser.Options{MediaCapture: testCapture(t), WebRTC: true})
	host := &captureHost{players: make(map[int][]browser.MediaTrack)}
	p.SetMediaHost(host)
	run := func(code string) {
		t.Helper()
		eval("window.done = false; (async () => {" + code + "})().then(() => done = true, e => done = String(e))")
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			v := eval("window.done")
			if err, ok := v.AsString(); ok {
				t.Fatal(err)
			}
			if v.Truthy() {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("timed out running", code)
	}
	run(`
		const a = window.a = new RTCPeerConnection(), b = window.b = new RTCPeerConnection();
		const stream = window.stream = await navigator.mediaDevices.getUserMedia({audio:true, video:true});
		const player = document.createElement('video');
		player.autoplay = true;
		document.body.append(player);
		b.ontrack = e => player.srcObject = e.streams[0];
		const mic = window.mic = stream.getAudioTracks()[0];
		const tx = window.tx = a.addTransceiver(mic, {streams:[stream], sendEncodings:[{active:false}]});
		a.addTrack(stream.getVideoTracks()[0], stream);
		window.active = async on => {
			const p = tx.sender.getParameters();
			p.encodings[0].active = on;
			await tx.sender.setParameters(p);
			if (tx.sender.getParameters().encodings[0].active !== on) throw Error('active flag lost');
			const stats = [...(await a.getStats()).values()];
			const audio = stats.find(e => e.type === 'outbound-rtp' && e.kind === 'audio');
			const transport = stats.find(e => e.type === 'transport');
			if (audio.active !== on || transport.dtlsState !== 'connected' || transport.iceState !== 'connected')
				throw Error('sender or transport state does not match the connection');
		};
		window.sent = async () => {
			const stats = [...(await a.getStats()).values()];
			const video = stats.find(e => e.type === 'outbound-rtp' && e.kind === 'video');
			const transport = stats.find(e => e.type === 'transport');
			if (!(video.framesSent > 0 && video.framesSent <= video.framesEncoded && video.packetsSent >= video.framesSent &&
				transport.packetsSent >= video.packetsSent && transport.bytesSent >= video.bytesSent + video.headerBytesSent &&
				transport.packetsReceived > 0 && transport.bytesReceived > 0)) throw Error('invalid video or transport counters');
			const senders = [...(await tx.sender.getStats()).values()].filter(e => e.type === 'outbound-rtp');
			const audio = senders[0];
			// Each synthetic microphone packet has a three-byte Opus payload.
			if (senders.length !== 1 || audio.kind !== 'audio' || audio.bytesSent !== 3 * audio.packetsSent ||
				audio.headerBytesSent < 12 * audio.packetsSent) throw Error('invalid audio counters');
			return audio.packetsSent;
		};
		const gather = async pc => {
			const done = new Promise(resolve => pc.addEventListener('icegatheringstatechange', () => {
				if (pc.iceGatheringState === 'complete') resolve();
			}));
			await pc.setLocalDescription();
			await done;
			return pc.localDescription;
		};
		await b.setRemoteDescription(await gather(a));
		await a.setRemoteDescription(await gather(b));
	`)
	counts := func() (int, int) {
		host.mu.Lock()
		defer host.mu.Unlock()
		return host.audio, host.video
	}
	advance := func(n int) int {
		t.Helper()
		_, first := counts()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			audio, video := counts()
			if video >= first+n {
				return audio
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("remote video stalled")
		return 0
	}
	check := func(step string, sending bool) {
		t.Helper()
		run(step)
		before := advance(4) // drain packets sent before the change
		run("window.sentBefore = await sent()")
		after := advance(8)
		run("window.sentAfter = await sent()")
		if eval("sentAfter > sentBefore").Truthy() != sending {
			t.Errorf("%q reported %v additional audio packets, want sending=%t", step, eval("sentAfter - sentBefore").Float(), sending)
		}
		if (after > before) != sending {
			t.Errorf("%q delivered %d audio packets, want sending=%t", step, after-before, sending)
		}
		if !eval("mic.readyState === 'live' && mic.enabled").Truthy() {
			t.Error("a sender control changed the local microphone")
		}
	}
	check("", false)
	check("await active(true)", true)
	check("await active(false)", false)
	check("await active(true)", true)
	check("await a.setLocalDescription(await a.createOffer()); await tx.sender.replaceTrack(null)", false)
	check("await tx.sender.replaceTrack(mic)", true)
	check("a.removeTrack(tx.sender)", false)
	check("await tx.sender.replaceTrack(mic)", true)
	check("tx.stop()", false)
	run("a.close(); b.close(); stream.getTracks().forEach(t => t.stop())")
}
