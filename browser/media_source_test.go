package browser

import (
	"bytes"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/adrianliechti/scout/internal/codec/mp4"
)

// msePage loads a page with a video and the helpers of the tests: get
// fetches a test file, append appends to a SourceBuffer and waits for its
// updateend, open attaches a new MediaSource and waits for sourceopen.
func msePage(t *testing.T, p *Page, base string) {
	t.Helper()
	loadHTML(t, p, mediaLog+`<video id=v></video><script>
const base = '`+base+`/';
window.get = u => fetch(base + u).then(r => r.arrayBuffer());
window.append = (sb, buf) => new Promise((res, rej) => {
  sb.addEventListener('updateend', res, {once: true});
  sb.addEventListener('error', () => rej(new Error('append error')), {once: true});
  sb.appendBuffer(buf);
});
window.open = () => new Promise(res => {
  window.ms = new MediaSource();
  ms.addEventListener('sourceopen', res, {once: true});
  v.src = URL.createObjectURL(ms);
});
window.avc = 'video/mp4; codecs="avc1.4d400a"';
window.aac = 'audio/mp4; codecs="mp4a.40.2"';
window.ranges = r => Array.from({length: r.length}, (_, i) => r.start(i).toFixed(2) + '-' + r.end(i).toFixed(2)).join(' ');
window.done = 'pending';
window.run = f => f().then(() => done = 'ok', e => done = 'ERR ' + e.message);
</script>`)
}

func TestMSEPlay(t *testing.T) {
	ms := newMediaServer(t)
	p := newMediaPage(t)
	msePage(t, p, ms.URL)
	eval(t, p, `run(async () => {
  await open();
  window.vb = ms.addSourceBuffer(avc);
  window.ab = ms.addSourceBuffer(aac);
  await append(vb, await get('dash/v-init.m4s'));
  await append(ab, await get('dash/a-init.m4s'));
  for (const i of [1, 2, 3]) {
    await append(vb, await get('dash/v-' + i + '.m4s'));
    await append(ab, await get('dash/a-' + i + '.m4s'));
  }
  ms.endOfStream();
}); 0`)
	waitFor(t, p, `done`, "ok")
	waitFor(t, p, `log.includes('v:canplaythrough')`, "true")
	for expr, want := range map[string]string{
		`log.filter(e => e.startsWith('v:')).join()`: "v:loadstart,v:durationchange,v:resize,v:loadedmetadata,v:loadeddata,v:canplay,v:durationchange,v:canplaythrough",
		`[ms.readyState, ms.duration, v.duration, ms.sourceBuffers.length, ms.activeSourceBuffers.length, ms.sourceBuffers[1] === ab].join()`:                                                           "ended,1,1,2,2,true",
		`[ranges(v.buffered), ranges(vb.buffered), ranges(ab.buffered), ranges(v.seekable)].join()`:                                                                                                     "0.00-1.00,0.00-1.00,0.00-1.00,0.00-1.00",
		`[v.videoWidth, v.videoHeight, v.readyState, v.currentSrc.startsWith('blob:')].join()`:                                                                                                          "64,48,4,true",
		`[MediaSource.isTypeSupported(avc), MediaSource.isTypeSupported('video/ogg; codecs="theora"'), MediaSource.isTypeSupported('video/mp4; codecs="avc1.4d401f"; width=1920; height=1080')].join()`: "true,false,true",
	} {
		if got := eval(t, p, expr); got != want {
			t.Errorf("%s = %q, want %q", expr, got, want)
		}
	}
	eval(t, p, `log = []; v.play(); 0`)
	waitFor(t, p, `log.includes('v:ended')`, "true")
	if got := eval(t, p, `[v.currentTime, v.paused, log.join()].join()`); got != "1,true,v:play,v:playing,v:pause,v:ended" {
		t.Errorf("played: %s", got)
	}
}

