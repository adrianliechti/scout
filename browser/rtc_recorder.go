package browser

import (
	"sync"

	"github.com/adrianliechti/scout/internal/codec/mp4"
	"github.com/adrianliechti/scout/internal/codec/webm"
	"github.com/adrianliechti/scout/js"
)

type rtcAudioWriter interface {
	Len() int
	Write(packet []byte, duration uint32)
	Flush(final bool) []byte
}

// Use the device encoder directly and label the data with its actual codec.
func recordingWriter(track MediaTrack, container, codec string) (rtcAudioWriter, string) {
	if track.Timescale != 48000 || track.Channels < 1 || track.Channels > 2 || codec != "" && codec != track.Codec {
		return nil, ""
	}
	switch track.Codec {
	case "opus":
		if container == "" || container == "audio/webm" {
			return &webm.OpusWriter{Channels: track.Channels}, "audio/webm;codecs=opus"
		}
		if container == "audio/mp4" {
			return &mp4.AudioWriter{Channels: track.Channels}, "audio/mp4;codecs=opus"
		}
	case "mp4a.40.2":
		if (container == "" || container == "audio/mp4") && track.ConfigBox == "esds" && len(track.Config) > 0 {
			return &mp4.AudioWriter{Channels: track.Channels, ESDescriptor: track.Config}, "audio/mp4;codecs=mp4a.40.2"
		}
	}
	return nil, ""
}

// rtcRecorder receives immutable encoded packets on the capture thread.
// Only the document thread detaches the recorder and hands chunks to JS.
type rtcRecorder struct {
	mu                   sync.Mutex
	paused, closed, full bool
	codec                string
	writer               rtcAudioWriter
	detach               func()
}

func (r *rtcRecorder) push(track MediaTrack, sample MediaSample) (overflow bool) {
	if track.Timescale != 48000 || track.Codec != r.codec || len(sample.Data) == 0 || sample.Duration == 0 {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.paused || r.full {
		return false
	}
	// Limit uncollected data even if a page never calls stop or requestData.
	if r.writer.Len()+len(sample.Data) > 16<<20 {
		r.full = true
		return true
	}
	r.writer.Write(sample.Data, sample.Duration)
	return false
}

func (r *rtcRecorder) close() {
	r.detach()
	r.mu.Lock()
	r.closed = true
	r.mu.Unlock()
}

func (c *Context) installRTCRecorder(n *js.Object, sources *js.ObjectMap[*rtcMediaRef]) {
	realm := c.realm()
	recording := make(map[*rtcRecorder]bool)
	c.onDispose = append(c.onDispose, func() {
		for r := range recording {
			r.close()
			delete(recording, r)
		}
	})
	_ = n.Set("rtcRecord", newFn(realm, "rtcRecord", func(call *js.Call) (js.Value, error) {
		handle, ok := asObj(call.Arg(0))
		overflow, callback := assertFunction(call.Arg(3))
		if !ok || !callback {
			return js.Null, nil
		}
		ref := sources.Get(handle)
		if ref == nil || ref.stopped.Load() || ref.source.kind != mp4.Audio {
			return js.Null, nil
		}
		ref.source.mu.Lock()
		format := ref.source.format
		ref.source.mu.Unlock()
		writer, mime := recordingWriter(format, call.String(1), call.String(2))
		if writer == nil {
			return js.Null, nil
		}
		r := &rtcRecorder{writer: writer, codec: format.Codec}
		recording[r] = true
		r.detach = ref.subscribe(func(track MediaTrack, sample MediaSample) {
			if r.push(track, sample) {
				c.post(func() {
					if !c.disposed && recording[r] {
						if _, err := overflow(js.Undefined); err != nil {
							c.reportException(err)
						}
					}
				})
			}
		})
		control := newFn(realm, "recorder", func(call *js.Call) (js.Value, error) {
			if !recording[r] {
				return js.Undefined, nil
			}
			action := call.String(0)
			if action == "stop" {
				delete(recording, r)
				r.close()
			}
			r.mu.Lock()
			defer r.mu.Unlock()
			switch action {
			case "pause", "resume":
				r.paused = action == "pause"
			case "stop", "data":
				return realm.NewArrayBuffer(r.writer.Flush(action == "stop")).Value(), nil
			}
			return js.Undefined, nil
		})
		return realm.NewArray(js.Str(mime), control).Value(), nil
	}))
}
