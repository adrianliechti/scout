package browser

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"sync"
	"time"

	"github.com/adrianliechti/scout/internal/codec"
	"github.com/adrianliechti/scout/internal/rtcdtls"
	"github.com/adrianliechti/scout/internal/rtcice"
	"github.com/adrianliechti/scout/internal/rtpsrtp"
)

type rtcMediaConfig struct {
	Kind                      string
	MID                       string
	MIDExt                    uint8
	RequireMID                bool
	RemoteSSRCs               []uint32
	Payloads                  []uint8
	SendPayload               int
	SendPCMU                  int
	SendSSRC                  uint32
	NACKPayloads, PLIPayloads []uint8
	SendNACK                  bool
	CNAME                     string
}

type rtcMediaSession struct {
	ice    *rtcice.Agent
	mu     sync.Mutex
	send   *rtpsrtp.Context
	tracks map[string]*rtcMediaBinding
	notify func(string, string)
}

type rtcMediaBinding struct {
	config      rtcMediaConfig
	receive     *rtcMediaSource
	local       *rtcMediaRef
	stop        func()
	version     uint64
	receiveSSRC uint32
	sequence    uint16
	timestamp   uint32
	nextStamp   uint32
	sendBase    int64
	sent        bool
	out         rtcSenderStats
	history     *[rtcVideoHistory]rtcSentPacket
	lastReport  time.Time
	in          rtcIncoming
}

// RTP counters follow the sender across pauses and source changes. Count
// headers separately from payload, before the transport adds its overhead.
type rtcSenderStats struct {
	packets, payload, headers  uint64
	frames, encoded, keyFrames uint64
}

func (s *rtcMediaSession) senderStats(mid string) rtcSenderStats {
	s.mu.Lock()
	defer s.mu.Unlock()
	if track := s.tracks[mid]; track != nil {
		return track.out
	}
	return rtcSenderStats{}
}

type rtcIncoming struct {
	pts          uint32
	received     bool
	seq          uint16
	format       MediaTrack
	video        rtcVideoFrame
	order        rtcVideoOrder
	lastFeedback time.Time
	lastPLI      time.Time
	reception    rtcReception
	payloadType  uint8
	payloadBytes uint64
	headerBytes  uint64
	frames       uint64
}

type rtcReceiverStats struct {
	ssrc, packets, lost uint32
	payloadType         uint8
	payload, headers    uint64
	frames              uint64
	jitter              float64
}

func (s *rtcMediaSession) receiverStats(mid string) rtcReceiverStats {
	s.mu.Lock()
	defer s.mu.Unlock()
	track := s.tracks[mid]
	if track == nil || track.in.reception.packets == 0 {
		return rtcReceiverStats{}
	}
	in := &track.in
	r := &in.reception
	rate := 90000.0
	if track.config.Kind == "audio" {
		rate = 48000
	}
	return rtcReceiverStats{
		ssrc: track.receiveSSRC, payloadType: in.payloadType,
		packets: r.packets, lost: r.highest - r.first + 1 - r.packets,
		payload: in.payloadBytes, headers: in.headerBytes, frames: in.frames, jitter: r.jitter / rate,
	}
}

func (s *rtcMediaSession) configure(config rtcMediaConfig, receive, send *rtcMediaRef) {
	s.mu.Lock()
	defer s.mu.Unlock()
	track := s.tracks[config.MID]
	if track == nil {
		track = &rtcMediaBinding{}
		var seed [6]byte
		rand.Read(seed[:])
		track.sequence = binary.BigEndian.Uint16(seed[:])
		track.timestamp = binary.BigEndian.Uint32(seed[2:])
		track.nextStamp = track.timestamp
		s.tracks[config.MID] = track
	}
	if track.stop != nil {
		track.stop()
		track.stop = nil
	}
	if track.local != send {
		track.local = send
		track.sent = false
		track.history = nil
	}
	track.version++
	version := track.version
	track.config = config
	var source *rtcMediaSource
	if receive != nil {
		source = receive.source
	}
	if track.receive != source {
		track.receive = source
		track.receiveSSRC = 0
		track.in.order.stop()
		track.in = rtcIncoming{}
	}
	if send != nil && send.source.cancel != nil && (config.SendPayload >= 0 || config.SendPCMU >= 0) && config.SendSSRC != 0 {
		track.stop = send.subscribe(func(format MediaTrack, sample MediaSample) {
			s.mu.Lock()
			defer s.mu.Unlock()
			if s.send != nil && track.version == version {
				s.sendSample(track, format, sample)
			}
		})
	}
}

func (s *rtcMediaSession) stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, track := range s.tracks {
		track.in.order.stop()
		if track.stop != nil {
			track.stop()
		}
	}
	s.tracks = nil
	s.send = nil
}