// Playback waits where the data runs out, and goes on when more comes.
func TestMSEStall(t *testing.T) {
	ms := newMediaServer(t)
	p := newMediaPage(t)
	msePage(t, p, ms.URL)
	eval(t, p, `run(async () => {
  await open();
  window.vb = ms.addSourceBuffer(avc);
  await append(vb, await get('dash/v-init.m4s'));
  await append(vb, await get('dash/v-1.m4s'));
}); 0`)
	waitFor(t, p, `done`, "ok")
	waitFor(t, p, `v.readyState`, "3") // (0.4 s: not enough to play through)
	eval(t, p, `log = []; v.play(); 0`)
	waitFor(t, p, `log.includes('v:waiting')`, "true")
	if got := eval(t, p, `[v.paused, v.readyState, v.currentTime, ranges(v.buffered)].join()`); got != "false,2,0.4,0.00-0.40" {
		t.Errorf("stalled: %s", got)
	}
	time.Sleep(100 * time.Millisecond)
	if got := eval(t, p, `Math.abs(v.currentTime - 0.4) < 0.02`); got != "true" {
		t.Errorf("the clock ran on without data: %s", eval(t, p, `v.currentTime`))
	}
	eval(t, p, `log = []; done = 'pending'; run(async () => {
  await append(vb, await get('dash/v-2.m4s'));
  await append(vb, await get('dash/v-3.m4s'));
  ms.endOfStream();
}); 0`)
	waitFor(t, p, `log.includes('v:ended')`, "true")
	if got := eval(t, p, `log.filter(e => e.startsWith('v:')).join()`); !strings.HasPrefix(got, "v:canplay,v:playing") {
		t.Errorf("resumed: %s", got)
	}
}

// A seek to a position not buffered completes once it is.
func TestMSESeek(t *testing.T) {
	ms := newMediaServer(t)
	p := newMediaPage(t)
	msePage(t, p, ms.URL)
	eval(t, p, `run(async () => {
  await open();
  window.vb = ms.addSourceBuffer(avc);
  await append(vb, await get('dash/v-init.m4s'));
  await append(vb, await get('dash/v-1.m4s'));
}); 0`)
	waitFor(t, p, `done`, "ok")
	waitFor(t, p, `v.readyState >= 2`, "true")
	eval(t, p, `log = []; v.currentTime = 0.9; 0`)
	time.Sleep(100 * time.Millisecond)
	if got := eval(t, p, `[v.seeking, v.readyState, log.join()].join()`); got != "true,1,v:seeking" {
		t.Errorf("seeking: %s", got)
	}
	eval(t, p, `done = 'pending'; run(async () => { await append(vb, await get('dash/v-3.m4s')); }); 0`)
	waitFor(t, p, `log.includes('v:seeked')`, "true")
	if got := eval(t, p, `[v.seeking, v.currentTime, ranges(v.buffered)].join()`); got != "false,0.9,0.00-0.40 0.80-1.00" {
		t.Errorf("seeked: %s", got)
	}
}

func TestMSERemoveAndOffsets(t *testing.T) {
	ms := newMediaServer(t)
	p := newMediaPage(t)
	msePage(t, p, ms.URL)
	eval(t, p, `run(async () => {
  await open();
  window.vb = ms.addSourceBuffer(avc);
  await append(vb, await get('dash/v-init.m4s'));
  for (const i of [1, 2, 3]) await append(vb, await get('dash/v-' + i + '.m4s'));
  // remove: the frames in the range, and those that depend on them
  await new Promise(res => { vb.addEventListener('updateend', res, {once: true}); vb.remove(0, 0.5); });
  window.afterRemove = ranges(vb.buffered);
  // a timestamp offset: the segment plays later
  vb.timestampOffset = 10;
  await append(vb, await get('dash/v-1.m4s'));
  window.afterOffset = ranges(vb.buffered);
  // sequence mode: segments follow each other whatever their times
  vb.mode = 'sequence';
  await append(vb, await get('dash/v-3.m4s'));
  window.afterSequence = ranges(vb.buffered);
}); 0`)
	waitFor(t, p, `done`, "ok")
	if got := eval(t, p, `[afterRemove, afterOffset, afterSequence].join()`); got != "0.80-1.00,0.80-1.00 10.00-10.40,0.80-1.00 10.00-10.60" {
		t.Errorf("ranges: %s", got)
	}
}

