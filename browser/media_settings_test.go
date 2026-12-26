package browser

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

type settingsInput struct {
	allow  func(context.Context) bool
	opened atomic.Int32
}

func (d *settingsInput) Allow(ctx context.Context, _ string, _, _ bool) bool {
	return d.allow(ctx)
}

func (d *settingsInput) Capture(ctx context.Context, kind string, emit func(MediaTrack, MediaSample)) error {
	d.opened.Add(1)
	emit(MediaTrack{Kind: kind, Timescale: 48000, Channels: 1}, MediaSample{Duration: 960})
	<-ctx.Done()
	return ctx.Err()
}

func TestMediaSettings(t *testing.T) {
	var settings MediaSettings
	input := &settingsInput{allow: func(context.Context) bool { return true }}
	p := fingerprintPage(t, Options{MediaSettings: &settings, WebRTC: true, MediaCapture: input, Audio: ChromeAudio, Video: ChromeVideo})
	const probe = `(async () => {
		const md = navigator.mediaDevices;
		const pc = new RTCPeerConnection();
		pc.addTransceiver('audio');
		const gathered = new Promise(resolve => pc.onicecandidate = e => { if (!e.candidate) resolve() });
		await pc.setLocalDescription();
		await gathered;
		const network = pc.localDescription.sdp.includes('a=candidate:');
		pc.close();
		const devices = await md.enumerateDevices();
		let result;
		try {
			window.stream = await md.getUserMedia({audio:true});
			result = stream.getAudioTracks()[0].readyState;
		} catch (e) { result = e.name; }
		return [network, devices.length, result].join();
	})()`
	check := func(want string) {
		t.Helper()
		if got := await(t, p, probe); got != want {
			t.Fatalf("network, devices, capture = %q, want %q", got, want)
		}
		if eval(t, p, `!!document.createElement('audio').canPlayType('audio/mpeg') &&
			!!document.createElement('video').canPlayType('video/mp4')`) != "true" {
			t.Fatal("ordinary playback disabled")
		}
	}
	reload := func() {
		t.Helper()
		if err := p.Navigate(t.Context(), p.URL()); err != nil {
			t.Fatal(err)
		}
	}
	check("false,0,NotFoundError")
	settings.Set(true, false)
	check("false,0,NotFoundError") // enabling requires a new document
	reload()
	check("true,0,NotFoundError")
	settings.Set(true, true)
	reload()
	check("true,2,live")
	settings.Set(true, true) // unrelated save
	settings.Set(false, true)
	if got := eval(t, p, `stream.active`); got != "true" {
		t.Fatal("disabling WebRTC stopped capture")
	}
	reload()
	check("false,2,live")
	eval(t, p, `window.ended = new Promise(resolve => stream.getTracks()[0].onended = () => resolve('ended'))`)
	settings.Set(false, false)
	settings.Set(false, true)
	if got := await(t, p, `window.ended`); got != "ended" {
		t.Fatalf("active track after revocation: %s", got)
	}
	check("false,0,NotFoundError")
	if n := input.opened.Load(); n != 2 {
		t.Fatalf("opened microphone %d times, want 2", n)
	}
}

func TestMediaSettingsPendingPermission(t *testing.T) {
	var settings MediaSettings
	settings.Set(false, true)
	prompt := make(chan struct{})
	input := &settingsInput{allow: func(ctx context.Context) bool {
		close(prompt)
		<-ctx.Done()
		return true // a late approval cannot override the user's setting
	}}
	p := fingerprintPage(t, Options{MediaSettings: &settings, MediaCapture: input})
	eval(t, p, `window.result = navigator.mediaDevices.getUserMedia({audio:true}).then(() => 'success', e => e.name)`)
	select {
	case <-prompt:
	case <-time.After(3 * time.Second):
		t.Fatal("no permission prompt")
	}
	settings.Set(false, false)
	if got := await(t, p, "window.result"); got != "NotFoundError" || input.opened.Load() != 0 {
		t.Fatalf("late approval = %s, devices opened = %d", got, input.opened.Load())
	}
}

type delayedDeviceList struct {
	settingsInput
	listing chan struct{}
}

func (d *delayedDeviceList) Devices(ctx context.Context, _ string) ([]CaptureDevice, error) {
	if d.opened.Load() > 0 {
		// The device was selected earlier. Enumeration is still in the OS
		// when the user disables capture, and returns a name after that.
		close(d.listing)
		<-ctx.Done()
	}
	return []CaptureDevice{{ID: "device", Label: "Private mic"}}, nil
}

func (d *delayedDeviceList) CaptureDevice(ctx context.Context, kind, _ string, sink CaptureSink) error {
	return d.Capture(ctx, kind, sink.Frame)
}

func TestMediaSettingsPendingEnumeration(t *testing.T) {
	var settings MediaSettings
	settings.Set(false, true)
	d := &delayedDeviceList{listing: make(chan struct{})}
	d.allow = func(context.Context) bool { return true }
	p := fingerprintPage(t, Options{MediaSettings: &settings, MediaCapture: d})
	if got := await(t, p, `navigator.mediaDevices.getUserMedia({audio:true}).then(s => s.getTracks()[0].label)`); got != "Private mic" {
		t.Fatal(got)
	}
	eval(t, p, `window.pending = navigator.mediaDevices.enumerateDevices()`)
	select {
	case <-d.listing:
	case <-time.After(3 * time.Second):
		t.Fatal("device enumeration did not start")
	}
	settings.Set(false, false)
	if got := await(t, p, `pending.then(devices => devices.length)`); got != "0" {
		t.Fatalf("device list after revocation = %s", got)
	}
}

func TestMediaSettingsRevokeWebRTC(t *testing.T) {
	var settings MediaSettings
	settings.Set(true, true)
	p := fingerprintPage(t, Options{MediaSettings: &settings, WebRTC: true})
	got := await(t, p, `(async () => {
		window.pc = new RTCPeerConnection();
		pc.addTransceiver('audio');
		window.failed = new Promise(resolve => pc.oniceconnectionstatechange = () => resolve(pc.iceConnectionState));
		const gathered = new Promise(resolve => pc.onicecandidate = e => { if (!e.candidate) resolve() });
		await pc.setLocalDescription();
		await gathered;
		return pc.localDescription.sdp.includes('a=candidate:');
	})()`)
	if got != "true" {
		t.Fatalf("no ICE candidate: %s", got)
	}
	settings.Set(true, false)
	settings.Set(false, false)
	settings.Set(true, false)
	if got := await(t, p, "window.failed"); got != "failed" {
		t.Fatalf("ICE state after revocation = %s", got)
	}
	got = await(t, p, `(async () => {
		pc.close();
		const next = new RTCPeerConnection();
		next.addTransceiver('audio');
		try { await next.setLocalDescription(); return 'opened'; }
		catch (e) { return e.name; } finally { next.close(); }
	})()`)
	if got != "NotAllowedError" {
		t.Fatalf("old document reopened transport: %s", got)
	}
}
