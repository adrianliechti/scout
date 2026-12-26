package rtc

import (
	"testing"
	"time"

	"github.com/adrianliechti/scout/browser"
)

func TestInboundRTPStats(t *testing.T) {
	for _, outcome := range []string{"answer", "rollback"} {
		t.Run(outcome, func(t *testing.T) {
			_, eval := rtcPage(t, browser.Options{MediaCapture: testCapture(t), WebRTC: true})
			eval("window.outcome = '" + outcome + "'")
			eval(`
				window.result = null;
				(async () => {
					const a = new RTCPeerConnection(), b = new RTCPeerConnection();
					const stream = await navigator.mediaDevices.getUserMedia({audio:true, video:true});
					const inbound = report => [...report.values()].filter(x => x.type === 'inbound-rtp');
					const waitForPackets = async receiver => {
						for (let i = 0; i < 250; i++) {
							const [stats] = inbound(await receiver.getStats());
							if (stats?.packetsReceived > 0) return stats;
							await new Promise(resolve => setTimeout(resolve, 10));
						}
						throw Error('no RTP received for ' + receiver.track.kind);
					};
					const gather = async pc => {
						await pc.setLocalDescription();
						if (pc.iceGatheringState !== 'complete') await new Promise(resolve => pc.addEventListener('icegatheringstatechange', () => {
							if (pc.iceGatheringState === 'complete') resolve();
						}));
						return pc.localDescription;
					};
					try {
						const audio = a.addTransceiver('audio', {direction:'sendonly'});
						await b.setRemoteDescription(await gather(a));
						await a.setRemoteDescription(await gather(b));
						const [receiver] = b.getReceivers();
						if (inbound(await b.getStats()).length || (await receiver.getStats()).size)
							throw Error('receiver stats exist before RTP arrives');
						await audio.sender.replaceTrack(stream.getAudioTracks()[0]);
						const audioStats = await waitForPackets(receiver);
						if (audioStats.bytesReceived !== 3 * audioStats.packetsReceived || audioStats.headerBytesReceived < 12 * audioStats.packetsReceived ||
							audioStats.packetsLost !== 0 || audioStats.trackIdentifier !== receiver.track.id || audioStats.jitter < 0)
							throw Error('incorrect Opus receive counters');

						const {receiver: video} = b.addTransceiver('video', {direction:'recvonly'});
						await b.setLocalDescription();
						await a.setRemoteDescription(b.localDescription);
						const sendVideo = a.getTransceivers()[1];
						sendVideo.direction = 'sendonly';
						await sendVideo.sender.replaceTrack(stream.getVideoTracks()[0]);
						await a.setLocalDescription();
						const early = await waitForPackets(video);
						const report = await b.getStats(video.track);
						if (b.signalingState !== 'have-local-offer' || inbound(report).length !== 1 || !report.has(early.id) ||
							report.get(early.codecId)?.mimeType.toLowerCase() !== 'video/h264' || report.get(early.transportId)?.type !== 'transport' ||
							inbound(await b.getStats()).length !== 2 || inbound(await sendVideo.sender.getStats()).length)
							throw Error('incorrect early media report or track selection');

						if (outcome === 'answer') {
							await b.setRemoteDescription(a.localDescription);
							const stable = (await video.getStats()).get(early.id);
							if (!stable || stable.packetsReceived < early.packetsReceived || stable.trackIdentifier !== video.track.id)
								throw Error('answer reset the early RTP stats');
						} else {
							await b.setLocalDescription({type:'rollback'});
							const remaining = inbound(await b.getStats());
							if ((await video.getStats()).size || remaining.length !== 1 || remaining[0].id !== audioStats.id)
								throw Error('rollback kept the early receiver or dropped negotiated stats');
						}
					} finally {
						a.close();
						b.close();
						stream.getTracks().forEach(track => track.stop());
					}
				})().then(() => result = 'ok', e => result = String(e));
			`)
			deadline := time.Now().Add(8 * time.Second)
			for time.Now().Before(deadline) {
				if result, ok := eval("window.result").AsString(); ok {
					if result != "ok" {
						t.Fatal(result)
					}
					return
				}
				time.Sleep(10 * time.Millisecond)
			}
			t.Fatal("timed out checking received RTP stats")
		})
	}
}
