package browser

import (
	"encoding/binary"
	"math"
)

// One input history per microphone, bounded by AnalyserNode's largest fftSize.
// Only locally authorized audio tracks can read it. Encoded recording and
// transport never receive these samples.
type rtcWaveform struct {
	samples [32768]int16
	count   uint64
}

func (s *rtcMediaSource) appendPCM(data []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended || s.capture != nil && s.capture.Err() != nil {
		return
	}
	if s.wave == nil {
		s.wave = new(rtcWaveform)
	}
	w := s.wave
	for len(data) >= 2 {
		w.samples[w.count%uint64(len(w.samples))] = int16(binary.LittleEndian.Uint16(data))
		w.count++
		data = data[2:]
	}
}

// The caller has filled the view with silence. A short view receives the
// first samples of the requested window, as in getByteTimeDomainData.
func (r *rtcMediaRef) waveform(dest []byte, floats bool, size int) {
	s := r.source
	s.mu.Lock()
	defer s.mu.Unlock()
	w := s.wave
	if w == nil || s.capture != nil && s.capture.Err() != nil || !r.enabled.Load() || r.stopped.Load() || size <= 0 || size > len(w.samples) {
		return
	}
	n := len(dest)
	if floats {
		n /= 4
	}
	for i := range min(size, n) {
		back := uint64(size - i)
		if back > w.count || w.count-back < r.since {
			continue
		}
		v := w.samples[(w.count-back)%uint64(len(w.samples))]
		if floats {
			binary.LittleEndian.PutUint32(dest[i*4:], math.Float32bits(float32(v)/32768))
		} else {
			dest[i] = byte((int(v) + 32768) >> 8)
		}
	}
}
