package browser

import (
	"strings"
	"testing"
)

// TestWebRTC checks WebRTC against Chrome 158 with no network path for
// ICE: the interfaces' shape, Chrome's SDP, negotiation's states and
// events, and Chrome's errors. The values were measured in Chromium 158.
func TestWebRTC(t *testing.T) {
	p := fingerprintPage(t, Options{UserAgent: chromeMacUA})
	expectEval(t, p, [][2]string{
		{`Object.getOwnPropertyNames(RTCPeerConnection.prototype).join()`, "localDescription,currentLocalDescription,pendingLocalDescription,remoteDescription,currentRemoteDescription,pendingRemoteDescription,signalingState,iceGatheringState,iceConnectionState,connectionState,canTrickleIceCandidates,onnegotiationneeded,onicecandidate,onsignalingstatechange,oniceconnectionstatechange,onconnectionstatechange,onicegatheringstatechange,onicecandidateerror,ontrack,sctp,ondatachannel,onaddstream,onremovestream,addIceCandidate,addStream,addTrack,addTransceiver,close,createAnswer,createDTMFSender,createDataChannel,createOffer,getConfiguration,getLocalStreams,getReceivers,getRemoteStreams,getSenders,getStats,getTransceivers,removeStream,removeTrack,restartIce,setConfiguration,setLocalDescription,setRemoteDescription,constructor"},
		{`Object.getOwnPropertyNames(RTCDataChannel.prototype).join()`, "label,ordered,maxPacketLifeTime,maxRetransmits,protocol,negotiated,id,readyState,bufferedAmount,bufferedAmountLowThreshold,onopen,onbufferedamountlow,onerror,onclosing,onclose,onmessage,binaryType,reliable,close,send,constructor"},
		{`[RTCPeerConnection.length, RTCPeerConnection.generateCertificate.length, RTCPeerConnection.prototype.setRemoteDescription.length, webkitRTCPeerConnection === RTCPeerConnection, String(RTCPeerConnection.prototype.createOffer)].join()`,
			"0,1,1,true,function createOffer() { [native code] }"},
		{`(() => { try { RTCPeerConnection(); } catch (e) { return e.message; } })()`, "Failed to construct 'RTCPeerConnection': Please use the 'new' operator, this DOM object constructor cannot be called as a function."},
		{`(() => { try { new RTCDataChannel(); } catch (e) { return e.message; } })()`, "Failed to construct 'RTCDataChannel': Illegal constructor"},
		{`JSON.stringify(new RTCPeerConnection().getConfiguration())`, `{"alwaysNegotiateDataChannels":false,"bundlePolicy":"balanced","certificates":[],"encodedInsertableStreams":false,"iceCandidatePoolSize":0,"iceServers":[],"iceTransportPolicy":"all","rtcpMuxPolicy":"require"}`},
		{`JSON.stringify(new RTCPeerConnection({ iceServers: [{ urls: 'stun:stun.l.google.com:19302' }] }).getConfiguration().iceServers)`, `[{"credential":"","urls":["stun:stun.l.google.com:19302"],"username":""}]`},
		{`(() => { try { new RTCPeerConnection({ iceServers: [{ urls: 'turn:x' }] }); } catch (e) { return e.name + ': ' + e.message; } })()`, `InvalidAccessError: Failed to construct 'RTCPeerConnection': Both username and credential are required when the URL scheme is "turn" or "turns".`},
		{`(() => { const pc = new RTCPeerConnection(); return [pc.signalingState, pc.iceGatheringState, pc.iceConnectionState, pc.connectionState, pc.canTrickleIceCandidates, pc.localDescription, pc.sctp].join(); })()`, "stable,new,new,new,,,"},
		{`(() => { const d = new RTCPeerConnection().createDataChannel('chat'); return [d.label, d.ordered, d.maxPacketLifeTime, d.maxRetransmits, d.protocol, d.negotiated, d.id, d.readyState, d.bufferedAmount, d.binaryType, d.reliable].join(); })()`, "chat,true,,,,false,,connecting,0,arraybuffer,true"},
		{`(() => { try { new RTCPeerConnection().createDataChannel('b', { maxRetransmits: 1, maxPacketLifeTime: 1 }); } catch (e) { return e.message; } })()`, "Failed to execute 'createDataChannel' on 'RTCPeerConnection': RTCDataChannel cannot have both max retransmits and max lifetime"},
		{`(() => { try { new RTCPeerConnection().createDataChannel('s').send('x'); } catch (e) { return e.name + ': ' + e.message; } })()`, "InvalidStateError: Failed to execute 'send' on 'RTCDataChannel': RTCDataChannel.readyState is not 'open'"},
		{`(() => { const c = new RTCIceCandidate({ candidate: 'candidate:3 2 UDP 100 ::1 5000 typ relay raddr 1.1.1.1 rport 3478', sdpMid: '0' }); return [c.foundation, c.component, c.protocol, c.priority, c.address, c.port, c.type, c.relatedAddress, c.relatedPort, c.tcpType, JSON.stringify(c)].join(); })()`,
			`3,rtcp,udp,100,[::1],5000,relay,1.1.1.1,3478,,{"candidate":"candidate:3 2 UDP 100 ::1 5000 typ relay raddr 1.1.1.1 rport 3478","sdpMid":"0","usernameFragment":""}`},
		{`(() => { try { new RTCIceCandidate(); } catch (e) { return e.message; } })()`, "Failed to construct 'RTCIceCandidate': sdpMid and sdpMLineIndex are both null."},
		{`(() => { const d = new RTCSessionDescription(); return d.type + JSON.stringify(d); })()`, `null{"type":null,"sdp":""}`},
		{`JSON.stringify(RTCRtpSender.getCapabilities('audio').codecs.slice(0, 2)) + RTCRtpSender.getCapabilities('foo')`, `[{"channels":2,"clockRate":48000,"mimeType":"audio/opus","sdpFmtpLine":"minptime=10;useinbandfec=1"},{"channels":2,"clockRate":48000,"mimeType":"audio/red"}]null`},
		{`RTCRtpReceiver.getCapabilities('video').codecs.map(c => c.mimeType.slice(6) + (c.sdpFmtpLine ? '(' + c.sdpFmtpLine.replace(/.*=/, '') + ')' : '')).join()`,
			"VP8,rtx,VP9(0),VP9(2),VP9(1),VP9(3),H264(42001f),H264(42001f),H264(42e01f),H264(42e01f),H264(4d001f),H264(4d001f),H264(f4001f),H264(f4001f),AV1(0),AV1(0),red,ulpfec,flexfec-03(10000000)"},
		{`(() => { const t = new RTCPeerConnection().addTransceiver('audio'); return [t.mid, t.direction, t.currentDirection, t.stopped, t.sender.track, t.receiver.track.kind, t.receiver.track.label, t.receiver.track.muted, typeof t.sender.dtmf.insertDTMF, JSON.stringify(t.receiver.getParameters())].join('|'); })()`,
			`|sendrecv||false||audio|remote audio|true|function|{"codecs":[],"headerExtensions":[],"rtcp":{"reducedSize":false},"encodings":[]}`},
	})
	sdpMask := `.replace(/o=- \d+ /, 'o=- ID ').replace(/ice-ufrag:\S+/g, 'ice-ufrag:U').replace(/ice-pwd:\S+/g, 'ice-pwd:P').replace(/sha-256 [0-9A-F:]+/g, 'sha-256 FP')`
	for _, c := range [][2]string{
		// a data channel's offer, as Chrome writes it
		{`(async () => { const pc = new RTCPeerConnection(); pc.createDataChannel('x'); return JSON.stringify((await pc.createOffer()).sdp` + sdpMask + `); })()`,
			`"v=0\r\no=- ID 2 IN IP4 127.0.0.1\r\ns=-\r\nt=0 0\r\na=group:BUNDLE 0\r\na=extmap-allow-mixed\r\na=msid-semantic: WMS\r\nm=application 9 UDP/DTLS/SCTP webrtc-datachannel\r\nc=IN IP4 0.0.0.0\r\na=ice-ufrag:U\r\na=ice-pwd:P\r\na=ice-options:trickle\r\na=fingerprint:sha-256 FP\r\na=setup:actpass\r\na=mid:0\r\na=sctp-port:5000\r\na=max-message-size:262144\r\n"`},
		// header extension ids, payload types and directions of a media offer
		{`(async () => { const pc = new RTCPeerConnection(); pc.addTransceiver('audio'); pc.addTransceiver('video', { direction: 'recvonly' });
		   return (await pc.createOffer()).sdp.split('\r\n').filter(l => /^(m=|a=extmap:1[34] |a=(sendrecv|recvonly)|a=msid:)/.test(l)).map(l => l.replace(/[0-9a-f]{8}-[0-9a-f-]{27}/, 'T')).join('|'); })()`,
			"m=audio 9 UDP/TLS/RTP/SAVPF 111 63 9 0 8 13 110 126|a=sendrecv|a=msid:- T|m=video 9 UDP/TLS/RTP/SAVPF 96 97 98 99 100 101 35 36 37 38 102 103 104 107 108 109 114 115 116 117 39 40 41 42 43 44 45 46 47 48 118 119 120 49|a=extmap:14 urn:ietf:params:rtp-hdrext:toffset|a=extmap:13 urn:3gpp:video-orientation|a=recvonly"},
		// Wait for negotiationneeded before starting the offer. Gathering
		// without networking still ends the m-section, then the generation.
		{`(async () => { const pc = new RTCPeerConnection(); const ev = [];
		   for (const t of ['negotiationneeded', 'signalingstatechange', 'icegatheringstatechange', 'icecandidate', 'iceconnectionstatechange', 'connectionstatechange'])
		     pc.addEventListener(t, (e) => ev.push(t + (t === 'icecandidate' ? ':' + e.candidate : '') + '/' + pc.signalingState + '/' + pc.iceGatheringState));
		   pc.createDataChannel('x');
		   await new Promise(r => pc.addEventListener('negotiationneeded', r, { once: true }));
		   await pc.setLocalDescription(await pc.createOffer());
		   ev.push('sld/' + pc.sctp.state + '/' + pc.sctp.maxMessageSize + '/' + pc.sctp.transport.iceTransport.gatheringState);
		   await new Promise((r) => setTimeout(r, 200));
		   return ev.join(' ') + ' ' + pc.iceConnectionState + '/' + pc.connectionState; })()`,
			"negotiationneeded/stable/new signalingstatechange/have-local-offer/new sld/connecting/Infinity/new icegatheringstatechange/have-local-offer/gathering icecandidate:[object RTCIceCandidate]/have-local-offer/gathering icegatheringstatechange/have-local-offer/complete icecandidate:null/have-local-offer/complete new/new"},
		// two connections negotiate but never connect
		{`(async () => { const a = new RTCPeerConnection(), b = new RTCPeerConnection(); const ev = [];
		   b.ontrack = (e) => ev.push('track:' + e.track.kind + '/' + e.streams.length + '/' + e.transceiver.mid);
		   a.addTransceiver('audio'); const dc = a.createDataChannel('x');
		   await a.setLocalDescription(); await b.setRemoteDescription(a.localDescription);
		   await b.setLocalDescription(); await a.setRemoteDescription(b.localDescription);
		   await new Promise((r) => setTimeout(r, 200));
		   const st = await a.getStats();
		   return [ev.join(), a.signalingState, b.signalingState, a.getTransceivers()[0].currentDirection, b.getTransceivers()[0].direction, dc.readyState, dc.id,
		     a.iceConnectionState, a.sctp.maxMessageSize, [...st.values()].map(s => s.type).join('+'), b.localDescription.sdp.includes('a=setup:active')].join(); })()`,
			"track:audio/0/0,stable,stable,sendonly,recvonly,connecting,,new,262144,certificate+codec+data-channel+outbound-rtp+peer-connection+transport,true"},
		{`(async () => { const c = await RTCPeerConnection.generateCertificate({ name: 'ECDSA', namedCurve: 'P-256' }); const f = c.getFingerprints();
		   return [Object.prototype.toString.call(c), Math.round((c.expires - Date.now()) / 864e5), f.length, f[0].algorithm, /^([0-9a-f]{2}:){31}[0-9a-f]{2}$/.test(f[0].value)].join(); })()`,
			"[object RTCCertificate],30,1,sha-256,true"},
		{`RTCPeerConnection.generateCertificate({ name: 'ECDSA', namedCurve: 'P-384' }).catch(e => e.name + ': ' + e.message)`,
			"NotSupportedError: Failed to execute 'generateCertificate' on 'RTCPeerConnection': The 1st argument provided is an AlgorithmIdentifier with a supported algorithm name, but the parameters are not supported."},
		// the certificate in the statistics is a real one, for "WebRTC"
		{`(async () => { const pc = new RTCPeerConnection(); pc.createDataChannel(''); await pc.setLocalDescription(); const st = await pc.getStats();
		   const c = [...st.values()].find(s => s.type === 'certificate'); const der = atob(c.base64Certificate);
		   const fp = Array.from(new Uint8Array(await crypto.subtle.digest('SHA-256', Uint8Array.from(der, (ch) => ch.charCodeAt(0)))), (b) => b.toString(16).padStart(2, '0').toUpperCase()).join(':');
		   return [fp === c.fingerprint, pc.localDescription.sdp.includes(fp), der.includes('WebRTC'), c.id === 'CF' + fp].join(); })()`, "true,true,true,true"},
		{`new RTCPeerConnection().setRemoteDescription({ type: 'offer', sdp: 'garbage' }).catch(e => e.name + ': ' + e.message)`,
			"OperationError: Failed to execute 'setRemoteDescription' on 'RTCPeerConnection': Failed to parse SessionDescription. garbage Expect line: v="},
		{`new RTCPeerConnection().addIceCandidate({ candidate: 'candidate:1 1 udp 1 1.2.3.4 5 typ host', sdpMid: '0' }).catch(e => e.name + ': ' + e.message)`,
			"InvalidStateError: Failed to execute 'addIceCandidate' on 'RTCPeerConnection': The remote description was null"},
		{`new RTCPeerConnection().createAnswer().catch(e => e.name + ': ' + e.message)`,
			"InvalidStateError: Failed to execute 'createAnswer' on 'RTCPeerConnection': PeerConnection cannot create an answer in a state other than have-remote-offer or have-local-pranswer."},
		{`(async () => { const pc = new RTCPeerConnection(); const d = pc.createDataChannel('z'); const ev = []; d.onclosing = () => ev.push('closing'); d.onclose = () => ev.push('close');
		   pc.close(); const s = [pc.signalingState, pc.iceConnectionState, pc.connectionState, d.readyState].join(); await new Promise((r) => setTimeout(r, 50));
		   return s + ' ' + ev.join() + ' ' + await pc.createOffer().catch(e => e.message); })()`,
			"closed,closed,closed,connecting close Failed to execute 'createOffer' on 'RTCPeerConnection': The RTCPeerConnection's signalingState is 'closed'."},
	} {
		if g := await(t, p, c[0]); g != c[1] {
			t.Errorf("%s\n got %q\nwant %q", strings.TrimSpace(c[0]), g, c[1])
		}
	}
}

