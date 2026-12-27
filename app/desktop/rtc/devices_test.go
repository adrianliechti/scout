package rtc

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/adrianliechti/scout/browser"
)

type inputPicker struct {
	syntheticCapture
	mu     sync.Mutex
	opened []string
	asked  []string
	closed int
}

func (p *inputPicker) Allow(_ context.Context, _ string, audio, video bool) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if audio {
		p.asked = append(p.asked, "audio")
	}
	if video {
		p.asked = append(p.asked, "video")
	}
	return true
}

func (p *inputPicker) Devices(_ context.Context, kind string) ([]browser.CaptureDevice, error) {
	if kind == "video" {
		return []browser.CaptureDevice{{ID: "native-a", Label: "Camera"}, {ID: "native-b", Label: "Camera"}}, nil
	}
	return []browser.CaptureDevice{{ID: "native-a", Label: "USB Mic"}, {ID: "native-b", Label: "headset"}}, nil
}

func (p *inputPicker) CaptureDevice(ctx context.Context, kind, id string, sink browser.CaptureSink) error {
	p.mu.Lock()
	p.opened = append(p.opened, kind+"/"+id)
	p.mu.Unlock()
	defer func() { p.mu.Lock(); p.closed++; p.mu.Unlock() }()
	wave := bytes.Repeat([]byte{0, 64, 0, 192}, 480)
	return p.syntheticCapture.Capture(ctx, kind, func(track browser.MediaTrack, sample browser.MediaSample) {
		if kind == "audio" {
			sink.PCM(wave)
		}
		sink.Frame(track, sample)
	})
}

func TestCaptureDeviceSelection(t *testing.T) {
	input := &inputPicker{syntheticCapture: testCapture(t)}
	_, eval := rtcPage(t, browser.Options{MediaCapture: input, Audio: browser.ChromeAudio})
	eval(`(async () => {
		const check = (pass, msg) => { if (!pass) throw Error(msg); };
		const md = navigator.mediaDevices;
		const before = await md.enumerateDevices();
		check(before.length === 2 && before.every(d => !d.deviceId && !d.label), 'exposed input before permission');
		const status = await navigator.permissions.query({name:'microphone'});
		check(status.state === 'prompt','permission before capture');
		const [a,b] = await Promise.all([md.getUserMedia({audio:true}), md.getUserMedia({audio:true})]);
		const [mic] = a.getTracks(), [second] = b.getTracks();
		check(status.state === 'granted' && (await navigator.permissions.query({name:'camera'})).state === 'prompt','independent grants');
		const list = await md.enumerateDevices();
		check(list.length === 3 && list[2].kind === 'videoinput' && !list[2].label && !list[2].deviceId,'exposed cameras');
		check(list[0].label==='headset' && list[1].label==='USB Mic' && list[0].deviceId !== list[1].deviceId,'missing mic names');
		check(list[1].deviceId==='default' && mic.label===list[1].label && mic.getSettings().deviceId===list[1].deviceId && mic.id!==second.id,'default input');
		mic.stop();
		check(second.readyState === 'live','shared track stopped');
		const pick = (await md.getUserMedia({audio:{deviceId:{exact:['missing',list[0].deviceId]}},video:true})).getTracks();
		const [headset,cam]=pick;
		check(headset.label === 'headset' && headset.getSettings().deviceId === list[0].deviceId,'mic selection');
		const all=await md.enumerateDevices();
		check(all.length===4 && all[2].label==='Camera' && all[3].label==='Camera' && cam.getSettings().deviceId===all[2].deviceId,'camera names');
		check(all.every(d=>d.deviceId && !d.deviceId.includes('native')) && new Set(all.map(d=>d.deviceId)).size===4,'identifiers');
		const other=await md.getUserMedia({video:{deviceId:all[3].deviceId},audio:{deviceId:{ideal:'missing'}}});
		check(other.getVideoTracks()[0].getSettings().deviceId===all[3].deviceId && other.getAudioTracks()[0].label==='USB Mic','ideal selection');
		for (const request of [() => md.getUserMedia({audio:{deviceId:{exact:'unknown'}}}),
			() => headset.applyConstraints({deviceId:{exact:list[1].deviceId}})]) {
			let error;
			try { await request(); } catch (e) {error=e;}
			check(error?.name==='OverconstrainedError' && error.constraint==='deviceId','wrong constraint error '+error);
		}
		const context = new AudioContext({sampleRate:48000});
		const source = context.createMediaStreamSource(b), meter = context.createAnalyser();
		source.connect(meter);
		await context.resume();
		await new Promise(resolve=>setTimeout(resolve,120));
		const values = new Uint8Array(meter.frequencyBinCount);
		const floats = new Float32Array(values.length);
		meter.getByteTimeDomainData(values);
		meter.getFloatTimeDomainData(floats);
		check(Math.max(...values)===192 && Math.min(...values)===64 && Math.max(...floats)===.5 && Math.min(...floats)===-.5,'mic waveform');
		second.enabled=false;
		meter.getByteTimeDomainData(values);
		check(values.every(v=>v===128),'muted mic data');
		second.enabled=true;
		source.disconnect();
		meter.getFloatTimeDomainData(floats);
		check(floats.every(v=>v===0),'disconnected mic data');
		await context.close();
		for(const track of [second,...pick,...other.getTracks()]) track.stop();
		window.result='done';
	})().catch(e=>window.result=String(e))`)
	deadline := time.Now().Add(10 * time.Second)
	done := false
	for time.Now().Before(deadline) {
		result, ok := eval("window.result").AsString()
		if ok && result != "done" {
			t.Fatal(result)
		}
		input.mu.Lock()
		closed := input.closed
		input.mu.Unlock()
		if ok && closed >= 4 {
			done = true
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	input.mu.Lock()
	defer input.mu.Unlock()
	slices.Sort(input.opened)
	if !done || !slices.Equal(input.asked, []string{"audio", "video"}) || !slices.Equal(input.opened, []string{"audio/native-a", "audio/native-b", "video/native-a", "video/native-b"}) || input.closed != 4 {
		t.Fatalf("asked %v opened %v closed %d", input.asked, input.opened, input.closed)
	}
}

// Grants end on navigation. A saved input preference still works for the
// same site in the same browser, but cannot be correlated across origins.
func TestCaptureDeviceOrigins(t *testing.T) {
	input := &inputPicker{syntheticCapture: testCapture(t)}
	p, eval := rtcPage(t, browser.Options{MediaCapture: input})
	first := p.URL()
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<!doctype html><title>Other</title>"))
	}))
	defer other.Close()
	cameraID := func() string {
		t.Helper()
		eval(`(async () => {
			const md=navigator.mediaDevices;
			if ((await md.enumerateDevices()).some(d=>d.label || d.deviceId)) throw Error('inherited permission');
			const stream=await md.getUserMedia({video:true});
			const track=stream.getVideoTracks()[0];
			window.cameraID=track.getSettings().deviceId;
			track.stop();
		})().catch(e=>window.failure=String(e))`)
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if message, ok := eval("window.failure").AsString(); ok {
				t.Fatal(message)
			}
			if id, ok := eval("window.cameraID").AsString(); ok && id != "" {
				return id
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("missing camera ID")
		return ""
	}
	id := cameraID()
	if err := p.Navigate(t.Context(), other.URL); err != nil {
		t.Fatal(err)
	}
	if cameraID() == id {
		t.Fatal("camera identifier shared across origins")
	}
	if err := p.Navigate(t.Context(), first); err != nil {
		t.Fatal(err)
	}
	if cameraID() != id {
		t.Fatal("camera identifier changed on return to the same origin")
	}
}

