package browser

import (
	"context"
	"crypto"
	"encoding/hex"
	"encoding/json"
	"net/netip"
	"strings"

	"github.com/adrianliechti/scout/internal/codec/mp4"
	"github.com/adrianliechti/scout/internal/rtcdtls"
	"github.com/adrianliechti/scout/internal/rtcice"
	"github.com/adrianliechti/scout/js"
)

func (c *Context) installRTCNetwork(n *js.Object, keys *js.ObjectMap[crypto.Signer], sources *js.ObjectMap[*rtcMediaRef], access context.Context) {
	realm := c.realm()
	agents := make(map[*rtcice.Agent]func())
	c.onDispose = append(c.onDispose, func() {
		for _, closeAgent := range agents {
			closeAgent()
		}
	})

	_ = n.Set("rtcRemoteSource", newFn(realm, "rtcRemoteSource", func(call *js.Call) (js.Value, error) {
		source := &rtcMediaSource{kind: mp4.Audio, timescale: 48000}
		if call.String(0) == "video" {
			source.kind, source.timescale = mp4.Video, 90000
		}
		handle := realm.NewObject()
		sources.Set(handle, newRTCMediaRef(source))
		return handle.Value(), nil
	}))

	_ = n.Set("rtcOpenICE", newFn(realm, "rtcOpenICE", func(call *js.Call) (js.Value, error) {
		if access.Err() != nil {
			return js.Undefined, js.DOMException("NotAllowedError", "WebRTC is disabled.")
		}
		callback, ok := assertFunction(call.Arg(0))
		if !ok {
			return js.Undefined, js.TypeError("ICE callback required")
		}
		var agent *rtcice.Agent
		deliver := func(event rtcice.Event) {
			c.post(func() {
				closeAgent := agents[agent]
				if closeAgent == nil || c.disposed {
					return
				}
				if access.Err() != nil {
					closeAgent()
					event = rtcice.Event{Kind: "connection", Value: "failed"}
				}
				if _, err := callback(js.Undefined, js.Str(event.Kind), js.Str(event.Value), js.Int(int64(event.Generation)), js.Str(event.RelayProtocol)); err != nil {
					c.reportException(err)
				}
			})
		}
		loopback := false
		if c.url != nil {
			host := c.url.Hostname()
			addr, _ := netip.ParseAddr(host)
			loopback = host == "localhost" || addr.IsLoopback()
		}
		a := rtcice.New(loopback, deliver)
		agent = a
		session := &rtcMediaSession{ice: a, tracks: make(map[string]*rtcMediaBinding), notify: func(kind, value string) {
			deliver(rtcice.Event{Kind: kind, Value: value})
		}}
		// Shut down the socket even if the page's event loop is busy. Keep
		// session cleanup and notification on the page thread.
		unwatch := context.AfterFunc(access, func() {
			a.Close()
			deliver(rtcice.Event{Kind: "connection", Value: "failed"})
		})
		agents[a] = func() {
			delete(agents, a)
			unwatch()
			a.Close()
			session.stop()
		}
		object := realm.NewObject()
		_ = object.Set("gather", newFn(realm, "gather", func(call *js.Call) (js.Value, error) {
			if access.Err() != nil {
				return js.Undefined, js.DOMException("NotAllowedError", "WebRTC is disabled.")
			}
			var servers []rtcice.Server
			if err := json.Unmarshal([]byte(call.String(4)), &servers); err != nil {
				return js.Undefined, js.DOMException("OperationError", "Invalid ICE servers.")
			}
			generation, err := a.Gather(rtcice.Config{Fragment: call.String(0), Password: call.String(1),
				Controlling: call.Bool(2), RelayOnly: call.Bool(3), Servers: servers})
			if err != nil {
				return js.Undefined, js.DOMException("OperationError", "Could not start ICE gathering.")
			}
			return js.Int(int64(generation)), nil
		}))
		_ = object.Set("rollback", newFn(realm, "rollback", func(call *js.Call) (js.Value, error) {
			return js.Int(int64(a.Rollback())), nil
		}))
		_ = object.Set("remote", newFn(realm, "remote", func(call *js.Call) (js.Value, error) {
			if access.Err() == nil {
				a.SetRemote(call.String(0), call.String(1), call.Bool(2))
			}
			return js.Undefined, nil
		}))
		_ = object.Set("candidate", newFn(realm, "candidate", func(call *js.Call) (js.Value, error) {
			if access.Err() == nil {
				a.AddRemote(call.String(0))
			}
			return js.Undefined, nil
		}))
		_ = object.Set("secure", newFn(realm, "secure", func(call *js.Call) (js.Value, error) {
			if access.Err() != nil {
				return js.Undefined, nil
			}
			raw := strings.ReplaceAll(call.String(0), ":", "")
			fp, err := hex.DecodeString(raw)
			handle, _ := asObj(call.Arg(1))
			if err != nil || len(fp) != 32 || handle == nil || keys.Get(handle) == nil {
				deliver(rtcice.Event{Kind: "dtls", Value: "failed"})
				return js.Undefined, nil
			}
			var fingerprint [32]byte
			copy(fingerprint[:], fp)
			session.start(rtcdtls.Config{Fingerprint: fingerprint, PrivateKey: keys.Get(handle),
				Certificate: bytesOf(call.Arg(2))}, call.Bool(3))
			return js.Undefined, nil
		}))
		_ = object.Set("media", newFn(realm, "media", func(call *js.Call) (js.Value, error) {
			if access.Err() != nil {
				return js.Undefined, nil
			}
			var config rtcMediaConfig
			if err := json.Unmarshal([]byte(call.String(0)), &config); err != nil {
				return js.Undefined, js.DOMException("OperationError", "Invalid WebRTC media configuration.")
			}
			get := func(val js.Value) *rtcMediaRef {
				if handle, ok := asObj(val); ok {
					return sources.Get(handle)
				}
				return nil
			}
			session.configure(config, get(call.Arg(1)), get(call.Arg(2)))
			return js.Undefined, nil
		}))
		_ = object.Set("senderStats", newFn(realm, "senderStats", func(call *js.Call) (js.Value, error) {
			stats := session.senderStats(call.String(0))
			o := realm.NewObject()
			_ = o.Set("packetsSent", js.Number(float64(stats.packets)))
			_ = o.Set("bytesSent", js.Number(float64(stats.payload)))
			_ = o.Set("headerBytesSent", js.Number(float64(stats.headers)))
			if call.String(1) == "video" {
				_ = o.Set("framesSent", js.Number(float64(stats.frames)))
				_ = o.Set("framesEncoded", js.Number(float64(stats.encoded)))
				_ = o.Set("keyFramesEncoded", js.Number(float64(stats.keyFrames)))
			}
			return o.Value(), nil
		}))
		_ = object.Set("receiverStats", newFn(realm, "receiverStats", func(call *js.Call) (js.Value, error) {
			if access.Err() != nil {
				return js.Null, nil
			}
			stats := session.receiverStats(call.String(0))
			if stats.packets == 0 {
				return js.Null, nil
			}
			o := realm.NewObject()
			_ = o.Set("ssrc", js.Int(int64(stats.ssrc)))
			_ = o.Set("payloadType", js.Int(int64(stats.payloadType)))
			_ = o.Set("packetsReceived", js.Int(int64(stats.packets)))
			_ = o.Set("packetsLost", js.Int(int64(stats.lost)))
			_ = o.Set("jitter", js.Number(stats.jitter))
			_ = o.Set("bytesReceived", js.Number(float64(stats.payload)))
			_ = o.Set("headerBytesReceived", js.Number(float64(stats.headers)))
			if call.String(1) == "video" {
				_ = o.Set("framesReceived", js.Number(float64(stats.frames)))
			}
			return o.Value(), nil
		}))
		_ = object.Set("transportStats", newFn(realm, "transportStats", func(*js.Call) (js.Value, error) {
			stats := a.Stats()
			o := realm.NewObject()
			_ = o.Set("packetsSent", js.Number(float64(stats.PacketsSent)))
			_ = o.Set("bytesSent", js.Number(float64(stats.BytesSent)))
			_ = o.Set("packetsReceived", js.Number(float64(stats.PacketsReceived)))
			_ = o.Set("bytesReceived", js.Number(float64(stats.BytesReceived)))
			return o.Value(), nil
		}))
		_ = object.Set("close", newFn(realm, "close", func(*js.Call) (js.Value, error) {
			if closeAgent := agents[a]; closeAgent != nil {
				closeAgent()
			}
			return js.Undefined, nil
		}))
		return object.Value(), nil
	}))
}