func (s *rtcMediaSession) start(config rtcdtls.Config, active bool) {
	go func() {
		handshake := rtcdtls.Accept
		if active {
			handshake = rtcdtls.Connect
		}
		keys, err := handshake(context.Background(), s.ice, config)
		if err != nil {
			s.notify("dtls", "failed")
			return
		}
		s.mu.Lock()
		s.send = rtpsrtp.New(keys.LocalKey, keys.LocalSalt)
		s.mu.Unlock()
		s.notify("dtls", "connected")
		in := rtpsrtp.New(keys.RemoteKey, keys.RemoteSalt)
		for {
			packet, err := s.ice.Read(context.Background())
			if err != nil {
				return
			}
			if len(packet) < 12 || packet[0]>>6 != 2 {
				continue
			}
			if packet[1] >= 192 && packet[1] <= 223 {
				if plain, err := in.UnprotectRTCP(packet); err == nil {
					s.receiveRTCP(plain)
				}
				continue
			}
			if packet, err = in.UnprotectRTP(packet); err == nil {
				s.receivePacket(packet)
			}
		}
	}()
}

func (s *rtcMediaSession) receivePacket(packet []byte) {
	header := rtpsrtp.HeaderLen(packet)
	if header == 0 {
		return
	}
	data := packet[header:]
	if packet[0]&0x20 != 0 {
		if len(data) == 0 {
			return
		}
		padding := int(data[len(data)-1])
		if padding == 0 || padding > len(data) {
			return
		}
		data = data[:len(data)-padding]
	}
	if len(data) == 0 {
		return
	}
	ssrc, stamp := binary.BigEndian.Uint32(packet[8:]), binary.BigEndian.Uint32(packet[4:])
	pt, seq := packet[1]&0x7f, binary.BigEndian.Uint16(packet[2:])
	s.mu.Lock()
	defer s.mu.Unlock()
	track := s.findTrack(packet, pt, ssrc)
	if track == nil {
		return
	}
	audio := track.config.Kind == "audio"
	in := &track.in
	now := time.Now()
	rate := int64(90000)
	if audio {
		rate = 48000
	}
	packets := in.reception.packets
	gap := in.reception.record(seq, stamp, rate, now)
	if in.reception.packets != packets {
		in.payloadType = pt
		in.payloadBytes += uint64(len(data))
		in.headerBytes += uint64(len(packet) - len(data))
	}
	if gap > 0 && gap <= rtcVideoReorderWindow && containsRTCValue(track.config.NACKPayloads, pt) {
		s.nack(track.config.SendSSRC, ssrc, seq-uint16(gap), gap)
	}
	if now.Sub(in.lastFeedback) >= time.Second {
		s.receiverReport(track, ssrc, now)
		in.lastFeedback = now
	}
	if !audio {
		s.queueVideo(track, rtcVideoPacket{seq: seq, stamp: stamp, marker: packet[1]&0x80 != 0, payload: pt, data: data})
		return
	}
	if in.received && int16(seq-in.seq) <= 0 {
		return
	}
	duration := opusDuration(data)
	if duration == 0 {
		return
	}
	if in.format.Codec == "" {
		in.format = MediaTrack{Kind: "audio", Format: "Opus", Codec: "opus", ConfigBox: "OpusHead",
			Config: codec.OpusHead(2, 48000), SampleRate: 48000, Timescale: 48000, Channels: 2}
	}
	s.deliverMedia(track, seq, stamp, duration, true, data)
}

func (s *rtcMediaSession) receiveVideo(track *rtcMediaBinding, packet rtcVideoPacket) {
	in := &track.in
	in.format.Kind, in.format.Format, in.format.Codec, in.format.ConfigBox, in.format.Timescale = "video", "avc1", "avc1", "avcC", 90000
	data, key := in.video.push(packet.seq, packet.stamp, packet.marker, packet.data, &in.format)
	if len(data) > 0 {
		in.frames++
	}
	if key {
		track.receive.wantKey.Store(false)
	}
	lost := len(data) == 0 || !in.received && !key
	if lost || track.receive.wantKey.Load() {
		if packet.marker && containsRTCValue(track.config.PLIPayloads, packet.payload) && time.Since(in.lastPLI) >= time.Second {
			s.pictureLoss(track.config.SendSSRC, track.receiveSSRC)
			in.lastPLI = time.Now()
		}
	}
	if lost {
		return
	}
	s.deliverMedia(track, packet.seq, packet.stamp, 3000, key, data)
}

func (s *rtcMediaSession) deliverMedia(track *rtcMediaBinding, seq uint16, stamp, duration uint32, key bool, data []byte) {
	in := &track.in
	if !in.received {
		in.pts, in.received = stamp, true
		s.notify("track", track.config.MID)
	}
	in.seq = seq
	pts := int64(uint32(stamp - in.pts))
	track.receive.deliver(in.format, MediaSample{Data: data, DTS: pts, PTS: pts, Duration: duration, Sync: key})
}