func TestCapturePermissionsPolicy(t *testing.T) {
	input := &inputPicker{syntheticCapture: testCapture(t)}
	p, eval := rtcPage(t, browser.Options{MediaCapture: input})
	blocked := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Permissions-Policy", "camera=(), microphone=()")
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<!doctype html><title>Blocked</title>"))
	}))
	defer blocked.Close()
	if err := p.Navigate(t.Context(), blocked.URL); err != nil {
		t.Fatal(err)
	}
	eval(`(async () => {
		const md = navigator.mediaDevices, results = [(await md.enumerateDevices()).length];
		for (const name of ['microphone', 'camera'])
			results.push((await navigator.permissions.query({name})).state);
		for (const constraints of [{audio:true}, {video:true}, {audio:true,video:true}])
			results.push(await md.getUserMedia(constraints).then(() => 'allowed', e => e.name));
		return results.join();
	})().then(v => window.result = v, e => window.result = String(e))`)
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		if got, ok := eval("window.result").AsString(); ok {
			input.mu.Lock()
			defer input.mu.Unlock()
			if got != "0,denied,denied,NotAllowedError,NotAllowedError,NotAllowedError" || len(input.asked)+len(input.opened) != 0 {
				t.Fatalf("blocked page got %q, asked %v, opened %v", got, input.asked, input.opened)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("missing permission result")
}

type unplugInput struct {
	syntheticCapture
	unplug context.Context
}

func (d unplugInput) Capture(ctx context.Context, kind string, frame func(browser.MediaTrack, browser.MediaSample)) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	unwatch := context.AfterFunc(d.unplug, cancel)
	defer unwatch()
	return d.syntheticCapture.Capture(ctx, kind, frame)
}

// Device loss ends every live clone and flushes the recorder. An explicit
// track.stop() must not fire an ended event or stop the other consumers.
func TestCaptureEnded(t *testing.T) {
	ctx, unplug := context.WithCancel(t.Context())
	defer unplug()
	_, eval := rtcPage(t, browser.Options{MediaCapture: unplugInput{testCapture(t), ctx}})
	eval(`(async () => {
		const stream = await navigator.mediaDevices.getUserMedia({audio:true});
		const [mic] = stream.getTracks(), copy = mic.clone(), stopped = mic.clone();
		const events = [];
		mic.onended = () => events.push('mic');
		copy.onended = () => events.push('copy');
		stopped.onended = () => events.push('stopped');
		stopped.stop();
		const recorder = new MediaRecorder(stream);
		let data = 0;
		recorder.ondataavailable = e => data += e.data.size;
		recorder.onstop = () => events.push('stop');
		recorder.start(60);
		window.state = () => [mic.readyState, copy.readyState, stream.active, recorder.state, events.sort(), data > 0].join();
	})().catch(e => window.problem = String(e))`)
	awaitState := func(want string) {
		t.Helper()
		var state string
		for deadline := time.Now().Add(4 * time.Second); time.Now().Before(deadline); {
			state, _ = eval("window.problem || window.state?.()").AsString()
			if state == want {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("got %q, want %q", state, want)
	}
	awaitState("live,live,true,recording,,true")
	unplug()
	awaitState("ended,ended,false,inactive,copy,mic,stop,true")
}