func TestMSEMuxed(t *testing.T) {
	ms := newMediaServer(t)
	p := newMediaPage(t)
	msePage(t, p, ms.URL)
	eval(t, p, `run(async () => {
  await open();
  window.sb = ms.addSourceBuffer('video/mp4; codecs="avc1.4d400a,mp4a.40.2"');
  const b = new Uint8Array(await get('frag.mp4'));
  for (let i = 0; i < b.length; i += 3000) await append(sb, b.subarray(i, i + 3000));
  ms.endOfStream();
}); 0`)
	waitFor(t, p, `done`, "ok")
	// (no edit lists: the video starts at 0.08 s, the audio at 0)
	// (ended: the range reaches the end of the longest track; 0 isn't
	// buffered, players jump the gap)
	if got := eval(t, p, `[ranges(sb.buffered), ms.duration, v.readyState].join()`); got != "0.08-1.08,1.08,1" {
		t.Errorf("muxed: %s", got)
	}
}

func TestMSEErrors(t *testing.T) {
	ms := newMediaServer(t)
	p := newMediaPage(t)
	msePage(t, p, ms.URL)
	eval(t, p, `run(async () => {
  const caught = f => { try { f(); return 'no error'; } catch (e) { return e.name; } };
  const m = new MediaSource();
  window.whenClosed = caught(() => m.addSourceBuffer(avc)) + ' ' + caught(() => m.duration = 5);
  await open();
  window.unsupported = caught(() => ms.addSourceBuffer('video/ogg; codecs="theora"')) + ' ' + caught(() => ms.addSourceBuffer(''));
  window.vb = ms.addSourceBuffer(avc);
  window.args = caught(() => ms.duration = -1) + ' ' + caught(() => vb.remove(0, 1)) + ' ' + caught(() => vb.appendBuffer('x'));
  vb.appendBuffer(await get('dash/v-init.m4s'));
  window.busy = caught(() => vb.appendBuffer(new Uint8Array(1))) + ' ' + caught(() => vb.timestampOffset = 1);
  await new Promise(res => vb.addEventListener('updateend', res, {once: true}));
  // garbage: an append error, and a decode error
  window.events = [];
  for (const t of ['error', 'updateend']) vb.addEventListener(t, () => events.push(t));
  vb.appendBuffer(new Uint8Array([0, 0, 0, 4, 109, 111, 111, 102]));
  await new Promise(res => setTimeout(res, 50));
}); 0`)
	waitFor(t, p, `done`, "ok")
	for expr, want := range map[string]string{
		`whenClosed`:  "InvalidStateError InvalidStateError",
		`unsupported`: "NotSupportedError TypeError",
		`args`:        "TypeError TypeError TypeError",
		`busy`:        "InvalidStateError InvalidStateError",
		`[events.join(), ms.readyState, v.error && v.error.code].join()`: "error,updateend,ended,3",
	} {
		if got := eval(t, p, expr); got != want {
			t.Errorf("%s = %q, want %q", expr, got, want)
		}
	}
	// without players, there are no media sources
	_, q := newTestPage(t)
	loadHTML(t, q, `<p>`)
	if got := eval(t, q, `typeof MediaSource + typeof SourceBuffer`); got != "undefinedundefined" {
		t.Errorf("MediaSource without players: %s", got)
	}
}