func (s *rtcMediaSession) findTrack(packet []byte, pt uint8, ssrc uint32) *rtcMediaBinding {
	var candidate *rtcMediaBinding
	matches := 0
	hasMID := false
	for _, track := range s.tracks {
		if track.receive == nil || !containsRTCValue(track.config.Payloads, pt) {
			continue
		}
		bound := track.receiveSSRC != 0 || track.in.reception.packets != 0
		matchesSource := bound && track.receiveSSRC == ssrc || containsRTCValue(track.config.RemoteSSRCs, ssrc)
		if !matchesSource && track.config.MIDExt != 0 {
			mid := rtpMID(packet, track.config.MIDExt)
			hasMID = hasMID || mid != ""
			matchesSource = mid != "" && mid == track.config.MID
		}
		if matchesSource {
			if track.receiveSSRC != ssrc {
				track.in.order.stop()
				track.in = rtcIncoming{}
			}
			track.receiveSSRC = ssrc
			return track
		}
		if !bound && !track.config.RequireMID {
			candidate, matches = track, matches+1
		}
	}
	if matches == 1 && !hasMID {
		candidate.receiveSSRC = ssrc
		return candidate
	}
	return nil
}

func containsRTCValue[T comparable](list []T, sought T) bool {
	for _, value := range list {
		if value == sought {
			return true
		}
	}
	return false
}

func rtpMID(packet []byte, extension uint8) string {
	index := 12 + int(packet[0]&15)*4
	if packet[0]&16 == 0 || len(packet) < index+4 {
		return ""
	}
	format, size := binary.BigEndian.Uint16(packet[index:]), int(binary.BigEndian.Uint16(packet[index+2:]))*4
	data := packet[index+4 : index+4+size] // the authenticated RTP header was validated
	for len(data) > 0 {
		var id byte
		var length int
		if format == 0xbede {
			id, length = data[0]>>4, 1+int(data[0]&15)
			data = data[1:]
			if id == 15 {
				break
			}
		} else if format&0xfff0 == 0x1000 {
			id = data[0]
			if id == 0 {
				data = data[1:]
				continue
			}
			if len(data) < 2 {
				break
			}
			length, data = int(data[1]), data[2:]
		} else {
			break
		}
		if id == 0 {
			continue
		}
		if length > len(data) {
			break
		}
		if id == extension {
			return string(data[:length])
		}
		data = data[length:]
	}
	return ""
}

func opusDuration(data []byte) uint32 {
	config := data[0] >> 3
	var frame int
	switch {
	case config >= 16:
		frame = 120 << (config & 3)
	case config >= 12:
		frame = 480 << (config & 1)
	case config&3 == 3:
		frame = 2880
	default:
		frame = 480 << (config & 3)
	}
	switch data[0] & 3 {
	case 1, 2:
		frame *= 2
	case 3:
		if len(data) < 2 {
			return 0
		}
		frame *= int(data[1] & 63)
	}
	if frame > 5760 {
		return 0
	}
	return uint32(frame)
}

type rtcVideoFrame struct {
	stamp    uint32
	seq      uint16
	started  bool
	damaged  bool
	fragment bool
	nal      []byte
	units    [][]byte
	sps, pps []byte
	bytes    int
}

func (v *rtcVideoFrame) push(seq uint16, stamp uint32, marker bool, data []byte, format *MediaTrack) ([]byte, bool) {
	if !v.started || stamp != v.stamp {
		v.stamp, v.started, v.damaged, v.fragment = stamp, true, false, false
		v.units, v.nal, v.bytes = nil, nil, 0
	} else if seq != v.seq+1 {
		v.damaged = true
	}
	v.seq = seq
	v.bytes += len(data)
	if v.bytes > 4<<20 {
		v.damaged = true
	}
	if !v.damaged {
		switch kind := data[0] & 31; {
		case kind >= 1 && kind <= 23:
			v.units = append(v.units, data)
		case kind == 24: // STAP-A
			for data = data[1:]; len(data) >= 2; {
				n := int(binary.BigEndian.Uint16(data))
				data = data[2:]
				if n == 0 || n > len(data) {
					v.damaged = true
					break
				}
				v.units, data = append(v.units, data[:n]), data[n:]
			}
		case kind == 28 && len(data) >= 3: // FU-A
			if data[1]&0x80 != 0 {
				v.nal = append([]byte{data[0]&0xe0 | data[1]&31}, data[2:]...)
				v.fragment = true
			} else if v.fragment {
				v.nal = append(v.nal, data[2:]...)
				if data[1]&0x40 != 0 {
					v.units, v.nal, v.fragment = append(v.units, v.nal), nil, false
				}
			} else {
				v.damaged = true
			}
		default:
			v.damaged = true
		}
	}
	if !marker {
		return nil, false
	}
	v.started = false
	if v.damaged || v.fragment {
		return nil, false
	}
	key := false
	for _, n := range v.units {
		switch n[0] & 31 {
		case 5:
			key = true
		case 7:
			v.sps = bytes.Clone(n)
		case 8:
			v.pps = bytes.Clone(n)
		}
	}
	if key && len(v.sps) != 0 && len(v.pps) != 0 {
		format.Config = codec.AVCConfig([][]byte{v.sps}, [][]byte{v.pps})
		format.Width, format.Height, _ = codec.AVCInfo(v.sps)
	}
	if len(format.Config) == 0 || format.Width <= 0 || format.Height <= 0 {
		return nil, false
	}
	return codec.LengthPrefixed(v.units), key
}