// TestMediaStreams checks media streams, canvas capture, MediaRecorder and
// capture permissions against Chrome 158 on a machine with nothing to
// capture from.
func TestMediaStreams(t *testing.T) {
	p := fingerprintPage(t, Options{UserAgent: chromeMacUA})
	expectEval(t, p, [][2]string{
		{`Object.getOwnPropertyNames(MediaStreamTrack.prototype).join()`, "kind,id,label,enabled,muted,onmute,onunmute,readyState,onended,stats,contentHint,applyConstraints,clone,getCapabilities,getConstraints,getSettings,stop,oncapturehandlechange,getCaptureHandle,constructor"},
		{`(() => { const s = new MediaStream(); return [/^[0-9a-f-]{36}$/.test(s.id), s.active, s.getTracks().length, webkitMediaStream === MediaStream].join(); })()`, "true,false,0,true"},
		{`(() => { try { new MediaStream([1]); } catch (e) { return e.message; } })()`, "Failed to construct 'MediaStream': Failed to convert value to 'MediaStreamTrack'."},
		{`(() => { try { new MediaStream(5); } catch (e) { return e.message; } })()`, "Failed to construct 'MediaStream': Overload resolution failed."},
		{`(() => { try { new MediaStreamTrack(); } catch (e) { return e.message; } })()`, "Failed to construct 'MediaStreamTrack': Illegal constructor"},
		{`(() => { const cv = document.createElement('canvas'); const s = cv.captureStream(25); const t = s.getVideoTracks()[0]; const g = t.getSettings();
		   return [s.active, t.constructor.name, t.kind, t.label.length, t.label === g.deviceId, t.readyState, t.canvas === cv, g.aspectRatio, g.frameRate, g.width, g.height, g.resizeMode, JSON.stringify(t.getCapabilities().width)].join(); })()`,
			`true,CanvasCaptureMediaStreamTrack,video,88,true,live,true,2,25,300,150,none,{"max":300,"min":1}`},
		{`(() => { try { document.createElement('canvas').captureStream(-1); } catch (e) { return e.name + ': ' + e.message; } })()`, "NotSupportedError: Failed to execute 'captureStream' on 'HTMLCanvasElement': Given frame rate is not supported."},
		{`(() => { const t = document.createElement('canvas').captureStream().getVideoTracks()[0]; const s = new MediaStream([t]); t.stop(); return [t.readyState, s.active, t.clone().constructor.name].join(); })()`, "ended,false,CanvasCaptureMediaStreamTrack"},
		{`['video/webm', 'video/webm;codecs=vp8,opus', 'video/mp4;codecs=avc1.42E01E', 'video/mp4;codecs=h264', 'video/mp4;codecs=mp4a.40.2', 'audio/webm;codecs=opus', 'audio/ogg', 'VIDEO/WEBM', ''].map(t => MediaRecorder.isTypeSupported(t)).join()`,
			"true,true,true,false,false,true,false,true,true"},
		{`(() => { const r = new MediaRecorder(new MediaStream()); try { r.start(); } catch (e) { return [r.state, JSON.stringify(r.mimeType), r.videoBitsPerSecond, r.audioBitsPerSecond, e.name, e.message].join('|'); } })()`,
			`inactive|""|2500000|128000|NotSupportedError|Failed to execute 'start' on 'MediaRecorder': The MediaRecorder cannot start becausethere are no audio or video tracks available.`},
		{`(() => { try { new MediaRecorder(new MediaStream(), { mimeType: 'video/foo' }); } catch (e) { return e.name + ': ' + e.message; } })()`, "NotSupportedError: Failed to construct 'MediaRecorder': Failed to initialize native MediaRecorder the type provided (video/foo) is not supported."},
		{`(() => { const e = new OverconstrainedError('width', 'msg'); return [e.name, e.message, e.constraint, e instanceof DOMException].join(); })()`, "OverconstrainedError,msg,width,true"},
		{`(() => { const v = document.createElement('video'), s = new MediaStream(); v.srcObject = s; return v.srcObject === s; })()`, "true"},
	})
	for _, c := range [][2]string{
		{`(async () => { const r = new MediaRecorder(document.createElement('canvas').captureStream()); const ev = [];
		   for (const t of ['start', 'stop', 'dataavailable', 'pause', 'resume']) r.addEventListener(t, (e) => ev.push(t + (e.data ? ':' + e.data.type : '')));
		   r.start(); const m0 = r.mimeType; r.pause(); r.resume(); await new Promise((ok) => setTimeout(ok, 100)); r.stop(); await new Promise((ok) => setTimeout(ok, 50));
		   return [JSON.stringify(m0), ev.join(' '), r.state].join(); })()`,
			`"",pause resume start dataavailable:video/webm;codecs=vp8 stop,inactive`},
		{`(async () => { const s = await new ImageCapture(document.createElement('canvas').captureStream().getVideoTracks()[0]).getPhotoSettings(); return JSON.stringify(s); })()`, `{"imageHeight":0,"imageWidth":0}`},
		{`(async () => { const ac = new AudioContext(); const d = ac.createMediaStreamDestination(); const t = d.stream.getAudioTracks()[0];
		   return [t.label, d.numberOfInputs, d.numberOfOutputs, ac.createMediaStreamSource(d.stream).mediaStream === d.stream].join(); })()`, "MediaStreamAudioDestinationNode,1,0,true"},
		// no devices attached, as Chrome on a machine without any lists
		// them: capture finds none and the permissions stay "prompt".
		// PermissionStatus reports Chrome's internal names.
		{`navigator.mediaDevices.enumerateDevices().then(d => JSON.stringify(d))`, "[]"},
		{`Promise.all([{ video: true }, { audio: true }, { audio: true, video: true }, { video: { deviceId: { exact: 'abc' } } }].map(c => navigator.mediaDevices.getUserMedia(c).catch(e => e.name + ': ' + e.message))).then(l => l.join('|'))`,
			"NotFoundError: Requested device not found|NotFoundError: Requested device not found|NotFoundError: Requested device not found|NotFoundError: Requested device not found"},
		{`new Promise(r => navigator.webkitGetUserMedia({ video: true }, () => r('ok'), e => r(e.name + ': ' + e.message)))`, "NotFoundError: Requested device not found"},
		{`Promise.all(['camera', 'microphone', 'clipboard-write', 'accelerometer'].map(n => navigator.permissions.query({ name: n }))).then(l => l.map(s => s.name + '=' + s.state).join())`,
			"video_capture=prompt,audio_capture=prompt,clipboard_write=granted,sensors=granted"},
		{`navigator.permissions.query({ name: 'push' }).catch(e => e.name + ': ' + e.message)`, "NotSupportedError: Failed to execute 'query' on 'Permissions': Push Permission without userVisibleOnly:true isn't supported yet."},
		{`navigator.permissions.query({ name: 'bluetooth' }).catch(e => e.message)`, "Failed to execute 'query' on 'Permissions': Failed to read the 'name' property from 'PermissionDescriptor': The provided value 'bluetooth' is not a valid enum value of type PermissionName."},
	} {
		if g := await(t, p, c[0]); g != c[1] {
			t.Errorf("%s\n got %q\nwant %q", strings.TrimSpace(c[0]), g, c[1])
		}
	}
}

// TestMediaDevicesInsecure checks that an insecure page has no media
// devices API, as in Chrome: MediaDevices, MediaDeviceInfo and the
// getUserMedia methods are secure-context only, InputDeviceInfo is not.
func TestMediaDevicesInsecure(t *testing.T) {
	b := New(Options{Transport: &swSite{scripts: map[string]string{}}})
	defer b.Close()
	p := b.NewPage()
	swNavigate(t, p, "http://insecure.test/")
	if got, want := eval(t, p, `[isSecureContext, typeof navigator.mediaDevices, 'mediaDevices' in navigator, typeof MediaDevices, typeof InputDeviceInfo, typeof MediaDeviceInfo, typeof navigator.getUserMedia, typeof navigator.webkitGetUserMedia].join()`),
		"false,undefined,false,undefined,function,undefined,undefined,undefined"; got != want {
		t.Errorf("insecure context:\n got %s\nwant %s", got, want)
	}
}