// A host plays a media source's frames: it gets those appended, and the
// format of those after a new initialization segment.
func TestMSEHost(t *testing.T) {
	ms := newMediaServer(t)
	b := New(Options{Video: &VideoPlayer{Types: []MediaType{{"video/mp4", []string{"avc1"}}}},
		Audio: &AudioPlayer{Types: []MediaType{{"audio/mp4", []string{"mp4a.40.2"}}}}})
	t.Cleanup(b.Close)
	p := b.NewPage()
	host := newFakeHost()
	p.SetMediaHost(host)
	msePage(t, p, ms.URL)
	eval(t, p, `run(async () => {
  window.heaac = MediaSource.isTypeSupported('audio/mp4; codecs="mp4a.40.5"'); // (not the players')
  await open();
  window.vb = ms.addSourceBuffer(avc);
  window.ab = ms.addSourceBuffer(aac);
  await append(vb, await get('dash/v-init.m4s'));
  await append(ab, await get('dash/a-init.m4s'));
  await append(vb, await get('dash/v-1.m4s'));
  await append(vb, await get('dash/v-init.m4s')); // (another quality)
  for (const i of [2, 3]) await append(vb, await get('dash/v-' + i + '.m4s'));
  for (const i of [1, 2, 3]) await append(ab, await get('dash/a-' + i + '.m4s'));
  ms.endOfStream();
}); 0`)
	waitFor(t, p, `done`, "ok")
	if got := eval(t, p, `heaac`); got != "false" {
		t.Errorf("isTypeSupported of a codec the browser doesn't play: %s", got)
	}
	data, _ := os.ReadFile("../internal/codec/mp4/testdata/av.mp4")
	movie, err := mp4.Open(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	id, tracks, samples, _, _, _ := host.player()
	for (len(samples) < 2 || len(samples[0]) < 25 || len(samples[1]) < 22) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
		id, tracks, samples, _, _, _ = host.player()
	}
	if len(tracks) != 2 || tracks[0].Codec != "avc1.4d400a" || tracks[1].Codec != "mp4a.40.2" {
		t.Fatalf("player %d: %+v", id, tracks)
	}
	for k, tr := range movie.Tracks {
		want := tr.Samples
		if k == 1 {
			want = want[1:] // (the encoder's priming, before 0: out of the append window)
		}
		if len(samples[k]) != len(want) {
			t.Fatalf("track %d: %d frames given, want %d", k, len(samples[k]), len(want))
		}
		for i, s := range want {
			g := samples[k][i]
			if g.PTS != s.PTS || g.DTS != s.DTS || g.Sync != s.Sync || !bytes.Equal(g.Data, data[s.Offset:s.Offset+int64(s.Size)]) {
				t.Fatalf("track %d frame %d: %+v", k, i, g)
			}
		}
	}
	host.mu.Lock()
	re := host.reformat[id]
	host.mu.Unlock()
	if len(re) != 1 || re[0] != 0 {
		t.Errorf("reformats: %v", re)
	}
}

// Segmented files play as media sources the browser fills itself: a
// fragmented MP4 file, a WebM file with cues, a live WebM stream without.
func TestSegmentedFiles(t *testing.T) {
	ms := newMediaServer(t)
	for _, c := range []struct {
		file, duration string
		width          string
	}{
		// (the durations: where the longest track ends)
		{"frag.mp4", "1.08", "64"},
		{"av.webm", "1.02", "64"},
		{"live.webm", "1.03", "64"},
	} {
		t.Run(c.file, func(t *testing.T) {
			p, host := newHostPage(t)
			loadHTML(t, p, mediaLog+`<video id=v src="`+ms.URL+`/`+c.file+`"></video>`)
			waitFor(t, p, `log.includes('v:canplaythrough')`, "true")
			waitFor(t, p, `v.duration < 2`, "true") // (read to the end)
			if got := eval(t, p, `[v.duration.toFixed(2).replace(/\.?0+$/, ''), v.videoWidth, v.error, ranges(v.buffered).startsWith('0.0')].join()`); got != c.duration+","+c.width+",,true" {
				t.Errorf("metadata: %s", got)
			}
			eval(t, p, `log = []; v.play(); 0`)
			waitFor(t, p, `log.includes('v:ended')`, "true")
			_, tracks, samples, _, _, _ := host.player()
			if len(tracks) != 2 || len(samples[0]) < 20 || len(samples[1]) < 20 {
				t.Errorf("host: %+v, %d and %d samples", tracks, len(samples[0]), len(samples[1]))
			}
		})
	}
}