func (s *rtcMediaSession) sendSample(track *rtcMediaBinding, format MediaTrack, sample MediaSample) {
	isVideo := track.config.Kind == "video"
	payloadType := track.config.SendPayload
	switch format.Codec {
	case "pcmu":
		payloadType = track.config.SendPCMU
	case "opus":
	default:
		if !isVideo || format.Format != "avc1" {
			return
		}
	}
	if payloadType < 0 {
		return
	}
	if !track.sent {
		if isVideo && !sample.Sync {
			return
		}
		track.sendBase, track.sent = sample.PTS, true
		track.timestamp = track.nextStamp
	}
	timestamp := track.timestamp + uint32(sample.PTS-track.sendBase)
	track.nextStamp = timestamp + sample.Duration
	failed := false
	now := time.Now()
	send := func(payload []byte, marker bool) {
		pt := byte(payloadType)
		if marker {
			pt |= 0x80
		}
		mid := track.config.MID
		ext := track.config.MIDExt
		addMID := ext > 0 && ext < 15 && len(mid) > 0 && len(mid) <= 16
		header := byte(0x80)
		if addMID {
			header |= 0x10
		}
		packet := make([]byte, 0, 40+len(payload))
		packet = append(packet, header, pt)
		packet = binary.BigEndian.AppendUint16(packet, track.sequence)
		packet = binary.BigEndian.AppendUint32(packet, timestamp)
		packet = binary.BigEndian.AppendUint32(packet, track.config.SendSSRC)
		if addMID {
			size := (1 + len(mid) + 3) &^ 3
			packet = binary.BigEndian.AppendUint16(packet, 0xbede)
			packet = binary.BigEndian.AppendUint16(packet, uint16(size/4))
			packet = append(packet, ext<<4|byte(len(mid)-1))
			packet = append(packet, mid...)
			packet = append(packet, make([]byte, size-len(mid)-1)...)
		}
		packet = append(packet, payload...)
		track.sequence++
		protected, err := s.send.ProtectRTP(packet)
		if err != nil || s.ice.Write(protected) != nil {
			failed = true
			return
		}
		if isVideo && track.config.SendNACK {
			if track.history == nil {
				track.history = new([rtcVideoHistory]rtcSentPacket)
			}
			seq := track.sequence - 1
			track.history[seq%rtcVideoHistory] = rtcSentPacket{seq: seq, at: now, data: protected}
		}
		track.out.packets++
		track.out.headers += uint64(len(packet) - len(payload))
		track.out.payload += uint64(len(payload))
		if now.Sub(track.lastReport) >= time.Second {
			s.senderReport(track, timestamp, now)
			track.lastReport = now
		}
		if marker && !failed {
			track.out.frames++
		}
	}
	if !isVideo {
		if len(sample.Data) <= 1200 {
			send(sample.Data, false)
		}
		return
	}
	var units [][]byte
	if sample.Sync {
		sps, pps := codec.AVCParameterSets(format.Config)
		units = append(sps, pps...)
	}
	for data := sample.Data; len(data) != 0; {
		if len(data) < 4 {
			return
		}
		length := int(binary.BigEndian.Uint32(data))
		data = data[4:]
		if length <= 0 || length > len(data) {
			return
		}
		units, data = append(units, data[:length]), data[length:]
	}
	track.out.encoded++
	if sample.Sync {
		track.out.keyFrames++
	}
	for i, nal := range units {
		last := i == len(units)-1
		if len(nal) <= 1150 {
			send(nal, last)
			continue
		}
		indicator, kind := nal[0]&0xe0|28, nal[0]&31
		start := byte(0x80)
		for rest := nal[1:]; len(rest) != 0; {
			n := min(len(rest), 1148)
			cut := n == len(rest)
			flags := kind | start
			if cut {
				flags |= 0x40
			}
			payload := append([]byte{indicator, flags}, rest[:n]...)
			send(payload, last && cut)
			start, rest = 0, rest[n:]
		}
	}
}