// A seek in a segmented file reads the segment its index has for it.
func TestSegmentedSeek(t *testing.T) {
	defer func(a float64, r int64) { fileAhead, fileRead = a, r }(fileAhead, fileRead)
	fileAhead, fileRead = 0.1, 1000
	ms := newMediaServer(t)
	p := newMediaPage(t)
	loadHTML(t, p, mediaLog+`<video id=v src="`+ms.URL+`/av.webm"></video>`)
	waitFor(t, p, `log.includes('v:canplay')`, "true")
	if got := eval(t, p, `v.buffered.end(0) < 0.9`); got != "true" {
		t.Fatalf("read ahead too far: %s", eval(t, p, `ranges(v.buffered)`))
	}
	eval(t, p, `log = []; v.currentTime = 0.9; 0`)
	waitFor(t, p, `log.includes('v:seeked')`, "true")
	if got := eval(t, p, `[v.currentTime, ranges(v.buffered).split(' ').length > 1 || v.buffered.start(0) > 0.5].join()`); got != "0.9,true" {
		t.Errorf("after the seek: %s (%s)", got, eval(t, p, `ranges(v.buffered)`))
	}
}

// WebM byte streams in a SourceBuffer.
func TestMSEWebM(t *testing.T) {
	ms := newMediaServer(t)
	p, host := newHostPage(t)
	msePage(t, p, ms.URL)
	eval(t, p, `run(async () => {
  window.ok = MediaSource.isTypeSupported('video/webm; codecs="vp09.00.10.08, opus"');
  await open();
  window.sb = ms.addSourceBuffer('video/webm; codecs="vp9, opus"');
  const b = new Uint8Array(await get('av.webm'));
  for (let i = 0; i < b.length; i += 2000) await append(sb, b.subarray(i, i + 2000));
  ms.endOfStream();
}); 0`)
	waitFor(t, p, `done`, "ok")
	if got := eval(t, p, `[ok, ranges(sb.buffered), ms.duration, v.videoWidth].join()`); got != "true,0.00-1.02,1.021,64" {
		t.Errorf("webm: %s", got)
	}
	eval(t, p, `log = []; v.play(); 0`)
	waitFor(t, p, `log.includes('v:ended')`, "true")
	_, tracks, samples, _, _, _ := host.player()
	if len(tracks) != 2 || !strings.HasPrefix(tracks[0].Codec, "vp09.") || tracks[0].ConfigBox != "vpcC" || tracks[1].Codec != "opus" ||
		len(samples[0]) != 25 || len(samples[1]) < 50 {
		t.Errorf("host: %+v, %d and %d samples", tracks, len(samples[0]), len(samples[1]))
	}
}

// MP3 files play through the file source: their duration from their Xing
// header or bitrate, their seeks at estimated offsets.
func TestMP3Files(t *testing.T) {
	ms := newMediaServer(t)
	for _, file := range []string{"cbr.mp3", "vbr.mp3", "mpeg2.mp3"} {
		t.Run(file, func(t *testing.T) {
			p, host := newHostPage(t)
			loadHTML(t, p, mediaLog+`<audio id=a src="`+ms.URL+`/`+file+`"></audio>`)
			waitFor(t, p, `log.includes('a:canplaythrough')`, "true")
			if got := eval(t, p, `[a.duration > 2 && a.duration < 2.1, a.error, a.canPlayType('audio/mpeg')].join()`); got != "true,,probably" {
				t.Errorf("metadata: %s (%s)", got, eval(t, p, `a.duration`))
			}
			eval(t, p, `log = []; a.currentTime = 1; 0`)
			waitFor(t, p, `log.includes('a:seeked')`, "true")
			eval(t, p, `a.play(); 0`)
			waitFor(t, p, `log.includes('a:ended')`, "true")
			_, tracks, samples, _, _, _ := host.player()
			if len(tracks) != 1 || tracks[0].Codec != "mp3" || tracks[0].ObjectType != 0x6B || len(samples[0]) < 20 {
				t.Errorf("host: %+v, %d samples", tracks, len(samples[0]))
			}
		})
	}
}
